package orcadserver

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func chatConversationRow(rec *persistedAgentSession) map[string]any {
	state := "done"
	switch {
	case promptOpenLocked(rec) || rec.Status == "error":
		state = "blocked"
	case rec.AwaitingTurnEnd || rec.Status == "running":
		state = "working"
	case len(rec.Items) == 0:
		state = "waiting"
	}
	var last any
	for i := len(rec.Items) - 1; i >= 0; i-- {
		item := rec.Items[i]
		if item != nil && item.Kind == rowAssistant && item.ParentID == "" && item.Text != "" {
			text := visibleChatText(rec, item)
			if text == "" {
				continue
			}
			last = text
			break
		}
	}
	workspace := rec.WorktreeID
	if rec.WorktreePath != "" {
		workspace = filepath.Base(rec.WorktreePath)
	}
	return map[string]any{"sessionId": rec.SessionID, "orcaSessionId": rec.SessionID, "worktreeId": rec.WorktreeID, "workspace": workspace, "agent": rec.Agent, "title": rec.Title, "status": rec.Status, "fence": rec.Fence, "state": state, "updatedAt": rec.UpdatedAt, "kind": "chat", "lastAssistantMessage": last}
}

func (m *agentSessionManager) chatConversation(req localrpc.Request) (any, *orcarpc.RPCError) {
	var p struct {
		ID, Agent, SessionID, Worktree, WorktreeID, State string
		Limit                                             int
	}
	if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid agent parameters")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.Method == "agent.list" {
		wt := strings.TrimPrefix(firstNonempty(p.WorktreeID, p.Worktree), "id:")
		rows := []map[string]any{}
		for _, rec := range m.sessions {
			if wt != "" && rec.WorktreeID != wt {
				continue
			}
			row := chatConversationRow(rec)
			if p.State == "" || row["state"] == p.State {
				rows = append(rows, row)
			}
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i]["updatedAt"] == rows[j]["updatedAt"] {
				return rows[i]["sessionId"].(string) < rows[j]["sessionId"].(string)
			}
			return rows[i]["updatedAt"].(int64) > rows[j]["updatedAt"].(int64)
		})
		return map[string]any{"agents": rows, "truncated": false, "hostScope": defaultLocalHostScope()}, nil
	}
	id := firstNonempty(p.ID, p.SessionID, p.Agent)
	rec := m.sessions[id]
	if rec == nil {
		return nil, rpcError("agent_unknown", "Agent session not found: "+id)
	}
	row := chatConversationRow(rec)
	if req.Method == "agent.show" {
		row["items"] = storedItemsLocked(rec)
		return map[string]any{"orcaSessionId": id, "kind": "chat", "places": []any{chatConversationRow(rec)}, "agent": row}, nil
	}
	if p.Limit == 0 {
		p.Limit = 20
	}
	if p.Limit < 1 || p.Limit > 100 {
		return nil, rpcError("invalid_argument", "limit must be between 1 and 100")
	}
	entries := []map[string]any{}
	start := max(0, len(rec.Items)-p.Limit)
	for _, item := range rec.Items[start:] {
		if item == nil {
			continue
		}
		switch item.Kind {
		case rowUser, rowAssistant:
			text := visibleChatText(rec, item)
			if item.Kind == rowAssistant && text == "" {
				continue
			}
			entries = append(entries, map[string]any{"kind": "message", "role": item.Kind, "text": orcarpc.PlainBotMentions(text)})
		case rowTool:
			entries = append(entries, map[string]any{"kind": "tool", "name": item.ToolName, "state": item.ToolStatus})
		case rowApproval, rowQuestion:
			entries = append(entries, map[string]any{"kind": item.Kind, "text": firstNonempty(item.Text, item.Title), "pending": item.Resolution == ""})
		case rowNotice:
			if item.Tone == "error" {
				entries = append(entries, map[string]any{"kind": "error", "text": item.Text})
			}
		}
	}
	return map[string]any{"orcaSessionId": id, "kind": "chat", "source": "chat", "agent": rec.Agent, "entries": entries, "limited": start > 0, "state": row["state"]}, nil
}
