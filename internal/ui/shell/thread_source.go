package shell

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type threadSourcePicker struct {
	linked                                          *ui.Signal[threadSourceRow]
	app                                             *App
	anchor                                          ui.Element
	machine, workspace, source, repo, branch, query *ui.Signal[string]
	linking, add, typed                             *ui.Signal[bool]
	field                                           *ui.TextAreaElement
	prompt                                          *ui.TextBuffer
	from, to, dismissed                             int
	key                                             func(ui.TextKey) bool
	bot                                             func() bool
}

func (m *threadSourcePicker) reset() {
	m.add.Set(false)
	m.typed.Set(false)
	m.dismissed = -1
}

func (m *threadSourcePicker) gitRepo() string {
	for _, h := range m.app.threadHosts() {
		if h.ID != m.machine.Peek() {
			continue
		}
		for _, w := range h.Spaces {
			if w.ID != m.workspace.Peek() || w.RepoID == "" {
				continue
			}
			for _, project := range h.Projects {
				if project.ID == w.RepoID && project.Kind == "git" {
					return w.RepoID
				}
			}
		}
	}
	return ""
}

func (m *threadSourcePicker) unlink() {
	m.linked.Set(threadSourceRow{})
	m.source.Set("")
	m.linking.Set(false)
}

func mentionsThreadSource(text, token string) bool {
	const word = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-"
	for {
		at := strings.Index(text, token)
		if at < 0 {
			return false
		}
		end := at + len(token)
		if (at == 0 || !strings.ContainsRune(word+"#!/", rune(text[at-1]))) &&
			(end == len(text) || !strings.ContainsRune(word, rune(text[end]))) {
			return true
		}
		text = text[end-1:]
	}
}

func (m *threadSourcePicker) edited() {
	if token := m.linked.Peek().token; token != "" && !mentionsThreadSource(m.prompt.String(), token) {
		m.unlink()
	}
	start, end := m.field.TextSelection()
	if start != end || m.linking.Peek() || m.bot() || m.field.Composing() {
		m.typed.Set(false)
		return
	}
	text := []rune(m.prompt.Slice(max(0, end-82), end))
	for i := len(text) - 1; i >= 0; i-- {
		if unicode.IsSpace(text[i]) {
			break
		}
		if text[i] != '#' {
			continue
		}
		if len(text)-i > 81 || i > 0 && !unicode.IsSpace(text[i-1]) && !unicode.In(text[i-1], unicode.Han, unicode.Hangul, unicode.Hiragana, unicode.Katakana) {
			break
		}
		from := end - len(text) + i
		if !m.typed.Peek() && (from == m.dismissed || m.gitRepo() == "") {
			return
		}
		// A popover dismissed with Escape stays dismissed for this token.
		m.dismissed = from
		m.from, m.to = from, end
		m.query.Set(string(text[i+1:]))
		m.typed.Set(true)
		return
	}
	m.dismissed = -1
	m.typed.Set(false)
}

func (m *threadSourcePicker) renderTyped(p theme.Palette, bot, busy func() bool) {
	m.bot = bot
	m.query = ui.NewSignal("")
	caretMoved := func() {
		if m.typed.Peek() {
			m.edited()
		} else {
			m.dismissed = -1
		}
	}
	m.field.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerUp {
			caretMoved()
		}
	})
	m.field.OnKeyUp(func(ev ui.KeyEvent) bool {
		switch ev.Key {
		case ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown, ui.KeyHome, ui.KeyEnd, ui.KeyPageUp, ui.KeyPageDown:
			caretMoved()
		case ui.KeyA:
			if ev.Mods == ui.Cmd {
				caretMoved()
			}
		}
		return false
	})
	m.field.OnFocus(func(on bool) {
		if on {
			m.add.Set(false)
		}
	})
	ui.PopoverBase(m.anchor, m.typed, func(panel ui.Element) {
		m.stylePanel(panel, nil, p)
		m.key = m.results("", m.query, p, busy)
		ui.OnCleanup(func() { m.key = nil })
	}, ui.Placement{Side: ui.SideTop, Offset: 6})
}

func (m *threadSourcePicker) stylePanel(panel ui.Element, page *ui.Signal[string], p theme.Palette) {
	size := m.anchor.Size()
	uikit.StyleMenuPopup(panel, 360, p)
	panel.Style(s.Width(func() float32 { return size.Get().Width }), s.Padding(6), s.Radius(10), s.BorderWidth(1), s.BorderColor(p.BorderSubtle))
	if page != nil {
		panel.Style(s.Height(func() float32 {
			if page.Get() == "" {
				return 168
			}
			// PopoverBase caps the panel to the room on the side it actually uses.
			return 320
		}))
	}
}

func (m *threadSourcePicker) renderAdd(p theme.Palette, busy func() bool) {
	btn := uikit.ActionIcon(icons.Plus, p, uikit.ActionIconProps{Size: theme.SizeForm, Title: "From an issue, PR or branch", Disabled: busy})
	btn.OnClick(func() {
		m.typed.Set(false)
		if m.gitRepo() == "" {
			m.linking.Set(true)
			return
		}
		m.add.Set(!m.add.Peek())
	})
	ui.PopoverBase(m.anchor, m.add, func(panel ui.Element) {
		page := ui.NewSignal("")
		lastPage := "issue"
		m.stylePanel(panel, page, p)
		panel.OnKey(func(ev ui.KeyEvent) bool {
			if ev.Key != ui.KeyEscape || ev.Mods != 0 {
				return false
			}
			if page.Peek() != "" {
				page.Set("")
			} else {
				m.add.Set(false)
				m.field.Focus()
			}
			return true
		})
		ui.DynamicOn(page.Get, func(kind string) {
			if kind == "" {
				ui.Text("Link").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.Padding(4, 10))
				var buttons []ui.Element
				for i, item := range []struct {
					label, kind string
					icon        *ui.SVG
				}{
					{"GitHub issues", "issue", icons.GitHub},
					{"Pull requests", "pr", pullRequest},
					{"Branches", "branch", icons.Branch},
					{"Manual reference", "manual", icons.Plus},
				} {
					open := func() {
						if item.kind == "manual" {
							m.add.Set(false)
							m.linking.Set(true)
							return
						}
						lastPage = item.kind
						page.Set(item.kind)
					}
					row := ui.ButtonBase().Label(item.label).Disabled(busy).OnClick(open).Style(
						s.Width(s.Fill), s.Height(32), s.PaddingX(8), s.Radius(8), s.Align(s.Center), s.Gap(10),
						s.Hover(s.Background(p.BgMenuHover)), s.Focused(s.Background(p.TextPrimary.Alpha(.07))), s.Cursor(s.CursorPointer),
					).Children(func() {
						ui.Icon(item.icon).Style(s.Width(14), s.Height(14), s.TextColor(p.TextMuted))
						ui.Text(item.label).Style(s.Grow(1), s.FontSize(theme.FontBase), s.TextColor(p.TextPrimary))
						if item.kind != "manual" {
							ui.Icon(icons.ChevronRight).Style(s.Width(14), s.Height(14), s.TextColor(p.TextMuted))
						}
					})
					buttons = append(buttons, row)
					if item.kind == lastPage {
						row.AutoFocus()
					}
					row.OnKey(func(ev ui.KeyEvent) bool {
						if ev.Mods == 0 && (ev.Key == ui.KeyDown || ev.Key == ui.KeyUp) {
							step := 1
							if ev.Key == ui.KeyUp {
								step = -1
							}
							buttons[(i+step+len(buttons))%len(buttons)].Focus()
							return true
						}
						if ev.Key == ui.KeyRight && ev.Mods == 0 {
							open()
							return true
						}
						return false
					})
				}
				return
			}
			query := ui.NewSignal("")
			var input *ui.TextInputElement
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				uikit.ActionIcon(icons.ChevronLeft, p, uikit.ActionIconProps{Title: "Back", BoxSize: 22, GlyphSize: 14}).OnClick(func() { page.Set("") })
				label := map[string]string{"issue": "Search GitHub issues", "pr": "Search pull requests", "branch": "Search branches"}[kind]
				input = uikit.Input(query, p, uikit.InputProps{Label: label, Placeholder: label, Grow: true, Size: theme.SizeSM, AutoFocus: true, Variant: uikit.FieldBorderless})
			})
			ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.BorderSubtle), s.MarginBottom(6))
			key := m.results(kind, query, p, busy)
			input.OnTextKey(func(k ui.TextKey) bool {
				start, end := input.TextSelection()
				if k.Mods == 0 && (k.Key == ui.KeyBackspace && query.Peek() == "" || k.Key == ui.KeyLeft && start == 0 && end == 0) {
					page.Set("")
					return true
				}
				return key(k)
			})
		})
	}, ui.Placement{Side: ui.SideTop, Offset: 6})
}

type threadSourceRow struct {
	label, url, token, state, kind, age string
}

var (
	issueDot    = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="10"/><circle cx="12" cy="12" r="1"/></svg>`))
	pullRequest = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="6" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><circle cx="18" cy="18" r="3"/><path d="M6 9v6m12 0V9a3 3 0 0 0-3-3h-3m3-3-3 3 3 3"/></svg>`))
)

func (r threadSourceRow) button(active, busy func() bool, p theme.Palette) ui.Element {
	icon, tint := icons.Branch, p.TextMuted
	if r.kind == "issue" {
		icon = issueDot
		if r.state == "closed" {
			icon = icons.CircleCheck
		}
	} else if r.kind == "pr" {
		icon = pullRequest
	}
	if r.state == "open" {
		tint = s.Hex("#00bc7d")
	}
	return ui.ButtonBase().Label(strings.TrimSpace(r.token+" "+r.label)).Disabled(busy).Style(
		s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Align(s.Center), s.Gap(10), s.PaddingX(8), s.Radius(8),
		s.When(active, s.Background(p.TextPrimary.Alpha(.07))), s.Cursor(s.CursorPointer),
	).Children(func() {
		ui.Icon(icon).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(tint))
		ui.Text(r.label).Style(s.FontSize(theme.FontBase), s.TextColor(p.TextPrimary), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		if r.token != "" {
			ui.Text(r.token).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.NoShrink(true))
		}
		if r.age != "" {
			ui.Text(r.age).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.NoShrink(true))
		}
	})
}

func (m *threadSourcePicker) pick(row threadSourceRow, kind string) {
	if kind == "branch" {
		m.repo.Set(m.gitRepo())
		m.branch.Set(row.label)
	} else {
		from, to := m.from, m.to
		if kind != "" {
			_, to = m.field.TextSelection()
			from = to
		}
		text := row.token + " "
		if from > 0 && strings.TrimSpace(m.prompt.Slice(from-1, from)) != "" {
			text = " " + text
		}
		if to < m.prompt.Len() && m.prompt.Slice(to, to+1) == " " {
			to++
		}
		m.linked.Set(row)
		m.source.Set(row.url)
		m.linking.Set(true)
		m.field.ReplaceText(from, to, text)
	}
	m.reset()
	m.field.Focus()
}

func (m *threadSourcePicker) results(kind string, query *ui.Signal[string], p theme.Palette, busy func() bool) func(ui.TextKey) bool {
	index := ui.NewSignal(0)
	rows := ui.NewSignalFunc([]threadSourceRow(nil), nil)
	note := ui.NewSignal("")
	empty := ui.NewSignal(false)
	all := ui.NewSignal(false)
	loading := false
	type search struct {
		text string
		all  bool
	}
	// Local branches are independent of the search string. Fetch once per
	// page and filter locally, excluding branches with an existing workspace.
	var local []string
	occupied := make(map[string]bool)
	if kind == "branch" {
		repo := m.gitRepo()
		for _, host := range m.app.threadHosts() {
			if host.ID != m.machine.Peek() {
				continue
			}
			for _, w := range host.Spaces {
				if w.RepoID == repo && !w.Archived {
					occupied[strings.TrimPrefix(w.Branch, "refs/heads/")] = true
				}
			}
		}
	}
	filterBranches := func() {
		index.Set(0)
		needle := strings.ToLower(strings.TrimSpace(query.Get()))
		var found []threadSourceRow
		for _, b := range local {
			if !occupied[b] && strings.Contains(strings.ToLower(b), needle) {
				found = append(found, threadSourceRow{label: b})
			}
		}
		rows.Set(found)
		empty.Set(len(found) == 0)
		switch {
		case len(found) > 0:
			note.Set("")
		case needle == "":
			note.Set("No other branches")
		default:
			note.Set("No matches for “" + strings.TrimSpace(query.Get()) + "”")
		}
	}
	if kind == "branch" {
		ui.Watch(query.Get, func(_, _ string) {
			if local != nil {
				filterBranches()
			}
		})
	}
	ui.Watch(func() search {
		if kind == "branch" {
			return search{}
		}
		return search{strings.TrimSpace(query.Get()), all.Get()}
	}, func(q, _ search) {
		index.Set(0)
		rows.Set(nil)
		loading = true
		empty.Set(false)
		note.Set("Loading…")
		if q.text != "" {
			note.Set("Searching for “" + q.text + "”…")
		}
		machine, workspace := m.machine.Peek(), m.workspace.Peek()
		ctx, cancel := context.WithCancel(context.Background())
		ui.OnCleanup(cancel)
		go func() {
			if q.text != "" || kind == "" {
				select {
				case <-ctx.Done():
					return
				case <-time.After(200 * time.Millisecond):
				}
			}
			rpc, stop := context.WithTimeout(ctx, machineActionTimeout)
			defer stop()
			var found []threadSourceRow
			var branches []string
			err := m.app.withMachineClient(rpc, machine, func(ctx context.Context, cl *orcarpc.Client) error {
				if kind == "branch" {
					var err error
					branches, err = cl.GitLocalBranches(ctx, workspace)
					return err
				}
				text := q.text
				if _, err := strconv.Atoi(strings.TrimPrefix(text, "#")); err == nil {
					if kind == "" {
						text = "#" + text
					}
				} else if kind != "" && !strings.HasPrefix(text, "https:") && !strings.HasPrefix(text, "http:") {
					if text == "" && !q.all {
						text = "is:open"
					}
					text = strings.TrimSpace("is:" + kind + " " + text)
				}
				items, err := cl.GitHubThreadSources(ctx, workspace, text)
				for _, item := range items {
					if item.URL == "" || kind != "" && item.Kind != kind {
						continue
					}
					token := "#" + strconv.Itoa(item.Number)
					updated, _ := time.Parse(time.RFC3339, item.UpdatedAt)
					found = append(found, threadSourceRow{label: item.Title, url: item.URL, token: token, state: item.State, kind: item.Kind, age: uikit.FormatElapsed(updated)})
				}
				return err
			})
			m.app.postUI(func() {
				if ctx.Err() != nil || machine != m.machine.Peek() || workspace != m.workspace.Peek() {
					return
				}
				loading = false
				empty.Set(err == nil && kind != "branch" && len(found) == 0)
				switch {
				case err != nil:
					note.Set(chatReason(err))
				case kind == "branch":
					local = branches
					filterBranches()
				case len(found) > 0:
					note.Set("")
					rows.Set(found)
				case q.text != "":
					note.Set("No matches for “" + q.text + "”")
				case q.all && kind == "issue":
					note.Set("No issues yet")
				case q.all:
					note.Set("No pull requests yet")
				default:
					note.Set(map[string]string{"": "No issues or pull requests yet", "branch": "No other branches", "issue": "No open issues", "pr": "No open pull requests"}[kind])
				}
			})
		}()
	})
	ui.Show(func() bool { return note.Get() != "" }, func() {
		if kind == "" {
			ui.Text(note.Get).Style(s.Padding(12), s.TextColor(p.TextMuted), s.FontSize(theme.FontSM), s.SingleLine(true), s.Ellipsis("…"))
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.PaddingX(12)).Children(func() {
			ui.Show(empty.Get, func() {
				icon := map[string]*ui.SVG{"branch": icons.Branch, "issue": icons.GitHub, "pr": pullRequest}[kind]
				ui.Icon(icon).Style(s.Width(20), s.Height(20), s.TextColor(p.TextMuted))
			})
			ui.Text(note.Get).Style(s.TextColor(p.TextPrimary), s.FontSize(theme.FontBase), s.TextAlign(s.Center), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(s.Percent(100)))
			ui.Show(empty.Get, func() {
				ui.Text(func() string {
					if kind == "branch" {
						return "Branches that already have a workspace aren't listed."
					}
					if strings.TrimSpace(query.Get()) != "" {
						return "Try fewer words, or paste a link."
					}
					return "Paste a link to use one from another project."
				}).Style(s.TextColor(p.TextMuted), s.FontSize(theme.FontSM), s.TextAlign(s.Center))
				ui.Show(func() bool { return kind != "branch" && !all.Get() && strings.TrimSpace(query.Get()) == "" }, func() {
					label := "Show closed issues"
					if kind == "pr" {
						label = "Show merged and closed"
					}
					uikit.Button(label, p, uikit.ButtonProps{Size: theme.SizeSM}).OnClick(func() { all.Set(true) })
				})
			})
		})
	})
	ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(270), s.MinHeight(0), s.Shrink(1)).Children(func() {
		ui.DynamicOnFunc(rows.Get, func(items []threadSourceRow) {
			for i, row := range items {
				active := func() bool { return index.Get() == i }
				button := row.button(active, busy, p).OnClick(func() { m.pick(row, kind) })
				button.OnPointerMove(func(_, _ float32) { index.Set(i) })
				ui.Watch(active, func(on, _ bool) {
					if on {
						button.ScrollIntoView(ui.ScrollIntoViewOptions{})
					}
				})
			}
		}, nil)
	})
	return func(k ui.TextKey) bool {
		if k.Mods != 0 {
			return false
		}
		items := rows.Peek()
		switch k.Key {
		case ui.KeyDown, ui.KeyUp:
			if len(items) == 0 {
				return false
			}
			step := 1
			if k.Key == ui.KeyUp {
				step = -1
			}
			index.Set((index.Peek() + step + len(items)) % len(items))
			return true
		case ui.KeyEnter, ui.KeyTab:
			if loading || busy() {
				return true
			}
			if len(items) > 0 {
				m.pick(items[index.Peek()], kind)
				return true
			}
		}
		return false
	}
}
