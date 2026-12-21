package bots

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// RenderSidebar shares the workspace column with Projects. Long bot lists scroll independently.
func RenderSidebar(c *ui.Context, s *State, cb Callbacks, active bool) {
	p := cb.Palette
	cb.Embedded = true
	create := func() {
		s.Folded = false
		s.StartNewBot()
	}
	count := len(s.Bots) + len(s.Groups)
	uikit.SectionHeader(c, "Bots", count, p, func() {
		if len(s.Bots) > 0 {
			s.renderOptions(c, p)
		}
		if count > 0 && uikit.ActionIcon(c.Key("bots-search"), icons.Search, p, uikit.ActionIconProps{Title: "Search bots", BoxSize: theme.ControlSM, GlyphSize: 14, Active: s.SearchOpen}).Clicked() {
			s.SearchOpen = !s.SearchOpen
			s.Search = ""
			s.Folded = false
		}
		if s.Unavailable == "" && uikit.ActionIcon(c.Key("browse-bot-templates"), icons.Layers, p, uikit.ActionIconProps{Title: "Bot templates", BoxSize: theme.ControlSM, GlyphSize: 14}).Clicked() {
			create()
			if s.NewBot != nil {
				s.NewBot.Panel = "template"
			}
		}
		if s.Unavailable == "" && count == 0 {
			if panelIcon(c, "Create a bot", icons.Plus, p) {
				create()
			}
		} else if s.Unavailable == "" {
			menu := ui.MenuBase(c.Key("bots-add"), &s.NewMenu)
			uikit.StyleActionIcon(c, menu.Trigger, icons.Plus, p, uikit.ActionIconProps{Title: "New bot or group", BoxSize: theme.ControlSM, GlyphSize: 16, Active: s.NewMenu})
			menu.Popup(func(panel ui.Element) {
				uikit.StyleMenuPopup(panel, 222, p)
				if uikit.MenuRow(c, menu, icons.Bot, "New bot", "", false, false, p).Clicked() {
					create()
				}
				if uikit.MenuRow(c, menu, icons.Layers, "New group", "", false, len(s.Bots) < 2, p).Clicked() && len(s.Bots) >= 2 {
					s.openPage("group")
					if cb.OnOpen != nil {
						cb.OnOpen()
					}
				}
				theme.HDivider(c, p.BorderSubtle)
				if uikit.MenuRow(c, menu, icons.Sparkles, "Browse templates", "", false, false, p).Clicked() {
					create()
					if s.NewBot != nil {
						s.NewBot.Panel = "template"
					}
				}
				if uikit.MenuRow(c, menu, icons.Download, "Import from another app…", "", false, false, p).Clicked() {
					startImport(s, cb)
				}
			})
		}
		icon, title := icons.ChevronDown, "Collapse bots"
		if s.Folded {
			icon, title = icons.ChevronRight, "Expand bots"
		}
		if uikit.ActionIcon(c.Key("bots-fold"), icon, p, uikit.ActionIconProps{Title: title, BoxSize: theme.ControlSM, GlyphSize: 14}).Clicked() {
			s.Folded = !s.Folded
		}
	})
	if !s.Folded {
		switch {
		case s.Unavailable != "":
			if action(c, "enable-bots", "Enable Bots", p, s.Busy["enable"]) {
				cb.OnEnable()
			}
		case count == 0:
			ui.Column(c).FillWidth().Padding(4, 8, 8, 8).Children(func() {
				ui.Column(c).FillWidth().Radius(theme.RadiusMD).Padding(10).Gap(6).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, "Your AI teammate").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						for _, id := range []string{"A1", "E1", "M1"} {
							if pic := Picture("mascot:" + id); pic != nil {
								ui.Image(c, pic).Size(19, 19)
							}
						}
					})
					ui.Text(c, "Assign tasks or schedule work.").FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
					if uikit.Button(c.Key("sidebar-new-bot"), "New bot", p, uikit.ButtonProps{Icon: icons.Plus, Variant: uikit.BtnPrimary, Size: theme.SizeSM, Block: true}).Clicked() {
						create()
					}
				})
			})
		default:
			ui.Scroll(c.Key("sidebar-bots")).FillWidth().MaxHeight(252).Shrink(0).Children(func() { renderList(c, s, p, cb, active) })
		}
	}
	theme.HDivider(c, p.BorderSubtle)
}

func renderList(c *ui.Context, s *State, p theme.Palette, cb Callbacks, active bool) {
	ui.Column(c).FillWidth().Padding(4, 8, 8, 8).Gap(4).Children(func() {
		if !cb.Embedded || s.SearchOpen {
			uikit.Input(c.Key("bot-search"), &s.Search, p, uikit.InputProps{Label: "Search bots and chats", Placeholder: "Search bots and chats", Clearable: true, Variant: uikit.FieldSidebarSearch})
		}
		query := strings.ToLower(strings.TrimSpace(s.Search))
		matches := 0
		for _, g := range s.Groups {
			if !strings.Contains(strings.ToLower(g.Name), query) {
				continue
			}
			matches++
			if action(c, "room-"+g.ID, g.Name+" · Group", p, false) && cb.OnRoom != nil {
				s.Page = ""
				cb.OnRoom(g.ID, "", 0)
				if cb.OnOpen != nil {
					cb.OnOpen()
				}
			}
		}
		for _, entry := range s.sidebarEntries(cb, active) {
			b, chats := entry.bot, entry.chats
			match := strings.Contains(strings.ToLower(b.Name+" "+b.Agent+" "+b.Specialty), query)
			if !match && !slices.ContainsFunc(chats, func(ch Chat) bool { return !ch.Closed && chatMatches(b, ch, query) }) {
				continue
			}
			matches++
			current := active && s.Page == "" && s.GroupID == "" && b.ID == s.SelectedID
			expanded := query != "" || !s.Collapsed[b.ID]
			if b.Status == "imported" || b.Status == "home_missing" {
				expanded = false
			}
			renderBotRow(c, s, b, chats, cb, current, expanded, query)
			if expanded {
				renderChats(c, s, b, chats, cb, current, query, match)
			}
		}
		if matches == 0 {
			if s.view.hidePaused || s.view.hideSleeping {
				if uikit.Button(c, "Clear bot filters", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
					s.view.hidePaused, s.view.hideSleeping = false, false
				}
			}
			ui.Text(c, "No matches").FontSize(theme.FontSM).TextColor(p.TextMuted)
		}
	})
}

func chatLabel(b Bot, ch Chat) string {
	if ch.Home {
		return "Home chat"
	}
	if ch.Title != "" && ch.Title != b.Name && ch.Title != "New chat" {
		return ch.Title
	}
	if ask := strings.Join(strings.Fields(ch.LastAsk), " "); ask != "" {
		return ask
	}
	return "New chat"
}

func chatMatches(b Bot, ch Chat, q string) bool {
	return strings.Contains(strings.ToLower(chatLabel(b, ch)+" "+ch.LastAsk), q)
}

func openBot(s *State, cb Callbacks, id string) {
	s.Page = ""
	if cb.OnSelect != nil {
		cb.OnSelect(id)
	}
	if cb.OnOpen != nil {
		cb.OnOpen()
	}
}

func botActivity(b Bot, chats []Chat) (string, int64, bool) {
	agent := b.Agent
	if i := slices.Index(agents, b.Agent); i >= 0 {
		agent = agentNames[i]
	}
	switch {
	case b.Status == "home_missing":
		return "Home folder missing", 0, false
	case b.Status == "imported":
		return "Ready to import", 0, false
	case b.Paused:
		return agent + " · Paused", 0, false
	}
	var last Chat
	var working bool
	var runningAt int64
	for _, ch := range chats {
		if ch.Closed {
			continue
		}
		if ch.NeedsReply {
			return "Needs you", ch.UpdatedAt, false
		}
		if ch.Status == "running" {
			working = true
			runningAt = max(runningAt, ch.UpdatedAt)
		}
		if ch.UpdatedAt > last.UpdatedAt && ch.LastAsk != "" {
			last = ch
		}
	}
	if working {
		return "Working…", runningAt, true
	}
	if ask := strings.Join(strings.Fields(last.LastAsk), " "); ask != "" && (last.Home || chatLabel(b, last) != ask) {
		return ask, last.UpdatedAt, false
	}
	if b.Specialty != "" {
		return b.Specialty, last.UpdatedAt, false
	}
	return agent, last.UpdatedAt, false
}

func renderAge(c *ui.Context, at int64, p theme.Palette) {
	if at <= 0 {
		return
	}
	if age := uikit.FormatElapsed(time.UnixMilli(at)); age != "" {
		ui.Text(c, age).FontSize(10).FontFeatures("tnum").TextColor(p.TextMuted).Shrink(0)
	}
}

func renderBotRow(c *ui.Context, s *State, b Bot, chats []Chat, cb Callbacks, current, expanded bool, query string) {
	p := cb.Palette
	line, at, running := botActivity(b, chats)
	card := ui.Row(c.Key("bot-card-" + b.ID)).FillWidth().AlignItems(ui.Center).Radius(theme.RadiusMD).PaddingRight(4)
	if current {
		card.Background(p.BgActive)
	} else if card.Hovered() {
		card.Background(p.FillTertiary)
	}
	card.Children(func() {
		row := ui.ButtonBase(c.Key("bot-row-"+b.ID)).Grow(1).MinWidth(0).Padding(6, 4, 6, 8).Cursor(ui.CursorPointer).Label(b.Name)
		row.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				bg := p.FillTertiary
				if slices.Contains(botTints, b.AvatarColor) {
					bg = theme.Mix(p.BgSidebar, ui.Hex(b.AvatarColor), .28)
				}
				ui.Row(c).Size(32, 32).Shrink(0).Radius(theme.RadiusSM).Background(bg).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					if pic := Picture(b.Avatar); pic != nil {
						ui.Image(c, pic).Size(32, 32)
					} else {
						icons.RenderAgent(c, b.Agent, 17, p.TextSecondary)
					}
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
						ui.Text(c, b.Name).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
						renderAge(c, at, p)
					})
					ui.Text(c, line).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().MinWidth(0).Ellipsis("…")
				})
			})
		})
		if row.Clicked() {
			openBot(s, cb, b.ID)
		}
		if n := s.NeedsYou(b.ID) + s.PendingTools(b.ID); n > 0 {
			uikit.Tag(c, fmt.Sprint(n), p, uikit.TagProps{Tone: uikit.ToneWarning, Round: true, Tabular: true})
		} else if running {
			uikit.Spinner(c, 12, p.TextSecondary)
		}
		if b.Status == "imported" || b.Status == "home_missing" || query != "" {
			return
		}
		icon, title := icons.ChevronRight, "Expand "+b.Name
		if expanded {
			icon, title = icons.ChevronDown, "Collapse "+b.Name
		}
		if uikit.ActionIcon(c.Key("fold-"+b.ID), icon, p, uikit.ActionIconProps{Title: title, BoxSize: 22, GlyphSize: 14}).Clicked() {
			if s.Collapsed == nil {
				s.Collapsed = map[string]bool{}
			}
			s.Collapsed[b.ID] = expanded
		}
	})
}

func renderChats(c *ui.Context, s *State, b Bot, chats []Chat, cb Callbacks, current bool, query string, match bool) {
	p := cb.Palette
	ui.Column(c).FillWidth().PaddingLeft(12).Gap(4).Children(func() {
		if query == "" && uikit.Button(c.Key("new-chat-"+b.ID), "New chat", p, uikit.ButtonProps{Icon: icons.Plus, Variant: uikit.BtnGhost, Block: true, AlignStart: true, Size: theme.SizeSM, Disabled: s.Busy["new-chat"], Label: "New chat with " + b.Name}).Clicked() && cb.OnNewChat != nil {
			if !current {
				openBot(s, cb, b.ID)
			}
			cb.OnNewChat(b)
		}
		cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
		var older []Chat
		for _, ch := range chats {
			if ch.Closed || !match && !chatMatches(b, ch, query) {
				continue
			}
			selected := current && s.Editing == "" && s.Tab == TabChat && (s.ChatID == ch.ID || s.ChatID == "" && ch.Home)
			if query == "" && !ch.Home && !ch.Unseen && !ch.NeedsReply && !selected && ch.Status == "idle" && ch.UpdatedAt > 0 && ch.UpdatedAt < cutoff {
				older = append(older, ch)
				continue
			}
			renderChatRow(c, s, b, ch, cb, false, selected)
		}
		if len(older) == 0 {
			return
		}
		show := s.ShowOlder[b.ID]
		label, icon := fmt.Sprintf("Show %d older", len(older)), icons.ChevronRight
		if show {
			label, icon = "Hide older", icons.ChevronDown
		}
		if uikit.Button(c.Key("older-"+b.ID), label, p, uikit.ButtonProps{Icon: icon, Variant: uikit.BtnGhost, Size: theme.SizeSM, AlignStart: true, Block: true}).Clicked() {
			if s.ShowOlder == nil {
				s.ShowOlder = map[string]bool{}
			}
			s.ShowOlder[b.ID] = !show
		}
		if show {
			for _, ch := range older {
				renderChatRow(c, s, b, ch, cb, false, false)
			}
		}
	})
}

func renderChatRow(c *ui.Context, s *State, b Bot, ch Chat, cb Callbacks, preview, selected bool) {
	p := cb.Palette
	label := chatLabel(b, ch)
	row := ui.ButtonBase(c.Key("chat-"+ch.ID)).FillWidth().Height(24).Padding(0, 6).Radius(theme.RadiusSM).Label(label).Cursor(ui.CursorPointer)
	if selected {
		row.Background(p.BgActive)
	} else if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	answer := strings.TrimSpace(ch.LastAnswer)
	if preview && answer != "" {
		row.Height(46).Column().AlignItems(ui.Start).Gap(theme.Space1)
	}
	row.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			if ch.NeedsReply {
				ui.Icon(c, icons.ChatQuestion).Size(13, 13).TextColor(p.Warning).Tooltip("Needs you")
			} else if ch.Status == "running" {
				uikit.Spinner(c, 13, p.TextSecondary)
			} else if ch.Home {
				ui.Icon(c, icons.Bot).Size(13, 13).Shrink(0).TextColor(p.TextMuted)
			} else {
				ui.Icon(c, icons.MessageSquare).Size(13, 13).Shrink(0).TextColor(p.TextMuted)
			}
			title := ui.Text(c, label).Grow(1).MinWidth(0).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
			if ch.Unseen {
				ui.Box(c).Size(6, 6).Radius(3).Background(p.TextPrimary).Tooltip("Unread")
			}
			if selected || ch.Unseen {
				title.FontWeight(theme.WeightSemibold)
			}
			renderAge(c, ch.UpdatedAt, p)
		})
		if preview && answer != "" {
			ui.Text(c, firstAnswerLine(answer)).PaddingLeft(19).FillWidth().SingleLine().Ellipsis("…").FontSize(theme.FontSM).TextColor(p.TextMuted)
		}
	})
	if row.Clicked() {
		openBot(s, cb, b.ID)
		s.Tab = TabChat
		s.ChatID = ch.ID
		if ch.Home {
			s.ChatID = ""
		}
	}
}

func liveChats(chats []Chat, cb Callbacks) []Chat {
	if cb.LiveChat != nil && len(chats) > 0 {
		cloned := false
		for i, ch := range chats {
			if live := cb.LiveChat(ch); live != ch {
				if !cloned {
					chats = slices.Clone(chats)
					cloned = true
				}
				chats[i] = live
			}
		}
	}
	return chats
}

func firstAnswerLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSpace(line)
}
