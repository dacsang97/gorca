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

func (l *threadList) sectionLabel(label string) {
	expanded := func() bool { return l.model.Get().searching || !l.s.threadSections[label] }
	ui.ButtonBase().Label("Toggle thread group: "+label).Style(fillWidth, style.Padding(5, 12), pointer, hoverFill(l.p.BgHover)).OnClick(func() {
		if l.s.threadSections == nil {
			l.s.threadSections = map[string]bool{}
		}
		l.s.threadSections[label] = !l.s.threadSections[label]
		l.s.Rev.Touch()
	}).Children(func() {
		ui.Row().Style(fillWidth, style.Align(style.Center)).Children(func() {
			ui.Text(label).Style(grow, oneLine, style.FontSize(theme.FontSM), weight(theme.WeightSemibold), style.TextColor(l.p.TextSecondary))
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

func (l *threadList) openTarget() {
	m := l.model.Peek()
	if len(m.targets) == 0 || l.cb.OnOpenThread == nil {
		return
	}
	row := m.rows[m.targets[clampCursor(l.s.filterCursor.Peek(), len(m.targets))]]
	if !row.Pending {
		l.cb.OnOpenThread(row)
	}
}

type tabPlace struct{ machine, workspace, name string }

func (l *threadList) unifiedRows(threads bool, focused func() bool) {
	order := ui.NewMemoFunc(func() []threadRef { return l.model.Get().order }, slices.Equal)
	places := ui.NewMemoFunc(func() []tabPlace {
		l.s.Rev.Track()
		if l.cb.ThreadTabs == nil {
			return nil
		}
		var out []tabPlace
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
				if !filter.textMatch(name, m.Name) || len(l.cb.ThreadTabs(m.ID, wt.ID)) == 0 {
					continue
				}
				if len(l.machines()) > 1 {
					name += " · " + m.Name
				}
				out = append(out, tabPlace{m.ID, wt.ID, name})
			}
		}
		return out
	}, slices.Equal)
	hasRows := func() bool { return len(order.Get()) != 0 || len(places.Get()) != 0 }
	ui.Show(func() bool { return hasRows() || threads }, func() {
		frame := style.Of(style.MaxHeight(style.Percent(threadsMaxPercent)))
		if threads {
			frame = style.Of(style.Grow(1), style.Basis(0))
		}
		ui.ScrollView().Key("unified-threads").Style(fillWidth, style.MinHeight(0), frame, style.PaddingBottom(4)).Children(func() {
			ui.Show(func() bool { return !hasRows() }, l.notice)
			ui.For(order, func(r threadRef) threadRef { return r }, func(ref threadRef) {
				if ref.section != "" {
					l.sectionLabel(ref.section)
					return
				}
				if ref.header {
					l.groupRow(ref.group)
					return
				}
				cursor := func() bool {
					if !threads || !focused() || strings.TrimSpace(l.s.FilterQuery) == "" {
						return false
					}
					targets := l.model.Get().targets
					return len(targets) > 0 && targets[clampCursor(l.s.filterCursor.Get(), len(targets))] == ref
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
			ui.For(places, func(p tabPlace) tabPlace { return p }, func(p tabPlace) {
				ui.Text(p.name).Style(fillWidth, style.Padding(6, 12), style.FontSize(theme.FontXS), style.TextColor(l.p.TextMuted), oneLine)
				l.inlineThreadTabs(p.machine, p.workspace)
			})
		})
	})
}
