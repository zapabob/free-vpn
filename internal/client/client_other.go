//go:build !windows && !linux

package client

import (
	"context"
	"errors"
)

// Tunnel bring-up is implemented for Windows (wireguard.exe) and Linux
// (wg-quick); other platforms need their own manager.
func (t *Tunnel) InstallTunnel(confPath string) error {
	return errors.New("tunnel install: windows or linux only in this MVP")
}

func (t *Tunnel) UninstallTunnel() error {
	return errors.New("tunnel uninstall: windows or linux only in this MVP")
}

func (t *Tunnel) Status(ctx context.Context, wgExe string) (bool, string, error) {
	return false, "", errors.New("tunnel status: windows or linux only in this MVP")
}
