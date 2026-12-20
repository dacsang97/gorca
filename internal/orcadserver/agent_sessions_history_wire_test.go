package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

// The paired Orca Mobile app reduces an `agentSession.subscribe` snapshot and
// every `agentSession.history` answer through its journal reducer, which
// dereferences `page.window.nextCursor`, `page.epoch` and `item.body.kind`.
// A page missing those fields crashes the phone with
// `TypeError: undefined is not an object (evaluating 't.window.nextCursor')`.

func newAgentSessionHistoryWireTestManager(t *testing.T) (*agentSessionManager, *persistedAgentSession) {
	t.Helper()
	m := newAgentSessionManager(&runtimeServer{root: t.TempDir()})
	rec := &persistedAgentSession{
		SessionID: "chat", WorktreeID: "wt", Agent: "claude", Status: "idle",
		Fence: 3, Epoch: "ep_1", Sequence: 9, UpdatedAt: 1234,
		PendingPrompts: map[string]*pendingPromptState{},
	}
	for i := 0; i < 78; i++ {
		rec.Items = append(rec.Items, &agentRenderItem{
			ID: fmt.Sprintf("row_%02d", i), Kind: rowAssistant, Text: fmt.Sprintf("line %d", i),
		})
	}
	rec.Items = append(rec.Items,
		&agentRenderItem{
			ID: "question_open", Kind: rowQuestion, Title: "Deploy target?", Revision: 1,
			Asks: []agentPromptQuestion{{
				ID: "q1", Header: "Target", Text: "Deploy target?",
				Options: []agentPromptOption{{ID: "win", Label: "win", Description: "Prod"}},
			}},
		},
		&agentRenderItem{
			ID: "approval_done", Kind: rowApproval, Title: "Approve tool: Bash", ToolName: "Bash",
			Choices: []agentPromptOption{{ID: "allow", Label: "Allow", Intent: "allow_once"}}, Resolution: "allow",
		},
		&agentRenderItem{
			ID: "tool_done", Kind: rowTool, ToolName: "Bash", ToolStatus: "completed",
			ToolInput: `{"command":"ls"}`, ToolOutput: "file list",
		},
		&agentRenderItem{
			ID: "tool_run", Kind: rowTool, ToolName: "Bash", ToolStatus: "running",
			ToolInput: `{"command":"ls"}`,
		},
		&agentRenderItem{ID: "think_1", Kind: rowReasoning, Text: "hmm"},
	)
	rec.PendingPrompts["question_open"] = &pendingPromptState{ItemID: "question_open", Kind: "question", Revision: 1}
	m.sessions[rec.SessionID] = rec
	return m, rec
}

func agentSessionHistoryPageOf(t *testing.T, m *agentSessionManager, params string) map[string]any {
	t.Helper()
	req := localrpc.Request{Method: "agentSession.history", Params: json.RawMessage(params)}
	result, rpcErr, handled := m.dispatch(context.Background(), nil, req)
	if !handled || rpcErr != nil {
		t.Fatalf("agentSession.history %s: handled=%t err=%v", params, handled, rpcErr)
	}
	out, _ := result.(map[string]any)
	if out == nil || out["ok"] != true {
		t.Fatalf("agentSession.history %s did not answer ok: %#v", params, result)
	}
	page, _ := out["page"].(map[string]any)
	if page == nil {
		t.Fatalf("agentSession.history %s missing page: %#v", params, result)
	}
	return page
}

// A cursor travels either as the in-memory struct or as the decoded map; both
// must name an epoch and a sequence for the phone's dereference to survive.
func agentSessionCursorOf(t *testing.T, raw any) map[string]any {
	t.Helper()
	cursor, _ := raw.(map[string]any)
	if cursor != nil {
		_, ok := cursor["epoch"].(string)
		if !ok {
			t.Fatalf("cursor epoch missing: %#v", cursor)
		}
		_, ok = cursor["sequence"].(int)
		if !ok {
			t.Fatalf("cursor sequence missing: %#v", cursor)
		}
		return cursor
	}
	cursor2, ok := raw.(journalCursor)
	if !ok {
		t.Fatalf("cursor is a wire cursor: %#v", raw)
	}
	if cursor2.Epoch == "" {
		t.Fatalf("cursor epoch missing: %#v", cursor2)
	}
	return map[string]any{"epoch": cursor2.Epoch, "sequence": cursor2.Sequence}
}

func agentSessionCursorSequence(t *testing.T, raw any) int {
	t.Helper()
	sequence, _ := agentSessionCursorOf(t, raw)["sequence"].(int)
	return sequence
}

// Assert every field the phone's reducer and projection dereference.
func assertAgentSessionHistoryPageContract(t *testing.T, page map[string]any, wantDirection string, wantItems int) {
	t.Helper()
	if page["sessionId"] != "chat" {
		t.Fatalf("page sessionId: %#v", page["sessionId"])
	}
	if _, ok := page["epoch"].(string); !ok {
		t.Fatalf("page epoch missing: %#v", page["epoch"])
	}
	if page["direction"] != wantDirection {
		t.Fatalf("page direction: %#v want %q", page["direction"], wantDirection)
	}
	if page["hasOlder"] == nil || page["hasNewer"] == nil {
		t.Fatalf("page hasOlder/hasNewer missing: %#v", page)
	}
	if _, ok := page["removedItemIds"].([]string); !ok {
		t.Fatalf("page removedItemIds missing: %#v", page["removedItemIds"])
	}
	if _, ok := page["submissions"].([]any); !ok {
		t.Fatalf("page submissions missing: %#v", page["submissions"])
	}
	agentSessionCursorOf(t, page["liveCursor"])
	window, _ := page["window"].(map[string]any)
	if window == nil {
		t.Fatalf("page window missing: %#v", page)
	}
	agentSessionCursorOf(t, window["nextCursor"])
	items, _ := page["items"].([]any)
	if len(items) != wantItems {
		t.Fatalf("page items: got %d want %d", len(items), wantItems)
	}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if item == nil {
			t.Fatalf("page item is not a map: %#v", raw)
		}
		if _, ok := item["itemId"].(string); !ok {
			t.Fatalf("item itemId missing: %#v", item)
		}
		if _, ok := item["sequence"].(int); !ok {
			t.Fatalf("item sequence missing: %#v", item)
		}
		if _, ok := item["revision"].(int); !ok {
			t.Fatalf("item revision missing: %#v", item)
		}
		if _, ok := item["observedAt"].(int64); !ok {
			t.Fatalf("item observedAt missing: %#v", item)
		}
		body, _ := item["body"].(map[string]any)
		if body == nil {
			t.Fatalf("item body missing: %#v", item)
		}
		if _, ok := body["kind"].(string); !ok {
			t.Fatalf("item body kind missing: %#v", item)
		}
	}
}

// The phone reads this page as JSON, so verify the dereference survives the wire.
func assertAgentSessionHistoryPageWire(t *testing.T, page map[string]any) {
	t.Helper()
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	err = json.Unmarshal(raw, &decoded)
	if err != nil {
		t.Fatalf("page is not valid wire JSON: %v", err)
	}
	if decoded["epoch"] != "ep_1" {
		t.Fatalf("wire page epoch: %#v", decoded["epoch"])
	}
	window, _ := decoded["window"].(map[string]any)
	if window == nil || window["nextCursor"] == nil {
		t.Fatalf("wire page window.nextCursor missing: %#v", decoded["window"])
	}
	items, _ := decoded["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("wire page carries no items")
	}
	item, _ := items[0].(map[string]any)
	body, _ := item["body"].(map[string]any)
	if body == nil || body["kind"] == nil {
		t.Fatalf("wire item body missing: %#v", items[0])
	}
}

// The newest-row window starts at `wantItemID` and names it as the next cursor.
func assertAgentSessionTailWindow(t *testing.T, page map[string]any, wantItemID string, wantSequence int) {
	t.Helper()
	items, _ := page["items"].([]any)
	first, _ := items[0].(map[string]any)
	if first == nil || first["itemId"] != wantItemID || first["sequence"] != wantSequence {
		t.Fatalf("tail window does not start at %s: %#v", wantItemID, first)
	}
	window, _ := page["window"].(map[string]any)
	if got := agentSessionCursorSequence(t, window["oldest"]); got != wantSequence {
		t.Fatalf("window.oldest: %#v", window["oldest"])
	}
	if got := agentSessionCursorSequence(t, window["nextCursor"]); got != wantSequence {
		t.Fatalf("window.nextCursor: %#v", window["nextCursor"])
	}
}

func agentSessionBodyOf(t *testing.T, page map[string]any, itemID string) map[string]any {
	t.Helper()
	items, _ := page["items"].([]any)
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if item != nil && item["itemId"] == itemID {
			body, _ := item["body"].(map[string]any)
			if body == nil {
				t.Fatalf("%s has no body: %#v", itemID, item)
			}
			return body
		}
	}
	t.Fatalf("item %s not on page", itemID)
	return nil
}

func TestAgentSessionHistoryPageWireContract(t *testing.T) {
	m, rec := newAgentSessionHistoryWireTestManager(t)

	// An explicit history read without a limit carries the default window.
	page := agentSessionHistoryPageOf(t, m, `{"sessionId":"chat"}`)
	assertAgentSessionHistoryPageContract(t, page, "tail", journalHistoryDefaultLimit)
	assertAgentSessionTailWindow(t, page, "row_43", 44)
	window, _ := page["window"].(map[string]any)
	if got := agentSessionCursorSequence(t, window["newest"]); got != len(rec.Items) {
		t.Fatalf("window.newest: %#v", window["newest"])
	}
	if page["hasOlder"] != true || page["hasNewer"] != false {
		t.Fatalf("tail window flags: %#v", page)
	}
	assertAgentSessionHistoryPageWire(t, page)

	// An explicit limit bounds the same tail window.
	bounded := agentSessionHistoryPageOf(t, m, `{"sessionId":"chat","direction":"tail","limit":10}`)
	assertAgentSessionHistoryPageContract(t, bounded, "tail", 10)
	assertAgentSessionTailWindow(t, bounded, "row_73", 74)
}

func TestAgentSessionHistoryPageWireBodies(t *testing.T) {
	m, _ := newAgentSessionHistoryWireTestManager(t)
	page := agentSessionHistoryPageOf(t, m, `{"sessionId":"chat","limit":200}`)

	assistant := agentSessionBodyOf(t, page, "row_08")
	if assistant["kind"] != "message" || assistant["role"] != "assistant" {
		t.Fatalf("assistant body: %#v", assistant)
	}
	blocks, _ := assistant["blocks"].([]any)
	if len(blocks) != 1 {
		t.Fatalf("assistant blocks: %#v", assistant)
	}
	block, _ := blocks[0].(map[string]any)
	if block["type"] != "text" || block["text"] != "line 8" {
		t.Fatalf("assistant text block: %#v", block)
	}

	reasoning := agentSessionBodyOf(t, page, "think_1")
	if reasoning["kind"] != "message" || reasoning["role"] != "reasoning" {
		t.Fatalf("reasoning body: %#v", reasoning)
	}

	question := agentSessionBodyOf(t, page, "question_open")
	if question["kind"] != "question" || question["question"] != "Deploy target?" {
		t.Fatalf("question body: %#v", question)
	}
	resolution, _ := question["resolution"].(map[string]any)
	if resolution["state"] != "pending" || resolution["selectedOptionId"] != nil {
		t.Fatalf("question resolution: %#v", resolution)
	}
	questions, _ := question["questions"].([]any)
	if len(questions) != 1 {
		t.Fatalf("question questions: %#v", question)
	}
	entry, _ := questions[0].(map[string]any)
	if entry["question"] != "Deploy target?" || entry["header"] != "Target" || entry["multiSelect"] != false {
		t.Fatalf("question entry: %#v", entry)
	}
	entryOptions, _ := entry["options"].([]any)
	if len(entryOptions) != 1 {
		t.Fatalf("question entry options: %#v", entry)
	}
	entryOption, _ := entryOptions[0].(map[string]any)
	if entryOption["id"] != "win" || entryOption["label"] != "win" || entryOption["description"] != "Prod" {
		t.Fatalf("question entry option: %#v", entryOption)
	}

	approval := agentSessionBodyOf(t, page, "approval_done")
	if approval["kind"] != "approval" || approval["title"] != "Approve tool: Bash" || approval["toolName"] != "Bash" {
		t.Fatalf("approval body: %#v", approval)
	}
	if _, ok := approval["detail"]; !ok {
		t.Fatalf("approval detail missing: %#v", approval)
	}
	approvalResolution, _ := approval["resolution"].(map[string]any)
	if approvalResolution["state"] != "resolved" || approvalResolution["selectedOptionId"] != "allow" {
		t.Fatalf("approval resolution: %#v", approvalResolution)
	}

	toolDone := agentSessionBodyOf(t, page, "tool_done")
	if toolDone["kind"] != "tool-call" || toolDone["name"] != "Bash" || toolDone["state"] != "completed" {
		t.Fatalf("tool body: %#v", toolDone)
	}
	input, _ := toolDone["input"].(map[string]any)
	if input["command"] != "ls" {
		t.Fatalf("tool input: %#v", toolDone["input"])
	}
	output, _ := toolDone["output"].(map[string]any)
	if output["head"] != "file list" || output["truncated"] != false || output["byteLength"] != len("file list") {
		t.Fatalf("tool output: %#v", output)
	}
	digest, _ := output["digest"].(string)
	if len(digest) != 64 || strings.Contains(digest, " ") {
		t.Fatalf("tool output digest: %#v", output["digest"])
	}

	toolRun := agentSessionBodyOf(t, page, "tool_run")
	if toolRun["state"] != "running" || toolRun["output"] != nil {
		t.Fatalf("running tool body: %#v", toolRun)
	}
	input, _ = toolRun["input"].(map[string]any)
	if input["command"] != "ls" {
		t.Fatalf("running tool input: %#v", toolRun["input"])
	}
}

func TestAgentSessionHistoryPageWireBeforePaging(t *testing.T) {
	m, _ := newAgentSessionHistoryWireTestManager(t)

	// The snapshot loaded the newest 75 rows (sequences 9..83), so the phone's
	// first `before` read pages the remaining sequences 1..8.
	page := agentSessionHistoryPageOf(t, m, `{"sessionId":"chat","direction":"before","cursor":{"epoch":"ep_1","sequence":9},"limit":200}`)
	assertAgentSessionHistoryPageContract(t, page, "before", 8)
	items, _ := page["items"].([]any)
	oldest, _ := items[0].(map[string]any)
	if oldest["itemId"] != "row_00" || oldest["sequence"] != 1 {
		t.Fatalf("before page does not start at the oldest row: %#v", oldest)
	}
	if page["hasOlder"] != false || page["hasNewer"] != true {
		t.Fatalf("full-history before page flags: %#v", page)
	}

	// A bounded `before` read keeps the window within the requested limit and
	// names the next continuation cursor, exactly like the Orca journal.
	bounded := agentSessionHistoryPageOf(t, m, `{"sessionId":"chat","direction":"before","cursor":{"epoch":"ep_1","sequence":5},"limit":2}`)
	assertAgentSessionHistoryPageContract(t, bounded, "before", 2)
	window, _ := bounded["window"].(map[string]any)
	if got := agentSessionCursorSequence(t, window["nextCursor"]); got != 3 {
		t.Fatalf("bounded before nextCursor: %#v", window["nextCursor"])
	}
	if bounded["hasOlder"] != true || bounded["hasNewer"] != true {
		t.Fatalf("bounded before flags: %#v", bounded)
	}

	// An empty `before` page keeps the request cursor, so paging ends cleanly.
	empty := agentSessionHistoryPageOf(t, m, `{"sessionId":"chat","direction":"before","cursor":{"epoch":"ep_1","sequence":1},"limit":40}`)
	assertAgentSessionHistoryPageContract(t, empty, "before", 0)
	window, _ = empty["window"].(map[string]any)
	if got := agentSessionCursorSequence(t, window["nextCursor"]); got != 1 {
		t.Fatalf("empty before nextCursor: %#v", window["nextCursor"])
	}
}

func TestAgentSessionHistoryPageWireAfterPaging(t *testing.T) {
	m, _ := newAgentSessionHistoryWireTestManager(t)
	page := agentSessionHistoryPageOf(t, m, `{"sessionId":"chat","direction":"after","cursor":{"epoch":"ep_1","sequence":80},"limit":10}`)
	assertAgentSessionHistoryPageContract(t, page, "after", 3)
	items, _ := page["items"].([]any)
	first, _ := items[0].(map[string]any)
	if first["sequence"] != 81 {
		t.Fatalf("after window does not start past the cursor: %#v", first)
	}
	if page["hasNewer"] != false {
		t.Fatalf("after window flags: %#v", page)
	}
}

func TestAgentSessionHistoryPageWireEpochReset(t *testing.T) {
	m, _ := newAgentSessionHistoryWireTestManager(t)
	req := localrpc.Request{
		Method: "agentSession.history",
		Params: json.RawMessage(`{"sessionId":"chat","direction":"before","cursor":{"epoch":"ep_old","sequence":5}}`),
	}
	result, rpcErr, handled := m.dispatch(context.Background(), nil, req)
	if !handled || rpcErr != nil {
		t.Fatalf("epoch mismatch: handled=%t err=%v", handled, rpcErr)
	}
	out, _ := result.(map[string]any)
	if out["ok"] != false || out["reset"] != "epoch_changed" {
		t.Fatalf("epoch mismatch did not answer Orca's reset shape: %#v", out)
	}
	page, _ := out["page"].(map[string]any)
	assertAgentSessionHistoryPageContract(t, page, "tail", journalHistoryInitialLimit)
}

func TestAgentSessionSubscribeSnapshotEventWire(t *testing.T) {
	m, rec := newAgentSessionHistoryWireTestManager(t)
	snap := m.snapshotEventLocked(rec)

	if snap["type"] != "snapshot" || snap["sessionId"] != "chat" || snap["fence"] != 3 {
		t.Fatalf("snapshot event envelope: %#v", snap["type"])
	}
	page, _ := snap["page"].(map[string]any)
	if page == nil {
		t.Fatalf("snapshot page missing: %#v", snap)
	}
	// Chat open carries the newest rows only; older rows page in on scroll.
	assertAgentSessionHistoryPageContract(t, page, "tail", journalHistoryInitialLimit)
	assertAgentSessionTailWindow(t, page, "row_08", 9)
	window, _ := page["window"].(map[string]any)
	if got := agentSessionCursorSequence(t, window["newest"]); got != len(rec.Items) {
		t.Fatalf("window.newest: %#v", window["newest"])
	}
	if page["hasOlder"] != true {
		t.Fatalf("snapshot page claims no older history: %#v", page)
	}
	assertAgentSessionHistoryPageWire(t, page)
}

func TestHistoryReportsOnlyActionablePromptsAcrossPages(t *testing.T) {
	m, rec := newAgentSessionHistoryWireTestManager(t)
	rec.AwaitingTurnEnd = true
	page := agentSessionHistoryPageOf(t, m, `{"sessionId":"chat","limit":1}`)
	if fmt.Sprint(page["actionablePromptIds"]) != "[question_open]" {
		t.Fatalf("pending IDs: %v", page["actionablePromptIds"])
	}
	rec.AwaitingTurnEnd = false
	page = agentSessionHistoryPageOf(t, m, `{"sessionId":"chat"}`)
	if fmt.Sprint(page["actionablePromptIds"]) != "[]" {
		t.Fatalf("stale IDs: %v", page["actionablePromptIds"])
	}
}
