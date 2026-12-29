package orcadserver

// The server side of a Run another Orca coordinates. A call for such a Run carries its
// orchestrationPeerRun envelope and comes from a server pairing. Its caller acts as that Run's
// coordinator, under the address peer:<conversation>, and reaches only the workers of that Run.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const peerPullWaitMax = 25 * time.Second

// peerStart marks a worker-start asked for by the paired Orca that coordinates run.
type peerStart struct {
	address string
	runID   string
}

// peerKeyOf is the paired device behind a call from another Orca. Only a server pairing may
// coordinate or mail here: a phone's pairing cannot.
func peerKeyOf(principal *paired.Principal) (string, *orcarpc.RPCError) {
	if principal == nil || principal.Scope != "runtime" || principal.Delegated || principal.DeviceID == "" {
		return "", rpcError("mail_requires_server_pairing", "Only an Orca paired to this one as a server can do this")
	}
	return principal.DeviceID, nil
}

func (s *runtimeServer) dispatchPeerOrchestration(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "orchestration.peerMailPull", "orchestration.peerMailAck", "orchestration.peerMailDeliver", "orchestration.peerRunCancel":
	case "orchestration.requestShow":
		if principal == nil {
			return nil, nil, false
		}
	default:
		if req.PeerRun == nil {
			return nil, nil, false
		}
	}
	key, rpcErr := peerKeyOf(principal)
	if rpcErr != nil {
		if req.Method == "orchestration.requestShow" {
			return nil, nil, false
		}
		return nil, rpcErr, true
	}
	var out any
	switch req.Method {
	case "orchestration.peerMailPull":
		out, rpcErr = s.peerMailPull(ctx, key, req.Params)
	case "orchestration.peerMailAck":
		out, rpcErr = s.peerMailAck(key, req.Params)
	case "orchestration.peerMailDeliver":
		out, rpcErr = s.peerMailDeliver(ctx, key, req.Params)
	case "orchestration.requestShow":
		out, rpcErr = s.peerRequestShow(key, req.Params)
	default:
		if req.PeerRun == nil {
			return nil, rpcError("invalid_argument", "This call needs the Run it is for"), true
		}
		var run peerRun
		if run, rpcErr = s.admitPeerRun(key, *req.PeerRun); rpcErr == nil {
			out, rpcErr = s.peerRunCommand(ctx, run, req)
		}
	}
	return out, rpcErr, true
}

// admitPeerRun finds the Run a conversation carries, or opens it. A conversation stays with the
// pairing and the home Run that opened it.
func (s *runtimeServer) admitPeerRun(key string, wire orcarpc.OrchestrationPeerRun) (peerRun, *orcarpc.RPCError) {
	if !peerConversationID.MatchString(wire.ConversationID) || strings.TrimSpace(wire.RunID) == "" || len(wire.RunID) > 200 {
		return peerRun{}, rpcError("invalid_argument", "Invalid orchestrationPeerRun")
	}
	h := s.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	if run := h.peerRunLocked(wire.ConversationID); run != nil {
		if run.PeerKey != key || run.HomeRunID != wire.RunID {
			return peerRun{}, rpcError("request_mismatch", "This conversation belongs to another Run")
		}
		return *run, nil
	}
	if h.peerMailLocked(wire.ConversationID) != nil {
		return peerRun{}, rpcError("request_mismatch", "This conversation carries mail, not a Run")
	}
	now := time.Now().UnixMilli()
	h.forgetOldPeersLocked(now)
	label := firstNonempty(peerLine(wire.Label), "a paired computer")
	run := &peerRun{
		ConversationID: wire.ConversationID, PeerKey: key, HomeRunID: wire.RunID,
		RunID: newOrchID("run"), Label: label, CreatedAt: now,
	}
	h.state.Federation.PeerRuns = append(h.state.Federation.PeerRuns, run)
	h.state.Runs = append(h.state.Runs, &orchRun{
		ID: run.RunID, Title: "Coordinated from " + label, Party: "default", Status: "active", CreatedAt: now, UpdatedAt: now,
	})
	if err := h.saveLockedErr(); err != nil {
		return peerRun{}, rpcError("runtime_error", "Could not record the Run: "+err.Error())
	}
	return *run, nil
}

// peerLine is a name from another computer, made safe to show on one line.
func peerLine(v string) string { return sanitizeSingleLineNote(v, 120) }

// peerRunCommand runs one command for the home of run.
func (s *runtimeServer) peerRunCommand(ctx context.Context, run peerRun, req localrpc.Request) (any, *orcarpc.RPCError) {
	switch req.Method {
	case "orchestration.workerStart", "orchestration.dispatch":
		return s.answerPeerRequest(ctx, run, req, func(ctx context.Context) (any, *orcarpc.RPCError) {
			return s.peerWorkerStart(ctx, run, req.Params)
		})
	case "orchestration.send", "orchestration.reply":
		return s.answerPeerRequest(ctx, run, req, func(ctx context.Context) (any, *orcarpc.RPCError) {
			return s.peerWorkerSend(ctx, run, req.Method, req.Params)
		})
	case "orchestration.peerRunCancel":
		return s.answerPeerRequest(ctx, run, req, func(ctx context.Context) (any, *orcarpc.RPCError) {
			return s.peerRunCancel(ctx, run)
		})
	case "orchestration.workerList":
		workers := []*orchWorker{}
		h := s.orchestration
		h.mu.Lock()
		for _, w := range h.state.Workers {
			if w.RunID == run.RunID {
				cp := w.clone()
				cp.PeerReported = ""
				workers = append(workers, &cp)
			}
		}
		h.mu.Unlock()
		return map[string]any{"workers": workers}, nil
	case "orchestration.workerStop", "orchestration.workerDockStop", "orchestration.workerShow", "orchestration.dispatchShow",
		"orchestration.workerRead", "orchestration.workerAbandon", "orchestration.workerRelease", "orchestration.workerRetain",
		"orchestration.workerKeepOpen", "orchestration.approvalAnswer":
		dispatchID, rpcErr := s.peerRunDispatch(run, workerSelector(req.Params))
		if rpcErr != nil {
			return nil, rpcErr
		}
		// Rebuilt from what the command needs: nothing else a peer sent speaks for a local caller.
		var p struct {
			Prompt     string `json:"prompt,omitempty"`
			ApprovalID string `json:"approvalId,omitempty"`
			Decision   string `json:"decision,omitempty"`
			Reason     string `json:"reason,omitempty"`
			Note       string `json:"note,omitempty"`
			Dispatch   string `json:"dispatch"`
		}
		_ = json.Unmarshal(req.Params, &p)
		p.Dispatch = dispatchID
		if id := firstNonempty(p.ApprovalID, p.Prompt); req.Method == "orchestration.approvalAnswer" && id != "" && !s.approvalOf(id, dispatchID) {
			return nil, rpcError("not_found", "Approval not found in this Run: "+id)
		}
		local := localRequest(req.Method, p)
		call := func(ctx context.Context) (any, *orcarpc.RPCError) {
			out, rpcErr, _ := s.dispatchOrchestration(ctx, nil, local)
			return out, rpcErr
		}
		switch req.Method {
		case "orchestration.workerShow", "orchestration.dispatchShow", "orchestration.workerRead":
			return call(ctx)
		}
		return s.answerPeerRequest(ctx, run, req, call)
	}
	return nil, rpcError("unsupported", "A paired Orca cannot run "+req.Method+" here")
}

func (s *runtimeServer) approvalOf(id, dispatchID string) bool {
	h := s.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.ContainsFunc(h.state.Approvals, func(a *orchApproval) bool {
		return (a.ID == id || a.PromptID == id) && a.DispatchID == dispatchID
	})
}

// peerRunDispatch checks that a worker belongs to the Run the call is for.
func (s *runtimeServer) peerRunDispatch(run peerRun, selector string) (string, *orcarpc.RPCError) {
	h := s.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	w := h.workerLocked(selector)
	if w == nil || w.RunID != run.RunID || w.Remote != nil {
		return "", rpcError("not_found", "Dispatch not found in this Run: "+selector)
	}
	return w.DispatchID, nil
}

// answerPeerRequest runs a mutation once per request id. The home retries one whose answer it
// lost: it gets the first answer, or waits for the attempt still running.
func (s *runtimeServer) answerPeerRequest(ctx context.Context, run peerRun, req localrpc.Request, call func(context.Context) (any, *orcarpc.RPCError)) (any, *orcarpc.RPCError) {
	if req.RequestID == "" {
		return call(context.WithoutCancel(ctx))
	}
	if len(req.RequestID) > 200 {
		return nil, rpcError("invalid_argument", "Invalid request id")
	}
	h := s.orchestration
	key := run.ConversationID + "\n" + req.RequestID
	for {
		h.mu.Lock()
		if running := h.peerInflight[key]; running != nil {
			h.mu.Unlock()
			select {
			case <-running:
				continue
			case <-ctx.Done():
				return nil, rpcError("runtime_timeout", "The request is still running")
			}
		}
		rec := h.peerRequestLocked(key)
		if rec != nil && rec.Method != req.Method {
			h.mu.Unlock()
			return nil, rpcError("request_mismatch", "This request id was used for another command")
		}
		if rec != nil && rec.Done {
			result, rpcErr := rec.Result, rec.Error
			h.mu.Unlock()
			return result, rpcErr
		}
		if rec != nil && (req.Method == "orchestration.workerStart" || req.Method == "orchestration.dispatch") {
			// This Orca stopped in the middle of it. Starting again could leave two agents: the
			// answer is the worker it got to, or that there is none.
			rec.Done = true
			if w := h.startedForLocked(run, req.Params, rec.CreatedAt); w != nil {
				rec.Result = mustJSON(map[string]any{
					"dispatchId": w.DispatchID, "taskId": w.TaskID, "agent": w.Agent, "state": "ready",
					"run": map[string]any{"id": run.RunID}, "worktree": map[string]any{"id": w.WorktreeID, "created": w.CreatedWorktree},
				})
			} else {
				rec.Error = rpcError("start_interrupted", "Orca on the server stopped while starting this worker. Start it again.")
			}
			result, rpcErr := rec.Result, rec.Error
			h.saveLocked()
			h.mu.Unlock()
			return result, rpcErr
		}
		if rec == nil {
			rec = &peerRequest{Key: key, Method: req.Method, CreatedAt: time.Now().UnixMilli()}
			f := &h.state.Federation
			f.Requests = append(f.Requests, rec)
			// Counted for each Run, so a busy one never drops an answer another still has to ask for.
			own := func(r *peerRequest) bool { return strings.HasPrefix(r.Key, run.ConversationID+"\n") }
			kept := 0
			for _, r := range f.Requests {
				if own(r) {
					kept++
				}
			}
			f.Requests = slices.DeleteFunc(f.Requests, func(r *peerRequest) bool {
				drop := kept > peerRequestsKept && own(r) && r.Done
				if drop {
					kept--
				}
				return drop
			})
			if err := h.saveLockedErr(); err != nil {
				f.Requests = slices.DeleteFunc(f.Requests, func(r *peerRequest) bool { return r == rec })
				h.mu.Unlock()
				return nil, rpcError("runtime_error", "Could not record the request: "+err.Error())
			}
		}
		if h.peerInflight == nil {
			h.peerInflight = map[string]chan struct{}{}
		}
		done := make(chan struct{})
		h.peerInflight[key] = done
		h.mu.Unlock()

		// The caller's connection may drop meanwhile; the answer waits for its retry.
		out, rpcErr := call(context.WithoutCancel(ctx))
		raw, err := json.Marshal(out)
		if err != nil && rpcErr == nil {
			rpcErr = rpcError("runtime_error", "Could not encode the answer")
		}
		h.mu.Lock()
		rec.Done, rec.Error = true, rpcErr
		if rpcErr == nil {
			rec.Result = raw
		}
		h.saveLocked()
		delete(h.peerInflight, key)
		close(done)
		h.mu.Unlock()
		if rpcErr != nil {
			return nil, rpcErr
		}
		return json.RawMessage(raw), nil
	}
}

// startedForLocked is the worker an interrupted start had already recorded.
func (h *orchestrationHub) startedForLocked(run peerRun, params json.RawMessage, since int64) *orchWorker {
	var p struct {
		AdoptTaskID string `json:"adoptTaskId"`
	}
	if json.Unmarshal(params, &p) != nil || p.AdoptTaskID == "" {
		return nil
	}
	for _, w := range h.state.Workers {
		if w != nil && w.RunID == run.RunID && w.TaskID == p.AdoptTaskID && w.CreatedAt >= since {
			return w
		}
	}
	return nil
}

func (h *orchestrationHub) peerRequestLocked(key string) *peerRequest {
	for _, r := range h.state.Federation.Requests {
		if r.Key == key {
			return r
		}
	}
	return nil
}

// peerRequestShow answers request-show for a request this peer sent.
func (s *runtimeServer) peerRequestShow(key string, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Request string `json:"request"`
	}
	_ = json.Unmarshal(raw, &p)
	h := s.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, run := range h.state.Federation.PeerRuns {
		if run.PeerKey != key {
			continue
		}
		if r := h.peerRequestLocked(run.ConversationID + "\n" + strings.TrimSpace(p.Request)); r != nil {
			state := "running"
			if r.Done {
				state = "completed"
				if r.Error != nil {
					state = "failed"
				}
			}
			return map[string]any{"request": map[string]any{
				"id": p.Request, "method": r.Method, "state": state, "result": r.Result, "error": r.Error, "createdAt": r.CreatedAt,
			}}, nil
		}
	}
	return map[string]any{"request": nil}, nil
}

// peerWorkerStart starts a worker for the home of run, which names its own Task.
func (s *runtimeServer) peerWorkerStart(ctx context.Context, run peerRun, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var p workerStartParams
	if json.Unmarshal(raw, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid worker-start parameters")
	}
	// Nothing here speaks for a chat or terminal of this computer.
	p.On, p.Item, p.Run, p.CallerTerminal, p.CallerWorktree, p.CallerToolToken = "", "", "", "", "", ""
	p.Task, p.TaskID = "", "" // it names its Task with adoptTaskId, never one of this Orca's
	h := s.orchestration
	h.mu.Lock()
	if cur := h.peerRunLocked(run.ConversationID); cur == nil || cur.Closed {
		h.mu.Unlock()
		return nil, rpcError("run_closed", "The Orca that coordinates this Run gave it up")
	}
	if h.peerStarting == nil {
		h.peerStarting = map[string]int{}
	}
	h.peerStarting[run.ConversationID]++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.peerStarting[run.ConversationID]--; h.peerStarting[run.ConversationID] <= 0 {
			delete(h.peerStarting, run.ConversationID)
		}
	}()
	p.peer = &peerStart{address: peerAddress(run.ConversationID), runID: run.RunID}
	if p.RetryOf != "" {
		dispatchID, rpcErr := s.peerRunDispatch(run, p.RetryOf)
		if rpcErr != nil {
			return nil, rpcErr
		}
		p.RetryOf = dispatchID
	}
	switch strings.TrimSpace(p.Worktree) {
	case "current", "active":
		return nil, rpcError("invalid_argument", "`current` is not a workspace on the server; pass its exact selector, or new-child or new-top-level with --repo")
	case "":
		if p.RetryOf == "" {
			return nil, rpcError("invalid_argument", "A start on a server needs --worktree: its exact selector, or new-child or new-top-level with --repo")
		}
	}
	out, rpcErr := s.startWorker(ctx, p)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if receipt, ok := out.(map[string]any); ok {
		receipt["run"] = map[string]any{"id": run.RunID}
		receipt["state"] = "ready"
		if wt, ok := receipt["worktree"].(map[string]any); ok && wt["created"] == true {
			receipt["effects"] = []map[string]any{{"kind": "worktree", "id": wt["id"]}}
		}
	}
	return out, nil
}

// peerWorkerSend passes the coordinator's mail to a worker of its Run, or its answer to one.
func (s *runtimeServer) peerWorkerSend(ctx context.Context, run peerRun, method string, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var in struct {
		To        string `json:"to"`
		ID        string `json:"id"`
		ReplyTo   string `json:"replyTo"`
		Type      string `json:"type"`
		Subject   string `json:"subject"`
		Body      string `json:"body"`
		Interrupt bool   `json:"interrupt"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return nil, rpcError("invalid_argument", "Invalid message parameters")
	}
	address := peerAddress(run.ConversationID)
	p := orchSendParams{Type: in.Type, Subject: in.Subject, Body: in.Body, Interrupt: in.Interrupt, peer: address}
	if method == "orchestration.reply" {
		p.ID = firstNonempty(in.ID, in.ReplyTo)
		h := s.orchestration
		h.mu.Lock()
		orig := h.messageLocked(p.ID)
		ours := orig != nil && orig.To == address
		h.mu.Unlock()
		if !ours {
			return nil, rpcError("not_found", "Message not found in this Run: "+p.ID)
		}
		return s.sendOrchestrationMail(ctx, method, p)
	}
	if in.Type == "worker_done" {
		return nil, rpcError("invalid_argument", "Only the worker itself reports worker_done")
	}
	if !strings.HasPrefix(in.To, "dispatch:") {
		return nil, rpcError("invalid_argument", "A coordinator on another computer addresses a worker as dispatch:<id>")
	}
	dispatchID, rpcErr := s.peerRunDispatch(run, in.To)
	if rpcErr != nil {
		return nil, rpcErr
	}
	p.To = "dispatch:" + dispatchID
	return s.sendOrchestrationMail(ctx, method, p)
}

// peerRunCancel stops every live worker of a Run its home gave up. A start still under way has no
// worker to stop yet: it counts as remaining, and the home asks again.
func (s *runtimeServer) peerRunCancel(ctx context.Context, run peerRun) (any, *orcarpc.RPCError) {
	h := s.orchestration
	var live []string
	h.mu.Lock()
	if cur := h.peerRunLocked(run.ConversationID); cur != nil && !cur.Closed {
		cur.Closed = true
		if err := h.saveLockedErr(); err != nil {
			cur.Closed = false
			h.mu.Unlock()
			return nil, rpcError("runtime_error", "Could not close the Run: "+err.Error())
		}
	}
	remaining := h.peerStarting[run.ConversationID]
	for _, w := range h.state.Workers {
		if w.RunID == run.RunID && w.Remote == nil && workerStillLive(w.Status) && w.Status != "closed" {
			live = append(live, w.DispatchID)
		}
	}
	h.mu.Unlock()
	for _, id := range live {
		if _, rpcErr, _ := s.dispatchOrchestration(ctx, nil, localRequest("orchestration.workerStop", map[string]any{"dispatch": id})); rpcErr != nil {
			return nil, rpcErr
		}
	}
	return map[string]any{"stopped": len(live), "remaining": remaining}, nil
}

// ---------- pull and acknowledge ----------

// peerOwnsLocked: only the pairing that opened a conversation reads or clears it.
func (h *orchestrationHub) peerOwnsLocked(key, conversationID string) bool {
	if run := h.peerRunLocked(conversationID); run != nil {
		return run.PeerKey == key
	}
	c := h.peerMailLocked(conversationID)
	return c != nil && !c.Home && c.PeerKey == key
}

// peerItemsLocked is the next page for a peer: each conversation in its own order, taking turns
// so a busy one does not hold back the rest.
func (h *orchestrationHub) peerItemsLocked(key string, holdBack []string) []*peerQueueItem {
	var order []string
	byConversation := map[string][]*peerQueueItem{}
	for _, item := range h.state.Federation.Queue {
		if slices.Contains(holdBack, item.ConversationID) {
			continue
		}
		if _, known := byConversation[item.ConversationID]; !known {
			if !h.peerOwnsLocked(key, item.ConversationID) {
				continue
			}
			order = append(order, item.ConversationID)
		}
		byConversation[item.ConversationID] = append(byConversation[item.ConversationID], item)
	}
	out := []*peerQueueItem{}
	size := 0
	for i := 0; ; i++ {
		more := false
		for _, id := range order {
			if i >= len(byConversation[id]) {
				continue
			}
			item := byConversation[id][i]
			if size += len(item.Payload); len(out) > 0 && (len(out) >= peerPullPage || size > peerPullBytesMax) {
				return out
			}
			out, more = append(out, item), true
		}
		if !more {
			return out
		}
	}
}

func (s *runtimeServer) peerMailPull(ctx context.Context, key string, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		WaitMs   float64  `json:"waitMs"`
		HoldBack []string `json:"holdBack"`
	}
	_ = json.Unmarshal(raw, &p)
	wait := min(time.Duration(max(p.WaitMs, 0))*time.Millisecond, peerPullWaitMax)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	h := s.orchestration
	for {
		h.mu.Lock()
		items := h.peerItemsLocked(key, p.HoldBack)
		queued := h.peerSignalLocked()
		h.mu.Unlock()
		if len(items) > 0 || wait <= 0 {
			return map[string]any{"items": items}, nil
		}
		select {
		case <-queued:
		case <-timer.C:
			wait = 0
		case <-ctx.Done():
			return map[string]any{"items": items}, nil
		}
	}
}

func (s *runtimeServer) peerMailAck(key string, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Acknowledgments []struct {
			ConversationID  string `json:"conversationId"`
			ThroughSequence int64  `json:"throughSequence"`
		} `json:"acknowledgments"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid acknowledgment")
	}
	h := s.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	through := map[string]int64{}
	for _, ack := range p.Acknowledgments {
		if h.peerOwnsLocked(key, ack.ConversationID) {
			through[ack.ConversationID] = max(through[ack.ConversationID], ack.ThroughSequence)
		}
	}
	f := &h.state.Federation
	before := len(f.Queue)
	f.Queue = slices.DeleteFunc(f.Queue, func(item *peerQueueItem) bool {
		return item.Sequence <= through[item.ConversationID]
	})
	cleared := before - len(f.Queue)
	if cleared > 0 {
		h.saveLocked()
	}
	return map[string]any{"acknowledged": cleared}, nil
}

// ---------- mail from an agent of another Orca ----------

type peerDeliverParams struct {
	ConversationID string          `json:"conversationId"`
	MessageID      string          `json:"messageId"`
	To             string          `json:"to"`
	SenderLabel    string          `json:"senderLabel"`
	Subject        string          `json:"subject"`
	Body           string          `json:"body,omitempty"`
	Type           string          `json:"type,omitempty"`
	ReplyTo        string          `json:"replyTo,omitempty"`
	Chat           string          `json:"chat,omitempty"`
	Item           string          `json:"item,omitempty"`
	Attachments    []string        `json:"attachments,omitempty"`
	Sender         *wirePeerSender `json:"sender,omitempty"`
}

var peerDeliverTypes = map[string]bool{"status": true, "handoff": true, "question": true, "dispatch": true, "merge_ready": true}

// peerMailRecipientError refuses the addresses that name something of one Run's home.
func peerMailRecipientError(to string) *orcarpc.RPCError {
	if strings.HasPrefix(to, "term_") || strings.HasPrefix(to, botMailboxPrefix) || strings.HasPrefix(to, "bot:") {
		return nil
	}
	return rpcError("invalid_argument", "Mail to another server goes to term_…, orca_session_id:… or bot:<name>, not "+to+". Nothing was sent.")
}

// peerMailDeliver stores one message from an agent of a paired Orca, once, and delivers it as
// this Orca delivers its own mail.
func (s *runtimeServer) peerMailDeliver(ctx context.Context, key string, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var in peerDeliverParams
	if json.Unmarshal(raw, &in) != nil || !peerConversationID.MatchString(in.ConversationID) || !peerMessageID.MatchString(in.MessageID) {
		return nil, rpcError("invalid_argument", "Invalid peer mail")
	}
	in.To = strings.TrimSpace(in.To)
	if rpcErr := peerMailRecipientError(in.To); rpcErr != nil {
		return nil, rpcErr
	}
	in.Type = firstNonempty(in.Type, "status")
	if !peerDeliverTypes[in.Type] {
		return nil, rpcError("invalid_argument", "Mail to another server takes --type status, handoff, question, dispatch or merge_ready")
	}
	address := peerAddress(in.ConversationID)
	h := s.orchestration
	stored := func() (any, *orcarpc.RPCError, bool) {
		if h.peerRunLocked(in.ConversationID) != nil {
			return nil, rpcError("request_mismatch", "This conversation carries a Run, not mail"), true
		}
		if c := h.peerMailLocked(in.ConversationID); c != nil && (c.Home || c.PeerKey != key) {
			return nil, rpcError("request_mismatch", "This conversation belongs to another pairing"), true
		}
		if m := h.messageLocked(in.MessageID); m != nil {
			if m.From != address {
				return nil, rpcError("request_mismatch", "This message id is taken"), true
			}
			return map[string]any{"message": map[string]any{"id": m.ID, "to": m.To}}, nil, true
		}
		return nil, nil, false
	}
	h.peerDeliverMu.Lock()
	unlock := sync.OnceFunc(h.peerDeliverMu.Unlock)
	defer unlock()
	h.mu.Lock()
	out, rpcErr, done := stored()
	h.mu.Unlock()
	if done {
		return out, rpcErr
	}
	for _, path := range in.Attachments {
		in.Body = strings.TrimSpace(in.Body + "\n[Attached file: " + path + "]")
	}
	p := orchSendParams{To: in.To, Type: in.Type, Subject: in.Subject, Body: in.Body, Chat: in.Chat, Item: in.Item, peer: address}
	if rpcErr := s.prepareBotMail(ctx, "orchestration.send", &p, address); rpcErr != nil {
		return nil, rpcErr
	}
	if p.BotID == "" {
		if rpcErr := s.peerMailTakes(ctx, in.To); rpcErr != nil {
			return nil, rpcErr
		}
	}
	typ := p.Type
	if in.ReplyTo != "" && typ == "status" {
		typ = "answer"
	}
	now := time.Now().UnixMilli()
	msg := &orchMessage{
		ID: in.MessageID, From: address, To: p.To, Type: typ, Subject: in.Subject, Body: strings.TrimSpace(in.Body),
		ReplyTo: in.ReplyTo, CreatedAt: now, BotID: p.BotID, ItemNumber: p.ItemNumber,
		SenderVerified: true, SenderTrusted: true, Read: p.ItemRecorded, Woken: p.ItemRecorded,
	}
	name, machine := firstNonempty(s.peerPartyName(ctx, p.To, p.BotID), p.To), s.machineLabel(ctx)
	h.mu.Lock()
	c := h.peerMailLocked(in.ConversationID)
	if c == nil {
		c = &peerMailConversation{ConversationID: in.ConversationID, PeerKey: key, UsedAt: now}
		h.state.Federation.Mail = append(h.state.Federation.Mail, c)
	}
	c.LocalParty, c.LocalLabel, c.UsedAt = p.To, name+" on "+machine, now
	h.forgetOldPeersLocked(now)
	c.RemoteLabel = firstNonempty(peerLine(in.SenderLabel), "an agent on a paired computer")
	h.state.Messages = append(h.state.Messages, msg)
	err := h.saveLockedErr()
	if err != nil {
		h.state.Messages = slices.DeleteFunc(h.state.Messages, func(m *orchMessage) bool { return m == msg })
	}
	cp := *msg
	h.mu.Unlock()
	if err != nil {
		return nil, rpcError("runtime_error", "Could not store the message: "+err.Error())
	}
	unlock()
	receipt := map[string]any{"message": map[string]any{"id": msg.ID, "to": msg.To}}
	if p.ItemRecorded {
		return receipt, nil // kept on the item; nothing wakes the bot for it
	}
	delivery, hold := s.deliverMail(ctx, cp, nil)
	if delivery == "held" {
		hold = firstNonempty(hold, "the bot is paused or has taken its mail turns for this hour")
	}
	if hold != "" {
		receipt["warnings"] = []map[string]string{{
			"code": "recipient_delivery_held", "recipient": cp.To, "message": "Queued: " + hold + ".",
		}}
	}
	return receipt, nil
}

// peerMailTakes: an agent that is no bot takes mail from another Orca only while it exists, and
// not while it works on a Task whose coordinator speaks for it.
func (s *runtimeServer) peerMailTakes(ctx context.Context, to string) *orcarpc.RPCError {
	if sid, ok := strings.CutPrefix(to, botMailboxPrefix); ok {
		exists := false
		if m := s.agentSessions; m != nil {
			m.mu.Lock()
			exists = m.sessions[sid] != nil
			m.mu.Unlock()
		}
		if !exists {
			return rpcError("not_found", "No such chat on this server: "+to+". Nothing was delivered.")
		}
		to = firstNonempty(s.workerTerminalOfSession(sid), to)
	}
	h := s.orchestration
	h.mu.Lock()
	w := h.workerLocked(to)
	busy := w != nil && w.Status == "running"
	chatWorker := w != nil && w.WorkerSessionID != ""
	h.mu.Unlock()
	if busy {
		return rpcError("forbidden", "That agent is working on a Task; message the Task's coordinator instead. Nothing was delivered.")
	}
	if !strings.HasPrefix(to, "term_") || chatWorker {
		return nil
	}
	views, ok := s.liveTerminals(ctx)
	if _, live := views[to]; !ok || !live {
		return rpcError("not_found", "No such terminal on this server: "+to+". Nothing was delivered.")
	}
	return nil
}

// peerPartyName names an agent of this Orca for people on another one.
func (s *runtimeServer) peerPartyName(ctx context.Context, address, botID string) string {
	if sid, ok := strings.CutPrefix(address, botMailboxPrefix); ok && botID == "" {
		botID = s.botOfChat(sid)
	}
	if botID != "" {
		return peerLine(s.botNameByID(ctx, botID))
	}
	if sid, ok := strings.CutPrefix(address, botMailboxPrefix); ok && s.agentSessions != nil {
		s.agentSessions.mu.Lock()
		defer s.agentSessions.mu.Unlock()
		if rec := s.agentSessions.sessions[sid]; rec != nil {
			return peerLine(firstNonempty(rec.Title, "A chat"))
		}
	}
	if address == coordinatorMailbox || address == "" {
		return "The coordinator"
	}
	return address
}

// machineLabel is the name this computer goes by.
func (s *runtimeServer) machineLabel(ctx context.Context) string {
	var configured string
	_ = json.Unmarshal(s.readSettingsMap(ctx)["machineName"], &configured)
	return firstNonempty(peerLine(configured), peerLine(computerName()), fmt.Sprintf("Orca %s", s.id))
}
