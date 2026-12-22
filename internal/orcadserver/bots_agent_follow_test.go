package orcadserver

import (
	"context"
	"testing"
)

// stale leaves a chat as one brought over or made before the bot's agent changed: another agent,
// its model, and a wider permission than the bot's.
func (e *mailEnv) stale(sid, agent, model, mode string) {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	rec := e.m.sessions[sid]
	rec.Agent, rec.Bot.AgentFollowed = agent, ""
	rec.Options = map[string]string{"model": model, "effort": "medium", "permissionMode": mode}
}

func TestStaleMemberSessionRunsOnTheBotsAgent(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	g := e.group(t, "Crew", e.alpha)
	sid := memberSession(g, e.alpha)
	agent := e.session(sid).Agent
	other := "codex"
	if agent == other {
		other = "claude"
	}
	// The Home Chat holds the bot's choice of model on its agent.
	e.m.mu.Lock()
	setSessionOption(e.m.sessions[e.alphaHome], "model", "house-model")
	setSessionOption(e.m.sessions[e.alphaHome], "effort", "high")
	e.m.mu.Unlock()
	e.stale(sid, other, "foreign-model", "full-access")

	e.post(t, g, "status, please")
	turn := e.waitTurnIn(t, sid, "status, please")
	rec := e.session(sid)
	if turn.agent != agent || rec.Agent != agent {
		t.Fatalf("turn ran on %q, chat on %q, want %q", turn.agent, rec.Agent, agent)
	}
	if rec.Options["model"] != "house-model" || rec.Options["effort"] != "high" {
		t.Errorf("model carried over: %v", rec.Options)
	}
	if rec.Options["permissionMode"] != "default" || turn.perm == "full-access" {
		t.Errorf("permission widened: chat %q, turn %q", rec.Options["permissionMode"], turn.perm)
	}
}

func TestChangingABotsAgentMovesItsHomeSideAndGroupChats(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	g := e.group(t, "Crew", e.alpha)
	member := memberSession(g, e.alpha)
	e.srv.botsMu.Lock()
	b, err := e.srv.botForChatLocked(context.Background(), e.alpha)
	if err != nil {
		t.Fatal(err)
	}
	side, err := e.srv.createBotChatLocked(context.Background(), b, false, "", "Side")
	e.srv.botsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	to := "codex"
	if e.session(member).Agent == to {
		to = "claude"
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": to}})
	for name, sid := range map[string]string{"home": e.alphaHome, "side": side, "member": member} {
		waitFor(t, name+" chat on "+to, func() bool { return e.session(sid).Agent == to })
	}

	// The owner's own pick in a chat stands until the bot's agent changes again.
	from := e.session(e.betaHome).Agent
	e.m.mu.Lock()
	rec := e.m.sessions[side]
	rec.Agent, rec.Bot.AgentFollowed = from, to
	e.m.mu.Unlock()
	e.srv.followBotChats(context.Background(), e.alpha)
	if got := e.session(side).Agent; got != from {
		t.Errorf("the picked chat moved to %q", got)
	}
}

func TestBotChatDoesNotMoveDuringATurn(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	before := e.session(e.alphaHome).Agent
	to := "codex"
	if before == to {
		to = "claude"
	}
	e.send(t, context.Background(), e.alphaHome, "work on it")
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": to}})
	e.srv.followBotChats(context.Background(), e.alpha)
	if got := e.session(e.alphaHome).Agent; got != before {
		t.Fatalf("moved to %q with a turn running", got)
	}
}
