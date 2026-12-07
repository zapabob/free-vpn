// Package client implements the free-VPN desktop client logic that is
// platform independent: local key generation, registration with the control
// plane, and rendering the WireGuard configuration. Tunnel bring-up is in
// client_windows.go / client_other.go.
//
// The client generates its WireGuard keypair locally and only ever uploads
// the public key, so the operator cannot impersonate the client's identity
// and cannot read the client's traffic metadata keys.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/zapabob/free-vpn/internal/config"
	"github.com/zapabob/free-vpn/internal/tlsutil"
	"github.com/zapabob/free-vpn/internal/wgkeys"
)

// Config is the client configuration.
type Config struct {
	ControlURL  string          // e.g. https://control.example.com:8443
	CACert      string          // optional: PEM bundle to pin the control certificate
	Token       string          // account bearer token
	Node        string          // node name to connect to
	KeyFile     string          // where the client private key is kept (0600)
	ConfDir     string          // directory for the generated wg-quick config
	TunnelName  string          // tunnel/service name (defaults to "freevpn-<node>")
	WgExe       string          // wg.exe for handshake/transfer queries
	HTTPTimeout config.Duration // "15s" style
}

// DefaultHandshakeWait is how long connect waits for the first WireGuard
// handshake before rolling the tunnel back.
const DefaultHandshakeWait = 20 * time.Second

// Tunnel is everything needed to write a wg-quick configuration.
type Tunnel struct {
	Name         string   `json:"name"`
	Node         string   `json:"node"`
	BindingID    string   `json:"bindingId"`
	PrivateKey   string   `json:"-"` // local only; never serialized back
	Address      string   `json:"address"`
	ServerPublic string   `json:"serverPublic"`
	Endpoint     string   `json:"endpoint"`
	AllowedIPs   []string `json:"allowedIps"`
	DNS          []string `json:"dns"`
	MTU          int      `json:"mtu"`
}

// Client performs control-plane requests with the account token.
type Client struct {
	cfg  Config
	http *http.Client
}

// New builds a client. Path fields accept %VAR% / $VAR expansion so example
// configs can carry per-user locations.
func New(cfg Config) (*Client, error) {
	cfg = cfg.NormalizePaths()
	if cfg.ControlURL == "" || cfg.Token == "" || cfg.Node == "" {
		return nil, errors.New("client: controlUrl, token and node are required")
	}
	if cfg.KeyFile == "" {
		return nil, errors.New("client: keyFile is required")
	}
	if cfg.ConfDir == "" {
		return nil, errors.New("client: confDir is required")
	}
	if cfg.TunnelName == "" {
		cfg.TunnelName = cfg.TunnelNameOrDefault()
	}
	if cfg.HTTPTimeout.D() <= 0 {
		cfg.HTTPTimeout = config.Duration(15 * time.Second)
	}
	hc, err := tlsutil.HTTPClient(cfg.CACert, cfg.HTTPTimeout.D())
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, http: hc}, nil
}

// TunnelNameOrDefault returns the tunnel name connect actually uses, so
// disconnect/status target the same interface even when the config leaves it
// empty (the default is derived from the node name).
func (c Config) TunnelNameOrDefault() string {
	if c.TunnelName != "" {
		return c.TunnelName
	}
	return "freevpn-" + c.Node
}

// NormalizePaths expands environment variables in the path fields and fills
// in per-user defaults when they are unset. Both the library and the CLI
// must call it: the CLI reads cfg.ConfDir directly, and an unexpanded
// "%APPDATA%/..." string silently becomes a directory named "%APPDATA%"
// under the process working directory (observed as
// C:\Windows\System32\%APPDATA% when run from an elevated system32 shell).
func (c Config) NormalizePaths() Config {
	if c.KeyFile == "" {
		c.KeyFile = defaultDataDir() + "/wg0.key"
	}
	if c.ConfDir == "" {
		c.ConfDir = defaultDataDir() + "/conf"
	}
	c.KeyFile = expandPath(c.KeyFile)
	c.ConfDir = expandPath(c.ConfDir)
	c.CACert = expandPath(c.CACert)
	return c
}

// defaultDataDir is the per-user home for keys and generated configs.
func defaultDataDir() string {
	if d, err := os.UserHomeDir(); err == nil && d != "" {
		return filepath.Join(d, "FreeVPN")
	}
	return "FreeVPN"
}

// expandPath expands Windows %VAR%, POSIX $VAR/${VAR} and a leading ~.
//
// os.ExpandEnv handles $VAR/${VAR} but NOT %VAR% on Windows (verified on
// Go 1.27/windows: "%APPDATA%/..." stayed literal), which silently produced
// a directory literally named "%APPDATA%" under the working directory.
func expandPath(p string) string {
	if p == "" {
		return p
	}
	p = expandPercentVars(p)
	p = os.ExpandEnv(p)
	if strings.HasPrefix(p, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// expandPercentVars replaces every %VAR% whose environment variable is set.
func expandPercentVars(s string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '%')
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		j := strings.IndexByte(s[i+1:], '%')
		if j < 0 {
			b.WriteString(s)
			return b.String()
		}
		j += i + 1
		name := s[i+1 : j]
		if v, ok := os.LookupEnv(name); ok && name != "" {
			b.WriteString(s[:i])
			b.WriteString(v)
		} else {
			b.WriteString(s[:j+1])
		}
		s = s[j+1:]
	}
}

// LoadOrCreateKey reads the client private key, generating it once on first
// run. The private key never leaves this machine.
func (c *Client) LoadOrCreateKey() (wgkeys.PrivateKey, error) {
	raw, err := os.ReadFile(c.cfg.KeyFile)
	if err == nil {
		return wgkeys.ParsePrivateKey(strings.TrimSpace(string(raw)))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return wgkeys.PrivateKey{}, err
	}
	priv, err := wgkeys.GeneratePrivateKey()
	if err != nil {
		return wgkeys.PrivateKey{}, err
	}
	if dir := filepath.Dir(c.cfg.KeyFile); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return wgkeys.PrivateKey{}, err
		}
	}
	if err := os.WriteFile(c.cfg.KeyFile, []byte(priv.String()+"\n"), 0o600); err != nil {
		return wgkeys.PrivateKey{}, err
	}
	return priv, nil
}

// Register registers the local public key and returns the tunnel parameters.
func (c *Client) Register(ctx context.Context) (*Tunnel, error) {
	priv, err := c.LoadOrCreateKey()
	if err != nil {
		return nil, err
	}
	pub, err := priv.Public()
	if err != nil {
		return nil, err
	}
	var resp struct {
		BindingID    string   `json:"bindingId"`
		Node         string   `json:"node"`
		Address      string   `json:"address"`
		ServerPublic string   `json:"serverPublic"`
		Endpoint     string   `json:"endpoint"`
		AllowedIPs   []string `json:"allowedIps"`
		DNS          []string `json:"dns"`
		MTU          int      `json:"mtu"`
	}
	err = c.call(ctx, http.MethodPost, "/v1/account/key", map[string]string{
		"node":      c.cfg.Node,
		"publicKey": pub.String(),
	}, &resp)
	if err != nil {
		return nil, err
	}
	return &Tunnel{
		Name:         c.cfg.TunnelName,
		Node:         resp.Node,
		BindingID:    resp.BindingID,
		PrivateKey:   priv.String(),
		Address:      resp.Address,
		ServerPublic: resp.ServerPublic,
		Endpoint:     resp.Endpoint,
		AllowedIPs:   resp.AllowedIPs,
		DNS:          resp.DNS,
		MTU:          resp.MTU,
	}, nil
}

// WriteConf renders the wg-quick configuration and writes it to ConfDir.
func (t *Tunnel) WriteConf(dir string) (string, error) {
	if t.PrivateKey == "" || t.ServerPublic == "" || t.Endpoint == "" || t.Address == "" {
		return "", errors.New("tunnel is incomplete; register first")
	}
	var b strings.Builder
	b.WriteString("[Interface]\n")
	b.WriteString("PrivateKey = " + t.PrivateKey + "\n")
	b.WriteString("Address = " + t.Address + "\n")
	if len(t.DNS) > 0 {
		b.WriteString("DNS = " + strings.Join(t.DNS, ", ") + "\n")
	}
	if t.MTU > 0 {
		fmt.Fprintf(&b, "MTU = %d\n", t.MTU)
	}
	b.WriteString("\n[Peer]\n")
	b.WriteString("PublicKey = " + t.ServerPublic + "\n")
	b.WriteString("AllowedIPs = " + strings.Join(orDefault(t.AllowedIPs, "0.0.0.0/0"), ", ") + "\n")
	b.WriteString("Endpoint = " + t.Endpoint + "\n")
	b.WriteString("PersistentKeepalive = 25\n")

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, t.Name+".conf")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func orDefault(v []string, d string) []string {
	if len(v) == 0 {
		return []string{d}
	}
	return v
}

// AllowedIPs overrides the peer's AllowedIPs. Full-tunnel VPN uses
// 0.0.0.0/0; a narrower list keeps the system default route intact, which
// matters when the node is unreliable. Empty means "use what the control
// plane issued".
func (t *Tunnel) WithAllowedIPs(cidrs []string) *Tunnel {
	if len(cidrs) > 0 {
		t.AllowedIPs = cidrs
	}
	return t
}

// WaitForHandshake polls the installed tunnel until the first handshake is
// observed or timeout elapses. A tunnel that installs but never handshakes
// has already taken over the default route (AllowedIPs 0.0.0.0/0), which
// black-holes the user's internet; the caller must roll back in that case.
func (t *Tunnel) WaitForHandshake(ctx context.Context, wgExe string, timeout time.Duration) (bool, error) {
	if wgExe == "" {
		// Without wg.exe we cannot observe the handshake; assume success so
		// the install is not rolled back for a missing optional tool.
		return true, nil
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out, err := exec.CommandContext(ctx, wgExe, "show", t.Name).CombinedOutput()
		if err == nil {
			text := string(out)
			// "latest handshake: 12 seconds ago" means the tunnel is live;
			// its absence means no successful handshake yet.
			if strings.Contains(text, "latest handshake") && !strings.Contains(text, "latest handshake: (none)") {
				return true, nil
			}
			if strings.Contains(text, "transfer:") && !strings.Contains(text, "transfer: 0 B received, 0 B sent") {
				return true, nil
			}
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return false, nil
}

// Revoke asks the control plane to drop this tunnel's peer.
func (c *Client) Revoke(ctx context.Context, publicKey string) error {
	return c.call(ctx, http.MethodPost, "/v1/account/key/"+publicKey, map[string]string{}, nil)
}

// Usage returns the account's byte counters.
func (c *Client) Usage(ctx context.Context) (used, quota int64, err error) {
	var resp struct {
		UsedBytes  int64 `json:"usedBytes"`
		QuotaBytes int64 `json:"quotaBytes"`
	}
	err = c.call(ctx, http.MethodGet, "/v1/account/usage", nil, &resp)
	return resp.UsedBytes, resp.QuotaBytes, err
}

func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = strings.NewReader(string(buf))
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.cfg.ControlURL, "/")+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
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
