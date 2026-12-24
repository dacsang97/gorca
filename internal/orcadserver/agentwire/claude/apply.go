package claude

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// frame is one stdout line, its fields left raw: a field of an unexpected
// type must not cost the rest of the frame.
type frame map[string]json.RawMessage

func (f frame) str(key string) string {
	return rawString(f[key])
}

func (f frame) isTrue(key string) bool {
	return string(bytes.TrimSpace(f[key])) == "true"
}

// parent is the tool use id of the sub-agent a frame belongs to; empty for
// the root conversation, which names it null or omits it.
func (f frame) parent() string {
	return f.str("parent_tool_use_id")
}

func rawString(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func (d *driver) Apply(line []byte) ([]agentwire.Event, []string) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return nil, nil
	}
	var f frame
	if json.Unmarshal(line, &f) != nil {
		return nil, nil
	}
	switch f.str("type") {
	case "system":
		if f.str("subtype") == "compact_boundary" {
			return []agentwire.Event{{Kind: agentwire.ContextCompacted}}, nil
		}
		if f.str("subtype") == "task_notification" && len(d.s.Turns) == 0 && d.s.Bot {
			d.s.Turns = append(d.s.Turns, &turn{MessageID: f.str("task_id")})
			return []agentwire.Event{{Kind: agentwire.BackgroundStarted}}, nil
		}
		return d.applySystem(f)
	case "stream_event":
		return d.applyStream(f), nil
	case "assistant":
		return d.applyAssistant(f), nil
	case "user":
		return d.applyUser(f), nil
	case "result":
		return d.applyResult(f)
	case "command_lifecycle":
		d.started(f.str("command_uuid"))
	case "control_request":
		return d.applyControlRequest(f)
	case "control_response":
		return d.applyControlResponse(f), nil
	case "control_cancel_request":
		return d.closePrompt(f.str("request_id")), nil
	}
	return nil, nil
}

// started marks the turn whose user frame has uuid as taken up by the CLI.
func (d *driver) started(uuid string) {
	for _, t := range d.s.Turns {
		if t.UUID == uuid {
			t.Started = true
		}
	}
}

// running marks the oldest turn as taken up: root output belongs to it.
func (d *driver) running() {
	if len(d.s.Turns) > 0 {
		d.s.Turns[0].Started = true
	}
}

func (d *driver) applySystem(f frame) ([]agentwire.Event, []string) {
	switch f.str("subtype") {
	case "init":
		d.running()
		if model := f.str("model"); model != "" {
			d.s.ReportedModel = model
		}
		d.reportedMode(f)
		if id := f.str("session_id"); id != "" && id != d.s.SessionID {
			d.s.SessionID = id
			return []agentwire.Event{{Kind: agentwire.SessionBound, ProviderSessionID: id}}, nil
		}
	case "status":
		d.reportedMode(f)
	case "session_state_changed":
		switch f.str("state") {
		case "running":
			d.running()
		case "idle":
			return d.idle()
		}
	case "api_retry":
		return d.retryNotice(f), nil
	}
	return nil, nil
}

// reportedMode takes over the permission mode the CLI says is in force. It
// changes without us when the user grants a mode for the session or a plan
// is approved.
func (d *driver) reportedMode(f frame) {
	if mode := f.str("permissionMode"); mode != "" {
		d.s.Permission = reportedPermission(mode)
	}
}

// idle ends the turns the CLI took up and closed without a result frame.
func (d *driver) idle() ([]agentwire.Event, []string) {
	var ended []agentwire.Event
	rest := d.s.Turns[:0]
	for _, t := range d.s.Turns {
		if !t.Started {
			rest = append(rest, t)
			continue
		}
		outcome := agentwire.Completed
		if t.Interrupted {
			outcome = agentwire.Cancelled
		}
		ended = append(ended, agentwire.Event{Kind: agentwire.TurnEnded, Outcome: outcome})
	}
	if len(ended) == 0 {
		return nil, nil
	}
	clear(d.s.Turns[len(rest):])
	d.s.Turns = rest
	events, out := d.closeRun(false)
	return append(events, ended...), out
}

func (d *driver) retryNotice(f frame) []agentwire.Event {
	text := agentName + " is retrying the request"
	var attempt, limit int
	_ = json.Unmarshal(f["attempt"], &attempt)
	_ = json.Unmarshal(f["max_retries"], &limit)
	switch {
	case attempt > 0 && limit > 0:
		text += " (attempt " + strconv.Itoa(attempt) + " of " + strconv.Itoa(limit) + ")"
	case attempt > 0:
		text += " (attempt " + strconv.Itoa(attempt) + ")"
	}
	if reason := f.str("error"); reason != "" {
		text += ": " + reason
	}
	// One row per turn, rewritten by each attempt.
	id := "notice:" + f.str("uuid")
	if len(d.s.Turns) > 0 {
		id = d.s.Turns[0].MessageID + ":api-retry"
	} else if f.str("uuid") == "" {
		id = d.localID("notice")
	}
	return []agentwire.Event{notice(id, f.parent(), agentwire.ToneInfo, text+".")}
}

func notice(id, parent string, tone agentwire.Tone, text string) agentwire.Event {
	return agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
		ID: id, Kind: agentwire.ItemNotice, ParentID: parent, Tone: tone, Text: text,
	}}
}

// localID names a row the provider gave no id: the running turn's message id
// keeps it unique in the chat.
func (d *driver) localID(kind string) string {
	d.s.Seq++
	id := kind + ":" + strconv.Itoa(d.s.Seq)
	if len(d.s.Turns) > 0 {
		return d.s.Turns[0].MessageID + ":" + id
	}
	return id
}

type streamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message struct {
		ID string `json:"id"`
	} `json:"message"`
	ContentBlock struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	} `json:"content_block"`
	Delta struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	} `json:"delta"`
}

func (d *driver) applyStream(f frame) []agentwire.Event {
	var ev streamEvent
	_ = json.Unmarshal(f["event"], &ev)
	scope := f.parent()
	if scope == "" {
		d.running()
	}
	switch ev.Type {
	case "message_start":
		if ev.Message.ID == "" {
			delete(d.s.Streams, scope)
		} else {
			d.s.Streams[scope] = ev.Message.ID
		}
	case "content_block_start":
		switch ev.ContentBlock.Type {
		case "text":
			return d.stream(scope, ev.Index, agentwire.ChannelAssistant, ev.ContentBlock.Text)
		case "thinking":
			return d.stream(scope, ev.Index, agentwire.ChannelReasoning, ev.ContentBlock.Thinking)
		}
	case "content_block_delta":
		// Tool input deltas are not modelled: the final frame has the input.
		switch ev.Delta.Type {
		case "text_delta":
			return d.stream(scope, ev.Index, agentwire.ChannelAssistant, ev.Delta.Text)
		case "thinking_delta":
			return d.stream(scope, ev.Index, agentwire.ChannelReasoning, ev.Delta.Thinking)
		}
	case "content_block_stop":
		id := d.s.Streams[scope]
		if b := d.findBlock(id, ev.Index); b != nil && !b.Closed && !b.Done {
			b.Closed = true
			text := b.Text
			b.Text = ""
			if b.Shown {
				return []agentwire.Event{proseItem(blockID(id, b.Index), b, text)}
			}
		}
	case "message_stop":
		delete(d.s.Streams, scope)
	}
	return nil
}

func blockID(messageID string, index int) string {
	return "block:" + messageID + ":" + strconv.Itoa(index)
}

func (d *driver) findBlock(messageID string, index int) *block {
	if m := d.s.Messages[messageID]; m != nil {
		for _, b := range m.Blocks {
			if b.Index == index {
				return b
			}
		}
	}
	return nil
}

func proseItem(id string, b *block, text string) agentwire.Event {
	kind := agentwire.ItemAssistant
	if b.Channel == agentwire.ChannelReasoning {
		kind = agentwire.ItemReasoning
	}
	return agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
		ID: id, Kind: kind, ParentID: b.Parent, Text: text, Streaming: !b.Closed && !b.Done,
	}}
}

// stream appends text to the block at index of the message streaming in
// scope. Without a message id there is nothing to tie the final frame to the
// row, so such a stream is left to its final frame.
func (d *driver) stream(scope string, index int, ch agentwire.Channel, text string) []agentwire.Event {
	messageID := d.s.Streams[scope]
	if messageID == "" {
		return nil
	}
	b := d.findBlock(messageID, index)
	if b == nil {
		m := d.s.Messages[messageID]
		if m == nil {
			m = &message{}
			d.s.Messages[messageID] = m
		}
		b = &block{Index: index, Channel: ch, Parent: scope}
		m.Blocks = append(m.Blocks, b)
	}
	if text == "" || b.Closed || b.Done || b.Channel != ch {
		return nil
	}
	b.Text += text
	id := blockID(messageID, index)
	if b.Shown {
		return []agentwire.Event{{Kind: agentwire.TextDelta, ItemID: id, Channel: ch, Text: text}}
	}
	// Claude Code sends no final frame for a blank block, so a row opened on
	// whitespace would stay empty for good.
	if strings.TrimSpace(b.Text) == "" {
		return nil
	}
	b.Shown = true
	if b.Parent != "" {
		// A delta cannot carry the parent, so a sub-agent's row opens as an item.
		return []agentwire.Event{proseItem(id, b, b.Text)}
	}
	return []agentwire.Event{{Kind: agentwire.TextDelta, ItemID: id, Channel: ch, Text: b.Text}}
}

// finalBlock is the block a prose block of a final assistant frame belongs
// to. Claude Code sends one frame per content block, all under the message's
// id and each at content index 0, so the stream index is found by order: the
// first streamed block of the channel that has no final frame yet.
func (d *driver) finalBlock(messageID, parent string, ch agentwire.Channel) *block {
	m := d.s.Messages[messageID]
	if m == nil {
		m = &message{}
		d.s.Messages[messageID] = m
	}
	var found *block
	for _, b := range m.Blocks {
		// A block that closed unseen was blank and gets no final frame.
		if b.Channel != ch || b.Done || (b.Closed && !b.Shown) {
			continue
		}
		if found == nil || b.Index < found.Index {
			found = b
		}
	}
	if found == nil {
		// Nothing streamed: take the first index no block of the message has.
		index := 0
		for d.findBlock(messageID, index) != nil {
			index++
		}
		found = &block{Index: index, Channel: ch, Parent: parent}
		m.Blocks = append(m.Blocks, found)
	}
	found.Done = true
	found.Text = ""
	return found
}

type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Thinking string `json:"thinking"`
	// tool_use
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
	// tool_result
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type messageBody struct {
	ID       string          `json:"id"`
	Content  json.RawMessage `json:"content"`
	APIError json.RawMessage `json:"api_error"`
}

// blocks reads the content of a message; a bare string, as user replays
// carry, has none.
func (m messageBody) blocks() []contentBlock {
	var raws []json.RawMessage
	if json.Unmarshal(m.Content, &raws) != nil {
		return nil
	}
	out := make([]contentBlock, 0, len(raws))
	for _, raw := range raws {
		var b contentBlock
		_ = json.Unmarshal(raw, &b)
		out = append(out, b)
	}
	return out
}

func (d *driver) applyAssistant(f frame) []agentwire.Event {
	var m messageBody
	_ = json.Unmarshal(f["message"], &m)
	parent := f.parent()
	if parent == "" {
		d.running()
	}
	if f.str("error") == "authentication_failed" && len(d.s.Turns) > 0 {
		d.s.Turns[0].SignedOut = true
	}
	var events []agentwire.Event
	for _, c := range m.blocks() {
		switch c.Type {
		case "text":
			events = append(events, d.finalProse(f, m.ID, parent, agentwire.ChannelAssistant, c.Text)...)
		case "thinking":
			events = append(events, d.finalProse(f, m.ID, parent, agentwire.ChannelReasoning, c.Thinking)...)
		case "tool_use":
			if c.ID == "" {
				continue
			}
			item := &agentwire.Item{
				ID: c.ID, Kind: agentwire.ItemTool, ParentID: parent,
				Tool: &agentwire.Tool{Name: c.Name, Input: c.Input, Status: agentwire.ToolRunning},
			}
			d.s.Tools[c.ID] = item
			events = append(events, toolEvent(item))
		}
	}
	if text := apiFailure(f, m); text != "" {
		id := "notice:" + f.str("uuid")
		if f.str("uuid") == "" {
			id = d.localID("notice")
		}
		events = append(events, notice(id, parent, agentwire.ToneError, text))
	}
	return events
}

func (d *driver) finalProse(f frame, messageID, parent string, ch agentwire.Channel, text string) []agentwire.Event {
	var id string
	b := &block{Channel: ch, Parent: parent, Done: true}
	switch {
	case messageID != "":
		b = d.finalBlock(messageID, parent, ch)
		id = blockID(messageID, b.Index)
	case strings.TrimSpace(text) == "":
		return nil
	case f.str("uuid") != "":
		id = d.localBlockID(f.str("uuid"))
	default:
		id = d.localID("block")
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return []agentwire.Event{proseItem(id, b, text)}
}

// localBlockID names a block of a message without id by its frame's uuid.
func (d *driver) localBlockID(uuid string) string {
	d.s.Seq++
	return "block:" + uuid + ":" + strconv.Itoa(d.s.Seq)
}

// apiFailure is the notice an assistant frame's error marker calls for. The
// usage limit is told by the message's own text.
func apiFailure(f frame, m messageBody) string {
	if apiError := rawString(m.APIError); apiError != "" && apiError != "usage_limit_reached" {
		return agentName + " API error: " + apiError
	}
	if f.str("error") == "rate_limit" {
		return agentName + " hit a rate limit."
	}
	return ""
}

func toolEvent(item *agentwire.Item) agentwire.Event {
	row := *item
	tool := *item.Tool
	row.Tool = &tool
	return agentwire.Event{Kind: agentwire.ItemUpsert, Item: &row}
}

func (d *driver) applyUser(f frame) []agentwire.Event {
	if f.parent() == "" && f.isTrue("isReplay") {
		d.started(f.str("uuid"))
	}
	var m messageBody
	_ = json.Unmarshal(f["message"], &m)
	var events []agentwire.Event
	// Text is the echo of a message the chat already shows.
	for _, c := range m.blocks() {
		if c.Type != "tool_result" {
			continue
		}
		// A result for a tool this process never opened has no row to finish.
		item := d.s.Tools[c.ToolUseID]
		if item == nil {
			continue
		}
		delete(d.s.Tools, c.ToolUseID)
		item.Tool.Status = agentwire.ToolCompleted
		if c.IsError {
			item.Tool.Status = agentwire.ToolFailed
		}
		item.Tool.Output = resultText(c.Content)
		events = append(events, toolEvent(item))
	}
	return events
}

// resultText is a tool result's content as text: a string, or the text
// blocks of a list.
func resultText(raw json.RawMessage) string {
	if s := rawString(raw); s != "" {
		return s
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		var c contentBlock
		if json.Unmarshal(b, &c) == nil && c.Type == "text" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

type resultUsage struct {
	InputTokens         *int64 `json:"input_tokens"`
	OutputTokens        *int64 `json:"output_tokens"`
	CacheReadTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationTokens *int64 `json:"cache_creation_input_tokens"`
	OutputDetails       struct {
		ThinkingTokens *int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

func (d *driver) applyResult(f frame) ([]agentwire.Event, []string) {
	// A sub-agent's result ends its own run, not the turn.
	if f.parent() != "" || len(d.s.Turns) == 0 {
		return nil, nil
	}
	t := d.s.Turns[0]
	d.s.Turns[0] = nil
	d.s.Turns = d.s.Turns[1:]

	ended := agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Completed, Usage: usage(f)}
	reason := f.str("terminal_reason")
	switch {
	case reason == "aborted_streaming" || reason == "aborted_tools":
		ended.Outcome = agentwire.Cancelled
	case !f.isTrue("is_error"):
	case t.Interrupted:
		// A CLI without terminal_reason reports a stop as an execution error.
		ended.Outcome = agentwire.Cancelled
	default:
		ended.Outcome = agentwire.Failed
		ended.Error = resultFailure(f, t)
	}
	events, out := d.closeRun(ended.Outcome != agentwire.Completed)
	if d.s.Bot && ended.Outcome == agentwire.Completed {
		ended.Text = f.str("result")
	}
	return append(events, ended), out
}

func resultFailure(f frame, t *turn) string {
	var parts []string
	var raws []json.RawMessage
	_ = json.Unmarshal(f["errors"], &raws)
	for _, raw := range raws {
		if s := strings.TrimSpace(rawString(raw)); s != "" {
			parts = append(parts, s)
		}
	}
	text := strings.Join(parts, "\n")
	if text == "" {
		text = strings.TrimSpace(f.str("result"))
	}
	switch {
	case t.SignedOut || signedOut(text):
		return signInSentence(text)
	case text == "":
		return agentName + " ended the turn with an error."
	}
	return text
}

func usage(f frame) *agentwire.Usage {
	var u resultUsage
	_ = json.Unmarshal(f["usage"], &u)
	out := agentwire.Usage{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheCreationTokens,
		ReasoningTokens:  u.OutputDetails.ThinkingTokens,
	}
	var total int64
	counted := false
	for _, n := range []*int64{u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens} {
		if n != nil {
			total += *n
			counted = true
		}
	}
	if counted {
		out.TotalTokens = &total
	}
	var cost float64
	if raw := f["total_cost_usd"]; len(raw) > 0 && json.Unmarshal(raw, &cost) == nil {
		out.CostUSD = &cost
	}
	if !counted && out.CostUSD == nil {
		return nil
	}
	return &out
}

// closeRun tidies up after the running turn: rows still streaming get their
// text for good, open prompts are withdrawn, and the stream state is dropped.
// A failed or cancelled turn also fails the tools it left running; a
// completed one may have left them to a background agent.
func (d *driver) closeRun(failed bool) ([]agentwire.Event, []string) {
	events := d.flushBlocks()
	if failed {
		events = append(events, d.failTools()...)
	}
	var out []string
	for _, p := range d.s.Prompts {
		events = append(events, agentwire.Event{Kind: agentwire.PromptClosed, RequestID: p.RequestID})
		// A background agent may still wait on the request; the CLI drops
		// the reply to one it already gave up.
		out = append(out, p.deny(p.dismissal()))
	}
	d.s.Prompts = nil
	return events, out
}

// flushBlocks stores the rows whose stream never completed and forgets the
// messages of the turn.
func (d *driver) flushBlocks() []agentwire.Event {
	var events []agentwire.Event
	for id, m := range d.s.Messages {
		for _, b := range m.Blocks {
			if b.Shown && !b.Closed && !b.Done {
				b.Closed = true
				events = append(events, proseItem(blockID(id, b.Index), b, b.Text))
			}
		}
	}
	clear(d.s.Messages)
	clear(d.s.Streams)
	return events
}

func (d *driver) failTools() []agentwire.Event {
	var events []agentwire.Event
	for _, item := range d.s.Tools {
		item.Tool.Status = agentwire.ToolFailed
		events = append(events, toolEvent(item))
	}
	clear(d.s.Tools)
	return events
}

type controlResponse struct {
	Subtype   string          `json:"subtype"`
	RequestID string          `json:"request_id"`
	Error     json.RawMessage `json:"error"`
}

// applyControlResponse reports a refused option change. Every other answer
// to a request of ours needs no action.
func (d *driver) applyControlResponse(f frame) []agentwire.Event {
	var r controlResponse
	_ = json.Unmarshal(f["response"], &r)
	if sw, ok := d.s.ModeSwitches[r.RequestID]; ok {
		delete(d.s.ModeSwitches, r.RequestID)
		return d.modeSwitched(sw, r)
	}
	what, ok := d.s.Controls[r.RequestID]
	if !ok {
		return nil
	}
	delete(d.s.Controls, r.RequestID)
	if r.Subtype != "error" {
		return nil
	}
	text := agentName + " did not change the " + what
	if reason := strings.TrimSpace(rawString(r.Error)); reason != "" {
		text += ": " + reason
	} else {
		text += "."
	}
	return []agentwire.Event{notice("notice:"+r.RequestID, "", agentwire.ToneWarning, text)}
}
