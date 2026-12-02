package orcarpc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type RegisteredAgent struct {
	Agent          string          `json:"agent"`
	ID             string          `json:"id,omitempty"`
	Name           string          `json:"name,omitempty"`
	Provider       string          `json:"provider,omitempty"`
	Available      bool            `json:"available,omitempty"`
	ManagedRuntime bool            `json:"managedRuntime,omitempty"`
	Capabilities   json.RawMessage `json:"capabilities,omitempty"`
}

func (a RegisteredAgent) Key() string {
	if a.Agent != "" {
		return a.Agent
	}
	return a.ID
}

func (a RegisteredAgent) Label() string {
	if a.Name != "" {
		return a.Name
	}
	if a.Agent != "" {
		return strings.ToUpper(a.Agent[:1]) + a.Agent[1:]
	}
	return a.ID
}

type AgentSessionMutationEnvelope struct {
	SessionID            string `json:"sessionId"`
	ClientOperationID    string `json:"clientOperationId"`
	ExpectedRuntimeFence *int   `json:"expectedRuntimeFence"`
	PayloadFingerprint   string `json:"payloadFingerprint"`
}

func newRandomHexID(prefix string) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// ComputeAgentSessionPayloadFingerprint computes the exact canonical SHA-256 hex digest
// matching ref/orca/src/shared/agent-session/lifecycle/operations/agent-session-mutation-envelope.ts.
func ComputeAgentSessionPayloadFingerprint(method, sessionID string, fields map[string]any) string {
	if fields == nil {
		fields = map[string]any{}
	}
	canon := canonicalizeJSON(map[string]any{
		"method":    method,
		"sessionId": sessionID,
		"fields":    fields,
	})
	sum := sha256.Sum256([]byte(canon))
	return hex.EncodeToString(sum[:])
}

func canonicalizeJSON(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var buf bytes.Buffer
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(jsonStringNoEscape(k))
			buf.WriteByte(':')
			buf.WriteString(canonicalizeJSON(x[k]))
		}
		buf.WriteByte('}')
		return buf.String()
	case []any:
		var buf bytes.Buffer
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(canonicalizeJSON(elem))
		}
		buf.WriteByte(']')
		return buf.String()
	case []map[string]any:
		var buf bytes.Buffer
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(canonicalizeJSON(elem))
		}
		buf.WriteByte(']')
		return buf.String()
	case []string:
		var buf bytes.Buffer
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(jsonStringNoEscape(elem))
		}
		buf.WriteByte(']')
		return buf.String()
	default:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(x)
		return strings.TrimSuffix(buf.String(), "\n")
	}
}

func jsonStringNoEscape(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

func buildMutationEnvelope(method, sessionID string, fence *int, fields map[string]any) AgentSessionMutationEnvelope {
	return AgentSessionMutationEnvelope{
		SessionID:            sessionID,
		ClientOperationID:    newRandomHexID("op_"),
		ExpectedRuntimeFence: fence,
		PayloadFingerprint:   ComputeAgentSessionPayloadFingerprint(method, sessionID, fields),
	}
}

func (c *Client) AgentSessionAgents(ctx context.Context) ([]RegisteredAgent, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "agentSession.agents", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var direct []RegisteredAgent
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		for i := range direct {
			if direct[i].Agent != "" && !direct[i].Available {
				direct[i].Available = true
			}
		}
		return direct, nil
	}
	var wrapped struct {
		Agents []RegisteredAgent `json:"agents"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	for i := range wrapped.Agents {
		if wrapped.Agents[i].Agent != "" && !wrapped.Agents[i].Available {
			wrapped.Agents[i].Available = true
		}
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
	WorktreeID string
	Agent      string
	Options    map[string]string
}

type AgentSessionCreateResult struct {
	SessionID string
	Fence     int
	Title     string
}

func (c *Client) AgentSessionCreate(ctx context.Context, params AgentSessionCreateParams) (*AgentSessionCreateResult, error) {
	sessionID := newRandomHexID("sess_")
	wtSel := WorktreeSelector(params.WorktreeID)
	fields := map[string]any{
		"worktree": wtSel,
		"agent":    params.Agent,
	}
	if len(params.Options) > 0 {
		optMap := make(map[string]any, len(params.Options))
		for k, v := range params.Options {
			optMap[k] = v
		}
		fields["options"] = optMap
	}
	req := map[string]any{
		"envelope": buildMutationEnvelope("agentSession.create", sessionID, nil, fields),
		"worktree": wtSel,
		"agent":    params.Agent,
	}
	if len(params.Options) > 0 {
		req["options"] = params.Options
	}
	var raw json.RawMessage
	if err := c.Call(ctx, "agentSession.create", req, &raw); err != nil {
		return nil, err
	}
	var res struct {
		OK    bool `json:"ok"`
		Fence int  `json:"fence"`
		Value struct {
			SessionID string `json:"sessionId"`
			Fence     int    `json:"fence"`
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
		return nil, fmt.Errorf("agentSession.create refused (%s): %s", res.Refusal.Code, res.Refusal.Message)
	}
	sid := res.Value.SessionID
	if sid == "" {
		sid = sessionID
	}
	fence := res.Value.Fence
	if fence == 0 {
		fence = res.Fence
	}
	if fence == 0 {
		fence = 1
	}
	return &AgentSessionCreateResult{
		SessionID: sid,
		Fence:     fence,
		Title:     strings.ToUpper(params.Agent[:1]) + params.Agent[1:],
	}, nil
}

func (c *Client) AgentSessionSend(ctx context.Context, sessionID string, fence int, text string, attachmentPaths []string) error {
	if fence <= 0 {
		fence = 1
	}
	blocks := make([]map[string]any, 0, 1+len(attachmentPaths))
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	for _, p := range attachmentPaths {
		if p != "" {
			blocks = append(blocks, map[string]any{"type": "image-ref", "path": p})
		}
	}
	body := map[string]any{
		"kind":   "message",
		"role":   "user",
		"blocks": blocks,
	}
	fields := map[string]any{"body": body}
	f := fence
	return c.Call(ctx, "agentSession.send", map[string]any{
		"envelope": buildMutationEnvelope("agentSession.send", sessionID, &f, fields),
		"body":     body,
	}, nil)
}

func (c *Client) AgentSessionCancel(ctx context.Context, sessionID string, fence int) error {
	if fence <= 0 {
		fence = 1
	}
	f := fence
	return c.Call(ctx, "agentSession.cancel", map[string]any{
		"envelope": buildMutationEnvelope("agentSession.cancel", sessionID, &f, map[string]any{}),
	}, nil)
}

func (c *Client) AgentSessionSetOption(ctx context.Context, sessionID string, fence int, key, value string) error {
	if fence <= 0 {
		fence = 1
	}
	f := fence
	fields := map[string]any{"key": key, "value": value}
	return c.Call(ctx, "agentSession.setOption", map[string]any{
		"envelope": buildMutationEnvelope("agentSession.setOption", sessionID, &f, fields),
		"key":      key,
		"value":    value,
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

func (c *Client) AgentSessionRespondToApproval(ctx context.Context, sessionID string, fence int, itemID string, expectedRevision int, optionID string) error {
	if fence <= 0 {
		fence = 1
	}
	if expectedRevision <= 0 {
		expectedRevision = 1
	}
	f := fence
	fields := map[string]any{
		"itemId":           itemID,
		"expectedRevision": expectedRevision,
		"optionId":         optionID,
	}
	return c.Call(ctx, "agentSession.respondToApproval", map[string]any{
		"envelope":         buildMutationEnvelope("agentSession.respondToApproval", sessionID, &f, fields),
		"itemId":           itemID,
		"expectedRevision": expectedRevision,
		"optionId":         optionID,
	}, nil)
}

type QuestionAnswer struct {
	QuestionID string   `json:"questionId"`
	OptionIDs  []string `json:"optionIds"`
	Other      string   `json:"other,omitempty"`
}

func (c *Client) AgentSessionRespondToQuestion(ctx context.Context, sessionID string, fence int, itemID string, expectedRevision int, answers []QuestionAnswer) error {
	if fence <= 0 {
		fence = 1
	}
	if expectedRevision <= 0 {
		expectedRevision = 1
	}
	if len(answers) == 0 {
		return errors.New("agentSession.respondToQuestion requires at least one answer")
	}
	ansMaps := make([]map[string]any, 0, len(answers))
	for _, a := range answers {
		m := map[string]any{
			"questionId": a.QuestionID,
			"optionIds":  a.OptionIDs,
		}
		if a.Other != "" {
			m["other"] = a.Other
		}
		ansMaps = append(ansMaps, m)
	}
	f := fence
	fields := map[string]any{
		"itemId":           itemID,
		"expectedRevision": expectedRevision,
		"answers":          ansMaps,
	}
	return c.Call(ctx, "agentSession.respondToQuestion", map[string]any{
		"envelope":         buildMutationEnvelope("agentSession.respondToQuestion", sessionID, &f, fields),
		"itemId":           itemID,
		"expectedRevision": expectedRevision,
		"answers":          ansMaps,
	}, nil)
}

func (c *Client) AgentSessionRewind(ctx context.Context, sessionID string, fence int, itemID, expectedEpoch string) error {
	if fence <= 0 {
		fence = 1
	}
	f := fence
	fields := map[string]any{
		"itemId":        itemID,
		"expectedEpoch": expectedEpoch,
	}
	return c.Call(ctx, "agentSession.rewind", map[string]any{
		"envelope":      buildMutationEnvelope("agentSession.rewind", sessionID, &f, fields),
		"itemId":        itemID,
		"expectedEpoch": expectedEpoch,
	}, nil)
}

func (c *Client) AgentSessionUploadAttachment(ctx context.Context, sessionID, fileName, _ string, data []byte) (string, error) {
	var startRes struct {
		UploadID string `json:"uploadId"`
	}
	if err := c.Call(ctx, "agentSessionAttachment.uploadStart", map[string]any{
		"sessionId":  sessionID,
		"name":       fileName,
		"byteLength": len(data),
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
			"uploadId":      startRes.UploadID,
			"offset":        off,
			"contentBase64": base64.StdEncoding.EncodeToString(data[off:end]),
		}, nil); err != nil {
			_ = c.Call(ctx, "agentSessionAttachment.uploadAbort", map[string]any{"uploadId": startRes.UploadID}, nil)
			return "", err
		}
	}
	var commitRes struct {
		Path string `json:"path"`
	}
	if err := c.Call(ctx, "agentSessionAttachment.uploadCommit", map[string]any{
		"uploadId": startRes.UploadID,
	}, &commitRes); err != nil {
		return "", err
	}
	return commitRes.Path, nil
}
