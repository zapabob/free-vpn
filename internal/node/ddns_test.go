package node

import "testing"

func TestIsRoutablePublic(t *testing.T) {
	for _, ok := range []string{"153.243.212.135", "1.1.1.1", "8.8.8.8"} {
		if !isRoutablePublic(ok) {
			t.Errorf("%s must be routable", ok)
		}
	}
	for _, no := range []string{
		"10.0.0.5", "192.168.1.4", "172.19.6.5",
		"127.0.0.1", "169.254.1.1", "100.64.0.1", "not-an-ip", "",
	} {
		if isRoutablePublic(no) {
			t.Errorf("%s must not be routable", no)
		}
	}
}

func TestEndpointChanged(t *testing.T) {
	if !endpointChanged("203.0.113.9:51820", "198.51.100.7") {
		t.Error("a different IP must count as a change")
	}
	if endpointChanged("203.0.113.9:51820", "203.0.113.9") {
		t.Error("the same IP must not count as a change")
	}
	// Malformed endpoints must not trigger churn.
	if endpointChanged("no-port", "198.51.100.7") {
		t.Error("an unparsable endpoint must not report a change")
	}
}

func TestEndpointIsOverlay(t *testing.T) {
	for _, yes := range []string{
		"100.91.183.75:51820", // Tailscale (CGNAT)
		"192.168.1.5:51820",
		"10.0.0.9:51820",
		"127.0.0.1:51820",
	} {
		if !endpointIsOverlay(yes) {
			t.Errorf("%s is a deliberate overlay address; DDNS must not overwrite it", yes)
		}
	}
	for _, no := range []string{
		"153.243.212.135:51820", // a home line's public IP
		"vpn.example.com:51820", // DNS name: DDNS may keep tracking it
		"no-port",
	} {
		if endpointIsOverlay(no) {
			t.Errorf("%s must stay owned by the DDNS watcher", no)
		}
	}
}
