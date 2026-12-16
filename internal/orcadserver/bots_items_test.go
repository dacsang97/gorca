package orcadserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (e *mailEnv) withBetaToken() {
	e.m.mu.Lock()
	e.m.sessions[e.betaHome].ToolToken = "tt_beta"
	e.m.toolTokens["tt_beta"] = map[string]string{"ORCA_AGENT_SESSION_ID": e.betaHome}
	e.m.mu.Unlock()
}

func itemOf(out map[string]any) map[string]any { return out["item"].(map[string]any) }

func (e *mailEnv) itemEvents(t *testing.T, uid string) []itemEventRow {
	t.Helper()
	out := e.mustCall(t, "bots.items.owner.show", map[string]any{"item": uid})
	b, _ := json.Marshal(itemOf(out)["events"])
	var evs []itemEventRow
	_ = json.Unmarshal(b, &evs)
	return evs
}

func (e *mailEnv) owedCount(t *testing.T) int {
	t.Helper()
	db, err := e.srv.botItemsDB()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM item_events WHERE mail = 'owed'`).Scan(&n)
	return n
}

func (e *mailEnv) mailTurnsAbout(sid string, number int) int {
	n := 0
	for _, s := range e.sendsTo(sid) {
		if strings.Contains(s.text, fmt.Sprintf("This is about your item %d.", number)) {
			n++
		}
	}
	return n
}

func TestBotItemLifecycleAndOwnerAnswer(t *testing.T) {
	e := newMailEnv(t)
	add := e.mustCall(t, "bots.items.add", map[string]any{"title": "Fix flaky login test", "doneMeans": "CI green 3 runs", "link": []any{"https://example.com/run/1"}, "callerToolToken": "tt_alpha"})
	it := itemOf(add)
	if it["number"] != float64(1) || it["status"] != "planned" || it["chatId"] != e.alphaHome || it["linkAs"] != "item:1" {
		t.Fatalf("new item: %v", it)
	}
	if links := it["links"].([]any); len(links) != 1 || links[0].(map[string]any)["kind"] != "url" {
		t.Fatalf("links: %v", links)
	}
	// Its bot lists it; the owner lists it; another bot's list does not show it.
	if got := e.mustCall(t, "bots.items.list", map[string]any{"callerToolToken": "tt_alpha"})["items"].([]any); len(got) != 1 {
		t.Fatalf("own list: %v", got)
	}
	e.withBetaToken()
	if got := e.mustCall(t, "bots.items.list", map[string]any{"callerToolToken": "tt_beta"})["items"].([]any); len(got) != 0 {
		t.Fatalf("another bot's list: %v", got)
	}
	if got := e.mustCall(t, "bots.items.owner.list", map[string]any{"botId": e.alpha})["items"].([]any); len(got) != 1 {
		t.Fatalf("owner list: %v", got)
	}

	// The bot asks; the view carries the question.
	set := e.mustCall(t, "bots.items.set", map[string]any{"id": "1", "status": "needs-you", "comment": "Two ways to fix it.", "ask": "Retry or rewrite?", "option": []any{"Retry", "Rewrite"}, "recommended": "2", "expectedVersion": it["version"], "callerToolToken": "tt_alpha"})
	asked := itemOf(set)
	qs := asked["questions"].([]any)
	if asked["status"] != "needs_you" || len(qs) != 1 || qs[0].(map[string]any)["recommended"] != float64(2) {
		t.Fatalf("needs-you item: %v", asked)
	}
	// The bot's own change owes it nothing.
	if n := e.owedCount(t); n != 0 {
		t.Fatalf("owed after the bot's own change: %d", n)
	}

	// The owner answers: the item is working again and the bot gets item mail, once.
	answer := e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "Rewrite it.", "answer": map[string]any{"ask": 0, "option": "Rewrite"}})
	if got := itemOf(answer); got["status"] != "working" || len(got["questions"].([]any)) != 0 {
		t.Fatalf("after the answer: %v", got)
	}
	waitFor(t, "item mail", func() bool { return e.mailTurnsAbout(e.alphaHome, 1) == 1 })
	text := e.sendsTo(e.alphaHome)[len(e.sendsTo(e.alphaHome))-1].text
	if !strings.Contains(text, "Your owner answered question 1: Rewrite") || !strings.Contains(text, "Rewrite it.") || !strings.Contains(text, "orca bot item comment 1") {
		t.Fatalf("item mail:\n%s", text)
	}
	if n := e.owedCount(t); n != 0 {
		t.Fatalf("owed after delivery: %d", n)
	}
	// A stale version is refused.
	if _, rpcErr := e.call(t, "bots.items.set", map[string]any{"id": "1", "comment": "x", "expectedVersion": it["version"], "callerToolToken": "tt_alpha"}); rpcErr == nil || rpcErr.Code != "item_version_changed" {
		t.Fatalf("stale version: %+v", rpcErr)
	}
	e.claude(e.alphaHome, claudeInit, claudeResult("NO_REPLY", "i1"))
	waitFor(t, "idle", func() bool { return !e.session(e.alphaHome).AwaitingTurnEnd })
	if out := e.mustCall(t, "bots.items.done", map[string]any{"id": "1", "note": "fixed", "callerToolToken": "tt_alpha"}); itemOf(out)["status"] != "done" {
		t.Fatalf("done: %v", out)
	}
	if got := e.mustCall(t, "bots.items.list", map[string]any{"callerToolToken": "tt_alpha"})["items"].([]any); len(got) != 0 {
		t.Fatal("a closed item is listed without --all")
	}
	if got := e.mustCall(t, "bots.items.list", map[string]any{"all": true, "callerToolToken": "tt_alpha"})["items"].([]any); len(got) != 1 {
		t.Fatal("--all lost the closed item")
	}
}

func TestBotItemWhoMayDoWhat(t *testing.T) {
	e := newMailEnv(t)
	e.withBetaToken()
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Alpha's", "callerToolToken": "tt_alpha"})
	e.wantErr(t, "bots.items.set", map[string]any{"id": "1", "status": "working", "callerToolToken": "tt_beta"}, "forbidden")
	e.wantErr(t, "bots.items.comment", map[string]any{"id": "1", "text": "x", "callerToolToken": "tt_beta"}, "forbidden")
	e.wantErr(t, "bots.items.done", map[string]any{"id": "1", "callerToolToken": "tt_beta"}, "forbidden")
	// A bot never answers its own question through the owner's methods.
	e.wantErr(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "yes", "callerToolToken": "tt_alpha"}, "forbidden")
	e.wantErr(t, "bots.items.owner.status", map[string]any{"item": 1, "status": "done", "callerToolToken": "tt_alpha"}, "forbidden")
	// Without a chat's token there is no bot to act as.
	e.wantErr(t, "bots.items.add", map[string]any{"title": "x"}, "forbidden")
	e.wantErr(t, "bots.items.add", map[string]any{"title": "x", "callerToolToken": "tt_forged"}, "forbidden")
	// Input checks.
	e.wantErr(t, "bots.items.add", map[string]any{"title": "two\nlines", "callerToolToken": "tt_alpha"}, "invalid_argument")
	e.wantErr(t, "bots.items.set", map[string]any{"id": "1", "status": "waiting", "callerToolToken": "tt_alpha"}, "invalid_argument")
	e.wantErr(t, "bots.items.set", map[string]any{"id": "1", "ask": []any{"A?", "B?"}, "option": []any{"x"}, "callerToolToken": "tt_alpha"}, "invalid_argument")
	e.wantErr(t, "bots.items.set", map[string]any{"id": "1", "status": "done", "callerToolToken": "tt_alpha"}, "invalid_argument")
	e.wantErr(t, "bots.items.cancel", map[string]any{"id": "1", "callerToolToken": "tt_alpha"}, "invalid_argument")
	e.wantErr(t, "bots.items.link", map[string]any{"id": "1", "ref": []any{"ftp://x"}, "callerToolToken": "tt_alpha"}, "invalid_argument")
}

func TestBotItemCloseWaitsForLiveWork(t *testing.T) {
	e := newMailEnv(t)
	old := itemPROpen
	state := "open"
	itemPROpen = func(context.Context, string) string { return state }
	t.Cleanup(func() { itemPROpen = old })
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Ship it", "callerToolToken": "tt_alpha"})
	h := e.srv.orchestration
	h.mu.Lock()
	h.state.Workers = append(h.state.Workers, &orchWorker{ID: "w9", DispatchID: "ctx_w9", Status: "running", TerminalHandle: "term_w9"})
	h.mu.Unlock()
	if err := e.srv.linkWorkerToItem(context.Background(), e.alpha, e.alphaHome, "1", "ctx_w9"); err != nil {
		t.Fatal(err)
	}
	if got := itemOf(e.mustCall(t, "bots.items.owner.show", map[string]any{"item": 1})); got["status"] != "working" {
		t.Fatalf("starting a worker for it: %v", got["status"])
	}
	e.wantErr(t, "bots.items.done", map[string]any{"id": "1", "callerToolToken": "tt_alpha"}, "item_has_live_work")
	h.mu.Lock()
	h.state.Workers[len(h.state.Workers)-1].Status = "done"
	h.mu.Unlock()
	e.mustCall(t, "bots.items.link", map[string]any{"id": "1", "ref": []any{"https://github.com/o/r/pull/7"}, "callerToolToken": "tt_alpha"})
	e.wantErr(t, "bots.items.done", map[string]any{"id": "1", "callerToolToken": "tt_alpha"}, "item_has_live_work")
	state = "merged"
	e.mustCall(t, "bots.items.done", map[string]any{"id": "1", "callerToolToken": "tt_alpha"})
	// Another bot cannot start work on it.
	if err := e.srv.linkWorkerToItem(context.Background(), e.beta, e.betaHome, "1", "ctx_x"); err == nil {
		t.Fatal("another bot linked a worker to this item")
	}
}

func TestOwedItemMailIsSentOnceAcrossARestart(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Once", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "ping"})
	waitFor(t, "item mail", func() bool { return e.mailTurnsAbout(e.alphaHome, 1) == 1 })
	// A crash after the message was made but before the event was marked: the event is owed again.
	db, _ := e.srv.botItemsDB()
	if _, err := db.Exec(`UPDATE item_events SET mail = 'owed' WHERE mail = 'sent'`); err != nil {
		t.Fatal(err)
	}
	e.srv.deliverOwedItemMail(context.Background())
	if n := e.owedCount(t); n != 0 {
		t.Fatalf("still owed: %d", n)
	}
	e.claude(e.alphaHome, claudeInit, claudeResult("NO_REPLY", "o1"))
	waitFor(t, "idle", func() bool { return !e.session(e.alphaHome).AwaitingTurnEnd })
	e.srv.orchestrationPass(context.Background())
	if n := e.mailTurnsAbout(e.alphaHome, 1); n != 1 {
		t.Fatalf("item mail delivered %d times", n)
	}
	h := e.srv.orchestration
	h.mu.Lock()
	count := 0
	for _, m := range h.state.Messages {
		if strings.HasPrefix(m.ID, "msg_item_") {
			count++
		}
	}
	h.mu.Unlock()
	if count != 1 {
		t.Fatalf("%d item messages for one event", count)
	}
}

func TestWaitingItemGetsACheckBackOnce(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Wait on review", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.set", map[string]any{"id": "1", "status": "waiting", "note": "Dana's review", "callerToolToken": "tt_alpha"})
	db, _ := e.srv.botItemsDB()
	old := time.Now().Add(-4 * 24 * time.Hour).UnixMilli()
	if _, err := db.Exec(`UPDATE item_events SET at = ? WHERE id = (SELECT wait_event FROM items WHERE number = 1)`, old); err != nil {
		t.Fatal(err)
	}
	e.srv.sweepBotItems(context.Background())
	waitFor(t, "check-back mail", func() bool { return e.mailTurnsAbout(e.alphaHome, 1) == 1 })
	if got := e.sendsTo(e.alphaHome)[len(e.sendsTo(e.alphaHome))-1].text; !strings.Contains(got, "has waited 3 days with nothing set to wake you") {
		t.Fatalf("check-back:\n%s", got)
	}
	e.srv.sweepBotItems(context.Background())
	var checks int
	_ = db.QueryRow(`SELECT COUNT(*) FROM item_events WHERE json_extract(actor, '$.why') = 'check_back'`).Scan(&checks)
	if checks != 1 {
		t.Fatalf("%d check-backs", checks)
	}
	// An item with an automation linked is not checked on.
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Has a wait", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.set", map[string]any{"id": "2", "status": "waiting", "note": "deploy", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.link", map[string]any{"id": "2", "ref": []any{"automation:auto_1"}, "callerToolToken": "tt_alpha"})
	_, _ = db.Exec(`UPDATE item_events SET at = ? WHERE id = (SELECT wait_event FROM items WHERE number = 2)`, old)
	e.srv.sweepBotItems(context.Background())
	_ = db.QueryRow(`SELECT COUNT(*) FROM item_events WHERE json_extract(actor, '$.why') = 'check_back'`).Scan(&checks)
	if checks != 1 {
		t.Fatal("an item with a wait got a check-back")
	}
}

func TestMailWithItemGoesToItsChatAndStatusStaysOnTheItem(t *testing.T) {
	e := newMailEnv(t)
	side := e.mustCall(t, "bots.session.start", map[string]any{"botId": e.beta})["sessionId"].(string)
	e.m.mu.Lock()
	e.m.sessions[side].ToolToken = "tt_side"
	e.m.toolTokens["tt_side"] = map[string]string{"ORCA_AGENT_SESSION_ID": side}
	e.m.mu.Unlock()
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Beta's job", "callerToolToken": "tt_side"})
	// A status about the item is recorded on it; no turn.
	out, rpcErr := e.sendMail(t, map[string]any{"to": "bot:Beta", "item": "1", "type": "status", "subject": "Progress", "body": "half done", "callerToolToken": "tt_alpha"})
	if rpcErr != nil || out["recorded"] != true || len(e.sendsTo(side)) != 0 {
		t.Fatalf("status with --item: %v %+v", out, rpcErr)
	}
	evs := e.itemEvents(t, "1")
	if last := evs[len(evs)-1]; last.Kind != "commented" || last.Actor.Kind != "agent" || !strings.Contains(string(last.Body), "half done") {
		t.Fatalf("recorded status: %+v", last)
	}
	// A question about it goes to the chat that owns the item.
	out, rpcErr = e.sendMail(t, map[string]any{"to": "bot:Beta", "item": "1", "type": "question", "body": "ETA?", "callerToolToken": "tt_alpha"})
	if rpcErr != nil || out["to"] != sessionMailbox(side) {
		t.Fatalf("question with --item: %v %+v", out, rpcErr)
	}
	if m := e.msg(out["messageId"].(string)); m.ItemNumber != 1 {
		t.Fatalf("item number on mail: %+v", m)
	}
	// An item of another bot is not found.
	if _, rpcErr := e.sendMail(t, map[string]any{"to": "bot:Alpha", "item": "1", "type": "question", "body": "x"}); rpcErr == nil || rpcErr.Code != "not_found" {
		t.Fatalf("item of another bot: %+v", rpcErr)
	}
}

func TestOwnerReassignsAnItem(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Hand over", "callerToolToken": "tt_alpha"})
	out := e.mustCall(t, "bots.items.owner.reassign", map[string]any{"item": 1, "to": e.beta})
	if it := itemOf(out); it["botId"] != e.beta || it["chatId"] != e.betaHome {
		t.Fatalf("reassigned: %v", it)
	}
	waitFor(t, "beta told", func() bool { return e.mailTurnsAbout(e.betaHome, 1) == 1 })
}

func TestBotItemsOffAndStorage(t *testing.T) {
	off := setupBotsTestServer(t, nil, nil)
	off.wantErr(t, "bots.items.add", map[string]any{"title": "x"}, "bots_disabled")
	if got := off.mustCall(t, "bots.items.owner.list", map[string]any{"botId": "b"}); len(got["items"].([]any)) != 0 {
		t.Fatal("items listed with bots off")
	}
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Kept", "callerToolToken": "tt_alpha"})
	root, _ := e.srv.botsRoot()
	path := filepath.Join(filepath.Dir(root), "bots.db")
	if !strings.HasPrefix(path, filepath.Join(e.candRoot, "profiles")) {
		t.Fatalf("bots.db outside the profile: %s", path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	e.srv.itemsDBMu.Lock()
	_ = e.srv.itemsDB.Close()
	e.srv.itemsDB = nil
	e.srv.itemsDBMu.Unlock()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	var version int
	_ = db.QueryRow(`PRAGMA user_version`).Scan(&version)
	_ = db.Close()
	if version != len(botItemsMigrations) {
		t.Fatalf("schema version %d", version)
	}
	if got := e.mustCall(t, "bots.items.owner.list", map[string]any{"botId": e.alpha})["items"].([]any); len(got) != 1 {
		t.Fatal("items lost on reopen")
	}
}

func TestBotItemListPages(t *testing.T) {
	e := newMailEnv(t)
	for i := 0; i < 5; i++ {
		e.mustCall(t, "bots.items.add", map[string]any{"title": fmt.Sprintf("n%d", i), "callerToolToken": "tt_alpha"})
	}
	first := e.mustCall(t, "bots.items.list", map[string]any{"limit": 2, "callerToolToken": "tt_alpha"})
	if len(first["items"].([]any)) != 2 || first["nextCursor"] != float64(4) {
		t.Fatalf("first page: %v", first)
	}
	second := e.mustCall(t, "bots.items.list", map[string]any{"limit": 2, "cursor": 4, "callerToolToken": "tt_alpha"})
	if got := second["items"].([]any); len(got) != 2 || got[0].(map[string]any)["number"] != float64(3) {
		t.Fatalf("second page: %v", second)
	}
}
