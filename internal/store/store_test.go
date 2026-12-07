package store

import (
	"path/filepath"
	"testing"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "control.json"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return st
}

func registerTestNode(t *testing.T, st *Store, name, subnet, gateway string) {
	t.Helper()
	n := Node{
		Name:       name,
		Endpoint:   "vpn.example.com:51820",
		PublicKey:  "QPnJcTZm5oGh3yVOgHWPYrK3ErSBd6cR7+1oGuZCk0s=",
		Subnet:     subnet,
		Gateway:    gateway,
		AllowedIPs: []string{"0.0.0.0/0"},
		DNS:        []string{"10.7.0.1"},
	}
	if err := st.UpsertNode(n, "node-agent-token-0123456789abcdef"); err != nil {
		t.Fatalf("upsert node: %v", err)
	}
}

func TestAccountTokenRoundTrip(t *testing.T) {
	st := testStore(t)
	acc, token, err := st.CreateAccount()
	if err != nil {
		t.Fatal(err)
	}
	if token == "" || acc.ID == "" {
		t.Fatal("account must return an id and a token")
	}
	got, ok := st.AccountByToken(token)
	if !ok || got.ID != acc.ID {
		t.Fatal("token must resolve to the account")
	}
	if _, ok := st.AccountByToken("wrong-token"); ok {
		t.Fatal("unknown token must not resolve")
	}
	// The stored token hash must not equal the token itself.
	if acc.TokenHash == token {
		t.Fatal("tokens must not be stored in cleartext")
	}
}

func TestIssueKeyAllocatesAndNeverReuses(t *testing.T) {
	st := testStore(t)
	registerTestNode(t, st, "wg0", "10.7.0.0/24", "10.7.0.1")
	acc, _, _ := st.CreateAccount()

	b1, err := st.IssueKey(acc.ID, "wg0", "QPnJcTZm5oGh3yVOgHWPYrK3ErSBd6cR7+1oGuZCk0s=")
	if err != nil {
		t.Fatal(err)
	}
	if b1.Address != "10.7.0.2/32" {
		t.Fatalf("first binding should take the first free host, got %s", b1.Address)
	}
	b2, err := st.IssueKey(acc.ID, "wg0", "YLiUeUJ5IHUcU3eSxTPtTjPzQUFR4dR2kPScYFEzT0E=")
	if err != nil {
		t.Fatal(err)
	}
	if b2.Address != "10.7.0.3/32" {
		t.Fatalf("second binding must get the next host, got %s", b2.Address)
	}
	// Re-issuing the same key returns the same binding.
	again, err := st.IssueKey(acc.ID, "wg0", "QPnJcTZm5oGh3yVOgHWPYrK3ErSBd6cR7+1oGuZCk0s=")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != b1.ID {
		t.Fatal("re-issuing the same public key must be idempotent")
	}

	if _, err := st.RevokeKey(b1.PublicKey); err != nil {
		t.Fatal(err)
	}
	if peers := st.NodePeers("wg0"); len(peers) != 1 || peers[0].PublicKey != b2.PublicKey {
		t.Fatalf("revoked peer must disappear from the node view, got %+v", peers)
	}
	// The freed address must not be handed out again.
	b3, err := st.IssueKey(acc.ID, "wg0", "hMzE0Zo7DOTlq3aKtHnCTg9N9Y1kXxNqM2yPz2lQAB0=")
	if err != nil {
		t.Fatal(err)
	}
	if b3.Address != "10.7.0.4/32" {
		t.Fatalf("addresses must never be reused after revoke, got %s", b3.Address)
	}
}

func TestUsageKeepsMaximum(t *testing.T) {
	st := testStore(t)
	registerTestNode(t, st, "wg0", "10.7.0.0/24", "10.7.0.1")
	acc, _, _ := st.CreateAccount()
	b, err := st.IssueKey(acc.ID, "wg0", "QPnJcTZm5oGh3yVOgHWPYrK3ErSBd6cR7+1oGuZCk0s=")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddUsage("wg0", map[string][2]int64{b.PublicKey: {100, 50}}); err != nil {
		t.Fatal(err)
	}
	// A node restart reports smaller cumulative counters; the store must not
	// roll back so quota cannot be reset by restarting the node.
	if err := st.AddUsage("wg0", map[string][2]int64{b.PublicKey: {40, 10}}); err != nil {
		t.Fatal(err)
	}
	used, quota := st.QuotaUsed(acc.ID)
	if used != 150 || quota != DefaultQuota {
		t.Fatalf("usage=%d quota=%d, want 150/%d", used, quota, DefaultQuota)
	}
}

func TestDisableAccountRevokesBindings(t *testing.T) {
	st := testStore(t)
	registerTestNode(t, st, "wg0", "10.7.0.0/24", "10.7.0.1")
	acc, token, _ := st.CreateAccount()
	if _, err := st.IssueKey(acc.ID, "wg0", "QPnJcTZm5oGh3yVOgHWPYrK3ErSBd6cR7+1oGuZCk0s="); err != nil {
		t.Fatal(err)
	}
	if err := st.DisableAccount(acc.ID); err != nil {
		t.Fatal(err)
	}
	if peers := st.NodePeers("wg0"); len(peers) != 0 {
		t.Fatalf("disabled account must lose all peers, got %+v", peers)
	}
	if _, ok := st.AccountByToken(token); !ok {
		t.Fatal("token resolution still works; handlers must check disabled")
	}
	acc2, _ := st.Account(acc.ID)
	if !acc2.Disabled {
		t.Fatal("account must be marked disabled")
	}
}

func TestSubnetExhausted(t *testing.T) {
	st := testStore(t)
	registerTestNode(t, st, "wg0", "10.9.0.0/30", "10.9.0.1")
	acc, _, _ := st.CreateAccount()
	// /30 = .0 network, .1 gateway, .2 host, .3 broadcast: exactly one peer.
	if _, err := st.IssueKey(acc.ID, "wg0", "QPnJcTZm5oGh3yVOgHWPYrK3ErSBd6cR7+1oGuZCk0s="); err != nil {
		t.Fatalf("the single free host must be issued: %v", err)
	}
	if _, err := st.IssueKey(acc.ID, "wg0", "YLiUeUJ5IHUcU3eSxTPtTjPzQUFR4dR2kPScYFEzT0E="); err == nil {
		t.Fatal("the subnet is full after the first peer")
	}
}

func TestUpsertNodeValidates(t *testing.T) {
	st := testStore(t)
	if err := st.UpsertNode(Node{Endpoint: "x:1"}, "tok-0123456789abcdef"); err == nil {
		t.Fatal("missing name must be rejected")
	}
	if err := st.UpsertNode(Node{Name: "n", Endpoint: "x:1", Subnet: "nope"}, "tok-0123456789abcdef"); err == nil {
		t.Fatal("bad subnet must be rejected")
	}
}

func TestSetNodeEndpoint(t *testing.T) {
	st := testStore(t)
	registerTestNode(t, st, "wg0", "10.7.0.0/24", "10.7.0.1")
	n, _ := st.Node("wg0")
	if n.Endpoint != "vpn.example.com:51820" {
		t.Fatalf("seed endpoint: %s", n.Endpoint)
	}
	if err := st.SetNodeEndpoint("wg0", "203.0.113.77:51820"); err != nil {
		t.Fatal(err)
	}
	n, _ = st.Node("wg0")
	if n.Endpoint != "203.0.113.77:51820" {
		t.Fatalf("endpoint not updated: %s", n.Endpoint)
	}
	if err := st.SetNodeEndpoint("nope", "203.0.113.77:51820"); err == nil {
		t.Fatal("unknown node must error")
	}
	if err := st.SetNodeEndpoint("wg0", ""); err == nil {
		t.Fatal("empty endpoint must error")
	}
}

func TestPersistenceAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control.json")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	registerTestNode(t, st, "wg0", "10.7.0.0/24", "10.7.0.1")
	acc, token, _ := st.CreateAccount()
	b, err := st.IssueKey(acc.ID, "wg0", "QPnJcTZm5oGh3yVOgHWPYrK3ErSBd6cR7+1oGuZCk0s=")
	if err != nil {
		t.Fatal(err)
	}

	st2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := st2.AccountByToken(token); !ok || got.ID != acc.ID {
		t.Fatal("account must survive reopen")
	}
	if peers := st2.NodePeers("wg0"); len(peers) != 1 || peers[0].PublicKey != b.PublicKey {
		t.Fatalf("bindings must survive reopen, got %+v", peers)
	}
}

// TestAuditBounded also bounds the runtime: every store mutation rewrites
// the whole JSON file, so this test documents the current cost and the
// reason a SQLite backend is the next step.
func TestAuditBounded(t *testing.T) {
	st := testStore(t)
	for i := 0; i < auditLimit+50; i++ {
		if _, _, err := st.CreateAccount(); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(st.AuditTail(auditLimit)); got != auditLimit {
		t.Fatalf("tail size %d", got)
	}
	if len(st.data.Audit) > auditLimit {
		t.Fatalf("audit exceeded limit: %d", len(st.data.Audit))
	}
}
