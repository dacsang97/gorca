package orcadserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// ---------- Chat rows and their Orca journal wire form ----------

// Row kinds of a chat's timeline.
const (
	rowUser      = "user"
	rowAssistant = "assistant"
	rowReasoning = "reasoning"
	rowTool      = "tool"
	rowDiff      = "diff"
	rowPlan      = "plan"
	rowNotice    = "notice"
	rowApproval  = "approval"
	rowQuestion  = "question"
	rowTurn      = "turn"
	// rowSwitch is the divider where the chat changed agents.
	rowSwitch = "switch"
	// rowAutomationResult is a passive note of a bot automation run in its Home Chat.
	rowAutomationResult = "automation-result"
	// rowBotRequest is Orca's status card in the sending chat for an outgoing bot question/handoff.
	rowBotRequest = "bot-request"
	// rowBotCreateOffer is Orca's status card when a bot proposes creating a new bot (`gorca bot create --offer`).
	rowBotCreateOffer = "bot-create-offer"
)

type agentPlanEntry struct {
	Text   string `json:"text"`
	Status string `json:"status"`
}

type agentPromptOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Intent      string `json:"intent,omitempty"`
}

type agentPromptQuestion struct {
	ID        string              `json:"id"`
	Header    string              `json:"header,omitempty"`
	Text      string              `json:"text"`
	Options   []agentPromptOption `json:"options,omitempty"`
	Multi     bool                `json:"multi,omitempty"`
	FreeText  bool                `json:"freeText,omitempty"`
	Multiline bool                `json:"multiline,omitempty"`
	Initial   string              `json:"initial,omitempty"`
}

// agentRenderItem is one stored row of a chat. Kind says which fields it uses.
type agentRenderItem struct {
	BotReply bool `json:"botReply,omitempty"`
	// SendReceipt is the admission record of a message sent by `agent.send`.
	SendReceipt *agentChatAdmission `json:"sendReceipt,omitempty"`

	ID     string `json:"id"`
	TurnID string `json:"turnId,omitempty"`
	// ProviderTurnID is the provider's id of a turn row's turn, where the provider names it, in
	// the provider conversation ProviderThreadID.
	ProviderTurnID   string `json:"providerTurnId,omitempty"`
	ProviderThreadID string `json:"providerThreadId,omitempty"`
	Kind             string `json:"kind"`
	ParentID         string `json:"parentId,omitempty"`
	Title            string `json:"title,omitempty"`
	Text             string `json:"text,omitempty"`
	// Streaming marks a reply or reasoning row that may still gain text.
	Streaming bool     `json:"streaming,omitempty"`
	Tone      string   `json:"tone,omitempty"`
	Images    []string `json:"images,omitempty"`
	// Origin names a user row Orca sent itself ("bot-created": a new bot's kickoff), which
	// clients show as a notice instead of the owner's words.
	Origin        string                     `json:"origin,omitempty"`
	AutomationRun *orcarpc.ChatAutomationRun `json:"automationRun,omitempty"`
	RunNotStarted *orcarpc.ChatRunNotStarted `json:"runNotStarted,omitempty"`
	TookOver      *botTakeOverNotice         `json:"tookOver,omitempty"`
	From          *orcarpc.ChatMessageSource `json:"from,omitempty"`

	ToolName   string `json:"toolName,omitempty"`
	ToolStatus string `json:"toolStatus,omitempty"`
	ToolInput  string `json:"toolInput,omitempty"`
	ToolOutput string `json:"toolOutput,omitempty"`
	ExitCode   *int   `json:"exitCode,omitempty"`

	Path  string `json:"path,omitempty"`
	Patch string `json:"patch,omitempty"`

	Plan []agentPlanEntry `json:"plan,omitempty"`

	// Switch is set on a rowSwitch divider.
	Switch *agentHarnessSwitch `json:"harnessSwitch,omitempty"`

	// AutomationResult is set on a rowAutomationResult passive note.
	AutomationResult *automationResultNote `json:"automationResult,omitempty"`
	// BotRequest is set on a rowBotRequest outgoing bot request card.
	BotRequest *orcarpc.ChatBotRequest `json:"botRequest,omitempty"`
	// BotCreateOffer is set on a rowBotCreateOffer status card (`gorca bot create --offer`).
	BotCreateOffer *orcarpc.ChatBotCreateOffer `json:"botCreateOffer,omitempty"`

	RequestID string                   `json:"requestId,omitempty"`
	Revision  int                      `json:"revision,omitempty"`
	Detail    string                   `json:"detail,omitempty"`
	Choices   []agentPromptOption      `json:"choices,omitempty"`
	Asks      []agentPromptQuestion    `json:"asks,omitempty"`
	Answers   []orcarpc.QuestionAnswer `json:"answers,omitempty"`
	// Resolution is empty while a prompt is open, "cancelled", or the answer:
	// the chosen option of an approval, the packed answer of a question.
	Resolution string `json:"resolution,omitempty"`

	// Outcome, StartedAt and CompletedAt describe a turn row; CompletedAt
	// also dates the end of a reply or reasoning row.
	Outcome     string `json:"outcome,omitempty"`
	StartedAt   int64  `json:"startedAt,omitempty"`
	CompletedAt int64  `json:"completedAt,omitempty"`
	ObservedAt  int64  `json:"observedAt,omitempty"`
}

const (
	// toolOutputStoreLimit bounds the tool output a chat keeps per call.
	toolOutputStoreLimit = 256 << 10
	// toolOutputHeadLimit bounds the output a row carries on the wire; a
	// reader asks `agentSession.item` for the rest.
	toolOutputHeadLimit = 16 << 10
)

// clipUTF8 cuts s to at most limit bytes without splitting a character.
func clipUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// journalBoundedPayload builds an Orca AgentJournalBoundedPayload wire form
// of text, whose head carries at most headLimit bytes.
func journalBoundedPayload(text string, headLimit int) map[string]any {
	digest := sha256.Sum256([]byte(text))
	head := clipUTF8(text, headLimit)
	return map[string]any{
		"head":       head,
		"byteLength": len(text),
		"digest":     hex.EncodeToString(digest[:]),
		"truncated":  len(head) < len(text),
	}
}

// journalToolInputValue parses a stored tool input JSON document; unparsable or
// absent inputs render as an empty call, never a malformed row.
func journalToolInputValue(raw string) any {
	var value any
	if json.Unmarshal([]byte(raw), &value) == nil && value != nil {
		return value
	}
	return map[string]any{}
}

// journalPromptResolution maps a stored approval/question answer onto an Orca
// resolution wire form: pending while the prompt is still open, cancelled when
// the turn ended without an answer, resolved with the answer otherwise.
func journalPromptResolution(rec *persistedAgentSession, it *agentRenderItem) map[string]any {
	if pp := rec.PendingPrompts[it.ID]; pp != nil && !pp.Resolved {
		return map[string]any{"state": "pending", "selectedOptionId": nil, "resolvedBy": nil, "resolvedAt": nil}
	}
	switch answer := it.Resolution; answer {
	case "", "cancelled":
		return map[string]any{"state": "cancelled", "selectedOptionId": nil, "resolvedBy": nil, "resolvedAt": nil}
	default:
		out := map[string]any{"state": "resolved", "selectedOptionId": answer, "resolvedBy": nil, "resolvedAt": firstNonzero(it.CompletedAt, rec.UpdatedAt)}
		if len(it.Answers) > 0 {
			out["answers"] = it.Answers
		}
		return out
	}
}

func firstNonzero(values ...int64) int64 {
	for _, v := range values {
		if v != 0 {
			return v
		}
	}
	return 0
}

func journalPromptOptionsWire(options []agentPromptOption) []any {
	out := make([]any, 0, len(options))
	for _, o := range options {
		entry := map[string]any{"id": o.ID, "label": o.Label}
		if o.Description != "" {
			entry["description"] = o.Description
		}
		if o.Intent != "" {
			entry["intent"] = o.Intent
		}
		out = append(out, entry)
	}
	return out
}

// journalQuestionsWire builds Orca AgentJournalQuestion wire forms, so a
// paired client renders structured questions.
func journalQuestionsWire(asks []agentPromptQuestion) []any {
	out := make([]any, 0, len(asks))
	for _, q := range asks {
		entry := map[string]any{
			"id":          q.ID,
			"question":    q.Text,
			"multiSelect": q.Multi,
			"options":     journalPromptOptionsWire(q.Options),
		}
		if q.Header != "" {
			entry["header"] = q.Header
		}
		if q.FreeText || len(q.Options) == 0 {
			entry["freeTextQuestionId"] = q.ID
			input := map[string]any{"allowEmpty": true}
			if q.Multiline {
				input["multiline"] = true
			}
			if q.Initial != "" {
				input["initialValue"] = q.Initial
			}
			entry["freeTextInput"] = input
		}
		out = append(out, entry)
	}
	return out
}

// planDocument writes a plan as the checklist Orca's plan rows carry.
func planDocument(plan []agentPlanEntry) string {
	var b strings.Builder
	for _, entry := range plan {
		switch entry.Status {
		case "completed":
			b.WriteString("- [x] ")
		case "in_progress":
			b.WriteString("- [~] ")
		default:
			b.WriteString("- [ ] ")
		}
		b.WriteString(entry.Text)
		b.WriteByte('\n')
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func journalTextBlocks(text string) []any {
	return []any{map[string]any{"type": "text", "text": text}}
}

// wireAgentMailSource upgrades structured or legacy `[Orca: mail for you...]` user rows into
// Orca's exact `AgentMessageSource` wire schema (with `party`, nullable `dispatchId`, UTF-16
// `content` ranges, and live bot names/avatars from memory without taking extra locks).
func wireAgentMailSource(rec *persistedAgentSession, text string, from *orcarpc.ChatMessageSource) *orcarpc.ChatMessageSource {
	if from == nil && !orcarpc.IsAgentMailText(text) {
		return nil
	}
	src := orcarpc.AttachAgentMailContentRanges(from, text)
	if src == nil {
		return nil
	}
	if rec != nil {
		if src.Orchestration != nil && src.Orchestration.Mailbox == "" && rec.SessionID != "" {
			orch := *src.Orchestration
			orch.Mailbox = sessionMailbox(rec.SessionID)
			src.Orchestration = &orch
		}
		if m := rec.manager; m != nil {
			botsByID := m.cachedBotSenders()
			enriched := make([]orcarpc.ChatMessageSender, len(src.Senders))
			copy(enriched, src.Senders)
			nameByAddr := make(map[string]string, len(enriched))
			for i := range enriched {
				s := enriched[i].Normalize()
				addr := s.EffectiveAddress()
				if strings.HasPrefix(addr, botMailboxPrefix) {
					sid := strings.TrimPrefix(addr, botMailboxPrefix)
					if senderRec := m.sessions[sid]; senderRec != nil {
						if s.Agent == "" {
							s.Agent = senderRec.Agent
						}
						if senderRec.Bot != nil && senderRec.Bot.BotID != "" {
							s.Bot = true
							if s.BotID == "" {
								s.BotID = senderRec.Bot.BotID
							}
						} else if (s.Name == "" || s.Name == addr) && senderRec.Title != "" {
							s.Name = senderRec.Title
						}
					}
				}
				if s.BotID != "" {
					if snap, ok := botsByID[s.BotID]; ok {
						s.Bot = true
						if s.Name == "" || s.Name == addr || s.Name == s.BotID || s.Name == "Bot" {
							s.Name = snap.Name
						}
						if s.Agent == "" {
							s.Agent = snap.Agent
						}
						if s.BotAvatar == "" {
							s.BotAvatar = snap.Avatar
						}
						if s.BotColor == "" {
							s.BotColor = snap.Color
						}
						if s.BotOutfit == "" {
							s.BotOutfit = snap.Outfit
						}
					}
				}
				if s.Name == "" {
					s.Name = addr
				}
				enriched[i] = s.Normalize()
				if addr != "" && s.Name != "" {
					nameByAddr[addr] = s.Name
				}
			}
			src.Senders = enriched
			if src.Orchestration != nil && len(nameByAddr) > 0 {
				orch := *src.Orchestration
				envs := make([]orcarpc.ChatMailEnvelope, len(orch.Messages))
				copy(envs, orch.Messages)
				for i := range envs {
					if (envs[i].FromName == "" || envs[i].FromName == envs[i].From) && nameByAddr[envs[i].From] != "" {
						envs[i].FromName = nameByAddr[envs[i].From]
					}
				}
				orch.Messages = envs
				src.Orchestration = &orch
			}
		}
	}
	return src
}

// journalWireBody maps one row onto an Orca AgentJournalItemBody wire form.
// whole lifts the head limit of a tool call's output.
func journalWireBody(rec *persistedAgentSession, it *agentRenderItem, whole bool) map[string]any {
	switch it.Kind {
	case rowRunNotStarted:
		return runNotStartedBody(it)
	case rowUser:
		text := visibleChatText(rec, it)
		blocks := journalTextBlocks(text)
		for _, path := range it.Images {
			blocks = append(blocks, map[string]any{"type": "image-ref", "path": path})
		}
		body := map[string]any{"kind": "message", "role": "user", "blocks": blocks}
		if it.Origin != "" {
			body["origin"] = it.Origin
		}
		if it.AutomationRun != nil {
			body["automationRun"] = it.AutomationRun
		}
		if it.TookOver != nil {
			body["tookOver"] = it.TookOver
		}
		if it.Origin == "" {
			if src := wireAgentMailSource(rec, text, it.From); src != nil {
				body["from"] = src
			}
		} else if it.From != nil {
			body["from"] = it.From
		}
		return body
	case rowAssistant, rowReasoning:
		text := visibleChatText(rec, it)
		if rec.Bot != nil && it.Kind == rowAssistant && text == "" && len(it.Images) == 0 {
			return nil
		}
		blocks := journalTextBlocks(text)
		for _, path := range it.Images {
			blocks = append(blocks, map[string]any{"type": "image-ref", "path": path})
		}
		body := map[string]any{"kind": "message", "role": it.Kind, "blocks": blocks}
		if it.BotReply {
			body["botReply"] = true
		}
		if it.Streaming {
			body["state"] = "running"
		} else {
			body["state"] = "completed"
			body["completedAt"] = firstNonzero(it.CompletedAt, it.ObservedAt, rec.UpdatedAt, 1)
		}
		return body
	case rowTool:
		state := it.ToolStatus
		if state != "running" && state != "failed" {
			state = "completed"
		}
		body := map[string]any{
			"kind":   "tool-call",
			"name":   firstNonempty(it.ToolName, "tool"),
			"input":  journalToolInputValue(it.ToolInput),
			"callId": it.ID,
			"state":  state,
		}
		output := it.ToolOutput
		if full, kept := rec.DetailByItemID[it.ID]; kept && len(full) > len(output) {
			// Rows of older builds kept the whole output beside a short preview.
			output = full
		}
		if output != "" {
			limit := toolOutputHeadLimit
			if whole {
				limit = len(output)
			}
			body["output"] = journalBoundedPayload(output, limit)
		}
		if it.ExitCode != nil {
			body["exitCode"] = *it.ExitCode
		}
		return body
	case rowDiff:
		limit := toolOutputHeadLimit
		if whole {
			limit = len(it.Patch)
		}
		return map[string]any{"kind": "diff", "path": it.Path, "patch": journalBoundedPayload(it.Patch, limit)}
	case rowPlan:
		return map[string]any{"kind": "status", "text": planDocument(it.Plan), "presentation": "plan-document"}
	case rowSwitch:
		body := map[string]any{"kind": "status", "text": it.Text, "presentation": "harness-switched"}
		if it.Switch != nil {
			body["harnessSwitch"] = it.Switch
		}
		return body
	case rowAutomationResult:
		text := it.Text
		if text == "" && it.AutomationResult != nil {
			text = automationResultNoteText(it.AutomationResult)
		}
		body := map[string]any{"kind": "status", "text": text, "presentation": automationResultNotePresentation}
		if it.AutomationResult != nil {
			body["automationResult"] = it.AutomationResult
		}
		return body
	case rowBotRequest:
		text := it.Text
		if text == "" && it.BotRequest != nil {
			head := "Handed to "
			if it.BotRequest.Refusal != "" {
				head = "Not sent to "
			} else if it.BotRequest.Purpose == "question" {
				head = "Asked "
			}
			text = head + it.BotRequest.ToBotName
			if it.BotRequest.Subject != "" {
				text += " · " + it.BotRequest.Subject
			}
		}
		body := map[string]any{"kind": "status", "text": text, "presentation": "bot-request"}
		if it.BotRequest != nil {
			body["botRequest"] = it.BotRequest
		}
		return body
	case rowBotCreateOffer:
		text := it.Text
		if text == "" && it.BotCreateOffer != nil {
			text = botCreateOfferWireText(it.BotCreateOffer, "")
		}
		if it.BotCreateOffer != nil && it.BotCreateOffer.Proposal.Destination != nil {
			return remoteBotOfferBody(it.BotCreateOffer, text)
		}
		body := map[string]any{"kind": "status", "text": text, "presentation": "bot-create-offer"}
		if it.BotCreateOffer != nil {
			if it.BotCreateOffer.Proposal.Agent != "" {
				body["botCreateOfferWithAgent"] = it.BotCreateOffer
			} else {
				body["botCreateOffer"] = it.BotCreateOffer
			}
		}
		return body
	case rowApproval:
		body := map[string]any{
			"kind":       "approval",
			"title":      it.Title,
			"detail":     nil,
			"options":    journalPromptOptionsWire(it.Choices),
			"resolution": journalPromptResolution(rec, it),
		}
		if it.Detail != "" {
			body["detail"] = it.Detail
		}
		if it.ToolName != "" {
			body["toolName"] = it.ToolName
		}
		return body
	case rowQuestion:
		return map[string]any{
			"kind":       "question",
			"question":   it.Title,
			"options":    []any{},
			"questions":  journalQuestionsWire(it.Asks),
			"resolution": journalPromptResolution(rec, it),
		}
	case rowTurn:
		body := map[string]any{"kind": "turn", "turnId": it.ID, "state": "running"}
		if it.StartedAt > 0 {
			body["startedAt"] = it.StartedAt
		}
		if it.Outcome != "" {
			body["state"] = "completed"
			if it.Outcome == "cancellation" {
				body["state"] = "interrupted"
			}
			body["outcome"] = it.Outcome
			if it.CompletedAt > 0 {
				body["completedAt"] = it.CompletedAt
				if it.StartedAt > 0 && it.CompletedAt >= it.StartedAt {
					body["durationMs"] = it.CompletedAt - it.StartedAt
				}
			}
		}
		return body
	default:
		body := map[string]any{"kind": "status", "text": strings.TrimSpace(firstNonempty(it.Text, it.Title))}
		if it.Tone != "" && it.Tone != "info" {
			body["tone"] = it.Tone
		}
		return body
	}
}

// journalWireItem builds an Orca AgentJournalRenderItem wire form; `sequence`
// is the row's stable 1-based position in the session's item list.
func journalWireItem(rec *persistedAgentSession, it *agentRenderItem, sequence int, whole bool) map[string]any {
	body := journalWireBody(rec, it, whole)
	if body == nil {
		if !quietBotNeedsNotice(rec, sequence-1) {
			return nil
		}
		body = map[string]any{"kind": "status", "text": "Nothing to report"}
	}
	item := map[string]any{
		"itemId":     it.ID,
		"revision":   it.Revision,
		"observedAt": firstNonzero(it.ObservedAt, rec.UpdatedAt),
		"sequence":   sequence,
		"body":       body,
	}
	if it.TurnID != "" && it.Kind != rowTurn {
		item["turnScope"] = map[string]any{"kind": "turn", "turnItemId": it.TurnID}
	}
	if it.ParentID != "" {
		item["parentItemId"] = it.ParentID
	}
	if output, ok := body["output"].(map[string]any); ok && output["truncated"] == true {
		item["shortened"] = true
	}
	if patch, ok := body["patch"].(map[string]any); ok && patch["truncated"] == true {
		item["shortened"] = true
	}
	return item
}

// sessionWorking says whether the chat's agent is busy: a turn runs, or a
// queued message is on its way to start one.
func sessionWorking(rec *persistedAgentSession) bool {
	return rec.Status == "running" || rec.AwaitingTurnEnd || rec.queuedDispatches > 0
}

// turnPermissionMode is the bot mode the running turn runs in now; empty between turns and for
// a chat that is not a bot's.
func turnPermissionMode(rec *persistedAgentSession) string {
	if rec.Bot == nil || rec.Status != "running" && !rec.AwaitingTurnEnd {
		return ""
	}
	return rec.Bot.TurnPermissionMode
}

// journalQueuedMessagesWire lists the messages waiting for the running turn
// to end, as Orca AgentSessionQueuedMessage wire forms.
func journalQueuedMessagesWire(rec *persistedAgentSession) []any {
	out := make([]any, 0, len(rec.QueuedMessages))
	for i, q := range rec.QueuedMessages {
		text := visibleBotPrompt(rec.Bot, q.MessageID, q.Text)
		if q.TookOver != nil {
			text = firstNonempty(q.TookOver.Goal, "Took over "+q.TookOver.Workspace)
		}
		blocks := journalTextBlocks(text)
		for _, path := range q.Paths {
			blocks = append(blocks, map[string]any{"type": "image-ref", "path": path})
		}
		body := map[string]any{"kind": "message", "role": "user", "blocks": blocks}
		if q.CardAnswer {
			body["origin"] = "card-answer"
		} else if q.Kickoff {
			body["origin"] = botCreatedOrigin
		} else if q.AutomationRun != nil {
			body["origin"], body["automationRun"] = "automation-run", q.AutomationRun
		} else if q.TookOver != nil {
			body["origin"], body["tookOver"] = "took-over", q.TookOver
		} else if src := wireAgentMailSource(rec, text, q.From); src != nil {
			body["from"] = src
		}
		out = append(out, map[string]any{
			"messageId": q.MessageID,
			"position":  i + 1,
			"state":     "waiting",
			"body":      body,
		})
	}
	return out
}

// wireActionablePromptIDsLocked: the approvals and questions the live agent can still be answered
// on. An ended agent cannot receive an answer.
func wireActionablePromptIDsLocked(rec *persistedAgentSession) []string {
	ids := []string{}
	if !rec.AwaitingTurnEnd {
		return ids
	}
	for id, p := range rec.PendingPrompts {
		if p != nil && !p.Resolved {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// latestTurnWire is the page's view of the newest turn row, if any.
func latestTurnWire(rec *persistedAgentSession) any {
	for i := len(rec.Items) - 1; i >= 0; i-- {
		if it := rec.Items[i]; it.Kind == rowTurn {
			return map[string]any{
				"itemId":     it.ID,
				"observedAt": firstNonzero(it.ObservedAt, rec.UpdatedAt),
				"turn":       journalWireBody(rec, it, false),
			}
		}
	}
	return nil
}

// agentSessionHistoryPageLocked answers an Orca AgentSessionHistoryPage over a
// window of the session items. Item sequences are their stable 1-based
// positions, so `before` windows page without gaps and an unset limit carries
// the default read window, exactly like the Orca journal contract.
func agentSessionHistoryPageLocked(rec *persistedAgentSession, direction string, cursor *journalCursor, limit int) map[string]any {
	total := len(rec.Items)
	if limit <= 0 {
		limit = journalHistoryDefaultLimit
	}
	limit = min(limit, journalHistoryMaxLimit)
	var start, end int
	hasOlder, hasNewer := false, false
	switch direction {
	case "before":
		bound := total
		if cursor != nil {
			bound = min(max(cursor.Sequence-1, 0), total)
		}
		start = max(bound-limit, 0)
		end = bound
		hasOlder = start > 0
		hasNewer = cursor != nil && end < total
	case "after":
		bound := 0
		if cursor != nil {
			bound = min(max(cursor.Sequence, 0), total)
		}
		start = bound
		end = min(start+limit, total)
		hasOlder = start > 0
		hasNewer = end < total
	default:
		direction = "tail"
		start = max(total-limit, 0)
		end = total
		hasOlder = start > 0
	}
	items := make([]any, 0, end-start)
	removed := []string{}
	for i := start; i < end; i++ {
		if item := journalWireItem(rec, rec.Items[i], i+1, false); item != nil {
			items = append(items, item)
		} else {
			removed = append(removed, rec.Items[i].ID)
		}
	}
	// Cursors span the source window, even if every row in it was quiet.
	var oldest, newest any
	if end > start {
		oldest = journalCursor{Epoch: rec.Epoch, Sequence: start + 1}
		newest = journalCursor{Epoch: rec.Epoch, Sequence: end}
	}
	// An empty page keeps the request cursor; otherwise the next same-direction
	// request continues from the oldest returned row.
	nextCursor := journalCursor{Epoch: rec.Epoch, Sequence: start + 1}
	if end == start && cursor != nil {
		nextCursor = *cursor
	}
	page := map[string]any{
		"sessionId":      rec.SessionID,
		"epoch":          rec.Epoch,
		"fence":          rec.Fence,
		"agent":          rec.Agent,
		"stagedTarget":   stagedTargetWire(rec),
		"direction":      direction,
		"items":          items,
		"removedItemIds": removed,
		"submissions":    []any{},
		"window": map[string]any{
			"oldest":     oldest,
			"newest":     newest,
			"nextCursor": nextCursor,
		},
		"liveCursor":          journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence},
		"hasOlder":            hasOlder,
		"hasNewer":            hasNewer,
		"queuedMessages":      journalQueuedMessagesWire(rec),
		"latestTurn":          latestTurnWire(rec),
		"actionablePromptIds": wireActionablePromptIDsLocked(rec),
		"working":             sessionWorking(rec),
		"contextUsage":        contextUsageWire(rec),
	}
	if rec.ProviderSessionID != "" {
		page["providerSessionId"] = rec.ProviderSessionID
	}
	if mode := turnPermissionMode(rec); mode != "" {
		page["turnPermissionMode"] = mode
	}
	return page
}

// snapshotEventLocked is the frame that opens an `agentSession.subscribe`
// stream: the chat-open window of the journal. Older rows page in through
// `agentSession.history`.
func (m *agentSessionManager) snapshotEventLocked(rec *persistedAgentSession) map[string]any {
	rec.manager = m
	page := agentSessionHistoryPageLocked(rec, "tail", nil, journalHistoryInitialLimit)
	return map[string]any{
		"type":           "snapshot",
		"sessionId":      rec.SessionID,
		"fence":          rec.Fence,
		"page":           page,
		"queuedMessages": page["queuedMessages"],
		"hostNow":        time.Now().UnixMilli(),
	}
}

// storedItemsLocked copies the chat's rows for the CLI surfaces that print them.
func storedItemsLocked(rec *persistedAgentSession) []*agentRenderItem {
	items := make([]*agentRenderItem, 0, len(rec.Items))
	for _, it := range rec.Items {
		cp := *it
		cp.Text = visibleChatText(rec, it)
		if rec.Bot != nil && it.Kind == rowAssistant && cp.Text == "" && len(cp.Images) == 0 {
			continue
		}
		items = append(items, &cp)
	}
	return items
}

// ---------- Live publication: batches of whole row states ----------

// sessionStreamSub is one `agentSession.subscribe` stream. Its frames are
// queued under the manager's lock and written by its own goroutine, so they
// reach the reader in the order they were built and a slow reader holds up
// no other.
type sessionStreamSub struct {
	reqID     string
	sessionID string
	out       chan []byte
	// lagging says the queue overflowed and frames were dropped; the stream
	// resumes with a reset frame carrying the whole window.
	lagging bool
	// closed says the stream ended and its queue takes no more frames.
	closed bool
	// catchUp is the pending retry of a lagging stream's reset.
	catchUp *time.Timer
	// appends is set for a reader that asked for text appends.
	appends *orcarpc.TextAppendBases
	epoch   string
}

// streamQueueDepth is how many frames a reader may fall behind before the
// stream drops them and resets.
const streamQueueDepth = 256

// newSessionStreamSub starts a stream that writes its frames with send.
func newSessionStreamSub(send func([]byte) error, reqID, sessionID string, textAppend bool) *sessionStreamSub {
	sub := &sessionStreamSub{reqID: reqID, sessionID: sessionID, out: make(chan []byte, streamQueueDepth)}
	if textAppend {
		sub.appends = &orcarpc.TextAppendBases{}
	}
	go func() {
		for payload := range sub.out {
			if send(payload) != nil {
				// The connection is going away; its close removes the stream.
				for range sub.out {
				}
				return
			}
		}
	}()
	return sub
}

// enqueue queues a frame for the reader. It reports false when the reader is
// too far behind to take it.
func (sub *sessionStreamSub) enqueue(payload []byte) bool {
	if sub.closed {
		return false
	}
	select {
	case sub.out <- payload:
		return true
	default:
		sub.lagging = true
		return false
	}
}

// catchUpInterval is how often a stream that fell behind is offered its reset.
const catchUpInterval = 250 * time.Millisecond

// catchUpSoonLocked retries the reset of a lagging stream once its queue
// has had time to drain. Without it a chat that publishes nothing more
// would leave the reader on the state before the gap.
func (m *agentSessionManager) catchUpSoonLocked(sub *sessionStreamSub) {
	if sub.catchUp != nil || sub.closed || !sub.lagging || m.closed {
		return
	}
	sub.catchUp = time.AfterFunc(catchUpInterval, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		sub.catchUp = nil
		if sub.closed || !sub.lagging {
			return
		}
		if rec := m.sessions[sub.sessionID]; rec != nil {
			m.resetStreamLocked(sub, rec, "journal_gap")
		}
	})
}

// removeStreamsLocked ends the connection's streams of a chat: the one
// opened by request reqID, all of that chat's when reqID is empty, or all
// of the connection's when sessionID is empty too.
func (m *agentSessionManager) removeStreamsLocked(conn *paired.Connection, sessionID, reqID string) {
	kept := m.sessionSubs[conn][:0]
	for _, sub := range m.sessionSubs[conn] {
		if (sessionID == "" || sub.sessionID == sessionID) && (reqID == "" || sub.reqID == reqID) {
			sub.closed = true
			if sub.catchUp != nil {
				sub.catchUp.Stop()
			}
			close(sub.out)
			continue
		}
		kept = append(kept, sub)
	}
	if len(kept) == 0 {
		delete(m.sessionSubs, conn)
		return
	}
	m.sessionSubs[conn] = kept
}

// batchInterval is how long changed rows wait for more changes before they
// are published together; streaming text would otherwise cost a frame per token.
const batchInterval = 40 * time.Millisecond

// sessionBatch is the rows of a chat changed since its last published batch.
type sessionBatch struct {
	dirty          map[string]struct{}
	order          []string
	timer          *time.Timer
	queueChanged   bool
	optionsChanged bool
}

// markDirtyLocked notes that the row changed and must reach subscribers.
func (m *agentSessionManager) markDirtyLocked(sessionID, itemID string) {
	b := m.batches[sessionID]
	if b == nil {
		b = &sessionBatch{dirty: make(map[string]struct{})}
		m.batches[sessionID] = b
	}
	if _, seen := b.dirty[itemID]; !seen {
		b.dirty[itemID] = struct{}{}
		b.order = append(b.order, itemID)
	}
}

// markQueueDirtyLocked notes that the chat's waiting messages changed.
func (m *agentSessionManager) markQueueDirtyLocked(sessionID string) {
	b := m.batches[sessionID]
	if b == nil {
		b = &sessionBatch{dirty: make(map[string]struct{})}
		m.batches[sessionID] = b
	}
	b.queueChanged = true
}

// markStateDirtyLocked notes that what every frame says of the chat itself
// changed: its agent or its staged switch.
func (m *agentSessionManager) markStateDirtyLocked(sessionID string) {
	if m.batches[sessionID] == nil {
		m.batches[sessionID] = &sessionBatch{dirty: make(map[string]struct{})}
	}
}

// markOptionsDirtyLocked notes that the chat's model, effort, fastMode, or permission options changed.
func (m *agentSessionManager) markOptionsDirtyLocked(sessionID string) {
	b := m.batches[sessionID]
	if b == nil {
		b = &sessionBatch{dirty: make(map[string]struct{})}
		m.batches[sessionID] = b
	}
	b.optionsChanged = true
}

// publishSoonLocked publishes the chat's changed rows within batchInterval.
func (m *agentSessionManager) publishSoonLocked(sessionID string) {
	b := m.batches[sessionID]
	if b == nil || b.timer != nil || m.closed {
		return
	}
	b.timer = time.AfterFunc(batchInterval, func() { m.publishNow(sessionID) })
}

func (m *agentSessionManager) publishNow(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishLocked(sessionID)
}

// publishLocked queues the chat's changed rows for its subscribers as one
// batch of whole row states, so a reader that missed a frame converges on
// the next.
func (m *agentSessionManager) publishLocked(sessionID string) {
	b := m.batches[sessionID]
	rec := m.sessions[sessionID]
	if b == nil {
		return
	}
	if b.timer != nil {
		b.timer.Stop()
	}
	delete(m.batches, sessionID)
	if rec == nil || !m.hasStreamsLocked(sessionID) {
		return
	}
	rec.manager = m
	position := make(map[string]int, len(b.order))
	for i, it := range rec.Items {
		if _, changed := b.dirty[it.ID]; changed {
			position[it.ID] = i
		}
	}
	items := make([]map[string]any, 0, len(b.order))
	removed := []string{}
	var endedTurns []string
	for _, id := range b.order {
		i, ok := position[id]
		if !ok {
			continue
		}
		it := rec.Items[i]
		if item := journalWireItem(rec, it, i+1, false); item != nil {
			items = append(items, item)
		} else {
			removed = append(removed, id)
		}
		if it.Kind == rowTurn && it.Outcome != "" {
			endedTurns = append(endedTurns, it.ID)
		}
	}
	frame := map[string]any{
		"type":         "batch",
		"sessionId":    sessionID,
		"fence":        rec.Fence,
		"agent":        rec.Agent,
		"stagedTarget": stagedTargetWire(rec),
		"working":      sessionWorking(rec),
		"contextUsage": contextUsageWire(rec),
		"hostNow":      time.Now().UnixMilli(),
	}
	if rec.ProviderSessionID != "" {
		frame["providerSessionId"] = rec.ProviderSessionID
	}
	if mode := turnPermissionMode(rec); mode != "" {
		frame["turnPermissionMode"] = mode
	}
	if b.queueChanged {
		frame["queuedMessages"] = journalQueuedMessagesWire(rec)
	}
	if b.optionsChanged {
		frame["optionsChanged"] = true
	}
	cursor := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
	for _, subs := range m.sessionSubs {
		for _, sub := range subs {
			if sub.sessionID != sessionID {
				continue
			}
			if sub.lagging {
				m.resetStreamLocked(sub, rec, "journal_gap")
				continue
			}
			if sub.appends != nil {
				for _, id := range removed {
					sub.appends.Remove(id)
				}
			}
			frame["batch"] = map[string]any{
				"cursor":         cursor,
				"items":          sub.batchItems(rec.Epoch, items, endedTurns),
				"removedItemIds": removed,
				"submissions":    []any{},
			}
			if !sub.enqueue(m.streamEnvelope(sub.reqID, frame)) {
				m.catchUpSoonLocked(sub)
			}
		}
	}
}

func (m *agentSessionManager) hasStreamsLocked(sessionID string) bool {
	for _, subs := range m.sessionSubs {
		for _, sub := range subs {
			if sub.sessionID == sessionID {
				return true
			}
		}
	}
	return false
}

// resetStreamLocked replaces what the stream's reader holds with the chat's
// current window.
func (m *agentSessionManager) resetStreamLocked(sub *sessionStreamSub, rec *persistedAgentSession, reason string) {
	snap := m.snapshotEventLocked(rec)
	snap["type"] = "reset"
	snap["reset"] = reason
	// Queue first: a stream still too far behind must stay marked and keep
	// the append bases its reader holds.
	if sub.enqueue(m.streamEnvelope(sub.reqID, snap)) {
		sub.lagging = false
		sub.openWith(rec, snap["page"].(map[string]any))
		return
	}
	m.catchUpSoonLocked(sub)
}

// resetStreamsLocked resets every stream of the chat, after its journal was
// rewritten.
func (m *agentSessionManager) resetStreamsLocked(rec *persistedAgentSession, reason string) {
	if b := m.batches[rec.SessionID]; b != nil {
		if b.timer != nil {
			b.timer.Stop()
		}
		delete(m.batches, rec.SessionID)
	}
	for _, subs := range m.sessionSubs {
		for _, sub := range subs {
			if sub.sessionID == rec.SessionID {
				m.resetStreamLocked(sub, rec, reason)
			}
		}
	}
}

// endStreamsLocked tells the chat's readers their streams are over.
func (m *agentSessionManager) endStreamsLocked(sessionID string) {
	for conn, subs := range m.sessionSubs {
		for _, sub := range subs {
			if sub.sessionID == sessionID {
				sub.enqueue(m.streamEnvelope(sub.reqID, map[string]any{"type": "end"}))
			}
		}
		m.removeStreamsLocked(conn, sessionID, "")
	}
}

func (m *agentSessionManager) streamEnvelope(reqID string, result any) []byte {
	raw, _ := json.Marshal(result)
	env, _ := json.Marshal(orcarpc.Response{
		ID:        reqID,
		OK:        true,
		Streaming: true,
		Result:    raw,
		Meta:      &orcarpc.EnvelopeMeta{RuntimeID: m.server.id},
	})
	return env
}

// growingRowText returns the text of a row that travels as appends: a reply
// or reasoning row, with whether it may still grow and the turn it is of.
func growingRowText(item map[string]any) (text string, prose, growing bool, turnID string) {
	body, _ := item["body"].(map[string]any)
	if body["kind"] != "message" || (body["role"] != rowAssistant && body["role"] != rowReasoning) {
		return "", false, false, ""
	}
	blocks, _ := body["blocks"].([]any)
	if len(blocks) != 1 {
		return "", false, false, ""
	}
	block, _ := blocks[0].(map[string]any)
	text, _ = block["text"].(string)
	_, finished := body["completedAt"]
	if scope, ok := item["turnScope"].(map[string]any); ok {
		turnID, _ = scope["turnItemId"].(string)
	}
	return text, true, !finished, turnID
}

// noteRows records the rows a frame carried whole, as its reader does.
func (sub *sessionStreamSub) noteRows(items []any) {
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		id, _ := item["itemId"].(string)
		text, _, growing, turnID := growingRowText(item)
		sub.appends.Note(id, text, growing, turnID)
	}
}

// openWith prepares the stream's append state for the page that opens or
// resets it.
func (sub *sessionStreamSub) openWith(rec *persistedAgentSession, page map[string]any) {
	if sub.appends == nil {
		return
	}
	sub.appends.Clear()
	sub.epoch = rec.Epoch
	items, _ := page["items"].([]any)
	sub.noteRows(items)
	if !sessionWorking(rec) {
		sub.appends.ReleaseAll()
	}
}

// batchItems are the rows of a batch as this stream gets them: a reply whose
// text extends what the stream last carried goes out as only the new text.
func (sub *sessionStreamSub) batchItems(epoch string, items []map[string]any, endedTurns []string) []any {
	out := make([]any, 0, len(items))
	if sub.appends == nil {
		for _, item := range items {
			out = append(out, item)
		}
		return out
	}
	if sub.epoch != epoch {
		sub.appends.Clear()
		sub.epoch = epoch
	}
	for _, item := range items {
		id, _ := item["itemId"].(string)
		text, prose, growing, turnID := growingRowText(item)
		base, held := sub.appends.Base(id)
		if prose && held && strings.HasPrefix(text, base) {
			out = append(out, withTextAppend(item, orcarpc.UTF16Len(base), text[len(base):]))
		} else {
			out = append(out, item)
		}
		sub.appends.Note(id, text, growing, turnID)
	}
	// A finished turn's replies no longer grow.
	for _, turnID := range endedTurns {
		sub.appends.ReleaseTurn(turnID)
	}
	return out
}

// withTextAppend copies a reply row with its text emptied and the new text
// beside it.
func withTextAppend(item map[string]any, from int, added string) map[string]any {
	out := make(map[string]any, len(item)+1)
	for k, v := range item {
		out[k] = v
	}
	body := item["body"].(map[string]any)
	bodyCopy := make(map[string]any, len(body))
	for k, v := range body {
		bodyCopy[k] = v
	}
	bodyCopy["blocks"] = journalTextBlocks("")
	out["body"] = bodyCopy
	out["textAppend"] = map[string]any{"from": from, "text": added}
	return out
}
