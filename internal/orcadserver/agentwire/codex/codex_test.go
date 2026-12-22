package codex

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// decode reads a frame the driver wrote; it must be one line of JSON.
func decode(t *testing.T, frame string) map[string]any {
	t.Helper()
	if strings.Contains(frame, "\n") {
		t.Fatalf("frame spans lines: %q", frame)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(frame), &m); err != nil {
		t.Fatalf("frame %q: %v", frame, err)
	}
	if _, ok := m["jsonrpc"]; ok {
		t.Fatalf("frame carries jsonrpc: %q", frame)
	}
	return m
}

func one(t *testing.T, frames []string) map[string]any {
	t.Helper()
	if len(frames) != 1 {
		t.Fatalf("want 1 frame, got %d: %q", len(frames), frames)
	}
	return decode(t, frames[0])
}

func params(t *testing.T, frame map[string]any) map[string]any {
	t.Helper()
	p, ok := frame["params"].(map[string]any)
	if !ok {
		t.Fatalf("frame has no params: %v", frame)
	}
	return p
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
	if got := kinds(events); len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

func wantJSON(t *testing.T, got any, want string) {
	t.Helper()
	var w any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, w) {
		g, _ := json.Marshal(got)
		t.Fatalf("got %s, want %s", g, want)
	}
}

// running returns a driver past its handshake with turn "m1" started as
// Codex turn "turn-1" on thread "thr_1".
func running(t *testing.T, o agentwire.Options) agentwire.Driver {
	t.Helper()
	d := New()
	d.Start(o)
	d.Apply([]byte(`{"id":1,"result":{"userAgent":"gorca_desktop/0.167.0"}}`))
	d.Apply([]byte(`{"id":2,"result":{"thread":{"id":"thr_1"},"model":"gpt-5.5"}}`))
	start := one(t, d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o))
	if start["method"] != "turn/start" || start["id"] != float64(3) {
		t.Fatalf("turn/start = %v", start)
	}
	if ev, out := d.Apply([]byte(`{"id":3,"result":{"turn":{"id":"turn-1","status":"inProgress","items":[]}}}`)); len(ev) != 1 || ev[0].Kind != agentwire.TurnBound || ev[0].ProviderTurnID != "turn-1" || out != nil {
		t.Fatalf("turn/start response: %v %v", ev, out)
	}
	return d
}

func apply(t *testing.T, d agentwire.Driver, lines ...string) (events []agentwire.Event, out []string) {
	t.Helper()
	for _, line := range lines {
		ev, o := d.Apply([]byte(line))
		events = append(events, ev...)
		out = append(out, o...)
	}
	return events, out
}

func TestHandshakeNewThreadSendsHeldTurn(t *testing.T) {
	fast := true
	o := agentwire.Options{
		Cwd: "/work", Model: "gpt-5.5", Effort: "high", Fast: &fast,
		Permission: agentwire.PermissionAuto, AddDirs: []string{"/extra"}, ClientVersion: "1.2.3",
	}
	d := New()
	if got := d.Launch(o); !reflect.DeepEqual(got.Args, []string{"app-server"}) || len(got.Env) != 0 {
		t.Fatalf("launch = %+v", got)
	}
	start := d.Start(o)
	if len(start) != 2 {
		t.Fatalf("start frames: %q", start)
	}
	wantJSON(t, decode(t, start[0]), `{"method":"initialize","id":1,"params":{
		"clientInfo":{"name":"gorca_desktop","title":"GOrca","version":"1.2.3"},
		"capabilities":{"experimentalApi":true,"requestAttestation":false,"mcpServerOpenaiFormElicitation":false,
			"extensions":{"openai/standard-form-input":{}}}}}`)
	wantJSON(t, decode(t, start[1]), `{"method":"initialized"}`)

	turn := agentwire.Turn{MessageID: "m1", Text: "look", Images: []agentwire.Image{{Path: "/tmp/a.png"}}}
	if out := d.Turn(turn, o); out != nil {
		t.Fatalf("turn written before the handshake: %q", out)
	}

	events, out := d.Apply([]byte(`{"id":1,"result":{"userAgent":"gorca_desktop/0.167.0"}}`))
	wantKinds(t, events)
	wantJSON(t, one(t, out), `{"method":"thread/start","id":2,"params":{"cwd":"/work","approvalPolicy":"on-request",
		"sandbox":"workspace-write","approvalsReviewer":"auto_review","threadSource":"user","model":"gpt-5.5"}}`)

	events, out = d.Apply([]byte(`{"id":2,"result":{"thread":{"id":"thr_1","path":"/x"},"model":"gpt-5.5"}}`))
	wantKinds(t, events, agentwire.SessionBound)
	if events[0].ProviderSessionID != "thr_1" {
		t.Fatalf("bound to %q", events[0].ProviderSessionID)
	}
	wantJSON(t, one(t, out), `{"method":"turn/start","id":3,"params":{"threadId":"thr_1","clientUserMessageId":"m1",
		"input":[{"type":"text","text":"look"},{"type":"localImage","path":"/tmp/a.png"}],
		"approvalPolicy":"on-request","approvalsReviewer":"auto_review",
		"sandboxPolicy":{"type":"workspaceWrite","writableRoots":["/work","/extra"],"networkAccess":false,
			"excludeTmpdirEnvVar":false,"excludeSlashTmp":false},
		"model":"gpt-5.5","effort":"high","serviceTier":"fast"}}`)
}

func TestTurnPermissionFields(t *testing.T) {
	slow := false
	cases := []struct {
		o    agentwire.Options
		want string
	}{
		{agentwire.Options{Permission: agentwire.PermissionOwn}, `{}`},
		{
			agentwire.Options{Permission: agentwire.PermissionAcceptEdits, Fast: &slow},
			`{"approvalPolicy":"on-request","approvalsReviewer":"user","sandboxPolicy":{"type":"readOnly"},"serviceTier":"default"}`,
		},
		{
			agentwire.Options{Permission: agentwire.PermissionFullAccess},
			`{"approvalPolicy":"never","sandboxPolicy":{"type":"dangerFullAccess"}}`,
		},
	}
	for _, c := range cases {
		d := New()
		d.Start(c.o)
		apply(t, d, `{"id":1,"result":{}}`, `{"id":2,"result":{"thread":{"id":"thr_1"}}}`)
		p := params(t, one(t, d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, c.o)))
		for _, k := range []string{"threadId", "clientUserMessageId", "input"} {
			delete(p, k)
		}
		wantJSON(t, p, c.want)
	}
}

func TestResumeWithoutRolloutStartsNewThread(t *testing.T) {
	o := agentwire.Options{Cwd: "/work", Model: "gpt-5.5", Permission: agentwire.PermissionAsk, ResumeID: "thr_old"}
	d := New()
	d.Start(o)
	d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o)
	_, out := d.Apply([]byte(`{"id":1,"result":{}}`))
	wantJSON(t, one(t, out), `{"method":"thread/resume","id":2,"params":{"threadId":"thr_old","cwd":"/work",
		"approvalPolicy":"on-request","sandbox":"read-only","approvalsReviewer":"user","excludeTurns":true}}`)

	events, out := d.Apply([]byte(`{"id":2,"error":{"code":-32600,"message":"failed to load rollout: no rollout found for thread id thr_old"}}`))
	wantKinds(t, events, agentwire.SessionLost, agentwire.ItemUpsert)
	if n := events[1].Item; n.Kind != agentwire.ItemNotice || n.Tone != agentwire.ToneWarning || n.ID == "" ||
		n.Text != "The previous Codex conversation could not be restored; started a new one." {
		t.Fatalf("notice = %+v", n)
	}
	if f := one(t, out); f["method"] != "thread/start" || params(t, f)["threadId"] != nil {
		t.Fatalf("fallback = %v", f)
	}

	events, out = d.Apply([]byte(`{"id":3,"result":{"thread":{"id":"thr_new"}}}`))
	wantKinds(t, events, agentwire.SessionBound)
	if events[0].ProviderSessionID != "thr_new" {
		t.Fatalf("bound to %q", events[0].ProviderSessionID)
	}
	if f := one(t, out); f["method"] != "turn/start" || params(t, f)["threadId"] != "thr_new" {
		t.Fatalf("held turn = %v", f)
	}
}

func TestResumeArchivedThreadUnarchivesOnce(t *testing.T) {
	o := agentwire.Options{ResumeID: "thr_old"}
	d := New()
	d.Start(o)
	d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o)
	archived := `{"id":%ID%,"error":{"code":-32600,"message":"thread thr_old is archived"}}`
	_, out := apply(t, d, `{"id":1,"result":{}}`, strings.Replace(archived, "%ID%", "2", 1))
	wantJSON(t, one(t, out[1:]), `{"method":"thread/unarchive","id":3,"params":{"threadId":"thr_old"}}`)
	_, out = d.Apply([]byte(`{"id":3,"result":{}}`))
	if f := one(t, out); f["method"] != "thread/resume" || f["id"] != float64(4) {
		t.Fatalf("retry = %v", f)
	}
	events, out := d.Apply([]byte(strings.Replace(archived, "%ID%", "4", 1)))
	wantKinds(t, events, agentwire.TurnEnded)
	if events[0].Outcome != agentwire.Failed || !strings.Contains(events[0].Error, "is archived") || out != nil {
		t.Fatalf("second archived error: %+v %q", events[0], out)
	}
}

func TestHandshakeFailureFailsHeldTurn(t *testing.T) {
	d := New()
	d.Start(agentwire.Options{})
	d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, agentwire.Options{})
	events, out := apply(t, d, `{"id":1,"result":{}}`, `{"id":2,"error":{"code":-32603,"message":"Not logged in: 401 Unauthorized"}}`)
	wantKinds(t, events, agentwire.TurnEnded)
	if events[0].Outcome != agentwire.Failed || events[0].Error != "Codex isn't signed in. Run `codex login` in a terminal." {
		t.Fatalf("ended = %+v", events[0])
	}
	if len(out) != 1 { // only the thread/start of the first Apply
		t.Fatalf("frames = %q", out)
	}
	// The next turn tries the thread again instead of hanging.
	if f := one(t, d.Turn(agentwire.Turn{MessageID: "m2", Text: "again"}, agentwire.Options{})); f["method"] != "thread/start" {
		t.Fatalf("retry = %v", f)
	}
	events, out = d.Apply([]byte(`{"id":3,"result":{"thread":{"id":"thr_1"}}}`))
	wantKinds(t, events, agentwire.SessionBound)
	if f := one(t, out); params(t, f)["clientUserMessageId"] != "m2" {
		t.Fatalf("held turn = %v", f)
	}
}

func TestAgentMessageStreamsIntoOneRow(t *testing.T) {
	d := running(t, agentwire.Options{})
	events, out := apply(t, d,
		"not json",
		`[1,2]`,
		`{"method":"thread/status/changed","params":{"threadId":"thr_1","status":{"type":"active","activeFlags":[]}}}`,
		`{"method":"turn/started","params":{"threadId":"thr_1","turn":{"id":"turn-1","status":"inProgress"}}}`,
		`{"method":"item/started","params":{"threadId":"thr_1","turnId":"turn-1","item":{"type":"userMessage","id":"u1","clientId":"m1","content":[{"type":"text","text":"hi"}]}}}`,
		`{"method":"item/completed","params":{"threadId":"thr_1","turnId":"turn-1","item":{"type":"userMessage","id":"u1","clientId":"m1","content":[{"type":"text","text":"hi"}]}}}`,
		`{"method":"item/started","params":{"threadId":"thr_1","turnId":"turn-1","item":{"type":"agentMessage","id":"msg_1","text":""}}}`,
		`{"method":"item/agentMessage/delta","params":{"threadId":"thr_1","turnId":"turn-1","itemId":"msg_1","delta":"Hello "}}`,
		`{"method":"item/agentMessage/delta","params":{"threadId":"thr_1","turnId":"turn-1","itemId":"msg_1","delta":"world."}}`,
		`{"method":"item/completed","params":{"threadId":"thr_1","turnId":"turn-1","item":{"type":"agentMessage","id":"msg_1","text":"Hello world."}}}`,
	)
	if out != nil {
		t.Fatalf("frames = %q", out)
	}
	wantKinds(t, events, agentwire.TextDelta, agentwire.TextDelta, agentwire.ItemUpsert)
	for i, want := range []string{"Hello ", "world."} {
		if e := events[i]; e.ItemID != "m1:msg_1" || e.Channel != agentwire.ChannelAssistant || e.Text != want {
			t.Fatalf("delta %d = %+v", i, e)
		}
	}
	want := agentwire.Item{ID: "m1:msg_1", Kind: agentwire.ItemAssistant, Text: "Hello world."}
	if !reflect.DeepEqual(*events[2].Item, want) {
		t.Fatalf("row = %+v", *events[2].Item)
	}
	// The closed row is not written again when the turn ends.
	events, _ = d.Apply([]byte(`{"method":"turn/completed","params":{"threadId":"thr_1","turn":{"id":"turn-1","status":"completed"}}}`))
	wantKinds(t, events, agentwire.TurnEnded)
}

func TestReasoningDeltas(t *testing.T) {
	d := running(t, agentwire.Options{})
	events, _ := apply(t, d,
		`{"method":"item/started","params":{"turnId":"turn-1","item":{"type":"reasoning","id":"rs_0","summary":[],"content":[]}}}`,
		`{"method":"item/completed","params":{"turnId":"turn-1","item":{"type":"reasoning","id":"rs_0","summary":[],"content":[]}}}`,
		`{"method":"item/started","params":{"turnId":"turn-1","item":{"type":"reasoning","id":"rs_1","summary":[],"content":[]}}}`,
		`{"method":"item/reasoning/summaryPartAdded","params":{"turnId":"turn-1","itemId":"rs_1","summaryIndex":0}}`,
		`{"method":"item/reasoning/summaryTextDelta","params":{"turnId":"turn-1","itemId":"rs_1","delta":"**Looking**","summaryIndex":0}}`,
		`{"method":"item/reasoning/summaryPartAdded","params":{"turnId":"turn-1","itemId":"rs_1","summaryIndex":1}}`,
		`{"method":"item/reasoning/summaryTextDelta","params":{"turnId":"turn-1","itemId":"rs_1","delta":"**Deciding**","summaryIndex":1}}`,
		`{"method":"item/completed","params":{"turnId":"turn-1","item":{"type":"reasoning","id":"rs_1","summary":["**Looking**","**Deciding**"],"content":[]}}}`,
	)
	wantKinds(t, events, agentwire.TextDelta, agentwire.TextDelta, agentwire.TextDelta, agentwire.ItemUpsert)
	streamed := ""
	for _, e := range events[:3] {
		if e.ItemID != "m1:rs_1" || e.Channel != agentwire.ChannelReasoning {
			t.Fatalf("delta = %+v", e)
		}
		streamed += e.Text
	}
	row := events[3].Item
	if streamed != "**Looking**\n\n**Deciding**" || row.Text != streamed || row.Kind != agentwire.ItemReasoning || row.ID != "m1:rs_1" || row.Streaming {
		t.Fatalf("streamed %q, row %+v", streamed, row)
	}
}

func TestCommandExecutionFailsOnNonZeroExit(t *testing.T) {
	d := running(t, agentwire.Options{})
	events, _ := apply(t, d,
		`{"method":"item/started","params":{"turnId":"turn-1","item":{"type":"commandExecution","id":"call_9","command":"/bin/zsh -lc 'ls nope'","cwd":"/work","status":"inProgress","aggregatedOutput":null,"exitCode":null}}}`,
		`{"method":"item/commandExecution/outputDelta","params":{"turnId":"turn-1","itemId":"call_9","delta":"ls: nope: "}}`,
		`{"method":"item/commandExecution/outputDelta","params":{"turnId":"turn-1","itemId":"call_9","delta":"No such file or directory\n"}}`,
		`{"method":"item/completed","params":{"turnId":"turn-1","item":{"type":"commandExecution","id":"call_9","command":"/bin/zsh -lc 'ls nope'","cwd":"/work","status":"completed","aggregatedOutput":null,"exitCode":1,"durationMs":12}}}`,
	)
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert)
	first := events[0].Item
	if first.ID != "m1:call_9" || first.Kind != agentwire.ItemTool || first.Tool.Name != "shell" ||
		first.Tool.Status != agentwire.ToolRunning || first.Tool.Output != "" || first.Tool.ExitCode != nil {
		t.Fatalf("started row = %+v %+v", first, first.Tool)
	}
	wantJSON(t, decode(t, string(first.Tool.Input)), `{"command":"/bin/zsh -lc 'ls nope'","cwd":"/work"}`)
	if mid := events[1].Item.Tool; mid.Output != "ls: nope: " || mid.Status != agentwire.ToolRunning {
		t.Fatalf("after first delta = %+v", mid)
	}
	last := events[3].Item
	if last.ID != "m1:call_9" || last.Tool.Status != agentwire.ToolFailed || last.Tool.ExitCode == nil || *last.Tool.ExitCode != 1 ||
		last.Tool.Output != "ls: nope: No such file or directory\n" {
		t.Fatalf("completed row = %+v", last.Tool)
	}
	wantJSON(t, decode(t, string(last.Tool.Input)), `{"command":"/bin/zsh -lc 'ls nope'","cwd":"/work"}`)
}

func TestFileChangeDiffs(t *testing.T) {
	d := running(t, agentwire.Options{})
	diff := "@@ -1 +1 @@\n-old\n+new\n"
	item := `{"type":"fileChange","id":"call_p","status":"%s","changes":[{"path":"/work/a.txt","kind":{"type":"update","move_path":null},"diff":"@@ -1 +1 @@\n-old\n+new\n"},{"path":"/work/b.txt","kind":{"type":"add"},"diff":"+hi\n"}]}`
	events, _ := apply(t, d,
		`{"method":"item/started","params":{"turnId":"turn-1","item":`+strings.Replace(item, "%s", "inProgress", 1)+`}}`,
		`{"method":"item/completed","params":{"turnId":"turn-1","item":`+strings.Replace(item, "%s", "completed", 1)+`}}`,
	)
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.ItemUpsert)
	if events[0].Item.Tool.Status != agentwire.ToolRunning {
		t.Fatalf("started status = %q", events[0].Item.Tool.Status)
	}
	tool := events[1].Item.Tool
	if tool.Name != "apply_patch" || tool.Status != agentwire.ToolCompleted {
		t.Fatalf("tool = %+v", tool)
	}
	wantDiffs := []agentwire.Diff{
		{Path: "/work/a.txt", Patch: diff},
		{Path: "/work/b.txt", Patch: "--- a//work/b.txt\n+++ b//work/b.txt\n@@ -0,0 +1,1 @@\n++hi\n"},
	}
	if !reflect.DeepEqual(tool.Diffs, wantDiffs) {
		t.Fatalf("diffs = %+v", tool.Diffs)
	}
	wantJSON(t, decode(t, string(tool.Input)), `{"changes":[{"path":"/work/a.txt","kind":{"type":"update","move_path":null}},{"path":"/work/b.txt","kind":{"type":"add"}}]}`)
}

func TestSingleFileAddAndDeleteDiffs(t *testing.T) {
	for _, tc := range []struct {
		kind, hunk string
	}{
		{"add", "@@ -0,0 +1,1 @@\n+content\n"},
		{"delete", "@@ -1,1 +0,0 @@\n-content\n"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			d := running(t, agentwire.Options{})
			events, _ := apply(t, d,
				`{"method":"item/completed","params":{"turnId":"turn-1","item":{"type":"fileChange","id":"one","status":"completed","changes":[{"path":"file.txt","kind":{"type":"`+tc.kind+`"},"diff":"content\n"}]}}}`,
			)
			wantKinds(t, events, agentwire.ItemUpsert)
			got := events[0].Item.Tool.Diffs
			if len(got) != 1 || got[0].Path != "file.txt" || !strings.HasSuffix(got[0].Patch, tc.hunk) {
				t.Fatalf("diffs = %+v; want hunk %q", got, tc.hunk)
			}
		})
	}
}

func TestOtherToolsPlanAndNotices(t *testing.T) {
	d := running(t, agentwire.Options{})
	events, _ := apply(t, d,
		`{"method":"item/started","params":{"turnId":"turn-1","item":{"type":"mcpToolCall","id":"call_m","server":"docs","tool":"search","status":"inProgress","arguments":{"q":"go"},"result":null,"error":null}}}`,
		`{"method":"item/completed","params":{"turnId":"turn-1","item":{"type":"mcpToolCall","id":"call_m","server":"docs","tool":"search","status":"completed","arguments":{"q":"go"},"result":{"content":[{"type":"text","text":"found"}]},"error":null}}}`,
		`{"method":"item/completed","params":{"turnId":"turn-1","item":{"type":"mcpToolCall","id":"call_e","server":"docs","tool":"search","status":"failed","arguments":{"q":"x"},"result":null,"error":{"message":"server down"}}}}`,
		`{"method":"item/completed","params":{"turnId":"turn-1","item":{"type":"webSearch","id":"ws_1","query":"golang iterators","action":{"type":"search","query":"golang iterators"}}}}`,
		`{"method":"turn/plan/updated","params":{"threadId":"thr_1","turnId":"turn-1","explanation":null,"plan":[{"step":"Read","status":"completed"},{"step":"Edit","status":"inProgress"},{"step":"Test","status":"pending"}]}}`,
		`{"method":"item/completed","params":{"turnId":"turn-1","item":{"type":"contextCompaction","id":"cc_1"}}}`,
		`{"method":"thread/compacted","params":{"threadId":"thr_1","turnId":"turn-1"}}`,
		`{"method":"error","params":{"threadId":"thr_1","turnId":"turn-1","willRetry":true,"error":{"message":"stream disconnected","codexErrorInfo":"responseStreamDisconnected","additionalDetails":null}}}`,
	)
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert,
		agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.ItemUpsert)
	mcp := events[1].Item.Tool
	if mcp.Name != "mcp__docs__search" || string(mcp.Input) != `{"q":"go"}` || mcp.Output != "found" || mcp.Status != agentwire.ToolCompleted {
		t.Fatalf("mcp = %+v", mcp)
	}
	if bad := events[2].Item.Tool; bad.Status != agentwire.ToolFailed || bad.Output != "server down" {
		t.Fatalf("failed mcp = %+v", bad)
	}
	if web := events[3].Item.Tool; web.Name != "web_search" || string(web.Input) != `{"query":"golang iterators"}` || web.Status != agentwire.ToolCompleted {
		t.Fatalf("web search = %+v", web)
	}
	plan := events[4].Item
	wantPlan := []agentwire.PlanEntry{
		{Text: "Read", Status: agentwire.PlanCompleted},
		{Text: "Edit", Status: agentwire.PlanInProgress},
		{Text: "Test", Status: agentwire.PlanPending},
	}
	if plan.ID != "m1:plan" || plan.Kind != agentwire.ItemPlan || !reflect.DeepEqual(plan.Plan, wantPlan) {
		t.Fatalf("plan = %+v", plan)
	}
	// Both announcements of one compaction land on one row.
	if a, b := events[5].Item, events[6].Item; a.ID != b.ID || a.Text != "Context compacted" || a.Tone != agentwire.ToneInfo {
		t.Fatalf("compaction rows = %+v %+v", a, b)
	}
	if n := events[7].Item; n.Kind != agentwire.ItemNotice || n.Tone != agentwire.ToneError || n.Text != "stream disconnected — retrying" {
		t.Fatalf("error notice = %+v", n)
	}
}

const commandApproval = `{"id":%ID%,"method":"item/commandExecution/requestApproval","params":{"threadId":"thr_1","turnId":"turn-1","itemId":"call_9","command":"rm -rf build","cwd":"/work","reason":"needs write access","availableDecisions":["accept","acceptForSession",{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["rm"]}},"cancel"]}}`

func openApproval(t *testing.T, d agentwire.Driver, id string) *agentwire.Prompt {
	t.Helper()
	events, out := d.Apply([]byte(strings.Replace(commandApproval, "%ID%", id, 1)))
	wantKinds(t, events, agentwire.PromptOpened)
	if out != nil {
		t.Fatalf("approval answered without the user: %q", out)
	}
	if events[0].RequestID == "" || events[0].RequestID != events[0].Prompt.RequestID {
		t.Fatalf("request id %q vs %q", events[0].RequestID, events[0].Prompt.RequestID)
	}
	return events[0].Prompt
}

func TestCommandApprovalReplies(t *testing.T) {
	d := running(t, agentwire.Options{})
	p := openApproval(t, d, "7")
	if p.Kind != agentwire.PromptApproval || p.Title != "Run a command?" || p.Detail != "rm -rf build" || p.ToolName != "shell" {
		t.Fatalf("prompt = %+v", p)
	}
	wantOptions := []agentwire.PromptOption{
		{ID: "accept", Label: "Allow", Intent: agentwire.AllowOnce},
		{ID: "acceptForSession", Label: "Allow for this session", Intent: agentwire.AllowAlways},
		{ID: "cancel", Label: "Stop", Intent: agentwire.RejectOnce},
	}
	if !reflect.DeepEqual(p.Options, wantOptions) {
		t.Fatalf("options = %+v", p.Options)
	}
	if out := d.Answer(agentwire.Answer{RequestID: p.RequestID, OptionID: "decline"}); out != nil {
		t.Fatalf("unoffered decision was sent: %q", out)
	}
	wantJSON(t, one(t, d.Answer(agentwire.Answer{RequestID: p.RequestID, OptionID: "accept"})), `{"id":7,"result":{"decision":"accept"}}`)
	if out := d.Answer(agentwire.Answer{RequestID: p.RequestID, OptionID: "accept"}); out != nil {
		t.Fatalf("answered twice: %q", out)
	}

	// Wire ids may be strings; the reply echoes them as they came.
	second := openApproval(t, d, `"appr-8"`)
	if second.RequestID == p.RequestID {
		t.Fatalf("request id %q reused", p.RequestID)
	}
	wantJSON(t, one(t, d.Answer(agentwire.Answer{RequestID: second.RequestID, OptionID: "acceptForSession"})),
		`{"id":"appr-8","result":{"decision":"acceptForSession"}}`)

	third := openApproval(t, d, "9")
	wantJSON(t, one(t, d.Answer(agentwire.Answer{RequestID: third.RequestID, Cancelled: true})), `{"id":9,"result":{"decision":"cancel"}}`)

	// Without availableDecisions all four are offered; argv joins into the detail.
	events, _ := d.Apply([]byte(`{"id":10,"method":"item/commandExecution/requestApproval","params":{"itemId":"call_a","command":["git","push"]}}`))
	if p := events[0].Prompt; len(p.Options) != 4 || p.Detail != "git push" {
		t.Fatalf("legacy prompt = %+v", p)
	}
}

func TestFileChangeApprovalNamesThePaths(t *testing.T) {
	d := running(t, agentwire.Options{})
	events, _ := apply(t, d,
		`{"method":"item/started","params":{"turnId":"turn-1","item":{"type":"fileChange","id":"call_p","status":"inProgress","changes":[{"path":"/work/a.txt","kind":{"type":"update"},"diff":"+x\n"}]}}}`,
		`{"id":4,"method":"item/fileChange/requestApproval","params":{"threadId":"thr_1","turnId":"turn-1","itemId":"call_p","reason":"outside the sandbox","grantRoot":null}}`,
	)
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.PromptOpened)
	p := events[1].Prompt
	if p.Title != "Apply file changes?" || p.Detail != "outside the sandbox\n/work/a.txt" || p.ToolName != "apply_patch" {
		t.Fatalf("prompt = %+v", p)
	}
	wantJSON(t, one(t, d.Answer(agentwire.Answer{RequestID: p.RequestID, OptionID: "decline"})), `{"id":4,"result":{"decision":"decline"}}`)
}

func TestRequestUserInputAnswer(t *testing.T) {
	d := running(t, agentwire.Options{})
	events, out := d.Apply([]byte(`{"id":5,"method":"item/tool/requestUserInput","params":{"threadId":"thr_1","turnId":"turn-1","itemId":"call_q","questions":[
		{"id":"db","header":"Database","question":"Which database?","isOther":true,"isSecret":false,"options":[{"label":"Postgres","description":"Relational"},{"label":"SQLite","description":"Embedded"}]},
		{"id":"name","header":"Name","question":"Project name?","isOther":false,"options":null}]}}`))
	wantKinds(t, events, agentwire.PromptOpened)
	if out != nil {
		t.Fatalf("frames = %q", out)
	}
	p := events[0].Prompt
	want := []agentwire.Question{
		{
			ID: "db", Header: "Database", Text: "Which database?", FreeText: true,
			Options: []agentwire.QuestionOption{
				{ID: "Postgres", Label: "Postgres", Description: "Relational"},
				{ID: "SQLite", Label: "SQLite", Description: "Embedded"},
			},
		},
		{ID: "name", Header: "Name", Text: "Project name?", FreeText: true},
	}
	if p.Kind != agentwire.PromptQuestion || !reflect.DeepEqual(p.Questions, want) {
		t.Fatalf("prompt = %+v", p)
	}
	reply := d.Answer(agentwire.Answer{RequestID: p.RequestID, Answers: []agentwire.QuestionAnswer{
		{QuestionID: "db", OptionIDs: []string{"SQLite"}},
		{QuestionID: "name", Text: " gorca "},
	}})
	wantJSON(t, one(t, reply), `{"id":5,"result":{"answers":{"db":{"answers":["SQLite"]},"name":{"answers":["gorca"]}}}}`)
	if d.Answer(agentwire.Answer{RequestID: p.RequestID}) != nil {
		t.Fatal("answered twice")
	}
}

func TestAutoRepliesToUnpromptedServerRequests(t *testing.T) {
	d := running(t, agentwire.Options{})
	cases := []struct{ method, want string }{
		{"item/permissions/requestApproval", `{"id":11,"result":{"permissions":{},"scope":"turn","strictAutoReview":true}}`},
		{"item/tool/call", `{"id":11,"result":{"contentItems":[],"success":false}}`},
		{"applyPatchApproval", `{"id":11,"result":{"decision":"abort"}}`},
		{"execCommandApproval", `{"id":11,"result":{"decision":"abort"}}`},
		{"mcpServer/elicitation/request", `{"id":11,"result":{"action":"decline","content":null,"_meta":null}}`},
		{"account/chatgptAuthTokens/refresh", `{"id":11,"error":{"code":-32001,"message":"GOrca cannot refresh app-server auth tokens"}}`},
		{"attestation/generate", `{"id":11,"error":{"code":-32001,"message":"GOrca cannot generate attestations"}}`},
		{"future/thing", `{"id":11,"error":{"code":-32000,"message":"GOrca rejected unrecognized request future/thing"}}`},
	}
	for _, c := range cases {
		events, out := d.Apply([]byte(`{"id":11,"method":"` + c.method + `","params":{"threadId":"thr_1"}}`))
		if events != nil {
			t.Fatalf("%s: events %v", c.method, kinds(events))
		}
		wantJSON(t, one(t, out), c.want)
	}
}

func TestTurnCompletedOfAnotherTurnIsIgnored(t *testing.T) {
	d := running(t, agentwire.Options{})
	events, _ := apply(t, d,
		`{"method":"thread/tokenUsage/updated","params":{"threadId":"thr_1","turnId":"turn-1","tokenUsage":{"total":{"totalTokens":9000,"inputTokens":8000,"cachedInputTokens":0,"outputTokens":1000,"reasoningOutputTokens":0},"last":{"totalTokens":1234,"inputTokens":1000,"cachedInputTokens":800,"outputTokens":234,"reasoningOutputTokens":64},"modelContextWindow":258400}}}`,
		`{"method":"turn/completed","params":{"threadId":"thr_1","turn":{"id":"turn-0","status":"interrupted","error":null}}}`,
		`{"method":"turn/completed","params":{"threadId":"thr_other","turn":{"id":"turn-1","status":"failed"}}}`,
	)
	// Only the context reading: last.totalTokens of modelContextWindow, which sits beside last.
	wantKinds(t, events, agentwire.ContextUsageChanged)
	if c := events[0].Context; c == nil || c.Used != 1234 || c.Window != 258400 {
		t.Fatalf("context reading %+v", c)
	}
	events, _ = d.Apply([]byte(`{"method":"turn/completed","params":{"threadId":"thr_1","turn":{"id":"turn-1","status":"completed","error":null,"durationMs":900}}}`))
	wantKinds(t, events, agentwire.TurnEnded)
	end := events[0]
	if end.Outcome != agentwire.Completed || end.Error != "" || end.Usage == nil {
		t.Fatalf("ended = %+v", end)
	}
	got := []*int64{end.Usage.InputTokens, end.Usage.CacheReadTokens, end.Usage.OutputTokens, end.Usage.ReasoningTokens, end.Usage.TotalTokens}
	for i, want := range []int64{1000, 800, 234, 64, 1234} {
		if got[i] == nil || *got[i] != want {
			t.Fatalf("usage[%d] = %v, want %d", i, got[i], want)
		}
	}
	// One TurnEnded per turn: a repeat finds no turn.
	events, _ = d.Apply([]byte(`{"method":"turn/completed","params":{"threadId":"thr_1","turn":{"id":"turn-1","status":"completed"}}}`))
	wantKinds(t, events)
}

func TestInterruptBeforeTurnIDIsKnown(t *testing.T) {
	d := New()
	d.Start(agentwire.Options{})
	apply(t, d, `{"id":1,"result":{}}`, `{"id":2,"result":{"thread":{"id":"thr_1"}}}`)
	d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, agentwire.Options{})
	if out := d.Interrupt(); out != nil {
		t.Fatalf("interrupt without a turn id: %q", out)
	}
	events, out := d.Apply([]byte(`{"id":3,"result":{"turn":{"id":"turn-1","status":"inProgress"}}}`))
	wantKinds(t, events, agentwire.TurnBound)
	wantJSON(t, one(t, out), `{"method":"turn/interrupt","id":4,"params":{"threadId":"thr_1","turnId":"turn-1"}}`)

	// A later stop names the turn at once.
	if f := one(t, d.Interrupt()); f["method"] != "turn/interrupt" || params(t, f)["turnId"] != "turn-1" {
		t.Fatalf("interrupt = %v", f)
	}
	events, _ = apply(t, d,
		`{"id":4,"result":{}}`,
		`{"method":"item/agentMessage/delta","params":{"turnId":"turn-1","itemId":"msg_1","delta":"Half a "}}`,
		`{"method":"turn/completed","params":{"threadId":"thr_1","turn":{"id":"turn-1","status":"interrupted"}}}`,
	)
	// The row cut short stops streaming before the turn ends.
	wantKinds(t, events, agentwire.TextDelta, agentwire.ItemUpsert, agentwire.TurnEnded)
	if row := events[1].Item; row.ID != "m1:msg_1" || row.Text != "Half a " || row.Streaming {
		t.Fatalf("row = %+v", row)
	}
	if events[2].Outcome != agentwire.Cancelled {
		t.Fatalf("outcome = %q", events[2].Outcome)
	}
	if d.Interrupt() != nil {
		t.Fatal("interrupt after the turn ended wrote a frame")
	}
}

func TestTurnFailures(t *testing.T) {
	d := running(t, agentwire.Options{})
	events, _ := d.Apply([]byte(`{"method":"turn/completed","params":{"threadId":"thr_1","turn":{"id":"turn-1","status":"failed","error":{"message":"You've hit your usage limit.","codexErrorInfo":"usageLimitExceeded","additionalDetails":null}}}}`))
	wantKinds(t, events, agentwire.TurnEnded)
	if events[0].Outcome != agentwire.Failed || events[0].Error != "You've hit your usage limit." {
		t.Fatalf("ended = %+v", events[0])
	}

	// The next turn is refused outright.
	one(t, d.Turn(agentwire.Turn{MessageID: "m2", Text: "again"}, agentwire.Options{}))
	events, _ = d.Apply([]byte(`{"id":4,"error":{"code":-32600,"message":"model gpt-9 is not supported"}}`))
	wantKinds(t, events, agentwire.TurnEnded)
	if events[0].Outcome != agentwire.Failed || events[0].Error != "model gpt-9 is not supported" {
		t.Fatalf("ended = %+v", events[0])
	}

	one(t, d.Turn(agentwire.Turn{MessageID: "m3", Text: "again"}, agentwire.Options{}))
	events, _ = apply(t, d,
		`{"id":5,"result":{"turn":{"id":"turn-3"}}}`,
		`{"method":"turn/completed","params":{"turn":{"id":"turn-3","status":"failed","error":{"message":"unexpected status","codexErrorInfo":{"httpConnectionFailed":{"httpStatusCode":401}}}}}}`,
	)
	wantKinds(t, events, agentwire.TurnBound, agentwire.TurnEnded)
	if events[1].Error != "Codex isn't signed in. Run `codex login` in a terminal." {
		t.Fatalf("sign-in error = %q", events[1].Error)
	}
}

func TestStateRestoreMidTurnWithOpenApproval(t *testing.T) {
	o := agentwire.Options{Cwd: "/work", Permission: agentwire.PermissionAsk}
	d := running(t, o)
	apply(t, d,
		`{"method":"item/agentMessage/delta","params":{"turnId":"turn-1","itemId":"msg_1","delta":"Let me "}}`,
		`{"method":"item/started","params":{"turnId":"turn-1","item":{"type":"commandExecution","id":"call_9","command":"rm -rf build","cwd":"/work","status":"inProgress"}}}`,
		`{"method":"item/commandExecution/outputDelta","params":{"turnId":"turn-1","itemId":"call_9","delta":"removing\n"}}`,
	)
	p := openApproval(t, d, "7")
	saved, err := d.State()
	if err != nil {
		t.Fatal(err)
	}

	r := New()
	if err := r.Restore(saved); err != nil {
		t.Fatal(err)
	}
	if r.Stale(agentwire.Options{Model: "other", Permission: agentwire.PermissionFullAccess}) {
		t.Fatal("stale after restore")
	}
	wantJSON(t, one(t, r.Answer(agentwire.Answer{RequestID: p.RequestID, OptionID: "accept"})), `{"id":7,"result":{"decision":"accept"}}`)
	events, _ := apply(t, r,
		`{"method":"item/completed","params":{"turnId":"turn-1","item":{"type":"commandExecution","id":"call_9","command":"rm -rf build","cwd":"/work","status":"completed","exitCode":0}}}`,
		`{"method":"item/agentMessage/delta","params":{"turnId":"turn-1","itemId":"msg_1","delta":"check."}}`,
		`{"method":"item/completed","params":{"turnId":"turn-1","item":{"type":"agentMessage","id":"msg_1"}}}`,
	)
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.TextDelta, agentwire.ItemUpsert)
	if tool := events[0].Item.Tool; tool.Output != "removing\n" || tool.Status != agentwire.ToolCompleted || tool.Name != "shell" {
		t.Fatalf("tool after restore = %+v", tool)
	}
	if row := events[2].Item; row.ID != "m1:msg_1" || row.Text != "Let me check." {
		t.Fatalf("row after restore = %+v", row)
	}
	// Request ids continue after the restored ones, and the turn id survived.
	wantJSON(t, one(t, r.Interrupt()), `{"method":"turn/interrupt","id":4,"params":{"threadId":"thr_1","turnId":"turn-1"}}`)
	events, _ = r.Apply([]byte(`{"method":"turn/completed","params":{"turn":{"id":"turn-1","status":"interrupted"}}}`))
	wantKinds(t, events, agentwire.TurnEnded)

	// A second restore of the same state still holds the prompt, which the turn's end closes.
	r2 := New()
	if err := r2.Restore(saved); err != nil {
		t.Fatal(err)
	}
	events, _ = r2.Apply([]byte(`{"method":"turn/completed","params":{"turn":{"id":"turn-1","status":"completed"}}}`))
	wantKinds(t, events, agentwire.ItemUpsert, agentwire.ItemUpsert, agentwire.PromptClosed, agentwire.TurnEnded)
	if events[2].RequestID != p.RequestID {
		t.Fatalf("closed %q, want %q", events[2].RequestID, p.RequestID)
	}
	if r2.Answer(agentwire.Answer{RequestID: p.RequestID, OptionID: "accept"}) != nil {
		t.Fatal("closed prompt was answered")
	}
}

func TestRestoreDuringHandshakeSendsHeldTurn(t *testing.T) {
	o := agentwire.Options{Cwd: "/work"}
	d := New()
	d.Start(o)
	d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, o)
	saved, err := d.State()
	if err != nil {
		t.Fatal(err)
	}
	r := New()
	if err := r.Restore(saved); err != nil {
		t.Fatal(err)
	}
	_, out := apply(t, r, `{"id":1,"result":{}}`, `{"id":2,"result":{"thread":{"id":"thr_1"}}}`)
	if len(out) != 2 || decode(t, out[0])["method"] != "thread/start" || decode(t, out[1])["method"] != "turn/start" {
		t.Fatalf("frames = %q", out)
	}
}

func TestServerWithdrawsPrompt(t *testing.T) {
	d := running(t, agentwire.Options{})
	p := openApproval(t, d, "7")
	events, out := d.Apply([]byte(`{"method":"serverRequest/resolved","params":{"threadId":"thr_1","requestId":7}}`))
	wantKinds(t, events, agentwire.PromptClosed)
	if events[0].RequestID != p.RequestID || out != nil {
		t.Fatalf("closed = %+v, frames %q", events[0], out)
	}
	if d.Answer(agentwire.Answer{RequestID: p.RequestID, OptionID: "accept"}) != nil {
		t.Fatal("withdrawn prompt was answered")
	}
}

func TestExitedFailsOpenTurn(t *testing.T) {
	d := running(t, agentwire.Options{})
	p := openApproval(t, d, "7")
	events := d.Exited("\n  thread 'main' panicked at core/src/lib.rs:10\n\nstack backtrace omitted\n\n")
	wantKinds(t, events, agentwire.PromptClosed, agentwire.TurnEnded)
	if events[0].RequestID != p.RequestID {
		t.Fatalf("closed %q", events[0].RequestID)
	}
	want := "codex app-server ended: thread 'main' panicked at core/src/lib.rs:10\nstack backtrace omitted"
	if events[1].Outcome != agentwire.Failed || events[1].Error != want {
		t.Fatalf("ended = %+v", events[1])
	}
	if again := d.Exited(""); again != nil {
		t.Fatalf("second exit: %v", kinds(again))
	}

	held := New()
	held.Start(agentwire.Options{})
	held.Turn(agentwire.Turn{MessageID: "m1", Text: "hi"}, agentwire.Options{})
	events = held.Exited("")
	wantKinds(t, events, agentwire.TurnEnded)
	if events[0].Outcome != agentwire.Failed || events[0].Error != "Codex exited before the turn finished." {
		t.Fatalf("held turn = %+v", events[0])
	}
}

func TestParseModels(t *testing.T) {
	stdout := `{"id":1,"result":{"userAgent":"gorca_desktop/0.167.0 (Mac OS 15.6.0; arm64)","codexHome":"/Users/me/.codex","platformFamily":"unix","platformOs":"macos"}}
{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":null}}}
{"id":2,"result":{"data":[
{"id":"gpt-5.5","model":"gpt-5.5","displayName":"GPT-5.5","description":"Frontier model for complex coding.","hidden":false,"isDefault":true,"defaultReasoningEffort":"medium","supportedReasoningEfforts":[{"reasoningEffort":"low","description":"Fast responses"},{"reasoningEffort":"medium","description":"Balanced"},{"reasoningEffort":"high","description":"Deep"},{"reasoningEffort":"xhigh","description":"Deepest"}],"serviceTiers":[{"id":"priority","name":"Fast","description":"1.5x speed"}],"inputModalities":["text","image"]},
{"id":"gpt-5.4-mini","model":"gpt-5.4-mini","displayName":"GPT-5.4 Mini","description":"Small and cheap.","hidden":false,"isDefault":false,"defaultReasoningEffort":"low","supportedReasoningEfforts":[{"reasoningEffort":"low","description":""}],"serviceTiers":[]},
{"id":"legacy","displayName":"","hidden":false,"isDefault":false,"additionalSpeedTiers":["fast"]},
{"id":"codex-auto-review","model":"codex-auto-review","displayName":"Auto review","hidden":true,"isDefault":false}
],"nextCursor":null}}
`
	stdout = strings.ReplaceAll(stdout, "[\n", "[")
	stdout = strings.ReplaceAll(stdout, "},\n", "},")
	stdout = strings.ReplaceAll(stdout, "}\n]", "}]")
	got, err := ParseModels([]byte(stdout))
	if err != nil {
		t.Fatal(err)
	}
	want := agentwire.Catalog{Models: []agentwire.Model{
		{
			ID: "gpt-5.5", Label: "GPT-5.5", Description: "Frontier model for complex coding.", Default: true,
			Efforts: agentwire.Efforts("low", "medium", "high", "xhigh"), DefaultEffort: "medium", Fast: true,
		},
		{
			ID: "gpt-5.4-mini", Label: "GPT-5.4 Mini", Description: "Small and cheap.",
			Efforts: agentwire.Efforts("low"), DefaultEffort: "low",
		},
		{ID: "legacy", Label: "legacy", Fast: true},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("catalog = %+v", got)
	}

	if _, err := ParseModels([]byte(`{"id":1,"result":{}}` + "\n")); err == nil {
		t.Fatal("missing model/list response parsed")
	}
	_, err = ParseModels([]byte(`{"id":2,"error":{"code":-32603,"message":"not signed in"}}`))
	if err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Fatalf("error response: %v", err)
	}
}

func TestModelProbeAndSeedCatalog(t *testing.T) {
	probe := ModelProbe()
	wantArgs := []string{"-c", "approval_policy=on-request", "-c", "features.plugins=false", "-c", "project_root_markers=[]", "app-server"}
	if !reflect.DeepEqual(probe.Args, wantArgs) {
		t.Fatalf("args = %q", probe.Args)
	}
	lines := strings.Split(strings.TrimSuffix(probe.Stdin, "\n"), "\n")
	if len(lines) != 3 || !strings.HasSuffix(probe.Stdin, "\n") {
		t.Fatalf("stdin = %q", probe.Stdin)
	}
	if init := decode(t, lines[0]); init["method"] != "initialize" || init["id"] != float64(1) {
		t.Fatalf("initialize = %v", init)
	}
	wantJSON(t, decode(t, lines[1]), `{"method":"initialized"}`)
	wantJSON(t, decode(t, lines[2]), `{"method":"model/list","id":2,"params":{"limit":100,"includeHidden":false}}`)

	ceilings := map[string]string{"gpt-5.6-sol": "ultra", "gpt-5.6-terra": "ultra", "gpt-5.6-luna": "max", "gpt-5.5": "xhigh", "gpt-5.2-codex": "xhigh"}
	seed := SeedCatalog()
	if len(seed.Models) != len(ceilings) {
		t.Fatalf("seed models = %d", len(seed.Models))
	}
	for _, m := range seed.Models {
		if top := m.Efforts[len(m.Efforts)-1].ID; top != ceilings[m.ID] || m.Efforts[0].ID != "minimal" || m.DefaultEffort != "medium" || !m.Fast {
			t.Fatalf("seed %s = %+v", m.ID, m)
		}
	}
}
