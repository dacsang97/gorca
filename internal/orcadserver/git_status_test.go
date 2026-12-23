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

func TestGitPullReportsAutostashConflict(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LC_ALL", "C")
	upstream, local := filepath.Join(root, "upstream"), filepath.Join(root, "local")
	git := func(dir string, args ...string) string {
		t.Helper()
		args = append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + filepath.Join(root, "unused-hooks")}, args...)
		out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	write := func(dir, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte(contents+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(root, "init", "-b", "main", upstream)
	write(upstream, "original")
	git(upstream, "add", ".")
	git(upstream, "commit", "-m", "initial")
	git(root, "clone", upstream, local)
	git(local, "config", "pull.rebase", "false")
	git(local, "config", "merge.autostash", "true")

	s := runtimeServer{catalog: catalog{repos: []orcarpc.RepoInfo{{ID: "fixture", Path: local}}}}
	p, _ := json.Marshal(map[string]any{"worktree": "id:fixture::" + filepath.ToSlash(local)})
	pull := func(wantConflict bool) {
		t.Helper()
		result, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: "git.pull", Params: p})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		if got := result.(map[string]any)["autostashConflict"]; got != wantConflict {
			t.Fatalf("autostashConflict = %v, want %v; result: %v", got, wantConflict, result)
		}
	}
	pull(false)
	write(upstream, "remote edit")
	git(upstream, "commit", "-am", "remote edit")
	write(local, "local edit")
	pull(true)
	if git(local, "rev-parse", "HEAD") != git(upstream, "rev-parse", "HEAD") {
		t.Fatal("pull did not advance HEAD")
	}
	if got := git(local, "show", "stash@{0}:file.txt"); got != "local edit\n" {
		t.Fatalf("stashed file = %q", got)
	}
}

func TestGitSequencerContinueKeepsUnappliedCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) ([]byte, error) {
		return exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + filepath.Join(dir, ".git", "unused-hooks")}, args...)...).CombinedOutput()
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	write("a.txt", "base")
	write("b.txt", "base")
	git("add", ".")
	git("commit", "-qm", "base")
	git("checkout", "-qb", "side")
	write("a.txt", "side")
	git("commit", "-qam", "side a")
	write("b.txt", "side")
	git("commit", "-qam", "side b")
	git("checkout", "-q", "main")
	write("b.txt", "local")
	if out, err := run("cherry-pick", "HEAD..side"); err == nil {
		t.Fatalf("expected second pick to stop: %s", out)
	}
	head := git("rev-parse", "HEAD")
	if got := readWorkspaceGitStatus(t.Context(), dir, false).ConflictOperation; got != "cherry-pick" {
		t.Fatalf("paused operation = %q, want cherry-pick", got)
	}
	s := runtimeServer{catalog: catalog{repos: []orcarpc.RepoInfo{{ID: "fixture", Path: dir}}}}
	params, _ := json.Marshal(map[string]string{"worktree": "id:fixture::" + filepath.ToSlash(dir)})
	_, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: "git.sequencerContinue", Params: params})
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "before applying") {
		t.Fatalf("unexpected continue reply: %v", rpcErr)
	}
	todo, err := os.ReadFile(filepath.Join(dir, ".git", "sequencer", "todo"))
	if err != nil || !strings.Contains(string(todo), "side b") || git("rev-parse", "HEAD") != head {
		t.Fatalf("refused continue changed the sequence: todo=%q err=%v", todo, err)
	}
}

func TestGitSwitchRemotePrefersSameNameTracker(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	dir := t.TempDir()
	git := func(args ...string) string { return runGitTestCmd(t, dir, args...) }
	git("init", "-b", "main")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "upstream")
	git("remote", "add", "origin", ".")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	git("branch", "--set-upstream-to=origin/main", "main")
	git("branch", "--track", "a-tracker", "origin/main")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "local work")
	want := git("rev-parse", "HEAD")
	git("checkout", "a-tracker")
	s := runtimeServer{catalog: catalog{repos: []orcarpc.RepoInfo{{ID: "fixture", Path: dir}}}}
	listed, listErr := s.catalog.worktreeList(t.Context(), nil)
	if listErr != nil {
		t.Fatal(listErr)
	}
	rows := listed.(worktreeList).Worktrees
	if len(rows) != 1 {
		t.Fatalf("got %d worktrees, want one", len(rows))
	}
	p, _ := json.Marshal(map[string]any{
		"worktree": "id:" + rows[0].ID,
		"target":   map[string]string{"kind": "remote", "name": "origin/main"},
	})
	result, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: "git.switchBranch", Params: p})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if got := result.(map[string]any)["branch"]; got != "main" {
		t.Fatalf("branch = %v, want main", got)
	}
	if got := git("rev-parse", "HEAD"); got != want {
		t.Fatalf("HEAD = %s, want local commit %s", got, want)
	}
}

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

func TestGitPublishSelectsDefaultRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	for _, tc := range []struct {
		name    string
		remotes []string
		want    string
	}{
		{"sole non-origin", []string{"fork"}, "fork"},
		{"multiple with origin", []string{"fork", "origin"}, "origin"},
		{"multiple without origin", []string{"fork", "upstream"}, ""},
		{"no remotes", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			runGitTestCmd(t, dir, "init", "-b", "main")
			runGitTestCmd(t, dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "initial")
			for _, name := range tc.remotes {
				remote := t.TempDir()
				runGitTestCmd(t, remote, "init", "--bare")
				runGitTestCmd(t, dir, "remote", "add", name, remote)
			}
			s := runtimeServer{catalog: catalog{repos: []orcarpc.RepoInfo{{ID: "fixture", Path: dir}}}}
			params, _ := json.Marshal(map[string]any{"worktree": "id:fixture::" + filepath.ToSlash(dir), "publish": true})
			_, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: "git.push", Params: params})
			if tc.want == "" {
				if rpcErr == nil {
					t.Fatal("publish succeeded without a default remote")
				}
				return
			}
			if rpcErr != nil {
				t.Fatal(rpcErr)
			}
			if got := runGitTestCmd(t, dir, "rev-parse", "--abbrev-ref", "@{upstream}"); got != tc.want+"/main" {
				t.Fatalf("upstream = %q, want %s/main", got, tc.want)
			}
		})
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
