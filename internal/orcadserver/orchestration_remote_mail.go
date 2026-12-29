package orcadserver

// Mail between this Orca and the servers it is paired to: what workers there report, and messages
// to agents and bots there (`send --on`) with their answers.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

const remoteDeliverTimeout = 15 * time.Second

// ---------- pull ----------

// pull waits for what a server queued for this Orca, stores it and then acknowledges it: a crash
// in between brings the same items again, and each is taken once by its sequence.
func (r *remoteOrchestration) pull(ctx context.Context, serverID string) error {
	srv, rpcErr := r.server(serverID)
	if rpcErr != nil {
		return rpcErr
	}
	env := orcarpc.OrchestrationEnvelope{ContractVersion: orcarpc.OrchestrationContractVersion}
	var page struct {
		Items []peerQueueItem `json:"items"`
	}
	began := time.Now()
	err := r.call(ctx, srv, "orchestration.peerMailPull", map[string]any{"waitMs": remotePullWait.Milliseconds()}, env, remotePullTimeout, &page)
	if err != nil {
		return err
	}
	if len(page.Items) == 0 {
		if time.Since(began) < time.Second {
			return errors.New("the server did not wait for mail") // never pull in a tight loop
		}
		return nil
	}
	acks, wake, reopened, err := r.importItems(ctx, srv, page.Items)
	if err != nil {
		return err
	}
	for _, dispatchID := range reopened {
		r.s.reopenBotWork(ctx, dispatchID)
	}
	for _, msg := range wake {
		r.s.deliverMail(ctx, msg, nil)
	}
	r.s.orchestrationChanged()
	return r.call(ctx, srv, "orchestration.peerMailAck", map[string]any{"acknowledgments": acks}, env, remoteReadTimeout, nil)
}

type peerAck struct {
	ConversationID  string `json:"conversationId"`
	ThroughSequence int64  `json:"throughSequence"`
}

func (r *remoteOrchestration) importItems(ctx context.Context, srv remoteServer, items []peerQueueItem) (acks []peerAck, wake []orchMessage, reopened []string, err error) {
	h := r.s.orchestration
	through := map[string]int64{}
	h.mu.Lock()
	defer h.mu.Unlock()
	messages := len(h.state.Messages)
	for _, item := range items {
		through[item.ConversationID] = max(through[item.ConversationID], item.Sequence)
		// A server speaks only for conversations opened with it.
		if l := h.linkLocked(item.ConversationID); l != nil && l.ServerID == srv.id && l.Closed == "" {
			if item.Sequence <= l.LastSequence {
				continue
			}
			l.LastSequence = item.Sequence
			switch item.Kind {
			case peerKindWorkerMail:
				h.importWorkerMailLocked(r.s, l, item)
			case peerKindWorkerState:
				if id := h.importWorkerStateLocked(r, l, item); id != "" {
					reopened = append(reopened, id)
				}
			}
			continue
		}
		if c := h.peerMailLocked(item.ConversationID); c != nil && c.Home && c.ServerID == srv.id && c.Closed == "" {
			if item.Sequence <= c.LastSequence {
				continue
			}
			c.LastSequence = item.Sequence
			if item.Kind == peerKindMail {
				h.importPeerReplyLocked(r.s, c, item)
			}
		}
	}
	for _, m := range h.state.Messages[messages:] {
		wake = append(wake, *m)
	}
	// Saved before the server is told: unacknowledged items come again, lost ones do not.
	if err := h.saveLockedErr(); err != nil {
		return nil, nil, nil, err
	}
	for id, seq := range through {
		acks = append(acks, peerAck{ConversationID: id, ThroughSequence: seq})
	}
	return acks, wake, reopened, nil
}

// serverDispatchID accepts an id a server names a worker by, and nothing that could stand for a
// terminal or an address here.
func serverDispatchID(id string) bool {
	return serverDispatchPattern.MatchString(id) && !strings.HasPrefix(id, "term_")
}

var serverDispatchPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{4,100}$`)

// follow moves the record to the Dispatch that continues it on the server.
func (w *remoteWorker) follow(next string) {
	if !serverDispatchID(next) || next == w.DispatchID || slices.Contains(w.Earlier, next) {
		return
	}
	w.Earlier, w.DispatchID = append(slices.Clone(w.Earlier), w.DispatchID), next
}

// remoteWorkerLocked finds the record of a server's worker. One whose start was never answered is
// known by its Task, and learns its id there from this.
func (h *orchestrationHub) remoteWorkerLocked(l *remoteLink, dispatchID, taskID string) *orchWorker {
	var byTask *orchWorker
	for _, w := range h.state.Workers {
		if w == nil || w.Remote == nil || w.Remote.ConversationID != l.ConversationID {
			continue
		}
		if dispatchID != "" && (w.Remote.DispatchID == dispatchID || slices.Contains(w.Remote.Earlier, dispatchID)) {
			return w
		}
		if taskID != "" && firstNonempty(w.Remote.TaskID, w.TaskID) == taskID && w.Remote.DispatchID == "" && w.Remote.Start != nil {
			byTask = w
		}
	}
	if byTask != nil && serverDispatchID(dispatchID) {
		byTask.Remote.DispatchID, byTask.Remote.Start = dispatchID, nil
		if byTask.Status == "starting" {
			byTask.Status = "running"
		}
	}
	return byTask
}

func (h *orchestrationHub) importWorkerMailLocked(s *runtimeServer, l *remoteLink, item peerQueueItem) {
	var mail wireWorkerMail
	if json.Unmarshal([]byte(item.Payload), &mail) != nil {
		return
	}
	var report wireReport
	if mail.Message.Payload != nil {
		_ = json.Unmarshal([]byte(*mail.Message.Payload), &report)
	}
	dispatchID, taskID := report.DispatchID, report.TaskID
	if mail.DispatchID != nil {
		dispatchID = *mail.DispatchID
	}
	if mail.TaskID != nil {
		taskID = *mail.TaskID
	}
	w := h.remoteWorkerLocked(l, dispatchID, taskID)
	id := firstNonempty(mail.ID, item.MessageID)
	if w == nil || id == "" || h.messageLocked(id) != nil {
		return
	}
	now := time.Now().UnixMilli()
	typ := mail.Message.Type
	if !peerWireMailTypes[typ] {
		typ = "status"
	}
	if typ == "decision_gate" {
		typ = "question"
	}
	msg := &orchMessage{
		ID: id, RunID: w.RunID, From: "dispatch:" + w.DispatchID, To: firstNonempty(w.CoordinatorTerminal, coordinatorMailbox),
		Type: typ, Subject: clipRunes(strings.Join(strings.Fields(mail.Message.Subject), " "), botMailSubjectMax),
		Body: clipBytes(mail.Message.Body, botMailBodyMax), ReplyTo: mail.Message.ReplyTo, StopReason: report.StopReason,
		TaskID: w.TaskID, DispatchID: w.DispatchID, ReportPath: report.ReportPath, FilesModified: report.FilesModified,
		CreatedAt: now, SenderVerified: true, SenderTrusted: true,
	}
	if typ == "worker_done" {
		msg.Outcome = "succeeded"
		if report.Outcome == "failed" {
			msg.Outcome = "failed"
		}
		if w.Status != "stopped" && w.Status != "abandoned" && !slices.Contains(w.Remote.Earlier, dispatchID) {
			w.Status, w.Outcome, w.Blocked, w.UpdatedAt = "done", msg.Outcome, false, now
			h.settleTaskLocked(w, map[string]string{"succeeded": "completed", "failed": "failed"}[msg.Outcome], msg.Body)
		}
	}
	msg.BotID = s.botOfChat(strings.TrimPrefix(msg.To, botMailboxPrefix))
	h.state.Messages = append(h.state.Messages, msg)
}

// importWorkerStateLocked takes the server's word for a worker's state. What was decided here (a
// stop, giving it up) stands. It returns the Dispatch when finished work resumed.
func (h *orchestrationHub) importWorkerStateLocked(r *remoteOrchestration, l *remoteLink, item peerQueueItem) (reopened string) {
	var state wireWorkerState
	if json.Unmarshal([]byte(item.Payload), &state) != nil {
		return ""
	}
	var w *orchWorker
	if state.Dispatch.FollowUpOf != nil {
		if w = h.remoteWorkerLocked(l, *state.Dispatch.FollowUpOf, ""); w != nil {
			w.Remote.follow(state.Dispatch.ID)
		}
	}
	if w == nil {
		w = h.remoteWorkerLocked(l, state.Dispatch.ID, state.Dispatch.TaskID)
	}
	if w == nil || slices.Contains(w.Remote.Earlier, state.Dispatch.ID) {
		return ""
	}
	now := time.Now().UnixMilli()
	if state.Dispatch.WorktreeID != "" && w.Remote.WorktreeID == "" {
		w.Remote.WorktreeID = state.Dispatch.WorktreeID
	}
	if state.Removed != nil {
		w.Remote.StopRequest = ""
		if workerStillLive(w.Status) {
			r.failWorkerLocked(w, w.Remote.ServerName+" no longer has this worker: "+firstNonempty(peerLine(state.Removed.Reason), "it was removed there")+".")
		}
		return ""
	}
	if w.Status == "stopped" || w.Status == "abandoned" {
		return ""
	}
	workerState, failure, result := "", "", ""
	if state.Dispatch.WorkerState != nil {
		workerState = *state.Dispatch.WorkerState
	}
	if state.Dispatch.LastFailure != nil {
		failure = clipBytes(*state.Dispatch.LastFailure, 4<<10)
	}
	if state.Task.Result != nil {
		result = clipBytes(*state.Task.Result, botMailBodyMax)
	}
	w.UpdatedAt = now
	switch state.Dispatch.Status {
	case "pending", "dispatched":
		w.Blocked = state.Dispatch.Blocked
		if !workerStillLive(w.Status) {
			reopened = w.DispatchID
			w.Outcome = ""
			h.settleTaskLocked(w, "in_progress", "")
		}
		w.Status = "running"
		if t := h.taskLocked(w.TaskID); t != nil && state.Progress != nil && state.Progress.Note != "" {
			note := clipBytes(state.Progress.Note, 4<<10)
			if n := len(t.Notes); n == 0 || t.Notes[n-1] != note {
				t.Notes, t.UpdatedAt = append(t.Notes, note), now
			}
		}
	case "completed":
		w.Status, w.Outcome, w.Blocked = "done", "succeeded", false
		h.settleTaskLocked(w, "completed", result)
	case "failed", "circuit_broken":
		w.Blocked = false
		switch {
		case workerState == "stopped" || workerState == "abandoned":
			w.Status = workerState
			h.settleTaskLocked(w, "failed", failure)
		case w.Status == "done": // it reported failure itself
		default:
			w.Status, w.Outcome, w.Remote.LastFailure = "failed", "failed", failure
			h.settleTaskLocked(w, "failed", firstNonempty(result, failure))
		}
	}
	return reopened
}

func (h *orchestrationHub) importPeerReplyLocked(s *runtimeServer, c *peerMailConversation, item peerQueueItem) {
	var reply wirePeerReply
	if json.Unmarshal([]byte(item.Payload), &reply) != nil || item.MessageID == "" || h.messageLocked(item.MessageID) != nil {
		return
	}
	now := time.Now().UnixMilli()
	c.UsedAt = now
	c.RemoteParty = firstNonempty(reply.FromAddress, c.RemoteParty)
	c.RemoteLabel = firstNonempty(peerLine(reply.SenderLabel), c.RemoteLabel)
	msg := &orchMessage{
		ID: item.MessageID, From: peerAddress(c.ConversationID), To: c.LocalParty, Type: "answer",
		Subject: clipRunes(strings.Join(strings.Fields(reply.Subject), " "), botMailSubjectMax),
		Body:    clipBytes(reply.Body, botMailBodyMax), ReplyTo: reply.ReplyTo, CreatedAt: now,
		SenderVerified: true, SenderTrusted: true, PeerParty: reply.FromAddress,
	}
	msg.BotID = s.botOfChat(strings.TrimPrefix(msg.To, botMailboxPrefix))
	if asked := h.messageLocked(reply.ReplyTo); asked != nil && asked.To == msg.From && asked.BotOutcome == "" {
		asked.BotOutcome = "answered"
	}
	h.state.Messages = append(h.state.Messages, msg)
}

func clipBytes(v string, n int) string {
	if len(v) <= n {
		return v
	}
	return strings.ToValidUTF8(v[:n], "") + "\n[cut]"
}

// ---------- send ----------

// sendToRemote carries mail whose recipient is on a paired server: one named by --on, a worker
// this Orca coordinates there, or whoever an answer goes back to.
func (s *runtimeServer) sendToRemote(ctx context.Context, method string, p orchSendParams, callerSid, callerMailbox string) (any, *orcarpc.RPCError, bool) {
	if p.peer != "" {
		return nil, nil, false
	}
	h := s.orchestration
	to := strings.TrimSpace(p.To)
	on := strings.TrimSpace(p.On)
	if on != "" {
		if method == "orchestration.reply" {
			return nil, rpcError("invalid_argument", "A reply goes back to where the message came from; leave out --on"), true
		}
		out, rpcErr := s.sendOn(ctx, method, on, p, callerSid, callerMailbox)
		return out, rpcErr, true
	}

	h.mu.Lock()
	var w *orchWorker
	var conversation *peerMailConversation
	replyTo, sentTo := "", ""
	if method == "orchestration.reply" {
		if orig := h.messageLocked(firstNonempty(p.ID, p.ReplyTo)); orig != nil {
			replyTo, sentTo = orig.ID, orig.To
			if strings.HasPrefix(orig.From, "dispatch:") {
				w = h.workerLocked(orig.From)
			} else if isPeerAddress(orig.From) {
				conversation = h.peerMailLocked(strings.TrimPrefix(orig.From, peerAddressPrefix))
			}
		}
	} else if strings.HasPrefix(to, "dispatch:") {
		w = h.workerLocked(to)
	} else if isPeerAddress(to) {
		conversation = h.peerMailLocked(strings.TrimPrefix(to, peerAddressPrefix))
	}
	if w != nil && w.Remote != nil {
		cp := w.clone()
		h.mu.Unlock()
		out, rpcErr := s.sendToRemoteWorker(ctx, method, cp, replyTo, p, callerMailbox)
		return out, rpcErr, true
	}
	if conversation != nil && conversation.Home {
		cp := *conversation
		h.mu.Unlock()
		// A closed chat's mail moves to its bot's Home Chat, which may answer it.
		if party := s.remoteMailParty(ctx, p, callerSid, callerMailbox); party != cp.LocalParty && party != sentTo {
			return nil, rpcError("forbidden", "That conversation belongs to another chat or terminal. Nothing was sent."), true
		}
		if cp.Closed != "" {
			return nil, rpcError("remote_link_closed", cp.Closed+" Nothing was sent."), true
		}
		if len(p.attachedFiles()) > 0 {
			return nil, errRemoteFiles(), true
		}
		srv := remoteServer{id: cp.ServerID, name: firstNonempty(cp.RemoteLabel, cp.ServerID), pin: *cp.Pairing}
		if cur, rpcErr := s.remoteOrchestration().server(cp.ServerID); rpcErr == nil {
			srv.name = cur.name
		}
		out, rpcErr := s.queueRemoteMail(ctx, srv, &cp, false, orchMessage{
			From: cp.LocalParty, Type: firstNonempty(strings.TrimSpace(p.Type), "status"), ReplyTo: replyTo, Subject: p.Subject,
			Body: p.Body, PeerParty: firstNonempty(cp.RemoteParty, cp.Address),
		}, p)
		return out, rpcErr, true
	}
	h.mu.Unlock()
	return nil, nil, false
}

func errRemoteFiles() *orcarpc.RPCError {
	return rpcError("invalid_argument", "--file names a file of this computer, which the server cannot read; put its text in the body. Nothing was sent.")
}

func (s *runtimeServer) sendToRemoteWorker(ctx context.Context, method string, w orchWorker, replyTo string, p orchSendParams, callerMailbox string) (any, *orcarpc.RPCError) {
	if callerMailbox != "" {
		if rpcErr := s.botMayMessageWorker(strings.TrimPrefix(callerMailbox, botMailboxPrefix), "dispatch:"+w.DispatchID); rpcErr != nil {
			return nil, rpcErr
		}
	}
	if len(p.attachedFiles()) > 0 {
		return nil, errRemoteFiles()
	}
	if p.Type == "worker_done" {
		return nil, rpcError("invalid_argument", "Only the worker itself reports worker_done")
	}
	body := strings.TrimSpace(firstNonempty(p.Body, p.Message, p.Question))
	if body == "" {
		return nil, rpcError("invalid_argument", "A message body is required")
	}
	if w.Status == "stopped" || w.Status == "abandoned" || w.Status == "failed" {
		return nil, rpcError("dispatch_inactive", "Dispatch "+w.DispatchID+" is "+w.Status+"; start new work with worker-start")
	}
	if w.Remote.DispatchID == "" {
		return nil, rpcError("dispatch_inactive", w.Remote.ServerName+" has not confirmed that this worker started. Nothing was sent.")
	}
	h, r := s.orchestration, s.remoteOrchestration()
	h.mu.Lock()
	cur := h.workerLocked(w.DispatchID)
	if cur == nil || cur.Remote == nil {
		h.mu.Unlock()
		return nil, rpcError("not_found", "Dispatch not found: "+w.DispatchID)
	}
	link, rpcErr := h.remoteLinkOfLocked(cur)
	h.mu.Unlock()
	if rpcErr != nil {
		return nil, rpcErr
	}
	if method == "orchestration.ask" {
		method, p.Type = "orchestration.send", "question"
	}
	params := map[string]any{"body": body, "subject": p.Subject}
	if method == "orchestration.reply" {
		params["id"] = replyTo
	} else {
		params["to"], params["type"] = "dispatch:"+w.Remote.DispatchID, firstNonempty(strings.TrimSpace(p.Type), "status")
		if p.Interrupt {
			params["interrupt"] = true
		}
	}
	var out map[string]any
	err := r.call(ctx, link.server(), method, params, link.envelope(s.machineLabel(ctx), newPeerID("fwd")), remoteMutateTimeout, &out)
	if err != nil {
		return nil, remoteRPCError(err)
	}
	// This Orca's own copy: what its coordinator asked or answered stays in its record.
	now := time.Now().UnixMilli()
	typ := firstNonempty(strings.TrimSpace(p.Type), "status")
	if method == "orchestration.reply" {
		typ = "answer"
	}
	msg := &orchMessage{
		ID: newOrchID("msg"), RunID: w.RunID, From: firstNonempty(p.From, p.CallerTerminal, coordinatorMailbox), To: "dispatch:" + w.DispatchID,
		Type: typ, Subject: p.Subject, Body: body, ReplyTo: replyTo, TaskID: w.TaskID, DispatchID: w.DispatchID,
		CreatedAt: now, Read: true, Woken: true, SenderVerified: p.SenderVerified, SenderTrusted: p.SenderTrusted,
	}
	h.mu.Lock()
	if orig := h.messageLocked(replyTo); orig != nil && orig.BotID != "" && orig.BotOutcome == "" {
		orig.BotOutcome = "answered"
	}
	if next, _ := out["dispatchId"].(string); out["followUpOf"] != nil {
		if cur := h.workerLocked("dispatch:" + w.DispatchID); cur != nil && cur.Remote != nil {
			cur.Remote.follow(next)
		}
	}
	h.state.Messages = append(h.state.Messages, msg)
	h.saveLocked()
	cp := *msg
	h.mu.Unlock()
	receipt := map[string]any{"messageId": cp.ID, "message": cp, "to": cp.To, "server": w.Remote.ServerName, "delivery": out["delivery"]}
	if v, ok := out["warnings"]; ok {
		receipt["warnings"] = v
	}
	if cp.Type == "question" {
		receipt["next"] = "End your turn now; Orca will try to wake you when the answer arrives. You can also read it with orchestration check."
	}
	return receipt, nil
}

// remoteMailParty is who sends mail to a server and hears its answer: the chat or terminal it comes
// from, as proven as it can be.
func (s *runtimeServer) remoteMailParty(ctx context.Context, p orchSendParams, callerSid, callerMailbox string) string {
	if callerMailbox != "" {
		return callerMailbox
	}
	if callerSid != "" {
		return p.From
	}
	return firstNonempty(s.verifiedTerminal(ctx, p.CallerTerminal, p.CallerTerminalToken), strings.TrimSpace(p.CallerTerminal), coordinatorMailbox)
}

// sendOn mails an agent or bot of a paired server.
func (s *runtimeServer) sendOn(ctx context.Context, method, on string, p orchSendParams, callerSid, callerMailbox string) (any, *orcarpc.RPCError) {
	to := strings.TrimSpace(p.To)
	if to == "" {
		return nil, rpcError("invalid_argument", "--on needs --to term_…, orca_session_id:… or bot:<name>. Nothing was sent.")
	}
	if rpcErr := peerMailRecipientError(to); rpcErr != nil {
		return nil, rpcErr
	}
	typ := firstNonempty(strings.TrimSpace(p.Type), "status")
	if method == "orchestration.ask" {
		typ = "question"
	}
	if !peerDeliverTypes[typ] {
		return nil, rpcError("invalid_argument", "--on takes --type status, handoff, question, dispatch or merge_ready. Nothing was sent.")
	}
	if strings.HasPrefix(to, "bot:") && typ != "status" && typ != "handoff" && typ != "question" {
		return nil, rpcError("invalid_argument", "Mail to a bot on another server takes --type status, handoff or question. Nothing was sent.")
	}
	if len(p.attachedFiles()) > 0 {
		return nil, errRemoteFiles()
	}
	srv, rpcErr := s.remoteOrchestration().server(on)
	if rpcErr != nil {
		return nil, rpcErr
	}
	party := s.remoteMailParty(ctx, p, callerSid, callerMailbox)
	now := time.Now().UnixMilli()
	h := s.orchestration
	var c *peerMailConversation
	h.mu.Lock()
	if strings.TrimSpace(p.Chat) != "new" {
		for _, known := range h.state.Federation.Mail {
			if known.Home && known.Closed == "" && known.ServerID == srv.id && known.LocalParty == party && known.Address == to && known.Pairing != nil && known.Pairing.same(srv.pin) {
				cp := *known
				c = &cp
			}
		}
	}
	h.mu.Unlock()
	fresh := c == nil
	if fresh {
		pin := srv.pin
		c = &peerMailConversation{
			ConversationID: newPeerID("peerconv"), Home: true, ServerID: srv.id, Pairing: &pin,
			LocalParty: party, Address: to, RemoteLabel: strings.TrimPrefix(to, "bot:") + " on " + srv.name, UsedAt: now,
		}
	}
	return s.queueRemoteMail(ctx, srv, c, fresh, orchMessage{
		From: party, Type: typ, Subject: p.Subject, Body: p.Body, PeerParty: to,
		PeerChat: strings.TrimSpace(p.Chat), PeerItem: strings.TrimSpace(p.Item),
	}, p)
}

// queueRemoteMail saves a message, then sends it. One the server did not answer stays owed and is
// sent again under the same id, which the server takes once.
func (s *runtimeServer) queueRemoteMail(ctx context.Context, srv remoteServer, c *peerMailConversation, fresh bool, msg orchMessage, p orchSendParams) (any, *orcarpc.RPCError) {
	msg.Body = strings.TrimSpace(firstNonempty(p.Body, p.Message, p.Question))
	switch {
	case msg.Body == "":
		return nil, rpcError("invalid_argument", "A message body is required")
	case len(msg.Body) > botMailBodyMax:
		return nil, rpcError("invalid_argument", "A message to another server is at most 64 KB. Nothing was sent.")
	case strings.ContainsAny(msg.Subject, "\r\n") || len([]rune(msg.Subject)) > botMailSubjectMax:
		return nil, rpcError("invalid_argument", "A subject is one short line. Nothing was sent.")
	}
	r, h := s.remoteOrchestration(), s.orchestration
	if _, err := r.connect(ctx, srv); err != nil {
		var refused *orcarpc.RPCError
		if errors.As(err, &refused) {
			return nil, refused
		}
		return nil, (&remoteFailure{server: srv.name, err: err}).rpc()
	}
	now := time.Now().UnixMilli()
	msg.ID, msg.To, msg.CreatedAt = newPeerID("msg"), peerAddress(c.ConversationID), now
	msg.Read, msg.Woken, msg.SenderVerified, msg.SenderTrusted = true, true, p.SenderVerified, p.SenderTrusted
	h.mu.Lock()
	if fresh {
		h.state.Federation.Mail = append(h.state.Federation.Mail, c)
	} else if cur := h.peerMailLocked(c.ConversationID); cur != nil {
		cur.UsedAt = now
	}
	stored := msg
	r.claim(msg.ID) // before the loop can see it: a refusal is this call's to report
	defer r.release(msg.ID)
	h.state.Messages = append(h.state.Messages, &stored)
	err := h.saveLockedErr()
	h.mu.Unlock()
	forget := func() {
		h.mu.Lock()
		h.state.Messages = slices.DeleteFunc(h.state.Messages, func(m *orchMessage) bool { return m.ID == msg.ID })
		if fresh {
			h.state.Federation.Mail = slices.DeleteFunc(h.state.Federation.Mail, func(x *peerMailConversation) bool { return x == c })
		}
		h.saveLocked()
		h.mu.Unlock()
	}
	if err != nil {
		forget()
		return nil, rpcError("runtime_error", "Could not store the message: "+err.Error())
	}
	r.kick()

	receipt := map[string]any{"messageId": msg.ID, "message": msg, "to": msg.PeerParty, "server": srv.name, "delivery": "sent"}
	warnings, err := r.sendMail(context.WithoutCancel(ctx), msg.ID)
	var refused *orcarpc.RPCError
	if errors.As(err, &refused) {
		forget()
		return nil, refused
	}
	if err != nil {
		receipt["delivery"] = "queued"
		receipt["next"] = srv.name + " has not answered yet. This Orca keeps trying and delivers the message once; do not send it again."
		return receipt, nil
	}
	if len(warnings) > 0 {
		receipt["warnings"] = warnings
	}
	if msg.Type == "question" || msg.Type == "handoff" {
		receipt["next"] = "End your turn now; Orca will try to wake you when the answer arrives. You can also read it with orchestration check."
	}
	return receipt, nil
}

// outboxServerLocked is the server a message still has to be sent to, or "".
func (h *orchestrationHub) outboxServerLocked(m *orchMessage) string {
	if m == nil || m.Relayed || !isPeerAddress(m.To) {
		return ""
	}
	c := h.peerMailLocked(strings.TrimPrefix(m.To, peerAddressPrefix))
	if c == nil || !c.Home || c.Closed != "" || c.Pairing == nil {
		return ""
	}
	return c.ServerID
}

// sendMail delivers one stored message to its server; the caller holds its claim.
func (r *remoteOrchestration) sendMail(ctx context.Context, messageID string) (json.RawMessage, error) {
	s, h := r.s, r.s.orchestration
	h.mu.Lock()
	m := h.messageLocked(messageID)
	if h.outboxServerLocked(m) == "" {
		h.mu.Unlock()
		return nil, nil
	}
	msg := *m
	c := *h.peerMailLocked(strings.TrimPrefix(m.To, peerAddressPrefix))
	h.mu.Unlock()

	name, computer := s.peerPartyName(ctx, c.LocalParty, ""), s.machineLabel(ctx)
	sender := wirePeerSender{Name: &name, Computer: computer}
	if botID := s.botOfChat(strings.TrimPrefix(c.LocalParty, botMailboxPrefix)); botID != "" {
		sender.Bot = &wirePeerMailsBot{ID: botID, Name: name}
	}
	srv := remoteServer{id: c.ServerID, name: firstNonempty(c.RemoteLabel, c.ServerID), pin: *c.Pairing}
	if cur, rpcErr := r.server(c.ServerID); rpcErr == nil {
		srv.name = cur.name
	}
	var answer struct {
		Warnings json.RawMessage `json:"warnings"`
	}
	err := r.call(ctx, srv, "orchestration.peerMailDeliver", peerDeliverParams{
		ConversationID: c.ConversationID, MessageID: msg.ID, To: firstNonempty(msg.PeerParty, c.RemoteParty, c.Address),
		SenderLabel: name + " on " + computer, Subject: firstNonempty(msg.Subject, clipRunes(strings.Join(strings.Fields(msg.Body), " "), 80)),
		Body: msg.Body, Type: msg.Type, ReplyTo: msg.ReplyTo, Chat: msg.PeerChat, Item: msg.PeerItem, Sender: &sender,
	}, orcarpc.OrchestrationEnvelope{ContractVersion: orcarpc.OrchestrationContractVersion}, remoteDeliverTimeout, &answer)
	var refused *orcarpc.RPCError
	if err != nil && !errors.As(err, &refused) {
		return nil, err
	}
	h.mu.Lock()
	if cur := h.messageLocked(messageID); cur != nil {
		cur.Relayed = true
		h.saveLocked()
	}
	h.mu.Unlock()
	return answer.Warnings, err
}

// mailRefused tells a sender that a message it was told would be delivered was turned down.
func (r *remoteOrchestration) mailRefused(ctx context.Context, m orchMessage, why string) {
	h := r.s.orchestration
	msg := &orchMessage{
		ID: newPeerID("msg"), From: m.To, To: m.From, Type: "status", Subject: "Not delivered: " + firstNonempty(m.Subject, m.Type),
		Body: why, ReplyTo: m.ID, CreatedAt: time.Now().UnixMilli(), SenderVerified: true, SenderTrusted: true,
	}
	msg.BotID = r.s.botOfChat(strings.TrimPrefix(msg.To, botMailboxPrefix))
	h.mu.Lock()
	h.state.Messages = append(h.state.Messages, msg)
	h.saveLocked()
	cp := *msg
	h.mu.Unlock()
	r.s.deliverMail(ctx, cp, nil)
}
