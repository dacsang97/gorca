package sidebar

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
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
	shown, _ := s.activityAgents(snap, get(cb.Machines), cb)
	return shown
}

// activityAgents narrows the agents to those Activity shows. exempt is the
// focused agent when it shows only because it is focused.
func (s *State) activityAgents(snap state.Snapshot, all []MachineCatalog, cb Callbacks) (shown state.Snapshot, exempt *state.AgentItem) {
	botHomes := get(cb.BotHomes)
	scope := s.ActivityScope.resolved(all)
	query := newProjectFilter(s.activityQuery, false, false)
	machines := scopedMachines(s.ActivityMachines, all)
	snap.Agents = nil
	for _, m := range all {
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
			if m.ID == "" && botHomes[a.WorktreeID] {
				// A bot's chats live in Bots, which opens and closes them; here a row's close
				// would detach the bot's Home Chat like a workspace tab.
				continue
			}
			wt := byID[a.WorktreeID]
			if !visible || !scope.includes(m.key(), wt.RepoID) || scope.hides(wt) || scope.HideAutomation && wt.CreatedByAutomation {
				if !m.Active || !isAgentActive(a, m.ID, cb) {
					continue
				}
				exempt = a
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
				if exempt == a {
					exempt = &root
				}
				a = &root
			}
			if len(query.terms) > 0 && !activityMatches(a, wt, projects[wt.RepoID], query, all, cb) {
				continue
			}
			snap.Agents = append(snap.Agents, a)
		}
	}
	state.SortAgents(snap.Agents)
	return snap, exempt
}

func activityMatches(a *state.AgentItem, wt state.Worktree, project string, q projectFilter, machines []MachineCatalog, cb Callbacks) bool {
	var title, reply string
	if a.TerminalHandle != "" {
		if cb.MachineTerminalTitle != nil {
			title = cb.MachineTerminalTitle(a.MachineID, a.TerminalHandle, a.Provider)
		} else if cb.TerminalTitle != nil && a.MachineID == activeMachineID(machines) {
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
		if activityMatches(child, wt, project, q, machines, cb) {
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

// activityToolbar puts the two most frequently changed filters of the rail's
// inbox in reach.
func (v *view) activityToolbar() {
	st, p := v.s, v.p
	ui.Row().Style(fillWidth, style.Height(32), style.PaddingX(6), style.Align(style.Center)).Children(func() {
		uikit.Button("Unreads", p, uikit.ButtonProps{
			Size: theme.SizeSM, Variant: uikit.BtnGhost,
			Active: track(v, func() bool { return st.UnreadOnly }),
		}).OnClick(func() {
			st.UnreadOnly = !st.UnreadOnly
			st.Rev.Touch()
			saveOptions(v.cb)
		})
		ui.Box().Style(style.Grow(1))
		btn := uikit.Button(track(v, func() string {
			switch st.Status {
			case "":
				return "All"
			case "Needs attention":
				return "Needs you"
			}
			return st.Status
		}), p, uikit.ButtonProps{
			Label: "Filter by status", Size: theme.SizeSM, Variant: uikit.BtnGhost, TrailingIcon: icons.ChevronDown,
			Active: track(v, func() bool { return st.Status != "" }),
		})
		btn.OnClick(func() { st.statusOpen.Set(!st.statusOpen.Peek()) })
		ui.PopoverBase(btn, st.statusOpen, func(panel ui.Element) {
			uikit.StyleMenuPopup(panel, 174, p)
			for _, choice := range activityStatuses {
				scopeRow(choice.label, choice.label, icons.Activity, track(v, func() bool { return st.Status == choice.value }), false, p).OnClick(func() {
					st.Status = choice.value
					st.statusOpen.Set(false)
					st.Rev.Touch()
					saveOptions(v.cb)
				})
			}
		})
	})
}

type optionChoice struct{ label, value string }

var activityStatuses = []optionChoice{{"All statuses", ""}, {"Needs you", "Needs attention"}, {"Done", "Done"}, {"Failed", "Failed"}}
