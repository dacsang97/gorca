//go:build windows

package orcadserver

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestBuildWindowsProcSnapshotGroupsOrphansByConsole(t *testing.T) {
	const (
		ptyHost     = 100
		openConsole = 200
		shell       = 300
	)
	procs := []windowsProcess{
		{pid: 420, ppid: 410, createTime: 12, name: "codex.exe"},
		{pid: ptyHost, ppid: 1, createTime: 1, name: "orcad.exe"},
		{pid: openConsole, ppid: ptyHost, createTime: 2, name: "OpenConsole.exe"},
		{pid: shell, ppid: ptyHost, createTime: 3, name: "bash.exe"},
		{pid: 310, ppid: shell, createTime: 4, name: "zsh.exe"},
		// Git Bash's exec: the forked zsh (999) exited, its script interpreter stays in the console.
		{pid: 400, ppid: 999, createTime: 10, name: "sh.exe"},
		{pid: 410, ppid: 400, createTime: 11, name: "node.exe"},
		// Parent PID 600 now belongs to a newer process.
		{pid: 500, ppid: 600, createTime: 5, name: "reused-parent.exe"},
		{pid: 600, ppid: ptyHost, createTime: 20, name: "newer.exe"},
		// Console-less orphans report their creator or another non-console PID.
		{pid: 700, ppid: 800, createTime: 30, name: "gui-dead-creator.exe"},
		{pid: 710, ppid: 810, createTime: 31, name: "gui-live-pid.exe"},
		// Older than the console host it names, so attached to an earlier holder of that PID.
		{pid: 900, ppid: 901, createTime: 1, name: "stale.exe"},
	}
	hosts := map[uint32]uint32{400: openConsole, 500: 0, 700: 800, 710: shell, 900: openConsole}
	snap := buildWindowsProcSnapshot(procs, func(pid uint32) uint32 { return hosts[pid] })

	if got := snap.consoleOrphans[openConsole]; len(got) != 1 || got[0].pid != 400 {
		t.Fatalf("consoleOrphans[OpenConsole] = %+v, want only sh.exe (400)", got)
	}
	if len(snap.consoleOrphans) != 1 {
		t.Fatalf("consoleOrphans = %+v, want only the OpenConsole group", snap.consoleOrphans)
	}
	if got := snap.byPP[400]; len(got) != 1 || got[0].pid != 410 || got[0].comm != "node.exe" {
		t.Fatalf("byPP[sh.exe] = %+v, want node.exe", got)
	}
	for _, child := range snap.byPP[600] {
		if child.pid == 500 {
			t.Fatal("process 500 linked under PID 600, which was reused by a newer process")
		}
	}
	if got := snap.byPP[ptyHost]; len(got) != 3 || got[0].pid != openConsole || got[1].pid != shell || got[2].pid != 600 {
		t.Fatalf("byPP[ptyHost] = %+v, want OpenConsole, bash, newer in creation order", got)
	}
}

// TestDetectChildProcessAgentFindsConsoleOrphan reproduces Git Bash's process shape: the agent
// runs in the shell's console while the process that started it has exited.
func TestDetectChildProcessAgentFindsConsoleOrphan(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := linkOrCopy(exe, filepath.Join(dir, "codex.exe")); err != nil {
		t.Fatal(err)
	}
	root := exec.Command(exe, "-test.run=TestWindowsConsoleOrphanHelper")
	root.Dir = os.TempDir()
	root.Env = append(os.Environ(), "GORCA_TEST_CONSOLE_ORPHAN_DIR="+dir, "GORCA_TEST_CONSOLE_ORPHAN_ROLE=root")
	root.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true}
	if err := root.Start(); err != nil {
		t.Fatal(err)
	}
	var agentPID uint32
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(dir, "stop"), nil, 0o600)
		_ = root.Wait()
		if agentPID != 0 {
			if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, agentPID); err == nil {
				_, _ = windows.WaitForSingleObject(h, 10_000)
				_ = windows.CloseHandle(h)
			}
		}
		resetProcSnapshotCache()
	})

	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("helper never started the agent")
		}
		time.Sleep(20 * time.Millisecond)
	}

	rootPID := uint32(root.Process.Pid)
	resetProcSnapshotCache()
	snap := readCachedProcessSnapshot()
	for _, orphan := range snap.consoleOrphans[processConsoleHost(rootPID)] {
		if orphan.comm == "codex.exe" {
			agentPID = orphan.pid
		}
	}
	if agentPID == 0 {
		t.Fatalf("agent is not an orphan in the root's console; byPP[root] = %+v", snap.byPP[rootPID])
	}
	if got := detectChildProcessAgent(rootPID); got != "codex" {
		t.Fatalf("detectChildProcessAgent = %q, want codex", got)
	}
}

// TestWindowsConsoleOrphanHelper runs as the shell (root) or the agent of
// TestDetectChildProcessAgentFindsConsoleOrphan.
func TestWindowsConsoleOrphanHelper(t *testing.T) {
	dir := os.Getenv("GORCA_TEST_CONSOLE_ORPHAN_DIR")
	if dir == "" {
		t.Skip("helper process")
	}
	if os.Getenv("GORCA_TEST_CONSOLE_ORPHAN_ROLE") == "root" {
		// `start /b` leaves the agent in this console and cmd exits at once.
		launcher := exec.Command("cmd.exe", "/d", "/c", "start", "", "/b", filepath.Join(dir, "codex.exe"), "-test.run=TestWindowsConsoleOrphanHelper")
		launcher.Env = append(os.Environ(), "GORCA_TEST_CONSOLE_ORPHAN_ROLE=agent")
		if err := launcher.Run(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			return
		}
	}
}

func resetProcSnapshotCache() {
	procCacheMu.Lock()
	procCacheAt = time.Time{}
	procCacheMu.Unlock()
}

func linkOrCopy(src, dst string) error {
	if os.Link(src, dst) == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
