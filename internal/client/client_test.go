package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// nil2ctx is a background context helper for the portable tests.
func nil2ctx() context.Context { return context.Background() }

// fakeControl serves issue/revoke/usage with a fixed node record.
func startFakeControl(t *testing.T) (*httptest.Server, map[string]bool) {
	t.Helper()
	revoked := map[string]bool{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/account/key", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			Node      string `json:"node"`
			PublicKey string `json:"publicKey"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"bindingId":    "key_1",
			"node":         req.Node,
			"address":      "10.7.0.5/32",
			"serverPublic": "QPnJcTZm5oGh3yVOgHWPYrK3ErSBd6cR7+1oGuZCk0s=",
			"endpoint":     "vpn.example.com:51820",
			"allowedIps":   []string{"0.0.0.0/0"},
			"dns":          []string{"10.7.0.1"},
			"mtu":          1420,
		})
	})
	mux.HandleFunc("/v1/account/usage", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"usedBytes": 1024, "quotaBytes": 53687091200,
			"keys": []map[string]any{{"publicKey": "x", "rx": 1024, "tx": 0}},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, revoked
}

func testClient(t *testing.T, url string) *Client {
	t.Helper()
	dir := t.TempDir()
	c, err := New(Config{
		ControlURL: url,
		Token:      "test-token",
		Node:       "wg0",
		KeyFile:    filepath.Join(dir, "client.key"),
		ConfDir:    filepath.Join(dir, "conf"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRegisterAndWriteConf(t *testing.T) {
	srv, _ := startFakeControl(t)
	c := testClient(t, srv.URL)

	tun, err := c.Register(nil2ctx())
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if tun.Address != "10.7.0.5/32" || tun.Endpoint != "vpn.example.com:51820" {
		t.Fatalf("tunnel params: %+v", tun)
	}
	// The private key must be present locally and never sent anywhere.
	if tun.PrivateKey == "" {
		t.Fatal("tunnel must carry the local private key for the config")
	}
	// Registering again with the same local key must be stable.
	tun2, err := c.Register(nil2ctx())
	if err != nil {
		t.Fatal(err)
	}
	if tun2.PrivateKey != tun.PrivateKey {
		t.Fatal("the client key must persist across registrations")
	}

	confPath, err := tun.WriteConf(c.cfg.ConfDir)
	if err != nil {
		t.Fatalf("write conf: %v", err)
	}
	raw, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"[Interface]", "PrivateKey = " + tun.PrivateKey, "Address = 10.7.0.5/32",
		"DNS = 10.7.0.1", "MTU = 1420", "[Peer]",
		"PublicKey = QPnJcTZm5oGh3yVOgHWPYrK3ErSBd6cR7+1oGuZCk0s=",
		"AllowedIPs = 0.0.0.0/0", "Endpoint = vpn.example.com:51820",
		"PersistentKeepalive = 25",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("config missing %q", want)
		}
	}
}

func TestClientKeyPermissions(t *testing.T) {
	srv, _ := startFakeControl(t)
	c := testClient(t, srv.URL)
	tun, err := c.Register(nil2ctx())
	if err != nil {
		t.Fatal(err)
	}
	confPath, err := tun.WriteConf(c.cfg.ConfDir)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(c.cfg.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	// Windows reports 0666 for every regular file; the private key is
	// protected by the profile-directory ACL there instead.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("client key must be 0600, got %v", info.Mode().Perm())
	}
	confInfo, err := os.Stat(confPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && confInfo.Mode().Perm() != 0o600 {
		t.Fatalf("conf must be 0600 (it holds the private key), got %v", confInfo.Mode().Perm())
	}
}

func TestRegisterRejectsBadToken(t *testing.T) {
	srv, _ := startFakeControl(t)
	dir := t.TempDir()
	c, err := New(Config{
		ControlURL: srv.URL, Token: "wrong", Node: "wg0",
		KeyFile: filepath.Join(dir, "k"), ConfDir: filepath.Join(dir, "c"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Register(nil2ctx()); err == nil {
		t.Fatal("bad token must fail registration")
	}
}

func TestUsage(t *testing.T) {
	srv, _ := startFakeControl(t)
	c := testClient(t, srv.URL)
	used, quota, err := c.Usage(nil2ctx())
	if err != nil {
		t.Fatal(err)
	}
	if used != 1024 || quota != 53687091200 {
		t.Fatalf("usage=%d quota=%d", used, quota)
	}
}

func TestWithAllowedIPsOverride(t *testing.T) {
	tun := &Tunnel{AllowedIPs: []string{"0.0.0.0/0"}}
	tun.WithAllowedIPs([]string{"10.0.0.0/8"})
	if len(tun.AllowedIPs) != 1 || tun.AllowedIPs[0] != "10.0.0.0/8" {
		t.Fatalf("override must replace the list: %v", tun.AllowedIPs)
	}
	tun.WithAllowedIPs(nil)
	if len(tun.AllowedIPs) != 1 {
		t.Fatal("an empty override must keep the existing list")
	}
}

// Without wg.exe the handshake cannot be observed; the caller must not roll
// back just because the optional tool is missing.
func TestWaitForHandshakeWithoutWgExe(t *testing.T) {
	tun := &Tunnel{Name: "any"}
	ok, err := tun.WaitForHandshake(nil2ctx(), "", 100*time.Millisecond)
	if err != nil || !ok {
		t.Fatalf("without wg.exe the check must pass through, got ok=%t err=%v", ok, err)
	}
}

func TestNewValidates(t *testing.T) {
	base := Config{ControlURL: "https://x", Token: "t", Node: "n", KeyFile: "k", ConfDir: "c"}
	base2 := base
	base2.Token = ""
	if _, err := New(base2); err == nil {
		t.Fatal("missing token must fail")
	}
	// Empty keyFile/confDir now default to the per-user FreeVPN folder.
	def := base
	def.KeyFile = ""
	def.ConfDir = ""
	c, err := New(def)
	if err != nil {
		t.Fatalf("empty paths must default, not fail: %v", err)
	}
	if c.cfg.KeyFile == "" || c.cfg.ConfDir == "" {
		t.Fatal("defaults must be filled in")
	}
}

// connect and disconnect must agree on the interface name even when the
// config omits tunnelName: disconnect used to pass "" to wg-quick down.
func TestTunnelNameDefaultMatchesNew(t *testing.T) {
	cfg := Config{ControlURL: "https://x", Token: "t", Node: "wg0", KeyFile: "k", ConfDir: "c"}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := cfg.TunnelNameOrDefault(), c.cfg.TunnelName; got != want {
		t.Fatalf("disconnect would target %q but connect used %q", got, want)
	}
	if cfg.TunnelNameOrDefault() != "freevpn-wg0" {
		t.Fatalf("unexpected default: %q", cfg.TunnelNameOrDefault())
	}
	explicit := cfg
	explicit.TunnelName = "custom"
	if explicit.TunnelNameOrDefault() != "custom" {
		t.Fatal("an explicit name must win")
	}
}
