package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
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

// groupDetail is the open group's page: its chat under its tab, and its right panel.
func (v *view) groupDetail() {
	s, d, p := v.s, &v.s.Panel, v.p
	id := s.GroupID
	d.own("group:" + id)
	problem := v.read(func() string { return strings.TrimSpace(s.ActionError) })
	notice := rx.Derive(func() ActionNotice {
		if problem() == "" {
			return ActionNotice{}
		}
		g := s.OpenGroup()
		b := Bot{MachineID: g.MachineID, MachineName: g.MachineName}
		return FormatActionProblem(&b, "", problem())
	}, &s.Rev)
	const (
		opening = iota
		failed
		open
	)
	v.split(v.groupTabs, func() {
		ui.DynamicOn(func() uikit.Tone {
			if problem() == "" {
				return -1
			}
			return notice.Get().Tone
		}, func(tone uikit.Tone) {
			if tone < 0 {
				return
			}
			uikit.Alert(
				func() string { return notice.Get().Title },
				p,
				uikit.AlertProps{
					Tone:        tone,
					Flush:       true,
					Description: func() string { return notice.Get().Description },
					OnDismiss: func() {
						v.change(func() { s.ActionError = "" })
					},
				},
			)
		})
		ui.DynamicOn(v.read(func() int {
			switch {
			case s.Room.Group.ID == id:
				return open
			case s.ActionError != "":
				return failed
			}
			return opening
		}), func(state int) {
			switch state {
			case failed:
				uikit.EmptyState(icons.Bot, "Unable to load group", "", "Retry", p, func() {
					v.change(func() { v.cb.OnRoom(s.GroupID, s.ThreadID, 0) })
				})
			case opening:
				uikit.EmptyState(icons.LoaderCircle, "Opening group…", "", "", p, nil)
			default:
				if v.cb.RenderRoom != nil {
					v.cb.RenderRoom(s.OpenGroup())
				}
			}
		})
	}, func() {
		type side struct {
			member, itemBot string
			item            int
		}
		ui.DynamicOn(v.read(func() side {
			if d.member == "" && s.itemNumbered(d.itemBot, d.item) != nil {
				return side{itemBot: d.itemBot, item: d.item}
			}
			return side{member: d.member}
		}), func(at side) {
			switch {
			case at.item != 0:
				v.groupItem(at.itemBot, at.item)
			case at.member != "":
				v.memberPanel(at.member)
			default:
				v.groupPanel()
			}
		})
	})
}

// groupItem is a member's item in the group's own panel.
func (v *view) groupItem(botID string, number int) {
	ui.Column().Style(fill, style.Height(style.Fill), style.MinWidth(0), style.Background(v.p.BgSidebar), style.Overflow(style.Clip)).Children(func() {
		v.groupPanelTabs()
		v.aboutID(botID).itemPage(number)
	})
}

// groupPanelTabs heads the group's panel.
func (v *view) groupPanelTabs() {
	p, titleBar := v.p, ui.Current().TitleBar()
	ui.Row().Style(fill, style.Height(theme.HeaderH), style.PaddingLeft(6), style.PaddingRight(func() float32 { return 6 + titleBar.Get().Right }), style.Gap(2), style.NoShrink(true), style.Align(style.Center)).DragWindow().Children(func() {
		uikit.Button("Home", p, uikit.ButtonProps{Icon: icons.House, Variant: uikit.BtnGhost, Size: theme.SizeSM, Active: uikit.Yes, Label: "Group Home"}).
			OnClick(func() { v.change(v.s.Panel.home) })
		ui.Box().Style(style.Grow(1))
		v.panelToggle()
	})
	theme.HDivider(p.BorderSubtle)
}

// ShowMember shows a member's details in the group's right panel, opening the panel; "" goes
// back to the group's own. A bot that is gone shows nothing new.
func (s *State) ShowMember(botID string) {
	d := &s.Panel
	if botID != "" && !slices.ContainsFunc(s.Bots, func(b Bot) bool { return b.ID == botID }) {
		return
	}
	defer s.Rev.Touch()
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

// RoomMembers are the members of one of the group's chats: its original room, or a thread.
func (g Group) RoomMembers(thread string) []GroupMember {
	if thread == "" {
		return g.Members
	}
	for _, t := range g.Threads {
		if t.ID == thread {
			return t.Members
		}
	}
	return nil
}

// Responder is the one member a post saying draft in thread would ask, picked as the daemon
// picks: those @named, else by the reply mode, else the first. False when several would answer.
func (s *State) Responder(g Group, thread, draft string) (GroupMember, Bot, bool) {
	members := g.RoomMembers(thread)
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
		case g.ReplyMode.Kind == "only-mentions":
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

// memberPanel is a member's own right panel, inside the group. What would open in the centre
// goes to the bot's chat, as the group has no place for it.
func (v *view) memberPanel(id string) {
	p := v.p
	ui.DynamicOn(v.read(func() bool { return v.s.byID(id) != nil }), func(listed bool) {
		if !listed {
			ui.Column().Style(fill, style.Height(style.Fill), style.MinWidth(0), style.Background(p.BgSidebar)).Children(func() {
				v.memberCrumb("")
				v.panelNote("This bot is no longer here.")
			})
			return
		}
		of := v.aboutID(id)
		open := func() { v.openBot(id) }
		cb := of.cb
		if inner := v.cb.OnNewChat; inner != nil {
			cb.OnNewChat = func(bot Bot) { open(); inner(bot) }
		}
		if inner := v.cb.OnOpenFile; inner != nil {
			cb.OnOpenFile = func(bot Bot, file string) { open(); inner(bot, file) }
		}
		if inner := v.cb.OnTab; inner != nil {
			cb.OnTab = func(tab int) { open(); inner(tab) }
		}
		of.cb = cb
		of.rightPanel()
	})
}

// memberCrumb is the way back from a member's details: "Group / Bot", and to its chat.
func (v *view) memberCrumb(botID string) {
	s, p := v.s, v.p
	title := v.read(func() string {
		title := s.OpenGroup().Name
		if b := s.byID(botID); b != nil {
			title += " / " + b.Name
		}
		return title
	})
	ui.Row().Key("member-crumb").Style(fill, style.Padding(6, 8), style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		v.panelIcon("Back to group", icons.ArrowLeft, func() { s.ShowMember("") })
		ui.Text(title).Style(style.FontSize(theme.FontBase), semibold, style.TextColor(p.TextPrimary), grow, oneLine)
		if botID != "" {
			uikit.Button("Open chat", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Key("member-chat").Style(style.NoShrink(true)).
				OnClick(func() { v.change(func() { v.openBot(botID) }) })
		}
	})
	ui.Show(v.read(func() bool {
		return botID != "" && !slices.ContainsFunc(s.OpenGroup().Members, func(m GroupMember) bool { return m.BotID == botID })
	}), func() { v.panelNote("No longer in this group.") })
}

func (v *view) groupTabs() {
	s, d, cb := v.s, &v.s.Panel, v.cb
	id := s.GroupID
	leaf := func() splittree.Node {
		s.Rev.Track()
		return splittree.Node{PaneID: "group-" + id, Tabs: []splittree.Tab{{ID: "room-" + id, Kind: splittree.TabChat, Title: s.OpenGroup().Name}}}
	}
	tabstrip.Render(leaf, d.strip, tabstrip.Callbacks{
		Palette:  v.p,
		CanClose: func(splittree.Tab) bool { return false },
		NewTab: func() tabstrip.Launcher {
			return tabstrip.Launcher{Create: []tabstrip.LauncherAction{
				{ID: "chat", Label: "New chat", Icon: icons.MessageSquare, Run: func() {
					if !s.Busy["thread"] {
						v.change(func() { cb.OnThread(s.OpenGroup()) })
					}
				}},
				{ID: "edit", Label: "Edit group", Icon: icons.Gear, Run: func() { v.change(func() { s.editGroup(s.OpenGroup()) }) }},
				{ID: "back", Label: "Back to workspace", Icon: icons.ArrowLeft, Run: cb.OnBack},
				{ID: "refresh", Label: "Refresh", Icon: icons.Refresh, Run: cb.OnRefresh},
			}}
		},
		Trailing: func() {
			ui.Show(v.read(func() bool { return d.Hidden }), v.panelToggle)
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

// groupPanel is a group's right panel: who is in it, how it stands, and its chats.
func (v *view) groupPanel() {
	s, p := v.s, v.p
	ui.Column().Style(fill, style.Height(style.Fill), style.MinWidth(0), style.Background(p.BgSidebar), style.Overflow(style.Clip)).Children(func() {
		v.groupPanelTabs()
		ui.Row().Style(fill, style.Padding(14, 12, 12, 16), style.Gap(10), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			v.groupFaces(s.GroupID, 36)
			ui.Column().Style(grow, style.Gap(3)).Children(func() {
				ui.Text(v.read(func() string { return s.OpenGroup().Name })).Style(style.FontSize(theme.FontMD), semibold, style.TextColor(p.TextPrimary), oneLine)
				ui.Text(v.read(func() string {
					g := s.OpenGroup()
					var parts []string
					asking, working := s.groupStanding(g, v.cb)
					if asking > 0 {
						parts = append(parts, asksText(asking))
					}
					if working > 0 {
						parts = append(parts, fmt.Sprintf("%d working", working))
					}
					if len(parts) == 0 {
						parts = append(parts, choose(RoomWorking(s.Room.Messages), "Working…", "Idle"))
					}
					return strings.Join(append(parts, fmt.Sprintf("%d bots", len(g.Members))), " · ")
				})).Style(v.small(p.TextMuted), oneLine)
			})
			v.panelIcon("Edit group", icons.Gear, func() { s.editGroup(s.OpenGroup()) })
		})
		ui.ScrollView().Key("group-panel-"+s.GroupID).Style(fill, style.Height(style.Fill)).Children(func() {
			ui.Column().Style(fill, style.Padding(0, 8, 14, 8), style.Gap(2)).Children(func() {
				v.panelHeading("Chats")
				v.groupPanelRow("main-thread", rx.Const("Main chat"), v.read(func() bool { return s.ThreadID == "" }), func() { v.cb.OnRoom(s.GroupID, "", 0) })
				type thread struct{ id, label string }
				threads := rx.DeriveDeep(func() []thread {
					var rows []thread
					for i, t := range s.OpenGroup().Threads {
						rows = append(rows, thread{t.ID, choose(t.Title == "", fmt.Sprintf("Chat %d", i+1), t.Title)})
					}
					return rows
				}, &s.Rev)
				ui.For(threads, func(t thread) string { return t.id + "\x00" + t.label }, func(t thread) {
					v.groupPanelRow(t.id, rx.Const(t.label), v.read(func() bool { return s.ThreadID == t.id }), func() { v.cb.OnRoom(s.GroupID, t.id, 0) })
				})
				v.groupPanelRow("add-thread", rx.Const("+ New chat"), rx.Const(false), func() {
					if !s.Busy["thread"] {
						v.cb.OnThread(s.OpenGroup())
					}
				})
				v.panelHeading("Members")
				type member struct {
					id, name string
					face     face
					paused   bool
					standing standing
				}
				members := rx.DeriveDeep(func() []member {
					var rows []member
					for _, m := range s.OpenGroup().Members {
						if b := s.byID(m.BotID); b != nil {
							rows = append(rows, member{b.ID, b.Name, faceOf(*b), b.Paused, s.standing(*b, v.cb)})
						}
					}
					return rows
				}, &s.Rev)
				ui.For(members, func(m member) member { return m }, func(m member) {
					ui.ButtonBase().Key("member-"+m.id).Label("Details of "+m.name).
						Style(fill, style.Padding(5, 8), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer), v.hoverFill()).
						OnClick(func() { v.change(func() { s.ShowMember(m.id) }) }).
						Children(func() {
							ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
								v.botFace(func() face { return m.face }, 20).Style(style.Radius(theme.RadiusSM))
								ui.Text(m.name).Style(grow, oneLine, style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
								switch {
								case m.standing == botAsking:
									ui.Text("Needs you").Style(v.small(p.Warning), style.NoShrink(true))
								case m.standing == botWorking:
									ui.Text("Working…").Style(v.small(p.TextMuted), style.NoShrink(true))
								case m.paused:
									ui.Text("Paused").Style(v.small(p.TextMuted), style.NoShrink(true))
								}
								v.standingMark(rx.Const(m.standing), "Needs you")
							})
						})
				})
			})
		})
	})
}

func (v *view) panelHeading(title string) {
	ui.Text(title).Style(style.FontSize(theme.FontSM), semibold, style.TextColor(v.p.TextSecondary), style.Padding(10, 8, 4, 8))
}

func (v *view) groupPanelRow(id string, label func() string, current func() bool, run func()) {
	p := v.p
	lit := style.Background(p.BgActive)
	ui.ButtonBase().Key(id).Label(label).
		Style(fill, style.Padding(6, 8), style.Radius(theme.RadiusMD), style.Justify(style.Start), style.Cursor(style.CursorPointer), v.hoverFill(),
			style.When(current, lit, style.Hover(lit))).
		OnClick(func() { v.change(run) }).
		Children(func() {
			ui.Text(label).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary), oneLine, style.MinWidth(0))
		})
}

func (s *State) groupByID(id string) Group {
	if s.Room.Group.ID == id {
		return s.Room.Group
	}
	if i := slices.IndexFunc(s.Groups, func(g Group) bool { return g.ID == id }); i >= 0 {
		return s.Groups[i]
	}
	return Group{ID: id}
}

// Face makes a member's avatar; a bot no longer listed gets the plain agent mark.
func (s *State) Face(botID string, size float32, p theme.Palette) {
	v := newView(s, Callbacks{Palette: p})
	v.botFace(v.read(func() face {
		if b := s.byID(botID); b != nil {
			return faceOf(*b)
		}
		return face{}
	}), size).Style(style.Radius(theme.RadiusSM), style.Overflow(style.Clip))
}

// GroupFaces is a group's avatar: its first two members stacked, and how many more there are.
func (s *State) GroupFaces(groupID string, size float32, p theme.Palette) {
	newView(s, Callbacks{Palette: p}).groupFaces(groupID, size)
}

func (v *view) groupFaces(groupID string, size float32) {
	s, p := v.s, v.p
	face := size * 0.68
	ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true)).Children(func() {
		v.remade(func() string { return fmt.Sprint(s.groupByID(groupID).Members) }, func() {
			members := s.groupByID(groupID).Members
			for i, m := range members[:min(len(members), 2)] {
				ui.Box().Style(style.Position(style.Absolute), style.Left(float32(i)*(size-face)), style.Top(float32(i)*(size-face)*0.4)).Children(func() {
					s.Face(m.BotID, face, p)
				})
			}
			if more := len(members) - 2; more > 0 {
				ui.Row().Style(style.Position(style.Absolute), style.Left(size*0.12), style.Bottom(0), style.Height(size*0.36), style.Padding(0, 3), style.Radius(theme.RadiusPill),
					style.Background(p.BgElevated), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Align(style.Center)).Children(func() {
					ui.Text(fmt.Sprintf("+%d", more)).Style(style.FontSize(max(size*0.24, 7)), semibold, style.TextColor(p.TextSecondary), style.SingleLine(true))
				})
			}
		})
	})
}

// asksText says how many of a group's bots wait for the owner.
func asksText(n int) string { return choose(n == 1, "1 needs you", fmt.Sprintf("%d need you", n)) }

// groupRow is what the sidebar shows of a group: its newest post and how long ago, and what its
// members are at.
type groupRow struct {
	id, name, line, host string
	at                   int64
	current              bool
	asking, working      int
}

func (r groupRow) standing() standing {
	switch {
	case r.asking > 0:
		return botAsking
	case r.working > 0:
		return botWorking
	}
	return botIdle
}

func (s *State) groupRow(g Group, active bool, cb Callbacks) groupRow {
	var host string
	if g.MachineID != "" {
		host = g.MachineName
		if host == "" {
			host = "Remote"
		}
	}
	row := groupRow{id: g.ID, name: g.Name, host: host, line: fmt.Sprintf("%d bots", len(g.Members)), current: active && s.Page == "" && s.GroupID == g.ID}
	row.asking, row.working = s.groupStanding(g, cb)
	if l := g.Latest; l != nil {
		author := "You"
		if l.AuthorName != nil {
			author = *l.AuthorName
		}
		row.line, row.at = author+": "+strings.Join(strings.Fields(l.Text), " "), l.At
	}
	return row
}

// renderGroupRow is a group in the sidebar, drawn as a bot's row.
func (v *view) groupRow(row func() groupRow, ago clock) {
	p, id := v.p, ui.Untrack(row).id
	name := func() string { return row().name }
	active := style.Background(p.BgActive)
	ui.Row().Key("group-card-"+id).Style(fill, style.Align(style.Center), style.Radius(theme.RadiusMD), style.Padding(0, 4, 0, 0), v.hoverFill(),
		style.When(func() bool { return row().current }, active, style.Hover(active))).Children(func() {
		ui.ButtonBase().Key("group-row-"+id).Label(name).Style(grow, style.Padding(6, 4, 6, 8), style.Cursor(style.CursorPointer)).
			OnClick(func() {
				v.change(func() {
					if v.cb.OnRoom == nil {
						return
					}
					v.s.Page = ""
					v.cb.OnRoom(id, "", 0)
					if v.cb.OnOpen != nil {
						v.cb.OnOpen()
					}
				})
			}).
			Children(func() {
				ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
					v.groupFaces(id, 32)
					ui.Column().Style(grow, style.Gap(2)).Children(func() {
						ui.Row().Style(fill, style.Align(style.Center), style.Gap(4)).Children(func() {
							ui.Text(name).Style(grow, oneLine, style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary))
							v.age(ago, func() int64 { return row().at })
						})
						ui.Row().Style(fill, style.Align(style.Center), style.Gap(4)).Children(func() {
							ui.Show(func() bool { return row().host != "" }, func() {
								ui.Row().Style(style.Align(style.Center), style.Gap(3), style.NoShrink(true)).Children(func() {
									ui.Icon(icons.Server).Style(square(11), style.TextColor(p.TextMuted))
									ui.Text(func() string { return row().host }).Style(v.small(p.TextMuted), style.NoShrink(true))
								})
							})
							ui.Text(func() string { return row().line }).Style(v.small(p.TextMuted), oneLine, grow, style.MinWidth(0))
						})
					})
				})
			})
		v.standingMark(func() standing { return row().standing() }, func() string { return asksText(row().asking) })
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
	case "only-mentions":
		return replyOnlyMentions
	case "bot":
		if b := s.byID(g.ReplyMode.BotID); b != nil {
			return b.Name
		}
	}
	return replyMentions
}

// AudienceLabel names who a draft in thread will reach, reflecting live @mentions when present.
func (s *State) AudienceLabel(g Group, thread, draft string) string {
	trimmed := strings.TrimSpace(draft)
	if trimmed == "" || !strings.Contains(trimmed, "@") {
		return s.ReplyLabel(g)
	}
	members := g.RoomMembers(thread)
	names := make([]orcarpc.MentionName, 0, len(members))
	for _, m := range members {
		if b := s.byID(m.BotID); b != nil {
			names = append(names, orcarpc.MentionName{ID: m.BotID, Name: b.Name})
		}
	}
	mentions := orcarpc.FindMentions(trimmed, names)
	var ids []string
	for _, mention := range mentions {
		if mention.Everyone {
			if len(mention.IDs) > 0 {
				return "Correct mention"
			}
			return "All bots"
		}
		for _, id := range mention.IDs {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 1 {
		if b := s.byID(ids[0]); b != nil {
			return b.Name
		}
	}
	if len(ids) > 1 {
		return fmt.Sprintf("%d bots", len(ids))
	}
	if strings.HasPrefix(trimmed, "@") && strings.ContainsAny(trimmed, " \t\n") {
		return "Correct mention"
	}
	return s.ReplyLabel(g)
}

// replyMentions names the "mentions" mode: a post that names no one asks the room's first member.
const (
	replyMentions     = "Mentions, else first bot"
	replyOnlyMentions = "Only when mentioned"
)

// RenderReplyPicker is the group composer's "Replies:" control, laid out as Orca's: each member
// with its face, then All bots and the mentions modes, the choice checked at the end. group is
// followed. When draft is supplied, the trigger reflects live @mentions in the composer.
func (s *State) RenderReplyPicker(group func() Group, p theme.Palette, disabled func() bool, onPick func(kind, botID string), draft ...func() string) {
	open := ui.NewSignal(false)
	menu := ui.MenuBase(open)
	label := func() string {
		s.Rev.Track()
		g := group()
		if len(draft) > 0 && draft[0] != nil {
			return s.AudienceLabel(g, s.ThreadID, draft[0]())
		}
		return s.ReplyLabel(g)
	}
	lit := style.Background(p.FillTertiary)
	menu.Trigger.Label(func() string { return "Replies: " + label() }).Tooltip("Who answers your messages").Disabled(disabled).
		Style(style.Height(theme.ControlSM), style.Padding(0, 8), style.Gap(theme.Space1), style.Radius(theme.RadiusMD), style.Align(style.Center),
			style.MaxWidth(256), style.MinWidth(0), style.Shrink(1), style.Cursor(style.CursorPointer),
			style.Hover(lit), style.FocusVisible(lit), style.When(open, lit)).
		Children(func() {
			ui.Text("Replies:").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
			ui.Text(label).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary), oneLine, style.Shrink(1), style.MinWidth(0))
			ui.Icon(icons.ChevronDown).Style(square(12), style.TextColor(p.TextMuted))
		})
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 224, p)
		ui.Text("Who answers your messages").Style(style.FontSize(theme.FontSM), semibold, style.TextColor(p.TextMuted), style.Padding(6, 8))
		g := ui.Untrack(group)
		lit := style.Background(p.BgMenuHover)
		current := g.ReplyMode.Kind
		if current == "bot" {
			current += ":" + g.ReplyMode.BotID
		}
		chosen := ui.NewSignal(current)
		row := func(name, value, botID string, pick func()) {
			item := menu.RadioItem(chosen, value).Label(name)
			item.Style(style.Height(theme.ControlMD), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Radius(theme.RadiusMD),
				style.Align(style.Center), style.AlignSelf(style.Stretch), theme.MenuItemTransition, style.Hover(lit), style.FocusVisible(lit)).
				OnClick(pick).
				Children(func() {
					if botID != "" {
						s.Face(botID, groupFacePickerSize, p)
					}
					ui.Text(name).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary), grow, oneLine)
					if value == current {
						ui.Icon(icons.Check).Style(square(16), style.TextColor(p.TextPrimary))
					}
				})
		}
		for _, m := range g.Members {
			if b := s.byID(m.BotID); b != nil {
				row(b.Name, "bot:"+m.BotID, m.BotID, func() { onPick("bot", m.BotID) })
			}
		}
		row("All bots", "all", "", func() { onPick("all", "") })
		row(replyMentions, "mentions", "", func() { onPick("mentions", "") })
		row(replyOnlyMentions, "only-mentions", "", func() { onPick("only-mentions", "") })
	})
}

// groupFacePickerSize is a member's face in the Replies menu (Orca's size-5).
const groupFacePickerSize float32 = 20
