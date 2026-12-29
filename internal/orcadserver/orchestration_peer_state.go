package orcadserver

// State shared by two Orcas that work on one Run. The home Orca owns the Run and its Tasks; the
// server it is paired to owns the workers it starts there. The home dials the server and pulls:
// everything the server has to say (a worker's mail, its state, an answer to peer mail) waits in a
// sequenced queue until the home acknowledges it. The queue is written in the same save as the hub
// state it reports, so a crash can lose neither.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	peerAddressPrefix = "peer:"
	// peerQueueMax bounds what waits for one home that never pulls.
	peerQueueMax = 2000
	// peerRequestsKept bounds the answers kept for retried requests.
	peerRequestsKept = 500
	peerPullPage     = 50
	peerPullBytesMax = 512 << 10
	// peerNoteMax is Orca's limit, in UTF-16 units: it takes nothing after an item that breaks it.
	peerNoteMax = 500

	peerKindWorkerMail  = "worker_mail"
	peerKindWorkerState = "worker_state"
	peerKindMail        = "peer_mail"
)

var (
	peerConversationID = regexp.MustCompile(`^peerconv_[0-9a-f]{12}$`)
	peerMessageID      = regexp.MustCompile(`^msg_[0-9a-f]{12}$`)
)

func peerAddress(conversationID string) string { return peerAddressPrefix + conversationID }

func isPeerAddress(addr string) bool { return strings.HasPrefix(addr, peerAddressPrefix) }

// newPeerID matches Orca's generateId, whose exact shape its servers check.
func newPeerID(prefix string) string {
	u, _ := orcad.NewUUIDv4()
	return prefix + "_" + strings.ReplaceAll(u, "-", "")[:12]
}

// peerRequestID is the request id a home sends for one of its own operations: the same operation
// retried is the same request.
func peerRequestID(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return "fwd:" + hex.EncodeToString(sum[:])[:40]
}

// peerRun is a Run another Orca coordinates, whose workers run here.
type peerRun struct {
	ConversationID string `json:"conversationId"`
	PeerKey        string `json:"peerKey"` // the paired device that opened it
	HomeRunID      string `json:"homeRunId"`
	RunID          string `json:"runId"`
	Label          string `json:"label"`
	// Closed: its home gave it up. It starts nothing more.
	Closed    bool  `json:"closed,omitempty"`
	CreatedAt int64 `json:"createdAt"`
}

// peerQueueItem waits here for the home Orca to pull and acknowledge it.
type peerQueueItem struct {
	ConversationID string `json:"conversationId"`
	Sequence       int64  `json:"sequence"`
	MessageID      string `json:"messageId"`
	Kind           string `json:"kind"`
	Payload        string `json:"payload"`
}

// peerRequest is a mutation a home sent, answered once however often it is retried.
type peerRequest struct {
	Key       string            `json:"key"`
	Method    string            `json:"method"`
	Done      bool              `json:"done,omitempty"`
	Result    json.RawMessage   `json:"result,omitempty"`
	Error     *orcarpc.RPCError `json:"error,omitempty"`
	CreatedAt int64             `json:"createdAt"`
}

// peerMailConversation carries mail between an agent of one Orca and an agent or bot of another.
type peerMailConversation struct {
	ConversationID string `json:"conversationId"`
	// Home: this Orca opened it and dials ServerID; otherwise PeerKey opened it from its Orca.
	Home     bool        `json:"home,omitempty"`
	ServerID string      `json:"serverId,omitempty"`
	Pairing  *pairingPin `json:"pairing,omitempty"`
	PeerKey  string      `json:"peerKey,omitempty"`
	Closed   string      `json:"closed,omitempty"`
	// Address is who the home asked for there (bot:<name>, …).
	Address string `json:"address,omitempty"`
	// LocalParty is the agent here; RemoteParty the one there, as last known.
	LocalParty  string `json:"localParty"`
	RemoteParty string `json:"remoteParty,omitempty"`
	// RemoteLabel names the other side for people; LocalLabel is how this side signs.
	RemoteLabel  string `json:"remoteLabel,omitempty"`
	LocalLabel   string `json:"localLabel,omitempty"`
	LastSequence int64  `json:"lastSequence,omitempty"`
	UsedAt       int64  `json:"usedAt"`
}

// orchFederation is everything about work shared with other Orcas. A reset keeps it: the other
// side still has to hear how its work ended.
type orchFederation struct {
	PeerRuns     []*peerRun              `json:"peerRuns,omitempty"`
	Queue        []*peerQueueItem        `json:"queue,omitempty"`
	LastSequence map[string]int64        `json:"lastSequence,omitempty"`
	Requests     []*peerRequest          `json:"requests,omitempty"`
	Links        []*remoteLink           `json:"links,omitempty"`
	Mail         []*peerMailConversation `json:"mail,omitempty"`
}

func (h *orchestrationHub) peerRunLocked(conversationID string) *peerRun {
	for _, r := range h.state.Federation.PeerRuns {
		if r.ConversationID == conversationID {
			return r
		}
	}
	return nil
}

func (h *orchestrationHub) peerMailLocked(conversationID string) *peerMailConversation {
	for _, c := range h.state.Federation.Mail {
		if c.ConversationID == conversationID {
			return c
		}
	}
	return nil
}

// peerLabelLocked names whoever a peer: address stands for.
func (h *orchestrationHub) peerLabelLocked(addr string) (name string, coordinator bool) {
	id := strings.TrimPrefix(addr, peerAddressPrefix)
	if r := h.peerRunLocked(id); r != nil {
		return "Coordinator on " + r.Label, true
	}
	if c := h.peerMailLocked(id); c != nil {
		return firstNonempty(c.RemoteLabel, addr), false
	}
	return addr, false
}

// ---------- the queue ----------

func (h *orchestrationHub) enqueuePeerLocked(conversationID, kind, messageID string, payload any) {
	f := &h.state.Federation
	if f.LastSequence == nil {
		f.LastSequence = map[string]int64{}
	}
	// Seeded by the clock, so a lost state file never reuses a number the home already took.
	seq := max(f.LastSequence[conversationID]+1, time.Now().UnixMilli())
	f.LastSequence[conversationID] = seq
	raw, _ := json.Marshal(payload)
	f.Queue = append(f.Queue, &peerQueueItem{
		ConversationID: conversationID, Sequence: seq, MessageID: messageID, Kind: kind, Payload: string(raw),
	})
	if len(f.Queue) > peerQueueMax {
		waiting := 0
		for _, item := range f.Queue {
			if item.ConversationID == conversationID {
				waiting++
			}
		}
		if waiting > peerQueueMax {
			for i, item := range f.Queue {
				if item.ConversationID == conversationID {
					f.Queue = append(f.Queue[:i:i], f.Queue[i+1:]...)
					break
				}
			}
		}
	}
	if h.peerSignal != nil {
		close(h.peerSignal)
		h.peerSignal = nil
	}
}

// peerSignalLocked is closed when the next item is queued.
func (h *orchestrationHub) peerSignalLocked() <-chan struct{} {
	if h.peerSignal == nil {
		h.peerSignal = make(chan struct{})
	}
	return h.peerSignal
}

type wireWorkerMessage struct {
	From     string  `json:"from"`
	Type     string  `json:"type"`
	Subject  string  `json:"subject"`
	Body     string  `json:"body"`
	Payload  *string `json:"payload"`
	Priority string  `json:"priority"`
	ThreadID *string `json:"threadId"`
	ReplyTo  string  `json:"replyTo,omitempty"`
}

type wireWorkerMail struct {
	V          int               `json:"v"`
	ID         string            `json:"id"`
	HomeRunID  string            `json:"homeRunId"`
	PeerRunID  string            `json:"peerRunId"`
	Message    wireWorkerMessage `json:"message"`
	DispatchID *string           `json:"dispatchId"`
	TaskID     *string           `json:"taskId"`
}

// wireReport is the message payload of a report: what a worker_done or an escalation carries
// beside its text.
type wireReport struct {
	TaskID        string `json:"taskId,omitempty"`
	DispatchID    string `json:"dispatchId,omitempty"`
	Outcome       string `json:"outcome,omitempty"`
	ReportPath    string `json:"reportPath,omitempty"`
	FilesModified any    `json:"filesModified,omitempty"`
	StopReason    string `json:"stopReason,omitempty"`
}

type wireDispatchState struct {
	ID          string  `json:"id"`
	TaskID      string  `json:"taskId"`
	Status      string  `json:"status"`
	WorkerState *string `json:"workerState"`
	LastFailure *string `json:"lastFailure"`
	Agent       *string `json:"agent"`
	WorktreeID  string  `json:"worktreeId,omitempty"`
	// FollowUpOf: Orca may run a follow-up as a new Dispatch that continues this one.
	FollowUpOf *string `json:"followUpOf,omitempty"`
	// Blocked is GOrca's own: the worker waits on a prompt. Orca ignores it.
	Blocked bool `json:"blocked,omitempty"`
}

type wireTaskState struct {
	Status string  `json:"status"`
	Result *string `json:"result"`
}

type wireRemoved struct {
	Reason string `json:"reason"`
}

type wireProgress struct {
	Note      string `json:"note"`
	UpdatedAt string `json:"updatedAt"`
}

type wireWorkerState struct {
	V                         int               `json:"v"`
	ID                        string            `json:"id"`
	HomeRunID                 string            `json:"homeRunId"`
	PeerRunID                 string            `json:"peerRunId"`
	Dispatch                  wireDispatchState `json:"dispatch"`
	Task                      wireTaskState     `json:"task"`
	CorrectedUnobservedPrompt bool              `json:"correctedUnobservedPrompt"`
	Removed                   *wireRemoved      `json:"removed"`
	Progress                  *wireProgress     `json:"progress,omitempty"`
}

type wirePeerSender struct {
	Name     *string           `json:"name"`
	Agent    string            `json:"agent,omitempty"`
	Computer string            `json:"computer"`
	Bot      *wirePeerMailsBot `json:"bot,omitempty"`
}

type wirePeerMailsBot struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Avatar *string `json:"avatar"`
}

type wirePeerReply struct {
	SenderLabel string  `json:"senderLabel"`
	FromAddress string  `json:"fromAddress"`
	Subject     string  `json:"subject"`
	Body        string  `json:"body"`
	ThreadID    *string `json:"threadId"`
	ReplyTo     string  `json:"replyTo,omitempty"`
}

func clipUTF16(v string, n int) string {
	for i, r := range v {
		if n -= utf16.RuneLen(r); n < 0 {
			return v[:i]
		}
	}
	return v
}

// mayMailPeerLocked: a peer: address takes mail from the worker that Run's home coordinates, or
// from the agent that conversation is with.
func (h *orchestrationHub) mayMailPeerLocked(to, from, dispatchID string) bool {
	if c := h.peerMailLocked(strings.TrimPrefix(to, peerAddressPrefix)); c != nil {
		return c.LocalParty == from
	}
	if strings.HasPrefix(from, botMailboxPrefix) {
		return false
	}
	w := h.senderWorkerLocked(dispatchID, from)
	return w != nil && w.CoordinatorTerminal == to && (!strings.HasPrefix(from, "term_") || w.TerminalHandle == from)
}

func optionalText(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

var peerWireMailTypes = map[string]bool{
	"status": true, "dispatch": true, "worker_done": true, "merge_ready": true,
	"escalation": true, "handoff": true, "decision_gate": true, "question": true,
}

// syncPeerQueueLocked queues what changed since the last save for the Orcas that coordinate or
// mailed agents here: mail addressed to them and the state of their workers. saveLockedErr calls
// it, so every path that changes a worker or writes a message is covered.
func (h *orchestrationHub) syncPeerQueueLocked() {
	f := &h.state.Federation
	if len(f.PeerRuns) == 0 && len(f.Mail) == 0 {
		return
	}
	for _, m := range h.state.Messages {
		if m == nil || m.Relayed || !isPeerAddress(m.To) {
			continue
		}
		conv := strings.TrimPrefix(m.To, peerAddressPrefix)
		c := h.peerMailLocked(conv)
		if c != nil && c.Home {
			continue // this Orca dials that server and sends it itself (remote_mail)
		}
		m.Relayed, m.Woken, m.Read = true, true, true
		if run := h.peerRunLocked(conv); run != nil {
			h.enqueuePeerLocked(conv, peerKindWorkerMail, m.ID, workerMailWire(run, m))
			continue
		}
		if c != nil {
			h.enqueuePeerLocked(conv, peerKindMail, m.ID, wirePeerReply{
				SenderLabel: firstNonempty(c.LocalLabel, m.From), FromAddress: m.From,
				Subject: firstNonempty(m.Subject, "Re:"), Body: m.Body, ReplyTo: m.ReplyTo,
			})
		}
	}
	for _, w := range h.state.Workers {
		if w == nil || !isPeerAddress(w.CoordinatorTerminal) {
			continue
		}
		run := h.peerRunLocked(strings.TrimPrefix(w.CoordinatorTerminal, peerAddressPrefix))
		if run == nil {
			continue
		}
		state := workerStateWire(run, w, h.taskLocked(w.TaskID))
		print, _ := json.Marshal(state)
		if string(print) == w.PeerReported {
			continue
		}
		w.PeerReported = string(print)
		state.ID = newPeerID("state")
		h.enqueuePeerLocked(run.ConversationID, peerKindWorkerState, state.ID, state)
	}
}

func workerMailWire(run *peerRun, m *orchMessage) wireWorkerMail {
	typ := m.Type
	if !peerWireMailTypes[typ] {
		typ = "status"
	}
	report, _ := json.Marshal(wireReport{
		TaskID: m.TaskID, DispatchID: m.DispatchID, Outcome: m.Outcome,
		ReportPath: m.ReportPath, FilesModified: m.FilesModified, StopReason: m.StopReason,
	})
	return wireWorkerMail{
		V: 1, ID: m.ID, HomeRunID: run.HomeRunID, PeerRunID: run.RunID,
		Message: wireWorkerMessage{
			From: m.From, Type: typ, Subject: firstNonempty(m.Subject, typ), Body: m.Body,
			Payload: optionalText(string(report)), Priority: "normal", ReplyTo: m.ReplyTo,
		},
		DispatchID: optionalText(m.DispatchID), TaskID: optionalText(m.TaskID),
	}
}

func workerStateWire(run *peerRun, w *orchWorker, t *orchTask) wireWorkerState {
	status, state, failure := "dispatched", "ready", ""
	switch w.Status {
	case "done", "closed":
		if w.Outcome == "failed" {
			status, state = "failed", "failed"
			failure = "The worker reported that it could not finish."
		} else {
			status, state = "completed", "succeeded"
		}
	case "exited":
		status, state, failure = "failed", "failed", "The worker exited before it reported worker_done."
	case "stopped":
		status, state, failure = "failed", "stopped", "The worker was stopped."
	case "abandoned":
		status, state, failure = "failed", "abandoned", "The worker was abandoned."
	}
	out := wireWorkerState{
		V: 1, HomeRunID: run.HomeRunID, PeerRunID: run.RunID,
		Dispatch: wireDispatchState{
			ID: w.DispatchID, TaskID: w.TaskID, Status: status, WorkerState: &state,
			LastFailure: optionalText(failure), Agent: optionalText(w.Agent), WorktreeID: w.WorktreeID,
			Blocked: w.Blocked && status == "dispatched",
		},
		Task: wireTaskState{Status: "dispatched"},
	}
	if t != nil {
		switch t.Status {
		case "completed", "failed", "blocked", "pending":
			out.Task.Status = t.Status
		}
		out.Task.Result = optionalText(t.Result)
		if n := len(t.Notes); n > 0 && status == "dispatched" {
			out.Progress = &wireProgress{
				Note: clipUTF16(t.Notes[n-1], peerNoteMax), UpdatedAt: time.UnixMilli(t.UpdatedAt).UTC().Format(time.RFC3339),
			}
		}
	}
	return out
}

// removePeerWorkersLocked tells each home that its workers here are gone, before a reset drops them.
func (h *orchestrationHub) removePeerWorkersLocked(reason string) {
	for _, w := range h.state.Workers {
		if w == nil || !isPeerAddress(w.CoordinatorTerminal) || !workerStillLive(w.Status) {
			continue
		}
		run := h.peerRunLocked(strings.TrimPrefix(w.CoordinatorTerminal, peerAddressPrefix))
		if run == nil {
			continue
		}
		state := workerStateWire(run, w, h.taskLocked(w.TaskID))
		state.ID, state.Removed = newPeerID("state"), &wireRemoved{Reason: reason}
		h.enqueuePeerLocked(run.ConversationID, peerKindWorkerState, state.ID, state)
	}
}

// forgetOldPeersLocked drops what no Orca has used for a month: conversations, closed links and
// items never pulled. A Run stays while it has workers here.
func (h *orchestrationHub) forgetOldPeersLocked(now int64) {
	f := &h.state.Federation
	old := now - remoteForgetFor.Milliseconds()
	// Sequences follow the clock.
	f.Queue = slices.DeleteFunc(f.Queue, func(item *peerQueueItem) bool { return item.Sequence < old })
	f.Mail = slices.DeleteFunc(f.Mail, func(c *peerMailConversation) bool { return c.UsedAt < old })
	has := func(match func(*orchWorker) bool) bool {
		return slices.ContainsFunc(h.state.Workers, func(w *orchWorker) bool { return w != nil && match(w) })
	}
	f.Links = slices.DeleteFunc(f.Links, func(l *remoteLink) bool {
		return l.UsedAt < old && l.CancelRequest == "" && !has(func(w *orchWorker) bool { return w.Remote != nil && w.Remote.ConversationID == l.ConversationID })
	})
	f.PeerRuns = slices.DeleteFunc(f.PeerRuns, func(r *peerRun) bool {
		return r.CreatedAt < old && !has(func(w *orchWorker) bool { return w.RunID == r.RunID })
	})
	for id, seq := range f.LastSequence {
		if seq < old {
			delete(f.LastSequence, id)
		}
	}
}
