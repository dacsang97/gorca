package sidebar

import (
	"slices"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
)

func (s *State) workspaceRows(m *MachineCatalog, host string, f projectFilter) ([]projectRow, int, int) {
	if slices.ContainsFunc(m.Projects, func(project state.Project) bool { return project.Hidden }) {
		visible := *m
		hidden := make(map[string]bool)
		visible.Projects = slices.DeleteFunc(slices.Clone(m.Projects), func(project state.Project) bool {
			if project.Hidden {
				hidden[project.ID] = true
			}
			return project.Hidden
		})
		visible.Spaces = slices.DeleteFunc(slices.Clone(m.Spaces), func(wt state.Worktree) bool { return hidden[wt.RepoID] })
		m = &visible
	}
	if hasProjectGroupReference(m.Projects) {
		roots, hasGroups := projectGraph(m.Projects)
		if hasGroups {
			return s.nestedProjectRows(m, host, f, roots)
		}
	}
	projects := m.Projects
	if s.RecentProjects {
		last := make(map[string]int64)
		for _, wt := range m.Spaces {
			if !wt.Archived {
				last[wt.RepoID] = max(last[wt.RepoID], wt.LastActivityAt)
			}
		}
		projects = slices.Clone(projects)
		sort.SliceStable(projects, func(i, j int) bool { return last[projects[i].ID] > last[projects[j].ID] })
	}
	snap := state.Snapshot{HostFilter: host, Projects: projects, Worktrees: m.Spaces}
	machine := m.key()
	rows, shown, total := projectTreeRowsWithOpts(snap, nil, machine, f, s.HideAutomationWorkspaces)
	filterActive := len(f.terms) > 0 || f.statusActive()
	open := func(key string) bool { return !s.collapsedProjects[key] || filterActive }
	var pinned, regular []projectRow
	for _, r := range rows {
		if r.worktree.IsPinned {
			r.isHeader = false
			r.pinned = true
			pinned = append(pinned, r)
		} else {
			regular = append(regular, r)
		}
	}
	var out []projectRow
	appendGroup := func(key, label string, items []projectRow) {
		out = append(out, projectRow{isHeader: true, groupKey: key, project: state.Project{Name: label}})
		if open(key) {
			out = append(out, s.lineageRows(machine, items, f)...)
		}
	}
	if open(machine) && len(pinned) > 0 {
		s.sortSpaces(pinned)
		appendGroup(machine+"/pinned", "Pinned", pinned)
	}
	if s.WorkspaceGroup == "" {
		if !open(machine) {
			return nil, shown, total
		}
		for i := 0; i < len(regular); {
			j := i + 1
			for j < len(regular) && !regular[j].isHeader {
				j++
			}
			header := regular[i]
			out = append(out, header)
			if open(machine + "/project:" + header.project.ID) {
				children := regular[i+1 : j]
				s.sortSpaces(children)
				out = append(out, s.lineageRows(machine, children, f)...)
			}
			i = j
		}
		return out, shown, total
	}
	total = 0
	for _, wt := range m.Spaces {
		if !wt.Archived && !IsThreadHome(wt) && (host == "" || wt.HostKind == "" || wt.HostKind == host) {
			total++
		}
	}
	spaces := regular[:0]
	for _, r := range regular {
		if r.worktree.ID != "" {
			r.isHeader = false
			spaces = append(spaces, r)
		}
	}
	shown = len(spaces) + len(pinned)
	if !open(machine) {
		return nil, shown, total
	}
	s.sortSpaces(spaces)
	if s.WorkspaceGroup == "None" {
		return append(out, s.lineageRows(machine, spaces, f)...), shown, total
	}
	order, groups := s.groupWorkspaceRows(spaces)
	for _, group := range order {
		label := workspaceGroupLabel(s.WorkspaceGroup, group)
		appendGroup(machine+"/group:"+s.WorkspaceGroup+"/"+group, label, groups[group])
	}
	return out, shown, total
}

// Keep groups in the order they first appear in the sorted workspace list.
func (s *State) groupWorkspaceRows(spaces []projectRow) ([]string, map[string][]projectRow) {
	groups := make(map[string][]projectRow)
	var order []string
	for _, row := range spaces {
		group := row.worktree.WorkspaceStatus
		if s.WorkspaceGroup == "PR" {
			group = row.worktree.PRState
		}
		if _, exists := groups[group]; !exists {
			order = append(order, group)
		}
		groups[group] = append(groups[group], row)
	}
	return order, groups
}

func workspaceGroupLabel(groupBy, group string) string {
	if groupBy != "PR" {
		return workspaceStatusLabel(group)
	}
	if group == "" {
		return "No PR"
	}
	return group
}

// Keep children with a visible parent in the same group. Promote matches
// when a filter removes the parent, and never drop cyclic imported rows.
func (s *State) lineageRows(machine string, rows []projectRow, f projectFilter) []projectRow {
	if len(rows) < 2 {
		return rows
	}
	present := map[string]bool{}
	children := map[string][]projectRow{}
	for _, r := range rows {
		present[r.worktree.ID] = true
		if parent := r.worktree.ParentWorktreeID; parent != "" && parent != r.worktree.ID {
			children[parent] = append(children[parent], r)
		}
	}
	if len(children) == 0 {
		return rows
	}
	seen := map[string]bool{}
	out := make([]projectRow, 0, len(rows))
	filterActive := len(f.terms) > 0 || f.statusActive()
	var visit func(projectRow, int, bool)
	visit = func(r projectRow, depth int, visible bool) {
		id := r.worktree.ID
		if seen[id] {
			return
		}
		seen[id] = true
		r.depth, r.children = depth, len(children[id])
		if visible {
			out = append(out, r)
		}
		showChildren := visible && (!s.collapsedProjects[machine+"/children:"+id] || filterActive)
		for _, child := range children[id] {
			visit(child, depth+1, showChildren)
		}
	}
	for _, r := range rows {
		if !present[r.worktree.ParentWorktreeID] {
			visit(r, 0, true)
		}
	}
	for _, r := range rows {
		visit(r, 0, true)
	}
	return out
}

func (s *State) sortSpaces(rows []projectRow) {
	if s.ProjectSort == "" {
		return
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i].worktree, rows[j].worktree
		switch s.ProjectSort {
		case "Name":
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		case "Project":
			return strings.ToLower(rows[i].project.Name) < strings.ToLower(rows[j].project.Name)
		case "Agent Activity":
			if a.RolledUrgency != b.RolledUrgency {
				return a.RolledUrgency > b.RolledUrgency
			}
		}
		return a.LastActivityAt > b.LastActivityAt
	})
}
