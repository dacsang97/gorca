package sidebar

import (
	"cmp"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type ThreadKey struct {
	Machine, Workspace, Session, Terminal string
}

// Thread is either an open conversation or a structured chat that can be
// reopened by session ID on its original machine and workspace.
type Thread struct {
	Agent                      state.AgentItem
	MachineName, WorkspaceName string
	HostTabID                  string
	Latest                     time.Time
	Closed, Pending            bool
	ThreadHome                 bool
	Done                       bool
	SnoozedUntil               int64
	workers                    []state.AgentItem
}

func (t Thread) Key() ThreadKey {
	a := t.Agent
	return ThreadKey{a.MachineID, a.WorktreeID, a.SessionID, a.TerminalHandle}
}

type threadGroup uint8

const (
	threadsActive threadGroup = iota
	threadsSnoozed
	threadsDone
	threadGroups
)

func (g threadGroup) title() string {
	if g == threadsSnoozed {
		return "Snoozed"
	}
	return "Done"
}

func (t Thread) urgency() state.Urgency {
	return state.MaxUrgency(state.ParseUrgency(t.Agent.Status), state.MaxUrgency(t.Agent.Urgency, t.Agent.RolledUrgency))
}

func (t Thread) group() threadGroup {
	if t.Done {
		return threadsDone
	}
	if t.SnoozedUntil != 0 {
		return threadsSnoozed
	}
	return threadsActive
}

func orderThreads(rows []Thread) {
	slices.SortFunc(rows, func(a, b Thread) int {
		if n := cmp.Compare(a.group(), b.group()); n != 0 {
			return n
		}
		if a.SnoozedUntil != b.SnoozedUntil {
			return cmp.Compare(a.SnoozedUntil, b.SnoozedUntil)
		}
		if n := b.Latest.Compare(a.Latest); n != 0 {
			return n
		}
		x, y := a.Key(), b.Key()
		if n := cmp.Compare(x.Machine, y.Machine); n != 0 {
			return n
		}
		if n := cmp.Compare(x.Workspace, y.Workspace); n != 0 {
			return n
		}
		if n := cmp.Compare(x.Session, y.Session); n != 0 {
			return n
		}
		return cmp.Compare(x.Terminal, y.Terminal)
	})
}

type threadsLoaded struct {
	rows    []Thread
	loading bool
}

// threadRef is a row of the Threads list: a status header, or a thread. n
// tells apart threads with one key.
type threadRef struct {
	key     ThreadKey
	n       int
	header  bool
	group   threadGroup // of a header
	section string
	more    bool
}

// ThreadDisplay is what a thread's row shows, as Orca's Thread display menu has it. The zero value
// is the default: project badge, workspace name, last activity time and status.
type ThreadDisplay struct {
	HideProjectBadge, HideWorkspace, HideTime, HideStatus bool
	ProjectName, AgentIcon                                bool
}

// threadProject is the project of a thread's workspace.
type threadProject struct {
	name, review string
	avatar       avatarKey
}

type threadsModel struct {
	all     []Thread
	targets []threadRef
	order   []threadRef
	rows    map[threadRef]Thread
	// projects are the threads' projects, by machine and workspace.
	projects map[string]threadProject
	counts   [threadGroups]int
	// searching reports a filter, which shows every section unfolded.
	searching, loading bool
	nextWake           int64
}

func (s *State) threadGroupFolded(g threadGroup) bool {
	return g != threadsActive && !s.threadFolds[g]
}

// threadList is the mounted Threads section.
type threadList struct {
	*view
	model *ui.Memo[threadsModel]
}

func (v *view) newThreadList() *threadList {
	l := &threadList{view: v}
	loaded := ui.NewSignalFunc(threadsLoaded{}, func(a, b threadsLoaded) bool { return reflect.DeepEqual(a, b) })
	// Loading may start work, so it answers a change and never a binding.
	ui.WatchFunc(v.machines, func(machines, _ []MachineCatalog) {
		rows, loading := v.cb.LoadThreads(machines)
		rows = slices.Clone(rows)
		if !v.s.LegacySidebar {
			rows = withThreadWorkers(rows, machines)
		}
		if v.s.PruneThreadChoices(rows, time.Now()) {
			saveOptions(v.cb)
		}
		loaded.Set(threadsLoaded{rows, loading})
	}, nil)
	l.model = ui.NewMemoFunc(func() threadsModel {
		st := v.s
		st.Rev.Track()
		now := loaded.Get()
		botHomes := get(v.cb.BotHomes)
		filter := newProjectFilter(st.FilterQuery, false, false)
		machines := scopedMachines(st.MachineScope, v.machines())
		// A bot's chats live in Bots, as they do for Activity.
		rows := slices.DeleteFunc(slices.Clone(now.rows), func(row Thread) bool {
			return row.Closed && !st.LegacySidebar && !st.ShowClosedThreads ||
				len(st.MachineScope) > 0 && !slices.ContainsFunc(machines, func(m MachineCatalog) bool { return m.ID == row.Agent.MachineID }) ||
				botHomes[agentMachineKey(row.Agent.MachineID, row.Agent.WorktreeID)] ||
				len(filter.terms) > 0 && !filter.textMatch(row.Agent.Name, row.Agent.Provider, row.WorkspaceName, row.MachineName)
		})
		m := threadsModel{rows: make(map[threadRef]Thread, len(rows)), projects: map[string]threadProject{}, searching: len(filter.terms) > 0, loading: now.loading}
		at := time.Now()
		for i := range rows {
			choice := st.ThreadChoiceFor(rows[i], at)
			rows[i].Done, rows[i].SnoozedUntil = choice.Done, choice.SnoozedUntil
			if until := choice.SnoozedUntil; until > at.UnixMilli() && (m.nextWake == 0 || until < m.nextWake) {
				m.nextWake = until
			}
		}
		orderThreads(rows)
		m.all = rows
		for _, machine := range v.machines() {
			byID := make(map[string]threadProject, len(machine.Projects))
			for i, project := range machine.Projects {
				byID[project.ID] = threadProject{name: ProjectLabel(project), avatar: avatarKey{project.BadgeColor, i}}
			}
			for _, wt := range machine.Spaces {
				if project, ok := byID[wt.RepoID]; ok {
					project.review = wt.PRState
					m.projects[agentMachineKey(machine.ID, wt.ID)] = project
				}
			}
		}
		lastSection := ""
		if st.ThreadsView && !st.LegacySidebar && st.ThreadGroupBy != "None" {
			m.arrangeThreads(st.ThreadGroupBy)
		}
		for _, row := range rows {
			g := row.group()
			if st.ThreadsView && !st.LegacySidebar && st.ThreadGroupBy != "None" && g == threadsActive {
				section := m.sectionTitle(row, st.ThreadGroupBy)
				if section != lastSection {
					m.order = append(m.order, threadRef{header: true, section: section})
					lastSection = section
				}
				if !m.searching && st.threadSections[st.threadSectionKey(section)] {
					continue
				}
			}
			if !st.LegacySidebar && !st.ThreadsView && !row.ThreadHome && g == threadsActive {
				continue
			}
			if g != threadsActive && m.counts[g] == 0 {
				m.order = append(m.order, threadRef{header: true, group: g})
			}
			m.counts[g]++
			if !m.searching && st.threadGroupFolded(g) {
				continue
			}
			ref := threadRef{key: row.Key()}
			for {
				if _, taken := m.rows[ref]; !taken {
					break
				}
				ref.n++
			}
			m.rows[ref] = row
			m.order = append(m.order, ref)
			m.targets = append(m.targets, ref)
		}
		if st.ThreadsView && !st.LegacySidebar && !m.searching && st.ThreadGroupBy != "None" {
			l.capSections(&m)
		}
		return m
	}, never)
	ctx := ui.Current()
	cancel := func() {}
	ui.Watch(func() int64 { return l.model.Get().nextWake }, func(until, _ int64) {
		cancel()
		if until != 0 {
			cancel = ctx.After(max(time.Millisecond, time.Until(time.UnixMilli(until))), func() {
				if v.s.PruneThreadChoices(loaded.Peek().rows, time.Now()) {
					saveOptions(v.cb)
				}
				v.s.Rev.Touch()
			})
		}
	})
	ui.OnCleanup(func() { cancel() })
	return l
}

// threadsMaxPercent is the share of the sidebar Threads may take before it scrolls.
const threadsMaxPercent = 40

func (l *threadList) render() {
	st, p := l.s, l.p
	folded := track(l.view, func() bool { return st.ThreadsFolded })
	order := ui.NewMemoFunc(func() []threadRef { return l.model.Get().order }, slices.Equal)
	wrap := ui.Column().Style(fillWidth, style.MinWidth(0), style.Overflow(style.Clip), style.Background(p.BgSidebar), style.Dynamic(func() style.Attr {
		switch {
		case folded():
			return style.NoShrink(true)
		case l.projectsFolded() && st.BotsFolded:
			return style.Of(style.Grow(1), style.MinHeight(sectionHeaderHeight))
		case st.ThreadsHeight > 0:
			return style.Of(style.MaxHeight(min(max(st.ThreadsHeight, botsMinHeight), botsMaxStoredHeight)), style.MinHeight(sectionHeaderHeight))
		}
		return style.Of(style.MaxHeight(style.Percent(threadsMaxPercent)), style.MinHeight(sectionHeaderHeight))
	}))
	wrap.Children(func() {
		ui.Show(func() bool { return folded() || l.projectsFolded() }, func() { theme.HDivider(p.BorderSubtle) }, func() {
			l.sectionSeam(wrap, "Resize projects and threads", -1, &st.ThreadsHeight)
		})
		uikit.SidebarSectionHeader(p, uikit.SidebarHeader{Title: func() string { return "Threads" }, Fold: &uikit.SectionFold{
			Collapsed: folded,
			Label: func() string {
				if folded() {
					return "Expand Threads"
				}
				return "Collapse Threads"
			},
			OnToggle: func() {
				st.ThreadsFolded = !st.ThreadsFolded
				st.Rev.Touch()
				saveOptions(l.cb)
			},
		}, Actions: func() {
			if l.cb.OnStartThread != nil {
				l.newThreadButtons()
			}
			l.displayMenu()
		}})
		ui.Show(func() bool { return !folded() }, func() {
			ui.Show(func() bool { return len(order.Get()) > 0 }, func() {
				ui.ScrollView().Key("sidebar-threads").Style(fillWidth, style.Grow(1), style.MinHeight(0), style.PaddingBottom(4)).Children(func() {
					ui.For(order, func(r threadRef) threadRef { return r }, func(r threadRef) {
						if r.header {
							l.groupRow(r.group)
							return
						}
						l.threadRow(r)
					})
				})
			}, l.notice)
		})
	})
}

// threadPlace is a workspace a new thread can start in.
type threadPlace struct {
	machine, workspace       string
	title, detail, key, find string
	avatar                   avatarKey
	inProject, current       bool
}

// threadPlaces lists the workspaces of every machine that answers, the open one first.
func (l *threadList) threadPlaces() []threadPlace {
	d, botHomes := l.data.Get(), get(l.cb.BotHomes)
	machines, open := d.machines, d.snap.ActiveWorktreeID
	var places []threadPlace
	for _, m := range machines {
		if !m.Active && !machineOnline(m) {
			continue
		}
		projects := make(map[string]threadProject, len(m.Projects))
		for i, project := range m.Projects {
			projects[project.ID] = threadProject{name: ProjectLabel(project), avatar: avatarKey{project.BadgeColor, i}}
		}
		for _, wt := range m.Spaces {
			if wt.Archived || wt.CreatedByAutomation || IsThreadHome(wt) || botHomes[agentMachineKey(m.ID, wt.ID)] {
				continue
			}
			project, inProject := projects[wt.RepoID]
			place := threadPlace{
				machine: m.ID, workspace: wt.ID, title: wt.Name, detail: wt.Path, key: agentMachineKey(m.ID, wt.ID),
				avatar: project.avatar, inProject: inProject, current: m.Active && wt.ID == open,
			}
			if project.name != "" && project.name != wt.Name {
				place.title = project.name + " / " + wt.Name
			}
			if len(machines) > 1 && m.Name != "" {
				place.detail = m.Name + " · " + wt.Path
			}
			place.find = place.title + " " + wt.Branch + " " + place.detail
			places = append(places, place)
		}
	}
	slices.SortStableFunc(places, func(a, b threadPlace) int {
		switch {
		case a.current == b.current:
			return 0
		case a.current:
			return -1
		}
		return 1
	})
	return places
}

// newThreadButtons start a thread in Home, or in a workspace picked from a list, as Orca's do.
func (l *threadList) newThreadButtons() {
	st, p, cb := l.s, l.p, l.cb
	busy := func() bool { return get(cb.StartingThread) }
	start := func(machine, workspace string) {
		st.threadPickerOpen.Set(false)
		if st.ThreadsFolded {
			st.ThreadsFolded = false
			st.Rev.Touch()
			saveOptions(cb)
		}
		if !st.LegacySidebar && cb.OnLaunchThread != nil {
			cb.OnLaunchThread(machine, workspace)
		} else {
			cb.OnStartThread(machine, workspace)
		}
	}
	uikit.HeaderIcon(icons.Rename, p, uikit.ActionIconProps{Title: "New thread", Tooltip: "New thread", Disabled: busy}).
		OnClick(func() { start(activeMachineID(l.machines()), "") })
	btn := uikit.HeaderIcon(icons.ChevronDown, p, uikit.ActionIconProps{Title: "New thread in…", Tooltip: "New thread in…", Active: st.threadPickerOpen.Get, Disabled: busy})
	btn.OnClick(func() {
		st.threadPickerQuery.Set("")
		st.threadPickerOpen.Set(!st.threadPickerOpen.Peek())
	})
	ui.PopoverBase(btn, st.threadPickerOpen, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 320, p)
		matches := ui.NewMemoFunc(func() []threadPlace {
			q := newProjectFilter(st.threadPickerQuery.Get(), false, false)
			return slices.DeleteFunc(l.threadPlaces(), func(place threadPlace) bool { return !q.textMatch(place.find) })
		}, slices.Equal)
		homes := ui.NewMemoFunc(func() []threadPlace {
			machines := l.machines()
			q := newProjectFilter(st.threadPickerQuery.Get(), false, false)
			var homes []threadPlace
			for _, m := range machines {
				if !m.Active && !machineOnline(m) || !q.textMatch("Home No project", m.Name) {
					continue
				}
				label := "No project"
				if len(machines) > 1 {
					label += " · " + m.Name
				}
				homes = append(homes, threadPlace{machine: m.ID, title: label, current: m.Active})
			}
			slices.SortStableFunc(homes, func(a, b threadPlace) int {
				if a.current == b.current {
					return 0
				}
				if a.current {
					return -1
				}
				return 1
			})
			return homes
		}, slices.Equal)
		uikit.Input(st.threadPickerQuery, p, uikit.InputProps{Label: "Search workspaces", Placeholder: "Search workspaces…", Prefix: icons.Search, Clearable: true}).OnSubmit(func() {
			if found := homes.Peek(); len(found) > 0 {
				start(found[0].machine, "")
			} else if found := matches.Peek(); len(found) > 0 {
				start(found[0].machine, found[0].workspace)
			}
		})
		ui.Text("New thread in…").Style(style.Padding(6, 8, 2, 8), style.FontSize(theme.FontXS), weight(theme.WeightSemibold), style.TextColor(p.TextMuted))
		ui.ScrollView().Style(fillWidth, style.MaxHeight(320)).Children(func() {
			ui.For(homes, func(place threadPlace) string { return place.machine }, func(place threadPlace) {
				scopeRow(place.title, "New thread in Home"+strings.TrimPrefix(place.title, "No project"), icons.House, nil, false, p).OnClick(func() { start(place.machine, "") })
			})
			ui.For(matches, func(place threadPlace) string { return place.key }, func(place threadPlace) {
				ui.ButtonBase().Label("New thread in "+place.title).Tooltip(place.detail).
					Style(fillWidth, style.Height(40), style.PaddingX(8), style.Radius(theme.RadiusSM), pointer, theme.ButtonTransition, hoverFill(p.BgHover)).
					OnClick(func() { start(place.machine, place.workspace) }).Children(func() {
					ui.Row().Style(fillWidth, style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Row().Style(size(14, 14), style.NoShrink(true), centered).Children(func() {
							if place.inProject {
								ui.Box().Style(size(8, 8), style.Radius(2.5), style.Background(place.avatar.color()))
							} else {
								ui.Icon(icons.Folder).Style(size(14, 14), style.TextColor(p.TextMuted))
							}
						})
						ui.Column().Style(grow, style.Gap(1)).Children(func() {
							ui.Text(place.title).Style(fillWidth, style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary), oneLine)
							ui.Text(place.detail).Style(fillWidth, style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), oneLine)
						})
						if place.current {
							ui.Text("Current").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.NoShrink(true))
						}
					})
				})
			})
			ui.Show(func() bool { return len(matches.Get()) == 0 && len(homes.Get()) == 0 }, func() {
				ui.Text("No matching workspaces").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.Padding(8))
			})
		})
	})
}

// displayMenu chooses what a thread's row shows.
func (l *threadList) displayMenu() {
	st, p := l.s, l.p
	btn := uikit.HeaderIcon(icons.Sliders, p, uikit.ActionIconProps{Title: "Thread display", Tooltip: "Thread display", Active: st.threadDisplayOpen.Get})
	btn.OnClick(func() { st.threadDisplayOpen.Set(!st.threadDisplayOpen.Peek()) })
	ui.PopoverBase(btn, st.threadDisplayOpen, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 220, p)
		if st.ThreadsView && !st.LegacySidebar {
			ui.Text("Group by").Style(style.Padding(4, 8), style.FontSize(theme.FontXS), weight(theme.WeightSemibold), style.TextColor(p.TextMuted))
			for _, label := range []string{"Project", "PR status", "Agent status", "None"} {
				scopeRow(label, "Group threads by "+label, icons.ListFilter, track(l.view, func() bool { return cmp.Or(st.ThreadGroupBy, "Project") == label }), false, p).OnClick(func() {
					st.ThreadGroupBy = label
					st.threadDisplayOpen.Set(false)
					st.Rev.Touch()
					saveOptions(l.cb)
				})
			}
			theme.HDivider(p.BorderSubtle)
		}
		ui.Text("Thread display").Style(style.Padding(4, 8), style.FontSize(theme.FontXS), weight(theme.WeightSemibold), style.TextColor(p.TextMuted))
		d := &st.ThreadDisplay
		project, agent := &d.ProjectName, &d.AgentIcon
		if !st.LegacySidebar {
			project, agent = &st.HideThreadProject, &st.HideThreadAgent
			l.checkOption("Pull requests", func() bool { return !st.HideThreadReviews }, func(on bool) {
				st.HideThreadReviews = !on
				saveOptions(l.cb)
			})
		} else {
			l.checkOption("Project badge", func() bool { return !d.HideProjectBadge }, func(on bool) {
				d.HideProjectBadge = !on
				saveOptions(l.cb)
			})
		}
		for _, option := range []struct {
			label string
			field *bool
			on    bool // the field's value while the option is checked
		}{
			{"Workspace name", &d.HideWorkspace, false},
			{"Project name", project, st.LegacySidebar},
			{"Agent icon", agent, st.LegacySidebar},
			{"Last activity time", &d.HideTime, false},
			{"Status indicator", &d.HideStatus, false},
			{"Plain terminals", &st.ShowPlainTerminals, true},
			{"Closed threads", &st.ShowClosedThreads, true},
		} {
			l.checkOption(option.label, func() bool { return *option.field == option.on }, func(checked bool) {
				*option.field = checked == option.on
				saveOptions(l.cb)
			})
		}
	})
}

// notice says why Threads lists nothing.
func (l *threadList) notice() {
	p := l.p
	text := func() string {
		switch m := l.model.Get(); {
		case m.searching:
			return "No threads match"
		case m.loading:
			return "Loading threads…"
		}
		return "No threads yet. Start a chat here or in a workspace."
	}
	ui.Text(text).Style(fillWidth, style.Padding(2, 9, 10, 9), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.Pretty(true))
}

// groupRow is the header of a status section; it folds the section.
func (l *threadList) groupRow(g threadGroup) {
	st, p := l.s, l.p
	folded := func() bool { return !l.model.Get().searching && st.threadGroupFolded(g) }
	ui.Row().Style(fillWidth, style.PaddingX(5)).Children(func() {
		ui.ButtonBase().Label(func() string {
			if folded() {
				return "Expand " + g.title() + " threads"
			}
			return "Collapse " + g.title() + " threads"
		}).Style(fillWidth, style.PaddingLeft(uikit.SidebarTextInset-uikit.SidebarInset), style.PaddingRight(6), style.Height(theme.ControlSM), style.Radius(theme.RadiusSM), pointer, hoverFill(p.BgHover)).
			OnClick(func() {
				if st.threadFolds == nil {
					st.threadFolds = make(map[threadGroup]bool)
				}
				st.threadFolds[g] = !st.threadFolds[g]
				st.Rev.Touch()
			}).Children(func() {
			ui.Row().Style(fillWidth, style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(g.title()).Style(style.FontSize(theme.FontXS), weight(theme.WeightSemibold), style.TextColor(p.TextMuted))
				ui.Text(func() string { return strconv.Itoa(l.model.Get().counts[g]) }).Style(grow, style.FontSize(theme.FontXS), tabularNums, style.TextColor(p.TextMuted))
				ui.Icon(chevronGlyph(func() bool { return !folded() })).Style(size(11, 11), style.NoShrink(true), style.TextColor(p.TextMuted))
			})
		})
	})
}

// threadView is what a thread's row shows.
type threadView struct {
	title, subtitle, context, verb, provider string
	projectName, review                      string
	since                                    int64 // Unix nanoseconds; 0 is unknown
	urgency                                  state.Urgency
	badge                                    avatarKey
	active, pending, closed, closable        bool
	deletable, failed                        bool
	done, snoozed, unread                    bool
	hasBadge, icon, time, mark               bool
}

func (l *threadList) threadView(ref threadRef) threadView {
	m := l.model.Get()
	row, ok := m.rows[ref]
	if !ok {
		return threadView{}
	}
	machines, a, show := l.machines(), row.Agent, l.s.ThreadDisplay
	project, inProject := m.projects[agentMachineKey(a.MachineID, a.WorktreeID)]
	workspace := row.WorkspaceName
	if row.ThreadHome {
		workspace = "No project"
	} else if workspace == "" {
		workspace = a.WorktreeID
	}
	t := threadView{
		title: theme.CleanDisplayText(a.Name), verb: "Open thread", provider: a.Provider, pending: row.Pending, closed: row.Closed,
		badge: project.avatar, hasBadge: inProject && !show.HideProjectBadge, icon: show.AgentIcon,
		time: !show.HideTime, mark: !show.HideStatus && !row.Closed,
		done: row.Done, snoozed: row.SnoozedUntil != 0, unread: a.Unread || a.RolledUnread,
	}
	if t.title == "" {
		t.title = "New thread"
	}
	// The row's second line; the full place is always in the tooltip and for a screen reader.
	var place, full []string
	alreadyNamed := ""
	if !l.s.LegacySidebar {
		t.icon = !l.s.HideThreadAgent && a.Provider != ""
		if !l.s.HideThreadReviews {
			t.review = project.review
		}
		underProject := row.group() == threadsActive && (!l.s.ThreadsView || cmp.Or(l.s.ThreadGroupBy, "Project") == "Project")
		if underProject {
			alreadyNamed = project.name
			if !l.s.ThreadsView {
				alreadyNamed = workspace
			}
		} else if !l.s.HideThreadProject && !row.ThreadHome {
			t.projectName = cmp.Or(project.name, workspace)
			alreadyNamed = t.projectName
		}
		t.hasBadge = false
	} else if show.ProjectName && project.name != "" {
		place = append(place, project.name)
		alreadyNamed = project.name
	}
	if !row.ThreadHome && !show.HideWorkspace && workspace != alreadyNamed && (l.s.LegacySidebar || workspace != t.title) {
		place = append(place, workspace)
	}
	if project.name != "" && project.name != workspace {
		full = append(full, project.name)
	}
	full = append(full, workspace)
	if len(machines) > 1 && row.MachineName != "" {
		place, full = append(place, row.MachineName), append(full, row.MachineName)
	}
	if row.SnoozedUntil != 0 {
		place = append(place, "Until "+time.UnixMilli(row.SnoozedUntil).Format("Mon 15:04"))
	}
	t.subtitle, t.context = strings.Join(place, " · "), strings.Join(full, " · ")
	if !row.Latest.IsZero() {
		t.since = row.Latest.UnixNano()
	}
	t.deletable = (row.ThreadHome || !l.s.LegacySidebar && a.WorktreeID != "") && !row.Pending && a.SessionID != "" && a.TerminalHandle == "" && l.cb.OnDeleteThread != nil
	if row.Closed {
		if !row.Done {
			t.verb = "Reopen thread"
		}
		return t
	}
	t.urgency = row.urgency()
	t.failed = agentFailed(&a)
	t.active = workspaceVisible(l.cb) && a.MachineID == activeMachineID(machines) && (a.SessionID != "" && a.SessionID == get(l.cb.ActiveSessionID) ||
		a.TerminalHandle != "" && a.TerminalHandle == get(l.cb.ActiveTerminalHandle))
	if a.TerminalHandle != "" {
		t.closable = l.cb.OnCloseAgent != nil
	} else {
		t.closable = !row.Pending && a.SessionID != "" && l.cb.OnCloseThread != nil
	}
	return t
}

func (v *view) renderDeleteThreadDialog() {
	st, p := v.s, v.p
	uikit.Modal(st.deleteThreadOpen, p, uikit.ModalProps{
		Title: "Delete thread?", Width: 420, OkText: "Delete thread", DangerOk: true,
		SubtitleFunc: track(v, func() string {
			return cmp.Or(theme.CleanDisplayText(st.deleteThreadTarget.Agent.Name), "New conversation")
		}),
		OnOk: func() {
			if !st.deleteThreadOpen.Peek() {
				return
			}
			row := st.deleteThreadTarget
			st.deleteThreadOpen.Set(false)
			if v.cb.OnDeleteThread != nil {
				v.cb.OnDeleteThread(row)
			}
		},
	}, func() {
		ui.Text("This stops any running agent and permanently deletes this conversation and its history. Workspace files are kept.").
			Style(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextSecondary))
	})
}

func threadTabReference(row Thread) string {
	if row.Closed || row.Pending || row.Agent.ParentID != "" {
		return ""
	}
	id := cmp.Or(row.HostTabID, row.Agent.ChatTabID)
	if id == "" {
		return ""
	}
	if row.Agent.TerminalHandle != "" {
		parent, _, _ := strings.Cut(id, "::")
		return "orcaTabId: " + parent + "\ntabKind: terminal"
	}
	if row.Agent.SessionID == "" {
		return ""
	}
	return "orcaTabId: " + id + "\ntabKind: chat\norcaSessionId: " + row.Agent.SessionID
}

func (l *threadList) threadPreview(anchor ui.Element, ref threadRef, now *ui.Memo[threadView], held func() bool) {
	ctx, p := ui.Current(), l.p
	open := ui.NewSignal(false)
	cancel := func() {}
	hide := func() { cancel(); open.Set(false) }
	ui.OnCleanup(func() { cancel() })
	anchor.OnPressInside(hide).OnHover(func(over bool) {
		hide()
		if over && !held() {
			cancel = ctx.After(300*time.Millisecond, func() { open.Set(!held()) })
		}
	})
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 292, p)
		panel.PassThrough(true).Style(style.Padding(12), style.Gap(7), style.Background(p.BgPanel))
		ui.Text(func() string { return now.Get().title }).Style(fillWidth, style.FontSize(theme.FontBase), weight(theme.WeightSemibold), style.TextColor(p.TextPrimary), style.MaxLines(3), style.Ellipsis("…"))
		ui.Text(func() string { return now.Get().context }).Style(fillWidth, style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.MaxLines(2), style.Ellipsis("…"))
		theme.HDivider(p.BorderSubtle)
		ui.Row().Style(fillWidth, style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.DynamicOn(func() string { return now.Get().provider }, func(provider string) {
				if provider != "" {
					icons.RenderAgent(provider, 14, p.TextSecondary)
				}
			})
			ui.Text(func() string { return orcarpc.BotAgentLabel(now.Get().provider) }).Style(grow, oneLine, style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
			ui.Text(func() string {
				t := now.Get()
				switch {
				case t.done:
					return "Done"
				case t.snoozed:
					return "Snoozed"
				case t.closed:
					return "Closed"
				case t.failed:
					return "Failed"
				case t.urgency == state.UrgencyDone && t.unread:
					return "Agent finished · Unread"
				case t.urgency == state.UrgencyDone:
					return "Agent finished"
				default:
					return urgencySectionTitle(t.urgency)
				}
			}).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted))
		})
		if !l.s.LegacySidebar {
			ui.DynamicOn(func() string {
				a := l.model.Get().rows[ref].Agent
				if a.TerminalHandle != "" && l.cb.TerminalSummary != nil {
					if reply := cleanAgentTitle(l.cb.TerminalSummary(a.MachineID, a.TerminalHandle)); reply != "" {
						return reply
					}
				}
				return cleanAgentTitle(a.Summary)
			}, func(summary string) {
				if summary != "" && summary != now.Peek().title {
					ui.Text(summary).Style(fillWidth, style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary), style.MaxLines(5), style.Ellipsis("…"))
				}
			})
		}
	}, ui.Placement{Side: ui.SideRight, Offset: 14})
}

// threadRow lays a thread out as Orca's card does: the title with its time and status, and under
// it where the thread runs.
func (l *threadList) threadRow(ref threadRef) {
	p, cb := l.p, l.cb
	now := ui.NewMemo(func() threadView { return l.threadView(ref) })
	act := func(fn func(Thread)) {
		if row, ok := l.model.Peek().rows[ref]; ok && fn != nil {
			fn(row)
		}
	}
	title := func() string { return now.Get().title }
	active := func() bool { return now.Get().active }
	twoLines := func() bool { return now.Get().subtitle != "" }
	// A thread at rest reads quieter than one that works or waits.
	quiet := func() bool { t := now.Get(); return !t.active && !t.unread }
	action := func() string {
		if now.Get().done {
			return "Mark as not done"
		}
		if now.Get().snoozed {
			return "Wake thread"
		}
		return "Mark as done"
	}
	open := ui.NewSignal(false)
	choose := func(until time.Time, wake bool) {
		act(func(row Thread) {
			if row.Pending {
				return
			}
			if until.IsZero() {
				done := !row.Done && !wake
				if done && row.urgency() >= state.UrgencyWorking {
					return
				}
				l.s.SetThreadDone(row, done)
			} else {
				l.s.SnoozeThread(row, until)
			}
			l.s.Rev.Touch()
			saveOptions(cb)
		})
	}
	toggle := func() { choose(time.Time{}, now.Peek().snoozed) }
	snooze := func(until time.Time) { choose(until, false) }
	custom := func() { act(l.s.threadSnooze.show) }
	closeTab := func() {
		act(func(row Thread) {
			if row.Agent.TerminalHandle != "" {
				cb.OnCloseAgent(&row.Agent)
			} else {
				cb.OnCloseThread(row)
			}
		})
	}
	remove := func() {
		act(func(row Thread) {
			if !row.ThreadHome || row.Pending {
				return
			}
			l.s.deleteThreadTarget = row
			l.s.Rev.Touch()
			l.s.deleteThreadOpen.Set(true)
		})
	}
	ui.Row().Group().Style(fillWidth, style.PaddingX(5), style.PaddingY(1), style.Align(style.Center)).Children(func() {
		card := ui.ButtonBase().Label(func() string { t := now.Get(); return t.verb + ": " + t.title }).
			Description(func() string { return now.Get().context }).
			Disabled(func() bool { return now.Get().pending }).Selected(active).
			Style(grow, style.Dynamic(func() style.Attr {
				if !l.s.LegacySidebar {
					return style.Of(style.PaddingY(7), style.MinHeight(34))
				}
				if twoLines() {
					return style.Height(44)
				}
				return style.Height(theme.ControlMD)
			}), style.Justify(style.Center), style.Radius(theme.RadiusMD), style.PaddingLeft(8), style.PaddingRight(6), pointer, theme.ButtonTransition,
				hoverFill(p.BgHover), chosen(active, p)).
			ContextMenu(func(m *ui.Menu) {
				if now.Peek().pending {
					return
				}
				t := now.Peek()
				if cb.OnOpenThread != nil {
					label := "Open"
					if t.closed {
						label = "Open in a new tab"
					}
					m.Item(label).OnClick(func() { act(cb.OnOpenThread) })
				}
				if !l.s.LegacySidebar && cb.OnForkThreadTerminal != nil {
					source := l.model.Peek().rows[ref]
					if source.Agent.CanForkTerminal && source.Agent.WorktreeID != "" && source.Agent.TerminalHandle == "" && threadTabReference(source) != "" &&
						orcarpc.TerminalForkPrefix(source.Agent.Provider) != "" {
						m.Item("Continue with Terminal Agent").OnClick(func() {
							act(func(row Thread) {
								if row.Agent.CanForkTerminal && row.Key() == source.Key() && row.Agent.Provider == source.Agent.Provider &&
									threadTabReference(row) == threadTabReference(source) {
									cb.OnForkThreadTerminal(row)
								}
							})
						})
					}
				}
				if !l.s.LegacySidebar && !t.closed && cb.OnJumpToAgent != nil {
					l.workerMenu(m, ref)
				}
				if !t.closed && !t.snoozed && !t.done && cb.OnSetAgentUnread != nil {
					label := "Mark as unread"
					if t.unread {
						label = "Mark as read"
					}
					m.Item(label).OnClick(func() { act(func(row Thread) { cb.OnSetAgentUnread(&row.Agent, !t.unread) }) })
				}
				busy := !t.done && t.urgency >= state.UrgencyWorking
				label, run := ui.Untrack(action), toggle
				if t.snoozed && !l.s.LegacySidebar {
					label, run = "Mark as done", func() { choose(time.Time{}, false) }
				} else if t.snoozed {
					busy = false
				}
				done := m.Item(label).Disabled(busy).OnClick(run)
				if busy && !l.s.LegacySidebar {
					done.Subtitle("Running")
				}
				if t.snoozed && !l.s.LegacySidebar {
					m.Item("Wake thread").OnClick(toggle)
				} else if !t.done && !t.snoozed {
					m.Submenu("Snooze", func(menu *ui.Menu) {
						threadSnoozeMenu(func(label string, run func()) { menu.Item(label).OnClick(run) }, snooze, custom)
					})
				}
				if !l.s.LegacySidebar {
					if reference := threadTabReference(l.model.Peek().rows[ref]); reference != "" {
						m.Separator()
						m.Item("Copy ID").OnClick(func() { ui.Current().WriteClipboard(reference) })
					}
				}
				if t.closable {
					m.Item("Close tab").OnClick(closeTab)
				}
				if now.Peek().deletable {
					m.Separator()
					m.Item("Delete thread").OnClick(remove)
				}
			}).
			OnClick(func() { act(cb.OnOpenThread) }).Children(func() {
			if !l.s.LegacySidebar {
				l.detailedThread(now.Get, open.Get)
				return
			}
			ui.Column().Style(fillWidth, style.Gap(1)).Children(func() {
				ui.Row().Style(fillWidth, style.Gap(7), style.Align(style.Start)).Children(func() {
					// The marks sit on the title's line.
					lead := style.Of(style.Height(18), style.NoShrink(true), centered)
					ui.Show(func() bool { return now.Get().hasBadge }, func() {
						ui.Row().Style(lead).Children(func() {
							ui.DynamicOn(func() avatarKey { return now.Get().badge }, func(k avatarKey) {
								ui.Box().Style(size(8, 8), style.Radius(2.5), style.Background(k.color()))
							})
						})
					})
					ui.Show(func() bool { return now.Get().icon }, func() {
						ui.Row().Style(lead).Children(func() {
							// The logo is remade only for another provider: a status change leaves it alone.
							ui.DynamicOn(func() string { return now.Get().provider }, func(provider string) {
								icons.RenderAgent(provider, 14, p.TextSecondary)
							})
						})
					})
					ui.Column().Style(grow, style.Gap(1)).Children(func() {
						ui.Row().Style(fillWidth, style.Height(18), style.Gap(6), style.Align(style.Center)).Children(func() {
							ui.Text(title).Style(grow, style.FontSize(theme.FontSM), oneLine,
								style.TextColor(p.TextPrimary), style.When(quiet, style.TextColor(p.TextSecondary)), style.When(active, weight(theme.WeightMedium)))
							// The time and the status give their place to the close button under the pointer.
							yields := style.When(func() bool { return !now.Get().pending }, style.GroupHover(style.Opacity(0)))
							ui.Show(func() bool { return now.Get().time }, func() {
								ui.Row().Style(style.NoShrink(true), yields).Children(func() { ageLabel(func() int64 { return now.Get().since }, p) })
							})
							// The empty slot keeps the times aligned.
							ui.Show(func() bool { return now.Get().mark }, func() {
								ui.Row().Style(size(16, 16), style.NoShrink(true), centered, yields).Children(func() {
									ui.Show(func() bool { t := now.Get(); return t.urgency != state.UrgencyIdle && t.urgency != state.UrgencyDone }, func() {
										uikit.AgentStatus(func() state.Urgency { return now.Get().urgency }, true, p)
									}, func() {
										ui.Show(func() bool { return now.Get().unread }, func() {
											ui.Box().Style(size(6, 6), style.Radius(3), style.Background(p.Accent))
										})
									})
								})
							})
						})
						ui.Show(twoLines, func() {
							ui.Text(func() string { return now.Get().subtitle }).Style(fillWidth, style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), oneLine)
						})
					})
				})
			})
		})
		l.threadPreview(card, ref, now, open.Peek)
		ui.Show(func() bool { t := now.Get(); return !l.s.LegacySidebar && !t.pending && !t.snoozed && !t.done }, func() {
			ui.OnCleanup(func() { open.Set(false) })
			menu := ui.MenuBase(open)
			menu.Trigger.Label(func() string { return "Snooze: " + title() }).Tooltip("Snooze").
				Style(size(22, 22), centered, pointer, style.Position(style.Absolute), style.Top(3), style.Right(33), style.When(func() bool { return now.Get().closable }, style.Right(57)),
					style.Radius(theme.RadiusSM), hoverFill(p.BgHover), style.Opacity(0), style.GroupHover(style.Opacity(1)), style.Focused(style.Opacity(1)), style.When(open.Get, style.Opacity(1))).
				Children(func() { ui.Icon(icons.Clock).Style(size(14, 14), style.TextColor(p.TextSecondary)) })
			menu.Popup(func(panel ui.Element) {
				uikit.StyleMenuPopup(panel, 190, p)
				threadSnoozeMenu(func(label string, run func()) {
					uikit.MenuRow(menu, icons.Clock, label, "", false, nil, p).OnClick(func() { open.Set(false); run() })
				}, snooze, custom)
			})
		})
		ui.Show(func() bool {
			t := now.Get()
			return !t.pending && (!l.s.LegacySidebar || t.done || t.snoozed || t.urgency < state.UrgencyWorking)
		}, func() {
			ui.DynamicOn(action, func(label string) {
				icon := icons.Check
				if label != "Mark as done" {
					icon = icons.RotateCcw
				}
				busy := func() bool { return label == "Mark as done" && now.Get().urgency >= state.UrgencyWorking }
				uikit.ActionIcon(icon, p, uikit.ActionIconProps{TitleFunc: func() string { return label + ": " + title() }, TooltipRight: true, Disabled: busy, BoxSize: 22, GlyphSize: 14}).
					Tooltip(func() string {
						if busy() {
							return "This thread is running. Stop it or answer it first."
						}
						return label
					}).
					Style(style.Position(style.Absolute), style.Right(9), style.When(func() bool { return now.Get().closable }, style.Right(33)), style.Top(3), style.Opacity(0), style.GroupHover(style.Opacity(1)), style.Focused(style.Opacity(1)), style.When(open.Get, style.Opacity(1))).
					OnClick(toggle)
			})
		})
		// The close button lies over the end of the title's line, and shows with the pointer or the focus.
		ui.Show(func() bool { return now.Get().closable }, func() {
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{TitleFunc: func() string { return "Close thread: " + title() }, Tooltip: "Close thread", BoxSize: 22, GlyphSize: 12}).
				Style(style.Position(style.Absolute), style.Right(9), style.Top(3), style.Opacity(0), style.GroupHover(style.Opacity(1)), style.Focused(style.Opacity(1))).
				OnClick(closeTab)
		})
	})
}
