package chatpane

import (
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// BotMentionTarget is one bot the composer's @ mention picker can offer: the bot's id and name,
// and whether it is paused (a paused bot is not offered).
type BotMentionTarget struct {
	ID     string
	Name   string
	Paused bool
}

type Callbacks struct {
	Palette          theme.Palette
	OnSend           func(sessionID, text string, attachments []PendingAttachment)
	OnCancel         func(sessionID string)
	OnSetOption      func(sessionID, key string, value any)
	OnFetchItem      func(sessionID, itemID string)
	OnRespondApprove func(sessionID, requestID, decision string)
	OnRespondAnswer  func(sessionID, requestID, answer string)
	OnJumpSubAgent   func(subAgentID string)
	OnRewind         func(sessionID, turnID string)
	// BotMentions supplies the bots a typed @name can mention (from bots.roster; empty when bots
	// are off or none are unpaused). OnMentionBot runs when one is picked: it opens or creates the
	// bot's chat and carries the remaining message text.
	BotMentions  func() []BotMentionTarget
	OnMentionBot func(sessionID, botID, text string)
	// OnHandToBot, when bots are enabled, offers handing this chat's workspace over to a bot.
	OnHandToBot func(sessionID, worktreeID string)
	// AssistantName, RenderAssistantAvatar and Placeholder style a bot's Home Chat: its name,
	// mascot avatar in turn rows, and Orca's composer placeholder. The bot page owns the header.
	AssistantName         string
	Placeholder           string
	RenderAssistantAvatar func(c *ui.Context, size float32)
}

// Render displays the full Structured Agent Chat pane: header, virtualized ui.List timeline
// with FollowEnd, streaming markdown.Stream -> markdown.View promotion, collapsible tool cards,
// inline read-only DiffViews, approval/question prompts, and elevated Lobe-inspired composer.
func Render(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	if s == nil {
		ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
			uikit.EmptyState(c, icons.MessageSquare, "No chat session open", "Start or select a Structured Chat session from the New Tab menu.", "", p, nil)
		})
		return
	}

	items := s.SnapshotItems()

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		if cb.AssistantName == "" {
			uikit.Toolbar(c, p, func() {
				agentLabel := s.AgentID
				if agentLabel == "" {
					agentLabel = "Agent"
				}
				if cb.RenderAssistantAvatar != nil {
					cb.RenderAssistantAvatar(c, 18)
				} else {
					icons.RenderAgent(c, s.AgentID, 15, p.TextSecondary)
				}
				ui.Text(c, agentLabel).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
				if s.Model != "" {
					uikit.Tag(c, s.Model, p, uikit.TagProps{Tone: uikit.ToneNeutral})
				}
				ui.Box(c).FillWidth()
				if s.Running {
					renderStreamingStatus(c, p)
				}
			})
		}

		if len(items) == 0 {
			ui.Box(c).Fill().Children(func() {
				uikit.EmptyState(c, icons.Sparkles, "Ready for your prompt", "Ask Claude, Codex, or registered ACP agents with live tool diffs and approvals.", "", p, nil)
			})
		} else {
			s.ListState.Key = func(i int) any { return items[i].ID }
			ui.List(c, &s.ListState, len(items), func(i int) {
				renderChatItem(c, s, items[i], cb)
			}).Fill()
		}

		renderComposer(c, s, cb)
	})
}

func renderStreamingStatus(c *ui.Context, p theme.Palette) {
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		uikit.AgentStatus(c, state.UrgencyWorking, false, p)
		ui.Text(c, "Streaming").FontSize(theme.FontXS + 0.5).FontWeight(theme.WeightSemibold).TextColor(p.UrgencyWorking).SingleLine()
	})
}

func renderChatItem(c *ui.Context, s *SessionState, item *ChatItem, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().PaddingX(16).PaddingY(6).Gap(6).Children(func() {
		switch item.Kind {
		case ItemUser:
			ui.Column(c).FillWidth().Padding(11, 13).Radius(theme.RadiusLG).
				Background(p.FillTertiary).Border(1, p.BorderSubtle).Gap(4).Children(func() {
				ui.Text(c, "You").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted)
				ui.Text(c, item.Text).FontSize(theme.FontBase + 0.5).TextColor(p.TextPrimary).Wrap()
			})

		case ItemAssistant:
			renderAssistantBody := func() {
				if item.Streaming {
					markdown.Stream(c, item.Text, &s.MDOpts).FillWidth()
				} else {
					markdown.View(c, item.Text, &s.MDOpts).FillWidth()
				}
				if !item.Streaming && item.TurnID != "" && cb.OnRewind != nil {
					ui.Row(c).Children(func() {
						if uikit.Button(c, "Rewind", p, uikit.ButtonProps{
							Variant: uikit.BtnGhost,
							Size:    theme.SizeSM,
							Icon:    icons.RotateCcw,
						}).Clicked() {
							cb.OnRewind(s.SessionID, item.TurnID)
						}
					})
				}
			}
			if cb.RenderAssistantAvatar != nil {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
					ui.Box(c).Shrink(0).PaddingTop(1).Children(func() {
						cb.RenderAssistantAvatar(c, 22)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							if cb.AssistantName != "" {
								ui.Text(c, cb.AssistantName).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
							}
							ui.Text(c, assistantTurnStatus(item)).FontSize(theme.FontXS).TextColor(p.TextMuted).
								FontFeatures("tnum").SingleLine()
						})
						renderAssistantBody()
					})
				})
			} else {
				ui.Column(c).FillWidth().PaddingY(4).Gap(6).Children(renderAssistantBody)
			}

		case ItemReasoning:
			uikit.CollapsibleCard(c, "Reasoning", "", uikit.ToneNeutral, &item.Expanded, p, nil, func() {
				if item.Text == "" {
					ui.Text(c, "Thinking…").FontSize(theme.FontSM).TextColor(p.TextMuted)
				} else {
					ui.Text(c, item.Text).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
				}
			})

		case ItemToolCall:
			toolTitle := item.ToolName
			if toolTitle == "" {
				toolTitle = "Tool call"
			}
			uikit.CollapsibleCard(c, toolTitle, item.ToolStatus, toolStatusTone(item.ToolStatus), &item.Expanded, p, func() {
				if !item.DetailLoaded && cb.OnFetchItem != nil {
					cb.OnFetchItem(s.SessionID, item.ID)
				}
			}, func() {
				if item.ToolOutput == "" {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						uikit.Spinner(c, 12, p.TextMuted)
						ui.Text(c, "Loading details…").FontSize(theme.FontSM).TextColor(p.TextMuted)
					})
				} else {
					ui.Text(c, item.ToolOutput).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
				}
				if item.DiffOld != "" || item.DiffNew != "" {
					largeDiff := strings.Count(item.DiffOld, "\n")+strings.Count(item.DiffNew, "\n") > 80
					if item.DiffState == nil {
						oldBuf := editor.NewBuffer(item.DiffOld)
						newBuf := editor.NewBuffer(item.DiffNew)
						if lang := editor.LanguageFor(item.DiffFilePath); lang != nil {
							oldBuf.SetLanguage(lang)
							newBuf.SetLanguage(lang)
						}
						item.DiffState = &editor.DiffState{
							Old:        oldBuf,
							New:        newBuf,
							Layout:     editor.DiffUnified,
							FitContent: !largeDiff,
						}
					}
					diffBox := ui.Column(c).FillWidth().Radius(theme.RadiusSM).Border(1, p.BorderSubtle).Clip()
					if largeDiff {
						diffBox.Height(360)
					}
					diffBox.Children(func() {
						if largeDiff {
							editor.DiffView(c, item.DiffState).Fill()
						} else {
							editor.DiffView(c, item.DiffState).FillWidth()
						}
					})
				}
			})

		case ItemSubAgent:
			card := ui.ButtonBase(c).FillWidth().PaddingX(12).PaddingY(9).Radius(theme.RadiusMD).
				Background(p.BgSurface).Border(1, p.BorderSubtle).
				Label("Sub-agent " + item.Title).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
			if card.Hovered() || card.Focused() {
				card.Background(p.FillTertiary).Border(1, p.Border)
			}
			card.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Branch).Size(14, 14).TextColor(p.TextSecondary).Shrink(0)
					ui.Text(c, "Sub-agent · "+item.Title).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).
						TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
					if item.SubAgentStatus != "" {
						uikit.Tag(c, item.SubAgentStatus, p, uikit.TagProps{Tone: toolStatusTone(item.SubAgentStatus)})
					}
					ui.Icon(c, icons.ChevronRight).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
				})
			})
			if card.Clicked() && cb.OnJumpSubAgent != nil && item.SubAgentID != "" {
				cb.OnJumpSubAgent(item.SubAgentID)
			}

		case ItemApproval:
			renderApprovalCard(c, s, item, cb)

		case ItemQuestion:
			renderQuestionCard(c, s, item, cb)
		}
	})
}

// assistantTurnStatus is the quiet "Worked for 20s" line beside a bot's reply.
func assistantTurnStatus(item *ChatItem) string {
	if item.Streaming {
		return "Working…"
	}
	if item.StartedAt.IsZero() {
		return "Replied"
	}
	end := item.FinishedAt
	if end.IsZero() {
		end = time.Now()
	}
	seconds := int(end.Sub(item.StartedAt).Seconds())
	if seconds < 0 {
		seconds = 0
	}
	return fmt.Sprintf("Worked for %ds", seconds)
}

func toolStatusTone(status string) uikit.Tone {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "done", "completed", "ok", "success":
		return uikit.ToneSuccess
	case "running", "in_progress", "working", "streaming":
		return uikit.ToneInfo
	case "failed", "error", "denied":
		return uikit.ToneDanger
	case "pending", "waiting":
		return uikit.ToneWarning
	default:
		return uikit.ToneNeutral
	}
}
