package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// OpenGroup is the group the pane shows: as its room was read, else as the list has it.
func (s *State) OpenGroup() Group {
	if s.Room.Group.ID == s.GroupID {
		return s.Room.Group
	}
	if i := slices.IndexFunc(s.Groups, func(g Group) bool { return g.ID == s.GroupID }); i >= 0 {
		return s.Groups[i]
	}
	return Group{ID: s.GroupID}
}

func renderGroupDetail(c *ui.Context, s *State, cb Callbacks) {
	d, p, g := &s.Panel, cb.Palette, s.OpenGroup()
	if owner := "group:" + g.ID; d.owner != owner {
		d.prefs.generator.stop()
		*d = DetailPanel{owner: owner, Hidden: d.Hidden, split: d.split}
	}
	renderSplit(c, d, p, func() { renderGroupTabs(c, s, g, cb) }, func() {
		if s.ActionError != "" {
			uikit.Alert(c, s.ActionError, p, uikit.AlertProps{Tone: uikit.ToneDanger})
		}
		if s.Room.Group.ID != s.GroupID {
			if s.ActionError != "" {
				uikit.EmptyState(c, icons.Bot, "Unable to load group", "", "Retry", p, func() { cb.OnRoom(s.GroupID, s.ThreadID, 0) })
				return
			}
			uikit.EmptyState(c, icons.LoaderCircle, "Opening group…", "", "", p, nil)
			return
		}
		if cb.RenderRoom != nil {
			cb.RenderRoom(c, g)
		}
	}, func() {
		if d.member != "" {
			renderMemberPanel(c, s, cb)
			return
		}
		renderGroupPanel(c, s, g, cb)
	})
}

// ShowMember shows a member's details in the group's right panel, opening the panel; "" goes
// back to the group's own. A bot that is gone shows nothing new.
func (s *State) ShowMember(botID string) {
	d := &s.Panel
	if botID != "" && !slices.ContainsFunc(s.Bots, func(b Bot) bool { return b.ID == botID }) {
		return
	}
	d.Hidden = false
	if d.member == botID {
		return
	}
	d.prefs.generator.stop()
	*d = DetailPanel{owner: "group:" + s.GroupID, member: botID, split: d.split, strip: d.strip}
}

// PanelBotID is the bot whose details are on screen: the selected one, or in a group the member
// its panel shows.
func (s *State) PanelBotID() string {
	if s.GroupID != "" {
		return s.Panel.member
	}
	return s.SelectedID
}

// GroupMember is a bot in a group, with its chat there.
type GroupMember struct{ BotID, SessionID string }

// Responder is the one member a post saying draft in thread would ask, picked as the daemon
// picks: those @named, else by the reply mode, else the first. False when several would answer.
func (s *State) Responder(g Group, thread, draft string) (GroupMember, Bot, bool) {
	members := g.Members
	if thread != "" {
		members = nil
		if i := slices.IndexFunc(g.Threads, func(t struct {
			ID, Title string
			Members   []GroupMember
		},
		) bool {
			return t.ID == thread
		}); i >= 0 {
			members = g.Threads[i].Members
		}
	}
	names := make([]orcarpc.MentionName, 0, len(members))
	for _, m := range members {
		if i := slices.IndexFunc(s.Bots, func(b Bot) bool { return b.ID == m.BotID }); i >= 0 {
			names = append(names, orcarpc.MentionName{ID: m.BotID, Name: s.Bots[i].Name})
		}
	}
	id := ""
	for _, mention := range orcarpc.FindMentions(draft, names) {
		if mention.Everyone && (len(members) > 1 || len(mention.IDs) > 0) {
			return GroupMember{}, Bot{}, false
		}
		for _, named := range mention.IDs {
			if id != "" && id != named {
				return GroupMember{}, Bot{}, false
			}
			id = named
		}
	}
	if id == "" {
		switch {
		case g.ReplyMode.Kind == "all" && len(members) > 1:
			return GroupMember{}, Bot{}, false
		case g.ReplyMode.Kind == "bot" && slices.ContainsFunc(members, func(m GroupMember) bool { return m.BotID == g.ReplyMode.BotID }):
			id = g.ReplyMode.BotID
		case len(members) > 0:
			id = members[0].BotID
		}
	}
	m := slices.IndexFunc(members, func(m GroupMember) bool { return m.BotID == id })
	b := slices.IndexFunc(s.Bots, func(b Bot) bool { return b.ID == id })
	if m < 0 || b < 0 {
		return GroupMember{}, Bot{}, false
	}
	return members[m], s.Bots[b], true
}

// renderMemberPanel is a member's own right panel, inside the group. What would open in the
// centre goes to the bot's chat, as the group has no place for it.
func renderMemberPanel(c *ui.Context, s *State, cb Callbacks) {
	d, p := &s.Panel, cb.Palette
	i := slices.IndexFunc(s.Bots, func(b Bot) bool { return b.ID == d.member })
	if i < 0 {
		ui.Column(c).Fill().MinWidth(0).Background(p.BgSidebar).Children(func() {
			renderMemberCrumb(c, s, Bot{}, cb)
			panelNote(c, "This bot is no longer here.", p)
		})
		return
	}
	b, inner := s.Bots[i], cb
	open := func() { openBot(s, cb, b.ID) }
	if cb.OnNewChat != nil {
		inner.OnNewChat = func(bot Bot) { open(); cb.OnNewChat(bot) }
	}
	if cb.OnOpenFile != nil {
		inner.OnOpenFile = func(bot Bot, file string) { open(); cb.OnOpenFile(bot, file) }
	}
	if cb.OnTab != nil {
		inner.OnTab = func(tab int) { open(); cb.OnTab(tab) }
	}
	renderRightPanel(c, s, b, inner)
}

// renderMemberCrumb is the way back from a member's details: "Group / Bot", and to its chat.
func renderMemberCrumb(c *ui.Context, s *State, b Bot, cb Callbacks) {
	p, g := cb.Palette, s.OpenGroup()
	ui.Row(c.Key("member-crumb")).FillWidth().Padding(6, 8).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		if panelIcon(c, "Back to group", icons.ArrowLeft, p) {
			s.ShowMember("")
		}
		title := g.Name
		if b.ID != "" {
			title += " / " + b.Name
		}
		ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if b.ID != "" && uikit.Button(c.Key("member-chat"), "Open chat", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Shrink(0).Clicked() {
			openBot(s, cb, b.ID)
		}
	})
	if b.ID != "" && !slices.ContainsFunc(g.Members, func(m GroupMember) bool { return m.BotID == b.ID }) {
		panelNote(c, "No longer in this group.", p)
	}
}

func renderGroupTabs(c *ui.Context, s *State, g Group, cb Callbacks) {
	d, p := &s.Panel, cb.Palette
	leaf := splittree.Node{PaneID: "group-" + g.ID, Tabs: []splittree.Tab{{ID: "room-" + g.ID, Kind: splittree.TabChat, Title: g.Name}}}
	tabstrip.Render(c, &leaf, &d.strip, tabstrip.Callbacks{
		Palette:  p,
		CanClose: func(splittree.Tab) bool { return false },
		NewTab: func() tabstrip.Launcher {
			return tabstrip.Launcher{Create: []tabstrip.LauncherAction{
				{ID: "chat", Label: "New chat", Icon: icons.MessageSquare, Run: func() {
					if !s.Busy["thread"] {
						cb.OnThread(g)
					}
				}},
				{ID: "edit", Label: "Edit group", Icon: icons.Gear, Run: func() { s.editGroup(g) }},
				{ID: "back", Label: "Back to workspace", Icon: icons.ArrowLeft, Run: cb.OnBack},
				{ID: "refresh", Label: "Refresh", Icon: icons.Refresh, Run: cb.OnRefresh},
			}}
		},
		Trailing: func() {
			if d.Hidden {
				panelToggle(c, d, p)
			}
		},
	})
}

func (s *State) editGroup(g Group) {
	s.openPage("group")
	s.EditGroup = g
	s.DraftName = g.Name
	for _, m := range g.Members {
		s.Members[m.BotID] = true
	}
}

// renderGroupPanel is a group's right panel: who is in it, how it stands, and its chats.
func renderGroupPanel(c *ui.Context, s *State, g Group, cb Callbacks) {
	d, p := &s.Panel, cb.Palette
	ui.Column(c).Fill().MinWidth(0).Background(p.BgSidebar).Clip().Children(func() {
		ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(6).PaddingRight(6 + c.TitleBar().Right).Gap(2).Shrink(0).AlignItems(ui.Center).DragWindow().Children(func() {
			uikit.Button(c.Key("group-panel-home"), "Home", p, uikit.ButtonProps{Icon: icons.House, Variant: uikit.BtnGhost, Size: theme.SizeSM, Active: true, Label: "Group Home"})
			ui.Box(c).Grow(1)
			panelToggle(c, d, p)
		})
		theme.HDivider(c, p.BorderSubtle)
		ui.Row(c).FillWidth().Padding(14, 12, 12, 16).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
			s.GroupFaces(c, g, 36, p)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, g.Name).FontSize(theme.FontMD).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
				status := fmt.Sprintf("Idle · %d bots", len(g.Members))
				if RoomWorking(s.Room.Messages) {
					status = fmt.Sprintf("Working… · %d bots", len(g.Members))
				}
				ui.Text(c, status).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			})
			if panelIcon(c, "Edit group", icons.Gear, p) {
				s.editGroup(g)
			}
		})
		ui.Scroll(c.Key("group-panel-" + g.ID)).Fill().Children(func() {
			ui.Column(c).FillWidth().Padding(0, 8, 14, 8).Gap(2).Children(func() {
				panelHeading(c, "Chats", p)
				if groupPanelRow(c, "main-thread", "Main chat", s.ThreadID == "", p) {
					cb.OnRoom(g.ID, "", 0)
				}
				for i, t := range g.Threads {
					label := t.Title
					if label == "" {
						label = fmt.Sprintf("Chat %d", i+1)
					}
					if groupPanelRow(c, t.ID, label, t.ID == s.ThreadID, p) {
						cb.OnRoom(g.ID, t.ID, 0)
					}
				}
				if groupPanelRow(c, "add-thread", "+ New chat", false, p) && !s.Busy["thread"] {
					cb.OnThread(g)
				}
				panelHeading(c, "Members", p)
				for _, m := range g.Members {
					i := slices.IndexFunc(s.Bots, func(b Bot) bool { return b.ID == m.BotID })
					if i < 0 {
						continue
					}
					b := s.Bots[i]
					row := ui.ButtonBase(c.Key("member-"+b.ID)).FillWidth().Padding(5, 8).Radius(theme.RadiusMD).Label("Details of " + b.Name).Cursor(ui.CursorPointer)
					if row.Hovered() {
						row.Background(p.FillTertiary)
					}
					row.Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							botFace(c, b, p, 20).Radius(theme.RadiusSM)
							ui.Text(c, b.Name).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(theme.FontBase).TextColor(p.TextPrimary)
							if b.Paused {
								ui.Text(c, "Paused").FontSize(theme.FontSM).TextColor(p.TextMuted)
							}
						})
					})
					if row.Clicked() {
						s.ShowMember(b.ID)
					}
				}
			})
		})
	})
}

func panelHeading(c *ui.Context, title string, p theme.Palette) {
	ui.Text(c, title).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary).Padding(10, 8, 4, 8)
}

func groupPanelRow(c *ui.Context, id, label string, current bool, p theme.Palette) bool {
	row := ui.ButtonBase(c.Key(id)).FillWidth().Padding(6, 8).Radius(theme.RadiusMD).Label(label).Justify(ui.Start).Cursor(ui.CursorPointer)
	if current {
		row.Background(p.BgActive)
	} else if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Text(c, label).FontSize(theme.FontBase).TextColor(p.TextPrimary).SingleLine().Ellipsis("…").MinWidth(0)
	})
	return row.Clicked()
}

// Face draws a member's avatar; a bot no longer listed gets the plain agent mark.
func (s *State) Face(c *ui.Context, botID string, size float32, p theme.Palette) {
	b := Bot{ID: botID}
	if i := slices.IndexFunc(s.Bots, func(b Bot) bool { return b.ID == botID }); i >= 0 {
		b = s.Bots[i]
	}
	botFace(c, b, p, size).Radius(theme.RadiusSM).Clip()
}

// GroupFaces is a group's avatar: its first two members stacked, and how many more there are.
func (s *State) GroupFaces(c *ui.Context, g Group, size float32, p theme.Palette) {
	face := size * 0.68
	box := ui.Box(c).Size(size, size).Shrink(0)
	box.Children(func() {
		for i, m := range g.Members[:min(len(g.Members), 2)] {
			at := ui.Box(c.Key(i)).Absolute().Left(float32(i) * (size - face)).Top(float32(i) * (size - face) * 0.4)
			at.Children(func() { s.Face(c, m.BotID, face, p) })
		}
		if more := len(g.Members) - 2; more > 0 {
			ui.Row(c).Absolute().Left(size*0.12).Bottom(0).Height(size*0.36).PaddingX(3).Radius(theme.RadiusPill).
				Background(p.BgElevated).Border(1, p.BorderSubtle).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("+%d", more)).FontSize(max(size*0.24, 7)).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary).SingleLine()
			})
		}
	})
}

// renderGroupRow is a group in the sidebar, drawn as a bot's row: its faces, newest post and
// how long ago.
func renderGroupRow(c *ui.Context, s *State, g Group, cb Callbacks, current bool) {
	p := cb.Palette
	line, at := fmt.Sprintf("%d bots", len(g.Members)), int64(0)
	if l := g.Latest; l != nil {
		author := "You"
		if l.AuthorName != nil {
			author = *l.AuthorName
		}
		line, at = author+": "+strings.Join(strings.Fields(l.Text), " "), l.At
	}
	card := ui.Row(c.Key("group-card-" + g.ID)).FillWidth().AlignItems(ui.Center).Radius(theme.RadiusMD).PaddingRight(4)
	if current {
		card.Background(p.BgActive)
	} else if card.Hovered() {
		card.Background(p.FillTertiary)
	}
	card.Children(func() {
		row := ui.ButtonBase(c.Key("group-row-"+g.ID)).Grow(1).MinWidth(0).Padding(6, 4, 6, 8).Cursor(ui.CursorPointer).Label(g.Name)
		row.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				s.GroupFaces(c, g, 32, p)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
						ui.Text(c, g.Name).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
						renderAge(c, at, p)
					})
					ui.Text(c, line).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().MinWidth(0).Ellipsis("…")
				})
			})
		})
		if row.Clicked() && cb.OnRoom != nil {
			s.Page = ""
			cb.OnRoom(g.ID, "", 0)
			if cb.OnOpen != nil {
				cb.OnOpen()
			}
		}
	})
}

// groupSlots places the groups among the sidebar's bots as the list is sorted: by name, or by
// the newest post where it goes by activity. The result has, per entry index (len(entries) is
// the end), the groups shown before that entry.
func (s *State) groupSlots(entries []sidebarEntry, groups []Group) [][]Group {
	slots := make([][]Group, len(entries)+1)
	for _, g := range groups {
		at := 0
		switch s.view.order {
		case "":
			for at < len(entries) && strings.ToLower(entries[at].bot.Name) <= strings.ToLower(g.Name) {
				at++
			}
		case sortCustom:
		default:
			var posted int64
			if g.Latest != nil {
				posted = g.Latest.At
			}
			for at < len(entries) {
				e := entries[at]
				first := s.view.order == "Agent Activity" && (e.attention || e.running)
				if !first && e.recent < posted {
					break
				}
				at++
			}
		}
		slots[at] = append(slots[at], g)
	}
	return slots
}

// ReplyLabel names who answers the group's posts that mention no one.
func (s *State) ReplyLabel(g Group) string {
	switch g.ReplyMode.Kind {
	case "all":
		return "All bots"
	case "bot":
		if i := slices.IndexFunc(s.Bots, func(b Bot) bool { return b.ID == g.ReplyMode.BotID }); i >= 0 {
			return s.Bots[i].Name
		}
	}
	return "Only when mentioned"
}

// RenderReplyPicker is the group composer's "Replies:" control, laid out as Orca's: each
// member with its face, then All bots and Only when mentioned, the choice checked at the end.
func (s *State) RenderReplyPicker(c *ui.Context, g Group, p theme.Palette, enabled bool, onPick func(kind, botID string)) {
	menu := ui.MenuBase(c.Key("group-replies"), &s.ReplyMenu)
	label := s.ReplyLabel(g)
	trigger := menu.Trigger.Label("Replies: " + label).Tooltip("Who answers your messages").Disabled(!enabled).
		Height(theme.ControlSM).PaddingX(8).Gap(theme.Space1).Radius(theme.RadiusMD).AlignItems(ui.Center).
		MaxWidth(256).MinWidth(0).Shrink(1).Cursor(ui.CursorPointer)
	if s.ReplyMenu || trigger.Hovered() || trigger.FocusVisible() {
		trigger.Background(p.FillTertiary)
	}
	trigger.Children(func() {
		ui.Text(c, "Replies:").FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().Shrink(0)
		ui.Text(c, label).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
		ui.Icon(c, icons.ChevronDown).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
	})
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 224, p)
		ui.Text(c, "Who answers your messages").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).Padding(6, 8)
		row := func(key, name, botID string, on bool) bool {
			item := menu.RadioItem(on).Label(name).
				Height(theme.ControlMD).Shrink(0).PaddingX(10).Gap(6).Radius(theme.RadiusMD).
				AlignItems(ui.Center).AlignSelf(ui.Stretch).Transition(theme.MenuItemTransition)
			if item.Hovered() || item.Highlighted() || item.FocusVisible() {
				item.Background(p.BgMenuHover)
			}
			item.Children(func() {
				if botID != "" {
					s.Face(c.Key(key), botID, groupFacePickerSize, p)
				}
				ui.Text(c, name).FontSize(theme.FontBase).TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
				if on {
					ui.Icon(c, icons.Check).Size(16, 16).TextColor(p.TextPrimary).Shrink(0)
				}
			})
			return item.Clicked()
		}
		for _, m := range g.Members {
			if i := slices.IndexFunc(s.Bots, func(b Bot) bool { return b.ID == m.BotID }); i >= 0 {
				if row(m.BotID, s.Bots[i].Name, m.BotID, g.ReplyMode.Kind == "bot" && g.ReplyMode.BotID == m.BotID) {
					onPick("bot", m.BotID)
				}
			}
		}
		if row("all", "All bots", "", g.ReplyMode.Kind == "all") {
			onPick("all", "")
		}
		if row("mentions", "Only when mentioned", "", g.ReplyMode.Kind == "mentions") {
			onPick("mentions", "")
		}
	})
}

// groupFacePickerSize is a member's face in the Replies menu (Orca's size-5).
const groupFacePickerSize float32 = 20
