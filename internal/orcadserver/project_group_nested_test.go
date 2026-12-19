package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestNestedProjectGroupScanImportAndParentRemoval(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	ctx := context.Background()
	base := t.TempDir()
	parentPath := filepath.Join(base, "projects")
	firstPath := filepath.Join(parentPath, "first")
	secondPath := filepath.Join(parentPath, "second")
	deepPath := filepath.Join(parentPath, "ref", "orca")
	worktreePath := filepath.Join(parentPath, "new-worktree")
	plainPath := filepath.Join(parentPath, "plain")
	for _, path := range []string{parentPath, filepath.Dir(deepPath), plainPath} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	initNestedGitRepoTest(t, firstPath)
	initNestedGitRepoTest(t, secondPath)
	initNestedGitRepoTest(t, deepPath)
	runNestedGitTest(t, firstPath, "worktree", "add", "-b", "nested-worktree", worktreePath)

	escapeTarget := filepath.Join(base, "outside")
	initNestedGitRepoTest(t, escapeTarget)
	if err := os.Symlink(escapeTarget, filepath.Join(parentPath, "escape")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	server, _ := newTestParityServer(t)
	server.catalog.server = server
	call := spaceRPCCaller(t, server)
	parent := call("repo.add", map[string]string{"path": parentPath, "kind": "folder"}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	first := call("repo.add", map[string]string{"path": firstPath}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	call("repo.update", map[string]any{
		"repo":    "id:" + first.ID,
		"updates": map[string]any{"badgeColor": "#123456", "localNote": "keep me"},
	})
	worktreeRepo := call("repo.add", map[string]string{"path": worktreePath}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	if worktreeRepo.Kind != "git" {
		t.Fatalf("manual worktree registration kind = %q", worktreeRepo.Kind)
	}
	worktreesBefore, rpcErr := server.catalog.worktreeList(ctx, mustJSON(map[string]string{"repo": "id:" + first.ID}))
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	beforeRows := worktreesBefore.(worktreeList).Worktrees
	var linkedID string
	for _, row := range beforeRows {
		if workspace.PathsEqual(row.Path, worktreePath) {
			linkedID = row.ID
		}
	}
	if linkedID == "" {
		t.Fatalf("linked worktree not listed before import: %+v", beforeRows)
	}

	scanned := call("projectGroup.scanNested", orcarpc.NestedScanParams{ParentPath: parentPath}).(orcarpc.NestedScanResult).Repos
	if len(scanned) != 2 {
		t.Fatalf("scan should find only immediate Git roots, got %+v", scanned)
	}
	var scannedFirst bool
	for _, repo := range scanned {
		if repo.ID == first.ID {
			scannedFirst = true
		}
		if repo.Path == worktreePath || repo.Path == deepPath || repo.Path == escapeTarget {
			t.Fatalf("scan included worktree, deep repo, or escaping symlink: %+v", repo)
		}
		if repo.Name == "" || repo.DisplayName == "" || repo.Kind != "git" {
			t.Fatalf("scan omitted repo labels or kind: %+v", repo)
		}
	}
	if !scannedFirst {
		t.Fatalf("scan omitted registered repo ID %q: %+v", first.ID, scanned)
	}
	if _, rpcErr := server.dispatchLocal(ctx, localrpc.Request{
		ID: "nested-escape", Method: "projectGroup.importNested",
		Params: mustJSON(orcarpc.NestedImportParams{ParentID: parent.ID, Paths: []string{secondPath, filepath.Join(parentPath, "escape")}}),
	}); rpcErr == nil {
		t.Fatal("import accepted symlink escape")
	}
	if _, rpcErr := server.dispatchLocal(ctx, localrpc.Request{
		ID: "nested-worktree", Method: "projectGroup.importNested",
		Params: mustJSON(orcarpc.NestedImportParams{ParentID: parent.ID, Paths: []string{worktreePath}}),
	}); rpcErr == nil {
		t.Fatal("import accepted a manually registered linked worktree")
	}
	if got := len(server.catalog.currentRepos()); got != 3 {
		t.Fatalf("failed imports changed the repo catalog: %d repos", got)
	}

	result := call("projectGroup.importNested", orcarpc.NestedImportParams{
		ParentID: parent.ID,
		Paths:    []string{firstPath, secondPath, deepPath, plainPath},
	}).(orcarpc.NestedImportResult).Repos
	if len(result) != 4 {
		t.Fatalf("import returned %d members: %+v", len(result), result)
	}
	if result[0].ID != first.ID || result[0].ProjectGroupID != parent.ID || result[0].ProjectGroupOrder != 0 {
		t.Fatalf("existing repo ID or group projection changed: %+v", result[0])
	}
	if result[3].Kind != "folder" || result[3].ProjectGroupID != parent.ID {
		t.Fatalf("plain folder was not registered as a grouped workspace: %+v", result[3])
	}
	rawRepos, err := server.catalog.currentStore().ReadRawDomain(ctx, "repos")
	if err != nil {
		t.Fatal(err)
	}
	var repoRows []map[string]json.RawMessage
	if err := json.Unmarshal(rawRepos, &repoRows); err != nil {
		t.Fatal(err)
	}
	for _, row := range repoRows {
		var id string
		_ = json.Unmarshal(row["id"], &id)
		if id == first.ID {
			var note string
			_ = json.Unmarshal(row["localNote"], &note)
			if note != "keep me" {
				t.Fatalf("unrelated repo field was lost: %s", rawRepos)
			}
		}
	}

	secondID := result[1].ID
	reordered := call("projectGroup.importNested", orcarpc.NestedImportParams{
		ParentID: parent.ID,
		Order:    []string{secondID, first.ID},
	}).(orcarpc.NestedImportResult).Repos
	if reordered[0].ID != secondID || reordered[1].ID != first.ID || reordered[2].ID != result[2].ID {
		t.Fatalf("stable existing-member reorder failed: %+v", reordered)
	}
	remaining := call("projectGroup.importNested", orcarpc.NestedImportParams{
		ParentID:  parent.ID,
		DetachIDs: []string{first.ID},
	}).(orcarpc.NestedImportResult).Repos
	if len(remaining) != 3 || remaining[0].ID != secondID || remaining[0].ProjectGroupOrder != 0 {
		t.Fatalf("detach did not leave a compact ordered group: %+v", remaining)
	}
	readded := call("projectGroup.importNested", orcarpc.NestedImportParams{
		ParentID: parent.ID,
		Paths:    []string{firstPath},
	}).(orcarpc.NestedImportResult).Repos
	if len(readded) != 4 || readded[3].ID != first.ID {
		t.Fatalf("reimport did not preserve the standalone repo ID: %+v", readded)
	}

	call("repo.rm", map[string]string{"repo": "id:" + parent.ID})
	for _, repo := range server.catalog.currentRepos() {
		if repo.ID == parent.ID {
			t.Fatal("removed folder root remains in repo catalog")
		}
		if repo.ID != worktreeRepo.ID && repo.ProjectGroupID != "" {
			t.Fatalf("parent removal did not detach child: %+v", repo)
		}
	}
	worktreesAfter, rpcErr := server.catalog.worktreeList(ctx, mustJSON(map[string]string{"repo": "id:" + first.ID}))
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var hasLinked bool
	for _, row := range worktreesAfter.(worktreeList).Worktrees {
		if row.ID == linkedID && workspace.PathsEqual(row.Path, worktreePath) {
			hasLinked = true
		}
	}
	if !hasLinked {
		t.Fatal("nested import or parent removal changed the child's worktree identity")
	}
}

func TestNestedProjectGroupCreateInitCloneAndFailureRetry(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	base := t.TempDir()
	parentPath := filepath.Join(base, "projects")
	if err := os.MkdirAll(parentPath, 0o755); err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(base, "source")
	initNestedGitRepoTest(t, sourcePath)
	server, _ := newTestParityServer(t)
	server.catalog.server = server
	call := spaceRPCCaller(t, server)
	parent := call("repo.add", map[string]string{"path": parentPath, "kind": "folder"}).(map[string]any)["repo"].(orcarpc.RepoInfo)

	failedPath := filepath.Join(parentPath, "retry")
	if _, rpcErr := server.dispatchLocal(context.Background(), localrpc.Request{
		ID: "clone-fail", Method: "projectGroup.importNested",
		Params: mustJSON(orcarpc.NestedImportParams{ParentID: parent.ID, CreateName: "retry", CloneURL: filepath.Join(base, "missing-source")}),
	}); rpcErr == nil {
		t.Fatal("clone from missing local source unexpectedly succeeded")
	}
	if _, err := os.Lstat(failedPath); !os.IsNotExist(err) {
		t.Fatalf("failed clone left an empty destination that blocks retry: %v", err)
	}
	cloned := call("projectGroup.importNested", orcarpc.NestedImportParams{
		ParentID: parent.ID, CreateName: "retry", CloneURL: sourcePath,
	}).(orcarpc.NestedImportResult).Repos
	if len(cloned) != 1 || cloned[0].Kind != "git" || cloned[0].ProjectGroupID != parent.ID {
		t.Fatalf("local clone was not registered: %+v", cloned)
	}
	initialized := call("projectGroup.importNested", orcarpc.NestedImportParams{
		ParentID: parent.ID, CreateName: "initialized", InitGit: true,
	}).(orcarpc.NestedImportResult).Repos
	if len(initialized) != 2 || initialized[1].Kind != "git" {
		t.Fatalf("Git init child was not registered: %+v", initialized)
	}
	plain := call("projectGroup.importNested", orcarpc.NestedImportParams{
		ParentID: parent.ID, CreateName: "plain-child",
	}).(orcarpc.NestedImportResult).Repos
	if len(plain) != 3 || plain[2].Kind != "folder" {
		t.Fatalf("plain child folder was not registered: %+v", plain)
	}
	if !slices.Equal([]string{filepath.Base(plain[0].Path), filepath.Base(plain[1].Path), filepath.Base(plain[2].Path)}, []string{"retry", "initialized", "plain-child"}) {
		t.Fatalf("create operations changed request order: %+v", plain)
	}
	if _, rpcErr := server.dispatchLocal(context.Background(), localrpc.Request{
		ID: "clone-invalid", Method: "projectGroup.importNested",
		Params: mustJSON(orcarpc.NestedImportParams{ParentID: parent.ID, CreateName: "unsafe", CloneURL: "--upload-pack=unsafe"}),
	}); rpcErr == nil {
		t.Fatal("unsafe clone URL was accepted")
	}
	if _, err := os.Lstat(filepath.Join(parentPath, "unsafe")); !os.IsNotExist(err) {
		t.Fatalf("invalid clone URL created a destination: %v", err)
	}
}

func initNestedGitRepoTest(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	runNestedGitTest(t, path, "init", "-b", "main")
	runNestedGitTest(t, path, "-c", "user.email=dev@example.invalid", "-c", "user.name=Dev", "commit", "--allow-empty", "-m", "initial")
}

func runNestedGitTest(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", cwd}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, cwd, err, out)
	}
	return string(out)
}
