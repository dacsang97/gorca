package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/explorer"
)

func TestParentExplorerScopeForGroupedChildWorkspaces(t *testing.T) {
	app := &App{Explorer: explorer.NewTreeState()}
	snap := groupedExplorerSnapshot([]state.Project{
		{ID: "parent", Name: "Parent", Path: "/workspace", Kind: "folder", HostKind: "local"},
		{ID: "child-a", Name: "Child A", Path: "/workspace/apps/a", Kind: "git", HostKind: "local", ProjectGroupID: "parent"},
		{ID: "child-b", Name: "Child B", Path: "/workspace/apps/b", Kind: "git", HostKind: "local", ProjectGroupID: "parent"},
	}, "wt-child-a", []state.Worktree{
		{ID: "wt-parent", RepoID: "parent", Path: "/workspace", Name: "Parent", IsMain: true, HostKind: "local"},
		{ID: "wt-child-a", RepoID: "child-a", Path: "/workspace/apps/a", Name: "Child A", IsMain: true, HostKind: "local"},
		{ID: "wt-child-b", RepoID: "child-b", Path: "/workspace/apps/b", Name: "Child B", IsMain: true, HostKind: "local"},
	})
	got, folder := app.explorerScopeFor(snap)
	if got.ID != "wt-parent" || folder != "apps/a" {
		t.Fatalf("scope = (%q, %q), want parent root and apps/a", got.ID, folder)
	}
	if !app.explorerCanToggleScope(snap) {
		t.Fatal("grouped child should be able to toggle to its checkout")
	}

	snap.ActiveWorktreeID = "wt-child-b"
	got, folder = app.explorerScopeFor(snap)
	if got.ID != "wt-parent" || folder != "apps/b" {
		t.Fatalf("switching child changed parent scope: (%q, %q)", got.ID, folder)
	}

	app.Explorer.SetActiveWorkspaceScope(true)
	got, folder = app.explorerScopeFor(snap)
	if got.ID != "wt-child-b" || folder != "" {
		t.Fatalf("active checkout scope = (%q, %q)", got.ID, folder)
	}
	if !app.explorerCanToggleScope(snap) {
		t.Fatal("active checkout should be able to toggle back to its parent")
	}
}

func TestParentExplorerScopeSupportsWindowsPathsAndOrdinaryScopes(t *testing.T) {
	app := &App{Explorer: explorer.NewTreeState()}
	snap := groupedExplorerSnapshot([]state.Project{
		{ID: "parent", Name: "Parent", Path: `C:\Workspace`, Kind: "folder", HostKind: "local"},
		{ID: "child", Name: "Child", Path: `c:\workspace\apps\child`, Kind: "git", HostKind: "local", ProjectGroupID: "parent"},
	}, "wt-child", []state.Worktree{
		{ID: "wt-parent", RepoID: "parent", Path: `C:\Workspace`, Name: "Parent", IsMain: true, HostKind: "local"},
		{ID: "wt-child", RepoID: "child", Path: `C:\Workspace\apps\child`, Name: "Child", IsMain: true, HostKind: "local"},
	})
	got, folder := app.explorerScopeFor(snap)
	if got.ID != "wt-parent" || folder != "apps/child" {
		t.Fatalf("Windows parent scope = (%q, %q)", got.ID, folder)
	}

	snap.Projects = []state.Project{{ID: "plain", Name: "Plain", Path: "/plain", Kind: "git", HostKind: "local"}}
	snap.ActiveWorktreeID = "wt-plain"
	snap.Worktrees = []state.Worktree{{ID: "wt-plain", RepoID: "plain", Path: "/plain", Name: "Plain", IsMain: true, HostKind: "local"}}
	snap.WorktreeByID = map[string]state.Worktree{"wt-plain": snap.Worktrees[0]}
	got, folder = app.explorerScopeFor(snap)
	if got.ID != "wt-plain" || folder != "" {
		t.Fatalf("ordinary scope = (%q, %q)", got.ID, folder)
	}
}

func TestParentExplorerScopeRejectsCrossHostGrouping(t *testing.T) {
	app := &App{Explorer: explorer.NewTreeState()}
	snap := groupedExplorerSnapshot([]state.Project{
		{ID: "parent", Name: "Parent", Path: "/workspace", Kind: "folder", HostKind: "ssh", HostLabel: "alpha"},
		{ID: "child", Name: "Child", Path: "/workspace/child", Kind: "git", HostKind: "ssh", HostLabel: "beta", ProjectGroupID: "parent"},
	}, "wt-child", []state.Worktree{
		{ID: "wt-parent", RepoID: "parent", Path: "/workspace", Name: "Parent", IsMain: true, HostKind: "ssh", HostLabel: "alpha"},
		{ID: "wt-child", RepoID: "child", Path: "/workspace/child", Name: "Child", IsMain: true, HostKind: "ssh", HostLabel: "beta"},
	})
	got, _ := app.explorerScopeFor(snap)
	if got.ID != "wt-child" {
		t.Fatalf("cross-host group exposed parent files: %q", got.ID)
	}
	if app.explorerCanToggleScope(snap) {
		t.Fatal("cross-host group exposed a parent scope toggle")
	}
}

func TestParentExplorerScopeKeepsWSLPathCaseSensitive(t *testing.T) {
	root := `//wsl.localhost/Ubuntu/home/user/project`
	if _, ok := relativeWorkspaceFolder(root, `//wsl.localhost/Ubuntu/home/user/project/src`); !ok {
		t.Fatal("same-case WSL child path should be contained")
	}
	if _, ok := relativeWorkspaceFolder(root, `//wsl.localhost/Ubuntu/home/user/Project/src`); ok {
		t.Fatal("case-different WSL path should not be contained")
	}
}

func TestAddAsWorkspaceRequiresUnregisteredContainedFolder(t *testing.T) {
	app := &App{Explorer: explorer.NewTreeState()}
	projects := []state.Project{
		{ID: "parent", Name: "Parent", Path: "/workspace", Kind: "folder", HostKind: "local"},
		{ID: "child", Name: "Child", Path: "/workspace/child", Kind: "git", HostKind: "local", ProjectGroupID: "parent"},
	}
	snap := groupedExplorerSnapshot(projects, "wt-child", []state.Worktree{
		{ID: "wt-parent", RepoID: "parent", Path: "/workspace", Name: "Parent", IsMain: true, HostKind: "local"},
		{ID: "wt-child", RepoID: "child", Path: "/workspace/child", Name: "Child", IsMain: true, HostKind: "local"},
	})
	if !app.explorerCanAddAsWorkspace(snap, "wt-parent", "detached") {
		t.Fatal("unregistered contained directory was not eligible")
	}
	if app.explorerCanAddAsWorkspace(snap, "wt-parent", "../outside") {
		t.Fatal("parent traversal was eligible")
	}
	snap.Projects = append(snap.Projects, state.Project{ID: "registered", Path: "/workspace/already-added", Kind: "git", HostKind: "local", ProjectGroupID: "parent"})
	if app.explorerCanAddAsWorkspace(snap, "wt-parent", "already-added") {
		t.Fatal("registered directory was eligible")
	}
	snap.Projects = snap.Projects[:len(snap.Projects)-1]
	snap.Projects = append(snap.Projects, state.Project{ID: "detached", Path: "/workspace/already-added", Kind: "git", HostKind: "local"})
	if !app.explorerCanAddAsWorkspace(snap, "wt-parent", "already-added") {
		t.Fatal("detached standalone project could not be reattached")
	}
}

func groupedExplorerSnapshot(projects []state.Project, activeID string, worktrees []state.Worktree) state.Snapshot {
	byID := make(map[string]state.Worktree, len(worktrees))
	for _, wt := range worktrees {
		byID[wt.ID] = wt
	}
	return state.Snapshot{ActiveWorktreeID: activeID, Projects: projects, Worktrees: worktrees, WorktreeByID: byID}
}
