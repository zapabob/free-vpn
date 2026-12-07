// Package node is the VPN endpoint agent. It reconciles the control plane's
// desired peer set into a local WireGuard interface and reports per-peer
// transfer counters back to the control plane.
//
// The agent talks to WireGuard through the wg(8) tool (wg syncconf, wg show),
// so there is no netlink or driver dependency in this binary.
package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zapabob/free-vpn/internal/config"
	"github.com/zapabob/free-vpn/internal/tlsutil"
	"github.com/zapabob/free-vpn/internal/wgkeys"
)

// Config is the node agent configuration.
type Config struct {
	ControlURL   string // e.g. https://control.example.com:8443
	CACert       string // optional: PEM bundle to pin the control certificate
	Name         string // registered node name
	Token        string // node agent bearer token
	Interface    string // WireGuard interface, e.g. wg0
	KeyFile      string // path of this node's private key (created on first run)
	WGBin        string // path to the wg binary (default "wg")
	Port         int    // UDP listen port for the WireGuard interface
	Endpoint     string // public host:port, printed by -keygen for registration
	Subnet       string // tunnel subnet, printed by -keygen for registration
	Gateway      string // tunnel gateway inside the subnet, printed by -keygen
	DNSForward   *bool  // run the tunnel DNS forwarder on the gateway (default true)
	SafeEgress   *bool  // isolate tunnel peers from private/LAN space (default true)
	PeerRateMbps int    // per-peer tunnel egress ceiling; 0 = unlimited
	Interval     config.Duration
	DryRun       bool // render the config but never touch the system
}

// Agent reconciles peers and reports usage.
type Agent struct {
	cfg  Config
	log  *slog.Logger
	priv wgkeys.PrivateKey
	http *http.Client
	dns  *dnsForwarder

	safeOnce  sync.Once
	paceOnce  sync.Once
	lanCached string
	lastPeers []peer
}

// safeEgressEnabled reports whether LAN isolation should run.
func (c Config) safeEgressEnabled() bool {
	return c.SafeEgress == nil || *c.SafeEgress
}

// dnsForwardEnabled reports whether the tunnel DNS forwarder should run.
func (c Config) dnsForwardEnabled() bool {
	return c.DNSForward == nil || *c.DNSForward
}

// New loads (or creates) the node keypair and builds the agent.
func New(cfg Config, log *slog.Logger) (*Agent, error) {
	if cfg.Name == "" || cfg.Token == "" || cfg.ControlURL == "" {
		return nil, errors.New("node: name, token and controlUrl are required")
	}
	if cfg.Interface == "" {
		cfg.Interface = "wg0"
	}
	if cfg.WGBin == "" {
		cfg.WGBin = "wg"
	}
	if cfg.Interval.D() <= 0 {
		cfg.Interval = config.Duration(30 * time.Second)
	}
	a := &Agent{cfg: cfg, log: log}
	if err := a.loadOrCreateKey(); err != nil {
		return nil, err
	}
	hc, err := tlsutil.HTTPClient(cfg.CACert, 10*time.Second)
	if err != nil {
		return nil, err
	}
	a.http = hc
	return a, nil
}

// PublicKey returns this node's public key (register it with the control).
func (a *Agent) PublicKey() (string, error) {
	pub, err := a.priv.Public()
	if err != nil {
		return "", err
	}
	return pub.String(), nil
}

func (a *Agent) loadOrCreateKey() error {
	raw, err := os.ReadFile(a.cfg.KeyFile)
	if err == nil {
		priv, err := wgkeys.ParsePrivateKey(strings.TrimSpace(string(raw)))
		if err != nil {
			return fmt.Errorf("node key %s: %w", a.cfg.KeyFile, err)
		}
		a.priv = priv
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	priv, err := wgkeys.GeneratePrivateKey()
	if err != nil {
		return err
	}
	if dir := filepath.Dir(a.cfg.KeyFile); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(a.cfg.KeyFile, []byte(priv.String()+"\n"), 0o600); err != nil {
		return err
	}
	// The freshly generated key is this agent's key from now on; forgetting
	// this assignment would leave the zero key in memory while the real one
	// sits on disk, and the next restart would silently change identity.
	a.priv = priv
	return nil
}

// RunOnce performs a single reconcile cycle plus one usage report. It backs
// the CLI's -dry-run and gives tests a deterministic entry point.
func (a *Agent) RunOnce(ctx context.Context) error {
	if err := a.reconcile(ctx); err != nil {
		return err
	}
	if err := a.reportUsage(ctx); err != nil {
		a.log.Warn("usage report failed", "err", err)
	}
	return nil
}

// Run reconciles until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	if err := a.reconcile(ctx); err != nil {
		a.log.Warn("reconcile failed", "err", err)
	}
	t := time.NewTicker(a.cfg.Interval.D())
	defer t.Stop()
	go a.watchEndpoint(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := a.reconcile(ctx); err != nil {
				a.log.Warn("reconcile failed", "err", err)
			}
			if err := a.reportUsage(ctx); err != nil {
				a.log.Warn("usage report failed", "err", err)
			}
		}
	}
}

type peer struct {
	PublicKey string `json:"publicKey"`
	Address   string `json:"address"`
}

type peersResponse struct {
	Node  string `json:"node"`
	Peers []peer `json:"peers"`
}

func (a *Agent) reconcile(ctx context.Context) error {
	var resp peersResponse
	if err := a.call(ctx, http.MethodGet, "/v1/node/"+a.cfg.Name+"/peers", nil, &resp); err != nil {
		return err
	}
	cfgText, err := a.renderConfig(resp.Peers)
	if err != nil {
		return err
	}
	if a.cfg.DryRun {
		a.log.Info("dry run: rendered config", "peers", len(resp.Peers))
		fmt.Fprintln(os.Stderr, cfgText)
		return nil
	}
	if err := a.ensureInterface(ctx); err != nil {
		return err
	}
	if err := a.ensureDNSForwarder(); err != nil {
		// DNS is what makes a full-tunnel client usable; without it the
		// tunnel activates and name resolution dies. Log loudly, don't die.
		a.log.Error("dns forwarder failed", "err", err)
	}
	if a.cfg.safeEgressEnabled() {
		a.lastPeers = resp.Peers
		a.ensureSafeEgress()
	}
	if err := a.wgSyncconf(ctx, []byte(cfgText)); err != nil {
		return err
	}
	a.log.Info("reconciled interface", "iface", a.cfg.Interface, "peers", len(resp.Peers))
	return nil
}

// renderConfig builds the wg-quick style configuration for this interface.
func (a *Agent) renderConfig(peers []peer) (string, error) {
	var b strings.Builder
	b.WriteString("[Interface]\n")
	b.WriteString("PrivateKey = " + a.priv.String() + "\n")
	fmt.Fprintf(&b, "ListenPort = %d\n", a.cfg.ListenPort())
	b.WriteString("\n")
	for _, p := range peers {
		if p.PublicKey == "" || p.Address == "" {
			continue
		}
		b.WriteString("[Peer]\n")
		b.WriteString("PublicKey = " + p.PublicKey + "\n")
		b.WriteString("AllowedIPs = " + p.Address + "\n")
		b.WriteString("\n")
	}
	return b.String(), nil
}

// ensureInterface creates the WireGuard interface when it does not exist and
// assigns the configured tunnel gateway address. `wg syncconf` requires an
// existing device, and requiring an operator to pre-create it made a fresh
// node fail with "No such device" in the live integration run.
//
// Containers/VM hosts without the WireGuard kernel module (unprivileged LXC
// as used by some free tiers) cannot create a kernel wireguard device; there
// we fall back to the userspace implementation wireguard-go, which exposes
// the same netdev to wg(8).
func (a *Agent) ensureInterface(ctx context.Context) error {
	if out, err := exec.CommandContext(ctx, "ip", "link", "show", a.cfg.Interface).CombinedOutput(); err == nil {
		_ = out
		return nil
	}
	if out, err := exec.CommandContext(ctx, "ip", "link", "add", a.cfg.Interface, "type", "wireguard").CombinedOutput(); err == nil {
		if err := a.assignGateway(ctx); err != nil {
			return err
		}
		a.log.Info("created wireguard interface (kernel)", "iface", a.cfg.Interface, "gateway", a.cfg.Gateway)
		return nil
	} else {
		userspace := strings.TrimSpace(string(out))
		a.log.Warn("kernel wireguard device unavailable; trying wireguard-go",
			"iface", a.cfg.Interface, "err", userspace)
		if err := exec.Command("wireguard-go", a.cfg.Interface).Start(); err != nil {
			return fmt.Errorf("create %s: kernel wireguard failed and wireguard-go is not on PATH; "+
				"install wireguard-go (apt install wireguard-go, or build golang.zx2c4.com/wireguard/wireguard-go) "+
				"place it in /usr/local/bin: %w", a.cfg.Interface, err)
		}
		// wait for the netdev to appear
		for i := 0; i < 20; i++ {
			if _, err := exec.CommandContext(ctx, "ip", "link", "show", a.cfg.Interface).CombinedOutput(); err == nil {
				if err := a.assignGateway(ctx); err != nil {
					return err
				}
				a.log.Info("created wireguard interface (userspace)", "iface", a.cfg.Interface, "gateway", a.cfg.Gateway)
				return nil
			}
			time.Sleep(200 * time.Millisecond)
		}
		return fmt.Errorf("wireguard-go did not create %s", a.cfg.Interface)
	}
}

// assignGateway gives the interface its tunnel address and brings it up.
func (a *Agent) assignGateway(ctx context.Context) error {
	if a.cfg.Gateway != "" {
		_, netw, err := net.ParseCIDR(a.cfg.Subnet)
		if err != nil {
			return fmt.Errorf("subnet %q: %w", a.cfg.Subnet, err)
		}
		ones, _ := netw.Mask.Size()
		addr := fmt.Sprintf("%s/%d", a.cfg.Gateway, ones)
		if out, err := exec.CommandContext(ctx, "ip", "address", "add", addr, "dev", a.cfg.Interface).CombinedOutput(); err != nil {
			return fmt.Errorf("assign %s: %w: %s", addr, err, strings.TrimSpace(string(out)))
		}
	}
	if out, err := exec.CommandContext(ctx, "ip", "link", "set", a.cfg.Interface, "up").CombinedOutput(); err != nil {
		return fmt.Errorf("bring up %s: %w: %s", a.cfg.Interface, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ensureDNSForwarder starts the tunnel resolver on the gateway address once.
// Without it, clients pushed "DNS = <gateway>" have nobody to ask and lose
// name resolution the moment the tunnel activates.
func (a *Agent) ensureDNSForwarder() error {
	if a.dns != nil || a.cfg.DryRun || !a.cfg.dnsForwardEnabled() || a.cfg.Gateway == "" {
		return nil
	}
	f, err := startDNSForwarder(net.JoinHostPort(a.cfg.Gateway, "53"))
	if err != nil {
		return err
	}
	a.dns = f
	a.log.Info("tunnel dns forwarder listening", "addr", net.JoinHostPort(a.cfg.Gateway, "53"),
		"upstreams", f.upstreams)
	return nil
}

// wgSyncconf pipes the configuration into wg syncconf.
func (a *Agent) wgSyncconf(ctx context.Context, cfg []byte) error {
	cmd := exec.CommandContext(ctx, a.cfg.WGBin, "syncconf", a.cfg.Interface, "/dev/stdin")
	cmd.Stdin = bytes.NewReader(cfg)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("wg syncconf: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// reportUsage pushes the interface's per-peer counters to the control plane.
func (a *Agent) reportUsage(ctx context.Context) error {
	if a.cfg.DryRun {
		return nil
	}
	peers, err := a.wgTransfer(ctx)
	if err != nil {
		return err
	}
	if len(peers) == 0 {
		return nil
	}
	return a.call(ctx, http.MethodPost, "/v1/node/usage", map[string]any{"peers": peers}, nil)
}

// wgTransfer parses "wg show <iface> transfer": pubkey, rx, tx per line.
func (a *Agent) wgTransfer(ctx context.Context) (map[string][2]int64, error) {
	cmd := exec.CommandContext(ctx, a.cfg.WGBin, "show", a.cfg.Interface, "transfer")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("wg show transfer: %w", err)
	}
	return parseTransfer(string(out)), nil
}

// parseTurn parses "wg show transfer" output. It is pure so it can be tested
// with fixtures and never fails on partial lines.
func parseTransfer(out string) map[string][2]int64 {
	peers := map[string][2]int64{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		rx, err1 := strconv.ParseInt(f[1], 10, 64)
		tx, err2 := strconv.ParseInt(f[2], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		peers[f[0]] = [2]int64{rx, tx}
	}
	return peers
}

// call performs an authenticated control-plane request.
func (a *Agent) call(ctx context.Context, method, path string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.cfg.ControlURL, "/")+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("control %s: %s: %s", path, resp.Status, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// ListenPort returns the interface's UDP port, defaulting to 51820.
func (c Config) ListenPort() int {
	if c.Port == 0 {
		return 51820
	}
	return c.Port
}
