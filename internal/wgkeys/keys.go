// Package wgkeys generates WireGuard-compatible X25519 keypairs using only
// the standard library (crypto/ecdh, Go 1.20+).
//
// WireGuard keys are base64-encoded X25519 keys: the public key is the
// basepoint scalar multiplication of the private scalar, exactly what
// crypto/ecdh computes. No external dependency, no shelling out to wg.
package wgkeys

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
)

// PrivateKey is a WireGuard private key (32 raw bytes, base64 on the wire).
type PrivateKey struct {
	raw [32]byte
}

// PublicKey is a WireGuard public key (32 raw bytes, base64 on the wire).
type PublicKey struct {
	raw [32]byte
}

// GeneratePrivateKey creates a new random private key.
func GeneratePrivateKey() (PrivateKey, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return PrivateKey{}, fmt.Errorf("generate x25519 key: %w", err)
	}
	var k PrivateKey
	b := key.Bytes()
	if len(b) != 32 {
		return PrivateKey{}, fmt.Errorf("unexpected key length %d", len(b))
	}
	copy(k.raw[:], b)
	return k, nil
}

// Public returns the WireGuard public key for k (X25519 basepoint mult).
func (k PrivateKey) Public() (PublicKey, error) {
	priv, err := ecdh.X25519().NewPrivateKey(k.raw[:])
	if err != nil {
		return PublicKey{}, fmt.Errorf("load private key: %w", err)
	}
	var p PublicKey
	copy(p.raw[:], priv.PublicKey().Bytes())
	return p, nil
}

// ParsePrivateKey decodes a base64 WireGuard private key.
func ParsePrivateKey(s string) (PrivateKey, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return PrivateKey{}, fmt.Errorf("decode private key: %w", err)
	}
	if len(raw) != 32 {
		return PrivateKey{}, fmt.Errorf("private key must be 32 bytes, got %d", len(raw))
	}
	var k PrivateKey
	copy(k.raw[:], raw)
	return k, nil
}

// ParsePublicKey decodes a base64 WireGuard public key.
func ParsePublicKey(s string) (PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return PublicKey{}, fmt.Errorf("decode public key: %w", err)
	}
	if len(raw) != 32 {
		return PublicKey{}, fmt.Errorf("public key must be 32 bytes, got %d", len(raw))
	}
	var p PublicKey
	copy(p.raw[:], raw)
	return p, nil
}

// String renders the key the way wg(8) and wg-quick configs do.
func (k PrivateKey) String() string { return base64.StdEncoding.EncodeToString(k.raw[:]) }
func (p PublicKey) String() string  { return base64.StdEncoding.EncodeToString(p.raw[:]) }

// Derive performs X25519(private, peerPublic). It exists so tests can prove
// two independently generated keypairs agree on a shared secret.
func (k PrivateKey) Derive(peer PublicKey) ([]byte, error) {
	priv, err := ecdh.X25519().NewPrivateKey(k.raw[:])
	if err != nil {
		return nil, err
	}
	pub, err := ecdh.X25519().NewPublicKey(peer.raw[:])
	if err != nil {
		return nil, err
	}
	return priv.ECDH(pub)
}
