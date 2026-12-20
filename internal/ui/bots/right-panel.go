package bots

import (
	"fmt"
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
)

func renderRightPanel(c *ui.Context, s *State, b Bot, cb Callbacks) {
	d, p := &s.Panel, cb.Palette
	ui.Column(c).Fill().MinWidth(0).Background(p.BgSidebar).Clip().Children(func() {
		ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(6).PaddingRight(6 + c.TitleBar().Right).Gap(2).Shrink(0).AlignItems(ui.Center).DragWindow().Children(func() {
			for i, label := range []string{"Home", "Chats", "Files"} {
				icon := []*ui.SVG{icons.House, icons.MessageSquare, icons.Folder}[i]
				text := label
				if i == panelHome {
					if n := s.NeedsYou(b.ID) + s.PendingTools(b.ID); n > 0 {
						text += fmt.Sprintf(" %d", n)
					}
				}
				if uikit.Button(c.Key("bot-panel-"+label), text, p, uikit.ButtonProps{Icon: icon, Variant: uikit.BtnGhost, Size: theme.SizeSM, Active: d.tab == i, Label: "Bot " + label}).Clicked() {
					d.tab, d.settings, d.item = i, false, 0
				}
			}
			ui.Box(c).Grow(1)
			panelToggle(c, d, p)
		})
		theme.HDivider(c, p.BorderSubtle)
		ui.Column(c.Key("panel-" + b.ID)).FillWidth().Grow(1).MinHeight(0).Clip().Children(func() {
			switch d.tab {
			case panelChats:
				renderPanelChats(c, s, b, cb)
			case panelFiles:
				if cb.RenderFiles != nil {
					cb.RenderFiles(c, b)
				}
			default:
				if d.settings {
					renderSettings(c, s, b, p, cb)
					return
				}
				if d.item != 0 {
					for _, it := range s.Detail(b.ID).Items {
						if it.Number == d.item {
							panelBack(c, d, fmt.Sprintf("Item #%d", it.Number), p)
							ui.Scroll(c.Key("detail-item")).Fill().Children(func() { ui.Column(c).FillWidth().PaddingX(10).Children(func() { renderItem(c, s, b, it, cb) }) })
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

func panelBack(c *ui.Context, d *DetailPanel, title string, p theme.Palette) {
	ui.Row(c).FillWidth().Padding(8).Gap(6).AlignItems(ui.Center).Children(func() {
		if panelIcon(c, "Back to bot home", icons.ArrowLeft, p) {
			d.settings, d.item = false, 0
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
					cb.OnTab(TabApprovals)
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
						cb.OnTab(TabSchedules)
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
						cb.OnTab(TabItems)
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
		d.item = it.Number
	}
}

func renderPanelChats(c *ui.Context, s *State, b Bot, cb Callbacks) {
	p, data := cb.Palette, s.Detail(b.ID)
	ui.Column(c).FillWidth().Padding(10).Children(func() {
		uikit.Input(c.Key("panel-search"), &s.Panel.search, p, uikit.InputProps{Label: "Search chats and workers", Placeholder: "Search chats and workers", Clearable: true, Variant: uikit.FieldSidebarSearch})
	})
	q := strings.ToLower(strings.TrimSpace(s.Panel.search))
	ui.Scroll(c.Key("panel-chats")).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(0, 10, 12, 10).Gap(4).Children(func() {
			uikit.SectionHeader(c, "Chats", len(data.Chats), p, func() {
				if cb.OnNewChat != nil && !s.Busy["new-chat"] && panelIcon(c, "Start new chat", icons.Plus, p) {
					cb.OnNewChat(b)
				}
			})
			hits := 0
			for _, ch := range liveChats(data.Chats, cb) {
				if ch.Closed || q != "" && !chatMatches(b, ch, q) {
					continue
				}
				hits++
				renderChatRow(c, s, b, ch, cb, s.Tab == TabChat && s.Editing == "" && (s.ChatID == ch.ID || ch.Home && s.ChatID == ""))
			}
			if len(data.Work) > 0 {
				uikit.SectionHeader(c, "Workers", len(data.Work), p, nil)
			}
			for _, w := range data.Work {
				title := w.TaskID
				if title == "" {
					title = w.DispatchID
				}
				if !strings.Contains(strings.ToLower(title+" "+w.PR), q) {
					continue
				}
				hits++
				if w.ChatID == "" {
					panelNote(c, title+" · "+w.WorkerStatus, p)
					continue
				}
				if panelRow(c, "worker-"+w.DispatchID, title, w.WorkerStatus+" "+w.PR, icons.Layers, p) {
					openBot(s, cb, b.ID)
					s.ChatID = w.ChatID
				}
			}
			if hits == 0 {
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
