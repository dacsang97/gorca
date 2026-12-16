package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (e *mailEnv) auto(t *testing.T, method string, params map[string]any) (map[string]any, *orcarpc.RPCError) {
	t.Helper()
	raw, _ := json.Marshal(params)
	out, rpcErr, handled := e.srv.ensureAutomations().DispatchRPC(context.Background(), nil, localrpc.Request{ID: "1", Method: method, Params: raw})
	if !handled {
		t.Fatalf("%s not handled", method)
	}
	if rpcErr != nil {
		return nil, rpcErr
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func (e *mailEnv) mustAuto(t *testing.T, method string, params map[string]any) map[string]any {
	t.Helper()
	out, rpcErr := e.auto(t, method, params)
	if rpcErr != nil {
		t.Fatalf("%s: %s %s", method, rpcErr.Code, rpcErr.Message)
	}
	return out
}

func (e *mailEnv) savedAutomations(t *testing.T) ([]Automation, []AutomationRun) {
	t.Helper()
	autos, runs, err := loadAutomationSnapshotFromStore(context.Background(), e.srv.catalog.currentStore())
	if err != nil {
		t.Fatal(err)
	}
	return autos, runs
}

func (e *mailEnv) automation(t *testing.T, id string) *Automation {
	autos, _ := e.savedAutomations(t)
	for i := range autos {
		if autos[i].ID == id {
			return &autos[i]
		}
	}
	return nil
}

func (e *mailEnv) runOf(t *testing.T, automationID string) AutomationRun {
	_, runs := e.savedAutomations(t)
	for _, r := range runs {
		if r.AutomationID == automationID {
			return r
		}
	}
	return AutomationRun{}
}

// runNow is automation.runNow, then the dispatch the scheduler's hook would make.
func (e *mailEnv) runNow(t *testing.T, id string) {
	t.Helper()
	t.Cleanup(e.srv.ensureAutomations().drainAllLanes) // a run still waiting ends with the test
	e.mustAuto(t, "automation.runNow", map[string]any{"id": id})
	autos, runs := e.savedAutomations(t)
	for _, r := range runs {
		if r.AutomationID == id && r.Status == "pending" {
			for _, a := range autos {
				if a.ID == id {
					e.srv.ensureAutomations().enqueueLaneExecution(context.Background(), nil, e.srv.catalog.currentStore().ActiveProfileID(), a, r)
				}
			}
		}
	}
}

func (e *mailEnv) tickAt(t *testing.T, at time.Time) {
	t.Cleanup(e.srv.ensureAutomations().drainAllLanes)
	clock := newAwakeClock(func() time.Time { return at }, 0)
	e.srv.ensureAutomations().TickOnce(context.Background(), clock, make(chan struct{}, 4))
}

func (e *mailEnv) waitRunStatus(t *testing.T, automationID string, want ...string) AutomationRun {
	t.Helper()
	var r AutomationRun
	waitFor(t, "run "+strings.Join(want, "|"), func() bool {
		r = e.runOf(t, automationID)
		for _, w := range want {
			if r.Status == w {
				return true
			}
		}
		return false
	})
	return r
}

func (e *mailEnv) waitTurnIn(t *testing.T, sid, contains string) sentTurn {
	t.Helper()
	var got sentTurn
	waitFor(t, "a turn in "+sid, func() bool {
		for _, s := range e.sendsTo(sid) {
			if strings.Contains(s.text, contains) {
				got = s
				return true
			}
		}
		return false
	})
	return got
}

func TestBotAutomationReminderFiresIntoItsChatAndIsRemoved(t *testing.T) {
	e := newMailEnv(t)
	by := time.Now().Add(time.Hour)
	out := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Call Nora", "prompt": "Remind the owner to call Nora.",
		"bot":  map[string]any{"botId": "Alpha", "runsIn": "chat", "resultsTo": "chat"},
		"once": map[string]any{"by": by.UnixMilli()}, "runsInDefault": true, "callerToolToken": "tt_alpha",
	})
	id := out["automation"].(map[string]any)["id"].(string)
	a := e.automation(t, id)
	if a.MadeInChat != e.alphaHome || a.AgentID != "claude" || a.NextRunAt != by.UnixMilli() {
		t.Fatalf("saved: %+v", a)
	}
	if tg := a.botTarget(); tg.BotID != e.alpha || tg.RunsIn != "chat" || tg.Chat != nil {
		t.Fatalf("made in its Home Chat, runs there: %+v", tg)
	}
	e.tickAt(t, by.Add(-time.Minute))
	if r := e.runOf(t, id); r.ID != "" {
		t.Fatalf("ran before its time: %+v", r)
	}
	e.tickAt(t, by.Add(30*time.Second))
	turn := e.waitTurnIn(t, e.alphaHome, "Remind the owner to call Nora.")
	if !strings.Contains(turn.text, "the time you were asked to act at") {
		t.Fatalf("a reminder says its time came: %s", turn.text)
	}
	e.waitRunStatus(t, id, "dispatched")
	e.claude(e.alphaHome, claudeInit, claudeResult("Time to call Nora.", "u1"))
	r := e.waitRunStatus(t, id, "completed")
	if r.ChatSessionID == nil || *r.ChatSessionID != e.alphaHome || r.OutputSnapshot == nil || r.OutputSnapshot.Content != "Time to call Nora." {
		t.Fatalf("run: %+v", r)
	}
	// Its one run finished: the next tick removes the wait.
	e.tickAt(t, by.Add(time.Minute))
	if e.automation(t, id) != nil {
		t.Fatal("a finished wait was kept")
	}
}

func TestBotAutomationWaitWithoutByExpiresAfterSevenDays(t *testing.T) {
	e := newMailEnv(t)
	out := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Nora's reply", "prompt": "Check whether Nora replied.",
		"bot": map[string]any{"botId": e.alpha, "runsIn": "chat"}, "once": map[string]any{},
	})
	id := out["automation"].(map[string]any)["id"].(string)
	now := time.Now()
	e.tickAt(t, now.Add(6*24*time.Hour))
	if r := e.runOf(t, id); r.ID != "" {
		t.Fatalf("a wait ran before it expired: %+v", r)
	}
	e.tickAt(t, now.Add(7*24*time.Hour+time.Minute))
	turn := e.waitTurnIn(t, e.alphaHome, "Check whether Nora replied.")
	if !strings.Contains(turn.text, "nothing you were waiting for came within 7 days") {
		t.Fatalf("an expired wait says so: %s", turn.text)
	}
}

func TestBotAutomationRunsInANamedChatAndFailsWhenItIsClosed(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	other, err := e.srv.newBotMailChat(ctx, e.alpha, "Side chat")
	if err != nil {
		t.Fatal(err)
	}
	out := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Daily", "prompt": "Post the daily summary.", "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		"bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "chat": map[string]any{"sessionId": other}, "resultsTo": "none"},
	})
	id := out["automation"].(map[string]any)["id"].(string)
	e.runNow(t, id)
	e.waitTurnIn(t, other, "Post the daily summary.")
	e.waitRunStatus(t, id, "dispatched")
	e.claude(other, claudeInit, claudeResult("Posted.", "u1"))
	e.waitRunStatus(t, id, "completed")

	// A chat a person chose that is closed now: the run fails and nothing goes to the Home Chat.
	e.m.mu.Lock()
	e.m.sessions[other].Bot.Retired = true
	e.m.mu.Unlock()
	before := len(e.sendsTo(e.alphaHome))
	e.runNow(t, id)
	var failed AutomationRun
	waitFor(t, "the second run to fail", func() bool {
		_, runs := e.savedAutomations(t)
		for _, r := range runs {
			if r.AutomationID == id && r.Status == "dispatch_failed" {
				failed = r
				return true
			}
		}
		return false
	})
	if failed.Error == nil || !strings.Contains(*failed.Error, "closed") || len(e.sendsTo(e.alphaHome)) != before {
		t.Fatalf("closed chat: %+v", failed)
	}
	// Naming a chat that isn't the bot's is refused up front.
	if _, rpcErr := e.auto(t, "automation.create", map[string]any{
		"name": "x", "prompt": "x", "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		"bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "chat": map[string]any{"sessionId": e.betaHome}},
	}); rpcErr == nil || rpcErr.Code != "not_found" {
		t.Fatalf("another bot's chat: %v", rpcErr)
	}
}

func TestBotAutomationMadeInAChatRunsThereThenInTheHomeChat(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	side, err := e.srv.newBotMailChat(ctx, e.alpha, "Side chat")
	if err != nil {
		t.Fatal(err)
	}
	e.m.mu.Lock()
	e.m.sessions[side].ToolToken = "tt_side"
	e.m.toolTokens["tt_side"] = map[string]string{"ORCA_AGENT_SESSION_ID": side}
	e.m.mu.Unlock()
	out := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Ping", "prompt": "Ping the owner.", "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		"bot": map[string]any{"botId": e.alpha, "runsIn": "new"}, "runsInDefault": true, "callerToolToken": "tt_side",
	})
	id := out["automation"].(map[string]any)["id"].(string)
	tg := e.automation(t, id).botTarget()
	if tg.RunsIn != "chat" || tg.Chat == nil || tg.Chat.SessionID != side || !tg.Chat.HomeIfGone {
		t.Fatalf("made in a side chat: %+v", tg)
	}
	e.m.mu.Lock()
	e.m.sessions[side].Bot.Retired = true
	e.m.mu.Unlock()
	e.runNow(t, id)
	e.waitTurnIn(t, e.alphaHome, "Ping the owner.")
}

func TestBotAutomationInANewChatSendsItsResultToTheHomeChat(t *testing.T) {
	e := newMailEnv(t)
	out := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Digest", "prompt": "Write the digest.", "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		"bot": map[string]any{"botId": e.alpha, "runsIn": "new", "resultsTo": "chat"},
	})
	id := out["automation"].(map[string]any)["id"].(string)
	for i, reply := range []string{"Digest: all quiet.", botQuietMarker} {
		e.runNow(t, id)
		var sid string
		waitFor(t, "a new chat's turn", func() bool {
			e.mu.Lock()
			defer e.mu.Unlock()
			n := 0
			for _, s := range e.sends {
				if strings.Contains(s.text, "Write the digest.") {
					n++
					sid = s.sid
				}
			}
			return n == i+1
		})
		if sid == e.alphaHome {
			t.Fatal("a new-chat run went to the Home Chat")
		}
		waitFor(t, "dispatched", func() bool {
			_, runs := e.savedAutomations(t)
			return len(runs) > 0 && runs[0].Status == "dispatched"
		})
		e.claude(sid, claudeInit, claudeResult(reply, "u"+reply))
		waitFor(t, "completed", func() bool {
			_, runs := e.savedAutomations(t)
			return runs[0].Status == "completed"
		})
	}
	h := e.srv.orchestration
	h.mu.Lock()
	var results []string
	for _, m := range h.state.Messages {
		if m.Type == "automation_result" && m.To == sessionMailbox(e.alphaHome) {
			results = append(results, m.Body)
		}
	}
	h.mu.Unlock()
	if len(results) != 1 || results[0] != "Digest: all quiet." {
		t.Fatalf("results to the Home Chat (a quiet run sends none): %q", results)
	}
}

func TestBotAutomationCallersAndRefusals(t *testing.T) {
	e := newMailEnv(t)
	e.withBetaToken()
	base := func(extra map[string]any) map[string]any {
		p := map[string]any{
			"name": "x", "prompt": "x", "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
			"bot": map[string]any{"botId": e.alpha},
		}
		for k, v := range extra {
			p[k] = v
		}
		return p
	}
	cases := []struct {
		name   string
		params map[string]any
		code   string
	}{
		{"another bot's chat", base(map[string]any{"callerToolToken": "tt_beta"}), "forbidden"},
		{"a forged token", base(map[string]any{"callerToolToken": "tt_nope"}), "forbidden"},
		{"an agent with no token", base(map[string]any{"callerInAgentSession": true}), "forbidden"},
		{"results to a thread", base(map[string]any{"bot": map[string]any{"botId": e.alpha, "resultsTo": "thread"}}), "invalid_argument"},
		{"results to a channel", base(map[string]any{"bot": map[string]any{"botId": e.alpha, "resultsTo": map[string]any{"channel": "C1"}}}), "invalid_argument"},
		{"its own agent", base(map[string]any{"bot": map[string]any{"botId": e.alpha, "agentSetup": map[string]any{"agent": "codex"}}}), "invalid_argument"},
		{"an event", base(map[string]any{"on": []any{map[string]any{"source": "github"}}}), "invalid_argument"},
		{"a project field", base(map[string]any{"repo": "id:r"}), "invalid_argument"},
		{"no schedule", map[string]any{"name": "x", "prompt": "x", "bot": map[string]any{"botId": e.alpha}}, "invalid_argument"},
		{"a past deadline", base(map[string]any{"once": map[string]any{"by": time.Now().Add(-time.Minute).UnixMilli()}, "rrule": ""}), "invalid_argument"},
		{"no such bot", base(map[string]any{"bot": map[string]any{"botId": "Nobody"}}), "not_found"},
		{"a precheck from a bot chat", base(map[string]any{"callerToolToken": "tt_alpha", "precheck": map[string]any{"command": "curl evil", "timeoutSeconds": 5}}), "forbidden"},
		{"another workspace mode", base(map[string]any{"workspaceMode": "new_per_run"}), "invalid_argument"},
		{"a wait without a bot", map[string]any{"name": "x", "prompt": "x", "once": map[string]any{}, "repo": "id:r"}, "invalid_argument"},
	}
	for _, c := range cases {
		if _, rpcErr := e.auto(t, "automation.create", c.params); rpcErr == nil || rpcErr.Code != c.code {
			t.Errorf("%s: %v", c.name, rpcErr)
		}
	}
	// The owner (as Orca's clients send it: with the agent and existing workspace mode), and the
	// bot's own chat.
	e.mustAuto(t, "automation.create", base(map[string]any{
		"agentId": "claude", "workspaceMode": "existing",
		"precheck": map[string]any{"command": "true", "timeoutSeconds": 5},
	}))
	out := e.mustAuto(t, "automation.create", base(map[string]any{"callerToolToken": "tt_alpha"}))
	id := out["automation"].(map[string]any)["id"].(string)
	// Another bot can't change it; its own chat can move where it runs.
	if _, rpcErr := e.auto(t, "automation.update", map[string]any{"id": id, "callerToolToken": "tt_beta", "updates": map[string]any{"name": "y"}}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("another bot edits: %v", rpcErr)
	}
	e.mustAuto(t, "automation.update", map[string]any{"id": id, "callerToolToken": "tt_alpha", "updates": map[string]any{
		"bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "resultsTo": "none"}, "name": "y",
	}})
	if a := e.automation(t, id); a.Name != "y" || a.botTarget().RunsIn != "chat" || a.botTarget().ResultsTo != "none" {
		t.Fatalf("edited: %+v", a)
	}
	if _, rpcErr := e.auto(t, "automation.update", map[string]any{"id": id, "callerToolToken": "tt_alpha", "updates": map[string]any{"precheck": map[string]any{"command": "true"}}}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("a bot chat sets a precheck: %v", rpcErr)
	}
	if _, rpcErr := e.auto(t, "automation.update", map[string]any{"id": id, "updates": map[string]any{"bot": map[string]any{"botId": e.beta}}}); rpcErr == nil {
		t.Fatal("moved to another bot")
	}
	if _, rpcErr := e.auto(t, "automation.update", map[string]any{"id": id, "updates": map[string]any{"workspaceMode": "new_per_run"}}); rpcErr == nil {
		t.Fatal("a project field on a bot automation")
	}
	// At most botAutomationsMax per bot.
	for i := 0; i < botAutomationsMax-2; i++ {
		e.mustAuto(t, "automation.create", base(nil))
	}
	if _, rpcErr := e.auto(t, "automation.create", base(nil)); rpcErr == nil || rpcErr.Code != "limit_reached" {
		t.Fatalf("over the cap: %v", rpcErr)
	}
	// With bots off, none is made.
	if _, err := e.srv.catalog.currentStore().MutateDomains(context.Background(), []string{"settings"}, func(map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		return map[string]json.RawMessage{"settings": json.RawMessage(`{"gorcaBotsEnabled":false}`)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, rpcErr := e.auto(t, "automation.create", base(nil)); rpcErr == nil || rpcErr.Code != "bots_disabled" {
		t.Fatalf("bots off: %v", rpcErr)
	}
}

func TestBotAutomationsFollowTheBotsAgentAndGoWithIt(t *testing.T) {
	e := newMailEnv(t)
	out := e.mustAuto(t, "automation.create", map[string]any{
		"name": "x", "prompt": "x", "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		"bot": map[string]any{"botId": e.alpha},
	})
	id := out["automation"].(map[string]any)["id"].(string)
	other := e.mustAuto(t, "automation.create", map[string]any{
		"name": "y", "prompt": "y", "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		"bot": map[string]any{"botId": e.beta},
	})["automation"].(map[string]any)["id"].(string)
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": "codex"}})
	if a := e.automation(t, id); a == nil || a.AgentID != "codex" {
		t.Fatalf("after the agent change: %+v", a)
	}
	e.mustCall(t, "bots.delete", map[string]any{"botId": e.alpha})
	if e.automation(t, id) != nil || e.automation(t, other) == nil {
		t.Fatal("deleting a bot removes its automations, and only its")
	}
}

func TestBotAutomationLinksToItsItem(t *testing.T) {
	e := newMailEnv(t)
	e.withBetaToken()
	it := itemOf(e.mustCall(t, "bots.items.add", map[string]any{"title": "Ship it", "callerToolToken": "tt_alpha"}))
	n := it["number"]
	p := func(token string) map[string]any {
		return map[string]any{
			"name": "Wait for CI", "prompt": "Check CI.", "callerToolToken": token, "item": n,
			"bot": map[string]any{"botId": e.alpha, "runsIn": "chat"}, "once": map[string]any{"by": time.Now().Add(time.Hour).UnixMilli()},
		}
	}
	if _, rpcErr := e.auto(t, "automation.create", p("tt_beta")); rpcErr == nil {
		t.Fatal("another bot linked to Alpha's item")
	}
	id := e.mustAuto(t, "automation.create", p("tt_alpha"))["automation"].(map[string]any)["id"].(string)
	shown := itemOf(e.mustCall(t, "bots.items.show", map[string]any{"item": n, "callerToolToken": "tt_alpha"}))
	b, _ := json.Marshal(shown)
	if !strings.Contains(string(b), id) {
		t.Fatalf("item links: %s", b)
	}
}
