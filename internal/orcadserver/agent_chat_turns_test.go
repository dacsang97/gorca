package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// scriptedDriver stands in for a provider protocol: each stdout line means
// the events the test filed under it.
type scriptedDriver struct {
	script  map[string][]agentwire.Event
	answers []agentwire.Answer
}

func (d *scriptedDriver) Launch(agentwire.Options) agentwire.Launch       { return agentwire.Launch{} }
func (d *scriptedDriver) Start(agentwire.Options) []string                { return nil }
func (d *scriptedDriver) Turn(agentwire.Turn, agentwire.Options) []string { return nil }
func (d *scriptedDriver) Apply(line []byte) ([]agentwire.Event, []string) {
	return d.script[string(line)], nil
}
func (d *scriptedDriver) Interrupt() []string             { return nil }
func (d *scriptedDriver) Stale(agentwire.Options) bool    { return false }
func (d *scriptedDriver) Exited(string) []agentwire.Event { return nil }
func (d *scriptedDriver) State() ([]byte, error)          { return []byte(`{}`), nil }
func (d *scriptedDriver) Restore([]byte) error            { return nil }
func (d *scriptedDriver) Answer(a agentwire.Answer) []string {
	d.answers = append(d.answers, a)
	return nil
}

// scriptedChat is a chat in the middle of a turn whose provider is a scriptedDriver.
type scriptedChat struct {
	t   *testing.T
	s   *runtimeServer
	m   *agentSessionManager
	rec *persistedAgentSession
	drv *scriptedDriver

	spool       strings.Builder
	spoolPath   string
	replayBytes int64
}

func newScriptedChat(t *testing.T) *scriptedChat {
	t.Helper()
	s := &runtimeServer{root: t.TempDir()}
	s.mobileNotifications = newMobileNotifications(s)
	m := newAgentSessionManager(s)
	t.Cleanup(func() {
		quiesceChatRelay(m, "chat")
		m.Close()
	})
	rec := &persistedAgentSession{
		Schema: sessionSchema, SessionID: "chat", WorktreeID: "workspace", Agent: "pi",
		Status: "running", Epoch: "ep_1", Fence: 1, Sequence: 1,
		ActiveTurnID: "turn", AwaitingTurnEnd: true, TitleFrom: "user",
		Items: []*agentRenderItem{
			{ID: "ask", TurnID: "turn", Kind: rowUser, Text: "hi"},
			{ID: "turn", Kind: rowTurn, StartedAt: 1},
		},
		Options:        map[string]string{},
		DetailByItemID: map[string]string{},
		PendingPrompts: map[string]*pendingPromptState{},
		Receipts:       map[string]operationReceipt{},
	}
	m.sessions[rec.SessionID] = rec
	drv := &scriptedDriver{script: map[string][]agentwire.Event{}}
	m.drivers[rec.SessionID] = &liveDriver{drv: drv, relayDir: filepath.Join(s.root, "no-relay")}
	return &scriptedChat{t: t, s: s, m: m, rec: rec, drv: drv, spoolPath: filepath.Join(s.root, "stdout.ndjson")}
}

// quiesceChatRelay waits for a relay the test started to stop touching the
// chat's files: its reader has returned and its worker process is gone. The
// test's directory is deleted right after, and a late write fails that.
func quiesceChatRelay(m *agentSessionManager, sessionID string) {
	metaPath := filepath.Join(m.relayRoot, sessionID, "relay-meta.json")
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		m.mu.Lock()
		reading := m.watchers[sessionID] != nil
		m.mu.Unlock()
		var worker relayWorkerMeta
		if raw, err := os.ReadFile(metaPath); err == nil {
			_ = json.Unmarshal(raw, &worker)
		}
		if !reading && !orcad.IsSameLiveProcess(worker.RelayPID, worker.RelayStartedAt) {
			return
		}
	}
}

// feed appends a provider line meaning events to the spool and applies it.
func (c *scriptedChat) feed(line string, events ...agentwire.Event) {
	c.t.Helper()
	c.drv.script[line] = events
	c.spool.WriteString(line)
	c.spool.WriteByte('\n')
	if err := os.WriteFile(c.spoolPath, []byte(c.spool.String()), 0o600); err != nil {
		c.t.Fatal(err)
	}
	c.m.drainRelaySpoolOnce(c.rec.SessionID, c.spoolPath, c.replayBytes)
}

// subscribe opens a stream on the chat and returns its frames as a reader decodes them.
func (c *scriptedChat) subscribe(textAppend bool) <-chan map[string]any {
	c.t.Helper()
	frames := make(chan map[string]any, 64)
	send := func(payload []byte) error {
		var env struct {
			Result map[string]any `json:"result"`
		}
		if err := json.Unmarshal(payload, &env); err != nil {
			return err
		}
		frames <- env.Result
		return nil
	}
	c.m.mu.Lock()
	sub := newSessionStreamSub(send, "req", c.rec.SessionID, textAppend)
	c.m.sessionSubs[nil] = append(c.m.sessionSubs[nil], sub)
	snap := c.m.snapshotEventLocked(c.rec)
	sub.openWith(c.rec, snap["page"].(map[string]any))
	c.m.mu.Unlock()
	return frames
}

// What the daemon publishes is what the desktop's journal reader takes:
// every kind of row survives the trip with the fields the chat pane draws.
func TestChatStreamIsReadByTheDesktopJournal(t *testing.T) {
	c := newScriptedChat(t)
	frames := make(chan json.RawMessage, 64)
	send := func(payload []byte) error {
		var env struct {
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(payload, &env); err != nil {
			return err
		}
		frames <- env.Result
		return nil
	}
	c.m.mu.Lock()
	sub := newSessionStreamSub(send, "req", c.rec.SessionID, true)
	c.m.sessionSubs[nil] = append(c.m.sessionSubs[nil], sub)
	snap := c.m.snapshotEventLocked(c.rec)
	sub.openWith(c.rec, snap["page"].(map[string]any))
	sub.enqueue(c.m.streamEnvelope("req", snap))
	c.m.mu.Unlock()

	var journal orcarpc.ChatJournal
	read := func() {
		t.Helper()
		select {
		case frame := <-frames:
			if !journal.Apply(frame) {
				t.Fatalf("the journal refused a frame: %s", frame)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no stream frame arrived")
		}
	}
	read() // the snapshot
	if !journal.Working || len(journal.Rows()) != 2 {
		t.Fatalf("snapshot: working=%t rows=%d", journal.Working, len(journal.Rows()))
	}

	exit := 1
	c.feed("d1", textDelta("reply", "Editing "))
	read()
	c.feed("d2", textDelta("reply", "the file — ✓"))
	read()
	c.feed("tool", agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
		ID: "call", Kind: agentwire.ItemTool, Tool: &agentwire.Tool{
			Name: "apply_patch", Status: agentwire.ToolFailed, Input: json.RawMessage(`{"path":"a.txt"}`),
			Output: "patch failed", ExitCode: &exit,
			Diffs: []agentwire.Diff{{Path: "a.txt", Old: "one\n", New: "two\n"}},
		},
	}})
	read()
	c.feed("plan", agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
		ID: "plan", Kind: agentwire.ItemPlan,
		Plan: []agentwire.PlanEntry{{Text: "Read", Status: agentwire.PlanCompleted}, {Text: "Write", Status: agentwire.PlanInProgress}},
	}})
	read()
	c.feed("ask", agentwire.Event{Kind: agentwire.PromptOpened, Prompt: &agentwire.Prompt{
		RequestID: "r1", Kind: agentwire.PromptApproval, Title: "Run rm -rf build", ToolName: "Bash", Detail: "rm -rf build",
		Options: []agentwire.PromptOption{{ID: "yes", Label: "Allow", Intent: agentwire.AllowOnce}, {ID: "no", Label: "Deny", Intent: agentwire.RejectOnce}},
	}})
	read()
	c.feed("end", agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Failed, Error: "Out of quota"})
	read()

	row := func(id string) *orcarpc.ChatBody {
		t.Helper()
		it := journal.Row(id)
		if it == nil {
			t.Fatalf("the journal holds no row %s", id)
		}
		return &it.Body
	}
	if reply := row("reply"); reply.Kind != "message" || reply.Role != "assistant" || reply.MessageText() != "Editing the file — ✓" || reply.CompletedAt == 0 {
		t.Fatalf("reply: %+v", reply)
	}
	if tool := row("call"); tool.Kind != "tool-call" || tool.Name != "apply_patch" || tool.State != "failed" ||
		tool.Output == nil || tool.Output.Head != "patch failed" || tool.ExitCode == nil || *tool.ExitCode != 1 || string(tool.Input) != `{"path":"a.txt"}` {
		t.Fatalf("tool: %+v", tool)
	}
	diff := journal.Row("call#diff0")
	if diff == nil || diff.ParentItemID != "call" || diff.Body.Kind != "diff" || diff.Body.Path != "a.txt" ||
		diff.Body.Patch == nil || !strings.Contains(diff.Body.Patch.Head, "-one\n+two\n") {
		t.Fatalf("diff: %+v", diff)
	}
	if plan := row("plan"); plan.Kind != "status" || plan.Presentation != "plan-document" || plan.Text != "- [x] Read\n- [~] Write" {
		t.Fatalf("plan: %+v", plan)
	}
	approval := row("prompt_r1")
	if approval.Kind != "approval" || approval.Title != "Run rm -rf build" || approval.ToolName != "Bash" || approval.Detail != "rm -rf build" ||
		len(approval.Options) != 2 || approval.Options[0].Intent != "allow_once" || approval.Options[1].ID != "no" ||
		approval.Resolution == nil || approval.Resolution.State != "cancelled" {
		t.Fatalf("approval after the turn ended: %+v", approval)
	}
	if turn := row("turn"); turn.Kind != "turn" || turn.State != "completed" || turn.Outcome != "failure" || turn.StartedAt == 0 || turn.CompletedAt == 0 {
		t.Fatalf("turn: %+v", turn)
	}
	failure := journal.Rows()[len(journal.Rows())-1]
	if failure.Body.Kind != "status" || failure.Body.Tone != "error" || failure.Body.Text != "Out of quota" || failure.TurnItemID() != "turn" {
		t.Fatalf("failure notice: %+v", failure)
	}
	if journal.Working {
		t.Fatal("the journal still shows the agent working")
	}
}

func nextChatFrame(t *testing.T, frames <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case frame := <-frames:
		return frame
	case <-time.After(5 * time.Second):
		t.Fatal("no stream frame arrived")
		return nil
	}
}

func chatFrameItems(frame map[string]any) []map[string]any {
	batch, _ := frame["batch"].(map[string]any)
	raw, _ := batch["items"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, entry := range raw {
		if item, ok := entry.(map[string]any); ok {
			out = append(out, item)
		}
	}
	return out
}

func (c *scriptedChat) rowsOfKind(kind string) []*agentRenderItem {
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	var out []*agentRenderItem
	for _, it := range c.rec.Items {
		if it.Kind == kind {
			cp := *it
			out = append(out, &cp)
		}
	}
	return out
}

func textDelta(itemID, text string) agentwire.Event {
	return agentwire.Event{Kind: agentwire.TextDelta, ItemID: itemID, Channel: agentwire.ChannelAssistant, Text: text}
}

// A reply reaches a text-append reader whole once, then as only what was
// added, and a second reply in the same turn is its own row.
func TestChatStreamSendsGrowingRepliesAsAppends(t *testing.T) {
	c := newScriptedChat(t)
	frames := c.subscribe(true)
	held := map[string]string{}
	read := func(frame map[string]any) {
		t.Helper()
		if frame["type"] != "batch" {
			t.Fatalf("expected a batch frame, got %#v", frame["type"])
		}
		for _, item := range chatFrameItems(frame) {
			id, _ := item["itemId"].(string)
			body, _ := item["body"].(map[string]any)
			if body["kind"] != "message" {
				continue
			}
			blocks, _ := body["blocks"].([]any)
			block, _ := blocks[0].(map[string]any)
			text, _ := block["text"].(string)
			if add, ok := item["textAppend"].(map[string]any); ok {
				if from, _ := add["from"].(float64); int(from) != orcarpc.UTF16Len(held[id]) {
					t.Fatalf("%s append starts at %v, reader holds %d units", id, add["from"], orcarpc.UTF16Len(held[id]))
				}
				if text != "" {
					t.Fatalf("%s append also carried text %q", id, text)
				}
				added, _ := add["text"].(string)
				held[id] += added
				continue
			}
			held[id] = text
		}
	}

	c.feed("d1", textDelta("reply-1", "Hé 😀"))
	first := nextChatFrame(t, frames)
	if items := chatFrameItems(first); len(items) != 1 || items[0]["textAppend"] != nil {
		t.Fatalf("a new reply must travel whole: %#v", items)
	}
	read(first)

	c.feed("d2", textDelta("reply-1", " there"))
	second := nextChatFrame(t, frames)
	items := chatFrameItems(second)
	if len(items) != 1 || items[0]["textAppend"] == nil {
		t.Fatalf("a growing reply must travel as an append: %#v", items)
	}
	read(second)

	c.feed("d3", textDelta("reply-2", "Second"))
	read(nextChatFrame(t, frames))
	c.feed("end", agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Completed})
	last := nextChatFrame(t, frames)
	read(last)

	if held["reply-1"] != "Hé 😀 there" || held["reply-2"] != "Second" {
		t.Fatalf("reader holds %#v", held)
	}
	if last["working"] != false {
		t.Fatalf("the frame ending the turn still reports work: %#v", last["working"])
	}
	replies := c.rowsOfKind(rowAssistant)
	if len(replies) != 2 || replies[0].Text != "Hé 😀 there" || replies[1].Text != "Second" {
		t.Fatalf("stored replies: %+v", replies)
	}
	for _, reply := range replies {
		if reply.Streaming || reply.CompletedAt == 0 {
			t.Fatalf("reply %s still reads as growing after its turn ended", reply.ID)
		}
	}
	if turn := c.rowsOfKind(rowTurn)[0]; turn.Outcome != "success" || turn.CompletedAt == 0 {
		t.Fatalf("turn row: %+v", turn)
	}
}

// A failed turn says why in the timeline and leaves the chat ready for the next message.
func TestChatTurnFailureIsWrittenIntoTheTimeline(t *testing.T) {
	c := newScriptedChat(t)
	c.feed("tool", agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
		ID: "call", Kind: agentwire.ItemTool, Tool: &agentwire.Tool{Name: "Bash", Status: agentwire.ToolRunning, Input: json.RawMessage(`{"command":"ls"}`)},
	}})
	c.feed("fail", agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Failed, Error: "Quota exhausted"})

	if c.rec.Status != "idle" || c.rec.AwaitingTurnEnd || c.rec.LastTurnError != "Quota exhausted" {
		t.Fatalf("chat did not settle: status=%s awaiting=%t err=%q", c.rec.Status, c.rec.AwaitingTurnEnd, c.rec.LastTurnError)
	}
	notices := c.rowsOfKind(rowNotice)
	if len(notices) != 1 || notices[0].Tone != "error" || notices[0].Text != "Quota exhausted" || notices[0].TurnID != "turn" {
		t.Fatalf("failure notice: %+v", notices)
	}
	if tool := c.rowsOfKind(rowTool)[0]; tool.ToolStatus != "failed" {
		t.Fatalf("a tool cut short by the failure still reads as %q", tool.ToolStatus)
	}
	if turn := c.rowsOfKind(rowTurn)[0]; turn.Outcome != "failure" {
		t.Fatalf("turn outcome: %q", turn.Outcome)
	}
	if receipt := c.rec.TurnReceipts["turn"]; receipt.Status != "failed" || receipt.Error != "Quota exhausted" {
		t.Fatalf("turn receipt: %+v", receipt)
	}
}

// An answered approval reaches the provider with the chosen option, and a
// dismissed one as a cancellation that leaves the turn running.
func TestChatPromptAnswersReachTheProvider(t *testing.T) {
	c := newScriptedChat(t)
	options := []agentwire.PromptOption{
		{ID: "allow", Label: "Allow", Intent: agentwire.AllowOnce},
		{ID: "deny", Label: "Deny", Intent: agentwire.RejectOnce},
	}
	c.feed("p1", agentwire.Event{Kind: agentwire.PromptOpened, Prompt: &agentwire.Prompt{
		RequestID: "r1", Kind: agentwire.PromptApproval, Title: "Run git status", ToolName: "Bash", Options: options,
	}})
	c.feed("p2", agentwire.Event{Kind: agentwire.PromptOpened, Prompt: &agentwire.Prompt{
		RequestID: "r2", Kind: agentwire.PromptApproval, Title: "Run rm", ToolName: "Bash", Options: options,
	}})

	call := func(method, params string) map[string]any {
		t.Helper()
		out, rpcErr, handled := c.m.dispatch(context.Background(), nil, localrpc.Request{Method: method, Params: json.RawMessage(params)})
		if !handled || rpcErr != nil {
			t.Fatalf("%s: handled=%t err=%v", method, handled, rpcErr)
		}
		result, _ := out.(map[string]any)
		if result["ok"] != true {
			t.Fatalf("%s refused: %#v", method, out)
		}
		return result
	}
	call("agentSession.respondToApproval", `{"envelope":{"sessionId":"chat","clientOperationId":"op1"},"itemId":"prompt_r1","optionId":"allow"}`)
	call("agentSession.cancel", `{"envelope":{"sessionId":"chat","clientOperationId":"op2"},"prompt":{"itemId":"prompt_r2"}}`)

	if len(c.drv.answers) != 2 {
		t.Fatalf("provider got %d answers", len(c.drv.answers))
	}
	if got := c.drv.answers[0]; got.RequestID != "r1" || got.OptionID != "allow" || got.Cancelled {
		t.Fatalf("approval answer: %+v", got)
	}
	if got := c.drv.answers[1]; got.RequestID != "r2" || !got.Cancelled {
		t.Fatalf("dismissal: %+v", got)
	}
	if !c.rec.AwaitingTurnEnd || c.rec.Status != "running" {
		t.Fatal("dismissing a prompt ended the turn")
	}
	prompts := c.rowsOfKind(rowApproval)
	if prompts[0].Resolution != "allow" || prompts[1].Resolution != "cancelled" {
		t.Fatalf("prompt rows: %q, %q", prompts[0].Resolution, prompts[1].Resolution)
	}

	// Answering twice is refused, not sent to the provider again.
	out, _, _ := c.m.dispatch(context.Background(), nil, localrpc.Request{
		Method: "agentSession.respondToApproval",
		Params: json.RawMessage(`{"envelope":{"sessionId":"chat","clientOperationId":"op3"},"itemId":"prompt_r1","optionId":"deny"}`),
	})
	if result, _ := out.(map[string]any); result["ok"] != false || len(c.drv.answers) != 2 {
		t.Fatalf("second answer was accepted: %#v", out)
	}
}

// Closing one reader's stream leaves another reader of the same chat on
// the same connection untouched.
func TestChatUnsubscribeEndsOnlyThatStream(t *testing.T) {
	c := newScriptedChat(t)
	got := map[string]chan struct{}{"req-a": make(chan struct{}, 8), "req-b": make(chan struct{}, 8)}
	c.m.mu.Lock()
	for reqID, frames := range got {
		sub := newSessionStreamSub(func([]byte) error {
			frames <- struct{}{}
			return nil
		}, reqID, c.rec.SessionID, false)
		c.m.sessionSubs[nil] = append(c.m.sessionSubs[nil], sub)
	}
	c.m.removeStreamsLocked(nil, c.rec.SessionID, "req-a")
	c.m.mu.Unlock()

	c.feed("d1", textDelta("reply", "still here"))
	select {
	case <-got["req-b"]:
	case <-time.After(5 * time.Second):
		t.Fatal("the other stream stopped receiving")
	}
	select {
	case <-got["req-a"]:
		t.Fatal("the closed stream still received a frame")
	case <-time.After(100 * time.Millisecond):
	}
}

// A reader that fell behind is brought up to date once it can take frames
// again, even if the chat has nothing more to say.
func TestChatStreamCatchesUpAfterFallingBehind(t *testing.T) {
	c := newScriptedChat(t)
	gate := make(chan struct{})
	frames := make(chan map[string]any, 2*streamQueueDepth)
	send := func(payload []byte) error {
		<-gate
		var env struct {
			Result map[string]any `json:"result"`
		}
		_ = json.Unmarshal(payload, &env)
		frames <- env.Result
		return nil
	}
	c.m.mu.Lock()
	sub := newSessionStreamSub(send, "req", c.rec.SessionID, false)
	c.m.sessionSubs[nil] = append(c.m.sessionSubs[nil], sub)
	c.m.mu.Unlock()

	// More urgent frames than the stalled reader's queue holds; the last
	// one, which ends the turn, is among those dropped.
	for i := range streamQueueDepth + 20 {
		c.feed(fmt.Sprintf("tool-%d", i), agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
			ID: fmt.Sprintf("call-%d", i), Kind: agentwire.ItemTool, Tool: &agentwire.Tool{Name: "Bash", Status: agentwire.ToolCompleted},
		}})
	}
	c.feed("end", agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Completed})
	close(gate)

	deadline := time.After(10 * time.Second)
	for {
		select {
		case frame := <-frames:
			if frame["type"] != "reset" {
				continue
			}
			page, _ := frame["page"].(map[string]any)
			if page["working"] != false {
				t.Fatalf("the reset still reports work: %#v", page["working"])
			}
			return
		case <-deadline:
			t.Fatal("the reader was never brought up to date")
		}
	}
}

// Only pictures uploaded to the chat are read into a turn; any other path
// is left for the agent to open under its own permissions.
func TestChatTurnInlinesOnlyUploadedPictures(t *testing.T) {
	c := newScriptedChat(t)
	if err := os.MkdirAll(c.m.attachmentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	uploaded := filepath.Join(c.m.attachmentDir, "shot.png")
	outside := filepath.Join(t.TempDir(), "secret.png")
	for _, path := range []string{uploaded, outside} {
		if err := os.WriteFile(path, []byte("png-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paths := []string{uploaded, outside, filepath.Join(c.m.attachmentDir, "notes.txt")}
	if runtime.GOOS != "windows" {
		link := filepath.Join(c.m.attachmentDir, "link.png")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, link)
	}
	images, files := c.m.turnAttachments(paths)
	if len(images) != 1 || images[0].Path != uploaded || string(images[0].Data) != "png-bytes" || images[0].MimeType != "image/png" {
		t.Fatalf("inlined: %+v", images)
	}
	if len(files) != len(paths)-1 || files[0] != outside {
		t.Fatalf("named files: %v", files)
	}
}

// A frame longer than the relay socket takes in one write, as one carrying
// a picture is, reaches the provider whole and in order.
func TestRelayWritesLongFramesWhole(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in provider is a POSIX shell command")
	}
	dir := filepath.Join(makeShortTestDir(t, "gp-relay-"), "relay")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "stdin-copy")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	exited := startTestRelayWorker(t, ctx, dir, `cat > "$0"`, out)

	// Two-byte characters, so chunk ends fall inside one unless cut with care.
	long := `{"image":"` + strings.Repeat("é", 3<<20/2) + `"}`
	if err := writeRelayFrames(ctx, dir, []string{long, `{"after":true}`}); err != nil {
		t.Fatal(err)
	}
	cli, err := orcarpc.ConnectLocal(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Call(ctx, "relay.sleep", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	_ = cli.Close()
	select {
	case <-exited:
	case <-ctx.Done():
		t.Fatal("relay did not exit after its input closed")
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := long + "\n" + `{"after":true}` + "\n"; string(got) != want {
		t.Fatalf("provider read %d bytes, want %d; frames were altered", len(got), len(want))
	}
}

func TestRelayWriteFailureWaitsForProviderExitDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in provider is a POSIX shell command")
	}
	dir := filepath.Join(makeShortTestDir(t, "gp-relay-"), "relay")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	startTestRelayWorker(t, ctx, dir, `cat >/dev/null; sleep 0.2; echo 'no credentials found' >&2; exit 3`)
	cli, err := orcarpc.ConnectLocal(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	if err := cli.Call(ctx, "relay.sleep", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := cli.Call(ctx, "relay.writeStdin", map[string]string{"line": "{}"}, nil); err == nil {
		t.Fatal("write to closed provider input succeeded")
	}
	if !relayExited(dir) || !strings.Contains(stderrTail(dir), "no credentials found") {
		t.Fatal("failed input write hid the provider's exit diagnostics")
	}
}

// A relay whose folder was deleted can never be reached again, so it and its provider end, even
// when something the provider started still holds its output open.
func TestRelayEndsWhenItsFolderIsDeleted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in provider is a POSIX shell command")
	}
	dir := filepath.Join(makeShortTestDir(t, "gp-relay-"), "relay")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	exited := startTestRelayWorker(t, ctx, dir, `sleep 15 & cat >/dev/null`)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the relay outlived its folder")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the relay created its folder again: %v", err)
	}
}

func startTestRelayWorker(t *testing.T, ctx context.Context, dir string, scriptArgs ...string) <-chan struct{} {
	t.Helper()
	launch, err := json.Marshal(relayLaunchSpec{
		SessionID: "chat", Provider: "pi", Command: "/bin/sh", Args: append([]string{"-c"}, scriptArgs...),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "launch.json"), launch, 0o600); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	worker := exec.CommandContext(ctx, self, "--agent-relay-worker", dir)
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = worker.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = worker.Process.Kill()
		<-exited
	})
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, "relay-meta.json")); err == nil {
			return exited
		}
		select {
		case <-exited:
			t.Fatal("relay worker exited before start")
		case <-ctx.Done():
			t.Fatal("relay worker did not start")
		case <-tick.C:
		}
	}
}

func TestRelayExitDoesNotSettleTurnDuringAdmission(t *testing.T) {
	c := newScriptedChat(t)
	sid := c.rec.SessionID
	relayDir := filepath.Join(c.m.relayRoot, sid)
	if err := os.MkdirAll(relayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(relayDir, "exit.json"), []byte(`{"exitCode":23}`), 0o600); err != nil {
		t.Fatal(err)
	}

	turnMu := c.m.sessionTurnMutex(sid)
	turnMu.Lock()
	c.m.tryFinalizeRelayFromTailer(t.Context(), sid, c.spoolPath, 0)
	turnMu.Unlock()
	if turn := c.rowsOfKind(rowTurn)[0]; turn.Outcome != "" {
		t.Fatalf("old relay settled the turn before admission finished: %s", turn.Outcome)
	}

	// If admission kept this relay, the same exit must now settle the turn.
	c.m.tryFinalizeRelayFromTailer(t.Context(), sid, c.spoolPath, 0)
	if turn := c.rowsOfKind(rowTurn)[0]; turn.Outcome != "failure" || c.rec.LastTurnExitCode != 23 {
		t.Fatalf("relay exit was lost after admission: outcome=%s code=%d", turn.Outcome, c.rec.LastTurnExitCode)
	}
}

// A message sent while the agent works waits, shows as waiting, and runs as
// its own turn once the running one ends; a provider that dies on start
// fails that turn with its last words.
func TestChatQueuedMessageRunsAfterTheTurn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in provider is a POSIX script")
	}
	c := newScriptedChat(t)
	provider := filepath.Join(t.TempDir(), "pi")
	if err := os.WriteFile(provider, []byte("#!/bin/sh\necho 'no credentials found' >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORCA_PI_BIN", provider)
	frames := c.subscribe(false)

	out, rpcErr, _ := c.m.dispatch(context.Background(), nil, localrpc.Request{
		Method: "agentSession.send",
		Params: json.RawMessage(`{"envelope":{"sessionId":"chat","clientOperationId":"op1"},"message":{"clientMessageId":"queued-1","body":{"text":"and then this"}}}`),
	})
	result, _ := out.(map[string]any)
	if rpcErr != nil || result["ok"] != true {
		t.Fatalf("send while working: %#v (%v)", out, rpcErr)
	}
	if value, _ := result["value"].(map[string]any); value["queued"] == nil {
		t.Fatalf("send while working was not queued: %#v", result)
	}
	waiting := nextChatFrame(t, frames)
	queue, _ := waiting["queuedMessages"].([]any)
	if len(queue) != 1 || waiting["working"] != true {
		t.Fatalf("queue frame: %#v", waiting)
	}
	if len(c.rowsOfKind(rowUser)) != 1 {
		t.Fatal("a waiting message entered the timeline before its turn")
	}

	c.feed("end", agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Completed})

	deadline := time.Now().Add(15 * time.Second)
	for {
		c.m.mu.Lock()
		settled := len(c.rec.TurnReceipts) == 2 && !sessionWorking(c.rec)
		c.m.mu.Unlock()
		if settled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the queued message never ran to an end")
		}
		time.Sleep(20 * time.Millisecond)
	}

	users := c.rowsOfKind(rowUser)
	if len(users) != 2 || users[1].ID != "queued-1" || users[1].Text != "and then this" {
		t.Fatalf("user rows: %+v", users)
	}
	turns := c.rowsOfKind(rowTurn)
	if len(turns) != 2 || turns[0].Outcome != "success" || turns[1].Outcome != "failure" {
		t.Fatalf("turn rows: %+v", turns)
	}
	notices := c.rowsOfKind(rowNotice)
	if len(notices) == 0 || !strings.Contains(notices[len(notices)-1].Text, "no credentials found") {
		var last string
		if len(notices) > 0 {
			last = notices[len(notices)-1].Text
		}
		t.Fatalf("the provider's last words are missing; last notice: %q", last)
	}
	c.m.mu.Lock()
	left := len(c.rec.QueuedMessages)
	c.m.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d messages still wait", left)
	}
}
