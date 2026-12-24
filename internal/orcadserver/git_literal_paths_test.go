package orcadserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

func TestGitCheckIgnoredLargeTree(t *testing.T) {
	srv, repo := setupAutomationTestServer(t, "absent")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("ignored/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ignored := []string{"ignored/ leading space", "ignored/é.txt"}
	if filepath.Separator != '\\' {
		ignored = append(ignored, "ignored/trailing space ", "ignored/embedded\nnewline")
	}
	paths := make([]string, 4000, 4000+len(ignored))
	for i := range paths {
		paths[i] = fmt.Sprintf("src/%s/%04d.go", strings.Repeat("nested", 12), i)
	}
	paths = append(paths, ignored...)
	for _, tc := range []struct {
		name  string
		paths []string
		want  []string
	}{
		{"large tree", paths, ignored},
		{"no matches", []string{"src/main.go"}, nil},
		{"no paths", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params, _ := json.Marshal(map[string]any{"worktree": "repo-1::" + repo, "paths": tc.paths})
			out, rpcErr, handled := srv.catalog.dispatchGitExtra(t.Context(), nil, localrpc.Request{Method: "git.checkIgnored", Params: params})
			if !handled || rpcErr != nil {
				t.Fatalf("git.checkIgnored: handled=%v err=%v", handled, rpcErr)
			}
			got := out.(map[string]any)["ignoredPaths"].([]string)
			if !slices.Equal(got, tc.want) || got == nil {
				t.Fatalf("ignoredPaths = %q; want %q (non-null)", got, tc.want)
			}
		})
	}
}

func TestGitDiffPreservesPOSIXBackslashes(t *testing.T) {
	if filepath.Separator == '\\' {
		t.Skip("Windows cannot store literal backslashes in file names")
	}
	srv, repo := setupAutomationTestServer(t, "absent")
	const tracked = `docs\guide.txt`
	const untracked = `docs\draft.txt`
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(tracked, "original\n")
	cmd := exec.Command("git", "add", "--", tracked)
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	write(tracked, "edited\n")
	write(untracked, "draft\n")
	for _, tc := range []struct{ file, original, modified string }{
		{tracked, "original\n", "edited\n"},
		{untracked, "", "draft\n"},
	} {
		params, _ := json.Marshal(map[string]string{"worktree": "repo-1::" + repo, "filePath": tc.file})
		out, rpcErr, handled := srv.catalog.dispatchGitExtra(t.Context(), nil, localrpc.Request{Method: "git.diff", Params: params})
		got, ok := out.(map[string]any)
		if !handled || rpcErr != nil || !ok || got["originalContent"] != tc.original || got["modifiedContent"] != tc.modified {
			t.Fatalf("%s: got %v, error %v", tc.file, out, rpcErr)
		}
	}
}

func TestGitDiffMissingAndUnreadableWorkingSide(t *testing.T) {
	srv, repo := setupAutomationTestServer(t, "absent")
	const file = "tracked.txt"
	path := filepath.Join(repo, file)
	if err := os.WriteFile(path, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "add", "--", file)
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	params, _ := json.Marshal(map[string]string{"worktree": "repo-1::" + repo, "filePath": file})
	req := localrpc.Request{Method: "git.diff", Params: params}
	out, rpcErr, handled := srv.catalog.dispatchGitExtra(t.Context(), nil, req)
	got, ok := out.(map[string]any)
	if !handled || rpcErr != nil || !ok || got["originalContent"] != "original\n" || got["modifiedContent"] != "" {
		t.Fatalf("missing file: got %v, error %v", out, rpcErr)
	}
	// Replacing a file with a directory makes it unreadable as a file even
	// when the tests run with privileges that bypass file permissions.
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	out, rpcErr, handled = srv.catalog.dispatchGitExtra(t.Context(), nil, req)
	if !handled || rpcErr == nil || out != nil {
		t.Fatalf("unreadable file: got %v, error %v", out, rpcErr)
	}
}

func TestGitDiffPDFWithoutNUL(t *testing.T) {
	srv, repo := setupAutomationTestServer(t, "absent")
	for _, tc := range []struct{ path, content, kind string }{
		{"report.PDF", "\n%PDF-1.7\n1 0 obj\nendobj\n%%EOF\n", "binary"},
		{"report.txt", "%PDF-1.7\n", "text"},
		{"notes.pdf", "plain text\n", "text"},
	} {
		if err := os.WriteFile(filepath.Join(repo, tc.path), []byte(tc.content), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, staged := range []bool{false, true} {
			if staged {
				cmd := exec.Command("git", "add", "--", tc.path)
				cmd.Dir = repo
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git add: %v: %s", err, out)
				}
			}
			params, _ := json.Marshal(map[string]any{
				"worktree": "repo-1::" + repo, "filePath": tc.path, "staged": staged,
			})
			out, rpcErr, handled := srv.catalog.dispatchGitExtra(t.Context(), nil, localrpc.Request{Method: "git.diff", Params: params})
			got, ok := out.(map[string]any)
			if !handled || rpcErr != nil || !ok || got["kind"] != tc.kind {
				t.Fatalf("%s staged=%t: got %v, error %v; want %s", tc.path, staged, out, rpcErr, tc.kind)
			}
		}
	}
}

func TestGitDiffStagedRenameWithoutOldPath(t *testing.T) {
	srv, repo := setupAutomationTestServer(t, "absent")
	const oldPath, newPath, addedPath = "[old name].txt", "[new name].txt", "added.txt"
	original := strings.Repeat("keep this line in the renamed file\n", 10) + "old\n"
	modified := strings.Repeat("keep this line in the renamed file\n", 10) + "new\n"
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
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
	write(oldPath, original)
	git("add", "--", oldPath)
	git("commit", "-m", "add source")
	git("mv", "--", oldPath, newPath)
	write(newPath, modified)
	write(addedPath, "unrelated addition\n")
	git("add", "--", newPath, addedPath)
	write(newPath, "unstaged edit\n")

	for _, tc := range []struct{ path, before, after string }{
		{newPath, original, modified},
		{addedPath, "", "unrelated addition\n"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			params, _ := json.Marshal(map[string]any{
				"worktree": "repo-1::" + repo, "filePath": tc.path, "staged": true,
			})
			out, rpcErr, handled := srv.catalog.dispatchGitExtra(t.Context(), nil, localrpc.Request{Method: "git.diff", Params: params})
			got, ok := out.(map[string]any)
			if !handled || rpcErr != nil || !ok || got["originalContent"] != tc.before || got["modifiedContent"] != tc.after {
				t.Fatalf("git.diff %q = %v, error %v", tc.path, out, rpcErr)
			}
		})
	}
}

func TestGitFileActionsUseLiteralPaths(t *testing.T) {
	for _, mode := range []string{"default", "GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"} {
		t.Run(mode, func(t *testing.T) {
			for _, key := range []string{"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"} {
				t.Setenv(key, "0")
			}
			srv, repo := setupAutomationTestServer(t, "absent")
			const target, sibling = "[id].txt", "i.txt"
			write := func(name, text string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			git := func(args ...string) string {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir = repo
				out, err := cmd.Output()
				if err != nil {
					var exit *exec.ExitError
					if errors.As(err, &exit) {
						t.Fatalf("git %v: %v: %s", args, err, exit.Stderr)
					}
					t.Fatalf("git %v: %v", args, err)
				}
				return strings.TrimSpace(string(out))
			}
			write(target, "original\n")
			write(sibling, "original\n")
			git("add", ".")
			git("commit", "-m", "add paths")
			write(target, "edited\n")
			write(sibling, "edited\n")
			if mode != "default" {
				t.Setenv(mode, "1")
			}
			params, err := json.Marshal(map[string]string{"worktree": "repo-1::" + repo, "filePath": target})
			if err != nil {
				t.Fatal(err)
			}
			call := func(method string) {
				t.Helper()
				_, rpcErr, handled := srv.catalog.dispatchGitExtra(t.Context(), nil, localrpc.Request{Method: method, Params: params})
				if !handled || rpcErr != nil {
					t.Fatalf("%s: handled=%v, error=%v", method, handled, rpcErr)
				}
			}
			call("git.stage")
			if got := git("diff", "--cached", "--name-only"); got != target {
				t.Fatalf("staged paths = %q, want %q", got, target)
			}
			call("git.unstage")
			if got := git("diff", "--cached", "--name-only"); got != "" {
				t.Fatalf("paths still staged: %q", got)
			}
			call("git.discard")
			if got := git("diff", "--name-only"); got != sibling {
				t.Fatalf("remaining edits = %q, want %q", got, sibling)
			}
		})
	}
}
