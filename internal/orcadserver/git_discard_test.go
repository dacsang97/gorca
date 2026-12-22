package orcadserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscardGitPathsPreservesNestedWorktree(t *testing.T) {
	_, repo := setupAutomationTestServer(t, "absent")
	nested := filepath.Join(repo, "parent", "nested worktree")
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "--detach", nested)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("worktree add: %v: %s", err, out)
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, target := range []string{"parent/nested worktree", "parent"} {
		for _, name := range []string{"untracked", "parent/nested worktree/local"} {
			if err := root.WriteFile(filepath.FromSlash(name), []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := discardGitPaths(t.Context(), root, repo, []string{"untracked", target}); err == nil || !strings.Contains(err.Message, "still checked out") {
			t.Fatalf("discard %q: %v", target, err)
		}
		for _, name := range []string{"untracked", "parent/nested worktree/local"} {
			if got, err := root.ReadFile(filepath.FromSlash(name)); err != nil || string(got) != "keep" {
				t.Fatalf("%s = %q, %v", name, got, err)
			}
		}
	}
	// A stale worktree registration must not block discarding ordinary files.
	if err := os.RemoveAll(nested); err != nil {
		t.Fatal(err)
	}
	if err := discardGitPaths(t.Context(), root, repo, []string{"parent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lstat("parent"); !os.IsNotExist(err) {
		t.Fatalf("parent was not removed: %v", err)
	}
}

func TestDiscardGitPathsProtectsReplacementContent(t *testing.T) {
	for _, tc := range []struct {
		name              string
		tracked           string
		replacement       string
		explicitlyDiscard bool
	}{
		{"replacement directory", "tracked", "tracked/keep", false},
		{"ignored replacement content", "tracked", "tracked/ignored", false},
		{"replacement ancestor file", "tracked/file", "tracked", false},
		{"explicit untracked discard", "tracked", "tracked/remove", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, repo := setupAutomationTestServer(t, "absent")
			write := func(rel, contents string) {
				t.Helper()
				p := filepath.Join(repo, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(contents), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			git := func(args ...string) {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir = repo
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
			}
			write(tc.tracked, "indexed")
			write(".gitignore", "ignored\n")
			git("add", "--", tc.tracked, ".gitignore")
			if err := os.RemoveAll(filepath.Join(repo, "tracked")); err != nil {
				t.Fatal(err)
			}
			write(tc.replacement, "local content")
			root, err := os.OpenRoot(repo)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			paths := []string{tc.tracked}
			if tc.explicitlyDiscard {
				paths = append(paths, tc.replacement)
				if err := discardGitPaths(t.Context(), root, repo, paths); err != nil {
					t.Fatal(err)
				}
				contents, err := root.ReadFile(tc.tracked)
				if err != nil || string(contents) != "indexed" {
					t.Fatalf("restored content = %q, %v", contents, err)
				}
				return
			}
			if err := discardGitPaths(t.Context(), root, repo, paths); err == nil || !strings.Contains(err.Message, "would be overwritten") {
				t.Fatalf("unexpected error: %v", err)
			}
			contents, err := root.ReadFile(tc.replacement)
			if err != nil || string(contents) != "local content" {
				t.Fatalf("replacement content = %q, %v", contents, err)
			}
		})
	}
}
