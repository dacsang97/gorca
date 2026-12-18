//go:build darwin

package orcad

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func requireLaunchdGUIDomain(t *testing.T) {
	t.Helper()
	if err := exec.Command("launchctl", "print", fmt.Sprintf("gui/%d", os.Getuid())).Run(); err != nil {
		t.Skip("no launchd GUI domain in this session")
	}
}

// Orcad must not be the app's child: macOS may terminate an app's subordinate
// processes when it quits for an update, killing every terminal.
func TestLaunchdCompanionIsNotOurChildAndReportsExitCode(t *testing.T) {
	requireLaunchdGUIDomain(t)
	dir := t.TempDir()
	logPath := filepath.Join(dir, "orcad-go.log")
	marker := filepath.Join(dir, "go")
	script := fmt.Sprintf(`echo "ppid=$PPID $GORCA_LAUNCH_PROBE"; while [ ! -e %q ]; do sleep 0.05; done; exit 7`, marker)
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "GORCA_LAUNCH_PROBE=env<&>ok"}

	proc, err := launchdCompanion(cmd, dir, logPath)
	if err != nil {
		t.Fatal(err)
	}
	if proc.pid <= 0 {
		t.Fatalf("launchd job reported no PID")
	}
	defer requestGracefulProcessStop(t.Context(), proc.pid, proc.startedAt, true)
	if ppid, err := unix.SysctlKinfoProc("kern.proc.pid", proc.pid); err == nil && int(ppid.Eproc.Ppid) == os.Getpid() {
		t.Fatal("orcad is still a child of the app")
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-proc.exit:
		var exitErr interface{ ExitCode() int }
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 {
			t.Fatalf("exit = %v; want code 7", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("job exit was not observed")
	}
	logs, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logs), "ppid=1 env<&>ok") {
		t.Fatalf("job output/env not preserved: %q", logs)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "*.plist")); len(matches) != 0 {
		t.Fatalf("job definition left on disk: %v", matches)
	}
}
