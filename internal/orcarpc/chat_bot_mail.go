package orcarpc

import (
	"encoding/json"
	"slices"
	"strings"
)

// ChatMessageSource identifies non-human provenance on a user journal row, matching Orca's
// AgentMessageSource (body.from: { kind: 'agent', senders, orchestration }).
type ChatMessageSource struct {
	Kind          string                 `json:"kind"`
	Senders       []ChatMessageSender    `json:"senders,omitempty"`
	Orchestration *ChatOrchestrationMail `json:"orchestration,omitempty"`
}

// ChatMessageSender describes one sending agent, bot, or worker on an incoming mail row.
type ChatMessageSender struct {
	Address   string `json:"address"`
	Name      string `json:"name,omitempty"`
	Agent     string `json:"agent,omitempty"`
	Bot       bool   `json:"bot,omitempty"`
	BotID     string `json:"botId,omitempty"`
	ChatID    string `json:"chatId,omitempty"`
	BotAvatar string `json:"botAvatar,omitempty"`
	BotColor  string `json:"botAvatarColor,omitempty"`
	BotOutfit string `json:"botAvatarOutfit,omitempty"`
	Relation  string `json:"relation,omitempty"`
}

// ChatOrchestrationMail carries structured message metadata for a delivered mail turn.
type ChatOrchestrationMail struct {
	Message    string             `json:"message"`
	Mailbox    string             `json:"mailbox,omitempty"`
	DispatchID string             `json:"dispatchId,omitempty"`
	Messages   []ChatMailEnvelope `json:"messages,omitempty"`
}

// ChatMailEnvelope is one orchestration message delivered in a mail turn.
type ChatMailEnvelope struct {
	MessageID  string `json:"messageId"`
	RunID      string `json:"runId,omitempty"`
	From       string `json:"from"`
	FromName   string `json:"fromName,omitempty"`
	Type       string `json:"type"`
	Subject    string `json:"subject,omitempty"`
	Body       string `json:"body"`
	ReplyTo    string `json:"replyTo,omitempty"`
	Verified   bool   `json:"verified,omitempty"`
	CreatedAt  int64  `json:"createdAt,omitempty"`
	ItemNumber int64  `json:"itemNumber,omitempty"`
}

// ChatBotRequest is the payload of a "bot-request" status card in the sending chat's journal,
// matching Orca's BotRequestCard (NativeChatBotRequestCard).
type ChatBotRequest struct {
	ToBotID   string `json:"toBotId"`
	ToBotName string `json:"toBotName"`
	ChatID    string `json:"chatId,omitempty"`
	Purpose   string `json:"purpose"` // "question" | "handoff"
	Subject   string `json:"subject,omitempty"`
	Body      string `json:"body,omitempty"`
	MessageID string `json:"messageId,omitempty"`
	Refusal   string `json:"refusal,omitempty"`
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

// IsAgentMailBody reports whether body is an incoming orchestration/bot mail turn (either via
// structured body.From or legacy `[Orca: mail for you` / `[Orca: replies from bots` prompt blocks).
func IsAgentMailBody(body *ChatBody) bool {
	if body == nil || body.Kind != "message" || body.Role != "user" {
		return false
	}
	if body.From != nil && body.From.Kind == "agent" {
		return true
	}
	text := strings.TrimSpace(body.MessageText())
	return strings.HasPrefix(text, "[Orca: mail for you.") ||
		strings.HasPrefix(text, "[Orca: replies from bots you asked.")
}

// ParseAgentMailBody extracts clean message envelopes and distinct senders from an incoming
// mail row, supporting both structured body.From and legacy `[Orca: mail for you...]` prompt text
// (so existing transcripts such as Cozy CEO render cleanly as Orca AgentMessageCards).
func ParseAgentMailBody(body *ChatBody) (*ChatOrchestrationMail, []ChatMessageSender, bool) {
	if body == nil || body.Kind != "message" || body.Role != "user" {
		return nil, nil, false
	}
	text := body.MessageText()
	if body.From != nil && body.From.Kind == "agent" {
		orch := body.From.Orchestration
		if orch != nil && len(orch.Messages) > 0 {
			return orch, body.From.Senders, true
		}
		// Structured From without pre-parsed envelopes: parse text and merge senders.
		if parsed, parsedSenders, ok := parseLegacyOrcaMailText(text); ok {
			senders := body.From.Senders
			if len(senders) == 0 {
				senders = parsedSenders
			}
			return parsed, senders, true
		}
		fallbackEnv := ChatMailEnvelope{
			Body: strings.TrimSpace(text),
		}
		if len(body.From.Senders) > 0 {
			fallbackEnv.From = body.From.Senders[0].Address
			fallbackEnv.FromName = body.From.Senders[0].Name
		}
		return &ChatOrchestrationMail{
			Message:  "mail-notice",
			Messages: []ChatMailEnvelope{fallbackEnv},
		}, body.From.Senders, true
	}
	return parseLegacyOrcaMailText(text)
}

func parseLegacyOrcaMailText(text string) (*ChatOrchestrationMail, []ChatMessageSender, bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "[Orca: mail for you.") &&
		!strings.HasPrefix(trimmed, "[Orca: replies from bots you asked.") {
		return nil, nil, false
	}

	lines := strings.Split(trimmed, "\n")
	var envs []ChatMailEnvelope
	var senders []ChatMessageSender
	seenSender := map[string]bool{}

	i := 0
	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "### Message ") {
			i++
			continue
		}
		env := ChatMailEnvelope{
			MessageID: strings.TrimSpace(strings.TrimPrefix(line, "### Message ")),
		}
		i++
		// Parse quoted headers up to opening backtick fence.
		for i < len(lines) {
			hline := strings.TrimSpace(lines[i])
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
				env.Subject = unquoteMailHeader(strings.TrimPrefix(hline, "Subject:"))
			case strings.HasPrefix(hline, "In reply to:"):
				env.ReplyTo = unquoteMailHeader(strings.TrimPrefix(hline, "In reply to:"))
			}
			i++
		}
		// Parse fenced body (matching fence length).
		if i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
			openLine := strings.TrimSpace(lines[i])
			fenceTicks := 0
			for fenceTicks < len(openLine) && openLine[fenceTicks] == '`' {
				fenceTicks++
			}
			closeFence := strings.Repeat("`", fenceTicks)
			i++
			var bodyLines []string
			for i < len(lines) {
				if strings.TrimSpace(lines[i]) == closeFence {
					i++
					break
				}
				// Unescape `\[Orca` prompt-injection guard added by quotePersonText.
				bline := lines[i]
				if strings.HasPrefix(bline, `\[Orca`) {
					bline = bline[1:]
				}
				bodyLines = append(bodyLines, bline)
				i++
			}
			env.Body = strings.TrimSpace(strings.Join(bodyLines, "\n"))
		}
		envs = append(envs, env)
		if env.From != "" && !seenSender[env.From] {
			seenSender[env.From] = true
			senders = append(senders, ChatMessageSender{
				Address: env.From,
				Name:    env.FromName,
				Bot:     strings.HasPrefix(env.From, "orca_session_id:"),
			})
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
	if !strings.Contains(input.Command, "orchestration send") || !strings.Contains(input.Command, "bot:") {
		return nil
	}
	// Parse target bot name from `--to 'bot:...'` or `--to "bot:..."` or `--to bot:...`
	toBotName := extractBotFlagName(input.Command)

	// Extract JSON receipt from tool output (`{"delivery":...,"message":{...},"messageId":...}`).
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
	// Try full JSON parse first; if tool output was truncated mid-body (e.g. `[Some lines truncated]`),
	// fall back to extracting fields from the partial JSON header and command flags.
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
	// Partial/truncated or compact JSON output recovery (as seen in Cozy CEO when body > 768 bytes!).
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
	// Quoted `--to 'bot:Cozy Dev'` or `--to "bot:Cozy Dev"`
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
