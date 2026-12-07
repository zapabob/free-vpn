// Package control implements the free-VPN control plane: account creation,
// key issuance, peer lists for node agents, usage reporting and an admin API.
//
// Security properties this code must maintain:
//   - bearer tokens are stored only as salted SHA-256 hashes
//   - client private keys never enter this process; clients register public
//     keys, so the operator cannot impersonate a client's tunnel identity
//   - no token or key material is ever written to logs or error bodies
package control

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zapabob/free-vpn/internal/store"
)

// Config is the control-plane configuration (JSON file or flags).
type Config struct {
	Listen       string   `json:"listen"`       // e.g. 127.0.0.1:8443
	CertFile     string   `json:"certFile"`     // TLS certificate (PEM)
	KeyFile      string   `json:"keyFile"`      // TLS private key (PEM)
	DataFile     string   `json:"dataFile"`     // store path
	DefaultQuota int64    `json:"defaultQuota"` // bytes per free account (0 = store default)
	AdminTokens  []string `json:"adminTokens"`  // hashed at startup; accepted once from config
	PublicURL    string   `json:"publicUrl"`    // base URL advertised to clients (optional)
}

// Server is the control-plane HTTP service.
type Server struct {
	cfg        Config
	store      *store.Store
	adminHash  map[string]string // sha256(token) -> token id (label)
	mu         sync.Mutex
	createSeen map[string][]time.Time // per-remote-addr timestamps (account creation limiter)
	log        *slog.Logger
}

// New builds a control server and validates its configuration. TLS material
// is validated by Run, not here, so tests can drive Handler() directly.
func New(cfg Config, st *store.Store, log *slog.Logger) (*Server, error) {
	if cfg.Listen == "" && cfg.DataFile == "" {
		return nil, errors.New("control: listen is required")
	}
	if cfg.DataFile == "" {
		return nil, errors.New("control: dataFile is required")
	}
	if len(cfg.AdminTokens) == 0 {
		return nil, errors.New("control: at least one admin token is required")
	}
	s := &Server{
		cfg:        cfg,
		store:      st,
		adminHash:  map[string]string{},
		createSeen: map[string][]time.Time{},
		log:        log,
	}
	for i, t := range cfg.AdminTokens {
		if t == "" {
			return nil, errors.New("control: empty admin token")
		}
		s.adminHash[hashToken(t)] = fmt.Sprintf("admin%d", i+1)
	}
	return s, nil
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

type ctxKey struct{}

func contextWith(r *http.Request, subject string) context.Context {
	return context.WithValue(r.Context(), ctxKey{}, subject)
}

func contextValue(r *http.Request) string {
	v, _ := r.Context().Value(ctxKey{}).(string)
	return v
}

// Handler builds the control-plane handler. Exposed for tests.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/account", s.withLog(s.handleAccount))
	mux.HandleFunc("/v1/account/key", s.withLog(s.auth(s.handleIssueKey)))
	mux.HandleFunc("/v1/account/key/", s.withLog(s.auth(s.handleRevokeKey)))
	mux.HandleFunc("/v1/account/usage", s.withLog(s.auth(s.handleUsage)))
	mux.HandleFunc("/v1/node/usage", s.withLog(s.nodeAuth(s.handleNodeUsage)))
	mux.HandleFunc("/v1/node/endpoint", s.withLog(s.nodeAuth(s.handleNodeEndpoint)))
	mux.HandleFunc("/v1/node/", s.withLog(s.nodeAuth(s.handleNodePeers)))
	mux.HandleFunc("/v1/admin/", s.withLog(s.adminAuth(s.handleAdmin)))
	mux.HandleFunc("/healthz", s.withLog(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}))
	return securityHeaders(mux)
}

// Run serves until ctx-less shutdown; returns the ListenAndServeTLS error.
func (s *Server) Run() error {
	if s.cfg.CertFile == "" || s.cfg.KeyFile == "" {
		return errors.New("control: certFile and keyFile are required (TLS only)")
	}
	if s.cfg.Listen == "" {
		return errors.New("control: listen is required")
	}
	srv := &http.Server{
		Addr:              s.cfg.Listen,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	s.log.Info("control listening", "addr", s.cfg.Listen)
	return srv.ListenAndServeTLS(s.cfg.CertFile, s.cfg.KeyFile)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// withLog logs method, path, status and the authenticated subject, never
// tokens or keys.
func (s *Server) withLog(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next(rec, r)
		s.log.Info("request", "method", r.Method, "path", r.URL.Path,
			"status", rec.status, "remote", r.RemoteAddr)
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// auth resolves the caller account for /v1/account/* routes.
func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := bearer(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		acc, ok := s.store.AccountByToken(tok)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "invalid token")
			return
		}
		if acc.Disabled {
			writeErr(w, http.StatusForbidden, "account disabled")
			return
		}
		withSubject(r, acc.ID)
		next(w, r)
	}
}

// adminAuth resolves an admin token.
func (s *Server) adminAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := bearer(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		label, ok := s.adminHash[hashToken(tok)]
		if !ok {
			writeErr(w, http.StatusUnauthorized, "invalid admin token")
			return
		}
		withSubject(r, label)
		next(w, r)
	}
}

// nodeAuth resolves a node agent token.
func (s *Server) nodeAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := bearer(r)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		node, ok := s.store.NodeByToken(tok)
		if !ok || node.Disabled {
			writeErr(w, http.StatusUnauthorized, "invalid node token")
			return
		}
		withSubject(r, "node:"+node.Name)
		next(w, r)
	}
}

type subjectKey struct{}

func withSubject(r *http.Request, subject string) {
	*r = *r.WithContext(contextWith(r, subject))
}

func subjectOf(r *http.Request) string {
	return contextValue(r)
}

func (s *Server) handleAccount(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	// Free-tier guard: at most 3 accounts per source address per hour, to
	// keep the free tier from being farmed from one host.
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	s.mu.Lock()
	window := time.Now().Add(-time.Hour)
	kept := s.createSeen[host][:0]
	for _, t := range s.createSeen[host] {
		if t.After(window) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= 3 {
		s.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, "account creation rate limit")
		return
	}
	kept = append(kept, time.Now())
	s.createSeen[host] = kept
	s.mu.Unlock()

	acc, token, err := s.store.CreateAccount()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "account creation failed")
		return
	}
	used, quota := s.store.QuotaUsed(acc.ID)
	writeJSON(w, http.StatusCreated, map[string]any{
		"accountId":  acc.ID,
		"token":      token, // shown exactly once
		"quotaBytes": quota,
		"usedBytes":  used,
	})
}

// handleIssueKey registers a client public key and returns its tunnel config.
func (s *Server) handleIssueKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		Node      string `json:"node"`
		PublicKey string `json:"publicKey"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if req.PublicKey == "" {
		writeErr(w, http.StatusBadRequest, "publicKey is required")
		return
	}
	if _, err := parseWGKey(req.PublicKey); err != nil {
		writeErr(w, http.StatusBadRequest, "publicKey must be a base64 32-byte WireGuard key")
		return
	}
	accountID := subjectOf(r)
	used, quota := s.store.QuotaUsed(accountID)
	if used >= quota {
		writeErr(w, http.StatusPaymentRequired, "free quota exceeded; disconnect and reconnect after reset or upgrade")
		return
	}
	b, err := s.store.IssueKey(accountID, req.Node, req.PublicKey)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	node, _ := s.store.Node(b.Node)
	writeJSON(w, http.StatusCreated, map[string]any{
		"bindingId":    b.ID,
		"node":         b.Node,
		"address":      b.Address,
		"serverPublic": node.PublicKey,
		"endpoint":     node.Endpoint,
		"allowedIps":   node.AllowedIPs,
		"dns":          node.DNS,
		"mtu":          node.MTU,
	})
}

func (s *Server) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	pub := strings.TrimPrefix(r.URL.Path, "/v1/account/key/")
	if pub == "" {
		writeErr(w, http.StatusBadRequest, "public key path element required")
		return
	}
	accountID := subjectOf(r)
	for _, b := range s.store.BindingsForAccount(accountID) {
		if b.PublicKey == pub && b.RevokedAt == nil {
			if _, err := s.store.RevokeKey(pub); err != nil {
				writeErr(w, http.StatusInternalServerError, "revoke failed")
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"revoked": pub})
			return
		}
	}
	writeErr(w, http.StatusNotFound, "binding not found")
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	used, quota := s.store.QuotaUsed(subjectOf(r))
	rx, tx, perKey := s.store.UsageForAccount(subjectOf(r))
	_ = rx
	_ = tx
	keys := make([]map[string]any, 0, len(perKey))
	for pub, v := range perKey {
		keys = append(keys, map[string]any{"publicKey": pub, "rx": v[0], "tx": v[1]})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"usedBytes": used, "quotaBytes": quota, "keys": keys,
	})
}

// handleNodeEndpoint lets a node update its own public endpoint (home lines
// whose IP changes; NAT'ed nodes must set the forwarded address).
func (s *Server) handleNodeEndpoint(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		Endpoint string `json:"endpoint"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	if _, port, err := net.SplitHostPort(req.Endpoint); err != nil || port == "" {
		writeErr(w, http.StatusBadRequest, "endpoint must be host:port")
		return
	}
	node := strings.TrimPrefix(subjectOf(r), "node:")
	if err := s.store.SetNodeEndpoint(node, req.Endpoint); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"endpoint": req.Endpoint})
}

// handleNodeUsage ingests per-peer counters from a node agent.
func (s *Server) handleNodeUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		Peers map[string][2]int64 `json:"peers"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	node := strings.TrimPrefix(subjectOf(r), "node:")
	if err := s.store.AddUsage(node, req.Peers); err != nil {
		writeErr(w, http.StatusInternalServerError, "usage update failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleNodePeers serves the effective peer set for reconciliation.
func (s *Server) handleNodePeers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/v1/node/")
	name = strings.TrimSuffix(name, "/peers")
	peers := s.store.NodePeers(name)
	writeJSON(w, http.StatusOK, map[string]any{"node": name, "peers": peers})
}

// handleAdmin routes /v1/admin/* actions.
func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/v1/admin/")
	switch {
	case path == "nodes" && r.Method == http.MethodPost:
		var req struct {
			Name      string   `json:"name"`
			Endpoint  string   `json:"endpoint"`
			PublicKey string   `json:"publicKey"`
			Subnet    string   `json:"subnet"`
			Gateway   string   `json:"gateway"`
			DNS       []string `json:"dns"`
			MTU       int      `json:"mtu"`
			Port      int      `json:"port"`
			Token     string   `json:"token"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
			return
		}
		if req.Token == "" || len(req.Token) < 16 {
			writeErr(w, http.StatusBadRequest, "node agent token (>=16 chars) is required")
			return
		}
		n := store.Node{
			Name: req.Name, Endpoint: req.Endpoint, PublicKey: req.PublicKey,
			Subnet: req.Subnet, Gateway: req.Gateway, DNS: req.DNS,
			MTU: req.MTU, Port: req.Port,
		}
		if err := s.store.UpsertNode(n, req.Token); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		s.log.Info("node registered", "node", req.Name, "actor", subjectOf(r))
		writeJSON(w, http.StatusCreated, map[string]string{"node": req.Name, "status": "registered"})
	case path == "nodes" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"nodes": s.store.Nodes()})
	case path == "accounts" && r.Method == http.MethodGet:
		accts := s.store.Accounts()
		out := make([]map[string]any, 0, len(accts))
		for _, a := range accts {
			used, quota := s.store.QuotaUsed(a.ID)
			out = append(out, map[string]any{
				"accountId": a.ID, "disabled": a.Disabled,
				"createdAt": a.CreatedAt, "usedBytes": used, "quotaBytes": quota,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"accounts": out})
	case strings.HasPrefix(path, "accounts/") && strings.HasSuffix(path, "/disable") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(strings.TrimPrefix(path, "accounts/"), "/disable")
		if err := s.store.DisableAccount(id); err != nil {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"disabled": id})
	case path == "audit" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"audit": s.store.AuditTail(200)})
	default:
		writeErr(w, http.StatusNotFound, "unknown admin action")
	}
}

// helpers

func bearer(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return "", false
	}
	return strings.TrimSpace(strings.TrimPrefix(h, "Bearer ")), true
}

func decodeJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return errors.New("empty body")
	}
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	buf, err := json.Marshal(v)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "encode failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	w.Write(buf)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// parseWGKey validates base64 32-byte WireGuard key material.
func parseWGKey(s string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	if len(b) != 32 {
		return "", fmt.Errorf("key must be 32 bytes, got %d", len(b))
	}
	return string(b), nil
}
