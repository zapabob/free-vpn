package node

import (
	"strings"
	"testing"
)

func TestIsolationRulesCoverPrivateSpace(t *testing.T) {
	rules := isolationRules("wg0", "192.168.1.0/24")
	joined := strings.Join(rules, "\n")
	for _, want := range []string{
		"iptables -I FORWARD -i wg0 -d 10.0.0.0/8 -j DROP",
		"iptables -I FORWARD -i wg0 -d 172.16.0.0/12 -j DROP",
		"iptables -I FORWARD -i wg0 -d 192.168.0.0/16 -j DROP",
		"iptables -I FORWARD -i wg0 -d 169.254.0.0/16 -j DROP",
		"iptables -I FORWARD -i wg0 -d 100.64.0.0/10 -j DROP",
		"iptables -I FORWARD -i wg0 -d 192.168.1.0/24 -j DROP",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing rule %q", want)
		}
	}
	// Insert (-I), not append: a later permissive rule must not re-open LAN.
	for _, r := range rules {
		if !strings.HasPrefix(r, "iptables -I FORWARD") {
			t.Errorf("rules must be inserted, got %q", r)
		}
	}
}

// Every rule must start with the tool that executes it: apply() runs
// fields[0] as the binary, and a bare "-I" or "qdisc" can never work.
func TestRulesStartWithExecutable(t *testing.T) {
	rules := append(isolationRules("wg0", "192.168.1.0/24"), rootRateRules("wg0")...)
	rules = append(rules, peerRateRules("wg0", "10.7.0.2", 500, 10)...)
	if len(rules) == 0 {
		t.Fatal("expected rules")
	}
	for _, r := range rules {
		bin := strings.Fields(r)[0]
		if bin != "iptables" && bin != "tc" {
			t.Errorf("rule %q starts with %q, not a tool", r, bin)
		}
	}
}

func TestIsolationRulesWithoutLAN(t *testing.T) {
	rules := isolationRules("wg0", "")
	if len(rules) != len(privateRanges) {
		t.Fatalf("want %d rules, got %d", len(privateRanges), len(rules))
	}
}

func TestRootRateRules(t *testing.T) {
	rules := rootRateRules("wg0")
	joined := strings.Join(rules, "\n")
	// replace, not add: the agent re-applies every cycle.
	for _, want := range []string{
		"tc qdisc replace dev wg0 root handle 1: htb default 99",
		"tc class replace dev wg0 parent 1: classid 1:99 htb rate 10000mbit",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestPeerRateRules(t *testing.T) {
	if got := peerRateRules("wg0", "10.8.0.2/32", 0, 10); got != nil {
		t.Fatal("0 mbit must disable shaping")
	}
	if got := peerRateRules("wg0", "", 100, 10); got != nil {
		t.Fatal("empty peer must produce no rules")
	}
	if got := peerRateRules("wg0", "10.8.0.2", 100, 0); got != nil {
		t.Fatal("class 0 would collide with the root handle")
	}
	rules := peerRateRules("wg0", "10.8.0.2", 50, 10)
	if len(rules) != 2 {
		t.Fatalf("want 2 tc rules, got %d", len(rules))
	}
	joined := strings.Join(rules, "\n")
	for _, want := range []string{
		"tc class replace dev wg0 parent 1: classid 1:10 htb rate 50mbit ceil 50mbit",
		"tc filter replace dev wg0 protocol ip parent 1:0 prio 1 u32 match ip dst 10.8.0.2 flowid 1:10",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q", want)
		}
	}
	// Different peers must land in different classes, or they share a cap.
	other := strings.Join(peerRateRules("wg0", "10.8.0.3", 50, 11), "\n")
	if !strings.Contains(other, "classid 1:11") {
		t.Error("each peer needs its own class")
	}
}

func TestSafeEgressEnabledDefault(t *testing.T) {
	var c Config
	if !c.safeEgressEnabled() {
		t.Fatal("safe egress must default to on")
	}
	off := false
	c.SafeEgress = &off
	if c.safeEgressEnabled() {
		t.Fatal("explicit false must disable it")
	}
}
