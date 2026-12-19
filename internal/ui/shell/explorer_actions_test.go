package shell

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func TestExplorerMutationProtectsOpenFileAndAncestor(t *testing.T) {
	a := &App{Layout: splittree.NewDefaultLayout()}
	a.Layout.OpenOrFocusTab(splittree.Tab{
		Kind: splittree.TabEditor, WorktreeID: "wt", FilePath: "src/nested/main.go",
	}, nil)
	for _, target := range []string{"src", "src/nested", "src/nested/main.go"} {
		if !a.hasOpenFileUnder("wt", target) {
			t.Errorf("mutation of %q would orphan the open buffer", target)
		}
	}
	for _, target := range []string{"src/nest", "src/nested/main.go.bak", "src/other"} {
		if a.hasOpenFileUnder("wt", target) {
			t.Errorf("unrelated path %q was blocked", target)
		}
	}
	if a.hasOpenFileUnder("other", "src") {
		t.Error("a different workspace was blocked")
	}
}

func TestExplorerMutationTimeoutAllowsLargeRecursiveDeletes(t *testing.T) {
	delTimeout := explorerMutationTimeout(true)
	renTimeout := explorerMutationTimeout(false)
	if delTimeout < 2*time.Minute {
		t.Fatalf("delete timeout = %v, want >= 2m for large remote directory deletes", delTimeout)
	}
	if renTimeout <= 0 || renTimeout >= delTimeout {
		t.Fatalf("rename timeout = %v, want positive and shorter than delete timeout %v", renTimeout, delTimeout)
	}
}

func TestParentExplorerMutationProtectsChildWorkspaceEditor(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{Kind: state.EventProjectsReplaced, Projects: []state.Project{
		{ID: "parent", Path: "/work", Kind: "folder", HostKind: "local"},
		{ID: "child", Path: "/work/apps/child", Kind: "git", HostKind: "local", ProjectGroupID: "parent"},
	}})
	store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: []state.Worktree{
		{ID: "wt-parent", RepoID: "parent", Path: "/work", IsMain: true, HostKind: "local"},
		{ID: "wt-child", RepoID: "child", Path: "/work/apps/child", IsMain: true, HostKind: "local"},
	}})
	store.Drain()
	app := &App{Store: store, Layout: splittree.NewDefaultLayout()}
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabEditor, WorktreeID: "wt-child", FilePath: "src/main.go"}, nil)
	if !app.hasOpenFileUnder("wt-parent", "apps/child") {
		t.Fatal("deleting the child folder would orphan an open child-workspace editor")
	}
	if app.hasOpenFileUnder("wt-parent", "apps/other") {
		t.Fatal("unrelated parent folder was blocked by a child-workspace editor")
	}
}
