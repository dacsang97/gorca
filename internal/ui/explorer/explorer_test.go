package explorer

import (
	"errors"
	"reflect"
	"testing"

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
		}, nil)
	}
	load("wt-1", "", false)
	tester := ui.NewTester(func(c *ui.Context) {
		RenderTree(c, ts, TreeCallbacks{
			Palette: theme.Dark, OnLoadDir: load,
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

func TestExplorerCreateFolderFromToolbar(t *testing.T) {
	ts := NewTreeState()
	ts.ResetForWorktree("wt-1", "work", "/work")
	tester := ui.NewTester(func(c *ui.Context) {
		RenderTree(c, ts, TreeCallbacks{Palette: theme.Dark})
	}, 300, 600)
	tester.Frame()
	if err := tester.Click("New file or folder"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("New Folder"); err != nil {
		t.Fatal(err)
	}
	if !tester.HasText("New Folder") || !ts.NewItemModalOpen || !ts.NewItemIsDir {
		t.Fatal("New Folder did not open the folder creation dialog")
	}
}
