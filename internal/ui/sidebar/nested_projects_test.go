package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func nestedProjectFixture() MachineCatalog {
	return MachineCatalog{Name: "This computer", Active: true, Projects: []state.Project{
		{ID: "root", Name: "naops", Path: "/code/naops", Kind: "folder"},
		{ID: "gorca", Name: "gorca", Path: "/code/naops/gorca", Kind: "git", ProjectGroupID: "root", ProjectGroupOrder: 2},
		{ID: "tools", Name: "tools", Path: "/code/naops/tools", Kind: "folder", ProjectGroupID: "root", ProjectGroupOrder: 1},
		{ID: "nested", Name: "nested", Path: "/code/naops/tools/nested", Kind: "git", ProjectGroupID: "tools"},
		{ID: "standalone", Name: "standalone", Path: "/code/standalone", Kind: "git"},
	}, Spaces: []state.Worktree{
		{ID: "root-main", RepoID: "root", Name: "naops", Path: "/code/naops", IsMain: true},
		{ID: "gorca-main", RepoID: "gorca", Name: "gorca", Path: "/code/naops/gorca", IsMain: true},
		{ID: "gorca-new", RepoID: "gorca", Name: "new-worktree", Path: "/work/gorca-new", ParentWorktreeID: "gorca-main"},
		{ID: "tools-main", RepoID: "tools", Name: "tools", Path: "/code/naops/tools", IsMain: true},
		{ID: "nested-main", RepoID: "nested", Name: "nested", Path: "/code/naops/tools/nested", IsMain: true},
		{ID: "standalone-main", RepoID: "standalone", Name: "main", Branch: "main", Path: "/code/standalone", IsMain: true},
		{ID: "standalone-feature", RepoID: "standalone", Name: "feature", Branch: "feature", Path: "/work/standalone-feature"},
	}}
}

func TestNestedProjectsRespectOrderDepthLineageAndStandaloneRows(t *testing.T) {
	s := NewState()
	m := nestedProjectFixture()
	rows, shown, total := s.workspaceRows(&m, "", s.filter())
	if shown != 5 || total != 5 {
		t.Fatalf("project count = %d/%d, want 5/5", shown, total)
	}
	var headers []projectRow
	for _, row := range rows {
		if row.isProjectTree {
			headers = append(headers, row)
		}
	}
	if len(headers) != 4 {
		t.Fatalf("grouped project headers = %d, want root plus three nested projects: %+v", len(headers), headers)
	}
	if headers[0].project.ID != "root" || headers[0].worktree.ID != "root-main" || headers[0].projectDepth != 0 {
		t.Fatalf("folder header should open its main worktree: %+v", headers[0])
	}
	if headers[1].project.ID != "tools" || headers[1].projectDepth != 1 || headers[2].project.ID != "nested" || headers[2].projectDepth != 2 || headers[3].project.ID != "gorca" || headers[3].projectDepth != 1 {
		t.Fatalf("group order/depth = %+v", headers)
	}
	for _, row := range rows {
		if row.isHeader {
			continue
		}
		if row.worktree.ID == "root-main" || row.worktree.ID == "gorca-main" || row.worktree.ID == "tools-main" || row.worktree.ID == "nested-main" {
			t.Fatalf("a grouped main worktree was duplicated beneath its project: %+v", row)
		}
		if row.worktree.ID == "gorca-new" && (row.depth != 1 || row.projectDepth != 1) {
			t.Fatalf("child workspace lost virtual-main lineage or project depth: %+v", row)
		}
	}
	if !containsWorkspaceRow(rows, "standalone-main") || !containsWorkspaceRow(rows, "standalone-feature") {
		t.Fatal("standalone Git project worktrees disappeared alongside a grouped folder")
	}
}

func TestNestedProjectsFilterCollapseAndRevealAncestors(t *testing.T) {
	s := NewState()
	m := nestedProjectFixture()
	s.collapsedProjects = map[string]bool{
		m.key():                     true,
		m.key() + "/project:root":   true,
		m.key() + "/project:tools":  true,
		m.key() + "/project:nested": true,
		m.key() + "/project:gorca":  true,
	}
	s.FilterQuery = "new-worktree"
	rows, _, _ := s.workspaceRows(&m, "", s.filter())
	if !containsWorkspaceRow(rows, "gorca-new") {
		t.Fatal("a matching child workspace was hidden by a collapsed project path")
	}
	s.FilterQuery = ""
	rows, _, _ = s.workspaceRows(&m, "", s.filter())
	if len(rows) != 0 {
		t.Fatalf("collapsed machine should hide nested projects: %v", rowIDs(rows))
	}
	s.RevealWorkspacePath("", m.Projects, "nested")
	rows, _, _ = s.workspaceRows(&m, "", s.filter())
	if !containsProjectHeader(rows, "root") || !containsProjectHeader(rows, "tools") || !containsProjectHeader(rows, "nested") {
		t.Fatalf("RevealWorkspacePath did not open the ancestry: %+v", rows)
	}
}

func TestNestedProjectHeadersAndWorkspaceActions(t *testing.T) {
	s := NewState()
	m := nestedProjectFixture()
	var selectedMachine, selectedSpace, openedProject, actionProject, actionName string
	var actionWorktree, actionWorkspace string
	cb := Callbacks{
		Palette: theme.Dark, Machines: []MachineCatalog{m}, ProjectDiscoveries: map[string]int{"root": 3, "gorca": 2},
		OnSelectMachineSpace: func(machine string, wt state.Worktree) { selectedMachine, selectedSpace = machine, wt.ID },
		OnOpenMachineProject: func(_ string, project state.Project) { openedProject = project.ID },
		OnProjectAction:      func(_ string, project state.Project, action string) { actionProject, actionName = project.ID, action },
		OnWorkspaceAction:    func(_ string, wt state.Worktree, action string) { actionWorktree, actionWorkspace = wt.ID, action },
	}
	tester := ui.NewTester(func(c *ui.Context) { renderProjectsSection(c, s, state.Snapshot{}, cb, false) }, 360, 700)
	tester.Frame()
	if !tester.HasText("3") || !tester.HasText("2") {
		t.Fatalf("unseen repository badges missing: %v", tester.Texts())
	}
	if err := tester.Click("naops"); err != nil || selectedMachine != m.ID || selectedSpace != "root-main" {
		t.Fatalf("parent project did not open its main workspace: selected=%q err=%v", selectedSpace, err)
	}
	if err := tester.Click("gorca"); err != nil || selectedSpace != "gorca-main" {
		t.Fatalf("child project did not open its main workspace: selected=%q err=%v", selectedSpace, err)
	}
	if err := tester.Click("New workspace in gorca"); err != nil || openedProject != "gorca" {
		t.Fatalf("child workspace action = %q, %v", openedProject, err)
	}
	if err := tester.Click("Toggle child projects and workspaces of naops"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("gorca") {
		t.Fatalf("chevron did not collapse child projects %v %v", s.collapsedProjects, tester.Texts())
	}
	if err := tester.Click("Toggle child projects and workspaces of naops"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.RightClick("naops"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Manage Workspaces…"); err != nil || actionProject != "root" || actionName != "manage" {
		t.Fatalf("folder context action = %s/%s err=%v", actionProject, actionName, err)
	}
	if err := tester.RightClick("gorca"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Detach from Project"); err != nil || actionProject != "gorca" || actionName != "detach" {
		t.Fatalf("detach action = %s/%s err=%v", actionProject, actionName, err)
	}
	box, ok := tester.Find("new-worktree")
	if !ok {
		t.Fatal("missing nested worktree")
	}
	tester.Move(box.X+box.W/2, box.Y+box.H/2)
	tester.Frame()
	if err := tester.Click("Workspace actions for new-worktree"); err != nil {
		t.Fatalf("workspace menu: %v %v", err, tester.Texts())
	}
	tester.Frame()
	if err := tester.Click("New terminal"); err != nil || actionWorktree != "gorca-new" || actionWorkspace != "terminal" {
		t.Fatalf("terminal action = %s/%s err=%v", actionWorktree, actionWorkspace, err)
	}
}

func TestProjectDiscoveriesOnlyShowForActiveMachine(t *testing.T) {
	s := NewState()
	m := MachineCatalog{ID: "remote", Name: "Studio", Active: false, Projects: []state.Project{{ID: "remote-project", Name: "Remote"}}}
	tester := ui.NewTester(func(c *ui.Context) {
		renderProjectsSection(c, s, state.Snapshot{}, Callbacks{
			Palette: theme.Dark, Machines: []MachineCatalog{m}, ProjectDiscoveries: map[string]int{"remote-project": 9},
		}, false)
	}, 340, 520)
	tester.Frame()
	if tester.HasText("9") {
		t.Fatalf("inactive machine showed unseen-repository badge: %v", tester.Texts())
	}
}

func containsWorkspaceRow(rows []projectRow, id string) bool {
	for _, row := range rows {
		if row.worktree.ID == id && !row.isHeader {
			return true
		}
	}
	return false
}

func containsProjectHeader(rows []projectRow, id string) bool {
	for _, row := range rows {
		if row.isHeader && row.project.ID == id {
			return true
		}
	}
	return false
}

func TestHiddenRepoOmitsNestedWorktreesWithoutChangingCatalog(t *testing.T) {
	s := NewState()
	m := nestedProjectFixture()
	m.Projects[1].Hidden = true
	rows, shown, total := s.workspaceRows(&m, "", s.filter())
	if shown != 4 || total != 4 {
		t.Fatalf("visible projects = %d/%d", shown, total)
	}
	for _, row := range rows {
		if row.worktree.RepoID == "gorca" {
			t.Fatalf("hidden worktree still present: %s", row.worktree.ID)
		}
	}
	if len(m.Projects) != 5 || len(m.Spaces) != 7 || m.Projects[1].ID != "gorca" {
		t.Fatal("filter changed original catalog")
	}
	m.Projects[1].Hidden = false
	_, shown, total = s.workspaceRows(&m, "", s.filter())
	if shown != 5 || total != 5 {
		t.Fatalf("unhidden projects = %d/%d", shown, total)
	}
}
