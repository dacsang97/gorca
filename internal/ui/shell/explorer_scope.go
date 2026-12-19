package shell

import (
	"io/fs"
	"path"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/explorer"
)

func (a *App) explorerScopeFor(snap state.Snapshot) (state.Worktree, string) {
	active, ok := explorerWorktree(snap, snap.ActiveWorktreeID)
	if !ok || a.Explorer == nil || a.Explorer.ActiveWorkspaceScope() {
		return active, ""
	}

	activeProject, ok := explorerProject(snap, active.RepoID)
	if !ok || activeProject.ProjectGroupID == "" || !sameProjectWorktreeHost(activeProject, active) {
		return active, ""
	}
	parent, ok := outerExplorerProject(snap, activeProject)
	if !ok || parent.ID == activeProject.ID {
		return active, ""
	}
	root, ok := explorerMainWorktree(snap, parent, active)
	if !ok {
		return active, ""
	}
	childPath := activeProject.Path
	if childPath == "" {
		childPath = active.Path
	}
	folder, contained := relativeWorkspaceFolder(root.Path, childPath)
	if !contained {
		return active, ""
	}
	return root, folder
}

func (a *App) syncExplorerWorkspaceScope(snap state.Snapshot) {
	if a.Explorer == nil {
		return
	}
	wt, activeFolder := a.explorerScopeFor(snap)
	cl := a.Client()
	label, rootPath, wtID := wt.Name, wt.Path, wt.ID
	if a.Explorer.ConfigureWorkspaceScope(cl, wtID, label, rootPath, activeFolder) && wtID != "" {
		// ConfigureWorkspaceScope also lets an in-flight old scope finish only
		// in its old revision; this load starts the current root listing once.
		if cl != nil {
			go a.loadExplorerDir(wtID, "", false)
		}
	}
}

func (a *App) toggleExplorerWorkspaceScope(snap state.Snapshot) {
	if a.Explorer == nil || !a.explorerCanToggleScope(snap) {
		return
	}
	a.Explorer.SetActiveWorkspaceScope(!a.Explorer.ActiveWorkspaceScope())
	a.syncExplorerWorkspaceScope(snap)
	if a.Search != nil {
		a.Search.ResetResults()
	}
	a.InvalidateViews()
}

func (a *App) explorerCanToggleScope(snap state.Snapshot) bool {
	active, ok := explorerWorktree(snap, snap.ActiveWorktreeID)
	if !ok {
		return false
	}
	project, ok := explorerProject(snap, active.RepoID)
	if !ok || project.ProjectGroupID == "" {
		return false
	}
	parent, ok := outerExplorerProject(snap, project)
	if !ok || parent.ID == project.ID {
		return false
	}
	_, ok = explorerMainWorktree(snap, parent, active)
	if !ok {
		return false
	}
	if !a.Explorer.ActiveWorkspaceScope() {
		root, found := explorerMainWorktree(snap, parent, active)
		if !found {
			return false
		}
		projectPath := project.Path
		if projectPath == "" {
			projectPath = active.Path
		}
		_, contained := relativeWorkspaceFolder(root.Path, projectPath)
		return contained
	}
	return true
}

func (a *App) explorerCanAddAsWorkspace(snap state.Snapshot, wtID, relPath string) bool {
	if a.Explorer == nil || a.Explorer.ActiveWorkspaceScope() || wtID == "" || relPath == "" || relPath == "." ||
		!fs.ValidPath(relPath) || !explorer.IsUnambiguousRPCPath(relPath) {
		return false
	}
	scope, _ := a.explorerScopeFor(snap)
	if scope.ID != wtID || !a.explorerScopeIsParent(snap, scope) {
		return false
	}
	parent, ok := explorerProject(snap, scope.RepoID)
	if !ok || parent.Kind != "folder" || parent.Path == "" {
		return false
	}
	absolute := explorer.WorkspacePath(scope.Path, relPath)
	if _, contained := relativeWorkspaceFolder(parent.Path, absolute); !contained {
		return false
	}
	for _, project := range snap.Projects {
		if project.Path != "" && workspacePathEqual(project.Path, absolute) {
			if project.ProjectGroupID == "" && project.ID != parent.ID && sameProjectHost(parent, project) {
				// A detached standalone checkout is already registered, but can
				// be reattached to this folder workspace from its file tree.
				continue
			}
			return false
		}
	}
	return true
}

func (a *App) addExplorerWorkspaceFromTree(snap state.Snapshot, wtID, relPath string) {
	if !a.explorerCanAddAsWorkspace(snap, wtID, relPath) {
		return
	}
	cl := a.Client()
	if cl == nil {
		return
	}
	wt, ok := explorerWorktree(snap, wtID)
	if !ok || a.Client() != cl || a.Explorer.CurrentWorktreeID() != wtID {
		return
	}
	parent, ok := explorerProject(snap, wt.RepoID)
	if !ok {
		return
	}
	a.addExplorerWorkspace(parent, explorer.WorkspacePath(wt.Path, relPath))
}

func (a *App) explorerScopeIsParent(snap state.Snapshot, scope state.Worktree) bool {
	if a.Explorer.ActiveWorkspaceScope() {
		return false
	}
	project, ok := explorerProject(snap, scope.RepoID)
	return ok && project.Kind == "folder"
}

func outerExplorerProject(snap state.Snapshot, project state.Project) (state.Project, bool) {
	seen := map[string]bool{project.ID: true}
	for project.ProjectGroupID != "" {
		parent, ok := explorerProject(snap, project.ProjectGroupID)
		if !ok || seen[parent.ID] || !sameProjectHost(project, parent) {
			return state.Project{}, false
		}
		seen[parent.ID] = true
		project = parent
	}
	return project, true
}

func explorerProject(snap state.Snapshot, id string) (state.Project, bool) {
	for _, project := range snap.Projects {
		if project.ID == id {
			return project, true
		}
	}
	return state.Project{}, false
}

func explorerWorktree(snap state.Snapshot, id string) (state.Worktree, bool) {
	if id == "" {
		return state.Worktree{}, false
	}
	if wt, ok := snap.WorktreeByID[id]; ok {
		return wt, true
	}
	for _, wt := range snap.Worktrees {
		if wt.ID == id {
			return wt, true
		}
	}
	return state.Worktree{}, false
}

func explorerMainWorktree(snap state.Snapshot, parent state.Project, active state.Worktree) (state.Worktree, bool) {
	var found state.Worktree
	for _, wt := range snap.Worktrees {
		if wt.RepoID != parent.ID || !wt.IsMain || wt.Archived || !sameProjectWorktreeHost(parent, wt) || !sameWorktreeHost(active, wt) {
			continue
		}
		if parent.Path != "" && workspacePathEqual(parent.Path, wt.Path) {
			return wt, true
		}
		if found.ID == "" {
			found = wt
		}
	}
	return found, found.ID != ""
}

func sameProjectHost(a, b state.Project) bool {
	return sameHostFields(a.HostKind, a.HostLabel, b.HostKind, b.HostLabel)
}

func sameWorktreeHost(a, b state.Worktree) bool {
	return sameHostFields(a.HostKind, a.HostLabel, b.HostKind, b.HostLabel)
}

func sameProjectWorktreeHost(project state.Project, wt state.Worktree) bool {
	return sameHostFields(project.HostKind, project.HostLabel, wt.HostKind, wt.HostLabel)
}

func sameHostFields(kindA, labelA, kindB, labelB string) bool {
	return (kindA == "" || kindB == "" || kindA == kindB) && (labelA == "" || labelB == "" || strings.EqualFold(labelA, labelB))
}

func relativeWorkspaceFolder(root, target string) (string, bool) {
	if root == "" || target == "" {
		return "", false
	}
	rootPath := path.Clean(strings.ReplaceAll(root, `\`, "/"))
	targetPath := path.Clean(strings.ReplaceAll(target, `\`, "/"))
	if rootPath == "." || targetPath == "." {
		return "", false
	}
	windows := workspace.IsWindowsPathLike(root)
	rootSlashedLower := strings.ToLower(strings.ReplaceAll(root, `\`, "/"))
	if strings.HasPrefix(rootSlashedLower, "//wsl.localhost/") || strings.HasPrefix(rootSlashedLower, "//wsl$/") {
		// WSL UNC aliases point at a case-sensitive Linux filesystem.
		windows = false
	}
	equal := func(a, b string) bool {
		if windows {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	if equal(rootPath, targetPath) {
		return "", true
	}
	prefix := strings.TrimRight(rootPath, "/") + "/"
	if len(targetPath) <= len(prefix) || !equal(targetPath[:len(prefix)], prefix) {
		return "", false
	}
	rel := strings.TrimLeft(targetPath[len(prefix):], "/")
	if rel == "" || rel == "." || !fs.ValidPath(rel) {
		return "", false
	}
	return rel, true
}

func workspacePathEqual(a, b string) bool {
	rel, contained := relativeWorkspaceFolder(a, b)
	return contained && rel == ""
}

func (a *App) openExplorerScopeFile(client *orcarpc.Client, wtID, relPath string, line, col int) {
	if client == nil || a.Client() != client || a.Explorer == nil || a.Explorer.CurrentWorktreeID() != wtID ||
		relPath == "." || !fs.ValidPath(relPath) || !explorer.IsUnambiguousRPCPath(relPath) {
		return
	}
	a.openFileAsyncOn(client, wtID, relPath, line, col)
}

func (a *App) ensureExplorerSearchScope(cl *orcarpc.Client, wtID string) bool {
	return cl != nil && a.Client() == cl && a.searchClient == cl && a.searchWorktreeID == wtID && a.Explorer != nil && a.Explorer.CurrentWorktreeID() == wtID
}
