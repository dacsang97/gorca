package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

func claudeAssistant(messageID, text string) string {
	b, _ := json.Marshal(map[string]any{"type": "assistant", "session_id": "prov-1", "message": map[string]any{
		"id": messageID, "role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}},
	}})
	return string(b)
}

// writeClaudeTranscript saves a transcript of the conversation prov-1 under a Claude config folder.
func writeClaudeTranscript(t *testing.T, root string, lines ...string) string {
	t.Helper()
	dir := filepath.Join(root, "projects", "-work")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "prov-1.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type forkTurn struct {
	opts agentwire.Options
	turn agentwire.Turn
}

// recordTurns stands in for the provider as the env's fake relay does, keeping each turn's options.
func recordTurns(e *botChatEnv) *[]forkTurn {
	var sent []forkTurn
	e.m.relayTurnForTest = func(sid string, opts agentwire.Options, turn agentwire.Turn) error {
		e.m.mu.Lock()
		ld := e.m.drivers[sid]
		if ld == nil {
			ld = &liveDriver{drv: chatAgentFor("claude").newDriver()}
			e.m.drivers[sid] = ld
		}
		e.m.mu.Unlock()
		ld.mu.Lock()
		ld.drv.Start(opts)
		ld.drv.Turn(turn, opts)
		ld.mu.Unlock()
		sent = append(sent, forkTurn{opts, turn})
		return nil
	}
	return &sent
}

func TestBotForkAsksClaudeForItsOwnCopy(t *testing.T) {
	e := newBotChatEnv(t)
	cfg := t.TempDir() // after the env, which points Claude at a folder of its own
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	transcript := writeClaudeTranscript(t, cfg,
		`{"type":"user","uuid":"e-0","message":{"role":"user","content":"the password hint is teal"}}`,
		`{"type":"assistant","uuid":"e-1","message":{"id":"msg_011A"}}`,
		`{"type":"assistant","uuid":"e-2","message":{"id":"msg_011A"}}`,
		`{"type":"assistant","uuid":"e-side","isSidechain":true,"message":{"id":"msg_011A"}}`,
		`not json`,
		`{"type":"assistant","uuid":"e-3","message":{"id":"msg_011B"}}`,
	)
	ctx := context.Background()
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Copier"})["bot"].(map[string]any)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": bot["id"]})["sessionId"].(string)
	first := e.send(t, ctx, home, "the password hint is teal")
	e.claude(home, claudeInit, claudeAssistant("msg_011A", "Noted: teal."), claudeResult("Noted: teal.", "u1"))
	e.waitOutcome(t, home, first)
	second := e.send(t, ctx, home, "now it is crimson")
	e.claude(home, claudeAssistant("msg_011B", "Noted: crimson."), claudeResult("Noted: crimson.", "u2"))
	e.waitOutcome(t, home, second)
	src := e.session(home)
	reply := replyOf(t, e, home, first)

	if _, code := e.fork(t, "sess_native1", "op_native1", home, reply, src.Epoch); code != "" {
		t.Fatalf("refused: %s", code)
	}
	if nf := e.session("sess_native1").NativeFork; nf == nil || nf.Agent != "claude" || nf.ProviderSessionID != "prov-1" || nf.MessageID != "msg_011A" || nf.Tried {
		t.Fatalf("native source: %+v", nf)
	}

	sent := recordTurns(e)
	e.send(t, ctx, "sess_native1", "what is the hint?")
	got := (*sent)[len(*sent)-1]
	if f := got.opts.Fork; f == nil || f.SessionID != "prov-1" || f.ThroughMessageID != "e-2" || got.opts.ResumeID != "" {
		t.Fatalf("fork: %+v resume %q", got.opts.Fork, got.opts.ResumeID)
	}
	// Claude's copy holds the conversation; the excerpt waits in case the copy cannot be made.
	if strings.Contains(got.turn.Text, forkPreamble) || !strings.Contains(got.turn.Text, "## Who you are") || !strings.Contains(got.turn.Text, "what is the hint?") {
		t.Fatalf("turn text: %q", got.turn.Text)
	}
	if fb := got.turn.ForkFallback; !strings.Contains(fb, forkPreamble) || !strings.Contains(fb, "teal") || strings.Contains(fb, "crimson") {
		t.Fatalf("fallback: %q", fb)
	}

	// The copy names its own conversation: the hand-off is settled, and the source is untouched.
	e.claude("sess_native1", `{"type":"system","subtype":"init","session_id":"prov-2"}`)
	child := e.session("sess_native1")
	if child.ProviderSessionID != "prov-2" || child.Handoff != nil || child.NativeFork != nil {
		t.Fatalf("after the copy: provider %q handoff %+v native %+v", child.ProviderSessionID, child.Handoff, child.NativeFork)
	}
	if after := e.session(home); after.ProviderSessionID != "prov-1" || len(after.Items) != len(src.Items) {
		t.Fatal("the source changed")
	}

	// Without the saved conversation the turn starts anew, carrying the excerpt.
	if err := os.Remove(transcript); err != nil {
		t.Fatal(err)
	}
	if _, code := e.fork(t, "sess_native2", "op_native2", home, reply, src.Epoch); code != "" {
		t.Fatalf("refused: %s", code)
	}
	e.send(t, ctx, "sess_native2", "what is the hint?")
	got = (*sent)[len(*sent)-1]
	if got.opts.Fork != nil || !strings.Contains(got.turn.Text, forkPreamble) || !strings.Contains(got.turn.Text, "teal") || strings.Contains(got.turn.Text, "crimson") {
		t.Fatalf("fallback turn: fork %+v text %q", got.opts.Fork, got.turn.Text)
	}
	if nf := e.session("sess_native2").NativeFork; nf != nil {
		t.Fatalf("native source kept: %+v", nf)
	}
}

func TestBotForkClaudeCopyLostOwesTheExcerpt(t *testing.T) {
	e := newBotChatEnv(t)
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	writeClaudeTranscript(t, cfg, `{"type":"assistant","uuid":"e-1","message":{"id":"msg_011A"}}`)
	ctx := context.Background()
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Copier"})["bot"].(map[string]any)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": bot["id"]})["sessionId"].(string)
	first := e.send(t, ctx, home, "the password hint is teal")
	e.claude(home, claudeInit, claudeAssistant("msg_011A", "Noted: teal."), claudeResult("Noted: teal.", "u1"))
	e.waitOutcome(t, home, first)
	src := e.session(home)
	if _, code := e.fork(t, "sess_lost1", "op_lost1", home, replyOf(t, e, home, first), src.Epoch); code != "" {
		t.Fatalf("refused: %s", code)
	}
	sent := recordTurns(e)
	turn := e.send(t, ctx, "sess_lost1", "what is the hint?")
	if (*sent)[0].opts.Fork == nil {
		t.Fatal("the first turn did not ask for the copy")
	}
	// Claude could not open the source: the turn fails, and the next one carries the excerpt.
	e.m.mu.Lock()
	rec := e.m.sessions["sess_lost1"]
	e.m.reduceEventsLocked(rec, []agentwire.Event{{Kind: agentwire.SessionLost}, {Kind: agentwire.TurnEnded, Outcome: agentwire.Failed, Error: "lost"}}, true)
	e.m.mu.Unlock()
	e.waitOutcome(t, "sess_lost1", turn)
	e.send(t, ctx, "sess_lost1", "what is the hint?")
	got := (*sent)[len(*sent)-1]
	if got.opts.Fork != nil || !strings.Contains(got.turn.Text, forkPreamble) || !strings.Contains(got.turn.Text, "teal") {
		t.Fatalf("second turn: fork %+v text %q", got.opts.Fork, got.turn.Text)
	}
}

func TestNativeForkSourcesByAgent(t *testing.T) {
	rows := []*agentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: rowUser, Text: "hi"},
		{ID: "t1", Kind: rowTurn, ProviderTurnID: "turn_c1", ProviderThreadID: "thr_1", CompletedAt: 1},
		{ID: "t1:msg", TurnID: "t1", Kind: rowAssistant, Text: "hello"},
	}
	codex := &persistedAgentSession{SessionID: "s1", Agent: "codex", ProviderSessionID: "thr_1"}
	if nf := nativeForkSourceLocked(codex, "t1", rows); nf == nil || nf.ProviderTurnID != "turn_c1" || nf.ProviderSessionID != "thr_1" {
		t.Fatalf("codex: %+v", nf)
	}
	// A turn Codex never named, a chat mid-switch, or no conversation: only the excerpt.
	if nf := nativeForkSourceLocked(codex, "t9", rows); nf != nil {
		t.Fatalf("unnamed turn: %+v", nf)
	}
	switching := *codex
	switching.Handoff = &chatHandoff{ExcerptOwed: true}
	if nf := nativeForkSourceLocked(&switching, "t1", rows); nf != nil {
		t.Fatalf("mid-switch: %+v", nf)
	}
	fresh := *codex
	fresh.ProviderSessionID = ""
	if nf := nativeForkSourceLocked(&fresh, "t1", rows); nf != nil {
		t.Fatalf("no conversation: %+v", nf)
	}
	// The chat lost that thread since: the turn is not one of the thread it holds now.
	moved := *codex
	moved.ProviderSessionID = "thr_2"
	if nf := nativeForkSourceLocked(&moved, "t1", rows); nf != nil {
		t.Fatalf("turn of another thread: %+v", nf)
	}
	claudeRows := []*agentRenderItem{
		{ID: "block:msg_01X:0", TurnID: "t1", Kind: rowAssistant, Text: "first"},
		{ID: "toolu_1", TurnID: "t1", Kind: rowTool},
		{ID: "block:msg_01Z:0", TurnID: "t1", Kind: rowAssistant, ParentID: "toolu_1", Text: "sub-agent"},
		{ID: "block:msg_01Y:0", TurnID: "t1", Kind: rowAssistant, Text: "last"},
	}
	cl := &persistedAgentSession{SessionID: "s2", Agent: "claude", ProviderSessionID: "prov-1"}
	if nf := nativeForkSourceLocked(cl, "t1", claudeRows); nf == nil || nf.MessageID != "msg_01Y" {
		t.Fatalf("claude: %+v", nf)
	}
	if nf := nativeForkSourceLocked(cl, "t1", claudeRows[1:3]); nf != nil {
		t.Fatalf("claude without a message of its own: %+v", nf)
	}
	// A turn that ended on a tool call would be cut before it.
	if nf := nativeForkSourceLocked(cl, "t1", claudeRows[:2]); nf != nil {
		t.Fatalf("claude ending on a tool: %+v", nf)
	}
}

func TestOMPForkCopiesOnlyWhileTheTurnIsTheLast(t *testing.T) {
	e := newBotChatEnv(t)
	src := &persistedAgentSession{SessionID: "sess_src", Agent: "omp", ProviderSessionID: "omp-1", Items: []*agentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: rowUser, Text: "hi"},
		{ID: "t1", Kind: rowTurn, CompletedAt: 1},
		{ID: "t1:a", TurnID: "t1", Kind: rowAssistant, Text: "hello"},
	}}
	found := *nativeForkSourceLocked(src, "t1", src.Items)
	child := func() *persistedAgentSession {
		nf := found
		return &persistedAgentSession{
			SessionID: "sess_child", Agent: "omp",
			Handoff: &chatHandoff{ExcerptOwed: true, Fork: true}, NativeFork: &nf,
		}
	}
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	e.m.sessions["sess_src"] = src
	c := child()
	if f := e.m.claimNativeForkLocked(c, "/compact"); f != nil {
		t.Fatalf("a command asked for the copy: %+v", f)
	}
	if f := e.m.claimNativeForkLocked(c, "go on"); f == nil || f.SessionID != "omp-1" || !c.NativeFork.Tried {
		t.Fatalf("tip copy: %+v", f)
	}
	if f := e.m.claimNativeForkLocked(c, "go on"); f != nil {
		t.Fatalf("a second turn asked again: %+v", f)
	}
	// The source moved on: a copy of its whole conversation would hold the later turn.
	src.Items = append(src.Items, &agentRenderItem{ID: "u2", TurnID: "t2", Kind: rowUser, Text: "more"})
	if f := e.m.claimNativeForkLocked(child(), "go on"); f != nil {
		t.Fatalf("copied past the turn: %+v", f)
	}
	src.Items = src.Items[:3]
	src.ProviderSessionID = "omp-2"
	if f := e.m.claimNativeForkLocked(child(), "go on"); f != nil {
		t.Fatalf("copied another conversation: %+v", f)
	}
}

func TestCodexTurnIDIsKeptOnItsRow(t *testing.T) {
	e := newBotChatEnv(t)
	rec := &persistedAgentSession{
		SessionID: "sess_cx", Agent: "codex", ProviderSessionID: "thr_9", ActiveTurnID: "t1", AwaitingTurnEnd: true,
		Items: []*agentRenderItem{{ID: "u1", TurnID: "t1", Kind: rowUser}, {ID: "t1", Kind: rowTurn}},
	}
	e.m.mu.Lock()
	e.m.sessions[rec.SessionID] = rec
	e.m.reduceEventsLocked(rec, []agentwire.Event{{Kind: agentwire.TurnBound, ProviderTurnID: "turn_c9"}}, true)
	e.m.mu.Unlock()
	if rec.Items[1].ProviderTurnID != "turn_c9" || rec.Items[1].ProviderThreadID != "thr_9" {
		t.Fatalf("turn row: %+v", rec.Items[1])
	}
}

func TestSourceTurnWaitsForAnOMPCopyOfIt(t *testing.T) {
	e := newBotChatEnv(t)
	ctx := context.Background()
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Holder"})["bot"].(map[string]any)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": bot["id"]})["sessionId"].(string)
	first := e.send(t, ctx, home, "hello")
	e.claude(home, claudeInit, claudeResult("Hi.", "u1"))
	e.waitOutcome(t, home, first)

	// A chat whose first turn is making an OMP copy of the Home chat.
	child := &persistedAgentSession{
		SessionID: "sess_copying", Agent: "omp", AwaitingTurnEnd: true, ActiveTurnID: "t_c",
		NativeFork: &nativeForkSource{Agent: "omp", SourceSessionID: home, ProviderSessionID: "omp-1", SourceTurnID: first, Tried: true, TriedAt: time.Now().UnixMilli()},
	}
	e.m.mu.Lock()
	e.m.sessions[child.SessionID] = child
	e.m.mu.Unlock()

	body, _ := json.Marshal("a later question")
	out, rpcErr := e.m.submitTurn(ctx, home, body, "")
	if rpcErr != nil || out["queued"] == nil {
		t.Fatalf("the source's turn did not wait: %v %+v", out, rpcErr)
	}
	if got := e.session(home); got.AwaitingTurnEnd || len(got.QueuedMessages) != 1 {
		t.Fatalf("source: running %v queued %d", got.AwaitingTurnEnd, len(got.QueuedMessages))
	}
	// The copy is made: the source's waiting turn starts.
	e.m.mu.Lock()
	e.m.reduceEventsLocked(child, []agentwire.Event{{Kind: agentwire.SessionBound, ProviderSessionID: "omp-2"}}, true)
	e.m.settleNativeForkLocked(child)
	e.m.mu.Unlock()
	// The turn is marked running before it reaches the agent: wait for the send itself.
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(e.lastSend(t).text, "a later question") {
		if time.Now().After(deadline) {
			t.Fatalf("the source's waiting turn never reached the agent; last sent %q", e.lastSend(t).text)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := e.session(home); !got.AwaitingTurnEnd || len(got.QueuedMessages) != 0 {
		t.Fatalf("source: running %v queued %d", got.AwaitingTurnEnd, len(got.QueuedMessages))
	}
}
