// Package store is the control-plane persistence layer: accounts, nodes,
// issued key bindings, usage counters and an append-only audit trail.
//
// It is a single JSON file guarded by a mutex and replaced atomically on
// every write. That is a deliberate MVP trade-off: no database dependency,
// no cgo, easy to back up. A single-node deployment is the target.
package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Account is one free-tier user. Only a salted hash of its bearer token is
// stored, so a stolen database cannot be replayed against the API.
type Account struct {
	ID         string    `json:"id"`
	Salt       string    `json:"salt"`
	TokenHash  string    `json:"tokenHash"`
	CreatedAt  time.Time `json:"createdAt"`
	QuotaBytes int64     `json:"quotaBytes"` // 0 = DefaultQuota
	Disabled   bool      `json:"disabled"`
}

// Node is one VPN endpoint. Endpoint is what clients dial; Gateway is the
// node's tunnel address inside Subnet.
type Node struct {
	Name       string   `json:"name"`
	Endpoint   string   `json:"endpoint"`
	PublicKey  string   `json:"publicKey"`
	Subnet     string   `json:"subnet"`
	Gateway    string   `json:"gateway"`
	AllowedIPs []string `json:"allowedIps"` // pushed to clients, default 0.0.0.0/0
	DNS        []string `json:"dns"`
	MTU        int      `json:"mtu"`
	Port       int      `json:"port"`
	TokenHash  string   `json:"tokenHash"`
	TokenSalt  string   `json:"tokenSalt"`
	Disabled   bool     `json:"disabled"`
}

// Binding is an issued key: one account on one node. Addresses are never
// reused after revocation so different users cannot share a tunnel IP.
type Binding struct {
	ID        string     `json:"id"`
	AccountID string     `json:"accountId"`
	Node      string     `json:"node"`
	PublicKey string     `json:"publicKey"`
	Address   string     `json:"address"` // host/32
	CreatedAt time.Time  `json:"createdAt"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
}

// Usage is a cumulative per-peer byte counter as reported by the node agent.
type Usage struct {
	Peer    string    `json:"peer"` // peer public key
	Node    string    `json:"node"`
	Rx      int64     `json:"rx"`
	Tx      int64     `json:"tx"`
	Updated time.Time `json:"updated"`
}

// AuditEntry records who did what, never secrets. Bounded by auditLimit.
type AuditEntry struct {
	Time   time.Time `json:"time"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Detail string    `json:"detail"`
}

const auditLimit = 1000

// DefaultQuota is the free-tier data allowance per account when unset.
const DefaultQuota int64 = 50 << 30 // 50 GiB/month is a placeholder policy

// Data is the on-disk shape.
type Data struct {
	Version  int          `json:"version"`
	Accounts []Account    `json:"accounts"`
	Nodes    []Node       `json:"nodes"`
	Bindings []Binding    `json:"bindings"`
	Usage    []Usage      `json:"usage"`
	Audit    []AuditEntry `json:"audit"`
}

// Store persists Data to a JSON file.
type Store struct {
	mu   sync.Mutex
	path string
	data Data
}

// Open loads (or creates) the store at path.
func Open(path string) (*Store, error) {
	s := &Store{path: path, data: Data{Version: 1}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if dir := filepath.Dir(path); dir != "" {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
		}
		return s, s.flush()
	}
	if err != nil {
		return nil, fmt.Errorf("read store: %w", err)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &s.data); err != nil {
			return nil, fmt.Errorf("parse store: %w", err)
		}
	}
	return s, nil
}

// flush writes the store atomically. Caller holds the mutex.
func (s *Store) flush() error {
	buf, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// hashToken returns salt and salted-sha256 hex of a bearer token.
func hashToken(token string) (salt, hash string) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failure is fatal for security; panic is appropriate
		// because continuing would silently weaken every token.
		panic("free-vpn: crypto/rand unavailable: " + err.Error())
	}
	salt = hex.EncodeToString(b[:])
	sum := sha256.Sum256(append(b[:], []byte(token)...))
	return salt, hex.EncodeToString(sum[:])
}

func checkToken(salt, hash, token string) bool {
	s, err := hex.DecodeString(salt)
	if err != nil {
		return false
	}
	sum := sha256.Sum256(append(s, []byte(token)...))
	return subtleEqual(hex.EncodeToString(sum[:]), hash)
}

func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

func randomID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("free-vpn: crypto/rand unavailable: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}

func newToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("free-vpn: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// CreateAccount mints a free-tier account and returns its bearer token once.
func (s *Store) CreateAccount() (Account, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token := newToken()
	salt, hash := hashToken(token)
	acc := Account{
		ID:        randomID("acct_"),
		Salt:      salt,
		TokenHash: hash,
		CreatedAt: time.Now().UTC(),
	}
	s.data.Accounts = append(s.data.Accounts, acc)
	s.audit("anonymous", "account.create", acc.ID)
	return acc, token, s.flush()
}

// AccountByToken resolves a bearer token to its account.
func (s *Store) AccountByToken(token string) (Account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.data.Accounts {
		if checkToken(a.Salt, a.TokenHash, token) {
			return a, true
		}
	}
	return Account{}, false
}

// Account returns an account by ID.
func (s *Store) Account(id string) (Account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.data.Accounts {
		if a.ID == id {
			return a, true
		}
	}
	return Account{}, false
}

// Accounts lists all accounts.
func (s *Store) Accounts() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Account(nil), s.data.Accounts...)
}

// DisableAccount blocks an account and revokes its bindings.
func (s *Store) DisableAccount(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	now := time.Now().UTC()
	for i := range s.data.Accounts {
		if s.data.Accounts[i].ID == id {
			s.data.Accounts[i].Disabled = true
			found = true
		}
	}
	if !found {
		return fmt.Errorf("account %s not found", id)
	}
	for i := range s.data.Bindings {
		if s.data.Bindings[i].AccountID == id && s.data.Bindings[i].RevokedAt == nil {
			s.data.Bindings[i].RevokedAt = &now
		}
	}
	s.audit("admin", "account.disable", id)
	return s.flush()
}

// SetNodeEndpoint updates a node's public endpoint (node self-service for
// home lines whose IP changes).
func (s *Store) SetNodeEndpoint(name, endpoint string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if endpoint == "" {
		return errors.New("endpoint is required")
	}
	for i := range s.data.Nodes {
		if s.data.Nodes[i].Name == name {
			changed := s.data.Nodes[i].Endpoint != endpoint
			s.data.Nodes[i].Endpoint = endpoint
			s.audit("node:"+name, "node.endpoint", endpoint)
			if changed {
				slog.Info("node endpoint updated", "node", name, "endpoint", endpoint)
			}
			return s.flush()
		}
	}
	return fmt.Errorf("node %s not found", name)
}

// SetQuota overrides an account's byte allowance (admin operation, tests).
func (s *Store) SetQuota(accountID string, bytes int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.Accounts {
		if s.data.Accounts[i].ID == accountID {
			s.data.Accounts[i].QuotaBytes = bytes
			s.audit("admin", "account.quota", accountID)
			return s.flush()
		}
	}
	return fmt.Errorf("account %s not found", accountID)
}

// UpsertNode adds or replaces a node and hashes its agent token in memory.
func (s *Store) UpsertNode(n Node, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n.Name == "" || n.Endpoint == "" || n.PublicKey == "" || n.Subnet == "" {
		return errors.New("node needs name, endpoint, publicKey and subnet")
	}
	if _, _, err := net.ParseCIDR(n.Subnet); err != nil {
		return fmt.Errorf("node %s: bad subnet: %w", n.Name, err)
	}
	salt, hash := hashToken(token)
	n.TokenSalt, n.TokenHash = salt, hash
	if n.MTU == 0 {
		n.MTU = 1420
	}
	for i := range s.data.Nodes {
		if s.data.Nodes[i].Name == n.Name {
			s.data.Nodes[i] = n
			s.audit("admin", "node.update", n.Name)
			return s.flush()
		}
	}
	s.data.Nodes = append(s.data.Nodes, n)
	s.audit("admin", "node.create", n.Name)
	return s.flush()
}

// Node returns a node by name.
func (s *Store) Node(name string) (Node, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.data.Nodes {
		if n.Name == name {
			return n, true
		}
	}
	return Node{}, false
}

// Nodes lists nodes.
func (s *Store) Nodes() []Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Node(nil), s.data.Nodes...)
}

// NodeByToken resolves a node agent token.
func (s *Store) NodeByToken(token string) (Node, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.data.Nodes {
		if checkToken(n.TokenSalt, n.TokenHash, token) {
			return n, true
		}
	}
	return Node{}, false
}

// IssueKey binds an account's public key to a node and allocates the next
// free address in the node subnet. Revoked addresses are never reused.
func (s *Store) IssueKey(accountID, nodeName, publicKey string) (Binding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	node, ok := s.findNode(nodeName)
	if !ok {
		return Binding{}, fmt.Errorf("node %s not found", nodeName)
	}
	if node.Disabled {
		return Binding{}, fmt.Errorf("node %s disabled", nodeName)
	}
	// Already bound: return the existing binding (idempotent re-issue).
	for _, b := range s.data.Bindings {
		if b.Node == nodeName && b.PublicKey == publicKey && b.RevokedAt == nil {
			return b, nil
		}
	}
	taken := map[string]bool{node.Gateway: true}
	for _, b := range s.data.Bindings {
		if b.Node == nodeName {
			taken[strings.SplitN(b.Address, "/", 2)[0]] = true
		}
	}
	free, err := firstFreeHost(node.Subnet, taken)
	if err != nil {
		return Binding{}, err
	}
	b := Binding{
		ID:        randomID("key_"),
		AccountID: accountID,
		Node:      nodeName,
		PublicKey: publicKey,
		Address:   free.String() + "/32",
		CreatedAt: time.Now().UTC(),
	}
	s.data.Bindings = append(s.data.Bindings, b)
	s.audit(accountID, "key.issue", b.Node+"/"+b.Address)
	return b, s.flush()
}

func (s *Store) findNode(name string) (Node, bool) {
	for _, n := range s.data.Nodes {
		if n.Name == name {
			return n, true
		}
	}
	return Node{}, false
}

// firstFreeHost returns the lowest unused host address in cidr.
func firstFreeHost(cidr string, taken map[string]bool) (net.IP, error) {
	ip, netw, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, err
	}
	base := ip.To4()
	if base == nil {
		return nil, errors.New("only IPv4 subnets are supported")
	}
	ones, bits := netw.Mask.Size()
	hostBits := bits - ones
	if hostBits > 16 {
		return nil, errors.New("subnet too large for a VPN")
	}
	count := int64(1) << hostBits
	network := binary.BigEndian.Uint32(ip.Mask(netw.Mask).To4())
	// Walk the address space once, from .1 (network) up to the broadcast
	// address, so every candidate differs from the previous one.
	for i := int64(1); i < count-1; i++ {
		cand := make(net.IP, 4)
		binary.BigEndian.PutUint32(cand, network+uint32(i))
		if !taken[cand.String()] {
			return cand, nil
		}
	}
	return nil, errors.New("subnet exhausted")
}

// RevokeKey marks a binding revoked by public key.
func (s *Store) RevokeKey(publicKey string) (Binding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for i := range s.data.Bindings {
		if s.data.Bindings[i].PublicKey == publicKey && s.data.Bindings[i].RevokedAt == nil {
			s.data.Bindings[i].RevokedAt = &now
			s.audit(s.data.Bindings[i].AccountID, "key.revoke", publicKey)
			return s.data.Bindings[i], s.flush()
		}
	}
	return Binding{}, errors.New("binding not found or already revoked")
}

// BindingsForAccount lists an account's bindings.
func (s *Store) BindingsForAccount(accountID string) []Binding {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Binding
	for _, b := range s.data.Bindings {
		if b.AccountID == accountID {
			out = append(out, b)
		}
	}
	return out
}

// Peer is one entry of the node's effective peer list.
type Peer struct {
	PublicKey string `json:"publicKey"`
	Address   string `json:"address"` // host/32
}

// NodePeers returns every non-revoked binding of a node.
func (s *Store) NodePeers(nodeName string) []Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Peer
	for _, b := range s.data.Bindings {
		if b.Node == nodeName && b.RevokedAt == nil {
			out = append(out, Peer{PublicKey: b.PublicKey, Address: b.Address})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

// AddUsage merges node-reported counters into the per-peer totals.
func (s *Store) AddUsage(nodeName string, peers map[string][2]int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for peer, v := range peers {
		var found bool
		for i := range s.data.Usage {
			if s.data.Usage[i].Peer == peer {
				// Node counters are cumulative-since-interface-start; keep the
				// maximum seen so restarts of the node never go backwards.
				if v[0] > s.data.Usage[i].Rx {
					s.data.Usage[i].Rx = v[0]
				}
				if v[1] > s.data.Usage[i].Tx {
					s.data.Usage[i].Tx = v[1]
				}
				s.data.Usage[i].Updated = now
				found = true
			}
		}
		if !found {
			s.data.Usage = append(s.data.Usage, Usage{
				Peer: peer, Node: nodeName,
				Rx: v[0], Tx: v[1], Updated: now,
			})
		}
	}
	return s.flush()
}

// UsageForAccount totals the counters of all live and revoked bindings of an
// account (revoked peers keep counting so quota cannot be reset by re-issuing).
func (s *Store) UsageForAccount(accountID string) (rx, tx int64, perKey map[string][2]int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	perKey = map[string][2]int64{}
	now := time.Now().UTC()
	for _, b := range s.data.Bindings {
		if b.AccountID != accountID {
			continue
		}
		for _, u := range s.data.Usage {
			if u.Peer == b.PublicKey {
				rx += u.Rx
				tx += u.Tx
				perKey[b.PublicKey] = [2]int64{u.Rx, u.Tx}
			}
		}
		_ = now
	}
	return rx, tx, perKey
}

// QuotaUsed reports the account's total bytes against its quota.
func (s *Store) QuotaUsed(accountID string) (used, quota int64) {
	s.mu.Lock()
	quota = DefaultQuota
	for _, a := range s.data.Accounts {
		if a.ID == accountID {
			if a.QuotaBytes > 0 {
				quota = a.QuotaBytes
			}
			break
		}
	}
	s.mu.Unlock()
	rx, tx, _ := s.UsageForAccount(accountID)
	return rx + tx, quota
}

// audit appends an entry. Caller holds the mutex.
func (s *Store) audit(actor, action, detail string) {
	s.data.Audit = append(s.data.Audit, AuditEntry{
		Time: time.Now().UTC(), Actor: actor, Action: action, Detail: detail,
	})
	if len(s.data.Audit) > auditLimit {
		s.data.Audit = s.data.Audit[len(s.data.Audit)-auditLimit:]
	}
}

// AuditTail returns the newest audit entries, newest last.
func (s *Store) AuditTail(n int) []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n > len(s.data.Audit) {
		n = len(s.data.Audit)
	}
	return append([]AuditEntry(nil), s.data.Audit[len(s.data.Audit)-n:]...)
}
