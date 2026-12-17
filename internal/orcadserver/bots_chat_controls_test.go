package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

// setBotFollowUpsSetting writes the global "Queue follow-ups while a bot works" setting through the
// existing settings.update persistence path (the same one gorcaBotsEnabled uses).
func setBotFollowUpsSetting(t *testing.T, e *botsTestEnv, mode string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"botFollowUps": mode})
	if _, rpcErr := e.srv.catalog.dispatchSettings(context.Background(), localrpc.Request{ID: "s1", Method: "settings.update", Params: raw}); rpcErr != nil {
		t.Fatalf("settings.update botFollowUps: %+v", rpcErr)
	}
}

func (e *botChatEnv) cancel(t *testing.T, sid string) {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"envelope": map[string]any{"sessionId": sid, "clientOperationId": "op_cancel_" + sid}})
	if _, rpcErr, _ := e.m.dispatch(context.Background(), nil, localrpc.Request{Method: "agentSession.cancel", Params: params}); rpcErr != nil {
		t.Fatalf("agentSession.cancel: %+v", rpcErr)
	}
}

func (e *botChatEnv) sendsCount(sid string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, s := range e.sends {
		if s.sid == sid {
			n++
		}
	}
	return n
}

func TestBotChatTreeOwnSearchUnseenSeen(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Scout"})["bot"].(map[string]any)
	id := bot["id"].(string)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	side := e.mustCall(t, "bots.session.start", map[string]any{"botId": id, "title": "Side job"})["sessionId"].(string)

	// An unattended side-chat turn (mail/automation/connector) marks the thread unseen; Home never is.
	body, _ := json.Marshal("nightly run")
	if _, rpcErr := e.m.submitTurn(withBotTurnUnattended(context.Background()), side, body, ""); rpcErr != nil {
		t.Fatalf("side turn: %+v", rpcErr)
	}
	e.claude(side, claudeInit, claudeResult("Nightly report ready.", "u-side"))
	waitFor(t, "side turn outcome", func() bool { return e.session(side).Bot.Outcomes != nil && len(e.session(side).Bot.Outcomes) > 0 })
	waitFor(t, "side thread unseen", func() bool { return e.session(side).Bot.Unseen })

	// A cancelled wait recorded on the bot rides along on the tree and rows.
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"cancelledWait": map[string]any{"automationId": "auto_wait_1", "at": 1700000000000}}})

	tree := e.mustCall(t, "bots.chatTree", map[string]any{"botId": id})
	chats := tree["chats"].([]any)
	if len(chats) != 2 {
		t.Fatalf("chatTree chats = %d: %v", len(chats), chats)
	}
	first := chats[0].(map[string]any)
	if first["chatId"] != home || first["origin"] != "home" || first["live"] != "idle" {
		t.Fatalf("Home is not first: %v", first)
	}
	var sideRow map[string]any
	for _, raw := range chats {
		c := raw.(map[string]any)
		if c["chatId"] == side {
			sideRow = c
		}
		for _, k := range []string{"running", "finished"} {
			if _, ok := c[k].([]any); !ok {
				t.Fatalf("chat row lacks %s array: %v", k, c)
			}
		}
		if _, ok := c["runningTotal"]; !ok {
			t.Fatalf("chat row lacks runningTotal: %v", c)
		}
		if cw, ok := c["cancelledWaits"].([]any); ok && len(cw) == 0 {
			t.Fatalf("cancelledWaits present but empty: %v", c)
		}
	}
	if sideRow == nil || sideRow["origin"] != "side" || sideRow["closed"] != false || sideRow["unseen"] != true || sideRow["preview"] != "Nightly report ready." {
		t.Fatalf("side chat row: %v", sideRow)
	}
	if _, ok := tree["workspaceChats"].(map[string]any); !ok {
		t.Fatalf("chatTree lacks workspaceChats: %v", tree)
	}
	if _, ok := tree["people"].([]any); !ok {
		t.Fatalf("chatTree lacks people: %v", tree)
	}
	if cw, ok := tree["cancelledWaits"].([]any); !ok || len(cw) != 1 {
		t.Fatalf("chatTree cancelledWaits: %v", tree["cancelledWaits"])
	}

	// Own chats: one open side chat for the bot, with its title; Home is left out; no othersWork.
	own := e.mustCall(t, "bots.chats.own", map[string]any{"botIds": []string{id}})
	rowsByBot, _ := own["chats"].(map[string]any)
	rows, _ := rowsByBot[id].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["title"] != "Side job" || !strings.HasPrefix(rows[0].(map[string]any)["paneKey"].(string), "chat:") {
		t.Fatalf("own chats: %v", own)
	}
	if _, ok := own["othersWork"].(map[string]any); !ok {
		t.Fatalf("own lacks othersWork: %v", own)
	}

	// Unseen counts the new thread once, then seen clears it.
	unseen := e.mustCall(t, "bots.chats.unseen", nil)["unseen"].(map[string]any)
	if unseen[id] != float64(1) {
		t.Fatalf("unseen before seen: %v", unseen)
	}
	if out := e.mustCall(t, "bots.chats.seen", map[string]any{"sessionIds": []string{side, "sess_unknown"}}); out["ok"] != true {
		t.Fatalf("seen: %v", out)
	}
	if e.session(side).Bot.Unseen {
		t.Fatal("seen did not clear the thread's unseen flag")
	}
	if unseen := e.mustCall(t, "bots.chats.unseen", nil)["unseen"].(map[string]any); len(unseen) != 0 {
		t.Fatalf("unseen after seen: %v", unseen)
	}

	// Search matches titles, previews, and conversation text; unknown text matches nothing.
	found := e.mustCall(t, "bots.chats.search", map[string]any{"botId": id, "query": "side"})
	chatsFound := found["chats"].([]any)
	matches := found["matches"].([]any)
	if len(chatsFound) != 1 || chatsFound[0].(map[string]any)["chatId"] != side || len(matches) != 1 || matches[0].(map[string]any)["chatId"] != side || matches[0].(map[string]any)["workerKeys"] != nil || found["more"] != float64(0) {
		t.Fatalf("search by title: %v", found)
	}
	found = e.mustCall(t, "bots.chats.search", map[string]any{"botId": id, "query": "NIGHTLY REPORT"})
	if len(found["chats"].([]any)) != 1 {
		t.Fatalf("search by conversation text: %v", found)
	}
	found = e.mustCall(t, "bots.chats.search", map[string]any{"botId": id, "query": "nothing matches this"})
	if len(found["chats"].([]any)) != 0 || len(found["matches"].([]any)) != 0 || found["more"] != float64(0) {
		t.Fatalf("search miss: %v", found)
	}
	e.wantErr(t, "bots.chats.search", map[string]any{"botId": id, "query": "   "}, "invalid_argument")
	e.wantErr(t, "bots.chats.search", map[string]any{"botId": id, "query": "x", "limit": 200}, "invalid_argument")
}

func TestBotFollowUpsSteerByDefaultAndQueueWhenSet(t *testing.T) {
	e := newBotChatEnv(t)
	ctx := context.Background()
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Busy"})["bot"].(map[string]any)
	id := bot["id"].(string)
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)

	// Default (setting absent): a follow-up joins the running turn.
	turn := e.send(t, ctx, sid, "first")
	body, _ := json.Marshal("second")
	out, rpcErr := e.m.submitTurn(ctx, sid, body, "")
	if rpcErr != nil {
		t.Fatalf("steer while busy: %+v", rpcErr)
	}
	sub := out["submission"].(map[string]any)
	if sub["turnId"] != turn || sub["steered"] != true {
		t.Fatalf("follow-up did not join the running turn: %v", out)
	}
	rec := e.session(sid)
	if len(rec.QueuedMessages) != 0 {
		t.Fatalf("steer queued instead of joining: %+v", rec.QueuedMessages)
	}
	joined := false
	for _, it := range rec.Items {
		if it.Kind == "user" && it.Text == "second" && it.TurnID == turn {
			joined = true
		}
	}
	if !joined {
		t.Fatalf("steered message not in the current turn: %+v", rec.Items)
	}
	if n := e.sendsCount(sid); n != 1 {
		t.Fatalf("steer started %d turns, want 1", n)
	}
	// The current turn ends once; no queued follow-up runs after it.
	e.claude(sid, claudeInit, claudeResult("done", "u1"))
	e.waitOutcome(t, sid, turn)
	time.Sleep(100 * time.Millisecond)
	if n := e.sendsCount(sid); n != 1 {
		t.Fatalf("after steer turn ended: %d sends", n)
	}

	// Queue setting on: follow-ups wait in order, then drain as each turn ends.
	setBotFollowUpsSetting(t, e.botsTestEnv, "queue")
	if !e.srv.botQueueFollowUps(ctx) {
		t.Fatal("botQueueFollowUps did not read the persisted setting")
	}
	turn2 := e.send(t, ctx, sid, "start")
	for _, text := range []string{"queued one", "queued two"} {
		body, _ := json.Marshal(text)
		out, rpcErr := e.m.submitTurn(ctx, sid, body, "")
		if rpcErr != nil {
			t.Fatalf("queue %q: %+v", text, rpcErr)
		}
		if out["queued"] == nil {
			t.Fatalf("%q was not queued: %v", text, out)
		}
	}
	rec = e.session(sid)
	if len(rec.QueuedMessages) != 2 || rec.QueuedMessages[0].Text != "queued one" || rec.QueuedMessages[1].Text != "queued two" {
		t.Fatalf("queue order: %+v", rec.QueuedMessages)
	}
	e.claude(sid, claudeResult("first done", "u2"))
	e.waitOutcome(t, sid, turn2)
	waitFor(t, "first queued turn to start", func() bool { return e.sendsCount(sid) == 3 })
	if got := e.lastSend(t); !strings.Contains(got.text, "queued one") {
		t.Fatalf("first queued turn text: %q", got.text)
	}
	// It is running now; finish it so the second drains in order.
	e.claude(sid, claudeInit, claudeResult("second done", "u3"))
	waitFor(t, "second queued turn to start", func() bool { return e.sendsCount(sid) == 4 })
	if got := e.lastSend(t); !strings.Contains(got.text, "queued two") {
		t.Fatalf("second queued turn text: %q", got.text)
	}
	// The queue is persisted with the session: a restart (a new manager loading the records) keeps it.
	body, _ = json.Marshal("queued three")
	if _, rpcErr := e.m.submitTurn(ctx, sid, body, ""); rpcErr != nil || len(e.session(sid).QueuedMessages) != 1 {
		t.Fatalf("queue before restart: %+v %+v", rpcErr, e.session(sid).QueuedMessages)
	}
	replaceSessionManager(t, e.srv)
	e.m = e.srv.agentSessions
	reloaded := e.session(sid)
	if !reloaded.AwaitingTurnEnd || len(reloaded.QueuedMessages) != 1 || reloaded.QueuedMessages[0].Text != "queued three" {
		t.Fatalf("queued follow-up lost across restart: %+v", reloaded.QueuedMessages)
	}
	// Cancel clears queued entries predictably: nothing queued runs after the cancel.
	e.cancel(t, sid)
	if rec := e.session(sid); len(rec.QueuedMessages) != 0 || rec.AwaitingTurnEnd {
		t.Fatalf("cancel did not clear the queue: awaiting=%v queued=%+v", rec.AwaitingTurnEnd, rec.QueuedMessages)
	}
	e.claude(sid, claudeResult("ignored", "u4"))
	time.Sleep(150 * time.Millisecond)
	if n := e.sendsCount(sid); n != 4 {
		t.Fatalf("a cancelled queued follow-up ran: %d sends", n)
	}

	// An explicit per-chat Delivery=queue-if-active also queues even when the global setting is steer.
	setBotFollowUpsSetting(t, e.botsTestEnv, "steer")
	side := e.mustCall(t, "bots.session.start", map[string]any{"botId": id})["sessionId"].(string)
	e.send(t, ctx, side, "busy")
	params, _ := json.Marshal(map[string]any{
		"envelope": map[string]any{"sessionId": side, "clientOperationId": "op-q1"},
		"body":     map[string]any{"kind": "message", "role": "user", "blocks": []map[string]any{{"type": "text", "text": "queued by delivery"}}},
		"delivery": "queue-if-active",
	})
	if _, rpcErr, _ := e.m.dispatch(ctx, nil, localrpc.Request{Method: "agentSession.send", Params: params}); rpcErr != nil {
		t.Fatalf("delivery queue: %+v", rpcErr)
	}
	if rec := e.session(side); len(rec.QueuedMessages) != 1 || rec.QueuedMessages[0].Text != "queued by delivery" {
		t.Fatalf("delivery queue-if-active: %+v", rec.QueuedMessages)
	}
}

func TestBotGroupRoomFollowUpsHonorSetting(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	ctx := context.Background()
	g := e.group(t, "Release room", e.alpha, e.beta)
	beta := memberSession(g, e.beta)

	// Default: the owner's post joins Beta's busy member chat instead of waiting behind it.
	turn := e.send(t, ctx, beta, "owner question in Beta's chat")
	e.post(t, g, "@Beta check status")
	waitFor(t, "room post joined Beta's running turn", func() bool {
		rec := e.session(beta)
		for _, it := range rec.Items {
			if it.Kind == "user" && it.TurnID == turn && strings.Contains(it.Text, "@Beta check status") {
				return true
			}
		}
		return false
	})
	if rec := e.session(beta); len(rec.QueuedMessages) != 0 || !rec.AwaitingTurnEnd {
		t.Fatalf("default group turn did not steer: queued=%d awaiting=%v", len(rec.QueuedMessages), rec.AwaitingTurnEnd)
	}
	e.claude(beta, claudeInit, claudeResult("Room answer.", "g-u1"))
	waitFor(t, "joined room post done", func() bool {
		m := e.groupMessages(t, g["id"].(string), "")
		return len(m) == 1 && m[0].ServeState == "done"
	})

	// Queue setting on: the room's post waits behind Beta's busy chat, then drains.
	setBotFollowUpsSetting(t, e.botsTestEnv, "queue")
	turn2 := e.send(t, ctx, beta, "owner question two")
	id2 := e.post(t, g, "@Beta follow up")
	waitFor(t, "room post queued behind Beta's turn", func() bool {
		return len(e.session(beta).QueuedMessages) == 1
	})
	e.claude(beta, claudeResult("Owner answer.", "g-u2"))
	e.waitOutcome(t, beta, turn2)
	waitFor(t, "queued room turn runs", func() bool { return e.sendsCount(beta) >= 3 })
	e.claude(beta, claudeInit, claudeResult("Queued room answer.", "g-u3"))
	waitFor(t, "queued room post done", func() bool {
		for _, m := range e.groupMessages(t, g["id"].(string), "") {
			if m.ID == id2 && m.ServeState == "done" {
				return true
			}
		}
		return false
	})
}

func TestBotSessionStartLaunchOptionsValidated(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Opts", "agent": "claude", "permissionMode": "acceptEdits"})["bot"].(map[string]any)
	id := bot["id"].(string)
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"model": "claude-sonnet-4-5", "effort": "high"}})

	// Explicit valid options win for this new chat only.
	out := e.mustCall(t, "bots.session.start", map[string]any{
		"botId": id, "agent": "codex", "model": "gpt-5-codex", "effort": "low", "permissionMode": "plan",
	})
	side := out["sessionId"].(string)
	rec := e.session(side)
	if rec.Agent != "codex" || rec.Options["permissionMode"] != "plan" || rec.Options["model"] != "gpt-5-codex" || rec.Options["effort"] != "low" {
		t.Fatalf("explicit launch options: %+v %+v", rec.Agent, rec.Options)
	}
	// Defaults come from the bot record (its agent's own model/effort/permission mode).
	def := e.mustCall(t, "bots.session.start", map[string]any{"botId": id})["sessionId"].(string)
	if got := e.session(def); got.Agent != "claude" || got.Options["permissionMode"] != "acceptEdits" || got.Options["model"] != "claude-sonnet-4-5" || got.Options["effort"] != "high" {
		t.Fatalf("record defaults: %+v %+v", got.Agent, got.Options)
	}

	// Invalid launch options are refused before anything is created and leave the record untouched.
	before, _ := json.Marshal(e.mustCall(t, "bots.list", nil)["bots"].([]any)[0])
	sessionsBefore := 0
	e.m.mu.Lock()
	for range e.m.sessions {
		sessionsBefore++
	}
	e.m.mu.Unlock()
	bad := []map[string]any{
		{"botId": id, "agent": "gemini"},
		{"botId": id, "model": `bad model`},
		{"botId": id, "effort": "ultra"},
		{"botId": id, "agent": "codex", "permissionMode": "fullAccess"},
		{"botId": id, "options": map[string]any{"sandbox": "off"}},
	}
	for _, params := range bad {
		e.wantErr(t, "bots.session.start", params, "invalid_argument")
	}
	after, _ := json.Marshal(e.mustCall(t, "bots.list", nil)["bots"].([]any)[0])
	if string(before) != string(after) {
		t.Fatalf("a refused new chat mutated the bot record:\n%s\n%s", before, after)
	}
	sessionsAfter := 0
	e.m.mu.Lock()
	for range e.m.sessions {
		sessionsAfter++
	}
	e.m.mu.Unlock()
	if sessionsAfter != sessionsBefore {
		t.Fatalf("a refused new chat created a session: %d -> %d", sessionsBefore, sessionsAfter)
	}
	// A bad update to the record's launch is refused too, leaving the record as it was.
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"model": "two words"}}, "invalid_argument")
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"agent": "codex", "permissionMode": "fullAccess"}}, "invalid_argument")
	if got := e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any); got["agent"] != "claude" || got["model"] != "claude-sonnet-4-5" || got["permissionMode"] != "acceptEdits" {
		t.Fatalf("refused update changed the record: %v", got)
	}

	// Each chat keeps its own permission mode when turns run: the bot's record mode is only the default.
	ctx := context.Background()
	e.send(t, ctx, side, "plan turn")
	if got := e.lastSend(t).perm; got != "plan" {
		t.Fatalf("new chat's mode was replaced by the record's: %q", got)
	}
	e.claude(side, claudeInit, claudeResult("ok", "l1"))
	waitFor(t, "plan turn idle", func() bool { return !e.session(side).AwaitingTurnEnd })
	e.send(t, ctx, def, "edit turn")
	if got := e.lastSend(t).perm; got != "acceptEdits" {
		t.Fatalf("record default mode not used: %q", got)
	}
}

func TestBotKickoffRetryAndTakeOver(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Newbie"})["bot"].(map[string]any)
	id := bot["id"].(string)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)

	// A new bot with an empty Home Chat can be told to speak once more; a busy chat is not retried twice.
	out := e.mustCall(t, "bots.kickoff.retry", map[string]any{"botId": id})
	if out["retried"] != true {
		t.Fatalf("first kickoff.retry: %v", out)
	}
	if got := e.lastSend(t); !strings.Contains(got.text, "you were just created") || strings.Contains(got.text, botPersonLabel) {
		t.Fatalf("kickoff turn text: %q", got.text)
	}
	if out := e.mustCall(t, "bots.kickoff.retry", map[string]any{"botId": id}); out["retried"] != false {
		t.Fatalf("retry while running: %v", out)
	}
	e.claude(home, claudeInit, claudeResult("Hi! What should I start on?", "k1"))
	waitFor(t, "kickoff turn done", func() bool {
		rec := e.session(home)
		return !rec.AwaitingTurnEnd && rec.Bot.FirstRunTurn == ""
	})

	// takeOver in the Home Chat tells the bot about the workspace and the owner's goal.
	over := e.mustCall(t, "bots.takeOver", map[string]any{
		"botId": id, "chat": "home",
		"takeOver": map[string]any{
			"workspace": map[string]any{"id": "wt_1", "name": "acme/web"},
			"agents":    []any{"Codex"},
			"goal":      "Fix the flaky tests",
		},
	})
	if over["sessionId"] != home {
		t.Fatalf("takeOver home session: %v", over)
	}
	if got := e.lastSend(t); got.sid != home || !strings.Contains(got.text, "acme/web") || !strings.Contains(got.text, "Fix the flaky tests") {
		t.Fatalf("takeOver home turn: %+v", got)
	}
	e.claude(home, claudeResult("On it.", "k2"))
	waitFor(t, "takeOver home done", func() bool { return !e.session(home).AwaitingTurnEnd })

	// takeOver new makes a side chat named for the hand-over and sends the kickoff there.
	overNew := e.mustCall(t, "bots.takeOver", map[string]any{
		"botId": id, "chat": "new",
		"takeOver": map[string]any{
			"workspace": map[string]any{"id": "wt_2", "name": "acme/api"},
			"agents":    []any{},
		},
	})
	sid := overNew["sessionId"].(string)
	if sid == home || sid == "" {
		t.Fatalf("takeOver new session: %v", overNew)
	}
	rec := e.session(sid)
	if rec.Bot.Home || !strings.Contains(rec.Title, "acme/api") {
		t.Fatalf("new hand-over chat: %+v", rec)
	}
	if got := e.lastSend(t); got.sid != sid || !strings.Contains(got.text, "acme/api") || !strings.Contains(got.text, "no goal") {
		t.Fatalf("takeOver new turn: %+v", got)
	}
	// Invalid hand-overs are refused without touching the chats.
	e.wantErr(t, "bots.takeOver", map[string]any{"botId": id, "chat": "side", "takeOver": map[string]any{"workspace": map[string]any{"id": "w", "name": "W"}}}, "invalid_argument")
	e.wantErr(t, "bots.takeOver", map[string]any{"botId": id, "chat": "home", "takeOver": map[string]any{"workspace": map[string]any{"id": "", "name": "W"}}}, "invalid_argument")
	e.wantErr(t, "bots.takeOver", map[string]any{"botId": id, "chat": "home", "takeOver": map[string]any{"workspace": map[string]any{"id": "w", "name": "W"}, "goal": strings.Repeat("g", botTakeOverGoalMax+1)}}, "invalid_argument")
	// Owner-only, as Orca's takeOver is.
	e.wantErr(t, "bots.takeOver", map[string]any{"botId": id, "chat": "home", "callerToolToken": "tt_alpha", "takeOver": map[string]any{"workspace": map[string]any{"id": "w", "name": "W"}}}, "forbidden")
}

func TestBotSendRunAgainOnceEver(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	// A bot automation run that could not start, carded in Beta's Home Chat.
	store := e.srv.catalog.currentStore()
	store = e.srv.catalog.currentStore()
	if err := mutateAutomationsInStore(ctx, store, store.ActiveProfileID(), true, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		auto := Automation{
			ID: "auto_resend", Name: "Weekly check", Prompt: "Check the deploy.",
			Bot:     json.RawMessage(`{"botId":"` + e.beta + `","runsIn":"new","resultsTo":"chat"}`),
			Enabled: true, WorkspaceMode: "new", Timezone: "UTC", CreatedAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli(),
		}
		errText := "The run could not start."
		run := AutomationRun{
			ID: "run_resend_1", AutomationID: auto.ID, Title: "Weekly check #1", Status: "dispatch_failed",
			Trigger: "scheduled", ChatSessionID: nil, Error: &errText, CreatedAt: time.Now().UnixMilli(),
		}
		return append(autos, auto), append([]AutomationRun{run}, runs...), true, true, nil
	}); err != nil {
		t.Fatalf("seed failed run: %v", err)
	}
	before := e.sendsCount(e.betaHome)
	out := e.mustCall(t, "bots.sendRunAgain", map[string]any{"botId": e.beta, "sessionId": e.betaHome, "runId": "run_resend_1"})
	if out["sessionId"] != e.betaHome {
		t.Fatalf("sendRunAgain answer: %v", out)
	}
	waitFor(t, "run sent again into Beta's chat", func() bool { return e.sendsCount(e.betaHome) > before })
	if got := e.lastSend(t); !strings.Contains(got.text, "Weekly check") || !strings.Contains(got.text, "Check the deploy.") {
		t.Fatalf("sent-again turn text:\n%s", got.text)
	}
	// Once ever: a second call from any client is refused, even after a restart.
	e.wantErr(t, "bots.sendRunAgain", map[string]any{"botId": e.beta, "sessionId": e.betaHome, "runId": "run_resend_1"}, "invalid_argument")
	// Unknown runs, another bot's chat, and another bot's ids are invalid_argument/run_not_found.
	e.wantErr(t, "bots.sendRunAgain", map[string]any{"botId": e.beta, "sessionId": e.betaHome, "runId": "run_nope"}, "invalid_argument")
	e.wantErr(t, "bots.sendRunAgain", map[string]any{"botId": e.beta, "sessionId": e.alphaHome, "runId": "run_resend_1"}, "invalid_argument")
	e.wantErr(t, "bots.sendRunAgain", map[string]any{"botId": e.alpha, "sessionId": e.betaHome, "runId": "run_resend_1"}, "invalid_argument")
	// A bot cannot send a run again through its own chat's tool token.
	e.wantErr(t, "bots.sendRunAgain", map[string]any{"botId": e.beta, "sessionId": e.betaHome, "runId": "run_resend_1", "callerToolToken": "tt_beta"}, "forbidden")
	e.claude(e.betaHome, claudeInit, claudeResult("Checked.", "r1"))
	waitFor(t, "resent run done", func() bool { return !e.session(e.betaHome).AwaitingTurnEnd })
	// The once-ever claim survives an orcad restart (the session record is reloaded).
	replaceSessionManager(t, e.srv)
	e.m = e.srv.agentSessions
	e.wantErr(t, "bots.sendRunAgain", map[string]any{"botId": e.beta, "sessionId": e.betaHome, "runId": "run_resend_1"}, "invalid_argument")
}

func TestBotItemOwnerMarkMergesPrunesAndClears(t *testing.T) {
	e := newMailEnv(t)
	add := e.mustCall(t, "bots.items.add", map[string]any{"title": "Needs a decision", "callerToolToken": "tt_alpha"})
	uid := itemOf(add)["uid"].(string)
	e.mustCall(t, "bots.items.set", map[string]any{"id": "1", "status": "needs-you", "ask": "Which?", "option": []any{"A", "B"}, "callerToolToken": "tt_alpha"})

	// Marks are written on the bot and returned; clearedThrough raises the clear cursor.
	out := e.mustCall(t, "bots.items.owner.mark", map[string]any{
		"botId":          e.alpha,
		"marks":          map[string]any{uid: map[string]any{"seen": 5, "unread": 5}},
		"clearedThrough": "e3",
	})
	if out["clearedThrough"] != "e3" {
		t.Fatalf("clearedThrough: %v", out)
	}
	marks, _ := out["marks"].(map[string]any)
	if m, ok := marks[uid].(map[string]any); !ok || m["seen"] != float64(5) || m["unread"] != float64(5) {
		t.Fatalf("marks written: %v", out)
	}
	// A stale seen never lowers a stored one; clearing drops an unread at or below it.
	out = e.mustCall(t, "bots.items.owner.mark", map[string]any{
		"botId": e.alpha,
		"marks": map[string]any{uid: map[string]any{"seen": 2, "cleared": 6}},
	})
	marks, _ = out["marks"].(map[string]any)
	if m, ok := marks[uid].(map[string]any); !ok || m["seen"] != float64(5) || m["cleared"] != float64(6) {
		t.Fatalf("forward-only merge: %v", out)
	}
	if _, stillUnread := marks[uid].(map[string]any)["unread"]; stillUnread {
		t.Fatalf("unread survived its clear: %v", marks[uid])
	}
	// The bot record holds the marks for the desktop/phone to agree on.
	recBot := e.mustCall(t, "bots.list", nil)["bots"].([]any)
	for _, raw := range recBot {
		b := raw.(map[string]any)
		if b["id"] == e.alpha {
			if _, ok := b["itemActivityMarks"].(map[string]any); !ok {
				t.Fatalf("bot record lacks itemActivityMarks: %v", b)
			}
		}
	}

	// Prune drops a mark whose item is gone, keeping one whose item is still in Needs you.
	out = e.mustCall(t, "bots.items.owner.mark", map[string]any{
		"botId": e.alpha,
		"marks": map[string]any{"ghost": map[string]any{"seen": 1}},
	})
	if marks := out["marks"].(map[string]any); marks["ghost"] == nil {
		t.Fatalf("ghost mark not written: %v", out)
	}
	out = e.mustCall(t, "bots.items.owner.mark", map[string]any{"botId": e.alpha, "marks": map[string]any{}, "prune": []any{"ghost", uid}})
	marks = out["marks"].(map[string]any)
	if _, ok := marks["ghost"]; ok {
		t.Fatalf("gone item's mark was not pruned: %v", marks)
	}
	if _, ok := marks[uid]; !ok {
		t.Fatalf("a current item's mark was pruned: %v", marks)
	}
	if out["pruneUnverified"] != nil {
		t.Fatalf("verified prune said unverified: %v", out)
	}

	// A null mark deletes; clearedThrough never lowers and rejects junk.
	out = e.mustCall(t, "bots.items.owner.mark", map[string]any{"botId": e.alpha, "marks": map[string]any{uid: nil}, "clearedThrough": "e2"})
	if marks := out["marks"].(map[string]any); len(marks) != 0 || out["clearedThrough"] != "e3" {
		t.Fatalf("null delete / lower clear: %v", out)
	}
	e.wantErr(t, "bots.items.owner.mark", map[string]any{"botId": e.alpha, "marks": map[string]any{}, "clearedThrough": "nope"}, "invalid_argument")
	e.wantErr(t, "bots.items.owner.mark", map[string]any{"botId": e.alpha, "marks": map[string]any{}, "callerToolToken": "tt_alpha"}, "forbidden")
}

func TestBotCancelledWaitIsRecordedAndSurfaced(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	// bots.update accepts Orca's host-only cancelledWait and folds it into the never-trimmed list.
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"cancelledWait": map[string]any{"automationId": "auto_a", "at": 100}}})
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"cancelledWait": map[string]any{"automationId": "auto_b", "at": 200}}})
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"cancelledWait": map[string]any{"automationId": "auto_a", "at": 300}}})
	var bot map[string]any
	for _, raw := range e.mustCall(t, "bots.list", nil)["bots"].([]any) {
		if b := raw.(map[string]any); b["id"] == e.alpha {
			bot = b
		}
	}
	cws, _ := bot["cancelledWaits"].([]any)
	if len(cws) != 2 || cws[0].(map[string]any)["automationId"] != "auto_b" || cws[1].(map[string]any)["automationId"] != "auto_a" || cws[1].(map[string]any)["at"] != float64(300) {
		t.Fatalf("cancelled waits dedupe/update: %v", cws)
	}
	// The chat tree and its rows surface them for the wait cards.
	tree := e.mustCall(t, "bots.chatTree", map[string]any{"botId": e.alpha})
	if cw, ok := tree["cancelledWaits"].([]any); !ok || len(cw) != 2 {
		t.Fatalf("chatTree cancelledWaits: %v", tree["cancelledWaits"])
	}
	for _, raw := range tree["chats"].([]any) {
		c := raw.(map[string]any)
		if cw, ok := c["cancelledWaits"].([]any); !ok || len(cw) != 2 {
			t.Fatalf("chat row lacks cancelledWaits: %v", c)
		}
	}
	e.wantErr(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"cancelledWait": map[string]any{"automationId": "", "at": 1}}}, "invalid_argument")

	// Deleting a wait automation that never ran records it as cancelled on its bot.
	by := time.Now().Add(time.Hour)
	created := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Wait for CI", "prompt": "Check CI.",
		"bot":  map[string]any{"botId": e.beta, "runsIn": "chat"},
		"once": map[string]any{"by": by.UnixMilli()},
	})
	autoID := created["automation"].(map[string]any)["id"].(string)
	e.mustAuto(t, "automation.delete", map[string]any{"id": autoID})
	found := false
	for _, raw := range e.mustCall(t, "bots.list", nil)["bots"].([]any) {
		if b := raw.(map[string]any); b["id"] == e.beta {
			cws, _ := b["cancelledWaits"].([]any)
			for _, cw := range cws {
				if cw.(map[string]any)["automationId"] == autoID {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("deleting a waiting wait did not record a cancelled wait on its bot")
	}
	// The records survive an orcad restart: a new session manager loads the same saved state.
	replaceSessionManager(t, e.srv)
	e.m = e.srv.agentSessions
	if tree := e.mustCall(t, "bots.chatTree", map[string]any{"botId": e.alpha}); len(tree["cancelledWaits"].([]any)) != 2 {
		t.Fatalf("cancelled waits lost across restart: %v", tree["cancelledWaits"])
	}
	_ = ctx
}
