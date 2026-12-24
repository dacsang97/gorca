package bots

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// RenderSidebar shares the workspace column with Projects. Long bot lists scroll independently.
// active tells whether the Bots area shows.
func RenderSidebar(s *State, cb Callbacks, active func() bool) {
	cb.Embedded = uikit.Yes
	v := newView(s, cb)
	p := v.p
	count := v.read(func() int { return len(s.Bots) + len(s.Groups) })
	folded := v.read(func() bool { return s.Folded })
	// A folded header keeps only its title and faces, as the list's controls have nothing to act on.
	uikit.SectionHeaderFold("Bots", countText(count), p, uikit.SectionFold{
		Collapsed: folded,
		Label:     func() string { return choose(folded(), "Expand Bots", "Collapse Bots") },
		OnToggle: func() {
			v.change(func() {
				s.Folded = !s.Folded
				if s.Folded {
					s.SearchOpen, s.Search = false, ""
				}
				s.saveLayout(cb)
			})
		},
	}, func() { ui.Show(folded, func() { v.foldedPreview(active) }, v.collapseAll) },
		func() { ui.Show(rx.Not(folded), func() { v.headerActions(count) }) })

	const (
		nothing = iota
		unavailable
		empty
		list
	)
	ui.DynamicOn(v.read(func() int {
		switch {
		case s.Folded:
			return nothing
		case s.Unavailable != "":
			return unavailable
		case len(s.Bots)+len(s.Groups) == 0:
			return empty
		}
		return list
	}), func(body int) {
		switch body {
		case unavailable:
			v.action("enable-bots", "Enable Bots", v.busy("enable"), func() { cb.OnEnable() })
		case empty:
			v.firstBot()
		case list:
			// The sidebar's split owns this section's height; the list scrolls inside it.
			ui.ScrollView().Key("sidebar-bots").Style(fill, style.Grow(1), style.MinHeight(0)).Children(func() { v.list(active) })
		}
	})
}

// startBot opens the new bot's dialog, on its templates if asked.
func (v *view) startBot(panel string) func() {
	return func() {
		v.s.Folded = false
		v.s.StartNewBot()
		if panel != "" && v.s.NewBot != nil {
			v.s.NewBot.Panel = panel
		}
	}
}

// firstBot invites the owner to make a bot.
func (v *view) firstBot() {
	p := v.p
	ui.Column().Style(fill, style.Padding(4, 8, 8, 8)).Children(func() {
		ui.Column().Style(fill, style.Radius(theme.RadiusMD), style.Padding(10), style.Gap(6), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
			ui.Row().Style(fill, style.Align(style.Center)).Children(func() {
				ui.Text("Your AI teammate").Style(style.FontSize(theme.FontBase), semibold, style.TextColor(p.TextPrimary), grow, oneLine)
				for _, id := range []string{"A1", "E1", "M1"} {
					if pic := Picture("mascot:" + id); pic != nil {
						ui.Image(pic).Style(style.Width(19), style.Height(19))
					}
				}
			})
			ui.Text("Assign tasks or schedule work.").Style(v.small(p.TextMuted))
			uikit.Button("New bot", p, uikit.ButtonProps{Icon: icons.Plus, Variant: uikit.BtnPrimary, Size: theme.SizeSM, Block: true}).
				Key("sidebar-new-bot").OnClick(func() { v.change(v.startBot("")) })
		})
	})
}

// headerActions draws the Bots header's controls: options, search, templates and New.
func (v *view) headerActions(count func() int) {
	s, p := v.s, v.p
	some := func() bool { return count() > 0 }
	ui.Show(v.read(func() bool { return len(s.Bots) > 0 }), v.options)
	ui.Show(some, func() {
		uikit.ActionIcon(icons.Search, p, uikit.ActionIconProps{Title: "Search bots", BoxSize: theme.ControlSM, GlyphSize: 14, Active: v.read(func() bool { return s.SearchOpen })}).
			Key("bots-search").OnClick(func() { v.change(func() { s.SearchOpen, s.Search = !s.SearchOpen, "" }) })
	})
	ui.Show(v.read(func() bool { return s.Unavailable == "" }), func() {
		uikit.ActionIcon(icons.Layers, p, uikit.ActionIconProps{Title: "Bot templates", BoxSize: theme.ControlSM, GlyphSize: 14}).
			Key("browse-bot-templates").OnClick(func() { v.change(v.startBot("template")) })
		ui.Show(some, v.newMenu, func() { v.panelIcon("Create a bot", icons.Plus, v.startBot("")) })
	})
}

func (v *view) newMenu() {
	s, p, cb := v.s, v.p, v.cb
	open := ui.NewSignal(false)
	menu := ui.MenuBase(open)
	uikit.StyleActionIcon(menu.Trigger.Key("bots-add"), icons.Plus, p, uikit.ActionIconProps{Title: "New bot or group", BoxSize: theme.ControlSM, GlyphSize: 16, Active: open.Get})
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 222, p)
		row := func(icon *ui.SVG, label string, disabled func() bool, run func()) {
			uikit.MenuRow(menu, icon, label, "", false, disabled, p).OnClick(func() { v.change(run) })
		}
		row(icons.Bot, "New bot", nil, v.startBot(""))
		row(icons.Layers, "New group", v.read(func() bool { return len(s.Bots) < 2 }), func() {
			s.openPage("group")
			if cb.OnOpen != nil {
				cb.OnOpen()
			}
		})
		theme.HDivider(p.BorderSubtle)
		row(icons.Sparkles, "Browse templates", nil, v.startBot("template"))
		row(icons.Download, "Import from another app…", nil, v.startImport)
	})
}

// foldableBots are the bots whose row folds: one waiting to be imported or without a home has
// nothing under it.
func (s *State) foldableBots() []string {
	var ids []string
	for _, b := range s.Bots {
		if b.foldable() {
			ids = append(ids, b.ID)
		}
	}
	return ids
}

func (b Bot) foldable() bool { return b.Status != "imported" && b.Status != "home_missing" }

// collapseAll folds every bot's chats, as each bot's own arrow does, or unfolds them all once
// every one is folded. It hides during a search, which shows matches unfolded.
func (v *view) collapseAll() {
	s := v.s
	all := v.read(func() bool {
		return !slices.ContainsFunc(s.foldableBots(), func(id string) bool { return !s.Collapsed[id] })
	})
	ui.Show(v.read(func() bool { return !s.SearchOpen && len(s.foldableBots()) > 0 }), func() {
		uikit.ActionIcon(icons.ChevronsDownUp, v.p, uikit.ActionIconProps{
			Glyph:     func() *ui.SVG { return choose(all(), icons.ChevronsUpDown, icons.ChevronsDownUp) },
			TitleFunc: func() string { return choose(all(), "Expand all bots", "Collapse all bots") },
			BoxSize:   20, GlyphSize: 13,
		}).Key("bots-collapse-all").OnClick(func() {
			v.change(func() {
				fold := !ui.Untrack(all)
				for _, id := range s.foldableBots() {
					setFlag(&s.Collapsed, id, fold)
				}
				s.saveLayout(v.cb)
			})
		})
	})
}

// list is the groups and bots that match the search, each bot with its chats.
func (v *view) list(active func() bool) {
	s, cb := v.s, v.cb
	ago := newClock()
	type listRow struct {
		group bool
		id    string
		bot   botRow
		room  groupRow
	}
	// Groups stand among the bots where the sort puts them; visible are the bots as listed, which
	// moving one reorders.
	type listing struct {
		rows    []listRow
		visible []string
	}
	listed := rx.DeriveDeep(func() listing {
		ago.track()
		on := active()
		var groups []Group
		for _, g := range s.Groups {
			if strings.Contains(strings.ToLower(g.Name), s.query()) {
				groups = append(groups, g)
			}
		}
		entries := s.sidebarEntries(v.cb, on)
		slots := s.groupSlots(entries, groups)
		bots := v.botRows(on)
		var out listing
		at := 0
		groupsAt := func(i int) {
			for _, g := range slots[i] {
				out.rows = append(out.rows, listRow{group: true, id: g.ID, room: s.groupRow(g, on, v.cb)})
			}
		}
		for i, e := range entries {
			groupsAt(i)
			out.visible = append(out.visible, e.bot.ID)
			if at < len(bots) && bots[at].id == e.bot.ID {
				out.rows = append(out.rows, listRow{id: e.bot.ID, bot: bots[at]})
				at++
			}
		}
		groupsAt(len(entries))
		return out
	}, &s.Rev)
	rows := rx.DeriveDeep(func() []listRow { return listed.Get().rows })
	visible := func() []string { return listed.Peek().visible }
	ui.Column().Style(fill, style.Padding(4, 8, 8, 8), style.Gap(4)).Children(func() {
		ui.Show(func() bool { s.Rev.Track(); return s.SearchOpen || !rx.On(cb.Embedded) }, func() {
			v.input(func() string { return s.Search }, func(q string) { s.Search = q }, uikit.InputProps{Label: "Search bots and chats", Placeholder: "Search bots and chats", Clearable: true, Variant: uikit.FieldSidebarSearch}).Key("bot-search")
		})
		type key struct {
			group bool
			id    string
		}
		ui.ForStore(rows, func(r listRow) key { return key{r.group, r.id} }, func(row *ui.Store[listRow]) {
			if row.Peek().group {
				v.groupRow(func() groupRow { return row.Get().room }, ago)
				return
			}
			bot := func() botRow { return row.Get().bot }
			v.botRow(bot, ago, visible)
			ui.Show(func() bool { return bot().expanded }, func() { v.botChats(bot, ago) })
		})
		ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
			ui.Show(v.read(func() bool { return s.view.hidePaused || s.view.hideSleeping }), func() {
				v.action("clear-bot-filters", "Clear bot filters", nil, func() {
					s.view.hidePaused, s.view.hideSleeping = false, false
					s.saveLayout(cb)
				})
			})
			ui.Text("No matches").Style(v.small(v.p.TextMuted))
		})
	})
}

func (s *State) query() string { return strings.ToLower(strings.TrimSpace(s.Search)) }

// openBot selects a bot and has its page show.
func (v *view) openBot(id string) {
	v.s.Page = ""
	if v.cb.OnSelect != nil {
		v.cb.OnSelect(id)
	}
	if v.cb.OnOpen != nil {
		v.cb.OnOpen()
	}
}

// openChat shows one of a bot's chats; the Home Chat is the bot's own page.
func (v *view) openChat(botID, id string, home bool) {
	v.openBot(botID)
	v.s.Tab, v.s.ChatID = TabChat, choose(home, "", id)
}

// foldedPreview keeps every bot in reach while Bots is folded: one face per bot, bots that
// need you first, then working ones, ties in the list's order. Each face opens its bot; one that
// needs you wears a warning ring.
func (v *view) foldedPreview(active func() bool) {
	type preview struct {
		id, label string
		face      face
		attention bool
	}
	rank := func(e sidebarEntry) int {
		switch {
		case e.attention:
			return 0
		case e.running:
			return 1
		}
		return 2
	}
	faces := rx.DeriveDeep(func() []preview {
		entries := v.s.sidebarEntries(v.cb, active())
		slices.SortStableFunc(entries, func(a, b sidebarEntry) int { return rank(a) - rank(b) })
		faces := make([]preview, len(entries))
		for i, e := range entries {
			status := "Idle"
			switch {
			case e.attention:
				status = "Needs you"
			case e.running:
				status = "Working"
			case e.bot.Paused:
				status = "Paused"
			}
			faces[i] = preview{e.bot.ID, e.bot.Name + " · " + status, faceOf(e.bot), e.attention}
		}
		return faces
	}, &v.s.Rev)
	ring := func(col style.Color) style.Attr { return style.Of(style.BorderWidth(1.5), style.BorderColor(col)) }
	ui.Row().Key("bots-folded-preview").Style(style.Gap(3), style.Align(style.Center), grow, style.Overflow(style.Clip), style.Padding(0, 0, 0, 2)).Children(func() {
		ui.ForStore(faces, func(f preview) string { return f.id }, func(row *ui.Store[preview]) {
			label := func() string { return row.Get().label }
			id := row.Peek().id
			ui.ButtonBase().Key("bot-face-"+id).Label(label).Tooltip(label).
				Style(square(20), style.Radius(10), style.Cursor(style.CursorPointer), style.Hover(ring(v.p.BorderStrong)),
					style.When(func() bool { return row.Get().attention }, ring(v.p.Warning), style.Hover(ring(v.p.Warning)))).
				OnClick(func() { v.change(func() { v.openBot(id) }) }).
				Children(func() { v.botFace(func() face { return row.Get().face }, 16).Style(style.Radius(8)) })
		})
	})
}

// newChat starts a chat with a bot of the list.
func (v *view) newChat(row func() botRow) {
	at := row()
	b := v.s.byID(at.id)
	if b == nil || v.cb.OnNewChat == nil {
		return
	}
	bot := *b
	if !at.current {
		v.openBot(bot.ID)
	}
	v.cb.OnNewChat(bot)
}
