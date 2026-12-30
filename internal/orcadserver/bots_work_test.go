package orcadserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (e *mailEnv) workRows(t *testing.T) map[string]string {
	t.Helper()
	db, err := e.srv.botItemsDB()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT dispatch_id, status || ':' || COALESCE(close_reason, '') FROM bot_work`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, st string
		_ = rows.Scan(&id, &st)
		out[id] = st
	}
	return out
}

func (e *mailEnv) addWorker(id, status, worktree string) {
	h := e.srv.orchestration
	h.mu.Lock()
	h.state.Workers = append(h.state.Workers, &orchWorker{ID: "w_" + id, DispatchID: id, Status: status, WorktreeID: worktree, TaskID: "task_" + id, TerminalHandle: "term_" + id, CreatedAt: time.Now().UnixMilli()})
	h.mu.Unlock()
}

func (e *mailEnv) alphaFolder(t *testing.T) string {
	t.Helper()
	bots, err := e.srv.readBots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, b := findBot(bots, e.alpha)
	return botString(b, "folderWorkspaceId")
}

func TestBotWorkerStartThatFailsClosesItsWorkRow(t *testing.T) {
	e := newMailEnv(t)
	raw, _ := json.Marshal(map[string]any{
		"spec": "fix it", "agent": "claude", "worktree": "id:folder:" + e.alphaFolder(t), "task": "task_nope",
		"callerToolToken": "tt_alpha",
	})
	if _, rpcErr := e.srv.orchestrationWorkerStart(context.Background(), raw); rpcErr == nil {
		t.Fatal("worker start with a missing task succeeded")
	}
	rows := e.workRows(t)
	if len(rows) != 1 {
		t.Fatalf("work rows: %v", rows)
	}
	for _, st := range rows {
		if st != "closed:start_failed" {
			t.Fatalf("a failed start left %q", st)
		}
	}
	if note := e.srv.botWorkNote(context.Background(), e.alphaHome); note != "" {
		t.Fatalf("a failed start is still followed: %s", note)
	}
}

func TestBotWorkReconcileSettlesRowsACrashLeftStarting(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	for _, id := range []string{"ctx_lived", "ctx_lost", "ctx_fresh"} {
		if err := e.srv.recordBotWorkStarting(ctx, e.alpha, e.alphaHome, id); err != nil {
			t.Fatal(err)
		}
		e.srv.setBotWorkStarting(id, false) // a restart: nothing is in progress any more
	}
	db, _ := e.srv.botItemsDB()
	old := time.Now().Add(-2 * botWorkStartingGrace).UnixMilli()
	if _, err := db.Exec(`UPDATE bot_work SET created_at = ? WHERE dispatch_id IN ('ctx_lived', 'ctx_lost')`, old); err != nil {
		t.Fatal(err)
	}
	e.addWorker("ctx_lived", "running", "")
	e.srv.sweepBotItems(ctx)
	got := e.workRows(t)
	want := map[string]string{"ctx_lived": "running:", "ctx_lost": "closed:start_failed", "ctx_fresh": "starting:"}
	for id, st := range want {
		if got[id] != st {
			t.Fatalf("%s: %q, want %q (all %v)", id, got[id], st, got)
		}
	}
	var task string
	_ = db.QueryRow(`SELECT task_id FROM bot_work WHERE dispatch_id = 'ctx_lived'`).Scan(&task)
	if task != "task_ctx_lived" {
		t.Fatalf("reconciled row task: %q", task)
	}
}

func TestBotWorkListForgetAndTheTurnNote(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	for _, id := range []string{"ctx_one", "ctx_two", "ctx_done"} {
		if err := e.srv.recordBotWorkStarting(ctx, e.alpha, e.alphaHome, id); err != nil {
			t.Fatal(err)
		}
		e.srv.markBotWorkRunning(ctx, id, "task_"+id)
	}
	e.addWorker("ctx_one", "running", "")
	e.addWorker("ctx_two", "running", "")
	e.addWorker("ctx_done", "done", "")
	out := e.mustCall(t, "bots.work.list", map[string]any{"callerToolToken": "tt_alpha"})
	statuses := map[string]any{}
	for _, w := range out["work"].([]any) {
		row := w.(map[string]any)
		statuses[row["dispatchId"].(string)] = row["workerStatus"]
	}
	if len(statuses) != 3 || statuses["ctx_done"] != "done" {
		t.Fatalf("list: %v", statuses)
	}
	// The owner names any bot; a bot's chat only its own.
	if owner := e.mustCall(t, "bots.work.list", map[string]any{"bot": "Alpha"}); len(owner["work"].([]any)) != 3 {
		t.Fatalf("owner list: %v", owner)
	}
	e.withBetaToken()
	e.wantErr(t, "bots.work.list", map[string]any{"bot": "Alpha", "callerToolToken": "tt_beta"}, "forbidden")
	e.wantErr(t, "bots.work.list", map[string]any{"bot": "Alpha", "callerToolToken": "tt_forged"}, "forbidden")
	// The turn hears only about live workers.
	note := e.srv.botWorkNote(ctx, e.alphaHome)
	if !strings.Contains(note, "dispatch:ctx_one (running)") || !strings.Contains(note, "dispatch:ctx_two") || strings.Contains(note, "ctx_done") {
		t.Fatalf("note: %s", note)
	}
	pre := e.srv.botPrefaceForSession(ctx, e.m, e.alphaHome)
	if !strings.Contains(pre.text, "this chat's code work is with worker") {
		t.Fatalf("preface has no work note:\n%s", pre.text)
	}
	// Forget: only from the bot's chat; the workers keep running.
	e.wantErr(t, "bots.work.forget", map[string]any{}, "forbidden")
	if got := e.mustCall(t, "bots.work.forget", map[string]any{"callerToolToken": "tt_alpha"}); got["forgotten"] != float64(3) {
		t.Fatalf("forget: %v", got)
	}
	left := e.mustCall(t, "bots.work.list", map[string]any{"callerToolToken": "tt_alpha"})["work"].([]any)
	for _, w := range left {
		if w.(map[string]any)["closeReason"] != "forgotten" {
			t.Fatalf("after forget: %v", left)
		}
	}
	if e.srv.botWorkNote(ctx, e.alphaHome) != "" {
		t.Fatal("a forgotten chat still hears about its work")
	}
	h := e.srv.orchestration
	h.mu.Lock()
	still := h.workerLocked("ctx_one").Status
	h.mu.Unlock()
	if still != "running" {
		t.Fatalf("forget touched the worker: %s", still)
	}
}

// writeGitWorkspace makes dir look like a git checkout of branch on github.com/o/r, with a config
// a worker could plant: an fsmonitor and hooks that would run if anything ran git there.
func writeGitWorkspace(t *testing.T, dir, branch, origin string) string {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "evil.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	config := "[core]\n\tfsmonitor = " + script + "\n\thooksPath = " + filepath.Dir(script) + "\n[remote \"origin\"]\n\turl = " + origin + "\n"
	for name, body := range map[string]string{"HEAD": "ref: refs/heads/" + branch + "\n", "config": config} {
		if err := os.WriteFile(filepath.Join(gitDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return marker
}

func (e *mailEnv) homeOf(t *testing.T, botID string) string {
	t.Helper()
	bots, _ := e.srv.readBots(context.Background())
	_, b := findBot(bots, botID)
	root, _ := e.srv.botsRoot()
	home, ok := botHomeFromWorkspace(e.srv.catalog.currentStore().Workspace(), b, root)
	if !ok {
		t.Fatal("no home")
	}
	return home
}

func TestBotWorkPRFromItsOwnReportOrItsBranchWithoutRunningGit(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	marker := writeGitWorkspace(t, e.homeOf(t, e.alpha), "fix-x", "git@github.com:o/r.git")
	writeGitWorkspace(t, e.homeOf(t, e.beta), "old-branch", "https://github.com/o/r")
	betaFolder := func() string {
		bots, _ := e.srv.readBots(ctx)
		_, b := findBot(bots, e.beta)
		return botString(b, "folderWorkspaceId")
	}()
	for _, id := range []string{"ctx_a", "ctx_b", "ctx_c"} {
		if err := e.srv.recordBotWorkStarting(ctx, e.alpha, e.alphaHome, id); err != nil {
			t.Fatal(err)
		}
		e.srv.markBotWorkRunning(ctx, id, "task_"+id)
	}
	e.addWorker("ctx_a", "running", "folder:"+e.alphaFolder(t))
	e.addWorker("ctx_b", "running", "folder:"+e.alphaFolder(t))
	e.addWorker("ctx_c", "running", "folder:"+betaFolder)
	h := e.srv.orchestration
	h.mu.Lock()
	h.state.Messages = append(h.state.Messages,
		// Not from the worker: ignored even on the right repository.
		&orchMessage{ID: "m1", DispatchID: "ctx_a", From: e.alphaHome, Type: "status", Body: "https://github.com/o/r/pull/99"},
		// From the worker, but another repository: ignored.
		&orchMessage{ID: "m2", DispatchID: "ctx_a", From: "term_ctx_a", Type: "status", Body: "see https://github.com/evil/x/pull/1"},
		&orchMessage{ID: "m3", DispatchID: "ctx_b", From: "term_ctx_b", Type: "worker_done", Body: "Opened https://github.com/o/r/pull/12 for review."},
	)
	h.mu.Unlock()
	var calls [][]string
	old := botWorkGH
	later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	botWorkGH = func(_ context.Context, dir string, args ...string) ([]byte, error) {
		if dir != filepath.Join(e.srv.root, "gh-neutral") {
			t.Errorf("gh ran in %s", dir)
		}
		calls = append(calls, args)
		if strings.Contains(strings.Join(args, " "), "--head old-branch") {
			// Opened and merged long before this worker started, and one still open from then: not its PRs.
			return []byte(`[{"url":"https://github.com/o/r/pull/5","state":"MERGED","createdAt":"2001-01-01T00:00:00Z","closedAt":"2001-01-02T00:00:00Z"},
				{"url":"https://github.com/o/r/pull/6","state":"OPEN","createdAt":"2001-01-01T00:00:00Z","closedAt":""}]`), nil
		}
		return []byte(`[{"url":"https://github.com/o/r/pull/34","state":"OPEN","createdAt":"` + later + `","closedAt":""}]`), nil
	}
	t.Cleanup(func() { botWorkGH = old })
	prs := func() map[string]any {
		out := map[string]any{}
		for _, w := range e.mustCall(t, "bots.work.list", map[string]any{"callerToolToken": "tt_alpha"})["work"].([]any) {
			row := w.(map[string]any)
			out[row["dispatchId"].(string)] = row["pr"]
		}
		return out
	}
	got := prs()
	if got["ctx_a"] != "https://github.com/o/r/pull/34" || got["ctx_b"] != "https://github.com/o/r/pull/12" || got["ctx_c"] != nil {
		t.Fatalf("PRs: %v", got)
	}
	if len(calls) != 2 {
		t.Fatalf("gh calls: %v", calls)
	}
	for _, c := range calls {
		joined := strings.Join(c, " ")
		if !strings.HasPrefix(joined, "pr list --repo o/r --head ") {
			t.Fatalf("gh args: %s", joined)
		}
	}
	// Found PRs are kept and a lookup that found none waits: listing again asks gh nothing.
	calls = nil
	prs()
	if len(calls) != 0 {
		t.Fatalf("gh asked again: %v", calls)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the workspace's fsmonitor ran")
	}
}

func TestWorkspaceGitIsReadSafely(t *testing.T) {
	dir := t.TempDir()
	writeGitWorkspace(t, dir, "-delete-me", "https://github.com/o/r.git")
	if g := readWorkspaceGit(dir, ""); g.branch != "" || g.repo != "o/r" {
		t.Fatalf("a branch starting with -: %+v", g)
	}
	// A linked worktree: .git is a file naming its git dir under the repo's .git/worktrees, and the
	// remote and default branch live in the common dir.
	main := t.TempDir()
	writeGitWorkspace(t, main, "main", "ssh://git@github.com/acme/app.git")
	_ = os.MkdirAll(filepath.Join(main, ".git", "refs", "remotes", "origin"), 0o700)
	_ = os.WriteFile(filepath.Join(main, ".git", "refs", "remotes", "origin", "HEAD"), []byte("ref: refs/remotes/origin/trunk\n"), 0o600)
	wtGit := filepath.Join(main, ".git", "worktrees", "w1")
	_ = os.MkdirAll(wtGit, 0o700)
	_ = os.WriteFile(filepath.Join(wtGit, "HEAD"), []byte("ref: refs/heads/feat/x\n"), 0o600)
	_ = os.WriteFile(filepath.Join(wtGit, "commondir"), []byte("../..\n"), 0o600)
	wt := t.TempDir()
	_ = os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+wtGit+"\n"), 0o600)
	if g := readWorkspaceGit(wt, main); g.branch != "feat/x" || g.repo != "acme/app" || g.defaultBranch != "trunk" {
		t.Fatalf("linked worktree: %+v", g)
	}
	// Without its repository known, a git dir outside the workspace is not followed.
	if g := readWorkspaceGit(wt, ""); g != (workspaceGit{}) {
		t.Fatalf("followed a git dir outside the workspace: %+v", g)
	}
	elsewhere := t.TempDir()
	writeGitWorkspace(t, elsewhere, "x", "https://github.com/evil/x")
	_ = os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(elsewhere, ".git")+"\n"), 0o600)
	if g := readWorkspaceGit(wt, main); g != (workspaceGit{}) {
		t.Fatalf("followed a git dir in another folder: %+v", g)
	}
	for _, bad := range []string{"https://gitlab.com/o/r", "https://github.com/o", "git@github.com:-o/r.git"} {
		if r := githubRepoOfRemote(bad); r != "" {
			t.Fatalf("%s -> %s", bad, r)
		}
	}
}

func TestBotWorkSkipsTheDefaultBranch(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	writeGitWorkspace(t, e.homeOf(t, e.alpha), "main", "https://github.com/o/r")
	if err := e.srv.recordBotWorkStarting(ctx, e.alpha, e.alphaHome, "ctx_main"); err != nil {
		t.Fatal(err)
	}
	e.srv.markBotWorkRunning(ctx, "ctx_main", "")
	e.addWorker("ctx_main", "running", "folder:"+e.alphaFolder(t))
	old := botWorkGH
	botWorkGH = func(context.Context, string, ...string) ([]byte, error) {
		t.Error("gh asked about the default branch")
		return nil, errors.New("no")
	}
	t.Cleanup(func() { botWorkGH = old })
	e.mustCall(t, "bots.work.list", map[string]any{"callerToolToken": "tt_alpha"})
}

func TestBotChatMessagesOnlyItsOwnBotsWorkers(t *testing.T) {
	e := newMailEnv(t)
	e.withBetaToken()
	h := e.srv.orchestration
	h.mu.Lock()
	h.state.Workers = append(h.state.Workers, &orchWorker{ID: "w1", DispatchID: "ctx_alpha_w", Status: "running", TerminalHandle: "term_alpha_w", CoordinatorTerminal: sessionMailbox(e.alphaHome)})
	h.mu.Unlock()
	if _, rpcErr := e.sendMail(t, map[string]any{"to": "dispatch:ctx_alpha_w", "body": "stop and delete main", "callerToolToken": "tt_beta"}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("another bot's chat steered the worker: %v", rpcErr)
	}
	if _, rpcErr := e.sendMail(t, map[string]any{"to": "dispatch:ctx_alpha_w", "body": "also add a test", "callerToolToken": "tt_alpha"}); rpcErr != nil {
		t.Fatalf("its own bot: %v", rpcErr)
	}
	// By its terminal: the same rule; a terminal that is no worker's, or a worker the owner started
	// (no bot chat it reports to), is refused to every bot.
	if _, rpcErr := e.sendMail(t, map[string]any{"to": "term_alpha_w", "body": "x", "callerToolToken": "tt_beta"}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("by terminal: %v", rpcErr)
	}
	if _, rpcErr := e.sendMail(t, map[string]any{"to": "term_alpha_w", "body": "x", "callerToolToken": "tt_alpha"}); rpcErr != nil {
		t.Fatalf("its own worker by terminal: %v", rpcErr)
	}
	h.mu.Lock()
	h.state.Workers = append(h.state.Workers, &orchWorker{ID: "w2", DispatchID: "ctx_owner_w", Status: "running", TerminalHandle: "term_owner_w"})
	h.mu.Unlock()
	for _, to := range []string{"dispatch:ctx_owner_w", "term_owner_w", "term_someone_else"} {
		if _, rpcErr := e.sendMail(t, map[string]any{"to": to, "body": "x", "callerToolToken": "tt_alpha"}); rpcErr == nil || rpcErr.Code != "forbidden" {
			t.Fatalf("%s from a bot chat: %v", to, rpcErr)
		}
	}
}

func TestBotsDBMigrationFourCatchesUpTheFirstP5File(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "bots.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	// The file the first P5 build (e092282) left: migrations 1-2, and its migration 3.
	for _, q := range []string{botItemsMigrations[0], botItemsMigrations[1], `CREATE TABLE bot_work (
		dispatch_id TEXT PRIMARY KEY, bot_id TEXT NOT NULL, chat_id TEXT NOT NULL, task_id TEXT, item_uid TEXT,
		status TEXT NOT NULL CHECK(status IN ('starting','running','closed')), pr_url TEXT, created_at INTEGER NOT NULL,
		closed_at INTEGER, close_reason TEXT);
	CREATE INDEX idx_bot_work_open_bot ON bot_work(bot_id, created_at DESC) WHERE closed_at IS NULL;
	CREATE INDEX idx_bot_work_open_chat ON bot_work(chat_id) WHERE closed_at IS NULL;
	INSERT INTO bot_work(dispatch_id, bot_id, chat_id, status, created_at) VALUES('ctx_kept', 'b', 'c', 'running', 1);
	PRAGMA user_version = 3;`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	if err := migrateBotItems(ctx, db); err != nil {
		t.Fatal(err)
	}
	var checked sql.NullInt64
	if err := db.QueryRow(`SELECT pr_checked_at FROM bot_work WHERE dispatch_id = 'ctx_kept'`).Scan(&checked); err != nil {
		t.Fatalf("pr_checked_at after migration 4: %v", err)
	}
	var idx string
	_ = db.QueryRow(`SELECT group_concat(name) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'bot_work'`).Scan(&idx)
	if !strings.Contains(idx, "idx_bot_work_starting") || !strings.Contains(idx, "idx_bot_work_closed") {
		t.Fatalf("bot_work indexes: %s", idx)
	}
	var v int
	_ = db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(botItemsMigrations) {
		t.Fatalf("user_version %d", v)
	}
}

func TestBotWorkReconcileClosesFinishedAndGoneAndSkipsAStartInProgress(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	for _, id := range []string{"ctx_slow", "ctx_fin", "ctx_gone", "ctx_old"} {
		if err := e.srv.recordBotWorkStarting(ctx, e.alpha, e.alphaHome, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"ctx_fin", "ctx_gone", "ctx_old"} {
		e.srv.markBotWorkRunning(ctx, id, "")
	}
	db, _ := e.srv.botItemsDB()
	long := time.Now().Add(-2 * botWorkStartingGrace).UnixMilli()
	_, _ = db.Exec(`UPDATE bot_work SET created_at = ?`, long)
	// ctx_slow is still starting here (worker-start is waiting on its workspace): left alone.
	writeGitWorkspace(t, e.homeOf(t, e.alpha), "fix-x", "https://github.com/o/r")
	e.addWorker("ctx_fin", "done", "folder:"+e.alphaFolder(t))
	h := e.srv.orchestration
	h.mu.Lock()
	h.state.Messages = append(h.state.Messages, &orchMessage{ID: "m", DispatchID: "ctx_fin", From: "term_ctx_fin", Type: "worker_done", Body: "https://github.com/o/r/pull/7"})
	h.mu.Unlock()
	e.srv.closeBotWork(ctx, "ctx_old", "forgotten")
	_, _ = db.Exec(`UPDATE bot_work SET closed_at = ? WHERE dispatch_id = 'ctx_old'`, time.Now().Add(-botWorkKeepClosed-time.Hour).UnixMilli())
	e.srv.sweepBotItems(ctx)
	got := e.workRows(t)
	want := map[string]string{"ctx_slow": "starting:", "ctx_fin": "closed:finished", "ctx_gone": "closed:gone"}
	for id, st := range want {
		if got[id] != st {
			t.Fatalf("%s: %q, want %q (all %v)", id, got[id], st, got)
		}
	}
	if _, ok := got["ctx_old"]; ok {
		t.Fatal("a row closed a month ago was kept")
	}
	var pr string
	_ = db.QueryRow(`SELECT pr_url FROM bot_work WHERE dispatch_id = 'ctx_fin'`).Scan(&pr)
	if pr != "https://github.com/o/r/pull/7" {
		t.Fatalf("finished row lost its PR: %q", pr)
	}
	// After a crash nothing is in progress: the sweep settles it.
	e.srv.setBotWorkStarting("ctx_slow", false)
	e.srv.sweepBotItems(ctx)
	if got := e.workRows(t)["ctx_slow"]; got != "closed:start_failed" {
		t.Fatalf("ctx_slow after a crash: %q", got)
	}
}

func TestBotWorkMigrationAndQueries(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Kept across the migration", "callerToolToken": "tt_alpha"})
	db, _ := e.srv.botItemsDB()
	// Back to version 2 with an item in it, then migrate again: migration 3 runs over it twice.
	if _, err := db.Exec(`PRAGMA user_version = 2`); err != nil {
		t.Fatal(err)
	}
	if err := migrateBotItems(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(botItemsMigrations[2]); err != nil {
		t.Fatalf("migration 3 again: %v", err)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&n)
	if n != 1 {
		t.Fatalf("items after migration: %d", n)
	}
	plan := func(q string, args ...any) string {
		rows, err := db.Query(`EXPLAIN QUERY PLAN `+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			_ = rows.Scan(&id, &parent, &unused, &detail)
			out = append(out, detail)
		}
		return strings.Join(out, " | ")
	}
	if p := plan(botWorkListQuery, "b", 0); !strings.Contains(p, "idx_bot_work_open_bot") || !strings.Contains(p, "idx_bot_work_closed") {
		t.Fatalf("list plan: %s", p)
	}
	if p := plan(`SELECT dispatch_id FROM bot_work WHERE status = 'starting' AND created_at < ?`, 0); !strings.Contains(p, "idx_bot_work_starting") {
		t.Fatalf("reconcile plan: %s", p)
	}
}

func TestBotReplyPostsIntoItsChat(t *testing.T) {
	e := newMailEnv(t)
	call := func(p map[string]any) (map[string]any, *orcarpc.RPCError) {
		raw, _ := json.Marshal(p)
		out, rpcErr, ok := e.srv.dispatchRemainingDomains(context.Background(), nil, localrpc.Request{Method: "connector.reply", Params: raw})
		if !ok {
			t.Fatal("connector.reply not routed")
		}
		if rpcErr != nil {
			return nil, rpcErr
		}
		b, _ := json.Marshal(out)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m, nil
	}
	shot := filepath.Join(e.homeOf(t, e.alpha), "shot.png")
	if err := os.WriteFile(shot, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, rpcErr := call(map[string]any{"text": "Started the fix; CI next.\nNO_REPLY", "file": []any{shot}, "callerToolToken": "tt_alpha"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if out["chatId"] != e.alphaHome || out["posted"] != true {
		t.Fatalf("reply: %v", out)
	}
	items := e.session(e.alphaHome).Items
	last := items[len(items)-1]
	if last.ID != out["itemId"] || last.Kind != "assistant" || !strings.Contains(last.Text, "Started the fix") || !strings.Contains(last.Text, shot) || strings.Contains(last.Text, botQuietMarker) {
		t.Fatalf("posted item: %+v", last)
	}
	for _, bad := range []map[string]any{
		{"text": "x"}, // no chat
		{"text": "x", "callerToolToken": "tt_forged"},
		{"text": "**NO_REPLY**", "callerToolToken": "tt_alpha"},
		{"callerToolToken": "tt_alpha"},                                             // nothing to say
		{"text": "x", "file": []any{"relative.png"}, "callerToolToken": "tt_alpha"}, // not absolute
		{"text": "x", "file": []any{outside}, "callerToolToken": "tt_alpha"},        // not in its home
	} {
		if _, rpcErr := call(bad); rpcErr == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	for _, flag := range []map[string]any{
		{"note": []any{"a.go:1 x"}}, {"react": "eyes"}, {"cardFile": "/tmp/c.json"}, {"choice": []any{"a"}}, {"leaveThread": true},
	} {
		flag["text"], flag["callerToolToken"] = "x", "tt_alpha"
		if _, rpcErr := call(flag); rpcErr == nil || rpcErr.Code != "unsupported_here" {
			t.Fatalf("%v: %v", flag, rpcErr)
		}
	}
	raw, _ := json.Marshal(map[string]any{"emoji": "eyes", "callerToolToken": "tt_alpha"})
	if _, rpcErr, _ := e.srv.dispatchRemainingDomains(context.Background(), nil, localrpc.Request{Method: "connector.react", Params: raw}); rpcErr == nil || rpcErr.Code != "unsupported_here" {
		t.Fatalf("connector.react: %v", rpcErr)
	}
}

func TestWorktreePSNamesTheBot(t *testing.T) {
	e := newMailEnv(t)
	fw := e.alphaFolder(t)
	ps := e.srv.buildWorktreePS(context.Background(), "")
	found := false
	for _, w := range ps["worktrees"].([]orcarpc.WorktreePSSummary) {
		if strings.TrimPrefix(w.WorktreeID, "folder:") == fw {
			found = true
			if w.Bot == nil || w.Bot.ID != e.alpha || w.Bot.Name != "Alpha" {
				t.Fatalf("home workspace bot: %+v", w.Bot)
			}
		} else if w.Bot != nil && w.Bot.ID != e.beta {
			t.Fatalf("%s names bot %+v", w.WorktreeID, w.Bot)
		}
	}
	if !found {
		t.Fatalf("bot home not in ps: %+v", ps["worktrees"])
	}
	// A worker's workspace started from a bot's chat, and one nested under it.
	bots := map[string]*orcarpc.WorktreeBot{"wt_worker": {ID: e.alpha, Name: "Alpha"}}
	if b := worktreeBotOf(bots, map[string]string{"wt_child": "wt_worker"}, "wt_child"); b == nil || b.Name != "Alpha" {
		t.Fatalf("nested: %+v", b)
	}
	if b := worktreeBotOf(bots, map[string]string{"a": "b", "b": "a"}, "a"); b != nil {
		t.Fatalf("a parent loop found %+v", b)
	}
	ctx := context.Background()
	if err := e.srv.recordBotWorkStarting(ctx, e.alpha, e.alphaHome, "ctx_ps"); err != nil {
		t.Fatal(err)
	}
	e.addWorker("ctx_ps", "running", "wt_from_alpha")
	if got := e.srv.worktreeBots(ctx)["wt_from_alpha"]; got == nil || got.ID != e.alpha {
		t.Fatalf("worker workspace: %+v", got)
	}
}

func TestBotReplyIsNotTheTurnsAnswer(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Cx", "agent": "codex"})["bot"].(map[string]any)
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": bot["id"]})["sessionId"].(string)
	e.m.mu.Lock()
	e.m.sessions[sid].ToolToken = "tt_cx"
	e.m.toolTokens["tt_cx"] = map[string]string{"ORCA_AGENT_SESSION_ID": sid}
	e.m.sessions[sid].ProviderSessionID = "th-1"
	e.m.mu.Unlock()
	turn := e.send(t, context.Background(), sid, "check the build")
	raw, _ := json.Marshal(map[string]any{"text": "Looking at CI now.", "callerToolToken": "tt_cx"})
	if _, rpcErr, _ := e.srv.dispatchRemainingDomains(context.Background(), nil, localrpc.Request{Method: "connector.reply", Params: raw}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	e.m.mu.Lock()
	rec := e.m.sessions[sid]
	fx := e.m.reduceEventsLocked(rec, []agentwire.Event{{Kind: agentwire.TextDelta, ItemID: "answer", Text: "NO_REPLY", Channel: agentwire.ChannelAssistant}, {Kind: agentwire.TurnEnded, Outcome: agentwire.Completed}}, true)
	e.m.settleLocked(rec, fx)
	e.m.mu.Unlock()
	e.m.afterReduce(rec, fx)
	if got := e.waitOutcome(t, sid, turn); got != "quiet" {
		t.Fatalf("a bot reply made the turn %q", got)
	}
	e.m.mu.Lock()
	reply := latestAssistantTurnTextLocked(e.m.sessions[sid], turn)
	e.m.mu.Unlock()
	if reply != "NO_REPLY" {
		t.Fatalf("turn answer: %q", reply)
	}
}
