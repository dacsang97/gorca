package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

// replyOf is the id of the turn's top-level reply in a chat.
func replyOf(t *testing.T, e *botChatEnv, sid, turn string) string {
	t.Helper()
	for _, it := range e.session(sid).Items {
		if it.Kind == rowAssistant && it.TurnID == turn && it.ParentID == "" {
			return it.ID
		}
	}
	t.Fatalf("no reply in turn %s", turn)
	return ""
}

func (e *botChatEnv) fork(t *testing.T, dest, op, source, item, epoch string) (map[string]any, string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{
		"envelope":  map[string]any{"sessionId": dest, "clientOperationId": op},
		"sessionId": dest,
		"forkFrom":  map[string]any{"sessionId": source, "throughItemId": item, "epoch": epoch},
	})
	out, rpcErr, _ := e.m.dispatch(context.Background(), nil, localrpc.Request{Method: "agentSession.create", Params: raw})
	if rpcErr != nil {
		t.Fatalf("fork: %+v", rpcErr)
	}
	m := asMap(out)
	if m["ok"] != true {
		ref, _ := m["refusal"].(map[string]any)
		code, _ := ref["code"].(string)
		return m, code
	}
	return m, ""
}

func TestBotForkCopiesThroughTheChosenTurn(t *testing.T) {
	e := newBotChatEnv(t)
	ctx := context.Background()
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Forker"})["bot"].(map[string]any)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": bot["id"]})["sessionId"].(string)
	first := e.send(t, ctx, home, "the password hint is teal")
	e.claude(home, claudeInit, claudeResult("Noted: teal.", "u1"))
	e.waitOutcome(t, home, first)
	second := e.send(t, ctx, home, "now it is crimson")
	e.claude(home, claudeResult("Noted: crimson.", "u2"))
	e.waitOutcome(t, home, second)
	src := e.session(home)
	reply := replyOf(t, e, home, first)

	out, code := e.fork(t, "sess_forkchild1", "op_fork1", home, reply, src.Epoch)
	if code != "" {
		t.Fatalf("refused: %s %v", code, out)
	}
	child := e.session("sess_forkchild1")
	if child.Bot == nil || child.Bot.BotID != src.Bot.BotID || child.Bot.Home || child.ProviderSessionID != "" || child.WorktreeID != src.WorktreeID || child.Agent != src.Agent {
		t.Fatalf("child: %+v bot %+v", child, child.Bot)
	}
	if child.ForkedFrom == nil || child.ForkedFrom.SessionID != home || child.ForkedFrom.ThroughItemID != reply {
		t.Fatalf("forkedFrom: %+v", child.ForkedFrom)
	}
	var texts []string
	for _, it := range child.Items {
		texts = append(texts, it.Text)
		if it.TurnID == second {
			t.Fatalf("the later turn came over: %+v", it)
		}
	}
	if !strings.Contains(strings.Join(texts, "\n"), "Noted: teal.") || !strings.Contains(texts[len(texts)-1], "Forked from") {
		t.Fatalf("child rows: %q", texts)
	}
	// The source and the Home chat are left as they were.
	if after := e.session(home); len(after.Items) != len(src.Items) || after.Epoch != src.Epoch {
		t.Fatal("the source changed")
	}
	if got := e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any)["chatSessionId"]; got != home {
		t.Fatalf("Home chat moved to %v", got)
	}

	// Its first turn carries the copied conversation once, and the bot's current rules once.
	e.send(t, ctx, "sess_forkchild1", "what is the hint?")
	sent := e.lastSend(t).text
	if !strings.Contains(sent, forkPreamble) || !strings.Contains(sent, "teal") || strings.Contains(sent, "crimson") || strings.Count(sent, forkPreamble) != 1 {
		t.Fatalf("first turn: %q", sent)
	}
	if !strings.Contains(sent, "## Who you are") {
		t.Fatalf("the bot's rules did not reach the fork: %q", sent)
	}

	// A retry of the same fork answers the same chat; the same operation for another reply is refused.
	again, code := e.fork(t, "sess_forkchild1", "op_fork1", home, reply, src.Epoch)
	if code != "" || again["value"].(map[string]any)["sessionId"] != "sess_forkchild1" || again["replayed"] != true {
		t.Fatalf("retry: %s %v", code, again)
	}
	if _, code := e.fork(t, "sess_forkchild1", "op_fork1", home, replyOf(t, e, home, second), src.Epoch); code != "agent_session_operation_conflict" {
		t.Fatalf("same operation, other reply: %q", code)
	}
	if _, code := e.fork(t, "sess_forkchild1", "op_fork2", home, reply, src.Epoch); code != "agent_session_conflict" {
		t.Fatalf("taken id: %q", code)
	}
	// A retry whose answer was lost still replays after the source is gone.
	e.m.mu.Lock()
	delete(e.m.sessions, home)
	e.m.mu.Unlock()
	if again, code := e.fork(t, "sess_forkchild1", "op_fork1", home, reply, src.Epoch); code != "" || again["replayed"] != true {
		t.Fatalf("retry after the source went: %s %v", code, again)
	}
}

func TestBotForkRefusals(t *testing.T) {
	e := newBotChatEnv(t)
	ctx := context.Background()
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Careful"})["bot"].(map[string]any)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": bot["id"]})["sessionId"].(string)
	turn := e.send(t, ctx, home, "hello")
	e.claude(home, claudeInit, claudeResult("Hi.", "u1"))
	e.waitOutcome(t, home, turn)
	src := e.session(home)
	reply := replyOf(t, e, home, turn)

	if _, code := e.fork(t, "sess_f1", "op_1", home, reply, "ep_old"); code != "agent_session_checkpoint_stale" {
		t.Fatalf("stale epoch: %q", code)
	}
	if _, code := e.fork(t, home, "op_2", home, reply, src.Epoch); code != "agent_session_conflict" {
		t.Fatalf("into itself: %q", code)
	}
	var userRow string
	for _, it := range src.Items {
		if it.Kind == rowUser {
			userRow = it.ID
		}
	}
	if _, code := e.fork(t, "sess_f3", "op_3", home, userRow, src.Epoch); code != "agent_session_checkpoint_stale" {
		t.Fatalf("a user row: %q", code)
	}
	// Words a bot posted with its reply tool are not its turn's answer.
	e.m.mu.Lock()
	for _, it := range e.m.sessions[home].Items {
		if it.ID == reply {
			it.BotReply = true
		}
	}
	e.m.mu.Unlock()
	if _, code := e.fork(t, "sess_f4", "op_4", home, reply, src.Epoch); code != "agent_session_checkpoint_stale" {
		t.Fatalf("a posted reply: %q", code)
	}
	// Ordinary chats are not forked here.
	plain, _ := json.Marshal(map[string]any{"envelope": map[string]any{"sessionId": "sess_plain", "clientOperationId": "op_p"}, "worktree": e.session(home).WorktreePath})
	e.m.dispatch(ctx, nil, localrpc.Request{Method: "agentSession.create", Params: plain})
	if _, code := e.fork(t, "sess_f5", "op_5", "sess_plain", "x", "ep"); code != "structured_agent_session_unsupported" {
		t.Fatalf("a plain chat: %q", code)
	}
	for _, sid := range []string{"sess_f1", "sess_f3", "sess_f4", "sess_f5"} {
		e.m.mu.Lock()
		made := e.m.sessions[sid] != nil
		e.m.mu.Unlock()
		if made {
			t.Fatalf("a refused fork made %s", sid)
		}
	}
	// Every bot agent offers the portable copy.
	for _, a := range e.m.registeredAgentsList() {
		if a["capabilities"].(map[string]any)["fork"] != forkCapability {
			t.Fatalf("%v offers no fork", a["id"])
		}
	}
}
