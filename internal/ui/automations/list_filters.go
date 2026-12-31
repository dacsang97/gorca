package automations

import (
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/text/unicode/norm"
)

// FilterToBot opens the bot's complete list, including paused automations.
// Bot IDs belong to a particular host, even when two hosts use the same ID.
func (s *State) FilterToBot(machineID, botID string) {
	s.ShowAutomationsList()
	s.ClearFilters()
	s.FilterBotMachineID, s.FilterBotID = machineID, botID
	s.SearchQuery.Set("")
	s.FilterMenuOpen.Set(false)
}

func machineFilterID(machineID string) string {
	if machineID == "" {
		return "__local__"
	}
	return machineID
}

func (s *State) machineFilters() []string {
	switch s.FilterMachine {
	case "__all__":
		return nil
	case "":
		return s.FilterMachines
	default:
		return []string{s.FilterMachine}
	}
}

func (s *State) agentFilters() []string {
	if s.FilterAgent != "" {
		return []string{s.FilterAgent}
	}
	return s.FilterAgents
}

func agentFilterID(agent string) string {
	switch id := strings.ToLower(strings.TrimSpace(agent)); id {
	case "":
		return "claude"
	case "agy":
		return "antigravity"
	default:
		return id
	}
}

func hasAgent(agents []string, id string) bool {
	id = agentFilterID(id)
	return slices.ContainsFunc(agents, func(a string) bool { return agentFilterID(a) == id })
}

// Keep the singular field meaningful to callers that need exactly one host.
func toggleSelection(selected []string, id string) (string, []string) {
	if i := slices.Index(selected, id); i >= 0 {
		selected = slices.Delete(selected, i, i+1)
	} else {
		selected = append(selected, id)
	}
	switch len(selected) {
	case 0:
		return "", nil
	case 1:
		return selected[0], nil
	default:
		return "", selected
	}
}

func (s *State) toggleMachine(id string) {
	s.FilterMachine, s.FilterMachines = toggleSelection(s.machineFilters(), id)
}

func (s *State) toggleAgent(id string) {
	selected := s.agentFilters()
	for i, a := range selected {
		selected[i] = agentFilterID(a)
	}
	s.FilterAgent, s.FilterAgents = toggleSelection(selected, agentFilterID(id))
}

func lastRunTime(r *HostAutomationRow) int64 {
	if r.LatestRun != nil {
		if at := runListedAt(*r.LatestRun); at > 0 {
			return at
		}
	}
	if u := r.UsageSummary; u != nil && u.LastRunAt != nil && *u.LastRunAt > 0 {
		return *u.LastRunAt
	}
	if at := r.Automation.LastRunAt; at != nil && *at > 0 {
		return rowLastActivityMS(*r)
	}
	return 0
}

// Older hosts may report only a timestamp or usage summary. Neither means
// that the automation has never run, even if it has no retained run details.
func neverRan(r *HostAutomationRow) bool {
	if r.LatestRun != nil || lastRunTime(r) > 0 {
		return false
	}
	u := r.UsageSummary
	return u == nil || u.KnownRuns == 0 && u.UnavailableRuns == 0 && (u.LastRunStatus == nil || *u.LastRunStatus == "")
}

func nextRunTime(r *HostAutomationRow) int64 {
	if nextRun(*r) == nextRunKnown {
		return r.Automation.NextRunAt
	}
	return 0
}

func (v *view) filteredRunEntries() []CrossHostRunEntry {
	return v.s.filteredRunEntries(v.machines.Get())
}

func filterBotName(machines []MachineInfo, machineID, botID string) string {
	for _, m := range machines {
		if m.ID == machineID {
			for _, bot := range m.Bots {
				if bot.ID == botID && bot.Name != "" {
					return bot.Name
				}
			}
			break
		}
	}
	return botID
}

func searchText(fields ...string) string {
	return norm.NFC.String(strings.ToLower(strings.Join(fields, "\x00")))
}

func matchesRowSearch(r *HostAutomationRow, machines []MachineInfo, terms []string) bool {
	hay := automationSearchText(r, machines)
	var result string
	for _, term := range terms {
		if strings.Contains(hay, term) {
			continue
		}
		if result == "" {
			switch {
			case r.LatestRun != nil:
				result = runSearchText(r.LatestRun)
			case neverRan(r):
				result = "never ran"
			default:
				return false
			}
		}
		if !strings.Contains(result, term) {
			return false
		}
	}
	return true
}

func automationSearchText(r *HostAutomationRow, machines []MachineInfo) string {
	a := &r.Automation
	// A run-specific workspace belongs to that run, not all its siblings.
	project, workspace := ResolveRowProjectAndWorkspace(HostAutomationRow{MachineID: r.MachineID, Automation: *a}, machines)
	var workspaceID, branch, path, botID, botName string
	if a.WorkspaceID != nil {
		workspaceID = *a.WorkspaceID
	}
	if a.BaseBranch != nil {
		branch = *a.BaseBranch
	}
	repoID := a.ProjectID
	if a.RunContext != nil {
		path = a.RunContext.Path
		if a.RunContext.RepoID != "" {
			repoID = a.RunContext.RepoID
		}
	}
	if path == "" && repoID != "" {
		for _, m := range machines {
			if m.ID == r.MachineID {
				for i := range m.Projects {
					if m.Projects[i].ID == repoID {
						path = m.Projects[i].Path
						break
					}
				}
				break
			}
		}
	}
	if a.Bot != nil {
		botID = a.Bot.BotID
		botName = filterBotName(machines, r.MachineID, botID)
	}
	status := "paused"
	if a.Enabled {
		status = "enabled"
	}
	var events string
	if len(a.On) > 0 && !IsEventOnlyAutomation(*a) {
		events = FormatAutomationTriggerShort(orcarpc.AutomationItem{On: a.On})
	}
	return searchText(a.Name, r.MachineName, a.AgentID, AgentDisplayName(a.AgentID), status,
		repoID, project, path, workspaceID, workspace, branch, botID, botName,
		a.RRule, a.Timezone, FormatAutomationTriggerShort(*a), events, a.Prompt)
}

func runSearchText(run *orcarpc.AutomationRunItem) string {
	var workspace, number string
	if run.WorkspaceDisplayName != nil {
		workspace = *run.WorkspaceDisplayName
	}
	if run.RunNumber > 0 {
		number = "#" + strconv.Itoa(run.RunNumber)
	}
	label, _ := RunStatusBadge(run.Status, run.ErrorCode)
	if e := run.Event; e != nil {
		return searchText(run.Title, run.Trigger, number, run.Status, label, run.ErrorCode, workspace, e.Source, e.Event, e.Actor, e.Place)
	}
	return searchText(run.Title, run.Trigger, number, run.Status, label, run.ErrorCode, workspace)
}
