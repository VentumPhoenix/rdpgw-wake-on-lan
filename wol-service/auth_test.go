package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// fakeRdpgw imitates rdpgw's /api/v1/user: the cookie "session=good"
// belongs to user alice; anything else is redirected to the login.
func fakeRdpgw(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/v1/user" {
			http.NotFound(w, r)
			return
		}
		c, err := r.Cookie("session")
		switch {
		case err == nil && c.Value == "good":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"username":"alice","authenticated":true}`))
		case err == nil && c.Value == "html":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<html>login</html>`))
		case err == nil && c.Value == "broken":
			http.Error(w, "boom", http.StatusInternalServerError)
		default:
			http.Redirect(w, r, "https://idp.example/auth", http.StatusFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newTestRdpgwAuth(url string, ttl time.Duration) *rdpgwAuth {
	return newRdpgwAuth(AuthConfig{Mode: AuthModeRdpgw, CheckURL: url + "/api/v1/user", CacheTTL: ttl, Timeout: 2 * time.Second})
}

func requestWithCookie(cookie string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/wol/api/status", nil)
	if cookie != "" {
		r.Header.Set("Cookie", cookie)
	}
	return r
}

func TestRdpgwAuth(t *testing.T) {
	var calls atomic.Int32
	srv := fakeRdpgw(t, &calls)
	a := newTestRdpgwAuth(srv.URL, 0)

	user, err := a.Authenticate(requestWithCookie("other=1; session=good"))
	if err != nil || user != "alice" {
		t.Fatalf("good session: user=%q err=%v", user, err)
	}

	for _, cookie := range []string{"session=bad", "session=html"} {
		if _, err := a.Authenticate(requestWithCookie(cookie)); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: err = %v, want ErrUnauthenticated", cookie, err)
		}
	}

	_, err = a.Authenticate(requestWithCookie("session=broken"))
	if err == nil || errors.Is(err, ErrUnauthenticated) {
		t.Errorf("rdpgw error: err = %v, want a backend error", err)
	}

	before := calls.Load()
	if _, err := a.Authenticate(requestWithCookie("")); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("no cookie: err = %v", err)
	}
	if calls.Load() != before {
		t.Error("a request without cookies must not reach rdpgw")
	}
}

func TestRdpgwAuthCache(t *testing.T) {
	var calls atomic.Int32
	srv := fakeRdpgw(t, &calls)
	a := newTestRdpgwAuth(srv.URL, time.Minute)
	now := time.Now()
	a.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		if _, err := a.Authenticate(requestWithCookie("session=good")); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("rdpgw called %d times, want 1 (cached)", calls.Load())
	}

	// Failures are not cached.
	a.Authenticate(requestWithCookie("session=bad"))
	a.Authenticate(requestWithCookie("session=bad"))
	if calls.Load() != 3 {
		t.Errorf("rdpgw called %d times, want 3", calls.Load())
	}

	now = now.Add(2 * time.Minute)
	a.Authenticate(requestWithCookie("session=good"))
	if calls.Load() != 4 {
		t.Errorf("expired entry not checked again: %d calls", calls.Load())
	}
}

func TestRdpgwAuthUnreachable(t *testing.T) {
	a := newTestRdpgwAuth("http://127.0.0.1:1", 0)
	_, err := a.Authenticate(requestWithCookie("session=good"))
	if err == nil || errors.Is(err, ErrUnauthenticated) {
		t.Errorf("err = %v, want a backend error", err)
	}
}

func TestHeaderAuth(t *testing.T) {
	nets, _ := parseCIDRs([]string{"172.16.0.0/12", "10.0.0.5"})
	a := &headerAuth{header: "X-Forwarded-User", trusted: nets}

	tests := []struct {
		remote, user string
		want         string
		ok           bool
	}{
		{"172.18.0.4:5000", "bob", "bob", true},
		{"10.0.0.5:5000", "bob", "bob", true},
		{"[::ffff:172.18.0.4]:5000", "bob", "bob", true},
		{"172.18.0.4:5000", "", "", false},
		{"192.168.1.20:5000", "bob", "", false},
		{"10.0.0.6:5000", "bob", "", false},
	}
	for _, tc := range tests {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = tc.remote
		if tc.user != "" {
			r.Header.Set("X-Forwarded-User", tc.user)
		}
		user, err := a.Authenticate(r)
		if tc.ok && (err != nil || user != tc.want) {
			t.Errorf("%s %q: user=%q err=%v", tc.remote, tc.user, user, err)
		}
		if !tc.ok && !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s %q: err=%v, want ErrUnauthenticated", tc.remote, tc.user, err)
		}
	}
}
