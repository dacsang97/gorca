package orcarpc

import (
	"context"
	"encoding/json"
	"strings"
)

type WorktreeAgentRow struct {
	PaneKey          string `json:"paneKey"`
	Address          string `json:"address,omitempty"`
	OrcaSessionID    string `json:"orcaSessionId,omitempty"`
	ParentPaneKey    string `json:"parentPaneKey,omitempty"`
	State            string `json:"state"`
	AgentType        string `json:"agentType,omitempty"`
	Prompt           string `json:"prompt,omitempty"`
	TaskTitle        string `json:"taskTitle,omitempty"`
	DisplayName      string `json:"displayName,omitempty"`
	ConversationName string `json:"conversationName,omitempty"`
	ToolName         string `json:"toolName,omitempty"`
	StateStartedAt   int64  `json:"stateStartedAt,omitempty"`
	UpdatedAt        int64  `json:"updatedAt,omitempty"`
	HasLivePty       bool   `json:"hasLivePty,omitempty"`
}

type WorktreePSSummary struct {
	WorktreeID        string             `json:"worktreeId"`
	RepoID            string             `json:"repoId"`
	HostID            string             `json:"hostId,omitempty"`
	Repo              string             `json:"repo,omitempty"`
	Path              string             `json:"path,omitempty"`
	Branch            string             `json:"branch,omitempty"`
	DisplayName       string             `json:"displayName,omitempty"`
	IsArchived        bool               `json:"isArchived,omitempty"`
	IsMainWorktree    bool               `json:"isMainWorktree,omitempty"`
	IsActive          bool               `json:"isActive,omitempty"`
	LiveTerminalCount int                `json:"liveTerminalCount,omitempty"`
	Status            string             `json:"status,omitempty"`
	Agents            []WorktreeAgentRow `json:"agents,omitempty"`
}

// WorktreeProcess is a flattened agent/session view derived from worktree.ps.
type WorktreeProcess struct {
	ID             string `json:"id"`
	WorktreeID     string `json:"worktreeId"`
	WorktreeName   string `json:"worktreeName,omitempty"`
	HostKind       string `json:"hostKind,omitempty"`
	TerminalHandle string `json:"terminalHandle,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
	Agent          string `json:"agent,omitempty"`
	Name           string `json:"name,omitempty"`
	Status         string `json:"status"` // "blocked" | "done" | "working" | "idle"
	Summary        string `json:"summary,omitempty"`
	ParentID       string `json:"parentId,omitempty"`
	Role           string `json:"role,omitempty"`
	StateStartedAt int64  `json:"stateStartedAt,omitempty"`
	UpdatedAt      int64  `json:"updatedAt,omitempty"`
}

func (c *Client) WorktreePSSummaries(ctx context.Context) ([]WorktreePSSummary, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "worktree.ps", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var wrapped struct {
		Worktrees []WorktreePSSummary `json:"worktrees"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Worktrees, nil
}

// WorktreePS fetches worktree.ps and flattens all live agents into WorktreeProcess rows
// (optionally filtered to a single worktreeID).
func (c *Client) WorktreePS(ctx context.Context, worktreeID string) ([]WorktreeProcess, error) {
	summaries, err := c.WorktreePSSummaries(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]WorktreeProcess, 0, len(summaries))
	for _, wt := range summaries {
		if worktreeID != "" && wt.WorktreeID != worktreeID {
			continue
		}
		wtName := wt.DisplayName
		if wtName == "" {
			wtName = wt.Branch
		}
		hostKind := deriveHostKind(wt.HostID, "", wt.Path)
		for _, ag := range wt.Agents {
			id := ag.PaneKey
			var termHandle, sessID string
			if strings.HasPrefix(ag.Address, "term_") {
				termHandle = ag.Address
			} else if strings.HasPrefix(ag.PaneKey, "term_") {
				termHandle = ag.PaneKey
			}
			if ag.OrcaSessionID != "" {
				sessID = ag.OrcaSessionID
			} else if termHandle == "" && ag.Address != "" {
				sessID = ag.Address
			}
			if id == "" {
				id = firstNonEmpty(termHandle, sessID, wt.WorktreeID+":"+ag.AgentType)
			}
			name := firstNonEmpty(ag.ConversationName, ag.TaskTitle, ag.DisplayName, ag.AgentType, "Agent")
			summary := firstNonEmpty(ag.ToolName, ag.Prompt)
			if len(summary) > 72 {
				summary = summary[:72] + "…"
			}
			out = append(out, WorktreeProcess{
				ID:             id,
				WorktreeID:     wt.WorktreeID,
				WorktreeName:   wtName,
				HostKind:       hostKind,
				TerminalHandle: termHandle,
				SessionID:      sessID,
				Agent:          ag.AgentType,
				Name:           name,
				Status:         ag.State,
				Summary:        summary,
				ParentID:       ag.ParentPaneKey,
				StateStartedAt: ag.StateStartedAt,
				UpdatedAt:      ag.UpdatedAt,
			})
		}
	}
	return out, nil
}

func (c *Client) OrchestrationWorkerDockSubscribe(ctx context.Context, party string) (<-chan json.RawMessage, error) {
	if party == "" {
		party = "default"
	}
	return c.WS.Subscribe(ctx, "orchestration.workerDockSubscribe", map[string]any{"party": party})
}

func (c *Client) OrchestrationWorkerDockRead(ctx context.Context, party string) (json.RawMessage, error) {
	if party == "" {
		party = "default"
	}
	var raw json.RawMessage
	err := c.Call(ctx, "orchestration.workerDockRead", map[string]any{"party": party}, &raw)
	return raw, err
}

func (c *Client) OrchestrationWorkerDockStop(ctx context.Context, party, dispatchID string) error {
	if party == "" {
		party = "default"
	}
	return c.Call(ctx, "orchestration.workerDockStop", map[string]any{
		"party":    party,
		"dispatch": dispatchID,
	}, nil)
}

func (c *Client) OrchestrationApprovalAnswer(ctx context.Context, dispatchID, promptID, decision, reason string) error {
	params := map[string]any{
		"dispatch": dispatchID,
		"prompt":   promptID,
		"decision": decision,
	}
	if reason != "" {
		params["reason"] = reason
	}
	return c.Call(ctx, "orchestration.approvalAnswer", params, nil)
}
