package orcadserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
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

func TestBotItemMultiChoiceHints(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Choose takes", "callerToolToken": "tt_alpha"})
	p := map[string]any{"id": "1", "ask": "Keep which takes?", "multi": true, "callerToolToken": "tt_alpha"}
	e.wantErr(t, "bots.items.set", p, "invalid_argument")
	p["option"] = []string{"A | one", "A | two"}
	e.wantErr(t, "bots.items.set", p, "invalid_argument")
	p["option"] = []string{"A | one", "B", "C", "D", "E", "F", "G", "H"}
	q := itemOf(e.mustCall(t, "bots.items.set", p))["questions"].([]any)[0].(map[string]any)
	if q["multi"] != true || q["options"].([]any)[0] != "A | one" {
		t.Fatalf("ask lost its selection mode or hint: %v", q)
	}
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
	if !strings.Contains(text, "answered question 1: Rewrite") || !strings.Contains(text, "Rewrite it.") || !strings.Contains(text, "orca bot item comment 1") {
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
	// A link to an automation that does not exist (or is off) wakes nothing: it is checked on too.
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Has a stale wait", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.set", map[string]any{"id": "2", "status": "waiting", "note": "deploy", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.link", map[string]any{"id": "2", "ref": []any{"automation:auto_gone"}, "callerToolToken": "tt_alpha"})
	_, _ = db.Exec(`UPDATE item_events SET at = ? WHERE id = (SELECT wait_event FROM items WHERE number = 2)`, old)
	e.srv.sweepBotItems(context.Background())
	_ = db.QueryRow(`SELECT COUNT(*) FROM item_events WHERE json_extract(actor, '$.why') = 'check_back'`).Scan(&checks)
	if checks != 2 {
		t.Fatalf("a wait on a missing automation was trusted: %d check-backs", checks)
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
	if rpcErr != nil || out["recorded"].(map[string]any)["bot"] != "Beta" || len(e.sendsTo(side)) != 0 {
		t.Fatalf("status with --item: %v %+v", out, rpcErr)
	}
	evs := e.itemEvents(t, "1")
	if last := evs[len(evs)-1]; last.Kind != "commented" || last.Actor.Why != "bot-status" || !strings.Contains(string(last.Body), "half done") {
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
	off := setupBotsTestServer(t, map[string]string{"settings": botsOff}, nil)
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
	if err := e.srv.catalog.state.botItems.Close(); err != nil {
		t.Fatal(err)
	}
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

func TestBotItemOwnerMethodsRefuseAgentsAndWorkers(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Ask", "callerToolToken": "tt_alpha"})
	e.wantErr(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "x", "callerInAgentSession": true}, "forbidden")
	h := e.srv.orchestration
	h.mu.Lock()
	h.state.Workers = append(h.state.Workers, &orchWorker{ID: "wq", DispatchID: "ctx_wq", Status: "running", TerminalHandle: "term_wq"})
	h.mu.Unlock()
	e.wantErr(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "x", "callerTerminal": "term_wq", "callerTerminalToken": e.srv.terminalToken("term_wq")}, "forbidden")
	// From this computer's socket the owner is labeled as such, not verified.
	e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "local note"})
	waitFor(t, "mail", func() bool { return e.mailTurnsAbout(e.alphaHome, 1) == 1 })
	if got := e.sendsTo(e.alphaHome)[0].text; !strings.Contains(got, "From (not verified): \"owner (via local CLI)\"") || !strings.Contains(got, "Your owner (via the local CLI) commented") {
		t.Fatalf("local owner mail:\n%s", got)
	}
	// From a paired device the owner is verified.
	raw, _ := json.Marshal(map[string]any{"item": 1, "text": "from my phone"})
	if _, rpcErr, _ := e.srv.dispatchBotsDomain(withRPCPrincipal(context.Background(), &paired.Principal{Scope: "mobile"}), localrpc.Request{Method: "bots.items.owner.comment", Params: raw}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	evs := e.itemEvents(t, "1")
	if last := evs[len(evs)-1]; last.Actor.Via != "app" {
		t.Fatalf("paired-device owner: %+v", last.Actor)
	}
}

func TestBotItemCaps(t *testing.T) {
	e := newMailEnv(t)
	oldOpen, oldEvents, oldLinks := itemOpenMax, itemEventsMax, itemLinksMax
	itemOpenMax, itemEventsMax, itemLinksMax = 2, 5, 3
	t.Cleanup(func() { itemOpenMax, itemEventsMax, itemLinksMax = oldOpen, oldEvents, oldLinks })
	e.mustCall(t, "bots.items.add", map[string]any{"title": "a", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.add", map[string]any{"title": "b", "callerToolToken": "tt_alpha"})
	e.wantErr(t, "bots.items.add", map[string]any{"title": "c", "callerToolToken": "tt_alpha"}, "items_limit")
	many := []any{}
	for i := 0; i < itemLinksPerCall+1; i++ {
		many = append(many, fmt.Sprintf("https://example.com/%d", i))
	}
	e.wantErr(t, "bots.items.link", map[string]any{"id": "1", "ref": many, "callerToolToken": "tt_alpha"}, "invalid_argument")
	e.wantErr(t, "bots.items.link", map[string]any{"id": "1", "ref": many[:4], "callerToolToken": "tt_alpha"}, "item_full")
	for i := 0; i < 5; i++ {
		_, _ = e.call(t, "bots.items.comment", map[string]any{"id": "2", "text": "x", "callerToolToken": "tt_alpha"})
	}
	e.wantErr(t, "bots.items.comment", map[string]any{"id": "2", "text": "one too many", "callerToolToken": "tt_alpha"}, "item_full")
	e.wantErr(t, "bots.items.set", map[string]any{"id": "2", "status": "working", "callerToolToken": "tt_alpha"}, "item_full")
	// The cap is on the bot adding more: the owner still comments and moves it, and it can still end.
	e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 2, "text": "owner past the cap"})
	e.mustCall(t, "bots.items.owner.status", map[string]any{"item": 2, "status": "planned"})
	e.mustCall(t, "bots.items.done", map[string]any{"id": "2", "callerToolToken": "tt_alpha"})
	for i := 0; i < 5; i++ {
		_, _ = e.call(t, "bots.items.comment", map[string]any{"id": "1", "text": "x", "callerToolToken": "tt_alpha"})
	}
	e.mustCall(t, "bots.items.cancel", map[string]any{"id": "1", "note": "too long", "callerToolToken": "tt_alpha"})
	oldPage := itemEventsPage
	itemEventsPage = 2
	t.Cleanup(func() { itemEventsPage = oldPage })
	show := itemOf(e.mustCall(t, "bots.items.owner.show", map[string]any{"item": 2}))
	if len(show["events"].([]any)) != 2 || show["nextEventsAfter"] == nil {
		t.Fatalf("events page: %v", show)
	}
}

func TestBotItemCloseChecksTheItemDidNotChange(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Race", "link": []any{"https://github.com/o/r/pull/1"}, "callerToolToken": "tt_alpha"})
	old := itemPROpen
	itemPROpen = func(ctx context.Context, _ string) string {
		// Someone comments while the PR is being checked, with no item lock held.
		e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "wait"})
		return "merged"
	}
	t.Cleanup(func() { itemPROpen = old })
	e.wantErr(t, "bots.items.done", map[string]any{"id": "1", "callerToolToken": "tt_alpha"}, "item_version_changed")
	// A worker that is still starting holds it open too.
	itemPROpen = func(context.Context, string) string { return "merged" }
	h := e.srv.orchestration
	h.mu.Lock()
	h.state.Workers = append(h.state.Workers, &orchWorker{ID: "ws", DispatchID: "ctx_ws", Status: "starting", TerminalHandle: "term_ws"})
	h.mu.Unlock()
	if err := e.srv.linkWorkerToItem(context.Background(), e.alpha, e.alphaHome, "1", "ctx_ws"); err != nil {
		t.Fatal(err)
	}
	e.wantErr(t, "bots.items.done", map[string]any{"id": "1", "callerToolToken": "tt_alpha"}, "item_has_live_work")
}

func TestOwnerItemMailPassesTheLoopCapAndResetsIt(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Capped", "callerToolToken": "tt_alpha"})
	e.m.mu.Lock()
	now := time.Now().UnixMilli()
	for i := 0; i < botMailTurnsPerHour; i++ {
		e.m.sessions[e.alphaHome].Bot.MailTurnTimes = append(e.m.sessions[e.alphaHome].Bot.MailTurnTimes, now)
	}
	e.m.mu.Unlock()
	// From this computer: the mail passes the cap, but the cap does not start over.
	e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "please continue"})
	waitFor(t, "owner item mail past the cap", func() bool { return e.mailTurnsAbout(e.alphaHome, 1) == 1 })
	if n := len(e.session(e.alphaHome).Bot.MailTurnTimes); n != botMailTurnsPerHour+1 {
		t.Fatalf("a local owner call touched the cap: %d", n)
	}
	e.claude(e.alphaHome, claudeInit, claudeResult("NO_REPLY", "d1"))
	waitFor(t, "idle", func() bool { return !e.session(e.alphaHome).AwaitingTurnEnd })
	// From a paired device it does.
	raw, _ := json.Marshal(map[string]any{"item": 1, "text": "from the phone"})
	if _, rpcErr, _ := e.srv.dispatchBotsDomain(withRPCPrincipal(context.Background(), &paired.Principal{Scope: "mobile"}), localrpc.Request{Method: "bots.items.owner.comment", Params: raw}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	waitFor(t, "paired owner item mail", func() bool { return e.mailTurnsAbout(e.alphaHome, 1) == 2 })
	if n := len(e.session(e.alphaHome).Bot.MailTurnTimes); n != 1 {
		t.Fatalf("the cap did not start over for a paired owner: %d", n)
	}
}

func TestOwnerSetsWaitingAndAnswersOnlyTheCurrentQuestions(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Q", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.owner.status", map[string]any{"item": 1, "status": "waiting"})
	db, _ := e.srv.botItemsDB()
	var wait sql.NullInt64
	_ = db.QueryRow(`SELECT wait_event FROM items WHERE number = 1`).Scan(&wait)
	if !wait.Valid {
		t.Fatal("owner's waiting has no wait event; the check-back could not find it")
	}
	e.wantErr(t, "bots.items.owner.comment", map[string]any{"item": 1, "answer": map[string]any{"ask": 0, "option": "x"}}, "item_questions_changed")
	asked := itemOf(e.mustCall(t, "bots.items.set", map[string]any{"id": "1", "ask": "A or B?", "option": []any{"A", "B"}, "callerToolToken": "tt_alpha"}))
	qe := asked["questionEvent"]
	e.wantErr(t, "bots.items.owner.comment", map[string]any{"item": 1, "answer": map[string]any{"ask": 0, "option": "A"}, "questionEvent": 999999}, "item_questions_changed")
	e.wantErr(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "x", "expectedVersion": 1}, "item_version_changed")
	e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 1, "answer": map[string]any{"ask": 0, "option": "A"}, "questionEvent": qe})
}

func TestBotItemGroupedDecisionValidation(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Decide", "callerToolToken": "tt_alpha"})
	good := map[string]any{"text": "Where?", "options": []string{"Here", "There"}}
	p := map[string]any{"id": "1", "callerToolToken": "tt_alpha"}
	for _, bad := range []map[string]any{
		{"text": " "},
		{"text": "Which?", "multi": true},
		{"text": "Which?", "options": []string{"A", "A | hint"}},
		{"text": "Which?", "options": []string{"A"}, "recommended": 0},
		{"text": "Which?", "options": []string{"A"}, "recommended": 2},
	} {
		p["decisions"] = []any{good, bad}
		e.wantErr(t, "bots.items.set", p, "invalid_argument")
	}
	p["decisions"] = []any{good, map[string]any{"text": "When?"}}
	p["multi"] = false
	e.wantErr(t, "bots.items.set", p, "invalid_argument")
}

func TestOwnerItemPartialAnswersSkipsAndStale(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Decide", "callerToolToken": "tt_alpha"})
	set := map[string]any{"id": "1", "callerToolToken": "tt_alpha", "decisions": []any{
		map[string]any{"text": "Where?", "options": []string{"Here | local", "There"}, "recommended": 1},
		map[string]any{"text": "When?"},
		map[string]any{"text": "Which?", "options": []string{"X", "Y"}, "multi": true},
	}}
	asked := itemOf(e.mustCall(t, "bots.items.set", set))
	event := asked["questionEvent"]
	questions := asked["questions"].([]any)
	if len(questions) != 3 || questions[0].(map[string]any)["recommended"] != float64(1) || questions[2].(map[string]any)["multi"] != true {
		t.Fatalf("lost decisions: %v", questions)
	}
	const comment = "bots.items.owner.comment"
	plain := itemOf(e.mustCall(t, comment, map[string]any{"item": 1, "text": "Thinking", "plain": true}))
	if plain["questionEvent"] != event || len(plain["questions"].([]any)) != 3 {
		t.Fatalf("plain comment consumed questions: %v", plain)
	}
	first := map[string]any{"ask": 0, "option": "Here"}
	reply := map[string]any{"item": 1, "text": "Where? → Here\nWhen? → Skipped", "answers": []any{first, first}, "questionEvent": event}
	e.wantErr(t, comment, reply, "invalid_argument")
	reply["answers"] = []any{first, map[string]any{"ask": 1, "option": "", "skipped": true}}
	partial := itemOf(e.mustCall(t, comment, reply))
	left := partial["questions"].([]any)
	if partial["status"] != "needs_you" || partial["questionEvent"] != event || len(left) != 1 || left[0].(map[string]any)["slot"] != float64(2) {
		t.Fatalf("partial reply: %v", partial)
	}
	e.wantErr(t, comment, reply, "item_questions_changed")
	reply["text"] = "Which? → X, Y"
	reply["answers"] = []any{map[string]any{"ask": 2, "option": "X, Y"}}
	done := itemOf(e.mustCall(t, comment, reply))
	if done["status"] != "working" || done["questionEvent"] != nil || len(done["questions"].([]any)) != 0 {
		t.Fatalf("completion: %v", done)
	}
	e.wantErr(t, comment, reply, "item_questions_changed")
	e.mustCall(t, "bots.items.set", set)
	e.wantErr(t, comment, reply, "item_questions_changed")
	db, _ := e.srv.botItemsDB()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM item_events WHERE json_extract(body,'$.questionEvent') = ? AND mail IN ('sent','owed')`, event).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected one mail per accepted batch, got %d: %v", count, err)
	}
}

func TestOwedItemMailConcurrentDeliveryAndSaveFailure(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Twice", "callerToolToken": "tt_alpha"})
	// A save that fails leaves the event owed and sends nothing.
	e.srv.orchestration.saveHookForTest = func() error { return errors.New("disk full") }
	e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "hello"})
	if n := e.owedCount(t); n != 1 || e.mailTurnsAbout(e.alphaHome, 1) != 0 {
		t.Fatalf("after a failed save: owed=%d turns=%d", n, e.mailTurnsAbout(e.alphaHome, 1))
	}
	e.srv.orchestration.saveHookForTest = nil
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); e.srv.deliverOwedItemMail(context.Background()) }()
	}
	wg.Wait()
	waitFor(t, "mail", func() bool { return e.mailTurnsAbout(e.alphaHome, 1) == 1 })
	if n := e.owedCount(t); n != 0 {
		t.Fatalf("owed after delivery: %d", n)
	}
}

func TestItemMailIDsDifferAcrossBotsDBAndGoHomeWhenTheChatIsGone(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "First db", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "one"})
	waitFor(t, "mail", func() bool { return e.mailTurnsAbout(e.alphaHome, 1) == 1 })
	e.claude(e.alphaHome, claudeInit, claudeResult("NO_REPLY", "d1"))
	waitFor(t, "idle", func() bool { return !e.session(e.alphaHome).AwaitingTurnEnd })
	// bots.db made again: its event ids start over, its mail must not be taken for the old.
	root, _ := e.srv.botsRoot()
	if err := e.srv.catalog.state.botItems.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(filepath.Join(filepath.Dir(root), "bots.db"+suffix))
	}
	// The item's chat is now closed: the mail goes to the Home Chat that replaced it.
	next := e.mustCall(t, "bots.chat.reset", map[string]any{"botId": e.alpha})["sessionId"].(string)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Second db", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "two"})
	waitFor(t, "mail from the new bots.db", func() bool { return e.mailTurnsAbout(next, 1) == 1 })
}

func TestItemListUsesItsIndex(t *testing.T) {
	e := newMailEnv(t)
	db, err := e.srv.botItemsDB()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`EXPLAIN QUERY PLAN SELECT `+itemColumns+` FROM items WHERE owner_bot_id = ? AND status NOT IN ('done','canceled') ORDER BY number DESC LIMIT ?`, "b", 10)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		_ = rows.Scan(&id, &parent, &unused, &detail)
		plan = append(plan, detail)
	}
	if joined := strings.Join(plan, " | "); strings.Contains(joined, "TEMP B-TREE") || !strings.Contains(joined, "idx_items_owner_number") {
		t.Fatalf("list plan: %s", joined)
	}
}

func TestCheckBackSweepGoesOnPastAFailingItem(t *testing.T) {
	e := newMailEnv(t)
	db, _ := e.srv.botItemsDB()
	old := time.Now().Add(-4 * 24 * time.Hour).UnixMilli()
	for _, n := range []string{"1", "2"} {
		e.mustCall(t, "bots.items.add", map[string]any{"title": "Wait " + n, "callerToolToken": "tt_alpha"})
		e.mustCall(t, "bots.items.set", map[string]any{"id": n, "status": "waiting", "note": "x", "callerToolToken": "tt_alpha"})
		if _, err := db.Exec(`UPDATE item_events SET at = ? WHERE id = (SELECT wait_event FROM items WHERE number = ?)`, old, n); err != nil {
			t.Fatal(err)
		}
	}
	var first string
	_ = db.QueryRow(`SELECT uid FROM items WHERE number = 1`).Scan(&first)
	checkBackHookForTest = func(uid string) error {
		if uid == first {
			return errors.New("boom")
		}
		return nil
	}
	t.Cleanup(func() { checkBackHookForTest = nil })
	e.srv.sweepBotItems(context.Background())
	byItem := map[int]int{}
	rows, err := db.Query(`SELECT i.number, COUNT(*) FROM item_events c JOIN items i ON i.uid = c.item_uid
		WHERE json_extract(c.actor, '$.why') = 'check_back' GROUP BY i.number`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n, c int
		_ = rows.Scan(&n, &c)
		byItem[n] = c
	}
	_ = rows.Close()
	if byItem[1] != 0 || byItem[2] != 1 {
		t.Fatalf("check-backs by item: %v", byItem)
	}
	// The failed one is not marked done: the next sweep gives it its check-back.
	checkBackHookForTest = nil
	e.srv.sweepBotItems(context.Background())
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM item_events WHERE json_extract(actor, '$.why') = 'check_back'`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d check-backs after the retry", n)
	}
}

func TestBotsDBMigrationTwoOverAVersionOneFile(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "bots.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	// A file left by the first P4 build: migration 1 only.
	if _, err := db.Exec(botItemsMigrations[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	if err := migrateBotItems(ctx, db); err != nil {
		t.Fatal(err)
	}
	uid := botItemsDBUID(ctx, db)
	if uid == "" {
		t.Fatal("no db_uid after migration 2")
	}
	// Run again over a file that already has it: nothing fails, the name is kept.
	if _, err := db.Exec(botItemsMigrations[1]); err != nil {
		t.Fatalf("migration 2 again: %v", err)
	}
	if again := botItemsDBUID(ctx, db); again != uid {
		t.Fatalf("db_uid changed: %s -> %s", uid, again)
	}
	var idx string
	_ = db.QueryRow(`SELECT group_concat(name) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'items'`).Scan(&idx)
	if strings.Contains(idx, "idx_items_owner_open") || !strings.Contains(idx, "idx_items_owner_number") {
		t.Fatalf("items indexes: %s", idx)
	}
}

func TestOwedItemMailWaitsWhenTheDBHasNoName(t *testing.T) {
	e := newMailEnv(t)
	e.mustCall(t, "bots.items.add", map[string]any{"title": "No name", "callerToolToken": "tt_alpha"})
	db, _ := e.srv.botItemsDB()
	if _, err := db.Exec(`DELETE FROM meta`); err != nil {
		t.Fatal(err)
	}
	e.mustCall(t, "bots.items.owner.comment", map[string]any{"item": 1, "text": "hold"})
	e.srv.deliverOwedItemMail(context.Background())
	if n := e.owedCount(t); n == 0 {
		t.Fatal("events were marked sent with no db_uid")
	}
	h := e.srv.orchestration
	h.mu.Lock()
	for _, m := range h.state.Messages {
		if strings.HasPrefix(m.ID, "msg_item_") {
			h.mu.Unlock()
			t.Fatalf("item mail made with no db_uid: %s", m.ID)
		}
	}
	h.mu.Unlock()
	if _, err := db.Exec(`INSERT INTO meta(key, value) VALUES('db_uid', 'abcd')`); err != nil {
		t.Fatal(err)
	}
	e.srv.deliverOwedItemMail(context.Background())
	waitFor(t, "mail once the name is back", func() bool { return e.mailTurnsAbout(e.alphaHome, 1) == 1 })
}

func TestCatalogCloseReleasesBotDatabaseBeforeProfileRotation(t *testing.T) {
	s, _ := newTestParityServer(t)
	db, err := s.botItemsDB()
	if err != nil {
		t.Fatal(err)
	}
	// Shutdown holds a copy of the catalog made before the runtime was attached.
	c := s.catalog
	c.server = nil
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.Ping(); err == nil {
		_ = db.Close()
		t.Fatal("bots.db still open after profile close")
	}
	if _, err := s.botItemsDB(); !errors.Is(err, errBotsStoreUnavailable) {
		t.Fatalf("reopened bot database during profile rotation: %v", err)
	}
}
