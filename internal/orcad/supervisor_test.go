package orcad

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveUserDataDirPrecedence(t *testing.T) {
	t.Setenv("ORCA_USER_DATA_PATH", "/tmp/path-wins")
	t.Setenv("ORCA_USER_DATA", "/tmp/data-loses")
	got, err := ResolveUserDataDir()
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Clean("/tmp/path-wins") {
		t.Fatalf("got %q, want /tmp/path-wins", got)
	}

	t.Setenv("ORCA_USER_DATA_PATH", "")
	got, err = ResolveUserDataDir()
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Clean("/tmp/data-loses") {
		t.Fatalf("got %q, want /tmp/data-loses", got)
	}
}

func TestIsTailnetIPv4AndResolveBindTarget(t *testing.T) {
	if !IsTailnetIPv4(net.ParseIP("100.64.0.1")) || !IsTailnetIPv4(net.ParseIP("100.127.255.254")) {
		t.Fatalf("expected Tailnet 100.64.0.0/10 to be recognized")
	}
	if IsTailnetIPv4(net.ParseIP("100.63.255.255")) || IsTailnetIPv4(net.ParseIP("192.168.1.5")) {
		t.Fatalf("expected non-Tailnet IP to be rejected")
	}

	host, refuse := ResolveBindTarget(BindModeAuto, "", func() string { return "100.90.1.2" })
	if host != "100.90.1.2" || !refuse {
		t.Fatalf("Tailscale auto failed: host=%q refuse=%v", host, refuse)
	}
	host, refuse = ResolveBindTarget(BindModeAuto, "", func() string { return "" })
	if host != "127.0.0.1" || !refuse {
		t.Fatalf("Loopback fallback failed: host=%q refuse=%v", host, refuse)
	}
	host, refuse = ResolveBindTarget(BindModeLAN, "", func() string { return "100.90.1.2" })
	if host != "0.0.0.0" || refuse {
		t.Fatalf("LAN mode failed: host=%q refuse=%v", host, refuse)
	}
}

func TestBuildOrcadEnvSetsBothVarsAndDisablesBrowserProvider(t *testing.T) {
	env := buildOrcadEnv([]string{"PATH=/usr/bin", "ORCA_USER_DATA=/old"}, "/tmp/new-profile")
	found := map[string]string{}
	for _, kv := range env {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				found[kv[:i]] = kv[i+1:]
				break
			}
		}
	}
	if found["ORCA_USER_DATA"] != "/tmp/new-profile" {
		t.Fatalf("ORCA_USER_DATA=%q", found["ORCA_USER_DATA"])
	}
	if found["ORCA_USER_DATA_PATH"] != "/tmp/new-profile" {
		t.Fatalf("ORCA_USER_DATA_PATH=%q", found["ORCA_USER_DATA_PATH"])
	}
	if found["ORCA_DISABLE_BROWSER_PROVIDER"] != "1" {
		t.Fatalf("ORCA_DISABLE_BROWSER_PROVIDER=%q", found["ORCA_DISABLE_BROWSER_PROVIDER"])
	}
}

func TestValidateUnixSocketPathSecurity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-sock-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	secureDir := filepath.Join(dir, "s")
	if err := os.Mkdir(secureDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(secureDir, "rpc.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := os.Chmod(sockPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateUnixSocketPath(sockPath); err != nil {
		t.Fatalf("expected valid 0700/0600 socket, got %v", err)
	}

	// Insecure directory mode (0755) must fail.
	if err := os.Chmod(secureDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ValidateUnixSocketPath(sockPath); err == nil {
		t.Fatalf("expected insecure 0755 parent dir to be rejected")
	}
	_ = os.Chmod(secureDir, 0o700)

	// Symlink parent dir must fail.
	linkDir := filepath.Join(dir, "link")
	if err := os.Symlink(secureDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if err := ValidateUnixSocketPath(filepath.Join(linkDir, "rpc.sock")); err == nil {
		t.Fatalf("expected symlink parent dir to be rejected")
	}
}
