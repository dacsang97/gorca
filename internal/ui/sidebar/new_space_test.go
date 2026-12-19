package sidebar

import (
	"errors"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestNewSpaceDialog(t *testing.T) {
	type creation struct {
		repoID, name, base string
		git                bool
	}
	for _, tt := range []struct {
		label string
		kind  string
		git   bool
		base  string
	}{
		{label: "folder", kind: "folder"},
		{label: "git defaults to shared folder", kind: "git"},
		{label: "git worktree opt in", kind: "git", git: true, base: "release"},
	} {
		t.Run(tt.label, func(t *testing.T) {
			s := NewState()
			var got []creation
			cb := Callbacks{Palette: theme.Dark, OnCreateSpace: func(repoID, name, base string, git bool, finish func(error) bool) {
				finish(nil)
				got = append(got, creation{repoID, name, base, git})
			}}
			s.OpenNewSpace(state.Project{ID: "project", Kind: tt.kind})
			tester := ui.NewTester(func(c *ui.Context) { renderNewSpaceDialog(c, s, cb) }, 540, 520)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			if tester.HasText("Base branch") || tester.HasText("Git worktree") != (tt.kind == "git") {
				t.Fatalf("wrong initial options for %s: %v", tt.kind, tester.Texts())
			}
			_ = tester.Click("Create workspace")
			if len(got) != 0 {
				t.Fatalf("blank form created a space: %+v", got)
			}
			click("Workspace name")
			tester.Type("  Review notes  ")
			if tt.git {
				click("Git worktree")
				tester.Advance(theme.DurMid)
				tester.Frame()
				click("Base branch")
				tester.Type("  " + tt.base + "  ")
			}
			click("Create workspace")
			if want := (creation{"project", "Review notes", tt.base, tt.git}); len(got) != 1 || got[0] != want || tester.HasText("New workspace") {
				t.Fatalf("submit = %+v, want one %+v and a closed form (visible labels: %v)", got, want, tester.Texts())
			}
		})
	}
	t.Run("machine switch discards a draft", func(t *testing.T) {
		s := NewState()
		created := false
		cb := Callbacks{Palette: theme.Dark, OnCreateSpace: func(_, _, _ string, _ bool, _ func(error) bool) { created = true }}
		s.OpenNewSpace(state.Project{ID: "old-project", Kind: "git"})
		tester := ui.NewTester(func(c *ui.Context) { renderNewSpaceDialog(c, s, cb) }, 540, 520)
		if err := tester.Click("Workspace name"); err != nil {
			t.Fatal(err)
		}
		tester.Type("Old machine draft")
		s.CloseNewSpace()
		tester.Frame()
		if tester.HasText("New workspace") {
			t.Fatal("form remained visible after switching machines")
		}
		s.OpenNewSpace(state.Project{ID: "new-project", Kind: "folder"})
		tester.Frame()
		_ = tester.Click("Create workspace")
		if created {
			t.Fatal("reopened form submitted the previous machine's draft")
		}
	})
}

func TestFailedCreationRetainsDraftAndDoesNotCloseNextForm(t *testing.T) {
	s := NewState()
	project := state.Project{ID: "project", Kind: "git", Name: "App"}
	s.OpenNewSpace(project)
	s.newSpaceName = "Review"
	s.newSpaceMode = 1
	s.SetBaseBranches(project.ID, []string{"release", "main"})
	var finish func(error) bool
	cb := Callbacks{Palette: theme.Dark, OnCreateSpace: func(_, _, _ string, _ bool, done func(error) bool) { finish = done }}
	tester := ui.NewTester(func(c *ui.Context) { renderNewSpaceDialog(c, s, cb) }, 540, 590)
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("%v %v", err, tester.Texts())
		}
		tester.Frame()
	}
	click("Choose base branch")
	click("release")
	click("Create workspace")
	if finish == nil || !s.createPending || !finish(errors.New("Branch is already checked out")) {
		t.Fatal("missing pending request")
	}
	tester.Frame()
	if !tester.HasText("Branch is already checked out") || s.newSpaceBase != "release" || s.newSpaceName != "Review" {
		t.Fatalf("draft lost: %v", tester.Texts())
	}
	click("Create workspace")
	s.OpenNewSpace(project)
	if finish(nil) || !s.newSpaceOpen {
		t.Fatal("late success closed a different form")
	}
}
