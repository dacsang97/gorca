package sidebar

import (
	"slices"
	"sort"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/state"
)

type projectNode struct {
	project   state.Project
	colorIdx  int
	worktrees []state.Worktree
	children  []*projectNode
	grouped   bool
}

type projectResult struct {
	node     *projectNode
	worktree []state.Worktree
	children []*projectResult
	visible  bool
}

func hasProjectGroupReference(projects []state.Project) bool {
	for _, project := range projects {
		if project.ProjectGroupID != "" {
			return true
		}
	}
	return false
}

// projectGraph groups repos only under a known folder project. Invalid or
// cyclic group references remain top-level projects so one bad catalog row
// cannot hide the rest of the sidebar.
func projectGraph(projects []state.Project) (roots []*projectNode, hasGroups bool) {
	nodes := make(map[string]*projectNode, len(projects))
	for i, project := range projects {
		if project.ID != "" {
			nodes[project.ID] = &projectNode{project: project, colorIdx: i}
		}
	}
	parents := make(map[string]string)
	for _, project := range projects {
		parent := nodes[project.ProjectGroupID]
		if project.ID == "" || project.ProjectGroupID == "" || project.ProjectGroupID == project.ID || parent == nil || parent.project.Kind != "folder" {
			continue
		}
		parents[project.ID] = project.ProjectGroupID
	}

	// Break every cycle by promoting its members to top-level projects.
	for child := range parents {
		path, seen := []string{}, map[string]int{}
		for id := child; id != ""; id = parents[id] {
			if start, ok := seen[id]; ok {
				for _, member := range path[start:] {
					delete(parents, member)
				}
				break
			}
			seen[id] = len(path)
			path = append(path, id)
		}
	}

	for child, parentID := range parents {
		nodes[parentID].children = append(nodes[parentID].children, nodes[child])
		nodes[child].grouped = true
		for ancestor := parentID; ancestor != ""; ancestor = parents[ancestor] {
			nodes[ancestor].grouped = true
		}
	}
	for _, node := range nodes {
		sort.SliceStable(node.children, func(i, j int) bool {
			if node.children[i].project.ProjectGroupOrder != node.children[j].project.ProjectGroupOrder {
				return node.children[i].project.ProjectGroupOrder < node.children[j].project.ProjectGroupOrder
			}
			return node.children[i].colorIdx < node.children[j].colorIdx
		})
		hasGroups = hasGroups || len(node.children) > 0
	}
	for _, project := range projects {
		node := nodes[project.ID]
		if node != nil && parents[project.ID] == "" {
			roots = append(roots, node)
		}
	}
	return roots, hasGroups
}

func (s *State) nestedProjectRows(m *MachineCatalog, host string, f projectFilter, roots []*projectNode) ([]projectRow, int, int) {
	if m == nil {
		return nil, 0, 0
	}
	f.scope.HideAutomation = s.HideAutomationWorkspaces
	projects := make(map[string]*projectNode, len(m.Projects))
	for _, node := range roots {
		indexProjectNodes(projects, node)
	}
	for _, project := range m.Projects {
		if projects[project.ID] == nil {
			projects[project.ID] = &projectNode{project: project}
		}
	}
	for _, wt := range m.Spaces {
		if wt.Archived || host != "" && wt.HostKind != "" && wt.HostKind != host {
			continue
		}
		if node := projects[wt.RepoID]; node != nil {
			node.worktrees = append(node.worktrees, wt)
		}
	}

	filterActive := f.active()
	results := make([]*projectResult, 0, len(roots))
	total := 0
	var evaluate func(*projectNode, bool, bool) *projectResult
	evaluate = func(node *projectNode, inheritedQuery, inheritedScope bool) *projectResult {
		total++
		nodeFilter := f
		if inheritedQuery {
			nodeFilter.terms = nil
		}
		kept, ownVisible := nodeFilter.filterSpaces(node.project, node.worktrees)
		scopeSelected := len(f.scope.Projects) == 0 || f.scope.includes(m.key(), node.project.ID)
		scopeSelected = scopeSelected || inheritedScope
		if !scopeSelected {
			kept, ownVisible = nil, false
		}
		projectMatches := len(f.terms) > 0 && f.textMatch(projectFields(node.project)...)
		childQuery := inheritedQuery || projectMatches
		childScope := inheritedScope || len(f.scope.Projects) > 0 && f.scope.includes(m.key(), node.project.ID)
		result := &projectResult{node: node, worktree: kept}
		for _, child := range node.children {
			result.children = append(result.children, evaluate(child, childQuery, childScope))
		}
		result.visible = ownVisible
		for _, child := range result.children {
			result.visible = result.visible || child.visible
		}
		return result
	}
	for _, root := range roots {
		results = append(results, evaluate(root, false, false))
	}
	if s.RecentProjects && s.WorkspaceGroup == "" {
		projectActivity := func(result *projectResult) int64 {
			var newest int64
			var visit func(*projectResult)
			visit = func(current *projectResult) {
				for _, wt := range current.node.worktrees {
					newest = max(newest, wt.LastActivityAt)
				}
				for _, child := range current.children {
					visit(child)
				}
			}
			visit(result)
			return newest
		}
		sort.SliceStable(results, func(i, j int) bool { return projectActivity(results[i]) > projectActivity(results[j]) })
	}

	var pinned []projectRow
	var virtualParents []string
	var collectPinned func(*projectResult)
	collectPinned = func(result *projectResult) {
		if result == nil || !result.visible {
			return
		}
		main, hasMain := projectMain(result.node.project, result.node.worktrees)
		if hasMain && result.node.grouped {
			virtualParents = append(virtualParents, main.ID)
		}
		for _, wt := range result.worktree {
			if !wt.IsPinned || result.node.grouped && hasMain && wt.ID == main.ID {
				continue
			}
			pinned = append(pinned, projectRow{pinned: true, colorIdx: result.node.colorIdx, project: result.node.project, worktree: wt})
		}
		for _, child := range result.children {
			collectPinned(child)
		}
	}
	for _, result := range results {
		collectPinned(result)
	}
	shown := countVisible(results)
	other := state.Project{Name: "Other Spaces"}
	var orphanRegular []projectRow
	orphanVisible := false
	if len(f.scope.Projects) == 0 {
		projectIDs := make(map[string]bool, len(m.Projects))
		for _, project := range m.Projects {
			projectIDs[project.ID] = true
		}
		var orphanPinned []projectRow
		for _, wt := range m.Spaces {
			if projectIDs[wt.RepoID] || wt.Archived || host != "" && wt.HostKind != "" && wt.HostKind != host || f.scope.hides(wt) || shouldHideAutomationSpace(wt, f.scope.HideAutomation) || !f.statusMatch(wt) {
				continue
			}
			if len(f.terms) > 0 && !f.textMatch(append(projectFields(other), spaceFields(wt)...)...) {
				continue
			}
			row := projectRow{project: other, worktree: wt}
			if wt.IsPinned {
				orphanPinned = append(orphanPinned, row)
			} else {
				orphanRegular = append(orphanRegular, row)
			}
			orphanVisible = true
		}
		if orphanVisible {
			shown++
			total++
			pinned = append(pinned, orphanPinned...)
		}
	}

	var rows []projectRow
	machineKey := m.key()
	machineOpen := !s.collapsedProjects[machineKey] || filterActive
	if !machineOpen {
		return nil, countVisible(results), total
	}
	if len(pinned) > 0 {
		s.sortSpaces(pinned)
		rows = append(rows, projectRow{isHeader: true, groupKey: machineKey + "/pinned", project: state.Project{Name: "Pinned"}})
		if !s.collapsedProjects[machineKey+"/pinned"] || filterActive {
			rows = append(rows, s.lineageRowsWithVirtualParents(machineKey, pinned, f, virtualParents)...)
		}
	}

	var emit func(*projectResult, int)
	emit = func(result *projectResult, depth int) {
		if result == nil || !result.visible {
			return
		}
		if !result.node.grouped {
			rows = append(rows, s.standaloneProjectRows(result.node, machineKey, host, f)...)
			return
		}
		node := result.node
		main, hasMain := projectMain(node.project, node.worktrees)
		visibleChildren := 0
		for _, child := range result.children {
			if child.visible {
				visibleChildren++
			}
		}
		var own []projectRow
		for _, wt := range result.worktree {
			if hasMain && wt.ID == main.ID || wt.IsPinned {
				continue
			}
			own = append(own, projectRow{colorIdx: node.colorIdx, project: node.project, worktree: wt, projectDepth: depth})
		}
		s.sortSpaces(own)
		headerWT := state.Worktree{}
		if hasMain {
			headerWT = main
		}
		header := projectRow{
			isHeader: true, isProjectTree: true, projectDepth: depth,
			hasChildren: len(own) > 0 || visibleChildren > 0,
			colorIdx:    node.colorIdx, project: node.project, worktree: headerWT,
		}
		rows = append(rows, header)
		if s.collapsedProjects[machineKey+"/project:"+node.project.ID] && !filterActive {
			return
		}
		if s.WorkspaceGroup == "" || len(own) == 0 {
			parents := []string(nil)
			if hasMain {
				parents = append(parents, main.ID)
			}
			rows = append(rows, s.lineageRowsWithVirtualParents(machineKey, own, f, parents)...)
		} else {
			groups := make(map[string][]projectRow)
			var groupOrder []string
			for _, row := range own {
				group := row.worktree.WorkspaceStatus
				if s.WorkspaceGroup == "PR" {
					group = row.worktree.PRState
				}
				if _, ok := groups[group]; !ok {
					groupOrder = append(groupOrder, group)
				}
				groups[group] = append(groups[group], row)
			}
			for _, group := range groupOrder {
				key := machineKey + "/project:" + node.project.ID + "/group:" + s.WorkspaceGroup + "/" + group
				rows = append(rows, projectRow{isHeader: true, groupKey: key, project: state.Project{Name: workspaceGroupLabel(s.WorkspaceGroup, group)}})
				if !s.collapsedProjects[key] || filterActive {
					parents := []string(nil)
					if hasMain {
						parents = append(parents, main.ID)
					}
					rows = append(rows, s.lineageRowsWithVirtualParents(machineKey, groups[group], f, parents)...)
				}
			}
		}
		for _, child := range result.children {
			emit(child, depth+1)
		}
	}
	for _, result := range results {
		emit(result, 0)
	}

	if orphanVisible && (!s.collapsedProjects[machineKey+"/project:"] || filterActive) {
		rows = append(rows, projectRow{isHeader: true, project: other})
		rows = append(rows, s.lineageRows(machineKey, orphanRegular, f)...)
	}
	return rows, shown, total
}

// lineageRowsWithVirtualParents preserves lineage depth when a project's main
// worktree is represented by its project header instead of a duplicate row.
func (s *State) lineageRowsWithVirtualParents(machine string, rows []projectRow, f projectFilter, parentIDs []string) []projectRow {
	if len(parentIDs) == 0 {
		return s.lineageRows(machine, rows, f)
	}
	ids := make(map[string]bool, len(parentIDs))
	combined := make([]projectRow, 0, len(rows)+len(parentIDs))
	for _, row := range rows {
		ids[row.worktree.ID] = true
	}
	for _, id := range parentIDs {
		if id != "" && !ids[id] {
			ids[id] = true
			combined = append(combined, projectRow{worktree: state.Worktree{ID: id}})
		}
	}
	combined = append(combined, rows...)
	lineaged := s.lineageRows(machine, combined, f)
	out := make([]projectRow, 0, len(rows))
	for _, row := range lineaged {
		if !ids[row.worktree.ID] || row.worktree.ID == "" {
			continue
		}
		if slices.Contains(parentIDs, row.worktree.ID) {
			continue
		}
		out = append(out, row)
	}
	return out
}

func indexProjectNodes(dst map[string]*projectNode, node *projectNode) {
	dst[node.project.ID] = node
	for _, child := range node.children {
		indexProjectNodes(dst, child)
	}
}

func countVisible(results []*projectResult) int {
	count := 0
	for _, result := range results {
		if result.visible {
			count++
			count += countVisible(result.children)
		}
	}
	return count
}

func projectMain(project state.Project, worktrees []state.Worktree) (state.Worktree, bool) {
	for _, wt := range worktrees {
		if wt.IsMain {
			return wt, true
		}
	}
	for _, wt := range worktrees {
		if project.Path != "" && wt.Path != "" && workspace.PathsEqual(project.Path, wt.Path) {
			return wt, true
		}
	}
	return state.Worktree{}, false
}

func (s *State) standaloneProjectRows(node *projectNode, machine, host string, f projectFilter) []projectRow {
	snap := state.Snapshot{HostFilter: host, Projects: []state.Project{node.project}, Worktrees: node.worktrees}
	raw, _, _ := projectTreeRowsWithOpts(snap, nil, machine, f, s.HideAutomationWorkspaces)
	var out []projectRow
	for i := 0; i < len(raw); {
		row := raw[i]
		if !row.isHeader {
			i++
			continue
		}
		out = append(out, row)
		i++
		if row.worktree.ID != "" {
			continue
		}
		end := i
		for end < len(raw) && !raw[end].isHeader {
			end++
		}
		var spaces []projectRow
		for _, child := range raw[i:end] {
			if !child.worktree.IsPinned {
				spaces = append(spaces, child)
			}
		}
		s.sortSpaces(spaces)
		if !s.collapsedProjects[machine+"/project:"+row.project.ID] || f.active() {
			if s.WorkspaceGroup == "" {
				out = append(out, s.lineageRows(machine, spaces, f)...)
			} else {
				groups := make(map[string][]projectRow)
				var order []string
				for _, child := range spaces {
					group := child.worktree.WorkspaceStatus
					if s.WorkspaceGroup == "PR" {
						group = child.worktree.PRState
					}
					if _, ok := groups[group]; !ok {
						order = append(order, group)
					}
					groups[group] = append(groups[group], child)
				}
				for _, group := range order {
					key := machine + "/project:" + row.project.ID + "/group:" + s.WorkspaceGroup + "/" + group
					out = append(out, projectRow{isHeader: true, groupKey: key, project: state.Project{Name: workspaceGroupLabel(s.WorkspaceGroup, group)}})
					if !s.collapsedProjects[key] || f.active() {
						out = append(out, s.lineageRows(machine, groups[group], f)...)
					}
				}
			}
		}
		i = end
	}
	return out
}
