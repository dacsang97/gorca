package acp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// JSON-RPC errors the driver answers requests with.
const (
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Kinds of prompt, which decide the shape of the reply.
const (
	// promptPermission is an approval: the reply selects an option.
	promptPermission = "permission"
	// promptChoice is an Antigravity question asked as a permission.
	promptChoice = "choice"
	// promptForm is an elicitation form: the reply carries its content.
	promptForm = "form"
)

// prompt is a request of the agent's that waits on the user.
type prompt struct {
	RequestID string
	// RPCID is the request's JSON-RPC id, which the reply repeats as sent.
	RPCID json.RawMessage
	Kind  string
	// Options are the option ids a permission or choice offers.
	Options []string
	// Allow is the option Full access picks, "" for a request it does not cover.
	Allow  string
	Fields []formField
}

// formField is one property of a form, in the order asked.
type formField struct {
	Key  string
	Type string
	// Choices are the values offered; none means the answer is typed.
	Choices []string
}

func (d *driver) request(o *out, m message) {
	switch m.Method {
	case "session/request_permission":
		d.permission(o, m)
	case "elicitation/create":
		d.elicitation(o, m)
	default:
		// File and terminal access are not offered; nothing else is known.
		o.frame(errorReply(m.ID, codeMethodNotFound, "Unsupported ACP client method: "+m.Method))
	}
}

// asking is the turn a request of sessionID may put a prompt to: the running
// one, until the user stops it.
func (d *driver) asking(sessionID string) *turn {
	t := d.st.Turn
	if sessionID != d.st.SessionID || t == nil || !t.Sent || t.Interrupted {
		return nil
	}
	return t
}

// open registers a prompt for the request m, unless m repeats one open. The
// prompt is numbered within the turn: the agent's own ids start over with
// each process.
func (t *turn) open(m message, kind string) *prompt {
	for _, p := range t.Prompts {
		if bytes.Equal(p.RPCID, m.ID) {
			return nil
		}
	}
	t.Asked++
	p := &prompt{RequestID: fmt.Sprintf("%s:request:%d", t.MessageID, t.Asked), RPCID: m.ID, Kind: kind}
	t.Prompts = append(t.Prompts, p)
	return p
}

func opened(p *agentwire.Prompt) agentwire.Event {
	return agentwire.Event{Kind: agentwire.PromptOpened, RequestID: p.RequestID, Prompt: p}
}

// permissionResult answers session/request_permission.
type permissionResult struct {
	Outcome struct {
		Outcome  string `json:"outcome"`
		OptionID string `json:"optionId,omitempty"`
	} `json:"outcome"`
}

func permissionCancelled() permissionResult {
	var r permissionResult
	r.Outcome.Outcome = "cancelled"
	return r
}

func permissionSelected(optionID string) permissionResult {
	var r permissionResult
	r.Outcome.Outcome, r.Outcome.OptionID = "selected", optionID
	return r
}

var formCancelled = map[string]any{"action": "cancel"}

type permissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

func (d *driver) permission(o *out, m message) {
	var p struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string          `json:"toolCallId"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			Name       string          `json:"name"`
			RawInput   json.RawMessage `json:"rawInput"`
			Content    json.RawMessage `json:"content"`
		} `json:"toolCall"`
		Options []permissionOption `json:"options"`
	}
	decode(m.Params, &p)
	p.Options = slices.DeleteFunc(p.Options, func(opt permissionOption) bool { return opt.OptionID == "" })
	tc := p.ToolCall
	if tc.ToolCallID == "" || len(p.Options) == 0 {
		o.frame(errorReply(m.ID, codeInvalidParams, "Invalid ACP permission request"))
		return
	}
	t := d.asking(p.SessionID)
	if t == nil {
		o.frame(resultReply(m.ID, permissionCancelled()))
		return
	}
	antigravity := d.dialect.kind == kindAntigravity
	ids := make([]string, len(p.Options))
	for i, opt := range p.Options {
		ids[i] = opt.OptionID
	}

	// Without forms Antigravity asks its questions as permissions; those are
	// never approved on the user's behalf.
	if antigravity && strings.HasPrefix(tc.ToolCallID, "interaction_") {
		pr := t.open(m, promptChoice)
		if pr == nil {
			return
		}
		pr.Options = ids
		q := agentwire.Question{ID: tc.ToolCallID, Text: tc.Title}
		if q.Text == "" {
			q.Text = "Question"
		}
		for _, opt := range p.Options {
			q.Options = append(q.Options, agentwire.QuestionOption{ID: opt.OptionID, Label: label(opt.Name, opt.OptionID)})
		}
		o.event(opened(&agentwire.Prompt{RequestID: pr.RequestID, Kind: agentwire.PromptQuestion, Questions: []agentwire.Question{q}}))
		return
	}

	allow := ""
	if i := slices.IndexFunc(p.Options, func(opt permissionOption) bool { return opt.Kind == string(agentwire.AllowOnce) }); i >= 0 &&
		d.fullAccessCovers(t, tc.ToolCallID, tc.Name, tc.Kind) {
		allow = p.Options[i].OptionID
	}
	if allow != "" && d.st.Want.Permission == agentwire.PermissionFullAccess {
		o.frame(resultReply(m.ID, permissionSelected(allow)))
		return
	}

	pr := t.open(m, promptPermission)
	if pr == nil {
		return
	}
	pr.Options, pr.Allow = ids, allow
	ask := &agentwire.Prompt{RequestID: pr.RequestID, Kind: agentwire.PromptApproval, Title: label(tc.Title, "Permission requested")}
	input := tc.RawInput
	if antigravity && present(input) {
		input = agyInput(input)
	}
	ask.ToolName = tc.Name
	ask.ToolCallID = tc.ToolCallID
	if antigravity && tc.Kind == "execute" {
		ask.ToolName = "execute"
	}
	// A request may name its call by id alone; the call's row has the rest.
	if row := t.tool(tc.ToolCallID); row != nil {
		ask.ToolName = label(ask.ToolName, row.Tool.Name)
		if !present(input) {
			input = row.Tool.Input
		}
	}
	ask.ToolName = label(ask.ToolName, tc.Kind)
	if present(input) {
		ask.Input = input
	}
	ask.Detail = permissionDetail(input, tc.Content)
	// GOrca's prompt rules make omp ask about every bot shell call and drop an "always" answer to
	// one, so such a choice is not offered where a "once" one stands in for it. pr.Options keeps
	// every id: an answer to a prompt that listed it still goes through.
	forgets := d.dialect.kind == kindOMP && d.st.Launch.BotMode != "" && tc.Kind == "execute"
	offers := func(kind agentwire.Intent) bool {
		return slices.ContainsFunc(p.Options, func(opt permissionOption) bool { return opt.Kind == string(kind) })
	}
	for _, opt := range p.Options {
		if forgets && (opt.Kind == string(agentwire.AllowAlways) && offers(agentwire.AllowOnce) ||
			opt.Kind == string(agentwire.RejectAlways) && offers(agentwire.RejectOnce)) {
			continue
		}
		choice := agentwire.PromptOption{ID: opt.OptionID, Label: label(opt.Name, opt.OptionID)}
		switch intent := agentwire.Intent(opt.Kind); intent {
		case agentwire.AllowOnce, agentwire.AllowAlways, agentwire.RejectOnce, agentwire.RejectAlways:
			choice.Intent = intent
		}
		ask.Options = append(ask.Options, choice)
	}
	o.event(opened(ask))
}

func label(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// permissionDetail says what an approval is about: the command or the file
// of the call's input, else what the call shows of itself.
func permissionDetail(input, content json.RawMessage) string {
	var in map[string]json.RawMessage
	decode(input, &in)
	for _, key := range []string{"command", "file_path", "path"} {
		if s, ok := text(in[key]); ok && s != "" {
			return s
		}
	}
	var entries []toolContent
	decode(content, &entries)
	for _, c := range entries {
		if s, ok := c.text(); ok && s != "" {
			return s
		}
	}
	return ""
}

// choiceSchema is one offered value of a form property.
type choiceSchema struct {
	Const       string `json:"const"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// property is one field of an elicitation form's schema.
type property struct {
	Type        string          `json:"type"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Default     json.RawMessage `json:"default"`
	Enum        []string        `json:"enum"`
	OneOf       []choiceSchema  `json:"oneOf"`
	Items       struct {
		Enum  []string       `json:"enum"`
		AnyOf []choiceSchema `json:"anyOf"`
	} `json:"items"`
}

// agyQuestionCount is the message of Antigravity's question forms, which
// says only how many there are: each field's title is the question.
var agyQuestionCount = regexp.MustCompile(`^The agent has (?:a question|\d+ questions)\.$`)

func (d *driver) elicitation(o *out, m message) {
	var p struct {
		SessionID       string `json:"sessionId"`
		Mode            string `json:"mode"`
		Message         string `json:"message"`
		RequestedSchema struct {
			Properties json.RawMessage `json:"properties"`
			Required   []string        `json:"required"`
		} `json:"requestedSchema"`
	}
	decode(m.Params, &p)
	unsupported := func() {
		o.frame(errorReply(m.ID, codeInvalidParams, "Unsupported ACP elicitation form"))
	}
	switch p.Mode {
	case "form":
	case "url":
		// Opening a sign-in page is not offered.
		o.frame(resultReply(m.ID, map[string]any{"action": "decline"}))
		return
	default:
		unsupported()
		return
	}
	t := d.asking(p.SessionID)
	if t == nil {
		o.frame(resultReply(m.ID, formCancelled))
		return
	}
	props, ok := members(p.RequestedSchema.Properties)
	if !ok || len(props) == 0 {
		unsupported()
		return
	}
	// Required fields are asked first, the rest in the schema's order.
	required := p.RequestedSchema.Required
	ordered := make([]member, 0, len(props))
	for i, key := range required {
		if value, ok := lookup(props, key); ok && !slices.Contains(required[:i], key) {
			ordered = append(ordered, member{Key: key, Value: value})
		}
	}
	for _, prop := range props {
		if !slices.Contains(required, prop.Key) {
			ordered = append(ordered, prop)
		}
	}
	ask := &agentwire.Prompt{Kind: agentwire.PromptQuestion, Title: p.Message}
	if d.dialect.kind == kindAntigravity && agyQuestionCount.MatchString(p.Message) {
		ask.Title = ""
	}
	var fields []formField
	for _, prop := range ordered {
		var schema property
		decode(prop.Value, &schema)
		q, field, ok := formQuestion(prop.Key, schema)
		if !ok {
			unsupported()
			return
		}
		ask.Questions = append(ask.Questions, q)
		fields = append(fields, field)
	}
	pr := t.open(m, promptForm)
	if pr == nil {
		return
	}
	pr.Fields = fields
	ask.RequestID = pr.RequestID
	o.event(opened(ask))
}

// formQuestion turns a form property into a question: offered values become
// options, anything else is typed.
func formQuestion(key string, p property) (agentwire.Question, formField, bool) {
	q := agentwire.Question{ID: key, Text: label(label(p.Title, p.Description), key)}
	switch p.Type {
	case "boolean":
		q.Options = []agentwire.QuestionOption{{ID: "true", Label: "Yes"}, {ID: "false", Label: "No"}}
	case "string":
		q.Options = choiceOptions(p.OneOf, p.Enum)
		if len(q.Options) == 0 {
			q.FreeText = true
			if s, ok := text(p.Default); ok {
				q.Multiline, q.Initial = true, s
			}
		}
	case "array":
		q.Options = choiceOptions(p.Items.AnyOf, p.Items.Enum)
		if len(q.Options) == 0 {
			return q, formField{}, false
		}
		q.Multi = true
	case "number", "integer":
		q.FreeText = true
		if _, ok := number(string(bytes.TrimSpace(p.Default)), p.Type); ok {
			q.Initial = string(bytes.TrimSpace(p.Default))
		}
	default:
		return q, formField{}, false
	}
	field := formField{Key: key, Type: p.Type}
	for _, opt := range q.Options {
		field.Choices = append(field.Choices, opt.ID)
	}
	return q, field, true
}

func choiceOptions(listed []choiceSchema, values []string) []agentwire.QuestionOption {
	var options []agentwire.QuestionOption
	for _, c := range listed {
		options = append(options, agentwire.QuestionOption{ID: c.Const, Label: label(c.Title, c.Const), Description: c.Description})
	}
	if listed != nil {
		return options
	}
	for _, v := range values {
		options = append(options, agentwire.QuestionOption{ID: v, Label: v})
	}
	return options
}

// number reads typed text as the JSON number a number or integer field takes.
func number(s, kind string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, false
	}
	if kind == "integer" && f != math.Trunc(f) {
		return 0, false
	}
	return f, true
}

// value is the answer to a field in the JSON type its schema asks, none when
// the field was left unanswered: the form's content then omits it.
func (f formField) value(a agentwire.QuestionAnswer) (any, bool) {
	var picked []string
	for _, id := range a.OptionIDs {
		if slices.Contains(f.Choices, id) {
			picked = append(picked, id)
		}
	}
	typed := strings.TrimSpace(a.Text)
	switch {
	case f.Type == "array":
		return picked, len(picked) > 0
	case f.Type == "boolean":
		return len(picked) > 0 && picked[0] == "true", len(picked) > 0
	case len(f.Choices) > 0:
		if len(picked) == 0 {
			return nil, false
		}
		return picked[0], true
	case typed == "":
		return nil, false
	case f.Type == "number" || f.Type == "integer":
		// Text that is no number goes as typed, for the agent to refuse.
		if n, ok := number(typed, f.Type); ok {
			return n, true
		}
		return typed, true
	}
	return a.Text, true
}

// reply is the response frame that answers the prompt with a.
func (p *prompt) reply(a agentwire.Answer) string {
	if a.Cancelled {
		return p.cancel()
	}
	if p.Kind == promptForm {
		content := map[string]any{}
		for _, f := range p.Fields {
			for _, answer := range a.Answers {
				if answer.QuestionID != f.Key {
					continue
				}
				if v, ok := f.value(answer); ok {
					content[f.Key] = v
				}
				break
			}
		}
		return resultReply(p.RPCID, map[string]any{"action": "accept", "content": content})
	}
	choice := a.OptionID
	if p.Kind == promptChoice && choice == "" {
		for _, answer := range a.Answers {
			if len(answer.OptionIDs) > 0 {
				choice = answer.OptionIDs[0]
				break
			}
		}
	}
	// Only an offered option can be selected.
	if !slices.Contains(p.Options, choice) {
		return p.cancel()
	}
	return resultReply(p.RPCID, permissionSelected(choice))
}

// cancel is the response frame that leaves the prompt unanswered.
func (p *prompt) cancel() string {
	if p.Kind == promptForm {
		return resultReply(p.RPCID, formCancelled)
	}
	return resultReply(p.RPCID, permissionCancelled())
}

// closePrompts withdraws the turn's open prompts, answering each cancelled.
func (d *driver) closePrompts(o *out, t *turn) {
	for _, p := range t.Prompts {
		o.frame(p.cancel())
		o.event(agentwire.Event{Kind: agentwire.PromptClosed, RequestID: p.RequestID})
	}
	t.Prompts = nil
}

// withdraw handles $/cancel_request: the agent no longer wants an answer.
func (d *driver) withdraw(o *out, params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	decode(params, &p)
	t := d.st.Turn
	if t == nil || !present(p.RequestID) {
		return
	}
	for i, pr := range t.Prompts {
		if bytes.Equal(pr.RPCID, p.RequestID) {
			t.Prompts = slices.Delete(t.Prompts, i, i+1)
			o.frame(pr.cancel())
			o.event(agentwire.Event{Kind: agentwire.PromptClosed, RequestID: pr.RequestID})
			return
		}
	}
}

// botApprovedKinds are the tool kinds a bot's Full access answers for: those of the file and shell
// tools a bot is launched with. Anything else (a mode switch, an unknown kind) still asks.
var botApprovedKinds = map[string]bool{"read": true, "search": true, "edit": true, "delete": true, "move": true, "execute": true, "fetch": true}

// ompBotTools are the tools an omp bot is launched with (ompBotArgs). omp's general approval
// request for one names no kind, only the call.
var ompBotTools = map[string]bool{"read": true, "grep": true, "glob": true, "edit": true, "write": true, "bash": true}

// fullAccessCovers says Full access answers a request without asking: any in an owner's own chat,
// only the bot's tools in a bot chat. An omp request without a kind is known by the tool name its
// call's row was given, never by a title; a missing row or two names for one call still ask.
func (d *driver) fullAccessCovers(t *turn, callID, name, kind string) bool {
	if d.st.Launch.BotMode == "" {
		return true
	}
	if kind != "" || d.dialect.kind != kindOMP {
		return botApprovedKinds[kind]
	}
	row := t.tool(callID)
	return row != nil && ompBotTools[row.Named] && (name == "" || name == row.Named)
}
