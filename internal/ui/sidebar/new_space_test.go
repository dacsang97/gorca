package sidebar

import (
	"errors"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/hostpicker"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestNewSpaceDialog(t *testing.T) {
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
			var got []NewSpace
			cb := Callbacks{Palette: theme.Dark, OnCreateSpace: func(ask NewSpace, finish func(error) bool) {
				finish(nil)
				got = append(got, ask)
			}}
			s.OpenNewSpace("host", state.Project{ID: "project", Kind: tt.kind})
			tester := newTester(t, func() { renderNewSpaceDialog(s, cb) }, 540, 640)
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
			if want := (NewSpace{MachineID: "host", RepoID: "project", Name: "Review notes", BaseBranch: tt.base, GitWorktree: tt.git}); len(got) != 1 || got[0] != want || tester.HasText("New workspace") {
				t.Fatalf("submit = %+v, want one %+v and a closed form (visible labels: %v)", got, want, tester.Texts())
			}
		})
	}
	t.Run("machine switch discards a draft", func(t *testing.T) {
		s := NewState()
		created := false
		cb := Callbacks{Palette: theme.Dark, OnCreateSpace: func(NewSpace, func(error) bool) { created = true }}
		s.OpenNewSpace("host", state.Project{ID: "old-project", Kind: "git"})
		tester := newTester(t, func() { renderNewSpaceDialog(s, cb) }, 540, 640)
		if err := tester.Click("Workspace name"); err != nil {
			t.Fatal(err)
		}
		tester.Type("Old machine draft")
		s.CloseNewSpace()
		tester.Frame()
		if tester.HasText("New workspace") {
			t.Fatal("form remained visible after switching machines")
		}
		s.OpenNewSpace("host", state.Project{ID: "new-project", Kind: "folder"})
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
	s.OpenNewSpace("host", project)
	s.newSpace.name.Set("Review")
	s.newSpace.mode.Set(1)
	s.SetBaseBranches("host", project.ID, []string{"release", "main"})
	var finish func(error) bool
	cb := Callbacks{Palette: theme.Dark, OnCreateSpace: func(_ NewSpace, done func(error) bool) { finish = done }}
	tester := newTester(t, func() { renderNewSpaceDialog(s, cb) }, 540, 720)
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
	if finish == nil || !s.newSpace.pending || !finish(errors.New("Branch is already checked out")) {
		t.Fatal("missing pending request")
	}
	tester.Frame()
	if !tester.HasText("Branch is already checked out") || s.newSpace.base.Peek() != "release" || s.newSpace.name.Peek() != "Review" {
		t.Fatalf("draft lost: %v", tester.Texts())
	}
	click("Create workspace")
	s.OpenNewSpace("host", project)
	if finish(nil) || !s.newSpace.open.Peek() {
		t.Fatal("late success closed a different form")
	}
}

func TestNewSpaceRunsOnAnotherMachine(t *testing.T) {
	s := NewState()
	local := state.Project{ID: "app", Name: "App", Path: "/Users/me/app", Kind: "git"}
	remote := state.Project{ID: "app-there", Name: "app", Path: "/root/app", Kind: "git"}
	notes := state.Project{ID: "notes", Name: "Notes", Path: "/Users/me/notes", Kind: "folder"}
	var created NewSpace
	var target, connected, located string
	var place func(string, state.Project)
	cb := Callbacks{
		Palette: theme.Dark,
		Machines: rx.Const([]MachineCatalog{
			{Name: "This Mac", Active: true, Projects: []state.Project{local, notes}, Spaces: []state.Worktree{{ID: "w", RepoID: "app", Active: true}}},
			{ID: "server", Name: "n8n", Status: "Connected", Projects: []state.Project{remote}},
		}),
		Hosts: rx.Const([]hostpicker.Host{
			{Name: "This Mac", Local: true, Ready: true},
			{MachineID: "server", SSHID: "ssh-1", Name: "n8n", Ready: true},
			{SSHID: "ssh-2", Name: "staging"},
		}),
		OnConnectHost:    func(h hostpicker.Host) { connected = h.SSHID },
		OnNewSpaceTarget: func(machine string, p state.Project) { target = machine + "/" + p.ID },
		OnCreateSpace:    func(ask NewSpace, _ func(error) bool) { created = ask },
		OnSetProjectLocation: func(machine, project string, placed func(string, state.Project)) {
			located, place = machine+"/"+project, placed
		},
	}
	tester := newTester(t, func() {
		v := newView(s, cb, false)
		ui.ButtonBase().Label("Start").Style(style.Width(60), style.Height(20)).OnClick(v.startNewSpace)
		RenderDialogs(s, cb)
	}, 620, 760)
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("%v %v", err, tester.Texts())
		}
		tester.Frame()
		tester.Frame()
	}
	click("Start")
	if !tester.HasText("/Users/me/app") {
		t.Fatalf("the form did not open on the project in use: %v", tester.Texts())
	}
	click("Run on: This Mac")
	click("Connect, staging")
	if connected != "ssh-2" || !tester.HasText("staging") {
		t.Fatalf("connecting %q closed the list: %v", connected, tester.Texts())
	}
	click("n8n")
	if target != "server/app-there" || !tester.HasText("/root/app") {
		t.Fatalf("the project of the same name was not found on the other machine: %q", target)
	}
	click("Workspace name")
	tester.Type("review")
	click("Create workspace")
	if created.MachineID != "server" || created.RepoID != "app-there" || created.Name != "review" {
		t.Fatalf("created %+v", created)
	}

	s.OpenNewSpace("", notes)
	tester.Frame()
	click("Run on: This Mac")
	click("Set project location, n8n")
	if located != "server/Notes" || place == nil {
		t.Fatalf("asked for the location of %q", located)
	}
	place("server", state.Project{ID: "notes-there", Name: "Notes", Path: "/root/notes", Kind: "folder"})
	tester.Frame()
	if target != "server/notes-there" || !tester.HasText("/root/notes") {
		t.Fatalf("the form did not move to the new location: %q %v", target, tester.Texts())
	}
	s.CloseNewSpace()
	target = ""
	place("server", remote)
	if target != "" {
		t.Fatal("a location set late moved a closed form")
	}
}

func TestPlaceProjectsTellsSameNamesApart(t *testing.T) {
	got := placeProjects([]MachineCatalog{
		{Status: "Offline", Projects: []state.Project{{ID: "a", Name: "Web", Path: "/a"}, {ID: "b", Name: "web", Path: "/b"}}},
		{ID: "m", Projects: []state.Project{{ID: "c", Name: "WEB", Path: "/c"}}},
	})
	if len(got) != 2 || len(got[0].places) != 2 || got[1].label != "web · /b" {
		t.Fatalf("placed %+v", got)
	}
	if at := got[0].best("elsewhere"); at.machineID != "m" {
		t.Fatalf("a connected machine comes before an offline one, got %+v", at)
	}
}

func TestNewSpaceLoadsChoicesOnceItsHostConnects(t *testing.T) {
	s := NewState()
	ready := ui.NewSignal(false)
	loads := 0
	cb := Callbacks{
		Palette: theme.Dark,
		Hosts: func() []hostpicker.Host {
			return []hostpicker.Host{{MachineID: "server", Name: "n8n", Ready: ready.Get()}}
		},
		OnNewSpaceTarget: func(string, state.Project) { loads++ },
	}
	s.OpenNewSpace("server", state.Project{ID: "p", Kind: "git"})
	tester := newTester(t, func() { renderNewSpaceDialog(s, cb) }, 540, 640)
	tester.Frame()
	if loads != 0 {
		t.Fatal("asked a machine that is not connected")
	}
	ready.Set(true)
	tester.Frame()
	if loads != 1 {
		t.Fatalf("loaded %d times once connected", loads)
	}
}
