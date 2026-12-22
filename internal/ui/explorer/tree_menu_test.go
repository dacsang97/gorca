package explorer

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestExplorerPathContextMenu(t *testing.T) {
	ts := NewTreeState()
	ts.ResetForWorktree("wt", "work", `C:\work`)
	load := func(wt, dir string, reload bool) {
		ts.LoadDirectory(wt, dir, reload, func() ([]orcarpc.DirEntry, error) {
			if dir == "" {
				return []orcarpc.DirEntry{{Name: "src", IsDir: true}}, nil
			}
			return []orcarpc.DirEntry{{Name: "main.go"}}, nil
		}, ts.Rev.Touch)
	}
	load("wt", "", false)
	var createdFile, createdDir, deleted, renamed, revealed string
	local := true
	tt := ui.NewTester(func() {
		RenderTree(ts, TreeCallbacks{
			Palette: theme.Colors, OnLoadDir: load, CanReveal: func() bool { return local },
			OnCreateFile: func(wt, rel string) { createdFile = wt + ":" + rel },
			OnCreateDir:  func(wt, rel string) { createdDir = wt + ":" + rel },
			OnDeletePath: func(wt, rel string) { deleted = wt + ":" + rel },
			OnRenamePath: func(wt, old, next string) { renamed = wt + ":" + old + " -> " + next },
			OnRevealPath: func(abs string) { revealed = abs },
		})
	}, 520, 600)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	choose := func(target, item string) {
		t.Helper()
		must(tt.RightClick(target))
		must(tt.ChooseMenuItem(item))
		tt.Frame()
	}
	tt.Frame()
	must(tt.Click("src"))
	tt.Frame()
	choose("main.go", "Copy Relative Path")
	if got := tt.Clipboard(); got != "src/main.go" {
		t.Fatalf("relative path = %q", got)
	}
	choose("main.go", "Copy Path")
	if got := tt.Clipboard(); got != `C:\work\src\main.go` {
		t.Fatalf("absolute path = %q", got)
	}
	choose("src", revealLabel())
	if revealed != `C:\work\src` {
		t.Fatalf("reveal path = %q", revealed)
	}

	choose("main.go", "New File")
	tt.Type("../outside")
	tt.Key(0, ui.KeyEnter)
	if createdFile != "" {
		t.Fatalf("accepted invalid file path %q", createdFile)
	}
	must(tt.Click("Cancel"))
	choose("main.go", "New File")
	tt.Type("helper.go")
	must(tt.Click("Create"))
	if createdFile != "wt:src/helper.go" {
		t.Fatalf("create file = %q", createdFile)
	}
	choose("src", "New Folder")
	tt.Type("nested")
	must(tt.Click("Create"))
	if createdDir != "wt:src/nested" {
		t.Fatalf("create folder = %q", createdDir)
	}
	choose("work", "New Folder")
	tt.Type("root-folder")
	must(tt.Click("Create"))
	if createdDir != "wt:root-folder" {
		t.Fatalf("create at root = %q", createdDir)
	}

	choose("main.go", "Rename")
	tt.Key(0, ui.KeyEnd)
	tt.Type(".bak")
	must(tt.Click("Rename"))
	if renamed != "wt:src/main.go -> src/main.go.bak" {
		t.Fatalf("rename = %q", renamed)
	}
	choose("src", "Delete")
	must(tt.Click("Cancel"))
	if deleted != "" {
		t.Fatalf("cancelled deletion removed %q", deleted)
	}
	choose("src", "Delete")
	must(tt.Click("Delete"))
	if deleted != "wt:src" {
		t.Fatalf("delete = %q", deleted)
	}

	local, revealed = false, ""
	tt.Frame()
	must(tt.RightClick("main.go"))
	_ = tt.ChooseMenuItem(revealLabel())
	if revealed != "" {
		t.Fatalf("remote path was revealed locally: %q", revealed)
	}
}

func TestExplorerCanAddFolderAsWorkspace(t *testing.T) {
	ts := NewTreeState()
	ts.ResetForWorktree("wt", "parent", "/workspace")
	ts.LoadDirectory("wt", "", false, func() ([]orcarpc.DirEntry, error) {
		return []orcarpc.DirEntry{{Name: "standalone", IsDir: true}}, nil
	}, nil)
	added := ""
	tester := ui.NewTester(func() {
		RenderTree(ts, TreeCallbacks{
			Palette:           theme.Colors,
			CanAddAsWorkspace: func(wt, rel string) bool { return wt == "wt" && rel == "standalone" },
			OnAddAsWorkspace:  func(wt, rel string) { added = wt + ":" + rel },
		})
	}, 420, 500)
	tester.Frame()
	if err := tester.RightClick("standalone"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("Add as Workspace"); err != nil {
		t.Fatal(err)
	}
	if added != "wt:standalone" {
		t.Fatalf("workspace action target = %q", added)
	}
}
