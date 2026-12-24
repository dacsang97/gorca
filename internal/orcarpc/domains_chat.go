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
	"sort"
	"strings"
)

// RegisteredAgent is an agent the host can run a chat with.
type RegisteredAgent struct {
	Agent    string `json:"agent"`
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Provider string `json:"provider,omitempty"`
	// Available is nil when the host does not say; such a host only lists
	// agents it can run.
	Available      *bool `json:"available,omitempty"`
	ManagedRuntime bool  `json:"managedRuntime,omitempty"`
	// Unavailable says why the agent cannot run, in words for the user.
	Unavailable *struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"unavailable,omitempty"`
	Capabilities struct {
		FastMode        bool     `json:"fastMode"`
		Attachments     bool     `json:"attachments"`
		PermissionModes []string `json:"permissionModes"`
		// Fork is how the host copies a chat of this agent for Fork ("portable"); empty: it can't.
		Fork string `json:"fork,omitempty"`
	} `json:"capabilities"`
}

// Runnable reports whether the host can start a chat with the agent.
func (a RegisteredAgent) Runnable() bool {
	return a.Available == nil || *a.Available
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

// mutationResult reads an `agentSession.*` mutation's answer: a refusal
// becomes an error, and the value is decoded into out when out is not nil.
func mutationResult(raw json.RawMessage, out any) error {
	var res struct {
		OK      *bool           `json:"ok"`
		Value   json.RawMessage `json:"value"`
		Refusal *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"refusal"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &res) != nil {
		return nil
	}
	if res.OK != nil && !*res.OK {
		refused := &RPCError{Code: "refused", Message: "The host refused the request"}
		if res.Refusal != nil {
			refused.Code, refused.Message = res.Refusal.Code, res.Refusal.Message
		}
		return refused
	}
	if out != nil && len(res.Value) > 0 {
		return json.Unmarshal(res.Value, out)
	}
	return nil
}

// callMutation sends an `agentSession.*` mutation under an envelope.
func (c *Client) callMutation(ctx context.Context, method, sessionID string, fence int, fields map[string]any, out any) error {
	var expected *int
	if fence > 0 {
		expected = &fence
	}
	params := map[string]any{"envelope": buildMutationEnvelope(method, sessionID, expected, fields)}
	for k, v := range fields {
		params[k] = v
	}
	var raw json.RawMessage
	if err := c.Call(ctx, method, params, &raw); err != nil {
		return err
	}
	return mutationResult(raw, out)
}

func (c *Client) AgentSessionSubscribeAvailability(ctx context.Context) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "agentSession.subscribeAvailability", map[string]any{})
}

func (c *Client) AgentSessionSubscribeStatus(ctx context.Context) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "agentSession.subscribeStatus", map[string]any{})
}

// AgentSessionSubscribe opens the chat's journal stream for a ChatJournal:
// growing replies travel as text appends, and the channel closes rather
// than skip a frame when the reader falls behind. A stream the host
// refuses, as for a chat that no longer exists, ends with an `end` frame
// carrying the reason. subscriptionID names the stream for
// AgentSessionUnsubscribe.
func (c *Client) AgentSessionSubscribe(ctx context.Context, sessionID string) (frames <-chan json.RawMessage, subscriptionID string, err error) {
	subscriptionID, frames, err = c.WS.SubscribeLossless(ctx, "agentSession.subscribe", map[string]any{
		"sessionId":    sessionID,
		"capabilities": map[string]any{"textAppend": 1},
	})
	return frames, subscriptionID, err
}

// AgentSessionUnsubscribe ends the host's side of one stream of the chat,
// so a newer stream of the same chat on this connection lives on.
func (c *Client) AgentSessionUnsubscribe(ctx context.Context, sessionID, subscriptionID string) error {
	return c.Call(ctx, "agentSession.unsubscribe", map[string]any{
		"sessionId": sessionID, "subscriptionId": subscriptionID,
	}, nil)
}

// AgentSessionHistoryBefore reads the rows older than cursor.
func (c *Client) AgentSessionHistoryBefore(ctx context.Context, sessionID string, cursor ChatCursor, limit int) (*ChatPage, error) {
	var res struct {
		OK   bool      `json:"ok"`
		Page *ChatPage `json:"page"`
	}
	err := c.Call(ctx, "agentSession.history", map[string]any{
		"sessionId": sessionID, "direction": "before", "cursor": cursor, "limit": limit,
	}, &res)
	if err != nil {
		return nil, err
	}
	if !res.OK || res.Page == nil {
		return nil, errors.New("the chat's history changed; reopen the chat")
	}
	return res.Page, nil
}

type AgentSessionCreateParams struct {
	WorktreeID string
	Agent      string
	// Options are the chat's picks: model, effort, fastMode ("true"), permissionMode.
	Options map[string]string
	// FirstMessage, when set, is sent as the chat's opening turn.
	FirstMessage string
	// ResumeFromTerminal is the handle of a terminal whose agent conversation
	// the chat continues. The host takes the agent from the terminal.
	ResumeFromTerminal string
}

type AgentSessionCreateResult struct {
	SessionID string
	Fence     int
	Title     string
	// Agent is the agent the host created the chat for.
	Agent string
}

// AgentSessionRefusal is a host's refusal of a chat request; its text is the
// host's own wording for the user.
type AgentSessionRefusal struct {
	Code, Message string
}

func (r *AgentSessionRefusal) Error() string { return r.Message }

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
	if text := strings.TrimSpace(params.FirstMessage); text != "" {
		req["firstMessage"] = map[string]any{
			"clientMessageId": newRandomHexID("msg_"),
			"body":            chatMessageBody(text, nil),
		}
	}
	if params.ResumeFromTerminal != "" {
		req["resumeFrom"] = map[string]any{"terminal": params.ResumeFromTerminal}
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
			Agent     string `json:"agent"`
			Title     string `json:"title"`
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
	agent := firstNonEmpty(res.Value.Agent, params.Agent)
	title := res.Value.Title
	if title == "" && agent != "" {
		title = strings.ToUpper(agent[:1]) + agent[1:]
	}
	return &AgentSessionCreateResult{SessionID: sid, Fence: fence, Title: title, Agent: agent}, nil
}

// chatMessageBody is a user message as the journal carries it.
func chatMessageBody(text string, attachmentPaths []string) map[string]any {
	blocks := make([]map[string]any, 0, 1+len(attachmentPaths))
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	for _, p := range attachmentPaths {
		if p != "" {
			blocks = append(blocks, map[string]any{"type": "image-ref", "path": p})
		}
	}
	return map[string]any{"kind": "message", "role": "user", "blocks": blocks}
}

// NewChatMessageID mints the id a message sent with AgentSessionSend is
// known by: the journal's user row, or its waiting entry, carries it.
func NewChatMessageID() string { return newRandomHexID("msg_") }

// AgentSessionSend sends a user message under messageID. While the agent
// works the host keeps the message waiting for the turn to end and queued
// reports true. An *RPCError means the host did not take the message. Any
// other error leaves that open: the message was taken if a row or waiting
// entry with messageID shows up in the journal.
func (c *Client) AgentSessionSend(ctx context.Context, sessionID string, fence int, messageID, text string, attachmentPaths []string) (queued bool, err error) {
	message := map[string]any{
		"clientMessageId": messageID,
		"body":            chatMessageBody(text, attachmentPaths),
	}
	var value struct {
		Queued json.RawMessage `json:"queued"`
	}
	err = c.callMutation(ctx, "agentSession.send", sessionID, fence, map[string]any{
		"message": message, "delivery": "queue-if-active",
	}, &value)
	return len(value.Queued) > 0 && string(value.Queued) != "null", err
}

// AgentSessionCancel asks the agent to stop its running turn.
func (c *Client) AgentSessionCancel(ctx context.Context, sessionID string, fence int) error {
	return c.callMutation(ctx, "agentSession.cancel", sessionID, fence, map[string]any{}, nil)
}

// AgentSessionDismissPrompt declines one open approval or question without
// an answer; the turn goes on.
func (c *Client) AgentSessionDismissPrompt(ctx context.Context, sessionID string, fence int, itemID string, expectedRevision int) error {
	return c.callMutation(ctx, "agentSession.cancel", sessionID, fence, map[string]any{
		"prompt": map[string]any{"itemId": itemID, "expectedRevision": expectedRevision},
	}, nil)
}

// AgentSessionDeleteQueued withdraws a message that waits for the running turn.
func (c *Client) AgentSessionDeleteQueued(ctx context.Context, sessionID string, fence int, messageID string) error {
	return c.callMutation(ctx, "agentSession.queuedMessageDelete", sessionID, fence, map[string]any{"messageId": messageID}, nil)
}

// AgentSessionSetOption stores one of the chat's picks ("model", "effort",
// "fastMode", "permissionMode"), in force from the next turn. An empty
// value returns the choice to the agent. A permission mode is one of the
// chat's ChatSessionOptions.PermissionModes.
func (c *Client) AgentSessionSetOption(ctx context.Context, sessionID string, fence int, key, value string) error {
	return c.callMutation(ctx, "agentSession.setOption", sessionID, fence, map[string]any{"key": key, "value": value}, nil)
}

// ChatTarget is an agent a chat switches to, with the picks it starts on.
type ChatTarget struct {
	Agent string `json:"agent"`
	// Label and ModelLabel are the host's names for the agent and for the
	// picked model.
	Label      string `json:"label,omitempty"`
	ModelLabel string `json:"modelLabel,omitempty"`
	// Options are the picks: model, effort, fastMode ("true" or "false").
	Options        map[string]string `json:"options,omitempty"`
	PermissionMode string            `json:"permissionMode,omitempty"`
}

// AgentSessionSetTarget stages the agent the chat switches to with its next
// message and returns the pick as the host stored it: without the options
// that agent does not take. A nil target, or the chat's own agent with no
// options, clears the staged pick and returns nil. The chat's own agent
// with options stages nothing: the options become the chat's. A host that
// cannot run the agent answers an *AgentSessionRefusal.
func (c *Client) AgentSessionSetTarget(ctx context.Context, sessionID string, target *ChatTarget) (*ChatTarget, error) {
	var selection any
	if target != nil {
		pick := map[string]any{"agent": target.Agent}
		if len(target.Options) > 0 {
			pick["options"] = target.Options
		}
		if target.PermissionMode != "" {
			pick["permissionMode"] = target.PermissionMode
		}
		selection = pick
	}
	const method = "agentSession.setTargetSelection"
	fields := map[string]any{"targetSelection": selection}
	var res struct {
		OK    *bool `json:"ok"`
		Value struct {
			Staged *ChatTarget `json:"stagedTargetSelection"`
		} `json:"value"`
		Refusal *AgentSessionRefusal `json:"refusal"`
	}
	err := c.Call(ctx, method, map[string]any{
		"envelope":        buildMutationEnvelope(method, sessionID, nil, fields),
		"targetSelection": selection,
	}, &res)
	if err != nil {
		return nil, err
	}
	if res.OK != nil && !*res.OK {
		if res.Refusal == nil {
			res.Refusal = &AgentSessionRefusal{Code: "refused", Message: "The host refused the request"}
		}
		return nil, res.Refusal
	}
	return res.Value.Staged, nil
}

// ChatEffort is a reasoning level a model takes.
type ChatEffort struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// ChatModel is a model an agent offers.
type ChatModel struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	// IsDefault marks the model the agent runs when none is picked.
	IsDefault bool `json:"isDefault"`
	// Efforts are the model's reasoning levels, weakest first; none when
	// the model takes no level.
	Efforts          []ChatEffort `json:"efforts"`
	DefaultEffort    string       `json:"defaultEffort,omitempty"`
	SupportsFastMode bool         `json:"supportsFastMode,omitempty"`
}

// ChatModelCatalog is the models an agent's CLI lists on the host.
type ChatModelCatalog struct {
	// Origin is "probe" or "live-session" for what the CLI reported, and
	// "unknown" for a built-in list the CLI has not confirmed.
	Origin string      `json:"origin"`
	Models []ChatModel `json:"models"`
	// ListingInProgress says the host is asking the CLI right now.
	ListingInProgress bool `json:"listingInProgress,omitempty"`
	// Unavailable.Reason is "cliMissing" or "notSignedIn" when the CLI could not list.
	Unavailable *struct {
		Reason string `json:"reason"`
	} `json:"unavailable,omitempty"`
	FastModeSupport struct {
		Supported bool `json:"supported"`
	} `json:"fastModeSupport"`
}

// AgentSessionModelCatalog reads the models of agent. With wait the host
// holds the answer until its CLI has listed them, or a few seconds passed.
func (c *Client) AgentSessionModelCatalog(ctx context.Context, agent string, wait bool) (*ChatModelCatalog, error) {
	var out ChatModelCatalog
	err := c.Call(ctx, "agentSession.modelCatalog", map[string]any{"agent": agent, "waitForListing": wait}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ChatSessionOptions is what a chat can run with and what it runs with.
type ChatSessionOptions struct {
	// Agent is the agent the chat runs; empty when the host does not say.
	Agent   string      `json:"agent,omitempty"`
	Models  []ChatModel `json:"models"`
	Current struct {
		// Model and Effort are the user's picks; empty leaves the choice to the agent.
		Model  string `json:"model,omitempty"`
		Effort string `json:"effort,omitempty"`
		// ReportedModel and ReportedEffort are what the live conversation runs with.
		ReportedModel  string `json:"reportedModel,omitempty"`
		ReportedEffort string `json:"reportedEffort,omitempty"`
		FastMode       bool   `json:"fastMode,omitempty"`
		PermissionMode string `json:"permissionMode,omitempty"`
		// StagedTarget is the agent the chat switches to with its next
		// message; nil when no switch is staged.
		StagedTarget *ChatTarget `json:"stagedTarget,omitempty"`
	} `json:"current"`
	FastModeSupport struct {
		Supported bool `json:"supported"`
	} `json:"fastModeSupport"`
	// PermissionModes are the modes the chat can run in: "ask",
	// "accept-edits", "auto", "full-access". Empty when the host does not say.
	PermissionModes []string `json:"permissionModes"`
}

// AgentSessionOptions reads the chat's models and picks.
func (c *Client) AgentSessionOptions(ctx context.Context, sessionID string) (*ChatSessionOptions, error) {
	var out ChatSessionOptions
	if err := c.Call(ctx, "agentSession.options", map[string]any{"sessionId": sessionID}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AgentSessionItem reads a row whole, where the stream carried only the
// head of its output or patch.
func (c *Client) AgentSessionItem(ctx context.Context, sessionID, itemID string) (*ChatItem, error) {
	var res struct {
		Item *ChatItem `json:"item"`
	}
	err := c.Call(ctx, "agentSession.item", map[string]any{"sessionId": sessionID, "itemId": itemID}, &res)
	if err != nil {
		return nil, err
	}
	if res.Item == nil || res.Item.ItemID == "" {
		return nil, errors.New("the row is no longer in the chat")
	}
	return res.Item, nil
}

// AgentSessionRespondToApproval answers an open approval with one of its options.
func (c *Client) AgentSessionRespondToApproval(ctx context.Context, sessionID string, fence int, itemID string, expectedRevision int, optionID string) error {
	return c.callMutation(ctx, "agentSession.respondToApproval", sessionID, fence, map[string]any{
		"itemId": itemID, "expectedRevision": expectedRevision, "optionId": optionID,
	}, nil)
}

type QuestionAnswer struct {
	QuestionID string   `json:"questionId"`
	OptionIDs  []string `json:"optionIds"`
	Other      string   `json:"other,omitempty"`
}

// AgentSessionRespondToQuestion answers an open question row, one answer
// per question it asks.
func (c *Client) AgentSessionRespondToQuestion(ctx context.Context, sessionID string, fence int, itemID string, expectedRevision int, answers []QuestionAnswer) error {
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
	return c.callMutation(ctx, "agentSession.respondToQuestion", sessionID, fence, map[string]any{
		"itemId": itemID, "expectedRevision": expectedRevision, "answers": ansMaps,
	}, nil)
}

// AgentSessionReadAttachment reads a picture a chat's message carries, by its path on the host.
// The host sends one over its preview limit in chunks only.
func (c *Client) AgentSessionReadAttachment(ctx context.Context, path string) ([]byte, error) {
	var whole struct {
		Content string `json:"content"`
	}
	err := c.Call(ctx, "agentSessionAttachment.read", map[string]any{"path": path}, &whole)
	if err == nil {
		return base64.StdEncoding.DecodeString(whole.Content)
	}
	var refused *RPCError
	if !errors.As(err, &refused) || refused.Message != "file_too_large" {
		return nil, err
	}
	var data []byte
	snapshot := ""
	for {
		var chunk struct {
			Snapshot      string `json:"snapshot"`
			ContentBase64 string `json:"contentBase64"`
			EOF           bool   `json:"eof"`
		}
		params := map[string]any{"path": path, "offset": len(data), "length": 384 * 1024}
		if snapshot != "" {
			params["expectedSnapshot"] = snapshot
		}
		if err := c.Call(ctx, "agentSessionAttachment.readTextChunk", params, &chunk); err != nil {
			return nil, err
		}
		part, err := base64.StdEncoding.DecodeString(chunk.ContentBase64)
		if err != nil {
			return nil, err
		}
		data, snapshot = append(data, part...), chunk.Snapshot
		if chunk.EOF {
			return data, nil
		}
		if len(part) == 0 {
			return nil, errors.New("the host stopped sending the picture")
		}
	}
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
