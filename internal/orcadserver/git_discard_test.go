package orcadserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscardGitPathsProtectsNestedWorktrees(t *testing.T) {
	_, repo := setupAutomationTestServer(t, "absent")
	nested := filepath.Join("scratch", "nested checkout")
	cmd := exec.Command("git", "worktree", "add", "--detach", nested)
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("add worktree: %v: %s", err, out)
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("untracked", []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, selection := range []string{filepath.ToSlash(nested), "scratch"} {
		t.Run(selection, func(t *testing.T) {
			err := discardGitPaths(t.Context(), root, repo, []string{"untracked", selection})
			if err == nil || !strings.Contains(err.Message, "Git worktree") {
				t.Fatalf("discard error = %v", err)
			}
			if _, err := root.Stat(filepath.Join(nested, ".git")); err != nil {
				t.Fatal(err)
			}
			if _, err := root.Stat("untracked"); err != nil {
				t.Fatalf("bulk discard partially applied: %v", err)
			}
		})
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
