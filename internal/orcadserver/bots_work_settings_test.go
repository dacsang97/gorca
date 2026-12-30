package orcadserver

import (
	"context"
	"testing"
)

func TestBotWorkDefaultsAndOverrides(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Scout", "agent": "codex"})["bot"].(map[string]any)["id"].(string)
	list := e.mustCall(t, "bots.list", nil)
	if list["botCodeWork"] != "workers" || list["botQuestions"] != "needs-you" || string(mustJSON(list["botWorkIntro"])) != "[]" {
		t.Fatalf("fresh defaults: %v", list)
	}
	e.mustCall(t, "bots.set", map[string]any{"allBots": true, "codeWork": "self", "questions": "chat"})
	b := botByID(t, e, id)
	if b["codeWork"] != nil || b["questions"] != nil || b["effectiveCodeWork"] != "self" || b["effectiveQuestions"] != "chat" {
		t.Fatalf("inherited: %v", b)
	}
	e.mustCall(t, "bots.set", map[string]any{"bot": "Scout", "codeWork": "workers", "questions": "needs-you"})
	e.mustCall(t, "bots.set", map[string]any{"allBots": true, "questions": "chat"})
	b = botByID(t, e, id)
	if b["codeWork"] != "workers" || b["questions"] != "needs-you" || b["effectiveCodeWork"] != "workers" || b["effectiveQuestions"] != "needs-you" {
		t.Fatalf("pinned: %v", b)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"codeWork": "default"}})
	b = botByID(t, e, id)
	if code, q := e.srv.botWorkChoices(b); b["codeWork"] != nil || code != "self" || q != "needs-you" {
		t.Fatalf("partial reset: %v, %s/%s", b, code, q)
	}
	e.mustCall(t, "bots.set", map[string]any{"botId": id, "questions": "default"})
	if _, err := e.srv.dispatch(context.Background(), nil, reqOf("settings.update", mustJSON(map[string]any{"botCodeWork": "workers"}))); err != nil {
		t.Fatal(err)
	}
	b = botByID(t, e, id)
	if b["questions"] != nil || b["effectiveCodeWork"] != "workers" || b["effectiveQuestions"] != "chat" {
		t.Fatalf("reset: %v", b)
	}
}

func TestBotWorkOwnerAndValidation(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Scout", "agent": "codex"})["bot"].(map[string]any)["id"].(string)
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "callerInAgentSession": true, "updates": map[string]any{"codeWork": "self"}}, "forbidden")
	e.wantErr(t, "bots.set", map[string]any{"botId": id, "botToken": "agent", "questions": "chat"}, "forbidden")
	e.wantErr(t, "bots.set", map[string]any{"allBots": true, "callerToolToken": "agent", "questions": "chat"}, "forbidden")
	e.wantErr(t, "bots.set", map[string]any{"allBots": true, "questions": "default"}, "invalid_argument")
	e.wantErr(t, "bots.set", map[string]any{"allBots": true, "botId": id, "questions": "chat"}, "invalid_argument")
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"codeWork": "self", "questions": false}}, "invalid_argument")
	for _, tc := range []struct {
		patch string
		code  string
	}{
		{`{"botCodeWork":"self","callerInAgentSession":true}`, "forbidden"},
		{`{"botWorkIntro":[],"callerToolToken":"agent"}`, "forbidden"},
		{`{"botQuestions":"chat","botCodeWork":"other"}`, "invalid_argument"},
		{`{"botWorkIntro":["other"]}`, "invalid_argument"},
	} {
		if _, err := e.srv.dispatch(context.Background(), nil, reqOf("settings.update", []byte(tc.patch))); err == nil || err.Code != tc.code {
			t.Fatalf("%s: %v", tc.patch, err)
		}
	}
	if b := botByID(t, e, id); b["effectiveCodeWork"] != "workers" || b["effectiveQuestions"] != "needs-you" {
		t.Fatalf("rejected changes persisted: %v", b)
	}
}

func TestBotWorkOnlyInOwnersLiveTurn(t *testing.T) {
	e := newMailEnv(t)
	ctx := withOwnerMessage(context.Background())
	p := e.srv.botPrefaceForSession(ctx, e.m, e.alphaHome)
	e.m.mu.Lock()
	rec := e.m.sessions[e.alphaHome]
	rec.ActiveTurnID, rec.AwaitingTurnEnd = "owner", true
	p.applyLocked(rec, "owner", false)
	e.m.mu.Unlock()
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Deploy", "callerToolToken": "tt_alpha"})
	out := e.mustCall(t, "bots.items.set", map[string]any{"id": "1", "ask": "Where?", "comment": "Region", "callerToolToken": "tt_alpha"})
	if out["intro"] == nil {
		t.Fatal(out)
	}
	receipt := map[string]any{}
	e.srv.addBotWorkTip(ctx, e.alphaHome, "codeWork", receipt)
	if receipt["intro"] != nil {
		t.Fatal("two introductions in one turn")
	}
	change := map[string]any{"callerToolToken": "tt_alpha", "questions": "chat"}
	e.mustCall(t, "bots.set", change)
	e.wantErr(t, "bots.set", map[string]any{"botId": e.beta, "callerToolToken": "tt_alpha", "questions": "chat"}, "forbidden")
	e.m.mu.Lock()
	rec.ActiveTurnID = "automation"
	e.m.mu.Unlock()
	e.wantErr(t, "bots.set", change, "forbidden")
}

func TestBotWorkIntroHistoryAndDismissal(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Scout", "agent": "codex"})["bot"].(map[string]any)["id"]
	db, err := e.srv.botItemsDB()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO bot_work(dispatch_id,bot_id,chat_id,status,created_at) VALUES('old',?,'chat','closed',1)`, id); err != nil {
		t.Fatal(err)
	}
	if got := e.mustCall(t, "bots.list", nil)["botWorkIntro"]; got != "card" {
		t.Fatalf("returning user: %v", got)
	}
	if _, rpcErr := e.srv.dispatch(context.Background(), nil, reqOf("settings.update", []byte(`{"botWorkIntro":["codeWork"]}`))); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if got := e.mustCall(t, "bots.list", nil)["botWorkIntro"]; string(mustJSON(got)) != `["codeWork"]` {
		t.Fatalf("dismissal: %v", got)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"questions": "chat"}})
	if got := e.mustCall(t, "bots.list", nil)["botWorkIntro"]; string(mustJSON(got)) != `["codeWork","questions"]` {
		t.Fatalf("chosen topics: %v", got)
	}
}
