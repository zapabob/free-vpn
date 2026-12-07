//go:build linux

package client

import (
	"fmt"
	"os/exec"
	"strings"
)

// Linux kill switch via iptables: while it is on, only the tunnel interface,
// the VPN endpoint and loopback may leave the machine. Requires root.
//
// Chain layout (created by EnableKillSwitch, removed by DisableKillSwitch):
//
//	OUTPUT -j FREEVPN_KS
//	FREEVPN_KS -o lo -j RETURN
//	FREEVPN_KS -o <tunnel> -j RETURN
//	FREEVPN_KS -d <endpointIP> -j RETURN
//	FREEVPN_KS -j DROP

const ksChain = "FREEVPN_KS"

func iptables(args ...string) error {
	out, err := exec.Command("iptables", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("iptables %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// EnableKillSwitch installs the DROP-everything-else chain. iface may be
// empty; without it only the endpoint is allowed out.
func EnableKillSwitch(iface, endpointIP string) error {
	_ = iptables("-N", ksChain)
	_ = iptables("-F", ksChain)
	if iface != "" {
		if err := iptables("-A", ksChain, "-o", iface, "-j", "RETURN"); err != nil {
			return err
		}
	}
	if endpointIP != "" {
		if err := iptables("-A", ksChain, "-d", endpointIP, "-j", "RETURN"); err != nil {
			return err
		}
	}
	if err := iptables("-A", ksChain, "-o", "lo", "-j", "RETURN"); err != nil {
		return err
	}
	if err := iptables("-A", ksChain, "-j", "DROP"); err != nil {
		return err
	}
	return iptables("-A", "OUTPUT", "-j", ksChain)
}

// DisableKillSwitch unhooks and deletes the chain.
func DisableKillSwitch() error {
	_ = iptables("-D", "OUTPUT", "-j", ksChain)
	_ = iptables("-F", ksChain)
	return iptables("-X", ksChain)
}

// killSwitchIface reports the interface name the kill switch must allow.
func killSwitchIface(name string) string { return name }
