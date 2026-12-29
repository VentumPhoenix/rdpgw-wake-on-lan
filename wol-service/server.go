package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

//go:embed ui/wol.js ui/wol.css
var uiFiles embed.FS

type hostState struct {
	cfg HostConfig

	mu sync.Mutex
	// lastSent is when the last magic packet went out, for the cooldown.
	lastSent time.Time
	// wakeStarted is when the current wake attempt began; zero when none
	// is running. It is cleared once the host answers or boot_timeout passes.
	wakeStarted time.Time
}

func (h *hostState) allows(user string) bool {
	if len(h.cfg.AllowedUsers) == 0 {
		return true
	}
	for _, u := range h.cfg.AllowedUsers {
		if strings.EqualFold(u, user) {
			return true
		}
	}
	return false
}

type Server struct {
	basePath     string
	hosts        []*hostState
	byRDPHost    map[string]*hostState
	auth         Authenticator
	probeTimeout time.Duration
	cooldown     time.Duration
	log          *slog.Logger
	started      time.Time

	// Replaced in tests.
	sendWake func(mac net.HardwareAddr, addr string) error
	probe    func(ctx context.Context, addr string, timeout time.Duration) bool
	now      func() time.Time
}

func NewServer(cfg *Config, auth Authenticator, logger *slog.Logger) *Server {
	s := &Server{
		basePath:     cfg.BasePath,
		byRDPHost:    make(map[string]*hostState, len(cfg.Hosts)),
		auth:         auth,
		probeTimeout: cfg.ProbeTimeout,
		cooldown:     cfg.WakeCooldown,
		log:          logger,
		started:      time.Now(),
		sendWake:     SendMagicPacket,
		probe:        ProbeTCP,
		now:          time.Now,
	}
	for _, h := range cfg.Hosts {
		hs := &hostState{cfg: h}
		s.hosts = append(s.hosts, hs)
		s.byRDPHost[h.RDPHost] = hs
	}
	return s
}

func (s *Server) Handler() http.Handler {
	b := s.basePath
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+b+"/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET "+b+"/ui/wol.js", s.serveUIFile("ui/wol.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET "+b+"/ui/wol.css", s.serveUIFile("ui/wol.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET "+b+"/api/status", s.requireAuth(s.handleStatus))
	mux.HandleFunc("POST "+b+"/api/wake", s.requireAuth(s.handleWake))
	return withSecurityHeaders(mux)
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// serveUIFile serves a file of the browser extension. These files hold no
// secrets and are served without a login, like rdpgw's own app.js.
func (s *Server) serveUIFile(name, contentType string) http.HandlerFunc {
	data, err := uiFiles.ReadFile(name)
	if err != nil {
		panic(err) // embedded at build time; cannot happen
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, name, s.started, bytes.NewReader(data))
	}
}

type authedHandler func(w http.ResponseWriter, r *http.Request, user string)

func (s *Server) requireAuth(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := s.auth.Authenticate(r)
		switch {
		case errors.Is(err, ErrUnauthenticated):
			writeError(w, http.StatusUnauthorized, "not authenticated")
			return
		case err != nil:
			s.log.Error("cannot check login", "err", err)
			writeError(w, http.StatusBadGateway, "login cannot be checked")
			return
		}
		next(w, r, user)
	}
}

type hostStatus struct {
	RDPHost            string `json:"rdp_host"`
	Name               string `json:"name"`
	Online             bool   `json:"online"`
	Waking             bool   `json:"waking"`
	WakingSeconds      int    `json:"waking_seconds,omitempty"`
	BootTimeoutSeconds int    `json:"boot_timeout_seconds"`
	ReadyDelaySeconds  int    `json:"ready_delay_seconds"`
}

// handleStatus reports, for each host the user may wake, whether it is up.
// With ?host= it reports only that host.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request, user string) {
	var hosts []*hostState
	if want := r.URL.Query().Get("host"); want != "" {
		h, ok := s.byRDPHost[want]
		if !ok || !h.allows(user) {
			writeError(w, http.StatusNotFound, "unknown host")
			return
		}
		hosts = []*hostState{h}
	} else {
		for _, h := range s.hosts {
			if h.allows(user) {
				hosts = append(hosts, h)
			}
		}
	}

	result := make([]hostStatus, len(hosts))
	var wg sync.WaitGroup
	for i, h := range hosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result[i] = s.status(r.Context(), h)
		}()
	}
	wg.Wait()

	writeJSON(w, http.StatusOK, map[string]any{"hosts": result})
}

func (s *Server) status(ctx context.Context, h *hostState) hostStatus {
	online := s.probe(ctx, h.cfg.probeAddr, s.probeTimeout)
	st := hostStatus{
		RDPHost:            h.cfg.RDPHost,
		Name:               h.cfg.Name,
		Online:             online,
		BootTimeoutSeconds: int(h.cfg.BootTimeout / time.Second),
		ReadyDelaySeconds:  int(h.cfg.ReadyDelay / time.Second),
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.wakeStarted.IsZero() {
		return st
	}
	elapsed := s.now().Sub(h.wakeStarted)
	if online || elapsed >= h.cfg.BootTimeout {
		h.wakeStarted = time.Time{}
		return st
	}
	st.Waking = true
	st.WakingSeconds = int(elapsed / time.Second)
	return st
}

// handleWake sends the magic packet to a host that is down. Answers:
// 200 online (nothing sent), 202 sent, 202 waking (sent within the cooldown).
func (s *Server) handleWake(w http.ResponseWriter, r *http.Request, user string) {
	// A cross-site page must not be able to wake hosts with the user's
	// cookie. Browsers mark cross-site requests with Sec-Fetch-Site, and a
	// JSON body cannot be sent cross-site without a CORS preflight, which
	// this service never allows.
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		writeError(w, http.StatusForbidden, "cross-site request refused")
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return
	}
	var body struct {
		Host string `json:"host"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	h, ok := s.byRDPHost[body.Host]
	if !ok || !h.allows(user) {
		writeError(w, http.StatusNotFound, "unknown host")
		return
	}

	if s.probe(r.Context(), h.cfg.probeAddr, s.probeTimeout) {
		h.mu.Lock()
		h.wakeStarted = time.Time{}
		h.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"status": "online"})
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	now := s.now()
	if !h.lastSent.IsZero() && now.Sub(h.lastSent) < s.cooldown {
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "waking"})
		return
	}
	if err := s.sendWake(h.cfg.mac, h.cfg.broadcastAdr); err != nil {
		s.log.Error("cannot send magic packet", "host", h.cfg.RDPHost, "user", user, "err", err)
		writeError(w, http.StatusBadGateway, "sending the magic packet failed")
		return
	}
	h.lastSent = now
	if h.wakeStarted.IsZero() || now.Sub(h.wakeStarted) >= h.cfg.BootTimeout {
		h.wakeStarted = now
	}
	s.log.Info("magic packet sent", "host", h.cfg.RDPHost, "mac", h.cfg.mac.String(),
		"broadcast", h.cfg.broadcastAdr, "user", user)
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "sent"})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
