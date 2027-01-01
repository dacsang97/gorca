package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (rec *persistedAgentSession) tabID() string {
	return firstNonempty(rec.TabID, rec.SessionID)
}

func (rec *persistedAgentSession) reopenTab() {
	rec.TabClosed = false
	rec.TabID = "agent-session:" + rec.SessionID + ":" + hexHexRandom(12)
}

func (rec *persistedAgentSession) threadWorkspaceID() string {
	if rec.WorkspaceRemoved {
		return ""
	}
	return rec.WorktreeID
}

// Only the initial opening accepts the legacy session alias for close. The
// lifecycle lock serializes this check, tab retirement, and any concurrent reveal.
func (m *agentSessionManager) chatTabCloseTarget(wt, tabID string) (sessionID string, stale bool) {
	sid, versioned := strings.TrimPrefix(tabID, "agent-session:"), false
	if sid != tabID {
		sid, _, versioned = strings.Cut(sid, ":")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sid]
	if rec == nil {
		return "", versioned
	}
	if !workspace.WorktreeIDsEqual(rec.threadWorkspaceID(), wt) || rec.TabID != "" && tabID != rec.TabID {
		return "", true
	}
	return sid, false
}

// Closing a tab only detaches it. The provider, journal and queued messages
// stay with the conversation, not with this opening of its tab.
func (m *agentSessionManager) retireTabChats(wt string, tabIDs map[string]bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result error
	for id := range tabIDs {
		rec := m.sessions[id]
		if rec == nil || rec.TabClosed || !workspace.WorktreeIDsEqual(rec.WorktreeID, wt) ||
			rec.TabID != "" && !tabIDs[rec.TabID] {
			continue
		}
		rec.TabClosed = true
		if err := m.saveSessionLocked(rec); err != nil {
			rec.TabClosed = false
			result = errors.Join(result, err)
		}
	}
	return result
}

// Workspace removal permanently detaches its conversations. A later checkout
// can reuse the same catalog ID, so an existence check at reveal time is not
// sufficient. The provider session and journal remain untouched.
func (c catalog) invalidateThreadWorkspaces(matches func(string) bool) error {
	if c.server == nil || c.server.agentSessions == nil {
		return nil
	}
	c.server.tabLifecycleMu.Lock()
	defer c.server.tabLifecycleMu.Unlock()
	m := c.server.agentSessions
	m.mu.Lock()
	defer m.mu.Unlock()
	var result error
	for _, rec := range m.sessions {
		if rec.threadWorkspaceID() == "" || !matches(rec.WorktreeID) {
			continue
		}
		rec.WorkspaceRemoved, rec.TabClosed = true, true
		if err := m.saveSessionLocked(rec); err != nil {
			m.scheduleDirtySaveLocked(rec.SessionID)
			result = errors.Join(result, err)
		}
	}
	return result
}

func (c catalog) invalidateWorktreeThreads(wt string) *orcarpc.RPCError {
	if err := c.invalidateThreadWorkspaces(func(id string) bool { return workspace.WorktreeIDsEqual(id, wt) }); err != nil {
		return rpcError("runtime_error", "Workspace removed, but its chat history could not be updated: "+err.Error())
	}
	return nil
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
		wtID = rec.threadWorkspaceID()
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

	m.server.tabLifecycleMu.Lock()
	m.mu.Lock()
	if m.sessions[p.SessionID] != rec || rec.threadWorkspaceID() != wtID || ctx.Err() != nil {
		m.mu.Unlock()
		m.server.tabLifecycleMu.Unlock()
		return mutationRefusal("agent_session_operation_unknown", "This chat changed while it was opening.", nil), nil, true
	}
	changed, agent := rec.TabClosed, rec.Agent
	if changed {
		previousTabID := rec.TabID
		rec.reopenTab()
		if err := m.saveSessionLocked(rec); err != nil {
			rec.TabClosed = true
			rec.TabID = previousTabID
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
	return map[string]any{"ok": true, "sessionId": p.SessionID, "workspaceId": wt.ID, "agent": agent, "readable": true}, nil, true
}
