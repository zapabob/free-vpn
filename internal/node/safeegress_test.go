package node

import (
	"strings"
	"testing"
)

func TestIsolationRulesCoverPrivateSpace(t *testing.T) {
	rules := isolationRules("wg0", "192.168.1.0/24")
	joined := strings.Join(rules, "\n")
	for _, want := range []string{
		"-I FORWARD -i wg0 -d 10.0.0.0/8 -j DROP",
		"-I FORWARD -i wg0 -d 172.16.0.0/12 -j DROP",
		"-I FORWARD -i wg0 -d 192.168.0.0/16 -j DROP",
		"-I FORWARD -i wg0 -d 169.254.0.0/16 -j DROP",
		"-I FORWARD -i wg0 -d 100.64.0.0/10 -j DROP",
		"-I FORWARD -i wg0 -d 192.168.1.0/24 -j DROP",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing rule %q", want)
		}
	}
	// Insert (-I), not append: a later permissive rule must not re-open LAN.
	for _, r := range rules {
		if !strings.HasPrefix(r, "-I FORWARD") {
			t.Errorf("rules must be inserted, got %q", r)
		}
	}
}

func TestIsolationRulesWithoutLAN(t *testing.T) {
	rules := isolationRules("wg0", "")
	if len(rules) != len(privateRanges) {
		t.Fatalf("want %d rules, got %d", len(privateRanges), len(rules))
	}
}

func TestPeerRateRules(t *testing.T) {
	if got := peerRateRules("wg0", "10.8.0.2/32", 0); got != nil {
		t.Fatal("0 mbit must disable shaping")
	}
	if got := peerRateRules("wg0", "", 100); got != nil {
		t.Fatal("empty peer must produce no rules")
	}
	rules := peerRateRules("wg0", "10.8.0.2", 50)
	if len(rules) != 4 {
		t.Fatalf("want 4 tc rules, got %d", len(rules))
	}
	joined := strings.Join(rules, "\n")
	for _, want := range []string{
		"qdisc add dev wg0 root handle 1: htb default 99",
		"class add dev wg0 parent 1: classid 1:10 htb rate 50mbit ceil 50mbit",
		"filter add dev wg0 protocol ip parent 1:0 prio 1 u32 match ip dst 10.8.0.2 flowid 1:10",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q", want)
		}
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
