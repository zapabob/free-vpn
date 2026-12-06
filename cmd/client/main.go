// Command client is the free-VPN desktop client for Windows.
//
//	freevpn-client -config client.json connect      register + install the tunnel
//	freevpn-client -config client.json status       service state + transfer
//	freevpn-client -config client.json usage        account byte counters
//	freevpn-client -config client.json disconnect  remove the tunnel
//	freevpn-client -config client.json kill-switch on|off
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/zapabob/free-vpn/internal/client"
)

type cliConfig struct {
	client.Config
	WgExe string `json:"wgExe"` // wg.exe for transfer counters (optional)
}

func main() {
	cfgPath := flag.String("config", "client.json", "path to the JSON config")
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))

	if flag.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "usage: client [-config path] <connect|status|usage|disconnect|kill-switch>")
		os.Exit(2)
	}
	action := flag.Arg(0)

	raw, err := os.ReadFile(*cfgPath)
	if err != nil {
		slog.Error("config read failed", "err", err)
		os.Exit(1)
	}
	var cfg cliConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		slog.Error("config parse failed", "err", err)
		os.Exit(1)
	}
	cli, err := client.New(cfg.Config)
	if err != nil {
		slog.Error("client init failed", "err", err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch action {
	case "connect":
		t, err := cli.Register(ctx)
		if err != nil {
			slog.Error("register failed", "err", err)
			os.Exit(1)
		}
		confPath, err := t.WriteConf(cfg.ConfDir)
		if err != nil {
			slog.Error("write config failed", "err", err)
			os.Exit(1)
		}
		slog.Info("config written", "path", confPath, "address", t.Address, "endpoint", t.Endpoint)
		if err := t.InstallTunnel(confPath); err != nil {
			slog.Error("install tunnel failed", "err", err,
				"hint", "run elevated; WireGuard for Windows must be installed")
			os.Exit(1)
		}
		slog.Info("tunnel installed", "name", t.Name)
	case "status":
		t, err := cli.Register(ctx)
		if err != nil {
			// status must work even when the account is over quota
			slog.Warn("register failed; reporting local config only", "err", err)
			return
		}
		active, transfer, err := t.Status(ctx, cfg.WgExe)
		if err != nil {
			slog.Error("status failed", "err", err)
			os.Exit(1)
		}
		fmt.Printf("tunnel=%s active=%t\n%s\n", t.Name, active, transfer)
	case "usage":
		used, quota, err := cli.Usage(ctx)
		if err != nil {
			slog.Error("usage failed", "err", err)
			os.Exit(1)
		}
		fmt.Printf("used=%d quota=%d remaining=%d\n", used, quota, quota-used)
	case "disconnect":
		t := &client.Tunnel{Name: cfg.TunnelName, Node: cfg.Node}
		if err := t.UninstallTunnel(); err != nil {
			slog.Error("uninstall failed", "err", err)
			os.Exit(1)
		}
		local := filepath.Join(cfg.ConfDir, t.Name+".conf")
		os.Remove(local)
		slog.Info("tunnel removed", "name", t.Name)
	case "kill-switch":
		if flag.NArg() < 2 {
			slog.Error("kill-switch needs on|off")
			os.Exit(2)
		}
		switch flag.Arg(1) {
		case "on":
			t, err := cli.Register(ctx)
			if err != nil {
				slog.Error("register failed", "err", err)
				os.Exit(1)
			}
			if err := client.EnableKillSwitch(hostOnly(t.Endpoint), t.AllowedIPs); err != nil {
				slog.Error("kill switch failed", "err", err)
				os.Exit(1)
			}
			slog.Info("kill switch enabled")
		case "off":
			if err := client.DisableKillSwitch(); err != nil {
				slog.Error("kill switch removal failed", "err", err)
				os.Exit(1)
			}
			slog.Info("kill switch disabled")
		default:
			slog.Error("kill-switch needs on|off")
			os.Exit(2)
		}
	default:
		slog.Error("unknown action", "action", action)
		os.Exit(2)
	}
	_ = errors.New // keep errors import for future guards
}

// hostOnly strips the :port from an endpoint, as netsh remoteip wants a
// host or CIDR.
func hostOnly(endpoint string) string {
	for i := len(endpoint) - 1; i >= 0; i-- {
		if endpoint[i] == ':' {
			return endpoint[:i]
		}
	}
	return endpoint
}
