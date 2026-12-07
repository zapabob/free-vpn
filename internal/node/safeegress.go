// safeegress.go — node-side guard rails for lending a home line to agents.
//
// When the node runs on a home network, tunnel peers must NOT be able to
// reach the LAN (router, NAS, printers) and must NOT be able to saturate the
// line. Two rules do most of the work:
//
//  1. isolation: tunnel traffic destined for private/link-local space is
//     dropped, and traffic toward the node's own LAN subnet is dropped too
//  2. pacing: a per-peer egress ceiling (tc) keeps one agent from eating the
//     whole uplink
//
// Both are pure rule generation plus a thin exec layer, so the rules can be
// unit-tested without touching a live kernel.
package node

import (
	"fmt"
	"net"
	"os/exec"
	"strings"
)

// privateRanges are addresses a tunnel peer must never reach through us:
// RFC1918, CGNAT, link-local, loopback and the node's own LAN space.
var privateRanges = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"169.254.0.0/16",
	"127.0.0.0/8",
	"100.64.0.0/10",
	"0.0.0.0/8",
	"224.0.0.0/4",
	"240.0.0.0/4",
}

// isolationRules returns the iptables FORWARD rules that keep tunnel peers
// out of private space. They are inserted at the top of FORWARD so later
// permissive rules cannot re-open the LAN. Each rule is a complete command
// line: the exec layer runs fields[0] as the binary, so omitting "iptables"
// made every rule fail with `exec: "-I": executable file not found`.
func isolationRules(iface, lanSubnet string) []string {
	var out []string
	dsts := append([]string{}, privateRanges...)
	if lanSubnet != "" {
		dsts = append(dsts, lanSubnet)
	}
	for _, d := range dsts {
		out = append(out, fmt.Sprintf("iptables -I FORWARD -i %s -d %s -j DROP", iface, d))
	}
	return out
}

// rootRateRules creates the HTB root qdisc and the unshaped default class.
// replace (not add) keeps reconciliation idempotent: the agent re-applies
// every cycle and `add` fails with an exclusivity error after the first run.
func rootRateRules(iface string) []string {
	return []string{
		fmt.Sprintf("tc qdisc replace dev %s root handle 1: htb default 99", iface),
		fmt.Sprintf("tc class replace dev %s parent 1: classid 1:99 htb rate 10000mbit", iface),
	}
}

// peerRateRules builds the tc shaping rules for one peer's tunnel address.
// classID must be unique per peer: sharing one class would cap the sum of all
// peers instead of each peer. The rate is in mbit; 0 disables shaping.
func peerRateRules(iface, peerAddr string, mbit, classID int) []string {
	if mbit <= 0 || peerAddr == "" || classID <= 0 {
		return nil
	}
	return []string{
		fmt.Sprintf("tc class replace dev %s parent 1: classid 1:%d htb rate %dmbit ceil %dmbit", iface, classID, mbit, mbit),
		fmt.Sprintf("tc filter replace dev %s protocol ip parent 1:0 prio 1 u32 match ip dst %s flowid 1:%d", iface, peerAddr, classID),
	}
}

// apply runs a rule list through iptables/tc and returns the failure count.
// Missing tools are a warning, not a fatal error: the node still works, just
// unguarded. The caller must not claim isolation when this returns failures.
func (a *Agent) apply(rules []string) (failed int) {
	for _, r := range rules {
		f := strings.Fields(r)
		if len(f) == 0 {
			continue
		}
		cmd := exec.Command(f[0], f[1:]...)
		if out, err := cmd.CombinedOutput(); err != nil {
			failed++
			// Keep both: err carries the exit status, out carries the
			// tool's own message (often empty for tc/iptables failures).
			a.log.Warn("safe-egress rule failed", "rule", r, "err", err,
				"output", strings.TrimSpace(string(out)))
		}
	}
	return failed
}

// ensureSafeEgress installs isolation once (idempotent) and per-peer pacing
// for every active peer.
func (a *Agent) ensureSafeEgress() {
	if a.cfg.DryRun {
		return
	}
	a.safeOnce.Do(func() {
		rules := isolationRules(a.cfg.Interface, a.lanSubnet())
		if failed := a.apply(rules); failed > 0 {
			a.log.Error("safe egress: LAN isolation incomplete",
				"failed", failed, "total", len(rules))
		} else if len(rules) > 0 {
			a.log.Info("safe egress: tunnel peers isolated from private space",
				"iface", a.cfg.Interface, "lan", a.lanSubnet(), "rules", len(rules))
		}
	})
	if a.cfg.PeerRateMbps <= 0 {
		return
	}
	a.paceOnce.Do(func() {
		a.apply(rootRateRules(a.cfg.Interface))
	})
	for i, p := range a.lastPeers {
		// Unique class per peer, otherwise the peers share one ceiling.
		classID := 10 + i
		a.apply(peerRateRules(a.cfg.Interface, strings.SplitN(p.Address, "/", 2)[0], a.cfg.PeerRateMbps, classID))
	}
}

// lanSubnet derives the node's own LAN prefix from its default route so
// peers cannot reach the home network even if it is not RFC1918.
func (a *Agent) lanSubnet() string {
	if a.lanCached != "" {
		return a.lanCached
	}
	out, err := exec.Command("ip", "-4", "route", "show", "default").CombinedOutput()
	if err == nil {
		// "default via 192.168.1.1 dev eth0 ..." -> look up the iface subnet
		dev := ""
		for _, f := range strings.Fields(string(out)) {
			if f == "dev" {
				dev = ""
				continue
			}
			if dev == "" {
				dev = f
			}
		}
		if dev != "" {
			addr, err := exec.Command("ip", "-4", "-brief", "addr", "show", dev).CombinedOutput()
			if err == nil {
				fields := strings.Fields(string(addr))
				if len(fields) >= 3 && strings.Contains(fields[2], "/") {
					_, ipnet, err := net.ParseCIDR(fields[2])
					if err == nil {
						a.lanCached = ipnet.String()
						return a.lanCached
					}
				}
			}
		}
	}
	return ""
}
