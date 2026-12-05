package orcad

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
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

func TestRetireDetachedOrcadPreservesSupervisedAndRetiresOrphan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX reparent-to-init test")
	}
	ctx := context.Background()
	root := t.TempDir()

	// 1. Supervised child (parent is this live test process, PPID > 1): MUST NOT be retired!
	supChild := exec.Command("/bin/sh", "-c", "sleep 10")
	if err := supChild.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = supChild.Process.Kill()
		_ = supChild.Wait()
	})
	supPID := supChild.Process.Pid
	supStart, _ := ProcessStartTimeMS(supPID)
	supMeta, _ := json.Marshal(RuntimeMetadata{RuntimeID: "rt_sup", PID: supPID, StartedAt: supStart})
	if err := os.WriteFile(RuntimeMetadataPath(root), supMeta, 0o600); err != nil {
		t.Fatal(err)
	}
	retired, err := RetireDetachedOrcadIfPresent(ctx, root)
	if err != nil || retired {
		t.Fatalf("expected supervised child (ppid=%d) NOT to be retired: retired=%v err=%v", os.Getpid(), retired, err)
	}
	if _, statErr := os.Stat(StopRequestPath(root)); !os.IsNotExist(statErr) {
		t.Fatal("StopRequestPath was written for an actively supervised orcad")
	}

	// 2. Orphaned/detached process (PPID == 1) watching StopRequestPath: MUST be retired cleanly!
	stopFile := StopRequestPath(root)
	pidOutFile := filepath.Join(root, "orphan.pid")
	launcher := exec.Command("/bin/sh", "-c",
		`(while [ ! -f "$1" ]; do sleep 0.05; done; exit 0) </dev/null >/dev/null 2>&1 & echo $! > "$2"`,
		"sh", stopFile, pidOutFile,
	)
	if err := launcher.Run(); err != nil {
		t.Fatal(err)
	}
	rawPID, err := os.ReadFile(pidOutFile)
	if err != nil {
		t.Fatal(err)
	}
	orphanPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || orphanPID <= 1 {
		t.Fatalf("invalid orphan pid %q: %v", string(rawPID), err)
	}
	t.Cleanup(func() {
		if p, fErr := os.FindProcess(orphanPID); fErr == nil {
			_ = p.Kill()
		}
	})

	// Wait briefly until kernel reparents orphan to launchd/init (PPID <= 1).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ppid, ok := ProcessParentPID(orphanPID); ok && ppid <= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	orphanStart, _ := ProcessStartTimeMS(orphanPID)
	orphanMeta, _ := json.Marshal(RuntimeMetadata{RuntimeID: "rt_orphan", PID: orphanPID, StartedAt: orphanStart})
	if err := os.WriteFile(RuntimeMetadataPath(root), orphanMeta, 0o600); err != nil {
		t.Fatal(err)
	}

	retired, err = RetireDetachedOrcadIfPresent(ctx, root)
	if err != nil || !retired {
		t.Fatalf("expected detached orphan (pid=%d) to be retired cleanly: retired=%v err=%v", orphanPID, retired, err)
	}
	if _, statErr := os.Stat(stopFile); !os.IsNotExist(statErr) {
		t.Fatal("expected leftover .orcad-stop-request marker to be cleaned up")
	}
}
