package orcadserver

import (
	"context"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// plainChat adds a chat that is not a bot's, holding the tool token "tt_plain".
func (e *mailEnv) plainChat(t *testing.T) string {
	t.Helper()
	const sid = "sess_plain"
	e.m.mu.Lock()
	e.m.sessions[sid] = &persistedAgentSession{SessionID: sid, Agent: "claude", WorktreeID: "wt-plain", WorktreePath: t.TempDir(), Status: "idle", Fence: 1, Epoch: "e1", ToolToken: "tt_plain", Receipts: map[string]operationReceipt{}}
	e.m.toolTokens["tt_plain"] = map[string]string{"ORCA_AGENT_SESSION_ID": sid}
	e.m.mu.Unlock()
	return sid
}

func (e *mailEnv) rec(sid string) persistedAgentSession {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	return *e.m.sessions[sid]
}

// ownerSends is the desktop's own send.
func (e *mailEnv) ownerSends(t *testing.T, sid, text string) {
	t.Helper()
	rec := e.rec(sid)
	params := mustJSON(map[string]any{
		"envelope":  orcarpc.AgentSessionMutationEnvelope{SessionID: sid, ClientOperationID: hexHexRandom(12), ExpectedRuntimeFence: &rec.Fence},
		"sessionId": sid, "text": text,
	})
	if _, rpcErr, _ := e.m.dispatch(context.Background(), nil, localrpc.Request{ID: "1", Method: "agentSession.send", Params: params}); rpcErr != nil {
		t.Fatalf("send: %+v", rpcErr)
	}
}

func TestPickedBotsAreDescribedToTheAgentOfAnOwnersMessageOnly(t *testing.T) {
	e := newMailEnv(t)
	sid := e.plainChat(t)
	link := orcarpc.BotMentionLink("Beta", e.beta)
	text := "ask " + link + " about the build"

	e.ownerSends(t, sid, text)
	got := e.sendsTo(sid)[0].text
	for _, want := range []string{text, "<orca_context>Beta is the user's Orca bot", "orca orchestration send --to bot:" + e.beta + " --type question|handoff", "don't message it unless asked."} {
		if !strings.Contains(got, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, got)
		}
	}
	rec := e.rec(sid)
	if rec.Items[0].Text != text || rec.Title != "ask @Beta about the build" {
		t.Fatalf("stored %q, title %q", rec.Items[0].Text, rec.Title)
	}
	if ask := lastItemText(&rec, rowUser); ask != "ask @Beta about the build" {
		t.Fatalf("preview %q", ask)
	}
	// Nothing went to the bot: the chat's agent decides.
	if n := len(e.sendsTo(e.betaHome)); n != 0 {
		t.Fatalf("beta got %d turns", n)
	}

	// Queued behind the running turn, it still reads the bot when its turn starts.
	e.ownerSends(t, sid, "and "+link)
	e.claude(sid, claudeInit, claudeResult("ok", "p1"))
	waitFor(t, "the queued turn", func() bool { return len(e.sendsTo(sid)) == 2 })
	if got := e.sendsTo(sid)[1].text; !strings.Contains(got, "<orca_context>") {
		t.Fatalf("queued prompt:\n%s", got)
	}
	e.claude(sid, claudeInit, claudeResult("ok", "p2"))
	waitFor(t, "idle", func() bool { r := e.rec(sid); return !sessionWorking(&r) })

	for name, ctx := range map[string]context.Context{
		"an unmarked turn": context.Background(),
		"mail":             withBotTurnMail(context.Background(), []string{"m1"}),
		"an automation":    withBotTurnAutomation(context.Background()),
	} {
		e.send(t, ctx, sid, text)
		if got := e.sendsTo(sid); strings.Contains(got[len(got)-1].text, "<orca_context>") {
			t.Fatalf("%s read the bot:\n%s", name, got[len(got)-1].text)
		}
		e.claude(sid, claudeInit, claudeResult("ok", name))
		waitFor(t, "idle", func() bool { r := e.rec(sid); return !sessionWorking(&r) })
	}
}

func TestBotMentionContextSkipsWhoCannotBeAskedAndChecksPickedChats(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	beta := orcarpc.BotMentionLink("Beta", e.beta)
	chat := func(chatID string) string { return "[Bot: Beta](bot-chat:" + e.beta + "/" + chatID + ")" }
	context := func(sid, text string) string { return e.srv.botMentionContext(ctx, sid, text) }

	for name, got := range map[string]string{
		"a slash command": context(e.alphaHome, "/review "+beta),
		"the chat's own":  context(e.betaHome, beta),
		"an unknown bot":  context(e.alphaHome, "[Bot: Ghost](bot:ghost)"),
		"another machine": context(e.alphaHome, "[Bot: Beta](bot:"+e.beta+"@env1)"),
		"no link":         context(e.alphaHome, "@Beta"),
	} {
		if got != "" {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := context(e.alphaHome, chat(e.betaHome)); !strings.Contains(got, "--chat "+e.betaHome) {
		t.Errorf("picked chat: %q", got)
	}
	if got := context(e.betaHome, chat(e.alphaHome)); !strings.Contains(got, "it isn't one of this bot's chats") {
		t.Errorf("a foreign chat: %q", got)
	}
	if got := context(e.betaHome, chat(e.betaHome)); !strings.Contains(got, "it is this chat") {
		t.Errorf("own chat: %q", got)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": e.beta, "updates": map[string]any{"paused": true}})
	if got := context(e.alphaHome, beta); got != "" {
		t.Errorf("paused: %q", got)
	}
}
