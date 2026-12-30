package shell

import (
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type threadPlace struct {
	id, label, branch, path string
	main, active            bool
}

func placeForThread(w state.Worktree, git bool) threadPlace {
	label := firstNonEmptyString(w.Name, w.RepoName, w.Path, w.ID)
	if w.IsMain {
		label = "Project folder"
		if git {
			label = "Main checkout"
		}
	}
	return threadPlace{id: w.ID, label: label, branch: strings.TrimPrefix(w.Branch, "refs/heads/"), path: w.Path, main: w.IsMain, active: w.Active}
}

func (m *threadSourcePicker) placement(choices func() threadProjectChoices, pick func(string), busy func() bool, p theme.Palette) {
	open := ui.NewSignal(false)
	label := func() string {
		if m.repo.Get() != "" {
			return "New workspace"
		}
		for _, w := range choices().places {
			if w.id == m.workspace.Get() {
				return w.label
			}
		}
		return "Workspace"
	}
	button := uikit.Button(label, p, uikit.ButtonProps{Label: "Choose workspace", Icon: icons.Folder, TrailingIcon: icons.ChevronDown, Size: theme.SizeSM, Variant: uikit.BtnGhost, Disabled: busy}).Style(s.MinWidth(0), s.MaxWidth(s.Percent(45)), s.Shrink(1)).OnClick(func() { open.Set(!open.Peek()) })
	ui.PopoverBase(button, open, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 320, p)
		win := ui.Current().Size()
		panel.Style(s.MaxWidth(func() float32 { return max(0, win.Get().Width-24) }))
		c := choices()
		last := m.app.Sidebar.LastChatWorkspace[sidebar.BotHomeKey(m.machine.Peek(), c.repo)]
		var previous, main threadPlace
		for _, w := range c.places {
			if w.main {
				main = w
			}
			if w.active || w.id == last && !previous.active {
				previous = w
			}
		}
		query := ui.NewSignal("")
		initial := 0
		if m.repo.Peek() == "" {
			if c.git {
				initial++
			}
			if previous.id != "" {
				initial++
			}
			if main.id != m.workspace.Peek() {
				if main.id != "" {
					initial++
				}
				for _, w := range c.places {
					if w.id == m.workspace.Peek() {
						break
					}
					if !w.main {
						initial++
					}
				}
			}
		}
		index := ui.NewSignal(initial)
		input := uikit.Input(query, p, uikit.InputProps{Label: "Search workspaces", Placeholder: "Search workspaces", AutoFocus: true, Size: theme.SizeSM, Variant: uikit.FieldBorderless})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.BorderSubtle), s.MarginBottom(4))
		var listHeight float32
		var key func(ui.TextKey) bool
		input.OnTextKey(func(k ui.TextKey) bool { return key != nil && key(k) })
		ui.DynamicOn(query.Get, func(text string) {
			q := strings.ToLower(strings.TrimSpace(text))
			var rows []threadPlace
			if q == "" {
				if c.git {
					rows = append(rows, threadPlace{label: "New workspace"})
				}
				if previous.id != "" {
					rows = append(rows, threadPlace{id: previous.id, label: "Last workspace", branch: previous.label})
				}
				if main.id != "" {
					rows = append(rows, main)
				}
			}
			recent := len(rows)
			for _, w := range c.places {
				if q == "" {
					if w.main {
						continue
					}
				} else if !strings.Contains(strings.ToLower(w.label+" "+w.branch+" "+w.path), q) {
					continue
				}
				rows = append(rows, w)
			}
			choose := func(w threadPlace) {
				if busy() || choices().repo != c.repo {
					return
				}
				if w.id == "" {
					m.repo.Set(c.repo)
					m.branch.Set("")
				} else {
					for _, live := range choices().places {
						if live.id == w.id {
							pick(w.id)
							break
						}
					}
				}
				open.Set(false)
			}
			key = func(k ui.TextKey) bool {
				if k.Mods != 0 || len(rows) == 0 {
					return false
				}
				i := index.Peek() % len(rows)
				switch k.Key {
				case ui.KeyDown:
					index.Set((i + 1) % len(rows))
				case ui.KeyUp:
					index.Set((i + len(rows) - 1) % len(rows))
				case ui.KeyEnter:
					choose(rows[i])
				default:
					return false
				}
				return true
			}
			if q == "" {
				listHeight = float32(len(rows)) * 32
				if recent > 0 && len(rows) > recent {
					listHeight += 22
				}
			}
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(func() float32 { return min(listHeight, max(80, min(350, win.Get().Height/2-52))) })).Children(func() {
				if len(rows) == 0 {
					ui.Text("No matching workspaces").Style(s.Padding(10), s.TextColor(p.TextMuted))
				}
				for i, w := range rows {
					if i == recent && q == "" && recent > 0 {
						ui.Text("Recent").Style(s.Padding(4, 8), s.TextColor(p.TextMuted), s.FontSize(theme.FontXS))
					}
					icon := icons.Branch
					if w.id == "" {
						icon = icons.Plus
					} else if w.main || !c.git {
						icon = icons.Folder
					}
					active := func() bool { return index.Get() == i }
					var check *ui.SVG
					if w.id == m.workspace.Peek() && m.repo.Peek() == "" && (w.main || i >= recent) {
						check = icons.Check
					}
					row := uikit.Button(w.label, p, uikit.ButtonProps{Icon: icon, TrailingIcon: check, Detail: func() string {
						if w.main || q != "" || i < recent {
							return w.branch
						}
						return ""
					}, Block: true, AlignStart: true, Variant: uikit.BtnGhost, Size: theme.SizeSM, Tooltip: w.path}).Style(s.Height(32), s.NoShrink(true), s.When(active, s.Background(p.BgHover))).OnClick(func() { choose(w) }).OnPointerMove(func(_, _ float32) { index.Set(i) })
					ui.Watch(active, func(on, _ bool) {
						if on {
							row.ScrollIntoView(ui.ScrollIntoViewOptions{})
						}
					})
				}
			})
		})
		input.OnChange(func() { index.Set(0) })
	}, ui.Placement{Side: ui.SideTop, Offset: 6})
}
