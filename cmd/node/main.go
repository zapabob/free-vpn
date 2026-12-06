// Command node runs a VPN endpoint agent: it reconciles the control plane's
// peer set into a local WireGuard interface and reports transfer counters.
//
//	-run        reconcile forever (default)
//	-keygen     create the node key and print the registration payload
//	-dry-run    render the peer configuration once and exit
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/zapabob/free-vpn/internal/node"
)

func main() {
	cfgPath := flag.String("config", "node.json", "path to the JSON config")
	keygen := flag.Bool("keygen", false, "generate the node keypair and print the registration payload")
	dryRun := flag.Bool("dry-run", false, "render the peer configuration once and exit without touching wg")
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))

	raw, err := os.ReadFile(*cfgPath)
	if err != nil {
		slog.Error("config read failed", "err", err)
		os.Exit(1)
	}
	var cfg node.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		slog.Error("config parse failed", "err", err)
		os.Exit(1)
	}

	if *dryRun {
		cfg.DryRun = true // before New: the agent reads this from its config
	}
	agent, err := node.New(cfg, slog.Default())
	if err != nil {
		slog.Error("node init failed", "err", err)
		os.Exit(1)
	}
	pub, err := agent.PublicKey()
	if err != nil {
		slog.Error("key error", "err", err)
		os.Exit(1)
	}
	if *keygen {
		payload := map[string]any{
			"name":      cfg.Name,
			"endpoint":  cfg.Endpoint,
			"publicKey": pub,
			"subnet":    cfg.Subnet,
			"gateway":   cfg.Gateway,
			"port":      cfg.ListenPort(),
		}
		enc, _ := json.MarshalIndent(payload, "", "  ")
		fmt.Println(string(enc)) // stdout, so it can be piped
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *dryRun {
		if err := agent.RunOnce(ctx); err != nil {
			slog.Error("dry run failed", "err", err)
			os.Exit(1)
		}
		return
	}
	if err := agent.Run(ctx); err != nil {
		slog.Error("agent stopped", "err", err)
		os.Exit(1)
	}
}
