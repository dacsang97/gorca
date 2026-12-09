package orcadserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// A caller that gives up (an app timeout, a dropped connection) must not stop
// git part-way through deleting the checkout: that leaves a half-deleted
// worktree git still registers and refuses to remove without --force.
func TestWorktreeRemoveFinishesAfterCallerCancels(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	s, _ := newTestParityServer(t)
	dir := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		out, stderr, err := runGitCommand(context.Background(), dir, 5*time.Second, args...)
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, stderr)
		}
		return string(out)
	}
	git("init")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("deps/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", ".gitignore")
	git("-c", "user.email=test@example.invalid", "-c", "user.name=Test", "commit", "-m", "initial")
	call := spaceRPCCaller(t, s)
	repo := call("repo.add", map[string]string{"path": dir}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	linked := call("worktree.create", orcarpc.WorktreeCreateParams{
		Repo: "id:" + repo.ID, Name: "big-checkout",
	}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	deps := filepath.Join(linked.Path, "deps")
	if err := os.MkdirAll(deps, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deps, "pkg.js"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "rm", Method: "worktree.rm", Params: mustJSON(map[string]any{"worktree": "id:" + linked.ID})})
	if rpcErr != nil {
		t.Fatalf("worktree.rm stopped with its caller: %v", rpcErr)
	}
	if _, err := os.Stat(linked.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree folder still on disk: %v", err)
	}
	for _, row := range call("worktree.list", map[string]string{"repo": "id:" + repo.ID}).(worktreeList).Worktrees {
		if row.ID == linked.ID {
			t.Fatalf("removed worktree still listed: %+v", row)
		}
	}
}
