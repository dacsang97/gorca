package shell

import (
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type threadProjectActions struct {
	pick, explicit func(string)
	add, manage    func()
}

func threadProjectMenu(anchor ui.Element, open *ui.Signal[bool], choices func() threadProjectChoices, workspace *ui.Signal[string], busy func() bool, p theme.Palette, actions threadProjectActions) {
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		win := ui.Current().Size()
		uikit.StyleMenuPopup(panel, 360, p)
		panel.Style(s.MaxWidth(func() float32 { return max(0, win.Get().Width-24) }))
		query := ui.NewSignal("")
		input := uikit.Input(query, p, uikit.InputProps{Label: "Search projects", Placeholder: "Search projects/folders…", Prefix: icons.Search, AutoFocus: true, Size: theme.SizeSM, Variant: uikit.FieldBorderless})
		theme.HDivider(p.BorderSubtle)
		type option struct {
			id, label, hint string
			exact           bool
		}
		results := func() []option {
			c := choices()
			q := strings.Fields(strings.ToLower(query.Get()))
			var rows []option
			if len(q) == 0 {
				rows = append(rows, option{label: "Chat", hint: "mod+shift+n"})
			}
			appendMatch := func(id, label, hint string, exact bool) {
				if len(q) > 0 {
					text := strings.ToLower(label)
					for _, word := range q {
						if !strings.Contains(text, word) {
							return
						}
					}
				}
				rows = append(rows, option{id, label, hint, exact})
			}
			for i, o := range c.recent {
				hint := ""
				if i < 5 {
					hint = "mod+" + strconv.Itoa(i+1)
				}
				appendMatch(o.Value, o.Label, hint, false)
			}
			if len(q) > 0 {
				recent := make(map[string]string, len(c.recent))
				for _, o := range c.recent {
					recent[o.Value] = o.Label
				}
				for _, o := range c.all {
					if o.Value != "" && recent[o.Value] != o.Label {
						appendMatch(o.Value, o.Label, "", true)
					}
				}
			}
			return rows
		}
		var key func(ui.TextKey) bool
		input.OnTextKey(func(k ui.TextKey) bool { return key(k) })
		ui.DynamicOnFunc(results, func(rows []option) {
			index := ui.NewSignal(0)
			choose := func(i int) {
				if busy() {
					return
				}
				open.Set(false)
				if i == len(rows) {
					actions.add()
					return
				}
				if i == len(rows)+1 {
					actions.manage()
					return
				}
				row := rows[i]
				if row.exact {
					actions.explicit(row.id)
				} else {
					actions.pick(row.id)
				}
			}
			key = func(k ui.TextKey) bool {
				if k.Mods != 0 {
					return false
				}
				n := len(rows) + 2
				switch k.Key {
				case ui.KeyEscape:
					open.Set(false)
				case ui.KeyDown:
					index.Set((index.Peek() + 1) % n)
				case ui.KeyUp:
					index.Set((index.Peek() + n - 1) % n)
				case ui.KeyEnter:
					choose(index.Peek())
				default:
					return false
				}
				return true
			}
			button := func(i int, o option, icon *ui.SVG) {
				active := func() bool { return index.Get() == i }
				var check *ui.SVG
				if i < len(rows) && o.id == workspace.Peek() {
					check = icons.Check
				}
				b := uikit.Button(o.label, p, uikit.ButtonProps{Icon: icon, TrailingIcon: check, Hotkey: o.hint, Tooltip: o.label, Block: true, AlignStart: true, Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: busy}).Style(s.Height(32), s.NoShrink(true), s.When(active, s.Background(p.BgHover))).OnClick(func() { choose(i) }).OnPointerMove(func(_, _ float32) { index.Set(i) })
				ui.Watch(active, func(on, _ bool) {
					if on {
						b.ScrollIntoView(ui.ScrollIntoViewOptions{})
					}
				})
			}
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(func() float32 {
				visible := max(1, min(10, int(win.Get().Height/2-112)/32))
				return float32(min(max(1, len(rows)), visible) * 32)
			})).Children(func() {
				if len(rows) == 0 {
					ui.Text("No matching projects").Style(s.Padding(8), s.TextColor(p.TextMuted))
				}
				for i, row := range rows {
					icon := icons.Folder
					if row.id == "" {
						icon = icons.MessageSquare
					} else if row.exact {
						icon = icons.Branch
					}
					button(i, row, icon)
				}
			})
			theme.HDivider(p.BorderSubtle)
			button(len(rows), option{label: "Add project"}, icons.Plus)
			button(len(rows)+1, option{label: "Manage projects"}, icons.Folder)
		}, slices.Equal[[]option])
	}, ui.Placement{Side: ui.SideBottom, Offset: 6})
}
