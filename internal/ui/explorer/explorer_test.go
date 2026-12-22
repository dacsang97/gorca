package explorer

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestExplorerExpandsRetriesAndRefreshesNestedFolders(t *testing.T) {
	ts := NewTreeState()
	ts.ResetForWorktree("wt-1", "main", `C:\work\gorca\`)
	var reads []string
	var opened string
	load := func(wt, dir string, reload bool) {
		ts.LoadDirectory(wt, dir, reload, func() ([]orcarpc.DirEntry, error) {
			reads = append(reads, dir)
			if dir == "" {
				return []orcarpc.DirEntry{{Name: "README.md"}, {Name: "cmd", IsDir: true}}, nil
			}
			if len(reads) == 2 {
				return nil, errors.New("permission denied")
			}
			return []orcarpc.DirEntry{{Name: "main.go"}}, nil
		}, ts.Rev.Touch)
	}
	load("wt-1", "", false)
	tester := ui.NewTester(func() {
		RenderTree(ts, TreeCallbacks{
			Palette: theme.Colors, OnLoadDir: load,
			OnOpenFile: func(_, path string) { opened = path },
		})
	}, 300, 600)
	tester.Frame()
	if !tester.HasText("gorca") || tester.HasText("main.go") {
		t.Fatalf("unexpected collapsed explorer: %v", tester.Texts())
	}
	for _, action := range []string{"cmd", "Retry cmd", "main.go", "Refresh files"} {
		if err := tester.Click(action); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		tester.Frame()
	}
	if opened != "cmd/main.go" || !tester.HasText("main.go") {
		t.Fatalf("opened %q, visible rows: %v", opened, tester.Texts())
	}
	if want := []string{"", "cmd", "cmd", "", "cmd"}; !reflect.DeepEqual(reads, want) {
		t.Fatalf("directory reads %q, want %q", reads, want)
	}
}

func TestExplorerRelistsOnWatchWithoutCollapsingFolders(t *testing.T) {
	ts := NewTreeState()
	ts.ResetForWorktree("wt", "work", `C:\work`)
	listings := map[string][]orcarpc.DirEntry{
		"":    {{Name: "cmd", IsDir: true}, {Name: "readme.md"}},
		"cmd": {{Name: "old.go"}},
	}
	var reads []string
	tester := ui.NewTester(func() {
		RenderTree(ts, TreeCallbacks{
			Palette: theme.Colors,
			OnLoadDir: func(wt, p string, reload bool) {
				ts.LoadDirectory(wt, p, reload, func() ([]orcarpc.DirEntry, error) {
					reads = append(reads, p)
					return listings[p], nil
				}, ts.Rev.Touch)
			},
		})
	}, 300, 600)
	tester.Frame()
	tester.Frame()
	if err := tester.Click("cmd"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("old.go") {
		t.Fatalf("expanded folder not shown: %v", tester.Texts())
	}
	reads = nil
	listings["cmd"] = []orcarpc.DirEntry{{Name: "renamed.go"}}
	ts.ApplyWatch(t.Context(), "wt", "", orcarpc.FileWatchEvent{Type: "changed", Events: []orcarpc.FileWatchChange{
		{Kind: "delete", Path: `c:\work\cmd\old.go`},
		{Kind: "create", Path: `c:\work\cmd\renamed.go`},
	}})
	ts.Rev.Touch()
	tester.Frame()
	tester.Frame()
	if !tester.HasText("renamed.go") || tester.HasText("old.go") {
		t.Fatalf("expanded folder still shows old listing: %v", tester.Texts())
	}
	if !reflect.DeepEqual(reads, []string{"cmd"}) {
		t.Fatalf("nested rename should not relist the root: %q", reads)
	}

	listings[""] = []orcarpc.DirEntry{{Name: "cmd", IsDir: true}, {Name: "while-away.md"}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ts.ApplyWatch(ctx, "wt", "", orcarpc.FileWatchEvent{Type: "ready"})
	ts.Rev.Touch()
	tester.Frame()
	if tester.HasText("while-away.md") {
		t.Fatal("a retired watch refreshed the current panel")
	}
	ts.ApplyWatch(t.Context(), "wt", "", orcarpc.FileWatchEvent{Type: "ready"})
	ts.Rev.Touch()
	tester.Frame()
	tester.Frame()
	if !tester.HasText("while-away.md") || !tester.HasText("renamed.go") || tester.HasText("readme.md") {
		t.Fatalf("catch-up lost the expanded folder or missed a change: %v", tester.Texts())
	}
}

func TestExplorerDiscardsStaleDirectoryReplies(t *testing.T) {
	for _, reset := range []bool{false, true} {
		name := "refresh supersedes a pending request"
		if reset {
			name = "switch away and back fences a pending request"
		}
		t.Run(name, func(t *testing.T) {
			ts := NewTreeState()
			ts.ResetForWorktree("wt", "work", "/work")
			started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				ts.LoadDirectory("wt", "", false, func() ([]orcarpc.DirEntry, error) {
					close(started)
					<-release
					return []orcarpc.DirEntry{{Name: "stale.go"}}, nil
				}, nil)
			}()
			<-started
			if reset {
				ts.ResetForWorktree("other", "other", "/other")
				ts.ResetForWorktree("wt", "work", "/work")
			}
			ts.LoadDirectory("wt", "", true, func() ([]orcarpc.DirEntry, error) {
				return []orcarpc.DirEntry{{Name: "current.go"}}, nil
			}, nil)
			close(release)
			<-done
			entries := ts.view().root.entries
			if len(entries) != 1 || entries[0].path != "current.go" {
				t.Fatalf("stale response overwrote current files: %+v", entries)
			}
		})
	}
}

func TestExplorerKeepsParentTreeWhenActiveChildChanges(t *testing.T) {
	ts := NewTreeState()
	if changed := ts.ConfigureWorkspaceScope(nil, "parent-main", "parent", "/work", "child-a"); !changed {
		t.Fatal("initial parent scope was not installed")
	}
	ts.LoadDirectory("parent-main", "", false, func() ([]orcarpc.DirEntry, error) {
		return []orcarpc.DirEntry{{Name: "child-a", IsDir: true}, {Name: "child-b", IsDir: true}}, nil
	}, nil)
	if changed := ts.ConfigureWorkspaceScope(nil, "parent-main", "parent", "/work", "child-b"); changed {
		t.Fatal("switching active child reset the parent explorer scope")
	}
	if ts.CurrentWorktreeID() != "parent-main" || ts.ActiveFolder() != "child-b" {
		t.Fatalf("scope = %q, active folder = %q", ts.CurrentWorktreeID(), ts.ActiveFolder())
	}
	if got := ts.view().root.entries; len(got) != 2 {
		t.Fatalf("parent directory cache was discarded: %+v", got)
	}
}

func TestExplorerFencesSameWorktreeAcrossClients(t *testing.T) {
	ts := NewTreeState()
	first, second := &orcarpc.Client{}, &orcarpc.Client{}
	ts.ConfigureWorkspaceScope(first, "same-id", "first host", "/first", "")
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ts.LoadDirectory("same-id", "", false, func() ([]orcarpc.DirEntry, error) {
			close(started)
			<-release
			return []orcarpc.DirEntry{{Name: "private.txt"}}, nil
		}, nil)
	}()
	<-started
	ts.ConfigureWorkspaceScope(second, "same-id", "second host", "/second", "")
	ts.LoadDirectory("same-id", "", false, func() ([]orcarpc.DirEntry, error) {
		return []orcarpc.DirEntry{{Name: "public.txt"}}, nil
	}, nil)
	close(release)
	<-done
	if got := ts.view().root.entries; len(got) != 1 || got[0].path != "public.txt" {
		t.Fatalf("old client populated the current host tree: %+v", got)
	}
}

func TestExplorerCreateFolderFromToolbar(t *testing.T) {
	ts := NewTreeState()
	ts.ResetForWorktree("wt-1", "work", "/work")
	tester := ui.NewTester(func() {
		RenderTree(ts, TreeCallbacks{Palette: theme.Colors})
	}, 300, 600)
	tester.Frame()
	if err := tester.Click("New file or folder"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if err := tester.Click("New Folder"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if !tester.HasText("New Folder") || !tester.HasText("Create") {
		t.Fatal("New Folder did not open the folder creation dialog")
	}
}

func TestExplorerFollowsMarksAndRevealsOnlyWhatChanged(t *testing.T) {
	ts := NewTreeState()
	ts.ConfigureWorkspaceScope(nil, "wt", "work", "/work", "")
	many := make([]orcarpc.DirEntry, 0, 60)
	for i := range 60 {
		many = append(many, orcarpc.DirEntry{Name: fmt.Sprintf("dir%02d", i), IsDir: true})
	}
	active := ui.NewSignal("")
	tt := ui.NewTester(func() {
		RenderTree(ts, TreeCallbacks{Palette: theme.Colors, ActiveFile: active.Get, OnLoadDir: func(wt, p string, reload bool) {
			ts.LoadDirectory(wt, p, reload, func() ([]orcarpc.DirEntry, error) {
				if p == "" {
					return many, nil
				}
				return []orcarpc.DirEntry{{Name: "main.go"}, {Name: "util.go"}}, nil
			}, ts.Rev.Touch)
		}})
	}, 300, 400)
	tt.Frame()
	if !tt.HasText("dir00") || tt.HasText("dir50") {
		t.Fatalf("root not listed, or all of it made: %v", tt.Texts())
	}
	made := tt.Stats().Made
	ts.Rev.Touch()
	tt.Frame()
	if now := tt.Stats().Made; now != made {
		t.Fatalf("an unrelated change made %d elements", now-made)
	}
	ts.RevealDirectory("wt", "dir50")
	ts.Rev.Touch()
	tt.Frame()
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText("dir50") || !tt.HasText("main.go") {
		t.Fatalf("the folder was not opened and scrolled to: %v", tt.Texts())
	}
	made = tt.Stats().Made
	ts.SetGitStatus("wt", []orcarpc.GitStatusEntry{{Path: "dir50/main.go", Status: "modified"}})
	ts.Rev.Touch()
	active.Set("dir50/main.go")
	tt.Frame()
	if now := tt.Stats().Made; !tt.HasText("M") || now-made > 2 {
		t.Fatalf("one badge made %d elements: %v", now-made, tt.Texts())
	}
	if u, o, st := tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects(); len(u)+len(o)+len(st) > 0 {
		t.Errorf("untracked=%v owned=%v static=%v", u, o, st)
	}
	ts.ConfigureWorkspaceScope(nil, "other", "other", "/other", "")
	ts.Rev.Touch()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("dir00") || tt.HasText("main.go") {
		t.Fatalf("another workspace kept the folders expanded: %v", tt.Texts())
	}
}
