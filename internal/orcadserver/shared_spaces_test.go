package orcadserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestSharedFolderSpaceWithoutGit(t *testing.T) {
	s, _ := newTestParityServer(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(marker, []byte("project data"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	call := spaceRPCCaller(t, s)
	repo := call("repo.add", map[string]string{"path": dir, "kind": "folder"}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	status := call("status.get", nil).(orcarpc.StatusResult)
	if !slices.Contains(status.Capabilities, orcarpc.SharedFolderSpaceCapability) {
		t.Fatal("runtime does not advertise shared-folder spaces")
	}
	create := func() orcarpc.WorktreeInfo {
		t.Helper()
		row := call("worktree.create", orcarpc.WorktreeCreateParams{
			Repo: "id:" + repo.ID, Name: "  Review notes / API  ", WorkspaceMode: orcarpc.WorkspaceModeSharedFolder,
		}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
		repoID, path, instance, ok := workspace.SplitWorktreeID(row.ID)
		if !ok || repoID != repo.ID || !workspace.PathsEqual(path, dir) || instance == "" || row.IsMainWorktree || row.Branch != "" || row.Label() != "Review notes / API" {
			t.Fatalf("created space is not a named instance of the project directory: %+v", row)
		}
		return row
	}
	first, second := create(), create()
	if first.ID == second.ID {
		t.Fatal("two spaces sharing one directory and name must have separate identities")
	}
	call("worktree.activate", map[string]string{"worktree": "id:" + second.ID})
	shown := call("worktree.show", map[string]string{"worktree": "id:" + second.ID}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	if !shown.Active || shown.Label() != second.Label() {
		t.Fatalf("active shared space not resolved: %+v", shown)
	}
	call("worktree.rm", map[string]any{"worktree": "id:" + first.ID, "force": true, "deleteBranch": true})
	rows := call("worktree.list", map[string]string{"repo": "id:" + repo.ID}).(worktreeList).Worktrees
	if len(rows) != 2 || !rows[0].IsMainWorktree || rows[1].ID != second.ID || !rows[1].Active {
		t.Fatalf("removal did not preserve main and sibling spaces: %+v", rows)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "project data" {
		t.Fatalf("removal changed a shared project file: %q, %v", got, err)
	}
}

func TestWorktreeListWithSeparateGitDir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	for _, dirName := range []string{"metadata", ".git"} {
		t.Run(dirName, func(t *testing.T) {
			root := t.TempDir()
			checkout := filepath.Join(root, "checkout")
			linked := filepath.Join(root, "linked")
			gitDir := filepath.Join(root, dirName)
			if dirName == ".git" {
				parent := filepath.Join(root, "metadata")
				if err := os.Mkdir(parent, 0o700); err != nil {
					t.Fatal(err)
				}
				gitDir = filepath.Join(parent, dirName)
			}
			if err := os.Mkdir(checkout, 0o700); err != nil {
				t.Fatal(err)
			}
			git := func(args ...string) {
				t.Helper()
				_, stderr, err := runGitCommand(context.Background(), checkout, 5*time.Second, args...)
				if err != nil {
					t.Fatalf("git %v: %v: %s", args, err, stderr)
				}
			}
			git("init", "--separate-git-dir", gitDir)
			git("config", "core.worktree", checkout)
			git("-c", "user.email=test@example.invalid", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "initial")
			git("worktree", "add", "-b", "linked", linked)

			s, _ := newTestParityServer(t)
			call := spaceRPCCaller(t, s)
			repo := call("repo.add", map[string]string{"path": checkout}).(map[string]any)["repo"].(orcarpc.RepoInfo)
			rows := call("worktree.list", map[string]string{"repo": "id:" + repo.ID}).(worktreeList).Worktrees
			if len(rows) != 2 || !rows[0].IsMainWorktree || !workspace.PathsEqual(rows[0].Path, checkout) ||
				rows[1].IsMainWorktree || !workspace.PathsEqual(rows[1].Path, linked) {
				t.Fatalf("expected main checkout and linked worktree, got %+v", rows)
			}
		})
	}
}

func TestGitProjectSharedSpaceAndOptionalWorktree(t *testing.T) {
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
	git("-c", "user.email=test@example.invalid", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "initial")
	git("branch", "base")
	git("-c", "user.email=test@example.invalid", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "current checkout")
	call := spaceRPCCaller(t, s)
	repo := call("repo.add", map[string]string{"path": dir}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	repoSelector := "id:" + repo.ID
	gitList := git("worktree", "list", "--porcelain")
	shared := call("worktree.create", orcarpc.WorktreeCreateParams{
		Repo: repoSelector, Name: "Review notes", WorkspaceMode: orcarpc.WorkspaceModeSharedFolder,
	}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	if !workspace.PathsEqual(shared.Path, dir) || shared.IsMainWorktree || git("worktree", "list", "--porcelain") != gitList {
		t.Fatalf("shared space altered the Git worktree catalog: %+v", shared)
	}
	linked := call("worktree.create", orcarpc.WorktreeCreateParams{
		Repo: repoSelector, Name: "ფუნქცია.lock/機能.lock", BaseBranch: "base",
	}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	if linked.Branch != "ფუნქცია-lock/機能-lock" || git("rev-parse", linked.Branch) != git("rev-parse", "base") {
		t.Fatalf("Git worktree did not preserve Unicode, normalize .lock components, or use the specified base: %+v", linked)
	}
	if got := filepath.Base(linked.Path); got != "project-ფუნქცია.lock-機能.lock" {
		t.Fatalf("Git worktree directory was unexpectedly rewritten: %q", got)
	}
	_, _, instance, _ := workspace.SplitWorktreeID(linked.ID)
	if instance != "" {
		t.Fatalf("Git worktree must not use a shared directory instance ID: %+v", linked)
	}
	list := func() []orcarpc.WorktreeInfo {
		return call("worktree.list", map[string]string{"repo": repoSelector}).(worktreeList).Worktrees
	}
	rows := list()
	if len(rows) != 3 || !slices.ContainsFunc(rows, func(row orcarpc.WorktreeInfo) bool {
		return row.ID == shared.ID && row.Label() == "Review notes" && !row.IsMainWorktree
	}) {
		t.Fatalf("Git project did not list shared space alongside real worktrees: %+v", rows)
	}
	gitList = git("worktree", "list", "--porcelain")
	call("worktree.rm", map[string]any{"worktree": "id:" + shared.ID, "force": true, "deleteBranch": true})
	if rows := list(); len(rows) != 2 || git("worktree", "list", "--porcelain") != gitList {
		t.Fatalf("removing the shared space altered Git worktrees: %+v", rows)
	}

	git("remote", "add", "backup", ".")
	git("remote", "add", "origin", ".")
	git("update-ref", "refs/remotes/backup/feature/nested", "HEAD")
	git("update-ref", "refs/remotes/origin/feature/nested", "base")
	git("update-ref", "refs/remotes/backup/only-backup", "base")
	for _, tc := range []struct{ name, base string }{
		{"new-from-origin", "feature/nested"},
		{"new-from-backup", "only-backup"},
	} {
		created := call("worktree.create", orcarpc.WorktreeCreateParams{
			Repo: repoSelector, Name: tc.name, BaseBranch: tc.base,
		}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
		if created.Branch != tc.name || git("rev-parse", "refs/heads/"+tc.name) != git("rev-parse", "base") {
			t.Fatalf("expected %q from remote-only %q at base tip; got %+v", tc.name, tc.base, created)
		}
	}
	git("remote", "add", "mirror", ".")
	git("update-ref", "refs/remotes/mirror/only-backup", "HEAD")
	_, rpcErr := s.dispatchLocal(context.Background(), localrpc.Request{
		ID: "ambiguous-base", Method: "worktree.create", Params: mustJSON(orcarpc.WorktreeCreateParams{
			Repo: repoSelector, Name: "ambiguous", BaseBranch: "only-backup",
		}),
	})
	if rpcErr == nil || rpcErr.Code != "invalid_argument" {
		t.Fatalf("expected ambiguous remote base to be rejected, got %v", rpcErr)
	}
}

func spaceRPCCaller(t *testing.T, s *runtimeServer) func(string, any) any {
	t.Helper()
	return func(method string, params any) any {
		t.Helper()
		out, rpcErr := s.dispatchLocal(context.Background(), localrpc.Request{ID: "space-test", Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		return out
	}
}

func TestWorkspaceFilterProvenanceSurvivesRelist(t *testing.T) {
	server, _ := newTestParityServer(t)
	call := spaceRPCCaller(t, server)
	repo := call("repo.add", map[string]string{"path": t.TempDir(), "kind": "folder"}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	created := call("worktree.create", map[string]any{"repo": "id:" + repo.ID, "name": "via CLI", "workspaceMode": orcarpc.WorkspaceModeSharedFolder, "cliProvenanceRequest": map[string]any{}}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	call("worktree.set", map[string]any{"worktree": "id:" + created.ID, "displayName": "Renamed", "creatorProvenance": map[string]string{"kind": "paired-device", "deviceId": "spoofed"}})
	for _, row := range call("worktree.list", nil).(worktreeList).Worktrees {
		if row.ID == created.ID {
			if row.DisplayName != "Renamed" || row.CLIProvenance == nil || row.CLIProvenance.Kind != "created-by-cli" || row.CreatorProvenance == nil || row.CreatorProvenance.Kind != "host" {
				t.Fatalf("unexpected workspace %+v", row)
			}
			return
		}
	}
	t.Fatal("created workspace missing")
}

func TestWorkspaceCardMetadataSurvivesArchiveAndRestore(t *testing.T) {
	server, _ := newTestParityServer(t)
	call := spaceRPCCaller(t, server)
	repo := call("repo.add", map[string]string{"path": t.TempDir(), "kind": "folder"}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	wt := call("worktree.create", orcarpc.WorktreeCreateParams{Repo: "id:" + repo.ID, Name: "Review", WorkspaceMode: orcarpc.WorkspaceModeSharedFolder}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	selector := map[string]any{"worktree": "id:" + wt.ID}
	call("worktree.set", map[string]any{"worktree": "id:" + wt.ID, "workspaceStatus": "in-review", "isPinned": true, "comment": "Review sidebar"})
	for _, method := range []string{"worktree.archive", "worktree.restore"} {
		call(method, selector)
		rows := call("worktree.list", nil).(worktreeList).Worktrees
		if len(rows) != 2 || rows[0].IsPinned || rows[0].ArchivedFlag() || rows[1].ID != wt.ID || !rows[1].IsPinned || rows[1].WorkspaceStatus != "in-review" || rows[1].Comment != "Review sidebar" || rows[1].ArchivedFlag() != (method == "worktree.archive") {
			t.Fatalf("%s affected the wrong workspace: %+v", method, rows)
		}
	}
}
