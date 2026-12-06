//go:build windows

package client

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Windows tunnel lifecycle uses the official WireGuard for Windows manager
// (wireguard.exe), which installs a per-tunnel Windows service. The client
// therefore runs elevated only for the connect/disconnect actions.

func wireguardExe() string {
	if p := os.Getenv("WIREGUARD_EXE"); p != "" {
		return p
	}
	return `C:\Program Files\WireGuard\wireguard.exe`
}

// wgDir is the WireGuard installation root that holds the per-tunnel
// configurations.
func wgDir() string {
	if d := os.Getenv("WIREGUARD_DIR"); d != "" {
		return d
	}
	return `C:\Program Files\WireGuard`
}

// InstallTunnel copies confPath into the WireGuard configurations folder and
// installs the tunnel service. Requires elevation.
func (t *Tunnel) InstallTunnel(confPath string) error {
	dir := filepath.Join(wgDir(), "Data", "Configurations")
	dst := filepath.Join(dir, t.Name+".conf")
	// A non-elevated process cannot write under Program Files; report that
	// clearly instead of surfacing a confusing MkdirAll error.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cannot write the WireGuard configurations folder %s: %v (run elevated)", dir, err)
	}
	raw, err := os.ReadFile(confPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		return fmt.Errorf("write %s: %v (run elevated)", dst, err)
	}
	cmd := exec.Command(wireguardExe(), "/installtunnelservice", dst)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("installtunnelservice: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// UninstallTunnel removes the tunnel service.
func (t *Tunnel) UninstallTunnel() error {
	cmd := exec.Command(wireguardExe(), "/uninstalltunnelservice", t.Name)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("uninstalltunnelservice: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Status reports whether the tunnel service is running and its latest
// transfer counters. wgExe may be empty to skip counters.
func (t *Tunnel) Status(ctx context.Context, wgExe string) (active bool, transfer string, err error) {
	active, err = serviceRunning("WireGuardTunnel$" + t.Name)
	if err != nil {
		return false, "", err
	}
	if !active || wgExe == "" {
		return active, "", nil
	}
	out, err := exec.CommandContext(ctx, wgExe, "show", t.Name, "transfer").CombinedOutput()
	if err != nil {
		// The service state is authoritative even when wg.exe is absent.
		return active, "", nil
	}
	return active, strings.TrimSpace(string(out)), nil
}

// serviceRunning checks a Windows service state through sc.exe.
func serviceRunning(name string) (bool, error) {
	out, err := exec.Command("sc", "query", name).CombinedOutput()
	if err != nil {
		// sc exits non-zero when the service does not exist.
		return false, nil
	}
	return strings.Contains(string(out), "RUNNING"), nil
}

// EnableKillSwitch blocks outbound traffic except the tunnel subnets and the
// VPN endpoint, so a dropped tunnel cannot leak. Requires elevation. Rules are
// named so DisableKillSwitch removes exactly what it created.
func EnableKillSwitch(endpointIP string, allowedIPs []string) error {
	allow := map[string]bool{endpointIP: true}
	for _, cidr := range allowedIPs {
		allow[cidr] = true
	}
	add := func(name string, args ...string) error {
		out, err := exec.Command("netsh", args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("netsh: %w: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := add("FreeVPN-KillSwitch-Block-Out", "advfirewall", "firewall", "add", "rule",
		"name=FreeVPN-KillSwitch-Block-Out", "dir=out", "action=block", "enable=yes"); err != nil {
		return err
	}
	for cidr := range allow {
		if cidr == "" {
			continue
		}
		name := "FreeVPN-KillSwitch-Allow-" + cidr
		if err := add(name, "advfirewall", "firewall", "add", "rule",
			"name="+name, "dir=out", "action=allow", "enable=yes", "remoteip="+cidr); err != nil {
			return err
		}
	}
	return nil
}

// DisableKillSwitch removes every rule the kill switch created.
func DisableKillSwitch() error {
	out, err := exec.Command("netsh", "advfirewall", "firewall", "show", "rule", "name=all").CombinedOutput()
	if err != nil {
		return fmt.Errorf("netsh show: %w: %s", err, strings.TrimSpace(string(out)))
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		i := strings.Index(line, "FreeVPN-KillSwitch-")
		if i < 0 {
			continue
		}
		name := strings.TrimSpace(line[i:])
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+name).Run()
	}
	return nil
}
