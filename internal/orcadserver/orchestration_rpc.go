package orcadserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type orchRun struct {
	ID        string `json:"id"`
	Title     string `json:"title,omitempty"`
	Party     string `json:"party,omitempty"`
	Status    string `json:"status"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type orchTask struct {
	ID          string   `json:"id"`
	RunID       string   `json:"runId,omitempty"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Status      string   `json:"status"` // "pending" | "in_progress" | "completed" | "failed" | "blocked"
	BlockedBy   []string `json:"blockedBy,omitempty"`
	AssigneeID  string   `json:"assigneeId,omitempty"`
	Result      string   `json:"result,omitempty"`
	Notes       []string `json:"notes,omitempty"`
	CreatedAt   int64    `json:"createdAt"`
	UpdatedAt   int64    `json:"updatedAt"`
}

type orchWorker struct {
	ID             string `json:"id"`
	DispatchID     string `json:"dispatchId"`
	RunID          string `json:"runId,omitempty"`
	Party          string `json:"party,omitempty"`
	TaskID         string `json:"taskId,omitempty"`
	WorktreeID     string `json:"worktreeId,omitempty"`
	Agent          string `json:"agent,omitempty"`
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
	Status         string `json:"status"` // "running" | "done" | "closed" | "exited" | "stopped" | "abandoned"
	Outcome        string `json:"outcome,omitempty"`
	TerminalHandle string `json:"terminalHandle,omitempty"`
	TabID          string `json:"tabId,omitempty"`
	// CoordinatorTerminal is the terminal that started the worker; its mail wakes there.
	CoordinatorTerminal string `json:"coordinatorTerminal,omitempty"`
	KeepOpen            bool   `json:"keepOpen,omitempty"`
	CreatedWorktree     bool   `json:"createdWorktree,omitempty"`
	// ChatLineage: started from a bot chat or chat-lineage worker as a structured chat session.
	ChatLineage     bool   `json:"chatLineage,omitempty"`
	WorkerSessionID string `json:"workerSessionId,omitempty"`
	// SeenAgent: its agent was seen running, so a bare shell later means it exited.
	SeenAgent bool `json:"seenAgent,omitempty"`
	// Blocked: the coordinator was told the agent waits on a prompt.
	Blocked   bool   `json:"blocked,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Retained  bool   `json:"retained,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
	// Remote: the worker runs on a paired server; this is the coordinating Orca's record of it.
	Remote *remoteWorker `json:"remote,omitempty"`
	// PeerReported is the state last queued for the Orca that coordinates this worker.
	PeerReported string `json:"peerReported,omitempty"`
}

type orchApproval struct {
	ID         string `json:"id"`
	PromptID   string `json:"promptId"`
	DispatchID string `json:"dispatchId"`
	WorkerID   string `json:"workerId,omitempty"`
	Question   string `json:"question,omitempty"`
	Status     string `json:"status"` // "pending" | "resolved"
	Decision   string `json:"decision,omitempty"`
	Reason     string `json:"reason,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	ResolvedAt int64  `json:"resolvedAt,omitempty"`
}

type orchMessage struct {
	ItemAttachments []string `json:"itemAttachments,omitempty"`
	ID              string   `json:"id"`
	RunID           string   `json:"runId,omitempty"`
	From            string   `json:"from,omitempty"`
	To              string   `json:"to"`
	Type            string   `json:"type,omitempty"`
	Subject         string   `json:"subject,omitempty"`
	Body            string   `json:"body"`
	ReplyTo         string   `json:"replyTo,omitempty"`
	TaskID          string   `json:"taskId,omitempty"`
	DispatchID      string   `json:"dispatchId,omitempty"`
	Outcome         string   `json:"outcome,omitempty"`
	ReportPath      string   `json:"reportPath,omitempty"`
	FilesModified   any      `json:"filesModified,omitempty"`
	// StopReason identifies the worker issue reported by an escalation.
	StopReason string `json:"stopReason,omitempty"`
	Read       bool   `json:"read,omitempty"`
	// Woken: the recipient's terminal was told about it; Interrupt: tell it mid-turn.
	Woken     bool  `json:"woken,omitempty"`
	Interrupt bool  `json:"interrupt,omitempty"`
	CreatedAt int64 `json:"createdAt"`
	// BotID: mail to a bot's chat. BotOutcome: how the bot's turn for it ended (bots_mail.go);
	// BotRetried: it was delivered again once after the chat lost its conversation.
	BotID      string `json:"botId,omitempty"`
	BotOutcome string `json:"botOutcome,omitempty"`
	BotRetried bool   `json:"botRetried,omitempty"`
	// SenderVerified: Orca established the sender (a tool token or the worker's own terminal).
	SenderVerified bool `json:"senderVerified,omitempty"`
	// SenderTrusted: the bot's final answer may go back to it (bots_mail.go).
	SenderTrusted bool `json:"senderTrusted,omitempty"`
	// ItemNumber: mail about one of the bot's items (bots_items_mail.go).
	ItemNumber int64 `json:"itemNumber,omitempty"`
	// Relayed: queued for the paired Orca it is addressed to.
	Relayed bool `json:"relayed,omitempty"`
	// PeerParty: who on the paired Orca sent it, for the answer.
	PeerParty string `json:"peerParty,omitempty"`
	// PeerChat is the --chat of mail to a bot on a paired server.
	PeerChat string `json:"peerChat,omitempty"`
	PeerItem string `json:"peerItem,omitempty"`
}

type orchGate struct {
	ID         string `json:"id"`
	RunID      string `json:"runId,omitempty"`
	Name       string `json:"name"`
	Status     string `json:"status"` // "open" | "resolved"
	Resolution string `json:"resolution,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	ResolvedAt int64  `json:"resolvedAt,omitempty"`
}

type persistedOrchState struct {
	CurrentRunID string          `json:"currentRunId,omitempty"`
	Runs         []*orchRun      `json:"runs,omitempty"`
	Tasks        []*orchTask     `json:"tasks,omitempty"`
	Workers      []*orchWorker   `json:"workers,omitempty"`
	Approvals    []*orchApproval `json:"approvals,omitempty"`
	Messages     []*orchMessage  `json:"messages,omitempty"`
	// WorkerRequests maps a dispatch to the unanswered request that started it.
	// Persist alongside worker reports and answers, not in the current chat turn.
	WorkerRequests map[string]string `json:"workerRequests,omitempty"`
	Gates          []*orchGate       `json:"gates,omitempty"`
	Federation     orchFederation    `json:"federation,omitzero"`
}

type orchSubscriber struct {
	conn  *paired.Connection
	reqID string
	party string
}

type orchestrationHub struct {
	root        string
	path        string
	initialized bool
	mu          sync.Mutex
	state       persistedOrchState
	subs        map[*paired.Connection][]*orchSubscriber
	// deliverMu serialises typed deliveries; kick asks the delivery loop for a pass.
	deliverMu sync.Mutex
	kick      chan struct{}
	// agentMisses counts passes a running worker's agent went unseen (guarded by mu).
	agentMisses map[string]int
	// saveHookForTest makes a save fail in tests.
	saveHookForTest func() error
	// peerSignal is closed when something is queued for a paired Orca; peerInflight holds the
	// requests from paired Orcas running now (both guarded by mu).
	peerSignal   chan struct{}
	peerInflight map[string]chan struct{}
	// peerStarting counts the starts under way for each paired Orca's Run.
	peerStarting map[string]int
	// peerDeliverMu takes mail from paired Orcas one at a time, so a resend finds the first.
	peerDeliverMu sync.Mutex
}

func newOrchestrationHub(root string) *orchestrationHub {
	h := &orchestrationHub{
		root: root,
		path: filepath.Join(root, "orchestration-state.json"),
		subs: make(map[*paired.Connection][]*orchSubscriber),
		kick: make(chan struct{}, 1),
	}
	if raw, err := os.ReadFile(h.path); err == nil {
		_ = json.Unmarshal(raw, &h.state)
	}
	if len(h.state.Runs) == 0 && len(h.state.Tasks) == 0 && len(h.state.Workers) == 0 {
		h.importLegacyOrchestrationSQLite(root)
	}
	h.initialized = true
	return h
}

func (h *orchestrationHub) importLegacyOrchestrationSQLite(root string) {
	dbPath := filepath.Join(root, "orchestration.db")
	st, err := os.Stat(dbPath)
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return
	}
	defer db.Close()

	if rows, qErr := db.Query("SELECT id, COALESCE(title, ''), COALESCE(party, 'default'), COALESCE(status, 'active'), COALESCE(created_at, 0), COALESCE(updated_at, 0) FROM runs LIMIT 500"); qErr == nil {
		for rows.Next() {
			var r orchRun
			if rows.Scan(&r.ID, &r.Title, &r.Party, &r.Status, &r.CreatedAt, &r.UpdatedAt) == nil && r.ID != "" {
				h.state.Runs = append(h.state.Runs, &r)
				if h.state.CurrentRunID == "" {
					h.state.CurrentRunID = r.ID
				}
			}
		}
		_ = rows.Close()
	}
	if rows, qErr := db.Query("SELECT id, COALESCE(run_id, ''), COALESCE(title, ''), COALESCE(status, 'pending'), COALESCE(created_at, 0), COALESCE(updated_at, 0) FROM tasks LIMIT 500"); qErr == nil {
		for rows.Next() {
			var t orchTask
			if rows.Scan(&t.ID, &t.RunID, &t.Title, &t.Status, &t.CreatedAt, &t.UpdatedAt) == nil && t.ID != "" {
				h.state.Tasks = append(h.state.Tasks, &t)
			}
		}
		_ = rows.Close()
	}
	if len(h.state.Runs) > 0 || len(h.state.Tasks) > 0 {
		h.saveLocked()
	}
}

func (h *orchestrationHub) saveLocked() {
	_ = h.saveLockedErr()
}

// saveLockedErr saves the hub and says whether it reached the disk.
func (h *orchestrationHub) saveLockedErr() error {
	h.syncPeerQueueLocked()
	if h.saveHookForTest != nil {
		if err := h.saveHookForTest(); err != nil {
			return err
		}
	}
	if h.path == "" {
		return nil
	}
	b, err := json.Marshal(h.state)
	if err != nil {
		return err
	}
	if err := orcad.WritePrivateFileAtomic(h.path, b); err != nil {
		return err
	}
	if h.initialized && h.root != "" {
		profile.RecordPostCutoverMutation(h.root, "workspace_mutated")
	}
	return nil
}

func (h *orchestrationHub) dockSnapshotLocked(party string) map[string]any {
	workers := make([]*orchWorker, 0, len(h.state.Workers))
	for _, w := range h.state.Workers {
		if party == "" || party == "default" || w.Party == "" || w.Party == party {
			cp := w.clone()
			workers = append(workers, &cp)
		}
	}
	approvals := make([]*orchApproval, 0, len(h.state.Approvals))
	for _, a := range h.state.Approvals {
		if a.Status == "pending" {
			cp := *a
			approvals = append(approvals, &cp)
		}
	}
	return map[string]any{
		"party":            firstNonempty(party, "default"),
		"workers":          workers,
		"pendingApprovals": approvals,
	}
}

func (h *orchestrationHub) broadcastDockUpdate(runtimeID string) {
	type target struct {
		conn    *paired.Connection
		reqID   string
		payload map[string]any
	}
	var targets []target
	h.mu.Lock()
	for conn, list := range h.subs {
		for _, sub := range list {
			snap := h.dockSnapshotLocked(sub.party)
			snap["type"] = "updated"
			targets = append(targets, target{conn: conn, reqID: sub.reqID, payload: snap})
		}
	}
	h.mu.Unlock()
	for _, t := range targets {
		raw, _ := json.Marshal(t.payload)
		env, _ := json.Marshal(orcarpc.Response{
			ID:        t.reqID,
			OK:        true,
			Streaming: true,
			Result:    raw,
			Meta:      &orcarpc.EnvelopeMeta{RuntimeID: runtimeID},
		})
		_ = t.conn.SendText(t.conn.Context(), env)
	}
}

func (h *orchestrationHub) subscribeDock(ctx context.Context, c *paired.Connection, runtimeID string, req localrpc.Request) error {
	var p struct {
		Party string `json:"party"`
	}
	_ = json.Unmarshal(req.Params, &p)
	party := firstNonempty(p.Party, "default")

	h.mu.Lock()
	isFirst := h.subs[c] == nil
	h.subs[c] = append(h.subs[c], &orchSubscriber{conn: c, reqID: req.ID, party: party})
	snap := h.dockSnapshotLocked(party)
	h.mu.Unlock()

	if isFirst {
		context.AfterFunc(c.Context(), func() {
			h.mu.Lock()
			delete(h.subs, c)
			h.mu.Unlock()
		})
	}
	snap["type"] = "snapshot"
	raw, _ := json.Marshal(snap)
	env, _ := json.Marshal(orcarpc.Response{
		ID:        req.ID,
		OK:        true,
		Streaming: true,
		Result:    raw,
		Meta:      &orcarpc.EnvelopeMeta{RuntimeID: runtimeID},
	})
	return c.SendText(ctx, env)
}

func workerSelector(raw json.RawMessage) string {
	var p struct {
		Worker   string `json:"worker"`
		WorkerID string `json:"workerId"`
		Dispatch string `json:"dispatch"`
	}
	_ = json.Unmarshal(raw, &p)
	return firstNonempty(p.Dispatch, p.Worker, p.WorkerID)
}

func (s *runtimeServer) dispatchOrchestration(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	if !strings.HasPrefix(req.Method, "orchestration.") {
		return nil, nil, false
	}
	h := s.orchestration
	if h == nil {
		return nil, rpcError("runtime_error", "Orchestration hub is not initialized"), true
	}
	if out, rpcErr, handled := s.dispatchPeerOrchestration(ctx, principal, req); handled {
		return out, rpcErr, true
	}
	if out, rpcErr, handled := s.dispatchRemoteWorkerCommand(ctx, req); handled {
		return out, rpcErr, true
	}
	now := time.Now().UnixMilli()

	switch req.Method {
	case "orchestration.workerDockRead":
		var p struct {
			Party string `json:"party"`
		}
		_ = json.Unmarshal(req.Params, &p)
		h.mu.Lock()
		snap := h.dockSnapshotLocked(firstNonempty(p.Party, "default"))
		h.mu.Unlock()
		return snap, nil, true

	case "orchestration.workerDockStop", "orchestration.workerStop":
		var p struct {
			Party    string `json:"party"`
			Dispatch string `json:"dispatch"`
			WorkerID string `json:"workerId"`
			Worker   string `json:"worker"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid worker stop parameters"), true
		}
		target := firstNonempty(p.Dispatch, p.WorkerID, p.Worker)
		if target == "" {
			return nil, rpcError("invalid_argument", "dispatch or workerId is required"), true
		}
		var termToKill, sessToCancel string
		stopped := false
		h.mu.Lock()
		for _, w := range h.state.Workers {
			if w.ID == target || w.DispatchID == target {
				h.stopRequestWorkerLocked(w, "stopped", now)
				w.Status = "stopped"
				w.UpdatedAt = now
				if w.WorkerSessionID != "" {
					sessToCancel = w.WorkerSessionID
				} else {
					termToKill = w.TerminalHandle
				}
				stopped = true
			}
		}
		h.saveLocked()
		h.mu.Unlock()
		if sessToCancel != "" && s.agentSessions != nil {
			s.agentSessions.cancelTurn(ctx, sessToCancel)
		}
		if termToKill != "" && s.terminal != nil && s.terminal.host != nil {
			_ = s.terminal.host.Kill(ctx, termToKill)
		}
		if stopped {
			h.broadcastDockUpdate(s.id)
		}
		return map[string]any{"ok": true, "stopped": stopped}, nil, true

	case "orchestration.approvalAnswer":
		var p struct {
			Dispatch   string `json:"dispatch"`
			Prompt     string `json:"prompt"`
			ApprovalID string `json:"approvalId"`
			Decision   string `json:"decision"`
			Reason     string `json:"reason"`
			Note       string `json:"note"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Decision == "" {
			return nil, rpcError("invalid_argument", "decision is required"), true
		}
		targetID := firstNonempty(p.ApprovalID, p.Prompt)
		resolved := false
		h.mu.Lock()
		for _, a := range h.state.Approvals {
			if (targetID != "" && (a.ID == targetID || a.PromptID == targetID)) || (targetID == "" && p.Dispatch != "" && a.DispatchID == p.Dispatch && a.Status == "pending") {
				a.Status = "resolved"
				a.Decision = p.Decision
				a.Reason = firstNonempty(p.Reason, p.Note)
				a.ResolvedAt = now
				resolved = true
				break
			}
		}
		h.saveLocked()
		h.mu.Unlock()
		if resolved {
			h.broadcastDockUpdate(s.id)
		}
		return map[string]any{"ok": true, "resolved": resolved}, nil, true

	case "orchestration.callerShow":
		return map[string]any{"caller": nil}, nil, true

	case "orchestration.partyLocation", "orchestration.partyOpen":
		out, rpcErr := s.orchestrationPartyLocation(ctx, req.Method == "orchestration.partyOpen", req.Params)
		return out, rpcErr, true

	case "orchestration.sessionWorkers":
		out := s.orchestrationSessionWorkers(req.Params)
		return out, nil, true

	case "orchestration.runCreate":
		var p struct {
			Title     string `json:"title"`
			Name      string `json:"name"`
			Objective string `json:"objective"`
			Party     string `json:"party"`
		}
		_ = json.Unmarshal(req.Params, &p)
		runID := newOrchID("run")
		rec := &orchRun{
			ID:        runID,
			Title:     firstNonempty(p.Title, p.Name, taskTitleFromSpec(p.Objective), "Orchestration Run"),
			Party:     firstNonempty(p.Party, "default"),
			Status:    "active",
			CreatedAt: now,
			UpdatedAt: now,
		}
		h.mu.Lock()
		h.state.Runs = append(h.state.Runs, rec)
		h.state.CurrentRunID = runID
		h.saveLocked()
		h.mu.Unlock()
		return map[string]any{"run": rec, "runId": runID}, nil, true

	case "orchestration.runUse":
		var p struct {
			Run   string `json:"run"`
			RunID string `json:"runId"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid runUse parameters"), true
		}
		want := firstNonempty(p.Run, p.RunID)
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, r := range h.state.Runs {
			if r.ID == want {
				h.state.CurrentRunID = want
				h.saveLocked()
				return map[string]any{"run": r, "runId": want}, nil, true
			}
		}
		return nil, rpcError("not_found", "Orchestration run not found: "+want), true

	case "orchestration.runCurrent":
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, r := range h.state.Runs {
			if r.ID == h.state.CurrentRunID {
				return map[string]any{"run": r, "runId": r.ID}, nil, true
			}
		}
		return map[string]any{"run": nil, "runId": ""}, nil, true

	case "orchestration.runList":
		h.mu.Lock()
		runs := slices.Clone(h.state.Runs)
		cur := h.state.CurrentRunID
		h.mu.Unlock()
		if runs == nil {
			runs = []*orchRun{}
		}
		return map[string]any{"runs": runs, "currentRunId": cur}, nil, true

	case "orchestration.runShow":
		var p struct {
			Run   string `json:"run"`
			RunID string `json:"runId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		h.mu.Lock()
		want := firstNonempty(p.Run, p.RunID, h.state.CurrentRunID)
		var found *orchRun
		for _, r := range h.state.Runs {
			if r.ID == want {
				cp := *r
				found = &cp
				break
			}
		}
		var tasks []*orchTask
		var workers []*orchWorker
		for _, t := range h.state.Tasks {
			if t.RunID == want {
				cp := *t
				tasks = append(tasks, &cp)
			}
		}
		for _, w := range h.state.Workers {
			if w.RunID == want {
				cp := w.clone()
				workers = append(workers, &cp)
			}
		}
		h.mu.Unlock()
		if found == nil {
			return nil, rpcError("not_found", "Orchestration run not found"), true
		}
		return map[string]any{"run": found, "tasks": tasks, "workers": workers}, nil, true

	case "orchestration.taskCreate":
		var p struct {
			Run         string   `json:"run"`
			RunID       string   `json:"runId"`
			Title       string   `json:"title"`
			TaskTitle   string   `json:"taskTitle"`
			DisplayName string   `json:"displayName"`
			Spec        string   `json:"spec"`
			Description string   `json:"description"`
			BlockedBy   []string `json:"blockedBy"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid task-create parameters"), true
		}
		p.Description = firstNonempty(p.Description, p.Spec)
		p.Title = firstNonempty(strings.TrimSpace(p.Title), strings.TrimSpace(p.TaskTitle), strings.TrimSpace(p.DisplayName), taskTitleFromSpec(p.Description))
		if p.Title == "" {
			return nil, rpcError("invalid_argument", "--spec or --task-title is required"), true
		}
		tid := newOrchID("task")
		h.mu.Lock()
		runID := firstNonempty(p.Run, p.RunID, h.state.CurrentRunID)
		task := &orchTask{
			ID:          tid,
			RunID:       runID,
			Title:       strings.TrimSpace(p.Title),
			Description: p.Description,
			Status:      "pending",
			BlockedBy:   p.BlockedBy,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		h.state.Tasks = append(h.state.Tasks, task)
		h.saveLocked()
		h.mu.Unlock()
		return map[string]any{"task": task, "taskId": tid}, nil, true

	case "orchestration.taskList":
		var p struct {
			Run   string `json:"run"`
			RunID string `json:"runId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		h.mu.Lock()
		wantRun := firstNonempty(p.Run, p.RunID)
		var out []*orchTask
		for _, t := range h.state.Tasks {
			if wantRun == "" || t.RunID == wantRun {
				cp := *t
				out = append(out, &cp)
			}
		}
		h.mu.Unlock()
		if out == nil {
			out = []*orchTask{}
		}
		return map[string]any{"tasks": out}, nil, true

	case "orchestration.taskUpdate":
		var p struct {
			Task           string `json:"task"`
			TaskID         string `json:"taskId"`
			ID             string `json:"id"`
			Status         string `json:"status"`
			Title          string `json:"title"`
			Description    string `json:"description"`
			Note           string `json:"note"`
			Result         string `json:"result"`
			From           string `json:"from"`
			CallerTerminal string `json:"callerTerminal"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid taskUpdate parameters"), true
		}
		want := firstNonempty(p.Task, p.TaskID, p.ID)
		h.mu.Lock()
		defer h.mu.Unlock()
		if want == "" {
			// A worker's progress note names no Task: use its Dispatch's.
			if w := h.workerLocked(firstNonempty(p.From, p.CallerTerminal)); w != nil {
				want = w.TaskID
			}
		}
		for _, t := range h.state.Tasks {
			if t.ID == want {
				if p.Status != "" {
					t.Status = p.Status
				}
				if note := strings.TrimSpace(p.Note); note != "" {
					t.Notes = append(t.Notes, note)
				}
				if p.Result != "" {
					t.Result = p.Result
				}
				if p.Title != "" {
					t.Title = p.Title
				}
				if p.Description != "" {
					t.Description = p.Description
				}
				t.UpdatedAt = now
				h.saveLocked()
				return map[string]any{"task": t}, nil, true
			}
		}
		return nil, rpcError("not_found", "Task not found: "+want), true

	case "orchestration.workerStart", "orchestration.dispatch":
		out, rpcErr := s.orchestrationWorkerStart(ctx, req.Params)
		return out, rpcErr, true

	case "orchestration.workerKeepOpen":
		var p struct {
			Dispatch string `json:"dispatch"`
		}
		_ = json.Unmarshal(req.Params, &p)
		h.mu.Lock()
		w := h.workerLocked(p.Dispatch)
		if w == nil {
			h.mu.Unlock()
			return nil, rpcError("not_found", "Dispatch not found: "+p.Dispatch), true
		}
		w.KeepOpen, w.UpdatedAt = true, now
		cp := w.clone()
		h.saveLocked()
		h.mu.Unlock()
		return map[string]any{"ok": true, "worker": cp}, nil, true

	case "orchestration.workerList":
		h.mu.Lock()
		workers := slices.Clone(h.state.Workers)
		h.mu.Unlock()
		if workers == nil {
			workers = []*orchWorker{}
		}
		return map[string]any{"workers": workers}, nil, true

	case "orchestration.workerShow", "orchestration.dispatchShow", "orchestration.workerRead":
		want := workerSelector(req.Params)
		h.mu.Lock()
		var found *orchWorker
		for _, w := range h.state.Workers {
			if w.ID == want || w.DispatchID == want {
				cp := w.clone()
				found = &cp
				break
			}
		}
		h.mu.Unlock()
		if found == nil {
			return nil, rpcError("not_found", "Worker not found: "+want), true
		}
		if req.Method != "orchestration.workerRead" {
			return map[string]any{"worker": found, "dispatch": found}, nil, true
		}
		if found.TerminalHandle != "" && s.terminal != nil {
			readReq := localrpc.Request{
				ID:     "orch-read",
				Method: "terminal.read",
				Params: mustJSON(map[string]any{"terminal": found.TerminalHandle}),
			}
			if out, rErr := s.terminal.dispatch(ctx, principal, readReq, s.catalog); rErr == nil {
				return out, nil, true
			}
		}
		return map[string]any{"worker": found, "lines": []string{}}, nil, true

	case "orchestration.workerAbandon", "orchestration.workerRelease", "orchestration.workerRetain":
		want := workerSelector(req.Params)
		h.mu.Lock()
		for _, w := range h.state.Workers {
			if w.ID == want || w.DispatchID == want {
				switch req.Method {
				case "orchestration.workerAbandon":
					h.stopRequestWorkerLocked(w, "abandoned", now)
					w.Status = "abandoned"
				case "orchestration.workerRelease":
					w.Retained = false
				case "orchestration.workerRetain":
					w.Retained = true
				}
				w.UpdatedAt = now
			}
		}
		h.saveLocked()
		h.mu.Unlock()
		h.broadcastDockUpdate(s.id)
		return map[string]any{"ok": true}, nil, true

	case "orchestration.send", "orchestration.reply", "orchestration.ask":
		out, rpcErr := s.orchestrationSend(ctx, req.Method, req.Params)
		return out, rpcErr, true

	case "orchestration.check", "orchestration.inbox":
		out, rpcErr := s.orchestrationCheck(req.Method, req.Params)
		return out, rpcErr, true

	case "orchestration.gateCreate":
		var p struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.Name) == "" {
			return nil, rpcError("invalid_argument", "gate name is required"), true
		}
		gid := newOrchID("gate")
		g := &orchGate{
			ID:        gid,
			RunID:     h.state.CurrentRunID,
			Name:      strings.TrimSpace(p.Name),
			Status:    "open",
			CreatedAt: now,
		}
		h.mu.Lock()
		h.state.Gates = append(h.state.Gates, g)
		h.saveLocked()
		h.mu.Unlock()
		return map[string]any{"gate": g, "gateId": gid}, nil, true

	case "orchestration.gateResolve":
		var p struct {
			Gate       string `json:"gate"`
			GateID     string `json:"gateId"`
			Resolution string `json:"resolution"`
		}
		_ = json.Unmarshal(req.Params, &p)
		want := firstNonempty(p.Gate, p.GateID)
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, g := range h.state.Gates {
			if g.ID == want || g.Name == want {
				g.Status = "resolved"
				g.Resolution = firstNonempty(p.Resolution, "approved")
				g.ResolvedAt = now
				h.saveLocked()
				return map[string]any{"gate": g}, nil, true
			}
		}
		return nil, rpcError("not_found", "Gate not found: "+want), true

	case "orchestration.gateList":
		h.mu.Lock()
		gates := slices.Clone(h.state.Gates)
		h.mu.Unlock()
		if gates == nil {
			gates = []*orchGate{}
		}
		return map[string]any{"gates": gates}, nil, true

	case "orchestration.requestShow":
		return map[string]any{"request": nil}, nil, true

	case "orchestration.reset":
		h.mu.Lock()
		h.removePeerWorkersLocked("The server's orchestration state was reset.")
		h.cancelLinksLocked()
		h.state = persistedOrchState{Federation: h.state.Federation}
		h.saveLocked()
		h.mu.Unlock()
		s.remoteOrchestration().kick()
		h.broadcastDockUpdate(s.id)
		return map[string]any{"ok": true}, nil, true
	}

	return map[string]any{"ok": true}, nil, true
}
