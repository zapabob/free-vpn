package node

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestRenderConfig(t *testing.T) {
	dir := t.TempDir()
	a, err := New(Config{
		Name: "wg0", Token: "t", ControlURL: "https://x",
		Interface: "wg0", KeyFile: filepath.Join(dir, "node.key"), Port: 51821,
	}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	pub, err := a.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := a.renderConfig([]peer{
		{PublicKey: pub, Address: "10.7.0.2/32"},
		{PublicKey: "YLiUeUJ5IHUcU3eSxTPtTjPzQUFR4dR2kPScYFEzT0E=", Address: "10.7.0.3/32"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cfg, "ListenPort = 51821") {
		t.Error("config must carry the interface port")
	}
	if !strings.Contains(cfg, "AllowedIPs = 10.7.0.2/32") {
		t.Error("config must carry the peer address")
	}
	if strings.Count(cfg, "[Peer]") != 2 {
		t.Error("config must carry both peers")
	}
	if !strings.Contains(cfg, "PrivateKey = "+a.priv.String()) {
		t.Error("interface section must carry the node private key")
	}
}

func TestNodeKeyPersisted(t *testing.T) {
	key := filepath.Join(t.TempDir(), "node.key")
	mk := func() *Agent {
		a, err := New(Config{
			Name: "wg0", Token: "t", ControlURL: "https://x", KeyFile: key,
		}, testLogger())
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	p1, _ := mk().PublicKey()
	p2, _ := mk().PublicKey()
	if p1 != p2 {
		t.Fatal("the node key must persist across restarts")
	}
	info, err := os.Stat(key)
	if err != nil {
		t.Fatal(err)
	}
	// On Windows every regular file reports Perm()==0666 regardless of the
	// requested mode, so the permission assertion is Unix-only; Windows
	// protects the key with the profile directory ACL instead.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("node key must be 0600, got %v", info.Mode().Perm())
	}
}

// fakeControl serves a peer list and records usage posts.
type fakeControl struct {
	peers    []peer
	usageHit int
	srv      *httptest.Server
}

func newFakeControl(t *testing.T, peers []peer) *fakeControl {
	t.Helper()
	f := &fakeControl{peers: peers}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/node/wg0/peers", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"node": "wg0", "peers": f.peers})
	})
	mux.HandleFunc("/v1/node/usage", func(w http.ResponseWriter, r *http.Request) {
		f.usageHit++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func TestReconcileDryRun(t *testing.T) {
	dir := t.TempDir()
	fake := newFakeControl(t, []peer{
		{PublicKey: "YLiUeUJ5IHUcU3eSxTPtTjPzQUFR4dR2kPScYFEzT0E=", Address: "10.7.0.2/32"},
	})
	a, err := New(Config{
		Name: "wg0", Token: "node-token", ControlURL: fake.srv.URL,
		KeyFile: filepath.Join(dir, "node.key"), DryRun: true,
	}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if fake.usageHit != 0 {
		t.Fatal("dry run must not report usage")
	}
}

func TestParseTransfer(t *testing.T) {
	// wg(8) prints "pubkey<TAB>rx<TAB>tx" per line; blank and partial
	// lines must be skipped without failing.
	out := "YLiUeUJ5IHUcU3eSxTPtTjPzQUFR4dR2kPScYFEzT0E=\t1234\t5678\n\nbogus line\n"
	got := parseTransfer(out)
	if got["YLiUeUJ5IHUcU3eSxTPtTjPzQUFR4dR2kPScYFEzT0E="] != [2]int64{1234, 5678} {
		t.Fatalf("parse transfer: %+v", got)
	}
	if len(got) != 1 {
		t.Fatalf("only the valid line must survive: %+v", got)
	}
}

func TestNodeRejectsIncompleteConfig(t *testing.T) {
	if _, err := New(Config{Token: "t", ControlURL: "https://x"}, testLogger()); err == nil {
		t.Fatal("missing node name must be rejected")
	}
	if _, err := New(Config{Name: "wg0", ControlURL: "https://x"}, testLogger()); err == nil {
		t.Fatal("missing token must be rejected")
	}
}
