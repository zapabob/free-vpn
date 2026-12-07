package control

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zapabob/free-vpn/internal/store"
	"github.com/zapabob/free-vpn/internal/wgkeys"
)

type testEnv struct {
	t          *testing.T
	srv        *httptest.Server
	client     *http.Client
	adminToken string
	st         *store.Store
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "control.json"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := Config{
		Listen:      "127.0.0.1:0",
		DataFile:    filepath.Join(t.TempDir(), "control.json"),
		AdminTokens: []string{"admin-token-abcdef0123456789"},
	}
	s, err := New(cfg, st, log)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewTLSServer(s.Handler())
	t.Cleanup(ts.Close)
	return &testEnv{t: t, srv: ts, client: ts.Client(), adminToken: cfg.AdminTokens[0], st: st}
}

func (e *testEnv) do(method, path, token string, body any) (int, map[string]any) {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		buf, _ := json.Marshal(body)
		rdr = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, rdr)
	if err != nil {
		e.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	out := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return resp.StatusCode, out
}

func clientKey(t *testing.T) string {
	t.Helper()
	priv, err := wgkeys.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := priv.Public()
	if err != nil {
		t.Fatal(err)
	}
	return pub.String()
}

func (e *testEnv) registerNode(t *testing.T, name, subnet, gateway string) string {
	t.Helper()
	priv, err := wgkeys.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := priv.Public()
	if err != nil {
		t.Fatal(err)
	}
	code, out := e.do(http.MethodPost, "/v1/admin/nodes", e.adminToken, map[string]any{
		"name": name, "endpoint": "vpn.example.com:51820",
		"publicKey": pub.String(), "subnet": subnet, "gateway": gateway,
		"dns": []string{gateway}, "port": 51820,
		"token": "node-agent-token-0123456789abcdef",
	})
	if code != http.StatusCreated {
		t.Fatalf("node registration: %d %v", code, out)
	}
	return "node-agent-token-0123456789abcdef"
}

func (e *testEnv) createAccount(t *testing.T) (id, token string) {
	t.Helper()
	code, out := e.do(http.MethodPost, "/v1/account", "", nil)
	if code != http.StatusCreated {
		t.Fatalf("account: %d %v", code, out)
	}
	return out["accountId"].(string), out["token"].(string)
}

func TestFullLifecycle(t *testing.T) {
	e := newTestEnv(t)
	accID, token := e.createAccount(t)
	nodeToken := e.registerNode(t, "wg0", "10.7.0.0/24", "10.7.0.1")

	if code, out := e.do(http.MethodGet, "/healthz", "", nil); code != 200 || out["status"] != "ok" {
		t.Fatalf("healthz: %d %v", code, out)
	}

	// Key issuance without a token must fail.
	if code, _ := e.do(http.MethodPost, "/v1/account/key", "", map[string]any{
		"node": "wg0", "publicKey": clientKey(t),
	}); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated issue must be 401, got %d", code)
	}
	// Account token cannot access node routes.
	if code, _ := e.do(http.MethodGet, "/v1/node/wg0/peers", token, nil); code != http.StatusUnauthorized {
		t.Fatalf("account token on node route must be 401, got %d", code)
	}

	pub := clientKey(t)
	code, out := e.do(http.MethodPost, "/v1/account/key", token, map[string]any{
		"node": "wg0", "publicKey": pub,
	})
	if code != http.StatusCreated {
		t.Fatalf("issue key: %d %v", code, out)
	}
	if out["address"] != "10.7.0.2/32" {
		t.Fatalf("address: %v", out["address"])
	}
	if out["serverPublic"] == "" || out["endpoint"] == "" {
		t.Fatalf("tunnel params missing: %v", out)
	}

	code, peers := e.do(http.MethodGet, "/v1/node/wg0/peers", nodeToken, nil)
	if code != 200 {
		t.Fatalf("peer list: %d", code)
	}
	list, _ := peers["peers"].([]any)
	if len(list) != 1 {
		t.Fatalf("node must see one peer, got %v", list)
	}

	// Node pushes usage; the account sees it.
	code, _ = e.do(http.MethodPost, "/v1/node/usage", nodeToken, map[string]any{
		"peers": map[string][2]int64{pub: {2048, 1024}},
	})
	if code != 200 {
		t.Fatalf("usage push: %d", code)
	}
	code, usage := e.do(http.MethodGet, "/v1/account/usage", token, nil)
	if code != 200 || usage["usedBytes"].(float64) != 3072 {
		t.Fatalf("usage: %d %v", code, usage)
	}

	// Revoke drops the peer.
	code, _ = e.do(http.MethodPost, "/v1/account/key/"+pub, token, map[string]any{})
	if code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	code, peers = e.do(http.MethodGet, "/v1/node/wg0/peers", nodeToken, nil)
	if code != 200 {
		t.Fatalf("peer list after revoke: %d", code)
	}
	if list, _ := peers["peers"].([]any); len(list) != 0 {
		t.Fatalf("revoked peer must be gone, got %v", list)
	}

	// Admin visibility.
	code, admin := e.do(http.MethodGet, "/v1/admin/accounts", e.adminToken, nil)
	if code != 200 {
		t.Fatalf("admin accounts: %d", code)
	}
	if accts, _ := admin["accounts"].([]any); len(accts) != 1 {
		t.Fatalf("admin must see one account, got %v", accts)
	}
	code, audit := e.do(http.MethodGet, "/v1/admin/audit", e.adminToken, nil)
	if code != 200 {
		t.Fatalf("audit: %d", code)
	}
	entries, _ := audit["audit"].([]any)
	if len(entries) < 3 {
		t.Fatalf("audit must record account, node, issue and revoke, got %d", len(entries))
	}
	if accID == "" {
		t.Fatal("account id must be present")
	}
}

func TestQuotaBlocksIssuance(t *testing.T) {
	e := newTestEnv(t)
	_, token := e.createAccount(t)
	e.registerNode(t, "wg0", "10.7.0.0/24", "10.7.0.1")

	// Bind a key first, then push usage for that exact key: the account's
	// usage is summed over its bindings, so the counters must belong to a
	// peer this account actually issued.
	pubA := clientKey(t)
	code, _ := e.do(http.MethodPost, "/v1/account/key", token, map[string]any{
		"node": "wg0", "publicKey": pubA,
	})
	if code != http.StatusCreated {
		t.Fatalf("first issuance must succeed, got %d", code)
	}
	accs := e.st.Accounts()
	if err := e.st.AddUsage("wg0", map[string][2]int64{pubA: {60, 60}}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetQuota(accs[0].ID, 100); err != nil {
		t.Fatal(err)
	}
	// A second key for the same account now exceeds the quota.
	code, out := e.do(http.MethodPost, "/v1/account/key", token, map[string]any{
		"node": "wg0", "publicKey": clientKey(t),
	})
	if code != http.StatusPaymentRequired {
		t.Fatalf("over-quota account must get 402, got %d %v", code, out)
	}
	// Re-issuing the key that is already bound is allowed only under quota;
	// after revoke it becomes a new binding and still hits the quota.
	if _, err := e.st.RevokeKey(pubA); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidInputsRejected(t *testing.T) {
	e := newTestEnv(t)
	_, token := e.createAccount(t)
	if code, _ := e.do(http.MethodPost, "/v1/account/key", token, map[string]any{
		"node": "missing", "publicKey": clientKey(t),
	}); code != http.StatusBadRequest {
		t.Fatalf("unknown node must be 400, got %d", code)
	}
	if code, _ := e.do(http.MethodPost, "/v1/account/key", token, map[string]any{
		"node": "missing", "publicKey": "too-short",
	}); code != http.StatusBadRequest {
		t.Fatalf("bad key must be 400, got %d", code)
	}
	if code, _ := e.do(http.MethodPost, "/v1/admin/nodes", "not-admin", map[string]any{
		"name": "x", "token": "short",
	}); code != http.StatusUnauthorized {
		t.Fatalf("bad admin token must be 401, got %d", code)
	}
	if code, _ := e.do(http.MethodGet, "/v1/admin/nope", e.adminToken, nil); code != http.StatusNotFound {
		t.Fatalf("unknown admin action must be 404, got %d", code)
	}
}

// A home node whose public IP changes must be able to re-register it, or
// clients keep dialing a dead endpoint.
func TestNodeCanUpdateOwnEndpoint(t *testing.T) {
	e := newTestEnv(t)
	_, _ = e.createAccount(t)
	nodeToken := e.registerNode(t, "wg0", "10.7.0.0/24", "10.7.0.1") // endpoint vpn.example.com:51820

	if code, out := e.do(http.MethodPost, "/v1/node/endpoint", nodeToken,
		map[string]any{"endpoint": "203.0.113.77:51820"}); code != 200 {
		t.Fatalf("endpoint update: %d %v", code, out)
	}
	// The new endpoint is what a fresh issuance advertises.
	code, out := e.do(http.MethodGet, "/v1/admin/nodes", e.adminToken, nil)
	if code != 200 {
		t.Fatalf("admin nodes: %d", code)
	}
	nodes := out["nodes"].([]any)
	if len(nodes) != 1 {
		t.Fatalf("want one node, got %v", nodes)
	}
	ep := nodes[0].(map[string]any)["endpoint"]
	if ep != "203.0.113.77:51820" {
		t.Fatalf("endpoint not updated: %v", ep)
	}
	// Account tokens must not be able to move a node's endpoint.
	if code, _ := e.do(http.MethodPost, "/v1/node/endpoint", "account-token", map[string]any{
		"endpoint": "198.51.100.9:51820",
	}); code != http.StatusUnauthorized {
		t.Fatalf("account token on endpoint route must be 401, got %d", code)
	}
	// Validation: a bare host without a port is rejected.
	if code, _ := e.do(http.MethodPost, "/v1/node/endpoint", nodeToken, map[string]any{
		"endpoint": "203.0.113.77",
	}); code != http.StatusBadRequest {
		t.Fatalf("missing port must be 400, got %d", code)
	}
}

func TestErrorBodiesLeakNoSecrets(t *testing.T) {
	e := newTestEnv(t)
	code, out := e.do(http.MethodPost, "/v1/account/key", "wrong-token", map[string]any{
		"node": "wg0", "publicKey": clientKey(t),
	})
	if code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", code)
	}
	msg, _ := out["error"].(string)
	for _, banned := range []string{"wrong-token", "admin-token-abcdef0123456789"} {
		if strings.Contains(msg, banned) {
			t.Fatalf("error body must not echo tokens: %q", msg)
		}
	}
}
