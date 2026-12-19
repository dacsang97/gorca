package shell

import (
	"context"
	"fmt"
	"path"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/explorer"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// rightBotTabs are the sidebar tabs a bot's home adds in front of Files, Changes and Search.
var rightBotTabs = [...]RightPanelTab{RightTabBotHome, RightTabBotConnectors, RightTabBotChats, RightTabBotPeople}

func isRightBotTab(tab RightPanelTab) bool { return tab >= RightTabBotHome && tab <= RightTabBotPeople }

// activeHomeBot is the bot whose home folder is the active workspace; nil for any other workspace
// or when bots are off.
func (a *App) activeHomeBot(snap state.Snapshot) *bots.Bot {
	if a.Bots == nil || !a.botsMeta.enabled.Load() {
		return nil
	}
	return a.Bots.BotByWorkspace(snap.ActiveWorktreeID)
}

// effectiveRightTab is the tab drawn: a bot tab falls back to Files where there is no bot home.
func (a *App) effectiveRightTab(snap state.Snapshot) RightPanelTab {
	if isRightBotTab(a.RightTab) && a.activeHomeBot(snap) == nil {
		return RightTabFiles
	}
	return a.RightTab
}

// rightBotRefreshEvery is how long a bot's data in the right sidebar is trusted; rightBotRetryAfter
// is how soon a first read that has not arrived is asked for again.
const (
	rightBotRefreshEvery = 30 * time.Second
	rightBotRetryAfter   = 5 * time.Second
)

// rightBotDataDue reports whether the right sidebar should read the bot's page data (chats, items,
// tools, automations) now, and counts the ask. Off the Bots screen nothing else loads it: the
// background poll reads only the bot list. It runs on the UI thread.
func (a *App) rightBotDataDue(botID string, now time.Time) bool {
	if a.rightBotLoadAt == nil {
		a.rightBotLoadAt = map[string]time.Time{}
	}
	d := a.Bots.Detail(botID)
	wait := rightBotRefreshEvery
	if !d.TabLoaded(bots.TabChats) || !d.TabLoaded(bots.TabItems) {
		wait = rightBotRetryAfter
	}
	if at, ok := a.rightBotLoadAt[botID]; ok && now.Sub(at) < wait {
		return false
	}
	a.rightBotLoadAt[botID] = now
	return true
}

// ensureRightBotData starts the read when it is due; the read itself is off the UI thread.
func (a *App) ensureRightBotData(botID string) {
	if a.rightBotDataDue(botID, time.Now()) {
		go a.refreshBots(false, botID)
	}
}

// rightTabsFor lists the sidebar tabs for the active workspace, bot tabs first as in Orca.
func (a *App) rightTabsFor(snap state.Snapshot) []RightPanelTab {
	tabs := []RightPanelTab{RightTabFiles, RightTabGit, RightTabSearch}
	if a.activeHomeBot(snap) != nil {
		tabs = append(append([]RightPanelTab(nil), rightBotTabs[:]...), tabs...)
	}
	return tabs
}

func (a *App) renderRightActivity(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	git := a.gitPanelData()
	current := a.effectiveRightTab(snap)
	for _, tab := range a.rightTabsFor(snap) {
		item := rightActivities[tab]
		active := current == tab
		props := uikit.ActionIconProps{
			BoxSize:   theme.ControlSM,
			GlyphSize: 15,
			Title:     item.control,
			Tooltip:   item.label,
			Active:    active,
		}
		if tab == RightTabGit && git.WorktreeID == snap.ActiveWorktreeID && git.Status != nil {
			if count := len(git.Status.Entries); count > 0 {
				props.Dot = p.Accent
				props.Tooltip = fmt.Sprintf("Changes (%d)", count)
			}
		}
		button := ui.ButtonBase(c.Key(item.control)).Selected(active).FocusRing(true).FocusRingOffset(-2)
		uikit.StyleActionIcon(c, button, item.glyph, p, props)
		if active {
			if p.IsDark {
				button.Background(p.BgSurface).Border(1, p.BorderSubtle)
			} else {
				button.Background(p.BgPanel)
				p.Elevate(button, theme.ElevationTooltip)
			}
		} else if !p.IsDark && !button.Hovered() && !button.Focused() && !button.Pressed() {
			button.Background(p.BgPanel.Alpha(0))
		}
		if button.Clicked() {
			a.selectRightPanel(tab, snap.ActiveWorktreeID)
			if b := a.activeHomeBot(snap); b != nil && isRightBotTab(tab) {
				delete(a.rightBotLoadAt, b.ID) // the tab reads the bot's page data: read it again now
			}
		}
	}
}

func (a *App) renderRightSidebar(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	ui.Column(c).Fill().MinWidth(0).MinHeight(0).Background(p.BgSidebar).Children(func() {
		ui.Row(c).FillWidth().Height(theme.HeaderH).Shrink(0).PaddingLeft(theme.Space2).
			PaddingRight(theme.Space2 + c.TitleBar().Right).Gap(theme.Space1).AlignItems(ui.Center).DragWindow().Children(func() {
			a.renderRightActivity(c, snap, p)
			ui.Box(c).Grow(1).MinWidth(0)
			a.renderRightSidebarToggle(c, snap, p)
		})
		ui.Column(c).Fill().MinWidth(0).MinHeight(0).Background(p.BgPanel).
			Clip().Children(func() { a.renderRightPanel(c, snap, p) })
	})
}

func (a *App) renderRightSidebarToggle(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	visible := a.Layout.RightPanelVisible
	tooltip := "Show right sidebar"
	if visible {
		tooltip = "Hide right sidebar"
	}
	if uikit.ActionIcon(c.Key("toggle-right-sidebar"), icons.SidebarRight, p, uikit.ActionIconProps{
		BoxSize: theme.ControlSM, GlyphSize: 15, Title: "Toggle right sidebar", Tooltip: tooltip,
	}).Clicked() {
		a.setRightPanelVisible(!visible, snap.ActiveWorktreeID)
	}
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
		return
	}
	a.setRightPanelVisible(true, worktreeID)
}

func (a *App) setRightPanelVisible(visible bool, worktreeID string) {
	a.Layout.RightPanelVisible = visible
	if visible && a.RightTab == RightTabGit {
		go a.refreshGitStatus(worktreeID)
	}
	a.persistLayoutAsync()
}

func (a *App) renderRightPanel(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		switch a.effectiveRightTab(snap) {
		case RightTabBotHome, RightTabBotConnectors, RightTabBotChats, RightTabBotPeople:
			b := a.activeHomeBot(snap)
			if b == nil {
				return
			}
			a.ensureRightBotData(b.ID)
			cb := a.botsCallbacks(p, false)
			// Jumping to a page tab from here brings the Bots screen forward.
			cb.OnTab = func(tab int) {
				a.Bots.ClearKeys()
				a.Bots.Tab = tab
				a.SetActiveSection(apprail.SectionBots)
				a.InvalidateViews()
			}
			bots.RenderRightTab(c, a.Bots, *b, bots.RightTab(a.effectiveRightTab(snap)-RightTabBotHome), p, cb)
		case RightTabFiles:
			var activeFile string
			paneID := a.Layout.FocusedPaneID
			if a.Layout.ZoomedPaneID != "" {
				paneID = a.Layout.ZoomedPaneID
			}
			if pane := a.Layout.FindPane(paneID); pane != nil && pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
				tab := pane.Tabs[pane.ActiveTab]
				if tab.Kind == splittree.TabEditor && tab.WorktreeID == a.Explorer.CurrentWorktreeID() {
					activeFile = tab.FilePath
				}
			}
			client := a.Client()
			wt := snap.WorktreeByID[a.Explorer.CurrentWorktreeID()]
			var renamePath func(string, string, string)
			if client != nil && (client.Local != nil || slices.Contains(client.Capabilities, orcarpc.FilesRenameNoClobberCapability)) {
				renamePath = func(wtID, oldPath, newPath string) {
					go a.mutateExplorerPath(client, wtID, oldPath, newPath)
				}
			}
			explorer.RenderTree(c, a.Explorer, explorer.TreeCallbacks{
				Palette:        p,
				CanReveal:      client != nil && client.Local != nil && wt.HostKind == "local",
				OnRevealPath:   mygo.Shell.ShowItemInFolder,
				OnBrowseFolder: a.triggerBrowseProjectFolder,
				ActiveFile:     activeFile,
				OnLoadDir: func(wtID, dirPath string, reload bool) {
					go a.loadExplorerDir(wtID, dirPath, reload)
				},
				OnOpenFile: func(wtID, relPath string) {
					a.openFileAsync(wtID, relPath, 0, 0)
				},
				OnCreateFile: func(wtID, relPath string) {
					go a.createExplorerPath(client, wtID, relPath, false)
				},
				OnCreateDir: func(wtID, relPath string) {
					go a.createExplorerPath(client, wtID, relPath, true)
				},
				OnRenamePath: renamePath,
				OnDeletePath: func(wtID, relPath string) {
					go a.mutateExplorerPath(client, wtID, relPath, "")
				},
			})

		case RightTabGit:
			git := a.gitPanelData()
			if git.WorktreeID != snap.ActiveWorktreeID {
				git = gitpane.PanelData{WorktreeID: snap.ActiveWorktreeID}
			}
			gitpane.RenderPanel(c, a.GitPanel, git, gitpane.PanelCallbacks{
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
								a.GitPanel.CommitMsg.Set(msg)
								if a.Invalidate != nil {
									a.Invalidate()
								}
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

		case RightTabSearch:
			explorer.RenderContentSearchPanel(c, a.Search, explorer.SearchCallbacks{
				Palette:         p,
				WorktreeID:      snap.ActiveWorktreeID,
				OnSearchContent: a.searchContentAsync,
				OnOpenFileAtLine: func(relPath string, line, col int) {
					a.openSearchResult(snap.ActiveWorktreeID, relPath, line, col)
				},
			})
		}
	})
}

func (a *App) loadExplorerDir(wtID, dirPath string, reload bool) {
	cl := a.Client()
	if cl == nil || wtID == "" {
		return
	}
	a.Explorer.LoadDirectory(wtID, dirPath, reload, func() ([]orcarpc.DirEntry, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return cl.FilesReadDir(ctx, wtID, dirPath)
	}, a.Invalidate)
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
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
}

func (a *App) openFileAsync(wtID, relPath string, line, col int) {
	go func() {
		cl := a.Client()
		if cl == nil || wtID == "" || relPath == "" {
			return
		}
		doc := a.loadEditorDoc(cl, wtID, relPath)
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
		a.Layout.OpenOrFocusTab(tab, func(t splittree.Tab) bool {
			return t.Kind == splittree.TabEditor && t.WorktreeID == wtID && t.FilePath == relPath
		})
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
}

func (a *App) saveEditorDoc(doc *editorpane.DocState, force bool) {
	cl := a.Client()
	if cl == nil || doc == nil || doc.State.Buffer == nil || doc.ReadOnly {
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
		doc.ConflictOpen = true
		if a.Invalidate != nil {
			a.Invalidate()
		}
		return
	}
	doc.MarkSaved(res.Signature, 0)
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
	// Match the UI scope; View resets it before rendering a new workspace.
	return a.searchClient == cl && a.searchWorktreeID == wtID
}

func (a *App) openSearchResult(wtID, relPath string, line, col int) {
	if a.Client() == a.searchClient && a.Store.Snapshot().ActiveWorktreeID == wtID {
		a.openFileAsync(wtID, relPath, line, col)
	}
}

func (a *App) searchPathsAsync(request explorer.SearchRequest) {
	cl := a.searchClient
	if cl == nil {
		a.Search.CompletePaths(request, nil, fmt.Errorf("Connect to a machine to search workspace files"))
		return
	}
	go func() {
		paths, err := cl.FilesSearchPaths(context.Background(), request.WorktreeID, request.Query, 32)
		mygo.RunOnMain(func() {
			if a.searchScopeCurrent(cl, request.WorktreeID) && a.Search.CompletePaths(request, paths, err) && a.Invalidate != nil {
				a.Invalidate()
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
	go func() {
		matches, err := cl.FilesSearch(context.Background(), request.WorktreeID, request.Query, 100)
		mygo.RunOnMain(func() {
			if a.searchScopeCurrent(cl, request.WorktreeID) && a.Search.CompleteContent(request, matches, err) && a.Invalidate != nil {
				a.Invalidate()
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
	if a.Invalidate != nil {
		a.Invalidate()
	}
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
