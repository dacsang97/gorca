package shell

import (
	"context"
	"path"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/explorer"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func (a *App) createExplorerPath(cl *orcarpc.Client, wtID, rel string, dir bool) {
	if cl == nil || a.Client() != cl {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	label := "Create file"
	if dir {
		label = "Create folder"
		err = cl.FilesCreateDir(ctx, wtID, rel)
	} else {
		err = cl.FilesCreateFile(ctx, wtID, rel, "")
	}
	if err != nil {
		a.PostToast(label + " failed: " + err.Error())
		return
	}
	if a.Client() != cl || a.Explorer.CurrentWorktreeID() != wtID {
		return
	}
	a.loadExplorerDir(wtID, path.Dir(rel), true)
	if !dir && a.Client() == cl && a.Explorer.CurrentWorktreeID() == wtID && !a.hasOpenFileUnder(wtID, rel) {
		a.openFileAsync(wtID, rel, 0, 0)
	}
}

const (
	explorerMutateTimeout = 15 * time.Second
	explorerDeleteTimeout = 3 * time.Minute
)

func explorerMutationTimeout(isDelete bool) time.Duration {
	if isDelete {
		return explorerDeleteTimeout
	}
	return explorerMutateTimeout
}

func (a *App) mutateExplorerPath(cl *orcarpc.Client, wtID, oldPath, newPath string) {
	if cl == nil || a.Client() != cl {
		return
	}
	// The host session still owns open documents at their original paths.
	// Do not orphan a buffer (including unsaved edits) with an on-disk move.
	if a.hasOpenFileUnder(wtID, oldPath) {
		a.PostToast("Close any editor or diff for this item before renaming or deleting it.")
		return
	}
	isDelete := newPath == ""
	ctx, cancel := context.WithTimeout(context.Background(), explorerMutationTimeout(isDelete))
	defer cancel()
	var err error
	label := "Delete"
	if isDelete {
		err = cl.FilesDelete(ctx, wtID, oldPath)
	} else {
		label = "Rename"
		err = cl.FilesRenameNoClobber(ctx, wtID, oldPath, newPath)
	}
	if err != nil {
		a.PostToast(label + " failed: " + err.Error())
		return
	}
	if a.Client() == cl {
		if newPath != oldPath {
			a.Explorer.ForgetPath(wtID, oldPath)
		}
		a.loadExplorerDir(wtID, path.Dir(oldPath), true)
	}
}

func (a *App) hasOpenFileUnder(wtID, rel string) bool {
	var targetAbsolute string
	var snap state.Snapshot
	if a.Store != nil {
		snap = a.Store.Snapshot()
		if wt, ok := explorerWorktree(snap, wtID); ok {
			targetAbsolute = explorer.WorkspacePath(wt.Path, rel)
		}
	}
	a.Layout.Lock()
	defer a.Layout.Unlock()
	for _, pane := range a.Layout.AllWorkspacePanes() {
		for _, tab := range pane.Tabs {
			if tab.Kind != splittree.TabEditor && tab.Kind != splittree.TabDiff {
				continue
			}
			if tab.WorktreeID == wtID && (tab.FilePath == rel || strings.HasPrefix(tab.FilePath, rel+"/")) {
				return true
			}
			if targetAbsolute == "" {
				continue
			}
			fileAbsolute := tab.FilePath
			if !isOutsideWorkspacePath(fileAbsolute) {
				if tabWT, ok := explorerWorktree(snap, tab.WorktreeID); ok && tabWT.Path != "" {
					fileAbsolute = explorer.WorkspacePath(tabWT.Path, fileAbsolute)
				} else {
					continue
				}
			}
			if _, inside := relativeWorkspaceFolder(targetAbsolute, fileAbsolute); inside {
				return true
			}
		}
	}
	return false
}
