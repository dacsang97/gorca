package orcadserver

// Updates during turns. An agent runs in a detached relay that outlives gorcad, so an update may
// replace gorcad in the middle of a turn: the relay spools what the agent writes, and the next
// gorcad reads on from the last line applied, with the driver state stored beside it. Only work
// that lives in this process alone makes an update wait.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	// updateHandoverFile marks, in the relay root, that the gorcad before this one stopped for an
	// update. What agents wrote since is news, not history.
	updateHandoverFile = "update-handover"
	// updateHandoverFresh bounds how old a marker may be: a next start that came much later is
	// not the update's.
	updateHandoverFresh = 5 * time.Minute
)

var errUpdateInProgress = runtimeUpdateBusy("GOrca is restarting for an update. Try again in a few seconds.")

// holdForUpdate stops the chats from changing so another gorcad can take them over: no relay line
// is applied and no turn starts until release(false), or for good after release(true). When
// something would be lost it holds nothing and says what the update waits for.
func (m *agentSessionManager) holdForUpdate() (release func(committed bool), waitingFor string) {
	if m == nil {
		return func(bool) {}, ""
	}
	// Waits for the lines being applied now. A line applied halfway could take a queued message
	// off its queue without starting it.
	m.relayGate.Lock()
	defer m.relayGate.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updating = true
	for sid, rec := range m.sessions {
		if why := m.updateWouldLoseLocked(sid, rec); why != "" {
			m.updating = false
			return nil, fmt.Sprintf("%q %s", firstNonempty(rec.Title, rec.Agent, sid), why)
		}
	}
	// A held turn lock is a turn on its way to an agent, or a chat being closed. Whoever takes one
	// after this check finds updating set.
	for sid, turnMu := range m.turnLocks {
		if !turnMu.TryLock() {
			m.updating = false
			title := sid
			if rec := m.sessions[sid]; rec != nil {
				title = firstNonempty(rec.Title, rec.Agent, sid)
			}
			return nil, fmt.Sprintf("%q is starting or ending a turn", title)
		}
		turnMu.Unlock()
	}
	return func(committed bool) {
		if committed {
			if m.relayRoot == "" {
				return
			}
			_ = orcad.WritePrivateFileAtomic(filepath.Join(m.relayRoot, updateHandoverFile), nil)
			return
		}
		m.mu.Lock()
		m.updating = false
		m.mu.Unlock()
	}, ""
}

// updateWouldLoseLocked says what of a chat's work only this process holds, or "".
func (m *agentSessionManager) updateWouldLoseLocked(sid string, rec *persistedAgentSession) string {
	switch {
	case m.chatUnsavedLocked(sid):
		return "can't be saved because the disk is full"
	case rec.queuedDispatches != 0:
		return "is about to send a waiting message"
	case rec.Bot != nil && rec.Bot.Stopping:
		return "is stopping a background turn"
	case m.forkCopyPendingLocked(sid):
		return "is being copied into a new chat"
	case !rec.AwaitingTurnEnd && (rec.Status == "idle" || rec.Status == "error"):
		return ""
	case rec.Bot != nil && rec.Bot.LookAround:
		return "is looking around"
	case rec.Bot != nil && rec.Bot.GroupID != "":
		return "is answering in a group"
	case m.drivers[sid] == nil || len(rec.DriverState) == 0 || !m.relayMayBeAlive(sid):
		return "is running a turn that would not survive the restart"
	case rec.Bot != nil && m.server != nil && m.server.botToolsState().pipesOf(rec.Bot.BotID) > 0:
		return "is using a command tool that GOrca runs for it"
	}
	return ""
}

// refuseDuringUpdateLocked refuses a turn that would start while the chats are being handed over.
func (m *agentSessionManager) refuseDuringUpdateLocked() *orcarpc.RPCError {
	if m.updating {
		return errUpdateInProgress
	}
	return nil
}

// takeUpdateHandover reports whether the gorcad before this one stopped for an update just now.
func (m *agentSessionManager) takeUpdateHandover() bool {
	path := filepath.Join(m.relayRoot, updateHandoverFile)
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	return time.Since(st.ModTime()) < updateHandoverFresh
}
