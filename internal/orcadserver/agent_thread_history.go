package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// retireTabChats is called under the tab lifecycle lock, after the saved tab
// state is retired. The session itself remains usable through history.
func (m *agentSessionManager) retireTabChats(wt string, tabIDs map[string]bool) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var retired []string
	var result error
	for id := range tabIDs {
		rec := m.sessions[strings.TrimPrefix(id, "agent-session:")]
		if rec == nil || rec.TabClosed || !workspace.WorktreeIDsEqual(rec.WorktreeID, wt) {
			continue
		}
		rec.TabClosed = true
		if err := m.saveSessionLocked(rec); err != nil {
			rec.TabClosed = false
			result = errors.Join(result, err)
			continue
		}
		retired = append(retired, rec.SessionID)
	}
	return retired, result
}

// A reveal and the stop that follows retirement share the turn lock. Never
// stop the provider of a conversation that was reopened after tab retirement.
func (m *agentSessionManager) stopRetiredChat(ctx context.Context, wt, sessionID string) {
	turnMu := m.sessionTurnMutex(sessionID)
	turnMu.Lock()
	defer turnMu.Unlock()
	m.mu.Lock()
	rec := m.sessions[sessionID]
	stillRetired := rec != nil && rec.TabClosed && workspace.WorktreeIDsEqual(rec.WorktreeID, wt)
	m.mu.Unlock()
	if stillRetired {
		m.closeOrDeleteSessionLocked(ctx, sessionID, false)
	}
}

// A reveal names only a conversation. Its original workspace comes from the
// host record, never from a caller-supplied path or a nearby workspace.
func (m *agentSessionManager) revealSession(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError, bool) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(raw, &p) != nil || !isValidSafeIdentifier(p.SessionID) {
		return nil, rpcError("invalid_argument", "Invalid sessionId"), true
	}
	m.mu.Lock()
	rec := m.sessions[p.SessionID]
	wtID := ""
	if rec != nil {
		wtID = rec.WorktreeID
	}
	m.mu.Unlock()
	if rec == nil {
		return mutationRefusal("agent_session_identity_required", "This chat is no longer on this host.", nil), nil, true
	}
	if wtID == "" {
		return mutationRefusal("agent_session_workspace_removed", "This chat has no recoverable workspace.", nil), nil, true
	}
	wt, rpcErr := m.server.catalog.resolveWorktree(ctx, wtID)
	if rpcErr != nil {
		if rpcErr.Code == "worktree_not_found" {
			return mutationRefusal("agent_session_workspace_removed", "This workspace is no longer available.", nil), nil, true
		}
		return nil, rpcErr, true
	}
	if wt.ArchivedFlag() {
		return mutationRefusal("agent_session_workspace_removed", "This workspace is archived.", nil), nil, true
	}

	turnMu := m.sessionTurnMutex(p.SessionID)
	turnMu.Lock()
	defer turnMu.Unlock()
	m.server.tabLifecycleMu.Lock()
	m.mu.Lock()
	if m.sessions[p.SessionID] != rec || rec.WorktreeID != wtID || ctx.Err() != nil {
		m.mu.Unlock()
		m.server.tabLifecycleMu.Unlock()
		return mutationRefusal("agent_session_operation_unknown", "This chat changed while it was opening.", nil), nil, true
	}
	changed, agent := rec.TabClosed, rec.Agent
	if changed {
		rec.TabClosed = false
		if err := m.saveSessionLocked(rec); err != nil {
			rec.TabClosed = true
			m.mu.Unlock()
			m.server.tabLifecycleMu.Unlock()
			return nil, rpcError("runtime_error", "Could not reopen chat: "+err.Error()), true
		}
	}
	m.mu.Unlock()
	m.server.tabLifecycleMu.Unlock()
	if changed {
		m.server.broadcastSessionTabsUpdated(wt.ID)
	}
	return map[string]any{"ok": true, "sessionId": p.SessionID, "workspaceId": wt.ID, "agent": agent}, nil, true
}
