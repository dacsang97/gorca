package chatpane

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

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
}

// Render displays the full Structured Agent Chat pane: header, virtualized ui.List timeline
// with FollowEnd, streaming markdown.Stream -> markdown.View promotion, collapsible tool cards,
// inline read-only DiffViews, approval/question prompts, and rope-backed composer.
func Render(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	if s == nil {
		ui.Column(c).Fill().Padding(16).Background(p.BgPanel).Children(func() {
			ui.Text(c, "Start or select a Structured Chat session").FontSize(13).TextColor(p.TextMuted)
		})
		return
	}

	items := s.SnapshotItems()

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		// Session header strip
		ui.Row(c).FillWidth().Height(32).PaddingX(12).Gap(8).Background(p.BgSurface).Border(1, p.Border).Children(func() {
			agentLabel := s.AgentID
			if agentLabel == "" {
				agentLabel = "Agent"
			}
			ui.Text(c, "✦ "+agentLabel).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
			if s.Model != "" {
				ui.Text(c, s.Model).FontSize(11).TextColor(p.TextMuted)
			}
			ui.Box(c).FillWidth()
			if s.Running {
				ui.Text(c, "● STREAMING").FontSize(10).FontWeight(600).TextColor(p.UrgencyWorking)
			}
		})

		// Virtualized chat timeline
		if len(items) == 0 {
			ui.Column(c).Fill().Padding(20).Gap(6).Children(func() {
				ui.Text(c, "Ready for your prompt").FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
				ui.Text(c, "Supports Claude, Codex, and registered ACP agents with live tool diffs & approvals.").
					FontSize(12).TextColor(p.TextMuted)
			})
		} else {
			s.ListState.Key = func(i int) any { return items[i].ID }
			ui.List(c, &s.ListState, len(items), func(i int) {
				renderChatItem(c, s, items[i], cb)
			}).Fill()
		}

		// Rope-backed composer
		renderComposer(c, s, cb)
	})
}

func renderChatItem(c *ui.Context, s *SessionState, item *ChatItem, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().PaddingX(14).PaddingY(6).Gap(4).Children(func() {
		switch item.Kind {
		case ItemUser:
			ui.Column(c).FillWidth().Padding(10).Radius(8).Background(p.BgActive).Gap(4).Children(func() {
				ui.Text(c, "You").FontSize(10).FontWeight(600).TextColor(p.Accent)
				ui.Text(c, item.Text).FontSize(13).TextColor(p.TextPrimary)
			})

		case ItemAssistant:
			ui.Column(c).FillWidth().Padding(8).Gap(4).Children(func() {
				if item.Streaming {
					markdown.Stream(c, item.Text, &s.MDOpts).FillWidth()
				} else {
					markdown.View(c, item.Text, &s.MDOpts).FillWidth()
				}
				if !item.Streaming && item.TurnID != "" && cb.OnRewind != nil {
					if ui.Button(c, "Rewind").Clicked() {
						cb.OnRewind(s.SessionID, item.TurnID)
					}
				}
			})

		case ItemReasoning:
			renderCollapsibleCard(c, "Reasoning", item.Text, &item.Expanded, p, nil)

		case ItemToolCall:
			header := fmt.Sprintf("Tool: %s [%s]", item.ToolName, item.ToolStatus)
			renderCollapsibleCard(c, header, item.ToolOutput, &item.Expanded, p, func() {
				if !item.DetailLoaded && cb.OnFetchItem != nil {
					cb.OnFetchItem(s.SessionID, item.ID)
				}
			})
			if item.Expanded && (item.DiffOld != "" || item.DiffNew != "") {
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
						FitContent: true,
					}
				}
				editor.DiffView(c, item.DiffState).FillWidth()
			}

		case ItemSubAgent:
			card := ui.Row(c).FillWidth().Padding(10).Radius(6).Background(p.BgSurface).Border(1, p.Border).Gap(8)
			card.Children(func() {
				ui.Text(c, "↳ Sub-agent: "+item.Title).FontSize(12).FontWeight(600).TextColor(p.TextPrimary).FillWidth()
				ui.Text(c, item.SubAgentStatus).FontSize(11).TextColor(p.Accent)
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

func renderCollapsibleCard(c *ui.Context, title, body string, expanded *bool, p theme.Palette, onExpand func()) {
	ui.Column(c).FillWidth().Radius(6).Background(p.BgSurface).Border(1, p.Border).Padding(8).Gap(6).Children(func() {
		glyph := "▸ "
		if *expanded {
			glyph = "▾ "
		}
		hdr := ui.ButtonBase(c).FillWidth()
		hdr.Children(func() {
			ui.Text(c, glyph+title).FontSize(12).FontWeight(500).TextColor(p.TextSecondary)
		})
		if hdr.Clicked() {
			*expanded = !*expanded
			if *expanded && onExpand != nil {
				onExpand()
			}
		}
		if *expanded {
			if body == "" {
				ui.Text(c, "Loading details...").FontSize(11).TextColor(p.TextMuted)
			} else {
				ui.Text(c, body).FontSize(11).TextColor(p.TextSecondary)
			}
		}
	})
}
