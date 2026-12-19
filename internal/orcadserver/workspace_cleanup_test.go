package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestWorkspaceCleanupRunRemovesMergedCleanWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	server, _ := newTestParityServer(t)
	repoPath := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(cwd string, args ...string) string {
		t.Helper()
		out, stderr, err := runGitCommand(context.Background(), cwd, 10*time.Second, args...)
		if err != nil {
			t.Fatalf("git %v in %s: %v: %s", args, cwd, err, stderr)
		}
		return string(out)
	}
	git(repoPath, "init", "-b", "main")
	git(repoPath, "config", "user.email", "test@example.invalid")
	git(repoPath, "config", "user.name", "Test")
	git(repoPath, "config", "commit.gpgSign", "false")
	git(repoPath, "-c", "user.email=test@example.invalid", "-c", "user.name=Test", "-c", "commit.gpgSign=false", "commit", "--allow-empty", "-m", "initial")
	call := spaceRPCCaller(t, server)
	repo := call("repo.add", map[string]string{"path": repoPath}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	worktree := call("worktree.create", orcarpc.WorktreeCreateParams{Repo: "id:" + repo.ID, Name: "cleanup/merged"}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	if err := os.WriteFile(filepath.Join(worktree.Path, "merged.txt"), []byte("merged"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(worktree.Path, "add", "merged.txt")
	git(worktree.Path, "-c", "user.email=test@example.invalid", "-c", "user.name=Test", "-c", "commit.gpgSign=false", "commit", "-m", "branch work")
	git(repoPath, "merge", "--no-ff", "-m", "merge branch", "cleanup/merged")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(worktree.Path, old, old); err != nil {
		t.Fatal(err)
	}
	call("settings.update", map[string]any{"workspaceCleanupPolicy": map[string]any{
		"botWorkspaces":        map[string]any{"enabled": false},
		"merged":               map[string]any{"enabled": true},
		"unchanged":            map[string]any{"enabled": false, "afterDays": 1},
		"inactive":             map[string]any{"enabled": false, "afterDays": 30, "action": "delete"},
		"automationRuns":       map[string]any{"enabled": false},
		"orchestrationWorkers": map[string]any{"enabled": false},
		"keepWhen":             "uncommitted",
	}})

	var preview struct {
		Rows []workspaceCleanupPreviewRow `json:"rows"`
	}
	if err := json.Unmarshal(mustJSON(call("workspaceCleanup.preview", nil)), &preview); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if row := findCleanupPreviewRow(preview.Rows, worktree.ID); row == nil || row.Evaluation.Action != "delete" || row.Evaluation.Reason != "merged" {
		t.Fatalf("merged worktree did not preview as removable: %+v", row)
	}

	var run workspaceCleanupRun
	if err := json.Unmarshal(mustJSON(call("workspaceCleanup.runNow", map[string]string{"trigger": "cli"})), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if run.Counts.Removed != 1 || run.Counts.Failed != 0 {
		t.Fatalf("cleanup did not record one removal: %+v", run)
	}
	if _, err := os.Stat(worktree.Path); !os.IsNotExist(err) {
		t.Fatalf("cleanup left removed worktree path on disk: %v", err)
	}
	var report struct {
		Runs []workspaceCleanupRun `json:"runs"`
	}
	if err := json.Unmarshal(mustJSON(call("workspaceCleanup.report", nil)), &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if len(report.Runs) != 1 || report.Runs[0].ID != run.ID {
		t.Fatalf("cleanup report did not persist the completed run: %+v", report.Runs)
	}
}

func TestWorkspaceCleanupRunKeepsDirtyInactiveWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	server, _ := newTestParityServer(t)
	repoPath := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(repoPath, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(cwd string, args ...string) string {
		t.Helper()
		out, stderr, err := runGitCommand(context.Background(), cwd, 10*time.Second, args...)
		if err != nil {
			t.Fatalf("git %v in %s: %v: %s", args, cwd, err, stderr)
		}
		return string(out)
	}
	git(repoPath, "init", "-b", "main")
	git(repoPath, "config", "user.email", "test@example.invalid")
	git(repoPath, "config", "user.name", "Test")
	git(repoPath, "config", "commit.gpgSign", "false")
	git(repoPath, "-c", "user.email=test@example.invalid", "-c", "user.name=Test", "-c", "commit.gpgSign=false", "commit", "--allow-empty", "-m", "initial")
	call := spaceRPCCaller(t, server)
	repo := call("repo.add", map[string]string{"path": repoPath}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	worktree := call("worktree.create", orcarpc.WorktreeCreateParams{Repo: "id:" + repo.ID, Name: "cleanup/dirty"}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	marker := filepath.Join(worktree.Path, "untracked.txt")
	if err := os.WriteFile(marker, []byte("keep this"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(worktree.Path, old, old); err != nil {
		t.Fatal(err)
	}
	call("settings.update", map[string]any{"workspaceCleanupPolicy": map[string]any{
		"botWorkspaces":        map[string]any{"enabled": false},
		"merged":               map[string]any{"enabled": false},
		"unchanged":            map[string]any{"enabled": false, "afterDays": 1},
		"inactive":             map[string]any{"enabled": true, "afterDays": 1, "action": "delete"},
		"automationRuns":       map[string]any{"enabled": false},
		"orchestrationWorkers": map[string]any{"enabled": false},
		"keepWhen":             "uncommitted",
	}})

	var preview struct {
		Rows []workspaceCleanupPreviewRow `json:"rows"`
	}
	if err := json.Unmarshal(mustJSON(call("workspaceCleanup.preview", nil)), &preview); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	row := findCleanupPreviewRow(preview.Rows, worktree.ID)
	if row == nil || row.Evaluation.Action != "keep" || row.Evaluation.Cause != "uncommitted-changes" {
		t.Fatalf("dirty inactive workspace was not kept: %+v", row)
	}
	var run workspaceCleanupRun
	if err := json.Unmarshal(mustJSON(call("workspaceCleanup.runNow", nil)), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if run.Counts.Removed != 0 || run.Counts.Kept != 1 {
		t.Fatalf("cleanup did not keep dirty worktree: %+v", run)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("cleanup removed user data from dirty worktree: %v", err)
	}
}

func TestWorkspaceCleanupRunDoesNotStartAfterCallerCancellation(t *testing.T) {
	server, _ := newTestParityServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, rpcErr := server.dispatchLocal(ctx, localrpc.Request{
		ID: "cleanup-canceled", Method: "workspaceCleanup.runNow",
		Params: mustJSON(map[string]string{"trigger": "cli"}),
	})
	if rpcErr == nil || rpcErr.Code != "runtime_error" {
		t.Fatalf("canceled cleanup request started: %v", rpcErr)
	}
	var report struct {
		Runs []workspaceCleanupRun `json:"runs"`
	}
	out, rpcErr := server.dispatchLocal(context.Background(), localrpc.Request{ID: "cleanup-report", Method: "workspaceCleanup.report"})
	if rpcErr != nil {
		t.Fatalf("workspaceCleanup.report: %v", rpcErr)
	}
	if err := json.Unmarshal(mustJSON(out), &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if len(report.Runs) != 0 {
		t.Fatalf("canceled cleanup created a run: %+v", report.Runs)
	}
}

func TestWorktreeActivateRejectsUnregisteredWorkspace(t *testing.T) {
	server, _ := newTestParityServer(t)
	before := server.catalog.currentWorkspace().WorkspaceSession.ActiveWorktreeID
	_, rpcErr := server.dispatchLocal(context.Background(), localrpc.Request{
		ID: "activate-missing", Method: "worktree.activate",
		Params: mustJSON(map[string]string{"worktree": "id:missing::/tmp/not-a-worktree"}),
	})
	if rpcErr == nil {
		t.Fatal("activation accepted an unregistered workspace ID")
	}
	after := server.catalog.currentWorkspace().WorkspaceSession.ActiveWorktreeID
	if (before == nil) != (after == nil) || before != nil && *before != *after {
		t.Fatalf("failed activation changed the active workspace: before=%v after=%v", before, after)
	}
}

func findCleanupPreviewRow(rows []workspaceCleanupPreviewRow, worktreeID string) *workspaceCleanupPreviewRow {
	for i := range rows {
		if rows[i].WorktreeID == worktreeID {
			return &rows[i]
		}
	}
	return nil
}
