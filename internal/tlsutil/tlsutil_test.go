package tlsutil

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeTestCA generates a throwaway CA with the standard library only.
func writeTestCA(path string) error {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	tpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "free-vpn-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	return os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
}

// TestHTTPClientGarbagePEMFails: a CA file that holds no parseable
// certificate must fail closed rather than silently falling back to the
// system trust store.
func TestHTTPClientGarbagePEMFails(t *testing.T) {
	pem := `-----BEGIN CERTIFICATE-----
MIIBhTCCASugAwIBAgIRAIIQhFr1vSJXZJiRzZ0NEZkwCgYIKoZIzj0EAwIwCTEH
-----END CERTIFICATE-----
`
	dir := t.TempDir()
	path := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(path, []byte(pem), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := HTTPClient(path, 5*time.Second); err == nil {
		t.Fatal("a CA file with no certificate must be rejected")
	}
}

func TestHTTPClientMissingCAFails(t *testing.T) {
	if _, err := HTTPClient(filepath.Join(t.TempDir(), "missing.crt"), time.Second); err == nil {
		t.Fatal("a missing CA file must be an error, not a silent system-trust fallback")
	}
}

// TestHTTPClientRealCA: generate a real CA at test time? crypto/x509 can
// create one without external deps, proving the happy path end to end.
func TestHTTPClientRealCA(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ca.crt")
	if err := writeTestCA(path); err != nil {
		t.Fatalf("test ca: %v", err)
	}
	c, err := HTTPClient(path, 5*time.Second)
	if err != nil {
		t.Fatalf("real CA must be accepted: %v", err)
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.TLSClientConfig.RootCAs == nil {
		t.Fatal("the pinned CA must be in the transport")
	}
	if tr.TLSClientConfig.MinVersion == 0 {
		t.Fatal("TLS minimum version must be enforced")
	}
	if c.Timeout != 5*time.Second {
		t.Fatal("timeout must be honoured")
	}
}

func TestHTTPClientWithoutCAPath(t *testing.T) {
	c, err := HTTPClient("", 5*time.Second)
	if err != nil {
		t.Fatalf("no CA path must keep system roots: %v", err)
	}
	if c.Transport.(*http.Transport).TLSClientConfig.RootCAs != nil {
		t.Fatal("without a pinned CA the pool stays nil (system roots)")
	}
}
