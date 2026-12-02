package orcarpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
)

type RegisteredAgent struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Provider    string `json:"provider,omitempty"`
	Available   bool   `json:"available"`
	Description string `json:"description,omitempty"`
}

func (c *Client) AgentSessionAgents(ctx context.Context) ([]RegisteredAgent, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "agentSession.agents", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var direct []RegisteredAgent
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Agents []RegisteredAgent `json:"agents"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Agents, nil
}

func (c *Client) AgentSessionSubscribeAvailability(ctx context.Context) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "agentSession.subscribeAvailability", map[string]any{})
}

func (c *Client) AgentSessionSubscribeStatus(ctx context.Context) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "agentSession.subscribeStatus", map[string]any{})
}

func (c *Client) AgentSessionSubscribe(ctx context.Context, sessionID string) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "agentSession.subscribe", map[string]any{"sessionId": sessionID})
}

type AgentSessionCreateParams struct {
	WorktreeID string `json:"worktreeId"`
	Agent      string `json:"agent"`
	Model      string `json:"model,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Title      string `json:"title,omitempty"`
}

type AgentSessionCreateResult struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title,omitempty"`
}

func (c *Client) AgentSessionCreate(ctx context.Context, params AgentSessionCreateParams) (*AgentSessionCreateResult, error) {
	var res AgentSessionCreateResult
	if err := c.Call(ctx, "agentSession.create", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) AgentSessionEnsure(ctx context.Context, sessionID string) error {
	return c.Call(ctx, "agentSession.ensure", map[string]any{"sessionId": sessionID}, nil)
}

func (c *Client) AgentSessionSend(ctx context.Context, sessionID, text string, attachmentIDs []string) error {
	params := map[string]any{
		"sessionId": sessionID,
		"text":      text,
	}
	if len(attachmentIDs) > 0 {
		params["attachmentIds"] = attachmentIDs
	}
	return c.Call(ctx, "agentSession.send", params, nil)
}

func (c *Client) AgentSessionCancel(ctx context.Context, sessionID string) error {
	return c.Call(ctx, "agentSession.cancel", map[string]any{"sessionId": sessionID}, nil)
}

func (c *Client) AgentSessionSetOption(ctx context.Context, sessionID, key string, value any) error {
	return c.Call(ctx, "agentSession.setOption", map[string]any{
		"sessionId": sessionID,
		"key":       key,
		"value":     value,
	}, nil)
}

func (c *Client) AgentSessionModelCatalog(ctx context.Context, agent string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := c.Call(ctx, "agentSession.modelCatalog", map[string]any{"agent": agent}, &raw)
	return raw, err
}

func (c *Client) AgentSessionItem(ctx context.Context, sessionID, itemID string) (json.RawMessage, error) {
	var raw json.RawMessage
	err := c.Call(ctx, "agentSession.item", map[string]any{
		"sessionId": sessionID,
		"itemId":    itemID,
	}, &raw)
	return raw, err
}

func (c *Client) AgentSessionRespondToApproval(ctx context.Context, sessionID, requestID, decision string) error {
	return c.Call(ctx, "agentSession.respondToApproval", map[string]any{
		"sessionId": sessionID,
		"requestId": requestID,
		"decision":  decision,
	}, nil)
}

func (c *Client) AgentSessionRespondToQuestion(ctx context.Context, sessionID, requestID string, answers map[string]any) error {
	return c.Call(ctx, "agentSession.respondToQuestion", map[string]any{
		"sessionId": sessionID,
		"requestId": requestID,
		"answers":   answers,
	}, nil)
}

func (c *Client) AgentSessionRewind(ctx context.Context, sessionID, turnID string) error {
	return c.Call(ctx, "agentSession.rewind", map[string]any{
		"sessionId": sessionID,
		"turnId":    turnID,
	}, nil)
}

func (c *Client) AgentSessionUploadAttachment(ctx context.Context, sessionID, fileName, mimeType string, data []byte) (string, error) {
	var startRes struct {
		UploadID string `json:"uploadId"`
	}
	if err := c.Call(ctx, "agentSessionAttachment.uploadStart", map[string]any{
		"sessionId": sessionID,
		"name":      fileName,
		"mimeType":  mimeType,
		"totalSize": len(data),
	}, &startRes); err != nil {
		return "", err
	}
	const chunkSize = 256 * 1024
	for off := 0; off < len(data); off += chunkSize {
		end := off + chunkSize
		if end > len(data) {
			end = len(data)
		}
		if err := c.Call(ctx, "agentSessionAttachment.uploadAppend", map[string]any{
			"uploadId": startRes.UploadID,
			"chunk":    base64.StdEncoding.EncodeToString(data[off:end]),
		}, nil); err != nil {
			return "", err
		}
	}
	var commitRes struct {
		AttachmentID string `json:"attachmentId"`
	}
	if err := c.Call(ctx, "agentSessionAttachment.uploadCommit", map[string]any{
		"uploadId": startRes.UploadID,
	}, &commitRes); err != nil {
		return "", err
	}
	return commitRes.AttachmentID, nil
}
