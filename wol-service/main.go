// wol-service wakes the PCs behind an rdpgw gateway with Wake-on-LAN.
//
// It serves a small JSON API and a browser script that extends rdpgw's web
// interface: a host that is down is woken when the user connects, and the
// RDP file is downloaded once the host accepts connections.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// version is set at build time (-ldflags "-X main.version=...").
var version = "dev"

func main() {
	configPath := flag.String("config", envOr("WOL_CONFIG", "/etc/wol-service/wol.yaml"), "path to the YAML config file")
	healthcheck := flag.Bool("healthcheck", false, "check that the running service answers, then exit (for Docker HEALTHCHECK)")
	wake := flag.String("wake", "", "send the magic packet for this rdp_host from the config, then exit (to test the network setup)")
	showVersion := flag.Bool("version", false, "print the version, then exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel()}))

	cfg, err := LoadConfig(*configPath)
	if err != nil {
		logger.Error("cannot load config", "path", *configPath, "err", err)
		os.Exit(1)
	}

	if *healthcheck {
		if err := checkHealth(cfg); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *wake != "" {
		if err := wakeOnce(cfg, *wake); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	auth, err := NewAuthenticator(cfg.Auth)
	if err != nil {
		logger.Error("cannot set up authentication", "err", err)
		os.Exit(1)
	}
	if cfg.Auth.Mode == AuthModeNone {
		logger.Warn("auth.mode is none: anyone who reaches this service can wake the configured hosts. Use it for testing only.")
	}

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           NewServer(cfg, auth, logger).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()

	hosts := make([]string, len(cfg.Hosts))
	for i, h := range cfg.Hosts {
		hosts[i] = h.RDPHost
	}
	logger.Info("wol-service started", "version", version, "listen", cfg.Listen, "base_path", cfg.BasePath,
		"auth", cfg.Auth.Mode, "hosts", strings.Join(hosts, ","))

	select {
	case err := <-errc:
		logger.Error("server stopped", "err", err)
		os.Exit(1)
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("shutdown", "err", err)
	}
}

// wakeOnce sends the magic packet for rdpHost and waits up to its
// boot_timeout for the host to answer, printing what happens.
func wakeOnce(cfg *Config, rdpHost string) error {
	for _, h := range cfg.Hosts {
		if h.RDPHost != rdpHost {
			continue
		}
		ctx := context.Background()
		if ProbeTCP(ctx, h.probeAddr, cfg.ProbeTimeout) {
			fmt.Printf("%s is already up (%s answers)\n", h.Name, h.probeAddr)
			return nil
		}
		if err := SendMagicPacket(h.mac, h.broadcastAdr); err != nil {
			return err
		}
		fmt.Printf("magic packet for %s sent to %s, waiting up to %s for %s ...\n",
			h.mac, h.broadcastAdr, h.BootTimeout, h.probeAddr)
		start := time.Now()
		for time.Since(start) < h.BootTimeout {
			if ProbeTCP(ctx, h.probeAddr, cfg.ProbeTimeout) {
				fmt.Printf("%s is up after %s\n", h.Name, time.Since(start).Round(time.Second))
				return nil
			}
			time.Sleep(2 * time.Second)
		}
		return fmt.Errorf("%s did not answer on %s within %s", h.Name, h.probeAddr, h.BootTimeout)
	}
	return fmt.Errorf("no host with rdp_host %q in the config", rdpHost)
}

// checkHealth calls the healthz route of the service running with cfg.
func checkHealth(cfg *Config) error {
	host, port, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen address %q: %w", cfg.Listen, err)
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + cfg.BasePath + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz answered %s", resp.Status)
	}
	return nil
}

func logLevel() slog.Level {
	var level slog.Level
	if err := level.UnmarshalText([]byte(envOr("WOL_LOG_LEVEL", "info"))); err != nil {
		return slog.LevelInfo
	}
	return level
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
