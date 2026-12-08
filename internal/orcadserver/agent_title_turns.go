package orcadserver

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"
)

// titleTurnTracker follows each live terminal's title so a hookless agent can be told apart
// at rest: a pane whose title went from working back to rest has finished a turn, while a
// pane merely sitting at rest (just launched, restored, or never seen working) is idle. A
// finished turn is also announced once, through the completion callback, following Orca's
// title completion rules:
//   - only a working -> rest edge completes a turn (agent-completion-title-observer.ts:82-104);
//   - every working title starts a new turn, and a turn completes at most once, with a
//     replay guard for the same turn (agent-completion-coordinator.ts:232-250,
//     agent-completion-notification-controller.ts:15,160-173);
//   - the announcement waits out a quiet window that a new working title cancels, so a
//     title flickering between tool calls announces nothing (AGENT_DONE_QUIET_MS,
//     agent-transitions.ts:11; agent-completion-notification-controller.ts:244-271);
//   - a working title right after a hook-reported completion is that completion's replay and
//     opens no turn (agent-completion-coordinator.ts:235-240).
type titleTurnTracker struct {
	mu       sync.Mutex
	byHandle map[string]*titleTurnState

	// quiet is how long a turn end must hold before it is announced.
	quiet time.Duration
	now   func() time.Time
	// onComplete announces a finished turn. It runs without the tracker lock held.
	onComplete func(handle, title string)
}

type titleTurnState struct {
	title string
	// turn counts working titles; armed is set by one and cleared by the turn end it leads to.
	turn  int
	armed bool
	// completed records that the last turn ended; the next working title clears it.
	completed bool

	lastCompletedTurn  int
	lastCompletionTurn string
	lastCompletionAt   time.Time
	lastCompletionHook bool

	// pending is the announcement waiting out the quiet window; its token identifies it to
	// the timer, which may fire before AfterFunc returns.
	pending      *time.Timer
	pendingToken *struct{}
}

const (
	// maxTrackedTitleTurns bounds the tracker when exit events are missed.
	maxTrackedTitleTurns = 4096
	// titleCompletionQuiet is Orca's AGENT_DONE_QUIET_MS.
	titleCompletionQuiet = 1500 * time.Millisecond
	// titleCompletionReplayGuard is Orca's COMPLETION_REPLAY_GUARD_MS.
	titleCompletionReplayGuard = time.Second
)

func newTitleTurnTracker() *titleTurnTracker {
	return &titleTurnTracker{
		byHandle: make(map[string]*titleTurnState),
		quiet:    titleCompletionQuiet,
		now:      time.Now,
	}
}

// observe records a title seen for a terminal. Repeated titles change nothing, so callers may
// report the current title as often as they like.
func (t *titleTurnTracker) observe(handle, title string) {
	if t == nil || handle == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.observeLocked(handle, title)
}

func (t *titleTurnTracker) observeLocked(handle, title string) *titleTurnState {
	st := t.byHandle[handle]
	if st == nil {
		if len(t.byHandle) >= maxTrackedTitleTurns {
			for _, old := range t.byHandle {
				old.cancelPending()
			}
			clear(t.byHandle)
		}
		st = &titleTurnState{lastCompletedTurn: -1}
		t.byHandle[handle] = st
	} else if st.title == title {
		return st
	}
	st.title = title
	agent, status := detectAgentTitle(title)
	switch {
	case status == titleStatusWorking:
		// A working title cancels a turn end that has not been announced yet.
		st.cancelPending()
		if st.lastCompletionHook && t.now().Sub(st.lastCompletionAt) < titleCompletionReplayGuard {
			break
		}
		st.turn++
		st.armed = true
		st.completed = false
	case status == titleStatusPermission:
		// Needing input is not the end of the turn; the agent resumes after the answer.
	case st.armed && (status == titleStatusIdle || agent != ""):
		// Back at rest under the agent's own title: the turn is over. A bare shell or
		// unrelated title proves nothing, so the turn stays open until the agent's title returns.
		st.armed = false
		st.completed = true
		t.scheduleCompletionLocked(handle, st)
	}
	return st
}

func (st *titleTurnState) cancelPending() {
	if st.pending != nil {
		st.pending.Stop()
	}
	st.pending, st.pendingToken = nil, nil
}

func (t *titleTurnTracker) scheduleCompletionLocked(handle string, st *titleTurnState) {
	if t.onComplete == nil || st.lastCompletedTurn == st.turn {
		return
	}
	st.cancelPending()
	turn, token := st.turn, &struct{}{}
	st.pendingToken = token
	st.pending = time.AfterFunc(t.quiet, func() { t.announce(handle, st, token, turn) })
}

func (t *titleTurnTracker) announce(handle string, st *titleTurnState, pendingToken *struct{}, turn int) {
	t.mu.Lock()
	if t.byHandle[handle] != st || st.pendingToken != pendingToken {
		t.mu.Unlock()
		return
	}
	st.pending, st.pendingToken = nil, nil
	now := t.now()
	token := "turn:" + strconv.Itoa(turn)
	if st.turn != turn || !st.completed || st.lastCompletedTurn == turn ||
		(token == st.lastCompletionTurn && now.Sub(st.lastCompletionAt) < titleCompletionReplayGuard) {
		t.mu.Unlock()
		return
	}
	st.lastCompletedTurn = turn
	st.lastCompletionTurn = token
	st.lastCompletionAt = now
	st.lastCompletionHook = false
	title, onComplete := st.title, t.onComplete
	t.mu.Unlock()
	onComplete(handle, title)
}

// noteHookCompletion records that hooks announced this pane's turn end, so the title lane
// neither announces the same turn again nor treats its trailing working title as a new turn.
func (t *titleTurnTracker) noteHookCompletion(handle string) {
	if t == nil || handle == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.byHandle[handle]
	if st == nil {
		st = &titleTurnState{}
		t.byHandle[handle] = st
	}
	st.cancelPending()
	st.armed = false
	st.lastCompletedTurn = st.turn
	st.lastCompletionTurn = "turn:" + strconv.Itoa(st.turn)
	st.lastCompletionAt = t.now()
	st.lastCompletionHook = true
}

// restState reports the row state for a hookless agent at rest with the given current title:
// "done" after an observed turn end, otherwise "idle".
func (t *titleTurnTracker) restState(handle, title string) string {
	if t == nil || handle == "" {
		return "idle"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.observeLocked(handle, title).completed {
		return "done"
	}
	return "idle"
}

// titleTurnTracker returns the server's tracker, creating it on first use.
func (s *runtimeServer) titleTurnTracker() *titleTurnTracker {
	if s == nil {
		return nil
	}
	s.titleTurnsOnce.Do(func() {
		s.titleTurns = newTitleTurnTracker()
		s.titleTurns.onComplete = s.announceTitleTurnCompletion
	})
	return s.titleTurns
}

func (t *titleTurnTracker) forget(handle string) {
	if t == nil || handle == "" {
		return
	}
	t.mu.Lock()
	if st := t.byHandle[handle]; st != nil {
		st.cancelPending()
	}
	delete(t.byHandle, handle)
	t.mu.Unlock()
}

// observeMetaFrame feeds a PTY title change from the host's meta event.
func (t *titleTurnTracker) observeMetaFrame(handle string, payload json.RawMessage) {
	if t == nil || handle == "" || len(payload) == 0 {
		return
	}
	var meta struct {
		Title *string `json:"title"`
	}
	if json.Unmarshal(payload, &meta) != nil || meta.Title == nil {
		return
	}
	t.observe(handle, *meta.Title)
}

// announceTitleTurnCompletion sends the "agent finished" alert for a hookless turn end through
// the same mobile notification path hooks use. Panes whose hooks report status are left to
// the hook lane, as Orca suppresses title completion while a hook owns the turn
// (pane-agent-title-lifecycle.ts:17-25), and the alert needs agent evidence for the pane.
func (s *runtimeServer) announceTitleTurnCompletion(handle, title string) {
	if s == nil || s.mobileNotifications == nil || s.terminal == nil || !s.terminal.hasLiveHost() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	sessions, err := s.terminal.listSessions(ctx)
	if err != nil {
		return
	}
	for _, sess := range sessions.Sessions {
		if !sess.IsAlive || sess.SessionID != handle {
			continue
		}
		rec, ok := s.terminal.record(sess)
		if !ok || rec.WorktreeID == "" {
			return
		}
		if s.agentHooks != nil && s.agentHooks.LookupStatus(sess) != nil {
			return
		}
		if det := resolveLiveTerminalAgentForServer(s, sess, rec); det == nil || det.State != "done" {
			return
		}
		s.emitMobileAgentNotification(rec.WorktreeID, terminalNotificationPaneKey(rec), "done", s.titleCompletionAlertRequest(rec.WorktreeID, title))
		return
	}
}

// titleCompletionAlertRequest is the request Orca's desktop words a title-only completion
// from (dispatch-terminal-notification.ts:182-221): workspace labels and the pane title, with
// no agent snapshot, since no hook reported the turn. buildAgentNotificationOptions then
// gives Orca's "Task complete in <worktree>" alert. The worktree falls back to the pane
// title, as getNotificationWorkspaceLabels does (notification-workspace-labels.ts:74).
func (s *runtimeServer) titleCompletionAlertRequest(worktreeID, title string) agentNotificationRequest {
	req := agentNotificationRequest{TerminalTitle: title}
	req.RepoLabel, req.WorktreeLabel = s.notificationWorkspaceLabels(worktreeID, firstNonempty(strings.TrimSpace(title), "workspace"))
	return req
}
