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
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/zapabob/free-vpn/internal/client"
	"github.com/zapabob/free-vpn/internal/config"
)

type cliConfig struct {
	client.Config
	AllowedIPs       []string        `json:"allowedIps"`       // override the peer AllowedIPs
	HandshakeTimeout config.Duration `json:"handshakeTimeout"` // wait before rollback (default 20s)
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
	// The CLI reads cfg.ConfDir/KeyFile directly below, so normalize here as
	// well: New() only expanded its own copy.
	cfg.Config = cfg.Config.NormalizePaths()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch action {
	case "connect":
		t, err := cli.Register(ctx)
		if err != nil {
			slog.Error("register failed", "err", err)
			os.Exit(1)
		}
		if len(cfg.AllowedIPs) > 0 {
			// 既定(0.0.0.0/0)はトンネルが既定経路を奪う。狭い値を指定すると
			// スプリット構成になり、ノード障害でネットが全部止まる事故を避けられる。
			t.AllowedIPs = cfg.AllowedIPs
			slog.Info("allowing only", "ips", cfg.AllowedIPs)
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
		// ハンドシェイクを待てなければロールバックする。0.0.0.0/0 のトンネルは
		// 有効化された時点で既定経路を奪うため、ノードが死んでいる状態で放置すると
		// ユーザーのインターネットが全面不通になる。
		wait := cfg.HandshakeTimeout.D()
		if wait <= 0 {
			wait = client.DefaultHandshakeWait
		}
		ok, err := t.WaitForHandshake(ctx, cfg.WgExe, wait)
		if err != nil {
			slog.Warn("handshake check failed", "err", err)
		}
		if !ok {
			slog.Error("tunnel did not establish a handshake; rolling back",
				"name", t.Name, "waited", wait,
				"hint", "is the node agent running and the endpoint reachable?")
			_ = t.UninstallTunnel()
			os.Exit(2)
		}
		slog.Info("tunnel established", "name", t.Name)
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
	case "doctor":
		t, err := cli.Register(ctx)
		if err != nil {
			slog.Warn("register failed; diagnosing local state only", "err", err)
		}
		active := false
		transfer := ""
		if t != nil {
			active, transfer, _ = t.Status(ctx, cfg.WgExe)
		}
		fmt.Printf("tunnel=%s active=%t\n%s\n", cfg.TunnelName, active, transfer)
		// DNS check: the tunnel pushes the node gateway as the resolver. If
		// nothing answers there, name resolution dies while the tunnel is up
		// and "the internet stops working" — the classic symptom.
		dnsServer := dnsFromConf(cfg.TunnelName, cfg.ConfDir)
		if !active {
			// The tunnel DNS is only reachable while the tunnel is up.
			fmt.Printf("dns=%s skipped (tunnel inactive)\n", orNone(dnsServer))
			break
		}
		if dnsServer == "" {
			fmt.Println("dns=unknown (no generated conf found)")
			break
		}
		out, err := exec.Command("nslookup", "example.com", dnsServer).CombinedOutput()
		text := strings.TrimSpace(string(out))
		if err != nil || !strings.Contains(text, "Name:") || !strings.Contains(text, "Address:") {
			fmt.Printf("dns=%s FAIL: %s\n", dnsServer, text)
			break
		}
		fmt.Printf("dns=%s OK\n", dnsServer)
	case "usage":
		used, quota, err := cli.Usage(ctx)
		if err != nil {
			slog.Error("usage failed", "err", err)
			os.Exit(1)
		}
		fmt.Printf("used=%d quota=%d remaining=%d\n", used, quota, quota-used)
	case "disconnect":
		// The config often omits tunnelName; connect derives it from the
		// node, so disconnect must derive the same name or it targets "".
		t := &client.Tunnel{Name: cfg.TunnelNameOrDefault(), Node: cfg.Node}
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
			if err := client.EnableKillSwitch(cfg.TunnelName, hostOnly(t.Endpoint)); err != nil {
				slog.Error("kill switch failed", "err", err, "hint", "run as root / elevated")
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

// orNone renders an empty string for display.
func orNone(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// dnsFromConf reads the DNS server the generated configuration pushes, so
// doctor can test exactly the resolver the tunnel will use.
func dnsFromConf(name, confDir string) string {
	raw, err := os.ReadFile(filepath.Join(confDir, name+".conf"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if v := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "DNS =")); strings.HasPrefix(strings.TrimSpace(line), "DNS =") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
