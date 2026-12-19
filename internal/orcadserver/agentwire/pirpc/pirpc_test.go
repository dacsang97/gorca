package pirpc

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// Frames trimmed from Orca's Pi captures (dialogs.jsonl, steer-followup.jsonl,
// stop-mid-tool.jsonl, signed-out.jsonl) and from an `omp --mode rpc` session.
const (
	piState = `{"id":"gorca-1","type":"response","command":"get_state","success":true,"data":{"model":{"id":"gpt-6.1-sol","name":"GPT-6.1 Sol","provider":"openai-codex","reasoning":true},"thinkingLevel":"medium","isStreaming":false,"isCompacting":false,"sessionFile":"/home/u/.pi/agent/sessions/s1.jsonl","sessionId":"00000000-0000-4000-8000-000000000003","autoCompactionEnabled":true,"messageCount":0,"pendingMessageCount":0}}`

	piModels = `{"id":"gorca-2","type":"response","command":"get_available_models","success":true,"data":{"models":[` +
		`{"id":"gpt-5.5","name":"GPT-5.5","provider":"openai-codex","reasoning":true,"thinkingLevelMap":{"xhigh":"xhigh","minimal":"low"}},` +
		`{"id":"gpt-6.1-sol","name":"GPT-6.1 Sol","provider":"openai-codex","reasoning":true,"thinkingLevelMap":{"off":null,"minimal":"low","low":"low","medium":"medium","high":"high","xhigh":"xhigh","max":"max"}},` +
		`{"id":"org/plain","provider":"router","reasoning":false}]}}`

	piIdle = `"success":true,"data":{"model":{"id":"gpt-6.1-sol","provider":"openai-codex"},"thinkingLevel":"medium","isStreaming":false,"isCompacting":false,"sessionFile":"/home/u/.pi/agent/sessions/s1.jsonl","pendingMessageCount":0}}`
	piBusy = `"success":true,"data":{"model":{"id":"gpt-6.1-sol","provider":"openai-codex"},"thinkingLevel":"medium","isStreaming":true,"isCompacting":false,"sessionFile":"/home/u/.pi/agent/sessions/s1.jsonl","pendingMessageCount":0}}`

	assistantStart = `{"type":"message_start","message":{"role":"assistant","content":[],"provider":"openai-codex","model":"gpt-5.5","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"total":0}},"stopReason":"stop","timestamp":1791279374657}}`
)

func stateReply(id, rest string) string {
	return `{"id":"` + id + `","type":"response","command":"get_state",` + rest
}

type harness struct {
	t      *testing.T
	d      agentwire.Driver
	events []agentwire.Event
	frames []string
}

func (h *harness) feed(lines ...string) {
	h.t.Helper()
	for _, line := range lines {
		ev, out := h.d.Apply([]byte(line))
		h.events = append(h.events, ev...)
		h.frames = append(h.frames, out...)
	}
}

// take returns what was collected since the last take.
func (h *harness) take() ([]agentwire.Event, []string) {
	ev, out := h.events, h.frames
	h.events, h.frames = nil, nil
	return ev, out
}

// started is a driver past its handshake, on openai-codex/gpt-6.1-sol at
// medium, with request ids gorca-1 and gorca-2 spent.
func started(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, d: New()}
	h.d.Launch(agentwire.Options{})
	h.d.Start(agentwire.Options{})
	h.feed(piState, piModels)
	h.take()
	return h
}

// running is started plus a turn "m1" whose prompt was written.
func running(t *testing.T) *harness {
	t.Helper()
	h := started(t)
	out := h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hello"}, agentwire.Options{})
	if len(out) != 1 || !strings.Contains(out[0], `"type":"prompt"`) {
		t.Fatalf("turn wrote %v, want one prompt", out)
	}
	h.feed(`{"type":"response","command":"prompt","success":true,"data":{"disposition":"started"}}`, `{"type":"agent_start"}`, `{"type":"turn_start"}`)
	if ev, out := h.take(); len(ev) != 0 || len(out) != 0 {
		t.Fatalf("run start gave events %v frames %v", ev, out)
	}
	return h
}

func kinds(events []agentwire.Event) []agentwire.EventKind {
	out := make([]agentwire.EventKind, len(events))
	for i, e := range events {
		out[i] = e.Kind
	}
	return out
}

func wantKinds(t *testing.T, events []agentwire.Event, want ...agentwire.EventKind) {
	t.Helper()
	if got := kinds(events); len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
}

func wantFrames(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Fatalf("frames\n got %q\nwant %q", got, want)
	}
}

func ended(t *testing.T, events []agentwire.Event) agentwire.Event {
	t.Helper()
	var found []agentwire.Event
	for _, e := range events {
		if e.Kind == agentwire.TurnEnded {
			found = append(found, e)
		}
	}
	if len(found) != 1 {
		t.Fatalf("got %d TurnEnded in %v, want 1", len(found), kinds(events))
	}
	return found[0]
}

func TestLaunchArgs(t *testing.T) {
	l := New().Launch(agentwire.Options{ResumeID: "/s/one.jsonl", Model: "a/b"})
	if want := []string{"--mode", "rpc", "--session", "/s/one.jsonl"}; !reflect.DeepEqual(l.Args, want) {
		t.Fatalf("args %v, want %v", l.Args, want)
	}
	if l.Env["PI_NO_PTY"] != "1" {
		t.Fatalf("env %v", l.Env)
	}
	if l := New().Launch(agentwire.Options{}); !reflect.DeepEqual(l.Args, []string{"--mode", "rpc"}) {
		t.Fatalf("fresh args %v", l.Args)
	}
}

func TestHandshakeThenHeldTurnAppliesOptionsBeforePrompt(t *testing.T) {
	h := &harness{t: t, d: New()}
	wantFrames(t, h.d.Start(agentwire.Options{}),
		`{"type":"get_state","id":"gorca-1"}`,
		`{"type":"get_available_models","id":"gorca-2"}`)

	held := h.d.Turn(
		agentwire.Turn{MessageID: "m1", Text: "hi", Images: []agentwire.Image{{Path: "/tmp/a.png", MimeType: "image/png", Data: []byte{1, 2, 3}}}},
		agentwire.Options{Model: "openai-codex/gpt-5.5", Effort: "off"},
	)
	if held != nil {
		t.Fatalf("turn before the handshake wrote %v", held)
	}

	// An omp-style banner and a decoration precede the state.
	h.feed(`{"type":"ready","protocolVersion":1}`, `{"type":"extension_ui_request","id":"15fac550859416fa","method":"setWidget","widgetKey":"autoresearch"}`, piState)
	ev, out := h.take()
	wantKinds(t, ev, agentwire.SessionBound)
	if ev[0].ProviderSessionID != "/home/u/.pi/agent/sessions/s1.jsonl" {
		t.Fatalf("session %q", ev[0].ProviderSessionID)
	}
	wantFrames(t, out, `{"type":"set_model","id":"gorca-3","provider":"openai-codex","modelId":"gpt-5.5"}`)

	h.feed(piModels)
	ev, out = h.take()
	wantKinds(t, ev, agentwire.CatalogChanged)
	if c := ev[0].Catalog; c.Model != "openai-codex/gpt-6.1-sol" || c.Effort != "medium" || len(c.Models) != 3 {
		t.Fatalf("catalog %+v", c)
	}
	wantFrames(t, out)

	h.feed(`{"id":"gorca-3","type":"response","command":"set_model","success":true,"data":{"id":"gpt-5.5","provider":"openai-codex"}}`)
	ev, out = h.take()
	wantKinds(t, ev, agentwire.CatalogChanged)
	if ev[0].Catalog.Model != "openai-codex/gpt-5.5" {
		t.Fatalf("model in force %q", ev[0].Catalog.Model)
	}
	wantFrames(t, out, `{"type":"set_thinking_level","id":"gorca-4","level":"off"}`)

	h.feed(`{"type":"thinking_level_changed","level":"off"}`, `{"id":"gorca-4","type":"response","command":"set_thinking_level","success":true}`)
	ev, out = h.take()
	if last := ev[len(ev)-1]; last.Kind != agentwire.CatalogChanged || last.Catalog.Effort != "off" {
		t.Fatalf("last event %+v", last)
	}
	wantFrames(t, out, `{"type":"prompt","message":"hi","images":[{"type":"image","data":"AQID","mimeType":"image/png"}],"streamingBehavior":"followUp"}`)
}

func TestTurnAfterHandshakeSkipsOptionsInForce(t *testing.T) {
	h := started(t)
	out := h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "a/b"}, agentwire.Options{Model: "openai-codex/gpt-6.1-sol", Effort: "medium"})
	wantFrames(t, out, `{"type":"prompt","message":"a/b","images":[],"streamingBehavior":"followUp"}`)
}

func TestRejectedOptionWarnsAndPromptStillGoes(t *testing.T) {
	h := started(t)
	out := h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "go"}, agentwire.Options{Model: "router/org/deep/model"})
	// The model id keeps its own slashes: only the first one splits.
	wantFrames(t, out, `{"type":"set_model","id":"gorca-3","provider":"router","modelId":"org/deep/model"}`)
	h.feed(`{"id":"gorca-3","type":"response","command":"set_model","success":false,"error":"Model not found: router/org/deep/model"}`)
	ev, out := h.take()
	wantKinds(t, ev, agentwire.ItemUpsert)
	if it := ev[0].Item; it.Kind != agentwire.ItemNotice || it.Tone != agentwire.ToneWarning || !strings.Contains(it.Text, "Model not found: router/org/deep/model") {
		t.Fatalf("notice %+v", it)
	}
	wantFrames(t, out, `{"type":"prompt","message":"go","images":[],"streamingBehavior":"followUp"}`)
}

func TestSignedOutHandshakeFailsHeldTurn(t *testing.T) {
	h := &harness{t: t, d: New()}
	h.d.Start(agentwire.Options{})
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, agentwire.Options{})
	h.feed(`{"id":"gorca-1","type":"response","command":"get_state","success":true,"data":{"model":{"id":"unknown","name":"unknown","api":"unknown","provider":"unknown","reasoning":false},"thinkingLevel":"off","isStreaming":false,"isCompacting":false,"sessionFile":"/s/x.jsonl"}}`)
	ev, out := h.take()
	wantKinds(t, ev, agentwire.SessionBound, agentwire.TurnEnded)
	if e := ev[1]; e.Outcome != agentwire.Failed || e.Error != "Pi has no signed-in model provider. Run `pi` in a terminal and use /login." {
		t.Fatalf("ended %+v", e)
	}
	wantFrames(t, out)
}

func TestFailedHandshakeFailsHeldTurn(t *testing.T) {
	h := &harness{t: t, d: New()}
	h.d.Start(agentwire.Options{})
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, agentwire.Options{Model: "a/b"})
	h.feed(`{"id":"gorca-1","type":"response","command":"get_state","success":false,"error":"session file is corrupt"}`)
	ev, out := h.take()
	e := ended(t, ev)
	if e.Outcome != agentwire.Failed || !strings.Contains(e.Error, "session file is corrupt") {
		t.Fatalf("ended %+v", e)
	}
	wantFrames(t, out)
}

func TestResumeOfAnotherSessionFileReportsLoss(t *testing.T) {
	h := &harness{t: t, d: New()}
	h.d.Start(agentwire.Options{ResumeID: "/old/session.jsonl"})
	h.feed(piState)
	ev, _ := h.take()
	wantKinds(t, ev, agentwire.SessionLost, agentwire.SessionBound)
}

func TestStreamedTextClosesAsOneRow(t *testing.T) {
	h := running(t)
	h.feed(
		`{"type":"message_start","message":{"role":"user","content":[{"type":"text","text":"hello"}],"timestamp":1791279374657}}`,
		`{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"hello"}],"timestamp":1791279374657}}`,
		assistantStart,
		`{"type":"message_update","usage":{"input":0,"output":0},"assistantMessageEvent":{"type":"text_start","contentIndex":0}}`,
		`{"type":"message_update","usage":{"input":0,"output":0},"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"STEER_"}}`,
		`{"type":"message_update","usage":{"input":0,"output":0},"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"CONSUMED"}}`,
		`{"type":"message_update","usage":{"input":677,"output":9},"assistantMessageEvent":{"type":"text_end","contentIndex":0,"content":"STEER_CONSUMED"}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"STEER_CONSUMED"}],"usage":{"input":677,"output":9,"cacheRead":0,"cacheWrite":0,"totalTokens":686,"cost":{"total":0.003655}},"stopReason":"stop"}}`,
	)
	ev, _ := h.take()
	wantKinds(t, ev, agentwire.TextDelta, agentwire.TextDelta, agentwire.ItemUpsert)
	const id = "m1:m1:0:assistant"
	if ev[0].ItemID != id || ev[0].Channel != agentwire.ChannelAssistant || ev[0].Text != "STEER_" || ev[1].ItemID != id || ev[1].Text != "CONSUMED" {
		t.Fatalf("deltas %+v %+v", ev[0], ev[1])
	}
	want := agentwire.Item{ID: id, Kind: agentwire.ItemAssistant, Text: "STEER_CONSUMED"}
	if !reflect.DeepEqual(*ev[2].Item, want) {
		t.Fatalf("row %+v, want %+v", *ev[2].Item, want)
	}

	// The next assistant message gets rows of its own.
	h.feed(assistantStart, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"more"}}`)
	ev, _ = h.take()
	if ev[0].ItemID != "m1:m2:0:assistant" {
		t.Fatalf("second message row %q", ev[0].ItemID)
	}
}

func TestThinkingStreamsAndMessageEndClosesEveryBlock(t *testing.T) {
	h := running(t)
	h.feed(
		assistantStart,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"Let me "}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"think."}}`,
		// omp repeats the message on every update; tool call events make no row.
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_delta","contentIndex":2,"delta":"{\"command\":\""},"message":{"role":"assistant","content":[]}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Let me think."},{"type":"text","text":"Never streamed."},{"type":"toolCall","id":"call_1","name":"bash","arguments":{}},{"type":"text","text":""}],"stopReason":"toolUse"}}`,
	)
	ev, _ := h.take()
	wantKinds(t, ev, agentwire.TextDelta, agentwire.TextDelta, agentwire.ItemUpsert, agentwire.ItemUpsert)
	if ev[0].Channel != agentwire.ChannelReasoning || ev[0].ItemID != "m1:m1:0:reasoning" {
		t.Fatalf("thinking delta %+v", ev[0])
	}
	if it := ev[2].Item; it.ID != "m1:m1:0:reasoning" || it.Kind != agentwire.ItemReasoning || it.Text != "Let me think." || it.Streaming {
		t.Fatalf("reasoning row %+v", it)
	}
	if it := ev[3].Item; it.ID != "m1:m1:1:assistant" || it.Kind != agentwire.ItemAssistant || it.Text != "Never streamed." {
		t.Fatalf("unstreamed row %+v", it)
	}
}

func TestCustomMessageBecomesNotice(t *testing.T) {
	h := running(t)
	h.feed(
		`{"type":"message_start","message":{"role":"custom","customType":"subagent-notify","content":"Background subagent finished: review complete, no issues.","display":true,"timestamp":1792630188912}}`,
		`{"type":"message_end","message":{"role":"custom","customType":"subagent-notify","content":"Background subagent finished: review complete, no issues.","display":true,"timestamp":1792630188912}}`,
	)
	ev, _ := h.take()
	wantKinds(t, ev, agentwire.ItemUpsert)
	if it := ev[0].Item; it.Kind != agentwire.ItemNotice || it.Tone != agentwire.ToneInfo || it.Text != "Background subagent finished: review complete, no issues." {
		t.Fatalf("notice %+v", it)
	}

	// omp marks context it injects for the model, such as its MCP
	// instructions notice, as not for display.
	h.feed(
		`{"type":"message_start","message":{"role":"custom","customType":"mcp-instructions-notice","content":"<system-notice id=\"mcp-instructions\">MCP server instructions changed.</system-notice>","attribution":"agent","display":false,"timestamp":1797680039627}}`,
		`{"type":"message_end","message":{"role":"custom","customType":"mcp-instructions-notice","content":"<system-notice id=\"mcp-instructions\">MCP server instructions changed.</system-notice>","attribution":"agent","display":false,"timestamp":1797680039627}}`,
	)
	if ev, _ := h.take(); len(ev) != 0 {
		t.Fatalf("a message hidden from the user became rows: %+v", ev)
	}
}

func TestToolRowRunsThenCompletes(t *testing.T) {
	h := running(t)
	const call = `"toolCallId":"call_9e43|fc_0b26","toolName":"bash"`
	h.feed(
		`{"type":"tool_execution_start",`+call+`,"args":{"command":"echo hi-rpc"}}`,
		`{"type":"tool_execution_update",`+call+`,"args":{"command":"echo hi-rpc"},"partialResult":{"content":[{"type":"text","text":"hi-"}],"details":{}}}`,
		// omp's end event repeats no args.
		`{"type":"tool_execution_end",`+call+`,"result":{"content":[{"type":"text","text":"hi-rpc"},{"type":"text","text":"done"}],"details":{"wallTimeMs":57.1}},"isError":false}`,
	)
	ev, _ := h.take()
	wantKinds(t, ev, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert)
	for i, want := range []agentwire.Tool{
		{Name: "bash", Input: json.RawMessage(`{"command":"echo hi-rpc"}`), Status: agentwire.ToolRunning},
		{Name: "bash", Input: json.RawMessage(`{"command":"echo hi-rpc"}`), Status: agentwire.ToolRunning, Output: "hi-"},
		{Name: "bash", Input: json.RawMessage(`{"command":"echo hi-rpc"}`), Status: agentwire.ToolCompleted, Output: "hi-rpc\ndone"},
	} {
		it := ev[i].Item
		if it.ID != "tool:call_9e43|fc_0b26" || it.Kind != agentwire.ItemTool || !reflect.DeepEqual(*it.Tool, want) {
			t.Fatalf("row %d: %+v %+v, want %+v", i, it, *it.Tool, want)
		}
	}
}

func TestToolErrorAndFileDiffs(t *testing.T) {
	h := running(t)
	h.feed(
		`{"type":"tool_execution_start","toolCallId":"t1","toolName":"bash","args":{"command":"false"}}`,
		`{"type":"tool_execution_end","toolCallId":"t1","toolName":"bash","result":{"content":[{"type":"text","text":"capture-start\n\nCommand aborted"}],"details":{}},"isError":true}`,
		`{"type":"tool_execution_start","toolCallId":"t2","toolName":"edit","args":{"path":"/w/a.go","oldText":"a","newText":"b"}}`,
		`{"type":"tool_execution_end","toolCallId":"t2","toolName":"edit","result":{"content":[{"type":"text","text":"Edited /w/a.go"}],"details":{"patch":"@@ -1 +1 @@\n-a\n+b\n"}},"isError":false}`,
		`{"type":"tool_execution_start","toolCallId":"t3","toolName":"write","args":{"path":"/w/new.txt","content":"one\ntwo\n"}}`,
		`{"type":"tool_execution_end","toolCallId":"t3","toolName":"write","result":{"bytes":8},"isError":false}`,
	)
	ev, _ := h.take()
	wantKinds(t, ev, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert)
	if tool := ev[1].Item.Tool; tool.Status != agentwire.ToolFailed || tool.Output != "capture-start\n\nCommand aborted" || tool.Diffs != nil {
		t.Fatalf("failed tool %+v", tool)
	}
	if tool := ev[3].Item.Tool; tool.Status != agentwire.ToolCompleted || !reflect.DeepEqual(tool.Diffs, []agentwire.Diff{{Path: "/w/a.go", Patch: "@@ -1 +1 @@\n-a\n+b\n"}}) {
		t.Fatalf("edit tool %+v", tool)
	}
	if tool := ev[5].Item.Tool; tool.Output != `{"bytes":8}` || !reflect.DeepEqual(tool.Diffs, []agentwire.Diff{{Path: "/w/new.txt", New: "one\ntwo\n"}}) {
		t.Fatalf("write tool %+v", tool)
	}
}

func TestPiTurnEndsOnSettledAndIdleState(t *testing.T) {
	h := running(t)
	h.feed(
		assistantStart,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"RPC_CAPTURE_OK"}],"usage":{"input":677,"output":9,"cacheRead":12,"cacheWrite":3,"totalTokens":701,"cost":{"input":0.003,"total":0.003655}},"stopReason":"stop"}}`,
		`{"type":"turn_end","message":{"role":"assistant","content":[]}}`,
		`{"type":"agent_end","messages":[{"role":"user","content":[]}]}`,
		`{"type":"agent_settled"}`,
	)
	ev, out := h.take()
	wantKinds(t, ev, agentwire.ItemUpsert)
	wantFrames(t, out, `{"type":"get_state","id":"gorca-3"}`, `{"type":"get_state","id":"gorca-4"}`)

	// Only the latest check may end the turn.
	h.feed(stateReply("gorca-3", piIdle))
	if ev, _ := h.take(); len(ev) != 0 {
		t.Fatalf("superseded check gave %v", kinds(ev))
	}
	h.feed(stateReply("gorca-4", piIdle))
	ev, out = h.take()
	e := ended(t, ev)
	if e.Outcome != agentwire.Completed || e.Error != "" {
		t.Fatalf("ended %+v", e)
	}
	u := e.Usage
	if u == nil || *u.InputTokens != 677 || *u.OutputTokens != 9 || *u.CacheReadTokens != 12 || *u.CacheWriteTokens != 3 || *u.TotalTokens != 701 || *u.CostUSD != 0.003655 {
		t.Fatalf("usage %+v", u)
	}
	wantFrames(t, out)

	// The next turn starts clean and ends once.
	wantFrames(t, h.d.Turn(agentwire.Turn{MessageID: "m2", Text: "again"}, agentwire.Options{}),
		`{"type":"prompt","message":"again","images":[],"streamingBehavior":"followUp"}`)
	h.feed(`{"type":"agent_settled"}`, stateReply("gorca-5", piIdle))
	ev, _ = h.take()
	if e := ended(t, ev); e.Outcome != agentwire.Completed || e.Usage != nil {
		t.Fatalf("second turn ended %+v", e)
	}
}

func TestOmpTurnEndsOnAgentEndAndSessionSettled(t *testing.T) {
	h := started(t)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "Run the bash command: echo hi-rpc."}, agentwire.Options{})
	h.feed(
		// omp answers a prompt without data.
		`{"type":"response","command":"prompt","success":true}`,
		`{"type":"thinking_level_changed","thinkingLevel":"low","configured":"auto","resolved":"low"}`,
		`{"type":"agent_start"}`,
		`{"type":"turn_start"}`,
		`{"type":"message_start","message":{"role":"assistant","content":[],"usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"total":0}},"stopReason":"stop"},"messageId":"msg-4"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"The command ","partial":{"role":"assistant","content":[{"type":"text","text":"The command "}]}},"message":{"role":"assistant","content":[{"type":"text","text":"The command "}]}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_end","contentIndex":0,"content":"The command printed `+"`hi-rpc`"+`."},"message":{"role":"assistant","content":[]}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"The command printed `+"`hi-rpc`"+`."}],"usage":{"input":59,"output":12,"cacheRead":20776,"cacheWrite":0,"totalTokens":20847,"cost":{"total":0.0023156},"premiumRequests":0},"stopReason":"stop"},"messageId":"msg-4"}`,
		`{"type":"turn_end","message":{"role":"assistant","content":[]}}`,
	)
	ev, out := h.take()
	wantKinds(t, ev, agentwire.TextDelta, agentwire.ItemUpsert)
	wantFrames(t, out)

	h.feed(`{"type":"agent_end","messages":[]}`)
	_, out = h.take()
	wantFrames(t, out, `{"type":"get_state","id":"gorca-3"}`)
	h.feed(
		`{"type":"extension_ui_request","id":"15fac559d15416fc","method":"setWidget","widgetKey":"autoresearch"}`,
		`{"type":"prompt_result","agentInvoked":true,"status":"completed","sessionSettled":true}`,
		`{"type":"session_settled"}`,
	)
	ev, out = h.take()
	wantKinds(t, ev)
	wantFrames(t, out, `{"type":"get_state","id":"gorca-4"}`)

	h.feed(`{"id":"gorca-4","type":"response","command":"get_state","success":true,"data":{"model":{"id":"gpt-6.1-sol","provider":"openai-codex"},"thinkingLevel":"low","configuredThinkingLevel":"auto","isStreaming":false,"isCompacting":false,"sessionFile":"/home/u/.pi/agent/sessions/s1.jsonl","queuedMessageCount":0,"hasPendingAsyncWork":false,"isSettled":true}}`)
	ev, _ = h.take()
	// The level "auto" resolved to is not a choice in force: no catalog change.
	wantKinds(t, ev, agentwire.TurnEnded)
	e := ended(t, ev)
	if e.Outcome != agentwire.Completed || e.Usage == nil || *e.Usage.CacheReadTokens != 20776 {
		t.Fatalf("ended %+v", e)
	}
}

func TestOmpAgentEndAloneEndsTheTurn(t *testing.T) {
	h := running(t)
	h.feed(`{"type":"agent_end","messages":[]}`, stateReply("gorca-3", piIdle))
	ev, _ := h.take()
	if e := ended(t, ev); e.Outcome != agentwire.Completed {
		t.Fatalf("ended %+v", e)
	}
}

func TestBusyIdleCheckWaitsForNextSettle(t *testing.T) {
	h := running(t)
	h.feed(`{"type":"agent_settled"}`, stateReply("gorca-3", piBusy))
	ev, out := h.take()
	wantKinds(t, ev)
	wantFrames(t, out, `{"type":"get_state","id":"gorca-3"}`)

	h.feed(stateReply("gorca-3", piIdle)) // a duplicate answer must not count
	if ev, _ := h.take(); len(ev) != 0 {
		t.Fatalf("spent check gave %v", kinds(ev))
	}

	h.feed(`{"type":"agent_settled"}`, `{"id":"gorca-4","type":"response","command":"get_state","success":true,"data":{"isStreaming":false,"isCompacting":false,"sessionFile":"/s","pendingMessageCount":1}}`)
	ev, out = h.take()
	wantKinds(t, ev)
	wantFrames(t, out, `{"type":"get_state","id":"gorca-4"}`)

	h.feed(`{"type":"agent_settled"}`, stateReply("gorca-5", piIdle))
	ev, _ = h.take()
	if e := ended(t, ev); e.Outcome != agentwire.Completed {
		t.Fatalf("ended %+v", e)
	}
}

func TestActivityAfterIdleCheckVoidsIt(t *testing.T) {
	h := running(t)
	h.feed(
		`{"type":"agent_settled"}`,
		// A queued follow-up starts before the check is answered.
		`{"type":"agent_start"}`,
		assistantStart,
		stateReply("gorca-3", piIdle),
	)
	ev, _ := h.take()
	wantKinds(t, ev)

	h.feed(`{"type":"agent_settled"}`, stateReply("gorca-4", piIdle))
	ev, _ = h.take()
	ended(t, ev)
}

func TestCompactionEndRechecksASettlingTurn(t *testing.T) {
	h := running(t)
	h.feed(
		`{"type":"agent_settled"}`,
		`{"type":"auto_compaction_start","reason":"threshold"}`,
		`{"id":"gorca-3","type":"response","command":"get_state","success":true,"data":{"isStreaming":false,"isCompacting":true,"sessionFile":"/s"}}`,
		`{"type":"auto_compaction_end","errorMessage":"Summarization failed: 529 overloaded","aborted":false}`,
	)
	ev, out := h.take()
	wantKinds(t, ev, agentwire.ItemUpsert, agentwire.ItemUpsert)
	if ev[0].Item.Tone != agentwire.ToneInfo || ev[0].Item.Text != "Compacting the conversation…" {
		t.Fatalf("start notice %+v", ev[0].Item)
	}
	if ev[1].Item.Tone != agentwire.ToneWarning || !strings.Contains(ev[1].Item.Text, "529 overloaded") || ev[1].Item.ID == ev[0].Item.ID {
		t.Fatalf("end notice %+v", ev[1].Item)
	}
	wantFrames(t, out, `{"type":"get_state","id":"gorca-3"}`, `{"type":"get_state","id":"gorca-4"}`)
	h.feed(stateReply("gorca-4", piIdle))
	ev, _ = h.take()
	ended(t, ev)
}

func TestAssistantErrorFailsTurn(t *testing.T) {
	h := running(t)
	h.feed(
		assistantStart,
		`{"type":"message_end","message":{"role":"assistant","content":[],"usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"total":0}},"stopReason":"error","errorMessage":"fetch failed"}}`,
		`{"type":"agent_end","messages":[]}`,
		`{"type":"agent_settled"}`,
		stateReply("gorca-4", piIdle),
	)
	ev, _ := h.take()
	if e := ended(t, ev); e.Outcome != agentwire.Failed || e.Error != "fetch failed" {
		t.Fatalf("ended %+v", e)
	}
}

func TestRetriedErrorThatRecoversCompletes(t *testing.T) {
	h := running(t)
	h.feed(
		assistantStart,
		`{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"529 overloaded"}}`,
		`{"type":"auto_retry_start","attempt":1,"maxAttempts":3,"delayMs":2000,"errorMessage":"529 overloaded"}`,
		assistantStart,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"ok"}],"stopReason":"stop"}}`,
		`{"type":"auto_retry_end","success":true,"attempt":1}`,
		`{"type":"agent_settled"}`,
		stateReply("gorca-3", piIdle),
	)
	ev, _ := h.take()
	wantKinds(t, ev, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.TurnEnded)
	if it := ev[0].Item; it.Kind != agentwire.ItemNotice || it.Text != "Retrying: 529 overloaded" {
		t.Fatalf("retry notice %+v", it)
	}
	if e := ev[2]; e.Outcome != agentwire.Completed || e.Error != "" {
		t.Fatalf("ended %+v", e)
	}
}

func TestExhaustedRetryFailsTurn(t *testing.T) {
	h := running(t)
	h.feed(
		`{"type":"auto_retry_end","success":false,"attempt":3,"finalError":"529 overloaded after 3 attempts"}`,
		`{"type":"agent_settled"}`,
		stateReply("gorca-3", piIdle),
	)
	ev, _ := h.take()
	if e := ended(t, ev); e.Outcome != agentwire.Failed || e.Error != "529 overloaded after 3 attempts" {
		t.Fatalf("ended %+v", e)
	}
}

func TestPromptRejectedForSignIn(t *testing.T) {
	h := started(t)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "Reply exactly SIGNED_OUT_CHECK."}, agentwire.Options{})
	h.feed(`{"type":"response","command":"prompt","success":false,"error":"No API key found for the selected model.\n\nUse /login to log into a provider via OAuth or API key. See:\n  /opt/pi/docs/providers.md\n  /opt/pi/docs/models.md"}`)
	ev, out := h.take()
	e := ended(t, ev)
	if e.Outcome != agentwire.Failed || e.Error != "Pi has no signed-in model provider. Run `pi` in a terminal and use /login. (No API key found for the selected model.)" {
		t.Fatalf("ended %+v", e)
	}
	wantFrames(t, out)
}

func TestPromptRejectedForOtherReason(t *testing.T) {
	h := started(t)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "x"}, agentwire.Options{})
	h.feed(`{"type":"response","command":"prompt","success":false,"error":"Agent is compacting"}`)
	ev, _ := h.take()
	if e := ended(t, ev); e.Outcome != agentwire.Failed || !strings.Contains(e.Error, "Agent is compacting") || strings.Contains(e.Error, "/login") {
		t.Fatalf("ended %+v", e)
	}
}

func TestCommandOnlyPromptCompletes(t *testing.T) {
	for _, reply := range []string{
		`{"type":"response","command":"prompt","success":true,"data":{"disposition":"handled"}}`,
		`{"type":"response","command":"prompt","success":true,"data":{"agentInvoked":false}}`,
	} {
		h := started(t)
		h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "/qa-dialogs"}, agentwire.Options{})
		h.feed(reply)
		ev, _ := h.take()
		if e := ended(t, ev); e.Outcome != agentwire.Completed {
			t.Fatalf("%s: ended %+v", reply, e)
		}
	}
}

func TestDialogsAnswerInKind(t *testing.T) {
	h := started(t)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "/qa-dialogs"}, agentwire.Options{})

	// Dialogs arrive before the prompt is acknowledged.
	h.feed(`{"type":"extension_ui_request","id":"00000000-0000-4000-8000-000000000004","method":"confirm","title":"RPC capture confirm","message":"Continue the capture?"}`)
	ev, out := h.take()
	wantKinds(t, ev, agentwire.PromptOpened)
	wantFrames(t, out)
	p := ev[0].Prompt
	wantOptions := []agentwire.PromptOption{{ID: "yes", Label: "Yes", Intent: agentwire.AllowOnce}, {ID: "no", Label: "No", Intent: agentwire.RejectOnce}}
	if p.Kind != agentwire.PromptApproval || p.Title != "RPC capture confirm" || p.Detail != "Continue the capture?" || !reflect.DeepEqual(p.Options, wantOptions) || p.RequestID != ev[0].RequestID {
		t.Fatalf("confirm prompt %+v", p)
	}
	wantFrames(t, h.d.Answer(agentwire.Answer{RequestID: p.RequestID, OptionID: "yes"}),
		`{"type":"extension_ui_response","id":"00000000-0000-4000-8000-000000000004","confirmed":true}`)
	if again := h.d.Answer(agentwire.Answer{RequestID: p.RequestID, OptionID: "yes"}); again != nil {
		t.Fatalf("second answer wrote %v", again)
	}

	// A numeric id is answered as a number.
	h.feed(`{"type":"extension_ui_request","id":7,"method":"confirm","title":"Delete?"}`)
	ev, _ = h.take()
	wantFrames(t, h.d.Answer(agentwire.Answer{RequestID: ev[0].RequestID, OptionID: "no"}),
		`{"type":"extension_ui_response","id":7,"confirmed":false}`)

	h.feed(`{"type":"extension_ui_request","id":8,"method":"select","title":"RPC capture select","options":["Alpha","Beta",""]}`)
	ev, _ = h.take()
	wantKinds(t, ev, agentwire.PromptOpened)
	p = ev[0].Prompt
	if p.Kind != agentwire.PromptQuestion || len(p.Questions) != 1 {
		t.Fatalf("select prompt %+v", p)
	}
	q := p.Questions[0]
	if !reflect.DeepEqual(q.Options, []agentwire.QuestionOption{{ID: "option-0", Label: "Alpha"}, {ID: "option-1", Label: "Beta"}, {ID: "option-2", Label: "Empty value"}}) || q.FreeText || q.Text != "RPC capture select" {
		t.Fatalf("select question %+v", q)
	}
	wantFrames(t, h.d.Answer(agentwire.Answer{RequestID: p.RequestID, Answers: []agentwire.QuestionAnswer{{QuestionID: q.ID, OptionIDs: []string{"option-1"}}}}),
		`{"type":"extension_ui_response","id":8,"value":"Beta"}`)

	h.feed(`{"type":"extension_ui_request","id":"u-6","method":"input","title":"RPC capture input","placeholder":"Type a value"}`)
	ev, _ = h.take()
	q = ev[0].Prompt.Questions[0]
	if !q.FreeText || q.Multiline || len(q.Options) != 0 {
		t.Fatalf("input question %+v", q)
	}
	// An empty value is an answer, not a dismissal.
	wantFrames(t, h.d.Answer(agentwire.Answer{RequestID: ev[0].RequestID, Answers: []agentwire.QuestionAnswer{{QuestionID: q.ID}}}),
		`{"type":"extension_ui_response","id":"u-6","value":""}`)

	h.feed(`{"type":"extension_ui_request","id":"u-7","method":"editor","title":"RPC capture editor","prefill":"one\ntwo"}`)
	ev, _ = h.take()
	q = ev[0].Prompt.Questions[0]
	if !q.FreeText || !q.Multiline || q.Initial != "one\ntwo" {
		t.Fatalf("editor question %+v", q)
	}
	wantFrames(t, h.d.Answer(agentwire.Answer{RequestID: ev[0].RequestID, Answers: []agentwire.QuestionAnswer{{QuestionID: q.ID, Text: "one\nchanged line end"}}}),
		`{"type":"extension_ui_response","id":"u-7","value":"one\nchanged line end"}`)

	h.feed(`{"type":"extension_ui_request","id":"u-8","method":"input","title":"Name?"}`)
	ev, _ = h.take()
	wantFrames(t, h.d.Answer(agentwire.Answer{RequestID: ev[0].RequestID, Cancelled: true}),
		`{"type":"extension_ui_response","id":"u-8","cancelled":true}`)

	// Decorations want no reply; a method the driver cannot show is refused at once.
	h.feed(
		`{"type":"extension_ui_request","id":"u-9","method":"notify","message":"{\"yes\":true}","notifyType":"info"}`,
		`{"type":"extension_ui_request","id":"u-10","method":"custom","component":"x"}`,
	)
	ev, out = h.take()
	wantKinds(t, ev)
	wantFrames(t, out, `{"type":"extension_ui_response","id":"u-10","cancelled":true}`)

	h.feed(`{"type":"response","command":"prompt","success":true,"data":{"disposition":"handled"}}`)
	ev, out = h.take()
	wantKinds(t, ev, agentwire.TurnEnded)
	wantFrames(t, out)
}

func TestTurnEndCancelsOpenDialogs(t *testing.T) {
	h := running(t)
	h.feed(`{"type":"extension_ui_request","id":"u-1","method":"confirm","title":"Proceed?"}`)
	opened, _ := h.take()
	h.feed(`{"type":"agent_settled"}`, stateReply("gorca-3", piIdle))
	ev, out := h.take()
	wantKinds(t, ev, agentwire.PromptClosed, agentwire.TurnEnded)
	if ev[0].RequestID != opened[0].RequestID {
		t.Fatalf("closed %q, opened %q", ev[0].RequestID, opened[0].RequestID)
	}
	wantFrames(t, out, `{"type":"get_state","id":"gorca-3"}`, `{"type":"extension_ui_response","id":"u-1","cancelled":true}`)
}

func TestInterruptCancelsDialogsAndEndsCancelled(t *testing.T) {
	h := running(t)
	h.feed(
		`{"type":"tool_execution_start","toolCallId":"c8|c9","toolName":"bash","args":{"command":"printf capture-start; sleep 20","timeout":25}}`,
		`{"type":"extension_ui_request","id":"u-1","method":"confirm","title":"Proceed?"}`,
		`{"type":"extension_ui_request","id":2,"method":"input","title":"Why?"}`,
	)
	opened, _ := h.take()

	wantFrames(t, h.d.Interrupt(),
		`{"type":"extension_ui_response","id":"u-1","cancelled":true}`,
		`{"type":"extension_ui_response","id":2,"cancelled":true}`,
		`{"type":"abort","id":"gorca-3"}`)
	if late := h.d.Answer(agentwire.Answer{RequestID: opened[1].RequestID, OptionID: "yes"}); late != nil {
		t.Fatalf("answer to a cancelled dialog wrote %v", late)
	}

	// Pi's own order after an abort: the tool fails, the run ends with an
	// aborted assistant message, and the abort is answered last.
	h.feed(
		`{"type":"tool_execution_end","toolCallId":"c8|c9","toolName":"bash","result":{"content":[{"type":"text","text":"capture-start\n\nCommand aborted"}],"details":{}},"isError":true}`,
		`{"type":"message_start","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"The operation was aborted."}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"The operation was aborted."}}`,
		`{"type":"turn_end","message":{"role":"assistant","content":[]}}`,
		`{"type":"agent_end","messages":[]}`,
		`{"type":"agent_settled"}`,
		`{"id":"gorca-3","type":"response","command":"abort","success":true}`,
	)
	ev, out := h.take()
	wantKinds(t, ev, agentwire.PromptClosed, agentwire.PromptClosed, agentwire.ItemUpsert)
	if ev[0].RequestID != opened[1].RequestID || ev[1].RequestID != opened[2].RequestID {
		t.Fatalf("closed %q %q", ev[0].RequestID, ev[1].RequestID)
	}
	if ev[2].Item.Tool.Status != agentwire.ToolFailed {
		t.Fatalf("aborted tool %+v", ev[2].Item.Tool)
	}
	wantFrames(t, out, `{"type":"get_state","id":"gorca-4"}`, `{"type":"get_state","id":"gorca-5"}`)

	h.feed(stateReply("gorca-5", piIdle))
	ev, _ = h.take()
	if e := ended(t, ev); e.Outcome != agentwire.Cancelled || e.Error != "" {
		t.Fatalf("ended %+v", e)
	}
	if again := h.d.Interrupt(); again != nil {
		t.Fatalf("interrupt without a turn wrote %v", again)
	}
}

func TestInterruptWithNothingRunningEndsOnAbortReply(t *testing.T) {
	h := started(t)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "x"}, agentwire.Options{})
	wantFrames(t, h.d.Interrupt(), `{"type":"abort","id":"gorca-3"}`)
	h.feed(`{"id":"gorca-3","type":"response","command":"abort","success":true}`)
	_, out := h.take()
	wantFrames(t, out, `{"type":"get_state","id":"gorca-4"}`)
	h.feed(stateReply("gorca-4", piIdle))
	ev, _ := h.take()
	if e := ended(t, ev); e.Outcome != agentwire.Cancelled {
		t.Fatalf("ended %+v", e)
	}
}

func TestInterruptOfHeldTurnNeverWritesThePrompt(t *testing.T) {
	h := &harness{t: t, d: New()}
	h.d.Start(agentwire.Options{})
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, agentwire.Options{Model: "openai-codex/gpt-5.5"})
	wantFrames(t, h.d.Interrupt())
	h.feed(piState)
	ev, out := h.take()
	wantKinds(t, ev, agentwire.SessionBound, agentwire.TurnEnded)
	if ev[1].Outcome != agentwire.Cancelled {
		t.Fatalf("ended %+v", ev[1])
	}
	wantFrames(t, out)
}

func TestStateRestoreMidTurn(t *testing.T) {
	h := running(t)
	h.feed(
		assistantStart,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Half a "}}`,
		`{"type":"tool_execution_start","toolCallId":"t1","toolName":"bash","args":{"command":"make"}}`,
		`{"type":"extension_ui_request","id":41,"method":"select","title":"Target?","options":["dev","prod"]}`,
	)
	before, _ := h.take()
	requestID := before[len(before)-1].RequestID

	saved, err := h.d.State()
	if err != nil {
		t.Fatal(err)
	}
	h.d = New()
	if err := h.d.Restore(saved); err != nil {
		t.Fatal(err)
	}

	wantFrames(t, h.d.Answer(agentwire.Answer{RequestID: requestID, Answers: []agentwire.QuestionAnswer{{OptionIDs: []string{"option-1"}}}}),
		`{"type":"extension_ui_response","id":41,"value":"prod"}`)
	h.feed(
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"sentence."}}`,
		`{"type":"tool_execution_end","toolCallId":"t1","toolName":"bash","result":{"content":[{"type":"text","text":"built"}]},"isError":false}`,
		`{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"stream cut"}}`,
		`{"type":"agent_settled"}`,
	)
	ev, out := h.take()
	wantKinds(t, ev, agentwire.TextDelta, agentwire.ItemUpsert, agentwire.ItemUpsert)
	if ev[0].ItemID != "m1:m1:0:assistant" {
		t.Fatalf("delta row %q", ev[0].ItemID)
	}
	wantTool := agentwire.Tool{Name: "bash", Input: json.RawMessage(`{"command":"make"}`), Status: agentwire.ToolCompleted, Output: "built"}
	if it := ev[1].Item; it.ID != "tool:t1" || !reflect.DeepEqual(*it.Tool, wantTool) {
		t.Fatalf("tool row %+v", *it.Tool)
	}
	// The message listed no content: the row closes with what was streamed
	// on both sides of the restore.
	if it := ev[2].Item; it.ID != "m1:m1:0:assistant" || it.Text != "Half a sentence." || it.Streaming {
		t.Fatalf("closed row %+v", it)
	}
	// Request ids continue after those spent before the restore.
	wantFrames(t, out, `{"type":"get_state","id":"gorca-3"}`)
	h.feed(stateReply("gorca-3", piIdle))
	ev, _ = h.take()
	if e := ended(t, ev); e.Outcome != agentwire.Failed || e.Error != "stream cut" {
		t.Fatalf("ended %+v", e)
	}
}

func TestStateRestoreKeepsHeldTurn(t *testing.T) {
	d := New()
	d.Launch(agentwire.Options{AddDirs: []string{"/extra"}})
	d.Start(agentwire.Options{AddDirs: []string{"/extra"}})
	d.Turn(agentwire.Turn{MessageID: "m1", Text: "held", Images: []agentwire.Image{{MimeType: "image/png", Data: []byte{1, 2, 3}}}}, agentwire.Options{AddDirs: []string{"/extra"}})
	saved, err := d.State()
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, d: New()}
	if err := h.d.Restore(saved); err != nil {
		t.Fatal(err)
	}
	if h.d.Stale(agentwire.Options{AddDirs: []string{"/extra"}, Model: "x/y", Effort: "high"}) {
		t.Fatal("stale under the launch dirs")
	}
	if !h.d.Stale(agentwire.Options{AddDirs: []string{"/extra", "/more"}}) {
		t.Fatal("not stale under other dirs")
	}
	h.feed(piState)
	_, out := h.take()
	wantFrames(t, out, `{"type":"prompt","message":"held","images":[{"type":"image","data":"AQID","mimeType":"image/png"}],"streamingBehavior":"followUp"}`)
	if err := h.d.Restore([]byte(`{"Seq":`)); err == nil {
		t.Fatal("restore of cut state gave no error")
	}
}

func TestExitedFailsOpenTurn(t *testing.T) {
	h := running(t)
	h.feed(
		`{"type":"tool_execution_start","toolCallId":"t1","toolName":"bash","args":{"command":"make"}}`,
		`{"type":"extension_ui_request","id":"u-1","method":"confirm","title":"Proceed?"}`,
	)
	h.take()
	ev := h.d.Exited("warming up\n\nError: ENOSPC: no space left on device\n   \n")
	wantKinds(t, ev, agentwire.ItemUpsert, agentwire.PromptClosed, agentwire.TurnEnded)
	if ev[0].Item.Tool.Status != agentwire.ToolFailed {
		t.Fatalf("open tool %+v", ev[0].Item.Tool)
	}
	if e := ev[2]; e.Outcome != agentwire.Failed || e.Error != "Pi exited: warming up Error: ENOSPC: no space left on device" {
		t.Fatalf("ended %+v", e)
	}
	if again := h.d.Exited("more"); again != nil {
		t.Fatalf("second exit gave %v", kinds(again))
	}
}

func TestExitedWithoutStderrOrTurn(t *testing.T) {
	h := running(t)
	ev := h.d.Exited(" \n")
	if e := ended(t, ev); e.Outcome != agentwire.Failed || e.Error != "Pi exited before the turn finished." {
		t.Fatalf("ended %+v", e)
	}
	if ev := started(t).d.Exited("boom"); ev != nil {
		t.Fatalf("exit without a turn gave %v", kinds(ev))
	}
	long := running(t).d.Exited(strings.Repeat("é", 2000))
	if n := len([]rune(ended(t, long).Error)); n > 420 {
		t.Fatalf("error of %d runes", n)
	}
}

func TestApplyIgnoresWhatItDoesNotModel(t *testing.T) {
	h := running(t)
	h.feed(
		``, `not json`, `[1,2]`, `"text"`, `null`, `42`, `{"type":7}`, `{"type":"message_update","assistantMessageEvent":"x"}`,
		`{"type":"message_end","message":"oops"}`, `{"type":"tool_execution_end","toolCallId":{"a":1}}`,
		`{"type":"queue_update","steering":[],"followUp":[]}`, `{"type":"available_commands_update","commands":[]}`,
		`{"id":"q99","type":"response","command":"get_messages","success":true,"data":{"messages":[]}}`,
		`{"type":"response","id":5,"command":"get_state","success":true}`,
		`{"type":"extension_ui_request","method":"confirm","title":"no id"}`,
		`{"type":"extension_ui_request","id":"s","method":"select","title":"t","options":"Alpha"}`,
	)
	ev, out := h.take()
	wantKinds(t, ev)
	wantFrames(t, out, `{"type":"extension_ui_response","id":"s","cancelled":true}`)
}

func TestEventsOutsideATurnMakeNoRows(t *testing.T) {
	h := started(t)
	h.feed(
		assistantStart,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"x"}}`,
		`{"type":"tool_execution_start","toolCallId":"t1","toolName":"bash","args":{}}`,
		`{"type":"agent_settled"}`,
	)
	ev, out := h.take()
	wantKinds(t, ev)
	wantFrames(t, out)
}

func TestModelProbe(t *testing.T) {
	p := ModelProbe()
	if !reflect.DeepEqual(p.Args, []string{"--mode", "rpc", "--no-session"}) {
		t.Fatalf("args %v", p.Args)
	}
	if want := `{"type":"get_state","id":"gorca-probe-state"}` + "\n" + `{"type":"get_available_models","id":"gorca-probe-models"}` + "\n"; p.Stdin != want {
		t.Fatalf("stdin %q", p.Stdin)
	}
}

func effortIDs(m agentwire.Model) string {
	ids := make([]string, len(m.Efforts))
	for i, c := range m.Efforts {
		ids[i] = c.ID
	}
	return strings.Join(ids, ",")
}

func TestParseModelsThinkingLevelMap(t *testing.T) {
	stdout := strings.Join([]string{
		`{"id":"gorca-probe-state","type":"response","command":"get_state","success":true,"data":{"model":{"id":"gpt-6.1-sol","provider":"openai-codex"},"thinkingLevel":"medium","isStreaming":false,"isCompacting":false,"sessionFile":""}}`,
		`{"type":"extension_ui_request","id":"u","method":"setStatus","statusKey":"x"}`,
		`Warning: not json`,
		strings.Replace(piModels, `"gorca-2"`, `"gorca-probe-models"`, 1),
		``,
	}, "\n")
	c, err := ParseModels([]byte(stdout))
	if err != nil {
		t.Fatal(err)
	}
	if c.Model != "openai-codex/gpt-6.1-sol" || c.Effort != "medium" || len(c.Models) != 3 {
		t.Fatalf("catalog %+v", c)
	}
	want := []struct{ id, label, efforts string }{
		// xhigh only because the map names it; max is absent from the map.
		{"openai-codex/gpt-5.5", "GPT-5.5", "off,minimal,low,medium,high,xhigh"},
		// off is mapped to null: the model cannot stop thinking.
		{"openai-codex/gpt-6.1-sol", "GPT-6.1 Sol", "minimal,low,medium,high,xhigh,max"},
		{"router/org/plain", "org/plain", ""},
	}
	for i, w := range want {
		m := c.Models[i]
		if m.ID != w.id || m.Label != w.label || effortIDs(m) != w.efforts {
			t.Fatalf("model %d: %s %q [%s], want %+v", i, m.ID, m.Label, effortIDs(m), w)
		}
	}
	if c.Models[0].Efforts[5].Label != "Extra high" {
		t.Fatalf("effort label %q", c.Models[0].Efforts[5].Label)
	}
}

func TestParseModelsOmpThinkingEfforts(t *testing.T) {
	stdout := `{"type":"ready","protocolVersion":1}
{"id":"gorca-probe-state","type":"response","command":"get_state","success":true,"data":{"model":{"id":"gpt-6.2-sol","provider":"openai-codex"},"thinkingLevel":"high","configuredThinkingLevel":"auto","sessionFile":"/s"}}
{"id":"gorca-probe-models","type":"response","command":"get_available_models","success":true,"data":{"models":[{"id":"claude-fable-5","provider":"anthropic","reasoning":true,"name":"Claude Fable 5","thinking":{"efforts":["low","medium","high","xhigh","max"],"mode":"anthropic-adaptive"}},{"id":"glm-5-2","provider":"zai","reasoning":true,"thinking":{"mode":"effort","efforts":["high","max"],"defaultLevel":"high"}},{"id":"plain","provider":"zai","reasoning":true,"thinking":null},{"id":"mute","provider":"zai","thinking":{"efforts":["low"]}}]}}
`
	c, err := ParseModels([]byte(stdout))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range c.Models {
		got[m.ID] = effortIDs(m)
	}
	want := map[string]string{
		"anthropic/claude-fable-5": "off,low,medium,high,xhigh,max",
		"zai/glm-5-2":              "off,high,max",
		"zai/plain":                "off,minimal,low,medium,high",
		"zai/mute":                 "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("efforts %v, want %v", got, want)
	}
	if c.Model != "openai-codex/gpt-6.2-sol" || c.Effort != "high" {
		t.Fatalf("configured %q %q", c.Model, c.Effort)
	}
}

func TestParseModelsErrors(t *testing.T) {
	signedOut := `{"id":"gorca-probe-state","type":"response","command":"get_state","success":true,"data":{"model":{"id":"unknown","provider":"unknown"},"thinkingLevel":"off","sessionFile":"/s"}}`
	signedIn := `{"id":"gorca-probe-state","type":"response","command":"get_state","success":true,"data":{"model":{"id":"m","provider":"p"},"sessionFile":"/s"}}`
	for name, tc := range map[string]struct {
		stdout string
		signIn bool
	}{
		"signed out, empty list": {signedOut + "\n" + `{"id":"gorca-probe-models","type":"response","command":"get_available_models","success":true,"data":{"models":[]}}`, true},
		"signed out, no reply":   {signedOut, true},
		"empty list":             {signedIn + "\n" + `{"id":"gorca-probe-models","type":"response","command":"get_available_models","success":true,"data":{"models":[]}}`, false},
		"refused":                {signedIn + "\n" + `{"id":"gorca-probe-models","type":"response","command":"get_available_models","success":false,"error":"registry unreadable"}`, false},
		"no output":              {"", false},
	} {
		c, err := ParseModels([]byte(tc.stdout))
		if err == nil {
			t.Fatalf("%s: no error, catalog %+v", name, c)
		}
		if got := strings.Contains(err.Error(), "/login"); got != tc.signIn {
			t.Fatalf("%s: error %q, sign-in wording %v", name, err, got)
		}
	}
	if _, err := ParseModels([]byte(`{"id":"gorca-probe-models","type":"response","command":"get_available_models","success":false,"error":"registry unreadable"}`)); err == nil || !strings.Contains(err.Error(), "registry unreadable") {
		t.Fatalf("refusal error %v", err)
	}
}
