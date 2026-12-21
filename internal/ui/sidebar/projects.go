package sidebar

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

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
		if wt.Archived {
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
		if wt.Archived {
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

func (s *State) toggleProjectSection(key string) {
	if s.collapsedProjects == nil {
		s.collapsedProjects = make(map[string]bool)
	}
	if s.collapsedProjects[key] {
		delete(s.collapsedProjects, key)
	} else {
		s.collapsedProjects[key] = true
	}
}

// renderProjectsSection lists the machines in cb.Machines; scoped says the
// machine scope chose them, so an empty list is a filter result rather than
// a sidebar with no machines.
func renderProjectsSection(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks, scoped bool) {
	p := cb.Palette
	machines := scopedMachines(s.MachineScope, cb.Machines)
	if len(machines) == 0 && !scoped {
		_, name := machineSection(snap)
		machines = []MachineCatalog{{Name: name, Active: true, Projects: snap.Projects, Spaces: snap.Worktrees}}
	}
	f := s.filter()
	f.scope = f.scope.resolved(cb.Machines)
	narrowed := f.active() || scoped
	var rows []projectRow
	count, total := 0, 0
	for i := range machines {
		m := &machines[i]
		if m.ID == "" && len(cb.BotHomes) > 0 {
			visible := *m
			visible.Spaces = slices.DeleteFunc(slices.Clone(m.Spaces), func(w state.Worktree) bool { return cb.BotHomes[w.ID] })
			m = &visible
		}
		children, shown, all := s.workspaceRows(m, snap.HostFilter, f)
		count += shown
		total += all
		if f.active() && shown == 0 {
			continue
		}
		rows = append(rows, projectRow{machine: m, isMachine: true})
		for _, row := range children {
			row.machine = m
			rows = append(rows, row)
		}
	}
	// Rows the filter field's arrows and Enter move through: every row that
	// opens a space.
	s.filterTargets = s.filterTargets[:0]
	if f.active() {
		for _, r := range rows {
			if !r.isMachine && r.worktree.ID != "" {
				s.filterTargets = append(s.filterTargets, r)
			}
		}
	}
	s.filterCursor = min(s.filterCursor, max(len(s.filterTargets)-1, 0))
	cursorKey := ""
	if s.filterFocused && len(s.filterTargets) > 0 {
		cursorKey = rowKey(s.filterTargets[s.filterCursor])
	}

	folded := s.projectsFolded(cb)
	section := ui.Column(c).MinWidth(0).Clip().Background(p.BgSidebar)
	switch {
	case folded:
		section.FillWidth().Shrink(0)
	case botsShown(cb):
		// It grows from no size into what Bots leaves, as flex-1 does: a full-column height here
		// would make flex shrink squeeze Bots below the height its seam was dragged to. Its
		// minimum makes the Bots section above shrink first when the column runs short.
		section.FillWidth().Grow(1).MinHeight(sectionHeaderHeight + projectsMinListHeight)
	default:
		section.Fill().MinHeight(0)
	}
	s.projectsListHeight = max(section.Bounds().H-sectionHeaderHeight, 0)
	section.Children(func() {
		countText := ""
		switch {
		case f.active():
			countText = strconv.Itoa(count) + " / " + strconv.Itoa(total)
		case count > 0:
			countText = strconv.Itoa(count)
		}
		title := "Projects"
		if s.WorkspaceGroup != "" {
			title = "Workspaces"
		}
		actions := func() {
			renderOptions(c, s, snap, cb)
			s.projectActions(c, rows, cb)
		}
		if !botsShown(cb) {
			uikit.SectionHeaderText(c, title, countText, p, actions)
		} else {
			fold := uikit.SectionFold{Collapsed: folded, Label: "Collapse " + title}
			if folded {
				fold.Label = "Expand " + title
			}
			if uikit.SectionHeaderFold(c, title, countText, p, fold, nil, actions) {
				s.ProjectsFolded = !folded
				saveOptions(cb)
			}
			if folded {
				return
			}
		}
		if count == 0 && len(machines) == 1 && machines[0].ID == "" && machineOnline(machines[0]) && !narrowed {
			ui.Column(c).Fill().PaddingX(5).PaddingY(6).Children(func() {
				ui.Column(c).FillWidth().Padding(14).Radius(theme.RadiusMD+2).
					Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(8).Children(func() {
					ui.Text(c, "No projects yet").FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
					ui.Text(c, "Open a local folder or git repository to start working.").FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).Wrap().Pretty()
					if uikit.Button(c, "Open Project Folder…", p, uikit.ButtonProps{
						Variant: uikit.BtnPrimary,
						Size:    theme.SizeSM,
						Icon:    icons.FolderPlus,
						Block:   true,
					}).Clicked() && cb.OnBrowseProject != nil {
						cb.OnBrowseProject()
					}
				})
			})
			return
		}

		if narrowed && len(rows) == 0 {
			ui.Column(c).Fill().PaddingX(5).PaddingY(6).Children(func() {
				ui.Column(c).FillWidth().Padding(14).Radius(theme.RadiusMD+2).
					Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(8).Children(func() {
					msg := "No projects match the filter"
					if q := strings.TrimSpace(s.FilterQuery); q != "" {
						msg = "No projects match \u201c" + q + "\u201d"
					}
					ui.Text(c, msg).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
					if uikit.Button(c, "Clear filter", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault,
						Size:    theme.SizeSM,
						Block:   true,
					}).Clicked() {
						s.resetFilters(cb)
					}
				})
			})
			return
		}

		s.ProjectsList.Key = func(i int) any { return rowKey(rows[i]) }
		s.ProjectsList.KeepOffset = true
		selectSpace := func(r projectRow) { selectProjectRow(cb, r) }

		ui.List(c, &s.ProjectsList, len(rows), func(i int) {
			r := rows[i]
			if r.isMachine {
				renderMachineRow(c, s, *r.machine, cb)
				return
			}
			if r.isHeader {
				projectKey := rowKey(r)
				direct := r.worktree.ID != ""
				projName := ProjectLabel(r.project)
				actionClicked := false
				chevronClicked := false
				ui.Row(c).FillWidth().PaddingX(5).PaddingY(1).Children(func() {
					left := float32(6)
					if r.isProjectTree {
						left += float32(14 * r.projectDepth)
					}
					hdr := ui.ButtonBase(c).FillWidth().Height(28).PaddingLeft(left).PaddingRight(6).Radius(theme.RadiusMD).
						Label(projName).Selected(direct && r.worktree.Active).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
					// Keep the whole button group mounted while either popup owns the pointer.
					rootMenuKey := projectKey + "/root-actions"
					actionsOpen := s.menuOpen(projectKey + "/actions")
					showActions := hdr.Hovered() || hdr.Focused() || *actionsOpen || *s.menuOpen(rootMenuKey)
					if direct && r.worktree.Active {
						hdr.Background(p.BgSidebarActive)
					} else if showActions || (direct && rowKey(r) == cursorKey) {
						hdr.Background(p.BgHover)
					}
					hdr.Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							if r.groupKey == "" {
								uikit.SpaceAvatar(c, theme.ProjectColor(r.project.BadgeColor, r.colorIdx), 16)
							}
							ui.Text(c, projName).FontSize(13).FontWeight(theme.WeightSemibold).
								TextColor(p.TextSecondary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
							if r.project.HostKind != "" && r.project.HostKind != "local" {
								uikit.Tag(c, strings.ToUpper(r.project.HostKind), p, uikit.TagProps{Tone: uikit.ToneAccent})
							}
							if direct && r.worktree.IsPinned {
								ui.Icon(c, icons.Pin).Size(12, 12).TextColor(p.TextMuted)
							}
							if r.project.ID != "" && showActions {
								menu := ui.MenuBase(c, actionsOpen)
								trigger := menu.Trigger.Size(20, 20).Radius(4).Label("Project actions for " + projName).Tooltip("Project actions").AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
								if trigger.Hovered() || *actionsOpen {
									trigger.Background(p.FillSecondary)
								}
								trigger.Children(func() { ui.Icon(c, icons.MoreHorizontal).Size(14, 14).TextColor(p.TextSecondary) })
								actionClicked = trigger.Clicked()
								projectMenuItems(c, s, menu, r.machine.ID, r.project, r.colorIdx, cb)
							}
							if r.project.ID != "" && r.machine != nil && r.machine.Active && cb.ProjectDiscoveries[r.project.ID] > 0 {
								uikit.Tag(c, strconv.Itoa(cb.ProjectDiscoveries[r.project.ID]), p, uikit.TagProps{Tone: uikit.ToneAccent})
							}

							if r.project.ID != "" && r.project.Kind == "folder" && cb.OnProjectAction != nil && showActions {
								actionClicked = projectRootActionMenu(c, s, r.machine.ID, r.project, cb, rootMenuKey) || actionClicked
							} else if r.project.ID != "" && showActions && (cb.OnOpenMachineProject != nil || cb.OnCreateSpace != nil) {
								if uikit.ActionIcon(c, icons.Plus, p, uikit.ActionIconProps{
									BoxSize:   20,
									GlyphSize: 12,
									Title:     "New workspace in " + projName,
								}).Clicked() {
									actionClicked = true
									if cb.OnOpenMachineProject != nil {
										cb.OnOpenMachineProject(r.machine.ID, r.project)
									} else {
										s.OpenNewSpace(r.project)
									}
								}
							}
							if r.isProjectTree && r.hasChildren {
								folded := s.collapsedProjects[projectKey] && !s.workspaceFilterActive()
								icon := icons.ChevronDown
								if folded {
									icon = icons.ChevronRight
								}
								if uikit.ActionIcon(c.Key(projectKey+"/toggle"), icon, p, uikit.ActionIconProps{
									BoxSize: 18, GlyphSize: 12, Title: "Toggle child projects and workspaces of " + projName,
								}).Clicked() {
									chevronClicked = true
									s.toggleProjectSection(projectKey)
								}
							} else if !direct {
								folded := s.collapsedProjects[projectKey] && !s.workspaceFilterActive()
								if folded || showActions {
									renderProjectChevron(c, folded, p)
								}
							} else {
								renderWorktreeAttention(c, r.worktree, p)
							}
						})
					})
					projectContextMenu(c, s, hdr, projectKey, r.machine.ID, r.project, r.colorIdx, cb)
					if hdr.Clicked() && !actionClicked && !chevronClicked {
						if direct {
							selectSpace(r)
						} else {
							s.toggleProjectSection(projectKey)
						}
					}
				})
				return
			}

			renderWorkspaceCard(c, s, r, cb, rowKey(r) == cursorKey)
		}).FillWidth().Grow(1).MinHeight(0)
	})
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

func renderWorktreeAttention(c *ui.Context, wt state.Worktree, p theme.Palette) {
	switch {
	case wt.RolledUrgency == state.UrgencyBlocked:
		ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Shrink(0).Background(p.UrgencyBlocked)
	case wt.RolledUrgency == state.UrgencyWorking:
		uikit.Spinner(c, 11, p.UrgencyWorking)
	case wt.RolledUnread:
		ui.Icon(c, icons.BellFilled).Size(11, 11).TextColor(p.Warning).Shrink(0)
	}
}

func renderProjectChevron(c *ui.Context, collapsed bool, p theme.Palette) {
	glyph := icons.ChevronRight
	if !collapsed {
		glyph = icons.ChevronDown
	}
	ui.Icon(c, glyph).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
}

func (s *State) RevealCreatedWorkspace(machineID, repoID string) {
	m := MachineCatalog{ID: machineID}
	delete(s.collapsedProjects, m.key())
	delete(s.collapsedProjects, m.key()+"/project:"+repoID)
	delete(s.collapsedProjects, m.key()+"/group:"+s.WorkspaceGroup+"/")
	s.FilterQuery = ""
}

// RevealWorkspacePath expands a project and each grouped-project ancestor so
// the sidebar can show a workspace reached from another part of the shell.
func (s *State) RevealWorkspacePath(machineID string, projects []state.Project, repoID string) {
	machineKey := (MachineCatalog{ID: machineID}).key()
	delete(s.collapsedProjects, machineKey)
	byID := make(map[string]state.Project, len(projects))
	for _, project := range projects {
		byID[project.ID] = project
	}
	seen := make(map[string]bool)
	for id := repoID; id != "" && !seen[id]; {
		seen[id] = true
		delete(s.collapsedProjects, machineKey+"/project:"+id)
		project, ok := byID[id]
		if !ok {
			break
		}
		id = project.ProjectGroupID
	}
	s.FilterQuery = ""
}

func renderMachineRow(c *ui.Context, s *State, m MachineCatalog, cb Callbacks) {
	p := cb.Palette
	ui.Row(c).FillWidth().PaddingX(5).Gap(4).AlignItems(ui.Center).Children(func() {
		status, dot := m.Status, p.TextMuted
		switch status {
		case "", "Connected":
			dot = p.Success
			if status == "" {
				status = "Reachable"
			}
		case "Unavailable":
			dot = p.Warning
		}
		clickedConnect := false
		btn := ui.ButtonBase(c.Key(m.key())).Grow(1).MinWidth(0).PaddingX(7).Height(theme.ControlMD).
			Label(m.Name).Tooltip(m.Name + " · " + status).Cursor(ui.CursorPointer)
		if btn.Hovered() || btn.Focused() {
			btn.Background(p.BgHover).Radius(theme.RadiusMD)
		}
		btn.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Server).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, m.Name).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Shrink(0).Background(dot)
				if !m.Active && cb.OnConnectMachine != nil && uikit.ActionIcon(c, icons.ArrowRight, p, uikit.ActionIconProps{
					BoxSize: 22, GlyphSize: 13, Title: "Connect to " + m.Name,
				}).Clicked() {
					clickedConnect = true
					cb.OnConnectMachine(m.ID)
				}
				renderProjectChevron(c, s.collapsedProjects[m.key()], p)
			})
		})
		if btn.Clicked() && !clickedConnect {
			s.toggleProjectSection(m.key())
		}
		machineContextMenu(c, s, btn, m, cb)
	})
}
