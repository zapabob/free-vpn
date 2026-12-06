//go:build windows

package client

import (
	"context"
	"testing"
	"time"
)

// A tunnel that never handshakes must report failure so the caller rolls
// back: an AllowedIPs=0.0.0.0/0 tunnel that installs but cannot handshake
// black-holes the user's default route.
func TestWaitForHandshakeReportsFailure(t *testing.T) {
	tun := &Tunnel{Name: "no-such-tunnel-for-test"}
	ok, err := tun.WaitForHandshake(context.Background(), `C:\Windows\System32\where.exe`, 400*time.Millisecond)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Fatal("a tunnel without a handshake must not report success")
	}
}

func TestWaitForHandshakeRespectsContext(t *testing.T) {
	tun := &Tunnel{Name: "no-such-tunnel-for-test"}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	if _, err := tun.WaitForHandshake(ctx, `C:\Windows\System32\where.exe`, 30*time.Second); err == nil {
		t.Fatal("cancellation must surface as an error")
	}
}
