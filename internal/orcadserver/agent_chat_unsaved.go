package orcadserver

import (
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Chats the disk has no room for. Such a chat goes on in memory for a short while, says so, and
// then ends its turn: what an agent does past that point would be gone once gorcad stops. It is
// saved, and its waiting messages run, as soon as there is room.

const (
	diskFullCode = "disk_full"

	unsavedChatNotice = "This chat can't be saved: the disk is full on the computer it runs on. Free up space there soon, or GOrca stops the agent."
	unsavedTurnReason = "GOrca stopped the agent because this chat could not be saved: " + diskFullReason
)

// unsavedPace is how often an unsaved chat is saved again, and how long its turn may go on.
type unsavedPace struct{ retry, endTurn time.Duration }

var defaultUnsavedPace = unsavedPace{retry: 2 * time.Second, endTurn: relayDiskFullWait}

// unsavedChat is a chat whose last save found the disk full. watchUnsaved owns it until a later
// save worked and the messages that waited for that have started.
type unsavedChat struct {
	since time.Time
	saved bool
}

// noteSaveLocked takes in how a save of rec went.
func (m *agentSessionManager) noteSaveLocked(rec *persistedAgentSession, err error) {
	sid := rec.SessionID
	u := m.unsaved[sid]
	switch {
	case !orcad.IsDiskFull(err):
		if u != nil && err == nil {
			u.saved = true
		}
	case u != nil:
		if u.saved {
			u.saved, u.since = false, time.Now()
		}
	case !m.closed:
		if m.unsaved == nil {
			m.unsaved = make(map[string]*unsavedChat)
		}
		m.unsaved[sid] = &unsavedChat{since: time.Now()}
		go m.watchUnsaved(rec)
	}
}

// chatUnsavedLocked reports whether the chat's last save found the disk full.
func (m *agentSessionManager) chatUnsavedLocked(sid string) bool {
	u := m.unsaved[sid]
	return u != nil && !u.saved
}

func (m *agentSessionManager) watchUnsaved(rec *persistedAgentSession) {
	sid := rec.SessionID
	pace := defaultUnsavedPace
	m.mu.Lock()
	if m.unsavedPaceForTest != nil {
		pace = *m.unsavedPaceForTest
	}
	if m.sessions[sid] == rec && m.chatUnsavedLocked(sid) {
		m.noteChatLocked(rec, "error", unsavedChatNotice)
	}
	m.mu.Unlock()
	for {
		time.Sleep(pace.retry)
		m.mu.Lock()
		if m.closed || m.sessions[sid] != rec {
			if m.sessions[sid] != rec {
				delete(m.unsaved, sid)
			}
			m.mu.Unlock()
			return
		}
		u := m.unsaved[sid]
		if !u.saved {
			_ = m.saveSessionLocked(rec)
		}
		if u.saved && !m.updating {
			delete(m.unsaved, sid)
			next := m.takeHeldQueueLocked(rec)
			m.mu.Unlock()
			if next != nil {
				m.dispatchNextQueuedTurnAsync(sid, *next)
			}
			return
		}
		turnID := ""
		if rec.AwaitingTurnEnd && time.Since(u.since) >= pace.endTurn {
			turnID = rec.ActiveTurnID
		}
		m.mu.Unlock()
		if turnID != "" {
			m.endUnsavedTurn(rec, turnID)
		}
	}
}

// takeHeldQueueLocked takes the first of the messages that waited for the chat to be saved.
func (m *agentSessionManager) takeHeldQueueLocked(rec *persistedAgentSession) *queuedUserMessage {
	if rec.AwaitingTurnEnd || rec.queuedDispatches != 0 || len(rec.QueuedMessages) == 0 || m.updating {
		return nil
	}
	q := takeQueuedTurnLocked(rec)
	m.markQueueDirtyLocked(rec.SessionID)
	m.publishLocked(rec.SessionID)
	_ = m.saveSessionLocked(rec)
	return &q
}

// endUnsavedTurn ends the turn, and its agent, of a chat that stayed unsaved for too long.
func (m *agentSessionManager) endUnsavedTurn(rec *persistedAgentSession, turnID string) {
	sid := rec.SessionID
	// No later turn can start, and take the relay, while this holds.
	turnMu := m.sessionTurnMutex(sid)
	turnMu.Lock()
	defer turnMu.Unlock()
	m.mu.Lock()
	if m.updating || m.sessions[sid] != rec || !rec.AwaitingTurnEnd || rec.ActiveTurnID != turnID || !m.chatUnsavedLocked(sid) {
		m.mu.Unlock()
		return
	}
	outcome := agentwire.Failed
	if rec.Stopping {
		outcome = agentwire.Cancelled
	}
	var fx reduceEffects
	m.finishTurnLocked(rec, outcome, unsavedTurnReason, nil, true, &fx)
	fx.retire = true
	m.settleLocked(rec, fx)
	m.mu.Unlock()
	m.afterReduce(rec, fx)
}

// refuseUnsavableLocked refuses a message the chat has no room to keep.
func (m *agentSessionManager) refuseUnsavableLocked(rec *persistedAgentSession) *orcarpc.RPCError {
	if orcad.IsDiskFull(m.saveSessionLocked(rec)) {
		return rpcError(diskFullCode, diskFullReason)
	}
	return nil
}
