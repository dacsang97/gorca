package orcarpc

import (
	"regexp"
	"strings"
)

// A bot picked under "@" in a chat: the message names it as "[Bot: <name>](bot:<id>)", one on a
// paired server as "(bot:<id>@<server>)", one on a paired computer as "(bot:<id>@client:<id>)",
// or one of its chats as "(bot-chat:<id>/<chat>)" (Orca's bot-mention-context.ts). Every client
// shows it as "@<name>"; only the chat's host reads the id.
var botMentionLink = regexp.MustCompile(`\[Bot: ((?:\\[\\\[\]]|[^\\\[\]\n])+)\]\((?:bot:([\w-]+)(?:@client:([\w-]+)|@([\w.~%-]+))?|bot-chat:([\w-]+)/([\w-]+))\)`)

var (
	botMentionEscape   = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`)
	botMentionUnescape = strings.NewReplacer(`\\`, `\`, `\[`, "[", `\]`, "]")
)

// BotMention is one bot link in a text: its bytes, and what it names.
type BotMention struct {
	Start, End     int
	Name, ID       string
	ChatID         string
	Server, Client string
}

// Label is the link as plain text.
func (m BotMention) Label() string {
	if m.ChatID == "" {
		return "@" + m.Name
	}
	return "@" + m.Name + " › chat " + m.ChatID[:min(6, len(m.ChatID))]
}

// BotMentionLink is what picking a bot puts in a message.
func BotMentionLink(name, id string) string {
	return "[Bot: " + botMentionEscape.Replace(name) + "](bot:" + id + ")"
}

// BotMentions finds the bot links in text, in order.
func BotMentions(text string) []BotMention {
	if !strings.Contains(text, "](bot") {
		return nil
	}
	var out []BotMention
	for _, at := range botMentionLink.FindAllStringSubmatchIndex(text, -1) {
		group := func(n int) string {
			if at[2*n] < 0 {
				return ""
			}
			return text[at[2*n]:at[2*n+1]]
		}
		m := BotMention{Start: at[0], End: at[1], Name: botMentionUnescape.Replace(group(1)), ID: group(2), Client: group(3), Server: group(4), ChatID: group(6)}
		if m.ChatID != "" {
			m.ID = group(5)
		}
		out = append(out, m)
	}
	return out
}

// ReplaceBotMentions is text with each bot link made what as says.
func ReplaceBotMentions(text string, as func(BotMention) string) string {
	mentions := BotMentions(text)
	if len(mentions) == 0 {
		return text
	}
	var out strings.Builder
	last := 0
	for _, m := range mentions {
		out.WriteString(text[last:m.Start])
		out.WriteString(as(m))
		last = m.End
	}
	out.WriteString(text[last:])
	return out.String()
}

// PlainBotMentions is text as people read it: each bot link its "@Name".
func PlainBotMentions(text string) string {
	return ReplaceBotMentions(text, BotMention.Label)
}

// ShownText is a message's words as they are shown, copied and quoted.
// Incoming agent/bot mail strips prompt-injection fencing and CLI instructions.
func (b *ChatBody) ShownText() string {
	if IsAgentMailBody(b) {
		if clean := AgentMailCleanText(b); clean != "" {
			return PlainBotMentions(clean)
		}
	}
	return PlainBotMentions(b.MessageText())
}
