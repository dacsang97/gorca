//go:build !windows

package e2e

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestRuntimeHandoverPreservesShellAfterGuardedAndForcedRestart(t *testing.T) {
	bin, cli, _, _ := resolveTestRuntimeBinaries(t)
	base := makeShortTempDir(t, "groll-")
	profile := filepath.Join(base, "profile")
	t.Setenv("HOME", base)
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(base, "source"))
	t.Setenv("ORCA_USER_DATA", filepath.Join(base, "source"))
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	sup := orcad.NewSupervisor(orcad.SupervisorOptions{UserDataDir: profile})
	var handle, worktree, incarnation string
	var shellPID int
	var worker ptyhost.Identity
	for stage, tag := range []string{"original", "guarded", "forced"} {
		args := []string{"--bind", "127.0.0.1", "--json", "-allow-deferred-import", "-orca-cli", cli}
		if stage == 0 {
			args = append(args, "--helper-generation", "set-1")
		}
		cmd, _, meta, done := startGoOrcadProcess(t, bin, ptyhost.NativePTYBinarySentinel, "", profile, args...)
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		owner, err := orcarpc.NewLocalClientFromMetadata(meta)
		if err != nil {
			t.Fatal(err)
		}
		client := &orcarpc.Client{Local: owner}
		t.Cleanup(func() { _ = client.Close() })
		call := func(method string, params, out any) {
			t.Helper()
			if err := client.Call(ctx, method, params, out); err != nil {
				t.Fatalf("%s: %s: %v", tag, method, err)
			}
		}
		if stage == 0 {
			call("repo.add", map[string]string{"path": t.TempDir(), "kind": "folder"}, nil)
			var worktrees struct {
				Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
			}
			call("worktree.list", nil, &worktrees)
			if len(worktrees.Worktrees) != 1 {
				t.Fatalf("isolated workspace: %+v", worktrees)
			}
			worktree = "id:" + worktrees.Worktrees[0].ID
			var created struct {
				Terminal orcarpc.TerminalInfo `json:"terminal"`
			}
			call("terminal.create", map[string]any{"worktree": worktree, "shell": "/bin/sh"}, &created)
			if created.Terminal.PID == nil || created.Terminal.IncarnationID == "" {
				t.Fatalf("missing terminal identity: %+v", created)
			}
			handle, incarnation, shellPID = created.Terminal.Handle, created.Terminal.IncarnationID, int(*created.Terminal.PID)
			mustSend(t, ctx, client, handle, "export LIVE=preserved")
			host, err := ptyhost.StartWithWorkerExec(ctx, bin, ptyhost.NativePTYBinarySentinel, filepath.Join(profile, "native-pty"))
			if err != nil {
				t.Fatal(err)
			}
			worker = host.Identity()
			_ = host.Close()
			t.Cleanup(func() {
				if orcad.IsSameLiveProcess(worker.PID, int64(worker.StartedAtMS)) {
					proc, _ := os.FindProcess(worker.PID)
					_ = proc.Kill()
				}
			})
		}
		var list struct {
			Terminals []orcarpc.TerminalInfo `json:"terminals"`
		}
		call("terminal.list", map[string]string{"worktree": worktree}, &list)
		if len(list.Terminals) != 1 || list.Terminals[0].Handle != handle || list.Terminals[0].PID == nil || int(*list.Terminals[0].PID) != shellPID || list.Terminals[0].IncarnationID != incarnation {
			t.Fatalf("%s: shell changed or duplicated: %+v", tag, list)
		}
		mustSend(t, ctx, client, handle, "printf '"+tag+":%s\\n' \"$LIVE\"")
		waitForClientTerminalContains(t, ctx, client, handle, tag+":preserved")
		switch stage {
		case 0:
			call("gorca.update.restartIfIdle", nil, nil)
		case 1:
			// Freeze just this test's daemon, not its worker or shell.
			if err := cmd.Process.Signal(syscall.SIGSTOP); err != nil {
				t.Fatal(err)
			}
			short, stop := context.WithTimeout(ctx, 150*time.Millisecond)
			err := owner.Call(short, "gorca.update.restartIfIdle", nil, nil)
			stop()
			if err == nil {
				t.Fatal("suspended daemon acknowledged graceful restart")
			}
			if err := sup.ForceStopRuntime(ctx, meta); err != nil {
				t.Fatal(err)
			}
		case 2:
			call("terminal.close", map[string]string{"terminal": handle}, nil)
			call("orcad.control.stop", nil, nil)
		}
		_ = client.Close()
		select {
		case exitErr := <-done:
			if stage != 1 && exitErr != nil {
				t.Fatalf("%s: unclean exit: %v", tag, exitErr)
			}
		case <-ctx.Done():
			t.Fatalf("%s: Orcad did not exit", tag)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for orcad.IsSameLiveProcess(worker.PID, int64(worker.StartedAtMS)) {
		if time.Now().After(deadline) {
			t.Fatal("idle terminal worker survived the last runtime shutdown")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
