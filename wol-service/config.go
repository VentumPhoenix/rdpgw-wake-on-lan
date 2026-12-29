package main

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const (
	AuthModeRdpgw  = "rdpgw"
	AuthModeHeader = "header"
	AuthModeNone   = "none"

	defaultListen       = ":8081"
	defaultBasePath     = "/wol"
	defaultProbeTimeout = time.Second
	defaultWakeCooldown = 10 * time.Second
	defaultAuthCacheTTL = 30 * time.Second
	defaultAuthTimeout  = 5 * time.Second
	defaultBroadcast    = "255.255.255.255"
	defaultWolPort      = "9"
	defaultRDPPort      = "3389"
	defaultBootTimeout  = 120 * time.Second
	defaultReadyDelay   = 5 * time.Second
)

type Config struct {
	// Listen is the address the HTTP server binds to.
	Listen string `yaml:"listen"`
	// BasePath is the URL prefix all routes live under. The reverse proxy
	// forwards this prefix unchanged.
	BasePath string `yaml:"base_path"`
	// ProbeTimeout bounds the TCP check that decides whether a host is up.
	ProbeTimeout time.Duration `yaml:"probe_timeout"`
	// WakeCooldown is the minimum time between two magic packets for the
	// same host.
	WakeCooldown time.Duration `yaml:"wake_cooldown"`
	Auth         AuthConfig    `yaml:"auth"`
	Hosts        []HostConfig  `yaml:"hosts"`
}

type AuthConfig struct {
	Mode string `yaml:"mode"`

	// Mode rdpgw: the browser's cookies are forwarded to rdpgw's
	// /api/v1/user, which answers 200 only for a logged-in session.
	CheckURL           string        `yaml:"check_url"`
	TLSServerName      string        `yaml:"tls_server_name"`
	InsecureSkipVerify bool          `yaml:"insecure_skip_verify"`
	CacheTTL           time.Duration `yaml:"cache_ttl"`
	Timeout            time.Duration `yaml:"timeout"`

	// Mode header: a reverse proxy with forward auth sets UserHeader.
	// Requests are only trusted when they come from TrustedProxies.
	UserHeader     string   `yaml:"user_header"`
	TrustedProxies []string `yaml:"trusted_proxies"`
}

type HostConfig struct {
	// Name is shown in the web interface. Defaults to RDPHost.
	Name string `yaml:"name"`
	// RDPHost must match the entry in rdpgw's server.hosts exactly: it is
	// how the web interface finds the host.
	RDPHost string `yaml:"rdp_host"`
	MAC     string `yaml:"mac"`
	// Broadcast is where the magic packet goes, host[:port]. Default
	// 255.255.255.255:9; the directed broadcast of the LAN (for example
	// 192.168.1.255) is more reliable on hosts with several interfaces.
	Broadcast string `yaml:"broadcast"`
	// Probe is the TCP address checked to see if the host is up. Defaults
	// to RDPHost, with port 3389 if RDPHost has none.
	Probe        string        `yaml:"probe"`
	BootTimeout  time.Duration `yaml:"boot_timeout"`
	ReadyDelay   time.Duration `yaml:"ready_delay"`
	AllowedUsers []string      `yaml:"allowed_users"`

	mac          net.HardwareAddr
	broadcastAdr string
	probeAddr    string
}

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	return ParseConfig(data)
}

func ParseConfig(data []byte) (*Config, error) {
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.normalize(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return &cfg, nil
}

func (c *Config) normalize() error {
	if c.Listen == "" {
		c.Listen = defaultListen
	}
	if c.BasePath == "" {
		c.BasePath = defaultBasePath
	}
	c.BasePath = "/" + strings.Trim(c.BasePath, "/")
	if c.BasePath == "/" {
		return errors.New("base_path must not be the root path")
	}
	if c.ProbeTimeout <= 0 {
		c.ProbeTimeout = defaultProbeTimeout
	}
	if c.WakeCooldown <= 0 {
		c.WakeCooldown = defaultWakeCooldown
	}
	if err := c.Auth.normalize(); err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if len(c.Hosts) == 0 {
		return errors.New("hosts: at least one host is required")
	}
	seen := make(map[string]bool, len(c.Hosts))
	for i := range c.Hosts {
		h := &c.Hosts[i]
		if err := h.normalize(); err != nil {
			return fmt.Errorf("hosts[%d]: %w", i, err)
		}
		if seen[h.RDPHost] {
			return fmt.Errorf("hosts[%d]: rdp_host %q is listed twice", i, h.RDPHost)
		}
		seen[h.RDPHost] = true
	}
	return nil
}

func (a *AuthConfig) normalize() error {
	if a.Mode == "" {
		a.Mode = AuthModeRdpgw
	}
	if a.CacheTTL < 0 {
		a.CacheTTL = 0
	} else if a.CacheTTL == 0 {
		a.CacheTTL = defaultAuthCacheTTL
	}
	if a.Timeout <= 0 {
		a.Timeout = defaultAuthTimeout
	}
	switch a.Mode {
	case AuthModeRdpgw:
		u, err := url.Parse(a.CheckURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("check_url must be an http(s) URL such as https://127.0.0.1:443/api/v1/user, got %q", a.CheckURL)
		}
	case AuthModeHeader:
		if a.UserHeader == "" {
			return errors.New("user_header is required for mode header")
		}
		if len(a.TrustedProxies) == 0 {
			return errors.New("trusted_proxies is required for mode header: without it anyone could send the user header")
		}
		if _, err := parseCIDRs(a.TrustedProxies); err != nil {
			return err
		}
	case AuthModeNone:
	default:
		return fmt.Errorf("unknown mode %q (rdpgw, header or none)", a.Mode)
	}
	return nil
}

func (h *HostConfig) normalize() error {
	h.RDPHost = strings.TrimSpace(h.RDPHost)
	if h.RDPHost == "" {
		return errors.New("rdp_host is required")
	}
	if h.Name == "" {
		h.Name = h.RDPHost
	}

	mac, err := net.ParseMAC(strings.TrimSpace(h.MAC))
	if err != nil {
		return fmt.Errorf("mac %q: %w", h.MAC, err)
	}
	if len(mac) != 6 {
		return fmt.Errorf("mac %q: Wake-on-LAN needs a 48-bit MAC address", h.MAC)
	}
	h.mac = mac

	broadcast := h.Broadcast
	if broadcast == "" {
		broadcast = defaultBroadcast
	}
	if h.broadcastAdr, err = withDefaultPort(broadcast, defaultWolPort); err != nil {
		return fmt.Errorf("broadcast: %w", err)
	}

	probe := h.Probe
	if probe == "" {
		probe = h.RDPHost
	}
	if h.probeAddr, err = withDefaultPort(probe, defaultRDPPort); err != nil {
		return fmt.Errorf("probe: %w", err)
	}

	if h.BootTimeout <= 0 {
		h.BootTimeout = defaultBootTimeout
	}
	if h.ReadyDelay < 0 {
		h.ReadyDelay = 0
	} else if h.ReadyDelay == 0 {
		h.ReadyDelay = defaultReadyDelay
	}
	return nil
}

// withDefaultPort returns addr as host:port, adding port when addr has none.
func withDefaultPort(addr, port string) (string, error) {
	addr = strings.TrimSpace(addr)
	host, p, err := net.SplitHostPort(addr)
	if err != nil {
		host = strings.TrimSuffix(strings.TrimPrefix(addr, "["), "]")
		p = port
	}
	if host == "" {
		return "", fmt.Errorf("%q has no host", addr)
	}
	if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("%q has an invalid port", addr)
	}
	return net.JoinHostPort(host, p), nil
}

// parseCIDRs accepts CIDRs and single IP addresses.
func parseCIDRs(values []string) ([]*net.IPNet, error) {
	nets := make([]*net.IPNet, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if !strings.Contains(v, "/") {
			ip := net.ParseIP(v)
			if ip == nil {
				return nil, fmt.Errorf("trusted_proxies: %q is neither an IP nor a CIDR", v)
			}
			bits := 128
			if ip.To4() != nil {
				ip, bits = ip.To4(), 32
			}
			nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		_, n, err := net.ParseCIDR(v)
		if err != nil {
			return nil, fmt.Errorf("trusted_proxies: %w", err)
		}
		nets = append(nets, n)
	}
	return nets, nil
}
