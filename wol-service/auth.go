package main

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrUnauthenticated means the request has no valid login. Any other error
// from Authenticate means the login could not be checked.
var ErrUnauthenticated = errors.New("not authenticated")

type Authenticator interface {
	// Authenticate returns the user name of the request's login.
	Authenticate(r *http.Request) (string, error)
}

func NewAuthenticator(c AuthConfig) (Authenticator, error) {
	switch c.Mode {
	case AuthModeRdpgw:
		return newRdpgwAuth(c), nil
	case AuthModeHeader:
		nets, err := parseCIDRs(c.TrustedProxies)
		if err != nil {
			return nil, err
		}
		return &headerAuth{header: c.UserHeader, trusted: nets}, nil
	case AuthModeNone:
		return noAuth{}, nil
	}
	return nil, fmt.Errorf("unknown auth mode %q", c.Mode)
}

// rdpgwAuth asks rdpgw whether the browser's session is logged in, by
// forwarding the request's cookies to rdpgw's /api/v1/user. This reuses
// whatever login rdpgw has (OpenID Connect) without a second one here.
type rdpgwAuth struct {
	checkURL string
	client   *http.Client
	ttl      time.Duration
	now      func() time.Time

	mu    sync.Mutex
	cache map[[sha256.Size]byte]authCacheEntry
}

type authCacheEntry struct {
	user    string
	expires time.Time
}

const maxAuthCacheEntries = 1024

func newRdpgwAuth(c AuthConfig) *rdpgwAuth {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.TLSClientConfig = &tls.Config{
		ServerName:         c.TLSServerName,
		InsecureSkipVerify: c.InsecureSkipVerify, //nolint:gosec // opt-in, for rdpgw on loopback with a self-signed cert
	}
	return &rdpgwAuth{
		checkURL: c.CheckURL,
		client: &http.Client{
			Transport: transport,
			Timeout:   c.Timeout,
			// rdpgw redirects to the identity provider when the session is
			// not logged in; that redirect is the answer, not a page to follow.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		ttl:   c.CacheTTL,
		now:   time.Now,
		cache: make(map[[sha256.Size]byte]authCacheEntry),
	}
}

func (a *rdpgwAuth) Authenticate(r *http.Request) (string, error) {
	cookie := strings.Join(r.Header.Values("Cookie"), "; ")
	if cookie == "" {
		return "", ErrUnauthenticated
	}

	key := sha256.Sum256([]byte(cookie))
	if user, ok := a.cached(key); ok {
		return user, nil
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, a.checkURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Accept", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("ask rdpgw: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden,
		resp.StatusCode >= 300 && resp.StatusCode < 400:
		return "", ErrUnauthenticated
	default:
		return "", fmt.Errorf("rdpgw answered %s", resp.Status)
	}

	// A login page instead of JSON also means "not logged in".
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != "application/json" {
		return "", ErrUnauthenticated
	}
	var info struct {
		Username      string `json:"username"`
		Authenticated bool   `json:"authenticated"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&info); err != nil {
		return "", fmt.Errorf("decode rdpgw answer: %w", err)
	}
	if !info.Authenticated || info.Username == "" {
		return "", ErrUnauthenticated
	}

	a.store(key, info.Username)
	return info.Username, nil
}

func (a *rdpgwAuth) cached(key [sha256.Size]byte) (string, bool) {
	if a.ttl <= 0 {
		return "", false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.cache[key]
	if !ok || !a.now().Before(e.expires) {
		return "", false
	}
	return e.user, true
}

func (a *rdpgwAuth) store(key [sha256.Size]byte, user string) {
	if a.ttl <= 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if len(a.cache) >= maxAuthCacheEntries {
		for k, e := range a.cache {
			if !now.Before(e.expires) {
				delete(a.cache, k)
			}
		}
		if len(a.cache) >= maxAuthCacheEntries {
			clear(a.cache)
		}
	}
	a.cache[key] = authCacheEntry{user: user, expires: now.Add(a.ttl)}
}

// headerAuth trusts a user header set by a reverse proxy with forward auth,
// but only on requests that come from one of the trusted proxies.
type headerAuth struct {
	header  string
	trusted []*net.IPNet
}

func (a *headerAuth) Authenticate(r *http.Request) (string, error) {
	if !ipInNets(remoteIP(r), a.trusted) {
		return "", ErrUnauthenticated
	}
	user := strings.TrimSpace(r.Header.Get(a.header))
	if user == "" {
		return "", ErrUnauthenticated
	}
	return user, nil
}

// noAuth accepts every request. For local testing only.
type noAuth struct{}

func (noAuth) Authenticate(*http.Request) (string, error) { return "anonymous", nil }

func remoteIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(host)
}

func ipInNets(ip net.IP, nets []*net.IPNet) bool {
	if ip == nil {
		return false
	}
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
