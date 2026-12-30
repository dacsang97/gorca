package orcadserver

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Orchestration mail is told to its recipient's terminal only when the agent
// there can take it: at rest (or mid-turn for --interrupt), not on a prompt it
// could answer by mistake, and not while a person is typing into it. Mail that
// cannot be told yet stays pending and is retried, so a coordinator that ends
// its turn always hears about its workers. The same pass reports workers that
// stopped without worker_done.

const (
	deliveryInterval = time.Second
	// humanQuiet: a person who typed this recently is still at the keyboard.
	humanQuiet = 1500 * time.Millisecond
	// draftHold bounds how long an unsent draft holds deliveries after its last key.
	draftHold = 60 * time.Second
	// pendingMailTTL: older untold mail is left for `check` instead of typed in.
	pendingMailTTL = 24 * time.Hour
	// A running worker that still cannot take queued mail needs attention.
	strandedMailDelay  = 5 * time.Minute
	strandedMailReason = "delivery_held"
	// agentGoneAfter: passes without a seen agent before its worker counts as exited,
	// so a moment of detection between processes is not an exit.
	agentGoneAfter = 3
)

// inputGate tracks what people type into each terminal, so typed deliveries
// never submit a half-written draft.
type inputGate struct {
	mu    sync.Mutex
	terms map[string]*draftState
}

type draftState struct {
	lastHuman time.Time
	draft     int  // characters typed since the last submit or clear
	escape    bool // inside an escape sequence, which types no text
	spawned   bool // client-use history is known only for PTYs spawned by this runtime
	retiring  bool // retention has claimed this previously unused PTY
}

func newInputGate() *inputGate { return &inputGate{terms: map[string]*draftState{}} }

func (g *inputGate) recordSpawn(handle string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.terms[handle]
	if d == nil {
		d = &draftState{}
		g.terms[handle] = d
	}
	d.spawned = true
}

func (g *inputGate) forget(handle string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	delete(g.terms, handle)
	g.mu.Unlock()
}

// claimUnused serializes retirement with the first client input. Adopted PTYs
// have unknown use and must not be reclaimed.
func (g *inputGate) claimUnused(handle string) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.terms[handle]
	if d == nil || !d.spawned || !d.lastHuman.IsZero() || d.retiring {
		return false
	}
	d.retiring = true
	return true
}

func (g *inputGate) releaseRetirement(handle string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if d := g.terms[handle]; d != nil {
		d.retiring = false
	}
}

// observe records client input before writing it. Input that arrives after
// retirement was claimed must not be acknowledged as delivered.
func (g *inputGate) observe(handle, payload string) bool {
	if g == nil || len(payload) == 0 {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.terms[handle]
	if d == nil {
		d = &draftState{}
		g.terms[handle] = d
	}
	if d.retiring {
		return false
	}
	d.lastHuman = time.Now()
	for i := range len(payload) {
		b := payload[i]
		switch {
		case d.escape:
			// CSI/SS3 sequences end on a final byte; a bare ESC pair ends on its second byte.
			if b >= 0x40 && b <= 0x7e && b != '[' && b != 'O' {
				d.escape = false
			}
		case b == 0x1b:
			d.escape = true
		case b == '\r' || b == '\n' || b == 0x03 || b == 0x15: // submit, ctrl+c, ctrl+u
			d.draft = 0
		case b == 0x7f || b == 0x08:
			if d.draft > 0 {
				d.draft--
			}
		case b >= 0x20 && utf8.RuneStart(b):
			d.draft++
		}
	}
	return true
}

// hold is how long deliveries to handle must still wait for its person.
func (g *inputGate) hold(handle string) time.Duration {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	d := g.terms[handle]
	if d == nil {
		return 0
	}
	wait := humanQuiet
	if d.draft > 0 {
		wait = draftHold
	}
	if left := wait - time.Since(d.lastHuman); left > 0 {
		return left
	}
	return 0
}

// terminalView is what delivery needs to know about one live terminal.
type terminalView struct {
	agent *detectedTerminalAgent
}

// liveTerminals maps each live terminal handle to its foreground agent, if any.
func (s *runtimeServer) liveTerminals(ctx context.Context) (map[string]terminalView, bool) {
	if s.terminal == nil || !s.terminal.hasLiveHost() {
		return nil, false
	}
	sessions, err := s.terminal.listSessions(ctx)
	if err != nil {
		return nil, false
	}
	out := make(map[string]terminalView, len(sessions.Sessions))
	for _, sess := range sessions.Sessions {
		if !sess.IsAlive {
			continue
		}
		var view terminalView
		if rec, ok := s.terminal.record(sess); ok {
			view.agent = resolveLiveTerminalAgentForServer(s, sess, rec)
		}
		out[sess.SessionID] = view
	}
	return out, true
}

// agentOnPrompt: the agent waits on a dialog that typing could answer.
func agentOnPrompt(a *detectedTerminalAgent) bool {
	return a != nil && (a.State == "blocked" || a.State == "waiting")
}

// mailDeliveryHold describes why mail cannot be typed into a terminal now.
func (s *runtimeServer) mailDeliveryHold(handle string, view terminalView, alive, interrupt bool) string {
	switch {
	case !alive:
		return "the terminal is not verified live"
	case view.agent == nil:
		return "no agent in the terminal is verified to accept typed mail"
	case agentOnPrompt(view.agent):
		return "the agent is waiting at a prompt that needs a person"
	case s.inputGate.hold(handle) > 0:
		return "a person is typing or has unsent text in the terminal"
	case view.agent.State == "working" && !interrupt:
		return "the agent is still working"
	default:
		return ""
	}
}

// startOrchestrationDelivery runs pending deliveries and worker supervision
// for as long as the runtime runs. kick asks for a pass now.
func (s *runtimeServer) startOrchestrationDelivery(ctx context.Context) {
	h := s.orchestration
	if h == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(deliveryInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-h.kick:
			}
			if !h.hasOrchestrationWork() {
				continue
			}
			passCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			s.orchestrationPass(passCtx)
			cancel()
		}
	}()
}

func (h *orchestrationHub) kickDelivery() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

// hasOrchestrationWork: some running worker to watch or untold terminal mail.
func (h *orchestrationHub) hasOrchestrationWork() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, w := range h.state.Workers {
		if w.Status == "running" {
			return true
		}
	}
	return len(h.pendingMailLocked(time.Now())) > 0
}

// pendingMailLocked groups untold, unread mail by recipient terminal.
func (h *orchestrationHub) pendingMailLocked(now time.Time) map[string][]*orchMessage {
	out := map[string][]*orchMessage{}
	cutoff := now.Add(-pendingMailTTL).UnixMilli()
	for _, m := range h.state.Messages {
		// Bot mail never expires (a paused bot keeps it); other session mailboxes wait for check.
		toBot := strings.HasPrefix(m.To, botMailboxPrefix) && m.BotID != ""
		if m.Read || m.Woken || (!toBot && m.CreatedAt < cutoff) || !(strings.HasPrefix(m.To, "term_") || toBot || h.botReplyLocked(m)) {
			continue
		}
		out[m.To] = append(out[m.To], m)
	}
	return out
}

func (s *runtimeServer) orchestrationPass(ctx context.Context) {
	// Bot chats and structured chat workers take their mail as turns; they need no terminal view.
	h := s.orchestration
	h.mu.Lock()
	var sessionBoxes []string
	var chatWorkerBoxes []*orchWorker
	for mailbox := range h.pendingMailLocked(time.Now()) {
		if strings.HasPrefix(mailbox, botMailboxPrefix) {
			sessionBoxes = append(sessionBoxes, mailbox)
		} else if strings.HasPrefix(mailbox, "term_") {
			if w := h.workerLocked(mailbox); w != nil && w.WorkerSessionID != "" {
				cp := w.clone()
				chatWorkerBoxes = append(chatWorkerBoxes, &cp)
			}
		}
	}
	h.mu.Unlock()
	sort.Strings(sessionBoxes)
	for _, mailbox := range sessionBoxes {
		s.deliverSessionMail(ctx, mailbox)
	}
	for _, cw := range chatWorkerBoxes {
		s.deliverChatWorkerMail(ctx, cw)
	}
	views, ok := s.liveTerminals(ctx)
	if !ok {
		return
	}
	if s.superviseWorkers(views) {
		s.orchestration.broadcastDockUpdate(s.id)
		s.emitClientEvent(struct {
			Type string `json:"type"`
		}{Type: "agentOrchestrationChanged"})
	}
	h.mu.Lock()
	mailboxes := make([]string, 0)
	for mailbox := range h.pendingMailLocked(time.Now()) {
		if strings.HasPrefix(mailbox, "term_") {
			if w := h.workerLocked(mailbox); w != nil && w.WorkerSessionID != "" {
				continue
			}
			mailboxes = append(mailboxes, mailbox)
		}
	}
	h.mu.Unlock()
	sort.Strings(mailboxes)
	for _, mailbox := range mailboxes {
		s.deliverMailbox(ctx, mailbox, views)
	}
}

// deliverMail tries to tell mailbox about its pending mail now; the delivery
// loop retries what it cannot.
func (s *runtimeServer) deliverMail(ctx context.Context, msg orchMessage, views map[string]terminalView) (delivery, hold string) {
	mailbox := msg.To
	if strings.HasPrefix(mailbox, botMailboxPrefix) {
		return s.deliverSessionMail(ctx, mailbox), ""
	}
	if !strings.HasPrefix(mailbox, "term_") {
		return "queued", ""
	}
	h := s.orchestration
	h.mu.Lock()
	var chatWorker *orchWorker
	if w := h.workerLocked(mailbox); w != nil && w.WorkerSessionID != "" {
		cp := w.clone()
		chatWorker = &cp
	}
	h.mu.Unlock()
	if chatWorker != nil {
		delivery, hold = s.deliverChatWorkerMail(ctx, chatWorker)
		if delivery != "woke" && hold != "" {
			h.kickDelivery()
		}
		return delivery, hold
	}
	if views == nil {
		views, _ = s.liveTerminals(ctx)
	}
	hold = "the terminal is not verified live"
	if views != nil {
		var woke bool
		woke, hold = s.deliverMailbox(ctx, mailbox, views)
		if woke {
			return "woke", ""
		}
	}
	h.kickDelivery()
	if hold != "" {
		h.mu.Lock()
		if stored := h.messageLocked(msg.ID); stored != nil && (stored.Read || stored.Woken) {
			hold = ""
		}
		h.mu.Unlock()
	}
	return "queued", hold
}

// deliverMailbox types one pointer naming all of mailbox's untold mail.
// Deliveries are serialised so two passes never type into a terminal at once.
func (s *runtimeServer) deliverMailbox(ctx context.Context, mailbox string, views map[string]terminalView) (woke bool, hold string) {
	h := s.orchestration
	h.deliverMu.Lock()
	defer h.deliverMu.Unlock()

	h.mu.Lock()
	now := time.Now()
	pending := h.pendingMailLocked(now)[mailbox]
	if len(pending) == 0 {
		h.mu.Unlock()
		return false, ""
	}
	interrupt := false
	for _, m := range pending {
		interrupt = interrupt || m.Interrupt
	}
	view, alive := views[mailbox]
	if hold = s.mailDeliveryHold(mailbox, view, alive, interrupt); hold != "" {
		if alive {
			h.bounceHeldWorkerMailLocked(mailbox, pending, hold, now)
		}
		h.mu.Unlock()
		return false, hold
	}
	h.mu.Unlock()

	ids := make([]string, 0, len(pending))
	for _, m := range pending {
		ids = append(ids, m.ID)
	}
	noun := "message"
	if len(ids) > 1 {
		noun = "messages"
	}
	text := fmt.Sprintf("You have %d orchestration %s (%s). Run `%s orchestration check --terminal %s`.",
		len(ids), noun, strings.Join(ids, ", "), s.cliCommandName(), mailbox)
	if interrupt && view.agent.State == "working" {
		if err := s.terminal.host.Write(ctx, mailbox, "\x1b"); err != nil {
			return false, ""
		}
		time.Sleep(workerWakeDelay)
	}
	if err := s.terminal.host.Write(ctx, mailbox, text); err != nil {
		return false, ""
	}
	time.Sleep(workerWakeDelay)
	// A person may have started typing while the pointer went in: leave it
	// unsubmitted for them rather than send their keys with it.
	if s.inputGate.hold(mailbox) > humanQuiet-workerWakeDelay {
		return false, "a person started typing in the terminal"
	}
	if err := s.terminal.host.Write(ctx, mailbox, "\r"); err != nil {
		return false, ""
	}

	h.mu.Lock()
	for _, id := range ids {
		if m := h.messageLocked(id); m != nil {
			m.Woken = true
		}
	}
	h.saveLocked()
	h.mu.Unlock()
	return true, ""
}

// bounceHeldWorkerMailLocked reports a stranded batch without consuming it. The
// escalation itself is the durable boundary; later mail can form a new batch.
func (h *orchestrationHub) bounceHeldWorkerMailLocked(mailbox string, pending []*orchMessage, reason string, now time.Time) {
	cutoff := now.Add(-strandedMailDelay).UnixMilli()
	if pending[0].CreatedAt > cutoff {
		return
	}
	w := h.workerLocked(mailbox)
	if w == nil || w.Status != "running" {
		return
	}
	expired := now.Add(-pendingMailTTL).UnixMilli()
	for i := len(h.state.Messages) - 1; i >= 0; i-- {
		m := h.state.Messages[i]
		if m.Type == "escalation" {
			if m.DispatchID == w.DispatchID && m.StopReason == strandedMailReason {
				return
			}
			continue
		}
		if m.To == mailbox && !m.Read && !m.Woken && m.CreatedAt >= expired && m.CreatedAt <= cutoff {
			h.escalateLocked(w, strandedMailReason, fmt.Sprintf(
				"Queued mail has not reached worker %s: %s. It is still in the worker's inbox.", w.DispatchID, reason,
			), now.UnixMilli())
			h.saveLocked()
			return
		}
	}
}

// superviseWorkers tells coordinators about workers that stopped without
// worker_done: their terminal or agent exited, or the agent waits on a
// prompt. Reports true when any worker changed.
func (s *runtimeServer) superviseWorkers(views map[string]terminalView) bool {
	h := s.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now().UnixMilli()
	changed := false
	if h.agentMisses == nil {
		h.agentMisses = map[string]int{}
	}
	for _, w := range h.state.Workers {
		if w.Status != "running" || w.TerminalHandle == "" || w.WorkerSessionID != "" {
			continue
		}
		view, alive := views[w.TerminalHandle]
		if view.agent == nil && w.SeenAgent && alive {
			h.agentMisses[w.DispatchID]++
		} else {
			delete(h.agentMisses, w.DispatchID)
		}
		switch {
		case !alive:
			h.escalateLocked(w, "exited", "Its terminal closed before it reported worker_done.", now)
			w.Status = "exited"
		case view.agent == nil && w.SeenAgent:
			if h.agentMisses[w.DispatchID] < agentGoneAfter {
				continue
			}
			delete(h.agentMisses, w.DispatchID)
			h.escalateLocked(w, "exited", "Its agent exited to the shell before it reported worker_done.", now)
			w.Status = "exited"
		case agentOnPrompt(view.agent) && !w.Blocked:
			w.SeenAgent, w.Blocked = true, true
			h.escalateLocked(w, "blocked", "Its agent is waiting on a prompt in its terminal.", now)
		case view.agent != nil && !agentOnPrompt(view.agent) && (w.Blocked || !w.SeenAgent):
			w.SeenAgent, w.Blocked = true, false
		default:
			continue
		}
		w.UpdatedAt = now
		changed = true
	}
	if changed {
		h.saveLocked()
	}
	return changed
}

// escalateLocked mails w's coordinator about a worker issue.
func (h *orchestrationHub) escalateLocked(w *orchWorker, reason, detail string, now int64) {
	subject := "Worker " + w.DispatchID + " " + reason
	var botID string
	if request := h.state.WorkerRequests[w.DispatchID]; request != "" {
		if msg := h.messageLocked(request); msg != nil && msg.To == w.CoordinatorTerminal {
			botID = msg.BotID
		}
	}
	if reason == strandedMailReason {
		subject = "Queued mail has not reached the worker"
	}
	h.state.Messages = append(h.state.Messages, &orchMessage{
		ID: newOrchID("msg"), RunID: w.RunID, From: firstNonempty(w.TerminalHandle, "dispatch:"+w.DispatchID),
		To: firstNonempty(w.CoordinatorTerminal, coordinatorMailbox), Type: "escalation",
		Subject: subject, Body: detail, StopReason: reason,
		BotID: botID, SenderVerified: true, SenderTrusted: true,
		TaskID: w.TaskID, DispatchID: w.DispatchID, CreatedAt: now,
	})
}
