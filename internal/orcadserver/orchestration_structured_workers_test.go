package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func addRepoToServer(t *testing.T, s *runtimeServer, repoDir string) (orcarpc.RepoInfo, orcarpc.WorktreeInfo) {
	t.Helper()
	out, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{
		ID:     "add-repo",
		Method: "repo.add",
		Params: mustJSON(map[string]any{"path": repoDir}),
	})
	if rpcErr != nil {
		t.Fatalf("repo.add: %+v", rpcErr)
	}
	repo := out.(map[string]any)["repo"].(orcarpc.RepoInfo)
	wtOut, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{
		ID:     "list-wt",
		Method: "worktree.list",
		Params: mustJSON(map[string]any{"repo": "id:" + repo.ID}),
	})
	if rpcErr != nil {
		t.Fatalf("worktree.list: %+v", rpcErr)
	}
	wts := wtOut.(worktreeList).Worktrees
	if len(wts) == 0 {
		t.Fatal("expected main worktree after repo.add")
	}
	return repo, wts[0]
}

// A worker whose agent could not start leaves no chat behind, and its Task starts again by --task
// alone, as the orchestration guide tells a coordinator to.
func TestFailedBotWorkerStartLeavesNoChatAndItsTaskStartsAgain(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	repoDir := filepath.Join(t.TempDir(), "project")
	initTestGitRepo(t, repoDir)
	_, wt := addRepoToServer(t, e.srv, repoDir)

	saved := func() (names []string) {
		entries, err := os.ReadDir(e.m.dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return names
	}
	before := saved()
	e.m.relayTurnForTest = func(string, agentwire.Options, agentwire.Turn) error { return errors.New("no such agent") }
	params := map[string]any{"callerToolToken": "tt_alpha", "worktree": "id:" + wt.ID, "agent": "claude", "spec": "Sort the level packages"}
	if _, rpcErr := e.srv.orchestrationWorkerStart(t.Context(), mustJSON(params)); rpcErr == nil || !strings.Contains(rpcErr.Message, "no such agent") {
		t.Fatalf("start with a broken agent: %+v", rpcErr)
	}
	if after := saved(); !slices.Equal(before, after) {
		t.Fatalf("the failed start left a chat: %v, had %v", after, before)
	}

	h := e.srv.orchestration
	h.mu.Lock()
	task := *h.state.Tasks[len(h.state.Tasks)-1]
	h.mu.Unlock()
	if task.Status != "failed" {
		t.Fatalf("task after the failed start: %+v", task)
	}
	var prompt string
	e.m.relayTurnForTest = func(_ string, _ agentwire.Options, turn agentwire.Turn) error {
		prompt = turn.Text
		return nil
	}
	delete(params, "spec")
	params["task"] = task.ID
	out, rpcErr := e.srv.orchestrationWorkerStart(t.Context(), mustJSON(params))
	if rpcErr != nil {
		t.Fatalf("start by --task: %+v", rpcErr)
	}
	if got := out.(map[string]any)["taskId"]; got != task.ID || !strings.Contains(prompt, "Sort the level packages") {
		t.Fatalf("restarted task %v with prompt %q", got, prompt)
	}
	params["task"] = "task_missing"
	if _, rpcErr := e.srv.orchestrationWorkerStart(t.Context(), mustJSON(params)); rpcErr == nil || rpcErr.Code != "not_found" {
		t.Fatalf("start of an unknown task: %+v", rpcErr)
	}
}

// TestBotWorkerStartStructuredChatOrcaParity verifies 1:1 Orca behavior for bot-spawned workers:
//  1. Workers started from a Bot chat launch as background structured chat sessions (`TabClosed: true`,
//     zero tabs popped open in the project workspace!), bound to a minted `term_<handle>`.
//  2. Model/effort do NOT inherit from the parent Bot; they seed from `Settings -> Agents`
//     (`agentLaunchChoices`) or explicit `--model`/`--effort`, while `permissionMode` inherits same-agent
//     mode and clamps cross-agent mode so it never exceeds the parent Bot's access rank.
//  3. Full worker mail lifecycle: `orchestration ask`, `orchestration reply`, `worker_done`, and
//     follow-up `orchestration send --to dispatch:<id>` reopening the saved worker chat session.
//  4. `--retry-of` inherits the prior worker's `agent`, `model`, `effort`, `worktree`, and `chatLineage`.
func TestBotWorkerStartStructuredChatOrcaParity(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })

	repoDir := filepath.Join(t.TempDir(), "cozy-project")
	initTestGitRepo(t, repoDir)
	_, mainWT := addRepoToServer(t, e.srv, repoDir)

	// Configure Settings -> Agents:
	// - Global permission default: "auto", omp override: "full-access", codex override: "full-access"
	// - agentLaunchChoices: omp -> openai/gpt-6.3-codex (medium), claude -> claude-sonnet-5-6 (high)
	_, err := e.srv.catalog.currentStore().MutateDomains(t.Context(), []string{"settings"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		settings := map[string]any{}
		if len(cur["settings"]) > 0 {
			_ = json.Unmarshal(cur["settings"], &settings)
		}
		settings["agentPermissionDefault"] = "auto"
		settings["agentPermissionOverrides"] = map[string]any{
			"omp":   "full-access",
			"codex": "full-access",
		}
		settings["agentLaunchChoices"] = map[string]any{
			"omp": map[string]any{
				"model":   "openai/gpt-6.3-codex",
				"options": map[string]any{"effort": "medium"},
			},
			"claude": map[string]any{
				"model":   "claude-sonnet-5-6",
				"options": map[string]any{"effort": "high"},
			},
		}
		b, mErr := json.Marshal(settings)
		return map[string]json.RawMessage{"settings": b}, mErr
	})
	if err != nil {
		t.Fatalf("mutate settings: %v", err)
	}

	// Pin parent Bot Alpha to `claude` + `claude-opus-5-6` + `"accept-edits"`.
	phone := &paired.Principal{Scope: "mobile"}
	if _, rpcErr := e.callAs(t, phone, "bots.update", map[string]any{
		"botId": e.alpha,
		"updates": map[string]any{
			"agent":          "claude",
			"permissionMode": "accept-edits",
			"launch": map[string]any{
				"model":   "claude-opus-5-6",
				"options": map[string]any{"effort": "max"},
			},
		},
	}); rpcErr != nil {
		t.Fatalf("bots.update: %+v", rpcErr)
	}

	// 1. Alpha starts a same-agent (`claude`) worker WITHOUT passing `--model`:
	//    - Must launch as structured chat (`mode == "structured"`), NOT terminal tab!
	//    - Must seed model/effort from `Settings -> Agents` (`claude-sonnet-5-6` / `high`), NOT Alpha's `claude-opus-5-6`!
	//    - Must inherit Alpha's `acceptEdits` permission mode!
	startRaw, rpcErr := e.srv.orchestrationWorkerStart(t.Context(), mustJSON(map[string]any{
		"callerToolToken": "tt_alpha",
		"worktree":        "id:" + mainWT.ID,
		"agent":           "claude",
		"spec":            "Audit Cozy Sort animation curves and report findings.",
	}))
	if rpcErr != nil {
		t.Fatalf("orchestrationWorkerStart: %+v", rpcErr)
	}
	receipt := startRaw.(map[string]any)
	if receipt["mode"] != "structured" {
		t.Fatalf("expected structured mode for bot-spawned worker, got %+v", receipt)
	}
	dispatchID := receipt["dispatchId"].(string)
	workerSid := receipt["sessionId"].(string)
	workerTerm := receipt["terminal"].(string)
	if !strings.HasPrefix(workerSid, "sess_") || !strings.HasPrefix(workerTerm, "term_") {
		t.Fatalf("expected sess_* and term_* handles, got sid=%q term=%q", workerSid, workerTerm)
	}

	// Verify ZERO tabs popped open in the project workspace (`session.tabs.list`)!
	tabsOut, rpcErr := e.srv.dispatch(t.Context(), nil, localrpc.Request{
		ID:     "tabs-list",
		Method: "session.tabs.list",
		Params: mustJSON(map[string]any{"worktree": "id:" + mainWT.ID}),
	})
	if rpcErr != nil {
		t.Fatalf("session.tabs.list: %+v", rpcErr)
	}
	if tabs := tabsOut.(orcarpc.SessionTabsSnapshot).Tabs; len(tabs) != 0 {
		t.Fatalf("expected 0 visible workspace tabs opened by background bot worker, got %+v", tabs)
	}

	workerRec := e.session(workerSid)
	if !workerRec.TabClosed {
		t.Fatal("expected worker session TabClosed=true (at-rest)")
	}
	if workerRec.Options["model"] != "claude-sonnet-5-6" || workerRec.Options["effort"] != "high" {
		t.Fatalf("expected worker model/effort from Settings -> Agents (claude-sonnet-5-6 / high), NOT parent bot's opus, got %+v", workerRec.Options)
	}
	if workerRec.Options["permissionMode"] != "acceptEdits" {
		t.Fatalf("expected same-agent worker to inherit parent bot's acceptEdits permissionMode, got %q", workerRec.Options["permissionMode"])
	}
	if len(workerRec.Items) == 0 || workerRec.Items[0].From == nil || workerRec.Items[0].From.Orchestration == nil ||
		workerRec.Items[0].From.Orchestration.Message != "task" {
		t.Fatalf("expected Turn 1 user item to carry task orchestration provenance, got %+v", workerRec.Items)
	}

	// 2. Cross-agent permission clamping: Alpha (`accept-edits`, rank 2) starts a `codex` worker
	//    while Settings -> Agents has `codex: "full-access"` (rank 4).
	//    `codex` offers `ask` (1), `auto` (3), `full-access` (4) -> must clamp down to `"default"` (rank 1 <= 2)!
	crossRaw, rpcErr := e.srv.orchestrationWorkerStart(t.Context(), mustJSON(map[string]any{
		"callerToolToken": "tt_alpha",
		"worktree":        "id:" + mainWT.ID,
		"agent":           "codex",
		"model":           "gpt-6.3-codex",
		"effort":          "xhigh",
		"spec":            "Cross-agent clamped worker check.",
	}))
	if rpcErr != nil {
		t.Fatalf("cross-agent workerStart: %+v", rpcErr)
	}
	crossSid := crossRaw.(map[string]any)["sessionId"].(string)
	crossRec := e.session(crossSid)
	if crossRec.Options["permissionMode"] != "default" {
		t.Fatalf("expected cross-agent codex worker clamped to default (<= accept-edits rank), got %q", crossRec.Options["permissionMode"])
	}
	if crossRec.Options["model"] != "gpt-6.3-codex" || crossRec.Options["effort"] != "xhigh" {
		t.Fatalf("expected explicit --model and --effort applied, got %+v", crossRec.Options)
	}

	// 3. Worker asks a question (`orchestration.ask`) using its own session tool token,
	//    Alpha replies (`orchestration.reply`), worker finishes (`worker_done`), and Alpha sends
	//    a follow-up (`orchestration.send --to dispatch:<id>`) that reopens the same worker chat!
	workerTok := workerRec.ToolToken
	if workerTok == "" {
		t.Fatal("expected structured worker session to have a tool token")
	}
	askOut, rpcErr := e.srv.orchestrationSend(t.Context(), "orchestration.ask", mustJSON(map[string]any{
		"callerToolToken": workerTok,
		"question":        "Should CozyCat spring damping be 0.82 or 0.88?",
	}))
	if rpcErr != nil {
		t.Fatalf("worker orchestration.ask: %+v", rpcErr)
	}
	askMsgID := askOut.(map[string]any)["messageId"].(string)

	// Simulate worker Turn 1 completing after calling `orchestration ask` (deliberate rest: NO spurious turn-stop escalation!).
	e.claude(workerSid, claudeInit, claudeResult("Asked coordinator and waiting.", "w1"))
	time.Sleep(chatWorkerStopQuietDelay + 80*time.Millisecond)
	e.srv.orchestration.mu.Lock()
	for _, m := range e.srv.orchestration.state.Messages {
		if m.DispatchID == dispatchID && m.Type == "escalation" {
			e.srv.orchestration.mu.Unlock()
			t.Fatalf("unexpected turn-stop escalation while worker awaits answer to question: %+v", m)
		}
	}
	e.srv.orchestration.mu.Unlock()

	// Alpha replies to the worker's question -> wakes workerSid as Turn 2!
	replyOut, rpcErr := e.srv.orchestrationSend(t.Context(), "orchestration.reply", mustJSON(map[string]any{
		"callerToolToken": "tt_alpha",
		"id":              askMsgID,
		"body":            "Use 0.85 damping across all CozyCat cards.",
	}))
	if rpcErr != nil {
		t.Fatalf("alpha orchestration.reply to worker: %+v", rpcErr)
	}
	if replyOut.(map[string]any)["delivery"] != "woke" {
		t.Fatalf("expected reply to wake structured worker session, got %+v", replyOut)
	}
	if len(e.sendsTo(workerSid)) != 2 {
		t.Fatalf("expected worker to receive Turn 2 on coordinator reply, got %d turns", len(e.sendsTo(workerSid)))
	}

	// Worker sends `worker_done`!
	workerTok = e.session(workerSid).ToolToken
	_, rpcErr = e.srv.orchestrationSend(t.Context(), "orchestration.send", mustJSON(map[string]any{
		"callerToolToken": workerTok,
		"type":            "worker_done",
		"dispatchId":      dispatchID,
		"outcome":         "succeeded",
		"subject":         "Animation audit complete",
		"body":            "Audited CozyMotion curves. Updated damping to 0.85. All checks green.",
	}))
	if rpcErr != nil {
		t.Fatalf("worker_done from structured worker: %+v", rpcErr)
	}
	e.claude(workerSid, claudeResult("Reported worker_done.", "w1"))

	e.srv.orchestration.mu.Lock()
	settledStatus := e.srv.orchestration.workerLocked(dispatchID).Status
	e.srv.orchestration.mu.Unlock()
	if settledStatus != "done" {
		t.Fatalf("expected settled worker status=done, got %q", settledStatus)
	}

	// Alpha sends a follow-up to `dispatch:<id>` -> must reopen the dispatch and deliver Turn 3 to `workerSid`!
	followOut, rpcErr := e.srv.orchestrationSend(t.Context(), "orchestration.send", mustJSON(map[string]any{
		"callerToolToken": "tt_alpha",
		"to":              "dispatch:" + dispatchID,
		"type":            "handoff",
		"subject":         "Check reduced-motion fallback",
		"body":            "Also verify prefers-reduced-motion skips the bounce.",
	}))
	if rpcErr != nil {
		t.Fatalf("follow-up to settled structured worker: %+v", rpcErr)
	}
	if followOut.(map[string]any)["delivery"] != "woke" {
		t.Fatalf("expected follow-up to wake & reopen structured worker, got %+v", followOut)
	}
	if len(e.sendsTo(workerSid)) != 3 {
		t.Fatalf("expected worker to receive Turn 3 on follow-up, got %d turns", len(e.sendsTo(workerSid)))
	}
	e.srv.orchestration.mu.Lock()
	reopenedStatus := e.srv.orchestration.workerLocked(dispatchID).Status
	e.srv.orchestration.mu.Unlock()
	if reopenedStatus != "running" {
		t.Fatalf("expected follow-up to reopen structured worker to running, got %q", reopenedStatus)
	}

	// 4. `--retry-of` inherits agent, model, effort, worktree, and chatLineage!
	crossDispatchID := crossRaw.(map[string]any)["dispatchId"].(string)
	retryRaw, rpcErr := e.srv.orchestrationWorkerStart(t.Context(), mustJSON(map[string]any{
		"callerToolToken": "tt_alpha",
		"retryOf":         crossDispatchID,
		"spec":            "Retry cross-agent check with inherited options.",
	}))
	if rpcErr != nil {
		t.Fatalf("--retry-of workerStart: %+v", rpcErr)
	}
	retrySid := retryRaw.(map[string]any)["sessionId"].(string)
	retryRec := e.session(retrySid)
	if retryRec.Agent != "codex" || retryRec.Options["model"] != "gpt-6.3-codex" || retryRec.Options["effort"] != "xhigh" {
		t.Fatalf("expected --retry-of to inherit agent/model/effort (codex / gpt-6.3-codex / xhigh), got agent=%q opts=%+v", retryRec.Agent, retryRec.Options)
	}

	// 5. The follow-up of step 3 reopened a finished Dispatch. Its worker works while Turn 3 runs, and
	//    rests, on a Dispatch still open, once it ends that turn with nothing more to report.
	shown := func() (idle bool, status string) {
		t.Helper()
		treeRaw, err := e.srv.botsChatTree(t.Context(), mustJSON(map[string]any{"botId": e.alpha}))
		if err != nil {
			t.Fatalf("botsChatTree: %v", err)
		}
		var tree struct {
			Chats []struct {
				Running []struct {
					DispatchID, State string
					Idle              bool
				}
			}
		}
		if err := json.Unmarshal(mustJSON(treeRaw), &tree); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, ch := range tree.Chats {
			for _, w := range ch.Running {
				if w.DispatchID == dispatchID && w.State == "running" {
					found, idle = true, w.Idle
				}
			}
		}
		if !found {
			t.Fatalf("the reopened worker is not listed as open: %+v", tree)
		}
		workRaw, rpcErr := e.callAs(t, phone, "bots.work.list", map[string]any{"botId": e.alpha})
		if rpcErr != nil {
			t.Fatalf("bots.work.list: %+v", rpcErr)
		}
		var list struct {
			Work []struct{ DispatchID, WorkerStatus string }
		}
		if err := json.Unmarshal(mustJSON(workRaw), &list); err != nil {
			t.Fatal(err)
		}
		for _, w := range list.Work {
			if w.DispatchID == dispatchID {
				status = w.WorkerStatus
			}
		}
		return idle, status
	}
	if idle, status := shown(); idle || status != "running" {
		t.Fatalf("worker in its follow-up turn: idle=%v status=%q", idle, status)
	}
	e.claude(workerSid, claudeResult("Nothing more to do on this dispatch.", "w1"))
	if idle, status := shown(); !idle || status != "idle" {
		t.Fatalf("worker at rest on its reopened dispatch: idle=%v status=%q", idle, status)
	}
}

// TestStructuredWorkerTurnStopEscalationAndBotWorktreeStamp verifies:
//  1. A structured chat worker whose turn completes WITHOUT `worker_done` sends an escalation report
//     with its reply text to the parent Bot so the parent Bot never hangs.
//  2. `--worktree new-child` from a Bot chat stamps `botOwner` and `parentWorktreeId: "folder:<bot_home>"`,
//     while `--worktree new-top-level` stamps `botOwner` with `placement: "top-level"` and no parent.
//  3. Bot-spawned structured workers mute `done` and `error` notifications while keeping tool permission
//     approval notifications active (`bot-spawned-agent-mute.ts` parity).
func TestStructuredWorkerTurnStopEscalationAndBotWorktreeStamp(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })

	repoDir := filepath.Join(t.TempDir(), "cozy-project")
	initTestGitRepo(t, repoDir)
	repo, _ := addRepoToServer(t, e.srv, repoDir)

	// 1. Start worker with `--worktree new-child --repo id:<repo>`
	startChild, rpcErr := e.srv.orchestrationWorkerStart(t.Context(), mustJSON(map[string]any{
		"callerToolToken": "tt_alpha",
		"worktree":        "new-child",
		"repo":            "id:" + repo.ID,
		"name":            "bot-child-feature",
		"agent":           "claude",
		"spec":            "Implement cozy feature in bot-owned child worktree.",
	}))
	if rpcErr != nil {
		t.Fatalf("new-child workerStart: %+v", rpcErr)
	}
	childReceipt := startChild.(map[string]any)
	childDispatch := childReceipt["dispatchId"].(string)
	childSid := childReceipt["sessionId"].(string)
	childWTID := childReceipt["worktree"].(map[string]any)["id"].(string)

	// Verify `worktree.list` exposes `botOwner` and `parentWorktreeId: "folder:<alpha_folder>"`!
	wtListOut, rpcErr := e.srv.dispatch(t.Context(), nil, localrpc.Request{
		ID:     "wt-list",
		Method: "worktree.list",
		Params: mustJSON(map[string]any{"repo": "id:" + repo.ID}),
	})
	if rpcErr != nil {
		t.Fatalf("worktree.list: %+v", rpcErr)
	}
	var foundChild *orcarpc.WorktreeInfo
	for _, row := range wtListOut.(worktreeList).Worktrees {
		if row.ID == childWTID {
			cp := row
			foundChild = &cp
			break
		}
	}
	if foundChild == nil || foundChild.BotOwner == nil || foundChild.BotOwner.BotID != e.alpha || foundChild.BotOwner.Placement != "" {
		t.Fatalf("expected child worktree stamped with BotOwner=%s (child placement), got %+v", e.alpha, foundChild)
	}
	if !strings.HasPrefix(foundChild.ParentWorktreeID, "folder:") {
		t.Fatalf("expected child worktree ParentWorktreeID=folder:<bot_home>, got %q", foundChild.ParentWorktreeID)
	}

	// Verify notification muting on bot-spawned child worker:
	// - done & failure notifications muted
	// - approval prompt notification allowed!
	if e.m.botWantsDoneNotification(childSid) {
		t.Fatal("expected bot-spawned child worker to mute done notifications")
	}
	if e.m.botWantsFailureNotification(childSid) {
		t.Fatal("expected bot-spawned child worker to mute failure notifications")
	}
	e.m.mu.Lock()
	rec := e.m.sessions[childSid]
	rec.Items = append(rec.Items, &agentRenderItem{ID: "appr_1", Kind: "approval", ToolName: "Bash", Detail: "rm -rf build"})
	rec.PendingPrompts["appr_1"] = &pendingPromptState{RequestID: "req_1"}
	e.m.mu.Unlock()
	if !e.m.botWantsPermissionNotification(childSid) {
		t.Fatal("expected bot-spawned worker with pending tool approval to keep permission notifications loud")
	}
	e.m.mu.Lock()
	rec.PendingPrompts["appr_1"].Resolved = true
	e.m.mu.Unlock()

	// 2. End worker turn WITHOUT calling `worker_done` -> parent bot Alpha receives turn-stop escalation!
	e.claude(
		childSid,
		claudeInit,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"I finished editing the files but forgot to run worker_done."}]}}`,
		claudeResult("I finished editing the files but forgot to run worker_done.", "c1"),
	)
	waitFor(t, "turn-stop escalation to reach parent bot", func() bool {
		e.srv.orchestration.mu.Lock()
		defer e.srv.orchestration.mu.Unlock()
		for _, m := range e.srv.orchestration.state.Messages {
			if m.DispatchID == childDispatch && m.Type == "escalation" && m.StopReason == "finished" &&
				strings.Contains(m.Body, "forgot to run worker_done") {
				return true
			}
		}
		return false
	})

	// 3. `--worktree new-top-level` stamps `botOwner` with `placement: "top-level"` and NO `ParentWorktreeID`!
	startTop, rpcErr := e.srv.orchestrationWorkerStart(t.Context(), mustJSON(map[string]any{
		"callerToolToken": "tt_alpha",
		"worktree":        "new-top-level",
		"repo":            "id:" + repo.ID,
		"name":            "bot-top-feature",
		"agent":           "claude",
		"spec":            "Top-level worktree task.",
	}))
	if rpcErr != nil {
		t.Fatalf("new-top-level workerStart: %+v", rpcErr)
	}
	topWTID := startTop.(map[string]any)["worktree"].(map[string]any)["id"].(string)
	topSid := startTop.(map[string]any)["sessionId"].(string)
	wtListOut2, _ := e.srv.dispatch(context.Background(), nil, localrpc.Request{
		ID:     "wt-list-2",
		Method: "worktree.list",
		Params: mustJSON(map[string]any{"repo": "id:" + repo.ID}),
	})
	var foundTop *orcarpc.WorktreeInfo
	for _, row := range wtListOut2.(worktreeList).Worktrees {
		if row.ID == topWTID {
			cp := row
			foundTop = &cp
			break
		}
	}
	if foundTop == nil || foundTop.BotOwner == nil || foundTop.BotOwner.BotID != e.alpha || foundTop.BotOwner.Placement != "top-level" || foundTop.ParentWorktreeID != "" {
		t.Fatalf("expected top-level worktree BotOwner.Placement=top-level and empty ParentWorktreeID, got %+v", foundTop)
	}
	if !e.m.botWantsDoneNotification(topSid) {
		t.Fatal("expected explicit top-level workspace worker to notify like a normal project workspace")
	}

	// Verify `bots.chatTree` exposes `sessionId` and `terminal` for structured workers!
	treeRaw, err := e.srv.botsChatTree(t.Context(), mustJSON(map[string]any{"botId": e.alpha}))
	if err != nil {
		t.Fatalf("botsChatTree: %v", err)
	}
	treeJSON, _ := json.Marshal(treeRaw)
	if !strings.Contains(string(treeJSON), childSid) {
		t.Fatalf("expected bots.chatTree to include worker sessionId %s, got %s", childSid, treeJSON)
	}
}
