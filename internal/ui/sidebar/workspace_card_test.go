package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestWorkspaceLineagePinAndFilter(t *testing.T) {
	s := NewState()
	m := MachineCatalog{Projects: []state.Project{{ID: "p", Name: "App", Kind: "git"}}, Spaces: []state.Worktree{
		{ID: "child", ParentWorktreeID: "parent", Name: "API", RepoID: "p"},
		{ID: "main", Name: "main", RepoID: "p", IsPinned: true},
		{ID: "parent", Name: "Feature", RepoID: "p"},
		{ID: "nested", ParentWorktreeID: "child", Name: "Review", RepoID: "p"},
	}}
	rows, _, _ := s.workspaceRows(&m, "", s.filter())
	if len(rows) != 6 || rows[0].project.Name != "Pinned" || rows[1].worktree.ID != "main" || rows[3].children != 1 || rows[4].depth != 1 || rows[5].depth != 2 {
		t.Fatalf("unexpected tree %v", rowIDs(rows))
	}
	s.toggleProjectSection(m.key() + "/children:parent")
	if rows, _, _ := s.workspaceRows(&m, "", s.filter()); len(rows) != 4 {
		t.Fatal("lineage did not fold")
	}
	s.FilterQuery = "Review"
	rows, _, _ = s.workspaceRows(&m, "", s.filter())
	if len(rows) != 2 || rows[1].worktree.ID != "nested" || rows[1].depth != 0 {
		t.Fatal("matching child disappeared")
	}
	s.toggleProjectSection(m.key() + "/project:p")
	s.RevealCreatedWorkspace("", "p")
	if rows, _, _ := s.workspaceRows(&m, "", s.filter()); len(rows) != 4 {
		t.Fatal("new workspace remained hidden or changed another fold")
	}
}

func TestWorkspaceCardActions(t *testing.T) {
	s := NewState()
	m := MachineCatalog{ID: "host", Name: "Studio", Projects: []state.Project{{ID: "p", Name: "Console", Kind: "git", Path: "/console"}}, Spaces: []state.Worktree{
		{ID: "main", Name: "Console", Branch: "main", IsMain: true, RepoID: "p", Path: "/console"},
		{ID: "review", Name: "Review sidebar", Branch: "feat/sidebar", RepoID: "p", Active: true, WorkspaceStatus: "in-review", Path: "/review"},
		{ID: "old", Name: "Notes", Archived: true, RepoID: "p"},
	}}
	var got []any
	cb := Callbacks{Palette: theme.Dark, Machines: []MachineCatalog{m}, OnUpdateWorkspace: func(machine, id, field string, value any) { got = []any{machine, id, field, value} }}
	tester := ui.NewTester(func(c *ui.Context) { renderProjectsSection(c, s, state.Snapshot{}, cb, false) }, 308, 720)
	tester.Frame()
	if !tester.HasText("feat/sidebar · In review") {
		t.Fatalf("missing metadata %v", tester.Texts())
	}
	for _, tc := range []struct {
		row, action, id, field string
		value                  any
	}{
		{"Review sidebar", "Pin workspace", "review", "isPinned", true},
		{"Review sidebar", "Done", "review", "workspaceStatus", "completed"},
		{"Review sidebar", "Archive workspace", "review", "isArchived", true},
		{"Console", "Restore Notes", "old", "isArchived", false},
	} {
		got = nil
		if err := tester.RightClick(tc.row); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if err := tester.Click(tc.action); err != nil {
			t.Fatalf("%v %v", err, tester.Texts())
		}
		if len(got) != 4 || got[0] != "host" || got[1] != tc.id || got[2] != tc.field || got[3] != tc.value {
			t.Fatalf("%s %v", tc.action, got)
		}
		tester.Frame()
	}
}

func TestProjectHoverActionsKeepProjectExpanded(t *testing.T) {
	s := NewState()
	m := MachineCatalog{Name: "Local", Projects: []state.Project{{ID: "r", Name: "Console", Kind: "git"}}, Spaces: []state.Worktree{{ID: "main", Name: "main", RepoID: "r"}}}
	opened := ""
	cb := Callbacks{Palette: theme.Dark, Machines: []MachineCatalog{m}, OnOpenMachineProject: func(_ string, project state.Project) { opened = project.ID }}
	tester := ui.NewTester(func(c *ui.Context) { renderProjectsSection(c, s, state.Snapshot{}, cb, false) }, 290, 600)
	tester.Frame()
	box, ok := tester.Find("Console")
	if !ok {
		t.Fatal("missing project")
	}
	tester.Move(box.X+box.W/2, box.Y+box.H/2)
	tester.Frame()
	for _, label := range []string{"Project actions for Console", "New workspace…"} {
		if err := tester.Click(label); err != nil {
			t.Fatalf("%v %v", err, tester.Texts())
		}
		tester.Frame()
	}
	if opened != "r" || !tester.HasText("main") {
		t.Fatalf("wrong project or collapsed group %q %v", opened, tester.Texts())
	}
}
