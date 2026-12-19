package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestResourceManagerOrphanExcludesOwnedTerminals(t *testing.T) {
	standalone := ptyhost.Session{IncarnationID: "current"}
	if !resourceOrphan(standalone, orcarpc.TerminalInfo{}) {
		t.Fatal("standalone terminal should be available for cleanup")
	}
	if resourceOrphan(standalone, orcarpc.TerminalInfo{WorktreeID: "worktree"}) ||
		resourceOrphan(standalone, orcarpc.TerminalInfo{LaunchAgent: "claude"}) ||
		resourceOrphan(ptyhost.Session{}, orcarpc.TerminalInfo{}) {
		t.Fatal("workspace, agent, or unfenced terminal was offered for cleanup")
	}
	standalone.AgentSessionOwners = []json.RawMessage{json.RawMessage(`{"id":"agent"}`)}
	if resourceOrphan(standalone, orcarpc.TerminalInfo{}) {
		t.Fatal("detached agent terminal was offered for cleanup")
	}
}

func TestResourceManagerEndProtectsOwnershipAndIncarnation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	host := newFakeLivePTYHarness()
	s, root := newTestParityServer(t)
	client, _ := newTerminalProtocolFixture(t, ctx, host)
	s.terminal = &terminals{server: s, dir: filepath.Join(root, "terminals"), host: client, listSessionsOverride: host.list}
	for _, id := range []string{"term_orphan", "term_replaced", "term_agent"} {
		host.upsert(ptyhost.Session{SessionID: id, IncarnationID: "live", IsAlive: true})
		rec := orcarpc.TerminalInfo{Handle: id, IncarnationID: "live"}
		if id == "term_agent" {
			rec.LaunchAgent = "claude"
		}
		if err := orcad.WritePrivateFileAtomic(filepath.Join(s.terminal.dir, id+".json"), mustJSON(rec)); err != nil {
			t.Fatal(err)
		}
	}
	req := localrpc.Request{Method: "gorca.resources.end", Params: mustJSON(orcarpc.EndResourcePTYs{
		OrphansOnly: true, PTYs: []orcarpc.ResourcePTYIdentity{
			{ID: "term_orphan", Incarnation: "live"},
			{ID: "term_replaced", Incarnation: "old"},
			{ID: "term_agent", Incarnation: "live"},
		},
	})}
	if _, err := s.dispatch(ctx, nil, req); err == nil {
		t.Fatal("resource actions must not be reachable on the shared dispatch route")
	}
	if _, err := s.dispatchLocal(ctx, req); err != nil {
		t.Fatal(err)
	}
	left, _ := host.list(ctx)
	if len(left) != 2 || left[0].SessionID == "term_orphan" || left[1].SessionID == "term_orphan" {
		t.Fatalf("orphan cleanup removed the wrong PTYs: %+v", left)
	}
	req.Params = mustJSON(orcarpc.EndResourcePTYs{All: true})
	if _, err := s.dispatchLocal(ctx, req); err != nil {
		t.Fatal(err)
	}
	if left, _ := host.list(ctx); len(left) != 0 {
		t.Fatalf("kill all left live PTYs: %+v", left)
	}
}

func TestResourceManagerWorktreeCleanupPreservesDirtyCheckouts(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	ctx := t.Context()
	s, _ := newTestParityServer(t)
	host := newFakeLivePTYHarness()
	s.terminal = &terminals{listSessionsOverride: host.list}
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if _, stderr, err := runGitCommand(ctx, dir, 5*time.Second, args...); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, stderr)
		}
	}
	git("init")
	git("-c", "user.email=test@example.invalid", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "initial")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	call := spaceRPCCaller(t, s)
	repo := call("repo.add", map[string]string{"path": dir}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	linked := call("worktree.create", orcarpc.WorktreeCreateParams{
		Repo: "id:" + repo.ID, Name: "merged-cleanup",
	}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{Method: "gorca.resources.worktrees"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if !slices.ContainsFunc(out.([]orcarpc.ResourceWorktree), func(row orcarpc.ResourceWorktree) bool {
		return row.ID == linked.ID && row.Reason == "Merged"
	}) {
		t.Fatalf("missing merged candidate: %+v", out)
	}
	dirty := filepath.Join(linked.Path, "keep.txt")
	if err := os.WriteFile(dirty, []byte("unsaved in Git"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := localrpc.Request{Method: "gorca.resources.removeWorktree", Params: mustJSON(map[string]string{"id": linked.ID})}
	if _, err := s.dispatchLocal(ctx, req); err == nil {
		t.Fatal("removed a dirty worktree")
	}
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}
	if _, err := s.dispatchLocal(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(linked.Path); !os.IsNotExist(err) {
		t.Fatalf("merged checkout still exists: %v", err)
	}
}

func TestResourceManagerMemoryIncludesDescendantsOnly(t *testing.T) {
	mem := parseResourceMemory("100 1 1024\n101 100 2048\n102 101 512\n103 1 4096\ninvalid\n")
	if got := mem.tree(100); got != 3584 {
		t.Fatalf("PTY memory = %d KiB, want 3584", got)
	}
}
