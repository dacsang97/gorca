package acp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// protocolVersion is the ACP version the driver speaks.
const protocolVersion = 1

// Error codes with a meaning beyond their message.
const (
	codeAuthRequired = -32000
	codeBusy         = -32003
	codeInternal     = -32603
)

const lostNotice = "The previous conversation could not be restored; started a new one."

type sessionParams struct {
	SessionID string `json:"sessionId,omitempty"`
	Cwd       string `json:"cwd"`
	// McpServers is required by the schema, even when empty.
	McpServers []any `json:"mcpServers"`
}

func (d *driver) initialize() string {
	d.st.Phase = phaseInit
	return d.call(call{Kind: callInitialize}, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"clientCapabilities": map[string]any{
			// File and terminal access stay with the agent's own tools.
			"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
			// Both agents ask their questions as forms only when told forms
			// are answered.
			"elicitation": map[string]any{"form": map[string]any{}},
		},
		"clientInfo": map[string]any{
			"name":    "gorca",
			"title":   "GOrca",
			"version": d.st.Launch.ClientVersion,
		},
	})
}

func (d *driver) initialized(o *out, m message) {
	st := &d.st
	if m.Error != nil {
		d.failStart(o, d.startError(m.Error, "could not start"))
		return
	}
	var r struct {
		ProtocolVersion   json.RawMessage `json:"protocolVersion"`
		AgentCapabilities struct {
			LoadSession        bool `json:"loadSession"`
			PromptCapabilities struct {
				Image bool `json:"image"`
			} `json:"promptCapabilities"`
			SessionCapabilities struct {
				Resume json.RawMessage `json:"resume"`
				Fork   json.RawMessage `json:"fork"`
			} `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
		AuthMethods []struct {
			ID string `json:"id"`
		} `json:"authMethods"`
	}
	decode(m.Result, &r)
	if string(r.ProtocolVersion) != fmt.Sprint(protocolVersion) {
		version := string(r.ProtocolVersion)
		if version == "" {
			version = "unknown"
		}
		d.failStart(o, fmt.Sprintf("%s speaks ACP protocol version %s, which is not supported.", d.dialect.name(), version))
		return
	}
	st.Initialized = true
	st.Caps = capabilities{
		LoadSession: r.AgentCapabilities.LoadSession,
		Resume:      present(r.AgentCapabilities.SessionCapabilities.Resume),
		Fork:        present(r.AgentCapabilities.SessionCapabilities.Fork),
		Image:       r.AgentCapabilities.PromptCapabilities.Image,
	}
	for _, method := range r.AuthMethods {
		if method.ID != "" {
			st.Caps.AuthMethod = method.ID
			break
		}
	}
	d.openSession(o)
}

// openSession asks for the conversation: the one to continue while it is not
// known lost, else a new one.
func (d *driver) openSession(o *out) {
	st := &d.st
	st.Phase = phaseSession
	mcpServers := st.Launch.McpServers
	if mcpServers == nil {
		mcpServers = []any{}
	}
	params := sessionParams{Cwd: st.Launch.Cwd, McpServers: mcpServers}
	if st.Launch.ResumeID != "" && !st.Lost {
		if kind := d.reopenCall(); kind != "" {
			params.SessionID = st.Launch.ResumeID
			o.frame(d.call(call{Kind: kind}, kind, params))
			return
		}
		d.sessionLost(o)
	} else if f := st.Launch.Fork; f != nil && f.SessionID != "" && !st.ForkFailed {
		if st.Caps.Fork {
			// The copy is of the whole conversation; the source is left as it is.
			params.SessionID = f.SessionID
			o.frame(d.call(call{Kind: callFork}, callFork, params))
			return
		}
		d.forkFailed(o, d.dialect.name()+" cannot copy a conversation")
	}
	o.frame(d.call(call{Kind: callNew}, callNew, params))
}

// forkFailed gives up the copy of Launch.Fork: a new conversation starts,
// and the held turn tells the earlier one in words.
func (d *driver) forkFailed(o *out, why string) {
	st := &d.st
	st.ForkFailed = true
	if t := st.Turn; t != nil && !t.Sent && t.ForkFallback != "" {
		t.Text = strings.TrimSpace(t.ForkFallback + "\n\n" + t.Text)
	}
	o.event(agentwire.Event{Kind: agentwire.ForkFailed, Text: why})
	d.notice(o, "fork-failed", agentwire.ToneWarning, why+", so its messages were sent with yours instead.")
}

// reopenCall is the method that continues a conversation, none when the
// agent offers neither. OMP loads, replaying the history, which the driver
// drops; Antigravity resumes without replay.
func (d *driver) reopenCall() string {
	caps := d.st.Caps
	prefersResume := d.dialect.kind == kindAntigravity
	switch {
	case caps.LoadSession && (!prefersResume || !caps.Resume):
		return callLoad
	case caps.Resume:
		return callResume
	}
	return ""
}

func (d *driver) sessionLost(o *out) {
	d.st.Lost = true
	o.event(agentwire.Event{Kind: agentwire.SessionLost})
	d.notice(o, "lost", agentwire.ToneWarning, lostNotice)
}

func (d *driver) sessionOpened(o *out, kind string, m message) {
	st := &d.st
	if e := m.Error; e != nil {
		switch {
		case e.Code == codeAuthRequired:
			// OMP signs in with the credentials it already holds once asked
			// to; Antigravity's methods all need the user.
			if d.dialect.kind == kindOMP && st.Caps.AuthMethod != "" && !st.AuthTried {
				st.AuthTried = true
				o.frame(d.call(call{Kind: callAuthenticate}, callAuthenticate, map[string]any{"methodId": st.Caps.AuthMethod}))
				return
			}
			d.failStart(o, d.dialect.signInText())
		case kind == callFork:
			why := d.dialect.name() + " could not copy the earlier conversation"
			if detail := errorText(e); detail != "" {
				why += ": " + detail
			}
			d.forkFailed(o, why)
			d.openSession(o)
		case kind != callNew:
			d.sessionLost(o)
			d.openSession(o)
		default:
			d.failStart(o, d.startError(e, "could not start a conversation"))
		}
		return
	}
	var r struct {
		SessionID     string          `json:"sessionId"`
		ConfigOptions json.RawMessage `json:"configOptions"`
		Models        json.RawMessage `json:"models"`
	}
	decode(m.Result, &r)
	id := r.SessionID
	if kind != callNew && kind != callFork {
		id = st.Launch.ResumeID
	}
	if kind == callFork && (id == "" || id == st.Launch.Fork.SessionID) {
		d.forkFailed(o, d.dialect.name()+" did not name the copied conversation")
		d.openSession(o)
		return
	}
	if id == "" {
		d.failStart(o, d.dialect.name()+" did not name the conversation it started.")
		return
	}
	st.SessionID = id
	o.event(agentwire.Event{Kind: agentwire.SessionBound, ProviderSessionID: id})
	st.Options, st.Models = nil, nil
	d.adoptOptions(o, r.ConfigOptions, r.Models)
	st.CfgStep = 0
	d.advance(o)
}

func (d *driver) authenticated(o *out, m message) {
	if m.Error != nil {
		d.failStart(o, d.dialect.signInText())
		return
	}
	d.openSession(o)
}

func (d *driver) startError(e *rpcError, what string) string {
	if e.Code == codeAuthRequired {
		return d.dialect.signInText()
	}
	if detail := errorText(e); detail != "" {
		return fmt.Sprintf("%s %s: %s", d.dialect.name(), what, detail)
	}
	return fmt.Sprintf("%s %s.", d.dialect.name(), what)
}

// failStart ends the handshake without a conversation, and the held turn
// with it.
func (d *driver) failStart(o *out, reason string) {
	d.st.Phase = phaseFailed
	switch t := d.st.Turn; {
	case t == nil:
	case t.Interrupted:
		d.endTurn(o, agentwire.Cancelled, "", nil, agentwire.ToolFailed)
	default:
		d.endTurn(o, agentwire.Failed, reason, nil, agentwire.ToolFailed)
	}
}

// choiceSteps is the order choices are written in: the model first, since
// its switch can move the effort.
var choiceSteps = [...]string{choiceModel, choiceEffort, choiceMode}

const (
	choiceModel  = "model"
	choiceEffort = "effort"
	choiceMode   = "mode"
)

// advance writes the next choice that differs from the one in force, one
// request at a time, then the held turn.
func (d *driver) advance(o *out) {
	st := &d.st
	t := st.Turn
	for (t == nil || !t.Interrupted) && st.CfgStep < len(choiceSteps) {
		if d.writeChoice(o, st.CfgStep) {
			st.Phase = phaseConfig
			return
		}
		st.CfgStep++
	}
	st.Phase = phaseReady
	switch {
	case t == nil || t.Sent:
	case t.Interrupted:
		d.endTurn(o, agentwire.Cancelled, "", nil, agentwire.ToolFailed)
	default:
		d.sendPrompt(o, t)
	}
}

// writeChoice sends the write of one choice, when one is due.
func (d *driver) writeChoice(o *out, step int) bool {
	st := &d.st
	name := choiceSteps[step]
	value := d.wanted(name)
	if value == "" {
		return false
	}
	configID, current, ok := st.inForce(name)
	if !ok || value == current || st.Tried[name] == (attempt{Value: value, Result: current}) {
		return false
	}
	// Mode ids vary by version; one the agent does not list is not sent.
	if name == choiceMode && !st.offers(name, value) {
		return false
	}
	c := call{Kind: callConfig, Step: step, Value: value}
	if name == choiceModel {
		st.Launch.ArgvModel = ""
		// Without a model option the agent lists its models apart and takes
		// the pick through the older call.
		if configID == "" {
			c.Kind = callSetModel
			o.frame(d.call(c, callSetModel, map[string]any{"sessionId": st.SessionID, "modelId": value}))
			return true
		}
	}
	o.frame(d.call(c, callConfig, map[string]any{"sessionId": st.SessionID, "configId": configID, "value": value}))
	return true
}

// wanted is the value the user's options ask for a choice, empty when they
// leave it to the agent.
func (d *driver) wanted(name string) string {
	st := &d.st
	switch name {
	case choiceModel:
		// The command line already applied this one.
		if st.Want.Model == st.Launch.ArgvModel {
			return ""
		}
		return st.Want.Model
	case choiceEffort:
		return st.Want.Effort
	case choiceMode:
		// OMP has no permission modes: the driver answers its requests.
		if d.dialect.kind != kindAntigravity {
			return ""
		}
		switch st.Want.Permission {
		case agentwire.PermissionAsk, agentwire.PermissionFullAccess:
			// Full access is the launch flag on top of the default mode.
			return "default"
		case agentwire.PermissionAcceptEdits:
			return "accept-edits"
		case agentwire.PermissionAuto:
			return "auto"
		}
	}
	return ""
}

func (d *driver) choiceWritten(o *out, c call, m message) {
	st := &d.st
	name := choiceSteps[c.Step]
	switch {
	case m.Error != nil:
		reason := errorText(m.Error)
		if reason == "" {
			reason = "the agent gave no reason"
		}
		d.notice(o, name, agentwire.ToneWarning, fmt.Sprintf("%s did not change the %s to %s: %s", d.dialect.name(), name, c.Value, reason))
	case c.Kind == callSetModel:
		// session/set_model answers nothing; the model is in force.
		if st.Models != nil && st.Models.Current != c.Value {
			st.Models.Current = c.Value
			d.catalogChanged(o)
		}
	default:
		var r struct {
			ConfigOptions json.RawMessage `json:"configOptions"`
		}
		decode(m.Result, &r)
		d.adoptOptions(o, r.ConfigOptions, nil)
	}
	_, current, _ := st.inForce(name)
	st.Tried[name] = attempt{Value: c.Value, Result: current}
	st.CfgStep = c.Step + 1
	if st.CfgRestart {
		st.CfgRestart = false
		st.CfgStep = 0
	}
	d.advance(o)
}

type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
}

func (d *driver) sendPrompt(o *out, t *turn) {
	st := &d.st
	// Never pass a bot prompt to the previous provider after a refused model switch.
	if st.Launch.BotMode != "" && d.dialect.kind == kindOMP && st.Want.Model != "" {
		if _, current, known := st.inForce(choiceModel); known && current != st.Want.Model {
			d.endTurn(o, agentwire.Failed, fmt.Sprintf("OMP did not select %s. Choose an available model and send again.", st.Want.Model), nil, agentwire.ToolFailed)
			return
		}
	}
	body := t.Text
	var images []contentBlock
	for _, img := range t.Images {
		if st.Caps.Image && len(img.Data) > 0 && img.MimeType != "" {
			images = append(images, contentBlock{Type: "image", MimeType: img.MimeType, Data: base64.StdEncoding.EncodeToString(img.Data)})
		} else if img.Path != "" {
			body += "\n[Attached image: " + img.Path + "]"
		}
	}
	blocks := make([]contentBlock, 0, 1+len(images))
	if body != "" || len(images) == 0 {
		blocks = append(blocks, contentBlock{Type: "text", Text: body})
	}
	blocks = append(blocks, images...)
	t.Sent = true
	t.Text, t.Images = "", nil
	o.frame(d.call(call{Kind: callPrompt}, callPrompt, map[string]any{"sessionId": st.SessionID, "prompt": blocks}))
}

func (d *driver) promptReturned(o *out, m message) {
	t := d.st.Turn
	if t == nil || !t.Sent {
		return
	}
	var (
		outcome agentwire.Outcome
		reason  string
		usage   *agentwire.Usage
	)
	if m.Error != nil {
		outcome, reason = agentwire.Failed, d.promptError(m.Error)
	} else {
		var r struct {
			StopReason string          `json:"stopReason"`
			Usage      json.RawMessage `json:"usage"`
		}
		decode(m.Result, &r)
		usage = usageOf(r.Usage)
		outcome, reason = d.stopped(r.StopReason, t.Failure)
	}
	settle := agentwire.ToolCompleted
	if t.Interrupted {
		// The agent may report a stopped turn as ended; the user stopped it.
		outcome, reason = agentwire.Cancelled, ""
	}
	if outcome == agentwire.Cancelled {
		settle = agentwire.ToolFailed
	}
	d.endTurn(o, outcome, reason, usage, settle)
}

// stopped maps a prompt's stop reason, and the failure notice the turn
// showed, to the turn's outcome.
func (d *driver) stopped(reason, failure string) (agentwire.Outcome, string) {
	name := d.dialect.name()
	switch reason {
	case "cancelled":
		return agentwire.Cancelled, ""
	case "refusal":
		return agentwire.Failed, name + " stopped: the model refused the request."
	case "max_tokens":
		return agentwire.Failed, name + " stopped: the reply reached the model's output limit."
	case "max_turn_requests":
		return agentwire.Failed, name + " stopped: the turn reached its limit of model requests."
	}
	if failure != "" {
		return agentwire.Failed, failure
	}
	switch reason {
	case "rate_limit":
		return agentwire.Failed, name + " hit a rate limit. Try again later."
	case "error":
		return agentwire.Failed, name + " reported an error."
	}
	return agentwire.Completed, ""
}

func (d *driver) promptError(e *rpcError) string {
	detail := errorText(e)
	omp := d.dialect.kind == kindOMP
	switch {
	case e.Code == codeAuthRequired:
		return d.dialect.signInText()
	case omp && e.Code == codeBusy && dataText(e.Data, "reason") == "session_busy":
		return "OMP is still busy with the previous request. Try again."
	case omp && e.Code == codeInternal && strings.HasPrefix(dataText(e.Data, "details"), "No API key found for "):
		return sentence(detail) + " Run `omp` in a terminal and use /login."
	}

	var data struct {
		Status  int    `json:"http_status"`
		Message string `json:"message"`
	}
	decode(e.Data, &data)
	words := strings.TrimSpace(data.Message)
	if words == "" {
		words = detail
	}
	status := data.Status
	if status == 0 {
		status = e.Code
	}
	// A 429 alone is throttling, not proof that the account is out of credit.
	switch {
	case (status == 429 || status == codeBusy) && strings.Contains(words, "subscription:free-usage-exhausted"):
		return d.dialect.name() + " has exhausted its free usage allowance."
	case status == 402 && strings.HasPrefix(strings.ToLower(words), "usage balance exhausted"):
		return d.dialect.name() + " has exhausted its usage balance."
	case detail != "":
		return detail
	case status == 429:
		return d.dialect.name() + " hit a rate limit. Try again later."
	default:
		return d.dialect.name() + " reported an error."
	}
}

func usageOf(raw json.RawMessage) *agentwire.Usage {
	if !present(raw) {
		return nil
	}
	var u struct {
		InputTokens       *int64 `json:"inputTokens"`
		OutputTokens      *int64 `json:"outputTokens"`
		TotalTokens       *int64 `json:"totalTokens"`
		CachedReadTokens  *int64 `json:"cachedReadTokens"`
		CachedWriteTokens *int64 `json:"cachedWriteTokens"`
		ThoughtTokens     *int64 `json:"thoughtTokens"`
	}
	decode(raw, &u)
	return &agentwire.Usage{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		TotalTokens:      u.TotalTokens,
		CacheReadTokens:  u.CachedReadTokens,
		CacheWriteTokens: u.CachedWriteTokens,
		ReasoningTokens:  u.ThoughtTokens,
	}
}

// endTurn settles the open turn: its prose rows, the tool calls still
// running, its prompts, then the turn itself.
func (d *driver) endTurn(o *out, outcome agentwire.Outcome, reason string, usage *agentwire.Usage, settle agentwire.ToolStatus) {
	t := d.st.Turn
	d.st.Turn = nil
	closeRows(o, t)
	for _, row := range t.Tools {
		row.Tool.Status = settle
		o.event(toolEvent(row))
	}
	d.closePrompts(o, t)
	o.event(agentwire.Event{Kind: agentwire.TurnEnded, Outcome: outcome, Error: reason, Usage: usage})
}

// notice adds a line about the turn. Its row id comes from the open turn;
// outside one from the conversation and what the line is about, so a
// restarted process restates the line in place.
func (d *driver) notice(o *out, what string, tone agentwire.Tone, words string) {
	st := &d.st
	var id string
	if t := st.Turn; t != nil {
		t.Notices++
		id = fmt.Sprintf("%s:notice:%d", t.MessageID, t.Notices)
	} else {
		session := st.SessionID
		if session == "" {
			session = st.Launch.ResumeID
		}
		id = fmt.Sprintf("notice:%s:%s", session, what)
	}
	o.event(agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
		ID:   id,
		Kind: agentwire.ItemNotice,
		Text: words,
		Tone: tone,
	}})
}
