// Command shim is a test double for the WireGuard for Windows binaries.
// It records the exact command line the client invokes and simulates an
// established (or failed) handshake so the client's install and rollback
// paths can be verified without elevation or the real WireGuard install.
//
// Build it twice:
//
//	go build -o wireguard.exe ./e2e/shim
//	go build -o wg.exe         ./e2e/shim
//
// Behaviour:
//   - as wireguard.exe : log argv, exit 0 (install/uninstall)
//   - as wg.exe       : "show <name>" -> handshake line per $FREEVPN_SHIM_HANDSHAKE
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	name := filepath.Base(os.Args[0])
	logPath := os.Getenv("FREEVPN_SHIM_LOG")
	argv := strings.Join(os.Args[1:], " ")
	if logPath != "" {
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%s %s\n", name, argv)
			f.Close()
		}
	}
	if name == "wg.exe" {
		if os.Getenv("FREEVPN_SHIM_HANDSHAKE") == "0" {
			fmt.Println("interface: shim")
			fmt.Println("  latest handshake: (none)")
			fmt.Println("  transfer: 0 B received, 0 B sent")
			return
		}
		fmt.Println("interface: shim")
		fmt.Println("  latest handshake: 3 seconds ago")
		fmt.Println("  transfer: 1.50 MiB received, 2.75 MiB sent")
		return
	}
	// wireguard.exe: install/uninstall succeed silently.
	_ = argv
}
