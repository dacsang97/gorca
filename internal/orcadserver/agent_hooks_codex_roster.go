package orcadserver

import (
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
)

type codexPaneRoster struct {
	binding    *paneHookBinding
	root, path string
	reader     agenthooks.CodexRosterReader
}

func (b *paneHookBinding) noteDirectCodexChild(ev agenthooks.EventRequest, sessionID string) {
	if ev.Provider != agenthooks.ProviderCodex || b.AgentType != ev.Provider || !b.Active ||
		agenthooks.SanitizeOpaqueID(firstNonempty(ev.ChildParentSessionID, sessionID), agenthooks.MaxOpaqueIDBytes) != b.ActiveSessionID {
		return
	}
	id := agenthooks.SanitizeOpaqueID(ev.ChildID, agenthooks.MaxOpaqueIDBytes)
	if id == "" || (ev.ChildState != "done" && ev.ChildState != "waiting" && ev.ChildState != "working") {
		return
	}
	if b.codexChildHooks == nil {
		b.codexChildHooks = make(map[string]int64)
	}
	if len(b.codexChildHooks) >= maxPaneHookChildren*4 && b.codexChildHooks[id] == 0 {
		var oldest string
		var at int64
		for key, when := range b.codexChildHooks {
			if oldest == "" || when < at {
				oldest, at = key, when
			}
		}
		delete(b.codexChildHooks, oldest)
	}
	b.codexChildHooks[id] = time.Now().UnixMilli()
}

// The presence watcher owns the cursors. File IO never holds the pane or manager lock.
func (m *agentHookManager) pollCodexRosters(sessions []ptyhost.Session, cursors map[string]*codexPaneRoster) {
	if m == nil {
		return
	}
	for _, sess := range sessions {
		m.mu.Lock()
		b := m.byHandle[sess.SessionID]
		if !m.enabled || !sess.IsAlive || b == nil || b.IncarnationID != sess.IncarnationID ||
			!b.Active || b.AgentType != agenthooks.ProviderCodex || b.ActiveSessionID == "" || b.CodexTranscriptPath == "" {
			m.mu.Unlock()
			delete(cursors, sess.SessionID)
			continue
		}
		cursor := cursors[sess.SessionID]
		if cursor == nil || cursor.binding != b || cursor.root != b.ActiveSessionID || cursor.path != b.CodexTranscriptPath {
			cursor = &codexPaneRoster{binding: b, root: b.ActiveSessionID, path: b.CodexTranscriptPath}
			cursors[sess.SessionID] = cursor
		}
		var children [maxPaneHookChildren]string
		ids := children[:0]
		for _, child := range b.Children {
			ids = append(ids, child.ID)
		}
		m.mu.Unlock()
		updates, _ := cursor.reader.Read(cursor.path, cursor.root, ids)
		if len(updates) == 0 {
			continue
		}
		b.ingestMu.Lock()
		m.mu.Lock()
		changed, alert := false, ""
		if m.enabled && m.byHandle[sess.SessionID] == b && b.Active && b.ActiveSessionID == cursor.root && b.CodexTranscriptPath == cursor.path {
			for _, update := range updates {
				if at := b.codexChildHooks[update.ID]; at > 0 && (update.AtMS == 0 || update.AtMS < at) {
					continue
				}
				_, publish, completion := b.applyChildUpdate(agenthooks.EventRequest{
					Provider: agenthooks.ProviderCodex, ChildID: update.ID,
					ChildState: update.State, ChildLabel: update.Label,
				}, cursor.root)
				changed = changed || publish
				if completion != "" {
					alert = completion
				}
			}
		}
		snap := b.persistedPaneHookBinding
		m.mu.Unlock()
		if changed {
			if len(snap.Children) != 0 {
				alert = ""
			}
			m.persistBinding(snap)
			m.publishHookTransition(snap, true, alert)
		}
		b.ingestMu.Unlock()
	}
	m.mu.Lock()
	for handle, cursor := range cursors {
		if m.byHandle[handle] != cursor.binding {
			delete(cursors, handle)
		}
	}
	m.mu.Unlock()
}
