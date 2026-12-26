package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func mobileCall(t *testing.T, s *runtimeServer, method string, params any) map[string]any {
	t.Helper()
	mobile := &paired.Principal{DeviceID: "dev_phone_1", Scope: "mobile"}
	if rpcErr := authorizeCallerForMethod(mobile, method); rpcErr != nil {
		t.Fatalf("mobile forbidden on %s: %+v", method, rpcErr)
	}
	raw, _ := json.Marshal(params)
	ctx := withRPCPrincipal(context.Background(), mobile)
	var out any
	var rpcErr *orcarpc.RPCError
	var handled bool
	if strings.HasPrefix(method, "bots.") {
		out, rpcErr, handled = s.dispatchBotsDomain(ctx, localrpc.Request{Method: method, Params: raw})
	} else if strings.HasPrefix(method, "orchestration.") {
		out, rpcErr, handled = s.dispatchOrchestration(ctx, mobile, localrpc.Request{Method: method, Params: raw})
	}
	if !handled {
		out, rpcErr = s.dispatchLocal(ctx, localrpc.Request{Method: method, Params: raw})
	}
	if rpcErr != nil {
		t.Fatalf("%s failed: %+v", method, rpcErr)
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s decode: %v (%s)", method, err, string(b))
	}
	return m
}

func TestWorktreePSNeverEmitsPhantomTerminalForStructuredChatWorker(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	projDir := t.TempDir()
	rawAdd, _ := json.Marshal(map[string]any{"path": projDir, "kind": "folder"})
	if _, rpcErr := e.srv.catalog.repoAdd(ctx, rawAdd); rpcErr != nil {
		t.Fatalf("repoAdd: %+v", rpcErr)
	}
	wtOut, rpcErr := e.srv.catalog.worktreeList(ctx, nil)
	if rpcErr != nil {
		t.Fatalf("worktreeList: %+v", rpcErr)
	}
	var projectWT string
	for _, wt := range wtOut.(worktreeList).Worktrees {
		if wt.Path == projDir {
			projectWT = wt.ID
			break
		}
	}
	if projectWT == "" {
		t.Fatal("project worktree not found")
	}

	const workerSID = "sess_worker_cozy"
	const synthHandle = "term_0c2fb50373184766"
	e.m.mu.Lock()
	e.m.sessions[workerSID] = &persistedAgentSession{
		Schema:           sessionSchema,
		SessionID:        workerSID,
		WorktreeID:       projectWT,
		WorktreePath:     projDir,
		Agent:            "claude",
		Status:           "running",
		AwaitingTurnEnd:  true,
		TabClosed:        true,
		WorkerDispatchID: "ctx_w_cozy",
		UpdatedAt:        1700000000000,
	}
	e.m.mu.Unlock()

	e.srv.orchestration.mu.Lock()
	e.srv.orchestration.state.Workers = append(e.srv.orchestration.state.Workers, &orchWorker{
		ID:              "w_cozy",
		DispatchID:      "ctx_w_cozy",
		WorktreeID:      projectWT,
		Agent:           "claude",
		Prompt:          "Audit cozy-sort shaders\nCheck WebGL fallbacks",
		Status:          "running",
		TerminalHandle:  synthHandle,
		ChatLineage:     true,
		WorkerSessionID: workerSID,
		UpdatedAt:       1700000000000,
	})
	e.srv.orchestration.mu.Unlock()

	out, psErr := e.srv.dispatchLocal(ctx, localrpc.Request{Method: "worktree.ps", Params: json.RawMessage(`{}`)})
	if psErr != nil {
		t.Fatalf("worktree.ps: %+v", psErr)
	}
	b, _ := json.Marshal(out)
	var ps struct {
		Summaries []orcarpc.WorktreePSSummary `json:"worktrees"`
		Processes []orcarpc.WorktreeProcess   `json:"processes"`
	}
	if err := json.Unmarshal(b, &ps); err != nil {
		t.Fatal(err)
	}
	for _, proc := range ps.Processes {
		if proc.TerminalHandle == synthHandle || proc.ID == synthHandle {
			t.Fatalf("worktree.ps emitted phantom PTY process for structured chat worker: %+v", proc)
		}
	}
	foundWorkerSession := false
	for _, sum := range ps.Summaries {
		for _, ag := range sum.Agents {
			if ag.PaneKey == synthHandle || ag.Address == synthHandle {
				t.Fatalf("worktree.ps emitted phantom HasLivePty row for structured chat worker: %+v", ag)
			}
			if ag.OrcaSessionID == workerSID {
				foundWorkerSession = true
				if ag.HasLivePty || !ag.StructuredHostOwned {
					t.Fatalf("unexpected structured worker flags: %+v", ag)
				}
				if ag.ConversationName == "" {
					t.Fatalf("expected worker title fallback on structured worker row: %+v", ag)
				}
			}
		}
	}
	if !foundWorkerSession {
		t.Fatalf("structured worker session %s missing from worktree.ps summaries", workerSID)
	}
}

func TestMobilePartyOpenAndRevealNavigateAcrossBotsAndStructuredWorkers(t *testing.T) {
	e := newMailEnv(t)
	botsOut := e.mustCall(t, "bots.list", nil)["bots"].([]any)
	var betaWT string
	for _, raw := range botsOut {
		m := raw.(map[string]any)
		if m["id"] == e.beta {
			betaWT = "folder:" + strings.TrimPrefix(m["folderWorkspaceId"].(string), "folder:")
		}
	}
	if betaWT == "" {
		t.Fatal("missing beta folderWorkspaceId")
	}

	// 1. Mobile taps "Open chat" on Bot B's message inside Bot A's chat (by session mailbox or bot:Beta).
	for _, addr := range []string{"orca_session_id:" + e.betaHome, "bot:Beta"} {
		res := mobileCall(t, e.srv, "orchestration.partyOpen", map[string]any{"address": addr})
		loc, ok := res["location"].(map[string]any)
		if !ok || loc["kind"] != "chat" || loc["sessionId"] != e.betaHome || loc["worktreeId"] != betaWT {
			t.Fatalf("partyOpen(%q) = %#v, want chat at %s in %s", addr, res, e.betaHome, betaWT)
		}
	}

	// 2. Structured chat worker (`TabClosed: true`, synthetic `term_<hex>`): partyOpen resolves its chat session,
	//    and mobile `agentSession.reveal` returns `readable: true` so Mobile's Zod schema succeeds!
	const workerSID = "sess_worker_mob"
	const synthHandle = "term_056a4a3b8a804af5"
	e.m.mu.Lock()
	e.m.sessions[workerSID] = &persistedAgentSession{
		Schema:           sessionSchema,
		SessionID:        workerSID,
		WorktreeID:       betaWT,
		Agent:            "claude",
		TabClosed:        true,
		WorkerDispatchID: "ctx_mob_1",
	}
	e.m.mu.Unlock()
	e.srv.orchestration.mu.Lock()
	e.srv.orchestration.state.Workers = append(e.srv.orchestration.state.Workers, &orchWorker{
		ID:              "w_mob_1",
		DispatchID:      "ctx_mob_1",
		WorktreeID:      betaWT,
		Agent:           "claude",
		Status:          "running",
		TerminalHandle:  synthHandle,
		ChatLineage:     true,
		WorkerSessionID: workerSID,
	})
	e.srv.orchestration.mu.Unlock()

	for _, addr := range []string{synthHandle, "dispatch:ctx_mob_1"} {
		res := mobileCall(t, e.srv, "orchestration.partyLocation", map[string]any{"address": addr})
		loc, ok := res["location"].(map[string]any)
		if !ok || loc["kind"] != "chat" || loc["sessionId"] != workerSID || loc["worktreeId"] != betaWT {
			t.Fatalf("partyLocation(%q) = %#v, want chat %s", addr, res, workerSID)
		}
	}

	rev := mobileCall(t, e.srv, "agentSession.reveal", map[string]any{"sessionId": workerSID})
	if rev["ok"] != true || rev["readable"] != true || rev["sessionId"] != workerSID || rev["workspaceId"] != betaWT {
		t.Fatalf("agentSession.reveal missing readable:true for mobile: %#v", rev)
	}

	// 3. Dead terminal handle returns location: null, lost: "terminal" (never {"ok": true}).
	dead := mobileCall(t, e.srv, "orchestration.partyOpen", map[string]any{"address": "term_dead_handle"})
	if dead["location"] != nil || dead["lost"] != "terminal" {
		t.Fatalf("dead terminal partyOpen = %#v, want location:nil lost:terminal", dead)
	}
}

func TestMobileBotRequestOutcomeAndOwnerItemsWireParity(t *testing.T) {
	e := newMailEnv(t)

	// 1. In-flight bot request card on Mobile requires outcome: null and answer: null (not "" / undefined).
	sent, rpcErr := e.sendMail(t, map[string]any{
		"to":              "bot:Beta",
		"type":            "question",
		"subject":         "Status check",
		"body":            "Is deploy green?",
		"callerToolToken": "tt_alpha",
	})
	if rpcErr != nil {
		t.Fatalf("sendMail: %+v", rpcErr)
	}
	msgID := sent["message"].(map[string]any)["id"].(string)
	pending := mobileCall(t, e.srv, "bots.request.outcome", map[string]any{"messageId": msgID})
	if val, exists := pending["outcome"]; !exists || val != nil {
		t.Fatalf("pending outcome must be JSON null for Mobile Zod schema, got %#v", pending)
	}
	if val, exists := pending["answer"]; !exists || val != nil {
		t.Fatalf("pending answer must be JSON null for Mobile Zod schema, got %#v", pending)
	}

	// 2. Mobile bots.items.owner.list / show / plural status / plural snooze / bot-level opened.
	added := e.mustCall(t, "bots.items.add", map[string]any{
		"title":           "Polish mobile items",
		"description":     "Ensure **Zod** schemas pass",
		"doneMeans":       "Mobile list and detail open cleanly",
		"callerToolToken": "tt_alpha",
	})
	uid := itemOf(added)["uid"].(string)
	e.srv.orchestration.mu.Lock()
	e.srv.orchestration.state.Workers = append(e.srv.orchestration.state.Workers, &orchWorker{
		ID:              "w_item",
		DispatchID:      "ctx_item",
		Agent:           "claude",
		Prompt:          "Verify item schema",
		Status:          "running",
		ChatLineage:     true,
		WorkerSessionID: "sess_item_worker",
		CreatedAt:       1700000000000,
	})
	e.srv.orchestration.mu.Unlock()
	if err := e.srv.linkWorkerToItem(context.Background(), e.alpha, e.alphaHome, "1", "ctx_item"); err != nil {
		t.Fatal(err)
	}

	list := mobileCall(t, e.srv, "bots.items.owner.list", map[string]any{"botId": e.alpha, "summary": true})
	if _, ok := list["seenEventId"].(string); !ok {
		t.Fatalf("missing string seenEventId: %#v", list)
	}
	if _, ok := list["counts"].(map[string]any); !ok {
		t.Fatalf("missing counts map: %#v", list)
	}
	items := list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %#v", items)
	}
	row := items[0].(map[string]any)
	for _, required := range []string{"owner", "chat", "lastEventId", "othersLastEventId"} {
		if row[required] == nil {
			t.Fatalf("mobile BotItemSchema field %q missing: %#v", required, row)
		}
	}
	if _, exists := row["closeNote"]; !exists {
		t.Fatalf("closeNote must be present (nullable) on open items: %#v", row)
	}
	links := row["links"].([]any)
	if len(links) != 1 || links[0].(map[string]any)["state"] != "working" {
		t.Fatalf("expected enriched dispatch link with state=working: %#v", links)
	}

	// Plural snooze + plural status from Mobile.
	mobileCall(t, e.srv, "bots.items.owner.snooze", map[string]any{
		"items": []any{map[string]any{"item": uid, "othersLastEventId": row["othersLastEventId"]}},
		"until": 1900000000000,
	})
	mobileCall(t, e.srv, "bots.items.owner.status", map[string]any{
		"items":  []any{uid},
		"status": "done",
		"note":   "Verified on phone",
	})
	opened := mobileCall(t, e.srv, "bots.items.owner.opened", map[string]any{"botId": e.alpha})
	if opened["seenEventId"] == nil || opened["seenEventId"] == "0" {
		t.Fatalf("bot-level owner.opened did not advance seenEventId: %#v", opened)
	}

	// Closed items remain visible in owner.list, and owner.show includes top-level BotItemEventSchema events.
	afterClose := mobileCall(t, e.srv, "bots.items.owner.list", map[string]any{"botId": e.alpha})
	if len(afterClose["items"].([]any)) != 1 {
		t.Fatalf("closed item missing from owner.list: %#v", afterClose)
	}
	shown := mobileCall(t, e.srv, "bots.items.owner.show", map[string]any{"item": uid, "newest": true})
	topEvents, ok := shown["events"].([]any)
	if !ok || len(topEvents) == 0 {
		t.Fatalf("owner.show missing top-level events array for mobile: %#v", shown)
	}
	firstEv := topEvents[0].(map[string]any)
	if firstEv["kind"] != "made" {
		t.Fatalf("expected created mapped to 'made' in mobile events, got %#v", firstEv)
	}
	if _, isStr := firstEv["id"].(string); !isStr {
		t.Fatalf("expected string event id in mobile events, got %#v", firstEv)
	}
}
