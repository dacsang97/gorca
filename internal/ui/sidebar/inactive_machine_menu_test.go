package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// The project and space menus work on every machine's rows, and act on the
// machine that holds the row, not on the one whose workspace is open.
func TestContextMenusActOnTheRowsMachineWhicheverIsActive(t *testing.T) {
	s := NewState()
	split := float32(420)
	snap := state.Snapshot{Runtime: state.RuntimeStatus{Connected: true}}
	local := MachineCatalog{Name: "This computer", Active: true}
	studio := MachineCatalog{
		ID: "studio", Name: "Studio",
		Projects: []state.Project{{ID: "repo", Name: "Studio project", Path: "/srv/app", Kind: "git"}},
		Spaces: []state.Worktree{
			{ID: "main", RepoID: "repo", Name: "main", Path: "/srv/app", IsMain: true},
			{ID: "feature", RepoID: "repo", Name: "feature-x", Path: "/srv/app-feature"},
		},
	}
	var colored, removedProject, removedSpace [2]string
	var cb Callbacks
	confirmRemove := func(s *State) {
		// The dialog's OK runs the pending removal with the callbacks.
		t := s.removeTarget
		switch t.kind {
		case removeProject:
			cb.OnRemoveProject(t.machine, t.id)
		case removeWorktree, removeWorkspace:
			cb.OnRemoveWorktree(t.machine, t.id)
		}
		s.removeTarget, s.removeOpen = removeTarget{}, false
	}
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, s, snap, &split, false, cb)
	}, 320, 900)
	cb = Callbacks{
		Palette:  theme.Dark,
		Machines: []MachineCatalog{local, studio},
		OnSetProjectColor: func(machineID, repoID, _ string) {
			colored = [2]string{machineID, repoID}
		},
		OnRemoveProject: func(machineID, repoID string) {
			removedProject = [2]string{machineID, repoID}
		},
		OnRemoveWorktree: func(machineID, wtID string) {
			removedSpace = [2]string{machineID, wtID}
		},
	}
	tester.Frame()

	if err := tester.RightClick("Studio project"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Remove Project"); err != nil {
		t.Fatalf("an inactive machine's project has no menu: %v (%v)", err, tester.Texts())
	}
	if got := s.removeTarget; got.kind != removeProject || got.machine != "studio" || got.id != "repo" {
		t.Fatalf("Remove Project asks about %+v", got)
	}
	confirmRemove(s)
	if removedProject != [2]string{"studio", "repo"} {
		t.Fatalf("Remove Project targeted %v", removedProject)
	}

	tester.Frame()
	if err := tester.RightClick("Studio project"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Cobalt"); err != nil {
		t.Fatalf("color menu missing on an inactive machine: %v", err)
	}
	if colored != [2]string{"studio", "repo"} {
		t.Fatalf("project color targeted %v", colored)
	}

	if err := tester.RightClick("feature-x"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Remove Worktree"); err != nil {
		t.Fatalf("an inactive machine's space has no menu: %v", err)
	}
	confirmRemove(s)
	if removedSpace != [2]string{"studio", "feature"} {
		t.Fatalf("Remove Worktree targeted %v", removedSpace)
	}
}
