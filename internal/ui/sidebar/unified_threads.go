package sidebar

import (
	"cmp"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *threadsModel) sectionTitle(row Thread, by string) string {
	if by == "PR status" {
		return workspaceGroupLabel("PR", m.projects[agentMachineKey(row.Agent.MachineID, row.Agent.WorktreeID)].review)
	}
	if by == "Agent status" {
		if row.urgency() == state.UrgencyDone {
			return "Finished"
		}
		return urgencySectionTitle(row.urgency())
	}
	if row.ThreadHome {
		return "No project"
	}
	return cmp.Or(m.projects[agentMachineKey(row.Agent.MachineID, row.Agent.WorktreeID)].name, row.WorkspaceName, "No project")
}

func (m *threadsModel) arrangeThreads(by string) {
	ranks := map[string]int{}
	for _, row := range m.all {
		if row.group() != threadsActive {
			break
		}
		name := m.sectionTitle(row, by)
		if _, seen := ranks[name]; !seen {
			ranks[name] = len(ranks)
		}
	}
	slices.SortStableFunc(m.all, func(a, b Thread) int {
		if a.group() != threadsActive || b.group() != threadsActive {
			return cmp.Compare(a.group(), b.group())
		}
		if by == "Agent status" {
			return cmp.Compare(b.urgency(), a.urgency())
		}
		return cmp.Compare(ranks[m.sectionTitle(a, by)], ranks[m.sectionTitle(b, by)])
	})
}

func (s *State) threadSectionKey(label string) string {
	return cmp.Or(s.ThreadGroupBy, "Project") + "\x00" + label
}

func (l *threadList) sectionLabel(label string) {
	expanded := func() bool { return l.model.Get().searching || !l.s.threadSections[l.s.threadSectionKey(label)] }
	ui.ButtonBase().Label("Toggle thread group: "+label).Style(fillWidth, style.Padding(5, 12), pointer, hoverFill(l.p.BgHover)).OnClick(func() {
		if l.s.threadSections == nil {
			l.s.threadSections = map[string]bool{}
		}
		key := l.s.threadSectionKey(label)
		l.s.threadSections[key] = !l.s.threadSections[key]
		l.s.Rev.Touch()
	}).Children(func() {
		ui.Row().Style(fillWidth, style.Align(style.Center), style.Gap(6)).Children(func() {
			if cmp.Or(l.s.ThreadGroupBy, "Project") == "Project" && label != "No project" {
				letters := []rune(strings.ToUpper(label))
				ui.Box().Style(size(16, 16), centered, style.Radius(4), style.Background(l.p.Accent.Alpha(.2))).Children(func() {
					ui.Text(string(letters[:min(2, len(letters))])).Style(style.FontSize(9), style.TextColor(l.p.TextSecondary))
				})
			}
			ui.Text(label).Style(style.Shrink(1), oneLine, style.FontSize(theme.FontSM), weight(theme.WeightSemibold), style.TextColor(l.p.TextSecondary))
			ui.Icon(chevronGlyph(expanded)).Style(size(12, 12), style.TextColor(l.p.TextMuted))
		})
	})
}

func (l *threadList) unifiedHeader(threads bool) {
	index := 0
	if threads {
		index = 1
	}
	selected := ui.NewSignal(index)
	header := ui.Row().Style(fillWidth, style.NoShrink(true), style.Align(style.Center), style.Padding(5, 5), style.Gap(2))
	size := header.Size()
	header.Children(func() {
		ui.Column().Style(grow).Children(func() {
			ui.DynamicOn(func() bool { return size.Get().Width > 0 && size.Get().Width < 254 }, func(narrow bool) {
				labels := []string{"Workspaces", "Threads"}
				if narrow {
					labels[0] = "Spaces"
				}
				uikit.Segmented(selected, labels, l.p, uikit.SegmentedProps{Size: theme.SizeSM, LabelPrefix: "Show ", OnChange: func(i int) {
					l.s.ThreadsView = i == 1
					l.s.filterCursor.Set(0)
					l.s.threadDisplayOpen.Set(false)
					l.s.threadPickerOpen.Set(false)
					l.s.Rev.Touch()
					saveOptions(l.cb)
				}})
			})
		})
		if l.cb.OnStartThread != nil || l.cb.OnLaunchThread != nil {
			l.newThreadButtons()
		}
		l.displayMenu()
	})
}

func (l *threadList) openTarget(tabs []tabResult) {
	m := l.model.Peek()
	n := len(m.targets) + len(tabs)
	if n == 0 {
		return
	}
	i := clampCursor(l.s.filterCursor.Peek(), n)
	if i >= len(m.targets) {
		if l.cb.OnOpenThreadTab != nil {
			l.cb.OnOpenThreadTab(tabs[i-len(m.targets)].tab)
		}
		return
	}
	row := m.rows[m.targets[i]]
	if !row.Pending && l.cb.OnOpenThread != nil {
		l.cb.OnOpenThread(row)
	}
}

type tabResult struct {
	heading string
	tab     ThreadTab
}

func (l *threadList) tabResults(threads bool) *ui.Memo[[]tabResult] {
	return ui.NewMemoFunc(func() []tabResult {
		l.s.Rev.Track()
		if l.cb.ThreadTabs == nil {
			return nil
		}
		var out []tabResult
		bots := get(l.cb.BotHomes)
		filter := newProjectFilter(l.s.FilterQuery, false, false)
		for _, m := range scopedMachines(l.s.MachineScope, l.machines()) {
			for _, wt := range m.Spaces {
				home := IsThreadHome(wt)
				if (!threads && !home) || wt.Archived || bots[agentMachineKey(m.ID, wt.ID)] {
					continue
				}
				name := wt.Name
				if home {
					name = "No project"
				}
				heading := name
				if len(l.machines()) > 1 {
					heading += " · " + m.Name
				}
				for _, tab := range l.cb.ThreadTabs(m.ID, wt.ID) {
					if !filter.textMatch(name, m.Name, wt.RepoName, tab.Title, tab.FilePath, tab.Shell) {
						continue
					}
					out = append(out, tabResult{heading, tab})
					heading = ""
				}
			}
		}
		return out
	}, slices.Equal)
}

func (l *threadList) unifiedRows(threads bool, focused func() bool, tabs *ui.Memo[[]tabResult]) {
	order := ui.NewMemoFunc(func() []threadRef { return l.model.Get().order }, slices.Equal)
	hasRows := func() bool { return len(order.Get()) != 0 || len(tabs.Get()) != 0 }
	cursorIndex := func() int {
		if !focused() || !threads || strings.TrimSpace(l.s.FilterQuery) == "" {
			return -1
		}
		return clampCursor(l.s.filterCursor.Get(), len(l.model.Get().targets)+len(tabs.Get()))
	}
	ui.Show(func() bool { return hasRows() || threads }, func() {
		frame := style.Of(style.MaxHeight(style.Percent(threadsMaxPercent)))
		if threads {
			frame = style.Of(style.Grow(1), style.Basis(0))
		}
		ui.ScrollView().Key("unified-threads").Style(fillWidth, style.MinHeight(0), frame, style.PaddingBottom(4)).Children(func() {
			ui.Show(func() bool { return !hasRows() }, l.notice)
			ui.For(order, func(r threadRef) threadRef { return r }, func(ref threadRef) {
				if ref.more {
					key := l.s.threadSectionKey(ref.section)
					ui.ButtonBase().Style(fillWidth, style.Padding(6, 16), pointer, hoverFill(l.p.BgHover)).OnClick(func() {
						if l.s.threadExpanded == nil {
							l.s.threadExpanded = map[string]bool{}
						}
						l.s.threadExpanded[key] = !l.s.threadExpanded[key]
						l.s.Rev.Touch()
					}).Children(func() {
						ui.Text(track(l.view, func() string {
							if l.s.threadExpanded[key] {
								return "Show fewer"
							}
							return "Show more"
						})).Style(grow, style.TextColor(l.p.TextMuted), style.FontSize(theme.FontSM))
					})
					return
				}
				if ref.section != "" {
					l.sectionLabel(ref.section)
					return
				}
				if ref.header {
					l.groupRow(ref.group)
					return
				}
				cursor := func() bool {
					i := cursorIndex()
					targets := l.model.Get().targets
					return i >= 0 && i < len(targets) && targets[i] == ref
				}
				row := ui.Column().Style(fillWidth, style.When(cursor, style.Background(l.p.BgHover)))
				row.Children(func() { l.threadRow(ref) })
				if threads {
					ui.Watch(cursor, func(on, _ bool) {
						if on {
							row.ScrollIntoView(ui.ScrollIntoViewOptions{})
						}
					})
				}
			})
			ui.For(tabs, func(r tabResult) tabResult { return r }, func(r tabResult) {
				if r.heading != "" {
					ui.Text(r.heading).Style(fillWidth, style.Padding(6, 12), style.FontSize(theme.FontXS), style.TextColor(l.p.TextMuted), oneLine)
				}
				cursor := func() bool {
					i := cursorIndex() - len(l.model.Get().targets)
					return i >= 0 && i < len(tabs.Get()) && tabs.Get()[i] == r
				}
				row := ui.Column().Style(fillWidth, style.When(cursor, style.Background(l.p.BgHover)))
				row.Children(func() { l.inlineThreadTab(r.tab) })
				if threads {
					ui.Watch(cursor, func(on, _ bool) {
						if on {
							row.ScrollIntoView(ui.ScrollIntoViewOptions{})
						}
					})
				}
			})
		})
	})
}
