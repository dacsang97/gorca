package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcacli"
)

func TestOrcaCLIRepoLifecycle(t *testing.T) {
	base := makeShortTempDir(t, "orca-cli-")
	profile := filepath.Join(base, "runtime")
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(key, base)
	}
	for _, key := range []string{"ORCA_USER_DATA_PATH", "ORCA_USER_DATA", "GORCA_GO_ORCAD_PROFILE"} {
		t.Setenv(key, profile)
	}
	for _, key := range strings.Fields("ORCA_PAIRING_CODE ORCA_REMOTE_PAIRING ORCA_ENVIRONMENT ORCA_RUNTIME_SOURCE_ID ORCA_RUNTIME_SOURCE_INCARNATION ORCA_RUNTIME_SOURCE_PROFILE_PATH ORCA_WORKTREE_ID ORCA_AGENT_SESSION_TOOL_TOKEN ORCA_TERMINAL_HANDLE ORCA_PANE_KEY") {
		t.Setenv(key, "")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	runGitIn(t, ctx, base, "init", "-b", "main", "example")
	repo := filepath.Join(base, "example")
	runGitIn(t, ctx, repo, "-c", "user.email=dev@example.invalid", "-c", "user.name=Dev", "commit", "--allow-empty", "-m", "initial")
	runGitIn(t, ctx, repo, "branch", "stable")
	runGitIn(t, ctx, repo, "-c", "user.email=dev@example.invalid", "-c", "user.name=Dev", "commit", "--allow-empty", "-m", "second")
	client := connectGroupRuntime(t, ctx, profile)
	run := func(args ...string) json.RawMessage {
		t.Helper()
		var out, errs bytes.Buffer
		var response struct{ Result json.RawMessage }
		if code := orcacli.Run(ctx, append(args, "--json"), repo, strings.NewReader(""), &out, &errs); code != 0 || json.Unmarshal(out.Bytes(), &response) != nil || len(response.Result) == 0 {
			t.Fatalf("%v exited %d: %s %s", args, code, out.String(), errs.String())
		}
		return response.Result
	}
	run("repo", "add", "--path", repo)
	repos, err := client.RepoList(ctx)
	if err != nil || len(repos) != 1 || repos[0].ID == "" {
		t.Fatalf("repo add: %+v %v", repos, err)
	}
	id := repos[0].ID
	run("worktree", "current")
	run("project", "list")
	run("project", "setups")
	run("repo", "set", "--repo", "id:"+id, "--external-worktree-visibility", "hide")
	run("repo", "set-base-ref", "--repo", "id:"+id, "--ref", "stable")
	run("worktree", "create", "--repo", "id:"+id, "--name", "feature")
	runGitIn(t, ctx, repo, "merge-base", "--is-ancestor", "feature", "stable")
	repos, err = client.RepoList(ctx)
	if err != nil || len(repos) != 1 || repos[0].WorktreeBaseRef != "stable" || repos[0].ExternalWorktreeVisibility != "hide" {
		t.Fatalf("repo settings: %+v %v", repos, err)
	}
	for _, verb := range []string{"hide", "unhide"} {
		run("repo", verb, "--repo", "id:"+id)
		rows, err := client.RepoList(ctx)
		if err != nil || len(rows) != 1 || rows[0].ID != id || (rows[0].HiddenAt != nil) != (verb == "hide") {
			t.Fatalf("repo %s: %+v %v", verb, rows, err)
		}
	}
}
