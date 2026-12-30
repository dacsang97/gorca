package acp

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// Frames of `omp acp` 19.8.4 and `agy acp` 1.5.31, trimmed: model lists cut
// to two entries, bash traces dropped.
const (
	ompSession = "01a28dde-5a59-77fd-8132-e95de49db597"
	agySession = "69d62d30-cdf0-4563-a60f-31f5163e5d5a"

	ompInit = `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentInfo":{"name":"omp","title":"omp","version":"19.8.4"},"authMethods":[{"id":"agent","name":"Use existing local credentials","description":"Authenticate via the provider keys/OAuth state already configured under ~/.omp."}],"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true,"sse":true},"promptCapabilities":{"embeddedContext":true,"image":true},"sessionCapabilities":{"list":{},"fork":{},"resume":{},"close":{}}},"_meta":{"steering":{"supported":true}}}}`

	ompOptions = `[{"id":"mode","name":"Mode","category":"mode","type":"select","currentValue":"default","options":[{"value":"default","name":"Default","description":"Standard ACP headless mode"},{"value":"plan","name":"Plan","description":"Read-only planning mode"}]},{"id":"model","name":"Model","category":"model","type":"select","currentValue":"openai-codex/gpt-6.2-sol","options":[{"value":"anthropic/claude-fable-5","name":"Claude Fable 5","description":"anthropic/claude-fable-5"},{"value":"openai-codex/gpt-6.2-sol","name":"GPT-6.2 Sol","description":"openai-codex/gpt-6.2-sol"}]},{"id":"thinking","name":"Thinking","category":"thought_level","type":"select","currentValue":"auto","options":[{"value":"off","name":"Off"},{"value":"auto","name":"Auto","description":"Auto-detect per prompt"},{"value":"low","name":"low"},{"value":"medium","name":"medium"},{"value":"high","name":"high"},{"value":"xhigh","name":"xhigh"},{"value":"max","name":"max"}]}]`

	ompNew = `{"jsonrpc":"2.0","id":2,"result":{"sessionId":"` + ompSession + `","configOptions":` + ompOptions + `,"modes":{"availableModes":[{"id":"default","name":"Default"},{"id":"plan","name":"Plan"}],"currentModeId":"default"}}}`

	bashCall = "call_2a4141e1b91e4206b0bedb86af97e7fa|fc_05628ef03ca9e686016b265dce66e087d08554ad013185dfce"

	ompBashPending = `{"sessionUpdate":"tool_call","toolCallId":"` + bashCall + `","name":"bash","title":"$ echo hello-from-omp","kind":"execute","status":"pending","rawInput":{"command":"echo hello-from-omp"},"content":[{"type":"content","content":{"type":"text","text":"$ echo hello-from-omp"}}]}`

	ompPermission = `{"jsonrpc":"2.0","id":0,"method":"session/request_permission","params":{"sessionId":"` + ompSession + `","toolCall":{"toolCallId":"` + bashCall + `","title":"echo hello-from-omp","kind":"execute","status":"pending","rawInput":{"command":"echo hello-from-omp"},"content":[{"type":"content","content":{"type":"text","text":"$ echo hello-from-omp"}}],"locations":[]},"options":[{"optionId":"allow_once","name":"Allow once","kind":"allow_once"},{"optionId":"allow_always","name":"Always allow","kind":"allow_always"},{"optionId":"reject_once","name":"Reject","kind":"reject_once"},{"optionId":"reject_always","name":"Always reject","kind":"reject_always"}]}}`

	agyInit = `{"jsonrpc":"2.0","result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"load_session":true,"promptCapabilities":{"image":true,"audio":true,"embeddedContext":true},"sessionCapabilities":{"resume":{},"close":{},"load":{},"list":{},"additionalDirectories":{},"fork":{}},"mcpCapabilities":{"http":true},"auth":{"logout":{}},"_meta":{"antigravity":{"tier":true,"systemPrompt":{"append":true},"autoReview":true,"turnUsage":true}}},"agentInfo":{"name":"Antigravity ACP Server","version":"1.5.31"},"authMethods":[{"id":"oauth-personal","name":"Continue with Google","description":"Log in with your Google account"},{"id":"gemini-api-key","name":"Gemini API key","description":"Use an API key with Gemini Developer API"}]},"id":1}`

	agyOptions = `[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"gemini-helium","options":[{"value":"gemini-helium","name":"Gemini Helium"},{"value":"gemini-4-hydrogen","name":"Gemini Hydrogen"}]},{"id":"thought_level","name":"Thinking Level","category":"thought_level","type":"select","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"},{"value":"high","name":"High"},{"value":"xhigh","name":"Extra"}]},{"id":"mode","name":"Mode","category":"mode","type":"select","currentValue":"default","options":[{"value":"default","name":"Default"},{"value":"accept-edits","name":"Accept edits"},{"value":"auto","name":"Auto"},{"value":"plan","name":"Plan"}]}]`

	agyNew = `{"jsonrpc":"2.0","result":{"sessionId":"` + agySession + `","models":{"availableModels":[{"modelId":"gemini-helium-high","name":"Gemini Helium (High)"},{"modelId":"gemini-helium-low","name":"Gemini Helium (Low)"},{"modelId":"gemini-4-hydrogen-high","name":"Gemini Hydrogen (High)"}],"currentModelId":"gemini-helium-high"},"modes":{"currentModeId":"default","availableModes":[{"id":"default","name":"Default"}]},"configOptions":` + agyOptions + `,"_meta":{"antigravity":{"tier":{"name":"Antigravity Starter Quota","id":"free-tier"}}}},"id":2}`
)

func notify(session, body string) string {
	return `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + session + `","update":` + body + `}}`
}

func chunk(kind, text, messageID string) string {
	body := map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": text}}
	if messageID != "" {
		body["messageId"] = messageID
	}
	return agentwire.Frame(body)
}

type harness struct {
	t *testing.T
	d agentwire.Driver
}

func (h harness) apply(line string) ([]agentwire.Event, []string) {
	h.t.Helper()
	return h.d.Apply([]byte(line))
}

// quiet applies a line that must mean nothing.
func (h harness) quiet(line string) {
	h.t.Helper()
	if events, frames := h.apply(line); len(events) != 0 || len(frames) != 0 {
		h.t.Fatalf("line %.80s: got events %v and frames %v, want none", line, kinds(events), frames)
	}
}

// running starts a driver and takes it to a sent prompt: request ids 1 to 3
// are the handshake and the prompt of turn "m1".
func running(t *testing.T, d Dialect, o agentwire.Options) harness {
	t.Helper()
	h := harness{t, New(d)}
	h.d.Start(o)
	if frames := h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o); frames != nil {
		t.Fatalf("turn during the handshake wrote %v", frames)
	}
	initResult, newResult := ompInit, ompNew
	if d.kind == kindAntigravity {
		initResult, newResult = agyInit, agyNew
	}
	h.apply(initResult)
	_, frames := h.apply(newResult)
	if method(t, one(t, frames)) != "session/prompt" {
		t.Fatalf("after the session opened wrote %v, want the held prompt", frames)
	}
	return h
}

func (h harness) session() string {
	if h.d.(*driver).dialect.kind == kindAntigravity {
		return agySession
	}
	return ompSession
}

func (h harness) update(body string) ([]agentwire.Event, []string) {
	h.t.Helper()
	return h.apply(notify(h.session(), body))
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
	if got := kinds(events); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
}

func one(t *testing.T, frames []string) string {
	t.Helper()
	if len(frames) != 1 {
		t.Fatalf("got %d frames %v, want 1", len(frames), frames)
	}
	return frames[0]
}

func sameJSON(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("frame %q is not JSON: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("bad expectation %q: %v", want, err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("frame\n got %s\nwant %s", got, want)
	}
	if strings.ContainsAny(got, "\n\r") {
		t.Fatalf("frame %q spans lines", got)
	}
}

func method(t *testing.T, frame string) string {
	t.Helper()
	var m struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal([]byte(frame), &m); err != nil {
		t.Fatalf("frame %q is not JSON: %v", frame, err)
	}
	return m.Method
}

// last is the newest row id among the upserts of events.
func last(t *testing.T, events []agentwire.Event, id string) *agentwire.Item {
	t.Helper()
	for i := len(events) - 1; i >= 0; i-- {
		if e := events[i]; e.Kind == agentwire.ItemUpsert && e.Item.ID == id {
			return e.Item
		}
	}
	t.Fatalf("no row %q in events %v", id, kinds(events))
	return nil
}

func ended(t *testing.T, events []agentwire.Event) agentwire.Event {
	t.Helper()
	var found []agentwire.Event
	for _, e := range events {
		if e.Kind == agentwire.TurnEnded {
			found = append(found, e)
		}
	}
	if len(found) != 1 || events[len(events)-1].Kind != agentwire.TurnEnded {
		t.Fatalf("events %v, want one closing turn-ended", kinds(events))
	}
	return found[0]
}

func TestOMPTurnFromCapture(t *testing.T) {
	o := agentwire.Options{Cwd: "/tmp/acp-probe/work", ClientVersion: "0.17.0", Permission: agentwire.PermissionAsk}
	h := harness{t, New(OMP)}

	launch := h.d.Launch(o)
	if !slices.Equal(launch.Args, []string{"acp"}) || launch.Env["PI_NO_PTY"] != "1" {
		t.Fatalf("launch %+v", launch)
	}
	sameJSON(t, one(t, h.d.Start(o)), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{"fs":{"readTextFile":false,"writeTextFile":false},"terminal":false,"elicitation":{"form":{}}},"clientInfo":{"name":"gorca","title":"GOrca","version":"0.17.0"}}}`)

	if frames := h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "Run the bash command: echo hello-from-omp."}, o); frames != nil {
		t.Fatalf("turn before the handshake finished wrote %v", frames)
	}
	events, frames := h.apply(ompInit)
	wantKinds(t, events)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"/tmp/acp-probe/work","mcpServers":[]}}`)

	events, frames = h.apply(ompNew)
	wantKinds(t, events, agentwire.SessionBound, agentwire.CatalogChanged)
	if events[0].ProviderSessionID != ompSession {
		t.Fatalf("bound %q", events[0].ProviderSessionID)
	}
	cat := events[1].Catalog
	if cat.Model != "openai-codex/gpt-6.2-sol" || cat.Effort != "auto" || len(cat.Models) != 2 {
		t.Fatalf("catalog %+v", cat)
	}
	wantEfforts := []agentwire.Choice{{ID: "off", Label: "Off"}, {ID: "auto", Label: "Auto"}, {ID: "low", Label: "Low"}, {ID: "medium", Label: "Medium"}, {ID: "high", Label: "High"}, {ID: "xhigh", Label: "Extra high"}, {ID: "max", Label: "Max"}}
	if m := cat.Models[0]; m.ID != "anthropic/claude-fable-5" || m.Label != "Claude Fable 5" || !slices.Equal(m.Efforts, wantEfforts) {
		t.Fatalf("model %+v", m)
	}
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"`+ompSession+`","prompt":[{"type":"text","text":"Run the bash command: echo hello-from-omp."}]}}`)

	// Bookkeeping updates say nothing; the repeated option list is no change.
	h.quiet(notify(ompSession, `{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"security","description":"Plan, run, inspect scans","input":{"hint":"<plan|scan>"}}]}`))
	h.quiet(notify(ompSession, `{"sessionUpdate":"session_info_update","updatedAt":"2026-12-19T10:34:49.305Z"}`))
	h.quiet(notify(ompSession, `{"sessionUpdate":"config_option_update","configOptions":`+ompOptions+`}`))

	// OMP keys a thought and the reply that follows with one messageId.
	events, _ = h.update(chunk("agent_thought_chunk", "**Planning**", "message-1"))
	wantKinds(t, events, agentwire.TextDelta)
	if e := events[0]; e.ItemID != "m1:message-1:reasoning:0" || e.Channel != agentwire.ChannelReasoning || e.Text != "**Planning**" {
		t.Fatalf("thought delta %+v", e)
	}
	events, _ = h.update(chunk("agent_message_chunk", "Running it now.", "message-1"))
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.TextDelta)
	if row := events[0].Item; row.Kind != agentwire.ItemReasoning || row.Text != "**Planning**" || row.Streaming {
		t.Fatalf("closed thought %+v", row)
	}
	if e := events[1]; e.ItemID != "m1:message-1:assistant:0" || e.Channel != agentwire.ChannelAssistant {
		t.Fatalf("reply delta %+v", e)
	}

	// A tool call completes the prose before it.
	events, _ = h.update(ompBashPending)
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.ItemUpsert)
	if row := last(t, events, "m1:message-1:assistant:0"); row.Kind != agentwire.ItemAssistant || row.Text != "Running it now." || row.Streaming {
		t.Fatalf("closed reply %+v", row)
	}
	tool := last(t, events, "tool:"+bashCall).Tool
	if tool.Name != "bash" || tool.Status != agentwire.ToolRunning || string(tool.Input) != `{"command":"echo hello-from-omp"}` || tool.Output != "" {
		t.Fatalf("pending bash %+v", tool)
	}

	// OMP numbers its own requests from 0.
	events, frames = h.apply(ompPermission)
	wantKinds(t, events, agentwire.PromptOpened)
	if len(frames) != 0 {
		t.Fatalf("permission under ask wrote %v", frames)
	}
	ask := events[0].Prompt
	if ask.Kind != agentwire.PromptApproval || ask.Title != "echo hello-from-omp" || ask.ToolName != "bash" || ask.Detail != "echo hello-from-omp" {
		t.Fatalf("prompt %+v", ask)
	}
	wantOptions := []agentwire.PromptOption{
		{ID: "allow_once", Label: "Allow once", Intent: agentwire.AllowOnce},
		{ID: "allow_always", Label: "Always allow", Intent: agentwire.AllowAlways},
		{ID: "reject_once", Label: "Reject", Intent: agentwire.RejectOnce},
		{ID: "reject_always", Label: "Always reject", Intent: agentwire.RejectAlways},
	}
	if !slices.Equal(ask.Options, wantOptions) {
		t.Fatalf("options %+v", ask.Options)
	}
	frames = h.d.Answer(agentwire.Answer{RequestID: ask.RequestID, OptionID: "allow_once"})
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":0,"result":{"outcome":{"outcome":"selected","optionId":"allow_once"}}}`; got != want {
		t.Fatalf("permission reply\n got %s\nwant %s", got, want)
	}
	if frames := h.d.Answer(agentwire.Answer{RequestID: ask.RequestID, OptionID: "allow_once"}); frames != nil {
		t.Fatalf("second answer wrote %v", frames)
	}

	events, _ = h.update(`{"sessionUpdate":"plan","entries":[{"content":"Run echo hello-from-omp","priority":"medium","status":"in_progress"},{"content":"Create note.txt containing hi","priority":"medium","status":"pending"},{"content":"Reply with one short sentence","priority":"medium","status":"completed"}]}`)
	wantKinds(t, events, agentwire.ItemUpsert)
	wantPlan := []agentwire.PlanEntry{
		{Text: "Run echo hello-from-omp", Status: agentwire.PlanInProgress},
		{Text: "Create note.txt containing hi", Status: agentwire.PlanPending},
		{Text: "Reply with one short sentence", Status: agentwire.PlanCompleted},
	}
	if row := events[0].Item; row.ID != "m1:plan" || row.Kind != agentwire.ItemPlan || !slices.Equal(row.Plan, wantPlan) {
		t.Fatalf("plan %+v", row)
	}

	// The content repeats the command echo and the result of rawOutput.
	events, _ = h.update(`{"sessionUpdate":"tool_call_update","toolCallId":"` + bashCall + `","status":"in_progress","rawOutput":{"content":[{"type":"text","text":"hello-from-omp\n"}],"details":{}},"content":[{"type":"content","content":{"type":"text","text":"$ echo hello-from-omp"}},{"type":"content","content":{"type":"text","text":"hello-from-omp\n"}},{"type":"content","content":{"type":"text","text":"hello-from-omp"}}]}`)
	tool = last(t, events, "tool:"+bashCall).Tool
	if tool.Status != agentwire.ToolRunning || tool.Output != "hello-from-omp" || tool.ExitCode != nil || string(tool.Input) != `{"command":"echo hello-from-omp"}` {
		t.Fatalf("running bash %+v", tool)
	}
	events, _ = h.update(`{"sessionUpdate":"tool_call_update","toolCallId":"` + bashCall + `","status":"completed","rawOutput":{"content":[{"type":"text","text":"hello-from-omp\n"}],"details":{"wallTimeNoticeEmitted":false,"timeoutSeconds":300,"wallTimeMs":87.22612500000014}},"content":[{"type":"content","content":{"type":"text","text":"$ echo hello-from-omp"}},{"type":"content","content":{"type":"text","text":"hello-from-omp\n"}},{"type":"content","content":{"type":"text","text":"hello-from-omp"}}]}`)
	tool = last(t, events, "tool:"+bashCall).Tool
	if tool.Name != "bash" || tool.Status != agentwire.ToolCompleted || tool.Output != "hello-from-omp" || tool.ExitCode == nil || *tool.ExitCode != 0 {
		t.Fatalf("completed bash %+v", tool)
	}

	// omp 19.8.4 reports a write as text only; the diff entry is the shape
	// ACP gives edits.
	const writeCall = "call_5c3d4e09fd7e4b7c93c87a826cfea225|fc_05628ef03ca9e686016b265dd239bc87d0927e9257acdb602e"
	h.update(`{"sessionUpdate":"tool_call","toolCallId":"` + writeCall + `","name":"write","title":"write: note.txt","kind":"edit","status":"pending","rawInput":{"path":"note.txt","content":"hi\n"},"locations":[{"path":"/tmp/acp-probe/work/note.txt"}]}`)
	events, _ = h.update(`{"sessionUpdate":"tool_call_update","toolCallId":"` + writeCall + `","status":"completed","rawOutput":{"content":[{"type":"text","text":"Successfully wrote 3 bytes to note.txt"}],"details":{"resolvedPath":"/tmp/acp-probe/work/note.txt"}},"content":[{"type":"content","content":{"type":"text","text":"Successfully wrote 3 bytes to note.txt"}},{"type":"diff","path":"/tmp/acp-probe/work/note.txt","oldText":null,"newText":"hi\n"}]}`)
	tool = last(t, events, "tool:"+writeCall).Tool
	wantDiffs := []agentwire.Diff{{Path: "/tmp/acp-probe/work/note.txt", Old: "", New: "hi\n"}}
	if tool.Name != "write" || tool.Status != agentwire.ToolCompleted || tool.Output != "Successfully wrote 3 bytes to note.txt" || string(tool.Input) != `{"path":"note.txt","content":"hi\n"}` || !slices.Equal(tool.Diffs, wantDiffs) {
		t.Fatalf("write %+v", tool)
	}

	// The reply after the tool calls is a row of its own.
	const reply = "c235b602-4f79-47e3-82e5-79e9b5ed8ef0"
	var streamed string
	for _, part := range []string{"The command ", "printed ", "`hello-from-omp`, and I ", "created `note.txt` ", "containing `hi`."} {
		events, _ = h.update(chunk("agent_message_chunk", part, reply))
		wantKinds(t, events, agentwire.TextDelta)
		if events[0].ItemID != "m1:"+reply+":assistant:1" {
			t.Fatalf("reply row %q", events[0].ItemID)
		}
		streamed += events[0].Text
	}
	// The context reading is the live used/size (about 4.1%), not the turn's spend.
	events, _ = h.update(`{"sessionUpdate":"usage_update","size":500000,"used":20518,"cost":{"amount":0.0502157,"currency":"USD"}}`)
	wantKinds(t, events, agentwire.ContextUsageChanged)
	if c := events[0].Context; c == nil || c.Used != 20518 || c.Window != 500000 {
		t.Fatalf("context reading %+v", c)
	}
	// No window, a negative count or another session's reading is no measurement.
	h.quiet(notify(ompSession, `{"sessionUpdate":"usage_update","size":0,"used":20518}`))
	h.quiet(notify(ompSession, `{"sessionUpdate":"usage_update","size":500000,"used":-1}`))
	h.quiet(notify("other-session", `{"sessionUpdate":"usage_update","size":500000,"used":1}`))

	events, frames = h.apply(`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn","usage":{"inputTokens":20825,"outputTokens":251,"totalTokens":81633,"cachedReadTokens":60557}}}`)
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.TurnEnded)
	if len(frames) != 0 {
		t.Fatalf("turn end wrote %v", frames)
	}
	const full = "The command printed `hello-from-omp`, and I created `note.txt` containing `hi`."
	if row := events[0].Item; row.ID != "m1:"+reply+":assistant:1" || row.Text != full || streamed != full || row.Streaming {
		t.Fatalf("final reply %+v, streamed %q", row, streamed)
	}
	end := ended(t, events)
	u := end.Usage
	if end.Outcome != agentwire.Completed || end.Error != "" || u == nil || *u.InputTokens != 20825 || *u.OutputTokens != 251 || *u.TotalTokens != 81633 || *u.CacheReadTokens != 60557 || u.CacheWriteTokens != nil {
		t.Fatalf("turn end %+v usage %+v", end, u)
	}
	// Updates after the turn have no row to go to.
	h.quiet(notify(ompSession, chunk("agent_message_chunk", "late", reply)))
}

func TestFullAccessApprovesWithoutPrompt(t *testing.T) {
	h := running(t, OMP, agentwire.Options{Cwd: "/w", Permission: agentwire.PermissionFullAccess})
	h.update(ompBashPending)
	events, frames := h.apply(ompPermission)
	wantKinds(t, events)
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":0,"result":{"outcome":{"outcome":"selected","optionId":"allow_once"}}}`; got != want {
		t.Fatalf("auto approval\n got %s\nwant %s", got, want)
	}
	// With nothing to allow once the user decides.
	events, frames = h.apply(`{"jsonrpc":"2.0","id":1,"method":"session/request_permission","params":{"sessionId":"` + ompSession + `","toolCall":{"toolCallId":"call_x","title":"rm -rf build"},"options":[{"optionId":"always","name":"Always allow","kind":"allow_always"},{"optionId":"no","name":"Reject","kind":"reject_once"}]}}`)
	wantKinds(t, events, agentwire.PromptOpened)
	if len(frames) != 0 {
		t.Fatalf("wrote %v", frames)
	}
}

func TestAntigravityNotices(t *testing.T) {
	t.Run("failure", func(t *testing.T) {
		h := running(t, Antigravity, agentwire.Options{Cwd: "/tmp/acp-probe/work"})
		// An empty context is a reading too (Orca shows 0 of the window).
		ctxEvents, _ := h.apply(notify(agySession, `{"sessionUpdate":"usage_update","used":0,"size":1048576}`))
		wantKinds(t, ctxEvents, agentwire.ContextUsageChanged)
		events, _ := h.update(chunk("agent_message_chunk", "\n⚠ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 154h57m25s.\n", "step-1"))
		wantKinds(t, events, agentwire.ItemUpsert)
		const words = "Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 154h57m25s."
		if row := events[0].Item; row.Kind != agentwire.ItemNotice || row.Tone != agentwire.ToneError || row.Text != words {
			t.Fatalf("notice %+v", row)
		}
		events, _ = h.apply(`{"jsonrpc":"2.0","result":{"stopReason":"end_turn"},"id":3}`)
		wantKinds(t, events, agentwire.TurnEnded)
		if end := events[0]; end.Outcome != agentwire.Failed || end.Error != words || end.Usage != nil {
			t.Fatalf("turn end %+v", end)
		}
	})
	t.Run("retry", func(t *testing.T) {
		// agy 1.5.9 retrying an empty model reply, then answering.
		h := running(t, Antigravity, agentwire.Options{Cwd: "/w"})
		h.quiet(notify(agySession, `{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"Say hello."}}`))
		var notices []string
		for range 2 {
			events, _ := h.update(chunk("agent_message_chunk", "\n⚠ Model produced invalid output.\n", ""))
			wantKinds(t, events, agentwire.ItemUpsert)
			if row := events[0].Item; row.Tone != agentwire.ToneInfo || row.Text != "Model produced invalid output." {
				t.Fatalf("retry notice %+v", row)
			}
			notices = append(notices, events[0].Item.ID)
		}
		if notices[0] == notices[1] {
			t.Fatalf("both notices share the row %q", notices[0])
		}
		events, _ := h.update(chunk("agent_message_chunk", "Hello from fake model.", ""))
		wantKinds(t, events, agentwire.TextDelta)
		events, _ = h.apply(`{"jsonrpc":"2.0","result":{"stopReason":"end_turn","usage":{"inputTokens":30,"outputTokens":5,"cachedReadTokens":0,"cachedWriteTokens":0,"thoughtTokens":0,"totalTokens":35}},"id":3}`)
		wantKinds(t, events, agentwire.ItemUpsert, agentwire.TurnEnded)
		if events[0].Item.Text != "Hello from fake model." {
			t.Fatalf("reply %+v", events[0].Item)
		}
		if end := events[1]; end.Outcome != agentwire.Completed || *end.Usage.TotalTokens != 35 || *end.Usage.ReasoningTokens != 0 || *end.Usage.CacheWriteTokens != 0 {
			t.Fatalf("turn end %+v", end)
		}
	})
	t.Run("recovered", func(t *testing.T) {
		// A failure the model then got past is a notice, not the outcome.
		h := running(t, Antigravity, agentwire.Options{Cwd: "/w"})
		h.update(chunk("agent_message_chunk", "\n⚠ request failed (code 503): unavailable\n", "step-1"))
		h.update(chunk("agent_message_chunk", "Done.", "step-2"))
		events, _ := h.apply(`{"jsonrpc":"2.0","result":{"stopReason":"end_turn"},"id":3}`)
		if end := ended(t, events); end.Outcome != agentwire.Completed {
			t.Fatalf("turn end %+v", end)
		}
	})
}

func TestAntigravityHandshakeAppliesChoices(t *testing.T) {
	o := agentwire.Options{Cwd: "/w", Model: "gemini-4-hydrogen", Effort: "ultra", Permission: agentwire.PermissionAcceptEdits, AddDirs: []string{"/a", "/b"}}
	h := harness{t, New(Antigravity)}
	launch := h.d.Launch(o)
	if !slices.Equal(launch.Args, []string{"acp", "--add-dir", "/a", "--add-dir", "/b"}) || launch.Env["AGY_CLI_DISABLE_AUTO_UPDATE"] != "true" {
		t.Fatalf("launch %+v", launch)
	}
	full := o
	full.Permission = agentwire.PermissionFullAccess
	if args := h.d.Launch(full).Args; !slices.Equal(args, []string{"acp", "--dangerously-skip-permissions", "--add-dir", "/a", "--add-dir", "/b"}) {
		t.Fatalf("full access launch %v", args)
	}

	h.d.Start(o)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o)
	h.apply(agyInit)
	events, frames := h.apply(agyNew)
	wantKinds(t, events, agentwire.SessionBound, agentwire.CatalogChanged)
	// The session's model option lists families; their levels are the efforts.
	cat := events[1].Catalog
	wantEfforts := []agentwire.Choice{{ID: "low", Label: "Low"}, {ID: "medium", Label: "Medium"}, {ID: "high", Label: "High"}, {ID: "xhigh", Label: "Extra"}}
	if len(cat.Models) != 2 || cat.Models[0].ID != "gemini-helium" || cat.Models[1].Label != "Gemini Hydrogen" || !slices.Equal(cat.Models[1].Efforts, wantEfforts) || cat.Model != "gemini-helium" || cat.Effort != "high" {
		t.Fatalf("catalog %+v", cat)
	}
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/set_config_option","params":{"sessionId":"`+agySession+`","configId":"model","value":"gemini-4-hydrogen"}}`)

	// Each write waits for the answer to the one before.
	switched := strings.Replace(agyOptions, `"currentValue":"gemini-helium"`, `"currentValue":"gemini-4-hydrogen"`, 1)
	events, frames = h.apply(`{"jsonrpc":"2.0","result":{"configOptions":` + switched + `},"id":3}`)
	wantKinds(t, events, agentwire.CatalogChanged)
	if events[0].Catalog.Model != "gemini-4-hydrogen" {
		t.Fatalf("catalog after the switch %+v", events[0].Catalog)
	}
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":4,"method":"session/set_config_option","params":{"sessionId":"`+agySession+`","configId":"thought_level","value":"ultra"}}`)

	// A refused choice is said and the rest goes on.
	events, frames = h.apply(`{"jsonrpc":"2.0","error":{"code":-32602,"message":"Invalid params","data":"unknown thinking level: ultra"},"id":4}`)
	wantKinds(t, events, agentwire.ItemUpsert)
	if row := events[0].Item; row.Kind != agentwire.ItemNotice || row.Tone != agentwire.ToneWarning || !strings.Contains(row.Text, "unknown thinking level: ultra") {
		t.Fatalf("notice %+v", row)
	}
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":5,"method":"session/set_config_option","params":{"sessionId":"`+agySession+`","configId":"mode","value":"accept-edits"}}`)

	accepted := strings.Replace(switched, `"category":"mode","type":"select","currentValue":"default"`, `"category":"mode","type":"select","currentValue":"accept-edits"`, 1)
	events, frames = h.apply(`{"jsonrpc":"2.0","result":{"configOptions":` + accepted + `},"id":5}`)
	wantKinds(t, events)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":6,"method":"session/prompt","params":{"sessionId":"`+agySession+`","prompt":[{"type":"text","text":"hi"}]}}`)
	events, _ = h.apply(`{"jsonrpc":"2.0","result":{"stopReason":"end_turn"},"id":6}`)
	wantKinds(t, events, agentwire.TurnEnded)

	// The refused effort is not written again while nothing changed.
	frames = h.d.Turn(agentwire.Turn{MessageID: "m2", Text: "again"}, o)
	if method(t, one(t, frames)) != "session/prompt" {
		t.Fatalf("second turn wrote %v", frames)
	}

	if h.d.Stale(o) {
		t.Fatal("stale under the launch options")
	}
	auto := o
	auto.Permission = agentwire.PermissionAuto
	if h.d.Stale(auto) {
		t.Fatal("a permission mode change needs no new process")
	}
	if !h.d.Stale(full) {
		t.Fatal("full access is a launch flag")
	}
	dirs := o
	dirs.AddDirs = []string{"/a"}
	if !h.d.Stale(dirs) {
		t.Fatal("added folders are launch flags")
	}
}

func TestAntigravityInteractionIsQuestion(t *testing.T) {
	// Asked even under full access, which approves tools, not questions.
	h := running(t, Antigravity, agentwire.Options{Cwd: "/w", Permission: agentwire.PermissionFullAccess})
	events, frames := h.apply(`{"jsonrpc":"2.0","id":4,"method":"session/request_permission","params":{"sessionId":"` + agySession + `","toolCall":{"toolCallId":"interaction_7","title":"Which database should I use?"},"options":[{"optionId":"opt_pg","name":"Postgres","kind":"allow_once"},{"optionId":"opt_sqlite","name":"SQLite","kind":"allow_once"}]}}`)
	wantKinds(t, events, agentwire.PromptOpened)
	if len(frames) != 0 {
		t.Fatalf("question wrote %v", frames)
	}
	ask := events[0].Prompt
	if ask.Kind != agentwire.PromptQuestion || len(ask.Questions) != 1 {
		t.Fatalf("prompt %+v", ask)
	}
	q := ask.Questions[0]
	if q.Text != "Which database should I use?" || !slices.Equal(q.Options, []agentwire.QuestionOption{{ID: "opt_pg", Label: "Postgres"}, {ID: "opt_sqlite", Label: "SQLite"}}) {
		t.Fatalf("question %+v", q)
	}
	frames = h.d.Answer(agentwire.Answer{RequestID: ask.RequestID, Answers: []agentwire.QuestionAnswer{{QuestionID: q.ID, OptionIDs: []string{"opt_sqlite"}}}})
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":4,"result":{"outcome":{"outcome":"selected","optionId":"opt_sqlite"}}}`; got != want {
		t.Fatalf("answer\n got %s\nwant %s", got, want)
	}

	// An ordinary permission is approved for the user.
	_, frames = h.apply(`{"jsonrpc":"2.0","id":5,"method":"session/request_permission","params":{"sessionId":"` + agySession + `","toolCall":{"toolCallId":"tool_1","title":"echo hi","kind":"execute"},"options":[{"optionId":"deny","name":"Deny","kind":"reject_once"},{"optionId":"proceed","name":"Allow","kind":"allow_once"}]}}`)
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":5,"result":{"outcome":{"outcome":"selected","optionId":"proceed"}}}`; got != want {
		t.Fatalf("auto approval\n got %s\nwant %s", got, want)
	}
}

func TestAntigravityToolInput(t *testing.T) {
	h := running(t, Antigravity, agentwire.Options{Cwd: "/w"})
	events, _ := h.update(`{"sessionUpdate":"tool_call","toolCallId":"tc-1","title":"echo hello-from-agy","kind":"execute","status":"in_progress","rawInput":{"CommandLine":"echo hello-from-agy","Cwd":"/w","WaitMsBeforeAsync":500}}`)
	tool := last(t, events, "tool:tc-1").Tool
	if tool.Name != "execute" || string(tool.Input) != `{"command":"echo hello-from-agy","cwd":"/w"}` || tool.Status != agentwire.ToolRunning {
		t.Fatalf("command %+v input %s", tool, tool.Input)
	}
	events, _ = h.update(`{"sessionUpdate":"tool_call_update","toolCallId":"tc-1","status":"completed","rawOutput":{"combinedOutput":"hello-from-agy\n","exit_code":0}}`)
	tool = last(t, events, "tool:tc-1").Tool
	if tool.Status != agentwire.ToolCompleted || tool.Output != "hello-from-agy\n" || tool.ExitCode == nil || *tool.ExitCode != 0 || string(tool.Input) != `{"command":"echo hello-from-agy","cwd":"/w"}` {
		t.Fatalf("completed command %+v", tool)
	}

	events, _ = h.update(`{"sessionUpdate":"tool_call","toolCallId":"tc-2","title":"Write note2.txt","kind":"edit","status":"pending","rawInput":{"TargetFile":"/w/note2.txt","CodeContent":"hi","Overwrite":true}}`)
	tool = last(t, events, "tool:tc-2").Tool
	if tool.Name != "edit" || string(tool.Input) != `{"file_path":"/w/note2.txt","content":"hi","Overwrite":true}` {
		t.Fatalf("write input %s name %q", tool.Input, tool.Name)
	}
	// A spelling the rows already read is left alone.
	events, _ = h.update(`{"sessionUpdate":"tool_call","toolCallId":"tc-3","title":"Search","kind":"search","status":"pending","rawInput":{"Query":"TODO","query":"FIXME","SearchDirectory":"/w","TargetContent":"a","ReplacementContent":"b"}}`)
	if in := string(last(t, events, "tool:tc-3").Tool.Input); in != `{"Query":"TODO","query":"FIXME","directory":"/w","old_string":"a","new_string":"b"}` {
		t.Fatalf("aliased input %s", in)
	}
}

func TestResume(t *testing.T) {
	t.Run("load drops the replay", func(t *testing.T) {
		o := agentwire.Options{Cwd: "/w", ResumeID: ompSession, Model: "anthropic/claude-fable-5"}
		h := harness{t, New(OMP)}
		// A reopened conversation keeps its model until the session is told.
		if args := h.d.Launch(o).Args; !slices.Equal(args, []string{"acp"}) {
			t.Fatalf("resume launch %v", args)
		}
		h.d.Start(o)
		h.d.Turn(agentwire.Turn{MessageID: "m7", Text: "go on"}, o)
		_, frames := h.apply(ompInit)
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":2,"method":"session/load","params":{"sessionId":"`+ompSession+`","cwd":"/w","mcpServers":[]}}`)

		h.quiet(notify(ompSession, `{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"old question"}}`))
		h.quiet(notify(ompSession, chunk("agent_message_chunk", "old answer", "old-1")))
		h.quiet(notify(ompSession, ompBashPending))
		h.quiet(notify(ompSession, `{"sessionUpdate":"session_info_update","title":"Old title"}`))

		events, frames := h.apply(`{"jsonrpc":"2.0","id":2,"result":{"configOptions":` + ompOptions + `}}`)
		wantKinds(t, events, agentwire.SessionBound, agentwire.CatalogChanged)
		if events[0].ProviderSessionID != ompSession {
			t.Fatalf("bound %q", events[0].ProviderSessionID)
		}
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/set_config_option","params":{"sessionId":"`+ompSession+`","configId":"model","value":"anthropic/claude-fable-5"}}`)
		_, frames = h.apply(`{"jsonrpc":"2.0","id":3,"result":{"configOptions":` + strings.Replace(ompOptions, `"currentValue":"openai-codex/gpt-6.2-sol"`, `"currentValue":"anthropic/claude-fable-5"`, 1) + `}}`)
		if method(t, one(t, frames)) != "session/prompt" {
			t.Fatalf("wrote %v, want the held prompt", frames)
		}
		events, _ = h.update(chunk("agent_message_chunk", "new answer", "new-1"))
		wantKinds(t, events, agentwire.TextDelta)
		if events[0].ItemID != "m7:new-1:assistant:0" {
			t.Fatalf("row %q", events[0].ItemID)
		}
	})
	t.Run("antigravity resumes", func(t *testing.T) {
		o := agentwire.Options{Cwd: "/w", ResumeID: agySession}
		h := harness{t, New(Antigravity)}
		h.d.Start(o)
		_, frames := h.apply(agyInit)
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":2,"method":"session/resume","params":{"sessionId":"`+agySession+`","cwd":"/w","mcpServers":[]}}`)
		events, frames := h.apply(`{"jsonrpc":"2.0","result":{"configOptions":` + agyOptions + `},"id":2}`)
		wantKinds(t, events, agentwire.SessionBound, agentwire.CatalogChanged)
		if len(frames) != 0 {
			t.Fatalf("idle handshake wrote %v", frames)
		}
		// The turn that follows a finished handshake goes straight out.
		frames = h.d.Turn(agentwire.Turn{MessageID: "m2", Text: "hi"}, o)
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"`+agySession+`","prompt":[{"type":"text","text":"hi"}]}}`)
	})
	t.Run("failed load starts anew", func(t *testing.T) {
		o := agentwire.Options{Cwd: "/w", ResumeID: "gone-session"}
		h := harness{t, New(OMP)}
		h.d.Start(o)
		h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o)
		h.apply(ompInit)
		events, frames := h.apply(`{"jsonrpc":"2.0","id":2,"error":{"code":-32002,"message":"Resource not found","data":{"details":"Session not found: gone-session"}}}`)
		wantKinds(t, events, agentwire.SessionLost, agentwire.ItemUpsert)
		if row := events[1].Item; row.Kind != agentwire.ItemNotice || row.Tone != agentwire.ToneWarning || row.Text != "The previous conversation could not be restored; started a new one." {
			t.Fatalf("notice %+v", row)
		}
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/new","params":{"cwd":"/w","mcpServers":[]}}`)
		events, frames = h.apply(strings.Replace(ompNew, `"id":2`, `"id":3`, 1))
		wantKinds(t, events, agentwire.SessionBound, agentwire.CatalogChanged)
		if events[0].ProviderSessionID != ompSession {
			t.Fatalf("bound %q", events[0].ProviderSessionID)
		}
		if method(t, one(t, frames)) != "session/prompt" {
			t.Fatalf("wrote %v, want the held prompt", frames)
		}
	})
}

func TestNotSignedIn(t *testing.T) {
	const refused = `{"jsonrpc":"2.0","id":%ID%,"error":{"code":-32000,"message":"Authentication required"}}`
	reply := func(id string) string { return strings.Replace(refused, "%ID%", id, 1) }

	t.Run("omp authenticates once", func(t *testing.T) {
		o := agentwire.Options{Cwd: "/w"}
		h := harness{t, New(OMP)}
		h.d.Start(o)
		h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o)
		h.apply(ompInit)
		events, frames := h.apply(reply("2"))
		wantKinds(t, events)
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"authenticate","params":{"methodId":"agent"}}`)
		_, frames = h.apply(`{"jsonrpc":"2.0","id":3,"result":{}}`)
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":4,"method":"session/new","params":{"cwd":"/w","mcpServers":[]}}`)
		events, frames = h.apply(reply("4"))
		wantKinds(t, events, agentwire.TurnEnded)
		if end := events[0]; end.Outcome != agentwire.Failed || end.Error != "OMP isn't signed in. Run `omp` in a terminal and use /login." {
			t.Fatalf("turn end %+v", end)
		}
		if len(frames) != 0 {
			t.Fatalf("wrote %v", frames)
		}

		// The next turn asks again, so it too is settled by an answer.
		frames = h.d.Turn(agentwire.Turn{MessageID: "m2", Text: "signed in now"}, o)
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":5,"method":"session/new","params":{"cwd":"/w","mcpServers":[]}}`)
		events, frames = h.apply(strings.Replace(ompNew, `"id":2`, `"id":5`, 1))
		wantKinds(t, events, agentwire.SessionBound, agentwire.CatalogChanged)
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":6,"method":"session/prompt","params":{"sessionId":"`+ompSession+`","prompt":[{"type":"text","text":"signed in now"}]}}`)
	})
	t.Run("antigravity needs the user", func(t *testing.T) {
		o := agentwire.Options{Cwd: "/w"}
		h := harness{t, New(Antigravity)}
		h.d.Start(o)
		h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o)
		h.apply(agyInit)
		events, frames := h.apply(reply("2"))
		wantKinds(t, events, agentwire.TurnEnded)
		if end := events[0]; end.Outcome != agentwire.Failed || end.Error != "Antigravity isn't signed in. Run `agy login` in a terminal." {
			t.Fatalf("turn end %+v", end)
		}
		if len(frames) != 0 {
			t.Fatalf("wrote %v", frames)
		}
	})
	t.Run("on the prompt", func(t *testing.T) {
		h := running(t, Antigravity, agentwire.Options{Cwd: "/w"})
		events, _ := h.apply(reply("3"))
		if end := ended(t, events); end.Outcome != agentwire.Failed || end.Error != "Antigravity isn't signed in. Run `agy login` in a terminal." {
			t.Fatalf("turn end %+v", end)
		}
	})
}

func TestHandshakeFailureEndsHeldTurn(t *testing.T) {
	o := agentwire.Options{Cwd: "/w"}
	h := harness{t, New(OMP)}
	h.d.Start(o)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o)
	events, frames := h.apply(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":2,"agentCapabilities":{}}}`)
	wantKinds(t, events, agentwire.TurnEnded)
	if end := events[0]; end.Outcome != agentwire.Failed || !strings.Contains(end.Error, "version 2") {
		t.Fatalf("turn end %+v", end)
	}
	if len(frames) != 0 {
		t.Fatalf("wrote %v", frames)
	}
}

func TestPromptEndings(t *testing.T) {
	cases := []struct {
		name    string
		dialect Dialect
		reply   string
		outcome agentwire.Outcome
		reason  string
	}{
		{"cancelled", OMP, `"result":{"stopReason":"cancelled"}`, agentwire.Cancelled, ""},
		{"refusal", OMP, `"result":{"stopReason":"refusal"}`, agentwire.Failed, "refused"},
		{"throttled stop", OMP, `"result":{"stopReason":"rate_limit"}`, agentwire.Failed, "rate limit"},
		{"failed stop", OMP, `"result":{"stopReason":"error"}`, agentwire.Failed, "reported an error"},
		{"throttled request", OMP, `"error":{"code":429,"message":"Too many requests"}`, agentwire.Failed, "Too many requests"},
		{"spent allowance", OMP, `"error":{"code":429,"message":"subscription:free-usage-exhausted"}`, agentwire.Failed, "free usage allowance"},
		{"spent balance", OMP, `"error":{"code":-32603,"message":"Payment required","data":{"http_status":402,"message":"usage balance exhausted"}}`, agentwire.Failed, "usage balance"},
		{"conflicting balance", OMP, `"error":{"code":-32603,"message":"Throttled","data":{"http_status":429,"message":"usage balance exhausted"}}`, agentwire.Failed, "Throttled"},
		{"max tokens", Antigravity, `"result":{"stopReason":"max_tokens"}`, agentwire.Failed, "output limit"},
		{"max requests", OMP, `"result":{"stopReason":"max_turn_requests"}`, agentwire.Failed, "limit of model requests"},
		{"error details", OMP, `"error":{"code":-32603,"message":"Internal error","data":{"details":"Provider request failed: overloaded"}}`, agentwire.Failed, "Provider request failed: overloaded"},
		{"error text data", Antigravity, `"error":{"code":-32603,"message":"Internal error","data":"model unavailable"}`, agentwire.Failed, "model unavailable"},
		{"error message", Antigravity, `"error":{"code":-32602,"message":"Invalid params"}`, agentwire.Failed, "Invalid params"},
		{"busy", OMP, `"error":{"code":-32003,"message":"Busy","data":{"reason":"session_busy"}}`, agentwire.Failed, "OMP is still busy with the previous request. Try again."},
		{"no key", OMP, `"error":{"code":-32603,"message":"Internal error","data":{"details":"No API key found for anthropic"}}`, agentwire.Failed, "No API key found for anthropic. Run `omp` in a terminal and use /login."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := running(t, c.dialect, agentwire.Options{Cwd: "/w"})
			events, _ := h.apply(`{"jsonrpc":"2.0","id":3,` + c.reply + `}`)
			end := ended(t, events)
			if end.Outcome != c.outcome || !strings.Contains(end.Error, c.reason) || (c.reason == "") != (end.Error == "") {
				t.Fatalf("turn end %+v, want %s %q", end, c.outcome, c.reason)
			}
		})
	}
}

func TestInterrupt(t *testing.T) {
	h := running(t, OMP, agentwire.Options{Cwd: "/w"})
	h.update(ompBashPending)
	h.update(chunk("agent_message_chunk", "Working", "message-1"))
	events, _ := h.apply(ompPermission)
	request := events[0].Prompt.RequestID

	frames := h.d.Interrupt()
	if len(frames) != 2 {
		t.Fatalf("interrupt wrote %v", frames)
	}
	if got, want := frames[0], `{"jsonrpc":"2.0","id":0,"result":{"outcome":{"outcome":"cancelled"}}}`; got != want {
		t.Fatalf("withdrawn permission\n got %s\nwant %s", got, want)
	}
	sameJSON(t, frames[1], `{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"`+ompSession+`"}}`)
	if frames := h.d.Answer(agentwire.Answer{RequestID: request, OptionID: "allow_once"}); frames != nil {
		t.Fatalf("answer to a withdrawn prompt wrote %v", frames)
	}

	// A request after the stop is refused, not asked.
	events, frames = h.apply(strings.Replace(ompPermission, `"id":0`, `"id":1`, 1))
	wantKinds(t, events, agentwire.PromptClosed)
	if events[0].RequestID != request {
		t.Fatalf("closed %q, want %q", events[0].RequestID, request)
	}
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":1,"result":{"outcome":{"outcome":"cancelled"}}}`; got != want {
		t.Fatalf("late permission\n got %s\nwant %s", got, want)
	}

	// OMP may report the stopped prompt as ended; the user cancelled it.
	events, _ = h.apply(`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`)
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.TurnEnded)
	if row := last(t, events, "m1:message-1:assistant:0"); row.Text != "Working" {
		t.Fatalf("reply %+v", row)
	}
	if tool := last(t, events, "tool:"+bashCall).Tool; tool.Status != agentwire.ToolFailed || tool.Name != "bash" {
		t.Fatalf("stopped tool %+v", tool)
	}
	if end := ended(t, events); end.Outcome != agentwire.Cancelled || end.Error != "" {
		t.Fatalf("turn end %+v", end)
	}
}

func TestInterruptedPromptErrorIsCancelled(t *testing.T) {
	h := running(t, OMP, agentwire.Options{Cwd: "/w"})
	sameJSON(t, one(t, h.d.Interrupt()), `{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"`+ompSession+`"}}`)
	events, _ := h.apply(`{"jsonrpc":"2.0","id":3,"error":{"code":-32603,"message":"Internal error","data":{"details":"Request was aborted"}}}`)
	if end := ended(t, events); end.Outcome != agentwire.Cancelled || end.Error != "" {
		t.Fatalf("turn end %+v", end)
	}
}

func TestTurnDuringHandshakeChoices(t *testing.T) {
	// The handshake starts on the launch options; the turn that arrives
	// while it writes them brings its own, which win.
	h := harness{t, New(Antigravity)}
	h.d.Start(agentwire.Options{Cwd: "/w", Model: "gemini-4-hydrogen"})
	h.apply(agyInit)
	_, frames := h.apply(agyNew)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/set_config_option","params":{"sessionId":"`+agySession+`","configId":"model","value":"gemini-4-hydrogen"}}`)

	if frames := h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, agentwire.Options{Cwd: "/w", Model: "gemini-helium", Effort: "low"}); frames != nil {
		t.Fatalf("turn under a pending write wrote %v", frames)
	}
	switched := strings.Replace(agyOptions, `"currentValue":"gemini-helium"`, `"currentValue":"gemini-4-hydrogen"`, 1)
	_, frames = h.apply(`{"jsonrpc":"2.0","result":{"configOptions":` + switched + `},"id":3}`)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":4,"method":"session/set_config_option","params":{"sessionId":"`+agySession+`","configId":"model","value":"gemini-helium"}}`)
	_, frames = h.apply(`{"jsonrpc":"2.0","result":{"configOptions":` + agyOptions + `},"id":4}`)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":5,"method":"session/set_config_option","params":{"sessionId":"`+agySession+`","configId":"thought_level","value":"low"}}`)
	lowered := strings.Replace(agyOptions, `"category":"thought_level","type":"select","currentValue":"high"`, `"category":"thought_level","type":"select","currentValue":"low"`, 1)
	_, frames = h.apply(`{"jsonrpc":"2.0","result":{"configOptions":` + lowered + `},"id":5}`)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":6,"method":"session/prompt","params":{"sessionId":"`+agySession+`","prompt":[{"type":"text","text":"hi"}]}}`)
}

func TestInterruptHeldTurn(t *testing.T) {
	o := agentwire.Options{Cwd: "/w"}
	h := harness{t, New(OMP)}
	h.d.Start(o)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o)
	h.apply(ompInit)
	if frames := h.d.Interrupt(); frames != nil {
		t.Fatalf("interrupt before the prompt wrote %v", frames)
	}
	events, frames := h.apply(ompNew)
	wantKinds(t, events, agentwire.SessionBound, agentwire.CatalogChanged, agentwire.TurnEnded)
	if events[2].Outcome != agentwire.Cancelled || len(frames) != 0 {
		t.Fatalf("turn end %+v, frames %v", events[2], frames)
	}
}

func TestElicitation(t *testing.T) {
	const form = `{"jsonrpc":"2.0","id":"ask-1","method":"elicitation/create","params":{"sessionId":"` + ompSession + `","mode":"form","message":"Before I deploy","requestedSchema":{"type":"object","properties":{"note":{"type":"string","description":"Anything to add?"},"confirm":{"type":"boolean","title":"Deploy to production?"},"region":{"type":"string","title":"Region","oneOf":[{"const":"eu","title":"Europe"},{"const":"us","title":"United States","description":"us-east-1"}]},"size":{"type":"string","enum":["small","large"]},"tags":{"type":"array","title":"Tags","items":{"anyOf":[{"const":"a","title":"Alpha"},{"const":"b","title":"Beta"}]}},"replicas":{"type":"integer","title":"Replicas"},"ratio":{"type":"number"}},"required":["confirm","region"]}}}`

	h := running(t, OMP, agentwire.Options{Cwd: "/w"})
	events, frames := h.apply(form)
	wantKinds(t, events, agentwire.PromptOpened)
	if len(frames) != 0 {
		t.Fatalf("form wrote %v", frames)
	}
	ask := events[0].Prompt
	if ask.Kind != agentwire.PromptQuestion || ask.Title != "Before I deploy" {
		t.Fatalf("prompt %+v", ask)
	}
	want := []agentwire.Question{
		{ID: "confirm", Text: "Deploy to production?", Options: []agentwire.QuestionOption{{ID: "true", Label: "Yes"}, {ID: "false", Label: "No"}}},
		{ID: "region", Text: "Region", Options: []agentwire.QuestionOption{{ID: "eu", Label: "Europe"}, {ID: "us", Label: "United States", Description: "us-east-1"}}},
		{ID: "note", Text: "Anything to add?", FreeText: true},
		{ID: "size", Text: "size", Options: []agentwire.QuestionOption{{ID: "small", Label: "small"}, {ID: "large", Label: "large"}}},
		{ID: "tags", Text: "Tags", Multi: true, Options: []agentwire.QuestionOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}},
		{ID: "replicas", Text: "Replicas", FreeText: true},
		{ID: "ratio", Text: "ratio", FreeText: true},
	}
	if !reflect.DeepEqual(ask.Questions, want) {
		t.Fatalf("questions\n got %+v\nwant %+v", ask.Questions, want)
	}

	// Answers go back in the JSON types the schema asks; a field left
	// unanswered is left out.
	frames = h.d.Answer(agentwire.Answer{RequestID: ask.RequestID, Answers: []agentwire.QuestionAnswer{
		{QuestionID: "confirm", OptionIDs: []string{"true"}},
		{QuestionID: "region", OptionIDs: []string{"us"}},
		{QuestionID: "note", Text: "ship it"},
		{QuestionID: "size"},
		{QuestionID: "tags", OptionIDs: []string{"a", "b"}},
		{QuestionID: "replicas", Text: "3"},
		{QuestionID: "ratio", Text: "half"},
	}})
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":"ask-1","result":{"action":"accept","content":{"confirm":true,"region":"us","note":"ship it","tags":["a","b"],"replicas":3,"ratio":"half"}}}`)

	events, _ = h.apply(strings.Replace(form, `"id":"ask-1"`, `"id":"ask-2"`, 1))
	frames = h.d.Answer(agentwire.Answer{RequestID: events[0].Prompt.RequestID, Cancelled: true})
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":"ask-2","result":{"action":"cancel"}}`; got != want {
		t.Fatalf("dismissed form\n got %s\nwant %s", got, want)
	}

	// A form still open when the turn ends is withdrawn.
	events, _ = h.apply(strings.Replace(form, `"id":"ask-1"`, `"id":"ask-3"`, 1))
	open := events[0].Prompt.RequestID
	events, frames = h.apply(`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`)
	wantKinds(t, events, agentwire.PromptClosed, agentwire.TurnEnded)
	if events[0].RequestID != open {
		t.Fatalf("closed %q, want %q", events[0].RequestID, open)
	}
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":"ask-3","result":{"action":"cancel"}}`; got != want {
		t.Fatalf("withdrawn form\n got %s\nwant %s", got, want)
	}

	// Sign-in pages are not opened.
	_, frames = h.apply(`{"jsonrpc":"2.0","id":9,"method":"elicitation/create","params":{"sessionId":"` + ompSession + `","mode":"url","message":"Sign in","elicitationId":"e1","url":"https://example.com/login"}}`)
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":9,"result":{"action":"decline"}}`; got != want {
		t.Fatalf("url elicitation\n got %s\nwant %s", got, want)
	}
}

func TestUnmodeledInput(t *testing.T) {
	h := running(t, OMP, agentwire.Options{Cwd: "/w"})
	events, frames := h.apply(`{"jsonrpc":"2.0","id":7,"method":"fs/read_text_file","params":{"sessionId":"` + ompSession + `","path":"/etc/hosts"}}`)
	wantKinds(t, events)
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":7,"error":{"code":-32601,"message":"Unsupported ACP client method: fs/read_text_file"}}`; got != want {
		t.Fatalf("unknown request\n got %s\nwant %s", got, want)
	}

	// A request for another conversation is refused.
	_, frames = h.apply(strings.Replace(ompPermission, ompSession, "another-session", 1))
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":0,"result":{"outcome":{"outcome":"cancelled"}}}`; got != want {
		t.Fatalf("foreign permission\n got %s\nwant %s", got, want)
	}

	for _, line := range []string{
		"",
		"Fetching extensions...",
		`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_tu`,
		`[1,2,3]`,
		`null`,
		`"text"`,
		`{}`,
		`{"jsonrpc":"2.0","method":"_omp/retry/start","params":{"attempt":1}}`,
		`{"jsonrpc":"2.0","id":99,"result":{}}`,
		`{"jsonrpc":"2.0","method":"session/update","params":null}`,
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + ompSession + `","update":"oops"}}`,
		notify("another-session", chunk("agent_message_chunk", "not ours", "")),
		notify(ompSession, `{"sessionUpdate":"agent_message_chunk","content":{"type":"image","data":"AAAA","mimeType":"image/png"}}`),
		notify(ompSession, `{"sessionUpdate":"tool_call_update","status":"completed"}`),
		notify(ompSession, `{"sessionUpdate":"compaction_update"}`),
	} {
		h.quiet(line)
	}
	// The turn is still the one waiting on its prompt.
	events, _ = h.apply(`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`)
	if end := ended(t, events); end.Outcome != agentwire.Completed {
		t.Fatalf("turn end %+v", end)
	}
}

func TestLaterTurnAppliesChangedChoices(t *testing.T) {
	// The model of a new OMP conversation rides on its command line, in
	// whatever spelling the user picked.
	o := agentwire.Options{Cwd: "/w", Model: "sol"}
	h := harness{t, New(OMP)}
	if args := h.d.Launch(o).Args; !slices.Equal(args, []string{"acp", "--model", "sol"}) {
		t.Fatalf("launch %v", args)
	}
	h = running(t, OMP, o)
	h.apply(`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`)

	o.Model, o.Effort = "anthropic/claude-fable-5", "high"
	frames := h.d.Turn(agentwire.Turn{MessageID: "m2", Text: "second"}, o)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":4,"method":"session/set_config_option","params":{"sessionId":"`+ompSession+`","configId":"model","value":"anthropic/claude-fable-5"}}`)
	switched := strings.Replace(ompOptions, `"currentValue":"openai-codex/gpt-6.2-sol"`, `"currentValue":"anthropic/claude-fable-5"`, 1)
	events, frames := h.apply(`{"jsonrpc":"2.0","id":4,"result":{"configOptions":` + switched + `}}`)
	wantKinds(t, events, agentwire.CatalogChanged)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":5,"method":"session/set_config_option","params":{"sessionId":"`+ompSession+`","configId":"thinking","value":"high"}}`)
	raised := strings.Replace(switched, `"category":"thought_level","type":"select","currentValue":"auto"`, `"category":"thought_level","type":"select","currentValue":"high"`, 1)
	events, frames = h.apply(`{"jsonrpc":"2.0","id":5,"result":{"configOptions":` + raised + `}}`)
	wantKinds(t, events, agentwire.CatalogChanged)
	if cat := events[0].Catalog; cat.Model != "anthropic/claude-fable-5" || cat.Effort != "high" {
		t.Fatalf("catalog %+v", cat)
	}
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":6,"method":"session/prompt","params":{"sessionId":"`+ompSession+`","prompt":[{"type":"text","text":"second"}]}}`)
	h.apply(`{"jsonrpc":"2.0","id":6,"result":{"stopReason":"end_turn"}}`)

	// Choices already in force are not written again.
	frames = h.d.Turn(agentwire.Turn{MessageID: "m3", Text: "third"}, o)
	if method(t, one(t, frames)) != "session/prompt" {
		t.Fatalf("unchanged turn wrote %v", frames)
	}
	if h.d.Stale(agentwire.Options{Cwd: "/w", Permission: agentwire.PermissionFullAccess, AddDirs: []string{"/x"}}) {
		t.Fatal("OMP takes every change live")
	}
}

func TestCatalogSources(t *testing.T) {
	o := agentwire.Options{Cwd: "/w"}
	t.Run("grouped model option", func(t *testing.T) {
		h := harness{t, New(OMP)}
		h.d.Start(o)
		h.apply(ompInit)
		events, _ := h.apply(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s-1","configOptions":[{"id":"model","category":"model","type":"select","currentValue":"b/x","options":[{"name":"Alpha","options":[{"value":"a/x","name":"X"}]},{"name":"Beta","options":[{"value":"b/x","name":"X"},{"value":"b/y","name":"Y","description":"the other"}]}]}]}}`)
		wantKinds(t, events, agentwire.SessionBound, agentwire.CatalogChanged)
		want := agentwire.Catalog{Model: "b/x", Models: []agentwire.Model{
			{ID: "a/x", Label: "X (Alpha)"},
			{ID: "b/x", Label: "X (Beta)"},
			{ID: "b/y", Label: "Y", Description: "the other"},
		}}
		if !reflect.DeepEqual(*events[1].Catalog, want) {
			t.Fatalf("catalog\n got %+v\nwant %+v", *events[1].Catalog, want)
		}
	})
	t.Run("model list without an option", func(t *testing.T) {
		h := harness{t, New(OMP)}
		h.d.Start(o)
		h.apply(ompInit)
		events, _ := h.apply(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s-1","models":{"availableModels":[{"modelId":"fast","name":"Fast"},{"modelId":"deep","name":"Deep","description":"slow"}],"currentModelId":"fast"}}}`)
		wantKinds(t, events, agentwire.SessionBound, agentwire.CatalogChanged)
		want := agentwire.Catalog{Model: "fast", Models: []agentwire.Model{{ID: "fast", Label: "Fast"}, {ID: "deep", Label: "Deep", Description: "slow"}}}
		if !reflect.DeepEqual(*events[1].Catalog, want) {
			t.Fatalf("catalog\n got %+v\nwant %+v", *events[1].Catalog, want)
		}
		// Such an agent takes the pick through session/set_model.
		pick := o
		pick.Model = "deep"
		frames := h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, pick)
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/set_model","params":{"sessionId":"s-1","modelId":"deep"}}`)
		events, frames = h.apply(`{"jsonrpc":"2.0","id":3,"result":{}}`)
		wantKinds(t, events, agentwire.CatalogChanged)
		if events[0].Catalog.Model != "deep" {
			t.Fatalf("catalog %+v", events[0].Catalog)
		}
		if method(t, one(t, frames)) != "session/prompt" {
			t.Fatalf("wrote %v, want the held prompt", frames)
		}
	})
}

func TestSessionTitleAndWithdrawnPrompt(t *testing.T) {
	h := running(t, OMP, agentwire.Options{Cwd: "/w"})
	events, _ := h.update(`{"sessionUpdate":"session_info_update","updatedAt":"2026-10-08T18:56:27.031Z","title":"Captured conversation"}`)
	wantKinds(t, events, agentwire.TitleChanged)
	if events[0].Text != "Captured conversation" {
		t.Fatalf("title %q", events[0].Text)
	}
	h.quiet(notify(ompSession, `{"sessionUpdate":"session_info_update","title":"Captured conversation"}`))

	h.update(ompBashPending)
	events, _ = h.apply(ompPermission)
	request := events[0].Prompt.RequestID
	events, frames := h.apply(`{"jsonrpc":"2.0","method":"$/cancel_request","params":{"requestId":0}}`)
	wantKinds(t, events, agentwire.PromptClosed)
	if events[0].RequestID != request {
		t.Fatalf("closed %q, want %q", events[0].RequestID, request)
	}
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":0,"result":{"outcome":{"outcome":"cancelled"}}}`; got != want {
		t.Fatalf("withdrawn permission\n got %s\nwant %s", got, want)
	}
	if frames := h.d.Answer(agentwire.Answer{RequestID: request, OptionID: "allow_once"}); frames != nil {
		t.Fatalf("answer to a withdrawn prompt wrote %v", frames)
	}
}

func TestPromptImages(t *testing.T) {
	turn := agentwire.Turn{MessageID: "m1", Text: "what is this?", Images: []agentwire.Image{{Path: "/tmp/shot.png", MimeType: "image/png", Data: []byte("png-bytes")}}}
	o := agentwire.Options{Cwd: "/w"}

	h := harness{t, New(OMP)}
	h.d.Start(o)
	h.d.Turn(turn, o)
	h.apply(ompInit)
	_, frames := h.apply(ompNew)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"`+ompSession+`","prompt":[{"type":"text","text":"what is this?"},{"type":"image","mimeType":"image/png","data":"cG5nLWJ5dGVz"}]}}`)

	// An agent that takes no images gets the file named instead.
	h = harness{t, New(OMP)}
	h.d.Start(o)
	h.d.Turn(turn, o)
	h.apply(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"promptCapabilities":{"image":false}}}}`)
	_, frames = h.apply(ompNew)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"`+ompSession+`","prompt":[{"type":"text","text":"what is this?\n[Attached image: /tmp/shot.png]"}]}}`)
}

func TestRestoreRejectsLegacyOMPBotState(t *testing.T) {
	if err := New(OMP).Restore([]byte(`{"Message":"old turn","Mode":"plan"}`)); err == nil {
		t.Fatal("restored legacy OMP RPC state into an ACP driver")
	}
}

func TestRestoreMidTurn(t *testing.T) {
	h := running(t, OMP, agentwire.Options{Cwd: "/w"})
	h.update(ompBashPending)
	h.update(chunk("agent_message_chunk", "Half a ", "message-2"))
	events, _ := h.apply(ompPermission)
	request := events[0].Prompt.RequestID

	saved, err := h.d.State()
	if err != nil {
		t.Fatal(err)
	}
	if err := New(Antigravity).Restore(saved); err == nil {
		t.Fatal("OMP state restored into an Antigravity driver")
	}
	h = harness{t, New(OMP)}
	if err := h.d.Restore(saved); err != nil {
		t.Fatal(err)
	}

	frames := h.d.Answer(agentwire.Answer{RequestID: request, OptionID: "reject_once"})
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":0,"result":{"outcome":{"outcome":"selected","optionId":"reject_once"}}}`; got != want {
		t.Fatalf("answer after restore\n got %s\nwant %s", got, want)
	}
	// An update that names only what changed still yields the whole row.
	events, _ = h.update(`{"sessionUpdate":"tool_call_update","toolCallId":"` + bashCall + `","status":"failed","rawOutput":"Permission denied"}`)
	if tool := last(t, events, "tool:"+bashCall).Tool; tool.Name != "bash" || tool.Status != agentwire.ToolFailed || tool.Output != "Permission denied" || string(tool.Input) != `{"command":"echo hello-from-omp"}` {
		t.Fatalf("tool after restore %+v", tool)
	}
	events, _ = h.update(chunk("agent_message_chunk", "sentence.", "message-2"))
	wantKinds(t, events, agentwire.TextDelta)
	if e := events[0]; e.ItemID != "m1:message-2:assistant:0" || e.Text != "sentence." {
		t.Fatalf("delta after restore %+v", e)
	}
	events, _ = h.apply(`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`)
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.TurnEnded)
	if events[0].Item.Text != "Half a sentence." || events[1].Outcome != agentwire.Completed {
		t.Fatalf("end after restore: row %+v, turn %+v", events[0].Item, events[1])
	}

	// A handshake restored half way still sends its held turn.
	o := agentwire.Options{Cwd: "/w"}
	h = harness{t, New(Antigravity)}
	h.d.Start(o)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "held"}, o)
	h.apply(agyInit)
	if saved, err = h.d.State(); err != nil {
		t.Fatal(err)
	}
	h = harness{t, New(Antigravity)}
	if err := h.d.Restore(saved); err != nil {
		t.Fatal(err)
	}
	_, frames = h.apply(agyNew)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"`+agySession+`","prompt":[{"type":"text","text":"held"}]}}`)
}

func TestExited(t *testing.T) {
	h := running(t, OMP, agentwire.Options{Cwd: "/w"})
	h.update(ompBashPending)
	events, _ := h.apply(ompPermission)
	request := events[0].Prompt.RequestID

	events = h.d.Exited("warning: slow start\n\nError: ENOSPC: no space left on device\n\n")
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.PromptClosed, agentwire.TurnEnded)
	if tool := events[0].Item.Tool; tool.Status != agentwire.ToolFailed {
		t.Fatalf("tool %+v", tool)
	}
	if events[1].RequestID != request {
		t.Fatalf("closed %q, want %q", events[1].RequestID, request)
	}
	if end := events[2]; end.Outcome != agentwire.Failed || end.Error != "OMP exited: warning: slow start\nError: ENOSPC: no space left on device" {
		t.Fatalf("turn end %+v", end)
	}
	if events := h.d.Exited("again"); len(events) != 0 {
		t.Fatalf("second exit reported %v", kinds(events))
	}

	// A turn held in the handshake fails too, with words even without stderr.
	o := agentwire.Options{Cwd: "/w"}
	h = harness{t, New(Antigravity)}
	h.d.Start(o)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o)
	events = h.d.Exited(" \n")
	wantKinds(t, events, agentwire.TurnEnded)
	if end := events[0]; end.Outcome != agentwire.Failed || end.Error != "Antigravity exited before the turn finished." {
		t.Fatalf("turn end %+v", end)
	}
}

func TestParseModels(t *testing.T) {
	t.Run("omp", func(t *testing.T) {
		probe := ModelProbe(OMP)
		if !slices.Equal(probe.Args, []string{"models", "--json"}) {
			t.Fatalf("probe %+v", probe)
		}
		// `omp models --json` of 19.8.4; a notice may precede the listing.
		const stdout = `Update available: 19.8.5
{"models":[{"provider":"anthropic","kind":"chat","id":"claude-fable-5","selector":"anthropic/claude-fable-5","name":"Claude Fable 5","contextWindow":1000000,"maxTokens":128000,"reasoning":true,"thinking":["low","medium","high","xhigh","max"],"input":["text","image"],"cost":{"input":10,"output":50},"pricingStatus":"fixed","compat":null},{"provider":"openai-codex","kind":"chat","id":"gpt-6.2-sol","name":"","thinking":[]},{"provider":"local","id":"plain","selector":"local/plain","name":"Plain"}]}
`
		cat, err := ParseModels(OMP, []byte(stdout))
		if err != nil {
			t.Fatal(err)
		}
		want := []agentwire.Model{
			{ID: "anthropic/claude-fable-5", Label: "Claude Fable 5", Description: "anthropic", Efforts: agentwire.Efforts("off", "low", "medium", "high", "xhigh", "max")},
			{ID: "openai-codex/gpt-6.2-sol", Label: "gpt-6.2-sol", Description: "openai-codex"},
			{ID: "local/plain", Label: "Plain", Description: "local"},
		}
		if !reflect.DeepEqual(cat.Models, want) {
			t.Fatalf("models\n got %+v\nwant %+v", cat.Models, want)
		}
		if _, err := ParseModels(OMP, []byte("omp: command failed")); err == nil {
			t.Fatal("no error for output without a listing")
		}
	})
	t.Run("antigravity", func(t *testing.T) {
		probe := ModelProbe(Antigravity)
		if !slices.Equal(probe.Args, []string{"models"}) {
			t.Fatalf("probe %+v", probe)
		}
		// `agy models` of 1.5.31, plus a gateway model and an unleveled one.
		const stdout = "Fetching available models...\n" +
			"gemini-helium-high\tGemini Helium (High)\n" +
			"gemini-helium-xhigh\tGemini Helium (XHigh)\n" +
			"gemini-helium-medium\tGemini Helium (Medium)\n" +
			"gemini-helium-low\tGemini Helium (Low)\n" +
			"gemini-4-hydrogen-high\tGemini Hydrogen (High)\n" +
			"gemini-4-hydrogen-low\tGemini Hydrogen (Low)\n" +
			"c/g:max\tGateway (Max)\n" +
			"c/g:none\tGateway (None)\n" +
			"nano-banana\tNano Banana\n"
		cat, err := ParseModels(Antigravity, []byte(stdout))
		if err != nil {
			t.Fatal(err)
		}
		want := []agentwire.Model{
			{ID: "gemini-helium", Label: "Gemini Helium", Efforts: agentwire.Efforts("low", "medium", "high", "xhigh")},
			{ID: "gemini-4-hydrogen", Label: "Gemini Hydrogen", Efforts: agentwire.Efforts("low", "high")},
			{ID: "c/g", Label: "Gateway", Efforts: agentwire.Efforts("none", "max")},
			{ID: "nano-banana", Label: "Nano Banana"},
		}
		if !reflect.DeepEqual(cat.Models, want) {
			t.Fatalf("models\n got %+v\nwant %+v", cat.Models, want)
		}
		if _, err := ParseModels(Antigravity, []byte("Fetching available models...\n")); err == nil {
			t.Fatal("no error for output without models")
		}
	})
}

func TestOMPBotDoesNotSendToUnexpectedProvider(t *testing.T) {
	h := harness{t, New(OMP)}
	o := agentwire.Options{Cwd: "/tmp", BotMode: "default", Model: "other/requested"}
	h.d.Start(o)
	h.d.Turn(agentwire.Turn{MessageID: "m", Text: "private"}, o)
	h.apply(ompInit)
	events, frames := h.apply(ompNew)
	if len(frames) != 0 || len(events) == 0 || events[len(events)-1].Outcome != agentwire.Failed {
		t.Fatalf("unexpected model: %v %v", events, frames)
	}
}

// A bot's Full access answers only for the bot's own tools; a mode switch or an unknown kind asks.
func TestBotFullAccessApprovesOnlyItsTools(t *testing.T) {
	h := running(t, OMP, agentwire.Options{Cwd: "/w", BotMode: "full-access", Permission: agentwire.PermissionFullAccess})
	h.update(ompBashPending)
	_, frames := h.apply(ompPermission)
	if got, want := one(t, frames), `{"jsonrpc":"2.0","id":0,"result":{"outcome":{"outcome":"selected","optionId":"allow_once"}}}`; got != want {
		t.Fatalf("auto approval\n got %s\nwant %s", got, want)
	}
	for i, kind := range []string{"switch_mode", "other", ""} {
		events, frames := h.apply(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"session/request_permission","params":{"sessionId":"%s","toolCall":{"toolCallId":"call_%d","title":"leave plan mode","kind":%q},"options":[{"optionId":"allow_once","name":"Allow once","kind":"allow_once"},{"optionId":"no","name":"Reject","kind":"reject_once"}]}}`, i+1, ompSession, i, kind))
		wantKinds(t, events, agentwire.PromptOpened)
		if len(frames) != 0 {
			t.Fatalf("%q answered on its own: %v", kind, frames)
		}
	}
}

// A bot's mode changes for the next tool call of the running turn, except to and from Plan, whose
// tools are fixed at launch.
func TestBotModeSwitchesMidTurn(t *testing.T) {
	ask := agentwire.Options{Cwd: "/w", BotMode: "default", Permission: agentwire.PermissionAsk}
	full := agentwire.Options{Cwd: "/w", BotMode: "full-access", Permission: agentwire.PermissionFullAccess}
	plan := agentwire.Options{Cwd: "/w", BotMode: "plan", Permission: agentwire.PermissionAsk}
	h := running(t, OMP, ask)
	sw := h.d.(agentwire.ModeSwitcher)
	h.update(ompCall("call_read", `"name":"read","kind":"other"`))
	events, _ := h.apply(ompAsk(0, "call_read"))
	wantKinds(t, events, agentwire.PromptOpened)
	first := events[0].RequestID

	sw.SwitchMode(full)
	if events, frames := h.apply(ompAsk(1, "call_read")); len(events) != 0 || len(frames) != 1 {
		t.Fatalf("after the raise: %v %v", kinds(events), frames)
	}
	if sw.RunningMode() != "full-access" || h.d.Stale(full) {
		t.Fatal("the raise did not hold")
	}
	if got := sw.Covered(); len(got) != 1 || got[0].RequestID != first || got[0].OptionID != "allow_once" {
		t.Fatalf("Full access covers %+v of what was open", got)
	}
	sw.SwitchMode(ask)
	if got := sw.Covered(); got != nil {
		t.Fatalf("covers %+v while asking", got)
	}
	if h.d.Answer(agentwire.Answer{RequestID: first, OptionID: "reject_once"}) == nil {
		t.Fatal("the request made before the raise was settled")
	}
	events, _ = h.apply(ompAsk(2, "call_read"))
	wantKinds(t, events, agentwire.PromptOpened)

	// A request that is not for one of the bot's tools stays the owner's.
	other := running(t, OMP, ask)
	other.apply(ompAsk(0, "call_unknown"))
	other.d.(agentwire.ModeSwitcher).SwitchMode(full)
	if got := other.d.(agentwire.ModeSwitcher).Covered(); got != nil {
		t.Fatalf("covers an unknown tool: %+v", got)
	}

	sw.SwitchMode(plan)
	if sw.RunningMode() != "default" || !h.d.Stale(plan) {
		t.Fatal("moved to Plan with every tool")
	}
	h = running(t, OMP, plan)
	sw = h.d.(agentwire.ModeSwitcher)
	sw.SwitchMode(full)
	if sw.RunningMode() != "plan" || !h.d.Stale(full) {
		t.Fatal("left Plan without its tools")
	}
}

// ompAsk is omp's general approval request: the call's id and input, no kind and no name.
func ompAsk(id int, call string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"session/request_permission","params":{"sessionId":"%s","toolCall":{"toolCallId":%q,"status":"pending","rawInput":{"path":"a"}},"options":[{"optionId":"allow_once","name":"Allow once","kind":"allow_once"},{"optionId":"reject_once","name":"Reject","kind":"reject_once"}]}}`, id, ompSession, call)
}

func ompCall(call, fields string) string {
	return fmt.Sprintf(`{"sessionUpdate":"tool_call","toolCallId":%q,"status":"pending",%s}`, call, fields)
}

// omp asks about read, glob, write and the like without a kind: Full access knows the tool by the
// name the call's row was given.
func TestBotFullAccessApprovesOMPRequestsWithoutAKind(t *testing.T) {
	full := agentwire.Options{Cwd: "/w", BotMode: "full-access", Permission: agentwire.PermissionFullAccess}
	h := running(t, OMP, full)
	for i, name := range []string{"read", "grep", "glob", "edit", "write", "bash"} {
		h.update(ompCall("call_"+name, fmt.Sprintf(`"name":%q,"title":"t","kind":"other"`, name)))
		events, frames := h.apply(ompAsk(i, "call_"+name))
		want := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"outcome":{"outcome":"selected","optionId":"allow_once"}}}`, i)
		if len(events) != 0 || len(frames) != 1 || frames[0] != want {
			t.Fatalf("%s: events %v frames %v", name, kinds(events), frames)
		}
	}

	h.update(ompCall("call_mcp", `"name":"mcp__host_delete","title":"read","kind":"read"`))
	h.update(ompCall("call_titled", `"title":"read"`)) // a title is not a name
	h.update(ompCall("call_kind", `"kind":"read"`))    // nor is a kind
	h.update(ompCall("call_renamed", `"name":"ask"`))
	h.update(`{"sessionUpdate":"tool_call_update","toolCallId":"call_renamed","name":"read"}`)
	named := strings.Replace(ompAsk(14, "call_read"), `"status":"pending"`, `"name":"ask"`, 1)
	asks := []string{ompAsk(10, "call_mcp"), ompAsk(11, "call_titled"), ompAsk(12, "call_kind"), ompAsk(13, "call_renamed"), named, ompAsk(15, "call_missing")}
	for _, ask := range asks {
		events, frames := h.apply(ask)
		wantKinds(t, events, agentwire.PromptOpened)
		if len(frames) != 0 {
			t.Fatalf("%s answered on its own: %v", ask, frames)
		}
	}

	h = running(t, OMP, agentwire.Options{Cwd: "/w", BotMode: "default", Permission: agentwire.PermissionAsk})
	h.update(ompCall("call_read", `"name":"read","kind":"read"`))
	events, frames := h.apply(ompAsk(0, "call_read"))
	wantKinds(t, events, agentwire.PromptOpened)
	if len(frames) != 0 {
		t.Fatalf("Ask mode answered on its own: %v", frames)
	}
}

// omp forgets an "always" answer to a bot's shell call, so it is not offered there.
func TestAlwaysChoicesOnlyWhereOMPKeepsThem(t *testing.T) {
	const all = "allow_once,allow_always,reject_once,reject_always"
	bot := agentwire.Options{Cwd: "/w", BotMode: "default", Permission: agentwire.PermissionAsk}
	offered := func(o agentwire.Options, request string) (harness, *agentwire.Prompt, string) {
		h := running(t, OMP, o)
		h.update(ompBashPending)
		events, _ := h.apply(request)
		ask := events[len(events)-1].Prompt
		var ids []string
		for _, opt := range ask.Options {
			ids = append(ids, opt.ID)
		}
		return h, ask, strings.Join(ids, ",")
	}
	h, ask, got := offered(bot, ompPermission)
	if got != "allow_once,reject_once" {
		t.Fatalf("bot shell call offers %s", got)
	}
	// A prompt opened before the choices were hidden can still be answered with one.
	frames := h.d.Answer(agentwire.Answer{RequestID: ask.RequestID, OptionID: "allow_always"})
	if want := `{"jsonrpc":"2.0","id":0,"result":{"outcome":{"outcome":"selected","optionId":"allow_always"}}}`; one(t, frames) != want {
		t.Fatalf("answer: %v", frames)
	}
	if _, _, got := offered(agentwire.Options{Cwd: "/w", Permission: agentwire.PermissionAsk}, ompPermission); got != all {
		t.Fatalf("owner's own chat offers %s", got)
	}
	if _, _, got := offered(bot, strings.Replace(ompPermission, `"kind":"execute"`, `"kind":"delete"`, 1)); got != all {
		t.Fatalf("bot delete offers %s", got)
	}
	only := strings.NewReplacer(`{"optionId":"allow_once","name":"Allow once","kind":"allow_once"},`, "", `{"optionId":"reject_once","name":"Reject","kind":"reject_once"},`, "").Replace(ompPermission)
	if _, _, got := offered(bot, only); got != "allow_always,reject_always" {
		t.Fatalf("a request with only always choices offers %s", got)
	}
}

// omp's approval of a read, glob or grep names nothing: no name, no kind, no title. A look's
// decider needs the call's id and its input; the driver takes the input from the request, else from
// the call's row, and the name from the row.
func TestPermissionCarriesTheCallsIdAndInput(t *testing.T) {
	ask := func(id int, call, toolCall string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"session/request_permission","params":{"sessionId":"%s","toolCall":{"toolCallId":%q%s},"options":[{"optionId":"allow_once","name":"Allow once","kind":"allow_once"},{"optionId":"reject_once","name":"Reject","kind":"reject_once"}]}}`, id, ompSession, call, toolCall)
	}
	prompt := func(t *testing.T, events []agentwire.Event) *agentwire.Prompt {
		t.Helper()
		wantKinds(t, events, agentwire.PromptOpened)
		return events[0].Prompt
	}
	t.Run("a request with no name and no kind", func(t *testing.T) {
		h := running(t, OMP, agentwire.Options{Cwd: "/w", BotMode: "default"})
		events, _ := h.apply(ask(1, "c1", `,"rawInput":{"path":"a.md"}`))
		p := prompt(t, events)
		if p.ToolCallID != "c1" || string(p.Input) != `{"path":"a.md"}` || p.ToolName != "" {
			t.Fatalf("%+v name=%q input=%s", p, p.ToolName, p.Input)
		}
	})
	t.Run("the name and input from the call's row", func(t *testing.T) {
		h := running(t, OMP, agentwire.Options{Cwd: "/w", BotMode: "default"})
		h.update(ompCall("c2", `"name":"bash","title":"t","kind":"execute","rawInput":{"command":"gh pr view 1"}`))
		events, _ := h.apply(ask(2, "c2", ``))
		p := prompt(t, events)
		if p.ToolCallID != "c2" || p.ToolName != "bash" || string(p.Input) != `{"command":"gh pr view 1"}` {
			t.Fatalf("%+v name=%q input=%s", p, p.ToolName, p.Input)
		}
	})
	t.Run("no row and no input", func(t *testing.T) {
		h := running(t, OMP, agentwire.Options{Cwd: "/w", BotMode: "default"})
		events, _ := h.apply(ask(3, "c3", ``))
		p := prompt(t, events)
		if len(p.Input) != 0 || p.ToolName != "" {
			t.Fatalf("an input from nowhere: %+v", p)
		}
	})
	t.Run("input that is not an object", func(t *testing.T) {
		h := running(t, OMP, agentwire.Options{Cwd: "/w", BotMode: "default"})
		events, _ := h.apply(ask(4, "c4", `,"rawInput":"gh pr view 1"`))
		p := prompt(t, events)
		var in map[string]any
		if json.Unmarshal(p.Input, &in) == nil {
			t.Fatalf("a string became an object: %s", p.Input)
		}
	})
}

// A call is not started while it only waits for its answer, and is once omp says it is under way.
func TestToolStartedMeansUnderWay(t *testing.T) {
	h := running(t, OMP, agentwire.Options{Cwd: "/w", BotMode: "default"})
	events, _ := h.update(ompBashPending)
	if events[0].Item.Tool.Started {
		t.Fatal("a call waiting for its approval is started")
	}
	events, _ = h.update(`{"sessionUpdate":"tool_call_update","toolCallId":"` + bashCall + `","status":"in_progress"}`)
	if !events[0].Item.Tool.Started {
		t.Fatal("an in_progress call is not started")
	}
	h2 := running(t, OMP, agentwire.Options{Cwd: "/w", BotMode: "default"})
	h2.update(ompBashPending)
	events, _ = h2.update(`{"sessionUpdate":"tool_call_update","toolCallId":"` + bashCall + `","status":"failed"}`)
	if !events[0].Item.Tool.Started {
		t.Fatal("a failed call is not started")
	}
}
