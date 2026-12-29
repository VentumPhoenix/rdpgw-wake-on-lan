# rdpgw Wake-on-LAN

Erweitert die Weboberfläche von [rdpgw](https://github.com/bolkedebruin/rdpgw) um Wake-on-LAN. Ist der PC aus oder im Standby, weckt ein Klick auf „Verbinden“ ihn auf. Die Seite wartet, bis Remotedesktop antwortet, und lädt dann wie gewohnt die `.rdp`-Datei herunter.

| PC aus | PC wird aufgeweckt |
|---|---|
| ![PC aus](docs/screenshot-offline.png) | ![PC wird aufgeweckt](docs/screenshot-waking.png) |

rdpgw selbst bleibt unverändert: Es läuft das offizielle Image, ohne Fork. Dazu kommen:

- **`wol-service/`**: kleiner Go-Dienst, als fertiges [Docker-Image](#docker-image). Er sendet die Magic Packets, prüft per TCP-Check auf Port 3389, ob der PC wach ist, und liefert das Browser-Skript aus.
- **`rdpgw-templates/index.html`**: die Upstream-`index.html` mit einem kleinen Zusatz, der nach dem Laden der Seite `wol.js` nachlädt. Sie wird per Volume in den rdpgw-Container gemountet. `app.js` und `style.css` kommen weiter aus dem rdpgw-Image.

```
Internet ──443──► Reverse Proxy
                   ├─ /wol/*  ──► wol-service    (network_mode: host)
                   └─ /*      ──► rdpgw          (offizielles Image + index.html)

wol-service ──Magic Packet (UDP-Broadcast)──► PC
wol-service ──TCP-Check :3389────────────────► PC
wol-service ──Login-Check (Cookie)──► rdpgw /api/v1/user
```

`wol.js` hängt sich in die Funktionen `renderServers()` und `connectToServer()` aus rdpgw's `app.js` ein. Fehlen diese nach einem rdpgw-Update oder ist der wol-service nicht erreichbar, funktioniert die Seite genau wie ohne Erweiterung.

## Voraussetzungen

- **Homeserver mit Linux und Docker.** Der wol-service braucht `network_mode: host`, damit der Broadcast im LAN ankommt. Docker Desktop unter Windows/macOS reicht das nicht zuverlässig ins echte LAN durch.
- **rdpgw mit Weboberfläche.** Die gibt es nur bei `authentication: openid` oder `header`, nicht bei `local`.
- **`server.hostselection` nicht auf `roundrobin` (Standard!).** Bei `roundrobin` zeigt die Oberfläche nur einen anonymen Eintrag ohne Adresse, dem kein PC zugeordnet werden kann. Mit einem einzigen Host verhält sich `unsigned` für dich genauso.
- **Ein Reverse Proxy vor rdpgw** (Caddy, Traefik, nginx/NPM …), der `/wol/*` an den wol-service weiterleitet.
- **Wake-on-LAN funktioniert am PC.** Wenn du den PC heute schon per WoL aus dem LAN weckst, passt das. Sonst siehe [PC vorbereiten und testen](#pc-vorbereiten-und-testen).

**rdpgw läuft auf einem anderen Server als der wol-service**, zum Beispiel auf einem VPS mit VPN nach Hause? Dafür gibt es eine eigene Anleitung: [rdpgw auf einem VPS, PC zu Hause](docs/vps-und-heimnetz.md).

## Schnellinstallation

Auf dem Homeserver ausführen (braucht `git`, `curl` und Docker mit `docker compose`):

```sh
curl -fsSL https://raw.githubusercontent.com/VentumPhoenix/rdpgw-wake-on-lan/main/install.sh | bash
```

[install.sh](install.sh) lädt das Projekt nach `~/rdpgw-wake-on-lan` (anderer Ordner: `… | WOL_DIR=/pfad bash`), fragt PC und Anmeldung ab, schreibt daraus `deploy/wol.yaml` und startet den wol-service mit dem fertigen [Docker-Image](#docker-image). Ist der PC dabei an, werden MAC- und Broadcast-Adresse vorgeschlagen.

An rdpgw und am Reverse Proxy ändert das Skript nichts. Es zeigt am Ende, was dort einzutragen ist, siehe auch Schritt 4 und 6 unten.

Derselbe Befehl aktualisiert eine bestehende Installation. `deploy/wol.yaml` bleibt dabei erhalten.

## Installation von Hand

1. **Repository auf den Homeserver** klonen:
   ```sh
   git clone https://github.com/VentumPhoenix/rdpgw-wake-on-lan.git
   cd rdpgw-wake-on-lan
   ```

2. **wol-service konfigurieren:**
   ```sh
   cd deploy
   cp wol.yaml.example wol.yaml
   chmod 644 wol.yaml
   ```
   Dann in `wol.yaml` mindestens anpassen:
   - `hosts[].rdp_host` – **exakt** wie in rdpgw `server.hosts`, z. B. `192.168.1.50:3389`
   - `hosts[].mac` und `hosts[].broadcast` (z. B. `192.168.1.255`)
   - `auth.check_url` – wie der Server rdpgw erreicht, siehe [Anmeldung](#anmeldung)

3. **Netzwerk testen, noch ohne Browser.** PC herunterfahren oder in den Standby schicken, dann:
   ```sh
   docker compose pull wol
   docker compose run --rm wol -wake 192.168.1.50:3389
   ```
   Erwartete Ausgabe: `magic packet … sent …`, dann `Gaming-PC is up after 14s`. Klappt das nicht, siehe [Fehlersuche](#fehlersuche).

4. **rdpgw anpassen** (in deiner bestehenden Compose-Datei bzw. `rdpgw.yaml`):
   ```yaml
   # docker-compose.yml, Dienst rdpgw
   volumes:
     - /pfad/zu/rdpgw-wake-on-lan/rdpgw-templates/index.html:/opt/rdpgw/templates/index.html:ro
   ```
   ```yaml
   # rdpgw.yaml, oder als Umgebungsvariable: RDPGW_SERVER__HOST_SELECTION: unsigned
   Server:
     HostSelection: unsigned
   ```
   Läuft rdpgw auf einem anderen Server als der wol-service, die `index.html` dorthin kopieren. Sie muss für alle lesbar sein (`chmod 644`). Vor dem Neustart prüfen, ob rdpgw sie lesen kann; die Ausgabe muss `1` sein:
   ```sh
   docker run --rm --entrypoint grep -v /pfad/zu/index.html:/tmp/index.html:ro bolkedebruin/rdpgw:latest -c /wol/ui/ /tmp/index.html
   ```

5. **wol-service starten:** Den Dienst `wol` aus [deploy/docker-compose.yml](deploy/docker-compose.yml) übernehmen und `docker compose up -d wol`.

6. **Reverse Proxy:** `/wol/*` an den wol-service weiterleiten, siehe unten. Prüfen mit `https://rdp.example.com/wol/healthz`, die Antwort muss `ok` sein.

7. **Fertig:** rdpgw-Seite neu laden. An der PC-Karte erscheint ein Status („Online“ / „Aus / Standby“).

## Docker-Image

```
ghcr.io/ventumphoenix/rdpgw-wake-on-lan
```

| Tag | Inhalt |
|---|---|
| `1` | neueste Version 1.x, empfohlen und Standard in [deploy/docker-compose.yml](deploy/docker-compose.yml) |
| `1.0` | nur Fehlerbehebungen für 1.0 |
| `1.0.0` | genau diese Version |
| `latest` | neueste Version, auch über Hauptversionen hinweg |

Plattformen: `linux/amd64`, `linux/arm64`, `linux/arm/v7` (z. B. Raspberry Pi). Der Container läuft nicht als root und braucht nur `network_mode: host` und die `wol.yaml`:

```yaml
services:
  wol:
    image: ghcr.io/ventumphoenix/rdpgw-wake-on-lan:1
    restart: unless-stopped
    network_mode: host
    volumes:
      - ./wol.yaml:/etc/wol-service/wol.yaml:ro
```

Alle Versionen stehen im [Changelog](CHANGELOG.md) und unter [Releases](https://github.com/VentumPhoenix/rdpgw-wake-on-lan/releases).

## PC vorbereiten und testen

**Einstellungen**
- **BIOS/UEFI:** „Wake on LAN“ bzw. „Power On by PCI-E“ an, „ErP“/„Deep Sleep“ aus.
- **Windows-Netzwerkadapter**, Reiter *Energieverwaltung*: „Gerät kann den Computer aus dem Ruhezustand aktivieren“ und „Nur Magic Packet …“ an. Reiter *Erweitert*: „Wake on Magic Packet“ an, falls vorhanden.
- **Windows-Schnellstart aus**, sonst klappt das Aufwecken nach dem Herunterfahren oft nicht.
- **LAN-Kabel.** WoL über WLAN funktioniert praktisch nie.
- **Feste IP** im Router vergeben, damit der Online-Check den PC immer findet.

In einer Eingabeaufforderung als Administrator:

```bat
:: Der Netzwerkadapter muss in dieser Liste stehen
powercfg /devicequery wake_armed

:: Schnellstart ausschalten
reg add "HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Power" /v HiberbootEnabled /t REG_DWORD /d 0 /f

:: Zeigt bei laufendem PC, ob das Magic Packet ankommt (beenden mit Strg+C)
pktmon filter add -t UDP -p 9
pktmon start -c -m rt
pktmon filter remove
```

Meldungen wie `Ablegen … transport endpoint was not found` sind bei `pktmon` normal, weil unter Windows kein Programm auf Port 9 lauscht. Ob die MAC-Adresse im Paket stimmt, zeigt diese Ausgabe nicht. Vergleiche sie mit `ipconfig /all`.

**Test**, am besten zu Hause und mit der Seite auf einem anderen Gerät:
1. PC in den Standby schicken, warten bis „Aus / Standby“ erscheint, dann „Nur aufwecken“.
2. Dasselbe nach dem Herunterfahren.
3. PC ausschalten und direkt auf „Verbinden“ klicken.

| Ergebnis | Ursache |
|---|---|
| Standby klappt nicht | Meist das BIOS |
| Nur Herunterfahren klappt nicht | Schnellstart noch an, oder „ErP“/„Deep Sleep“ im BIOS |
| PC startet, Seite meldet Zeitüberschreitung | `boot_timeout` erhöhen |

## Anmeldung

Der wol-service hat keinen eigenen Login. Er verlässt sich auf den von rdpgw:

**`auth.mode: rdpgw`** (für rdpgw mit OpenID Connect, z. B. Keycloak, Authentik, Authelia als OIDC-Provider)
Der wol-service reicht die Cookies des Browsers an `check_url` (rdpgw `/api/v1/user`) weiter. Nur bei `200` mit `authenticated: true` ist die Anfrage erlaubt. Ein erfolgreicher Check gilt 30 s (`cache_ttl`).

Eine Anmeldung an rdpgw gilt nur 2 Minuten. Bootet der PC länger, meldet sich die Seite über den Provider neu an und wartet danach von selbst weiter. Mit bestehender SSO-Sitzung geht das ohne Eingabe.

| rdpgw läuft … | `check_url` |
|---|---|
| mit eigenem TLS, Port auf dem Host veröffentlicht | `https://127.0.0.1:443/api/v1/user` plus `tls_server_name: rdp.example.com` |
| als Container ohne veröffentlichten Port | `https://rdp.example.com/api/v1/user`, also über den Reverse Proxy. Der Server muss die Domain selbst erreichen. |
| mit `tls: disable` hinter dem Proxy | `http://127.0.0.1:<port>/api/v1/user`. Der Port muss auf dem Host erreichbar sein, mindestens `127.0.0.1:<port>:<port>`. |

**`auth.mode: header`** (für rdpgw mit Header-Auth hinter einem Forward-Auth-Proxy)
Der Proxy muss **dieselbe Forward-Auth-Middleware auch auf `/wol/*`** anwenden. Der wol-service vertraut dem Header (`user_header`) nur von den Adressen in `trusted_proxies`.

## Reverse Proxy

Der Pfad `/wol/…` muss **unverändert** beim wol-service ankommen, also ohne Strip-Prefix.

Läuft der Proxy selbst als Container, erreicht er den wol-service im Host-Netz über `host.docker.internal`. Dazu beim Proxy-Container eintragen:

```yaml
extra_hosts:
  - "host.docker.internal:host-gateway"
```

Bei aktiver Host-Firewall (ufw, firewalld) muss Port 8081 aus dem Docker-Netz erlaubt sein.

**Caddy**
```caddyfile
rdp.example.com {
	handle /wol/* {
		reverse_proxy host.docker.internal:8081   # Caddy direkt auf dem Host: 127.0.0.1:8081
	}
	handle {
		# deine bisherige rdpgw-Konfiguration
	}
}
```

**Traefik** (File-Provider)
```yaml
http:
  routers:
    rdpgw-wol:
      rule: "Host(`rdp.example.com`) && PathPrefix(`/wol/`)"
      entryPoints: [websecure]
      service: rdpgw-wol
      tls: {}                      # wie beim rdpgw-Router, z. B. certResolver: le
      # middlewares: [authentik]   # nur bei auth.mode: header
  services:
    rdpgw-wol:
      loadBalancer:
        servers:
          - url: "http://host.docker.internal:8081"
```
Traefik bevorzugt die längere Regel, daher gewinnt `/wol/` gegen die `Host(...)`-Regel von rdpgw.

**nginx**
```nginx
location /wol/ {
    proxy_pass http://127.0.0.1:8081;   # ohne Pfad dahinter, damit /wol/ erhalten bleibt
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
}
```
**NPMplus**: im Proxy-Host von rdpgw unter *Benutzerdefinierte Pfade* einen Pfad anlegen: Pfad `/wol/`, Schema `http`, Host `127.0.0.1` (NPMplus mit `network_mode: host`) oder die LAN- bzw. VPN-IP des Servers, Port `8081`. Hinter dem Host darf kein `/` stehen, sonst wird `/wol/` abgeschnitten.

**[npmplus-docker-sync](https://github.com/VentumPhoenix/npmplus-docker-sync)**: denselben Pfad als Labels am rdpgw-Container anlegen. Die Labels des Hosts bleiben, wie sie sind:
```yaml
labels:
  npm.proxy.location.0.path: "/wol/"
  npm.proxy.location.0.forward_scheme: "http"
  npm.proxy.location.0.forward_host: "192.168.1.10"   # Server mit dem wol-service, so wie NPMplus ihn erreicht (LAN- oder VPN-IP)
  npm.proxy.location.0.forward_port: "8081"
```

In **Nginx Proxy Manager** geht das über *Custom Locations* des rdpgw-Proxy-Hosts: Location `/wol/` auf die Host-IP (z. B. `172.17.0.1`), Port `8081`. Danach `/wol/healthz` testen.

## Konfiguration

Vollständig kommentiert in [deploy/wol.yaml.example](deploy/wol.yaml.example).

| Schlüssel | Standard | Bedeutung |
|---|---|---|
| `listen` | `:8081` | Adresse des Dienstes im Host-Netz |
| `base_path` | `/wol` | URL-Präfix (bei Änderung auch `index.html` anpassen) |
| `probe_timeout` | `1s` | Timeout des TCP-Checks |
| `wake_cooldown` | `10s` | Mindestabstand zwischen Magic Packets je PC |
| `auth.mode` | `rdpgw` | `rdpgw`, `header` oder `none` (nur Tests) |
| `hosts[].rdp_host` | – | exakt wie in rdpgw `server.hosts` |
| `hosts[].mac` | – | MAC-Adresse des PCs |
| `hosts[].broadcast` | `255.255.255.255:9` | Ziel des Magic Packets; besser die Broadcast-Adresse des LANs |
| `hosts[].probe` | `rdp_host` | TCP-Adresse für den Online-Check, vom wol-service aus gesehen. Nötig, wenn er den Namen aus `rdp_host` nicht auflösen kann |
| `hosts[].boot_timeout` | `120s` | maximale Wartezeit in der Oberfläche |
| `hosts[].ready_delay` | `5s` | Wartezeit nach dem Öffnen von Port 3389. Erreicht rdpgw den PC über ein VPN, etwa `20s` |
| `hosts[].allowed_users` | alle | wer diesen PC aufwecken darf (Groß-/Kleinschreibung egal) |

Umgebungsvariablen: `WOL_CONFIG` (Pfad, Standard `/etc/wol-service/wol.yaml`), `WOL_LOG_LEVEL` (`debug`, `info`, …).

## Lokale Demo

Ganz ohne echten PC: Ein simulierter PC antwortet einige Sekunden nach seinem Magic Packet auf Port 3389.

```sh
docker compose -f dev/compose.yml up --build
```

Dann <http://localhost:8080> öffnen. Die Demo nutzt Header-Auth mit dem festen Benutzer „demo“ und läuft komplett im Docker-Bridge-Netz.

## API

| Route | Login | Beschreibung |
|---|---|---|
| `GET /wol/healthz` | nein | `ok` |
| `GET /wol/ui/wol.js`, `/wol/ui/wol.css` | nein | Browser-Erweiterung |
| `GET /wol/api/status[?host=<rdp_host>]` | ja | `{"hosts":[{"rdp_host","name","online","waking","waking_seconds","boot_timeout_seconds","ready_delay_seconds"}]}` |
| `POST /wol/api/wake` mit `{"host":"<rdp_host>"}` | ja | `200 online` (nichts gesendet), `202 sent`, `202 waking` (Cooldown) |

## Sicherheit

- Aufwecken lassen sich nur PCs aus `wol.yaml`. Der Browser schickt nie eine MAC-Adresse.
- Status und Aufwecken verlangen einen gültigen rdpgw-Login. Unbekannte und nicht erlaubte Hosts werden gleich beantwortet (`404`), damit nichts über das Heimnetz verraten wird.
- Schutz gegen Cross-Site-Requests: `POST /wake` lehnt `Sec-Fetch-Site` ≠ `same-origin` ab und verlangt JSON, was ohne CORS-Freigabe nicht seitenübergreifend geht.
- Pro PC geht höchstens alle 10 s ein Magic Packet raus.
- Im Modus `rdpgw` gehen die Cookies nur an `check_url`. Im Cache liegt nur ein SHA-256-Hash davon.

## Fehlersuche

| Symptom | Ursache / Lösung |
|---|---|
| Bunte Seite ohne PCs | Notfallseite von rdpgw: Es kann die `index.html` nicht lesen, das Log zeigt `Failed to load HTML template`. `chmod 644` auf die Datei, dann rdpgw neu starten. Bis dahin geht der Download direkt: `https://rdp.example.com/connect?host=<rdp_host>` |
| `/wol/healthz` lädt endlos (kein `502`) | Der Weg vom Reverse Proxy zum wol-service ist tot, z. B. Firewall oder VPN-Route. Auf dem Server des Proxys testen: `curl -m 5 http://<adresse>:8081/wol/healthz`. Steht der Proxy woanders und läuft auf dem Server mit dem wol-service ein VPN-Client (NetBird, Tailscale …), dessen VPN-IP eintragen statt der LAN-IP. |
| Kein Status an der Karte | Browser-Konsole auf `[wol]`-Meldungen prüfen. Liefert `/wol/ui/wol.js` die Datei, oder fängt der Proxy die Route nicht ab? `hostselection` noch `roundrobin`? `rdp_host` nicht exakt gleich dem Eintrag in rdpgw? |
| „Der Wake-on-LAN-Dienst ist nicht erreichbar“ / `502` | Proxy erreicht den wol-service nicht (`host.docker.internal`, Firewall, `listen`). Oder rdpgw ist unter `check_url` nicht erreichbar: Log `cannot check login` beachten. |
| Status bleibt leer, Log zeigt `401` | Login-Check schlägt fehl: `check_url` zeigt nicht auf rdpgw, oder bei `header` stimmen `trusted_proxies` bzw. die Forward-Auth auf `/wol/*` nicht. |
| PC wacht nicht auf | `docker compose run --rm wol -wake <rdp_host>` testen. `network_mode: host` gesetzt? Richtige `broadcast`-Adresse? WoL-Einstellungen am PC (siehe Voraussetzungen)? |
| PC wacht nur aus dem Standby auf | Windows-Schnellstart ausschalten, siehe [PC vorbereiten und testen](#pc-vorbereiten-und-testen). |
| PC ist an, Status sagt „Aus“ | Kennt der Server den Namen aus `rdp_host`? Einträge in `extra_hosts` von rdpgw gelten nur dort: `probe: <IP>:3389` setzen. Ist Port 3389 vom Server aus erreichbar? Test auf dem Server: `timeout 3 bash -c '</dev/tcp/<IP>/3389' && echo offen`. Bei einer VPN-IP können Zugriffsregeln des VPNs den Server aussperren, obwohl rdpgw den PC erreicht: LAN-IP als `probe` verwenden. Sonst Windows-Firewall prüfen, Remotedesktop aktiviert? |
| Timeout, obwohl der PC hochfährt | Kaltstart dauert länger: `boot_timeout` erhöhen (z. B. `180s`). |
| Container startet nicht: `read config` | `wol.yaml` ist für den Container-Benutzer nicht lesbar: `chmod 644 deploy/wol.yaml`. |

## Aktualisieren

**wol-service:** den Befehl der [Schnellinstallation](#schnellinstallation) noch einmal ausführen, oder im Ordner der Compose-Datei:
```sh
docker compose pull wol && docker compose up -d wol
```
Zurück auf eine ältere Version geht es mit einem festen Tag, z. B. `:1.0.0`. Welche Version läuft, zeigt `docker compose exec wol /wol-service -version`.

**`index.html`:** nur nötig, wenn das [Changelog](CHANGELOG.md) es sagt. Die passende Datei hängt an jedem [Release](https://github.com/VentumPhoenix/rdpgw-wake-on-lan/releases). Danach rdpgw neu starten.

**rdpgw:**

`app.js` und `style.css` kommen aus dem rdpgw-Image, Updates sind also einfach `docker compose pull`. Eigen ist nur `rdpgw-templates/index.html`. Nach einem Update mit der Upstream-Datei [`cmd/rdpgw/templates/index.html`](https://github.com/bolkedebruin/rdpgw/blob/master/cmd/rdpgw/templates/index.html) vergleichen und den mit `wake-on-lan` markierten Block übernehmen.

**Kein Volume auf `/opt/rdpgw` legen.** In diesem Ordner liegt das rdpgw-Programm selbst. Ein Volume hält dort die Version vom ersten Start fest, und neue Images haben keine Wirkung. Sitzungen (`SESSION_STORE: file`) liegen in `/tmp`.

Benennt rdpgw die Funktionen in `app.js` um, schaltet sich WoL von selbst ab (Warnung in der Browser-Konsole). Die Seite funktioniert dann wie ohne Erweiterung, bis `wol.js` angepasst ist.

## Entwicklung

```sh
cd wol-service
go test ./...
docker build -t rdpgw-wol:local .
```

Bei jedem Push auf `main` laufen Tests und ein Probe-Build ([ci.yml](.github/workflows/ci.yml)).

**Neue Version veröffentlichen:** in [CHANGELOG.md](CHANGELOG.md) einen Abschnitt `## [1.2.3] - JJJJ-MM-TT` anlegen, committen, dann:
```sh
git tag -a v1.2.3 -m v1.2.3
git push origin main v1.2.3
```
[release.yml](.github/workflows/release.yml) baut das Image, veröffentlicht es und legt das Release mit dem Text aus dem Changelog an. Tags mit Zusatz wie `v1.3.0-rc1` werden Vorabversionen und ändern `latest` nicht.

`rdpgw-templates/index.html` basiert auf der rdpgw-Vorlage ([Apache License 2.0](rdpgw-templates/LICENSE)).
