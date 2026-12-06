package wgkeys

import (
	"testing"
)

func TestGenerateAndPublic(t *testing.T) {
	priv, err := GeneratePrivateKey()
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	pub, err := priv.Public()
	if err != nil {
		t.Fatalf("public: %v", err)
	}
	if len(pub.String()) == 0 || len(pub.String()) != 44 { // base64 of 32 bytes + padding
		t.Fatalf("public key string length: %d", len(pub.String()))
	}
	// Deterministic: the same private key always yields the same public key.
	pub2, err := priv.Public()
	if err != nil {
		t.Fatal(err)
	}
	if pub.String() != pub2.String() {
		t.Fatal("public key derivation must be deterministic")
	}
}

func TestTwoPartiesAgreeOnSharedSecret(t *testing.T) {
	a, err := GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	b, err := GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	aPub, err := a.Public()
	if err != nil {
		t.Fatal(err)
	}
	bPub, err := b.Public()
	if err != nil {
		t.Fatal(err)
	}
	s1, err := a.Derive(bPub)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := b.Derive(aPub)
	if err != nil {
		t.Fatal(err)
	}
	if string(s1) != string(s2) {
		t.Fatal("X25519 agreement failed")
	}
	if len(s1) != 32 {
		t.Fatalf("shared secret length %d", len(s1))
	}
}

func TestParseRoundTrip(t *testing.T) {
	priv, err := GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := priv.Public()
	if err != nil {
		t.Fatal(err)
	}
	priv2, err := ParsePrivateKey(priv.String())
	if err != nil {
		t.Fatal(err)
	}
	pub2, err := ParsePublicKey(pub.String())
	if err != nil {
		t.Fatal(err)
	}
	if priv.String() != priv2.String() || pub.String() != pub2.String() {
		t.Fatal("round trip must be lossless")
	}
	if _, err := ParsePrivateKey("not-base64!!"); err == nil {
		t.Fatal("invalid base64 must be rejected")
	}
	if _, err := ParsePublicKey("aGk="); err == nil { // "hi", 2 bytes
		t.Fatal("wrong key length must be rejected")
	}
}
