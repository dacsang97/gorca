package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type folderEdit int

const (
	folderNew folderEdit = iota
	folderRename
	folderLook
	folderMembers
	folderDelete
)

// FolderDraft is what the folder dialog is about to do.
type FolderDraft struct {
	kind              folderEdit
	id                string // the folder, "" for a new one
	name, icon, color string
	typed             bool     // the name was touched, so what is wrong with it shows
	keys              []string // what goes into a new folder, or is ticked to join this one
	search            string
}

const defaultFolderIcon = "layers"

var folderIcons = []struct {
	id, label string
	svg       *ui.SVG
}{
	{"layers", "Layers", icons.Layers},
	{"folder", "Folder", icons.Folder},
	{"house", "House", icons.House},
	{"globe", "Globe", icons.Globe},
	{"terminal", "Terminal", icons.Terminal},
	{"server", "Server", icons.Server},
	{"desktop", "Desktop", icons.Desktop},
	{"cloud", "Cloud", icons.Cloud},
	{"branch", "Branch", icons.Branch},
	{"github", "GitHub", icons.GitHub},
	{"hammer", "Hammer", icons.Hammer},
	{"plug", "Plug", icons.Plug},
	{"shield", "Shield", icons.Shield},
	{"activity", "Activity", icons.Activity},
	{"paintbrush", "Paintbrush", icons.Paintbrush},
	{"pencil", "Pencil", icons.PencilRuler},
	{"sparkles", "Sparkles", icons.Sparkles},
	{"bot", "Bot", icons.Bot},
	{"users", "People", icons.Users},
	{"message", "Message", icons.MessageSquare},
	{"mail", "Mail", icons.Mail},
	{"bell", "Bell", icons.Bell},
	{"calendar", "Calendar", icons.CalendarClock},
	{"pin", "Pin", icons.Pin},
}

func folderIcon(id string) *ui.SVG {
	for _, i := range folderIcons {
		if i.id == id {
			return i.svg
		}
	}
	return icons.Layers
}

// newFolder opens the new folder's dialog; keys go into the folder it makes.
func (s *State) newFolder(keys ...string) {
	s.FolderEdit = &FolderDraft{icon: defaultFolderIcon, keys: keys}
}

func (s *State) editFolder(kind folderEdit, id string) {
	if f := s.folder(id); f != nil {
		s.FolderEdit = &FolderDraft{kind: kind, id: id, name: f.Name, icon: f.Icon, color: f.Color}
	}
}

// finishFolder does what the draft says; false when it can't.
func (s *State) finishFolder(d *FolderDraft) bool {
	if d.kind == folderNew {
		if s.folderNameProblem(d.name, "") != "" {
			d.typed = true
			return false
		}
		s.file(d.keys, s.addFolder(d.name, d.icon, d.color))
		// The new folder is at the top of the list: have the list show it.
		s.Folded, s.SearchOpen, s.Search = false, false, ""
		return true
	}
	f := s.folder(d.id)
	if f == nil {
		return true // it is gone, and the dialog with it
	}
	switch d.kind {
	case folderRename:
		if s.folderNameProblem(d.name, d.id) != "" {
			d.typed = true
			return false
		}
		f.Name = strings.TrimSpace(d.name)
	case folderLook:
		f.Icon, f.Color = d.icon, d.color
	case folderMembers:
		s.file(d.keys, d.id)
		if f := s.folder(d.id); f != nil {
			f.Folded = false
		}
	case folderDelete:
		s.deleteFolder(d.id)
	}
	return true
}

// RenderFolderDialog shows the dialog of State.FolderEdit while there is one.
func RenderFolderDialog(s *State, cb Callbacks) {
	v := newView(s, cb)
	ui.DynamicOn(v.read(func() *FolderDraft { return s.FolderEdit }), func(d *FolderDraft) {
		if d != nil {
			v.folderDialog(d)
		}
	})
}

func (v *view) folderDialog(d *FolderDraft) {
	s := v.s
	open := ui.NewSignal(true)
	finish := func() {
		v.change(func() {
			if s.finishFolder(d) {
				s.saveLayout(v.cb)
				open.Set(false)
			}
		})
	}
	props := uikit.ModalProps{Width: 420, OnOk: finish, OnClose: func() {
		v.change(func() {
			if s.FolderEdit == d {
				s.FolderEdit = nil
			}
		})
	}}
	badName := v.read(func() bool { return s.folderNameProblem(d.name, d.id) != "" })
	var body func()
	switch d.kind {
	case folderNew:
		props.Title, props.Subtitle = "New folder", "Keep related bots and group chats together in your sidebar."
		props.OkText, props.OkDisabled = "Create folder", badName
		body = func() { v.folderName(d, finish); v.folderLookFields(d) }
	case folderRename:
		props.Title, props.OkText, props.OkDisabled = "Rename folder", "Rename", badName
		body = func() { v.folderName(d, finish) }
	case folderLook:
		props.Title, props.OkText = "Change icon", "Save"
		body = func() { v.folderLookFields(d) }
	case folderMembers:
		picked := v.read(func() int { return len(d.keys) })
		props.Title, props.Subtitle = "Add to “"+d.name+"”", "A bot or group chat is in one folder at a time."
		props.OkTextFunc = func() string { return choose(picked() == 0, "Move", fmt.Sprintf("Move (%d)", picked())) }
		props.OkDisabled = func() bool { return picked() == 0 }
		body = func() { v.folderMemberList(d) }
	case folderDelete:
		props.Title, props.OkText, props.DangerOk = "Delete “"+d.name+"”?", "Delete folder", true
		body = func() {
			ui.Text("Bots and group chats return to the top level. All conversations are kept.").Style(v.small(v.p.TextSecondary))
		}
	}
	uikit.Modal(open, v.p, props, body)
}

func (v *view) folderName(d *FolderDraft, submit func()) {
	problem := v.read(func() string { return choose(d.typed, v.s.folderNameProblem(d.name, d.id), "") })
	ui.Column().Style(fill, style.Gap(6)).Children(func() {
		v.input(func() string { return d.name }, func(name string) {
			if r := []rune(name); len(r) > folderNameMax {
				name = string(r[:folderNameMax])
			}
			d.name, d.typed = name, true
		}, uikit.InputProps{Label: "Folder name", Placeholder: "Folder name", AutoFocus: true, Invalid: func() bool { return problem() != "" }}).
			OnSubmit(submit).Key("folder-name")
		ui.Show(func() bool { return problem() != "" }, func() { ui.Text(problem).Style(v.small(v.p.Danger)) })
	})
}

func (v *view) folderLookFields(d *FolderDraft) {
	p := v.p
	ui.Row().Style(fill, style.Gap(14), style.Align(style.Start)).Children(func() {
		v.folderTile(v.read(func() string { return d.icon }), v.read(func() string { return d.color }), 44)
		ui.Column().Style(grow, style.Gap(12)).Children(func() {
			lit := style.Of(style.Background(p.BgActive), style.BorderWidth(1), style.BorderColor(p.BorderStrong))
			ui.Row().Style(fill, style.Gap(4), style.Wrap(true)).Children(func() {
				for _, icon := range folderIcons {
					on := v.read(func() bool { return folderIcon(d.icon) == icon.svg })
					ui.ButtonBase().Key("folder-icon-"+icon.id).Role(ui.RoleRadio).Checked(on).Label(icon.label).Tooltip(icon.label).
						Style(square(30), centered, style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), v.hoverFill(), style.When(on, lit)).
						OnClick(func() { v.change(func() { d.icon = icon.id }) }).
						Children(func() { ui.Icon(icon.svg).Style(square(16), style.TextColor(p.TextSecondary)) })
				}
			})
			ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
				for i, color := range append([]string{""}, botTints...) {
					on := v.read(func() bool { return d.color == color })
					label := choose(color == "", "No color", fmt.Sprintf("Color %d", i))
					b := ui.ButtonBase().Key("folder-color-"+color).Role(ui.RoleRadio).Checked(on).Label(label).Tooltip(label).
						Style(square(22), centered, style.Radius(11), style.Cursor(style.CursorPointer), style.BorderWidth(1), style.BorderColor(p.BorderStrong),
							style.When(on, style.BorderWidth(2), style.BorderColor(p.TextPrimary))).
						OnClick(func() { v.change(func() { d.color = color }) })
					if color == "" {
						b.Children(func() { ui.Icon(icons.Minus).Style(square(12), style.TextColor(p.TextMuted)) })
					} else {
						b.Style(style.Background(style.Hex(color)))
					}
				}
			})
		})
	})
}

// folderMemberList ticks the bots and groups to move into the folder.
func (v *view) folderMemberList(d *FolderDraft) {
	s, p := v.s, v.p
	type member struct {
		key, name, folder string
		face              face
	}
	all := func() []member {
		var out []member
		add := func(key, name string, f face) {
			in := s.folderOf(key)
			if in == d.id {
				return
			}
			m := member{key: key, name: name, face: f}
			if other := s.folder(in); other != nil {
				m.folder = other.Name
			}
			out = append(out, m)
		}
		for _, b := range s.Bots {
			add(b.ID, b.Name, faceOf(b))
		}
		for _, g := range s.Groups {
			add(groupKey(g.ID), g.Name, face{})
		}
		slices.SortStableFunc(out, func(a, b member) int { return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)) })
		return out
	}
	rows := rx.DeriveDeep(func() []member {
		query := strings.ToLower(strings.TrimSpace(d.search))
		return slices.DeleteFunc(all(), func(m member) bool { return !strings.Contains(strings.ToLower(m.name), query) })
	}, &s.Rev)
	ui.DynamicOn(v.read(func() bool { return len(all()) == 0 }), func(none bool) {
		if none {
			ui.Text("No other bots or group chats available.").Style(v.small(p.TextMuted))
			return
		}
		v.input(func() string { return d.search }, func(q string) { d.search = q },
			uikit.InputProps{Label: "Search bots and group chats", Placeholder: "Search bots and group chats", Prefix: icons.Search, Clearable: true, AutoFocus: true}).Key("folder-search")
		ui.ScrollView().Style(fill, style.MaxHeight(320)).Children(func() {
			ui.Column().Style(fill, style.Gap(2)).Children(func() {
				ui.For(rows, func(m member) member { return m }, func(m member) {
					on := v.read(func() bool { return slices.Contains(d.keys, m.key) })
					ui.ButtonBase().Key("folder-member-"+m.key).Role(ui.RoleCheckBox).Checked(on).Label(m.name).
						Style(fill, style.Padding(6, 8), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer), v.hoverFill()).
						OnClick(func() {
							v.change(func() {
								if i := slices.Index(d.keys, m.key); i >= 0 {
									d.keys = slices.Delete(slices.Clone(d.keys), i, i+1)
								} else {
									d.keys = append(slices.Clone(d.keys), m.key)
								}
							})
						}).
						Children(func() {
							ui.Row().Style(fill, style.Gap(10), style.Align(style.Center)).Children(func() {
								uikit.CheckMark(on, p)
								if id, ok := strings.CutPrefix(m.key, groupKeyPrefix); ok {
									v.groupFaces(id, 22)
								} else {
									v.botFace(func() face { return m.face }, 22).Style(style.Radius(theme.RadiusSM))
								}
								ui.Text(m.name).Style(grow, oneLine, style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
								if m.folder != "" {
									ui.Text(m.folder).Style(v.small(p.TextMuted), oneLine, style.MaxWidth(140))
								}
							})
						})
				})
				ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
					ui.Text("No matches").Style(style.Padding(6, 8), v.small(p.TextMuted))
				})
			})
		})
	})
}
