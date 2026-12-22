package sidebar

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

// linkedSpace is a project whose only extra Space reaches the project's own
// folder through a symlink.
func linkedSpace(t *testing.T) (snap state.Snapshot, link, real string) {
	t.Helper()
	dir := t.TempDir()
	real, link = filepath.Join(dir, "app"), filepath.Join(dir, "linked")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	return state.Snapshot{
		Projects: []state.Project{{ID: "repo", Name: "App", Kind: "git", Path: real}},
		Worktrees: []state.Worktree{
			{ID: "main", RepoID: "repo", Name: "trunk", Path: real, IsMain: true},
			{ID: "linked", RepoID: "repo", Name: "Linked", Path: link},
		},
	}, link, real
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never came: " + what)
		}
	}
}

func TestPathsAreFollowedOffTheUIThread(t *testing.T) {
	snap, _, _ := linkedSpace(t)
	s := NewState()
	hold, calls := make(chan struct{}), atomic.Int32{}
	s.paths.follow = func(path string) (string, error) {
		calls.Add(1)
		<-hold
		return filepath.EvalSymlinks(path)
	}
	tester := newTester(t, func() {
		Render(s, nil, withSnap(snap, Callbacks{Palette: theme.Dark, OnRemoveWorktree: func(string, string) {}, OnRenameWorkspace: func(string, string, string) {}}))
	}, 320, 700)
	tester.Frame()
	if !tester.HasText("Linked") {
		t.Fatalf("a disk that does not answer held the list: %v", tester.Texts())
	}
	if err := tester.RightClick("Linked"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("Remove Worktree") {
		t.Fatal(tester.Texts())
	}
	close(hold)
	// The open menu takes the answer when it comes.
	eventually(t, "the menu naming what the disk tells", func() bool {
		tester.Frame()
		return tester.HasText("Remove Workspace") && tester.HasText("Rename Workspace…")
	})
	eventually(t, "the menu's own look at the disk", func() bool {
		s.paths.mu.Lock()
		defer s.paths.mu.Unlock()
		return !s.paths.busy
	})
	before := calls.Load()
	s.Rev.Touch()
	tester.Frame()
	if got := calls.Load(); got != before {
		t.Fatalf("a touch with the same paths looked at the disk %d times", got-before)
	}
}

// What Remove deletes is decided by the disk as it is when it is pressed, not
// by what the menu last knew.
func TestRemoveAsksTheDiskAsItIsNow(t *testing.T) {
	snap, link, _ := linkedSpace(t)
	s := NewState()
	hold := make(chan struct{})
	defer close(hold)
	s.paths.follow = func(path string) (string, error) {
		<-hold
		return path, nil
	}
	tester := newTester(t, func() {
		Render(s, nil, withSnap(snap, Callbacks{Palette: theme.Dark, OnRemoveWorktree: func(string, string) {}}))
	}, 320, 700)
	ask := func() removeKind {
		t.Helper()
		if err := tester.RightClick("Linked"); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if err := tester.Click("Remove Worktree"); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		kind := s.removeTarget.kind
		s.removeOpen.Set(false)
		tester.Advance(time.Second)
		tester.Frame()
		return kind
	}
	if got := ask(); got != removeWorkspace {
		t.Fatalf("a Space sharing the project's folder would be removed as %v", got)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(link, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ask(); got != removeWorktree {
		t.Fatalf("a Space with its own folder would be removed as %v", got)
	}
}

func TestPathsOfAnotherMachineAreNotLookedUpHere(t *testing.T) {
	snap, link, real := linkedSpace(t)
	s := NewState()
	s.paths.real = map[string]string{link: "/same", real: "/same"}
	if !s.samePath("")(link, real) || s.samePath("studio")(link, real) || s.samePathNow("studio")(link, real) || !s.samePathNow("")(link, real) {
		t.Fatal("a paired machine's paths were followed on this computer's disk")
	}
	if got := linkablePaths([]MachineCatalog{{ID: "studio", Projects: snap.Projects, Spaces: snap.Worktrees}}); len(got) != 0 {
		t.Fatalf("would look up %v", got)
	}
}
