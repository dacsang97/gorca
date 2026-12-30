package orcadserver

import (
	"encoding/json"
	"net/url"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestGitHubThreadSources(t *testing.T) {
	dir := t.TempDir()
	initTestGitRepo(t, dir)
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	origin := func(remote string) {
		t.Helper()
		if err := exec.Command("git", "-C", dir, "config", "remote.origin.url", remote).Run(); err != nil {
			t.Fatal(err)
		}
	}
	s := runtimeServer{root: t.TempDir(), catalog: catalog{repos: []orcarpc.RepoInfo{{ID: "fixture", Path: dir}}}}
	const updated = "2026-04-18T04:23:00Z"
	issue := map[string]any{"number": 1, "title": "Bug", "state": "open", "html_url": "https://github.com/o/r/issues/1", "updated_at": updated}
	pr := map[string]any{"number": 2, "title": "Fix", "state": "closed", "html_url": "https://github.com/o/r/pull/2", "pull_request": map[string]string{"merged_at": "2026-01-01T00:00:00Z"}}
	foreign := map[string]any{"number": 3, "title": "Private", "html_url": "https://github.com/other/r/issues/3"}
	gh := installFakeGH(t, func(req ghRequest) ghReply {
		u, err := url.Parse(req.Path)
		if err != nil {
			t.Fatal(err)
		}
		switch u.Path {
		case "user":
			return ghOK(map[string]string{"login": "dev"})
		case "repos/o/r/issues":
			if u.Query().Get("sort") != "updated" || u.Query().Get("state") != "open" {
				t.Fatal(req.Path)
			}
			return ghOK([]any{issue})
		case "repos/o/r/issues/2":
			return ghOK(pr)
		case "repos/o/r/issues/4":
			return ghStatus(404)
		case "repos/o/r/issues/5":
			return ghStatus(401)
		case "search/issues":
			switch u.Query().Get("q") {
			case `repo:o/r "Fix" "OR" "repo:other/r"`, "repo:o/r is:pr", "repo:o/r is:pr is:open", `repo:o/r is:issue "fix"`:
				return ghOK(map[string]any{"items": []any{foreign, pr, issue}})
			default:
				t.Fatalf("unsafe or incorrect query %q", req.Path)
				return ghReply{}
			}
		default:
			t.Fatalf("unexpected path %q", req.Path)
			return ghReply{}
		}
	})
	call := func(query string, wantError bool) []orcarpc.GitHubThreadSource {
		t.Helper()
		params, _ := json.Marshal(map[string]string{"repo": "fixture::" + filepath.ToSlash(dir), "query": query})
		out, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: "github.listWorkItems", Params: params})
		if (rpcErr != nil) != wantError {
			t.Fatalf("query %q: error %v, result %v", query, rpcErr, out)
		}
		if wantError {
			return nil
		}
		return out.(map[string]any)["items"].([]orcarpc.GitHubThreadSource)
	}
	for _, remote := range []string{"https://notgithub.com/o/r", "git@github.com:o/..", "https://github.com@evil.example/o/r"} {
		origin(remote)
		call("", true)
	}
	origin("git@github.com:o/r.git")
	call(`fix" OR repo:other/r`, true)
	call("https://github.com/other/r/pull/2", true)
	call("is:issue https://notgithub.com/o/r/issues/1", true)
	if gh.count() != 0 {
		t.Fatal("invalid origin or query reached GitHub")
	}
	if rows := call("", false); len(rows) != 1 || rows[0].Kind != "issue" || rows[0].Number != 1 || rows[0].UpdatedAt != updated {
		t.Fatal(rows)
	}
	if rows := call("is:issue fix", false); len(rows) != 1 || rows[0].Kind != "issue" {
		t.Fatal(rows)
	}
	for _, query := range []string{"is:pr is:open", "is:issue #2", "is:pr is:open #2"} {
		if rows := call(query, false); len(rows) != 0 {
			t.Fatal(rows)
		}
	}
	if rows := call("Fix OR repo:other/r", false); len(rows) != 2 || rows[0].Number != 2 || rows[1].Number != 1 {
		t.Fatal(rows)
	}
	for _, query := range []string{"#2", "2", "is:pr", "is:pr https://github.com/O/R/pull/2#discussion"} {
		if rows := call(query, false); len(rows) != 1 || rows[0].Kind != "pr" || rows[0].State != "merged" || rows[0].Number != 2 {
			t.Fatal(rows)
		}
	}
	if rows := call("#4", false); len(rows) != 0 {
		t.Fatal(rows)
	}
	call("#5", true)
}
