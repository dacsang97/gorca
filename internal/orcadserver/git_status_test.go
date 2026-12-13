package orcadserver

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestGitStatusReportsRenameSeparateStagingAndUntracked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		args = append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + filepath.Join(dir, ".git", "unused-hooks")}, args...)
		if out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	write("old name.txt", "initial\n")
	write(".gitignore", "ignored.tmp\n")
	git("add", ".")
	git("commit", "-m", "initial")
	git("mv", "old name.txt", "đổi tên.txt")
	write("đổi tên.txt", "edited later\n")
	write("untracked file.txt", "new\n")
	write("ignored.tmp", "local\n")
	// Resolve the worktree through the catalog rather than accepting a caller-controlled directory.
	s := runtimeServer{catalog: catalog{repos: []orcarpc.RepoInfo{{ID: "fixture", Path: dir}}}}
	p, _ := json.Marshal(map[string]any{"worktree": "id:fixture::" + filepath.ToSlash(dir), "includeIgnored": true})
	result, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: "git.status", Params: p})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	status := result.(workspaceGitStatus)
	if status.ReadError != "" || status.Branch != "refs/heads/main" || status.Head == "" || status.UpstreamStatus.HasUpstream {
		t.Fatalf("unexpected branch status: %+v", status)
	}
	want := map[orcarpc.GitStatusEntry]bool{
		{Path: "đổi tên.txt", OldPath: "old name.txt", Status: "renamed", Area: "staged"}: true,
		{Path: "đổi tên.txt", Status: "modified", Area: "unstaged"}:                       true,
		{Path: "untracked file.txt", Status: "untracked", Area: "untracked"}:              true,
	}
	for _, row := range status.Entries {
		if !want[row] {
			t.Fatalf("unexpected row %+v", row)
		}
		delete(want, row)
	}
	if len(want) != 0 {
		t.Fatalf("missing rows %+v", want)
	}
	if status.IgnoredPaths == nil || strings.Join(*status.IgnoredPaths, ",") != "ignored.tmp" {
		t.Fatal("ignored file not separately reported")
	}
	git("checkout", "--detach")
	if detached := readWorkspaceGitStatus(t.Context(), dir, false); detached.Branch != "" || detached.Head != status.Head || detached.ReadError != "" {
		t.Fatalf("detached HEAD reported as a branch: %+v", detached)
	}
}

func TestGitStatusDoesNotReadEnclosingRepositoryForFolderProject(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "git", "init", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(root, "outside.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "project")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	s := runtimeServer{catalog: catalog{repos: []orcarpc.RepoInfo{{ID: "folder", Path: folder, Kind: "folder"}}}}
	p, err := json.Marshal(map[string]any{"worktree": "id:folder::" + folder, "includeIgnored": true})
	if err != nil {
		t.Fatal(err)
	}
	result, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: "git.status", Params: p})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	status := result.(workspaceGitStatus)
	if status.Entries == nil || len(status.Entries) != 0 || status.ReadError == "" || status.Head != "" {
		t.Fatalf("expected an unavailable Git status with no entries, got %+v", status)
	}
}

func TestGitStatusLimitsUntrackedRowsAndHandlesUnmergedRecord(t *testing.T) {
	var s workspaceGitStatus
	input := "u UU N... 100644 100644 100644 100644 one two three file with spaces\x00" + strings.Repeat("? untracked\x00", gitStatusLimit)
	if err := s.readPorcelain(strings.NewReader(input)); !errors.Is(err, errStatusLimit) || len(s.Entries) != gitStatusLimit {
		t.Fatalf("unbounded result: %d, %v", len(s.Entries), err)
	}
	if row := s.Entries[0]; row.Path != "file with spaces" || row.ConflictKind != "both_modified" || row.ConflictStatus != "unresolved" || row.Area != "unstaged" {
		t.Fatalf("wrong conflict %+v", row)
	}
}
