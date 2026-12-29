/*
 * Wake-on-LAN for the rdpgw web interface.
 *
 * Served by wol-service and loaded by rdpgw's index.html once the page is
 * ready. It wraps two functions of rdpgw's app.js:
 *   renderServers(servers)          adds a status badge and a wake button
 *   connectToServer(server, button) wakes the host first when it is down
 * If app.js no longer has them, this script does nothing and the page works
 * as before. If wol-service cannot be reached, connecting works as before.
 *
 * With OpenID Connect, a login at rdpgw lasts two minutes and is not
 * renewed, which can be less than a PC needs to boot. When it runs out
 * during the wake flow, the page goes through the login again (usually
 * without any input, thanks to SSO) and then continues where it was.
 */
(function () {
    'use strict';

    const LOG = '[wol]';
    const POLL_INTERVAL_MS = 2000;
    const RESEND_INTERVAL_MS = 20000;
    const REFRESH_INTERVAL_MS = 15000;
    // A dead network path to wol-service must not block connecting. Longer
    // than its own checks take (login 5 s, host 1 s).
    const API_TIMEOUT_MS = 10000;
    const PENDING_KEY = 'wol-pending';
    const PENDING_MAX_AGE_MS = 5 * 60 * 1000;
    const MAX_LOGINS = 5; // per wake flow, so a broken login cannot loop

    const TEXTS = {
        de: {
            online: 'Online',
            offline: 'Aus / Standby',
            waking: 'Wird aufgeweckt…',
            checking: 'Prüfe Status…',
            wakeOnly: 'Nur aufwecken',
            connectTo: (name) => `Verbinden mit ${name}`,
            wakingProgress: (s, max) => `Wird aufgeweckt… ${s} s / ${max} s`,
            starting: 'Online – Remotedesktop startet…',
            loggingIn: 'Anmeldung wird erneuert…',
            awake: (name) => `${name} ist online.`,
            timeout: (name, s) => `${name} hat nach ${s} s nicht geantwortet. Versuche es erneut oder prüfe Wake-on-LAN am PC.`,
            sendFailed: (name, msg) => `${name} konnte nicht aufgeweckt werden (${msg}).`,
            sessionExpired: 'Deine Sitzung ist abgelaufen. Bitte lade die Seite neu.',
            unavailable: 'Der Wake-on-LAN-Dienst ist nicht erreichbar.',
        },
        en: {
            online: 'Online',
            offline: 'Off / asleep',
            waking: 'Waking up…',
            checking: 'Checking status…',
            wakeOnly: 'Wake only',
            connectTo: (name) => `Connect to ${name}`,
            wakingProgress: (s, max) => `Waking up… ${s} s / ${max} s`,
            starting: 'Online – Remote Desktop is starting…',
            loggingIn: 'Renewing your login…',
            awake: (name) => `${name} is online.`,
            timeout: (name, s) => `${name} did not answer within ${s} s. Try again or check Wake-on-LAN on the PC.`,
            sendFailed: (name, msg) => `Could not wake ${name} (${msg}).`,
            sessionExpired: 'Your session has expired. Please reload the page.',
            unavailable: 'The Wake-on-LAN service cannot be reached.',
        },
    };
    const T = (navigator.language || 'en').toLowerCase().startsWith('de') ? TEXTS.de : TEXTS.en;

    // The API lives next to this script: <base>/ui/wol.js -> <base>/api/...
    const script = document.currentScript;
    const BASE = script && script.src
        ? new URL(script.src, window.location.href).pathname.replace(/\/ui\/wol\.js$/, '')
        : '/wol';

    if (typeof window.renderServers !== 'function' || typeof window.connectToServer !== 'function') {
        console.warn(LOG, 'rdpgw app.js has no renderServers/connectToServer; Wake-on-LAN is disabled.');
        return;
    }
    const originalRender = window.renderServers;
    const originalConnect = window.connectToServer;

    const state = {
        servers: [],         // the list rdpgw rendered last
        status: new Map(),   // rdp_host -> status from wol-service
        busy: new Set(),     // hosts with a wake/connect flow running
        progress: new Map(), // rdp_host -> { phase, label } while busy
    };

    const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

    // Calls a helper of app.js (showError, hideSuccess, ...) when it exists.
    function callApp(name, ...args) {
        const fn = window[name];
        if (typeof fn === 'function') {
            fn(...args);
        }
    }

    // ---- API --------------------------------------------------------------

    async function api(path, options = {}) {
        const response = await fetch(BASE + path, {
            ...options,
            headers: { Accept: 'application/json', ...options.headers },
            credentials: 'same-origin',
            cache: 'no-store',
            signal: AbortSignal.timeout(API_TIMEOUT_MS),
        });
        const type = response.headers.get('content-type') || '';
        const data = type.includes('application/json') ? await response.json().catch(() => null) : null;
        if (!response.ok || data === null) {
            const error = new Error((data && data.error) || `HTTP ${response.status}`);
            error.status = response.status;
            throw error;
        }
        return data;
    }

    // Loads the status of one host, or of all hosts when host is empty.
    async function refreshStatus(host) {
        const data = await api('/api/status' + (host ? '?host=' + encodeURIComponent(host) : ''));
        const hosts = Array.isArray(data.hosts) ? data.hosts : [];
        if (!host) {
            state.status.clear();
        }
        hosts.forEach((h) => state.status.set(h.rdp_host, h));
        return hosts;
    }

    async function sendWake(host) {
        const data = await api('/api/wake', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ host }),
        });
        return data.status;
    }

    // ---- DOM --------------------------------------------------------------

    function cards() {
        const grid = document.getElementById('serversGrid');
        return grid ? Array.from(grid.querySelectorAll('.server-card')) : [];
    }

    function cardFor(host) {
        return cards().find((card) => card.dataset.wolHost === host) || null;
    }

    function connectButtonFor(host) {
        const card = cardFor(host);
        return card ? card.querySelector('.server-connect-button') : null;
    }

    function serverFor(host) {
        return state.servers.find((server) => server && server.address === host) || null;
    }

    // renderServers appends one card per server, in order: tag each card
    // with its host so it can be found again.
    function tagCards() {
        const list = cards();
        state.servers.forEach((server, i) => {
            if (list[i] && server && server.address) {
                list[i].dataset.wolHost = server.address;
            }
        });
    }

    function decorateAll() {
        cards().forEach(decorate);
    }

    // Adds badge and wake button to the card of a host wol-service knows.
    function decorate(card) {
        const host = card.dataset.wolHost;
        const status = host && state.status.get(host);
        if (!status) {
            return;
        }
        if (!card.classList.contains('wol-card')) {
            card.classList.add('wol-card');
            const name = status.name || host;
            if (name !== host) {
                const nameEl = card.querySelector('.server-name');
                const descriptionEl = card.querySelector('.server-description');
                if (nameEl) nameEl.textContent = name;
                if (descriptionEl) descriptionEl.textContent = host;
            }

            const connectButton = card.querySelector('.server-connect-button');
            if (connectButton) {
                connectButton.textContent = T.connectTo(name);
                connectButton.dataset.wolLabel = connectButton.textContent;
            }

            const badge = document.createElement('span');
            badge.className = 'wol-badge';
            badge.setAttribute('role', 'status');
            (card.querySelector('.server-info') || card).appendChild(badge);

            const wakeButton = document.createElement('button');
            wakeButton.type = 'button';
            wakeButton.className = 'wol-wake-button';
            wakeButton.textContent = T.wakeOnly;
            wakeButton.addEventListener('click', (event) => {
                event.stopPropagation();
                const server = serverFor(host);
                if (server) run(server, false);
            });
            card.insertBefore(wakeButton, connectButton);
        }
        update(card);
    }

    // Brings badge and buttons of a decorated card in line with the state.
    function update(card) {
        const host = card.dataset.wolHost;
        const status = state.status.get(host);
        if (!status || !card.classList.contains('wol-card')) {
            return;
        }
        const progress = state.progress.get(host);

        let badgeState = status.online ? 'online' : status.waking ? 'waking' : 'offline';
        if (progress && progress.phase === 'waking') badgeState = 'waking';
        if (progress && progress.phase === 'starting') badgeState = 'online';

        const badge = card.querySelector('.wol-badge');
        if (badge) {
            badge.dataset.state = badgeState;
            badge.textContent = T[badgeState];
        }

        // Touch the connect button only for our own progress, so the
        // "Downloading..." state of app.js is left alone.
        const connectButton = card.querySelector('.server-connect-button');
        if (connectButton && connectButton.dataset.wolLabel) {
            if (progress) {
                connectButton.disabled = true;
                connectButton.textContent = progress.label;
                connectButton.dataset.wolBusy = '1';
            } else if (connectButton.dataset.wolBusy) {
                connectButton.disabled = false;
                connectButton.textContent = connectButton.dataset.wolLabel;
                delete connectButton.dataset.wolBusy;
            }
        }

        const wakeButton = card.querySelector('.wol-wake-button');
        if (wakeButton) {
            wakeButton.hidden = state.busy.has(host) || badgeState !== 'offline';
        }
    }

    function setProgress(host, phase, label) {
        if (phase) {
            state.progress.set(host, { phase, label });
        } else {
            state.progress.delete(host);
        }
        const card = cardFor(host);
        if (card) update(card);
    }

    // ---- wake flow --------------------------------------------------------

    // Goes through rdpgw's login again and remembers flow, so that the page
    // continues with it afterwards. Returns false when that is not possible.
    function loginAgain(flow) {
        if (flow.logins >= MAX_LOGINS) return false;
        try {
            sessionStorage.setItem(PENDING_KEY, JSON.stringify({
                ...flow, logins: flow.logins + 1, savedAt: Date.now(),
            }));
        } catch (error) {
            console.warn(LOG, 'cannot remember the wake flow', error);
            return false;
        }
        window.location.assign('/'); // like app.js does for an expired login
        return true;
    }

    // Returns the flow saved by loginAgain, once, or null.
    function takePending() {
        try {
            const flow = JSON.parse(sessionStorage.getItem(PENDING_KEY));
            sessionStorage.removeItem(PENDING_KEY);
            return flow && Date.now() - flow.savedAt < PENDING_MAX_AGE_MS ? flow : null;
        } catch (error) {
            return null;
        }
    }

    // Wakes the host of flow if it is down and waits until it accepts RDP
    // connections. Returns 'ready', 'failed' (message shown), 'expired' (the
    // login ran out) or 'unavailable' (wol-service cannot be reached).
    async function wakeUntilReady(flow, name) {
        const host = flow.host;
        setProgress(host, 'checking', T.checking);
        let current;
        try {
            [current] = await refreshStatus(host);
        } catch (error) {
            if (error.status === 401) return 'expired';
            console.warn(LOG, 'status unavailable', error);
            return 'unavailable';
        }
        if (!current) return 'unavailable';
        if (current.online) return 'ready';

        const maxSeconds = current.boot_timeout_seconds || 120;
        const readyDelayMs = (current.ready_delay_seconds ?? 5) * 1000;
        // Kept across a login, so the timeout covers the whole wait.
        flow.started = flow.started || Date.now();
        const elapsed = () => Math.round((Date.now() - flow.started) / 1000);

        setProgress(host, 'waking', T.wakingProgress(elapsed(), maxSeconds));
        try {
            if (await sendWake(host) === 'online') return 'ready';
        } catch (error) {
            if (error.status === 401) return 'expired';
            console.error(LOG, 'wake failed', error);
            callApp('showError', T.sendFailed(name, error.message));
            return 'failed';
        }

        let lastSent = Date.now();
        while (elapsed() < maxSeconds) {
            await sleep(POLL_INTERVAL_MS);
            setProgress(host, 'waking', T.wakingProgress(elapsed(), maxSeconds));

            let now;
            try {
                [now] = await refreshStatus(host);
            } catch (error) {
                if (error.status === 401) return 'expired';
                console.warn(LOG, 'status check failed, retrying', error);
                continue;
            }
            if (now && now.online) {
                // The RDP port opens a little before logons work.
                setProgress(host, 'starting', T.starting);
                await sleep(readyDelayMs);
                // The download needs a valid login as well.
                try {
                    await refreshStatus(host);
                } catch (error) {
                    if (error.status === 401) return 'expired';
                }
                return 'ready';
            }
            // A magic packet can get lost: send it again now and then.
            if (Date.now() - lastSent >= RESEND_INTERVAL_MS) {
                lastSent = Date.now();
                sendWake(host).catch((error) => console.warn(LOG, 'resend failed', error));
            }
        }

        callApp('showError', T.timeout(name, maxSeconds));
        return 'failed';
    }

    // Runs the wake flow for server, then connects when connectAfter is set.
    // resumed is the flow to continue after a login, if there is one.
    async function run(server, connectAfter, fallbackButton, resumed) {
        const host = server.address;
        const flow = { started: 0, logins: 0, ...resumed, host, connectAfter };
        if (state.busy.has(host)) return;
        state.busy.add(host);
        const name = (state.status.get(host) || {}).name || host;

        let outcome;
        try {
            callApp('hideError');
            callApp('hideSuccess');
            outcome = await wakeUntilReady(flow, name);
            if (outcome === 'expired' && loginAgain(flow)) outcome = 'leaving';
        } finally {
            if (outcome === 'leaving') {
                setProgress(host, 'login', T.loggingIn);
            } else {
                state.busy.delete(host);
                setProgress(host, null);
            }
        }

        if (outcome === 'expired') {
            callApp('showError', T.sessionExpired);
            return;
        }
        if (outcome === 'unavailable') {
            if (!connectAfter) {
                callApp('showError', T.unavailable);
                return;
            }
            // Without wol-service, connect like rdpgw always did.
        } else if (outcome !== 'ready') {
            return;
        }

        if (connectAfter) {
            const button = connectButtonFor(host) || fallbackButton;
            if (button) await originalConnect(server, button);
        } else {
            callApp('showSuccess', T.awake(name));
        }
    }

    // ---- page setup -------------------------------------------------------

    if (!document.querySelector('link[href$="/ui/wol.css"]')) {
        const css = document.createElement('link');
        css.rel = 'stylesheet';
        css.href = BASE + '/ui/wol.css';
        document.head.appendChild(css);
    }

    // ---- hooks into app.js ------------------------------------------------

    window.renderServers = function (servers) {
        const result = originalRender.apply(this, arguments);
        state.servers = Array.isArray(servers) ? servers : [];
        tagCards();
        decorateAll(); // with the status already known, so badges do not flicker
        const pending = takePending();
        refreshStatus()
            .then(() => {
                decorateAll();
                const server = pending && serverFor(pending.host);
                if (server) run(server, pending.connectAfter, null, pending);
            })
            .catch((error) => {
                console.warn(LOG, 'status unavailable', error);
                if (pending) callApp('showError', error.status === 401 ? T.sessionExpired : T.unavailable);
            });
        return result;
    };

    window.connectToServer = function (server, button) {
        const host = server && server.address;
        if (!host || !state.status.has(host)) {
            return originalConnect.apply(this, arguments);
        }
        return run(server, true, button);
    };

    setInterval(() => {
        if (document.hidden || state.busy.size > 0 || state.servers.length === 0) return;
        refreshStatus()
            .then(decorateAll)
            .catch(() => {});
    }, REFRESH_INTERVAL_MS);

    // The page may have shown its servers before this script was loaded.
    if (cards().length > 0) callApp('loadServers');
})();
