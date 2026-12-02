package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/explorer"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/pairing"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

type RightPanelTab int

const (
	RightTabFiles RightPanelTab = iota
	RightTabGit
	RightTabSearch
)

// App owns Gorca's pure-MyGo desktop state and wires every surface to internal/state and internal/orcarpc.
type App struct {
	Store       *state.Store
	Supervisor  *orcad.Supervisor
	Layout      *splittree.Layout
	LayoutPath  string
	Invalidate   func()
	OpenSafeURL  func(url string)
	CopyText     func(text string)
	BrowseFolder func() (string, error)

	mu            sync.RWMutex
	client        *orcarpc.Client
	pendingToasts []string

	AddPathModalOpen bool
	AddPathInput     string

	Sidebar    *sidebar.State
	Palette    command.State
	Explorer   *explorer.TreeState
	Search     *explorer.SearchState
	GitPanel   *gitpane.PanelState
	Settings   *settings.State
	Pairing    *pairing.State
	RightTab   RightPanelTab
	ThemeMode  theme.Mode

	TermManager *terminalpaneManagerAdapter
	Chats       map[string]*chatpane.SessionState
	Docs        map[string]*editorpane.DocState
	Diffs       map[string]*gitpane.DiffReviewState
	Comments    map[string][]gitpane.ReviewComment
}

// terminalpaneManagerAdapter decouples headless shell tests (which don't load libghostty-vt)
// from live desktop terminal sessions.
type terminalpaneManagerAdapter struct {
	renderFn func(c *ui.Context, handle string, pal theme.Palette)
	attachFn func(ctx context.Context, handle, worktreeID string)
	detachFn func(handle string)
}

func NewApp(store *state.Store, sup *orcad.Supervisor, layoutPath string) *App {
	layout, err := splittree.LoadLayout(layoutPath)
	if err != nil {
		layout = splittree.NewDefaultLayout()
	}
	return &App{
		Store:      store,
		Supervisor: sup,
		Layout:     layout,
		LayoutPath: layoutPath,
		Sidebar:    sidebar.NewState(),
		Explorer:   explorer.NewTreeState(),
		Search:     &explorer.SearchState{},
		GitPanel:   gitpane.NewPanelState(),
		Settings:   settings.NewState(),
		Pairing:    pairing.NewState(),
		RightTab:   RightTabFiles,
		ThemeMode:  theme.ModeDark,
		Chats:      make(map[string]*chatpane.SessionState),
		Docs:       make(map[string]*editorpane.DocState),
		Diffs:      make(map[string]*gitpane.DiffReviewState),
		Comments:   make(map[string][]gitpane.ReviewComment),
	}
}

func (a *App) SetTerminalAdapter(renderFn func(*ui.Context, string, theme.Palette), attachFn func(context.Context, string, string), detachFn func(string)) {
	a.TermManager = &terminalpaneManagerAdapter{
		renderFn: renderFn,
		attachFn: attachFn,
		detachFn: detachFn,
	}
}

func (a *App) SetClient(c *orcarpc.Client) {
	a.mu.Lock()
	a.client = c
	a.mu.Unlock()
	if c != nil {
		go a.RefreshInitialData(context.Background())
	}
}

func (a *App) Client() *orcarpc.Client {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.client
}

func (a *App) PostToast(msg string) {
	a.mu.Lock()
	a.pendingToasts = append(a.pendingToasts, msg)
	a.mu.Unlock()
	if a.Invalidate != nil {
		a.Invalidate()
	}
}

func (a *App) persistLayoutAsync() {
	if a.LayoutPath == "" {
		return
	}
	go func() {
		_ = a.Layout.SaveAtomic(a.LayoutPath)
	}()
}

// View is the root ui.View builder executed on the MyGo main UI goroutine at native VSync (60/120 Hz).
// Zero blocking RPC calls are ever made inside View.
func (a *App) View(c *ui.Context) {
	// Drain all queued background RPC events once at frame start.
	snap := a.Store.Drain()

	// Drain any background toasts onto MyGo's native toast viewport.
	a.mu.Lock()
	toasts := a.pendingToasts
	a.pendingToasts = nil
	a.mu.Unlock()
	for _, msg := range toasts {
		c.Toast(msg)
	}

	systemDark := true
	if a.ThemeMode == theme.ModeSystem && mygo.App.IsReady() {
		systemDark = mygo.Theme.IsDark()
	}
	pal := theme.ForMode(a.ThemeMode, systemDark)

	// Global keyboard shortcuts
	a.handleGlobalShortcuts(c, snap)

	ui.Column(c).Fill().Background(pal.BgBase).Children(func() {
		a.renderTopBar(c, snap, pal)

		// Main 3-region body: [Left Split Sidebar] | [Center Recursive Split-Tree] | [Right Files/Git/Search]
		a.renderMainBody(c, snap, pal)

		a.renderStatusBar(c, snap, pal)
	})

	// Modals & Command Palette
	if chosenID, ok := command.Palette(c, &a.Palette, buildCommandPaletteItems(snap)); ok {
		a.dispatchCommand(chosenID, snap)
	}

	// Fallback manual folder path modal (when native OS dialog is unavailable)
	if a.AddPathModalOpen {
		ui.Modal(c, &a.AddPathModalOpen, func() {
			ui.Column(c).Width(460).Padding(18).Gap(12).Background(pal.BgPanel).Border(1, pal.BorderStrong).Radius(10).Children(func() {
				ui.Text(c, "Open Project Folder").FontSize(15).FontWeight(600).TextColor(pal.TextPrimary)
				ui.Text(c, "Enter an absolute path to a local git repository or directory.").FontSize(11).TextColor(pal.TextMuted)
				ui.TextInput(c, &a.AddPathInput).Placeholder("/Users/you/code/my-project").FillWidth()
				ui.Row(c).Gap(8).Children(func() {
					ui.Box(c).FillWidth()
					if ui.Button(c, "Cancel").Clicked() {
						a.AddPathModalOpen = false
					}
					if ui.PrimaryButton(c, "Open Folder").Clicked() {
						p := strings.TrimSpace(a.AddPathInput)
						if p != "" {
							a.AddPathModalOpen = false
							a.AddPathInput = ""
							go a.addProjectFolder(p)
						}
					}
				})
			})
		})
	}

	explorer.RenderQuickOpenModal(c, a.Search, explorer.SearchCallbacks{
		Palette:         pal,
		OnSearchPaths:   a.searchPathsAsync,
		OnSearchContent: a.searchContentAsync,
		OnOpenFileAtLine: func(relPath string, line, col int) {
			a.openFileAsync(snap.ActiveWorktreeID, relPath, line, col)
		},
	})

	settings.RenderModal(c, a.Settings, snap, settings.Callbacks{
		Palette: pal,
		OnChangeTheme: func(mode theme.Mode) {
			a.ThemeMode = mode
		},
		OnAddSSH: func(target orcarpc.SSHTarget) {
			go a.addSSHTarget(target)
		},
		OnRemoveSSH: func(id string) {
			go a.removeSSHTarget(id)
		},
		OnConnectSSH: func(id string) {
			go a.connectSSHTarget(id)
		},
		OnChangeBindMode: func(mode orcad.BindMode) {
			go a.restartOrcadBindMode(mode)
		},
		OnDismissSafeStg: func() {
			a.Store.Enqueue(state.Event{Kind: state.EventSafeStorageWarning, Warn: false})
		},
	})

	pairing.RenderModal(c, a.Pairing, pairing.Callbacks{
		Palette: pal,
		OnRequestOffer: func(relay, rotate bool) {
			go a.requestMobilePairingOffer(relay, rotate)
		},
		OnRefreshDevices: func() {
			go a.refreshPairedDevices()
		},
		OnCopyURL: func(u string) {
			if a.CopyText != nil {
				a.CopyText(u)
			}
			a.PostToast("Copied pairing URL")
		},
		OnEnableLAN: func() {
			go a.restartOrcadBindMode(orcad.BindModeLAN)
		},
	})
}

func (a *App) handleGlobalShortcuts(c *ui.Context, snap state.Snapshot) {
	if c.Shortcut(ui.Cmd, ui.KeyO) {
		a.triggerBrowseProjectFolder()
	}
	if c.Shortcut(ui.Cmd, ui.KeyK) {
		a.Palette.Open = !a.Palette.Open
	}
	if c.Shortcut(ui.Cmd, ui.KeyP) {
		a.Search.QuickOpenVisible = true
		a.searchPathsAsync(a.Search.QuickOpenQuery)
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyF) {
		a.Layout.RightPanelVisible = true
		a.RightTab = RightTabSearch
	}
	if c.Shortcut(ui.Cmd, ui.KeyT) {
		a.createTerminalTabAsync(a.Layout.FocusedPaneID, snap.ActiveWorktreeID)
	}
	if c.Shortcut(ui.Cmd, ui.KeyD) {
		a.splitFocusedPane(splittree.AxisHorizontal, snap.ActiveWorktreeID)
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyD) {
		a.splitFocusedPane(splittree.AxisVertical, snap.ActiveWorktreeID)
	}
	if c.Shortcut(ui.Cmd, ui.KeyBackslash) {
		a.Layout.SidebarCollapsed = !a.Layout.SidebarCollapsed
		a.persistLayoutAsync()
	}
	if c.Shortcut(ui.Cmd, ui.KeyComma) {
		a.openSettingsModal()
	}
}

func (a *App) renderTopBar(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	leftPad := float32(12)
	if runtime.GOOS == "darwin" {
		leftPad = 78
	}
	ui.Column(c).FillWidth().Background(p.BgChrome).Children(func() {
		ui.Row(c).FillWidth().Height(40).PaddingLeft(leftPad).PaddingRight(12).Gap(8).Children(func() {
			// Brand & Open Project Folder CTA
			ui.Row(c).Gap(6).Children(func() {
				ui.Box(c).Width(8).Height(8).Radius(4).Background(p.Accent)
				ui.Text(c, "Gorca").FontSize(13).FontWeight(700).TextColor(p.TextPrimary)
			})

			openBtn := ui.ButtonBase(c).PaddingX(9).PaddingY(4).Radius(6).Background(p.AccentSoft)
			openBtn.Children(func() {
				ui.Text(c, "+ Open Folder").FontSize(11).FontWeight(600).TextColor(p.Accent)
			})
			if openBtn.Clicked() {
				a.triggerBrowseProjectFolder()
			}

			// Segmented host filter: All / Local / SSH / WSL
			ui.Row(c).Padding(2).Radius(6).Background(p.BgSurface).Gap(2).Children(func() {
				for _, f := range [][2]string{{"", "All"}, {"local", "Local"}, {"ssh", "SSH"}, {"wsl", "WSL"}} {
					filterVal, label := f[0], f[1]
					b := ui.ButtonBase(c).PaddingX(8).PaddingY(3).Radius(5)
					col := p.TextMuted
					if snap.HostFilter == filterVal {
						b.Background(p.BgActive)
						col = p.TextPrimary
					} else if b.Hovered() {
						b.Background(p.BgHover)
						col = p.TextSecondary
					}
					b.Children(func() { ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(col) })
					if b.Clicked() {
						a.Store.Enqueue(state.Event{Kind: state.EventHostFilterSet, HostFilter: filterVal})
					}
				}
			})

			// Centered interactive Command Palette search pill
			ui.Box(c).FillWidth()
			cmdPill := ui.ButtonBase(c).Width(280).PaddingX(12).PaddingY(5).Radius(7).Background(p.BgSurface).Border(1, p.Border)
			if cmdPill.Hovered() {
				cmdPill.Background(p.BgSurfaceAlt)
			}
			cmdPill.Children(func() {
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, "Search commands, projects, files…").FontSize(11).TextColor(p.TextMuted).SingleLine().FillWidth()
					ui.Text(c, "⌘K").FontSize(10).FontWeight(600).TextColor(p.TextSecondary)
				})
			})
			if cmdPill.Clicked() {
				a.Palette.Open = true
			}
			ui.Box(c).FillWidth()

			// Right action buttons
			if chromeGhostBtn(c, "Files / Git", a.Layout.RightPanelVisible, p) {
				a.Layout.RightPanelVisible = !a.Layout.RightPanelVisible
				a.persistLayoutAsync()
			}
			if chromeGhostBtn(c, "Pair QR", a.Pairing.Open, p) {
				a.Pairing.Open = true
				a.Pairing.Loading = true
				go a.requestMobilePairingOffer(true, false)
				go a.refreshPairedDevices()
			}
			if chromeGhostBtn(c, "Settings", a.Settings.Open, p) {
				a.openSettingsModal()
			}

			// Live orcad status badge
			statusCol := p.Danger
			statusBg := p.DangerSoft
			statusTxt := "orcad offline"
			if snap.Runtime.Connected {
				statusCol = p.Success
				statusBg = p.SuccessSoft
				statusTxt = "orcad live"
			}
			ui.Row(c).PaddingX(8).PaddingY(4).Radius(12).Background(statusBg).Gap(5).Children(func() {
				ui.Box(c).Width(6).Height(6).Radius(3).Background(statusCol)
				ui.Text(c, statusTxt).FontSize(10).FontWeight(600).TextColor(statusCol)
			})
		})
		theme.HDivider(c, p.BorderSubtle)
	})
}

func chromeGhostBtn(c *ui.Context, label string, active bool, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(8).PaddingY(4).Radius(6)
	col := p.TextSecondary
	if active {
		b.Background(p.BgActive)
		col = p.TextPrimary
	} else if b.Hovered() {
		b.Background(p.BgHover)
		col = p.TextPrimary
	}
	b.Children(func() { ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(col) })
	return b.Clicked()
}

func (a *App) renderMainBody(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	renderCenterAndRight := func() {
		if !a.Layout.RightPanelVisible {
			a.renderWorkbench(c, snap, p)
			return
		}
		c.Key("gorca-center-right-split")
		sp := ui.Split(c, &a.Layout.RightPanelWidth,
			func() { a.renderWorkbench(c, snap, p) },
			func() { a.renderRightPanel(c, snap, p) },
		).SplitSecond().SplitLimits(ui.SplitLimits{FirstMin: 360, SecondMin: 220}).Fill()
		if sp.Changed() {
			a.persistLayoutAsync()
		}
	}

	if a.Layout.SidebarCollapsed {
		ui.Row(c).Fill().Children(func() {
			sidebar.Render(c, a.Sidebar, snap, &a.Layout.SidebarSplitY, true, a.sidebarCallbacks(p))
			renderCenterAndRight()
		})
		return
	}

	c.Key("gorca-main-sidebar-split")
	sp := ui.Split(c, &a.Layout.SidebarWidth,
		func() { sidebar.Render(c, a.Sidebar, snap, &a.Layout.SidebarSplitY, false, a.sidebarCallbacks(p)) },
		renderCenterAndRight,
	).SplitLimits(ui.SplitLimits{FirstMin: 180, SecondMin: 400}).Fill()
	if sp.Changed() {
		a.persistLayoutAsync()
	}
}

func (a *App) sidebarCallbacks(p theme.Palette) sidebar.Callbacks {
	return sidebar.Callbacks{
		Palette:         p,
		OnBrowseProject: a.triggerBrowseProjectFolder,
		OnSelectWorktree: func(wtID string) {
			a.activateWorktree(wtID)
		},
		OnCreateWorktree: func(repoID, name, baseBranch string) {
			go a.createWorktree(repoID, name, baseBranch)
		},
		OnArchiveWorktree: func(wtID string) {
			go func() {
				if c := a.Client(); c != nil {
					_ = c.WorktreeArchive(context.Background(), wtID, true)
					a.RefreshInitialData(context.Background())
				}
			}()
		},
		OnRemoveWorktree: func(wtID string) {
			go func() {
				if c := a.Client(); c != nil {
					_ = c.WorktreeRemove(context.Background(), wtID, false)
					a.RefreshInitialData(context.Background())
				}
			}()
		},
		OnJumpToAgent: func(ag *state.AgentItem) {
			if ag.WorktreeID != "" {
				a.activateWorktree(ag.WorktreeID)
			}
			if ag.TerminalHandle != "" {
				a.Layout.OpenOrFocusTab(splittree.Tab{
					Kind:           splittree.TabTerminal,
					Title:          ag.Name,
					WorktreeID:     ag.WorktreeID,
					TerminalHandle: ag.TerminalHandle,
					Urgency:        ag.RolledUrgency,
				}, func(t splittree.Tab) bool {
					return t.Kind == splittree.TabTerminal && t.TerminalHandle == ag.TerminalHandle
				})
				if a.TermManager != nil && a.TermManager.attachFn != nil {
					go a.TermManager.attachFn(context.Background(), ag.TerminalHandle, ag.WorktreeID)
				}
			} else if ag.SessionID != "" {
				a.openChatTab(ag.WorktreeID, ag.SessionID, ag.Provider, ag.Name)
			}
		},
		OnToggleCollapse: func() {
			a.Layout.SidebarCollapsed = !a.Layout.SidebarCollapsed
			a.persistLayoutAsync()
		},
		OnSplitChanged: a.persistLayoutAsync,
	}
}

func (a *App) renderWorkbench(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	splittree.Render(c, a.Layout, splittree.RenderCallbacks{
		Palette: p,
		OnFocus: func(paneID string) {
			a.Layout.FocusedPaneID = paneID
		},
		OnSwap: func(src, dst string) {
			a.Layout.SwapPanes(src, dst)
			a.persistLayoutAsync()
		},
		OnDropTab: func(drag splittree.TabDrag, dstPaneID string) {
			a.Layout.MoveTab(drag.SourcePaneID, drag.TabIndex, dstPaneID, -1)
			a.persistLayoutAsync()
		},
		OnChanged: a.persistLayoutAsync,
		RenderLeaf: func(c *ui.Context, leaf *splittree.Node, focused bool) {
			tabstrip.Render(c, leaf, focused, a.Layout.ZoomedPaneID == leaf.PaneID, tabstrip.Callbacks{
				Palette: p,
				OnSelect: func(paneID string, idx int) {
					if lp := a.Layout.FindPane(paneID); lp != nil {
						lp.ActiveTab = idx
						a.Layout.FocusedPaneID = paneID
					}
				},
				OnClose: func(paneID string, idx int) {
					if removed, ok := a.Layout.CloseTab(paneID, idx); ok {
						if removed.Kind == splittree.TabTerminal && removed.TerminalHandle != "" && a.TermManager != nil && a.TermManager.detachFn != nil {
							a.TermManager.detachFn(removed.TerminalHandle)
						}
						a.persistLayoutAsync()
					}
				},
				OnReorder: func(paneID string, from, to int) {
					a.Layout.MoveTab(paneID, from, paneID, to)
					a.persistLayoutAsync()
				},
				OnMoveAcross: func(drag splittree.TabDrag, dstPaneID string, dstIdx int) {
					a.Layout.MoveTab(drag.SourcePaneID, drag.TabIndex, dstPaneID, dstIdx)
					a.persistLayoutAsync()
				},
				OnNewTerm: func(paneID string) {
					a.createTerminalTabAsync(paneID, snap.ActiveWorktreeID)
				},
				OnNewChat: func(paneID string) {
					a.createChatTabAsync(paneID, snap.ActiveWorktreeID)
				},
				OnSplitH: func(paneID string) {
					a.Layout.FocusedPaneID = paneID
					a.splitFocusedPane(splittree.AxisHorizontal, snap.ActiveWorktreeID)
				},
				OnSplitV: func(paneID string) {
					a.Layout.FocusedPaneID = paneID
					a.splitFocusedPane(splittree.AxisVertical, snap.ActiveWorktreeID)
				},
				OnToggleZoom: func(paneID string) {
					a.Layout.ToggleZoom(paneID)
				},
			})

			if len(leaf.Tabs) == 0 || leaf.ActiveTab < 0 || leaf.ActiveTab >= len(leaf.Tabs) {
				ui.Column(c).Fill().Padding(20).Gap(8).Children(func() {
					ui.Text(c, "Empty pane — press Cmd/Ctrl+T for Terminal or Cmd/Ctrl+K for Commands").
						FontSize(12).TextColor(p.TextMuted)
				})
				return
			}

			tab := leaf.Tabs[leaf.ActiveTab]
			switch tab.Kind {
			case splittree.TabTerminal:
				if a.TermManager != nil && a.TermManager.renderFn != nil && tab.TerminalHandle != "" {
					a.TermManager.renderFn(c, tab.TerminalHandle, p)
				} else {
					a.renderWelcomeWorkbench(c, snap, leaf.PaneID, p)
				}

			case splittree.TabChat:
				sess := a.Chats[tab.SessionID]
				chatpane.Render(c, sess, chatpane.Callbacks{
					Palette: p,
					OnSend:  a.sendChatMessageAsync,
					OnCancel: func(sessionID string) {
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionCancel(context.Background(), sessionID)
							}
						}()
					},
					OnSetOption: func(sessionID, key string, val any) {
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionSetOption(context.Background(), sessionID, key, val)
							}
						}()
					},
					OnFetchItem: func(sessionID, itemID string) {
						go a.fetchChatItemDetail(sessionID, itemID)
					},
					OnRespondApprove: func(sessionID, reqID, decision string) {
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionRespondToApproval(context.Background(), sessionID, reqID, decision)
							}
						}()
					},
					OnRespondAnswer: func(sessionID, reqID, ans string) {
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionRespondToQuestion(context.Background(), sessionID, reqID, map[string]any{"answer": ans})
							}
						}()
					},
					OnRewind: func(sessionID, turnID string) {
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionRewind(context.Background(), sessionID, turnID)
							}
						}()
					},
				})

			case splittree.TabEditor:
				doc := a.Docs[tab.WorktreeID+":"+tab.FilePath]
				if doc != nil {
					leaf.Tabs[leaf.ActiveTab].Dirty = doc.Dirty()
				}
				editorpane.Render(c, doc, editorpane.Callbacks{
					Palette: p,
					OnSave: func(d *editorpane.DocState, force bool) {
						go a.saveEditorDoc(d, force)
					},
					OnReload: func(d *editorpane.DocState) {
						a.openFileAsync(d.WorktreeID, d.FilePath, 0, 0)
					},
				})

			case splittree.TabDiff:
				key := fmt.Sprintf("%s:%s:%v", tab.WorktreeID, tab.FilePath, tab.DiffStaged)
				diffSt := a.Diffs[key]
				gitpane.RenderDiffReview(c, diffSt, gitpane.DiffCallbacks{
					Palette: p,
					OnSaveNewSide: func(wtID, fp, content string) {
						go a.saveRawContent(wtID, fp, content)
					},
					OnSaveComments: func(wtID string, all []gitpane.ReviewComment) {
						a.Comments[wtID] = all
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.WorktreeSetDiffComments(context.Background(), wtID, all, nil)
							}
						}()
					},
					OnStageFile: func(wtID, fp string) {
						go a.gitStage(wtID, fp)
					},
				})
			}
		},
	})
}

func (a *App) renderWelcomeWorkbench(c *ui.Context, snap state.Snapshot, paneID string, p theme.Palette) {
	ui.Column(c).Fill().Padding(32).Gap(16).Background(p.BgPanel).Children(func() {
		ui.Box(c).FillHeight()
		ui.Row(c).FillWidth().Children(func() {
			ui.Box(c).FillWidth()
			ui.Column(c).
				Width(460).
				Padding(24).
				Radius(12).
				Background(p.BgSurface).
				Border(1, p.Border).
				Gap(14).
				Children(func() {
					ui.Column(c).Gap(4).Children(func() {
						ui.Text(c, "Gorca Workstation").FontSize(18).FontWeight(700).TextColor(p.TextPrimary)
						ui.Text(c, "Pure-Go native GPU client backed by zero-Electron orcad.").FontSize(12).TextColor(p.TextSecondary)
					})
					theme.HDivider(c, p.BorderSubtle)
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						if welcomeActionRow(c, "Open Project Folder…", "Browse local git repo or directory", "⌘O", true, p) {
							a.triggerBrowseProjectFolder()
						}
						if welcomeActionRow(c, "New Terminal", "Attach live orcad PTY (libghostty-vt)", "⌘T", false, p) {
							a.createTerminalTabAsync(paneID, snap.ActiveWorktreeID)
						}
						if welcomeActionRow(c, "New Structured Agent Chat", "Claude, Codex & registered ACP agents", "✦", false, p) {
							a.createChatTabAsync(paneID, snap.ActiveWorktreeID)
						}
						if welcomeActionRow(c, "Quick Open File", "Fuzzy jump to any file in active project", "⌘P", false, p) {
							a.Search.QuickOpenVisible = true
							a.searchPathsAsync(a.Search.QuickOpenQuery)
						}
					})
				})
			ui.Box(c).FillWidth()
		})
		ui.Box(c).FillHeight()
	})
}

func welcomeActionRow(c *ui.Context, title, desc, hint string, primary bool, p theme.Palette) bool {
	b := ui.ButtonBase(c).FillWidth().PaddingX(12).PaddingY(10).Radius(8)
	if primary {
		b.Background(p.AccentSoft).Border(1, p.Accent)
	} else {
		b.Background(p.BgPanel).Border(1, p.BorderSubtle)
	}
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				col := p.TextPrimary
				if primary {
					col = p.Accent
				}
				ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(col)
				ui.Text(c, desc).FontSize(11).TextColor(p.TextMuted)
			})
			ui.Box(c).PaddingX(6).PaddingY(3).Radius(4).Background(p.BgBadge).Children(func() {
				ui.Text(c, hint).FontSize(10).FontWeight(600).TextColor(p.TextSecondary)
			})
		})
	})
	return b.Clicked()
}

func (a *App) renderRightPanel(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	ui.Row(c).Fill().Background(p.BgSidebar).Children(func() {
		theme.VDivider(c, p.BorderSubtle)
		ui.Column(c).Fill().Children(func() {
			ui.Row(c).FillWidth().Height(36).PaddingX(8).Gap(4).Background(p.BgChrome).Children(func() {
				rightTabBtn(c, "Files", a.RightTab == RightTabFiles, p, func() { a.RightTab = RightTabFiles })
				rightTabBtn(c, "Git", a.RightTab == RightTabGit, p, func() {
					a.RightTab = RightTabGit
					go a.refreshGitStatus(snap.ActiveWorktreeID)
				})
				rightTabBtn(c, "Search", a.RightTab == RightTabSearch, p, func() { a.RightTab = RightTabSearch })
			})
			theme.HDivider(c, p.BorderSubtle)

			switch a.RightTab {
			case RightTabFiles:
				explorer.RenderTree(c, a.Explorer, explorer.TreeCallbacks{
					Palette:        p,
					OnBrowseFolder: a.triggerBrowseProjectFolder,
					OnLoadDir: func(wtID, dirPath string) {
						go a.loadExplorerDir(wtID, dirPath)
					},
					OnRefresh: func(wtID string) {
						go a.loadExplorerDir(wtID, "")
					},
					OnOpenFile: func(wtID, relPath string) {
						a.openFileAsync(wtID, relPath, 0, 0)
					},
					OnCreateFile: func(wtID, relPath string) {
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.FilesCreateFile(context.Background(), wtID, relPath, "")
								a.loadExplorerDir(wtID, path.Dir(relPath))
							}
						}()
					},
					OnCreateDir: func(wtID, relPath string) {
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.FilesCreateDir(context.Background(), wtID, relPath)
								a.loadExplorerDir(wtID, path.Dir(relPath))
							}
						}()
					},
				})

			case RightTabGit:
				gitpane.RenderPanel(c, a.GitPanel, gitpane.PanelCallbacks{
					Palette: p,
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
								if msg, err := cl.GitGenerateCommitMessage(context.Background(), wtID); err == nil && msg != "" {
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
									a.PostToast("Pushed to remote")
								}
							}
						}()
					},
					OnPull: func(wtID string) {
						go func() {
							if cl := a.Client(); cl != nil {
								if err := cl.GitPull(context.Background(), wtID); err != nil {
									a.PostToast("Pull failed: " + err.Error())
								} else {
									a.refreshGitStatus(wtID)
								}
							}
						}()
					},
					OnSwitchBranch: func(wtID, br string) {
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.GitSwitchBranch(context.Background(), wtID, br)
								a.refreshGitStatus(wtID)
							}
						}()
					},
					OnCreateBranch: func(wtID, br string) {
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.GitCreateBranch(context.Background(), wtID, br)
								a.refreshGitStatus(wtID)
							}
						}()
					},
				})

			case RightTabSearch:
				explorer.RenderContentSearchPanel(c, a.Search, explorer.SearchCallbacks{
					Palette:         p,
					OnSearchContent: a.searchContentAsync,
					OnOpenFileAtLine: func(relPath string, line, col int) {
						a.openFileAsync(snap.ActiveWorktreeID, relPath, line, col)
					},
				})
			}
		})
	})
}

func (a *App) renderStatusBar(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	heapMB := float64(ms.Alloc) / (1024 * 1024)

	ui.Column(c).FillWidth().Background(p.BgChrome).Children(func() {
		theme.HDivider(c, p.BorderSubtle)
		ui.Row(c).FillWidth().Height(25).PaddingX(12).Gap(14).Children(func() {
			if wt, ok := snap.WorktreeByID[snap.ActiveWorktreeID]; ok {
				if wt.Branch != "" {
					ui.Text(c, "⎇ "+wt.Branch).FontSize(10).FontWeight(600).TextColor(p.Accent)
				}
				if wt.Name != "" {
					ui.Text(c, wt.Name).FontSize(10).TextColor(p.TextSecondary)
				}
			}
			if !snap.Runtime.Connected && snap.Runtime.LastError != "" {
				ui.Text(c, "⚠ "+snap.Runtime.LastError).FontSize(10).TextColor(p.Danger).SingleLine()
			} else {
				ui.Text(c, fmt.Sprintf("orcad PID %d", snap.Runtime.PID)).FontSize(10).TextColor(p.TextMuted)
			}
			ui.Text(c, fmt.Sprintf("UI %.1f MB", heapMB)).FontSize(10).TextColor(p.TextMuted)
			if snap.Runtime.BindHost != "" {
				ui.Text(c, snap.Runtime.BindHost).FontSize(10).TextColor(p.TextMuted)
			}
			ui.Box(c).FillWidth()
			ui.Text(c, fmt.Sprintf("Mobiles: %d", snap.Runtime.PairedMobiles)).FontSize(10).TextColor(p.TextSecondary)
			ui.Text(c, "● 0 Electron · Pure MyGo").FontSize(10).FontWeight(600).TextColor(p.Success)
		})
	})
}

func rightTabBtn(c *ui.Context, label string, active bool, p theme.Palette, onClick func()) {
	bg := p.BgSidebar
	col := p.TextMuted
	if active {
		bg = p.BgActive
		col = p.TextPrimary
	}
	b := ui.ButtonBase(c).PaddingX(8).PaddingY(3).Radius(4).Background(bg)
	b.Children(func() { ui.Text(c, label).FontSize(11).TextColor(col) })
	if b.Clicked() {
		onClick()
	}
}

func (a *App) dispatchCommand(id string, snap state.Snapshot) {
	switch {
	case id == "project.open":
		a.triggerBrowseProjectFolder()
	case id == "term.new":
		a.createTerminalTabAsync(a.Layout.FocusedPaneID, snap.ActiveWorktreeID)
	case id == "chat.new":
		a.createChatTabAsync(a.Layout.FocusedPaneID, snap.ActiveWorktreeID)
	case id == "pane.split.right":
		a.splitFocusedPane(splittree.AxisHorizontal, snap.ActiveWorktreeID)
	case id == "pane.split.down":
		a.splitFocusedPane(splittree.AxisVertical, snap.ActiveWorktreeID)
	case id == "pane.zoom":
		a.Layout.ToggleZoom(a.Layout.FocusedPaneID)
	case id == "file.quickopen":
		a.Search.QuickOpenVisible = true
		a.searchPathsAsync(a.Search.QuickOpenQuery)
	case id == "file.search":
		a.Layout.RightPanelVisible = true
		a.RightTab = RightTabSearch
	case id == "sidebar.toggle":
		a.Layout.SidebarCollapsed = !a.Layout.SidebarCollapsed
		a.persistLayoutAsync()
	case id == "rightpanel.toggle":
		a.Layout.RightPanelVisible = !a.Layout.RightPanelVisible
		a.persistLayoutAsync()
	case id == "pairing.open":
		a.Pairing.Open = true
		a.Pairing.Loading = true
		go a.requestMobilePairingOffer(true, false)
		go a.refreshPairedDevices()
	case id == "settings.open":
		a.openSettingsModal()
	case strings.HasPrefix(id, "wt:"):
		a.activateWorktree(strings.TrimPrefix(id, "wt:"))
	}
}

// --- Async RPC Actions (never block UI goroutine) ---

func (a *App) triggerBrowseProjectFolder() {
	if a.BrowseFolder == nil {
		a.AddPathModalOpen = true
		return
	}
	go func() {
		chosen, err := a.BrowseFolder()
		if err != nil {
			a.PostToast("Browse folder failed: " + err.Error())
			return
		}
		chosen = strings.TrimSpace(chosen)
		if chosen == "" {
			return
		}
		a.addProjectFolder(chosen)
	}()
}

func (a *App) addProjectFolder(dirPath string) {
	cl := a.Client()
	if cl == nil {
		a.PostToast("orcad is not connected yet")
		return
	}
	repo, err := cl.RepoAdd(context.Background(), dirPath)
	if err != nil {
		a.PostToast("Add project failed: " + err.Error())
		return
	}
	a.Layout.RightPanelVisible = true
	a.RightTab = RightTabFiles
	a.PostToast("Opened project: " + repo.Label())

	wts := a.refreshInitialDataWithWorktrees(context.Background())
	// Select the newly added project's worktree if available.
	for _, wt := range wts {
		if wt.RepoID == repo.ID || wt.Path == dirPath {
			a.activateWorktreeInfo(wt)
			return
		}
	}
}

func (a *App) RefreshInitialData(ctx context.Context) {
	_ = a.refreshInitialDataWithWorktrees(ctx)
}

func (a *App) refreshInitialDataWithWorktrees(ctx context.Context) []state.Worktree {
	cl := a.Client()
	if cl == nil {
		return nil
	}
	if repos, err := cl.RepoList(ctx); err == nil {
		projs := make([]state.Project, 0, len(repos))
		for _, r := range repos {
			projs = append(projs, state.Project{
				ID:        r.ID,
				Name:      r.Label(),
				Path:      r.Path,
				HostLabel: r.HostLabel,
			})
		}
		a.Store.Enqueue(state.Event{Kind: state.EventProjectsReplaced, Projects: projs})
	}
	var loadedWts []state.Worktree
	if wts, err := cl.WorktreeList(ctx); err == nil {
		items := make([]state.Worktree, 0, len(wts))
		for _, w := range wts {
			items = append(items, state.Worktree{
				ID:       w.ID,
				RepoID:   w.RepoID,
				RepoName: w.RepoName,
				Name:     w.Label(),
				Branch:   w.Branch,
				Path:     w.Path,
				HostKind: w.HostKind,
				Archived: w.ArchivedFlag(),
			})
		}
		loadedWts = items
		a.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: items})
		cur := a.Store.Snapshot().ActiveWorktreeID
		if cur == "" && len(items) > 0 {
			a.activateWorktreeInfo(items[0])
		} else if cur != "" {
			for _, it := range items {
				if it.ID == cur {
					a.activateWorktreeInfo(it)
					break
				}
			}
		}
	}
	if procs, err := cl.WorktreePS(ctx, ""); err == nil {
		agents := make([]state.AgentItem, 0, len(procs))
		for _, pr := range procs {
			id := pr.TerminalHandle
			if id == "" {
				id = pr.SessionID
			}
			agents = append(agents, state.AgentItem{
				ID:             id,
				Name:           pr.Agent,
				Provider:       pr.Agent,
				Role:           pr.Role,
				WorktreeID:     pr.WorktreeID,
				TerminalHandle: pr.TerminalHandle,
				SessionID:      pr.SessionID,
				ParentID:       pr.ParentID,
				Status:         pr.Status,
				Summary:        pr.Summary,
				Urgency:        state.ParseUrgency(pr.Status),
				UpdatedAt:      time.UnixMilli(pr.UpdatedAt),
			})
		}
		a.Store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: agents})
	}
	a.refreshPairedDevices()
	return loadedWts
}

func (a *App) activateWorktree(wtID string) {
	if wtID == "" {
		return
	}
	wt := a.Store.Snapshot().WorktreeByID[wtID]
	if wt.ID == "" {
		wt.ID = wtID
	}
	a.activateWorktreeInfo(wt)
}

func (a *App) activateWorktreeInfo(wt state.Worktree) {
	if wt.ID == "" {
		return
	}
	a.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: wt.ID})
	a.Explorer.ResetForWorktree(wt.ID, wt.Name, wt.Path)
	a.GitPanel.WorktreeID = wt.ID
	a.GitPanel.HostKind = wt.HostKind
	if a.Invalidate != nil {
		a.Invalidate()
	}
	wtID := wt.ID
	go func() {
		if cl := a.Client(); cl != nil {
			_ = cl.WorktreeActivate(context.Background(), wtID)
		}
		a.loadExplorerDir(wtID, "")
		a.refreshGitStatus(wtID)
	}()
}

func (a *App) createWorktree(repoID, name, baseBranch string) {
	cl := a.Client()
	if cl == nil {
		return
	}
	wt, err := cl.WorktreeCreate(context.Background(), orcarpc.WorktreeCreateParams{
		Repo:       repoID,
		Name:       name,
		BaseBranch: baseBranch,
	})
	if err != nil {
		a.PostToast("Create worktree failed: " + err.Error())
		return
	}
	a.RefreshInitialData(context.Background())
	if wt != nil && wt.ID != "" {
		a.activateWorktree(wt.ID)
	}
}

func (a *App) splitFocusedPane(axis splittree.Axis, wtID string) {
	newPaneID, ok := a.Layout.SplitPane(a.Layout.FocusedPaneID, axis, splittree.Tab{
		Kind:       splittree.TabTerminal,
		Title:      "Terminal",
		WorktreeID: wtID,
	})
	if ok {
		a.persistLayoutAsync()
		a.createTerminalTabAsync(newPaneID, wtID)
	}
}

func (a *App) createTerminalTabAsync(paneID, wtID string) {
	go func() {
		cl := a.Client()
		if cl == nil {
			return
		}
		params := orcarpc.TerminalCreateParams{}
		if wtID != "" {
			params.Worktree = "id:" + wtID
		}
		info, err := cl.TerminalCreate(context.Background(), params)
		if err != nil {
			a.PostToast("New terminal failed: " + err.Error())
			return
		}
		title := info.Title
		if title == "" {
			title = "Terminal"
		}
		if a.TermManager != nil && a.TermManager.attachFn != nil {
			a.TermManager.attachFn(context.Background(), info.Handle, wtID)
		}
		a.Layout.FocusedPaneID = paneID
		a.Layout.OpenOrFocusTab(splittree.Tab{
			Kind:           splittree.TabTerminal,
			Title:          title,
			WorktreeID:     wtID,
			TerminalHandle: info.Handle,
		}, nil)
		a.persistLayoutAsync()
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
}

func (a *App) createChatTabAsync(paneID, wtID string) {
	go func() {
		cl := a.Client()
		if cl == nil {
			return
		}
		res, err := cl.AgentSessionCreate(context.Background(), orcarpc.AgentSessionCreateParams{
			WorktreeID: wtID,
			Agent:      "claude",
		})
		if err != nil {
			a.PostToast("New chat failed: " + err.Error())
			return
		}
		a.Layout.FocusedPaneID = paneID
		a.openChatTab(wtID, res.SessionID, "claude", res.Title)
	}()
}

func (a *App) openChatTab(wtID, sessionID, agentID, title string) {
	if title == "" {
		title = "Chat (" + agentID + ")"
	}
	sess, exists := a.Chats[sessionID]
	if !exists {
		sess = chatpane.NewSessionState(sessionID, wtID, agentID)
		a.Chats[sessionID] = sess
		go a.streamChatSession(sess)
	}
	a.Layout.OpenOrFocusTab(splittree.Tab{
		Kind:       splittree.TabChat,
		Title:      title,
		WorktreeID: wtID,
		SessionID:  sessionID,
	}, func(t splittree.Tab) bool {
		return t.Kind == splittree.TabChat && t.SessionID == sessionID
	})
	if a.Invalidate != nil {
		a.Invalidate()
	}
}

func (a *App) streamChatSession(sess *chatpane.SessionState) {
	cl := a.Client()
	if cl == nil {
		return
	}
	if avail, err := cl.AgentSessionSubscribeAvailability(context.Background()); err == nil {
		go func() {
			for ev := range avail {
				sess.ApplyAvailabilityEvent(ev)
				if a.Invalidate != nil {
					a.Invalidate()
				}
			}
		}()
	}
	events, err := cl.AgentSessionSubscribe(context.Background(), sess.SessionID)
	if err != nil {
		return
	}
	for ev := range events {
		sess.ApplyStreamEvent(ev)
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}
}

func (a *App) sendChatMessageAsync(sessionID, text string, atts []chatpane.PendingAttachment) {
	go func() {
		cl := a.Client()
		if cl == nil {
			return
		}
		var attIDs []string
		for _, att := range atts {
			if id, err := cl.AgentSessionUploadAttachment(context.Background(), sessionID, att.Name, att.MimeType, att.Data); err == nil && id != "" {
				attIDs = append(attIDs, id)
			}
		}
		if err := cl.AgentSessionSend(context.Background(), sessionID, text, attIDs); err != nil {
			a.PostToast("Chat send failed: " + err.Error())
		}
	}()
}

func (a *App) fetchChatItemDetail(sessionID, itemID string) {
	cl := a.Client()
	if cl == nil {
		return
	}
	raw, err := cl.AgentSessionItem(context.Background(), sessionID, itemID)
	if err != nil {
		return
	}
	if sess, ok := a.Chats[sessionID]; ok {
		sess.SetToolDetail(itemID, string(raw))
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}
}

func (a *App) loadExplorerDir(wtID, dirPath string) {
	cl := a.Client()
	if cl == nil || wtID == "" {
		return
	}
	entries, err := cl.FilesReadDir(context.Background(), wtID, dirPath)
	if err != nil {
		if dirPath == "" || dirPath == "." {
			a.Explorer.SetError(err.Error())
			if a.Invalidate != nil {
				a.Invalidate()
			}
		}
		return
	}
	a.Explorer.SetEntries(dirPath, entries)
	if a.Invalidate != nil {
		a.Invalidate()
	}
}

func (a *App) openFileAsync(wtID, relPath string, line, col int) {
	go func() {
		cl := a.Client()
		if cl == nil || wtID == "" || relPath == "" {
			return
		}
		res, err := cl.FilesRead(context.Background(), wtID, relPath)
		key := wtID + ":" + relPath
		if err != nil {
			doc := &editorpane.DocState{WorktreeID: wtID, FilePath: relPath, LoadError: err.Error()}
			a.Docs[key] = doc
		} else {
			doc := editorpane.NewDocState(wtID, relPath, res.Content, res.Hash, res.MtimeMs, res.IsBinary, res.Size)
			if line > 0 || col > 0 {
				doc.GoTo(line, col)
			}
			a.Docs[key] = doc
		}
		a.Layout.OpenOrFocusTab(splittree.Tab{
			Kind:       splittree.TabEditor,
			Title:      path.Base(relPath),
			WorktreeID: wtID,
			FilePath:   relPath,
		}, func(t splittree.Tab) bool {
			return t.Kind == splittree.TabEditor && t.WorktreeID == wtID && t.FilePath == relPath
		})
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
}

func (a *App) saveEditorDoc(doc *editorpane.DocState, force bool) {
	cl := a.Client()
	if cl == nil || doc == nil || doc.State.Buffer == nil {
		return
	}
	expHash, expMtm := doc.ExpectedHash, doc.ExpectedMtm
	if force {
		expHash, expMtm = "", 0
	}
	res, err := cl.FilesWriteIfUnchanged(context.Background(), doc.WorktreeID, doc.FilePath, doc.State.Buffer.String(), expHash, expMtm)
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
	doc.MarkSaved(res.Hash, res.MtimeMs)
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

func (a *App) searchPathsAsync(query string) {
	go func() {
		cl := a.Client()
		snap := a.Store.Snapshot()
		if cl == nil || snap.ActiveWorktreeID == "" {
			return
		}
		paths, err := cl.FilesSearchPaths(context.Background(), snap.ActiveWorktreeID, query, 50)
		if err == nil {
			a.Search.QuickOpenPaths = paths
			if a.Invalidate != nil {
				a.Invalidate()
			}
		}
	}()
}

func (a *App) searchContentAsync(query string) {
	go func() {
		cl := a.Client()
		snap := a.Store.Snapshot()
		if cl == nil || snap.ActiveWorktreeID == "" || query == "" {
			return
		}
		matches, err := cl.FilesSearch(context.Background(), snap.ActiveWorktreeID, query, 100)
		if err == nil {
			a.Search.ContentMatches = matches
			if a.Invalidate != nil {
				a.Invalidate()
			}
		}
	}()
}

func (a *App) refreshGitStatus(wtID string) {
	cl := a.Client()
	if cl == nil || wtID == "" {
		return
	}
	if st, err := cl.GitStatus(context.Background(), wtID); err == nil {
		a.GitPanel.Status = st
		a.Explorer.SetGitStatus(st.Entries)
	}
	if branches, err := cl.GitLocalBranches(context.Background(), wtID); err == nil {
		a.GitPanel.Branches = branches
	}
	if a.Invalidate != nil {
		a.Invalidate()
	}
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
		_ = cl.GitStage(context.Background(), wtID, fp)
		a.refreshGitStatus(wtID)
	}
}

func (a *App) gitUnstage(wtID, fp string) {
	if cl := a.Client(); cl != nil {
		_ = cl.GitUnstage(context.Background(), wtID, fp)
		a.refreshGitStatus(wtID)
	}
}

func (a *App) gitDiscard(wtID, fp string) {
	if cl := a.Client(); cl != nil {
		_ = cl.GitDiscard(context.Background(), wtID, fp)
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

func (a *App) openSettingsModal() {
	a.Settings.Open = true
	go func() {
		cl := a.Client()
		if cl == nil {
			return
		}
		if targets, err := cl.SSHListEditableTargets(context.Background()); err == nil {
			a.Settings.SSHTargets = targets
		}
		if distros, err := cl.HostWSLListDistros(context.Background()); err == nil {
			a.Settings.WSLDistros = distros
		}
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
}

func (a *App) addSSHTarget(t orcarpc.SSHTarget) {
	if cl := a.Client(); cl != nil {
		if _, err := cl.SSHAddTarget(context.Background(), t); err != nil {
			a.PostToast("Add SSH target failed: " + err.Error())
			return
		}
		a.openSettingsModal()
	}
}

func (a *App) removeSSHTarget(id string) {
	if cl := a.Client(); cl != nil {
		_ = cl.SSHRemoveTarget(context.Background(), id)
		a.openSettingsModal()
	}
}

func (a *App) connectSSHTarget(id string) {
	if cl := a.Client(); cl != nil {
		if err := cl.SSHConnect(context.Background(), id); err != nil {
			a.PostToast("SSH connect failed: " + err.Error())
		} else {
			a.PostToast("SSH connected")
		}
	}
}

func (a *App) requestMobilePairingOffer(relay, rotate bool) {
	cl := a.Client()
	if cl == nil {
		a.Pairing.Loading = false
		a.Pairing.ErrorMsg = "orcad not connected"
		if a.Invalidate != nil {
			a.Invalidate()
		}
		return
	}
	offer, err := cl.CreateMobilePairingOffer(context.Background(), relay, rotate, "")
	if err != nil {
		a.Pairing.Loading = false
		a.Pairing.ErrorMsg = err.Error()
		if strings.Contains(err.Error(), "orcad_secret_not_sealed_by_this_host") {
			a.Store.Enqueue(state.Event{Kind: state.EventSafeStorageWarning, Warn: true})
		}
	} else {
		_ = a.Pairing.SetOffer(offer)
	}
	if a.Invalidate != nil {
		a.Invalidate()
	}
}

func (a *App) refreshPairedDevices() {
	cl := a.Client()
	if cl == nil {
		return
	}
	devs, err := cl.ListPairedDevices(context.Background())
	if err != nil {
		return
	}
	a.Pairing.Devices = devs
	mobileCount := 0
	for _, d := range devs {
		if d.Scope == "mobile" && d.LastSeenAt > 0 {
			mobileCount++
		}
	}
	rt := a.Store.Snapshot().Runtime
	rt.PairedMobiles = mobileCount
	a.Store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: rt})
}

func (a *App) restartOrcadBindMode(mode orcad.BindMode) {
	if a.Supervisor == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, err := a.Supervisor.RestartWithBindMode(ctx, mode)
	if err != nil {
		a.PostToast("Restart orcad failed: " + err.Error())
		return
	}
	if old := a.Client(); old != nil {
		_ = old.Close()
	}
	cl, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{RuntimeInfo: info})
	if err != nil {
		a.PostToast("Reconnect failed: " + err.Error())
		return
	}
	a.SetClient(cl)
	rt := a.Store.Snapshot().Runtime
	rt.Connected = true
	rt.PID = info.PID
	rt.BindHost = info.BindHost
	rt.BindMode = string(info.BindMode)
	a.Store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: rt})
	a.PostToast("orcad restarted on " + info.BindHost)
}

// HandleClientEvent processes incoming `runtime.clientEvents.subscribe` payloads.
func (a *App) HandleClientEvent(raw json.RawMessage) {
	var ev struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	if strings.Contains(string(raw), "orcad_secret_not_sealed_by_this_host") {
		a.Store.Enqueue(state.Event{Kind: state.EventSafeStorageWarning, Warn: true})
	}
	switch ev.Type {
	case "settingsChanged", "workspaceMetadataSet", "agentOrchestrationChanged":
		go a.RefreshInitialData(context.Background())
	}
}
