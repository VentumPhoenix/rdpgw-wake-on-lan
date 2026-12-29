package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// userAuth logs in as the user named in the X-Test-User header.
type userAuth struct{}

func (userAuth) Authenticate(r *http.Request) (string, error) {
	if u := r.Header.Get("X-Test-User"); u != "" {
		return u, nil
	}
	return "", ErrUnauthenticated
}

type testEnv struct {
	srv     *Server
	handler http.Handler
	now     time.Time

	mu     sync.Mutex
	online map[string]bool // probe address -> up
	sent   []string        // "mac@broadcast" per magic packet
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	cfg, err := ParseConfig([]byte(`
auth: {mode: none}
wake_cooldown: 10s
hosts:
  - name: Gaming-PC
    rdp_host: 192.168.1.50:3389
    mac: "aa:bb:cc:dd:ee:ff"
    broadcast: 192.168.1.255
    boot_timeout: 60s
  - rdp_host: office-pc:3389
    mac: "aa:bb:cc:dd:ee:00"
    allowed_users: [Alice]
`))
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{now: time.Unix(1_700_000_000, 0), online: map[string]bool{}}
	env.srv = NewServer(cfg, userAuth{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	env.srv.now = func() time.Time {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.now
	}
	env.srv.probe = func(_ context.Context, addr string, _ time.Duration) bool {
		env.mu.Lock()
		defer env.mu.Unlock()
		return env.online[addr]
	}
	env.srv.sendWake = func(mac net.HardwareAddr, addr string) error {
		env.mu.Lock()
		defer env.mu.Unlock()
		env.sent = append(env.sent, mac.String()+"@"+addr)
		return nil
	}
	env.handler = env.srv.Handler()
	return env
}

func (e *testEnv) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	e.mu.Unlock()
}

func (e *testEnv) setOnline(addr string, up bool) {
	e.mu.Lock()
	e.online[addr] = up
	e.mu.Unlock()
}

func (e *testEnv) sentCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.sent)
}

func (e *testEnv) do(method, path, user, body string, headers ...string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if user != "" {
		r.Header.Set("X-Test-User", user)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	return w
}

func decodeStatus(t *testing.T, w *httptest.ResponseRecorder) []hostStatus {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status code %d: %s", w.Code, w.Body)
	}
	var body struct {
		Hosts []hostStatus `json:"hosts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Hosts
}

func TestStatusRequiresLogin(t *testing.T) {
	env := newTestEnv(t)
	if w := env.do("GET", "/wol/api/status", "", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("status without login: %d", w.Code)
	}
	if w := env.do("POST", "/wol/api/wake", "", `{"host":"192.168.1.50:3389"}`); w.Code != http.StatusUnauthorized {
		t.Errorf("wake without login: %d", w.Code)
	}
	if env.sentCount() != 0 {
		t.Error("magic packet sent without login")
	}
}

func TestStatusFiltersByUser(t *testing.T) {
	env := newTestEnv(t)
	env.setOnline("192.168.1.50:3389", true)

	hosts := decodeStatus(t, env.do("GET", "/wol/api/status", "bob", ""))
	if len(hosts) != 1 || hosts[0].RDPHost != "192.168.1.50:3389" || hosts[0].Name != "Gaming-PC" || !hosts[0].Online {
		t.Errorf("bob sees %+v", hosts)
	}
	if hosts[0].BootTimeoutSeconds != 60 || hosts[0].ReadyDelaySeconds != 5 {
		t.Errorf("timeouts %+v", hosts[0])
	}

	// allowed_users matches case-insensitively.
	if hosts := decodeStatus(t, env.do("GET", "/wol/api/status", "alice", "")); len(hosts) != 2 {
		t.Errorf("alice sees %d hosts, want 2", len(hosts))
	}

	if w := env.do("GET", "/wol/api/status?host=office-pc:3389", "bob", ""); w.Code != http.StatusNotFound {
		t.Errorf("bob asking for office-pc: %d", w.Code)
	}
	hosts = decodeStatus(t, env.do("GET", "/wol/api/status?host=office-pc:3389", "alice", ""))
	if len(hosts) != 1 || hosts[0].RDPHost != "office-pc:3389" || hosts[0].Online {
		t.Errorf("single host status %+v", hosts)
	}
}

func TestWakeFlow(t *testing.T) {
	env := newTestEnv(t)
	const host = "192.168.1.50:3389"
	wake := func() *httptest.ResponseRecorder {
		return env.do("POST", "/wol/api/wake", "bob", `{"host":"`+host+`"}`, "Sec-Fetch-Site", "same-origin")
	}

	w := wake()
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"sent"`) {
		t.Fatalf("first wake: %d %s", w.Code, w.Body)
	}
	if env.sent[0] != "aa:bb:cc:dd:ee:ff@192.168.1.255:9" {
		t.Errorf("sent %v", env.sent)
	}

	// Within the cooldown nothing is sent again.
	env.advance(5 * time.Second)
	if w := wake(); w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"waking"`) {
		t.Errorf("wake in cooldown: %d %s", w.Code, w.Body)
	}
	if env.sentCount() != 1 {
		t.Errorf("sent %d packets, want 1", env.sentCount())
	}

	hosts := decodeStatus(t, env.do("GET", "/wol/api/status?host="+host, "bob", ""))
	if !hosts[0].Waking || hosts[0].WakingSeconds != 5 {
		t.Errorf("status while waking: %+v", hosts[0])
	}

	// After the cooldown the packet is sent again; the attempt keeps its start.
	env.advance(6 * time.Second)
	if w := wake(); !strings.Contains(w.Body.String(), `"sent"`) {
		t.Errorf("wake after cooldown: %s", w.Body)
	}
	hosts = decodeStatus(t, env.do("GET", "/wol/api/status?host="+host, "bob", ""))
	if hosts[0].WakingSeconds != 11 {
		t.Errorf("waking_seconds = %d, want 11", hosts[0].WakingSeconds)
	}

	// Host is up: no packet, attempt ends.
	env.setOnline(host, true)
	before := env.sentCount()
	if w := wake(); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"online"`) {
		t.Errorf("wake while online: %d %s", w.Code, w.Body)
	}
	if env.sentCount() != before {
		t.Error("magic packet sent to a host that is up")
	}
	hosts = decodeStatus(t, env.do("GET", "/wol/api/status?host="+host, "bob", ""))
	if !hosts[0].Online || hosts[0].Waking {
		t.Errorf("status once up: %+v", hosts[0])
	}
}

func TestWakingEndsAfterBootTimeout(t *testing.T) {
	env := newTestEnv(t)
	const host = "192.168.1.50:3389"
	env.do("POST", "/wol/api/wake", "bob", `{"host":"`+host+`"}`)
	env.advance(61 * time.Second)
	hosts := decodeStatus(t, env.do("GET", "/wol/api/status?host="+host, "bob", ""))
	if hosts[0].Waking {
		t.Errorf("still waking after boot_timeout: %+v", hosts[0])
	}
}

func TestWakeRejects(t *testing.T) {
	env := newTestEnv(t)
	tests := map[string]struct {
		user, body string
		headers    []string
		want       int
	}{
		"cross-site":       {"bob", `{"host":"192.168.1.50:3389"}`, []string{"Sec-Fetch-Site", "cross-site"}, http.StatusForbidden},
		"same-site":        {"bob", `{"host":"192.168.1.50:3389"}`, []string{"Sec-Fetch-Site", "same-site"}, http.StatusForbidden},
		"form post":        {"bob", `{"host":"192.168.1.50:3389"}`, []string{"Content-Type", "application/x-www-form-urlencoded"}, http.StatusUnsupportedMediaType},
		"bad json":         {"bob", `{"host":`, nil, http.StatusBadRequest},
		"unknown host":     {"bob", `{"host":"10.0.0.1:3389"}`, nil, http.StatusNotFound},
		"host not allowed": {"bob", `{"host":"office-pc:3389"}`, nil, http.StatusNotFound},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			w := env.do("POST", "/wol/api/wake", tc.user, tc.body, tc.headers...)
			if w.Code != tc.want {
				t.Errorf("code %d, want %d: %s", w.Code, tc.want, w.Body)
			}
		})
	}
	if env.sentCount() != 0 {
		t.Errorf("rejected requests sent %d packets", env.sentCount())
	}
}

func TestUIFilesAndHealth(t *testing.T) {
	env := newTestEnv(t)
	for path, ct := range map[string]string{
		"/wol/ui/wol.js":  "text/javascript",
		"/wol/ui/wol.css": "text/css",
		"/wol/healthz":    "text/plain",
	} {
		w := env.do("GET", path, "", "")
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), ct) {
			t.Errorf("%s: %d %q", path, w.Code, w.Header().Get("Content-Type"))
		}
	}
	if w := env.do("GET", "/wol/ui/", "", ""); w.Code != http.StatusNotFound {
		t.Errorf("directory listing: %d", w.Code)
	}
	if w := env.do("GET", "/wol/api/wake", "bob", ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET wake: %d", w.Code)
	}
}
