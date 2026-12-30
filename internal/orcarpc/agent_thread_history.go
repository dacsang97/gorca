package orcarpc

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// AgentHistoryThread is a structured conversation with an authoritative
// workspace, not a terminal transcript inferred from a working directory.
type AgentHistoryThread struct {
	SessionID, WorktreeID, Agent, Title string
	UpdatedAt                           time.Time
	TabOpen                             bool
}

func (c *Client) AgentHistoryThreads(ctx context.Context) ([]AgentHistoryThread, error) {
	var out struct {
		Sessions []struct {
			SessionID, WorktreeID, Agent, Title string
			StructuredSession                   *struct{ SessionID, WorkspaceID string }
			TabClosed                           *bool
			UpdatedAt, ModifiedAt               json.RawMessage
		}
	}
	if err := c.Call(ctx, "aiVault.listSessions", map[string]int{"limit": 100}, &out); err != nil {
		return nil, err
	}
	threads := make([]AgentHistoryThread, 0, len(out.Sessions))
	for _, s := range out.Sessions {
		if s.StructuredSession != nil {
			s.SessionID, s.WorktreeID = s.StructuredSession.SessionID, s.StructuredSession.WorkspaceID
		}
		if s.SessionID == "" || s.WorktreeID == "" {
			continue
		}
		at := threadHistoryTime(s.UpdatedAt)
		if at.IsZero() {
			at = threadHistoryTime(s.ModifiedAt)
		}
		threads = append(threads, AgentHistoryThread{
			SessionID: s.SessionID, WorktreeID: s.WorktreeID, Agent: s.Agent, Title: s.Title,
			UpdatedAt: at, TabOpen: s.TabClosed != nil && !*s.TabClosed,
		})
	}
	return threads, nil
}

func threadHistoryTime(raw json.RawMessage) time.Time {
	var at time.Time
	if json.Unmarshal(raw, &at) == nil {
		return at
	}
	var ms int64
	if json.Unmarshal(raw, &ms) == nil && ms > 0 {
		return time.UnixMilli(ms)
	}
	return time.Time{}
}

// AgentSessionReveal restores the same conversation rather than launching a
// fresh provider session. Normal tab activation performs navigation separately.
func (c *Client) AgentSessionReveal(ctx context.Context, sessionID string) (workspaceID, agent string, err error) {
	var out struct {
		OK                            bool
		SessionID, WorkspaceID, Agent string
		Refusal                       *AgentSessionRefusal
	}
	params := map[string]string{"sessionId": sessionID}
	if c.Local == nil {
		params["navigation"] = "caller"
	}
	if err := c.Call(ctx, "agentSession.reveal", params, &out); err != nil {
		return "", "", err
	}
	if out.Refusal != nil {
		return "", "", out.Refusal
	}
	if !out.OK || out.SessionID != sessionID || out.WorkspaceID == "" {
		return "", "", errors.New("the host did not confirm this conversation was reopened")
	}
	return out.WorkspaceID, out.Agent, nil
}

// DeleteHomeThread deliberately omits the legacy top-level sessionId. A host
// without the Home guard must not interpret this as an unconditional delete.
func (c *Client) DeleteHomeThread(ctx context.Context, worktree, sessionID, tabID string, closed bool) error {
	return c.deleteThread(ctx, "homeThread", worktree, sessionID, tabID, closed)
}

func (c *Client) DeleteProjectThread(ctx context.Context, worktree, sessionID, tabID string, closed bool) error {
	return c.deleteThread(ctx, "projectThread", worktree, sessionID, tabID, closed)
}

func (c *Client) deleteThread(ctx context.Context, kind, worktree, sessionID, tabID string, closed bool) error {
	var out struct{ DeletedSessionID string }
	if err := c.Call(ctx, "agentSession.delete", map[string]any{
		kind: map[string]any{"worktree": worktree, "sessionId": sessionID, "tabId": tabID, "closed": closed},
	}, &out); err != nil {
		return err
	}
	if sessionID == "" || out.DeletedSessionID != sessionID {
		return errors.New("the host did not confirm deletion of this thread")
	}
	return nil
}

// CloseThreadTab requires a retirement receipt. A delegated close may return
// closed without committing the removal, so it must not be treated as history.
func (c *Client) CloseThreadTab(ctx context.Context, worktreeID, tabID string) error {
	var out struct {
		Closed, RetirementConfirmed bool
		Refused                     bool
	}
	if err := c.Call(ctx, "session.tabs.close", map[string]string{
		"worktree": WorktreeSelector(worktreeID), "tabId": tabID, "reason": "user",
	}, &out); err != nil {
		return err
	}
	if !out.Closed || !out.RetirementConfirmed || out.Refused {
		return errors.New("the host did not confirm the chat tab was closed")
	}
	return nil
}
