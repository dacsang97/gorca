package orcadserver

import (
	"context"
	"strings"
	"testing"
)

// kickoffEnv is a bot chat env whose server runs background work, as a started server does.
func kickoffEnv(t *testing.T) *botChatEnv {
	t.Helper()
	e := newBotChatEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.srv.runCtx = ctx
	return e
}

func (e *botChatEnv) sendCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.sends)
}

func (e *botChatEnv) homeChat(t *testing.T, botID string) string {
	t.Helper()
	sid := ""
	waitFor(t, "the new bot's home chat", func() bool {
		for _, raw := range e.mustCall(t, "bots.list", nil)["bots"].([]any) {
			if b := raw.(map[string]any); b["id"] == botID {
				sid, _ = b["chatSessionId"].(string)
			}
		}
		return sid != "" && e.sendCount() > 0
	})
	return sid
}

func TestNewBotSpeaksFirst(t *testing.T) {
	e := kickoffEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Scout"})["bot"].(map[string]any)
	id := bot["id"].(string)
	sid := e.homeChat(t, id)

	// Orca's kickoff reaches the agent as Orca's own words, after the first-run rules, never
	// fenced as the owner's.
	first := e.lastSend(t)
	if !strings.Contains(first.text, "## First run") || !strings.HasSuffix(first.text, botCreatedKickoff) || strings.Contains(first.text, botPersonLabel) {
		t.Fatalf("kickoff turn: %q", first.text)
	}
	rec := e.session(sid)
	if rec.Items[0].Kind != rowUser || rec.Items[0].Origin != botCreatedOrigin {
		t.Fatalf("kickoff row: %+v", rec.Items[0])
	}
	if body := journalWireBody(&rec, rec.Items[0], false); body["origin"] != botCreatedOrigin {
		t.Fatalf("kickoff wire body: %v", body)
	}
	if got := botLastAsk(&rec); got != botCreatedStatusLabel {
		t.Fatalf("kickoff shown as the owner's ask: %q", got)
	}
	turn := rec.ActiveTurnID
	e.claude(sid, claudeInit, claudeResult("Hi! What should I start on?", "u1"))
	if got := e.waitOutcome(t, sid, turn); got != "answered" {
		t.Fatalf("greeting turn: %s", got)
	}
	waitFor(t, "the greeting turn to settle", func() bool { return !e.session(sid).AwaitingTurnEnd })

	// The greeting leaves the bot in first run: its owner's first message still carries the rules,
	// and only that turn ends it. A bot that spoke gets no second kickoff.
	if got := e.mustCall(t, "bots.kickoff.retry", map[string]any{"botId": id}); got["retried"] != false {
		t.Fatalf("retried a kickoff the bot answered: %v", got)
	}
	e.send(t, context.Background(), sid, "Keep my PRs moving")
	owner := e.lastSend(t)
	if !strings.Contains(owner.text, "## First run") || !strings.HasSuffix(owner.text, botPersonLabel+"\n```\nKeep my PRs moving\n```") {
		t.Fatalf("owner's first turn: %q", owner.text)
	}
	e.claude(sid, claudeResult("On it.", "u2"))
	waitFor(t, "first run over", func() bool {
		bots, err := e.srv.readBots(context.Background())
		if err != nil {
			return false
		}
		_, b := findBot(bots, id)
		first, _ := b["firstRun"].(bool)
		return !first
	})
}

func TestSilentKickoffIsRetried(t *testing.T) {
	e := kickoffEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Quiet"})["bot"].(map[string]any)
	id := bot["id"].(string)
	sid := e.homeChat(t, id)
	if e.srv.agentSessions.kickoffNeedsRetry(sid, true) {
		t.Fatal("a kickoff still running needs no retry")
	}
	// The first turn fails before the bot says a word.
	turn := e.session(sid).ActiveTurnID
	e.claude(sid, claudeInit, `{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"prov-1","uuid":"u1"}`)
	e.waitOutcome(t, sid, turn)
	waitFor(t, "the failed turn to settle", func() bool { return !e.session(sid).AwaitingTurnEnd })

	// Opening the chat resends it once; after that only the owner's Try again does.
	e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})
	waitFor(t, "the retry on open", func() bool { return e.sendCount() == 2 })
	turn = e.session(sid).ActiveTurnID
	e.claude(sid, `{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"prov-1","uuid":"u2"}`)
	e.waitOutcome(t, sid, turn)
	waitFor(t, "the second failed turn to settle", func() bool { return !e.session(sid).AwaitingTurnEnd })
	if e.srv.agentSessions.kickoffNeedsRetry(sid, false) {
		t.Fatal("Orca resent the kickoff by itself twice")
	}
	if got := e.mustCall(t, "bots.kickoff.retry", map[string]any{"botId": id}); got["retried"] != true {
		t.Fatalf("Try again: %v", got)
	}
	if n := e.sendCount(); n != 3 {
		t.Fatalf("sends after Try again: %d", n)
	}
}
