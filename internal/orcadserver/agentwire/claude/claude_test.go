package claude

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

const session = "00000000-0000-4000-8000-00000000c1a0"

const initFrame = `{"type":"system","subtype":"init","cwd":"/tmp/scrubbed-cwd","session_id":"00000000-0000-4000-8000-00000000c1a0","tools":[],"mcp_servers":[],"model":"claude-opus-5-5[1m]","permissionMode":"default","apiKeySource":"none","claude_code_version":"2.1.280","capabilities":["interrupt_receipt_v1"],"uuid":"31b93145-d113-4141-adb1-2174b07845cd"}`

const idleFrame = `{"type":"system","subtype":"session_state_changed","state":"idle","uuid":"872b9aaa-c8b1-4df0-b052-2699c08379eb","session_id":"00000000-0000-4000-8000-00000000c1a0"}`

const successResult = `{"type":"result","subtype":"success","is_error":false,"duration_api_ms":11022,"stop_reason":"end_turn","session_id":"00000000-0000-4000-8000-00000000c1a0","total_cost_usd":0.0536815,"usage":{"input_tokens":10,"cache_creation_input_tokens":22868,"cache_read_input_tokens":5,"output_tokens":131,"output_tokens_details":{"thinking_tokens":103}},"terminal_reason":"completed","result":"done","uuid":"9736f712-8292-41be-bd62-305600000000"}`

const bashPermission = `{"type":"control_request","request_id":"f55de2cf-c186-4638-9e9c-b496e9c5724a","request":{"subtype":"can_use_tool","tool_name":"Bash","display_name":"Bash","input":{"command":"touch c9-probe-fg.txt","description":"Create empty probe file"},"description":"Create empty probe file","permission_suggestions":[{"type":"addRules","rules":[{"toolName":"Bash","ruleContent":"touch c9-probe-fg.txt"}],"behavior":"allow","destination":"localSettings"},{"type":"setMode","mode":"acceptEdits","destination":"session"}],"blocked_path":"/Users/user/work/c9-probe-fg.txt","tool_use_id":"toolu_01FhwxeGHaF27KdU7vjJAxB5","agent_id":"a8365f73bf5e489cb"}}`

// harness drives one driver and collects what it reports.
type harness struct {
	t      *testing.T
	d      agentwire.Driver
	events []agentwire.Event
	out    []string
}

func start(t *testing.T, o agentwire.Options) *harness {
	t.Helper()
	h := &harness{t: t, d: New()}
	h.d.Launch(o)
	if frames := h.d.Start(o); len(frames) != 0 {
		t.Fatalf("Start wrote %v, want nothing", frames)
	}
	return h
}

// feed applies lines and returns the events and frames of those lines only.
func (h *harness) feed(lines ...string) ([]agentwire.Event, []string) {
	h.t.Helper()
	var events []agentwire.Event
	var out []string
	for _, line := range lines {
		e, o := h.d.Apply([]byte(line))
		events = append(events, e...)
		out = append(out, o...)
	}
	h.events = append(h.events, events...)
	h.out = append(h.out, out...)
	return events, out
}

func (h *harness) turn(id, text string, o agentwire.Options) []string {
	h.t.Helper()
	return h.d.Turn(agentwire.Turn{MessageID: id, Text: text}, o)
}

func decode(t *testing.T, frame string) map[string]any {
	t.Helper()
	if strings.Contains(frame, "\n") {
		t.Fatalf("frame spans lines: %q", frame)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(frame), &v); err != nil {
		t.Fatalf("frame is not JSON: %v: %s", err, frame)
	}
	return v
}

// reply is the payload of the control response in frame for requestID.
func reply(t *testing.T, frame, requestID string) map[string]any {
	t.Helper()
	v := decode(t, frame)
	resp, _ := v["response"].(map[string]any)
	if v["type"] != "control_response" || resp["subtype"] != "success" || resp["request_id"] != requestID {
		t.Fatalf("not a success response to %s: %s", requestID, frame)
	}
	payload, _ := resp["response"].(map[string]any)
	return payload
}

func ofKind(events []agentwire.Event, kind agentwire.EventKind) []agentwire.Event {
	var out []agentwire.Event
	for _, e := range events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// rows folds events into the timeline a client would hold.
func rows(events []agentwire.Event) (order []string, byID map[string]agentwire.Item) {
	byID = map[string]agentwire.Item{}
	for _, e := range events {
		switch e.Kind {
		case agentwire.TextDelta:
			row, ok := byID[e.ItemID]
			if !ok {
				order = append(order, e.ItemID)
				row = agentwire.Item{ID: e.ItemID, Kind: agentwire.ItemAssistant, Streaming: true}
				if e.Channel == agentwire.ChannelReasoning {
					row.Kind = agentwire.ItemReasoning
				}
			}
			row.Text += e.Text
			byID[e.ItemID] = row
		case agentwire.ItemUpsert:
			if _, ok := byID[e.Item.ID]; !ok {
				order = append(order, e.Item.ID)
			}
			byID[e.Item.ID] = *e.Item
		}
	}
	return order, byID
}

func onlyEnd(t *testing.T, events []agentwire.Event) agentwire.Event {
	t.Helper()
	ends := ofKind(events, agentwire.TurnEnded)
	if len(ends) != 1 {
		t.Fatalf("got %d TurnEnded, want 1: %+v", len(ends), events)
	}
	return ends[0]
}

func TestLaunchArgs(t *testing.T) {
	fast := true
	l := New().Launch(agentwire.Options{
		Model: "opus", Effort: "high", Fast: &fast, Permission: agentwire.PermissionAcceptEdits,
		AddDirs: []string{"/a", "/b"}, ResumeID: session,
	})
	want := []string{
		"--output-format", "stream-json", "--verbose", "--input-format", "stream-json",
		"--effort", "high", "--model", "opus", "--permission-prompt-tool", "stdio",
		"--resume", session, "--setting-sources", "user,project,local",
		"--permission-mode", "acceptEdits", "--include-partial-messages",
		"--add-dir", "/a", "--add-dir", "/b", "--replay-user-messages",
		"--settings", `{"fastMode":true}`,
	}
	if !slices.Equal(l.Args, want) {
		t.Errorf("args:\n got %q\nwant %q", l.Args, want)
	}
	if l.Env["CLAUDE_CODE_ENTRYPOINT"] != "gorca" || l.Env["CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS"] != "1" {
		t.Errorf("env = %v", l.Env)
	}

	full := New().Launch(agentwire.Options{Permission: agentwire.PermissionFullAccess}).Args
	if !slices.Contains(full, "--dangerously-skip-permissions") || slices.Contains(full, "--permission-mode") {
		t.Errorf("full access args = %q", full)
	}
	own := New().Launch(agentwire.Options{}).Args
	if slices.Contains(own, "--permission-mode") || slices.Contains(own, "--dangerously-skip-permissions") ||
		slices.Contains(own, "--settings") {
		t.Errorf("own args = %q", own)
	}
}

func TestStreamedTextAndFinalFrameMakeOneRow(t *testing.T) {
	h := start(t, agentwire.Options{})
	frames := h.turn("m1", "hi", agentwire.Options{})
	if len(frames) != 1 {
		t.Fatalf("turn wrote %d frames, want the user frame only", len(frames))
	}
	user := decode(t, frames[0])
	if user["type"] != "user" || user["session_id"] != "" {
		t.Errorf("user frame = %s", frames[0])
	}
	if v, ok := user["parent_tool_use_id"]; !ok || v != nil {
		t.Errorf("parent_tool_use_id = %v, want null", v)
	}
	uuid, _ := user["uuid"].(string)
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(uuid) {
		t.Errorf("uuid = %q", uuid)
	}
	if again := decode(t, New().Turn(agentwire.Turn{MessageID: "m1"}, agentwire.Options{})[0]); again["uuid"] != uuid {
		t.Errorf("uuid is not derived from the message id: %v vs %v", again["uuid"], uuid)
	}

	h.feed(
		initFrame,
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hi"}]},"session_id":"`+session+`","parent_tool_use_id":null,"uuid":"`+uuid+`","isReplay":true}`,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_01A","role":"assistant","content":[]}},"session_id":"`+session+`","parent_tool_use_id":null,"uuid":"e1"}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}},"parent_tool_use_id":null,"uuid":"e2"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Greet "}},"parent_tool_use_id":null,"uuid":"e3"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"briefly."}},"parent_tool_use_id":null,"uuid":"e4"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"scrubbed"}},"parent_tool_use_id":null,"uuid":"e5"}`,
		// Claude Code sends one assistant frame per block, each at content index 0.
		`{"type":"assistant","message":{"model":"claude-opus-5-5","id":"msg_01A","type":"message","role":"assistant","content":[{"type":"thinking","thinking":"Greet briefly.","signature":"scrubbed"}],"stop_reason":null},"parent_tool_use_id":null,"session_id":"`+session+`","uuid":"a1"}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":0},"parent_tool_use_id":null,"uuid":"e6"}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}},"parent_tool_use_id":null,"uuid":"e7"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"\n\n"}},"parent_tool_use_id":null,"uuid":"e8"}`,
	)
	if _, byID := rows(h.events); len(byID) != 1 {
		t.Fatalf("whitespace opened a row: %+v", byID)
	}
	h.feed(
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hello"}},"parent_tool_use_id":null,"uuid":"e9"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":" there"}},"parent_tool_use_id":null,"uuid":"e10"}`,
	)
	if _, byID := rows(h.events); byID["block:msg_01A:1"].Text != "\n\nHello there" || !byID["block:msg_01A:1"].Streaming {
		t.Fatalf("streamed row = %+v", byID["block:msg_01A:1"])
	}
	h.feed(
		`{"type":"assistant","message":{"model":"claude-opus-5-5","id":"msg_01A","type":"message","role":"assistant","content":[{"type":"text","text":"\n\nHello there!"}],"stop_reason":null},"parent_tool_use_id":null,"session_id":"`+session+`","uuid":"a2"}`,
		`{"type":"stream_event","event":{"type":"content_block_stop","index":1},"parent_tool_use_id":null,"uuid":"e11"}`,
		`{"type":"stream_event","event":{"type":"message_stop"},"parent_tool_use_id":null,"uuid":"e12"}`,
		successResult,
		idleFrame,
	)

	order, byID := rows(h.events)
	if !slices.Equal(order, []string{"block:msg_01A:0", "block:msg_01A:1"}) {
		t.Fatalf("rows = %v, want one reasoning and one assistant row", order)
	}
	thinking, text := byID["block:msg_01A:0"], byID["block:msg_01A:1"]
	if thinking.Kind != agentwire.ItemReasoning || thinking.Text != "Greet briefly." || thinking.Streaming {
		t.Errorf("reasoning row = %+v", thinking)
	}
	if text.Kind != agentwire.ItemAssistant || text.Text != "\n\nHello there!" || text.Streaming {
		t.Errorf("assistant row = %+v", text)
	}

	bound := ofKind(h.events, agentwire.SessionBound)
	if len(bound) != 1 || bound[0].ProviderSessionID != session {
		t.Errorf("SessionBound = %+v", bound)
	}
	end := onlyEnd(t, h.events)
	if end.Outcome != agentwire.Completed || end.Error != "" {
		t.Errorf("end = %+v", end)
	}
	u := end.Usage
	if u == nil || *u.InputTokens != 10 || *u.OutputTokens != 131 || *u.CacheReadTokens != 5 ||
		*u.CacheWriteTokens != 22868 || *u.ReasoningTokens != 103 || *u.TotalTokens != 23014 || *u.CostUSD != 0.0536815 {
		t.Errorf("usage = %+v", u)
	}

	// The next user frame names the conversation the CLI bound.
	if next := decode(t, h.turn("m2", "more", agentwire.Options{})[0]); next["session_id"] != session {
		t.Errorf("session_id = %v", next["session_id"])
	}
}

func TestUnfinishedStreamIsClosedAtTurnEnd(t *testing.T) {
	h := start(t, agentwire.Options{})
	h.turn("m1", "count", agentwire.Options{})
	h.feed(
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_01B"}},"parent_tool_use_id":null}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}},"parent_tool_use_id":null}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"one\ntwo"}},"parent_tool_use_id":null}`,
		`{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_streaming","session_id":"`+session+`"}`,
	)
	_, byID := rows(h.events)
	if row := byID["block:msg_01B:0"]; row.Text != "one\ntwo" || row.Streaming {
		t.Errorf("row left streaming: %+v", row)
	}
}

func TestToolUseThenResult(t *testing.T) {
	h := start(t, agentwire.Options{})
	h.turn("m1", "run", agentwire.Options{})
	events, _ := h.feed(
		`{"type":"assistant","message":{"id":"msg_01C","role":"assistant","content":[{"type":"tool_use","id":"toolu_ok","name":"Bash","input":{"command":"touch a.txt","description":"Create"},"caller":{"type":"direct"}}]},"parent_tool_use_id":null,"session_id":"`+session+`","uuid":"u1"}`,
		`{"type":"assistant","message":{"id":"msg_01C","role":"assistant","content":[{"type":"tool_use","id":"toolu_bad","name":"Read","input":{"file_path":"/nope"}}]},"parent_tool_use_id":null,"session_id":"`+session+`","uuid":"u2"}`,
	)
	_, byID := rows(events)
	ok := byID["toolu_ok"]
	if ok.Kind != agentwire.ItemTool || ok.Tool == nil || ok.Tool.Name != "Bash" || ok.Tool.Status != agentwire.ToolRunning ||
		string(ok.Tool.Input) != `{"command":"touch a.txt","description":"Create"}` {
		t.Fatalf("running row = %+v %+v", ok, ok.Tool)
	}

	h.feed(
		`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_ok","type":"tool_result","content":"(Bash completed with no output)","is_error":false}]},"parent_tool_use_id":null,"session_id":"`+session+`","uuid":"u3"}`,
		`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_bad","type":"tool_result","content":[{"type":"text","text":"File does not exist."},{"type":"text","text":"cwd: /tmp"}],"is_error":true}]},"parent_tool_use_id":null,"session_id":"`+session+`","uuid":"u4"}`,
		successResult,
	)
	order, byID := rows(h.events)
	if !slices.Equal(order, []string{"toolu_ok", "toolu_bad"}) {
		t.Fatalf("rows = %v", order)
	}
	ok, bad := byID["toolu_ok"], byID["toolu_bad"]
	if ok.Tool.Status != agentwire.ToolCompleted || ok.Tool.Output != "(Bash completed with no output)" || ok.Tool.Name != "Bash" {
		t.Errorf("completed row = %+v", ok.Tool)
	}
	if bad.Tool.Status != agentwire.ToolFailed || bad.Tool.Output != "File does not exist.\ncwd: /tmp" ||
		bad.Tool.Name != "Read" || string(bad.Tool.Input) != `{"file_path":"/nope"}` {
		t.Errorf("failed row = %+v", bad.Tool)
	}
}

func TestSubAgentFramesCarryParentAndDoNotEndTurn(t *testing.T) {
	const parent = "toolu_01DF3UWnLKgEKcujFQZDvLHD"
	h := start(t, agentwire.Options{})
	h.turn("m1", "delegate", agentwire.Options{})
	h.feed(
		`{"type":"assistant","message":{"id":"msg_capture_1","role":"assistant","content":[{"type":"tool_use","id":"`+parent+`","name":"Agent","input":{"description":"Touch probe file","prompt":"touch it"}}]},"parent_tool_use_id":null,"session_id":"capture-fg-allow","uuid":"b148ef89"}`,
		`{"type":"system","subtype":"task_started","task_id":"a8365f73bf5e489cb","tool_use_id":"`+parent+`","uuid":"9e4bf1f5","session_id":"capture-fg-allow"}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"touch it"}]},"parent_tool_use_id":"`+parent+`","session_id":"capture-fg-allow","uuid":"c1"}`,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_child"}},"parent_tool_use_id":"`+parent+`","uuid":"c2"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"On "}},"parent_tool_use_id":"`+parent+`","uuid":"c3"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"it."}},"parent_tool_use_id":"`+parent+`","uuid":"c4"}`,
		`{"type":"assistant","message":{"id":"msg_child","role":"assistant","content":[{"type":"text","text":"On it."}]},"parent_tool_use_id":"`+parent+`","session_id":"capture-fg-allow","uuid":"c5"}`,
		`{"type":"assistant","message":{"id":"msg_child","role":"assistant","content":[{"type":"tool_use","id":"toolu_01FhwxeGHaF27KdU7vjJAxB5","name":"Bash","input":{"command":"touch c9-probe-fg.txt"}}]},"parent_tool_use_id":"`+parent+`","session_id":"capture-fg-allow","uuid":"c6"}`,
		`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_01FhwxeGHaF27KdU7vjJAxB5","type":"tool_result","content":"(Bash completed with no output)","is_error":false}]},"parent_tool_use_id":"`+parent+`","session_id":"capture-fg-allow","uuid":"20d7e653"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"child done","parent_tool_use_id":"`+parent+`","session_id":"capture-fg-allow"}`,
	)
	if ends := ofKind(h.events, agentwire.TurnEnded); len(ends) != 0 {
		t.Fatalf("a sub-agent result ended the turn: %+v", ends)
	}
	order, byID := rows(h.events)
	if !slices.Equal(order, []string{parent, "block:msg_child:0", "toolu_01FhwxeGHaF27KdU7vjJAxB5"}) {
		t.Fatalf("rows = %v", order)
	}
	if byID[parent].ParentID != "" {
		t.Errorf("root tool has parent %q", byID[parent].ParentID)
	}
	if row := byID["block:msg_child:0"]; row.ParentID != parent || row.Text != "On it." || row.Streaming {
		t.Errorf("child text = %+v", row)
	}
	if row := byID["toolu_01FhwxeGHaF27KdU7vjJAxB5"]; row.ParentID != parent || row.Tool.Status != agentwire.ToolCompleted {
		t.Errorf("child tool = %+v %+v", row, row.Tool)
	}

	h.feed(
		`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"`+parent+`","type":"tool_result","content":[{"type":"text","text":"The command succeeded."}]}]},"parent_tool_use_id":null,"session_id":"capture-fg-allow","uuid":"3d7a03cf"}`,
		successResult,
	)
	_, byID = rows(h.events)
	if tool := byID[parent].Tool; tool.Status != agentwire.ToolCompleted || tool.Output != "The command succeeded." {
		t.Errorf("agent tool = %+v", tool)
	}
	if end := onlyEnd(t, h.events); end.Outcome != agentwire.Completed {
		t.Errorf("end = %+v", end)
	}
}

func openBashPrompt(t *testing.T) (*harness, *agentwire.Prompt) {
	t.Helper()
	h := start(t, agentwire.Options{Permission: agentwire.PermissionAsk})
	h.turn("m1", "touch it", agentwire.Options{Permission: agentwire.PermissionAsk})
	events, out := h.feed(bashPermission)
	if len(out) != 0 {
		t.Fatalf("replied before the user answered: %v", out)
	}
	opened := ofKind(events, agentwire.PromptOpened)
	if len(opened) != 1 || opened[0].Prompt == nil {
		t.Fatalf("events = %+v", events)
	}
	return h, opened[0].Prompt
}

const bashRequestID = "f55de2cf-c186-4638-9e9c-b496e9c5724a"

func TestCanUseToolPrompt(t *testing.T) {
	_, p := openBashPrompt(t)
	if p.RequestID != bashRequestID || p.Kind != agentwire.PromptApproval || p.ToolName != "Bash" ||
		p.Title != "Allow Bash?" || p.Detail != "touch c9-probe-fg.txt" {
		t.Errorf("prompt = %+v", p)
	}
	want := []agentwire.PromptOption{
		{ID: "allow", Label: "Allow", Intent: agentwire.AllowOnce},
		{ID: "allowForSession", Label: "Allow for this session", Intent: agentwire.AllowAlways},
		{ID: "deny", Label: "Deny", Intent: agentwire.RejectOnce},
	}
	if !slices.Equal(p.Options, want) {
		t.Errorf("options = %+v", p.Options)
	}

	// Without suggestions there is nothing to remember for the session.
	h := start(t, agentwire.Options{})
	events, _ := h.feed(`{"type":"control_request","request_id":"r2","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"/tmp/x.txt","content":"x"},"tool_use_id":"toolu_w"}}`)
	q := ofKind(events, agentwire.PromptOpened)[0].Prompt
	if len(q.Options) != 2 || q.Options[0].ID != "allow" || q.Options[1].ID != "deny" || q.Detail != "/tmp/x.txt" {
		t.Errorf("prompt without suggestions = %+v", q)
	}
}

func TestCanUseToolAllow(t *testing.T) {
	h, _ := openBashPrompt(t)
	frames := h.d.Answer(agentwire.Answer{RequestID: bashRequestID, OptionID: "allow"})
	if len(frames) != 1 {
		t.Fatalf("frames = %v", frames)
	}
	want := `{"type":"control_response","response":{"subtype":"success","request_id":"f55de2cf-c186-4638-9e9c-b496e9c5724a","response":{"behavior":"allow","updatedInput":{"command":"touch c9-probe-fg.txt","description":"Create empty probe file"},"toolUseID":"toolu_01FhwxeGHaF27KdU7vjJAxB5"}}}`
	if frames[0] != want {
		t.Errorf("allow frame:\n got %s\nwant %s", frames[0], want)
	}
	if again := h.d.Answer(agentwire.Answer{RequestID: bashRequestID, OptionID: "allow"}); again != nil {
		t.Errorf("answered twice: %v", again)
	}
}

func TestCanUseToolAllowForSession(t *testing.T) {
	h, _ := openBashPrompt(t)
	frames := h.d.Answer(agentwire.Answer{RequestID: bashRequestID, OptionID: "allowForSession"})
	if len(frames) != 1 {
		t.Fatalf("frames = %v", frames)
	}
	payload := reply(t, frames[0], bashRequestID)
	if payload["behavior"] != "allow" || payload["toolUseID"] != "toolu_01FhwxeGHaF27KdU7vjJAxB5" {
		t.Errorf("payload = %v", payload)
	}
	if in, _ := payload["updatedInput"].(map[string]any); in["command"] != "touch c9-probe-fg.txt" {
		t.Errorf("updatedInput = %v", payload["updatedInput"])
	}
	perms, _ := payload["updatedPermissions"].([]any)
	if len(perms) != 2 {
		t.Fatalf("updatedPermissions = %v", payload["updatedPermissions"])
	}
	rule, _ := perms[0].(map[string]any)
	if rule["type"] != "addRules" || rule["behavior"] != "allow" || rule["destination"] != "session" || rule["rules"] == nil {
		t.Errorf("rule = %v", rule)
	}
	if mode, _ := perms[1].(map[string]any); mode["mode"] != "acceptEdits" || mode["destination"] != "session" {
		t.Errorf("mode = %v", mode)
	}
}

func TestCanUseToolDenyAndDismiss(t *testing.T) {
	h, _ := openBashPrompt(t)
	// An option the prompt never offered leaves it open.
	if frames := h.d.Answer(agentwire.Answer{RequestID: bashRequestID, OptionID: "approve"}); frames != nil {
		t.Fatalf("unknown option answered: %v", frames)
	}
	frames := h.d.Answer(agentwire.Answer{RequestID: bashRequestID, OptionID: "deny"})
	want := `{"type":"control_response","response":{"subtype":"success","request_id":"f55de2cf-c186-4638-9e9c-b496e9c5724a","response":{"behavior":"deny","message":"User denied this action.","toolUseID":"toolu_01FhwxeGHaF27KdU7vjJAxB5"}}}`
	if len(frames) != 1 || frames[0] != want {
		t.Errorf("deny frame:\n got %v\nwant %s", frames, want)
	}

	h, _ = openBashPrompt(t)
	frames = h.d.Answer(agentwire.Answer{RequestID: bashRequestID, Cancelled: true})
	if len(frames) != 1 || frames[0] != want {
		t.Errorf("dismiss frame = %v", frames)
	}
}

func TestPromptWithdrawnByCLI(t *testing.T) {
	h, _ := openBashPrompt(t)
	events, out := h.feed(`{"type":"control_cancel_request","request_id":"` + bashRequestID + `"}`)
	if len(out) != 0 {
		t.Errorf("replied to a cancel: %v", out)
	}
	if closed := ofKind(events, agentwire.PromptClosed); len(closed) != 1 || closed[0].RequestID != bashRequestID {
		t.Errorf("events = %+v", events)
	}
	if frames := h.d.Answer(agentwire.Answer{RequestID: bashRequestID, OptionID: "allow"}); frames != nil {
		t.Errorf("answered a withdrawn prompt: %v", frames)
	}
}

func TestTurnEndClosesOpenPrompts(t *testing.T) {
	h, _ := openBashPrompt(t)
	events, out := h.feed(`{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_tools","session_id":"` + session + `"}`)
	if len(events) != 2 || events[0].Kind != agentwire.PromptClosed || events[0].RequestID != bashRequestID ||
		events[1].Kind != agentwire.TurnEnded || events[1].Outcome != agentwire.Cancelled {
		t.Fatalf("events = %+v", events)
	}
	if len(out) != 1 || reply(t, out[0], bashRequestID)["behavior"] != "deny" {
		t.Errorf("out = %v", out)
	}
}

const askQuestion = `{"type":"control_request","request_id":"req-ask","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which database should we use?","header":"Database","options":[{"label":"Postgres","description":"Relational"},{"label":"SQLite","description":"Embedded"}],"multiSelect":false},{"question":"Which features do you want?","header":"Features","options":[{"label":"Auth","description":"Sign in"},{"label":"Search","description":"Full text"}],"multiSelect":true},{"question":"Anything else?","header":"Notes","options":[{"label":"No","description":""}],"multiSelect":false}]},"tool_use_id":"toolu_ask"}}`

func TestAskUserQuestion(t *testing.T) {
	// Questions reach the user even under full access.
	h := start(t, agentwire.Options{Permission: agentwire.PermissionFullAccess})
	h.turn("m1", "plan it", agentwire.Options{Permission: agentwire.PermissionFullAccess})
	events, out := h.feed(askQuestion)
	if len(out) != 0 {
		t.Fatalf("auto-answered a question: %v", out)
	}
	p := ofKind(events, agentwire.PromptOpened)[0].Prompt
	if p.Kind != agentwire.PromptQuestion || len(p.Questions) != 3 {
		t.Fatalf("prompt = %+v", p)
	}
	q0, q1 := p.Questions[0], p.Questions[1]
	if q0.ID != "q0" || q0.Header != "Database" || q0.Text != "Which database should we use?" || q0.Multi || !q0.FreeText ||
		!slices.Equal(q0.Options, []agentwire.QuestionOption{
			{ID: "Postgres", Label: "Postgres", Description: "Relational"},
			{ID: "SQLite", Label: "SQLite", Description: "Embedded"},
		}) {
		t.Errorf("q0 = %+v", q0)
	}
	if q1.ID != "q1" || !q1.Multi {
		t.Errorf("q1 = %+v", q1)
	}

	frames := h.d.Answer(agentwire.Answer{RequestID: "req-ask", Answers: []agentwire.QuestionAnswer{
		{QuestionID: "q0", OptionIDs: []string{"SQLite"}},
		{QuestionID: "q1", OptionIDs: []string{"Auth", "Search"}},
		{QuestionID: "q2", Text: "Keep it small"},
	}})
	if len(frames) != 1 {
		t.Fatalf("frames = %v", frames)
	}
	payload := reply(t, frames[0], "req-ask")
	if payload["behavior"] != "allow" || payload["toolUseID"] != "toolu_ask" {
		t.Errorf("payload = %v", payload)
	}
	in, _ := payload["updatedInput"].(map[string]any)
	if qs, _ := in["questions"].([]any); len(qs) != 3 {
		t.Errorf("questions lost from updatedInput: %v", in)
	}
	answers, _ := in["answers"].(map[string]any)
	want := map[string]any{
		"Which database should we use?": "SQLite",
		"Which features do you want?":   "Auth, Search",
		"Anything else?":                "Keep it small",
	}
	if len(answers) != len(want) {
		t.Fatalf("answers = %v", answers)
	}
	for k, v := range want {
		if answers[k] != v {
			t.Errorf("answers[%q] = %v, want %v", k, answers[k], v)
		}
	}

	// Dismissing tells the agent to stop and wait.
	h.feed(askQuestion)
	frames = h.d.Answer(agentwire.Answer{RequestID: "req-ask", Cancelled: true})
	payload = reply(t, frames[0], "req-ask")
	if payload["behavior"] != "deny" || !strings.Contains(payload["message"].(string), "dismissed these questions") {
		t.Errorf("dismissal = %v", payload)
	}
}

func TestExitPlanMode(t *testing.T) {
	const plan = `{"type":"control_request","request_id":"req-plan","request":{"subtype":"can_use_tool","tool_name":"ExitPlanMode","input":{"plan":"1. Add the driver\n2. Test it"},"permission_suggestions":[{"type":"setMode","mode":"acceptEdits","destination":"session"}],"tool_use_id":"toolu_plan"}}`
	h := start(t, agentwire.Options{Permission: agentwire.PermissionFullAccess})
	events, out := h.feed(plan)
	if len(out) != 0 {
		t.Fatalf("auto-approved a plan: %v", out)
	}
	p := ofKind(events, agentwire.PromptOpened)[0].Prompt
	if p.Kind != agentwire.PromptApproval || p.Detail != "1. Add the driver\n2. Test it" ||
		!slices.Equal(p.Options, []agentwire.PromptOption{
			{ID: "approve", Label: "Approve plan", Intent: agentwire.AllowOnce},
			{ID: "reject", Label: "Keep planning", Intent: agentwire.RejectOnce},
		}) {
		t.Errorf("prompt = %+v", p)
	}
	payload := reply(t, h.d.Answer(agentwire.Answer{RequestID: "req-plan", OptionID: "approve"})[0], "req-plan")
	if payload["behavior"] != "allow" || payload["updatedPermissions"] != nil {
		t.Errorf("approve = %v", payload)
	}

	h.feed(plan)
	payload = reply(t, h.d.Answer(agentwire.Answer{RequestID: "req-plan", OptionID: "reject"})[0], "req-plan")
	if payload["behavior"] != "deny" || !strings.Contains(payload["message"].(string), "keep planning") {
		t.Errorf("reject = %v", payload)
	}
}

func TestFullAccessAutoAllows(t *testing.T) {
	h := start(t, agentwire.Options{Permission: agentwire.PermissionFullAccess})
	h.turn("m1", "touch it", agentwire.Options{Permission: agentwire.PermissionFullAccess})
	events, out := h.feed(bashPermission)
	if len(events) != 0 {
		t.Fatalf("prompted under full access: %+v", events)
	}
	if len(out) != 1 {
		t.Fatalf("out = %v", out)
	}
	payload := reply(t, out[0], bashRequestID)
	in, _ := payload["updatedInput"].(map[string]any)
	if payload["behavior"] != "allow" || in["command"] != "touch c9-probe-fg.txt" || payload["updatedPermissions"] != nil {
		t.Errorf("payload = %v", payload)
	}

	events, out = h.feed(`{"type":"control_request","request_id":"r-ui","request":{"subtype":"can_use_tool","tool_name":"mcp__browser__click","input":{"x":1},"tool_use_id":"toolu_ui","requires_user_interaction":true}}`)
	if len(out) != 0 || len(ofKind(events, agentwire.PromptOpened)) != 1 {
		t.Errorf("a request that needs the user was not asked: events %+v out %v", events, out)
	}
}

func TestOtherControlRequests(t *testing.T) {
	h := start(t, agentwire.Options{})
	_, out := h.feed(
		`{"type":"control_request","request_id":"d1","request":{"subtype":"request_user_dialog","kind":"x"}}`,
		`{"type":"control_request","request_id":"e1","request":{"subtype":"elicitation","mcp_server_name":"s","message":"m","mode":"form"}}`,
		`{"type":"control_request","request_id":"h1","request":{"subtype":"hook_callback","callback_id":"c","input":{}}}`,
		`{"type":"control_request","request_id":"x1","request":{"subtype":"mcp_message","server_name":"s"}}`,
	)
	want := []string{
		`{"type":"control_response","response":{"subtype":"success","request_id":"d1","response":{"behavior":"cancelled"}}}`,
		`{"type":"control_response","response":{"subtype":"success","request_id":"e1","response":{"action":"decline"}}}`,
		`{"type":"control_response","response":{"subtype":"success","request_id":"h1","response":{}}}`,
		`{"type":"control_response","response":{"subtype":"error","request_id":"x1","error":"Unsupported control request subtype: mcp_message"}}`,
	}
	if !slices.Equal(out, want) {
		t.Errorf("replies:\n got %q\nwant %q", out, want)
	}
}

func TestInterruptEndsCancelled(t *testing.T) {
	h := start(t, agentwire.Options{})
	if frames := h.d.Interrupt(); frames != nil {
		t.Errorf("interrupt with no turn wrote %v", frames)
	}
	h.turn("m1", "count to two hundred", agentwire.Options{})
	h.feed(initFrame)
	frames := h.d.Interrupt()
	if len(frames) != 1 {
		t.Fatalf("frames = %v", frames)
	}
	req := decode(t, frames[0])
	body, _ := req["request"].(map[string]any)
	id, _ := req["request_id"].(string)
	if req["type"] != "control_request" || body["subtype"] != "interrupt" || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(id) {
		t.Errorf("interrupt frame = %s", frames[0])
	}
	h.feed(
		`{"type":"control_response","response":{"subtype":"success","request_id":"`+id+`","response":{"still_queued":[]}}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]},"parent_tool_use_id":null,"session_id":"`+session+`","uuid":"ce4fe796-391f-4acc-b37c-49b668682592"}`,
		`{"duration_api_ms":2176,"stop_reason":null,"session_id":"`+session+`","total_cost_usd":0.005256,"usage":{"input_tokens":0,"output_tokens":0},"permission_denials":[],"terminal_reason":"aborted_streaming","is_error":true,"num_turns":1,"subtype":"error_during_execution","type":"result","uuid":"r1"}`,
		`{"type":"command_lifecycle","command_uuid":"d0649b29-11d5-45e7-9034-6fb789e78eda","state":"cancelled","uuid":"24526d3c","session_id":"`+session+`"}`,
		idleFrame,
	)
	end := onlyEnd(t, h.events)
	if end.Outcome != agentwire.Cancelled || end.Error != "" {
		t.Errorf("end = %+v", end)
	}
	if order, _ := rows(h.events); len(order) != 0 {
		t.Errorf("the interrupt echo made rows: %v", order)
	}
}

func TestLateIdleDoesNotEndNextTurn(t *testing.T) {
	h := start(t, agentwire.Options{})
	h.turn("m1", "one", agentwire.Options{})
	h.feed(initFrame, successResult)
	h.turn("m2", "two", agentwire.Options{})
	// The idle frame of the first turn trails its result.
	if events, _ := h.feed(idleFrame); len(events) != 0 {
		t.Fatalf("a stale idle frame ended the next turn: %+v", events)
	}
	events, _ := h.feed(
		`{"type":"system","subtype":"session_state_changed","state":"running","session_id":"`+session+`"}`,
		idleFrame,
	)
	if end := onlyEnd(t, events); end.Outcome != agentwire.Completed {
		t.Errorf("idle without a result: %+v", end)
	}
}

func TestErrorResult(t *testing.T) {
	h := start(t, agentwire.Options{})
	h.turn("m1", "go", agentwire.Options{})
	events, _ := h.feed(`{"type":"result","subtype":"error_max_turns","is_error":true,"errors":["Reached maximum number of turns (5)","Stopping."],"result":"ignored","terminal_reason":"max_turns","session_id":"` + session + `"}`)
	end := onlyEnd(t, events)
	if end.Outcome != agentwire.Failed || end.Error != "Reached maximum number of turns (5)\nStopping." {
		t.Errorf("end = %+v", end)
	}

	// Not signed in: is_error overrides the success subtype, and the user is told how to sign in.
	h.turn("m2", "go", agentwire.Options{})
	events, _ = h.feed(
		`{"type":"assistant","message":{"id":"58f67b61-a560-4d83-b099-4f1b2e920de8","model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"Not logged in · Please run /login"}]},"parent_tool_use_id":null,"session_id":"`+session+`","uuid":"6c5de4d1","error":"authentication_failed","is_api_error_message":true}`,
		`{"duration_api_ms":0,"session_id":"`+session+`","total_cost_usd":0,"terminal_reason":"api_error","is_error":true,"num_turns":1,"subtype":"success","result":"Not logged in · Please run /login","type":"result"}`,
	)
	end = onlyEnd(t, events)
	if end.Outcome != agentwire.Failed || !strings.Contains(end.Error, "/login") ||
		!strings.Contains(end.Error, "not signed in") || !strings.Contains(end.Error, "Not logged in") {
		t.Errorf("sign-in end = %+v", end)
	}
}

func TestNotices(t *testing.T) {
	h := start(t, agentwire.Options{})
	h.turn("m1", "go", agentwire.Options{})
	events, _ := h.feed(
		`{"type":"system","subtype":"api_retry","attempt":1,"max_retries":10,"retry_delay_ms":500,"error_status":529,"error":"overloaded_error","session_id":"`+session+`","uuid":"n1"}`,
		`{"type":"system","subtype":"api_retry","attempt":2,"max_retries":10,"retry_delay_ms":1000,"error_status":529,"error":"overloaded_error","session_id":"`+session+`","uuid":"n2"}`,
		`{"type":"assistant","message":{"id":"msg_err","role":"assistant","content":[{"type":"text","text":"API Error: 529 Overloaded"}],"api_error":"overloaded_error"},"parent_tool_use_id":null,"session_id":"`+session+`","uuid":"n3"}`,
	)
	order, byID := rows(events)
	if len(order) != 3 {
		t.Fatalf("rows = %v, want one retry row, the message and its error", order)
	}
	retry := byID[order[0]]
	if retry.Kind != agentwire.ItemNotice || retry.Tone != agentwire.ToneInfo ||
		!strings.Contains(retry.Text, "attempt 2 of 10") || !strings.Contains(retry.Text, "overloaded_error") {
		t.Errorf("retry row = %+v", retry)
	}
	var failure agentwire.Item
	for _, id := range order[1:] {
		if byID[id].Kind == agentwire.ItemNotice {
			failure = byID[id]
		}
	}
	if failure.Tone != agentwire.ToneError || !strings.Contains(failure.Text, "overloaded_error") {
		t.Errorf("error row = %+v", failure)
	}
}

func TestOptionChangesPrecedeUserFrame(t *testing.T) {
	launch := agentwire.Options{Model: "sonnet", Effort: "high", Permission: agentwire.PermissionAsk}
	h := start(t, launch)
	if frames := h.turn("m1", "hi", launch); len(frames) != 1 {
		t.Fatalf("unchanged options wrote %d frames: %v", len(frames), frames)
	}

	fast := true
	next := agentwire.Options{Model: "opus", Effort: "max", Fast: &fast, Permission: agentwire.PermissionAcceptEdits}
	frames := h.turn("m2", "again", next)
	if len(frames) != 5 {
		t.Fatalf("got %d frames, want 4 option requests and the user frame: %v", len(frames), frames)
	}
	want := []string{
		`{"subtype":"set_model","model":"opus"}`,
		`{"subtype":"apply_flag_settings","settings":{"effortLevel":"max"}}`,
		`{"subtype":"apply_flag_settings","settings":{"fastMode":true}}`,
		`{"subtype":"set_permission_mode","mode":"acceptEdits"}`,
	}
	ids := map[string]bool{}
	var modelRequest string
	for i, w := range want {
		req := decode(t, frames[i])
		id, _ := req["request_id"].(string)
		if req["type"] != "control_request" || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(id) || ids[id] {
			t.Errorf("frame %d envelope = %s", i, frames[i])
		}
		ids[id] = true
		if i == 0 {
			modelRequest = id
		}
		if got, _ := json.Marshal(req["request"]); !jsonEqual(t, string(got), w) {
			t.Errorf("frame %d request = %s, want %s", i, got, w)
		}
	}
	if user := decode(t, frames[4]); user["type"] != "user" {
		t.Errorf("last frame = %s", frames[4])
	}

	// In force now: the same options write nothing more.
	if frames := h.turn("m3", "third", next); len(frames) != 1 {
		t.Errorf("repeated options wrote %v", frames)
	}

	// A refused change is reported; an accepted one is silent.
	events, _ := h.feed(`{"type":"control_response","response":{"subtype":"error","request_id":"` + modelRequest + `","error":"Model opus is not available on this plan"}}`)
	_, byID := rows(events)
	if len(events) != 1 || len(byID) != 1 {
		t.Fatalf("events = %+v", events)
	}
	for _, row := range byID {
		if row.Kind != agentwire.ItemNotice || row.Tone != agentwire.ToneWarning ||
			!strings.Contains(row.Text, "Model opus is not available on this plan") {
			t.Errorf("warning = %+v", row)
		}
	}
	for id := range ids {
		if events, _ := h.feed(`{"type":"control_response","response":{"subtype":"success","request_id":"` + id + `","response":{}}}`); len(events) != 0 {
			t.Errorf("a success response made events: %+v", events)
		}
	}
}

func jsonEqual(t *testing.T, a, b string) bool {
	t.Helper()
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	ax, _ := json.Marshal(x)
	by, _ := json.Marshal(y)
	return string(ax) == string(by)
}

func TestPermissionModeChangedByCLIIsSetAgain(t *testing.T) {
	ask := agentwire.Options{Permission: agentwire.PermissionAsk}
	h := start(t, ask)
	h.turn("m1", "hi", ask)
	// The user granted acceptEdits for the session from a permission prompt.
	h.feed(`{"type":"system","subtype":"status","status":null,"permissionMode":"acceptEdits","session_id":"`+session+`","uuid":"s1"}`, successResult)
	frames := h.turn("m2", "again", ask)
	if len(frames) != 2 {
		t.Fatalf("frames = %v", frames)
	}
	body, _ := decode(t, frames[0])["request"].(map[string]any)
	if body["subtype"] != "set_permission_mode" || body["mode"] != "default" {
		t.Errorf("frame = %s", frames[0])
	}
}

func TestImageTurnContentOrder(t *testing.T) {
	d := New()
	frames := d.Turn(agentwire.Turn{
		MessageID: "m1",
		Text:      "what is this?",
		Images: []agentwire.Image{
			{Path: "/tmp/a.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
			{Path: "/tmp/b.jpg", MimeType: "image/jpeg", Data: []byte("jpeg")},
		},
	}, agentwire.Options{})
	user := decode(t, frames[len(frames)-1])
	msg, _ := user["message"].(map[string]any)
	got, _ := json.Marshal(msg["content"])
	want := `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw=="}},{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"anBlZw=="}},{"type":"text","text":"what is this?"}]`
	if msg["role"] != "user" || !jsonEqual(t, string(got), want) {
		t.Errorf("content = %s\nwant %s", got, want)
	}
}

func TestStale(t *testing.T) {
	launch := agentwire.Options{Permission: agentwire.PermissionAsk, AddDirs: []string{"/a"}, Model: "sonnet"}
	d := New()
	d.Launch(launch)
	fast := true
	live := launch
	live.Model, live.Effort, live.Fast, live.Permission = "opus", "max", &fast, agentwire.PermissionAuto
	if d.Stale(live) {
		t.Error("choices the protocol can set made the process stale")
	}
	full := launch
	full.Permission = agentwire.PermissionFullAccess
	if !d.Stale(full) {
		t.Error("full access needs a new process")
	}
	dirs := launch
	dirs.AddDirs = []string{"/a", "/b"}
	if !d.Stale(dirs) {
		t.Error("another add-dir needs a new process")
	}

	d = New()
	d.Launch(full)
	if d.Stale(full) || !d.Stale(launch) {
		t.Error("leaving full access needs a new process, staying does not")
	}
}

// A bot's running process changes mode when the CLI answers: from then on it runs unasked, what it
// asked before still waits, and the next turn needs no new process.
func TestSwitchModeMidTurn(t *testing.T) {
	ask := agentwire.Options{BotMode: "default", Permission: agentwire.PermissionAsk}
	full := agentwire.Options{BotMode: "full-access", Permission: agentwire.PermissionFullAccess}
	h := start(t, ask)
	h.turn("m1", "go", ask)
	sw := h.d.(agentwire.ModeSwitcher)
	pick := func(o agentwire.Options, mode string) string {
		t.Helper()
		frames := sw.SwitchMode(o)
		if len(frames) != 1 {
			t.Fatalf("switch to %s wrote %v", mode, frames)
		}
		v := decode(t, frames[0])
		req, _ := v["request"].(map[string]any)
		if req["subtype"] != "set_permission_mode" || req["mode"] != mode {
			t.Fatalf("switch frame: %s", frames[0])
		}
		return v["request_id"].(string)
	}
	answer := func(id, subtype string) []agentwire.Event {
		events, _ := h.feed(`{"type":"control_response","response":{"subtype":"` + subtype + `","request_id":"` + id + `","error":"no"}}`)
		return events
	}
	request := func(id string) string {
		return strings.Replace(bashPermission, "f55de2cf-c186-4638-9e9c-b496e9c5724a", id, 1)
	}
	asks := func(id string) bool {
		t.Helper()
		events, frames := h.feed(request(id))
		if len(events)+len(frames) != 1 {
			t.Fatalf("%s: events %v frames %v", id, events, frames)
		}
		return len(events) == 1
	}

	id := pick(full, "bypassPermissions")
	if sw.SwitchMode(full) != nil {
		t.Fatal("asked twice for one mode")
	}
	h.feed(strings.Replace(request("must"), `"subtype":"can_use_tool"`, `"subtype":"can_use_tool","requires_user_interaction":true`, 1))
	if !asks("r1") || sw.RunningMode() != "default" || sw.Covered() != nil {
		t.Fatal("ran unasked before the CLI answered")
	}
	answer(id, "success")
	if sw.RunningMode() != "full-access" || asks("r2") || h.d.Stale(full) {
		t.Fatal("not in full access after the CLI answered")
	}
	if got := sw.Covered(); len(got) != 1 || got[0].RequestID != "r1" || got[0].OptionID != "allow" {
		t.Fatalf("Full access covers %+v of what was open", got)
	}
	if h.d.Answer(agentwire.Answer{RequestID: "r1", OptionID: "deny"}) == nil {
		t.Fatal("the request made before the raise was settled")
	}

	// Lowering stops approvals at once; an older raise answered late does not bring them back.
	lower := pick(ask, "default")
	if !asks("r3") {
		t.Fatal("still unasked after lowering")
	}
	answer(lower, "success")
	raise := pick(full, "bypassPermissions")
	lower = pick(ask, "default")
	answer(raise, "success")
	if !asks("r4") {
		t.Fatal("an overtaken raise allowed a tool")
	}
	answer(lower, "success")
	if sw.RunningMode() != "default" || h.d.Stale(ask) {
		t.Fatalf("after lowering: %q", sw.RunningMode())
	}

	// Refused: the turn goes on asking, says so, and the next one needs a process launched for it.
	events := answer(pick(full, "bypassPermissions"), "error")
	if len(events) != 1 || events[0].Item == nil || !strings.Contains(events[0].Item.Text, "applies to your next message") {
		t.Fatalf("refusal: %+v", events)
	}
	if sw.RunningMode() != "default" || !asks("r5") || !h.d.Stale(full) {
		t.Fatal("a refused raise changed the turn")
	}
}

func TestExitedMidTurn(t *testing.T) {
	h := start(t, agentwire.Options{ResumeID: session})
	h.turn("m1", "hi", agentwire.Options{ResumeID: session})
	h.feed(bashPermission)
	events := h.d.Exited("\nNo conversation found with session ID: " + session + "\n\n")
	if len(ofKind(events, agentwire.SessionLost)) != 1 {
		t.Errorf("no SessionLost: %+v", events)
	}
	if closed := ofKind(events, agentwire.PromptClosed); len(closed) != 1 || closed[0].RequestID != bashRequestID {
		t.Errorf("open prompt not closed: %+v", events)
	}
	end := onlyEnd(t, events)
	if end.Outcome != agentwire.Failed || !strings.Contains(end.Error, "saved conversation") {
		t.Errorf("end = %+v", end)
	}
	if events[len(events)-1].Kind != agentwire.TurnEnded {
		t.Errorf("TurnEnded is not last: %+v", events)
	}
	if again := h.d.Exited(""); len(again) != 0 {
		t.Errorf("a settled turn ended again: %+v", again)
	}

	for _, tc := range []struct{ stderr, want string }{
		{"warn: x\n\nError: connect ECONNREFUSED 127.0.0.1:443\n", "Claude exited before the turn finished: warn: x\nError: connect ECONNREFUSED 127.0.0.1:443"},
		{"  \n", "Claude exited before the turn finished."},
		{"--dangerously-skip-permissions cannot be used with root/sudo privileges for security reasons", "root"},
	} {
		h := start(t, agentwire.Options{})
		h.turn("m1", "hi", agentwire.Options{})
		h.feed(`{"type":"assistant","message":{"id":"msg_t","role":"assistant","content":[{"type":"tool_use","id":"toolu_run","name":"Bash","input":{"command":"sleep 9"}}]},"parent_tool_use_id":null,"uuid":"u1"}`)
		events := h.d.Exited(tc.stderr)
		end := onlyEnd(t, events)
		if end.Outcome != agentwire.Failed || !strings.Contains(end.Error, tc.want) {
			t.Errorf("Exited(%q) = %+v, want error containing %q", tc.stderr, end, tc.want)
		}
		if _, byID := rows(events); byID["toolu_run"].Tool == nil || byID["toolu_run"].Tool.Status != agentwire.ToolFailed {
			t.Errorf("running tool not failed: %+v", events)
		}
	}

	long := strings.Repeat("x", 3000) + " tail-marker"
	h = start(t, agentwire.Options{})
	h.turn("m1", "hi", agentwire.Options{})
	if end := onlyEnd(t, h.d.Exited(long)); len(end.Error) > 500 || !strings.HasSuffix(end.Error, "tail-marker") {
		t.Errorf("long stderr not trimmed to its end: %d chars", len(end.Error))
	}
}

func TestStateRestoreMidTurn(t *testing.T) {
	h := start(t, agentwire.Options{Permission: agentwire.PermissionAsk, Model: "sonnet"})
	h.turn("m1", "touch it", agentwire.Options{Permission: agentwire.PermissionAsk, Model: "sonnet"})
	h.feed(
		initFrame,
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_01R"}},"parent_tool_use_id":null}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Creating"}},"parent_tool_use_id":null}`,
		`{"type":"assistant","message":{"id":"msg_01R","role":"assistant","content":[{"type":"tool_use","id":"toolu_01FhwxeGHaF27KdU7vjJAxB5","name":"Bash","input":{"command":"touch c9-probe-fg.txt","description":"Create empty probe file"}}]},"parent_tool_use_id":null,"uuid":"u1"}`,
		bashPermission,
	)
	saved, err := h.d.State()
	if err != nil {
		t.Fatal(err)
	}

	r := &harness{t: t, d: New()}
	if err := r.d.Restore(saved); err != nil {
		t.Fatal(err)
	}
	// The open prompt is still answerable, with the input it was asked about.
	frames := r.d.Answer(agentwire.Answer{RequestID: bashRequestID, OptionID: "allow"})
	if len(frames) != 1 {
		t.Fatalf("restored driver lost the prompt: %v", frames)
	}
	payload := reply(t, frames[0], bashRequestID)
	if in, _ := payload["updatedInput"].(map[string]any); payload["behavior"] != "allow" || in["command"] != "touch c9-probe-fg.txt" {
		t.Errorf("payload = %v", payload)
	}

	// The stream continues on the same row, the tool completes as a full row, the turn ends once.
	r.feed(
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" the file."}},"parent_tool_use_id":null}`,
		`{"type":"assistant","message":{"id":"msg_01R","role":"assistant","content":[{"type":"text","text":"Creating the file."}]},"parent_tool_use_id":null,"uuid":"u2"}`,
		`{"type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_01FhwxeGHaF27KdU7vjJAxB5","type":"tool_result","content":"(Bash completed with no output)","is_error":false}]},"parent_tool_use_id":null,"uuid":"u3"}`,
		successResult,
	)
	deltas := ofKind(r.events, agentwire.TextDelta)
	if len(deltas) != 1 || deltas[0].ItemID != "block:msg_01R:0" || deltas[0].Text != " the file." {
		t.Errorf("deltas after restore = %+v", deltas)
	}
	order, byID := rows(r.events)
	if !slices.Equal(order, []string{"block:msg_01R:0", "toolu_01FhwxeGHaF27KdU7vjJAxB5"}) {
		t.Fatalf("rows after restore = %v", order)
	}
	tool := byID["toolu_01FhwxeGHaF27KdU7vjJAxB5"].Tool
	if tool.Name != "Bash" || tool.Status != agentwire.ToolCompleted || !strings.Contains(string(tool.Input), "touch c9-probe-fg.txt") {
		t.Errorf("tool after restore = %+v", tool)
	}
	if end := onlyEnd(t, r.events); end.Outcome != agentwire.Completed {
		t.Errorf("end = %+v", end)
	}
	if bound := ofKind(r.events, agentwire.SessionBound); len(bound) != 0 {
		t.Errorf("a restored driver bound the session again: %+v", bound)
	}

	// Launch options survive: the choices in force and what makes the process stale.
	if frames := r.turn("m2", "next", agentwire.Options{Permission: agentwire.PermissionAsk, Model: "sonnet"}); len(frames) != 1 {
		t.Errorf("restored driver re-applied options in force: %v", frames)
	} else if decode(t, frames[0])["session_id"] != session {
		t.Errorf("restored driver lost the session id: %s", frames[0])
	}
	if !r.d.Stale(agentwire.Options{Permission: agentwire.PermissionFullAccess}) {
		t.Error("restored driver lost its launch permission")
	}

	if err := New().Restore([]byte(`{"turns":`)); err == nil {
		t.Error("Restore accepted broken state")
	}
}

func TestApplyIgnoresWhatItDoesNotModel(t *testing.T) {
	h := start(t, agentwire.Options{})
	h.turn("m1", "hi", agentwire.Options{})
	events, out := h.feed(
		"",
		"not json",
		"[1,2,3]",
		`{"type":`,
		`{"type":42}`,
		`{"type":"system","subtype":"thinking_tokens","estimated_tokens":50}`,
		`{"type":"command_lifecycle","command_uuid":"x","state":"queued"}`,
		`{"type":"stream_event","event":"oops"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":"x","delta":7}}`,
		`{"type":"assistant","message":null}`,
		`{"type":"assistant","message":{"id":"m","content":[null,7,{"type":"text","text":"   "}]}}`,
		`{"type":"user","message":{"role":"user","content":"<command-name>/goal</command-name>"},"isReplay":true}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"unknown","content":null}]}}`,
		`{"type":"control_response","response":null}`,
		`{"type":"control_cancel_request","request_id":"nobody"}`,
		`{"type":"future_frame","payload":{}}`,
	)
	if len(events) != 0 || len(out) != 0 {
		t.Errorf("events = %+v, out = %v", events, out)
	}
	if _, out := h.feed(`{"type":"control_request","request_id":"c1","request":{"subtype":"can_use_tool","input":null}}`); len(out) != 1 ||
		reply(t, out[0], "c1")["behavior"] != "deny" {
		t.Errorf("undecodable permission request not denied: %v", out)
	}
}

func TestParseModels(t *testing.T) {
	stdout := []byte("\x1b[?25l\n" +
		`{"type":"system","subtype":"hook_started","hook_name":"SessionStart:startup"}` + "\n" +
		`{"type":"control_response","response":{"subtype":"success","request_id":"gorca-model-discovery","response":{"models":[` +
		`{"value":"default","displayName":"Default (recommended)","description":"Opus 5.5 with 1M context","resolvedModel":"claude-opus-5-5[1m]","supportsEffort":true,"supportedEffortLevels":["low","medium","high","xhigh","max"],"supportsFastMode":true},` +
		`{"value":"claude-opus-5-5[1m]","displayName":"Claude Opus 5.5 (1M context)","description":"Most capable","supportsEffort":true,"supportedEffortLevels":["low","medium","high","xhigh","max"],"supportsFastMode":true,"supportsAutoMode":true},` +
		`{"value":"sonnet","displayName":"Sonnet","description":"Sonnet 5 for everyday tasks","resolvedModel":"claude-sonnet-5","supportsEffort":true,"supportedEffortLevels":["low","medium","high"],"supportsFastMode":false},` +
		`{"value":"haiku","displayName":"Haiku","description":"Fastest","resolvedModel":"claude-haiku-4-5-20251001","supportsEffort":false,"supportedEffortLevels":["low"]},` +
		`{"value":"gateway","displayName":"Claude via Gateway","supportsEffort":false},` +
		`{"value":"legacy","displayName":"Legacy","disabled":true}` +
		`]}}}` + "\n" +
		`{"type":"result","subtype":"success","is_error":false}` + "\n")
	c, err := ParseModels(stdout)
	if err != nil {
		t.Fatal(err)
	}
	want := []agentwire.Model{
		{
			ID: "claude-opus-5-5[1m]", Label: "Opus 5.5 (1M context)", Description: "Most capable", Default: true,
			Efforts: agentwire.Efforts("low", "medium", "high", "xhigh", "max"), DefaultEffort: "high", Fast: true,
		},
		{
			ID: "claude-sonnet-5", Label: "Sonnet", Description: "Sonnet 5 for everyday tasks",
			Efforts: agentwire.Efforts("low", "medium", "high"), DefaultEffort: "high",
		},
		{ID: "claude-haiku-4-5-20251001", Label: "Haiku", Description: "Fastest"},
		{ID: "gateway", Label: "Claude via Gateway"},
	}
	if len(c.Models) != len(want) {
		t.Fatalf("models = %+v", c.Models)
	}
	for i, w := range want {
		g := c.Models[i]
		if g.ID != w.ID || g.Label != w.Label || g.Description != w.Description || g.Default != w.Default ||
			g.DefaultEffort != w.DefaultEffort || g.Fast != w.Fast || !slices.Equal(g.Efforts, w.Efforts) {
			t.Errorf("model %d:\n got %+v\nwant %+v", i, g, w)
		}
	}

	for _, bad := range []string{
		"",
		"claude: command not found\n",
		`{"type":"control_response","response":{"subtype":"error","request_id":"gorca-model-discovery","error":"Unsupported control request subtype: list_models"}}`,
		`{"type":"control_response","response":{"subtype":"success","request_id":"x","response":{"models":[]}}}`,
	} {
		if c, err := ParseModels([]byte(bad)); err == nil {
			t.Errorf("ParseModels(%q) = %+v, want an error", bad, c)
		}
	}
}

func TestSeedCatalogAndProbe(t *testing.T) {
	c := SeedCatalog()
	var ids, defaults, fast, noEffort []string
	for _, m := range c.Models {
		ids = append(ids, m.ID)
		if m.Default {
			defaults = append(defaults, m.ID)
		}
		if m.Fast {
			fast = append(fast, m.ID)
		}
		if len(m.Efforts) == 0 {
			noEffort = append(noEffort, m.ID)
		} else if m.DefaultEffort != "high" || !slices.Equal(m.Efforts, agentwire.Efforts("low", "medium", "high", "xhigh", "max")) {
			t.Errorf("efforts of %s = %+v default %q", m.ID, m.Efforts, m.DefaultEffort)
		}
	}
	if !slices.Equal(ids, []string{"fable", "opus", "sonnet", "haiku"}) || !slices.Equal(defaults, []string{"sonnet"}) ||
		!slices.Equal(fast, []string{"opus"}) || !slices.Equal(noEffort, []string{"haiku"}) {
		t.Errorf("seed: ids %v defaults %v fast %v noEffort %v", ids, defaults, fast, noEffort)
	}

	p := ModelProbe()
	if !slices.Equal(p.Args, []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}) {
		t.Errorf("probe args = %q", p.Args)
	}
	if !strings.HasSuffix(p.Stdin, "\n") {
		t.Errorf("probe stdin is not a full line: %q", p.Stdin)
	}
	req := decode(t, strings.TrimSuffix(p.Stdin, "\n"))
	if body, _ := req["request"].(map[string]any); req["type"] != "control_request" || req["request_id"] == "" || body["subtype"] != "list_models" {
		t.Errorf("probe stdin = %q", p.Stdin)
	}
}
