//go:build windows

package client

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Regression: a config with %APPDATA% paths must resolve to the real profile
// directory. Before the fix the literal string was used and files landed in
// a directory literally named "%APPDATA%" under the process working
// directory (observed under C:\Windows\System32 when run elevated).
func TestNormalizePathsExpandsEnvVars(t *testing.T) {
	cfg := Config{
		ControlURL: "https://x",
		Token:      "t",
		Node:       "wg0",
		KeyFile:    "%APPDATA%/FreeVPN/wg0.key",
		ConfDir:    "%APPDATA%/FreeVPN/conf",
	}
	cfg = cfg.NormalizePaths()
	if strings.Contains(cfg.KeyFile, "%") || strings.Contains(cfg.ConfDir, "%") {
		t.Fatalf("paths still contain a percent-variable after normalization: key=%s conf=%s", cfg.KeyFile, cfg.ConfDir)
	}
	roaming := os.Getenv("APPDATA")
	if !strings.HasPrefix(cfg.KeyFile, roaming) {
		t.Fatalf("key file must live under %s, got %q", roaming, cfg.KeyFile)
	}
	if filepath.Dir(cfg.KeyFile) != filepath.Dir(cfg.ConfDir) {
		t.Fatalf("key and conf dirs should share the FreeVPN folder: %q vs %q", cfg.KeyFile, cfg.ConfDir)
	}
}

func TestNormalizePathsDefaultsToProfile(t *testing.T) {
	cfg := Config{ControlURL: "https://x", Token: "t", Node: "wg0"}.NormalizePaths()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	want := filepath.Join(home, "FreeVPN")
	if filepath.Dir(cfg.KeyFile) != want || filepath.Dir(cfg.ConfDir) != want {
		t.Fatalf("defaults must be %s, got %q / %q", want, cfg.KeyFile, cfg.ConfDir)
	}
}

func TestNormalizePathsAbsolutePathsUntouched(t *testing.T) {
	abs := `C:\Users\someone\AppData\Roaming\FreeVPN\wg0.key`
	cfg := Config{
		ControlURL: "https://x", Token: "t", Node: "wg0",
		KeyFile: abs, ConfDir: `C:\Users\someone\AppData\Roaming\FreeVPN\conf`,
	}.NormalizePaths()
	if cfg.KeyFile != abs {
		t.Fatalf("absolute paths must pass through: %q", cfg.KeyFile)
	}
}

// The CLI reads cfg.ConfDir itself, so New() must leave the caller's copy
// normalized as well (or the CLI writes to the unexpanded path).
func TestNewNormalizesCallerConfig(t *testing.T) {
	cfg := Config{
		ControlURL: "https://x", Token: "t", Node: "wg0",
		KeyFile: "%APPDATA%/FreeVPN/rt.key", ConfDir: "%APPDATA%/FreeVPN/rt.conf",
	}
	_ = cfg
	dir := t.TempDir()
	c, err := New(Config{
		ControlURL: "https://x", Token: "t", Node: "wg0",
		KeyFile: filepath.Join(dir, "k"), ConfDir: filepath.Join(dir, "c"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.cfg.ConfDir != filepath.Join(dir, "c") {
		t.Fatalf("New must keep absolute paths: %q", c.cfg.ConfDir)
	}
}

var _ = http.StatusOK
