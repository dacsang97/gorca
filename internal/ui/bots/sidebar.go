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
	folded := v.read(func() bool { return s.Folded })
	// A folded header keeps only its title and faces, as the list's controls have nothing to act on.
	uikit.SidebarSectionHeader(p, uikit.SidebarHeader{
		Title: func() string { return "Bots" }, Fold: &uikit.SectionFold{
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
		}, Accessory: func() { ui.Show(folded, func() { v.foldedPreview(active) }, v.collapseAll) },
		Quiet: func() {
			ui.Show(v.read(func() bool { return !s.Folded && len(s.Bots) > 0 }), v.options)
		},
		Actions: func() { ui.Show(rx.Not(folded), v.headerActions) },
	})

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
	ui.Column().Style(fill, style.Padding(4, uikit.SidebarInset, 6, uikit.SidebarInset)).Children(func() {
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

// headerActions draws the Bots header's lasting controls: search and New.
func (v *view) headerActions() {
	s, p := v.s, v.p
	ui.Show(v.read(func() bool { return len(s.Bots)+len(s.Groups) > 0 }), func() {
		uikit.HeaderIcon(icons.Search, p, uikit.ActionIconProps{Title: "Search bots", Active: v.read(func() bool { return s.SearchOpen })}).
			Key("bots-search").OnClick(func() { v.change(func() { s.SearchOpen, s.Search = !s.SearchOpen, "" }) })
	})
	ui.Show(v.read(func() bool { return s.Unavailable == "" }), v.newMenu)
}

func (v *view) newMenu() {
	s, p, cb := v.s, v.p, v.cb
	open := ui.NewSignal(false)
	menu := ui.MenuBase(open)
	uikit.StyleHeaderIcon(menu.Trigger.Key("bots-add"), icons.Plus, p, uikit.ActionIconProps{Title: "New bot, group or folder", Active: open.Get})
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
		row(icons.FolderPlus, "New folder", v.read(func() bool { return len(s.Bots)+len(s.Groups) == 0 }), func() { s.newFolder() })
		theme.HDivider(p.BorderSubtle)
		row(icons.Sparkles, "Browse templates", nil, v.startBot("template"))
		if cb.OnImportFile != nil {
			row(icons.FilePlus, "Import from file…", nil, cb.OnImportFile)
		}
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
		uikit.CollapseAllIcon(v.p, all, func() string { return choose(all(), "Expand all bots", "Collapse all bots") }).Key("bots-collapse-all").OnClick(func() {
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

// listRow is a row of the list: a folder, a group, or a bot with its chats.
type listRow struct {
	key    string
	in     string // the folder it shows in
	bot    botRow
	room   groupRow
	folder folderRow
}

// listing is the rows that show, and every row as arranged, which moving one reorders.
type listing struct {
	rows []listRow
	at   arrangement
}

func (v *view) listing(on bool) listing {
	s, query := v.s, v.s.query()
	out := listing{at: s.arrange(s.sidebarEntries(v.cb, on), s.Groups)}
	found := map[string]listRow{}
	for _, b := range v.botRows(on) {
		found[b.id] = listRow{key: b.id, bot: b}
	}
	for _, g := range s.Groups {
		if strings.Contains(strings.ToLower(g.Name), query) {
			found[groupKey(g.ID)] = listRow{key: groupKey(g.ID), room: s.groupRow(g, on, v.cb)}
		}
	}
	for _, key := range out.at.root {
		id, isFolder := strings.CutPrefix(key, folderKeyPrefix)
		if !isFolder {
			if row, ok := found[key]; ok {
				out.rows = append(out.rows, row)
			}
			continue
		}
		var members []listRow
		for _, member := range out.at.members[id] {
			if row, ok := found[member]; ok {
				row.in = id
				members = append(members, row)
			}
		}
		// A search shows what it finds, also in a folded folder.
		if query != "" && len(members) == 0 {
			continue
		}
		folder := newFolderRow(*s.folder(id), members, query != "")
		out.rows = append(out.rows, listRow{key: key, folder: folder})
		if folder.open() {
			out.rows = append(out.rows, members...)
		}
	}
	return out
}

// list is the folders, groups and bots that match the search, each bot with its chats.
func (v *view) list(active func() bool) {
	s, cb := v.s, v.cb
	ago := newClock()
	listed := rx.DeriveDeep(func() listing { ago.track(); return v.listing(active()) }, &s.Rev)
	rows := rx.DeriveDeep(func() []listRow { return listed.Get().rows })
	at := func() arrangement { return listed.Peek().at }
	ui.Column().Style(fill, style.Padding(0, uikit.SidebarInset, 4, uikit.SidebarInset), style.Gap(2)).Children(func() {
		ui.Show(func() bool { s.Rev.Track(); return s.SearchOpen || !rx.On(cb.Embedded) }, func() {
			v.input(func() string { return s.Search }, func(q string) { s.Search = q }, uikit.InputProps{Label: "Search bots and chats", Placeholder: "Search bots and chats", Clearable: true, Variant: uikit.FieldSidebarSearch}).Key("bot-search")
		})
		ui.ForStore(rows, func(r listRow) string { return r.key }, func(row *ui.Store[listRow]) {
			key := row.Peek().key
			switch {
			case isFolderKey(key):
				v.folderRow(func() folderRow { return row.Get().folder }, ago, at)
				return
			case strings.HasPrefix(key, groupKeyPrefix):
				v.inFolder(func() bool { return row.Get().in != "" }, func() {
					v.groupRow(func() groupRow { return row.Get().room }, ago, at)
				})
				return
			}
			v.inFolder(func() bool { return row.Get().in != "" }, func() {
				bot := func() botRow { return row.Get().bot }
				v.botRow(bot, ago, at)
				ui.Show(func() bool { return len(bot().chats)+len(bot().older) > 0 }, func() { v.botChats(bot, ago) })
			})
		})
		ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
			ui.Show(v.read(func() bool { return s.view.hidePaused || s.view.hideSleeping }), func() {
				v.action("clear-bot-filters", "Clear bot filters", nil, func() {
					s.view.hidePaused, s.view.hideSleeping = false, false
					s.saveLayout(cb)
				})
			})
			ui.Text("No matches").Style(style.Padding(6, 8), v.small(v.p.TextMuted))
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
	ui.Row().Key("bots-folded-preview").Style(style.Gap(3), style.Align(style.Center), style.MinWidth(0), style.Overflow(style.Clip), style.Padding(0, 0, 0, 2)).Children(func() {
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
