package orcadserver

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Keep the provider's words intact for receipts, worker settlement and replay. Only
// project for readers, before clipping, previewing or computing text append bases.
func visibleChatText(rec *persistedAgentSession, it *agentRenderItem) string {
	if rec.Bot == nil {
		return it.Text
	}
	switch it.Kind {
	case rowAssistant:
		if it.Streaming {
			return orcarpc.StreamingBotResultText(it.Text)
		}
		return orcarpc.QuietBotResultText(it.Text)
	case rowUser:
		if it.TookOver != nil {
			return firstNonempty(it.TookOver.Goal, "Took over "+it.TookOver.Workspace)
		}
		return visibleBotPrompt(rec.Bot, it.ID, it.Text)
	}
	return it.Text
}

// Mail content ranges point into the fenced messages before this model-only
// footer. Never rewrite the sender's words or an owner's own message.
func visibleBotPrompt(bot *botSessionState, id, text string) string {
	if bot == nil {
		return text
	}
	switch {
	case strings.HasPrefix(id, "mail_") && strings.HasPrefix(text, "[Orca: mail for you."):
		text, _, _ = strings.Cut(text, "\n[Orca: answer with `")
	case bot.GroupID != "" && strings.HasPrefix(id, "grp_"):
		text, _, _ = strings.Cut(text, "\n\n[Orca: your final message is posted to the room")
	case bot.LookAround:
		text = strings.TrimSuffix(text, "\n\nWhen done, reply with only "+botQuietMarker+" to stay silent.")
	}
	return text
}

// A direct question that got neither an answer nor an action needs closure.
// Use a status, not invented assistant prose. Check the full turn even when the
// requested page only contains its last row. Turn rows follow their user row.
func quietBotNeedsNotice(rec *persistedAgentSession, at int) bool {
	it := rec.Items[at]
	if it.Streaming || it.ParentID != "" || it.TurnID == "" || rec.Bot.GroupID != "" || rec.Bot.LookAround || !isQuietBotReply(it.Text) {
		return false
	}
	for _, row := range rec.Items[at+1:] {
		if row.Kind == rowTurn || row.Kind == rowUser {
			break
		}
		if row.TurnID == it.TurnID && row.ParentID == "" && row.Kind != rowReasoning {
			return false
		}
	}
	for i := at - 1; i >= 0; i-- {
		row := rec.Items[i]
		if row.Kind == rowTurn {
			if row.ID != it.TurnID || row.Outcome != "success" || i == 0 {
				return false
			}
			ask := rec.Items[i-1]
			return ask.Kind == rowUser && ask.TurnID == it.TurnID && ask.Origin == "" && ask.From == nil &&
				!strings.HasPrefix(ask.ID, "auto_") && !strings.HasPrefix(ask.ID, "mail_")
		}
		if row.TurnID != it.TurnID || row.ParentID != "" {
			continue
		}
		switch row.Kind {
		case rowAssistant:
			if len(row.Images) > 0 || strings.TrimSpace(visibleChatText(rec, row)) != "" {
				return false
			}
		case rowBotRequest, rowBotCreateOffer, rowQuestion, rowDiff:
			return false
		case rowTool:
			if strings.Contains(row.ToolInput, "orchestration ") || strings.Contains(row.ToolInput, "bot item ") || strings.Contains(row.ToolInput, "bot reply") {
				return false
			}
		}
	}
	return false
}
