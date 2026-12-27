package shell

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/explorer"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderRightActivity(p theme.Palette) {
	changes := rx.Derive(func() int {
		git := a.gitPanelData()
		if git.WorktreeID != a.activeWorktree() || git.Status == nil {
			return 0
		}
		return len(git.Status.Entries)
	}, &a.rev)
	for i, item := range rightActivities {
		tab := RightPanelTab(i)
		active := func() bool { a.rev.Track(); return a.RightTab == tab }
		props := uikit.ActionIconProps{
			BoxSize:   theme.ControlSM,
			GlyphSize: 15,
			Title:     item.control,
			Tooltip:   item.label,
			Active:    active,
		}
		if tab == RightTabGit {
			props.Dot = func() s.Color {
				if changes.Get() > 0 {
					return p.Accent
				}
				return s.Color{}
			}
		}
		button := ui.ButtonBase().Key(item.control).Selected(active).FocusRing(true).FocusRingOffset(-2)
		uikit.StyleActionIcon(button, item.glyph, p, props)
		button.Style(s.When(active, s.Background(p.BgTabActive)))
		if tab == RightTabGit {
			button.Tooltip(func() string {
				if count := changes.Get(); count > 0 {
					return fmt.Sprintf("Changes (%d)", count)
				}
				return item.label
			})
		}
		button.OnClick(func() { a.selectRightPanel(tab, a.activeWorktree()) })
	}
}

func (a *App) renderRightSidebar(p theme.Palette) {
	bar := ui.Current().TitleBar()
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Background(p.BgBase)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(theme.HeaderH), s.NoShrink(true), s.Gap(theme.Space1), s.Align(s.Center),
			s.Dynamic(func() s.Attr { return s.Padding(0, theme.Space2+bar.Get().Right, 0, theme.Space2) })).DragWindow().Children(func() {
			a.renderRightActivity(p)
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			a.renderRightSidebarToggle(p)
		})
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Background(p.BgBase), s.Overflow(s.Clip)).Children(func() { a.renderRightPanel(p) })
	})
}

func (a *App) renderRightSidebarToggle(p theme.Palette) {
	uikit.ActionIcon(icons.SidebarRight, p, uikit.ActionIconProps{
		BoxSize: theme.ControlSM, GlyphSize: 16, Title: "Toggle right sidebar",
	}).Key("toggle-right-sidebar").
		Tooltip(func() string {
			if a.rev.Track(); a.Layout.RightPanelVisible {
				return "Hide right sidebar"
			}
			return "Show right sidebar"
		}).
		OnClick(func() { a.setRightPanelVisible(!a.Layout.RightPanelVisible, a.activeWorktree()) })
}

func (a *App) selectRightPanel(tab RightPanelTab, worktreeID string) {
	if a.Layout.RightPanelVisible && a.RightTab == tab {
		return
	}
	a.RightTab = tab
	if a.Layout.RightPanelVisible {
		if tab == RightTabGit {
			go a.refreshGitStatus(worktreeID)
		}
		a.touch()
		return
	}
	a.setRightPanelVisible(true, worktreeID)
}

func (a *App) setRightPanelVisible(visible bool, worktreeID string) {
	a.Layout.RightPanelVisible = visible
	if visible && a.RightTab == RightTabGit {
		go a.refreshGitStatus(worktreeID)
	}
	a.layoutChanged()
}

// explorerWorktreeID is the workspace the files panel shows: the open one, or the project folder around it.
func (a *App) explorerWorktreeID() string {
	scope, _ := a.explorerScopeFor(a.snapshot())
	return scope.ID
}

func (a *App) renderRightPanel(p theme.Palette) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgBase)).Children(func() {
		ui.DynamicOn(func() RightPanelTab { a.rev.Track(); return a.RightTab }, func(tab RightPanelTab) {
			switch tab {
			case RightTabFiles:
				a.renderFilesPanel(p)
			case RightTabGit:
				a.renderGitPanel(p)
			case RightTabSearch:
				explorer.RenderContentSearchPanel(a.Search, a.searchCallbacks(p))
			}
		})
	})
}

// searchCallbacks serve both searches of the workspace, by file name and by content.
func (a *App) searchCallbacks(p theme.Palette) explorer.SearchCallbacks {
	worktreeID := rx.Derive(a.explorerWorktreeID)
	return explorer.SearchCallbacks{
		Palette:         p,
		WorktreeID:      worktreeID.Get,
		CanToggleScope:  rx.Derive(func() bool { return a.explorerCanToggleScope(a.snapshot()) }).Get,
		ScopeIsActive:   func() bool { a.rev.Track(); return a.Explorer.ActiveWorkspaceScope() },
		OnToggleScope:   func() { a.toggleExplorerWorkspaceScope(a.Store.Snapshot()) },
		OnSearchPaths:   a.searchPathsAsync,
		OnSearchContent: a.searchContentAsync,
		OnOpenFileAtLine: func(relPath string, line, col int) {
			a.openSearchResult(worktreeID.Peek(), relPath, line, col)
		},
	}
}

func (a *App) renderFilesPanel(p theme.Palette) {
	type target struct {
		client     *orcarpc.Client
		worktreeID string
	}
	var watch explorerWatch
	ui.OnCleanup(func() { watch.stop() })
	ui.Watch(func() target { return target{a.trackedClient(), a.explorerWorktreeID()} }, func(t, _ target) {
		watch.sync(a, t.client, t.worktreeID)
	})
	explorer.RenderTree(a.Explorer, explorer.TreeCallbacks{
		Palette: p,
		CanReveal: rx.Derive(func() bool {
			cl, snap := a.trackedClient(), a.snapshot()
			scope, _ := a.explorerScopeFor(snap)
			wt, _ := explorerWorktree(snap, scope.ID)
			return cl != nil && cl.Local != nil && wt.HostKind == "local"
		}).Get,
		OnRevealPath:   mygo.Shell.ShowItemInFolder,
		OnBrowseFolder: a.triggerBrowseProjectFolder,
		ActiveFile: rx.Derive(func() string {
			snap := a.snapshot()
			scope, _ := a.explorerScopeFor(snap)
			return a.explorerActiveFile(snap, scope.ID)
		}).Get,
		ActiveFolder: rx.Derive(func() string {
			_, folder := a.explorerScopeFor(a.snapshot())
			return folder
		}).Get,
		CanToggleScope: rx.Derive(func() bool { return a.explorerCanToggleScope(a.snapshot()) }).Get,
		OnToggleScope:  func() { a.toggleExplorerWorkspaceScope(a.Store.Snapshot()) },
		CanAddAsWorkspace: func(wtID, relPath string) bool {
			return a.explorerCanAddAsWorkspace(a.Store.Snapshot(), wtID, relPath)
		},
		OnAddAsWorkspace: func(wtID, relPath string) {
			a.addExplorerWorkspaceFromTree(a.Store.Snapshot(), wtID, relPath)
		},
		OnLoadDir:    func(wtID, dirPath string, reload bool) { go a.loadExplorerDir(wtID, dirPath, reload) },
		OnOpenFile:   func(wtID, relPath string) { a.openExplorerScopeFile(a.Client(), wtID, relPath, 0, 0) },
		OnCreateFile: func(wtID, relPath string) { go a.createExplorerPath(a.Client(), wtID, relPath, false) },
		OnCreateDir:  func(wtID, relPath string) { go a.createExplorerPath(a.Client(), wtID, relPath, true) },
		CanRename: func() bool {
			cl := a.trackedClient()
			return cl != nil && (cl.Local != nil || slices.Contains(cl.Capabilities, orcarpc.FilesRenameNoClobberCapability))
		},
		OnRenamePath: func(wtID, oldPath, newPath string) { go a.mutateExplorerPath(a.Client(), wtID, oldPath, newPath) },
		OnDeletePath: func(wtID, relPath string) { go a.mutateExplorerPath(a.Client(), wtID, relPath, "") },
	})
}

// trackedClient is Client for what follows the App.
func (a *App) trackedClient() *orcarpc.Client {
	a.rev.Track()
	return a.Client()
}

func (a *App) renderGitPanel(p theme.Palette) {
	gitpane.RenderPanel(a.GitPanel, func() gitpane.PanelData {
		git, active := a.gitPanelData(), a.snapshot().ActiveWorktreeID
		if git.WorktreeID != active {
			return gitpane.PanelData{WorktreeID: active}
		}
		return git
	}, gitpane.PanelCallbacks{
		Palette:   p,
		OnRefresh: func(wtID string) { go a.refreshGitStatus(wtID) },
		OnOpenDiff: func(wtID, relPath string, staged bool) {
			go a.openDiffTab(wtID, relPath, staged)
		},
		OnStage:   func(wtID, fp string) { go a.gitStage(wtID, fp) },
		OnUnstage: func(wtID, fp string) { go a.gitUnstage(wtID, fp) },
		OnDiscard: func(wtID, fp string) { go a.gitDiscard(wtID, fp) },
		OnCommit:  func(wtID, msg string) { go a.gitCommit(wtID, msg) },
		OnGenerateCommit: func(wtID string) {
			go func() {
				if cl := a.Client(); cl != nil {
					msg, err := cl.GitGenerateCommitMessage(context.Background(), wtID)
					if err != nil {
						a.PostToast("Generate commit message failed: " + err.Error())
						return
					}
					if msg != "" {
						a.postUI(func() { a.GitPanel.CommitMsg.Set(msg) })
					}
				}
			}()
		},
		OnPush: func(wtID string) {
			go func() {
				if cl := a.Client(); cl != nil {
					if err := cl.GitPush(context.Background(), wtID); err != nil {
						a.PostToast("Push failed: " + err.Error())
					} else {
						a.PostToast("Pushed successfully")
						a.refreshGitStatus(wtID)
					}
				}
			}()
		},
		OnPull: func(wtID string) {
			go func() {
				if cl := a.Client(); cl != nil {
					conflict, err := cl.GitPull(context.Background(), wtID)
					if err != nil {
						a.PostToast("Pull failed: " + err.Error())
						return
					}
					if conflict {
						a.PostToast("Pulled, but local edits conflicted and are saved in the stash")
					} else {
						a.PostToast("Pulled successfully")
					}
					a.refreshGitStatus(wtID)
				}
			}()
		},
		OnSwitchBranch: func(wtID, br string) {
			go func() {
				if cl := a.Client(); cl != nil {
					if err := cl.GitSwitchBranch(context.Background(), wtID, br); err != nil {
						a.PostToast("Switch branch failed: " + err.Error())
						return
					}
					a.PostToast("Switched to " + br)
					a.refreshGitStatus(wtID)
					a.RefreshInitialData(context.Background())
				}
			}()
		},
		OnCreateBranch: func(wtID, br string) {
			go func() {
				if cl := a.Client(); cl != nil {
					if err := cl.GitCreateBranch(context.Background(), wtID, br); err != nil {
						a.PostToast("Create branch failed: " + err.Error())
						return
					}
					a.PostToast("Created & switched to " + br)
					a.refreshGitStatus(wtID)
					a.RefreshInitialData(context.Background())
				}
			}()
		},
	})
}

type explorerWatch struct {
	client     *orcarpc.Client
	worktreeID string
	cancel     context.CancelFunc
}

func (w *explorerWatch) stop() {
	if w.cancel != nil {
		w.cancel()
	}
	*w = explorerWatch{}
}

func (w *explorerWatch) sync(a *App, client *orcarpc.Client, worktreeID string) {
	if w.client == client && w.worktreeID == worktreeID {
		return
	}
	w.stop()
	if client == nil || worktreeID == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	*w = explorerWatch{client: client, worktreeID: worktreeID, cancel: cancel}
	go func() {
		var root string
		client.FilesWatch(ctx, worktreeID, func(event orcarpc.FileWatchEvent) {
			if a.Client() != client || a.Explorer.CurrentWorktreeID() != worktreeID {
				return
			}
			if event.Type == "ready" {
				root = event.WorktreePath
			}
			if a.Client() == client && a.Explorer.ApplyWatch(ctx, worktreeID, root, event) {
				a.InvalidateViews()
			}
		})
	}()
}

func (a *App) loadExplorerDir(wtID, dirPath string, reload bool) {
	a.loadTreeDir(a.Explorer, wtID, dirPath, reload)
}

func (a *App) loadTreeDir(tree *explorer.TreeState, wtID, dirPath string, reload bool) {
	a.loadTreeDirFor(a.Client(), tree, wtID, dirPath, reload)
}

func (a *App) loadTreeDirFor(cl *orcarpc.Client, tree *explorer.TreeState, wtID, dirPath string, reload bool) {
	if cl == nil || wtID == "" || tree == nil || tree.CurrentWorktreeID() != wtID {
		return
	}
	isPrimary := cl == a.Client()
	tree.LoadDirectory(wtID, dirPath, reload, func() ([]orcarpc.DirEntry, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		entries, err := cl.FilesReadDir(ctx, wtID, dirPath)
		if (isPrimary && a.Client() != cl) || tree.CurrentWorktreeID() != wtID {
			return nil, context.Canceled
		}
		return entries, err
	}, a.InvalidateViews)
}

func (a *App) explorerActiveFile(snap state.Snapshot, scopeWorktreeID string) string {
	if a.Layout == nil {
		return ""
	}
	a.Layout.Lock()
	defer a.Layout.Unlock()
	paneID := a.Layout.FocusedPaneID
	if a.Layout.ZoomedPaneID != "" {
		paneID = a.Layout.ZoomedPaneID
	}
	pane := a.Layout.FindPane(paneID)
	if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
		return ""
	}
	tab := pane.Tabs[pane.ActiveTab]
	if tab.Kind != splittree.TabEditor {
		return ""
	}
	if tab.WorktreeID == scopeWorktreeID {
		return tab.FilePath
	}
	if tab.WorktreeID != snap.ActiveWorktreeID {
		return ""
	}
	if tab.FilePath == "." || isOutsideWorkspacePath(tab.FilePath) || !fs.ValidPath(tab.FilePath) || !explorer.IsUnambiguousRPCPath(tab.FilePath) {
		return ""
	}
	root, rootOK := explorerWorktree(snap, scopeWorktreeID)
	active, activeOK := explorerWorktree(snap, tab.WorktreeID)
	if !rootOK || !activeOK {
		return ""
	}
	folder, contained := relativeWorkspaceFolder(root.Path, active.Path)
	if !contained {
		return ""
	}
	return path.Join(folder, tab.FilePath)
}

func (a *App) loadEditorDoc(cl *orcarpc.Client, wtID, file string) *editorpane.DocState {
	if isOutsideWorkspacePath(file) {
		return a.loadRestoredOutsideDoc(cl, wtID, file)
	}
	return a.loadWorkspaceDoc(cl, wtID, file)
}

// A tab in a host snapshot is already open. Loading its contents must not
// reopen it on the host or focus its pane after the user has moved on.
func (a *App) hydrateEditorTab(tab splittree.Tab) {
	wtID, file := tab.WorktreeID, tab.FilePath
	if wtID == "" || file == "" {
		return
	}
	key := wtID + ":" + file
	a.mu.Lock()
	cl := a.client
	if _, exists := a.Docs[key]; exists || a.docLoads[key] != nil || cl == nil {
		a.mu.Unlock()
		return
	}
	if a.docLoads == nil {
		a.docLoads = make(map[string]*editorDocLoad)
	}
	load := &editorDocLoad{}
	a.docLoads[key] = load
	a.mu.Unlock()
	go func() {
		doc := a.loadEditorDoc(cl, wtID, file)
		a.mu.Lock()
		if a.docLoads[key] != load || a.client != cl {
			a.mu.Unlock()
			return
		}
		delete(a.docLoads, key)
		a.Docs[key] = doc
		a.mu.Unlock()
		a.InvalidateViews()
	}()
}

func (a *App) openFileAsync(wtID, relPath string, line, col int) {
	a.openFileAsyncOn(a.Client(), wtID, relPath, line, col)
}

func (a *App) openFileAsyncOn(cl *orcarpc.Client, wtID, relPath string, line, col int) {
	go func() {
		if cl == nil || a.Client() != cl || wtID == "" || relPath == "" {
			return
		}
		a.showFileTab(cl, a.loadEditorDoc(cl, wtID, relPath), line, col)
	}()
}

// showFileTab opens or focuses the tab of a file of the active machine. It calls the host, so not
// on the UI thread.
func (a *App) showFileTab(cl *orcarpc.Client, doc *editorpane.DocState, line, col int) {
	wtID, relPath := doc.WorktreeID, doc.FilePath
	if a.Client() != cl {
		return
	}
	if line > 0 || col > 0 {
		doc.GoTo(line, col)
	}
	a.mu.Lock()
	a.Docs[wtID+":"+relPath] = doc
	a.mu.Unlock()
	tab := splittree.Tab{
		Kind:       splittree.TabEditor,
		Title:      path.Base(relPath),
		WorktreeID: wtID,
		FilePath:   relPath,
	}
	// As in Orca, the opened file belongs to the host's session; otherwise the
	// next host snapshot would rebuild the tabs without it.
	if !isOutsideWorkspacePath(relPath) {
		if hostTab, err := cl.SessionTabsOpenFile(context.Background(), wtID, relPath); err == nil && hostTab != nil && hostTab.ID != "" {
			tab.ID, tab.RemoteTabID = "orca-"+hostTab.ID, hostTab.ID
		}
	}
	if a.Client() != cl {
		return
	}
	a.Layout.OpenOrFocusTab(tab, func(t splittree.Tab) bool {
		return t.Kind == splittree.TabEditor && t.WorktreeID == wtID && t.FilePath == relPath
	})
	a.InvalidateViews()
}

func (a *App) saveEditorDoc(doc *editorpane.DocState, force bool) {
	if doc == nil || doc.State.Buffer == nil || doc.ReadOnly {
		return
	}
	cl := a.Client()
	a.mu.RLock()
	machineID, ok := a.editorMachines[doc]
	a.mu.RUnlock()
	if ok {
		var err error
		cl, err = a.botClientFor(context.Background(), machineID)
		if err != nil {
			a.PostToast("Save failed: " + err.Error())
			return
		}
	}
	if cl == nil {
		return
	}
	expSig := doc.ExpectedHash
	if force {
		expSig = ""
	}
	res, err := cl.FilesWriteIfUnchanged(context.Background(), doc.WorktreeID, doc.FilePath, doc.FileText(), expSig, 0)
	if err != nil {
		a.PostToast("Save failed: " + err.Error())
		return
	}
	if res.Conflict {
		a.postUI(func() {
			doc.ConflictOpen = true
			doc.Rev.Touch()
		})
		return
	}
	a.postUI(func() {
		doc.MarkSaved(res.Signature, 0)
		doc.Rev.Touch()
	})
	a.PostToast("Saved " + path.Base(doc.FilePath))
	a.refreshGitStatus(doc.WorktreeID)
}

func (a *App) saveRawContent(wtID, relPath, content string) {
	cl := a.Client()
	if cl == nil {
		return
	}
	if _, err := cl.FilesWriteIfUnchanged(context.Background(), wtID, relPath, content, "", 0); err != nil {
		a.PostToast("Save diff edit failed: " + err.Error())
		return
	}
	a.PostToast("Saved " + path.Base(relPath))
	a.refreshGitStatus(wtID)
}

func (a *App) searchScopeCurrent(cl *orcarpc.Client, wtID string) bool {
	return a.ensureExplorerSearchScope(cl, wtID)
}

func (a *App) openSearchResult(wtID, relPath string, line, col int) {
	cl := a.searchClient
	if a.searchScopeCurrent(cl, wtID) {
		a.openExplorerScopeFile(cl, wtID, relPath, line, col)
	}
}

func (a *App) searchPathsAsync(request explorer.SearchRequest) {
	cl := a.searchClient
	if cl == nil {
		a.Search.CompletePaths(request, nil, fmt.Errorf("Connect to a machine to search workspace files"))
		return
	}
	if !a.searchScopeCurrent(cl, request.WorktreeID) {
		return
	}
	go func() {
		paths, err := cl.FilesSearchPaths(context.Background(), request.WorktreeID, request.Query, 32)
		mygo.RunOnMain(func() {
			if a.searchScopeCurrent(cl, request.WorktreeID) && a.Search.CompletePaths(request, paths, err) {
				a.InvalidateViews()
			}
		})
	}()
}

func (a *App) searchContentAsync(request explorer.SearchRequest) {
	cl := a.searchClient
	if cl == nil {
		a.Search.CompleteContent(request, nil, fmt.Errorf("Connect to a machine to search workspace files"))
		return
	}
	if !a.searchScopeCurrent(cl, request.WorktreeID) {
		return
	}
	go func() {
		matches, err := cl.FilesSearch(context.Background(), request.WorktreeID, request.Query, 100)
		mygo.RunOnMain(func() {
			if a.searchScopeCurrent(cl, request.WorktreeID) && a.Search.CompleteContent(request, matches, err) {
				a.InvalidateViews()
			}
		})
	}()
}

func (a *App) gitPanelData() gitpane.PanelData {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.gitData
}

func (a *App) setGitWorktree(wtID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gitData.WorktreeID != wtID {
		a.resetGitDataLocked(wtID)
	}
}

// a.mu protects Git data and makes cancelling old requests atomic with switching scope.
func (a *App) resetGitDataLocked(wtID string) {
	if a.gitStatusCancel != nil {
		a.gitStatusCancel()
		a.gitStatusCancel = nil
	}
	a.gitData = gitpane.PanelData{WorktreeID: wtID}
	if wtID != "" && a.client == nil {
		a.gitData.StatusError = "Not connected to the active machine."
	}
}

func (a *App) refreshGitStatus(wtID string) {
	a.mu.Lock()
	cl := a.client
	if cl == nil || wtID == "" || wtID != a.gitData.WorktreeID {
		a.mu.Unlock()
		return
	}
	if a.gitStatusCancel != nil {
		a.gitStatusCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.gitStatusCancel = cancel
	// Keep existing file actions stable during refresh, but don't show a clean
	// assertion while waiting for a new result.
	showLoading := a.gitData.StatusError != "" || (a.gitData.Status != nil && len(a.gitData.Status.Entries) == 0)
	if showLoading {
		a.gitData.Status, a.gitData.StatusError = nil, ""
	}
	a.mu.Unlock()
	if showLoading {
		a.InvalidateViews()
	}

	st, err := cl.GitStatus(ctx, wtID)
	var statusError string
	switch {
	case err != nil:
		statusError = err.Error()
	case st != nil && st.ReadError != "":
		statusError = st.ReadError
	case st == nil || st.Entries == nil:
		statusError = "No Git status was returned."
	}

	var branches []string
	var branchesErr error
	if statusError == "" && ctx.Err() == nil {
		branches, branchesErr = cl.GitLocalBranches(ctx, wtID)
	}
	a.mu.Lock()
	if ctx.Err() != nil {
		a.mu.Unlock()
		return
	}
	a.gitStatusCancel = nil
	if statusError != "" {
		a.gitData.Status, a.gitData.Branches = nil, nil
		a.Explorer.SetGitStatus(wtID, nil)
	} else {
		a.gitData.Status = st
		if branchesErr == nil {
			a.gitData.Branches = branches
		}
		a.Explorer.SetGitStatus(wtID, st.Entries)
	}
	a.gitData.StatusError = statusError
	a.mu.Unlock()
	a.InvalidateViews()
}

func (a *App) openDiffTab(wtID, relPath string, staged bool) {
	cl := a.Client()
	if cl == nil {
		return
	}
	res, err := cl.GitDiff(context.Background(), wtID, relPath, staged)
	if err != nil {
		a.PostToast("Diff failed: " + err.Error())
		return
	}
	hostKind := "local"
	if wt, ok := a.Store.Snapshot().WorktreeByID[wtID]; ok && wt.HostKind != "" {
		hostKind = wt.HostKind
	}
	key := fmt.Sprintf("%s:%s:%v", wtID, relPath, staged)
	a.postUI(func() {
		if a.Client() != cl {
			return
		}
		a.Diffs[key] = gitpane.NewDiffReviewState(wtID, hostKind, relPath, staged, res, a.Comments[wtID])
		a.Layout.OpenOrFocusTab(splittree.Tab{
			Kind:       splittree.TabDiff,
			Title:      "± " + path.Base(relPath),
			WorktreeID: wtID,
			FilePath:   relPath,
			DiffStaged: staged,
		}, func(t splittree.Tab) bool {
			return t.Kind == splittree.TabDiff && t.WorktreeID == wtID && t.FilePath == relPath && t.DiffStaged == staged
		})
		a.layoutChanged()
	})
}

func (a *App) gitStage(wtID, fp string) {
	if cl := a.Client(); cl != nil {
		if err := cl.GitStage(context.Background(), wtID, fp); err != nil {
			a.PostToast("Stage failed: " + err.Error())
		}
		a.refreshGitStatus(wtID)
	}
}

func (a *App) gitUnstage(wtID, fp string) {
	if cl := a.Client(); cl != nil {
		if err := cl.GitUnstage(context.Background(), wtID, fp); err != nil {
			a.PostToast("Unstage failed: " + err.Error())
		}
		a.refreshGitStatus(wtID)
	}
}

func (a *App) gitDiscard(wtID, fp string) {
	if cl := a.Client(); cl != nil {
		if err := cl.GitDiscard(context.Background(), wtID, fp); err != nil {
			a.PostToast("Discard failed: " + err.Error())
		}
		a.refreshGitStatus(wtID)
	}
}

func (a *App) gitCommit(wtID, msg string) {
	if cl := a.Client(); cl != nil {
		if err := cl.GitCommit(context.Background(), wtID, msg); err != nil {
			a.PostToast("Commit failed: " + err.Error())
		} else {
			a.PostToast("Committed changes")
			a.refreshGitStatus(wtID)
		}
	}
}
