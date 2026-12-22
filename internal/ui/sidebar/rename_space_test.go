package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestRenameCommitFollowsOrcaInlineRename(t *testing.T) {
	cases := []struct {
		current, next, want string
		ok                  bool
	}{
		{"feature-x", "  Feature A  ", "Feature A", true},
		{"feature-x", "feature-x", "", false},
		{"feature-x", "  feature-x ", "", false},
		{"feature-x", "   ", "", false},
	}
	for _, tc := range cases {
		got, ok := renameCommit(tc.current, tc.next)
		if got != tc.want || ok != tc.ok {
			t.Errorf("renameCommit(%q, %q) = %q, %v; want %q, %v", tc.current, tc.next, got, ok, tc.want, tc.ok)
		}
	}
}

// Every Space row, the main checkout included, can be renamed from its menu;
// the rename goes to the machine that holds it.
func TestSpaceMenuRenamesWorktreesAndWorkspaces(t *testing.T) {
	s := NewState()
	snap := state.Snapshot{Runtime: state.RuntimeStatus{Connected: true}}
	local := MachineCatalog{Name: "This computer", Active: true}
	studio := MachineCatalog{
		ID: "studio", Name: "Studio",
		Projects: []state.Project{{ID: "repo", Name: "Studio project", Path: "/srv/app", Kind: "git"}},
		Spaces: []state.Worktree{
			{ID: "main", RepoID: "repo", Name: "main", Path: "/srv/app", IsMain: true},
			{ID: "feature", RepoID: "repo", Name: "feature-x", Path: "/srv/app-feature"},
			{ID: "folder:notes", RepoID: "repo", Name: "Notes", Path: "/srv/app"},
		},
	}
	var renamed [][3]string
	cb := Callbacks{
		Palette:          theme.Dark,
		Machines:         rx.Const([]MachineCatalog{local, studio}),
		OnRemoveWorktree: func(string, string) {},
		OnRenameWorkspace: func(machineID, wtID, name string) {
			renamed = append(renamed, [3]string{machineID, wtID, name})
		},
	}
	tester := newTester(t, func() {
		Render(s, nil, withSnap(snap, cb))
	}, 320, 900)
	tester.Frame()

	rename := func(row, item, typed string) {
		t.Helper()
		if err := tester.RightClick(row); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if err := tester.Click(item); err != nil {
			t.Fatalf("%s has no %q: %v (%v)", row, item, err, tester.Texts())
		}
		tester.Frame()
		if !s.renameOpen.Peek() || s.renameName.Peek() != row {
			t.Fatalf("rename dialog for %s: open %v, name %q", row, s.renameOpen.Peek(), s.renameName.Peek())
		}
		s.renameName.Set(typed)
		tester.Frame()
		if err := tester.Click("Rename"); err != nil {
			t.Fatalf("rename dialog has no Rename button: %v", err)
		}
		tester.Frame()
	}

	rename("feature-x", "Rename Worktree…", "  Feature A  ")
	rename("Notes", "Rename Workspace…", "Meeting notes")
	rename("main", "Rename Worktree…", "Trunk")
	want := [][3]string{
		{"studio", "feature", "Feature A"},
		{"studio", "folder:notes", "Meeting notes"},
		{"studio", "main", "Trunk"},
	}
	if len(renamed) != len(want) {
		t.Fatalf("renamed %v, want %v", renamed, want)
	}
	for i := range want {
		if renamed[i] != want[i] {
			t.Fatalf("renamed %v, want %v", renamed, want)
		}
	}

	// An unchanged name renames nothing.
	if err := tester.RightClick("feature-x"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Rename Worktree…"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	_ = tester.Click("Rename")
	tester.Frame()
	if len(renamed) != len(want) {
		t.Fatalf("an unchanged name was sent: %v", renamed[len(want):])
	}
}

// A saved machine's header can be renamed from its menu; this computer cannot.
func TestMachineMenuRenamesSavedMachine(t *testing.T) {
	s := NewState()
	snap := state.Snapshot{Runtime: state.RuntimeStatus{Connected: true}}
	var gotID, gotLabel string
	cb := Callbacks{
		Palette: theme.Dark,
		Machines: rx.Const([]MachineCatalog{
			{Name: "This computer", SavedName: "This computer", Active: true},
			{ID: "studio", Name: "Build box", SavedName: "Studio", Host: "studio.ts.net:6768"},
		}),
		OnRenameMachine: func(id, label string) { gotID, gotLabel = id, label },
	}
	tester := newTester(t, func() {
		Render(s, nil, withSnap(snap, cb))
	}, 320, 900)
	tester.Frame()
	if err := tester.RightClick("This computer"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("Rename Machine…") {
		t.Fatal("this computer has no saved link to rename")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if err := tester.RightClick("Build box"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Rename Machine…"); err != nil {
		t.Fatalf("machine menu: %v (%v)", err, tester.Texts())
	}
	tester.Frame()
	r := s.machineRename
	if !r.Open.Peek() || r.ID != "studio" || r.Original != "Studio" || r.Custom != "Build box" || r.Detail != "studio.ts.net:6768 · Orca link" {
		t.Fatalf("dialog seeded with %+v", r)
	}
	if err := tester.Click("Use saved name"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if gotID != "studio" || gotLabel != "" {
		t.Fatalf("reset sent %q %q", gotID, gotLabel)
	}
}
