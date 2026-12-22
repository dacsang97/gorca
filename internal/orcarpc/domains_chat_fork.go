package orcarpc

import (
	"context"
	"encoding/json"
	"strings"
)

// AgentSessionForkParams asks the host for a new chat of a bot through one of its replies.
type AgentSessionForkParams struct {
	// SourceSessionID, ThroughItemID and Epoch name the reply as the client saw it.
	SourceSessionID, ThroughItemID, Epoch string
	// SessionID and OperationID name the new chat and this fork; they are made once per fork
	// (NewAgentSessionForkIDs) and sent again unchanged on a retry, so a lost answer never makes
	// a second chat.
	SessionID, OperationID string
}

// NewAgentSessionForkIDs names a new fork: its chat and its operation.
func NewAgentSessionForkIDs() (sessionID, operationID string) {
	return newRandomHexID("sess_"), newRandomHexID("op_")
}

// AgentSessionFork creates the fork. Only call it on a host whose agent list offers Fork for the
// chat's agent: an older host would ignore forkFrom and open an empty chat.
func (c *Client) AgentSessionFork(ctx context.Context, p AgentSessionForkParams) (*AgentSessionCreateResult, error) {
	from := map[string]any{"sessionId": p.SourceSessionID, "throughItemId": p.ThroughItemID, "epoch": p.Epoch}
	env := AgentSessionMutationEnvelope{
		SessionID:          p.SessionID,
		ClientOperationID:  p.OperationID,
		PayloadFingerprint: ComputeAgentSessionPayloadFingerprint("agentSession.create", p.SessionID, map[string]any{"forkFrom": from}),
	}
	req := map[string]any{"envelope": env, "sessionId": p.SessionID, "forkFrom": from}
	var raw json.RawMessage
	if err := c.Call(ctx, "agentSession.create", req, &raw); err != nil {
		return nil, err
	}
	var res struct {
		OK    bool `json:"ok"`
		Fence int  `json:"fence"`
		Value struct {
			SessionID  string `json:"sessionId"`
			Agent      string `json:"agent"`
			Title      string `json:"title"`
			ForkedFrom *struct {
				SessionID string `json:"sessionId"`
			} `json:"forkedFrom"`
		} `json:"value"`
		Refusal *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"refusal"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	if !res.OK && res.Refusal != nil {
		return nil, &AgentSessionRefusal{Code: res.Refusal.Code, Message: res.Refusal.Message}
	}
	// A host that made a plain chat instead never reports where it came from.
	if res.Value.ForkedFrom == nil || res.Value.ForkedFrom.SessionID != p.SourceSessionID {
		return nil, &AgentSessionRefusal{Code: "structured_agent_session_unsupported", Message: "This computer's GOrca can't fork chats. Update it, then try again."}
	}
	sid := firstNonEmpty(res.Value.SessionID, p.SessionID)
	fence := max(res.Fence, 1)
	return &AgentSessionCreateResult{SessionID: sid, Fence: fence, Title: strings.TrimSpace(res.Value.Title), Agent: res.Value.Agent}, nil
}
