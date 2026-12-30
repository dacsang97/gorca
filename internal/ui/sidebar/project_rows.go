package sidebar

import (
	"path"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
)

// IsThreadHome recognizes the host's profile-relative chat folder, not a
// user project named Home. The host verifies the exact root on deletion.
func IsThreadHome(wt state.Worktree) bool {
	if wt.BotID != "" || wt.RepoID != "" || !strings.HasPrefix(wt.ID, "folder:") {
		return false
	}
	dir, ok := strings.CutSuffix(strings.ReplaceAll(wt.Path, `\`, "/"), "/threads/home")
	return ok && path.Base(path.Dir(dir)) == "profiles" && path.Base(dir) != ".." && path.Base(dir) != "."
}

type projectRow struct {
	isHeader        bool
	depth, children int
	pinned          bool
	isNestedWT      bool
	isProjectTree   bool
	hasChildren     bool
	projectDepth    int
	colorIdx        int
	project         state.Project
	worktree        state.Worktree
	machine         *MachineCatalog
	isMachine       bool
	groupKey        string
}

// MachineCatalog contains only the metadata needed by the sidebar; sessions
// and mutable operations stay on the window's active connection.
type MachineCatalog struct {
	ID, Name, Status string
	// SavedName is the name the saved link carries; Name differs from it
	// when the user renamed the machine in GOrca.
	SavedName string
	Host      string // host:port of a saved remote link
	Active    bool
	Projects  []state.Project
	Spaces    []state.Worktree
	Agents    []*state.AgentItem
}

func (m MachineCatalog) key() string {
	if m.ID == "" {
		return "machine:local"
	}
	return "machine:paired:" + m.ID
}

func (s *State) cachedProjectRows(snap state.Snapshot) []projectRow {
	if snap.Version != 0 && s.cachedRows != nil && s.cachedRowsVer == snap.Version && s.cachedRowsHostFilter == snap.HostFilter {
		return s.cachedRows
	}
	rows := buildProjectRows(snap)
	if snap.Version != 0 {
		s.cachedRows = rows
		s.cachedRowsVer = snap.Version
		s.cachedRowsHostFilter = snap.HostFilter
	}
	return rows
}

func buildProjectRows(snap state.Snapshot) []projectRow {
	rows := make([]projectRow, 0, len(snap.Projects)+len(snap.Worktrees))
	seenWT := make(map[string]bool)

	eligible := make(map[string]state.Worktree, len(snap.Worktrees))
	for _, wt := range snap.Worktrees {
		if wt.Archived || IsThreadHome(wt) {
			continue
		}
		if snap.HostFilter != "" && wt.HostKind != "" && wt.HostKind != snap.HostFilter {
			continue
		}
		eligible[wt.ID] = wt
	}

	// Group ONLY explicit parentWorktreeId children (matching Orca's worktree lineage).
	childrenByParent := make(map[string][]state.Worktree)
	hasParent := make(map[string]bool)
	for _, wt := range snap.Worktrees {
		if _, ok := eligible[wt.ID]; !ok {
			continue
		}
		pid := wt.ParentWorktreeID
		if pid != "" && pid != wt.ID {
			if _, ok := eligible[pid]; ok {
				childrenByParent[pid] = append(childrenByParent[pid], wt)
				hasParent[wt.ID] = true
			}
		}
	}
	for pid, kids := range childrenByParent {
		sort.SliceStable(kids, func(i, j int) bool {
			if kids[i].RolledUrgency != kids[j].RolledUrgency {
				return kids[i].RolledUrgency > kids[j].RolledUrgency
			}
			return strings.ToLower(kids[i].Name) < strings.ToLower(kids[j].Name)
		})
		childrenByParent[pid] = kids
	}

	projByID := make(map[string]state.Project, len(snap.Projects))
	for _, p := range snap.Projects {
		projByID[p.ID] = p
	}

	appendChildren := func(parentID string, colorIdx int, fallbackProj state.Project) {
		for _, child := range childrenByParent[parentID] {
			if seenWT[child.ID] {
				continue
			}
			seenWT[child.ID] = true
			childProj := fallbackProj
			if p, ok := projByID[child.RepoID]; ok {
				childProj = p
			}
			rows = append(rows, projectRow{
				isNestedWT: true,
				colorIdx:   colorIdx,
				project:    childProj,
				worktree:   child,
			})
		}
	}

	for pIdx, proj := range snap.Projects {
		if snap.HostFilter != "" && proj.HostKind != "" && proj.HostKind != snap.HostFilter {
			continue
		}
		var activeWTs []state.Worktree
		for _, wtID := range proj.WorktreeIDs {
			wt, ok := eligible[wtID]
			if !ok || hasParent[wt.ID] || seenWT[wt.ID] {
				continue
			}
			activeWTs = append(activeWTs, wt)
		}
		if len(activeWTs) == 0 {
			continue
		}

		if len(activeWTs) == 1 {
			wt := activeWTs[0]
			seenWT[wt.ID] = true
			rows = append(rows, projectRow{
				isHeader:   false,
				isNestedWT: false,
				colorIdx:   pIdx,
				project:    proj,
				worktree:   wt,
			})
			appendChildren(wt.ID, pIdx, proj)
			continue
		}

		mainIdx := -1
		for idx, wt := range activeWTs {
			if wt.IsMain || (proj.Path != "" && wt.Path == proj.Path) {
				mainIdx = idx
				break
			}
		}
		if mainIdx >= 0 {
			mainWT := activeWTs[mainIdx]
			seenWT[mainWT.ID] = true
			rows = append(rows, projectRow{
				isHeader:   false,
				isNestedWT: false,
				colorIdx:   pIdx,
				project:    proj,
				worktree:   mainWT,
			})
			appendChildren(mainWT.ID, pIdx, proj)
			for idx, wt := range activeWTs {
				if idx == mainIdx || seenWT[wt.ID] {
					continue
				}
				seenWT[wt.ID] = true
				rows = append(rows, projectRow{
					isNestedWT: true,
					colorIdx:   pIdx,
					project:    proj,
					worktree:   wt,
				})
				appendChildren(wt.ID, pIdx, proj)
			}
		} else {
			rows = append(rows, projectRow{
				isHeader: true,
				colorIdx: pIdx,
				project:  proj,
				worktree: activeWTs[0],
			})
			for _, wt := range activeWTs {
				if seenWT[wt.ID] {
					continue
				}
				seenWT[wt.ID] = true
				rows = append(rows, projectRow{
					isNestedWT: true,
					colorIdx:   pIdx,
					project:    proj,
					worktree:   wt,
				})
				appendChildren(wt.ID, pIdx, proj)
			}
		}
	}

	extraIdx := len(snap.Projects)
	for _, wt := range snap.Worktrees {
		if _, ok := eligible[wt.ID]; !ok || seenWT[wt.ID] || hasParent[wt.ID] {
			continue
		}
		seenWT[wt.ID] = true
		rows = append(rows, projectRow{
			colorIdx: extraIdx,
			worktree: wt,
		})
		appendChildren(wt.ID, extraIdx, state.Project{})
		extraIdx++
	}
	return rows
}

// The window owns one runtime catalog. Its local and paired catalogs are
// distinct machines, even when they contain repos with the same name or ID.
func machineSection(snap state.Snapshot) (key, name string) {
	if snap.Runtime.BindMode != "paired" {
		return "machine:local", "This computer"
	}
	id, name := snap.Runtime.RuntimeID, snap.Runtime.BindHost
	if name == "" {
		name = "Remote machine"
	}
	return "machine:paired:" + id, name
}

// shouldHideAutomationSpace returns true when `hideAutomations` is enabled and `wt` was created
// by a `new_per_run` automation, UNLESS `wt` is currently active or has an agent needing attention.
func shouldHideAutomationSpace(wt state.Worktree, hideAutomations bool) bool {
	if !hideAutomations || !wt.CreatedByAutomation {
		return false
	}
	if wt.Active || wt.RolledUrgency == state.UrgencyBlocked || wt.RolledUnread {
		return false
	}
	return true
}

// projectTreeRows lists one machine's projects and spaces. While f is active,
// rows that do not match are left out and collapsed groups are shown open,
// without touching the stored collapse state. shown counts the projects that
// pass f; total counts them all.
func projectTreeRows(snap state.Snapshot, collapsed map[string]bool, machine string, f projectFilter) (rows []projectRow, shown, total int) {
	return projectTreeRowsWithOpts(snap, collapsed, machine, f, false)
}

func projectTreeRowsWithOpts(snap state.Snapshot, collapsed map[string]bool, machine string, f projectFilter, hideAutomations bool) (rows []projectRow, shown, total int) {
	f.scope.HideAutomation = hideAutomations
	hostOK := func(wt state.Worktree) bool {
		if wt.Archived || IsThreadHome(wt) {
			return false
		}
		return snap.HostFilter == "" || wt.HostKind == "" || wt.HostKind == snap.HostFilter
	}
	byRepo := make(map[string][]state.Worktree, len(snap.Projects))
	for _, wt := range snap.Worktrees {
		if hostOK(wt) {
			byRepo[wt.RepoID] = append(byRepo[wt.RepoID], wt)
		}
	}
	isCollapsed := func(key string) bool { return collapsed[key] && len(f.terms) == 0 && !f.statusActive() }
	rows = make([]projectRow, 0, len(snap.Projects)+len(snap.Worktrees))
	for i, proj := range snap.Projects {
		spaces := byRepo[proj.ID]
		delete(byRepo, proj.ID)
		if snap.HostFilter != "" && proj.HostKind != "" && proj.HostKind != snap.HostFilter && len(spaces) == 0 {
			continue
		}
		total++
		if !f.scope.includes(machine, proj.ID) {
			continue
		}
		kept, ok := f.filterSpaces(proj, spaces)
		if !ok {
			continue
		}
		shown++
		if isCollapsed(machine) {
			continue
		}
		// The row shape follows the unfiltered project, so a filtered
		// multi-space project still names its matching spaces.
		if len(spaces) == 1 && proj.Kind == "" && !spaces[0].IsPinned {
			rows = append(rows, projectRow{isHeader: true, colorIdx: i, project: proj, worktree: kept[0]})
			continue
		}
		rows = append(rows, projectRow{isHeader: true, colorIdx: i, project: proj})
		if !isCollapsed(machine + "/project:" + proj.ID) {
			for _, space := range kept {
				rows = append(rows, projectRow{isNestedWT: true, colorIdx: i, project: proj, worktree: space})
			}
		}
	}
	if len(byRepo) != 0 && len(f.scope.Projects) == 0 {
		var others []state.Worktree
		for _, wt := range snap.Worktrees {
			if hostOK(wt) && len(byRepo[wt.RepoID]) != 0 {
				others = append(others, wt)
			}
		}
		other := state.Project{Name: "Other Spaces"}
		total++
		if kept, ok := f.filterSpaces(other, others); ok {
			shown++
			if !isCollapsed(machine) {
				rows = append(rows, projectRow{isHeader: true, project: other})
				if !isCollapsed(machine + "/project:") {
					for _, wt := range kept {
						rows = append(rows, projectRow{isNestedWT: true, worktree: wt})
					}
				}
			}
		}
	}
	return rows, shown, total
}

func rowKey(r projectRow) string {
	machine := r.machine.key()
	switch {
	case r.groupKey != "":
		return r.groupKey
	case r.isMachine:
		return machine
	case r.isHeader:
		// A project row that opens its only space keeps its project key.
		return machine + "/project:" + r.project.ID
	}
	return machine + "/space:" + r.worktree.ID
}

func selectProjectRow(cb Callbacks, r projectRow) {
	if cb.OnSelectMachineSpace != nil {
		cb.OnSelectMachineSpace(r.machine.ID, r.worktree)
	} else if cb.OnSelectWorktree != nil {
		cb.OnSelectWorktree(r.worktree.ID)
	}
}
