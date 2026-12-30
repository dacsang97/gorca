package orcarpc

import (
	"encoding/json"
	"slices"
	"strings"
)

// ChatMessageParty is Orca's OrchestrationPartyIdentity (minus paneKey) on AgentMessageSender,
// required by Orca Desktop and Orca Mobile's senderSchema (`party: { address, terminalHandle, orcaSessionId }`).
type ChatMessageParty struct {
	Address        string  `json:"address"`
	TerminalHandle *string `json:"terminalHandle"`
	OrcaSessionID  *string `json:"orcaSessionId"`
}

// MakeChatMessageParty derives Orca's structured party object from an orchestration mailbox address.
func MakeChatMessageParty(address string) *ChatMessageParty {
	addr := strings.TrimSpace(address)
	if addr == "" {
		return nil
	}
	p := &ChatMessageParty{Address: addr}
	switch {
	case strings.HasPrefix(addr, "orca_session_id:"):
		sid := strings.TrimSpace(strings.TrimPrefix(addr, "orca_session_id:"))
		if sid != "" {
			p.OrcaSessionID = &sid
		}
	case strings.HasPrefix(addr, "term_"):
		p.TerminalHandle = &addr
	}
	return p
}

// ChatMessageSource identifies non-human provenance on a user journal row, matching Orca's
// AgentMessageSource (`body.from: { kind: "agent", senders, orchestration }`).
type ChatMessageSource struct {
	Kind          string                 `json:"kind"`
	Senders       []ChatMessageSender    `json:"senders"`
	Orchestration *ChatOrchestrationMail `json:"orchestration"`
}

// ChatMessageSender describes one sending agent, bot, or worker on an incoming mail row.
// Carries both Orca's canonical `party` object and GOrca's convenience fields.
type ChatMessageSender struct {
	Party     *ChatMessageParty `json:"party,omitempty"`
	Address   string            `json:"address,omitempty"`
	Name      string            `json:"name"`
	Agent     string            `json:"agent,omitempty"`
	Bot       bool              `json:"bot,omitempty"`
	BotID     string            `json:"botId,omitempty"`
	BotHostID string            `json:"botHostId,omitempty"`
	ChatID    string            `json:"chatId,omitempty"`
	BotAvatar string            `json:"botAvatar,omitempty"`
	BotColor  string            `json:"botAvatarColor,omitempty"`
	BotOutfit string            `json:"botAvatarOutfit,omitempty"`
	Relation  string            `json:"relation,omitempty"` // "worker" | "coordinator" | "none"
	Host      string            `json:"host,omitempty"`
}

// EffectiveAddress returns the sender's canonical mailbox address from either Party or Address.
func (s ChatMessageSender) EffectiveAddress() string {
	if s.Party != nil && strings.TrimSpace(s.Party.Address) != "" {
		return strings.TrimSpace(s.Party.Address)
	}
	return strings.TrimSpace(s.Address)
}

// Normalize ensures both Party and Address are populated and Relation conforms to Orca's enum.
func (s ChatMessageSender) Normalize() ChatMessageSender {
	addr := s.EffectiveAddress()
	if addr != "" {
		s.Address = addr
		if s.Party == nil || s.Party.Address == "" {
			s.Party = MakeChatMessageParty(addr)
		}
		if s.ChatID == "" && strings.HasPrefix(addr, "orca_session_id:") {
			s.ChatID = strings.TrimPrefix(addr, "orca_session_id:")
		}
	}
	switch s.Relation {
	case "", "worker", "coordinator", "none":
	default:
		s.Relation = "none"
	}
	return s
}

// ChatMailContentRanges holds UTF-16 code-unit `[start, end)` offsets into `blocks[0].text`
// matching Orca's `OrchestrationMailContent` (`{ subject: [start, end], body?: [start, end], payload?: [start, end] }`).
type ChatMailContentRanges struct {
	Subject [2]int  `json:"subject"`
	Body    *[2]int `json:"body,omitempty"`
	Payload *[2]int `json:"payload,omitempty"`
}

// ChatOrchestrationMail carries structured message metadata for a delivered mail turn or worker task turn.
// Supports Orca's discriminated union on `message`:
//   - `"mail-notice"`: `{ message: "mail-notice", mailbox, dispatchId: string|null, messages: [...] }`
//   - `"task"`: `{ message: "task", runId, taskId, dispatchId }`
type ChatOrchestrationMail struct {
	Message    string             `json:"message"`
	Mailbox    string             `json:"mailbox,omitempty"`
	RunID      string             `json:"runId,omitempty"`
	TaskID     string             `json:"taskId,omitempty"`
	DispatchID *string            `json:"dispatchId"`
	Messages   []ChatMailEnvelope `json:"messages,omitempty"`
}

func (m ChatOrchestrationMail) MarshalJSON() ([]byte, error) {
	if m.Message == "task" {
		var dsp string
		if m.DispatchID != nil {
			dsp = *m.DispatchID
		}
		return json.Marshal(struct {
			Message    string `json:"message"`
			RunID      string `json:"runId"`
			TaskID     string `json:"taskId"`
			DispatchID string `json:"dispatchId"`
		}{
			Message:    "task",
			RunID:      m.RunID,
			TaskID:     m.TaskID,
			DispatchID: dsp,
		})
	}
	msgs := m.Messages
	if msgs == nil {
		msgs = []ChatMailEnvelope{}
	}
	return json.Marshal(struct {
		Message    string             `json:"message"`
		Mailbox    string             `json:"mailbox"`
		DispatchID *string            `json:"dispatchId"`
		Messages   []ChatMailEnvelope `json:"messages"`
	}{
		Message:    firstStr(m.Message, "mail-notice"),
		Mailbox:    m.Mailbox,
		DispatchID: m.DispatchID,
		Messages:   msgs,
	})
}

// ChatMailEnvelope is one orchestration message delivered in a mail turn.
// `RunID` omits `omitempty` so empty run IDs serialize as `""`, satisfying Orca's `runId: z.string()`.
type ChatMailEnvelope struct {
	MessageID  string                 `json:"messageId"`
	RunID      string                 `json:"runId"`
	From       string                 `json:"from"`
	FromName   string                 `json:"fromName,omitempty"`
	Type       string                 `json:"type,omitempty"`
	Subject    string                 `json:"subject,omitempty"`
	Body       string                 `json:"body,omitempty"`
	ReplyTo    string                 `json:"replyTo,omitempty"`
	Verified   bool                   `json:"verified,omitempty"`
	CreatedAt  int64                  `json:"createdAt,omitempty"`
	ItemNumber int64                  `json:"itemNumber,omitempty"`
	Content    *ChatMailContentRanges `json:"content,omitempty"`
}

// ChatBotRequest is the payload of a "bot-request" status card in the sending chat's journal,
// matching Orca's BotRequestCard (NativeChatBotRequestCard).
// `Subject` omits `omitempty` so empty subjects serialize as `""` per Orca's `storedBotRequestCard`.
type ChatBotRequest struct {
	ToBotID   string `json:"toBotId"`
	ToBotName string `json:"toBotName"`
	ChatID    string `json:"chatId,omitempty"`
	Purpose   string `json:"purpose"` // "question" | "handoff"
	Subject   string `json:"subject"`
	Body      string `json:"body,omitempty"`
	MessageID string `json:"messageId,omitempty"`
	Refusal   string `json:"refusal,omitempty"`
}

// ChatBotReply is a synthesized outgoing reply card in a child bot's chat timeline when the bot
// answered an incoming mail request via `orchestration reply` and ended its turn quietly.
type ChatBotReply struct {
	ToAddress string `json:"toAddress,omitempty"`
	ToName    string `json:"toName,omitempty"`
	ToBotID   string `json:"toBotId,omitempty"`
	ChatID    string `json:"chatId,omitempty"`
	ReplyTo   string `json:"replyTo,omitempty"`
	MessageID string `json:"messageId,omitempty"`
	Subject   string `json:"subject,omitempty"`
	Body      string `json:"body,omitempty"`
}

// ChatBotProposalHandedWorkspace is one workspace entry on a bot creation proposal.
type ChatBotProposalHandedWorkspace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ChatBotLaunch mirrors Orca's BotLaunch (`{ model?, options?: { effort?, fastMode?, serviceTier? } }`).
type ChatBotLaunch struct {
	Model   string            `json:"model,omitempty"`
	Options map[string]string `json:"options,omitempty"`
}

// ChatBotProposal is the proposed bot spec inside `botCreateOffer`, matching Orca's `BotProposalSchema`.
type ChatBotProposal struct {
	Name        string                           `json:"name"`
	Purpose     string                           `json:"purpose"`
	Watches     string                           `json:"watches,omitempty"`
	Does        string                           `json:"does,omitempty"`
	Reports     string                           `json:"reports,omitempty"`
	Automations []string                         `json:"automations,omitempty"`
	TemplateID  string                           `json:"templateId,omitempty"`
	Mascot      string                           `json:"mascot,omitempty"`
	Worktrees   []ChatBotProposalHandedWorkspace `json:"worktrees,omitempty"`
	Agent       string                           `json:"agent,omitempty"`
	Launch      *ChatBotLaunch                   `json:"launch,omitempty"`
	Destination *BotOfferDestination             `json:"destination,omitempty"`
}

// ChatBotCreateOffer is Orca's `botCreateOffer` / `botCreateOfferWithAgent` status card payload
// emitted by `gorca bot create --offer` (`bots.createOffer`).
type ChatBotCreateOffer struct {
	BotID     string          `json:"botId"`
	OfferID   string          `json:"offerId"`
	Proposal  ChatBotProposal `json:"proposal"`
	OfferedAt int64           `json:"offeredAt"`
}

// BotCreateOfferOf returns the bot creation offer attached to a status body, if any.
func (b *ChatBody) BotCreateOfferOf() *ChatBotCreateOffer {
	if b == nil {
		return nil
	}
	if b.Presentation == "turn-notice" {
		return b.ProviderFrame.offer()
	}
	offer := b.BotCreateOffer
	if offer == nil {
		offer = b.BotCreateOfferWithAgent
	}
	if offer != nil && offer.Proposal.Destination != nil {
		return nil
	}
	return offer
}

// BotRequestOutcomeResult is Orca's bots.request.outcome response shape.
type BotRequestOutcomeResult struct {
	MessageID string   `json:"messageId"`
	Outcome   string   `json:"outcome"`
	Settled   bool     `json:"settled"`
	Delivered bool     `json:"delivered"`
	ChatID    string   `json:"chatId,omitempty"`
	Answer    string   `json:"answer,omitempty"`
	MailIDs   []string `json:"mailIds,omitempty"`
}

const (
	orcaDispatchPreamblePrefix = "You are working inside Orca, a multi-agent IDE."
	orcaDispatchPromptLeadLine = "Please carry out this task from my Orca coordinator by following the brief I pasted below."
	orcaDispatchTaskMarker     = "=== TASK ==="
	orcaDispatchTaskIDMarker   = "Your task ID is:"
	orcaDispatchScanLimit      = 24576
)

// OrcaDispatchTaskBodyOffset finds the byte offset of the authored task spec inside an Orca/GOrca
// worker dispatch preamble (`orcaDispatchTaskBodyOffset` in Orca's `orca-dispatch-status-prompt.ts`).
func OrcaDispatchTaskBodyOffset(value string) (offset int, taskID string, ok bool) {
	scanEnd := min(len(value), orcaDispatchScanLimit)
	start := skipASCIIAndUnicodeSpace(value, 0, scanEnd)
	if strings.HasPrefix(value[start:scanEnd], orcaDispatchPromptLeadLine) {
		start = skipASCIIAndUnicodeSpace(value, start+len(orcaDispatchPromptLeadLine), scanEnd)
	}
	if strings.HasPrefix(value[start:scanEnd], "<pasted_content") {
		window := value[start:min(scanEnd, start+64)]
		gt := strings.IndexByte(window, '>')
		if gt < 0 {
			return 0, "", false
		}
		start = skipASCIIAndUnicodeSpace(value, start+gt+1, scanEnd)
	}
	if start+len(orcaDispatchPreamblePrefix) > scanEnd || !strings.HasPrefix(value[start:scanEnd], orcaDispatchPreamblePrefix) {
		return 0, "", false
	}
	scan := value[start:scanEnd]
	if idIdx := strings.Index(scan, orcaDispatchTaskIDMarker); idIdx >= 0 {
		after := strings.TrimLeft(scan[idIdx+len(orcaDispatchTaskIDMarker):], " \t\r\n")
		end := strings.IndexAny(after, " \t\r\n")
		if end < 0 {
			taskID = strings.TrimSpace(after)
		} else {
			taskID = strings.TrimSpace(after[:end])
		}
	}
	marker := findStandaloneTaskMarker(scan)
	if marker < 0 {
		return 0, "", false
	}
	off := start + marker + len(orcaDispatchTaskMarker)
	if off < len(value) && value[off] != '\n' && value[off] != '\r' && strings.ContainsAny(scan, "\r\n") {
		return 0, "", false
	}
	if off < len(value) && value[off] == '\r' {
		off++
	}
	if off < len(value) && value[off] == '\n' {
		off++
	}
	return off, taskID, true
}

func skipASCIIAndUnicodeSpace(s string, from, end int) int {
	trimmed := strings.TrimLeft(s[from:end], " \t\r\n\u00a0\ufeff")
	return end - len(trimmed)
}

func findStandaloneTaskMarker(scan string) int {
	searchFrom := 0
	for searchFrom < len(scan) {
		idx := strings.Index(scan[searchFrom:], orcaDispatchTaskMarker)
		if idx < 0 {
			break
		}
		idx += searchFrom
		end := idx + len(orcaDispatchTaskMarker)
		startsLine := idx == 0 || scan[idx-1] == '\n' || scan[idx-1] == '\r'
		endsLine := end == len(scan) || scan[end] == '\n' || scan[end] == '\r'
		if startsLine && endsLine {
			return idx
		}
		searchFrom = end
	}
	if !strings.ContainsAny(scan, "\r\n") {
		return strings.Index(scan, orcaDispatchTaskMarker)
	}
	return -1
}

// IsAgentMailText reports whether raw text is an orchestration/bot mail turn prompt block or worker task preamble.
func IsAgentMailText(raw string) bool {
	text := strings.TrimSpace(raw)
	if _, _, ok := OrcaDispatchTaskBodyOffset(raw); ok {
		return true
	}
	return strings.HasPrefix(text, "[Orca: mail for you.") ||
		strings.HasPrefix(text, "[Orca: replies from bots you asked.") ||
		(strings.HasPrefix(text, "──── From: ") && strings.Contains(text, "\nSubject: ")) ||
		(strings.HasPrefix(text, "[Orca: ") && strings.Contains(text, "messages, oldest first;") && strings.Contains(text, "\n──── From: "))
}

// IsAgentMailBody reports whether body is an incoming orchestration/bot mail turn (either via
// structured body.From or legacy `[Orca: mail for you` / `[Orca: replies from bots` prompt blocks).
func IsAgentMailBody(body *ChatBody) bool {
	if body == nil || body.Kind != "message" || body.Role != "user" {
		return false
	}
	if body.From != nil && body.From.Kind == "agent" {
		return true
	}
	return IsAgentMailText(body.MessageText())
}

// ParseAgentMailBody extracts clean message envelopes and distinct senders from an incoming
// mail row, supporting both structured body.From and legacy `[Orca: mail for you...]` or
// Orca `──── From: ... ────` banner text.
func ParseAgentMailBody(body *ChatBody) (*ChatOrchestrationMail, []ChatMessageSender, bool) {
	if body == nil || body.Kind != "message" || body.Role != "user" {
		return nil, nil, false
	}
	text := body.MessageText()
	if body.From != nil && body.From.Kind == "agent" {
		senders := normalizeSenders(body.From.Senders)
		orch := body.From.Orchestration
		if orch != nil && orch.Message == "task" {
			taskBody := strings.TrimSpace(text)
			if off, _, ok := OrcaDispatchTaskBodyOffset(text); ok {
				taskBody = strings.TrimSpace(text[off:])
			}
			env := ChatMailEnvelope{
				RunID: orch.RunID,
				Type:  "task",
				Body:  taskBody,
			}
			if len(senders) > 0 {
				env.From = senders[0].EffectiveAddress()
				env.FromName = senders[0].Name
			}
			out := *orch
			out.Messages = []ChatMailEnvelope{env}
			return &out, senders, true
		}
		parsed, parsedSenders, hasParsed := parseRawOrcaMailText(text)
		if orch != nil && len(orch.Messages) > 0 {
			out := *orch
			envs := make([]ChatMailEnvelope, len(orch.Messages))
			copy(envs, orch.Messages)
			for i := range envs {
				// Hydrate Subject/Body from UTF-16 Content ranges or parsed raw text when only Orca wire fields were sent.
				if envs[i].Subject == "" && envs[i].Body == "" {
					if envs[i].Content != nil {
						envs[i].Subject = strings.TrimSpace(sliceUTF16Range(text, envs[i].Content.Subject))
						if envs[i].Content.Body != nil {
							envs[i].Body = strings.TrimSpace(sliceUTF16Range(text, *envs[i].Content.Body))
						}
					} else if hasParsed && i < len(parsed.Messages) {
						envs[i].Subject = parsed.Messages[i].Subject
						envs[i].Body = parsed.Messages[i].Body
						envs[i].Type = firstStr(envs[i].Type, parsed.Messages[i].Type)
						envs[i].ReplyTo = firstStr(envs[i].ReplyTo, parsed.Messages[i].ReplyTo)
						envs[i].Verified = envs[i].Verified || parsed.Messages[i].Verified
					}
				}
				if envs[i].Content == nil && hasParsed && i < len(parsed.Messages) {
					envs[i].Content = parsed.Messages[i].Content
				}
			}
			out.Messages = envs
			if len(senders) == 0 {
				senders = parsedSenders
			}
			return &out, senders, true
		}
		if hasParsed {
			if len(senders) == 0 {
				senders = parsedSenders
			}
			return parsed, senders, true
		}
		fallbackEnv := ChatMailEnvelope{
			Body: strings.TrimSpace(text),
		}
		if len(senders) > 0 {
			fallbackEnv.From = senders[0].EffectiveAddress()
			fallbackEnv.FromName = senders[0].Name
		}
		return &ChatOrchestrationMail{
			Message:  "mail-notice",
			Messages: []ChatMailEnvelope{fallbackEnv},
		}, senders, true
	}
	return parseRawOrcaMailText(text)
}

func normalizeSenders(in []ChatMessageSender) []ChatMessageSender {
	if len(in) == 0 {
		return nil
	}
	out := make([]ChatMessageSender, 0, len(in))
	for _, s := range in {
		out = append(out, s.Normalize())
	}
	return out
}

// AttachAgentMailContentRanges populates UTF-16 `content` offset ranges and Orca-required
// non-null schema fields on `src` using `text` (`blocks[0].text`), upgrading legacy or partial
// `ChatMessageSource` values into 100% Orca Desktop & Mobile compatible `AgentMessageSource` objects.
func AttachAgentMailContentRanges(src *ChatMessageSource, text string) *ChatMessageSource {
	if src == nil {
		if _, taskID, ok := OrcaDispatchTaskBodyOffset(text); ok {
			return &ChatMessageSource{
				Kind:    "agent",
				Senders: []ChatMessageSender{},
				Orchestration: &ChatOrchestrationMail{
					Message: "task",
					TaskID:  taskID,
				},
			}
		}
		orch, senders, ok := parseRawOrcaMailText(text)
		if !ok || orch == nil {
			return nil
		}
		src = &ChatMessageSource{
			Kind:          "agent",
			Senders:       senders,
			Orchestration: orch,
		}
	}
	cp := *src
	cp.Kind = "agent"
	cp.Senders = normalizeSenders(src.Senders)
	if cp.Senders == nil {
		cp.Senders = []ChatMessageSender{}
	}
	if src.Orchestration != nil && src.Orchestration.Message == "task" {
		orchCopy := *src.Orchestration
		cp.Orchestration = &orchCopy
		return &cp
	}
	parsed, parsedSenders, hasParsed := parseRawOrcaMailText(text)
	if len(cp.Senders) == 0 && len(parsedSenders) > 0 {
		cp.Senders = parsedSenders
	}
	if src.Orchestration != nil {
		orchCopy := *src.Orchestration
		orchCopy.Message = firstStr(orchCopy.Message, "mail-notice")
		envs := make([]ChatMailEnvelope, len(orchCopy.Messages))
		copy(envs, orchCopy.Messages)
		if len(envs) == 0 && hasParsed {
			envs = parsed.Messages
		} else if hasParsed {
			byID := make(map[string]ChatMailEnvelope, len(parsed.Messages))
			for _, pm := range parsed.Messages {
				if pm.MessageID != "" {
					byID[pm.MessageID] = pm
				}
			}
			for i := range envs {
				if envs[i].Content != nil {
					continue
				}
				if pm, ok := byID[envs[i].MessageID]; ok && pm.Content != nil {
					envs[i].Content = pm.Content
				} else if i < len(parsed.Messages) && parsed.Messages[i].Content != nil {
					envs[i].Content = parsed.Messages[i].Content
				}
			}
		}
		if envs == nil {
			envs = []ChatMailEnvelope{}
		}
		orchCopy.Messages = envs
		cp.Orchestration = &orchCopy
	} else if hasParsed {
		cp.Orchestration = parsed
	}
	return &cp
}

// AgentMailCleanText returns clean human-readable text (`Subject\n\nBody`) for copy/quote surfaces,
// stripping all `[Orca: mail for you...]` fencing and CLI instructions.
func AgentMailCleanText(body *ChatBody) string {
	orch, senders, ok := ParseAgentMailBody(body)
	if !ok || orch == nil || len(orch.Messages) == 0 {
		return ""
	}
	senderName := func(addr, fallback string) string {
		for _, s := range senders {
			if s.EffectiveAddress() == addr && strings.TrimSpace(s.Name) != "" {
				return strings.TrimSpace(s.Name)
			}
		}
		return firstStr(fallback, addr)
	}
	var parts []string
	multi := len(orch.Messages) > 1
	for _, m := range orch.Messages {
		var seg []string
		if multi {
			if who := senderName(m.From, m.FromName); who != "" {
				seg = append(seg, "**"+who+"**")
			}
		}
		if s := strings.TrimSpace(m.Subject); s != "" {
			seg = append(seg, s)
		}
		if b := strings.TrimSpace(StripQuietBotMarker(m.Body)); b != "" {
			seg = append(seg, b)
		}
		if len(seg) > 0 {
			parts = append(parts, strings.Join(seg, "\n\n"))
		}
	}
	return strings.Join(parts, "\n\n---\n\n")
}

// AgentMailChipSummary returns a concise 1-line summary for a waiting/queued incoming mail chip.
func AgentMailChipSummary(body *ChatBody) string {
	orch, senders, ok := ParseAgentMailBody(body)
	if !ok || orch == nil || len(orch.Messages) == 0 {
		return ""
	}
	var who string
	if len(senders) > 0 {
		who = strings.TrimSpace(senders[0].Name)
	}
	if who == "" {
		who = firstStr(orch.Messages[0].FromName, orch.Messages[0].From)
	}
	if strings.HasPrefix(who, "orca_session_id:") {
		who = "Bot"
	} else if strings.HasPrefix(who, "term_") {
		who = "Worker"
	}
	head := "Mail"
	if orch.Message == "task" {
		head = "Task"
		if who != "" {
			head = "Task from " + who
		}
	} else if who != "" {
		head = "Mail from " + who
	}
	if len(orch.Messages) > 1 {
		return head
	}
	sub := strings.TrimSpace(orch.Messages[0].Subject)
	if sub == "" {
		for line := range strings.SplitSeq(strings.TrimSpace(orch.Messages[0].Body), "\n") {
			line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#*- >`"))
			if line != "" {
				sub = line
				break
			}
		}
	}
	if sub != "" {
		return head + " · " + sub
	}
	return head
}

func utf16Units(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func sliceUTF16Range(s string, rng [2]int) string {
	start, end := rng[0], rng[1]
	if start < 0 || end <= start {
		return ""
	}
	unit := 0
	byteStart, byteEnd := -1, len(s)
	for idx, r := range s {
		if byteStart < 0 && unit >= start {
			byteStart = idx
		}
		if unit >= end {
			byteEnd = idx
			break
		}
		if r >= 0x10000 {
			unit += 2
		} else {
			unit++
		}
	}
	if byteStart < 0 || byteStart >= byteEnd || byteStart > len(s) {
		return ""
	}
	if byteEnd > len(s) {
		byteEnd = len(s)
	}
	return s[byteStart:byteEnd]
}

type rawLine struct {
	start int // byte start in original untrimmed text
	end   int // byte end (excluding \r and \n) in original untrimmed text
	raw   string
}

func splitRawLines(text string) []rawLine {
	var lines []rawLine
	pos := 0
	for pos <= len(text) {
		nl := strings.IndexByte(text[pos:], '\n')
		var lineEnd int
		var nextPos int
		if nl < 0 {
			lineEnd = len(text)
			nextPos = len(text) + 1
		} else {
			lineEnd = pos + nl
			nextPos = lineEnd + 1
		}
		cleanEnd := lineEnd
		if cleanEnd > pos && text[cleanEnd-1] == '\r' {
			cleanEnd--
		}
		lines = append(lines, rawLine{
			start: pos,
			end:   cleanEnd,
			raw:   text[pos:cleanEnd],
		})
		if nl < 0 {
			break
		}
		pos = nextPos
	}
	return lines
}

func parseRawOrcaMailText(text string) (*ChatOrchestrationMail, []ChatMessageSender, bool) {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "[Orca: mail for you.") ||
		strings.HasPrefix(trimmed, "[Orca: replies from bots you asked.") {
		return parseFencedOrcaMailText(text)
	}
	if strings.HasPrefix(trimmed, "──── From: ") ||
		(strings.HasPrefix(trimmed, "[Orca: ") && strings.Contains(trimmed, "\n──── From: ")) {
		return parseBannerOrcaMailText(text)
	}
	if off, taskID, ok := OrcaDispatchTaskBodyOffset(text); ok {
		return &ChatOrchestrationMail{
			Message: "task",
			TaskID:  taskID,
			Messages: []ChatMailEnvelope{{
				Type: "task",
				Body: strings.TrimSpace(text[off:]),
			}},
		}, nil, true
	}
	return nil, nil, false
}

func parseFencedOrcaMailText(text string) (*ChatOrchestrationMail, []ChatMessageSender, bool) {
	lines := splitRawLines(text)
	var envs []ChatMailEnvelope
	var senders []ChatMessageSender
	seenSender := map[string]bool{}

	i := 0
	for i < len(lines) {
		line := strings.TrimSpace(lines[i].raw)
		if !strings.HasPrefix(line, "### Message ") {
			i++
			continue
		}
		env := ChatMailEnvelope{
			MessageID: strings.TrimSpace(strings.TrimPrefix(line, "### Message ")),
		}
		hasSubjectRange := false
		var subjByteRange [2]int
		i++
		// Parse quoted headers up to opening backtick fence.
		for i < len(lines) {
			hline := strings.TrimSpace(lines[i].raw)
			if strings.HasPrefix(hline, "```") {
				break
			}
			switch {
			case strings.HasPrefix(hline, "Type:"):
				env.Type = unquoteMailHeader(strings.TrimPrefix(hline, "Type:"))
			case strings.HasPrefix(hline, "From (verified by Orca):"):
				env.From = unquoteMailHeader(strings.TrimPrefix(hline, "From (verified by Orca):"))
				env.Verified = true
			case strings.HasPrefix(hline, "From (not verified):"):
				env.From = unquoteMailHeader(strings.TrimPrefix(hline, "From (not verified):"))
			case strings.HasPrefix(hline, "Sender:"):
				env.FromName = unquoteMailHeader(strings.TrimPrefix(hline, "Sender:"))
			case strings.HasPrefix(hline, "Subject:"):
				rawVal := strings.TrimPrefix(hline, "Subject:")
				env.Subject = unquoteMailHeader(rawVal)
				if sr, ok := findHeaderValueByteRange(lines[i], "Subject:"); ok {
					subjByteRange = sr
					hasSubjectRange = true
				}
			case strings.HasPrefix(hline, "In reply to:"):
				env.ReplyTo = unquoteMailHeader(strings.TrimPrefix(hline, "In reply to:"))
			}
			i++
		}
		// Parse fenced body (matching fence length) while tracking exact byte offsets in `text`.
		var bodyByteRange *[2]int
		if i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i].raw), "```") {
			openLine := strings.TrimSpace(lines[i].raw)
			fenceTicks := 0
			for fenceTicks < len(openLine) && openLine[fenceTicks] == '`' {
				fenceTicks++
			}
			closeFence := strings.Repeat("`", fenceTicks)
			i++
			firstBodyIdx := i
			var bodyLines []string
			lastBodyEnd := -1
			for i < len(lines) {
				if strings.TrimSpace(lines[i].raw) == closeFence {
					i++
					break
				}
				bline := lines[i].raw
				if strings.HasPrefix(bline, `\[Orca`) {
					bline = bline[1:]
				}
				bodyLines = append(bodyLines, bline)
				lastBodyEnd = lines[i].end
				i++
			}
			env.Body = strings.TrimSpace(strings.Join(bodyLines, "\n"))
			if firstBodyIdx < len(lines) && lastBodyEnd >= lines[firstBodyIdx].start {
				bStart := lines[firstBodyIdx].start
				bEnd := lastBodyEnd
				// Trim leading/trailing blank whitespace inside the fence so sliced ranges are crisp.
				for bStart < bEnd && (text[bStart] == '\n' || text[bStart] == '\r') {
					bStart++
				}
				for bEnd > bStart && (text[bEnd-1] == '\n' || text[bEnd-1] == '\r' || text[bEnd-1] == ' ' || text[bEnd-1] == '\t') {
					bEnd--
				}
				if bEnd > bStart {
					bodyByteRange = &[2]int{bStart, bEnd}
				} else {
					bodyByteRange = &[2]int{bStart, bStart}
				}
			}
		}
		// Convert byte ranges into monotonic UTF-16 ranges for Orca Desktop & Mobile.
		if hasSubjectRange || bodyByteRange != nil {
			var cr ChatMailContentRanges
			if hasSubjectRange {
				cr.Subject = [2]int{utf16Units(text[:subjByteRange[0]]), utf16Units(text[:subjByteRange[1]])}
			} else if bodyByteRange != nil {
				u := utf16Units(text[:bodyByteRange[0]])
				cr.Subject = [2]int{u, u}
			}
			if bodyByteRange != nil && bodyByteRange[1] > bodyByteRange[0] {
				uStart := utf16Units(text[:bodyByteRange[0]])
				uEnd := utf16Units(text[:bodyByteRange[1]])
				if uStart >= cr.Subject[1] {
					cr.Body = &[2]int{uStart, uEnd}
				}
			}
			env.Content = &cr
		}

		envs = append(envs, env)
		if env.From != "" && !seenSender[env.From] {
			seenSender[env.From] = true
			senders = append(senders, ChatMessageSender{
				Party:   MakeChatMessageParty(env.From),
				Address: env.From,
				Name:    env.FromName,
				Bot:     strings.HasPrefix(env.From, "orca_session_id:"),
			}.Normalize())
		}
	}
	if len(envs) == 0 {
		return nil, nil, false
	}
	return &ChatOrchestrationMail{
		Message:  "mail-notice",
		Messages: envs,
	}, senders, true
}

func parseBannerOrcaMailText(text string) (*ChatOrchestrationMail, []ChatMessageSender, bool) {
	lines := splitRawLines(text)
	var envs []ChatMailEnvelope
	var senders []ChatMessageSender
	seenSender := map[string]bool{}

	i := 0
	for i < len(lines) {
		hline := strings.TrimSpace(lines[i].raw)
		if !strings.HasPrefix(hline, "──── From: ") || !strings.HasSuffix(hline, " ────") {
			i++
			continue
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(hline, "──── From: "), " ────")
		var msgType, fromAddr, fromName string
		if openType := strings.LastIndexByte(inner, '('); openType >= 0 && strings.HasSuffix(inner, ")") {
			msgType = strings.TrimSpace(inner[openType+1 : len(inner)-1])
			inner = strings.TrimSpace(inner[:openType])
		}
		if openAddr := strings.LastIndexByte(inner, '('); openAddr >= 0 && strings.HasSuffix(inner, ")") {
			fromAddr = strings.TrimSpace(inner[openAddr+1 : len(inner)-1])
			fromName = strings.TrimSpace(inner[:openAddr])
		} else {
			fromAddr = inner
			fromName = inner
		}
		i++
		var subj string
		var subjRange [2]int
		hasSubj := false
		if i < len(lines) && strings.HasPrefix(lines[i].raw, "Subject: ") {
			sStart := lines[i].start + len("Subject: ")
			sEnd := lines[i].end
			subj = strings.TrimSpace(text[sStart:sEnd])
			subjRange = [2]int{utf16Units(text[:sStart]), utf16Units(text[:sEnd])}
			hasSubj = true
			i++
		}
		bodyFirst := i
		bodyLastEnd := -1
		var msgID string
		var bodyLines []string
		for i < len(lines) {
			cur := strings.TrimSpace(lines[i].raw)
			if strings.HasPrefix(cur, "────────────") {
				i++
				break
			}
			if strings.HasPrefix(cur, "[Reply: ") && strings.HasSuffix(cur, "]") {
				if idx := strings.Index(cur, "--id "); idx >= 0 {
					rest := strings.TrimSpace(cur[idx+len("--id "):])
					if sp := strings.IndexByte(rest, ' '); sp > 0 {
						msgID = rest[:sp]
					}
				}
				i++
				continue
			}
			bodyLines = append(bodyLines, lines[i].raw)
			bodyLastEnd = lines[i].end
			i++
		}
		env := ChatMailEnvelope{
			MessageID: msgID,
			From:      fromAddr,
			FromName:  fromName,
			Type:      firstStr(msgType, "status"),
			Subject:   subj,
			Body:      strings.TrimSpace(strings.Join(bodyLines, "\n")),
		}
		var cr ChatMailContentRanges
		if hasSubj {
			cr.Subject = subjRange
		} else if bodyFirst < len(lines) {
			u := utf16Units(text[:lines[bodyFirst].start])
			cr.Subject = [2]int{u, u}
		}
		if bodyLastEnd >= 0 && bodyFirst < len(lines) && bodyLastEnd > lines[bodyFirst].start {
			uStart := utf16Units(text[:lines[bodyFirst].start])
			uEnd := utf16Units(text[:bodyLastEnd])
			if uStart >= cr.Subject[1] {
				cr.Body = &[2]int{uStart, uEnd}
			}
		}
		env.Content = &cr
		envs = append(envs, env)
		if fromAddr != "" && !seenSender[fromAddr] {
			seenSender[fromAddr] = true
			senders = append(senders, ChatMessageSender{
				Party:   MakeChatMessageParty(fromAddr),
				Address: fromAddr,
				Name:    fromName,
				Bot:     strings.HasPrefix(fromAddr, "orca_session_id:"),
			}.Normalize())
		}
	}
	if len(envs) == 0 {
		return nil, nil, false
	}
	return &ChatOrchestrationMail{
		Message:  "mail-notice",
		Messages: envs,
	}, senders, true
}

func findHeaderValueByteRange(line rawLine, prefix string) ([2]int, bool) {
	idx := strings.Index(line.raw, prefix)
	if idx < 0 {
		return [2]int{}, false
	}
	valOffset := idx + len(prefix)
	rest := line.raw[valOffset:]
	trimLead := len(rest) - len(strings.TrimLeft(rest, " \t"))
	vStart := line.start + valOffset + trimLead
	vEnd := line.end
	for vEnd > vStart && (line.raw[vEnd-line.start-1] == ' ' || line.raw[vEnd-line.start-1] == '\t') {
		vEnd--
	}
	if vEnd >= vStart+2 && line.raw[vStart-line.start] == '"' && line.raw[vEnd-line.start-1] == '"' {
		vStart++
		vEnd--
	}
	return [2]int{vStart, vEnd}, true
}

func unquoteMailHeader(raw string) string {
	s := strings.TrimSpace(raw)
	var unq string
	if json.Unmarshal([]byte(s), &unq) == nil {
		return unq
	}
	return strings.Trim(s, `"`)
}

// ExtractToolBotRequest inspects a completed bash tool-call row in historical transcripts to
// detect an outgoing `orchestration send --to bot:<name>` (`question` or `handoff`) and build its
// ChatBotRequest card when no explicit `bot-request` status row was stored in the turn.
func ExtractToolBotRequest(body *ChatBody) *ChatBotRequest {
	if body == nil || body.Kind != "tool-call" || body.Output == nil || body.Output.Head == "" {
		return nil
	}
	if body.State == "failed" || (body.ExitCode != nil && *body.ExitCode != 0) {
		return nil
	}
	name := strings.ToLower(strings.TrimSpace(body.Name))
	if name != "bash" && name != "shell" && name != "terminal" {
		return nil
	}
	var input struct {
		Command string `json:"command"`
	}
	if len(body.Input) == 0 || json.Unmarshal(body.Input, &input) != nil {
		return nil
	}
	if !strings.Contains(input.Command, "orchestration send") && !strings.Contains(input.Command, "orchestration ask") {
		return nil
	}
	if !strings.Contains(input.Command, "bot:") {
		return nil
	}
	toBotName := extractBotFlagName(input.Command)

	out := strings.TrimSpace(body.Output.Head)
	start := strings.IndexByte(out, '{')
	if start < 0 {
		return nil
	}
	var receipt struct {
		MessageID string `json:"messageId"`
		To        string `json:"to"`
		Message   struct {
			ID      string `json:"id"`
			To      string `json:"to"`
			Type    string `json:"type"`
			Subject string `json:"subject"`
			Body    string `json:"body"`
			BotID   string `json:"botId"`
		} `json:"message"`
	}
	if json.Unmarshal([]byte(out[start:]), &receipt) == nil && receipt.Message.ID != "" {
		typ := receipt.Message.Type
		if typ != "question" && typ != "handoff" {
			return nil
		}
		chatID := strings.TrimPrefix(receipt.Message.To, "orca_session_id:")
		return &ChatBotRequest{
			ToBotID:   receipt.Message.BotID,
			ToBotName: firstStr(toBotName, receipt.Message.BotID),
			ChatID:    chatID,
			Purpose:   typ,
			Subject:   receipt.Message.Subject,
			Body:      receipt.Message.Body,
			MessageID: firstStr(receipt.MessageID, receipt.Message.ID),
		}
	}
	msgID := extractJSONStringField(out[start:], "messageId")
	if msgID == "" {
		msgID = extractJSONStringField(out[start:], "id")
	}
	delivery := extractJSONStringField(out[start:], "delivery")
	typ := firstStr(extractJSONStringField(out[start:], "type"), extractShellFlag(input.Command, "--type"))
	if strings.Contains(input.Command, "orchestration ask") && typ == "" {
		typ = "question"
	}
	if (msgID == "" && delivery == "") || !slices.Contains([]string{"question", "handoff"}, typ) {
		return nil
	}
	botID := extractJSONStringField(out[start:], "botId")
	subject := firstStr(extractJSONStringField(out[start:], "subject"), extractShellFlag(input.Command, "--subject"))
	reqBody := firstStr(extractJSONStringField(out[start:], "body"), extractShellFlag(input.Command, "--body"), extractShellFlag(input.Command, "--message"), extractShellFlag(input.Command, "--question"))
	toAddr := extractJSONStringField(out[start:], "to")
	return &ChatBotRequest{
		ToBotID:   botID,
		ToBotName: firstStr(toBotName, botID),
		ChatID:    strings.TrimPrefix(toAddr, "orca_session_id:"),
		Purpose:   typ,
		Subject:   subject,
		Body:      reqBody,
		MessageID: msgID,
	}
}

// ExtractToolBotReply inspects a completed bash tool-call row to detect an outgoing
// `orchestration reply --id <msg_id>` so child bot sessions ending in NO_REPLY still show
// a clean `Replied to <Parent Bot>` card in their timeline.
func ExtractToolBotReply(body *ChatBody) *ChatBotReply {
	if body == nil || body.Kind != "tool-call" || body.Output == nil || body.Output.Head == "" {
		return nil
	}
	if body.State == "failed" || (body.ExitCode != nil && *body.ExitCode != 0) {
		return nil
	}
	name := strings.ToLower(strings.TrimSpace(body.Name))
	if name != "bash" && name != "shell" && name != "terminal" {
		return nil
	}
	var input struct {
		Command string `json:"command"`
	}
	if len(body.Input) == 0 || json.Unmarshal(body.Input, &input) != nil {
		return nil
	}
	if !strings.Contains(input.Command, "orchestration reply") {
		return nil
	}
	out := strings.TrimSpace(body.Output.Head)
	start := strings.IndexByte(out, '{')
	if start < 0 {
		return nil
	}
	var receipt struct {
		MessageID string `json:"messageId"`
		To        string `json:"to"`
		Message   struct {
			ID      string `json:"id"`
			To      string `json:"to"`
			ReplyTo string `json:"replyTo"`
			Subject string `json:"subject"`
			Body    string `json:"body"`
			BotID   string `json:"botId"`
		} `json:"message"`
	}
	replyToFlag := firstStr(extractShellFlag(input.Command, "--id"), extractShellFlag(input.Command, "--reply-to"))
	if json.Unmarshal([]byte(out[start:]), &receipt) == nil && (receipt.Message.ID != "" || receipt.MessageID != "") {
		toAddr := firstStr(receipt.Message.To, receipt.To)
		var chatID string
		if strings.HasPrefix(toAddr, "orca_session_id:") {
			chatID = strings.TrimPrefix(toAddr, "orca_session_id:")
		}
		return &ChatBotReply{
			ToAddress: toAddr,
			ToBotID:   receipt.Message.BotID,
			ChatID:    chatID,
			ReplyTo:   firstStr(receipt.Message.ReplyTo, replyToFlag),
			MessageID: firstStr(receipt.MessageID, receipt.Message.ID),
			Subject:   receipt.Message.Subject,
			Body:      receipt.Message.Body,
		}
	}
	msgID := firstStr(extractJSONStringField(out[start:], "messageId"), extractJSONStringField(out[start:], "id"))
	if msgID == "" {
		return nil
	}
	toAddr := extractJSONStringField(out[start:], "to")
	var chatID string
	if strings.HasPrefix(toAddr, "orca_session_id:") {
		chatID = strings.TrimPrefix(toAddr, "orca_session_id:")
	}
	return &ChatBotReply{
		ToAddress: toAddr,
		ToBotID:   extractJSONStringField(out[start:], "botId"),
		ChatID:    chatID,
		ReplyTo:   firstStr(extractJSONStringField(out[start:], "replyTo"), replyToFlag),
		MessageID: msgID,
		Subject:   extractJSONStringField(out[start:], "subject"),
		Body:      firstStr(extractJSONStringField(out[start:], "body"), extractShellFlag(input.Command, "--body"), extractShellFlag(input.Command, "--message")),
	}
}

func extractShellFlag(cmd, flag string) string {
	idx := strings.Index(cmd, flag)
	if idx < 0 {
		return ""
	}
	rest := cmd[idx+len(flag):]
	if len(rest) == 0 || (rest[0] != ' ' && rest[0] != '\t' && rest[0] != '=') {
		return ""
	}
	rest = strings.TrimLeft(rest, " \t=")
	if len(rest) == 0 {
		return ""
	}
	if rest[0] == '\'' || rest[0] == '"' {
		quote := rest[0]
		var b strings.Builder
		for i := 1; i < len(rest); i++ {
			if rest[i] == '\\' && quote == '"' && i+1 < len(rest) {
				i++
				b.WriteByte(rest[i])
				continue
			}
			if rest[i] == quote {
				return strings.TrimSpace(b.String())
			}
			b.WriteByte(rest[i])
		}
		return strings.TrimSpace(b.String())
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\n' || rest[i] == ';' {
			return strings.TrimSpace(rest[:i])
		}
	}
	return strings.TrimSpace(rest)
}

func extractBotFlagName(cmd string) string {
	idx := strings.Index(cmd, "bot:")
	if idx < 0 {
		return ""
	}
	rest := cmd[idx+len("bot:"):]
	if idx > 0 && (cmd[idx-1] == '\'' || cmd[idx-1] == '"') {
		quote := cmd[idx-1]
		if end := strings.IndexByte(rest, quote); end >= 0 {
			return strings.TrimSpace(rest[:end])
		}
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\'' || rest[i] == '"' || rest[i] == ';' {
			return strings.TrimSpace(rest[:i])
		}
	}
	return strings.TrimSpace(rest)
}

func extractJSONStringField(raw, field string) string {
	needle := `"` + field + `":`
	idx := strings.Index(raw, needle)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimLeft(raw[idx+len(needle):], " \t\r\n")
	if len(rest) == 0 || rest[0] != '"' {
		return ""
	}
	end := 1
	for end < len(rest) {
		if rest[end] == '\\' {
			end += 2
			continue
		}
		if rest[end] == '"' {
			var val string
			if json.Unmarshal([]byte(rest[:end+1]), &val) == nil {
				return val
			}
			return rest[1:end]
		}
		end++
	}
	return ""
}

func firstStr(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
