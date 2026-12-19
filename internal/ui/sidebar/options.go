package sidebar

import (
	"slices"
	"strconv"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func saveOptions(cb Callbacks) {
	if cb.OnPreferencesChanged != nil {
		cb.OnPreferencesChanged()
	}
}

func (s *State) resetFilters(cb Callbacks) {
	s.ClearFilter()
	if !s.Activity && cb.OnMachineScopeChanged != nil {
		cb.OnMachineScopeChanged(nil)
	}
	saveOptions(cb)
}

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

func renderStatusOptions(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	if uikit.Checkbox(c, &s.FilterAttention, "Needs attention", false, p) {
		saveOptions(cb)
	}
	if uikit.Checkbox(c, &s.FilterRunning, "Agents running", false, p) {
		saveOptions(cb)
	}
	if uikit.Checkbox(c, &s.HideAutomationWorkspaces, "Hide automation-created", false, p) {
		if cb.OnHideAutomationsChanged != nil {
			cb.OnHideAutomationsChanged(s.HideAutomationWorkspaces)
		} else {
			saveOptions(cb)
		}
	}
}

func renderOptions(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	p := cb.Palette
	if !cb.RailVisible {
		title := "View activity"
		if s.Activity {
			title = "Turn off activity view"
		}
		props := uikit.ActionIconProps{Title: title, Active: s.Activity, BoxSize: 22, GlyphSize: 14}
		if !s.Activity && HasAttention(snap, cb.Machines) {
			props.Dot = p.Warning
		}
		if uikit.ActionIcon(c, icons.Bell, p, props).Clicked() {
			s.SetActivity(!s.Activity)
			return
		}
	}
	title := "Workspace options"
	if s.Activity {
		title = "Activity options"
	}
	props := uikit.ActionIconProps{Title: title, BoxSize: 22, GlyphSize: 14, Active: s.optionsOpen}
	if n := s.filterCount(); n > 0 {
		props.Dot = p.Accent
		props.Tooltip = title + " (" + strconv.Itoa(n) + " active)"
	}
	btn := uikit.ActionIcon(c, icons.Sliders, p, props)
	if btn.Clicked() {
		s.optionsOpen = !s.optionsOpen
		s.optionsPage = ""
		s.projectQuery = ""
	}
	ui.PopoverBase(c, btn, &s.optionsOpen, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 256, p)
		panel.Children(func() {
			ui.Scroll(c.Key("options:" + s.optionsPage)).FillWidth().MaxHeight(456).Children(func() { renderOptionRows(c, s, snap, cb) })
		})
	})
}

func renderOptionRows(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	p := cb.Palette
	scope := &s.ProjectScope
	if s.Activity {
		scope = &s.ActivityScope
	}
	check := func(label string, value *bool) {
		if uikit.Checkbox(c, value, label, false, p) {
			saveOptions(cb)
		}
	}
	link := func(label string, icon *ui.SVG) {
		if scopeRow(c, label, label, icon, false, false, p) {
			s.optionsPage = label
			s.projectQuery = ""
		}
	}
	if s.optionsPage != "" {
		if scopeRow(c, "Back", "Back", icons.ArrowLeft, false, false, p) {
			s.optionsPage = ""
			return
		}
		popoverDivider(c, p)
		if s.optionsPage == "Hosts" {
			renderMachineChoices(c, s, p, cb, func() { s.optionsPage = "" })
			return
		}
		if s.optionsPage == "Projects" {
			renderProjectPicker(c, s, scope, cb)
			return
		}
		var choices []optionChoice
		var selected *string
		switch s.optionsPage {
		case "Group by":
			if s.Activity {
				choices = []optionChoice{
					{"None", "none"},
					{"Status", "priority"},
					{"Project", "project"},
					{"Worktree", "grouped"},
					{"Agent", "agent"},
				}
				selected = &s.AgentSortMode
			} else {
				choices = []optionChoice{
					{"None", "None"},
					{"Status", "Status"},
					{"PR", "PR"},
					{"Project", ""},
				}
				selected = &s.WorkspaceGroup
			}
		case "Status":
			choices = activityStatuses
			selected = &s.Status
		case "Sort by":
			choices = []optionChoice{
				{"Manual", ""},
				{"Name", "Name"},
				{"Recent", "Recent"},
				{"Agent Activity", "Agent Activity"},
				{"Project", "Project"},
			}
			selected = &s.ProjectSort
		}
		for _, choice := range choices {
			if scopeRow(c, choice.label, choice.label, icons.Layers, *selected == choice.value, false, p) {
				*selected = choice.value
				s.optionsPage = ""
				saveOptions(cb)
			}
		}
		return
	}
	ui.Text(c, "Filters").Padding(5, 9).FontSize(theme.FontXS).TextColor(p.TextMuted).FontWeight(theme.WeightSemibold)
	link("Hosts", icons.Desktop)
	link("Projects", icons.Folder)
	if s.Activity {
		link("Status", icons.Activity)
		check("Show unread only", &s.UnreadOnly)
		check("Hide automation-created", &scope.HideAutomation)
	} else {
		check("Hide sleeping", &s.HideSleeping)
		if s.HideSleeping {
			except := !s.IncludeSleepingMain
			if uikit.Checkbox(c, &except, "Except default branch", false, p) {
				s.IncludeSleepingMain = !except
				saveOptions(cb)
			}
		}
		check("Hide default branch", &s.HideDefault)
		check("Hide detached HEAD", &s.HideDetached)
		renderStatusOptions(c, s, cb)
	}
	check("Hide CLI-created", &scope.HideCLI)
	if s.Activity {
		check("Hide other-client agents", &scope.HideOther)
	} else {
		check("Hide other-client workspaces", &scope.HideOther)
	}
	if s.FilterActive() && scopeRow(c, "Reset filters", "Reset filters", icons.Close, false, false, p) {
		s.resetFilters(cb)
	}
	popoverDivider(c, p)
	if !s.Activity {
		link("Group by", icons.Layers)
		link("Sort by", icons.Clock)
		if s.WorkspaceGroup == "" {
			check("Recent projects first", &s.RecentProjects)
		}
		return
	}
	link("Group by", icons.Layers)
	for _, item := range []struct {
		label  string
		hidden *bool
	}{{"Show child agents", &s.HideChildren}, {"Compact mode", &s.Detailed}, {"Show search", &s.HideSearch}} {
		on := !*item.hidden
		if uikit.Checkbox(c, &on, item.label, false, p) {
			*item.hidden = !on
			if s.HideSearch {
				s.activityQuery = ""
				s.filterFocused = false
			}
			saveOptions(cb)
		}
	}
	check("Show idle agents", &s.ShowIdleAgents)
	if cb.OnSetAgentUnread != nil && scopeRow(c, "Mark all read", "Mark all read", icons.Check, false, false, p) {
		var markRead func(*state.AgentItem)
		markRead = func(a *state.AgentItem) {
			if a.Unread {
				cb.OnSetAgentUnread(a, false)
			}
			for _, child := range a.Children {
				markRead(child)
			}
		}
		for _, a := range snap.Agents {
			if a != s.scopeExempt && (snap.HostFilter == "" || a.HostKind == "" || a.HostKind == snap.HostFilter) && (s.ShowIdleAgents || a.RolledUrgency != state.UrgencyIdle) {
				markRead(a)
			}
		}
		s.optionsOpen = false
	}
}

func renderProjectPicker(c *ui.Context, s *State, scope *Scope, cb Callbacks) {
	p := cb.Palette
	input := uikit.Input(c, &s.projectQuery, p, uikit.InputProps{Label: "Filter projects", Placeholder: "Filter projects…", Prefix: icons.Search, Clearable: true})
	if scopeRow(c, "Select all", "Select all projects", icons.Layers, false, false, p) {
		scope.Projects = nil
		for _, m := range cb.Machines {
			for _, proj := range m.Projects {
				scope.Projects = append(scope.Projects, m.key()+"/project:"+proj.ID)
			}
		}
		saveOptions(cb)
	}
	if len(scope.Projects) > 0 && scopeRow(c, "Clear", "Clear project filter", icons.Close, false, false, p) {
		scope.Projects = nil
		saveOptions(cb)
	}
	found := false
	q := newProjectFilter(s.projectQuery, false, false)
	for _, m := range cb.Machines {
		for _, proj := range m.Projects {
			if !q.textMatch(proj.Name, proj.Path, m.Name) {
				continue
			}
			key := m.key() + "/project:" + proj.ID
			label := proj.Name
			if len(cb.Machines) > 1 {
				label += " · " + m.Name
			}
			idx := slices.Index(scope.Projects, key)
			c.Key(key)
			if scopeRow(c, label, label, icons.Folder, idx >= 0, false, p) || !found && input.Submitted() {
				if idx >= 0 {
					scope.Projects = slices.Delete(scope.Projects, idx, idx+1)
				} else {
					scope.Projects = append(scope.Projects, key)
				}
				s.projectQuery = ""
				saveOptions(cb)
			}
			found = true
		}
	}
	if !found {
		ui.Text(c, "No projects match").FontSize(theme.FontSM).TextColor(p.TextMuted).Padding(8)
	}
}
