package orcadserver

import (
	"encoding/json"
	"sync"
)

// titleTurnTracker follows each live terminal's title so a hookless agent can be told apart
// at rest: a pane whose title went from working back to rest has finished a turn, while a
// pane merely sitting at rest (just launched, restored, or never seen working) is idle. This
// mirrors Orca's title completion observer, which announces completion only on a working ->
// rest edge.
type titleTurnTracker struct {
	mu       sync.Mutex
	byHandle map[string]*titleTurnState
}

type titleTurnState struct {
	title string
	// armed is set by a working title and cleared by the completion it leads to.
	armed bool
	// completed records that the last turn ended; the next working title clears it.
	completed bool
}

// maxTrackedTitleTurns bounds the tracker when exit events are missed.
const maxTrackedTitleTurns = 4096

func newTitleTurnTracker() *titleTurnTracker {
	return &titleTurnTracker{byHandle: make(map[string]*titleTurnState)}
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
			clear(t.byHandle)
		}
		st = &titleTurnState{}
		t.byHandle[handle] = st
	} else if st.title == title {
		return st
	}
	st.title = title
	agent, status := detectAgentTitle(title)
	switch {
	case status == titleStatusWorking:
		st.armed = true
		st.completed = false
	case status == titleStatusPermission:
		// Needing input is not the end of the turn; the agent resumes after the answer.
	case st.armed && (status == titleStatusIdle || agent != ""):
		// Back at rest under the agent's own title: the turn is over. A bare shell or
		// unrelated title proves nothing, so the turn stays open until the agent's title returns.
		st.armed = false
		st.completed = true
	}
	return st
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
	s.titleTurnsOnce.Do(func() { s.titleTurns = newTitleTurnTracker() })
	return s.titleTurns
}

func (t *titleTurnTracker) forget(handle string) {
	if t == nil || handle == "" {
		return
	}
	t.mu.Lock()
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
