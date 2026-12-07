//go:build linux

package client

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Linux tunnel bring-up via wg-quick. Cloud nodes (the MuseAI agent, CI
// runners, test rigs) use this path; Windows has its own manager.

const linuxConfDir = "/etc/wireguard"

// resolvconfAvailable reports whether wg-quick can set DNS. Without it,
// wg-quick rolls the whole tunnel back when the conf carries a DNS line.
func resolvconfAvailable() bool {
	for _, p := range []string{"/usr/bin/resolvconf", "/usr/sbin/resolvconf", "/bin/resolvconf"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	if _, err := exec.LookPath("resolvconf"); err == nil {
		return true
	}
	return false
}

// InstallTunnel installs the conf under /etc/wireguard and brings the tunnel
// up. Requires root. When resolfconf is missing the DNS line is dropped with
// a loud warning instead of letting wg-quick fail the whole bring-up.
func (t *Tunnel) InstallTunnel(confPath string) error {
	if err := os.MkdirAll(linuxConfDir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %v (run as root)", linuxConfDir, err)
	}
	raw, err := os.ReadFile(confPath)
	if err != nil {
		return err
	}
	if !resolvconfAvailable() && strings.Contains(string(raw), "DNS =") {
		raw = []byte(stripDNSLine(string(raw)))
		fmt.Fprintf(os.Stderr, "warning: resolvconf not found; dropping the DNS line so wg-quick can proceed (DNS stays on your system resolver)\n")
	}
	dst := filepath.Join(linuxConfDir, t.Name+".conf")
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		return fmt.Errorf("write %s: %v (run as root)", dst, err)
	}
	out, err := exec.Command("wg-quick", "up", t.Name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("wg-quick up %s: %w: %s", t.Name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// UninstallTunnel brings the tunnel down and removes its conf.
func (t *Tunnel) UninstallTunnel() error {
	out, err := exec.Command("wg-quick", "down", t.Name).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "is not a WireGuard interface") {
		return fmt.Errorf("wg-quick down %s: %w: %s", t.Name, err, strings.TrimSpace(string(out)))
	}
	if err := os.Remove(filepath.Join(linuxConfDir, t.Name+".conf")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Status reports whether the tunnel interface exists and its transfer
// counters. wgExe is ignored: wg-quick installs /usr/bin/wg.
func (t *Tunnel) Status(ctx context.Context, wgExe string) (bool, string, error) {
	_ = ctx
	out, err := exec.Command("wg", "show", t.Name, "transfer").CombinedOutput()
	if err != nil {
		return false, "", nil // interface absent = not active
	}
	hs, err := exec.Command("wg", "show", t.Name).CombinedOutput()
	active := false
	if err == nil && strings.Contains(string(hs), "latest handshake") &&
		!strings.Contains(string(hs), "latest handshake: (none)") {
		active = true
	}
	return active, strings.TrimSpace(string(out)), nil
}

// stripDNSLine removes the DNS line so wg-quick can run without resolvconf.
func stripDNSLine(conf string) string {
	var b strings.Builder
	for _, line := range strings.Split(conf, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "DNS =") {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}
