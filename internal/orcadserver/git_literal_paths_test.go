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
)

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
