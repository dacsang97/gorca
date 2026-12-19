package codex

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

const (
	methodCommandApproval = "item/commandExecution/requestApproval"
	methodFileApproval    = "item/fileChange/requestApproval"
	methodUserInput       = "item/tool/requestUserInput"
)

// prompt is a server request waiting on the user.
type prompt struct {
	RequestID string
	// ID is the request's wire id, echoed in the reply.
	ID     json.RawMessage
	Method string
	// Offered are the decisions an approval takes.
	Offered []string
	// Questions are the question ids of a user-input request, in order.
	Questions []string
}

type decisionReply struct {
	Decision string `json:"decision"`
}

type answerList struct {
	Answers []string `json:"answers"`
}

type answersReply struct {
	Answers map[string]answerList `json:"answers"`
}

var approvalOptions = []agentwire.PromptOption{
	{ID: "accept", Label: "Allow", Intent: agentwire.AllowOnce},
	{ID: "acceptForSession", Label: "Allow for this session", Intent: agentwire.AllowAlways},
	{ID: "decline", Label: "Deny", Intent: agentwire.RejectOnce},
	// Cancel stops the turn.
	{ID: "cancel", Label: "Stop", Intent: agentwire.RejectOnce},
}

func (d *driver) serverRequest(method string, id json.RawMessage, p obj) ([]agentwire.Event, []string) {
	switch method {
	case methodCommandApproval, methodFileApproval:
		pr := &agentwire.Prompt{Kind: agentwire.PromptApproval, Options: offered(p.arr("availableDecisions"))}
		if method == methodCommandApproval {
			pr.Title, pr.ToolName, pr.Detail = "Run a command?", "shell", commandDetail(p)
		} else {
			pr.Title, pr.ToolName, pr.Detail = "Apply file changes?", "apply_patch", d.fileDetail(p)
		}
		held := &prompt{ID: id, Method: method}
		for _, o := range pr.Options {
			held.Offered = append(held.Offered, o.ID)
		}
		return d.open(held, pr), nil
	case methodUserInput:
		pr := &agentwire.Prompt{Kind: agentwire.PromptQuestion}
		held := &prompt{ID: id, Method: method}
		for _, raw := range p.arr("questions") {
			q := parse(raw)
			qid, text := q.str("id"), q.str("question")
			if text == "" {
				text = q.str("header")
			}
			if qid == "" || text == "" {
				continue
			}
			question := agentwire.Question{ID: qid, Header: q.str("header"), Text: text}
			for _, raw := range q.arr("options") {
				o := parse(raw)
				// The reply carries the label, so the label is the id.
				if label := o.str("label"); label != "" {
					question.Options = append(question.Options, agentwire.QuestionOption{
						ID: label, Label: label, Description: o.str("description"),
					})
				}
			}
			question.FreeText = q.flag("isOther") || len(question.Options) == 0
			pr.Questions = append(pr.Questions, question)
			held.Questions = append(held.Questions, qid)
		}
		if len(pr.Questions) == 0 {
			return nil, []string{result(id, answersReply{Answers: map[string]answerList{}})}
		}
		return d.open(held, pr), nil
	case "item/permissions/requestApproval":
		return nil, []string{result(id, struct {
			Permissions      struct{} `json:"permissions"`
			Scope            string   `json:"scope"`
			StrictAutoReview bool     `json:"strictAutoReview"`
		}{Scope: "turn", StrictAutoReview: true})}
	case "item/tool/call":
		return nil, []string{result(id, struct {
			ContentItems []string `json:"contentItems"`
			Success      bool     `json:"success"`
		}{ContentItems: []string{}})}
	case "applyPatchApproval", "execCommandApproval":
		return nil, []string{result(id, decisionReply{"abort"})}
	case "mcpServer/elicitation/request":
		return nil, []string{result(id, struct {
			Action  string `json:"action"`
			Content any    `json:"content"`
			Meta    any    `json:"_meta"`
		}{Action: "decline"})}
	case "account/chatgptAuthTokens/refresh":
		return nil, []string{refusal(id, -32001, "GOrca cannot refresh app-server auth tokens")}
	case "attestation/generate":
		return nil, []string{refusal(id, -32001, "GOrca cannot generate attestations")}
	}
	return nil, []string{refusal(id, -32000, "GOrca rejected unrecognized request "+method)}
}

// open holds the prompt under an id unique in the chat: wire ids restart
// with each process, the running turn's message id does not repeat.
func (d *driver) open(held *prompt, pr *agentwire.Prompt) []agentwire.Event {
	scope := d.s.ThreadID
	if d.s.Turn != nil {
		scope = d.s.Turn.MessageID
	}
	held.RequestID = scope + ":req:" + strings.Trim(string(held.ID), `"`)
	pr.RequestID = held.RequestID
	d.s.Prompts = append(d.s.Prompts, held)
	return []agentwire.Event{{Kind: agentwire.PromptOpened, RequestID: pr.RequestID, Prompt: pr}}
}

// offered lists the known decisions the request takes; all four when it
// names none (older servers).
func offered(available []json.RawMessage) []agentwire.PromptOption {
	var out []agentwire.PromptOption
	for _, raw := range available {
		var id string
		// Decisions with a payload (execpolicy amendments) are objects; we
		// cannot offer those.
		if json.Unmarshal(raw, &id) != nil {
			continue
		}
		if i := slices.IndexFunc(approvalOptions, func(o agentwire.PromptOption) bool { return o.ID == id }); i >= 0 {
			out = append(out, approvalOptions[i])
		}
	}
	if len(out) == 0 {
		return slices.Clone(approvalOptions)
	}
	return out
}

func commandDetail(p obj) string {
	if s := p.str("command"); s != "" {
		return s
	}
	var argv []string
	if json.Unmarshal(p["command"], &argv) == nil && len(argv) > 0 {
		return strings.Join(argv, " ")
	}
	return p.str("reason")
}

// fileDetail is the reason and the paths to change. The request seldom
// carries the changes; the open fileChange row it points at does.
func (d *driver) fileDetail(p obj) string {
	var lines []string
	if reason := p.str("reason"); reason != "" {
		lines = append(lines, reason)
	}
	if root := p.str("grantRoot"); root != "" {
		lines = append(lines, "Write access: "+root)
	}
	paths := 0
	for _, raw := range p.arr("changes") {
		if path := parse(raw).str("path"); path != "" {
			lines = append(lines, path)
			paths++
		}
	}
	if t := d.s.Turn; paths == 0 && t != nil {
		if it := t.Tools[p.str("itemId")]; it != nil {
			var input struct {
				Changes []struct{ Path string }
			}
			if json.Unmarshal(it.Tool.Input, &input) == nil {
				for _, c := range input.Changes {
					lines = append(lines, c.Path)
				}
			}
		}
	}
	return strings.Join(lines, "\n")
}

func (d *driver) Answer(a agentwire.Answer) []string {
	i := slices.IndexFunc(d.s.Prompts, func(p *prompt) bool { return p.RequestID == a.RequestID })
	if i < 0 {
		return nil
	}
	p := d.s.Prompts[i]
	var res any
	if p.Method == methodUserInput {
		answers := map[string]answerList{}
		if !a.Cancelled {
			for _, id := range p.Questions {
				answers[id] = answerList{Answers: []string{}}
			}
			for _, qa := range a.Answers {
				list, ok := answers[qa.QuestionID]
				if !ok {
					continue
				}
				list.Answers = append(list.Answers, qa.OptionIDs...)
				if text := strings.TrimSpace(qa.Text); text != "" {
					list.Answers = append(list.Answers, text)
				}
				answers[qa.QuestionID] = list
			}
		}
		res = answersReply{Answers: answers}
	} else {
		decision := a.OptionID
		if a.Cancelled {
			decision = "cancel"
		} else if !slices.Contains(p.Offered, decision) {
			// Not a decision this request takes; the prompt stays open.
			return nil
		}
		res = decisionReply{decision}
	}
	d.s.Prompts = slices.Delete(d.s.Prompts, i, i+1)
	return []string{result(p.ID, res)}
}

// resolved handles serverRequest/resolved: Codex stopped waiting on a
// request, so its prompt is withdrawn without a reply.
func (d *driver) resolved(p obj) []agentwire.Event {
	id := p.raw("requestId")
	i := slices.IndexFunc(d.s.Prompts, func(pr *prompt) bool { return string(pr.ID) == string(id) })
	if id == nil || i < 0 {
		return nil
	}
	closed := agentwire.Event{Kind: agentwire.PromptClosed, RequestID: d.s.Prompts[i].RequestID}
	d.s.Prompts = slices.Delete(d.s.Prompts, i, i+1)
	return []agentwire.Event{closed}
}

// closePrompts withdraws every open prompt. No reply is written: at turn end
// and at exit Codex no longer waits on them.
func (d *driver) closePrompts(events []agentwire.Event) []agentwire.Event {
	for _, p := range d.s.Prompts {
		events = append(events, agentwire.Event{Kind: agentwire.PromptClosed, RequestID: p.RequestID})
	}
	d.s.Prompts = nil
	return events
}
