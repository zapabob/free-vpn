// Package tlsutil builds HTTP clients that trust a pinned CA bundle.
//
// The control plane normally serves a certificate from a private CA, so both
// the node agent and the client load that CA explicitly instead of relying
// on the system trust store. Pinning is mandatory for the node (it carries
// an agent token) and strongly recommended for the client.
package tlsutil

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"
	"time"
)

// HTTPClient returns an https client that trusts the CA in pemPath (in
// addition to the system roots). An empty pemPath keeps the system roots.
func HTTPClient(pemPath string, timeout time.Duration) (*http.Client, error) {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if pemPath != "" {
		pem, err := os.ReadFile(pemPath)
		if err != nil {
			return nil, fmt.Errorf("read ca cert %s: %w", pemPath, err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("ca cert %s contains no certificate", pemPath)
		}
		tlsCfg.RootCAs = pool
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			TLSClientConfig:     tlsCfg,
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
		},
	}, nil
}
