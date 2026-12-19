package bots

import (
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// RenderSidebarSection draws the Bots section inside the normal workspace sidebar: the header with
// the New menu, search, bot rows with their chat tree, worker rows and groups. It is called only
// when bots are enabled; callers without bots state render nothing different.
func RenderSidebarSection(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	ui.Column(c).FillWidth().Shrink(0).Padding(6, 8, 2, 8).Gap(4).Children(func() {
		c.Key("sidebar-bots-section")
		ui.Row(c).FillWidth().Height(28).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Bots").FontSize(theme.FontXS + 0.5).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).Grow(1)
			// New menu: New bot (phase 2 dialog), New group, Import (phase 2 wizard).
			ui.ButtonBase(c.Key("bots-sidebar-new")).Size(22, 22).Radius(theme.RadiusXS).
				AlignItems(ui.Center).Justify(ui.Center).Label("+").Description("New bot, group or import").
				Cursor(ui.CursorPointer).PopoverMenuButton(func(m *ui.Menu) {
				if m.Item("New bot").Chosen() && cb.OnNewBot != nil {
					cb.OnNewBot()
				}
				if m.Item("New group").Chosen() {
					s.OpenGroupCreate()
				}
				if m.Item("Import").Chosen() && cb.OnImport != nil {
					cb.OnImport()
				}
			})
			ui.ButtonBase(c.Key("bots-sidebar-collapse")).Size(22, 22).Radius(theme.RadiusXS).
				AlignItems(ui.Center).Justify(ui.Center).Label("⌄").Description("Collapse all bot chats").
				Cursor(ui.CursorPointer).PopoverMenuButton(func(m *ui.Menu) {
				if m.Item("Collapse all").Chosen() {
					s.CollapseAllBotsNow(!s.Phase6().CollapseAllBots)
					saveSidebarLayout(s, cb)
				}
				if m.Item("Next bot").Chosen() {
					if cb.OnCycleBot != nil {
						cb.OnCycleBot(1)
					} else {
						s.CycleBot(1)
					}
				}
				if m.Item("Previous bot").Chosen() {
					if cb.OnCycleBot != nil {
						cb.OnCycleBot(-1)
					} else {
						s.CycleBot(-1)
					}
				}
			})
		})
		if len(s.Bots) >= 2 || len(s.Phase6().Groups) > 0 {
			uikit.Input(c.Key("bots-sidebar-search"), &s.Phase6().SidebarSearch, p, uikit.InputProps{
				Label: "Search bots", Placeholder: "Search bots",
			})
		}
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			renderBotsTreeListBody(c, s, p, cb, 0, true)
		})
	})
}

// renderBotsTreeList is the Bots area's left column: the same rows/tree/groups list in a scroll
// pane of the given width.
func renderBotsTreeList(c *ui.Context, s *State, p theme.Palette, cb Callbacks, width float32, withHeader bool) {
	ui.Column(c).Width(width).FillHeight().Shrink(0).Children(func() {
		renderBotsTreeListHeader(c, s, p, cb)
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(8, 6).Gap(2).Children(func() {
				renderBotsTreeListBody(c, s, p, cb, 0, withHeader)
			})
		})
	})
}

// renderBotsTreeListHeader is the compact row above the bots list in the Bots area: search,
// collapse all and keyboard cycle (the sidebar section has the same controls in its header).
func renderBotsTreeListHeader(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	ui.Column(c).FillWidth().Shrink(0).Padding(8, 8, 0, 8).Gap(4).Children(func() {
		uikit.Input(c.Key("bots-sidebar-search-area"), &s.Phase6().SidebarSearch, p, uikit.InputProps{
			Label: "Search bots", Placeholder: "Search bots",
		})
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
			collapseLabel, collapseHint := "Collapse", "Collapse all"
			if s.Phase6().CollapseAllBots {
				collapseLabel, collapseHint = "Expand", "Unfold all"
			}
			if uikit.Button(c.Key("bots-collapse-all"), collapseLabel, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Label: collapseHint}).Clicked() {
				s.CollapseAllBotsNow(!s.Phase6().CollapseAllBots)
				saveSidebarLayout(s, cb)
			}
			if uikit.Button(c.Key("bots-cycle-prev"), "Prev", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Label: "Previous bot"}).Clicked() {
				if cb.OnCycleBot != nil {
					cb.OnCycleBot(-1)
				} else {
					s.CycleBot(-1)
				}
			}
			if uikit.Button(c.Key("bots-cycle-next"), "Next", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Label: "Next bot"}).Clicked() {
				if cb.OnCycleBot != nil {
					cb.OnCycleBot(1)
				} else {
					s.CycleBot(1)
				}
			}
			// Alt+Down / Alt+Up cycles bots like Next/Previous.
			if c.Shortcut(ui.Alt, ui.KeyDown) {
				if cb.OnCycleBot != nil {
					cb.OnCycleBot(1)
				} else {
					s.CycleBot(1)
				}
			}
			if c.Shortcut(ui.Alt, ui.KeyUp) {
				if cb.OnCycleBot != nil {
					cb.OnCycleBot(-1)
				} else {
					s.CycleBot(-1)
				}
			}
		})
	})
}

// renderBotsTreeListBody draws the empty state or the bot rows, chat trees and groups.
func renderBotsTreeListBody(c *ui.Context, s *State, p theme.Palette, cb Callbacks, _ float32, _ bool) {
	p6 := s.Phase6()
	q := strings.TrimSpace(p6.SidebarSearch)
	shownBots := make([]Bot, 0, len(s.Bots))
	for _, b := range s.OrderedBots() {
		if s.BotSearchMatches(b, q) {
			shownBots = append(shownBots, b)
		}
	}
	shownGroups := make([]BotGroup, 0, len(p6.Groups))
	for _, g := range p6.Groups {
		if q == "" || strings.Contains(strings.ToLower(g.Name), strings.ToLower(q)) {
			shownGroups = append(shownGroups, g)
		}
	}
	if len(shownBots) == 0 && len(shownGroups) == 0 && q == "" {
		ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Children(func() {
			ui.Text(c, "No bots yet").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			ui.Text(c, "Create a bot, or bring one over from another app.").FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			if uikit.Button(c.Key("bots-empty-new"), "New bot", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() && cb.OnNewBot != nil {
				cb.OnNewBot()
			}
		})
		return
	}
	for _, b := range shownBots {
		b := b
		renderSidebarBotRow(c, s, b, p, cb)
	}
	if len(shownBots) == 0 && len(shownGroups) == 0 && q != "" {
		ui.Text(c, "No bots match.").FontSize(theme.FontXS).TextColor(p.TextMuted).Padding(4, 8)
	}
	if len(shownGroups) > 0 {
		ui.Text(c, "Groups").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).Padding(6, 8, 2, 8)
		for _, g := range shownGroups {
			renderSidebarGroupRow(c, s, g, p, cb)
		}
	}
}

func renderSidebarBotRow(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	selected := b.ID == s.SelectedID
	row := ui.ButtonBase(c.Key("bot-row-"+b.ID)).FillWidth().Padding(6, 8).Radius(theme.RadiusSM).
		Label(b.Name).Cursor(ui.CursorPointer)
	if selected {
		row.Background(p.BgActive)
	} else if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	// Rows drag to reorder: drop one on another to put it just before that one.
	row.Drag(botRowDrag{ID: b.ID})
	if drag, ok := ui.Drop[botRowDrag](row); ok && s.MoveBot(drag.ID, b.ID) {
		saveSidebarLayout(s, cb)
	}
	if drag, over := ui.DragOver[botRowDrag](row); over && drag.ID != b.ID {
		row.Border(1, p.Accent)
	}
	preview, at := botLatestActivity(s, b)
	row.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			renderBotAvatar(c, s, b, 30, p)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					if p6.RenameBotID == b.ID {
						ui.Box(c).Grow(1).MinWidth(0).Children(func() {
							uikit.Input(c.Key("bot-inline-rename-"+b.ID), &p6.RenameBotDraft, p, uikit.InputProps{Label: "Bot name"})
						})
					} else {
						ui.Text(c, b.Name).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).
							SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
					}
					if age := shortTimeAgo(at); age != "" {
						ui.Text(c, age).FontSize(theme.FontXS).TextColor(p.TextMuted).Shrink(0).FontFeatures("tnum").SingleLine()
					}
				})
				sub := preview
				if sub == "" || sub == b.Name {
					sub = b.Specialty
				}
				if sub == "" || sub == b.Name {
					sub = b.Agent
				}
				if b.Paused {
					sub = joinChatRowText(sub, "paused")
				}
				ui.Text(c, sub).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
				// Badges sit under the name so a long name keeps its room in a narrow list.
				if sidebarRowHasBadges(s, b) {
					ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
						if id := normalizeHostID(b.HostID); id != "local" {
							// Host pill: which computer runs this bot, toned by whether it is reachable.
							tone := uikit.ToneNeutral
							if st := s.HostStatusOf(id); st.State != "" && st.State != "ready" {
								tone = uikit.ToneWarning
							}
							uikit.Tag(c, s.HostLabel(id), p, uikit.TagProps{Tone: tone})
						}
						if b.UsageStop != nil {
							uikit.Tag(c, "Usage limit", p, uikit.TagProps{Tone: uikit.ToneWarning})
						}
						// Needs you: items waiting on the owner and command tools awaiting approval.
						// Unread: chats the bot started that the owner has not opened yet.
						if needs := s.NeedsYou(b.ID) + s.PendingTools(b.ID); needs > 0 {
							ui.Box(c).Size(7, 7).Radius(theme.RadiusPill).Background(p.Warning).Shrink(0)
							uikit.Tag(c, fmt.Sprintf("Needs you %d", needs), p, uikit.TagProps{Tone: uikit.ToneWarning, Round: true, Tabular: true})
						}
						if unread := s.ChatUnseenCount(b.ID); unread > 0 {
							uikit.Tag(c, fmt.Sprintf("Unread %d", unread), p, uikit.TagProps{Tone: uikit.ToneAccent, Round: true, Tabular: true})
						}
					})
				}
			})
		})
	})
	// The context menu is a native popover on the row's trailing corner.
	menu := ui.ButtonBase(c.Key("bot-menu-"+b.ID)).Padding(4, 6).Radius(theme.RadiusXS).
		Label("⋯").Cursor(ui.CursorPointer)
	if menu.Hovered() {
		menu.Background(p.FillSecondary)
	}
	menu.PopoverMenuButton(func(m *ui.Menu) {
		if m.Item("New chat").Chosen() && cb.OnNewChat != nil {
			cb.OnNewChat(b)
		}
		if m.Item("Rename").Chosen() {
			s.BeginBotRename(b.ID)
		}
		pauseLabel := "Pause bot"
		if b.Paused {
			pauseLabel = "Resume"
		}
		if m.Item(pauseLabel).Chosen() && cb.OnPause != nil {
			cb.OnPause(b, !b.Paused)
		}
		if m.Item("Bot settings…").Chosen() {
			if cb.OnSelect != nil {
				cb.OnSelect(b.ID)
			}
			if cb.OnTab != nil {
				cb.OnTab(TabSettings)
			}
		}
		if m.Item("Delete bot…").Chosen() {
			s.DeleteTargetID, s.DeleteFolder, s.DeleteBusy, s.DeleteConfirmOpen = b.ID, false, false, true
		}
		if m.Item("Hand to bot…").Chosen() && cb.OnHandToBotOpen != nil {
			cb.OnHandToBotOpen(b, "")
		}
		foldLabel := "Fold chats"
		if s.BotCollapsed(b.ID) {
			foldLabel = "Unfold chats"
		}
		if m.Item(foldLabel).Chosen() {
			s.SetBotCollapsed(b.ID, !s.BotCollapsed(b.ID))
			saveSidebarLayout(s, cb)
		}
		if m.Item("Collapse all").Chosen() {
			s.CollapseAllBotsNow(true)
			saveSidebarLayout(s, cb)
		}
		if m.Item("Expand all").Chosen() {
			s.CollapseAllBotsNow(false)
			saveSidebarLayout(s, cb)
		}
		if m.Item("Move up").Chosen() && s.MoveBotBy(b.ID, -1) {
			saveSidebarLayout(s, cb)
		}
		if m.Item("Move down").Chosen() && s.MoveBotBy(b.ID, 1) {
			saveSidebarLayout(s, cb)
		}
		if m.Item("Next bot").Chosen() {
			if cb.OnCycleBot != nil {
				cb.OnCycleBot(1)
			} else {
				s.CycleBot(1)
			}
		}
		if m.Item("Previous bot").Chosen() {
			if cb.OnCycleBot != nil {
				cb.OnCycleBot(-1)
			} else {
				s.CycleBot(-1)
			}
		}
	})
	if row.Clicked() && cb.OnSelect != nil {
		cb.OnSelect(b.ID)
	}
	if p6.RenameBotID == b.ID {
		ui.Row(c).FillWidth().Gap(6).Padding(2, 8, 4, 42).Children(func() {
			if uikit.Button(c.Key("bot-rename-save-"+b.ID), "Save", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnPrimary}).Clicked() {
				name := strings.TrimSpace(p6.RenameBotDraft)
				if name != "" && cb.OnRename != nil {
					cb.OnRename(b, name)
				}
				p6.RenameBotID = ""
			}
			if uikit.Button(c.Key("bot-rename-cancel-"+b.ID), "Cancel", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() {
				p6.RenameBotID = ""
			}
		})
	}
	if s.BotCollapsed(b.ID) {
		return
	}
	renderBotChatTree(c, s, b, p, cb)
}

// botLatestActivity returns the newest chat preview and its timestamp, falling back to the bot's
// purpose, so a sidebar row carries a one-line recent activity.
func botLatestActivity(s *State, b Bot) (string, int64) {
	var preview string
	var at int64
	for _, ch := range s.Detail(b.ID).ChatTree.Chats {
		if ch.LastActiveAt > at {
			at = ch.LastActiveAt
			preview = ch.Preview
			if preview == "" {
				preview = ch.Title
			}
		}
	}
	if preview == "" {
		preview = b.Specialty
	}
	return preview, at
}

// shortTimeAgo formats a last-active timestamp compactly for a sidebar row ("now", "5m", "3h", "2d").
func shortTimeAgo(ms int64) string {
	if ms <= 0 {
		return ""
	}
	diff := time.Now().UnixMilli() - ms
	if diff < 0 {
		return "now"
	}
	switch {
	case diff < int64(time.Minute/time.Millisecond):
		return "now"
	case diff < int64(time.Hour/time.Millisecond):
		return fmt.Sprintf("%dm", diff/int64(time.Minute/time.Millisecond))
	case diff < int64(24*time.Hour/time.Millisecond):
		return fmt.Sprintf("%dh", diff/int64(time.Hour/time.Millisecond))
	default:
		return fmt.Sprintf("%dd", diff/int64(24*time.Hour/time.Millisecond))
	}
}

func joinChatRowText(a, b string) string {
	if b == "" {
		return a
	}
	if a == "" {
		return b
	}
	return a + " · " + b
}

func chatOriginIcon(ch ChatTreeChat) *ui.SVG {
	switch ch.Origin {
	case "automation":
		return icons.Clock
	case "connector", "slack", "telegram", "discord", "github", "linear":
		return icons.Plug
	default:
		return icons.MessageSquare
	}
}

// renderBotChatTree draws the bot's chats and the workers under each chat, then a New chat row.
func renderBotChatTree(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	tree := s.Detail(b.ID).ChatTree
	chats := tree.Chats
	limit := p6.ChatLimits[b.ID]
	if limit <= 0 {
		limit = SidebarChatPage
	}
	if len(chats) > limit {
		chats = chats[:limit]
	}
	ui.Column(c).FillWidth().Padding(2, 0, 4, 22).Gap(1).Children(func() {
		if uikit.Button(c.Key("bot-new-chat-"+b.ID), "New chat", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.Plus}).Clicked() && cb.OnNewChat != nil {
			cb.OnNewChat(b)
		}
		for _, ch := range chats {
			ch := ch
			// Unnamed bot sessions are stored with the bot's name. Use their origin as the
			// fallback, but keep any distinct conversation title.
			origin := ChatOriginLabel(ch)
			label := ch.Title
			if label == "" || label == b.Name {
				label = origin
			}
			sub := ChatLiveLabel(ch)
			if label != origin {
				sub = joinChatRowText(origin, sub)
			}
			if ch.Preview != label && ch.Preview != b.Name {
				sub = joinChatRowText(sub, ch.Preview)
			}
			row := ui.ButtonBase(c.Key("bot-chat-"+b.ID+"-"+ch.ChatID)).FillWidth().Padding(4, 6).Radius(theme.RadiusXS).
				Label(label).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row.Background(p.FillTertiary)
			}
			if ch.Origin == "home" && b.ID == s.SelectedID {
				row.Background(p.FillTertiary)
			}
			row.Children(func() {
				ui.Column(c).FillWidth().Gap(1).Children(func() {
					ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, chatOriginIcon(ch)).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
						ui.Text(c, label).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
						if ch.Unseen || ch.Unread {
							uikit.Tag(c, "New", p, uikit.TagProps{Tone: uikit.ToneAccent, Round: true})
						}
						if ch.Live == "needs-you" {
							ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Background(p.Warning)
						}
					})
					if sub != "" {
						ui.Text(c, sub).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
					}
				})
			})
			if row.Clicked() {
				if (ch.Unseen || ch.Unread) && cb.OnMarkChatSeen != nil {
					cb.OnMarkChatSeen(b, []string{ch.ChatID})
				}
				if cb.OnOpenBotChat != nil {
					cb.OnOpenBotChat(b, ch)
				}
			}
			for _, w := range VisibleWorkers(ch) {
				w := w
				wlabel := w.Title
				if wlabel == "" {
					wlabel = "Worker"
				}
				wr := ui.ButtonBase(c.Key("bot-worker-"+b.ID+"-"+w.Key)).FillWidth().Padding(3, 14, 3, 18).Radius(theme.RadiusXS).
					Label(wlabel).Cursor(ui.CursorPointer)
				if wr.Hovered() {
					wr.Background(p.FillTertiary)
				}
				wr.Children(func() {
					ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.Branch).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
						ui.Text(c, wlabel).FontSize(theme.FontXS + 0.5).TextColor(p.TextSecondary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
						wstate := w.State
						if wstate == "" {
							wstate = "worker"
						}
						uikit.Tag(c, wstate, p, uikit.TagProps{Tone: workerTone(wstate)})
					})
				})
				if wr.Clicked() && cb.OnOpenWorker != nil {
					cb.OnOpenWorker(b, ch, w)
				}
			}
		}
		if len(tree.Chats) > limit {
			more := len(tree.Chats) - limit
			if uikit.Button(c.Key("bot-chats-more-"+b.ID), fmt.Sprintf("Show %d older", more), p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				p6.ChatLimits[b.ID] = len(tree.Chats)
			}
		}
	})
}

func workerTone(state string) uikit.Tone {
	switch state {
	case "running":
		return uikit.ToneAccent
	case "needs-you", "asking-bot":
		return uikit.ToneWarning
	case "failed", "unreachable":
		return uikit.ToneDanger
	case "done":
		return uikit.ToneSuccess
	}
	return uikit.ToneNeutral
}

func renderSidebarGroupRow(c *ui.Context, s *State, g BotGroup, p theme.Palette, cb Callbacks) {
	selected := s.Phase6().GroupOpen && s.Phase6().GroupSelectedID == g.ID
	row := ui.ButtonBase(c.Key("group-row-"+g.ID)).FillWidth().Padding(6, 8).Radius(theme.RadiusSM).
		Label(g.Name).Cursor(ui.CursorPointer)
	if selected {
		row.Background(p.BgActive)
	} else if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			renderGroupFaces(c, s, g, 24, p)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, g.Name).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
				sub := "local"
				if g.Latest != nil && g.Latest.Text != "" {
					sub += " · " + g.Latest.Text
				} else {
					names := make([]string, 0, len(g.Members))
					for _, m := range s.GroupMemberBots(g) {
						names = append(names, m.Name)
					}
					if len(names) > 0 {
						sub += " · " + strings.Join(names, ", ")
					}
				}
				ui.Text(c, sub).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			})
		})
	})
	if row.Clicked() {
		p6 := s.Phase6()
		p6.GroupSelectedID, p6.GroupThreadID, p6.GroupOpen = g.ID, "", true
		if cb.OnOpenGroup != nil {
			cb.OnOpenGroup(g, "")
		} else if cb.OnReadGroup != nil {
			cb.OnReadGroup(g.ID, "")
		}
	}
}

// renderGroupFaces is the group's picture: up to three member initial circles.
func renderGroupFaces(c *ui.Context, s *State, g BotGroup, size float32, p theme.Palette) {
	members := s.GroupMemberBots(g)
	ui.Row(c).Size(size, size).Radius(theme.RadiusSM).Shrink(0).Background(p.FillTertiary).
		Border(1, p.BorderSubtle).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		label := "G"
		if len(members) > 0 && members[0].Name != "" {
			label = strings.ToUpper(string([]rune(members[0].Name)[0]))
			if len(members) > 1 && members[1].Name != "" {
				label = strings.ToUpper(string([]rune(members[0].Name)[0])) + strings.ToUpper(string([]rune(members[1].Name)[0]))
			}
		}
		ui.Text(c, label).FontSize(size / 2.8).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
	})
}

// botRowDrag is the payload of a sidebar bot row being dragged to a new place.
type botRowDrag struct{ ID string }

// saveSidebarLayout hands the order and folds to the shell to keep; it runs only after a click
// or a drop changed them.
func saveSidebarLayout(s *State, cb Callbacks) {
	if cb.OnSidebarLayout != nil {
		cb.OnSidebarLayout(s.CurrentSidebarLayout())
	}
}

func sidebarRowHasBadges(s *State, b Bot) bool {
	return normalizeHostID(b.HostID) != "local" || b.UsageStop != nil ||
		s.NeedsYou(b.ID)+s.PendingTools(b.ID) > 0 || s.ChatUnseenCount(b.ID) > 0
}
