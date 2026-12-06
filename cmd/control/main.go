// Command control runs the free-VPN control plane (accounts, key issuance,
// peer reconciliation, usage accounting and the admin API) over TLS.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/zapabob/free-vpn/internal/control"
	"github.com/zapabob/free-vpn/internal/store"
)

func main() {
	cfgPath := flag.String("config", "control.json", "path to the JSON config")
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))

	raw, err := os.ReadFile(*cfgPath)
	if err != nil {
		slog.Error("config read failed", "err", err)
		os.Exit(1)
	}
	var cfg control.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		slog.Error("config parse failed", "err", err)
		os.Exit(1)
	}
	st, err := store.Open(cfg.DataFile)
	if err != nil {
		slog.Error("store open failed", "err", err)
		os.Exit(1)
	}
	srv, err := control.New(cfg, st, slog.Default())
	if err != nil {
		slog.Error("control init failed", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		slog.Info("shutting down")
		os.Exit(0)
	}()
	if err := srv.Run(); err != nil {
		slog.Error("server error", "err", err)
		os.Exit(1)
	}
}
