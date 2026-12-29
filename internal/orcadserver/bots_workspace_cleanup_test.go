package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// botCleanupEnv is a repository with one worktree a bot's finished worker made, last used at used.
type botCleanupEnv struct {
	srv  *runtimeServer
	call func(string, any) any
	repo string
	wt   orcarpc.WorktreeInfo
	work *orchWorker
}

func (e *botCleanupEnv) git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	all := append([]string{"-c", "user.email=test@example.invalid", "-c", "user.name=Test", "-c", "commit.gpgSign=false"}, args...)
	out, stderr, err := runGitCommand(context.Background(), dir, 10*time.Second, all...)
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, stderr)
	}
	return strings.TrimSpace(string(out))
}

func (e *botCleanupEnv) commit(t *testing.T, used time.Time) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.wt.Path, "work.txt"), []byte("work"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.git(t, e.wt.Path, "add", "work.txt")
	t.Setenv("GIT_COMMITTER_DATE", used.Format(time.RFC3339))
	e.git(t, e.wt.Path, "commit", "-m", "bot work")
}

func newBotCleanupEnv(t *testing.T, used time.Time) *botCleanupEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	srv, _ := newTestParityServer(t)
	e := &botCleanupEnv{srv: srv, call: spaceRPCCaller(t, srv), repo: filepath.Join(t.TempDir(), "repo")}
	if err := os.Mkdir(e.repo, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_COMMITTER_DATE", used.Format(time.RFC3339))
	e.git(t, e.repo, "init", "-b", "main")
	e.git(t, e.repo, "commit", "--allow-empty", "-m", "initial")
	repo := e.call("repo.add", map[string]string{"path": e.repo}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	e.wt = e.call("worktree.create", orcarpc.WorktreeCreateParams{Repo: "id:" + repo.ID, Name: "bot/task"}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	at := used.UnixMilli()
	e.patchMeta(t, map[string]any{"botOwner": map[string]any{"botId": "bot1", "how": "created"}, "createdAt": at, "lastActivityAt": at})
	e.work = &orchWorker{ID: "w1", DispatchID: "ctx1", WorktreeID: e.wt.ID, Status: "done", CreatedWorktree: true, CreatedAt: at, UpdatedAt: at}
	srv.orchestration.state.Workers = []*orchWorker{e.work}
	e.call("settings.update", map[string]any{botWorkspaceCleanupSettingKey: true})
	return e
}

func (e *botCleanupEnv) patchMeta(t *testing.T, fields map[string]any) {
	t.Helper()
	_, err := e.srv.catalog.currentStore().MutateDomains(context.Background(), []string{"worktreeMeta"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		meta := map[string]map[string]any{}
		_ = json.Unmarshal(cur["worktreeMeta"], &meta)
		if meta[e.wt.ID] == nil {
			meta[e.wt.ID] = map[string]any{"displayName": "bot/task"}
		}
		for k, v := range fields {
			meta[e.wt.ID][k] = v
		}
		return map[string]json.RawMessage{"worktreeMeta": mustJSON(meta)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.catalog.noteWorkspaceMutated()
}

func (e *botCleanupEnv) exists() bool {
	_, err := os.Stat(e.wt.Path)
	return err == nil
}

func (e *botCleanupEnv) clean() workspaceCleanupRun {
	return e.srv.cleanBotWorkspaces(context.Background(), map[string]bool{})
}

func TestBotWorkspaceCleanupDeletesLandedAndIdleWorkAndKeepsTheBranch(t *testing.T) {
	for name, tc := range map[string]struct {
		used   time.Duration
		commit bool
		land   bool
		reason string
	}{
		"landed": {2 * time.Hour, true, true, botWorkspaceLanded},
		"idle":   {8 * 24 * time.Hour, true, false, botWorkspaceIdle},
	} {
		t.Run(name, func(t *testing.T) {
			used := time.Now().Add(-tc.used)
			e := newBotCleanupEnv(t, used)
			e.commit(t, used)
			if tc.land {
				e.git(t, e.repo, "merge", "--no-ff", "-m", "land", "bot/task")
			}
			run := e.clean()
			if run.Counts.Removed != 1 || run.Rows[0].Reason != tc.reason || run.Rows[0].BranchKept != "bot/task" || e.exists() {
				t.Fatalf("run %+v, still there: %v", run, e.exists())
			}
			if e.git(t, e.repo, "branch", "--list", "bot/task") == "" {
				t.Fatal("the branch went with the workspace")
			}
			if runs := readWorkspaceCleanupRuns(e.srv.catalog.currentStore()); len(runs) != 1 || runs[0].Trigger != botWorkspaceTrigger {
				t.Fatalf("report %+v", runs)
			}
		})
	}
}

func TestBotWorkspaceCleanupKeepsWhatIsStillUsed(t *testing.T) {
	const day = 24 * time.Hour
	for name, tc := range map[string]struct {
		used  time.Duration
		cause string // "" when the workspace is not this cleanup's at all
		hold  func(t *testing.T, e *botCleanupEnv)
	}{
		"idle for less than a week": {6 * day, "waiting", func(*testing.T, *botCleanupEnv) {}},
		"used within the hour":      {8 * day, "recently-active", func(_ *testing.T, e *botCleanupEnv) { e.work.UpdatedAt = time.Now().UnixMilli() }},
		"untracked file": {8 * day, "uncommitted-changes", func(t *testing.T, e *botCleanupEnv) {
			if err := os.WriteFile(filepath.Join(e.wt.Path, "notes.txt"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		"worktree in an ignored folder": {8 * day, "nested-checkout", func(t *testing.T, e *botCleanupEnv) {
			if err := os.WriteFile(filepath.Join(e.repo, ".git", "info", "exclude"), []byte(".wt/\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			e.git(t, e.wt.Path, "worktree", "add", "-b", "inner", ".wt/inner")
			if err := os.WriteFile(filepath.Join(e.wt.Path, ".wt", "inner", "draft.txt"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		"unreadable project policy": {8 * day, "", func(t *testing.T, e *botCleanupEnv) {
			_, err := e.srv.catalog.currentStore().MutateDomains(context.Background(), []string{"repos"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
				var repos []map[string]any
				_ = json.Unmarshal(cur["repos"], &repos)
				repos[0]["workspaceCleanupPolicy"] = "off"
				return map[string]json.RawMessage{"repos": mustJSON(repos)}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}},
		"detached head":   {8 * day, "git-unknown", func(t *testing.T, e *botCleanupEnv) { e.git(t, e.wt.Path, "checkout", "--detach") }},
		"pinned":          {8 * day, "pinned", func(t *testing.T, e *botCleanupEnv) { e.patchMeta(t, map[string]any{"isPinned": true}) }},
		"running worker":  {8 * day, "bot-work-active", func(_ *testing.T, e *botCleanupEnv) { e.work.Status = "running" }},
		"retained worker": {8 * day, "bot-work-active", func(_ *testing.T, e *botCleanupEnv) { e.work.Retained = true }},
		"a second worker": {8 * day, "bot-work-active", func(_ *testing.T, e *botCleanupEnv) {
			e.srv.orchestration.state.Workers = append(e.srv.orchestration.state.Workers, &orchWorker{ID: "w2", DispatchID: "ctx2", WorktreeID: e.wt.ID, Status: "running"})
		}},
		"followed bot work": {8 * day, "bot-work-active", func(t *testing.T, e *botCleanupEnv) {
			if err := e.srv.recordBotWorkStarting(context.Background(), "bot1", "chat1", "ctx1"); err != nil {
				t.Fatal(err)
			}
		}},
		"someone's own chat": {8 * day, "agent-running", func(_ *testing.T, e *botCleanupEnv) {
			e.srv.agentSessions.mu.Lock()
			e.srv.agentSessions.sessions["mine"] = &persistedAgentSession{SessionID: "mine", WorktreeID: e.wt.ID, Status: "idle"}
			e.srv.agentSessions.mu.Unlock()
		}},
		"not made by a bot": {8 * day, "", func(t *testing.T, e *botCleanupEnv) { e.patchMeta(t, map[string]any{"botOwner": nil}) }},
		"handed to a bot": {8 * day, "", func(t *testing.T, e *botCleanupEnv) {
			e.patchMeta(t, map[string]any{"botOwner": map[string]any{"botId": "bot1", "how": "handed"}})
		}},
		"released by its bot": {8 * day, "", func(t *testing.T, e *botCleanupEnv) {
			e.patchMeta(t, map[string]any{"botOwner": map[string]any{"botId": "bot1", "how": "created", "released": true}})
		}},
		"another installation's": {8 * day, "", func(t *testing.T, e *botCleanupEnv) {
			e.patchMeta(t, map[string]any{"botOwner": map[string]any{"botId": "bot1", "how": "created", "installationId": "elsewhere"}})
		}},
		"worker given a workspace": {8 * day, "", func(_ *testing.T, e *botCleanupEnv) { e.work.CreatedWorktree = false }},
		"turned off": {8 * day, "", func(_ *testing.T, e *botCleanupEnv) {
			e.call("settings.update", map[string]any{botWorkspaceCleanupSettingKey: false})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			used := time.Now().Add(-tc.used)
			e := newBotCleanupEnv(t, used)
			e.commit(t, used)
			tc.hold(t, e)
			run := e.clean()
			if !e.exists() || run.Counts.Removed != 0 {
				t.Fatalf("deleted: %+v", run)
			}
			if tc.cause == "" && len(run.Rows) != 0 || tc.cause != "" && (len(run.Rows) != 1 || run.Rows[0].KeepCause != tc.cause) {
				t.Fatalf("rows %+v, want cause %q", run.Rows, tc.cause)
			}
			if len(readWorkspaceCleanupRuns(e.srv.catalog.currentStore())) != 0 {
				t.Fatal("a pass that deleted nothing left a report")
			}
		})
	}
}

func TestBotWorkspaceCleanupAsksGitHubAboutTheBranch(t *testing.T) {
	real := botWorkGH
	defer func() { botWorkGH = real }()
	const week = 8 * 24 * time.Hour
	const github = "https://github.com/acme/app.git"
	for name, tc := range map[string]struct {
		used    time.Duration
		origin  string
		answers map[string]string // by a part of the gh command; HEAD stands for the branch's commit
		setup   func(t *testing.T, e *botCleanupEnv)
		cause   string // "" when the workspace is deleted
	}{
		"no pull request":     {week, github, map[string]string{"repo view acme/app": `{}`, "pr list": `[]`}, nil, ""},
		"open pull request":   {week, github, map[string]string{"repo view": `{}`, "pr list": `[{"state":"OPEN","headRefOid":"HEAD"}]`}, nil, "open-pr"},
		"squash merged":       {2 * time.Hour, github, map[string]string{"repo view": `{}`, "pr list": `[{"state":"MERGED","headRefOid":"HEAD"}]`}, nil, ""},
		"commits after merge": {2 * time.Hour, github, map[string]string{"repo view": `{}`, "pr list": `[{"state":"MERGED","headRefOid":"0000"}]`}, nil, "waiting"},
		"GitHub unreachable":  {week, github, nil, nil, "review-unknown"},
		"unknown ssh alias":   {week, "git@github-work:acme/app.git", nil, nil, "review-unknown"},
		"another host":        {week, "https://gitlab.example/acme/app.git", nil, nil, "review-unknown"},
		"insteadOf address": {week, "gh:acme/app", map[string]string{"repo view": `{}`, "pr list": `[{"state":"OPEN"}]`}, func(t *testing.T, e *botCleanupEnv) {
			e.git(t, e.repo, "config", "url.https://github.com/.insteadOf", "gh:")
		}, "open-pr"},
		"open in the forked repository": {week, github, map[string]string{
			"repo view": `{"parent":{"name":"app","owner":{"login":"upstream"}}}`, "--repo upstream/app": `[{"state":"OPEN"}]`, "--repo acme/app": `[]`,
		}, nil, "open-pr"},
		"pushed under another name": {week, github, map[string]string{"repo view": `{}`, "--head=renamed": `[{"state":"OPEN"}]`, "--head=bot/task": `[]`}, func(t *testing.T, e *botCleanupEnv) {
			e.git(t, e.repo, "update-ref", "refs/remotes/origin/renamed", "bot/task")
		}, "open-pr"},
		"reported by the worker": {week, github, map[string]string{"repo view": `{}`, "pr list": `[]`, "pr view https://github.com/acme/app/pull/7": `{"state":"OPEN"}`}, func(t *testing.T, e *botCleanupEnv) {
			if err := e.srv.recordBotWorkStarting(context.Background(), "bot1", "chat1", "ctx1"); err != nil {
				t.Fatal(err)
			}
			db, _ := e.srv.botItemsDB()
			if _, err := db.Exec(`UPDATE bot_work SET status = 'closed', closed_at = 1, pr_url = 'https://github.com/acme/app/pull/7'`); err != nil {
				t.Fatal(err)
			}
		}, "open-pr"},
	} {
		t.Run(name, func(t *testing.T) {
			used := time.Now().Add(-tc.used)
			e := newBotCleanupEnv(t, used)
			e.commit(t, used)
			e.git(t, e.repo, "remote", "add", "origin", tc.origin)
			if tc.setup != nil {
				tc.setup(t, e)
			}
			head := e.git(t, e.wt.Path, "rev-parse", "HEAD")
			botWorkGH = func(_ context.Context, _ string, args ...string) ([]byte, error) {
				for part, out := range tc.answers {
					if strings.Contains(strings.Join(args, " "), part) {
						return []byte(strings.ReplaceAll(out, "HEAD", head)), nil
					}
				}
				return nil, errors.New("offline")
			}
			run := e.clean()
			if len(run.Rows) != 1 || run.Rows[0].KeepCause != tc.cause || e.exists() != (tc.cause != "") {
				t.Fatalf("run %+v, want cause %q", run, tc.cause)
			}
		})
	}
}

// A chat worker that ends its turn without reporting stays "running": it goes by idle days alone.
func TestBotWorkspaceCleanupOfARestingChatWorker(t *testing.T) {
	for name, tc := range map[string]struct {
		used    time.Duration
		status  string
		removed int
	}{
		"idle for a week":  {8 * 24 * time.Hour, "idle", 1},
		"landed today":     {2 * time.Hour, "idle", 0},
		"still in a turn":  {8 * 24 * time.Hour, "running", 0},
		"its chat is gone": {8 * 24 * time.Hour, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			used := time.Now().Add(-tc.used)
			e := newBotCleanupEnv(t, used)
			e.work.Status, e.work.WorkerSessionID = "running", "chat"
			if tc.status != "" {
				e.srv.agentSessions.mu.Lock()
				e.srv.agentSessions.sessions["chat"] = &persistedAgentSession{SessionID: "chat", WorktreeID: e.wt.ID, Status: tc.status, UpdatedAt: used.UnixMilli()}
				e.srv.agentSessions.mu.Unlock()
			}
			if run := e.clean(); run.Counts.Removed != tc.removed || e.exists() != (tc.removed == 0) {
				t.Fatalf("run %+v", run)
			}
		})
	}
}

func TestBotWorkspaceCleanupIsOffUntilChosen(t *testing.T) {
	srv, _ := newTestParityServer(t)
	call := spaceRPCCaller(t, srv)
	// An Orca policy that came with a profile does not turn it on.
	call("settings.update", map[string]any{"workspaceCleanupPolicy": map[string]any{"botWorkspaces": map[string]any{"enabled": true}}})
	list := func() any { return call("bots.list", nil).(map[string]any)["workspaceCleanup"] }
	if srv.botWorkspaceCleanupOn(context.Background()) || list() != false {
		t.Fatal("on without the owner's choice")
	}
	call("settings.update", map[string]any{botWorkspaceCleanupSettingKey: true})
	if !srv.botWorkspaceCleanupOn(context.Background()) || list() != true {
		t.Fatal("the choice did not take")
	}
}
