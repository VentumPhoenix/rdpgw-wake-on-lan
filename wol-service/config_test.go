package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseConfigDefaults(t *testing.T) {
	cfg, err := ParseConfig([]byte(`
auth:
  check_url: https://127.0.0.1:443/api/v1/user
hosts:
  - rdp_host: pc.lan
    mac: aa-bb-cc-dd-ee-ff
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":8081" || cfg.BasePath != "/wol" || cfg.Auth.Mode != AuthModeRdpgw {
		t.Errorf("defaults not applied: %+v", cfg)
	}
	if cfg.ProbeTimeout != time.Second || cfg.WakeCooldown != 10*time.Second || cfg.Auth.CacheTTL != 30*time.Second {
		t.Errorf("duration defaults not applied: %+v", cfg)
	}
	h := cfg.Hosts[0]
	if h.Name != "pc.lan" {
		t.Errorf("name = %q, want rdp_host", h.Name)
	}
	if h.mac.String() != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("mac = %s", h.mac)
	}
	if h.broadcastAdr != "255.255.255.255:9" {
		t.Errorf("broadcast = %s", h.broadcastAdr)
	}
	if h.probeAddr != "pc.lan:3389" {
		t.Errorf("probe = %s", h.probeAddr)
	}
	if h.BootTimeout != 120*time.Second || h.ReadyDelay != 5*time.Second {
		t.Errorf("host durations: %+v", h)
	}
}

func TestParseConfigExplicitValues(t *testing.T) {
	cfg, err := ParseConfig([]byte(`
listen: 127.0.0.1:9000
base_path: /tools/wol/
auth:
  mode: header
  user_header: X-Forwarded-User
  trusted_proxies: [172.16.0.0/12, 10.0.0.5]
hosts:
  - name: Gaming-PC
    rdp_host: 192.168.1.50:3390
    mac: AA:BB:CC:DD:EE:FF
    broadcast: 192.168.1.255
    probe: "[fe80::1]"
    boot_timeout: 3m
    ready_delay: 2s
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BasePath != "/tools/wol" {
		t.Errorf("base_path = %q", cfg.BasePath)
	}
	h := cfg.Hosts[0]
	if h.broadcastAdr != "192.168.1.255:9" {
		t.Errorf("broadcast = %s", h.broadcastAdr)
	}
	if h.probeAddr != "[fe80::1]:3389" {
		t.Errorf("probe = %s", h.probeAddr)
	}
	if h.BootTimeout != 3*time.Minute || h.ReadyDelay != 2*time.Second {
		t.Errorf("durations = %v %v", h.BootTimeout, h.ReadyDelay)
	}
}

func TestParseConfigProbeDefaultsToRDPHostPort(t *testing.T) {
	cfg, err := ParseConfig([]byte(`
auth: {mode: none}
hosts:
  - {rdp_host: "192.168.1.50:3390", mac: "aa:bb:cc:dd:ee:ff"}
`))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Hosts[0].probeAddr; got != "192.168.1.50:3390" {
		t.Errorf("probe = %s, want the rdp_host port", got)
	}
}

// The configs shipped in the repository must stay valid. They are not in
// the Docker build context, so the test skips there.
func TestShippedConfigsParse(t *testing.T) {
	for _, path := range []string{"../deploy/wol.yaml.example", "../dev/wol.yaml"} {
		if _, err := os.Stat(path); err != nil {
			t.Skipf("%s not available: %v", path, err)
		}
		if _, err := LoadConfig(path); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestParseConfigErrors(t *testing.T) {
	const host = "\nhosts:\n  - {rdp_host: pc.lan, mac: \"aa:bb:cc:dd:ee:ff\"}\n"
	tests := map[string]struct {
		yaml string
		want string
	}{
		"no hosts":          {"auth: {mode: none}\n", "at least one host"},
		"bad mac":           {"auth: {mode: none}\nhosts:\n  - {rdp_host: pc, mac: nope}\n", "mac"},
		"eui64 mac":         {"auth: {mode: none}\nhosts:\n  - {rdp_host: pc, mac: \"00:00:00:00:fe:80:00:00\"}\n", "48-bit"},
		"duplicate host":    {"auth: {mode: none}\nhosts:\n  - {rdp_host: pc, mac: \"aa:bb:cc:dd:ee:ff\"}\n  - {rdp_host: pc, mac: \"aa:bb:cc:dd:ee:00\"}\n", "twice"},
		"bad port":          {"auth: {mode: none}\nhosts:\n  - {rdp_host: \"pc:99999\", mac: \"aa:bb:cc:dd:ee:ff\"}\n", "invalid port"},
		"unknown field":     {"auth: {mode: none}\nlisten_addr: x" + host, "listen_addr"},
		"unknown mode":      {"auth: {mode: magic}" + host, "unknown mode"},
		"rdpgw without url": {"auth: {mode: rdpgw}" + host, "check_url"},
		"header no proxies": {"auth: {mode: header, user_header: X-User}" + host, "trusted_proxies"},
		"header bad proxy":  {"auth: {mode: header, user_header: X-User, trusted_proxies: [nope]}" + host, "nope"},
		"root base path":    {"base_path: /\nauth: {mode: none}" + host, "base_path"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := ParseConfig([]byte(tc.yaml))
			if err == nil {
				t.Fatalf("expected an error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}
