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
	Status      string   `json:"status"` // "pending" | "in_progress" | "completed" | "blocked"
	BlockedBy   []string `json:"blockedBy,omitempty"`
	AssigneeID  string   `json:"assigneeId,omitempty"`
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
	Prompt         string `json:"prompt,omitempty"`
	Status         string `json:"status"` // "running" | "stopped" | "completed" | "abandoned"
	TerminalHandle string `json:"terminalHandle,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
	Retained       bool   `json:"retained,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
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
	ID        string `json:"id"`
	RunID     string `json:"runId,omitempty"`
	From      string `json:"from,omitempty"`
	To        string `json:"to"`
	Subject   string `json:"subject,omitempty"`
	Body      string `json:"body"`
	ReplyTo   string `json:"replyTo,omitempty"`
	Read      bool   `json:"read,omitempty"`
	CreatedAt int64  `json:"createdAt"`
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
	Gates        []*orchGate     `json:"gates,omitempty"`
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
}

func newOrchestrationHub(root string) *orchestrationHub {
	h := &orchestrationHub{
		root: root,
		path: filepath.Join(root, "orchestration-state.json"),
		subs: make(map[*paired.Connection][]*orchSubscriber),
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
	if h.path == "" {
		return
	}
	if b, err := json.Marshal(h.state); err == nil {
		_ = orcad.WritePrivateFileAtomic(h.path, b)
		if h.initialized && h.root != "" {
			profile.RecordPostCutoverMutation(h.root, "workspace_mutated")
		}
	}
}

func (h *orchestrationHub) dockSnapshotLocked(party string) map[string]any {
	workers := make([]*orchWorker, 0, len(h.state.Workers))
	for _, w := range h.state.Workers {
		if party == "" || party == "default" || w.Party == "" || w.Party == party {
			cp := *w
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

func (s *runtimeServer) dispatchOrchestration(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	if !strings.HasPrefix(req.Method, "orchestration.") {
		return nil, nil, false
	}
	h := s.orchestration
	if h == nil {
		return nil, rpcError("runtime_error", "Orchestration hub is not initialized"), true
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
		var termToKill string
		stopped := false
		h.mu.Lock()
		for _, w := range h.state.Workers {
			if w.ID == target || w.DispatchID == target {
				w.Status = "stopped"
				w.UpdatedAt = now
				termToKill = w.TerminalHandle
				stopped = true
			}
		}
		h.saveLocked()
		h.mu.Unlock()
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

	case "orchestration.runCreate":
		var p struct {
			Title string `json:"title"`
			Name  string `json:"name"`
			Party string `json:"party"`
		}
		_ = json.Unmarshal(req.Params, &p)
		id, _ := orcad.NewUUIDv4()
		runID := "run_" + id[:12]
		rec := &orchRun{
			ID:        runID,
			Title:     firstNonempty(p.Title, p.Name, "Orchestration Run"),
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
				cp := *w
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
			Description string   `json:"description"`
			BlockedBy   []string `json:"blockedBy"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.Title) == "" {
			return nil, rpcError("invalid_argument", "title is required"), true
		}
		id, _ := orcad.NewUUIDv4()
		tid := "task_" + id[:12]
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
			Task        string `json:"task"`
			TaskID      string `json:"taskId"`
			Status      string `json:"status"`
			Title       string `json:"title"`
			Description string `json:"description"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid taskUpdate parameters"), true
		}
		want := firstNonempty(p.Task, p.TaskID)
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, t := range h.state.Tasks {
			if t.ID == want {
				if p.Status != "" {
					t.Status = p.Status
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
		var p struct {
			Run      string `json:"run"`
			Party    string `json:"party"`
			Task     string `json:"task"`
			TaskID   string `json:"taskId"`
			Worktree string `json:"worktree"`
			Agent    string `json:"agent"`
			Prompt   string `json:"prompt"`
			Command  string `json:"command"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid workerStart parameters"), true
		}
		u1, _ := orcad.NewUUIDv4()
		u2, _ := orcad.NewUUIDv4()
		workerID := "wrk_" + u1[:12]
		dispatchID := "dsp_" + u2[:12]

		var termHandle string
		if p.Worktree != "" && s.terminal != nil {
			createReq := localrpc.Request{
				ID:     "orch-spawn",
				Method: "terminal.create",
				Params: mustJSON(map[string]any{
					"worktree": p.Worktree,
					"title":    "Worker " + workerID,
					"command":  p.Command,
				}),
			}
			if out, tErr := s.terminal.dispatch(ctx, principal, createReq, s.catalog); tErr == nil {
				if m, ok := out.(map[string]any); ok {
					if ti, ok2 := m["terminal"].(orcarpc.TerminalInfo); ok2 {
						termHandle = ti.Handle
					}
				}
			}
		}

		h.mu.Lock()
		runID := firstNonempty(p.Run, h.state.CurrentRunID)
		w := &orchWorker{
			ID:             workerID,
			DispatchID:     dispatchID,
			RunID:          runID,
			Party:          firstNonempty(p.Party, "default"),
			TaskID:         firstNonempty(p.Task, p.TaskID),
			WorktreeID:     strings.TrimPrefix(p.Worktree, "id:"),
			Agent:          firstNonempty(p.Agent, "shell"),
			Prompt:         p.Prompt,
			Status:         "running",
			TerminalHandle: termHandle,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		h.state.Workers = append(h.state.Workers, w)
		h.saveLocked()
		h.mu.Unlock()
		h.broadcastDockUpdate(s.id)
		return map[string]any{
			"worker":         w,
			"workerId":       workerID,
			"dispatchId":     dispatchID,
			"terminalHandle": termHandle,
		}, nil, true

	case "orchestration.workerList":
		h.mu.Lock()
		workers := slices.Clone(h.state.Workers)
		h.mu.Unlock()
		if workers == nil {
			workers = []*orchWorker{}
		}
		return map[string]any{"workers": workers}, nil, true

	case "orchestration.workerShow", "orchestration.dispatchShow":
		var p struct {
			Worker   string `json:"worker"`
			WorkerID string `json:"workerId"`
			Dispatch string `json:"dispatch"`
		}
		_ = json.Unmarshal(req.Params, &p)
		want := firstNonempty(p.Dispatch, p.Worker, p.WorkerID)
		h.mu.Lock()
		var found *orchWorker
		for _, w := range h.state.Workers {
			if w.ID == want || w.DispatchID == want {
				cp := *w
				found = &cp
				break
			}
		}
		h.mu.Unlock()
		if found == nil {
			return nil, rpcError("not_found", "Worker not found: "+want), true
		}
		return map[string]any{"worker": found, "dispatch": found}, nil, true

	case "orchestration.workerRead":
		var p struct {
			Worker   string `json:"worker"`
			WorkerID string `json:"workerId"`
			Dispatch string `json:"dispatch"`
		}
		_ = json.Unmarshal(req.Params, &p)
		want := firstNonempty(p.Dispatch, p.Worker, p.WorkerID)
		h.mu.Lock()
		var found *orchWorker
		for _, w := range h.state.Workers {
			if w.ID == want || w.DispatchID == want {
				cp := *w
				found = &cp
				break
			}
		}
		h.mu.Unlock()
		if found == nil {
			return nil, rpcError("not_found", "Worker not found: "+want), true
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
		var p struct {
			Worker   string `json:"worker"`
			WorkerID string `json:"workerId"`
			Dispatch string `json:"dispatch"`
		}
		_ = json.Unmarshal(req.Params, &p)
		want := firstNonempty(p.Dispatch, p.Worker, p.WorkerID)
		h.mu.Lock()
		for _, w := range h.state.Workers {
			if w.ID == want || w.DispatchID == want {
				switch req.Method {
				case "orchestration.workerAbandon":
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

	case "orchestration.send", "orchestration.reply":
		var p struct {
			To      string `json:"to"`
			From    string `json:"from"`
			Subject string `json:"subject"`
			Body    string `json:"body"`
			Message string `json:"message"`
			ReplyTo string `json:"replyTo"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, rpcError("invalid_argument", "Invalid message parameters"), true
		}
		body := firstNonempty(p.Body, p.Message)
		if body == "" {
			return nil, rpcError("invalid_argument", "message body is required"), true
		}
		id, _ := orcad.NewUUIDv4()
		mid := "msg_" + id[:12]
		h.mu.Lock()
		msg := &orchMessage{
			ID:        mid,
			RunID:     h.state.CurrentRunID,
			From:      firstNonempty(p.From, "coordinator"),
			To:        firstNonempty(p.To, "coordinator"),
			Subject:   p.Subject,
			Body:      body,
			ReplyTo:   p.ReplyTo,
			CreatedAt: now,
		}
		h.state.Messages = append(h.state.Messages, msg)
		h.saveLocked()
		h.mu.Unlock()
		return map[string]any{"messageId": mid, "message": msg}, nil, true

	case "orchestration.check", "orchestration.inbox":
		var p struct {
			For string `json:"for"`
			To  string `json:"to"`
		}
		_ = json.Unmarshal(req.Params, &p)
		want := firstNonempty(p.For, p.To)
		h.mu.Lock()
		var msgs []*orchMessage
		for _, m := range h.state.Messages {
			if want == "" || m.To == want {
				cp := *m
				msgs = append(msgs, &cp)
				if req.Method == "orchestration.check" {
					m.Read = true
				}
			}
		}
		h.saveLocked()
		h.mu.Unlock()
		if msgs == nil {
			msgs = []*orchMessage{}
		}
		return map[string]any{"messages": msgs, "count": len(msgs)}, nil, true

	case "orchestration.ask":
		var p struct {
			Question string `json:"question"`
			Dispatch string `json:"dispatch"`
			WorkerID string `json:"workerId"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.Question) == "" {
			return nil, rpcError("invalid_argument", "question is required"), true
		}
		id, _ := orcad.NewUUIDv4()
		aid := "apr_" + id[:12]
		apr := &orchApproval{
			ID:         aid,
			PromptID:   aid,
			DispatchID: p.Dispatch,
			WorkerID:   p.WorkerID,
			Question:   p.Question,
			Status:     "pending",
			CreatedAt:  now,
		}
		h.mu.Lock()
		h.state.Approvals = append(h.state.Approvals, apr)
		h.saveLocked()
		h.mu.Unlock()
		h.broadcastDockUpdate(s.id)
		return map[string]any{"promptId": aid, "approval": apr}, nil, true

	case "orchestration.gateCreate":
		var p struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.Name) == "" {
			return nil, rpcError("invalid_argument", "gate name is required"), true
		}
		id, _ := orcad.NewUUIDv4()
		gid := "gate_" + id[:12]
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
		h.state = persistedOrchState{}
		h.saveLocked()
		h.mu.Unlock()
		h.broadcastDockUpdate(s.id)
		return map[string]any{"ok": true}, nil, true
	}

	return map[string]any{"ok": true}, nil, true
}
