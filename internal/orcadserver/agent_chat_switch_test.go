package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

// standInStart is one provider process a stand-in agent started.
type standInStart struct {
	agent, resumeID, model string
}

// standInTurn is one prompt a stand-in agent's driver was handed.
type standInTurn struct {
	agent, text string
}

// standInDriver is the driver of a stand-in agent. It writes one line per
// turn, which the stand-in provider answers with "bound" and "done".
type standInDriver struct {
	scriptedDriver
	agent string
	host  *switchHost
}

func (d *standInDriver) Start(opts agentwire.Options) []string {
	d.script = map[string][]agentwire.Event{
		"bound": {{Kind: agentwire.SessionBound, ProviderSessionID: firstNonempty(opts.ResumeID, d.agent+"-conv")}},
		"done":  {textDelta("reply-"+hexHexRandom(4), "ok"), {Kind: agentwire.TurnEnded, Outcome: agentwire.Completed}},
	}
	d.host.mu.Lock()
	d.host.starts = append(d.host.starts, standInStart{agent: d.agent, resumeID: opts.ResumeID, model: opts.Model})
	d.host.mu.Unlock()
	return nil
}

func (d *standInDriver) Turn(turn agentwire.Turn, _ agentwire.Options) []string {
	d.host.mu.Lock()
	d.host.turns = append(d.host.turns, standInTurn{agent: d.agent, text: turn.Text})
	d.host.mu.Unlock()
	return []string{"turn"}
}

// switchHost is a scripted chat on Pi whose host can also run Codex. Both
// agents are stand-ins from the first process the manager starts for them.
type switchHost struct {
	*scriptedChat
	// answers and dies are provider programs: one answers every turn, the
	// other exits before it reads any.
	answers, dies string

	mu     sync.Mutex
	starts []standInStart
	turns  []standInTurn
	ops    int
}

func newSwitchHost(t *testing.T) *switchHost {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in providers are POSIX scripts")
	}
	h := &switchHost{scriptedChat: newScriptedChat(t)}
	// Short enough that a relay's socket lives in its own folder, which
	// goes when the relay is retired; a longer path puts it in /tmp, where
	// a killed relay leaves it behind.
	h.m.relayRoot = filepath.Join(makeShortTestDir(t, "gs-"), "chat-relay")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		h.m.retireRelay(ctx, "chat", filepath.Join(h.m.relayRoot, "chat"))
	})
	dir := t.TempDir()
	h.answers, h.dies = filepath.Join(dir, "answers"), filepath.Join(dir, "dies")
	for path, script := range map[string]string{
		h.answers: "#!/bin/sh\nwhile IFS= read -r line; do echo bound; echo done; done\n",
		h.dies:    "#!/bin/sh\necho 'no credentials found' >&2\nexit 3\n",
	} {
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GORCA_PI_BIN", h.answers)
	t.Setenv("GORCA_CODEX_BIN", h.answers)
	now := time.Now().UnixMilli()
	h.m.catalogs.mu.Lock()
	// Fresh listings: no test asks a CLI for its models.
	h.m.catalogs.entries["pi"] = &modelCatalogEntry{Origin: "probe", FetchedAt: now, Catalog: agentwire.Catalog{
		Models: []agentwire.Model{{ID: "pi-fast", Label: "Pi Fast"}},
	}}
	h.m.catalogs.entries["codex"] = &modelCatalogEntry{Origin: "probe", FetchedAt: now, Catalog: agentwire.Catalog{
		Models: []agentwire.Model{{ID: "gpt-5", Label: "GPT-5", Fast: true}},
	}}
	h.m.catalogs.mu.Unlock()
	for _, id := range []string{"pi", "codex"} {
		spec := chatAgentFor(id)
		original := spec.newDriver
		spec.newDriver = func() agentwire.Driver { return &standInDriver{agent: id, host: h} }
		t.Cleanup(func() { spec.newDriver = original })
	}
	h.m.mu.Lock()
	h.rec.Options["model"] = "pi-fast"
	h.m.mu.Unlock()
	return h
}

// rest ends the chat's opening turn: Pi bound its conversation and replied.
func (h *switchHost) rest() {
	h.t.Helper()
	h.feed("bound", agentwire.Event{Kind: agentwire.SessionBound, ProviderSessionID: "pi-conv"})
	h.feed("reply", textDelta("reply", "hello there"))
	h.feed("end", agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Completed})
}

// call runs an RPC that must be answered, refused or not.
func (h *switchHost) call(method string, params map[string]any) map[string]any {
	h.t.Helper()
	h.mu.Lock()
	h.ops++
	op := fmt.Sprintf("op-%d", h.ops)
	h.mu.Unlock()
	if method != "agentSession.options" {
		params["envelope"] = map[string]any{"sessionId": "chat", "clientOperationId": op}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		h.t.Fatal(err)
	}
	out, rpcErr, handled := h.m.dispatch(context.Background(), nil, localrpc.Request{Method: method, Params: raw})
	if !handled || rpcErr != nil {
		h.t.Fatalf("%s: handled=%t err=%v", method, handled, rpcErr)
	}
	result, _ := out.(map[string]any)
	return result
}

// stage stages a switch and returns the pick as the host answers it.
func (h *switchHost) stage(selection any) any {
	h.t.Helper()
	result := h.call("agentSession.setTargetSelection", map[string]any{"targetSelection": selection})
	if result["ok"] != true {
		h.t.Fatalf("the pick was refused: %#v", result)
	}
	return result["value"].(map[string]any)["stagedTargetSelection"]
}

// send sends a message that must be taken, and waits for turn number turns
// of the chat to end.
func (h *switchHost) send(id, text string, turns int) map[string]any {
	h.t.Helper()
	result := h.call("agentSession.send", map[string]any{
		"message": map[string]any{"clientMessageId": id, "body": map[string]any{"text": text}},
	})
	if result["ok"] != true {
		h.t.Fatalf("send was refused: %#v", result)
	}
	h.settle(turns)
	return result
}

func (h *switchHost) settle(turns int) {
	h.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		h.m.mu.Lock()
		settled := len(h.rec.TurnReceipts) == turns && !sessionWorking(h.rec)
		h.m.mu.Unlock()
		if settled {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("turn %d never ended", turns)
		}
	}
}

// read returns what fn reads of the chat's record under the manager's lock.
func (h *switchHost) read(fn func(rec *persistedAgentSession)) {
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	fn(h.rec)
}

func (h *switchHost) sent() ([]standInStart, []standInTurn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]standInStart(nil), h.starts...), append([]standInTurn(nil), h.turns...)
}

var codexPick = map[string]any{
	"agent": "codex", "permissionMode": "full-access",
	"options": map[string]string{"model": "gpt-5", "effort": "high", "fastMode": "true", "interactionMode": "plan"},
}

// Staging stores the pick for the next message and tells readers; the chat
// itself stays as it was until that message, and the pick can be withdrawn.
func TestChatSwitchStagingChangesNothingUntilTheNextMessage(t *testing.T) {
	h := newSwitchHost(t)
	h.rest()
	frames := h.subscribe(false)
	var before persistedAgentSession
	h.read(func(rec *persistedAgentSession) { before = *rec })

	staged := h.stage(codexPick)
	want := map[string]any{
		"agent": "codex", "label": "Codex", "modelLabel": "GPT-5", "permissionMode": "full-access",
		// Codex takes no interaction mode: the key is dropped.
		"options": map[string]string{"model": "gpt-5", "effort": "high", "fastMode": "true"},
	}
	if !reflect.DeepEqual(staged, want) {
		t.Fatalf("staged %#v, want %#v", staged, want)
	}
	frame := nextChatFrame(t, frames)
	if target, _ := frame["stagedTarget"].(map[string]any); frame["agent"] != "pi" || target["agent"] != "codex" || target["label"] != "Codex" {
		t.Fatalf("the frame after staging: agent=%v stagedTarget=%v", frame["agent"], frame["stagedTarget"])
	}
	options := h.call("agentSession.options", map[string]any{"sessionId": "chat"})
	current, _ := options["current"].(map[string]any)
	if !reflect.DeepEqual(current["stagedTarget"], want) || options["agent"] != "pi" || current["model"] != "pi-fast" {
		t.Fatalf("options while staged: agent=%v current=%#v", options["agent"], current)
	}
	h.read(func(rec *persistedAgentSession) {
		if rec.StagedTarget == nil || rec.Agent != "pi" || rec.Fence != before.Fence || rec.ProviderSessionID != "pi-conv" ||
			rec.Options["model"] != "pi-fast" || len(rec.Items) != len(before.Items) || rec.Handoff != nil || h.m.drivers["chat"] == nil {
			t.Fatalf("staging changed the chat: %+v", rec)
		}
	})

	// A model Codex does not list is not carried into its first turn.
	unlisted := h.stage(map[string]any{"agent": "codex", "options": map[string]string{"model": "pi-fast", "effort": "low"}})
	if got := unlisted.(map[string]any)["options"]; !reflect.DeepEqual(got, map[string]string{"effort": "low"}) {
		t.Fatalf("a pick with another agent's model kept %#v", got)
	}

	if cleared := h.stage(nil); cleared != nil {
		t.Fatalf("clearing answered %#v", cleared)
	}
	h.stage(codexPick)
	if cleared := h.stage(map[string]any{"agent": "pi"}); cleared != nil {
		t.Fatalf("picking the chat's own agent answered %#v", cleared)
	}
	h.stage(codexPick)
	// The chat's own agent with options is a pick of options, not a switch.
	if own := h.stage(map[string]any{"agent": "pi", "options": map[string]string{"effort": "high"}}); own != nil {
		t.Fatalf("an options pick staged %#v", own)
	}
	h.read(func(rec *persistedAgentSession) {
		if rec.StagedTarget != nil || rec.Agent != "pi" || rec.Options["effort"] != "high" || rec.Options["model"] != "pi-fast" {
			t.Fatalf("after an options pick: staged=%+v agent=%s options=%v", rec.StagedTarget, rec.Agent, rec.Options)
		}
	})
	options = h.call("agentSession.options", map[string]any{"sessionId": "chat"})
	if current, _ := options["current"].(map[string]any); current["stagedTarget"] != nil {
		t.Fatalf("options still report a staged switch: %#v", current)
	}
}

// An agent this host cannot run a chat with is refused in plain words and
// nothing is staged.
func TestChatSwitchRefusesAnAgentTheHostCannotRun(t *testing.T) {
	h := newSwitchHost(t)
	h.rest()
	result := h.call("agentSession.setTargetSelection", map[string]any{"targetSelection": map[string]any{"agent": "gemini"}})
	refusal, _ := result["refusal"].(map[string]any)
	if result["ok"] != false || refusal["code"] != "structured_agent_session_unsupported" || refusal["message"] != "Gemini CLI isn't installed on this computer." {
		t.Fatalf("the pick was answered %#v", result)
	}
	h.read(func(rec *persistedAgentSession) {
		if rec.StagedTarget != nil || rec.Agent != "pi" {
			t.Fatalf("a refused pick left staged=%+v agent=%s", rec.StagedTarget, rec.Agent)
		}
	})
}

// The next message commits the staged switch on the same chat: the new
// agent starts a conversation of its own, opened with an excerpt of the
// earlier one that only it reads, and a divider marks the change.
func TestChatSwitchCommitsWithTheNextMessage(t *testing.T) {
	h := newSwitchHost(t)
	h.rest()
	h.m.mu.Lock()
	old := h.m.drivers["chat"]
	h.m.mu.Unlock()
	h.stage(codexPick)
	frames := h.subscribe(false)

	result := h.send("m2", "and now this", 2)
	if result["fence"] != 2 {
		t.Fatalf("send answered fence %v, want the fence the switch bumped to", result["fence"])
	}
	frame := nextChatFrame(t, frames)
	var divider map[string]any
	for _, item := range chatFrameItems(frame) {
		if item["itemId"] == "harness-switch:fence-2" {
			divider, _ = item["body"].(map[string]any)
		}
	}
	wantBody := map[string]any{
		"kind": "status", "presentation": "harness-switched", "text": "Switched from Pi to Codex",
		"harnessSwitch": map[string]any{"fromAgent": "pi", "toAgent": "codex", "fromModel": "Pi Fast", "toModel": "GPT-5"},
	}
	if frame["agent"] != "codex" || frame["fence"] != float64(2) || frame["stagedTarget"] != nil || !reflect.DeepEqual(divider, wantBody) {
		t.Fatalf("the frame of the switch: agent=%v fence=%v staged=%v divider=%#v", frame["agent"], frame["fence"], frame["stagedTarget"], divider)
	}

	starts, turns := h.sent()
	if len(starts) != 1 || starts[0] != (standInStart{agent: "codex", model: "gpt-5"}) {
		t.Fatalf("processes started: %+v, want one Codex with no conversation to resume", starts)
	}
	wantPrompt := handoffPreamble + "\n\n[user] hi\n\n[assistant] hello there\n\n" + handoffCloser + "\n\nand now this"
	if len(turns) != 1 || turns[0].agent != "codex" || turns[0].text != wantPrompt {
		t.Fatalf("Codex was handed %+v, want %q", turns, wantPrompt)
	}
	h.read(func(rec *persistedAgentSession) {
		// Pi asks no approvals, so the wide mode picked with the switch is not taken.
		wantOptions := map[string]string{"model": "gpt-5", "effort": "high", "fastMode": "true"}
		if rec.Agent != "codex" || rec.Fence != 2 || rec.StagedTarget != nil || rec.ProviderSessionID != "codex-conv" ||
			rec.Catalog != nil || !reflect.DeepEqual(rec.Options, wantOptions) {
			t.Fatalf("the chat after the switch: %+v", rec)
		}
		if rec.Handoff != nil {
			t.Fatalf("Codex accepted the turn, yet the hand-off is still open: %+v", rec.Handoff)
		}
		if live := h.m.drivers["chat"]; live == nil || live == old {
			t.Fatal("Pi's driver was not retired")
		} else if _, codex := live.drv.(*standInDriver); !codex {
			t.Fatalf("the chat is driven by %T", live.drv)
		}
		var kinds []string
		for _, it := range rec.Items {
			kinds = append(kinds, it.Kind)
			if it.ID == "m2" && it.Text != "and now this" {
				t.Fatalf("the user's row reads %q", it.Text)
			}
		}
		if got := strings.Join(kinds[:6], " "); got != "user turn assistant switch user turn" {
			t.Fatalf("rows: %s", got)
		}
		if summary := h.m.statusSummariesLocked()[0]; summary["agent"] != "codex" || summary["fence"] != 2 {
			t.Fatalf("status summary: %#v", summary)
		}
		if page := agentSessionHistoryPageLocked(rec, "tail", nil, 0); page["agent"] != "codex" || page["stagedTarget"] != nil {
			t.Fatalf("history page: agent=%v staged=%v", page["agent"], page["stagedTarget"])
		}
	})
	options := h.call("agentSession.options", map[string]any{"sessionId": "chat"})
	models, _ := options["models"].([]map[string]any)
	if options["agent"] != "codex" || len(models) != 1 || models[0]["id"] != "gpt-5" {
		t.Fatalf("options after the switch: agent=%v models=%#v", options["agent"], options["models"])
	}

	// The excerpt was delivered: the next message goes out as typed.
	h.send("m3", "thanks", 3)
	if _, turns := h.sent(); len(turns) != 2 || turns[1].text != "thanks" {
		t.Fatalf("the message after the hand-off was sent as %+v", turns)
	}
	if switches := h.rowsOfKind(rowSwitch); len(switches) != 1 {
		t.Fatalf("%d dividers after one switch", len(switches))
	}
}

// A new agent that fails to start has not been given the earlier
// conversation: the retry carries the excerpt again.
func TestChatSwitchKeepsTheExcerptOwedAfterAStartFailure(t *testing.T) {
	h := newSwitchHost(t)
	h.rest()
	t.Setenv("GORCA_CODEX_BIN", h.dies)
	h.stage(map[string]any{"agent": "codex"})
	h.send("m2", "first try", 2)
	h.read(func(rec *persistedAgentSession) {
		if rec.Agent != "codex" || rec.Handoff == nil || !rec.Handoff.ExcerptOwed || rec.ProviderSessionID != "" {
			t.Fatalf("after the failed start: agent=%s handoff=%+v conversation=%q", rec.Agent, rec.Handoff, rec.ProviderSessionID)
		}
	})
	if turns := h.rowsOfKind(rowTurn); turns[1].Outcome != "failure" {
		t.Fatalf("the turn Codex could not start ended as %q", turns[1].Outcome)
	}

	t.Setenv("GORCA_CODEX_BIN", h.answers)
	h.send("m3", "second try", 3)
	_, turns := h.sent()
	retry := turns[len(turns)-1].text
	for _, part := range []string{handoffPreamble, "[user] hi", "[assistant] hello there", "[user] first try", handoffCloser + "\n\nsecond try"} {
		if !strings.Contains(retry, part) {
			t.Fatalf("the retry lacks %q:\n%s", part, retry)
		}
	}
	h.read(func(rec *persistedAgentSession) {
		if rec.LastTurnError != "" {
			t.Fatalf("Codex retry failed: %s", rec.LastTurnError)
		}
		if rec.Handoff != nil {
			t.Fatalf("the hand-off is still open after Codex accepted: %+v", rec.Handoff)
		}
	})
}

// Going back before the new agent took a turn resumes the first agent's
// own conversation, which needs no excerpt.
func TestChatSwitchBackResumesTheFirstAgentsConversation(t *testing.T) {
	h := newSwitchHost(t)
	h.rest()
	t.Setenv("GORCA_CODEX_BIN", h.dies)
	h.stage(map[string]any{"agent": "codex"})
	h.send("m2", "over to codex", 2)

	h.stage(map[string]any{"agent": "pi"})
	h.send("m3", "back to pi", 3)
	starts, turns := h.sent()
	if last := starts[len(starts)-1]; last != (standInStart{agent: "pi", resumeID: "pi-conv", model: "pi-fast"}) {
		t.Fatalf("Pi was started as %+v, want its own conversation and model", last)
	}
	if last := turns[len(turns)-1]; last.agent != "pi" || last.text != "back to pi" {
		t.Fatalf("Pi was handed %+v, want the message as typed", last)
	}
	h.read(func(rec *persistedAgentSession) {
		if rec.Agent != "pi" || rec.ProviderSessionID != "pi-conv" || rec.Handoff != nil || rec.Fence != 3 ||
			rec.Options["model"] != "pi-fast" {
			t.Fatalf("the chat after switching back: %+v", rec)
		}
	})
	dividers := h.rowsOfKind(rowSwitch)
	if len(dividers) != 2 || dividers[0].Text != "Switched from Pi to Codex" || dividers[1].ID != "harness-switch:fence-3" ||
		dividers[1].Text != "Switched from Codex to Pi" || dividers[1].Switch.ToModel != "Pi Fast" {
		t.Fatalf("dividers: %+v", dividers)
	}

	// Once the other agent has accepted a turn, going back starts anew.
	h.stage(map[string]any{"agent": "codex"})
	t.Setenv("GORCA_CODEX_BIN", h.answers)
	h.send("m4", "codex again", 4)
	h.stage(map[string]any{"agent": "pi"})
	h.send("m5", "pi again", 5)
	starts, turns = h.sent()
	if last := starts[len(starts)-1]; last.agent != "pi" || last.resumeID != "" {
		t.Fatalf("Pi was started as %+v after Codex accepted a turn, want a new conversation", last)
	}
	if last := turns[len(turns)-1].text; !strings.HasPrefix(last, handoffPreamble) || !strings.HasSuffix(last, handoffCloser+"\n\npi again") {
		t.Fatalf("the new Pi conversation was opened with %q", last)
	}
}

// A chat nobody has written in yet has nothing to mark and nothing to carry.
func TestChatSwitchWithoutHistoryHasNoDividerAndNoExcerpt(t *testing.T) {
	h := newSwitchHost(t)
	h.m.mu.Lock()
	h.rec.Items, h.rec.Status, h.rec.AwaitingTurnEnd, h.rec.ActiveTurnID = nil, "idle", false, ""
	h.rec.Title, h.rec.TitleFrom = "Pi", ""
	h.m.mu.Unlock()
	h.stage(map[string]any{"agent": "codex"})
	h.send("m1", "start here", 1)
	if _, turns := h.sent(); len(turns) != 1 || turns[0] != (standInTurn{agent: "codex", text: "start here"}) {
		t.Fatalf("Codex was handed %+v, want the message as typed", turns)
	}
	if dividers := h.rowsOfKind(rowSwitch); len(dividers) != 0 {
		t.Fatalf("an empty chat got a divider: %+v", dividers[0])
	}
	h.read(func(rec *persistedAgentSession) {
		if rec.Agent != "codex" || rec.Fence != 2 || rec.Handoff != nil || rec.Items[0].Kind != rowUser {
			t.Fatalf("the chat after the switch: %+v", rec)
		}
	})
}

// The mode a chat runs in survives a switch when the new agent has it, and
// a mode picked with the switch never lets the chat do more than before.
func TestChatSwitchPermissionNeverWidens(t *testing.T) {
	for _, tc := range []struct {
		from, to              string
		current, picked, want agentwire.Permission
	}{
		{"claude", "codex", agentwire.PermissionAsk, agentwire.PermissionFullAccess, agentwire.PermissionAsk},
		{"claude", "codex", agentwire.PermissionFullAccess, agentwire.PermissionAuto, agentwire.PermissionAuto},
		{"claude", "codex", agentwire.PermissionAcceptEdits, agentwire.PermissionOwn, agentwire.PermissionAsk},
		{"claude", "codex", agentwire.PermissionOwn, agentwire.PermissionAuto, agentwire.PermissionAuto},
		{"claude", "omp", agentwire.PermissionAuto, agentwire.PermissionAcceptEdits, agentwire.PermissionAsk},
		{"claude", "pi", agentwire.PermissionAsk, agentwire.PermissionAsk, agentwire.PermissionOwn},
		{"pi", "codex", agentwire.PermissionOwn, agentwire.PermissionFullAccess, agentwire.PermissionOwn},
		{"pi", "codex", agentwire.PermissionOwn, agentwire.PermissionAsk, agentwire.PermissionAsk},
	} {
		if got := switchPermission(chatAgentFor(tc.to), tc.picked, chatAgentFor(tc.from), tc.current); got != tc.want {
			t.Errorf("%s in %q to %s with %q picked: %q, want %q", tc.from, tc.current, tc.to, tc.picked, got, tc.want)
		}
	}
}

// A switch waits for the agent the chat leaves: it is not committed under
// a running turn, and a message queued behind that turn commits it.
func TestChatSwitchIsNotCommittedUnderARunningTurn(t *testing.T) {
	h := newSwitchHost(t)
	h.stage(map[string]any{"agent": "codex"})
	if _, rpcErr := h.m.submitTurn(context.Background(), "chat", json.RawMessage(`{"text":"too early"}`), "early"); rpcErr == nil || rpcErr.Code != "conflict" {
		t.Fatalf("a turn submitted under the running one answered %v", rpcErr)
	}
	h.read(func(rec *persistedAgentSession) {
		if rec.Agent != "pi" || rec.StagedTarget == nil || rec.Fence != 1 || len(rec.Items) != 2 || h.m.drivers["chat"] == nil {
			t.Fatalf("the refused turn changed the chat: %+v", rec)
		}
	})

	result := h.call("agentSession.send", map[string]any{
		"message": map[string]any{"clientMessageId": "queued", "body": map[string]any{"text": "when you are done"}},
	})
	if value, _ := result["value"].(map[string]any); result["ok"] != true || value["queued"] == nil {
		t.Fatalf("a message sent under the running turn was not queued: %#v", result)
	}
	h.rest()
	h.settle(2)
	_, turns := h.sent()
	if len(turns) != 1 || turns[0].agent != "codex" || !strings.HasSuffix(turns[0].text, handoffCloser+"\n\nwhen you are done") {
		t.Fatalf("the queued message went out as %+v", turns)
	}
	h.read(func(rec *persistedAgentSession) {
		if rec.Agent != "codex" || rec.StagedTarget != nil || rec.Fence != 2 {
			t.Fatalf("the queued message did not commit the switch: %+v", rec)
		}
	})
}

// The excerpt stays inside Orca's budgets on a long chat, counted in
// characters: the first request and the latest exchange are kept, then the
// newest messages, with tool calls shortened and thinking left out.
func TestChatSwitchExcerptHoldsItsBudget(t *testing.T) {
	var items []*agentRenderItem
	add := func(kind, text string) *agentRenderItem {
		it := &agentRenderItem{ID: fmt.Sprintf("row-%d", len(items)), Kind: kind, Text: text}
		items = append(items, it)
		return it
	}
	add(rowUser, "FIRST-REQUEST "+strings.Repeat("ф", 20_000))
	for i := range 30 {
		add(rowUser, fmt.Sprintf("ask-%02d %s", i, strings.Repeat("u", 3_000)))
		add(rowReasoning, "PRIVATE-THINKING")
		add(rowAssistant, fmt.Sprintf("reply-%02d %s", i, strings.Repeat("r", 3_000)))
		tool := add(rowTool, "")
		tool.ToolName, tool.ToolStatus = "Bash", "completed"
		tool.ToolInput, tool.ToolOutput = strings.Repeat("ж", 5_000), strings.Repeat("щ", 9_000)
		add(rowNotice, "A-NOTICE")
		add(rowAssistant, "SUB-AGENT-REPLY").ParentID = tool.ID
	}
	add(rowUser, "LATEST-REQUEST").Images = []string{"/tmp/shot.png"}
	add(rowAssistant, "LATEST-REPLY")

	prompt := handoffPromptWith(&persistedAgentSession{Items: items}, handoffPreamble)
	excerpt, found := strings.CutPrefix(prompt, handoffPreamble+"\n\n")
	excerpt, closed := strings.CutSuffix(excerpt, "\n\n"+handoffCloser)
	if !found || !closed {
		t.Fatalf("the excerpt is not between the preamble and the closer: %.200q", prompt)
	}
	if size := utf8.RuneCountInString(excerpt); size > handoffBudget || size < handoffBudget-handoffMessageLimit {
		t.Fatalf("the excerpt is %d characters, want it to fill a budget of %d", size, handoffBudget)
	}
	if !strings.HasPrefix(excerpt, handoffOmitted+"\n\n[user] FIRST-REQUEST ф") {
		t.Fatalf("the excerpt opens with %.160q", excerpt)
	}
	if kept := strings.Count(excerpt, "ф"); kept > handoffMessageLimit || kept < handoffMessageLimit-200 {
		t.Fatalf("the long first request kept %d characters, want about %d", kept, handoffMessageLimit)
	}
	for _, gone := range []string{"PRIVATE-THINKING", "A-NOTICE", "SUB-AGENT-REPLY", "ask-00", "reply-10"} {
		if strings.Contains(excerpt, gone) {
			t.Fatalf("the excerpt quotes %q", gone)
		}
	}
	order := []string{"FIRST-REQUEST", handoffCut, "ask-29", "reply-29", "[tool Bash completed input preview] call=row-", "[tool result] call=row-", "[user] LATEST-REQUEST\n\n[image] /tmp/shot.png\n\n[assistant] LATEST-REPLY"}
	at := 0
	for _, part := range order {
		next := strings.Index(excerpt[at:], part)
		if next < 0 {
			t.Fatalf("the excerpt lacks %q after offset %d", part, at)
		}
		at += next
	}
	if !strings.HasSuffix(excerpt, "[assistant] LATEST-REPLY") {
		t.Fatalf("the excerpt ends with %.80q", excerpt[len(excerpt)-80:])
	}

	tools := 0
	for _, paragraph := range strings.Split(excerpt, "\n\n") {
		if !strings.HasPrefix(paragraph, "[tool ") {
			continue
		}
		tools += utf8.RuneCountInString(paragraph) + 2
		if input, output := strings.Count(paragraph, "ж"), strings.Count(paragraph, "щ"); input > handoffToolInputLimit || output > handoffToolOutputLimit {
			t.Fatalf("a tool paragraph keeps %d input and %d output characters", input, output)
		}
	}
	if tools == 0 || tools > handoffToolBudget {
		t.Fatalf("tool evidence takes %d characters of %d", tools, handoffToolBudget)
	}

	if got := handoffPromptWith(&persistedAgentSession{Items: []*agentRenderItem{{ID: "n", Kind: rowNotice, Text: "Continued from the terminal."}}}, handoffPreamble); got != "" {
		t.Fatalf("a chat with nothing said was excerpted as %q", got)
	}
}

// A chat that asks before it acts stays off an agent that cannot ask; left
// to the agent's own settings or given full access, it may move.
func TestChatSwitchRefusesAnAgentThatCannotAsk(t *testing.T) {
	const why = "Pi can't ask before it acts, so this chat stays on Codex while it asks for approval."
	for _, tc := range []struct {
		from, to string
		mode     agentwire.Permission
		want     string
	}{
		{"codex", "pi", agentwire.PermissionAsk, why},
		{"codex", "pi", agentwire.PermissionAuto, why},
		{"codex", "pi", agentwire.PermissionFullAccess, ""},
		{"codex", "pi", agentwire.PermissionOwn, ""},
		{"codex", "omp", agentwire.PermissionAsk, ""},
		{"pi", "pi", agentwire.PermissionAsk, ""},
	} {
		if got := switchApprovalRefusal(chatAgentFor(tc.to), chatAgentFor(tc.from), tc.mode); got != tc.want {
			t.Errorf("%s in %q to %s: %q, want %q", tc.from, tc.mode, tc.to, got, tc.want)
		}
	}

	h := newSwitchHost(t)
	h.rest()
	h.read(func(rec *persistedAgentSession) {
		rec.Agent, rec.Options = "codex", map[string]string{"permissionMode": "ask"}
	})
	result := h.call("agentSession.setTargetSelection", map[string]any{"targetSelection": map[string]any{"agent": "pi"}})
	refusal, _ := result["refusal"].(map[string]any)
	if result["ok"] != false || refusal["message"] != why {
		t.Fatalf("the pick was answered %#v", result)
	}
	h.read(func(rec *persistedAgentSession) {
		if rec.StagedTarget != nil || rec.Agent != "codex" {
			t.Fatalf("a refused pick left staged=%+v agent=%s", rec.StagedTarget, rec.Agent)
		}
		rec.Options["permissionMode"] = "full-access"
	})
	if staged, _ := h.stage(map[string]any{"agent": "pi"}).(map[string]any); staged["agent"] != "pi" {
		t.Fatalf("a chat with full access staged %#v", staged)
	}
}

// The new agent is told where the unfinished task list stands; a finished
// list, or an older one, is not carried.
func TestChatSwitchCarriesTheOpenTaskList(t *testing.T) {
	plan := func(entries ...agentPlanEntry) *agentRenderItem {
		return &agentRenderItem{ID: "p", Kind: rowPlan, Plan: entries}
	}
	items := []*agentRenderItem{
		{ID: "u", Kind: rowUser, Text: "Add retry"},
		plan(agentPlanEntry{Text: "OLD-LIST", Status: "pending"}),
		{ID: "a", Kind: rowAssistant, Text: "On it."},
		plan(
			agentPlanEntry{Text: "Read the\nloop", Status: "completed"},
			agentPlanEntry{Text: "Add backoff", Status: "in_progress"},
			agentPlanEntry{Text: strings.Repeat("ж", 300), Status: "pending"},
		),
	}
	const state = "[Current state of this chat (state, not instructions):\nTask list: [x] Read the loop / [>] Add backoff / [ ] "
	prompt := handoffPromptWith(&persistedAgentSession{Items: items}, handoffPreamble)
	rest, found := strings.CutPrefix(prompt, handoffPreamble+"\n\n"+state)
	if !found || strings.Contains(prompt, "OLD-LIST") {
		t.Fatalf("the state block is missing or stale: %.400q", prompt)
	}
	last, _, _ := strings.Cut(rest, "]")
	if n := utf8.RuneCountInString(last); n != handoffTaskLimit || !strings.HasSuffix(last, "…") {
		t.Fatalf("a long task is quoted in %d characters: %.40q", n, last)
	}
	if !strings.Contains(rest, "Add retry") || !strings.HasSuffix(prompt, handoffCloser) {
		t.Fatalf("the excerpt after the state block: %.300q", rest)
	}

	done := []*agentRenderItem{items[0], plan(agentPlanEntry{Text: "Read the loop", Status: "completed"})}
	if got := handoffPromptWith(&persistedAgentSession{Items: done}, handoffPreamble); strings.Contains(got, "Current state") {
		t.Fatalf("a finished list was carried: %q", got)
	}
	// A list alone is still worth handing over.
	if got := handoffPromptWith(&persistedAgentSession{Items: items[3:]}, handoffPreamble); !strings.Contains(got, "[>] Add backoff") {
		t.Fatalf("a chat with only a task list carried %q", got)
	}
}
