package sidebar

import (
	"cmp"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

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
}

func (t Thread) Key() ThreadKey {
	a := t.Agent
	return ThreadKey{a.MachineID, a.WorktreeID, a.SessionID, a.TerminalHandle}
}

// threadGroup is a status section of Threads, in the order the sections show.
type threadGroup uint8

const (
	threadsNeedYou threadGroup = iota
	threadsWorking
	threadsDone
	threadsIdle
	threadsHistory
	threadGroups
)

func (g threadGroup) title() string {
	switch g {
	case threadsNeedYou:
		return urgencySectionTitle(state.UrgencyBlocked)
	case threadsWorking:
		return urgencySectionTitle(state.UrgencyWorking)
	case threadsDone:
		return urgencySectionTitle(state.UrgencyDone)
	case threadsHistory:
		return "History"
	}
	return urgencySectionTitle(state.UrgencyIdle)
}

func (t Thread) urgency() state.Urgency {
	return state.MaxUrgency(t.Agent.Urgency, t.Agent.RolledUrgency)
}

func (t Thread) group() threadGroup {
	if t.Closed {
		return threadsHistory
	}
	switch t.urgency() {
	case state.UrgencyBlocked:
		return threadsNeedYou
	case state.UrgencyWorking:
		return threadsWorking
	case state.UrgencyDone:
		return threadsDone
	}
	return threadsIdle
}

// orderThreads sorts by status section, then newest first.
func orderThreads(rows []Thread) {
	slices.SortFunc(rows, func(a, b Thread) int {
		if n := cmp.Compare(a.group(), b.group()); n != 0 {
			return n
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
	key    ThreadKey
	n      int
	header bool
	group  threadGroup // of a header
}

// ThreadDisplay is what a thread's row shows, as Orca's Thread display menu has it. The zero value
// is the default: project badge, workspace name, last activity time and status.
type ThreadDisplay struct {
	HideProjectBadge, HideWorkspace, HideTime, HideStatus bool
	ProjectName, AgentIcon                                bool
}

// threadProject is the project of a thread's workspace.
type threadProject struct {
	name   string
	avatar avatarKey
}

type threadsModel struct {
	order []threadRef
	rows  map[threadRef]Thread
	// projects are the threads' projects, by machine and workspace.
	projects map[string]threadProject
	counts   [threadGroups]int
	// searching reports a filter, which shows every section unfolded.
	searching, loading bool
}

// threadGroupFolded reports a folded status section. History starts folded:
// it is long, and nothing in it runs.
func (s *State) threadGroupFolded(g threadGroup) bool {
	return s.threadFolds[g] != (g == threadsHistory)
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
		loaded.Set(threadsLoaded{slices.Clone(rows), loading})
	}, nil)
	l.model = ui.NewMemoFunc(func() threadsModel {
		st := v.s
		st.Rev.Track()
		now := loaded.Get()
		botHomes := get(v.cb.BotHomes)
		filter := newProjectFilter(st.FilterQuery, false, false)
		// A bot's chats live in Bots, as they do for Activity.
		rows := slices.DeleteFunc(slices.Clone(now.rows), func(row Thread) bool {
			return botHomes[agentMachineKey(row.Agent.MachineID, row.Agent.WorktreeID)] ||
				len(filter.terms) > 0 && !filter.textMatch(row.Agent.Name, row.Agent.Provider, row.WorkspaceName, row.MachineName)
		})
		orderThreads(rows)
		m := threadsModel{rows: make(map[threadRef]Thread, len(rows)), projects: map[string]threadProject{}, searching: len(filter.terms) > 0, loading: now.loading}
		for _, machine := range v.machines() {
			byID := make(map[string]threadProject, len(machine.Projects))
			for i, project := range machine.Projects {
				byID[project.ID] = threadProject{ProjectLabel(project), avatarKey{project.BadgeColor, i}}
			}
			for _, wt := range machine.Spaces {
				if project, ok := byID[wt.RepoID]; ok {
					m.projects[agentMachineKey(machine.ID, wt.ID)] = project
				}
			}
		}
		for _, row := range rows {
			g := row.group()
			if m.counts[g] == 0 {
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
		}
		return m
	}, never)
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
			projects[project.ID] = threadProject{ProjectLabel(project), avatarKey{project.BadgeColor, i}}
		}
		for _, wt := range m.Spaces {
			if wt.Archived || wt.CreatedByAutomation || botHomes[agentMachineKey(m.ID, wt.ID)] {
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
		cb.OnStartThread(machine, workspace)
	}
	uikit.HeaderIcon(icons.Rename, p, uikit.ActionIconProps{Title: "New thread", Tooltip: "New thread", Disabled: busy}).
		OnClick(func() { start("", "") })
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
		homeShown := func() bool {
			return newProjectFilter(st.threadPickerQuery.Get(), false, false).textMatch("Home")
		}
		uikit.Input(st.threadPickerQuery, p, uikit.InputProps{Label: "Search workspaces", Placeholder: "Search workspaces…", Prefix: icons.Search, Clearable: true}).OnSubmit(func() {
			if found := matches.Peek(); len(found) > 0 {
				start(found[0].machine, found[0].workspace)
			} else if ui.Untrack(homeShown) {
				start("", "")
			}
		})
		ui.Text("New thread in…").Style(style.Padding(6, 8, 2, 8), style.FontSize(theme.FontXS), weight(theme.WeightSemibold), style.TextColor(p.TextMuted))
		ui.ScrollView().Style(fillWidth, style.MaxHeight(320)).Children(func() {
			ui.Show(homeShown, func() {
				scopeRow("Home", "New thread in Home", icons.House, nil, false, p).OnClick(func() { start("", "") })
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
			ui.Show(func() bool { return len(matches.Get()) == 0 && !homeShown() }, func() {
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
		ui.Text("Thread display").Style(style.Padding(4, 8), style.FontSize(theme.FontXS), weight(theme.WeightSemibold), style.TextColor(p.TextMuted))
		d := &st.ThreadDisplay
		for _, option := range []struct {
			label string
			field *bool
			on    bool // the field's value while the option is checked
		}{
			{"Project badge", &d.HideProjectBadge, false},
			{"Workspace name", &d.HideWorkspace, false},
			{"Project name", &d.ProjectName, true},
			{"Agent icon", &d.AgentIcon, true},
			{"Last activity time", &d.HideTime, false},
			{"Status indicator", &d.HideStatus, false},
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
		return "No threads yet. Agents and chats you start in a workspace show here by status."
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
				ink := p.TextMuted
				if g == threadsNeedYou {
					ink = p.UrgencyBlocked
				}
				ui.Text(g.title()).Style(style.FontSize(theme.FontXS), weight(theme.WeightSemibold), style.TextColor(ink))
				ui.Text(func() string { return strconv.Itoa(l.model.Get().counts[g]) }).Style(grow, style.FontSize(theme.FontXS), tabularNums, style.TextColor(p.TextMuted))
				ui.Icon(chevronGlyph(func() bool { return !folded() })).Style(size(11, 11), style.NoShrink(true), style.TextColor(p.TextMuted))
			})
		})
	})
}

// threadView is what a thread's row shows.
type threadView struct {
	title, subtitle, context, verb, provider string
	since                                    int64 // Unix nanoseconds; 0 is unknown
	urgency                                  state.Urgency
	badge                                    avatarKey
	active, pending, closed, closable        bool
	deletable                                bool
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
	if workspace == "" {
		workspace = a.WorktreeID
	}
	t := threadView{
		title: theme.CleanDisplayText(a.Name), verb: "Open thread", provider: a.Provider, pending: row.Pending, closed: row.Closed,
		badge: project.avatar, hasBadge: inProject && !show.HideProjectBadge, icon: show.AgentIcon,
		time: !show.HideTime, mark: !show.HideStatus && !row.Closed,
	}
	if t.title == "" {
		t.title = "New conversation"
	}
	// The row's second line; the full place is always in the tooltip and for a screen reader.
	var place, full []string
	if show.ProjectName && project.name != "" {
		place = append(place, project.name)
	}
	if !show.HideWorkspace && (len(place) == 0 || workspace != project.name) {
		place = append(place, workspace)
	}
	if project.name != "" && project.name != workspace {
		full = append(full, project.name)
	}
	full = append(full, workspace)
	if len(machines) > 1 && row.MachineName != "" {
		place, full = append(place, row.MachineName), append(full, row.MachineName)
	}
	t.subtitle, t.context = strings.Join(place, " · "), strings.Join(full, " · ")
	if !row.Latest.IsZero() {
		t.since = row.Latest.UnixNano()
	}
	t.deletable = row.ThreadHome && !row.Pending && a.SessionID != "" && a.TerminalHandle == "" && l.cb.OnDeleteThread != nil
	if row.Closed {
		t.verb = "Reopen thread"
		return t
	}
	t.urgency = row.urgency()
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
	quiet := func() bool { t := now.Get(); return !t.active && t.urgency <= state.UrgencyDone }
	ui.Row().Group().Style(fillWidth, style.PaddingX(5), style.PaddingY(1), style.Align(style.Center)).Children(func() {
		ui.ButtonBase().Label(func() string { t := now.Get(); return t.verb + ": " + t.title }).
			Description(func() string { return now.Get().context }).Tooltip(func() string { t := now.Get(); return t.title + " — " + t.context }).
			Disabled(func() bool { return now.Get().pending }).Selected(active).
			Style(grow, style.Height(func() float32 {
				if twoLines() {
					return 44
				}
				return theme.ControlMD
			}), style.Justify(style.Center), style.Radius(theme.RadiusMD), style.PaddingLeft(8), style.PaddingRight(6), pointer, theme.ButtonTransition,
				hoverFill(p.BgHover), chosen(active, p)).
			OnClick(func() { act(cb.OnOpenThread) }).Children(func() {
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
						yields := style.When(func() bool { t := now.Get(); return t.closable || t.deletable }, style.GroupHover(style.Opacity(0)))
						ui.Show(func() bool { return now.Get().time }, func() {
							ui.Row().Style(style.NoShrink(true), yields).Children(func() { ageLabel(func() int64 { return now.Get().since }, p) })
						})
						// The empty slot keeps the times aligned.
						ui.Show(func() bool { return now.Get().mark }, func() {
							ui.Row().Style(size(16, 16), style.NoShrink(true), centered, yields).Children(func() {
								ui.Show(func() bool { return now.Get().urgency != state.UrgencyIdle }, func() {
									uikit.AgentStatus(func() state.Urgency { return now.Get().urgency }, true, p)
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
		ui.Show(func() bool { return now.Get().deletable }, func() {
			uikit.ActionIcon(icons.Trash, p, uikit.ActionIconProps{TitleFunc: func() string { return "Delete thread: " + title() }, Tooltip: "Delete thread", BoxSize: 22, GlyphSize: 12}).
				Style(style.Position(style.Absolute), style.Right(9), style.When(func() bool { return now.Get().closable }, style.Right(33)),
					style.Top(3), style.Opacity(0), style.GroupHover(style.Opacity(1)), style.Focused(style.Opacity(1))).
				OnClick(func() {
					act(func(row Thread) {
						l.s.deleteThreadTarget = row
						l.s.Rev.Touch()
						l.s.deleteThreadOpen.Set(true)
					})
				})
		})
		// The close button lies over the end of the title's line, and shows with the pointer or the focus.
		ui.Show(func() bool { return now.Get().closable }, func() {
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{TitleFunc: func() string { return "Close thread: " + title() }, Tooltip: "Close thread", BoxSize: 22, GlyphSize: 12}).
				Style(style.Position(style.Absolute), style.Right(9), style.Top(3), style.Opacity(0), style.GroupHover(style.Opacity(1)), style.Focused(style.Opacity(1))).
				OnClick(func() {
					act(func(row Thread) {
						if row.Agent.TerminalHandle != "" {
							cb.OnCloseAgent(&row.Agent)
							return
						}
						cb.OnCloseThread(row)
					})
				})
		})
	})
}
