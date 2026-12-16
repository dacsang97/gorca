package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	h.state.Workers = append(h.state.Workers, &orchWorker{ID: "w_" + id, DispatchID: id, Status: status, WorktreeID: worktree, TaskID: "task_" + id, TerminalHandle: "term_" + id})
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

func TestBotWorkListShowsPRAndForgetClosesTheChatsWork(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	for _, id := range []string{"ctx_report", "ctx_branch", "ctx_done"} {
		if err := e.srv.recordBotWorkStarting(ctx, e.alpha, e.alphaHome, id); err != nil {
			t.Fatal(err)
		}
		e.srv.markBotWorkRunning(ctx, id, "task_"+id)
	}
	e.addWorker("ctx_report", "running", "")
	e.addWorker("ctx_branch", "running", "folder:"+e.alphaFolder(t))
	e.addWorker("ctx_done", "done", "")
	h := e.srv.orchestration
	h.mu.Lock()
	h.state.Messages = append(h.state.Messages, &orchMessage{ID: "msg_r", DispatchID: "ctx_report", Type: "worker_done", Body: "Opened https://github.com/o/r/pull/12 for review."})
	h.mu.Unlock()
	calls := 0
	old := botWorkBranchPR
	botWorkBranchPR = func(_ context.Context, dir string) string {
		calls++
		if dir == "" {
			return ""
		}
		return "https://github.com/o/r/pull/34"
	}
	t.Cleanup(func() { botWorkBranchPR = old })

	out := e.mustCall(t, "bots.work.list", map[string]any{"callerToolToken": "tt_alpha"})
	prs := map[string]any{}
	statuses := map[string]any{}
	for _, w := range out["work"].([]any) {
		row := w.(map[string]any)
		prs[row["dispatchId"].(string)] = row["pr"]
		statuses[row["dispatchId"].(string)] = row["workerStatus"]
	}
	if prs["ctx_report"] != "https://github.com/o/r/pull/12" || prs["ctx_branch"] != "https://github.com/o/r/pull/34" || prs["ctx_done"] != nil {
		t.Fatalf("PRs: %v", prs)
	}
	if statuses["ctx_done"] != "done" {
		t.Fatalf("statuses: %v", statuses)
	}
	// The PR is remembered: listing again asks gh nothing.
	before := calls
	e.mustCall(t, "bots.work.list", map[string]any{"callerToolToken": "tt_alpha"})
	if calls != before {
		t.Fatalf("gh asked again for a known PR (%d -> %d)", before, calls)
	}
	// The owner names the bot.
	if owner := e.mustCall(t, "bots.work.list", map[string]any{"bot": "Alpha"}); len(owner["work"].([]any)) != 3 {
		t.Fatalf("owner list: %v", owner)
	}
	// The turn hears only about live workers.
	note := e.srv.botWorkNote(ctx, e.alphaHome)
	if !strings.Contains(note, "dispatch:ctx_report (running)") || !strings.Contains(note, "dispatch:ctx_branch") || strings.Contains(note, "ctx_done") {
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
	if left := e.mustCall(t, "bots.work.list", map[string]any{"callerToolToken": "tt_alpha"}); len(left["work"].([]any)) != 0 {
		t.Fatalf("after forget: %v", left)
	}
	if e.srv.botWorkNote(ctx, e.alphaHome) != "" {
		t.Fatal("a forgotten chat still hears about its work")
	}
	h.mu.Lock()
	still := h.workerLocked("ctx_report").Status
	h.mu.Unlock()
	if still != "running" {
		t.Fatalf("forget touched the worker: %s", still)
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
	shot := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(shot, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, rpcErr := call(map[string]any{"text": "Started the fix; CI next.", "file": []any{shot}, "callerToolToken": "tt_alpha"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if out["chatId"] != e.alphaHome || out["posted"] != true {
		t.Fatalf("reply: %v", out)
	}
	items := e.session(e.alphaHome).Items
	last := items[len(items)-1]
	if last.ID != out["itemId"] || last.Kind != "assistant" || !strings.Contains(last.Text, "Started the fix") || !strings.Contains(last.Text, shot) {
		t.Fatalf("posted item: %+v", last)
	}
	for _, bad := range []map[string]any{
		{"text": "x"}, // no chat
		{"text": "x", "callerToolToken": "tt_forged"},
		{"callerToolToken": "tt_alpha"},                                             // nothing to say
		{"text": "x", "file": []any{"relative.png"}, "callerToolToken": "tt_alpha"}, // not absolute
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
