package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const sidebarFolderIndent = 12

// folderRow is what the list shows of a folder.
type folderRow struct {
	id, name, icon, color string
	folded, searching     bool
	line                  string
	asking                int    // members that wait for the owner
	next                  string // the first of them
	working, current      bool
	empty, hidden         bool // no member shows; those it has are hidden by the options
}

// open tells whether the folder's members show: a search shows them also in a folded one.
func (r folderRow) open() bool { return !r.folded || r.searching }

func newFolderRow(f BotFolder, members []listRow, searching bool) folderRow {
	row := folderRow{id: f.ID, name: f.Name, icon: f.Icon, color: f.Color, folded: f.Folded, searching: searching, empty: len(members) == 0}
	row.hidden = row.empty && len(f.Keys) > 0
	noun := "bot"
	for _, m := range members {
		asks, working, current := m.bot.waiting > 0 || m.bot.standing == botAsking, m.bot.standing == botWorking, m.bot.current
		if strings.HasPrefix(m.key, groupKeyPrefix) {
			noun = "item"
			asks, working, current = m.room.asking > 0, m.room.working > 0, m.room.current
		}
		if asks {
			row.asking++
			if row.next == "" {
				row.next = m.key
			}
		}
		// An open folder's members show these themselves.
		row.working = row.working || working && !row.open()
		row.current = row.current || current && !row.open()
	}
	if row.open() {
		row.asking, row.next = 0, ""
	}
	row.line = fmt.Sprintf("%d %s%s", len(members), noun, choose(len(members) == 1, "", "s"))
	if row.asking > 0 {
		row.line = asksText(row.asking)
	}
	return row
}

func (r folderRow) standing() standing {
	switch {
	case r.asking > 0:
		return botAsking
	case r.working:
		return botWorking
	}
	return botIdle
}

// inFolder lays a row out under its folder while it is in one.
func (v *view) inFolder(in func() bool, body func()) {
	ui.Column().Style(fill, style.Gap(2), style.When(in, style.PaddingLeft(sidebarFolderIndent))).Children(body)
}

func (v *view) folderRow(row func() folderRow, ago clock, at func() arrangement) {
	id := ui.Untrack(row).id
	key := folderKey(id)
	open := func() bool { return row().open() }
	fold := func() {
		if f := v.s.folder(id); f != nil && !ui.Untrack(row).searching {
			f.Folded = !f.Folded
			v.s.saveLayout(v.cb)
		}
	}
	card := v.sidebarCard(sidebarCard{
		key: "folder-card-" + id, buttonKey: "folder-row-" + id, name: func() string { return row().name },
		host: func() string { return "" }, line: func() string { return row().line }, at: func() int64 { return 0 },
		current: func() bool { return row().current }, standing: func() standing { return row().standing() },
		asks: func() string { return row().line },
		picture: func() {
			v.folderTile(func() string { return row().icon }, func() string { return row().color }, sidebarPicture)
		},
		open: fold, openAsks: func() { v.openKey(ui.Untrack(row).next) },
		controlled: func() bool { return true },
		controls: func() []ui.Element {
			more := uikit.ActionIcon(icons.MoreHorizontal, v.p, uikit.ActionIconProps{
				TitleFunc: func() string { return "Options for " + row().name }, Tooltip: "Folder options", BoxSize: theme.ControlXS, GlyphSize: 14,
			}).Key("folder-options-" + id).Menu(func(m *ui.Menu) { v.folderMenu(m, id, at()) })
			toggle := uikit.ActionIcon(nil, v.p, uikit.ActionIconProps{
				Glyph: chevron(open), TitleFunc: func() string { return choose(open(), "Collapse ", "Expand ") + row().name },
				BoxSize: theme.ControlXS, GlyphSize: 14, Disabled: func() bool { return row().searching },
			}).Key("fold-folder-" + id).OnClick(func() { v.change(fold) })
			return []ui.Element{more, toggle}
		},
	}, ago)
	card.ContextMenu(func(m *ui.Menu) { v.folderMenu(m, id, at()) })
	v.draggable(card, key, at)
	ui.Show(func() bool { return row().empty && open() }, func() {
		ui.Column().Style(fill, style.PaddingLeft(sidebarFolderIndent)).Children(func() {
			ui.Show(func() bool { return row().hidden }, func() {
				ui.Text("Its bots are hidden by the bot options").Style(style.Padding(4, 6), v.small(v.p.TextMuted))
			}, func() {
				v.sidebarLine(ui.ButtonBase().Key("folder-add-"+id).Label("Add bots or group chats"), nil).
					OnClick(func() { v.change(func() { v.s.editFolder(folderMembers, id) }) }).
					Children(func() {
						ui.Text("+ Add bots or group chats").Style(v.small(v.p.TextMuted), oneLine)
					})
			})
		})
	})
}

// folderTile is a folder's icon on its color.
func (v *view) folderTile(icon, color func() string, size float32) ui.Element {
	tint := func(soft bool) func() style.Color {
		return func() style.Color {
			c := color()
			switch known := slices.Contains(botTints, c); {
			case known && soft:
				return faceFills[c]
			case known:
				return style.Hex(c)
			}
			return choose(soft, v.p.FillTertiary, v.p.TextSecondary)
		}
	}
	return ui.Row().Style(square(size), centered, style.Radius(theme.RadiusSM), style.Background(tint(true))).Children(func() {
		ui.Icon(func() *ui.SVG { return folderIcon(icon()) }).Style(square(size/2), style.TextColor(tint(false)))
	})
}

// openKey opens a bot at the chat that waits for the owner, or a group.
func (v *view) openKey(key string) {
	if id, ok := strings.CutPrefix(key, groupKeyPrefix); ok {
		v.openGroup(id)
		return
	}
	if v.s.byID(key) == nil {
		return
	}
	for _, ch := range liveChats(v.s.Detail(key).Chats, v.cb) {
		if !ch.Closed && ch.NeedsReply {
			v.openChat(key, ch.ID, ch.Home)
			return
		}
	}
	v.openBot(key)
}

// movable gives a bot's or a group's row its menu and has it drag.
func (v *view) movable(card ui.Element, key string, at func() arrangement, more func(m *ui.Menu)) {
	card.ContextMenu(func(m *ui.Menu) {
		v.moveMenu(m, key, at())
		m.Submenu("Move to folder", func(m *ui.Menu) { v.moveToFolderMenu(m, key) })
		if more != nil {
			more(m)
		}
	})
	v.draggable(card, key, at)
}

// draggable has a row drag onto another. A search shows some rows only, so nothing moves then.
func (v *view) draggable(card ui.Element, key string, at func() arrangement) {
	over := ui.NewSignal(false)
	card.Drag(sidebarDrag{Key: key}).
		OnDragOver(func(drag sidebarDrag, in bool) { over.Set(in && drag.Key != key) }).
		OnDrop(func(drag sidebarDrag, _ ui.Point) {
			over.Set(false)
			v.change(func() {
				if v.s.query() == "" && v.s.dropRow(drag.Key, key, at()) {
					v.s.saveLayout(v.cb)
				}
			})
		}).
		Style(style.When(over, style.BorderWidth(1), style.BorderColor(v.p.Accent)))
}

// moveMenu moves a row among its siblings.
func (v *view) moveMenu(m *ui.Menu, key string, at arrangement) {
	_, keys := at.siblings(key)
	i := slices.Index(keys, key)
	move := func(delta int) func() {
		return func() {
			v.change(func() {
				if v.s.moveRowBy(key, at, delta) {
					v.s.saveLayout(v.cb)
				}
			})
		}
	}
	if i > 0 {
		m.Item("Move up").OnClick(move(-1))
	}
	if i >= 0 && i < len(keys)-1 {
		m.Item("Move down").OnClick(move(1))
	}
}

func (v *view) moveToFolderMenu(m *ui.Menu, key string) {
	s, in := v.s, v.s.folderOf(key)
	to := func(folder string) func() {
		return func() {
			v.change(func() {
				if s.file([]string{key}, folder) {
					s.saveLayout(v.cb)
				}
			})
		}
	}
	m.Item("New folder…").OnClick(func() { v.change(func() { s.newFolder(key) }) })
	if in != "" {
		m.Item(noFolder).OnClick(to(""))
	}
	if len(s.folders) > 0 {
		m.Separator()
	}
	for _, f := range s.folders {
		item := m.Item(f.Name).OnClick(to(f.ID))
		if f.ID == in {
			item.Checked(true).Disabled(true)
		}
	}
}

func (v *view) folderMenu(m *ui.Menu, id string, at arrangement) {
	edit := func(kind folderEdit) func() { return func() { v.change(func() { v.s.editFolder(kind, id) }) } }
	m.Item("Add bots or group chats…").OnClick(edit(folderMembers))
	m.Item("Change icon…").OnClick(edit(folderLook))
	m.Item("Rename folder…").OnClick(edit(folderRename))
	if len(at.root) > 1 {
		m.Separator()
		v.moveMenu(m, folderKey(id), at)
	}
	if ids := v.s.exportableIn(id); len(ids) > 0 && v.canExportBots() {
		m.Separator()
		m.Item("Export bots…").OnClick(func() { v.change(func() { v.exportBots(ids) }) })
	}
	m.Separator()
	m.Item("Delete folder…").Danger().OnClick(edit(folderDelete))
}
