package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestSidebarOptionsNavigation(t *testing.T) {
	s := NewState()
	snap := filterFixture()
	snap.Agents = []*state.AgentItem{{ID: "a", Name: "Review", WorktreeID: "api-main", RolledUrgency: state.UrgencyDone, Unread: true}, {ID: "b", Name: "Build", WorktreeID: "bill-main", RolledUrgency: state.UrgencyWorking}}
	tester := newTester(t, func() { Render(s, nil, withSnap(snap, Callbacks{Palette: theme.Dark})) }, 330, 700)
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("%v %v", err, tester.Texts())
		}
		tester.Frame()
	}
	click("Workspace options")
	click("Hide default branch")
	if !s.HideDefault || tester.HasText("main") {
		t.Fatalf("default branch not filtered %v", tester.Texts())
	}
	click("Workspace options")
	click("View activity")
	click("Activity options")
	click("Show unread only")
	if !s.UnreadOnly || tester.HasText("Build") || !tester.HasText("Review") {
		t.Fatalf("unread filter %v", tester.Texts())
	}
	click("Projects")
	click("Filter projects")
	tester.Type("bill")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if len(s.ActivityScope.Projects) != 1 || tester.HasText("Review") {
		t.Fatalf("project picker %v %+v", tester.Texts(), s.ActivityScope)
	}
	click("Back")
	click("Reset filters")
	if s.FilterActive() || !s.HideDefault || !tester.HasText("Build") {
		t.Fatalf("reset affected wrong view %v", tester.Texts())
	}
}

func TestWorkspaceVisibilityFacts(t *testing.T) {
	s := NewState()
	s.HideDetached, s.HideSleeping, s.ProjectScope.HideCLI, s.ProjectScope.HideOther = true, true, true, true
	spaces := []state.Worktree{{ID: "main", IsMain: true, Branch: "main", Sleeping: true}, {ID: "sleep", Sleeping: true}, {ID: "cli", CreatedByCLI: true}, {ID: "detached", Detached: true}, {ID: "other", OtherClient: true}, {ID: "offline"}}
	kept, _ := s.filter().filterSpaces(state.Project{Kind: "git"}, spaces)
	if len(kept) != 2 || kept[0].ID != "main" || kept[1].ID != "offline" {
		t.Fatalf("wrong visibility %+v", kept)
	}
	s.IncludeSleepingMain = true
	kept, _ = s.filter().filterSpaces(state.Project{Kind: "git"}, spaces)
	if len(kept) != 1 || kept[0].ID != "offline" {
		t.Fatalf("main checkout exemption %+v", kept)
	}
}

func TestActivityFiltersAcrossMachines(t *testing.T) {
	s := NewState()
	s.SetActivity(true)
	var machines []MachineCatalog
	for _, id := range []string{"", "remote"} {
		machines = append(machines, MachineCatalog{ID: id, Spaces: []state.Worktree{{ID: "w", RepoID: "p", Branch: "fix", CreatedByCLI: true}}, Agents: []*state.AgentItem{{ID: "a", MachineID: id, WorktreeID: "w", Status: "failed", Children: []*state.AgentItem{{ID: "child"}}}}})
	}
	cb := Callbacks{Machines: rx.Const(machines)}
	s.ActivityScope.Projects = []string{"machine:paired:remote/project:p"}
	s.Status = "Failed"
	s.activityQuery = "fix"
	s.HideChildren = true
	got := s.activitySnapshot(state.Snapshot{}, cb).Agents
	if len(got) != 1 || got[0].MachineID != "remote" || len(got[0].Children) != 0 || len(machines[1].Agents[0].Children) != 1 {
		t.Fatalf("wrong machine or mutated tree %v", got)
	}
	s.ActivityScope.HideCLI = true
	if len(s.activitySnapshot(state.Snapshot{}, cb).Agents) != 0 {
		t.Fatal("CLI workspace leaked")
	}
}

func TestRailActivityFiltersAndReset(t *testing.T) {
	s := NewState()
	s.SetActivity(true)
	snap := state.Snapshot{Agents: []*state.AgentItem{
		{ID: "working", Name: "Run tests", RolledUrgency: state.UrgencyWorking},
		{ID: "failed", Name: "Broken build", Status: "failed", RolledUrgency: state.UrgencyBlocked},
		{ID: "done", Name: "Finished", Status: "done", RolledUrgency: state.UrgencyDone, Unread: true},
	}}
	tester := newTester(t, func() {
		Render(s, nil, withSnap(snap, Callbacks{Palette: theme.Light, RailVisible: rx.Const(true)}))
	}, 240, 600)
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("%v: %v", err, tester.Texts())
		}
		tester.Frame()
	}
	click("Filter by status")
	click("Failed")
	if !tester.HasText("Broken build") || tester.HasText("Run tests") || tester.HasText("Finished") {
		t.Fatal(tester.Texts())
	}
	click("Filter by status")
	click("Done")
	click("Unreads")
	if !tester.HasText("Finished") || tester.HasText("Broken build") {
		t.Fatal(tester.Texts())
	}
	click("Clear all filters")
	// The inbox never lists work that merely runs.
	if tester.HasText("Run tests") || !tester.HasText("Finished") || !tester.HasText("Broken build") || s.FilterActive() {
		t.Fatal(tester.Texts())
	}
}

func TestWorkspaceGroupingPreservesProjectAndOrder(t *testing.T) {
	s := NewState()
	m := MachineCatalog{Projects: []state.Project{{ID: "p", Kind: "git", Name: "Site"}}, Spaces: []state.Worktree{
		{ID: "b", RepoID: "p", Name: "B", WorkspaceStatus: "Review", PRState: "Open"},
		{ID: "a", RepoID: "p", Name: "A", WorkspaceStatus: "Review", PRState: "Merged"},
	}}
	s.WorkspaceGroup = "Status"
	s.ProjectSort = "Name"
	rows, shown, total := s.workspaceRows(&m, "", s.filter())
	if shown != 2 || total != 2 || len(rows) != 3 || rows[0].project.Name != "Review" || rows[1].worktree.ID != "a" || rows[1].project.ID != "p" || m.Spaces[0].ID != "b" {
		t.Fatalf("status rows %+v", rows)
	}
	s.toggleProjectSection(rows[0].groupKey)
	if rows, _, _ := s.workspaceRows(&m, "", s.filter()); len(rows) != 1 {
		t.Fatal("status group failed to fold")
	}
	s.WorkspaceGroup = "PR"
	rows, _, _ = s.workspaceRows(&m, "", s.filter())
	if len(rows) != 4 || rows[0].project.Name != "Merged" || rows[2].project.Name != "Open" {
		t.Fatalf("PR rows %+v", rows)
	}
}
