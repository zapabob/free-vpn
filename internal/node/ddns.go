// ddns.go — public endpoint tracking for home-line nodes.
//
// A VPS keeps its address; a home line does not. When the node's public IP
// changes, the control plane still advertises the old endpoint and clients
// handshake against a dead address. This watcher detects the change and
// re-registers, so a MuseAI-style agent keeps working across DHCP renewals.
package node

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const endpointCheckEvery = 5 * time.Minute

// publicIP discovers this node's outward address. Empty when unreachable.
func publicIP(ctx context.Context, client *http.Client) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.ipify.org", nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil {
		return "", err
	}
	ip := strings.TrimSpace(string(raw))
	if net.ParseIP(ip) == nil {
		return "", fmt.Errorf("unexpected ip echo %q", ip)
	}
	return ip, nil
}

// cgnat is 100.64.0.0/10 (RFC 6598); Go's IsPrivate does not cover it.
var cgnat = func() *net.IPNet {
	_, n, _ := net.ParseCIDR("100.64.0.0/10")
	return n
}()

// isRoutablePublic reports whether ip is a global unicast address, i.e. not
// private/loopback/link-local/CGNAT. A home node behind NAT shows a public
// address here but the endpoint is the forwarded one, not this address.
func isRoutablePublic(ip string) bool {
	p := net.ParseIP(ip)
	if p == nil {
		return false
	}
	return p.IsGlobalUnicast() && !p.IsPrivate() && !p.IsLoopback() &&
		!p.IsLinkLocalUnicast() && !p.IsLinkLocalMulticast() &&
		!p.IsInterfaceLocalMulticast() && !cgnat.Contains(p)
}

// endpointChanged compares the echo with the currently configured endpoint.
func endpointChanged(cfgEndpoint, echoIP string) bool {
	host, _, err := net.SplitHostPort(cfgEndpoint)
	if err != nil {
		return false
	}
	return host != echoIP
}

// endpointIsOverlay reports whether the configured endpoint is a deliberate
// overlay address (Tailscale, LAN, loopback) rather than a home line's public
// IP. Overwriting such an endpoint with the public IP breaks reachability:
// the overlay works without port forwarding, the public IP does not.
func endpointIsOverlay(cfgEndpoint string) bool {
	host, _, err := net.SplitHostPort(cfgEndpoint)
	if err != nil {
		return false
	}
	if net.ParseIP(host) == nil {
		return false // DNS name: the DDNS watcher may keep tracking it
	}
	return !isRoutablePublic(host)
}

// watchEndpoint re-registers the endpoint whenever the public IP changes.
func (a *Agent) watchEndpoint(ctx context.Context) {
	// An overlay endpoint (Tailscale/private) is owned by whoever configured
	// it. Replacing it with the public IP makes clients dial an address that
	// has no port forward, which showed up as a 20s handshake timeout.
	if endpointIsOverlay(a.cfg.Endpoint) {
		a.log.Info("endpoint is an overlay address; DDNS watcher disabled",
			"endpoint", a.cfg.Endpoint)
		return
	}
	t := time.NewTicker(endpointCheckEvery)
	defer t.Stop()
	run := func() {
		ip, err := publicIP(ctx, a.http)
		if err != nil {
			a.log.Warn("endpoint check failed", "err", err)
			return
		}
		if !isRoutablePublic(ip) {
			a.log.Warn("public address is not routable; set the forwarded endpoint manually",
				"ip", ip)
			return
		}
		if !endpointChanged(a.cfg.Endpoint, ip) {
			return
		}
		newEndpoint := net.JoinHostPort(ip, fmt.Sprint(a.cfg.ListenPort()))
		var out map[string]any
		if err := a.call(ctx, http.MethodPost, "/v1/node/endpoint",
			map[string]string{"endpoint": newEndpoint}, &out); err != nil {
			a.log.Warn("endpoint re-registration failed", "err", err)
			return
		}
		a.log.Info("public address changed; endpoint re-registered",
			"old", a.cfg.Endpoint, "new", newEndpoint)
		a.cfg.Endpoint = newEndpoint
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}
