//go:build !windows

package client

import (
	"context"
	"errors"
)

// Tunnel bring-up is implemented for Windows first; other platforms use a
// wg-quick style flow that is not implemented yet. Signatures must match
// client_windows.go so callers compile on every platform.
func (t *Tunnel) InstallTunnel(confPath string) error {
	return errors.New("tunnel install: windows only in this MVP; import the generated config with wg-quick instead")
}

func (t *Tunnel) UninstallTunnel() error {
	return errors.New("tunnel uninstall: windows only in this MVP")
}

func (t *Tunnel) Status(ctx context.Context, wgExe string) (bool, string, error) {
	return false, "", errors.New("tunnel status: windows only in this MVP")
}

func EnableKillSwitch(endpointIP string, allowedIPs []string) error {
	return errors.New("kill switch: windows only in this MVP")
}

func DisableKillSwitch() error {
	return errors.New("kill switch: windows only in this MVP")
}
