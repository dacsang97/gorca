package sidebar

import (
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
			cb := Callbacks{Palette: theme.Dark, OnCreateSpace: func(repoID, name, base string, git bool) {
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
			if tester.HasText("Base branch") || tester.HasText("Create a Git worktree instead") != (tt.kind == "git") {
				t.Fatalf("wrong initial options for %s: %v", tt.kind, tester.Texts())
			}
			_ = tester.Click("Create Space")
			if len(got) != 0 {
				t.Fatalf("blank form created a space: %+v", got)
			}
			click("Space name")
			tester.Type("  Review notes  ")
			if tt.git {
				click("Create a Git worktree instead")
				tester.Advance(theme.DurMid)
				tester.Frame()
				click("Base branch")
				tester.Type("  " + tt.base + "  ")
			}
			click("Create Space")
			if want := (creation{"project", "Review notes", tt.base, tt.git}); len(got) != 1 || got[0] != want || tester.HasText("New Space") {
				t.Fatalf("submit = %+v, want one %+v and a closed form (visible labels: %v)", got, want, tester.Texts())
			}
		})
	}
	t.Run("machine switch discards a draft", func(t *testing.T) {
		s := NewState()
		created := false
		cb := Callbacks{Palette: theme.Dark, OnCreateSpace: func(_, _, _ string, _ bool) { created = true }}
		s.OpenNewSpace(state.Project{ID: "old-project", Kind: "git"})
		tester := ui.NewTester(func(c *ui.Context) { renderNewSpaceDialog(c, s, cb) }, 540, 520)
		if err := tester.Click("Space name"); err != nil {
			t.Fatal(err)
		}
		tester.Type("Old machine draft")
		s.CloseNewSpace()
		tester.Frame()
		if tester.HasText("New Space") {
			t.Fatal("form remained visible after switching machines")
		}
		s.OpenNewSpace(state.Project{ID: "new-project", Kind: "folder"})
		tester.Frame()
		_ = tester.Click("Create Space")
		if created {
			t.Fatal("reopened form submitted the previous machine's draft")
		}
	})
}
