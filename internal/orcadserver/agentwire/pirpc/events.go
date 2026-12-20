package pirpc

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// A write of this size or less is shown as a diff of the whole file.
const maxWriteDiffBytes = 64 << 10

// text is a string field that tolerates any other JSON type, so one odd
// field does not cost the whole line.
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*t = text(s)
	}
	return nil
}

// frame is one stdout line. Message is an object on message events and a
// string on extension UI requests, hence raw.
type frame struct {
	Type    text            `json:"type"`
	ID      json.RawMessage `json:"id"`
	Command text            `json:"command"`
	Success json.RawMessage `json:"success"`
	Error   text            `json:"error"`
	Data    json.RawMessage `json:"data"`

	Message               json.RawMessage `json:"message"`
	AssistantMessageEvent *struct {
		Type         text            `json:"type"`
		Delta        text            `json:"delta"`
		ContentIndex json.RawMessage `json:"contentIndex"`
		Content      text            `json:"content"`
	} `json:"assistantMessageEvent"`

	ToolCallID    text            `json:"toolCallId"`
	ToolName      text            `json:"toolName"`
	Args          json.RawMessage `json:"args"`
	PartialResult json.RawMessage `json:"partialResult"`
	Result        json.RawMessage `json:"result"`
	IsError       json.RawMessage `json:"isError"`

	Method  text            `json:"method"`
	Title   text            `json:"title"`
	Options json.RawMessage `json:"options"`
	Prefill text            `json:"prefill"`

	ErrorMessage text            `json:"errorMessage"`
	FinalError   text            `json:"finalError"`
	Aborted      json.RawMessage `json:"aborted"`
	WillRetry    json.RawMessage `json:"willRetry"`
	AgentInvoked json.RawMessage `json:"agentInvoked"`
	Level        text            `json:"level"`
}

func (f *frame) failed() bool {
	return string(f.Success) == "false"
}

type messageData struct {
	Role text `json:"role"`
	// Display is false on a custom message meant for the model only.
	Display      *bool           `json:"display"`
	Content      json.RawMessage `json:"content"`
	StopReason   text            `json:"stopReason"`
	ErrorMessage text            `json:"errorMessage"`
	Usage        json.RawMessage `json:"usage"`
}

type contentBlock struct {
	Type     text `json:"type"`
	Text     text `json:"text"`
	Thinking text `json:"thinking"`
}

// blocks reads content, which is a string or a list of blocks.
func (m *messageData) blocks() []contentBlock {
	var list []contentBlock
	if json.Unmarshal(m.Content, &list) == nil {
		return list
	}
	var s string
	if json.Unmarshal(m.Content, &s) == nil && s != "" {
		return []contentBlock{{Type: "text", Text: text(s)}}
	}
	return nil
}

func (d *driver) Apply(line []byte) ([]agentwire.Event, []string) {
	pre := d.flushWithdrawn()
	var f frame
	if json.Unmarshal(line, &f) != nil || f.Type == "" {
		return pre, nil
	}
	ev, out := d.apply(&f)
	if pre != nil {
		ev = append(pre, ev...)
	}
	return ev, out
}

func (d *driver) apply(f *frame) ([]agentwire.Event, []string) {
	switch f.Type {
	case "response":
		return d.response(f)
	case "extension_ui_request":
		return d.dialog(f)
	case "thinking_level_changed":
		// Pi's event names the level in force. omp's (`thinkingLevel`) names
		// what "auto" resolved to for one request, which is no choice made.
		level := string(f.Level)
		if level != "" && level != d.s.Effort && d.s.Phase == phaseReady {
			d.s.Effort = level
			if d.s.ModelsKnown {
				return []agentwire.Event{d.catalogEvent()}, nil
			}
		}
		return nil, nil
	}
	// The rest is the run of a turn. Without one there is no message id to
	// name rows under.
	t := d.s.Turn
	if t == nil || t.Stage != stageRunning {
		return nil, nil
	}
	switch f.Type {
	case "agent_start":
		d.touch()
	case "message_start", "message_update", "message_end":
		d.touch()
		return d.message(f), nil
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		d.touch()
		return d.tool(f), nil
	case "agent_settled", "agent_end", "session_settled":
		t.Settling = true
		return nil, []string{d.idleCheck()}
	case "prompt_result":
		// omp's verdict on a prompt that ran a command and no agent.
		if string(f.AgentInvoked) == "false" {
			t.Settling = true
			return nil, []string{d.idleCheck()}
		}
	case "auto_retry_start":
		d.touch()
		words := "Retrying"
		if f.ErrorMessage != "" {
			words += ": " + string(f.ErrorMessage)
		}
		return []agentwire.Event{d.notice(agentwire.ToneInfo, words)}, nil
	case "auto_retry_end":
		if string(f.Success) != "true" {
			t.Failure = string(f.FinalError)
			if t.Failure == "" {
				t.Failure = "Pi auto-retry failed"
			}
		}
	case "compaction_start", "auto_compaction_start":
		return []agentwire.Event{d.notice(agentwire.ToneInfo, "Compacting the conversation…")}, nil
	case "compaction_end", "auto_compaction_end":
		var ev []agentwire.Event
		if f.ErrorMessage != "" && string(f.Aborted) != "true" {
			ev = append(ev, d.notice(agentwire.ToneWarning, "Compaction failed: "+string(f.ErrorMessage)))
		}
		if string(f.WillRetry) == "true" {
			t.Failure = ""
		}
		// An idle check answered during the compaction said "not idle";
		// no settle event follows a compaction, so ask again.
		if t.Settling && t.IdleID == "" {
			return ev, []string{d.idleCheck()}
		}
		return ev, nil
	}
	return nil, nil
}

func (d *driver) response(f *frame) ([]agentwire.Event, []string) {
	var id string
	_ = json.Unmarshal(f.ID, &id)
	req, ok := d.s.Pending[id]
	if !ok {
		// The prompt is written without an id and answered without one.
		if f.Command == "prompt" {
			return d.promptReply(f)
		}
		return nil, nil
	}
	delete(d.s.Pending, id)
	switch req.Kind {
	case reqState:
		return d.started(f)
	case reqModels:
		var listed modelsData
		if f.failed() || json.Unmarshal(f.Data, &listed) != nil {
			return nil, nil
		}
		d.s.Models = catalogModels(listed.Models)
		d.s.ModelsKnown = true
		return []agentwire.Event{d.catalogEvent()}, nil
	case reqSetModel, reqSetLevel:
		return d.optionReply(req, f)
	case reqIdle:
		return d.idleReply(id, f)
	case reqAbort:
		// Pi answers an abort after the run settled. When nothing ran
		// there is no settle event, so look for rest here.
		if t := d.s.Turn; t != nil && t.Interrupted && t.Stage == stageRunning && t.IdleID == "" {
			t.Settling = true
			return nil, []string{d.idleCheck()}
		}
	}
	return nil, nil
}

// started takes the get_state response of the handshake.
func (d *driver) started(f *frame) ([]agentwire.Event, []string) {
	held := d.s.Turn != nil && d.s.Turn.Stage == stageHeld
	var st stateData
	if f.failed() || json.Unmarshal(f.Data, &st) != nil {
		d.s.Phase = phaseFailed
		if !held {
			return nil, nil
		}
		if d.s.Turn.Interrupted {
			return d.endTurn(agentwire.Cancelled, "")
		}
		words := "Pi did not open the session."
		if f.Error != "" {
			words = failureWords(string(f.Error), "Pi did not open the session: ")
		}
		return d.endTurn(agentwire.Failed, words)
	}
	d.s.Phase = phaseReady
	var ev []agentwire.Event
	if file := string(st.SessionFile); file != "" {
		if d.s.ResumeID != "" && d.s.ResumeID != file {
			ev = append(ev, agentwire.Event{Kind: agentwire.SessionLost})
		}
		ev = append(ev, agentwire.Event{Kind: agentwire.SessionBound, ProviderSessionID: file})
	}
	d.adopt(&st, true)
	if d.s.ModelsKnown {
		ev = append(ev, d.catalogEvent())
	}
	if !held {
		return ev, nil
	}
	var (
		more []agentwire.Event
		out  []string
	)
	if st.signedOut() && !d.s.Turn.Interrupted {
		more, out = d.endTurn(agentwire.Failed, signInHint)
	} else {
		more, out = d.advance()
	}
	return append(ev, more...), out
}

// adopt takes the choices in force from a state and says whether they moved.
// After the handshake, the level of an omp left on "auto" is not taken: it
// follows each request, and reading it as the user's choice would have the
// next turn pin it.
func (d *driver) adopt(st *stateData, handshake bool) bool {
	model, effort := st.model(), string(st.ThinkingLevel)
	if model == "" {
		model = d.s.Model
	}
	if effort == "" || !handshake && st.ConfiguredThinkingLevel != "" && st.ConfiguredThinkingLevel != st.ThinkingLevel {
		effort = d.s.Effort
	}
	changed := model != d.s.Model || effort != d.s.Effort
	d.s.Model, d.s.Effort = model, effort
	return changed
}

func (d *driver) optionReply(req request, f *frame) ([]agentwire.Event, []string) {
	t := d.s.Turn
	if t == nil || t.Stage == stageRunning {
		return nil, nil
	}
	var ev []agentwire.Event
	switch {
	case f.failed():
		words := "Pi kept its model"
		if req.Kind == reqSetLevel {
			words = "Pi kept its thinking level"
		}
		if f.Error != "" {
			words += ": " + string(f.Error)
		}
		ev = append(ev, d.notice(agentwire.ToneWarning, words))
	case req.Kind == reqSetModel:
		d.s.Model = req.Arg
		t.ModelChanged = true
	default:
		d.s.Effort = req.Arg
	}
	if !f.failed() && d.s.ModelsKnown {
		ev = append(ev, d.catalogEvent())
	}
	more, out := d.advance()
	return append(ev, more...), out
}

func (d *driver) promptReply(f *frame) ([]agentwire.Event, []string) {
	t := d.s.Turn
	if t == nil || t.Stage != stageRunning || t.Acked {
		return nil, nil
	}
	t.Acked = true
	if f.failed() {
		if t.Interrupted {
			return d.endTurn(agentwire.Cancelled, "")
		}
		words := "Pi rejected the message."
		if f.Error != "" {
			words = failureWords(string(f.Error), "Pi rejected the message: ")
		}
		return d.endTurn(agentwire.Failed, words)
	}
	var data struct {
		Disposition  text            `json:"disposition"`
		AgentInvoked json.RawMessage `json:"agentInvoked"`
	}
	_ = json.Unmarshal(f.Data, &data)
	// A prompt Pi handled as a command runs no agent: nothing more follows.
	if data.Disposition == "handled" || string(data.AgentInvoked) == "false" {
		return d.finish()
	}
	return nil, nil
}

func (d *driver) idleReply(id string, f *frame) ([]agentwire.Event, []string) {
	t := d.s.Turn
	if t == nil || t.IdleID != id {
		return nil, nil
	}
	t.IdleID = ""
	var st stateData
	if f.failed() || json.Unmarshal(f.Data, &st) != nil {
		if t.IdleRetries < idleRetries {
			t.IdleRetries++
			return nil, []string{d.idleCheck()}
		}
		if t.Interrupted {
			return d.endTurn(agentwire.Cancelled, "")
		}
		words := "Pi stopped reporting its state."
		if f.Error != "" {
			words = "Pi stopped reporting its state: " + string(f.Error)
		}
		return d.endTurn(agentwire.Failed, words)
	}
	var ev []agentwire.Event
	if d.adopt(&st, false) && d.s.ModelsKnown {
		ev = append(ev, d.catalogEvent())
	}
	if !st.idle() {
		return ev, nil
	}
	more, out := d.finish()
	return append(ev, more...), out
}

func (d *driver) message(f *frame) []agentwire.Event {
	t := d.s.Turn
	var m messageData
	// Pi's message_update carries no message; it is always the assistant's.
	if len(f.Message) > 0 && json.Unmarshal(f.Message, &m) != nil {
		return nil
	}
	switch f.Type {
	case "message_start":
		if m.Role == "assistant" {
			// Rows of a message that never ended must not stay streaming.
			var ev []agentwire.Event
			for i := range t.Blocks {
				ev = append(ev, closeBlock(&t.Blocks[i], "")...)
			}
			t.Ordinal++
			t.Blocks = nil
			return ev
		}
	case "message_update":
		e := f.AssistantMessageEvent
		if e == nil {
			return nil
		}
		index, _ := strconv.Atoi(string(e.ContentIndex))
		switch e.Type {
		case "text_delta", "thinking_delta":
			if e.Delta == "" {
				return nil
			}
			channel := eventChannel(string(e.Type))
			b := d.block(index, channel)
			if b.Closed {
				return nil
			}
			b.Text = append(b.Text, e.Delta...)
			return []agentwire.Event{{Kind: agentwire.TextDelta, ItemID: b.ID, Channel: channel, Text: string(e.Delta)}}
		case "text_end", "thinking_end":
			return closeBlock(d.block(index, eventChannel(string(e.Type))), string(e.Content))
		}
	case "message_end":
		switch m.Role {
		case "assistant":
			return d.assistantEnded(&m)
		case "custom":
			if m.Display != nil && !*m.Display {
				return nil
			}
			var parts []string
			for _, c := range m.blocks() {
				if c.Type == "text" && c.Text != "" {
					parts = append(parts, string(c.Text))
				}
			}
			if words := strings.TrimSpace(strings.Join(parts, "\n")); words != "" {
				return []agentwire.Event{d.notice(agentwire.ToneInfo, words)}
			}
		}
	}
	return nil
}

func (d *driver) assistantEnded(m *messageData) []agentwire.Event {
	t := d.s.Turn
	var ev []agentwire.Event
	for i, c := range m.blocks() {
		switch c.Type {
		case "text":
			ev = append(ev, closeBlock(d.block(i, agentwire.ChannelAssistant), string(c.Text))...)
		case "thinking":
			ev = append(ev, closeBlock(d.block(i, agentwire.ChannelReasoning), string(c.Thinking))...)
		}
	}
	// A message cut short lists no content for what it streamed.
	for i := range t.Blocks {
		ev = append(ev, closeBlock(&t.Blocks[i], "")...)
	}
	t.Blocks = nil
	if u := usage(m.Usage); u != nil {
		t.Usage = u
	}
	if m.StopReason == "error" {
		t.Failure = string(m.ErrorMessage)
		if t.Failure == "" {
			t.Failure = "Pi request failed"
		}
	} else {
		t.Failure = ""
	}
	return ev
}

// block finds or opens the prose row of a content block of the current
// assistant message.
func (d *driver) block(index int, channel agentwire.Channel) *block {
	t := d.s.Turn
	// A stream joined after its message_start still needs a message number.
	if t.Ordinal == 0 {
		t.Ordinal = 1
	}
	id := t.MessageID + ":m" + strconv.Itoa(t.Ordinal) + ":" + strconv.Itoa(index) + ":" + string(channel)
	i := slices.IndexFunc(t.Blocks, func(b block) bool { return b.ID == id })
	if i < 0 {
		t.Blocks = append(t.Blocks, block{ID: id})
		i = len(t.Blocks) - 1
	}
	return &t.Blocks[i]
}

// closeBlock stores the finished row: full when Pi gave the whole text, else
// what was streamed. A block with no text makes no row.
func closeBlock(b *block, full string) []agentwire.Event {
	if b.Closed {
		return nil
	}
	if full == "" {
		full = string(b.Text)
	}
	b.Closed, b.Text = true, nil
	if full == "" {
		return nil
	}
	return []agentwire.Event{proseRow(b.ID, full)}
}

func eventChannel(eventType string) agentwire.Channel {
	if strings.HasPrefix(eventType, "thinking") {
		return agentwire.ChannelReasoning
	}
	return agentwire.ChannelAssistant
}

func usage(raw json.RawMessage) *agentwire.Usage {
	var u struct {
		Input       *int64 `json:"input"`
		Output      *int64 `json:"output"`
		CacheRead   *int64 `json:"cacheRead"`
		CacheWrite  *int64 `json:"cacheWrite"`
		TotalTokens *int64 `json:"totalTokens"`
		Cost        *struct {
			Total *float64 `json:"total"`
		} `json:"cost"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &u) != nil {
		return nil
	}
	// A message that never reached the provider reports zeros, which would
	// hide what the turn did consume.
	zero := func(n *int64) bool { return n == nil || *n == 0 }
	if zero(u.Input) && zero(u.Output) && zero(u.CacheRead) && zero(u.CacheWrite) {
		return nil
	}
	out := &agentwire.Usage{
		InputTokens:      u.Input,
		OutputTokens:     u.Output,
		CacheReadTokens:  u.CacheRead,
		CacheWriteTokens: u.CacheWrite,
		TotalTokens:      u.TotalTokens,
	}
	if u.Cost != nil {
		out.CostUSD = u.Cost.Total
	}
	return out
}

func (d *driver) tool(f *frame) []agentwire.Event {
	t := d.s.Turn
	if f.ToolCallID == "" {
		return nil
	}
	id := "tool:" + string(f.ToolCallID)
	i := slices.IndexFunc(t.Tools, func(it agentwire.Item) bool { return it.ID == id })
	if i < 0 {
		t.Tools = append(t.Tools, agentwire.Item{
			ID:   id,
			Kind: agentwire.ItemTool,
			Tool: &agentwire.Tool{Status: agentwire.ToolRunning},
		})
		i = len(t.Tools) - 1
	}
	row := t.Tools[i].Tool
	if f.ToolName != "" {
		row.Name = string(f.ToolName)
	}
	// The end event repeats no args: the row keeps those of the start.
	if present(f.Args) {
		row.Input = slices.Clone(f.Args)
	}
	if f.Type != "tool_execution_end" {
		if present(f.PartialResult) {
			row.Output = toolOutput(f.PartialResult)
		}
		return []agentwire.Event{itemEvent(t.Tools[i])}
	}
	if present(f.Result) {
		row.Output = toolOutput(f.Result)
	}
	row.Status = agentwire.ToolCompleted
	if string(f.IsError) == "true" {
		row.Status = agentwire.ToolFailed
	} else {
		row.Diffs = toolDiffs(row.Name, row.Input, f.Result)
	}
	ev := itemEvent(t.Tools[i])
	t.Tools = slices.Delete(t.Tools, i, i+1)
	return []agentwire.Event{ev}
}

func present(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// toolOutput is a tool result as text: its text parts, or the JSON itself
// when it is not shaped as content.
func toolOutput(raw json.RawMessage) string {
	var r struct {
		Content *[]struct {
			Text *string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Content == nil {
		var buf bytes.Buffer
		if json.Compact(&buf, raw) != nil {
			return string(raw)
		}
		return buf.String()
	}
	var parts []string
	for _, c := range *r.Content {
		if c.Text != nil {
			parts = append(parts, *c.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// toolDiffs is the file change of a completed edit or write.
func toolDiffs(name string, args, result json.RawMessage) []agentwire.Diff {
	var a struct {
		Path    text    `json:"path"`
		Content *string `json:"content"`
	}
	if json.Unmarshal(args, &a) != nil || a.Path == "" {
		return nil
	}
	switch name {
	case "edit":
		var r struct {
			Details struct {
				Patch text `json:"patch"`
			} `json:"details"`
		}
		if json.Unmarshal(result, &r) == nil && r.Details.Patch != "" {
			return []agentwire.Diff{{Path: string(a.Path), Patch: string(r.Details.Patch)}}
		}
	case "write":
		if a.Content != nil && len(*a.Content) <= maxWriteDiffBytes {
			return []agentwire.Diff{{Path: string(a.Path), New: *a.Content}}
		}
	}
	return nil
}

var decorations = []string{"notify", "setStatus", "setWidget", "setTitle", "setEditorText", "set_editor_text"}

// dialog takes an extension UI request.
func (d *driver) dialog(f *frame) ([]agentwire.Event, []string) {
	if !present(f.ID) || slices.Contains(decorations, string(f.Method)) {
		return nil, nil
	}
	// A request repeating an open id cannot be told apart in a reply.
	if slices.ContainsFunc(d.s.Dialogs, func(dl dialog) bool { return bytes.Equal(dl.ID, f.ID) }) {
		return nil, nil
	}
	// On a dialog the message is a string.
	var detail string
	_ = json.Unmarshal(f.Message, &detail)
	dl := dialog{RequestID: d.dialogRequestID(f.ID), ID: slices.Clone(f.ID), Method: string(f.Method)}
	p := &agentwire.Prompt{RequestID: dl.RequestID, Title: string(f.Title), Detail: detail}
	q := agentwire.Question{ID: "value", Text: string(f.Title)}
	if detail != "" {
		q.Header, q.Text = string(f.Title), detail
	}
	switch f.Method {
	case "confirm":
		p.Kind = agentwire.PromptApproval
		p.Options = []agentwire.PromptOption{
			{ID: "yes", Label: "Yes", Intent: agentwire.AllowOnce},
			{ID: "no", Label: "No", Intent: agentwire.RejectOnce},
		}
	case "select":
		if json.Unmarshal(f.Options, &dl.Options) != nil || len(dl.Options) == 0 {
			return nil, []string{agentwire.Frame(dialogReply{Type: "extension_ui_response", ID: f.ID, Cancelled: true})}
		}
		for i, label := range dl.Options {
			if label == "" {
				label = "Empty value"
			}
			q.Options = append(q.Options, agentwire.QuestionOption{ID: "option-" + strconv.Itoa(i), Label: label})
		}
	case "input":
		q.FreeText = true
	case "editor":
		q.FreeText, q.Multiline, q.Initial = true, true, string(f.Prefill)
	default:
		// Pi waits on every dialog it opens; one this driver cannot show
		// must not hang the run.
		return nil, []string{agentwire.Frame(dialogReply{Type: "extension_ui_response", ID: f.ID, Cancelled: true})}
	}
	if p.Kind == "" {
		p.Kind = agentwire.PromptQuestion
		p.Questions = []agentwire.Question{q}
	}
	d.s.Dialogs = append(d.s.Dialogs, dl)
	return []agentwire.Event{{Kind: agentwire.PromptOpened, RequestID: dl.RequestID, Prompt: p}}, nil
}

// dialogRequestID names a dialog in the chat. Pi's string ids are random; a
// numeric id restarts with the process, so it goes under the turn's message.
func (d *driver) dialogRequestID(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return "ui:" + s
	}
	if t := d.s.Turn; t != nil {
		return t.MessageID + ":ui:" + string(raw)
	}
	return "ui:" + string(raw)
}
