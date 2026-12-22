package sidebar

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestProjectMenuAnchorStaysPutWhenPointerEntersPopup(t *testing.T) {
	for _, tc := range []struct{ kind, trigger, item, action string }{
		{"git", "Project actions for Console", "Rename Project…", "rename"},
		{"folder", "Project actions for Console", "Manage Workspaces…", "manage"},
		{"folder", "Add to Console", "Add Existing Workspace…", "add"},
	} {
		t.Run(tc.kind+"/"+tc.action, func(t *testing.T) {
			s := NewState()
			m := MachineCatalog{Name: "Local", Projects: []state.Project{{ID: "r", Name: "Console", Kind: tc.kind}}, Spaces: []state.Worktree{{ID: "main", RepoID: "r", Name: "main", IsMain: true}}}
			action := ""
			cb := Callbacks{Palette: theme.Dark, Machines: rx.Const([]MachineCatalog{m}), OnOpenMachineProject: func(string, state.Project) {}, OnProjectAction: func(_ string, _ state.Project, op string) { action = op }}
			tester := newTester(t, func() { renderProjectsSection(s, state.Snapshot{}, cb) }, 560, 680)
			tester.Frame()
			row, ok := tester.Find("Console")
			if !ok {
				t.Fatal("missing project")
			}
			tester.MoveTo(center(row))
			tester.Frame()
			before, ok := tester.Find(tc.trigger)
			if !ok {
				t.Fatal("missing trigger")
			}
			if err := tester.Click(tc.trigger); err != nil {
				t.Fatal(err)
			}
			tester.Advance(time.Second) // the menu grows as it opens
			tester.Frame()
			item, ok := tester.Find(tc.item)
			if !ok {
				t.Fatalf("missing popup %v", tester.Texts())
			}
			tester.MoveTo(center(item))
			tester.Frame()
			tester.Frame()
			if after, ok := tester.Find(tc.trigger); !ok || before != after {
				t.Fatalf("trigger moved from %+v to %+v", before, after)
			}
			if after, ok := tester.Find(tc.item); !ok || item != after {
				t.Fatalf("menu moved from %+v to %+v", item, after)
			}
			tester.ClickAt(center(item))
			tester.Frame()
			if action != tc.action {
				t.Fatalf("expected %q, got %q", tc.action, action)
			}
		})
	}
}
