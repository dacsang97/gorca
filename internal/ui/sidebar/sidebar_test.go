package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestSidebarUrgencyOrderingAndRender(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventProjectsReplaced,
		Projects: []state.Project{
			{ID: "p1", Name: "gorca", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventWorktreesReplaced,
		Worktrees: []state.Worktree{
			{ID: "w1", RepoID: "p1", Name: "main", Branch: "main", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventAgentsReplaced,
		Agents: []state.AgentItem{
			{ID: "a-idle", Name: "Idle", WorktreeID: "w1", Status: "idle"},
			{ID: "a-coord", Name: "Coord", WorktreeID: "w1", Status: "working"},
			{ID: "a-child", Name: "Helper", WorktreeID: "w1", ParentID: "a-coord", Status: "blocked"},
		},
	})
	snap := store.Drain()

	s := NewState()
	rows, blocked, idle := flattenAgents(snap.Agents, s.CollapsedParents, "", true)
	if len(rows) != 3 || blocked == 0 || idle != 1 {
		t.Fatalf("expected 3 flattened agent rows (blocked>0, idle=1), got len=%d blocked=%d idle=%d", len(rows), blocked, idle)
	}
	if rows[0].agent.ID != "a-coord" || rows[1].agent.ID != "a-child" || rows[1].depth != 1 {
		t.Fatalf("expected blocked coordinator + nested child first, got %+v", rows)
	}

	// Collapse parent -> hides child
	s.CollapsedParents["a-coord"] = true
	rows, _, _ = flattenAgents(snap.Agents, s.CollapsedParents, "", true)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows when parent collapsed, got %d", len(rows))
	}

	// Hide idle agents -> leaves only active coordinator
	rows, _, _ = flattenAgents(snap.Agents, s.CollapsedParents, "", false)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row when idle hidden, got %d", len(rows))
	}

	// Render headlessly with ui.NewTester
	splitY := float32(280)
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, s, snap, &splitY, false, Callbacks{Palette: theme.Dark})
	}, 280, 720)
	tester.Frame()
}

func TestProjectTreeMachineCollapseAndSpaceSelection(t *testing.T) {
	s := NewState()
	snap := state.Snapshot{
		Projects:  []state.Project{{ID: "repo", Name: "Example Project"}},
		Worktrees: []state.Worktree{{ID: "root", RepoID: "repo", IsMain: true, Branch: "main"}},
	}
	selected := ""
	tester := ui.NewTester(func(c *ui.Context) {
		renderProjectsSection(c, s, snap, Callbacks{Palette: theme.Dark, OnSelectWorktree: func(id string) { selected = id }})
	}, 300, 500)
	for _, step := range []struct{ click, hidden string }{
		{"Example Project", "main"}, {"This computer", "Example Project"},
		{"This computer", "main"}, {"Example Project", ""},
	} {
		if err := tester.Click(step.click); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if step.hidden != "" && tester.HasText(step.hidden) {
			t.Fatalf("%q still visible after clicking %q", step.hidden, step.click)
		}
	}
	if err := tester.Click("main"); err != nil || selected != "root" {
		t.Fatalf("Space did not open its worktree: selected=%q, err=%v", selected, err)
	}
}

func TestMachineTreeRoutesIdenticalSpaceIDsIndependently(t *testing.T) {
	s := NewState()
	project := []state.Project{{ID: "same-repo", Name: "Shared Project"}}
	machines := []MachineCatalog{
		{Name: "This computer", Active: true, Projects: project, Spaces: []state.Worktree{{ID: "same-space", RepoID: "same-repo", Name: "Local Workspace"}}},
		{ID: "saved-remote", Name: "Studio", Projects: project, Spaces: []state.Worktree{{ID: "same-space", RepoID: "same-repo", Name: "Studio Workspace"}}},
		{ID: "offline", Name: "Laptop", Status: "Offline"},
	}
	var selectedMachine, selectedSpace string
	tester := ui.NewTester(func(c *ui.Context) {
		renderProjectsSection(c, s, state.Snapshot{}, Callbacks{
			Palette: theme.Dark, Machines: machines,
			OnSelectMachineSpace: func(id string, space state.Worktree) { selectedMachine, selectedSpace = id, space.ID },
		})
	}, 320, 600)
	tester.Frame()
	for _, label := range []string{"This computer", "Studio", "Laptop", "Local Workspace", "Studio Workspace"} {
		if !tester.HasText(label) {
			t.Fatalf("missing machine tree row %q: %v", label, tester.Texts())
		}
	}
	if tester.HasText("Offline") || tester.HasText("Connected") {
		t.Fatal("machine status should not take up sidebar text space")
	}
	if err := tester.Click("This computer"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("Local Workspace") || !tester.HasText("Studio Workspace") {
		t.Fatal("collapse was not scoped to the local machine")
	}
	if err := tester.Click("Studio Workspace"); err != nil || selectedMachine != "saved-remote" || selectedSpace != "same-space" {
		t.Fatalf("remote space routed incorrectly: machine=%q space=%q err=%v", selectedMachine, selectedSpace, err)
	}
}

func TestBuildProjectRowsNestsParentWorktreeChildren(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventProjectsReplaced,
		Projects: []state.Project{
			{ID: "repo-seller", Name: "m1-seller-ai", Path: "/code/seller-ai", HostKind: "local"},
			{ID: "repo-app", Name: "sale-agent-app", Path: "/code/seller-ai/sale-agent-app", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventWorktreesReplaced,
		Worktrees: []state.Worktree{
			{ID: "wt-seller", RepoID: "repo-seller", RepoName: "m1-seller-ai", Name: "seller-ai", Path: "/code/seller-ai", IsMain: true},
			{ID: "wt-app", RepoID: "repo-app", RepoName: "sale-agent-app", Name: "feature/niki", Path: "/code/seller-ai/sale-agent-app", IsMain: true},
			{ID: "wt-ci1", RepoID: "repo-app", RepoName: "sale-agent-app", Name: "dep-ci-artifact-299", Path: "/orca/ws/dep-ci-artifact-299", ParentWorktreeID: "wt-seller", IsMain: false},
			{ID: "wt-ci2", RepoID: "repo-app", RepoName: "sale-agent-app", Name: "dep-ci-private-go", Path: "/orca/ws/dep-ci-private-go", ParentWorktreeID: "wt-seller", IsMain: false},
		},
	})
	snap := store.Drain()
	rows := buildProjectRows(snap)
	if len(rows) != 4 {
		t.Fatalf("expected 4 rows (m1-seller-ai + 2 children + standalone sale-agent-app), got %d: %+v", len(rows), rows)
	}
	if rows[0].isNestedWT || rows[0].worktree.ID != "wt-seller" {
		t.Fatalf("expected wt-seller as top-level parent, got %+v", rows[0])
	}
	if !rows[1].isNestedWT || !rows[2].isNestedWT {
		t.Fatalf("expected 2 explicit parentWorktreeId children nested under m1-seller-ai, got %+v", rows[1:3])
	}
	if rows[3].isNestedWT || rows[3].worktree.ID != "wt-app" {
		t.Fatalf("expected sale-agent-app standalone (not nested by path), got %+v", rows[3])
	}
}

func TestBuildAgentRowsPriorityAndGroupedBySpace(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventAgentsReplaced,
		Agents: []state.AgentItem{
			{ID: "a-done", Name: "Done task", WorktreeID: "w1", WorktreeName: "seller-ai", Status: "done"},
			{ID: "a-wait", Name: "Wait task", WorktreeID: "w2", WorktreeName: "dep-ci-router", Status: "waiting"},
			{ID: "a-idle", Name: "Idle task", WorktreeID: "w1", WorktreeName: "seller-ai", Status: "idle"},
		},
	})
	snap := store.Drain()

	// Priority mode: Needs you header -> a-wait -> Done header -> a-done -> Idle header -> a-idle
	prioRows, blocked, idle := buildAgentRows(snap.Agents, map[string]bool{}, "", true, "priority")
	if blocked != 1 || idle != 1 || len(prioRows) != 6 {
		t.Fatalf("expected 6 priority rows (3 headers + 3 agents), got %d (blocked=%d idle=%d)", len(prioRows), blocked, idle)
	}
	if !prioRows[0].isHeader || prioRows[0].header != "Needs you" || prioRows[1].agent.ID != "a-wait" {
		t.Fatalf("unexpected priority top rows: %+v", prioRows[:2])
	}

	// Grouped by space mode: dep-ci-router (blocked) comes before seller-ai (done + idle)
	grpRows, _, _ := buildAgentRows(snap.Agents, map[string]bool{}, "", true, "grouped")
	if len(grpRows) != 5 {
		t.Fatalf("expected 5 grouped rows (2 space headers + 3 agents), got %d", len(grpRows))
	}
	if !grpRows[0].isHeader || grpRows[0].header != "dep-ci-router · 1" {
		t.Fatalf("expected dep-ci-router group first, got %+v", grpRows[0])
	}
	if !grpRows[2].isHeader || grpRows[2].header != "seller-ai · 2" {
		t.Fatalf("expected seller-ai group second, got %+v", grpRows[2])
	}
}
