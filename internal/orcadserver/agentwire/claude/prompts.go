package claude

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

const (
	toolAskUserQuestion = "AskUserQuestion"
	toolExitPlanMode    = "ExitPlanMode"

	optionAllow           = "allow"
	optionAllowForSession = "allowForSession"
	optionDeny            = "deny"
	optionApprove         = "approve"
	optionReject          = "reject"

	deniedMessage = "User denied this action."
)

type promptKind string

const (
	promptTool     promptKind = "tool"
	promptPlan     promptKind = "plan"
	promptQuestion promptKind = "question"
)

// prompt is an open can_use_tool request with what its reply needs.
type prompt struct {
	RequestID string          `json:"requestId"`
	Kind      promptKind      `json:"kind"`
	ToolUseID string          `json:"toolUseId,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	// Suggestions are the permission updates the CLI offers to remember.
	Suggestions []json.RawMessage `json:"suggestions,omitempty"`
	Questions   []askedQuestion   `json:"questions,omitempty"`
	// Covered says Full access allows the request.
	Covered bool `json:"covered,omitempty"`
}

// askedQuestion ties a question id to the text the CLI keys its answer by.
type askedQuestion struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type canUseTool struct {
	Subtype                 string            `json:"subtype"`
	ToolName                string            `json:"tool_name"`
	Input                   json.RawMessage   `json:"input"`
	ToolUseID               string            `json:"tool_use_id"`
	PermissionSuggestions   []json.RawMessage `json:"permission_suggestions"`
	RequiresUserInteraction bool              `json:"requires_user_interaction"`
}

type questionsInput struct {
	Questions []struct {
		Question string `json:"question"`
		Header   string `json:"header"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
		MultiSelect bool `json:"multiSelect"`
	} `json:"questions"`
}

type controlReply struct {
	Type     string           `json:"type"`
	Response controlReplyBody `json:"response"`
}

type controlReplyBody struct {
	Subtype   string `json:"subtype"`
	RequestID string `json:"request_id"`
	Response  any    `json:"response,omitempty"`
	Error     string `json:"error,omitempty"`
}

type permissionReply struct {
	Behavior           string            `json:"behavior"`
	UpdatedInput       json.RawMessage   `json:"updatedInput,omitempty"`
	UpdatedPermissions []json.RawMessage `json:"updatedPermissions,omitempty"`
	Message            string            `json:"message,omitempty"`
	ToolUseID          string            `json:"toolUseID,omitempty"`
}

func replySuccess(requestID string, payload any) string {
	return agentwire.Frame(controlReply{Type: "control_response", Response: controlReplyBody{
		Subtype: "success", RequestID: requestID, Response: payload,
	}})
}

func replyError(requestID, message string) string {
	return agentwire.Frame(controlReply{Type: "control_response", Response: controlReplyBody{
		Subtype: "error", RequestID: requestID, Error: message,
	}})
}

func (p *prompt) allow(input json.RawMessage, permissions []json.RawMessage) string {
	if len(input) == 0 {
		input = json.RawMessage(`{}`)
	}
	return replySuccess(p.RequestID, permissionReply{
		Behavior: "allow", UpdatedInput: input, UpdatedPermissions: permissions, ToolUseID: p.ToolUseID,
	})
}

func (p *prompt) deny(message string) string {
	return replySuccess(p.RequestID, permissionReply{Behavior: "deny", Message: message, ToolUseID: p.ToolUseID})
}

// dismissal is what the agent is told when the prompt goes unanswered.
func (p *prompt) dismissal() string {
	switch p.Kind {
	case promptQuestion:
		return "The user dismissed these questions without answering. End your turn and wait for them."
	case promptPlan:
		return "The user dismissed this plan without approving it. End your turn and wait for them to say what to change."
	}
	return deniedMessage
}

func (d *driver) applyControlRequest(f frame) ([]agentwire.Event, []string) {
	requestID := f.str("request_id")
	var req canUseTool
	_ = json.Unmarshal(f["request"], &req)
	switch req.Subtype {
	case "can_use_tool":
		return d.canUseTool(requestID, req)
	case "request_user_dialog":
		return nil, []string{replySuccess(requestID, map[string]string{"behavior": "cancelled"})}
	case "elicitation":
		return nil, []string{replySuccess(requestID, map[string]string{"action": "decline"})}
	case "hook_callback":
		return nil, []string{replySuccess(requestID, struct{}{})}
	case "remote_tool_call", "remote_plumbing_call", "remote_tools_probe", "remote_tools_reannounce":
		// Addressed to a remote-tools host; the CLI expects no reply from us.
		return nil, nil
	}
	return nil, []string{replyError(requestID, "Unsupported control request subtype: "+req.Subtype)}
}

func (d *driver) canUseTool(requestID string, req canUseTool) ([]agentwire.Event, []string) {
	p := &prompt{RequestID: requestID, Kind: promptTool, ToolUseID: req.ToolUseID, Input: req.Input}
	if requestID == "" {
		return nil, nil
	}
	if req.ToolName == "" {
		return nil, []string{p.deny("GOrca could not decode this permission request.")}
	}
	ask := &agentwire.Prompt{RequestID: requestID, ToolName: req.ToolName}
	switch req.ToolName {
	case toolAskUserQuestion:
		p.Kind = promptQuestion
		ask.Kind = agentwire.PromptQuestion
		var in questionsInput
		_ = json.Unmarshal(req.Input, &in)
		for i, q := range in.Questions {
			id := "q" + strconv.Itoa(i)
			p.Questions = append(p.Questions, askedQuestion{ID: id, Text: q.Question})
			question := agentwire.Question{
				ID: id, Header: q.Header, Text: q.Question, Multi: q.MultiSelect, FreeText: true,
			}
			for _, o := range q.Options {
				// The answer the CLI wants is the label, so it is the id too.
				question.Options = append(question.Options, agentwire.QuestionOption{
					ID: o.Label, Label: o.Label, Description: o.Description,
				})
			}
			ask.Questions = append(ask.Questions, question)
		}
		if len(ask.Questions) == 0 {
			return nil, []string{p.deny("GOrca could not decode this permission request.")}
		}
	case toolExitPlanMode:
		p.Kind = promptPlan
		ask.Input = req.Input
		ask.Kind = agentwire.PromptApproval
		ask.Title = "Approve this plan?"
		var in struct {
			Plan string `json:"plan"`
		}
		_ = json.Unmarshal(req.Input, &in)
		ask.Detail = in.Plan
		ask.Options = []agentwire.PromptOption{
			{ID: optionApprove, Label: "Approve plan", Intent: agentwire.AllowOnce},
			{ID: optionReject, Label: "Keep planning", Intent: agentwire.RejectOnce},
		}
	default:
		// The skip flag makes the CLI ask only what it must; the rest of its
		// requests are formalities under full access.
		p.Covered = !req.RequiresUserInteraction
		if d.s.FullAccess && p.Covered {
			return nil, []string{p.allow(p.Input, nil)}
		}
		p.Suggestions = req.PermissionSuggestions
		ask.Input = req.Input
		ask.Kind = agentwire.PromptApproval
		ask.Title = "Allow " + req.ToolName + "?"
		ask.Detail = inputDetail(req.Input)
		ask.Options = []agentwire.PromptOption{{ID: optionAllow, Label: "Allow", Intent: agentwire.AllowOnce}}
		if len(p.Suggestions) > 0 {
			ask.Options = append(ask.Options, agentwire.PromptOption{
				ID: optionAllowForSession, Label: "Allow for this session", Intent: agentwire.AllowAlways,
			})
		}
		ask.Options = append(ask.Options, agentwire.PromptOption{
			ID: optionDeny, Label: "Deny", Intent: agentwire.RejectOnce,
		})
	}
	d.s.Prompts = slices.DeleteFunc(d.s.Prompts, func(o *prompt) bool { return o.RequestID == requestID })
	d.s.Prompts = append(d.s.Prompts, p)
	return []agentwire.Event{{Kind: agentwire.PromptOpened, RequestID: requestID, Prompt: ask}}, nil
}

// inputDetail renders a tool input for an approval: the command, the file,
// else the JSON itself.
func inputDetail(input json.RawMessage) string {
	const limit = 600
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(input, &fields)
	for _, key := range []string{"command", "file_path", "notebook_path"} {
		if s := strings.TrimSpace(rawString(fields[key])); s != "" {
			return s
		}
	}
	text := agentwire.Frame(input)
	if r := []rune(text); len(r) > limit {
		text = string(r[:limit]) + "…"
	}
	if text == "null" || text == "{}" {
		return ""
	}
	return text
}

// closePrompt withdraws a prompt the CLI cancelled; it wants no reply.
func (d *driver) closePrompt(requestID string) []agentwire.Event {
	if d.takePrompt(requestID) == nil {
		return nil
	}
	return []agentwire.Event{{Kind: agentwire.PromptClosed, RequestID: requestID}}
}

func (d *driver) takePrompt(requestID string) *prompt {
	i := slices.IndexFunc(d.s.Prompts, func(p *prompt) bool { return p.RequestID == requestID })
	if i < 0 {
		return nil
	}
	p := d.s.Prompts[i]
	d.s.Prompts = slices.Delete(d.s.Prompts, i, i+1)
	return p
}

func (d *driver) Answer(a agentwire.Answer) []string {
	i := slices.IndexFunc(d.s.Prompts, func(p *prompt) bool { return p.RequestID == a.RequestID })
	if i < 0 {
		return nil
	}
	reply := d.s.Prompts[i].reply(a)
	if reply == "" {
		// Not a choice of this prompt: it stays open for a real answer.
		return nil
	}
	d.s.Prompts = slices.Delete(d.s.Prompts, i, i+1)
	return []string{reply}
}

// reply is the control response for a; empty when a picks an option the
// prompt never offered.
func (p *prompt) reply(a agentwire.Answer) string {
	if a.Cancelled {
		return p.deny(p.dismissal())
	}
	switch p.Kind {
	case promptQuestion:
		return p.answers(a.Answers)
	case promptPlan:
		switch a.OptionID {
		case optionApprove:
			return p.allow(p.Input, nil)
		case optionReject:
			return p.deny("The user asked you to keep planning. Revise the plan and call ExitPlanMode again.")
		}
	default:
		switch a.OptionID {
		case optionAllow:
			if len(a.UpdatedInput) > 0 {
				return p.allow(a.UpdatedInput, nil)
			}
			return p.allow(p.Input, nil)
		case optionAllowForSession:
			return p.allow(p.Input, sessionPermissions(p.Suggestions))
		case optionDeny:
			return p.deny(deniedMessage)
		}
	}
	return ""
}

// sessionPermissions turns the CLI's suggestions into updates that last for
// the session only, whatever settings file each one named.
func sessionPermissions(suggestions []json.RawMessage) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(suggestions))
	for _, raw := range suggestions {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			continue
		}
		fields["destination"] = json.RawMessage(`"session"`)
		out = append(out, json.RawMessage(agentwire.Frame(fields)))
	}
	return out
}

// answers allows AskUserQuestion with the answers added to its input, keyed
// by question text. Questions left empty are omitted; with none answered the
// prompt counts as dismissed.
func (p *prompt) answers(given []agentwire.QuestionAnswer) string {
	answers := map[string]string{}
	for _, q := range p.Questions {
		i := slices.IndexFunc(given, func(a agentwire.QuestionAnswer) bool { return a.QuestionID == q.ID })
		if i < 0 {
			continue
		}
		parts := slices.Clone(given[i].OptionIDs)
		if text := strings.TrimSpace(given[i].Text); text != "" {
			parts = append(parts, text)
		}
		if len(parts) > 0 {
			answers[q.Text] = strings.Join(parts, ", ")
		}
	}
	if len(answers) == 0 {
		return p.deny(p.dismissal())
	}
	input := map[string]json.RawMessage{}
	if json.Unmarshal(p.Input, &input) != nil || input == nil {
		input = map[string]json.RawMessage{}
	}
	input["answers"] = json.RawMessage(agentwire.Frame(answers))
	return p.allow(json.RawMessage(agentwire.Frame(input)), nil)
}
