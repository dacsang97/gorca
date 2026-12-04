package explorer

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestExplorerOutlineGenerationAndRender(t *testing.T) {
	ts := NewTreeState()
	ts.WorktreeID = "wt-1"
	gen0 := ts.Outline.Generation

	ts.SetEntries("", []orcarpc.DirEntry{
		{Name: "cmd", Path: "cmd", IsDir: true},
		{Name: "go.mod", Path: "go.mod", IsDir: false},
	})
	if ts.Outline.Generation <= gen0 {
		t.Fatalf("expected Generation bump on SetEntries")
	}
	ts.SetGitStatus([]orcarpc.GitStatusEntry{{Path: "go.mod", Status: "M", Area: "unstaged"}})

	tester := ui.NewTester(func(c *ui.Context) {
		RenderTree(c, ts, TreeCallbacks{Palette: theme.Dark})
	}, 300, 600)
	tester.Frame()
}

func TestExplorerCreateFolderFromToolbar(t *testing.T) {
	ts := NewTreeState()
	ts.WorktreeID = "wt-1"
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
