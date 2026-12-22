package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

const (
	panelHome = iota
	panelChats
	panelFiles
	panelConnectors
	panelPeople
)

// panelTabs are the tabs in the order they are drawn.
var panelTabs = []struct {
	id    int
	label string
	icon  *ui.SVG
}{
	{panelHome, "Home", icons.House},
	{panelConnectors, "Connectors", icons.Plug},
	{panelChats, "Chats", icons.MessageSquare},
	{panelPeople, "People", icons.Users},
	{panelFiles, "Files", icons.Folder},
}

func renderRightPanel(c *ui.Context, s *State, b Bot, cb Callbacks) {
	d, p := &s.Panel, cb.Palette
	ui.Column(c).Fill().MinWidth(0).Background(p.BgSidebar).Clip().Children(func() {
		header := ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(6).PaddingRight(6 + c.TitleBar().Right).Gap(2).Shrink(0).AlignItems(ui.Center).DragWindow()
		header.Children(func() {
			for _, tab := range panelTabs {
				label := tab.label
				// Only the open tab carries its title; the others are their glyph, with the
				// title as tooltip and name. Home's count of what waits shows either way.
				text, tip := "", label
				if d.tab == tab.id {
					text = label
				}
				if tab.id == panelHome {
					if n := s.NeedsYou(b.ID) + s.PendingTools(b.ID); n > 0 {
						text = strings.TrimSpace(fmt.Sprintf("%s %d", text, n))
						tip = fmt.Sprintf("%s: %d waiting", label, n)
					}
				}
				if uikit.Button(c.Key("bot-panel-"+label), text, p, uikit.ButtonProps{Icon: tab.icon, Variant: uikit.BtnGhost, Size: theme.SizeSM, Active: d.tab == tab.id, Label: "Bot " + label, Tooltip: tip}).Clicked() {
					s.ClearKeys()
					d.tab = tab.id
					d.home()
					s.Confirm = ""
				}
			}
			ui.Box(c).Grow(1)
			panelToggle(c, d, p)
		})
		theme.HDivider(c, p.BorderSubtle)
		if d.member != "" {
			renderMemberCrumb(c, s, b, cb)
		}
		ui.Column(c.Key("panel-" + b.ID)).FillWidth().Grow(1).MinHeight(0).Clip().Children(func() {
			switch d.tab {
			case panelChats:
				renderPanelChats(c, s, b, cb)
			case panelConnectors:
				renderPanelConnectors(c, s, b, cb)
			case panelPeople:
				renderPanelPeople(c, s, b, cb)
			case panelFiles:
				if cb.RenderFiles != nil {
					cb.RenderFiles(c, b)
				}
			default:
				if d.settings {
					renderSettings(c, s, b, p, cb)
					return
				}
				if renderActivityDetail(c, s, b, cb) {
					return
				}
				if d.item != 0 {
					for _, it := range s.Detail(b.ID).Items {
						if it.Number == d.item {
							panelBack(c, d, fmt.Sprintf("Item #%d", it.Number), p)
							ui.Scroll(c.Key("detail-item")).Fill().Children(func() { ui.Column(c).FillWidth().PaddingX(10).Children(func() { renderItemActivity(c, s, b, it, cb) }) })
							return
						}
					}
					d.item = 0
				}
				renderPanelHome(c, s, b, cb)
			}
		})
	})
}

func (d *DetailPanel) home() {
	d.prefs.generator.stop()
	d.settings, d.item, d.automation, d.suggestion = false, 0, "", ""
}

func panelBack(c *ui.Context, d *DetailPanel, title string, p theme.Palette) {
	c.OnWindowShortcut(0, ui.KeyEscape, d.home)
	ui.Row(c).FillWidth().Padding(8).Gap(6).AlignItems(ui.Center).Children(func() {
		if panelIcon(c, "Back to bot home", icons.ArrowLeft, p) {
			d.home()
		}
		ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
	})
}

func panelNote(c *ui.Context, text string, p theme.Palette) {
	ui.Column(c).FillWidth().Padding(4, 8, 4, 30).Children(func() {
		ui.Text(c, text).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
	})
}

func panelRow(c *ui.Context, id, title, detail string, icon *ui.SVG, p theme.Palette) bool {
	row := ui.ButtonBase(c.Key(id)).FillWidth().Padding(7, 8).Radius(theme.RadiusMD).Label(title).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon).Size(14, 14).Shrink(0).TextColor(p.TextSecondary)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
				if detail != "" {
					ui.Text(c, detail).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
				}
			})
			ui.Icon(c, icons.ChevronRight).Size(12, 12).Shrink(0).TextColor(p.TextMuted)
		})
	})
	return row.Clicked()
}

func renderPanelHome(c *ui.Context, s *State, b Bot, cb Callbacks) {
	d, p, data := &s.Panel, cb.Palette, s.Detail(b.ID)
	n, tools := s.NeedsYou(b.ID), s.PendingTools(b.ID)
	line, _, running := botActivity(b, liveChats(data.Chats, cb))
	if n+tools > 0 && !b.Paused {
		line = fmt.Sprintf("%d need your attention", n+tools)
		if n+tools == 1 {
			line = "Needs you"
		}
	}
	ui.Row(c).FillWidth().Padding(14, 12, 12, 16).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
		avatar := ui.ButtonBase(c.Key("bot-picture")).Size(36, 36).AlignItems(ui.Center).Justify(ui.Center).Radius(9).Clip().Background(p.FillTertiary).Cursor(ui.CursorPointer).Label("Change bot picture")
		avatar.Children(func() {
			if _, ok := botLookBox(c, b, 36); ok {
				return
			}
			if pic := Picture(b.Avatar); pic != nil {
				ui.Image(c, pic).Size(36, 36)
			} else {
				icons.RenderAgent(c, b.Agent, 20, p.TextSecondary)
			}
		})
		if avatar.Clicked() {
			d.openPreferences(b, "Picture")
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, b.Name).FontSize(theme.FontMD).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
			ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				if running {
					uikit.Spinner(c, 11, p.TextMuted)
				} else {
					color := p.TextMuted
					if n+tools > 0 {
						color = p.Warning
					}
					ui.Box(c).Size(6, 6).Radius(3).Background(color)
				}
				ui.Text(c, line).MinWidth(0).Grow(1).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			})
		})
		if (len(data.Items) > 0 || d.needsOnly) && uikit.ActionIcon(c.Key("bot-filter"), icons.ListFilter, p, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 15, Title: "Filter items needing you", Active: d.needsOnly}).Clicked() {
			d.needsOnly = !d.needsOnly
		}
		if panelIcon(c, "Bot settings", icons.Gear, p) {
			d.openPreferences(b, "")
		}
	})
	ui.Scroll(c.Key("bot-activity")).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(0, 8, 14, 14).Gap(4).Children(func() {
			if (n+tools > 0 || d.needsOnly) && panelSection(c, d, "Needs you", n+tools, p, nil) {
				if tools > 0 && panelRow(c, "pending-tools", fmt.Sprintf("Approvals (%d)", tools), "Review pending tools", icons.Shield, p) {
					d.openPreferences(b, "Tools")
				}
				for _, it := range data.Items {
					if it.Status == "needs_you" {
						panelItem(c, d, it, p)
					}
				}
				if n+tools == 0 {
					panelNote(c, "Nothing needs your attention.", p)
				}
			}
			if !d.needsOnly {
				if len(data.Items) == 0 && tools == 0 {
					ui.Column(c).FillWidth().Padding(44, 8).Gap(8).Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.CircleCheck).Size(16, 16).TextColor(p.TextMuted)
							ui.Text(c, "No items yet").FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
						})
						ui.Text(c, "When "+b.Name+" takes on something for you, it shows up here with what it is doing and what it needs from you.").FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
					})
				}
				for _, group := range []struct{ status, title string }{{"working", "Working"}, {"waiting", "Waiting"}, {"planned", "Planned"}, {"done", "Done"}, {"canceled", "Canceled"}} {
					count := 0
					for _, it := range data.Items {
						if it.Status == group.status {
							count++
						}
					}
					if count == 0 {
						continue
					}
					if panelSection(c, d, group.title, count, p, nil) {
						for _, it := range data.Items {
							if it.Status == group.status {
								panelItem(c, d, it, p)
							}
						}
					}
				}
			}
			theme.HDivider(c, p.BorderSubtle)
			if panelSection(c, d, "Automations", len(data.Automations), p, func() {
				if panelIcon(c, "New automation", icons.Plus, p) {
					if s.Schedule.BotID != b.ID {
						s.Schedule = Schedule{BotID: b.ID, At: "09:00"}
					}
					cb.OnTab(TabSchedules)
				}
			}) {
				if len(data.Automations) == 0 {
					panelNote(c, "Ask "+b.Name+" in chat to run something on a schedule.", p)
				}
				for _, a := range data.Automations {
					if panelRow(c, "automation-"+a.ID, a.Name, automationDetail(a), icons.CalendarClock, p) {
						s.Confirm = ""
						d.automation = a.ID
					}
				}
			}
			if (b.Agent == "claude" && b.LookAroundOn) || len(data.Suggestions) > 0 {
				theme.HDivider(c, p.BorderSubtle)
				if !panelSection(c, d, "Up next", len(data.Suggestions), p, func() {
					if b.Agent == "claude" && cb.OnLookNow != nil && panelIcon(c, "Look around now", icons.Refresh, p) {
						cb.OnLookNow(b)
					}
				}) {
					return
				}
				if len(data.Suggestions) == 0 {
					panelNote(c, "No suggestions yet.", p)
				}
				for _, x := range data.Suggestions {
					if panelRow(c, "suggestion-"+x.ID, x.Title, x.Why, icons.Sparkles, p) {
						d.suggestion = x.ID
					}
				}
			}
		})
	})
}

func panelItem(c *ui.Context, d *DetailPanel, it Item, p theme.Palette) {
	detail := ""
	if it.Status == "needs_you" && len(it.Questions) > 0 {
		detail = it.Questions[0].Text
	}
	if panelRow(c, fmt.Sprintf("open-item-%d", it.Number), it.Title, detail, icons.CircleCheck, p) {
		d.activity = nil
		d.item = it.Number
	}
}

func renderPanelChats(c *ui.Context, s *State, b Bot, cb Callbacks) {
	p, data := cb.Palette, s.Detail(b.ID)
	ui.Column(c).FillWidth().Padding(10).Children(func() {
		uikit.Input(c.Key("panel-search"), &s.Panel.search, p, uikit.InputProps{Label: "Search chats and workers", Placeholder: "Search chats and workers", Clearable: true, Variant: uikit.FieldSidebarSearch})
	})
	q := strings.ToLower(strings.TrimSpace(s.Panel.search))
	history := s.Panel.historyMatches(c, b, cb, q)
	workers := map[string][]Work{}
	for _, w := range data.Work {
		if workerMatches(w, q) {
			workers[w.ChatID] = append(workers[w.ChatID], w)
		}
	}
	chats := slices.DeleteFunc(slices.Clone(liveChats(data.Chats, cb)), func(ch Chat) bool {
		return !ch.listed() || q != "" && !history[ch.ID] && len(workers[ch.ID]) == 0 && !chatMatches(b, ch, q) && !strings.Contains(strings.ToLower(ch.LastAnswer), q)
	})
	rank := func(ch Chat) int {
		switch {
		case ch.Home:
			return 0
		case ch.NeedsReply:
			return 1
		case ch.Status == "running":
			return 2
		case ch.Unseen:
			return 3
		}
		return 4
	}
	slices.SortStableFunc(chats, func(a, b Chat) int { return rank(a) - rank(b) })
	ui.Scroll(c.Key("panel-chats")).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(0, 10, 12, 10).Gap(4).Children(func() {
			uikit.SectionHeader(c, "Chats", len(chats), p, func() {
				if cb.OnNewChat != nil && !s.Busy["new-chat"] && panelIcon(c, "Start new chat", icons.Plus, p) {
					cb.OnNewChat(b)
				}
			})
			for _, ch := range chats {
				renderChatRow(c, s, b, ch, cb, true, s.Tab == TabChat && s.Editing == "" && (s.ChatID == ch.ID || ch.Home && s.ChatID == ""))
				if group := workers[ch.ID]; len(group) > 0 {
					ui.Column(c.Key("workers-" + ch.ID)).FillWidth().PaddingLeft(theme.Space4).Children(func() {
						for _, w := range group {
							renderWorker(c, s, b, w, cb)
						}
					})
					delete(workers, ch.ID)
				}
			}
			for _, w := range data.Work {
				if _, ok := workers[w.ChatID]; ok && workerMatches(w, q) {
					renderWorker(c, s, b, w, cb)
				}
			}
			if len(chats) == 0 && len(workers) == 0 {
				if h := s.Panel.history; h != nil && (h.loading || !h.due.IsZero() || h.err != nil) {
					return
				}
				if q != "" {
					panelNote(c, "No matches", p)
				} else {
					panelNote(c, "No chats yet.", p)
				}
			}
		})
	})
}

func panelSection(c *ui.Context, d *DetailPanel, title string, count int, p theme.Palette, actions func()) bool {
	folded := d.folded[title]
	ui.Row(c).FillWidth().Height(28).AlignItems(ui.Center).PaddingX(8).Children(func() {
		icon, label := icons.ChevronDown, "Collapse "
		if folded {
			icon, label = icons.ChevronRight, "Expand "
		}
		button := ui.ButtonBase(c.Key("fold-" + title)).Grow(1).MinWidth(0).Height(28).Cursor(ui.CursorPointer).Label(label + title)
		button.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Children(func() {
				ui.Text(c, title).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted)
				if count > 0 {
					ui.Text(c, fmt.Sprint(count)).FontSize(theme.FontSM).TextColor(p.TextMuted)
				}
				ui.Icon(c, icon).Size(12, 12).TextColor(p.TextMuted)
			})
		})
		if button.Clicked() {
			if d.folded == nil {
				d.folded = map[string]bool{}
			}
			d.folded[title] = !folded
		}
		if actions != nil {
			actions()
		}
	})
	return !folded
}
