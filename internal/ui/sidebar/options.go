package sidebar

import (
	"slices"
	"strconv"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (s *State) filterCount() int {
	scope := s.ProjectScope
	flags := []bool{s.HideSleeping, s.HideDefault, s.HideDetached, s.HideAutomationWorkspaces, s.FilterAttention, s.FilterRunning}
	if s.Activity {
		scope = s.ActivityScope
		flags = []bool{s.UnreadOnly, s.Status != "", scope.HideAutomation, !s.ShowIdleAgents}
	}
	n := 0
	for _, on := range append(flags, len(*s.scope()) > 0, len(scope.Projects) > 0, scope.HideCLI, scope.HideOther) {
		if on {
			n++
		}
	}
	return n
}

// checkOption draws a checkbox over a plain option of the sidebar.
func (v *view) checkOption(label string, get func() bool, set func(on bool)) {
	uikit.Checkbox(rx.Mirror(track(v, get)), label, nil, v.p, func(on bool) {
		set(on)
		v.s.Rev.Touch()
	})
}

func (v *view) statusOptions() {
	st, cb := v.s, v.cb
	v.checkOption("Needs attention", func() bool { return st.FilterAttention }, func(on bool) {
		st.FilterAttention = on
		saveOptions(cb)
	})
	v.checkOption("Agents running", func() bool { return st.FilterRunning }, func(on bool) {
		st.FilterRunning = on
		saveOptions(cb)
	})
	v.checkOption("Hide automation-created", func() bool { return st.HideAutomationWorkspaces }, func(on bool) {
		st.HideAutomationWorkspaces = on
		if cb.OnHideAutomationsChanged != nil {
			cb.OnHideAutomationsChanged(on)
		} else {
			saveOptions(cb)
		}
	})
	ui.Show(track(v, func() bool { return v.botsShown() || !st.HideBotWorkspaces }), func() {
		v.checkOption("Hide bot workspaces", func() bool { return st.HideBotWorkspaces }, func(on bool) {
			st.HideBotWorkspaces = on
			if cb.OnHideBotWorkspacesChanged != nil {
				cb.OnHideBotWorkspacesChanged(on)
			} else {
				saveOptions(cb)
			}
		})
	})
}

// activityBell switches between Activity and Projects in a window without the app rail.
func (v *view) activityBell() {
	st, p := v.s, v.p
	ui.Show(func() bool { return !v.railVisible() }, func() {
		needsYou := ui.NewMemo(func() bool {
			d := v.data.Get()
			return !st.Activity && HasAttention(d.snap, d.machines, get(v.cb.BotHomes))
		})
		uikit.HeaderIcon(icons.Bell, p, uikit.ActionIconProps{TitleFunc: track(v, func() string {
			if st.Activity {
				return "Turn off activity view"
			}
			return "View activity"
		}), Active: track(v, func() bool { return st.Activity }), Dot: func() (c style.Color) {
			if needsYou.Get() {
				c = p.Warning
			}
			return c
		}}).OnClick(func() { st.SetActivity(!st.Activity) })
	})
}

// optionsMenu draws the options of the view that shows. A quiet one waits for the header's hover,
// but stays in sight while its menu is open or a filter narrows the list.
func (v *view) optionsMenu(quiet bool) {
	st, p := v.s, v.p
	title := track(v, func() string {
		if st.Activity {
			return "Activity options"
		}
		return "Workspace options"
	})
	count := track(v, st.filterCount)
	btn := uikit.HeaderIcon(icons.Sliders, p, uikit.ActionIconProps{TitleFunc: title, Active: st.optionsOpen.Get, Dot: func() (c style.Color) {
		if count() > 0 {
			c = p.Accent
		}
		return c
	}}).Tooltip(func() string {
		if n := count(); n > 0 {
			return title() + " (" + strconv.Itoa(n) + " active)"
		}
		return title()
	})
	if quiet {
		btn.Style(uikit.HeaderReveal(func() bool { return st.optionsOpen.Get() || count() > 0 }))
	}
	btn.OnClick(func() {
		st.optionsPage.Set("")
		st.projectQuery.Set("")
		st.optionsOpen.Set(!st.optionsOpen.Peek())
	})
	ui.PopoverBase(btn, st.optionsOpen, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 256, p)
		ui.DynamicOn(st.optionsPage.Get, func(page string) {
			ui.ScrollView().Style(fillWidth, style.MaxHeight(456)).Children(func() {
				if page == "" {
					v.optionRows()
				} else {
					v.optionPage(page)
				}
			})
		})
	})
}

func (v *view) optionPage(page string) {
	st, p := v.s, v.p
	back := func() { st.optionsPage.Set("") }
	scopeRow("Back", "Back", icons.ArrowLeft, nil, false, p).OnClick(back)
	popoverDivider(p)
	var choices []optionChoice
	var selected *string
	switch page {
	case "Hosts":
		v.machineChoices(back)
		return
	case "Projects":
		v.projectPicker()
		return
	case "Group by":
		if st.Activity {
			choices = []optionChoice{{"None", "none"}, {"Status", "priority"}, {"Project", "project"}, {"Worktree", "grouped"}, {"Agent", "agent"}}
			selected = &st.AgentSortMode
		} else {
			choices = []optionChoice{{"None", "None"}, {"Status", "Status"}, {"PR", "PR"}, {"Project", ""}}
			selected = &st.WorkspaceGroup
		}
	case "Status":
		choices, selected = activityStatuses, &st.Status
	case "Sort by":
		choices = []optionChoice{{"Manual", ""}, {"Name", "Name"}, {"Recent", "Recent"}, {"Agent Activity", "Agent Activity"}, {"Project", "Project"}}
		selected = &st.ProjectSort
	}
	for _, choice := range choices {
		scopeRow(choice.label, choice.label, icons.Layers, track(v, func() bool { return *selected == choice.value }), false, p).OnClick(func() {
			*selected = choice.value
			st.Rev.Touch()
			back()
			saveOptions(v.cb)
		})
	}
}

// scopeOptions is the shared scope of the view that shows.
func (s *State) scopeOptions() *Scope {
	if s.Activity {
		return &s.ActivityScope
	}
	return &s.ProjectScope
}

func (v *view) optionRows() {
	st, p, cb := v.s, v.p, v.cb
	scope := st.scopeOptions()
	check := func(label string, value *bool) {
		v.checkOption(label, func() bool { return *value }, func(on bool) {
			*value = on
			saveOptions(cb)
		})
	}
	link := func(label string, icon *ui.SVG) {
		scopeRow(label, label, icon, nil, false, p).OnClick(func() {
			st.projectQuery.Set("")
			st.optionsPage.Set(label)
		})
	}
	ui.Text("Filters").Style(style.Padding(5, 9), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), weight(theme.WeightSemibold))
	link("Hosts", icons.Desktop)
	link("Projects", icons.Folder)
	if st.Activity {
		link("Status", icons.Activity)
		check("Show unread only", &st.UnreadOnly)
		check("Hide automation-created", &scope.HideAutomation)
	} else {
		check("Hide sleeping", &st.HideSleeping)
		ui.Show(track(v, func() bool { return st.HideSleeping }), func() {
			v.checkOption("Except default branch", func() bool { return !st.IncludeSleepingMain }, func(on bool) {
				st.IncludeSleepingMain = !on
				saveOptions(cb)
			})
		})
		check("Hide default branch", &st.HideDefault)
		check("Hide detached HEAD", &st.HideDetached)
		v.statusOptions()
	}
	check("Hide CLI-created", &scope.HideCLI)
	if st.Activity {
		check("Hide other-client agents", &scope.HideOther)
	} else {
		check("Hide other-client workspaces", &scope.HideOther)
	}
	ui.Show(track(v, st.FilterActive), func() {
		scopeRow("Reset filters", "Reset filters", icons.Close, nil, false, p).OnClick(func() { st.resetFilters(cb) })
	})
	if st.Activity && get(cb.RailVisible) {
		return // the inbox is one flat list: nothing to group or fold
	}
	popoverDivider(p)
	link("Group by", icons.Layers)
	if !st.Activity {
		link("Sort by", icons.Clock)
		ui.Show(track(v, func() bool { return st.WorkspaceGroup == "" }), func() { check("Recent projects first", &st.RecentProjects) })
		return
	}
	for _, item := range []struct {
		label  string
		hidden *bool
	}{{"Show child agents", &st.HideChildren}, {"Compact mode", &st.Detailed}, {"Show search", &st.HideSearch}} {
		v.checkOption(item.label, func() bool { return !*item.hidden }, func(on bool) {
			*item.hidden = !on
			if st.HideSearch {
				st.activityQuery = ""
			}
			saveOptions(cb)
		})
	}
	check("Show idle agents", &st.ShowIdleAgents)
	if cb.OnSetAgentUnread != nil {
		scopeRow("Mark all read", "Mark all read", icons.Check, nil, false, p).OnClick(func() {
			v.markAllRead()
			st.optionsOpen.Set(false)
		})
	}
}

// markAllRead marks the agents Activity lists, and their sub-agents, as read.
// An agent listed only because it has the focus keeps its mark.
func (v *view) markAllRead() {
	d := v.now()
	snap, exempt := v.s.activityAgents(d.snap, d.machines, v.cb)
	var markRead func(*state.AgentItem)
	markRead = func(a *state.AgentItem) {
		if a.Unread {
			v.cb.OnSetAgentUnread(a, false)
		}
		for _, child := range a.Children {
			markRead(child)
		}
	}
	for _, a := range snap.Agents {
		if a != exempt && (snap.HostFilter == "" || a.HostKind == "" || a.HostKind == snap.HostFilter) && (v.s.ShowIdleAgents || a.RolledUrgency != state.UrgencyIdle) {
			markRead(a)
		}
	}
}

// projectPicker chooses the projects the view shows.
func (v *view) projectPicker() {
	st, p := v.s, v.p
	scope := st.scopeOptions()
	set := func(projects []string) {
		scope.Projects = projects
		st.Rev.Touch()
		saveOptions(v.cb)
	}
	matches := func() []projectChoice {
		q := newProjectFilter(st.projectQuery.Get(), false, false)
		all := v.projectChoices()
		return slices.DeleteFunc(all, func(c projectChoice) bool { return !q.textMatch(c.name, c.path, c.machine) })
	}
	toggle := func(key string) {
		next := slices.Clone(scope.Projects)
		if at := slices.Index(next, key); at >= 0 {
			next = slices.Delete(next, at, at+1)
		} else {
			next = append(next, key)
		}
		st.projectQuery.Set("")
		set(next)
	}
	uikit.Input(st.projectQuery, p, uikit.InputProps{Label: "Filter projects", Placeholder: "Filter projects…", Prefix: icons.Search, Clearable: true}).OnSubmit(func() {
		if found := ui.Untrack(matches); len(found) > 0 {
			toggle(found[0].key)
		}
	})
	scopeRow("Select all", "Select all projects", icons.Layers, nil, false, p).OnClick(func() {
		var all []string
		for _, c := range ui.Untrack(v.projectChoices) {
			all = append(all, c.key)
		}
		set(all)
	})
	ui.Show(track(v, func() bool { return len(scope.Projects) > 0 }), func() {
		scopeRow("Clear", "Clear project filter", icons.Close, nil, false, p).OnClick(func() { set(nil) })
	})
	ui.For(matches, func(c projectChoice) string { return c.key }, func(c projectChoice) {
		scopeRow(c.label, c.label, icons.Folder, track(v, func() bool { return slices.Contains(scope.Projects, c.key) }), false, p).OnClick(func() { toggle(c.key) })
	})
	ui.Show(func() bool { return len(matches()) == 0 }, func() {
		ui.Text("No projects match").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.Padding(8))
	})
}
