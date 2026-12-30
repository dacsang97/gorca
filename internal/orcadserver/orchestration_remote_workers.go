package orcadserver

// Workers this Orca coordinates on a paired server. The record here is the coordinator's: its
// Task, who hears its reports, its last known state. The agent, its chat and its workspace are the
// server's. Commands that name such a worker are carried to the server.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type remoteWorker struct {
	ServerID       string `json:"serverId"`
	ServerName     string `json:"serverName"`
	ConversationID string `json:"conversationId"`
	// DispatchID is the server's own id for the worker; commands here take either.
	DispatchID string `json:"dispatchId,omitempty"`
	// Earlier are the server's Dispatches this one continues: it may run a follow-up as a new one.
	Earlier []string `json:"earlier,omitempty"`
	// TaskID is the Task's id there when it is not this Orca's.
	TaskID       string `json:"taskId,omitempty"`
	WorktreeID   string `json:"worktreeId,omitempty"`
	WorktreePath string `json:"worktreePath,omitempty"`
	RequestID    string `json:"requestId,omitempty"`
	// Start is a start the server has not answered; StopRequest a stop it has not confirmed.
	Start       json.RawMessage `json:"start,omitempty"`
	StopRequest string          `json:"stopRequest,omitempty"`
	LastFailure string          `json:"lastFailure,omitempty"`
}

// clone copies w for use outside h.mu: the server's half changes under it.
func (w *orchWorker) clone() orchWorker {
	cp := *w
	if w.Remote != nil {
		remote := *w.Remote
		cp.Remote = &remote
	}
	return cp
}

func workerHost(w *orchWorker) string {
	if w.Remote != nil {
		return "runtime:" + w.Remote.ServerID
	}
	return "local"
}

func remoteWorkerName(w *orchWorker) string {
	name := firstNonempty(workerTitleOf(w), w.TaskID, w.DispatchID)
	if w.Remote != nil {
		name += " on " + w.Remote.ServerName
	}
	return name
}

func (l *remoteLink) server() remoteServer {
	return remoteServer{id: l.ServerID, name: l.ServerName, pin: l.Pairing}
}

// ---------- start ----------

// startRemoteWorker starts a worker on a paired server for this Orca's Run. The Task and the
// worker's record are saved before the server hears of it, so an answer lost on the way is
// settled later under the same request id and never starts a second worker.
func (s *runtimeServer) startRemoteWorker(ctx context.Context, p workerStartParams, prior *orchWorker) (any, *orcarpc.RPCError) {
	h, r := s.orchestration, s.remoteOrchestration()
	if strings.TrimSpace(p.Item) != "" {
		return nil, rpcError("invalid_argument", "--item can't be combined with --on: it starts workers on this computer, where the item is. No effects were applied.")
	}
	if retry := strings.TrimSpace(p.RetryRequest); retry != "" {
		if out, rpcErr, known := s.resumeRemoteStart(ctx, retry); known {
			return out, rpcErr
		}
	}
	onSame := prior != nil && prior.Remote != nil
	selector := strings.TrimSpace(p.On)
	if selector == "" {
		selector = prior.Remote.ServerID
	}
	srv, rpcErr := r.server(selector)
	if rpcErr != nil {
		return nil, rpcErr
	}
	onSame = onSame && prior.Remote.ServerID == srv.id
	worktree := strings.TrimSpace(p.Worktree)
	if prior != nil && !onSame && prior.WorktreeID != "" && worktree == "id:"+prior.WorktreeID {
		worktree = "" // filled in from an attempt on another computer
	}
	if worktree == "" && onSame && prior.Remote.WorktreeID != "" {
		worktree = "id:" + prior.Remote.WorktreeID
	}
	warning := ""
	switch worktree {
	case "":
		return nil, rpcError("invalid_argument", "--on needs --worktree: an exact selector from "+srv.name+", or new-child or new-top-level with --repo id:<repoId>. No effects were applied.")
	case "current", "active":
		return nil, rpcError("invalid_argument", "`current` is a workspace of this computer; with --on pass an exact selector from "+srv.name+", or new-child or new-top-level. No effects were applied.")
	case "new-child", "new-top-level":
		if strings.TrimSpace(p.Repo) == "" {
			return nil, rpcError("invalid_argument", worktree+" on "+srv.name+" needs --repo id:<repoId> naming a project there. No effects were applied.")
		}
		if worktree == "new-child" {
			worktree = "new-top-level"
			warning = "The workspace on " + srv.name + " is top-level: GOrca does not nest workspaces across computers."
		}
	}
	agent := normalizeAgentSlug(p.Agent)
	if agent == "" {
		return nil, rpcError("invalid_argument", "--agent is required (for example --agent claude)")
	}
	spec, taskTitle := strings.TrimSpace(firstNonempty(p.Spec, p.Prompt)), ""
	taskID := firstNonempty(p.Task, p.TaskID)
	h.mu.Lock()
	if taskID != "" {
		t := h.taskLocked(taskID)
		if t == nil {
			h.mu.Unlock()
			return nil, rpcError("not_found", "Task not found: "+taskID)
		}
		if spec == "" {
			spec, taskTitle = strings.TrimSpace(firstNonempty(t.Description, t.Title)), t.Title
		}
	}
	h.mu.Unlock()
	if spec == "" {
		return nil, rpcError("invalid_argument", "--task, --spec or --spec-file is required")
	}
	title := firstNonempty(strings.TrimSpace(p.TaskTitle), strings.TrimSpace(p.DisplayName), taskTitle, taskTitleFromSpec(spec))

	// Asked before anything is written: a server that cannot take the work leaves no trace here.
	if _, err := r.connect(ctx, srv); err != nil {
		var refused *orcarpc.RPCError
		if errors.As(err, &refused) {
			return nil, refused
		}
		return nil, (&remoteFailure{server: srv.name, err: err}).rpc()
	}

	callerSession := s.sessionOfToolToken(p.CallerToolToken)
	chatLineage := s.startsInChatLineage(callerSession, p.CallerTerminal, prior)
	coordinator := s.workerCoordinator(callerSession, p.CallerTerminal)
	now := time.Now().UnixMilli()
	workerID, dispatchID := newOrchID("wrk"), newOrchID("dsp")
	started := false
	if workBot := s.botOfChat(callerSession); workBot != "" {
		if err := s.recordBotWorkStarting(ctx, workBot, callerSession, dispatchID); err != nil {
			return nil, botsRPCError(err)
		}
		defer func() {
			if !started {
				s.closeBotWork(context.Background(), dispatchID, "start_failed")
			}
		}()
	}

	h.mu.Lock()
	runID := firstNonempty(p.Run, h.state.CurrentRunID)
	if t := h.taskLocked(taskID); t != nil {
		runID = t.RunID // a Task stays in its Run, and so do its attempts on a server
	}
	link := h.openLinkLocked(srv, runID, now)
	if taskID == "" {
		taskID = newOrchID("task")
		h.state.Tasks = append(h.state.Tasks, &orchTask{ID: taskID, RunID: runID, Title: title, Description: spec, CreatedAt: now})
	}
	t := h.taskLocked(taskID)
	if t == nil {
		h.mu.Unlock()
		return nil, rpcError("not_found", "Task not found: "+taskID)
	}
	t.Status, t.Result, t.AssigneeID, t.UpdatedAt = "in_progress", "", dispatchID, now
	serverTask := h.serverTaskLocked(link, taskID)
	start := map[string]any{
		"spec": spec, "taskTitle": title, "adoptTaskId": firstNonempty(serverTask, taskID), "worktree": worktree, "agent": agent,
	}
	for name, v := range map[string]string{
		"repo": p.Repo, "name": p.Name, "baseBranch": p.BaseBranch, "displayName": p.DisplayName, "model": p.Model, "effort": p.Effort,
	} {
		if v = strings.TrimSpace(v); v != "" {
			start[name] = v
		}
	}
	if chatLineage {
		start["chatLineage"] = true
	}
	if p.KeepOpen {
		start["keepOpen"] = true
	}
	w := &orchWorker{
		ID: workerID, DispatchID: dispatchID, RunID: runID, Party: "default", TaskID: taskID,
		Agent: agent, Model: strings.TrimSpace(p.Model), Effort: strings.TrimSpace(p.Effort), Prompt: spec, Status: "starting",
		CoordinatorTerminal: coordinator, KeepOpen: p.KeepOpen, ChatLineage: chatLineage,
		CreatedWorktree: strings.HasPrefix(worktree, "new-"), CreatedAt: now, UpdatedAt: now,
		Remote: &remoteWorker{
			ServerID: srv.id, ServerName: srv.name, ConversationID: link.ConversationID, TaskID: serverTask,
			RequestID: firstNonempty(strings.TrimSpace(p.RetryRequest), peerRequestID("start", workerID)), Start: mustJSON(start),
		},
	}
	h.state.Workers = append(h.state.Workers, w)
	r.claim(dispatchID) // before the loop can see it: this call sends it and reports how that went
	defer r.release(dispatchID)
	if err := h.saveLockedErr(); err != nil {
		h.state.Workers = slices.DeleteFunc(h.state.Workers, func(x *orchWorker) bool { return x == w })
		t.Status, t.UpdatedAt = "failed", now
		h.mu.Unlock()
		return nil, rpcError("runtime_error", "Could not record the worker: "+err.Error())
	}
	h.mu.Unlock()
	r.kick() // listen before the server has anything to say

	err := r.sendStart(context.WithoutCancel(ctx), dispatchID)
	var refused *orcarpc.RPCError
	if errors.As(err, &refused) {
		s.orchestrationChanged()
		return nil, refused
	}
	started = true
	s.markBotWorkRunning(ctx, dispatchID, taskID)
	s.orchestrationChanged()
	receipt := s.remoteStartReceipt(dispatchID, warning)
	s.addBotWorkTip(ctx, callerSession, "codeWork", receipt)
	return receipt, nil
}

// resumeRemoteStart answers --retry-request for a start this Orca already made.
func (s *runtimeServer) resumeRemoteStart(ctx context.Context, requestID string) (any, *orcarpc.RPCError, bool) {
	h := s.orchestration
	h.mu.Lock()
	dispatchID, owed, failure := "", false, ""
	for _, w := range h.state.Workers {
		if w != nil && w.Remote != nil && w.Remote.RequestID == requestID {
			dispatchID, owed = w.DispatchID, w.Remote.Start != nil
			if w.Status == "failed" && w.Remote.DispatchID == "" {
				failure = firstNonempty(w.Remote.LastFailure, "The start failed.")
			}
		}
	}
	h.mu.Unlock()
	if dispatchID == "" {
		return nil, nil, false
	}
	if r := s.remoteOrchestration(); owed && r.claim(dispatchID) {
		defer r.release(dispatchID)
		var refused *orcarpc.RPCError
		if err := s.remoteOrchestration().sendStart(context.WithoutCancel(ctx), dispatchID); errors.As(err, &refused) {
			return nil, refused, true
		}
	} else if !owed && failure != "" {
		return nil, rpcError("start_failed", failure), true
	}
	return s.remoteStartReceipt(dispatchID, ""), nil, true
}

func (s *runtimeServer) remoteStartReceipt(dispatchID, warning string) map[string]any {
	h := s.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	w := h.workerLocked(dispatchID)
	if w == nil || w.Remote == nil {
		return map[string]any{"dispatchId": dispatchID}
	}
	cp := w.clone()
	remote := *cp.Remote
	receipt := map[string]any{
		"dispatchId": w.DispatchID, "taskId": w.TaskID, "workerId": w.ID, "agent": w.Agent, "status": w.Status,
		"server":           map[string]any{"id": remote.ServerID, "name": remote.ServerName},
		"serverDispatchId": remote.DispatchID, "requestId": remote.RequestID, "worker": cp,
		"next": s.botCLIText("Address this worker as dispatch:" + w.DispatchID + "; its reports come to you like a local worker's."),
	}
	if l := h.linkLocked(remote.ConversationID); l != nil {
		receipt["runId"], receipt["serverRunId"] = l.RunID, l.PeerRunID
	}
	if remote.WorktreeID != "" {
		receipt["worktree"] = map[string]any{"id": remote.WorktreeID, "path": remote.WorktreePath, "created": w.CreatedWorktree}
	}
	if remote.Start != nil {
		warning = remote.ServerName + " has not answered yet, so whether the worker started is not known. Do not start another: this Orca keeps asking and tells you if it could not start."
	}
	if warning != "" {
		receipt["warning"] = warning
	}
	if w.CoordinatorTerminal == "" {
		receipt["note"] = "This shell is not a GOrca terminal, so nothing can wake you: read results with `" + s.cliCommandName() + " orchestration check`."
	}
	return receipt
}

// serverTaskLocked is the id the server of link knows a Task by, "" for this Orca's own. A server
// keeps a Task id in the Run it first came with, so a Task that ran there under an earlier pairing
// needs another.
func (h *orchestrationHub) serverTaskLocked(link *remoteLink, taskID string) string {
	elsewhere := false
	for i := len(h.state.Workers) - 1; i >= 0; i-- {
		w := h.state.Workers[i]
		if w == nil || w.Remote == nil || w.TaskID != taskID {
			continue
		}
		if w.Remote.ConversationID == link.ConversationID {
			return w.Remote.TaskID
		}
		elsewhere = elsewhere || w.Remote.ServerID == link.ServerID
	}
	if elsewhere {
		return newOrchID("task")
	}
	return ""
}

// openLinkLocked is the open link of a Run to a server, made on first use.
func (h *orchestrationHub) openLinkLocked(srv remoteServer, runID string, now int64) *remoteLink {
	for _, l := range h.state.Federation.Links {
		if l.ServerID == srv.id && l.RunID == runID && l.Closed == "" && l.CancelRequest == "" && l.Pairing.same(srv.pin) {
			l.UsedAt, l.ServerName = now, srv.name
			return l
		}
	}
	l := &remoteLink{
		ConversationID: newPeerID("peerconv"), RunID: runID, WireRunID: firstNonempty(runID, newPeerID("run")),
		ServerID: srv.id, ServerName: srv.name, Pairing: srv.pin, UsedAt: now,
	}
	h.state.Federation.Links = append(h.state.Federation.Links, l)
	h.forgetOldPeersLocked(now)
	return l
}

// remoteLinkOfLocked copies what a call about a worker needs.
func (h *orchestrationHub) remoteLinkOfLocked(w *orchWorker) (remoteLink, *orcarpc.RPCError) {
	l := h.linkLocked(w.Remote.ConversationID)
	if l == nil {
		return remoteLink{}, rpcError("remote_link_closed", "This Orca no longer coordinates work on "+w.Remote.ServerName)
	}
	if l.Closed != "" {
		return remoteLink{}, rpcError("remote_link_closed", l.Closed+" Its workers cannot be reached from here.")
	}
	l.UsedAt = time.Now().UnixMilli()
	return *l, nil
}

// claim marks a start or message as being sent; false when another send of it is under way. Who
// claims it hears how it went, so a refusal is reported once.
func (r *remoteOrchestration) claim(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sendingNow[id] {
		return false
	}
	r.sendingNow[id] = true
	return true
}

func (r *remoteOrchestration) release(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.sendingNow, id)
}

// sendStart sends a start the server has not answered; the caller holds its claim. A refusal fails
// the worker and its Task; no answer keeps the start owed.
func (r *remoteOrchestration) sendStart(ctx context.Context, dispatchID string) error {
	h := r.s.orchestration
	h.mu.Lock()
	w := h.workerLocked(dispatchID)
	if w == nil || w.Remote == nil || w.Remote.Start == nil {
		h.mu.Unlock()
		return nil
	}
	link, rpcErr := h.remoteLinkOfLocked(w)
	params, requestID := w.Remote.Start, w.Remote.RequestID
	h.mu.Unlock()
	if rpcErr != nil {
		return rpcErr
	}
	var answer struct {
		DispatchID string `json:"dispatchId"`
		Run        struct {
			ID string `json:"id"`
		} `json:"run"`
		Worktree struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		} `json:"worktree"`
		Effects []struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		} `json:"effects"`
	}
	err := r.call(ctx, link.server(), "orchestration.workerStart", params,
		link.envelope(r.s.machineLabel(ctx), requestID), remoteMutateTimeout, &answer)
	if err == nil && !serverDispatchID(answer.DispatchID) {
		err = rpcError("invalid_runtime_response", link.ServerName+" answered without naming the worker it started. Check there before starting another.")
	}
	var refused *orcarpc.RPCError
	if err != nil && !errors.As(err, &refused) {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if w = h.workerLocked(dispatchID); w == nil || w.Remote == nil {
		return err
	}
	w.Remote.Start = nil
	w.UpdatedAt = time.Now().UnixMilli()
	if refused != nil {
		w.Remote.LastFailure = refused.Message
		if w.Status == "starting" {
			w.Status = "failed"
			h.settleTaskLocked(w, "failed", refused.Message)
		}
		h.saveLocked()
		return err
	}
	w.Remote.DispatchID = answer.DispatchID
	w.Remote.WorktreeID, w.Remote.WorktreePath = answer.Worktree.ID, answer.Worktree.Path
	for _, e := range answer.Effects {
		if e.Kind == "worktree" && w.Remote.WorktreeID == "" {
			w.Remote.WorktreeID = e.ID
		}
	}
	if w.Status == "starting" {
		w.Status = "running"
	}
	if l := h.linkLocked(w.Remote.ConversationID); l != nil && l.PeerRunID == "" {
		l.PeerRunID = answer.Run.ID
	}
	h.saveLocked()
	return nil
}

// settleTaskLocked closes w's Task unless a later attempt has taken it over.
func (h *orchestrationHub) settleTaskLocked(w *orchWorker, status, result string) {
	t := h.taskLocked(w.TaskID)
	if t == nil || t.AssigneeID != "" && t.AssigneeID != w.DispatchID {
		return
	}
	t.Status, t.UpdatedAt = status, time.Now().UnixMilli()
	if result != "" {
		t.Result = result
	}
}

// failWorkerLocked ends a worker nothing more will come from, and writes its coordinator why.
func (r *remoteOrchestration) failWorkerLocked(w *orchWorker, reason string) orchMessage {
	h := r.s.orchestration
	now := time.Now().UnixMilli()
	w.Status, w.Remote.LastFailure, w.Blocked, w.UpdatedAt = "failed", reason, false, now
	h.settleTaskLocked(w, "failed", reason)
	msg := &orchMessage{
		ID: newPeerID("msg"), RunID: w.RunID, From: "dispatch:" + w.DispatchID, Type: "escalation",
		To: firstNonempty(w.CoordinatorTerminal, coordinatorMailbox), Subject: "Worker " + w.DispatchID + " failed",
		Body: reason, StopReason: "failed", TaskID: w.TaskID, DispatchID: w.DispatchID, CreatedAt: now,
		SenderVerified: true, SenderTrusted: true,
	}
	msg.BotID = r.s.botOfChat(strings.TrimPrefix(msg.To, botMailboxPrefix))
	h.state.Messages = append(h.state.Messages, msg)
	return *msg
}

// cancelLinksLocked gives up every Run on a server, before a reset forgets their workers.
func (h *orchestrationHub) cancelLinksLocked() {
	for _, l := range h.state.Federation.Links {
		if l.Closed != "" || l.CancelRequest != "" {
			continue
		}
		live := slices.ContainsFunc(h.state.Workers, func(w *orchWorker) bool {
			return w != nil && w.Remote != nil && w.Remote.ConversationID == l.ConversationID && workerStillLive(w.Status)
		})
		if live {
			l.CancelRequest = peerRequestID("cancel", l.ConversationID)
		} else {
			l.Closed = "This Orca's orchestration state was reset."
		}
	}
}

// ---------- commands about a remote worker ----------

// dispatchRemoteWorkerCommand carries a command that names a worker on a server, or a server.
func (s *runtimeServer) dispatchRemoteWorkerCommand(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	h, r := s.orchestration, s.remoteOrchestration()
	switch req.Method {
	case "orchestration.workerList", "orchestration.requestShow":
		var p map[string]any
		_ = json.Unmarshal(req.Params, &p)
		on, _ := p["on"].(string)
		if on = strings.TrimSpace(on); on == "" {
			return nil, nil, false
		}
		srv, rpcErr := r.server(on)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		env := orcarpc.OrchestrationEnvelope{ContractVersion: orcarpc.OrchestrationContractVersion}
		params := map[string]any{}
		if run, _ := p["run"].(string); req.Method == "orchestration.workerList" && run != "" {
			// One Run: only the workers this Orca has there.
			h.mu.Lock()
			var link *remoteLink
			for _, l := range h.state.Federation.Links {
				if l.ServerID == srv.id && l.RunID == strings.TrimPrefix(run, "run:") && l.Closed == "" {
					cp := *l
					link = &cp
				}
			}
			h.mu.Unlock()
			if link == nil {
				return map[string]any{"workers": []any{}}, nil, true
			}
			env = link.envelope(s.machineLabel(ctx), "")
		}
		if v, ok := p["request"]; ok {
			params["request"] = v
		}
		var out json.RawMessage
		if err := r.call(ctx, srv, req.Method, params, env, remoteReadTimeout, &out); err != nil {
			return nil, remoteRPCError(err), true
		}
		return out, nil, true
	case "orchestration.workerStop", "orchestration.workerDockStop", "orchestration.workerShow", "orchestration.dispatchShow",
		"orchestration.workerRead", "orchestration.workerAbandon", "orchestration.workerRelease", "orchestration.workerRetain",
		"orchestration.workerKeepOpen", "orchestration.approvalAnswer":
	default:
		return nil, nil, false
	}

	selector := workerSelector(req.Params)
	h.mu.Lock()
	w := h.workerLocked(selector)
	if w == nil || w.Remote == nil {
		h.mu.Unlock()
		return nil, nil, false
	}
	cp := w.clone()
	remote := *cp.Remote
	if req.Method == "orchestration.workerShow" || req.Method == "orchestration.dispatchShow" {
		h.mu.Unlock()
		return map[string]any{"worker": cp, "dispatch": cp}, nil, true
	}
	link, rpcErr := h.remoteLinkOfLocked(w)
	h.mu.Unlock()
	switch req.Method {
	case "orchestration.workerStop", "orchestration.workerDockStop":
		out, rpcErr := s.stopRemoteWorker(ctx, cp, rpcErr)
		return out, rpcErr, true
	case "orchestration.workerAbandon":
		// Giving a worker up is this Orca's own decision; the server is told when it can be.
		if rpcErr == nil && remote.DispatchID != "" {
			err := r.call(ctx, link.server(), req.Method, map[string]any{"dispatch": remote.DispatchID},
				link.envelope(s.machineLabel(ctx), peerRequestID("abandon", cp.ID)), remoteReadTimeout, nil)
			if err != nil {
				rpcErr = remoteRPCError(err)
			}
		}
		s.settleRemoteWorker(cp.DispatchID, "abandoned")
		out := map[string]any{"ok": true, "dispatchId": cp.DispatchID}
		if rpcErr != nil {
			out["warning"] = "Abandoned here only: " + rpcErr.Message
		}
		return out, nil, true
	}
	if rpcErr != nil {
		return nil, rpcErr, true
	}
	if remote.DispatchID == "" {
		return nil, rpcError("dispatch_inactive", remote.ServerName+" has not confirmed that this worker started"), true
	}
	params := map[string]any{}
	_ = json.Unmarshal(req.Params, &params)
	for _, own := range []string{"worker", "workerId", "party", "callerTerminal", "callerTerminalToken", "callerWorktree", "callerToolToken"} {
		delete(params, own)
	}
	params["dispatch"] = remote.DispatchID
	timeout, requestID := remoteMutateTimeout, newPeerID("fwd")
	if req.Method == "orchestration.workerRead" {
		timeout, requestID = remoteReadTimeout, ""
	}
	var out json.RawMessage
	if err := r.call(ctx, link.server(), req.Method, params, link.envelope(s.machineLabel(ctx), requestID), timeout, &out); err != nil {
		return nil, remoteRPCError(err), true
	}
	if req.Method == "orchestration.workerRead" {
		return out, nil, true
	}
	h.mu.Lock()
	if w := h.workerLocked(cp.DispatchID); w != nil {
		switch req.Method {
		case "orchestration.workerKeepOpen":
			w.KeepOpen = true
		case "orchestration.workerRetain":
			w.Retained = true
		case "orchestration.workerRelease":
			w.Retained = false
		}
		w.UpdatedAt = time.Now().UnixMilli()
		cp = w.clone()
		h.saveLocked()
	}
	h.mu.Unlock()
	return map[string]any{"ok": true, "worker": cp, "server": out}, nil, true
}

func (s *runtimeServer) settleRemoteWorker(dispatchID, status string) {
	h := s.orchestration
	h.mu.Lock()
	if w := h.workerLocked(dispatchID); w != nil && w.Remote != nil {
		if status == "stopped" || status == "abandoned" {
			h.stopRequestWorkerLocked(w, status, time.Now().UnixMilli())
		}
		w.Status, w.Blocked, w.Remote.Start, w.UpdatedAt = status, false, nil, time.Now().UnixMilli()
		h.saveLocked()
	}
	h.mu.Unlock()
	s.orchestrationChanged()
}

// stopRemoteWorker stops a worker. The stop is saved first and stays owed until the server
// confirms it, so a server that is offline now stops it once it is back.
func (s *runtimeServer) stopRemoteWorker(ctx context.Context, w orchWorker, linkErr *orcarpc.RPCError) (any, *orcarpc.RPCError) {
	if linkErr != nil {
		return nil, linkErr
	}
	h, r := s.orchestration, s.remoteOrchestration()
	h.mu.Lock()
	if cur := h.workerLocked(w.DispatchID); cur != nil {
		priorMessages := len(h.state.Messages)
		h.stopRequestWorkerLocked(cur, "stopped", time.Now().UnixMilli())
		cur.Status, cur.Blocked, cur.UpdatedAt = "stopped", false, time.Now().UnixMilli()
		cur.Remote.StopRequest = newPeerID("fwd")
		if err := h.saveLockedErr(); err != nil {
			h.state.Messages = h.state.Messages[:priorMessages]
			cur.Status, cur.Remote.StopRequest = w.Status, w.Remote.StopRequest
			h.mu.Unlock()
			return nil, rpcError("runtime_error", "Could not record the stop: "+err.Error())
		}
	}
	h.mu.Unlock()
	out := map[string]any{"ok": true, "stopped": true, "dispatchId": w.DispatchID, "server": w.Remote.ServerName}
	err := r.sendStop(context.WithoutCancel(ctx), w.DispatchID)
	var refused *orcarpc.RPCError
	if errors.As(err, &refused) {
		h.mu.Lock()
		if cur := h.workerLocked(w.DispatchID); cur != nil && cur.Status == "stopped" {
			cur.Status = w.Status
			h.saveLocked()
		}
		h.mu.Unlock()
		return nil, refused
	}
	if err != nil || w.Remote.DispatchID == "" {
		out["state"] = "stop_requested"
		out["next"] = w.Remote.ServerName + " has not confirmed the stop. This Orca keeps asking until it does; do not start a replacement in the same workspace before then."
		r.kick()
	}
	s.orchestrationChanged()
	return out, nil
}

func (r *remoteOrchestration) sendStop(ctx context.Context, dispatchID string) error {
	h := r.s.orchestration
	h.mu.Lock()
	w := h.workerLocked(dispatchID)
	if w == nil || w.Remote == nil || w.Remote.StopRequest == "" || w.Remote.DispatchID == "" {
		h.mu.Unlock()
		return nil
	}
	link, rpcErr := h.remoteLinkOfLocked(w)
	requestID, remoteID := w.Remote.StopRequest, w.Remote.DispatchID
	h.mu.Unlock()
	if rpcErr != nil {
		return rpcErr
	}
	err := r.call(ctx, link.server(), "orchestration.workerStop", map[string]any{"dispatch": remoteID},
		link.envelope(r.s.machineLabel(ctx), requestID), remoteStopTimeout, nil)
	var refused *orcarpc.RPCError
	if err != nil && !errors.As(err, &refused) {
		return err
	}
	if refused != nil && refused.Code == "not_found" {
		err = nil // it is gone there, which is what was asked
	}
	h.mu.Lock()
	if w := h.workerLocked(dispatchID); w != nil && w.Remote != nil && w.Remote.StopRequest == requestID {
		w.Remote.StopRequest = ""
		h.saveLocked()
	}
	h.mu.Unlock()
	return err
}

// ---------- what is owed to a server ----------

func (r *remoteOrchestration) sendOwed(ctx context.Context, serverID string) error {
	h := r.s.orchestration
	var starts, stops []string
	var cancels []remoteLink
	var mail []orchMessage
	h.mu.Lock()
	for _, w := range h.state.Workers {
		if w == nil || w.Remote == nil || w.Remote.ServerID != serverID {
			continue
		}
		if l := h.linkLocked(w.Remote.ConversationID); l == nil || l.Closed != "" {
			continue
		}
		if w.Remote.Start != nil {
			starts = append(starts, w.DispatchID)
		} else if w.Remote.StopRequest != "" && w.Remote.DispatchID != "" {
			stops = append(stops, w.DispatchID)
		}
	}
	for _, l := range h.state.Federation.Links {
		if l.ServerID == serverID && l.Closed == "" && l.CancelRequest != "" {
			cancels = append(cancels, *l)
		}
	}
	for _, m := range h.state.Messages {
		if h.outboxServerLocked(m) == serverID {
			mail = append(mail, *m)
		}
	}
	h.mu.Unlock()

	mail = slices.DeleteFunc(mail, func(m orchMessage) bool {
		if m.CreatedAt >= time.Now().Add(-remoteListenFor).UnixMilli() {
			return false
		}
		if r.claim(m.ID) {
			defer r.release(m.ID)
			h.mu.Lock()
			if cur := h.messageLocked(m.ID); cur != nil {
				cur.Relayed = true
			}
			h.mu.Unlock()
			r.mailRefused(ctx, m, "The server could not be reached for a week. This Orca stopped trying.")
		}
		return true
	})
	var refused *orcarpc.RPCError
	for _, id := range starts {
		if !r.claim(id) {
			continue
		}
		err := r.sendStart(ctx, id)
		r.release(id)
		if errors.As(err, &refused) {
			// Its starter was told it was still open; tell it how that ended.
			h.mu.Lock()
			var wake []orchMessage
			if w := h.workerLocked(id); w != nil && w.Remote != nil && w.Status == "failed" {
				wake = append(wake, r.failWorkerLocked(w, "It could not start on "+w.Remote.ServerName+": "+refused.Message))
				h.saveLocked()
			}
			h.mu.Unlock()
			r.told(ctx, wake)
		} else if err != nil {
			return err
		} else {
			r.s.orchestrationChanged()
		}
	}
	for _, id := range stops {
		if err := r.sendStop(ctx, id); err != nil && !errors.As(err, &refused) {
			return err
		}
	}
	for _, l := range cancels {
		var answer struct {
			Remaining int `json:"remaining"`
		}
		err := r.call(ctx, l.server(), "orchestration.peerRunCancel", map[string]any{},
			l.envelope(r.s.machineLabel(ctx), l.CancelRequest), 2*remoteStopTimeout, &answer)
		if err != nil && !errors.As(err, &refused) {
			return err
		}
		h.mu.Lock()
		if cur := h.linkLocked(l.ConversationID); cur != nil {
			if err == nil && answer.Remaining > 0 {
				cur.CancelRequest = newPeerID("fwd") // ask again about the rest
			} else {
				cur.Closed, cur.CancelRequest = "This Orca's orchestration state was reset.", ""
			}
			h.saveLocked()
		}
		h.mu.Unlock()
		if err == nil && answer.Remaining > 0 {
			return errors.New("workers are still stopping")
		}
	}
	for _, m := range mail {
		if !r.claim(m.ID) {
			continue
		}
		_, err := r.sendMail(ctx, m.ID)
		r.release(m.ID)
		if errors.As(err, &refused) {
			r.mailRefused(ctx, m, refused.Message)
		} else if err != nil {
			return err
		}
	}
	return nil
}
