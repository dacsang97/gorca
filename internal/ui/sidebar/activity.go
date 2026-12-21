package sidebar

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// Preferences are local view choices. Queries and expanded rows stay transient.
type Preferences struct {
	FilterAttention, FilterRunning                                 bool
	WorkspaceGroup                                                 string
	RecentProjects                                                 bool
	ProjectScope, ActivityScope                                    Scope
	ActivityMachines                                               []string
	HideSleeping, IncludeSleepingMain, HideDefault, HideDetached   bool
	UnreadOnly, HideChildren, HideSearch, ShowIdleAgents, Detailed bool
	AgentSortMode, Status, ProjectSort                             string
	ThreadsSelected                                                bool
	// BotsHeight caps the Bots section's height in DIPs once its seam with Projects was dragged;
	// 0 is the default content-sized share. ProjectsFolded hides the whole Projects list, and
	// BotsFolded the whole Bots list (the Bots area keeps it; the app saves it here).
	BotsHeight                 float32
	ProjectsFolded, BotsFolded bool
}

type Scope struct {
	Projects                           []string
	HideAutomation, HideCLI, HideOther bool
}

func (f Scope) includes(machine, repo string) bool {
	return len(f.Projects) == 0 || slices.Contains(f.Projects, machine+"/project:"+repo)
}

// A saved filter for deleted projects must not empty a different profile.
// Keep the selection while a machine is loading or unavailable.
func (f Scope) resolved(machines []MachineCatalog) Scope {
	if len(f.Projects) == 0 {
		return f
	}
	for _, m := range machines {
		if !machineOnline(m) {
			return f
		}
		for _, p := range m.Projects {
			if f.includes(m.key(), p.ID) {
				return f
			}
		}
		for _, w := range m.Spaces {
			if f.includes(m.key(), w.RepoID) {
				return f
			}
		}
	}
	f.Projects = nil
	return f
}

func (f Scope) hides(w state.Worktree) bool {
	return f.HideCLI && w.CreatedByCLI || f.HideOther && w.OtherClient
}

func HasAttention(snap state.Snapshot, machines []MachineCatalog) bool {
	needs := func(a *state.AgentItem) bool {
		return a.RolledUrgency == state.UrgencyBlocked || a.Unread || a.RolledUnread
	}
	if len(machines) == 0 {
		return slices.ContainsFunc(snap.Agents, needs)
	}
	for _, m := range machines {
		if (m.Active || machineOnline(m)) && slices.ContainsFunc(m.Agents, needs) {
			return true
		}
	}
	return false
}

func (s *State) activitySnapshot(snap state.Snapshot, cb Callbacks) state.Snapshot {
	scope := s.ActivityScope.resolved(cb.Machines)
	query := newProjectFilter(s.activityQuery, false, false)
	machines := scopedMachines(s.ActivityMachines, cb.Machines)
	s.scopeExempt = nil
	snap.Agents = nil
	for _, m := range cb.Machines {
		visible := slices.ContainsFunc(machines, func(other MachineCatalog) bool { return m.ID == other.ID })
		if !visible && !m.Active {
			continue
		}
		if len(m.Agents) == 0 || !m.Active && !machineOnline(m) {
			continue
		}
		byID := make(map[string]state.Worktree, len(m.Spaces))
		for _, wt := range m.Spaces {
			byID[wt.ID] = wt
		}
		projects := make(map[string]string, len(m.Projects))
		for _, proj := range m.Projects {
			projects[proj.ID] = proj.Name
		}
		for _, a := range m.Agents {
			if m.ID == "" && cb.BotHomes[a.WorktreeID] {
				// A bot's chats live in Bots, which opens and closes them; here a row's close
				// would detach the bot's Home Chat like a workspace tab.
				continue
			}
			wt := byID[a.WorktreeID]
			if !visible || !scope.includes(m.key(), wt.RepoID) || scope.hides(wt) || scope.HideAutomation && wt.CreatedByAutomation {
				if !m.Active || !isAgentActive(a, m.ID, cb) {
					continue
				}
				s.scopeExempt = a
			}
			failed := a.Status == "failed" || a.Status == "error"
			if s.UnreadOnly && !a.RolledUnread && !a.Unread && a.RolledUrgency != state.UrgencyBlocked && !failed {
				continue
			}

			switch s.Status {
			case "Needs attention":
				if a.RolledUrgency != state.UrgencyBlocked || failed {
					continue
				}
			case "Done":
				if a.RolledUrgency != state.UrgencyDone || failed {
					continue
				}
			case "Failed":
				if !failed {
					continue
				}
			}
			if s.HideChildren && len(a.Children) > 0 {
				root := *a
				root.Children = nil
				if s.scopeExempt == a {
					s.scopeExempt = &root
				}
				a = &root
			}
			if len(query.terms) > 0 && !activityMatches(a, wt, projects[wt.RepoID], query, cb) {
				continue
			}
			snap.Agents = append(snap.Agents, a)
		}
	}
	state.SortAgents(snap.Agents)
	return snap
}

func activityMatches(a *state.AgentItem, wt state.Worktree, project string, q projectFilter, cb Callbacks) bool {
	var title, reply string
	if a.TerminalHandle != "" {
		if cb.MachineTerminalTitle != nil {
			title = cb.MachineTerminalTitle(a.MachineID, a.TerminalHandle, a.Provider)
		} else if cb.TerminalTitle != nil && a.MachineID == activeMachineID(cb.Machines) {
			title = cb.TerminalTitle(a.TerminalHandle)
		}
		if cb.TerminalSummary != nil {
			reply = cb.TerminalSummary(a.MachineID, a.TerminalHandle)
		}
	}
	if q.textMatch(a.Name, a.Provider, a.Role, a.WorktreeName, a.Summary, title, reply, project, wt.Name, wt.Branch, wt.Path, wt.RepoName) {
		return true
	}
	for _, child := range a.Children {
		if activityMatches(child, wt, project, q, cb) {
			return true
		}
	}
	return false
}

func activityGroup(a *state.AgentItem, mode string, projects map[string]state.Worktree) (string, string) {
	key, label := a.WorktreeID, a.WorktreeName
	switch mode {
	case "agent":
		return "provider:" + strings.ToLower(a.Provider), a.Provider
	case "project":
		wt := projects[agentMachineKey(a.MachineID, a.WorktreeID)]
		key, label = wt.RepoID, wt.RepoName
	}
	if key == "" {
		key = label
	}
	return agentMachineKey(a.MachineID, key), label
}

// The rail inbox exposes the two most frequently changed filters directly.
func (s *State) activityToolbar(c *ui.Context, cb Callbacks) {
	p := cb.Palette
	ui.Row(c).FillWidth().Height(32).PaddingX(6).AlignItems(ui.Center).Children(func() {
		if uikit.Button(c, "Unreads", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost, Active: s.UnreadOnly}).Clicked() {
			s.UnreadOnly = !s.UnreadOnly
			saveOptions(cb)
		}
		ui.Box(c).Grow(1)
		label := s.Status
		if label == "" {
			label = "All"
		} else if label == "Needs attention" {
			label = "Needs you"
		}
		btn := uikit.Button(c, label, p, uikit.ButtonProps{Label: "Filter by status", Size: theme.SizeSM, Variant: uikit.BtnGhost, TrailingIcon: icons.ChevronDown, Active: s.Status != ""})
		if btn.Clicked() {
			s.statusOpen = !s.statusOpen
		}
		ui.PopoverBase(c, btn, &s.statusOpen, func(panel ui.Element) {
			uikit.StyleMenuPopup(panel, 174, p)
			panel.Children(func() {
				for _, choice := range activityStatuses {
					if scopeRow(c, choice.label, choice.label, icons.Activity, s.Status == choice.value, false, p) {
						s.Status = choice.value
						s.statusOpen = false
						saveOptions(cb)
					}
				}
			})
		})
	})
}

type optionChoice struct{ label, value string }

var activityStatuses = []optionChoice{{"All statuses", ""}, {"Needs you", "Needs attention"}, {"Done", "Done"}, {"Failed", "Failed"}}
