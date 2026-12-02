package orcarpc

import (
	"context"
	"encoding/json"
)

type WorktreeProcess struct {
	WorktreeID     string `json:"worktreeId"`
	TerminalHandle string `json:"terminalHandle,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
	Agent          string `json:"agent,omitempty"`
	Status         string `json:"status"` // "blocked" | "done" | "working" | "idle"
	Summary        string `json:"summary,omitempty"`
	ParentID       string `json:"parentId,omitempty"`
	Role           string `json:"role,omitempty"`
	UpdatedAt      int64  `json:"updatedAt,omitempty"`
}

func (c *Client) WorktreePS(ctx context.Context, worktreeID string) ([]WorktreeProcess, error) {
	params := map[string]any{}
	if worktreeID != "" {
		params["worktree"] = worktreeID
	}
	var raw json.RawMessage
	if err := c.Call(ctx, "worktree.ps", params, &raw); err != nil {
		return nil, err
	}
	var direct []WorktreeProcess
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Processes []WorktreeProcess `json:"processes"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Processes, nil
}

func (c *Client) AgentActivityOrchestration(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	err := c.Call(ctx, "agentActivity.orchestration", map[string]any{}, &raw)
	return raw, err
}

func (c *Client) OrchestrationWorkerDockSubscribe(ctx context.Context) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "orchestration.workerDockSubscribe", map[string]any{})
}

func (c *Client) OrchestrationWorkerDockRead(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	err := c.Call(ctx, "orchestration.workerDockRead", map[string]any{}, &raw)
	return raw, err
}

func (c *Client) OrchestrationWorkerDockAcknowledge(ctx context.Context, workerID string) error {
	return c.Call(ctx, "orchestration.workerDockAcknowledge", map[string]any{"workerId": workerID}, nil)
}

func (c *Client) OrchestrationWorkerDockStop(ctx context.Context, workerID string) error {
	return c.Call(ctx, "orchestration.workerDockStop", map[string]any{"workerId": workerID}, nil)
}

func (c *Client) OrchestrationApprovalAnswer(ctx context.Context, approvalID, decision, note string) error {
	return c.Call(ctx, "orchestration.approvalAnswer", map[string]any{
		"approvalId": approvalID,
		"decision":   decision,
		"note":       note,
	}, nil)
}
