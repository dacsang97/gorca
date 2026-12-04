package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/explorer"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/icons"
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
	Store          *state.Store
	Supervisor     *orcad.Supervisor
	Layout         *splittree.Layout
	LayoutPath     string
	BaseLayoutPath string
	Invalidate     func()
	OpenSafeURL    func(url string)
	CopyText       func(text string)
	BrowseFolder   func() (string, error)
	OnSwitchRemote func(id string)

	mu            sync.RWMutex
	client        *orcarpc.Client
	pendingToasts []string
	wakingTabs    map[string]bool

	AddPathModalOpen bool
	AddPathInput     string
	NewMenuOpen      bool
	NewMenuPaneID    string

	Sidebar   *sidebar.State
	Palette   command.State
	Explorer  *explorer.TreeState
	Search    *explorer.SearchState
	GitPanel  *gitpane.PanelState
	Settings  *settings.State
	Pairing   *pairing.State
	RightTab  RightPanelTab
	ThemeMode theme.Mode

	TermManager    *TerminalAdapter
	BrowserManager *BrowserAdapter
	Migration      *MigrationModalState
	Browsers       map[string]*browserpane.State
	Chats          map[string]*chatpane.SessionState
	Docs           map[string]*editorpane.DocState
	Diffs          map[string]*gitpane.DiffReviewState
	Comments       map[string][]gitpane.ReviewComment
}

// TerminalAdapter decouples headless shell tests (which don't load libghostty-vt)
// from live desktop terminal sessions.
type TerminalAdapter struct {
	Render   func(c *ui.Context, handle string, pal theme.Palette, onRetry, onNewTerm func())
	Status   func(handle string) (connected bool, attaching bool, errMsg string)
	Attach   func(ctx context.Context, handle, worktreeID string)
	Detach   func(handle string)
	ClearErr func(handle string)
}

func NewApp(store *state.Store, sup *orcad.Supervisor, layoutPath string) *App {
	layout, err := splittree.LoadLayout(layoutPath)
	if err != nil {
		layout = splittree.NewDefaultLayout()
	}
	return &App{
		Store:          store,
		Supervisor:     sup,
		Layout:         layout,
		LayoutPath:     layoutPath,
		BaseLayoutPath: layoutPath,
		Sidebar:        sidebar.NewState(),
		Explorer:       explorer.NewTreeState(),
		Search:         &explorer.SearchState{},
		GitPanel:       gitpane.NewPanelState(),
		Settings:       settings.NewState(),
		Pairing:        pairing.NewState(),
		RightTab:       RightTabFiles,
		ThemeMode:      theme.ModeDark,
		Migration:      &MigrationModalState{},
		Browsers:       make(map[string]*browserpane.State),
		Chats:          make(map[string]*chatpane.SessionState),
		Docs:           make(map[string]*editorpane.DocState),
		Diffs:          make(map[string]*gitpane.DiffReviewState),
		Comments:       make(map[string][]gitpane.ReviewComment),
		wakingTabs:     make(map[string]bool),
	}
}

func (a *App) SetTerminalAdapter(adapter TerminalAdapter) {
	a.TermManager = &adapter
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

// UpdateTerminalTitle syncs OSC title changes from a live PTY into its open tab.
func (a *App) UpdateTerminalTitle(handle, title string) {
	title = strings.TrimSpace(title)
	if handle == "" || title == "" {
		return
	}
	for _, pane := range a.Layout.AllWorkspacePanes() {
		for i := range pane.Tabs {
			if pane.Tabs[i].Kind == splittree.TabTerminal && pane.Tabs[i].TerminalHandle == handle {
				pane.Tabs[i].Title = title
			}
		}
	}
	if a.Invalidate != nil {
		a.Invalidate()
	}
}

// OpenTerminalFileLink resolves a clicked file link (e.g. `cmd/main.go:42:5`) via files.resolveTerminalPath
// and opens it in an Editor tab at the exact line & column.
func (a *App) OpenTerminalFileLink(wtID, rawLink string) {
	go func() {
		cl := a.Client()
		if cl == nil || rawLink == "" {
			return
		}
		if wtID == "" {
			wtID = a.Store.Snapshot().ActiveWorktreeID
		}
		if wtID == "" {
			return
		}
		pathPart, line, col := splitLinkLineCol(rawLink)
		res, err := cl.FilesResolveTerminalPath(context.Background(), wtID, pathPart)
		if err != nil || res == nil || !res.Exists || res.IsDirectory {
			return
		}
		rel := res.RelativePath
		if rel == "" {
			rel = pathPart
		}
		targetWT := wtID
		if res.Worktree != "" {
			targetWT = strings.TrimPrefix(res.Worktree, "id:")
		}
		a.openFileAsync(targetWT, rel, max(line-1, 0), max(col-1, 0))
	}()
}

func splitLinkLineCol(raw string) (string, int, int) {
	parts := strings.Split(raw, ":")
	if len(parts) >= 3 {
		if l, err1 := strconv.Atoi(parts[len(parts)-2]); err1 == nil {
			if col, err2 := strconv.Atoi(parts[len(parts)-1]); err2 == nil {
				return strings.Join(parts[:len(parts)-2], ":"), l, col
			}
		}
	}
	if len(parts) >= 2 {
		if l, err := strconv.Atoi(parts[len(parts)-1]); err == nil {
			return strings.Join(parts[:len(parts)-1], ":"), l, 0
		}
	}
	return raw, 0, 0
}

// HandleAppShortcut routes allowed Cmd/Ctrl shortcuts intercepted while focus is inside a terminal.
func (a *App) HandleAppShortcut(mods ui.Modifiers, key ui.Key) bool {
	if mods&ui.Cmd == 0 {
		return false
	}
	snap := a.Store.Snapshot()
	shift := mods&ui.Shift != 0
	switch key {
	case ui.KeyK:
		a.Palette.Open = !a.Palette.Open
	case ui.KeyP:
		if shift {
			a.Palette.Open = !a.Palette.Open
		} else {
			a.Search.QuickOpenVisible = true
			a.searchPathsAsync(a.Search.QuickOpenQuery)
		}
	case ui.KeyO:
		a.triggerBrowseProjectFolder()
	case ui.KeyT:
		a.createTerminalTabAsync(a.Layout.FocusedPaneID, snap.ActiveWorktreeID)
	case ui.KeyW:
		a.closeActiveTab()
	case ui.KeyD:
		if shift {
			a.splitFocusedPane(splittree.AxisVertical, snap.ActiveWorktreeID)
		} else {
			a.splitFocusedPane(splittree.AxisHorizontal, snap.ActiveWorktreeID)
		}
	case ui.KeyF:
		if shift {
			a.Layout.RightPanelVisible = true
			a.RightTab = RightTabSearch
		} else {
			return false // let terminalpane handle Cmd+F scrollback find
		}
	case ui.KeyB, ui.KeyBackslash:
		a.Layout.SidebarCollapsed = !a.Layout.SidebarCollapsed
		a.persistLayoutAsync()
	case ui.KeyComma:
		a.openSettingsModal()
	default:
		return false
	}
	if a.Invalidate != nil {
		a.Invalidate()
	}
	return true
}

// View is the root ui.View builder executed on the MyGo main UI goroutine at native VSync (60/120 Hz).
// Layout follows Herdr-App's calm "Sheet on Chrome" architecture:
//   - Outer darker chrome frame (BgChrome) containing the Left Sidebar (Spaces + Agents + Footer)
//     and a single sleek 44px top bar on the right.
//   - Floating rounded content sheet (BgPanel, 10px radius, 8px right/bottom margin) containing
//     the recursive split-tree workbench and collapsible right Files/Changes/Search drawer.
//   - Zero permanent bottom status bar.
func (a *App) View(c *ui.Context) {
	snap := a.Store.Drain()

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
	c.SetTheme(pal.UITheme())

	a.handleGlobalShortcuts(c, snap)

	ui.Row(c).Fill().Background(pal.BgChrome).Children(func() {
		if a.Layout.SidebarCollapsed {
			sidebar.Render(c, a.Sidebar, snap, &a.Layout.SidebarSplitY, true, a.sidebarCallbacks(snap, pal))
			a.renderRightChromeAndSheet(c, snap, pal)
		} else {
			c.Key("gorca-main-hsplit")
			sp := ui.Split(c, &a.Layout.SidebarWidth,
				func() {
					sidebar.Render(c, a.Sidebar, snap, &a.Layout.SidebarSplitY, false, a.sidebarCallbacks(snap, pal))
				},
				func() {
					a.renderRightChromeAndSheet(c, snap, pal)
				},
			).SplitLimits(ui.SplitLimits{FirstMin: 200, SecondMin: 420}).Fill()
			if sp.Changed() {
				a.persistLayoutAsync()
			}
		}
	})

	// Modals & Command Palette
	if chosenID, ok := command.Palette(c, &a.Palette, buildCommandPaletteItems(snap)); ok {
		a.dispatchCommand(chosenID, snap)
	}

	a.renderNewMenuModal(c, snap, pal)
	a.renderAddPathModal(c, pal)
	a.renderMigrationAndProfileModals(c, pal)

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
			if mygo.App.IsReady() {
				switch mode {
				case theme.ModeDark:
					mygo.Theme.SetSource(mygo.ThemeDark)
				case theme.ModeLight:
					mygo.Theme.SetSource(mygo.ThemeLight)
				default:
					mygo.Theme.SetSource(mygo.ThemeSystem)
				}
			}
			a.persistThemeSettingAsync(mode)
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
		OnSwitchRemote: func(id string) {
			if a.OnSwitchRemote != nil {
				a.OnSwitchRemote(id)
			}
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
	if c.Shortcut(ui.Cmd, ui.KeyK) || c.Shortcut(ui.Cmd|ui.Shift, ui.KeyP) {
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
	if c.Shortcut(ui.Cmd, ui.KeyW) {
		a.closeActiveTab()
	}
	if c.Shortcut(ui.Cmd, ui.KeyD) {
		a.splitFocusedPane(splittree.AxisHorizontal, snap.ActiveWorktreeID)
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyD) {
		a.splitFocusedPane(splittree.AxisVertical, snap.ActiveWorktreeID)
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyEnter) {
		a.Layout.ToggleZoom(a.Layout.FocusedPaneID)
	}
	if c.Shortcut(ui.Cmd, ui.KeyB) || c.Shortcut(ui.Cmd, ui.KeyBackslash) {
		a.Layout.SidebarCollapsed = !a.Layout.SidebarCollapsed
		a.persistLayoutAsync()
	}
	if c.Shortcut(ui.Cmd, ui.KeyComma) {
		a.openSettingsModal()
	}
}

func (a *App) closeRemoteTabAsync(removed splittree.Tab) {
	cl := a.Client()
	if cl == nil {
		return
	}
	wtID := removed.WorktreeID
	if wtID == "" {
		wtID = a.Store.Snapshot().ActiveWorktreeID
	}
	tabID := removed.RemoteTabID
	if tabID == "" && removed.Kind == splittree.TabChat {
		tabID = removed.SessionID
	}
	if tabID == "" && removed.Kind == splittree.TabTerminal {
		tabID = removed.TerminalHandle
	}
	handle := removed.TerminalHandle
	go func() {
		if wtID != "" && tabID != "" {
			_ = cl.SessionTabsClose(context.Background(), wtID, tabID)
		} else if handle != "" {
			_ = cl.TerminalClose(context.Background(), handle)
		}
	}()
}

func (a *App) closeActiveTab() {
	pane := a.Layout.FindPane(a.Layout.FocusedPaneID)
	if pane == nil || len(pane.Tabs) == 0 || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
		return
	}
	if removed, ok := a.Layout.CloseTab(pane.PaneID, pane.ActiveTab); ok {
		if removed.Kind == splittree.TabTerminal && removed.TerminalHandle != "" && a.TermManager != nil && a.TermManager.Detach != nil {
			a.TermManager.Detach(removed.TerminalHandle)
		}
		if removed.Kind == splittree.TabBrowser && a.BrowserManager != nil && a.BrowserManager.Close != nil {
			a.BrowserManager.Close(browserStateKey(removed))
		}
		a.closeRemoteTabAsync(removed)
		a.persistLayoutAsync()
	}
}

func (a *App) renderRightChromeAndSheet(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	ui.Column(c).Fill().Background(p.BgChrome).PaddingRight(8).PaddingBottom(8).Children(func() {
		// 1. Single sleek 44px chrome top bar (Herdr style: active space context + quick new + right panel toggles)
		a.renderSheetTopBar(c, snap, p)

		// 2. Floating rounded content sheet (10px radius, subtle 1px border over darker BgChrome)
		ui.Column(c).
			Fill().
			Background(p.BgPanel).
			Radius(10).
			Border(1, p.BorderSubtle).
			Children(func() {
				// Surface connection error cleanly inside sheet only when disconnected with an error
				if !snap.Runtime.Connected && snap.Runtime.LastError != "" {
					ui.Row(c).FillWidth().PaddingX(14).PaddingY(7).Gap(8).Background(p.DangerSoft).Children(func() {
						ui.Text(c, "⚠ "+snap.Runtime.LastError).FontSize(11).TextColor(p.Danger).SingleLine().FillWidth()
						if ui.Button(c, "Runtime Info").Clicked() {
							a.Settings.ActiveTab = settings.TabRuntime
							a.openSettingsModal()
						}
					})
					theme.HDivider(c, p.BorderSubtle)
				}

				if a.Layout.RightPanelVisible {
					c.Key("gorca-right-hsplit")
					sp := ui.SplitPercent(c, &a.Layout.RightPanelSplit,
						func() { a.renderWorkbench(c, snap, p) },
						func() { a.renderRightPanel(c, snap, p) },
					).SplitLimits(ui.SplitLimits{FirstMin: 360, SecondMin: 240}).Fill()
					if sp.Changed() {
						a.persistLayoutAsync()
					}
				} else {
					a.renderWorkbench(c, snap, p)
				}
			})
	})
}

func (a *App) renderSheetTopBar(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	ui.Row(c).FillWidth().Height(44).PaddingLeft(6).PaddingRight(4).Gap(6).Background(p.BgChrome).DragWindow().Children(func() {
		// Active space breadcrumb pill (click to open folder / switch space)
		wt, hasWT := snap.WorktreeByID[snap.ActiveWorktreeID]
		spaceLabel := "Open Project Folder…"
		branchLabel := ""
		if hasWT {
			spaceLabel = wt.Name
			if wt.RepoName != "" && wt.RepoName != wt.Name {
				spaceLabel = wt.RepoName + " / " + wt.Name
			}
			if spaceLabel == "" && wt.Path != "" {
				spaceLabel = filepath.Base(wt.Path)
			}
			br := cleanBranchRef(wt.Branch)
			if br != "" && br != spaceLabel && br != wt.Name {
				branchLabel = br
			}
		}

		spaceBtn := ui.ButtonBase(c).PaddingX(9).PaddingY(5).Radius(7)
		if spaceBtn.Hovered() {
			spaceBtn.Background(p.BgHover)
		}
		spaceBtn.Children(func() {
			ui.Row(c).Gap(6).Children(func() {
				if hasWT {
					ui.Box(c).Width(8).Height(8).Radius(2).Background(p.Accent)
					ui.Text(c, spaceLabel).FontSize(12.5).FontWeight(600).TextColor(p.TextPrimary).SingleLine()
					if branchLabel != "" {
						ui.Text(c, "⎇ "+branchLabel).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
					}
				} else {
					ui.Text(c, "+ Open Project Folder…").FontSize(12).FontWeight(500).TextColor(p.Accent)
				}
			})
		})
		if spaceBtn.Clicked() {
			if hasWT {
				a.Palette.Open = true
			} else {
				a.triggerBrowseProjectFolder()
			}
		}

		// Quick "+ Terminal", "+ Browser" & "+ Chat" buttons right beside the space label
		if chromeGhostBtn(c, "+ Terminal", p) {
			a.createTerminalTabAsync(a.Layout.FocusedPaneID, snap.ActiveWorktreeID)
		}
		if chromeGhostBtn(c, "🌐 Browser", p) {
			a.createBrowserTabAsync(a.Layout.FocusedPaneID, snap.ActiveWorktreeID)
		}
		if chromeGhostBtn(c, "✦ Chat", p) {
			a.createChatTabAsync(a.Layout.FocusedPaneID, snap.ActiveWorktreeID)
		}
		a.mu.RLock()
		profCount := len(a.Migration.Profiles)
		activeProf := a.Migration.ActiveProfileID
		a.mu.RUnlock()
		if profCount > 0 {
			if chromeGhostBtn(c, "👤 "+activeProf, p) {
				a.mu.Lock()
				a.Migration.SwitcherOpen = true
				a.mu.Unlock()
			}
		}

		ui.Box(c).FillWidth()

		// Herdr-style right panel toggles: Files | Changes (N) | Search
		changesCount := 0
		if a.GitPanel.Status != nil {
			changesCount = len(a.GitPanel.Status.Entries)
		}
		filesActive := a.Layout.RightPanelVisible && a.RightTab == RightTabFiles
		if drawerTogglePill(c, "Files", 0, filesActive, p) {
			if filesActive {
				a.Layout.RightPanelVisible = false
			} else {
				a.Layout.RightPanelVisible = true
				a.RightTab = RightTabFiles
			}
			a.persistLayoutAsync()
		}

		changesActive := a.Layout.RightPanelVisible && a.RightTab == RightTabGit
		if drawerTogglePill(c, "Changes", changesCount, changesActive, p) {
			if changesActive {
				a.Layout.RightPanelVisible = false
			} else {
				a.Layout.RightPanelVisible = true
				a.RightTab = RightTabGit
				go a.refreshGitStatus(snap.ActiveWorktreeID)
			}
			a.persistLayoutAsync()
		}

		searchActive := a.Layout.RightPanelVisible && a.RightTab == RightTabSearch
		if drawerTogglePill(c, "Search", 0, searchActive, p) {
			if searchActive {
				a.Layout.RightPanelVisible = false
			} else {
				a.Layout.RightPanelVisible = true
				a.RightTab = RightTabSearch
			}
			a.persistLayoutAsync()
		}
	})
}

func chromeGhostBtn(c *ui.Context, label string, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(8).PaddingY(5).Radius(7)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(p.TextSecondary)
	})
	return b.Clicked()
}

func drawerTogglePill(c *ui.Context, label string, badge int, active bool, p theme.Palette) bool {
	b := ui.ButtonBase(c).Height(28).PaddingX(10).Radius(7)
	txtCol := p.TextSecondary
	if active {
		b.Background(p.BgActive)
		txtCol = p.TextPrimary
	} else if b.Hovered() {
		b.Background(p.BgHover)
		txtCol = p.TextPrimary
	}
	b.Children(func() {
		ui.Row(c).Gap(5).Children(func() {
			ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(txtCol)
			if badge > 0 {
				ui.Box(c).PaddingX(5).PaddingY(1).Radius(4).Background(p.AccentSoft).Children(func() {
					ui.Text(c, strconv.Itoa(badge)).FontSize(10).FontWeight(600).TextColor(p.Accent)
				})
			}
		})
	})
	return b.Clicked()
}

func (a *App) sidebarCallbacks(snap state.Snapshot, p theme.Palette) sidebar.Callbacks {
	return sidebar.Callbacks{
		Palette: p,
		OnOpenPalette: func() {
			a.Palette.Open = true
		},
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
				if a.TermManager != nil && a.TermManager.Attach != nil {
					a.TermManager.Attach(context.Background(), ag.TerminalHandle, ag.WorktreeID)
				}
			} else if ag.SessionID != "" {
				a.openChatTab(ag.WorktreeID, ag.SessionID, 1, ag.Provider, ag.Name)
			}
		},
		OnToggleCollapse: func() {
			a.Layout.SidebarCollapsed = !a.Layout.SidebarCollapsed
			a.persistLayoutAsync()
		},
		OnSplitChanged: a.persistLayoutAsync,
		OnCycleHostFilter: func() {
			order := []string{"", "local", "ssh", "wsl"}
			next := ""
			for i, k := range order {
				if k == snap.HostFilter {
					next = order[(i+1)%len(order)]
					break
				}
			}
			a.Store.Enqueue(state.Event{Kind: state.EventHostFilterSet, HostFilter: next})
		},
		OnOpenPairing: func() {
			a.Pairing.Open = true
			a.Pairing.Loading = true
			go a.requestMobilePairingOffer(true, false)
			go a.refreshPairedDevices()
		},
		OnOpenSettings: a.openSettingsModal,
	}
}

func (a *App) renderWorkbench(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	multiPane := a.Layout.Root != nil && a.Layout.Root.IsSplit && a.Layout.ZoomedPaneID == ""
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
			var ctxTail string
			if len(leaf.Tabs) > 0 && leaf.ActiveTab >= 0 && leaf.ActiveTab < len(leaf.Tabs) {
				if wt, ok := snap.WorktreeByID[leaf.Tabs[leaf.ActiveTab].WorktreeID]; ok {
					ctxTail = wt.Name
					br := cleanBranchRef(wt.Branch)
					if br != "" && br != "main" && br != "master" && br != wt.Name {
						ctxTail += " · " + br
					}
				}
			}

			tabstrip.Render(c, leaf, focused, a.Layout.ZoomedPaneID == leaf.PaneID, tabstrip.Callbacks{
				Palette:     p,
				ContextTail: ctxTail,
				MultiPane:   multiPane,
				OnSelect: func(paneID string, idx int) {
					if lp := a.Layout.FindPane(paneID); lp != nil {
						lp.ActiveTab = idx
						a.Layout.FocusedPaneID = paneID
						if idx >= 0 && idx < len(lp.Tabs) {
							tab := lp.Tabs[idx]
							a.activateTabContentAsync(tab)
							if tab.RemoteTabID != "" && tab.WorktreeID != "" {
								if cl := a.Client(); cl != nil {
									go func(wtID, tabID, leafID string) {
										_, _ = cl.SessionTabsActivate(context.Background(), wtID, tabID, leafID)
									}(tab.WorktreeID, tab.RemoteTabID, tab.LeafID)
								}
							}
						}
					}
				},
				OnClose: func(paneID string, idx int) {
					if removed, ok := a.Layout.CloseTab(paneID, idx); ok {
						if removed.Kind == splittree.TabTerminal && removed.TerminalHandle != "" && a.TermManager != nil && a.TermManager.Detach != nil {
							a.TermManager.Detach(removed.TerminalHandle)
						}
						if removed.Kind == splittree.TabBrowser && a.BrowserManager != nil && a.BrowserManager.Close != nil {
							a.BrowserManager.Close(browserStateKey(removed))
						}
						a.closeRemoteTabAsync(removed)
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
				OnNewMenu: func(paneID string) {
					a.NewMenuPaneID = paneID
					a.NewMenuOpen = true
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
				a.renderWelcomeWorkbench(c, snap, leaf.PaneID, p)
				return
			}

			tab := leaf.Tabs[leaf.ActiveTab]
			switch tab.Kind {
			case splittree.TabTerminal:
				if tab.SavedOnly {
					ui.Column(c).Fill().Padding(24).Gap(10).Children(func() {
						ui.Text(c, "This terminal is still separate from GOrca.").FontSize(13).TextColor(p.TextMuted)
						if welcomeActionRow(c, "New Terminal", "Start a separate shell in this workspace", "⌘T", true, p) {
							a.createTerminalTabAsync(leaf.PaneID, tab.WorktreeID)
						}
					})
					return
				}
				if a.TermManager != nil && a.TermManager.Render != nil && tab.TerminalHandle != "" {
					if a.TermManager.Status != nil && a.TermManager.Attach != nil && a.Client() != nil {
						connected, attaching, errMsg := a.TermManager.Status(tab.TerminalHandle)
						if !connected && !attaching && errMsg == "" {
							a.TermManager.Attach(context.Background(), tab.TerminalHandle, tab.WorktreeID)
						}
					}
					handle := tab.TerminalHandle
					wtID := tab.WorktreeID
					paneID := leaf.PaneID
					a.TermManager.Render(c, handle, p,
						func() {
							if a.TermManager.ClearErr != nil {
								a.TermManager.ClearErr(handle)
							}
							if a.TermManager.Attach != nil {
								a.TermManager.Attach(context.Background(), handle, wtID)
							}
						},
						func() {
							a.createTerminalTabAsync(paneID, wtID)
						},
					)
				} else if tab.RemoteTabID != "" && tab.WorktreeID != "" && a.TermManager != nil && a.TermManager.Render != nil {
					a.wakeSessionTabAsync(tab)
					wtID := tab.WorktreeID
					paneID := leaf.PaneID
					a.TermManager.Render(c, "", p,
						func() { a.wakeSessionTabAsync(tab) },
						func() { a.createTerminalTabAsync(paneID, wtID) },
					)
				} else {
					a.renderWelcomeWorkbench(c, snap, leaf.PaneID, p)
				}

			case splittree.TabChat:
				sess := a.Chats[tab.SessionID]
				chatpane.Render(c, sess, chatpane.Callbacks{
					Palette: p,
					OnSend:  a.sendChatMessageAsync,
					OnCancel: func(sessionID string) {
						fence := a.chatFence(sessionID)
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionCancel(context.Background(), sessionID, fence)
							}
						}()
					},
					OnSetOption: func(sessionID, key string, val any) {
						fence := a.chatFence(sessionID)
						valStr := fmt.Sprint(val)
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionSetOption(context.Background(), sessionID, fence, key, valStr)
							}
						}()
					},
					OnFetchItem: func(sessionID, itemID string) {
						go a.fetchChatItemDetail(sessionID, itemID)
					},
					OnRespondApprove: func(sessionID, reqID, decision string) {
						fence := a.chatFence(sessionID)
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionRespondToApproval(context.Background(), sessionID, fence, reqID, 1, decision)
							}
						}()
					},
					OnRespondAnswer: func(sessionID, reqID, ans string) {
						fence := a.chatFence(sessionID)
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionRespondToQuestion(context.Background(), sessionID, fence, reqID, 1, []orcarpc.QuestionAnswer{
									{QuestionID: reqID, OptionIDs: []string{}, Other: ans},
								})
							}
						}()
					},
					OnRewind: func(sessionID, turnID string) {
						fence := a.chatFence(sessionID)
						go func() {
							if cl := a.Client(); cl != nil {
								_ = cl.AgentSessionRewind(context.Background(), sessionID, fence, turnID, "")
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

			case splittree.TabBrowser:
				bState := a.ensureBrowserTabState(tab)
				bKey := browserStateKey(tab)
				browserpane.Render(c, bState, browserpane.Callbacks{
					Palette: p,
					OnNavigate: func(nextURL string) {
						leaf.Tabs[leaf.ActiveTab].URL = nextURL
						if a.BrowserManager != nil && a.BrowserManager.Navigate != nil {
							a.BrowserManager.Navigate(bKey, nextURL)
						}
						if tab.RemoteTabID != "" && tab.WorktreeID != "" {
							go func(wtID, tabID, u, activePg string) {
								if cl := a.Client(); cl != nil {
									_ = cl.SessionTabsUpdateBrowser(context.Background(), wtID, tabID, u, "", activePg)
								}
							}(tab.WorktreeID, tab.RemoteTabID, nextURL, bState.ActivePageID)
						}
						a.persistLayoutAsync()
					},
					OnSelectPage: func(pg splittree.BrowserPage) {
						leaf.Tabs[leaf.ActiveTab].ActivePageID = pg.ID
						leaf.Tabs[leaf.ActiveTab].URL = pg.URL
						leaf.Tabs[leaf.ActiveTab].DocFilePath = pg.DocFilePath
						if pg.DocFilePath != "" {
							a.ensureBrowserTabState(leaf.Tabs[leaf.ActiveTab])
						} else if pg.URL != "" && a.BrowserManager != nil && a.BrowserManager.Navigate != nil {
							a.BrowserManager.Navigate(bKey, pg.URL)
						}
						if tab.RemoteTabID != "" && tab.WorktreeID != "" {
							go func(wtID, tabID, u, pageID string) {
								if cl := a.Client(); cl != nil {
									_ = cl.SessionTabsUpdateBrowser(context.Background(), wtID, tabID, u, "", pageID)
								}
							}(tab.WorktreeID, tab.RemoteTabID, pg.URL, pg.ID)
						}
						a.persistLayoutAsync()
					},
					OnOpenExternal: a.OpenSafeURL,
					RenderWebView: func(c *ui.Context, key, url string) bool {
						if a.BrowserManager != nil && a.BrowserManager.Render != nil {
							return a.BrowserManager.Render(c, key, url)
						}
						return false
					},
				})
			}
		},
	})
}

func (a *App) renderWelcomeWorkbench(c *ui.Context, snap state.Snapshot, paneID string, p theme.Palette) {
	ui.Column(c).Fill().Padding(32).Background(p.BgPanel).Children(func() {
		ui.Box(c).FillHeight()
		ui.Row(c).FillWidth().Children(func() {
			ui.Box(c).FillWidth()
			ui.Column(c).
				Width(420).
				Padding(22).
				Radius(11).
				Background(p.BgSurface).
				Border(1, p.BorderSubtle).
				Gap(12).
				Children(func() {
					ui.Row(c).FillWidth().Gap(12).Children(func() {
						if logo := icons.BrandLogo(); logo != nil {
							ui.Image(c, logo).Size(44, 44)
						}
						ui.Column(c).FillWidth().Gap(3).Children(func() {
							title := "GOrca"
							if wt, ok := snap.WorktreeByID[snap.ActiveWorktreeID]; ok && wt.Name != "" {
								title = wt.Name
							}
							ui.Text(c, title).FontSize(17).FontWeight(600).TextColor(p.TextPrimary)
							sub := "Native GPU terminal & agent workbench"
							if wt, ok := snap.WorktreeByID[snap.ActiveWorktreeID]; ok && wt.Path != "" {
								sub = wt.Path
							}
							ui.Text(c, sub).FontSize(11.5).TextColor(p.TextMuted).SingleLine()
						})
					})
					theme.HDivider(c, p.BorderSubtle)
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						if welcomeActionRow(c, "New Terminal", "Launch live shell in active space", "⌘T", true, p) {
							a.createTerminalTabAsync(paneID, snap.ActiveWorktreeID)
						}
						if welcomeActionRow(c, "Open Project Folder…", "Add a local git repo or directory", "⌘O", false, p) {
							a.triggerBrowseProjectFolder()
						}
						if welcomeActionRow(c, "New Agent Chat", "Structured Claude, Codex & ACP session", "✦", false, p) {
							a.createChatTabAsync(paneID, snap.ActiveWorktreeID)
						}
						if welcomeActionRow(c, "Quick Open File", "Fuzzy jump to any file in space", "⌘P", false, p) {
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
	b := ui.ButtonBase(c).FillWidth().PaddingX(12).PaddingY(9).Radius(8)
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
			ui.Column(c).FillWidth().Gap(1).Children(func() {
				col := p.TextPrimary
				if primary {
					col = p.Accent
				}
				ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(col)
				ui.Text(c, desc).FontSize(11).TextColor(p.TextMuted)
			})
			ui.Box(c).PaddingX(6).PaddingY(3).Radius(4).Background(p.BgBadge).Children(func() {
				ui.Text(c, hint).FontSize(10).FontWeight(600).TextColor(p.TextSecondary)
			})
		})
	})
	return b.Clicked()
}

func (a *App) renderNewMenuModal(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	if !a.NewMenuOpen {
		return
	}
	paneID := a.NewMenuPaneID
	if paneID == "" {
		paneID = a.Layout.FocusedPaneID
	}
	ui.Modal(c, &a.NewMenuOpen, func() {
		ui.Column(c).Width(320).Padding(10).Gap(4).Background(p.BgSurface).Border(1, p.BorderStrong).Radius(10).Children(func() {
			ui.Text(c, "New").FontSize(11).FontWeight(600).TextColor(p.TextMuted).PaddingX(8).PaddingY(4)
			if menuActionRow(c, ">_  Terminal", "⌘T", p) {
				a.NewMenuOpen = false
				a.createTerminalTabAsync(paneID, snap.ActiveWorktreeID)
			}
			if menuActionRow(c, "✦  Agent Chat (Claude / Codex)", "", p) {
				a.NewMenuOpen = false
				a.createChatTabAsync(paneID, snap.ActiveWorktreeID)
			}
			theme.HDivider(c, p.BorderSubtle)
			if menuActionRow(c, "◫  Split Pane Right", "⌘D", p) {
				a.NewMenuOpen = false
				a.Layout.FocusedPaneID = paneID
				a.splitFocusedPane(splittree.AxisHorizontal, snap.ActiveWorktreeID)
			}
			if menuActionRow(c, "⬓  Split Pane Down", "⌘⇧D", p) {
				a.NewMenuOpen = false
				a.Layout.FocusedPaneID = paneID
				a.splitFocusedPane(splittree.AxisVertical, snap.ActiveWorktreeID)
			}
			theme.HDivider(c, p.BorderSubtle)
			if menuActionRow(c, "▸  Open Project Folder…", "⌘O", p) {
				a.NewMenuOpen = false
				a.triggerBrowseProjectFolder()
			}
		})
	})
}

func menuActionRow(c *ui.Context, label, shortcut string, p theme.Palette) bool {
	b := ui.ButtonBase(c).FillWidth().Height(32).PaddingX(10).Radius(7)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Row(c).Fill().Gap(8).Children(func() {
			ui.Text(c, label).FontSize(12.5).TextColor(p.TextPrimary).SingleLine().FillWidth()
			if shortcut != "" {
				ui.Text(c, shortcut).FontSize(10.5).TextColor(p.TextMuted)
			}
		})
	})
	return b.Clicked()
}

func (a *App) renderAddPathModal(c *ui.Context, p theme.Palette) {
	if !a.AddPathModalOpen {
		return
	}
	ui.Modal(c, &a.AddPathModalOpen, func() {
		ui.Column(c).Width(460).Padding(18).Gap(12).Background(p.BgSurface).Border(1, p.BorderStrong).Radius(10).Children(func() {
			ui.Text(c, "Open Project Folder").FontSize(15).FontWeight(600).TextColor(p.TextPrimary)
			ui.Text(c, "Enter an absolute path to a local git repository or directory.").FontSize(11).TextColor(p.TextMuted)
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

func (a *App) renderRightPanel(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	ui.Row(c).Fill().Background(p.BgPanel).Children(func() {
		theme.VDivider(c, p.BorderSubtle)
		ui.Column(c).Fill().Children(func() {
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
								if err := cl.FilesCreateFile(context.Background(), wtID, relPath, ""); err != nil {
									a.PostToast("Create file failed: " + err.Error())
									return
								}
								dir := path.Dir(relPath)
								if dir == "." {
									dir = ""
								}
								a.loadExplorerDir(wtID, dir)
								a.openFileAsync(wtID, relPath, 0, 0)
							}
						}()
					},
					OnCreateDir: func(wtID, relPath string) {
						go func() {
							if cl := a.Client(); cl != nil {
								if err := cl.FilesCreateDir(context.Background(), wtID, relPath); err != nil {
									a.PostToast("Create folder failed: " + err.Error())
									return
								}
								dir := path.Dir(relPath)
								if dir == "." {
									dir = ""
								}
								a.loadExplorerDir(wtID, dir)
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
								if err := cl.GitPull(context.Background(), wtID); err != nil {
									a.PostToast("Pull failed: " + err.Error())
								} else {
									a.PostToast("Pulled successfully")
									a.refreshGitStatus(wtID)
								}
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
					OnSearchContent: a.searchContentAsync,
					OnOpenFileAtLine: func(relPath string, line, col int) {
						a.openFileAsync(snap.ActiveWorktreeID, relPath, line, col)
					},
				})
			}
		})
	})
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
		msg := "orcad is not connected yet"
		if errText := a.Store.Snapshot().Runtime.LastError; errText != "" {
			msg = "orcad offline: " + errText
		}
		a.PostToast(msg)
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
	a.refreshProfilesAndSettings(ctx, cl)
	repoNameByID := make(map[string]string)
	if repos, err := cl.RepoList(ctx); err == nil {
		projs := make([]state.Project, 0, len(repos))
		for _, r := range repos {
			lbl := r.Label()
			repoNameByID[r.ID] = lbl
			projs = append(projs, state.Project{
				ID:        r.ID,
				Name:      lbl,
				Path:      r.Path,
				HostKind:  r.DerivedHostKind(),
				HostLabel: r.HostLabel,
			})
		}
		a.Store.Enqueue(state.Event{Kind: state.EventProjectsReplaced, Projects: projs})
	}
	a.syncAllWorktreeSessionTabs(ctx, cl)
	a.reconcileRestoredTerminals(ctx, cl)

	var loadedWts []state.Worktree
	if wts, err := cl.WorktreeList(ctx); err == nil {
		items := make([]state.Worktree, 0, len(wts))
		for _, w := range wts {
			repoName := w.RepoName
			if repoName == "" {
				repoName = repoNameByID[w.RepoID]
			}
			items = append(items, state.Worktree{
				ID:               w.ID,
				RepoID:           w.RepoID,
				RepoName:         repoName,
				Name:             w.Label(),
				Branch:           cleanBranchRef(w.Branch),
				Path:             w.Path,
				HostKind:         w.DerivedHostKind(),
				ParentWorktreeID: w.ParentWorktreeID,
				IsMain:           w.IsMainWorktree,
				Archived:         w.ArchivedFlag(),
			})
		}
		loadedWts = items
		a.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: items})
		cur := a.Store.Snapshot().ActiveWorktreeID
		if cur == "" && len(items) > 0 {
			for _, it := range items {
				if !it.Archived {
					a.activateWorktreeInfo(it)
					break
				}
			}
		} else if cur != "" {
			found := false
			for _, it := range items {
				if it.ID == cur {
					found = true
					if a.Explorer.CurrentWorktreeID() != cur {
						a.activateWorktreeInfo(it)
					}
					break
				}
			}
			if !found && len(items) > 0 {
				for _, it := range items {
					if !it.Archived {
						a.activateWorktreeInfo(it)
						break
					}
				}
			}
		}
	}
	if procs, err := cl.WorktreePS(ctx, ""); err == nil {
		agents := make([]state.AgentItem, 0, len(procs))
		for _, pr := range procs {
			ts := pr.UpdatedAt
			if ts == 0 {
				ts = pr.StateStartedAt
			}
			var updatedAt time.Time
			if ts > 0 {
				updatedAt = time.UnixMilli(ts)
			}
			agents = append(agents, state.AgentItem{
				ID:             pr.ID,
				Name:           pr.Name,
				Provider:       pr.Agent,
				Role:           pr.Role,
				WorktreeID:     pr.WorktreeID,
				WorktreeName:   pr.WorktreeName,
				HostKind:       pr.HostKind,
				TerminalHandle: pr.TerminalHandle,
				SessionID:      pr.SessionID,
				ParentID:       pr.ParentID,
				Status:         pr.Status,
				Summary:        pr.Summary,
				Urgency:        state.ParseUrgency(pr.Status),
				UpdatedAt:      updatedAt,
			})
		}
		a.Store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: agents})
	}
	a.refreshPairedDevices()
	return loadedWts
}

func (a *App) ActivateWorktree(wtID string) {
	a.activateWorktree(wtID)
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
	a.Layout.Lock()
	switched := a.Layout.ActiveWorkspaceID != wt.ID
	a.Layout.SwitchWorkspace(wt.ID)
	var attachTabs []splittree.Tab
	if a.TermManager != nil && a.TermManager.Attach != nil && a.Client() != nil {
		for _, pane := range a.Layout.AllPanes() {
			if len(pane.Tabs) > 0 && pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
				tab := pane.Tabs[pane.ActiveTab]
				if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
					attachTabs = append(attachTabs, tab)
				}
			}
		}
	}
	a.Layout.Unlock()

	a.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: wt.ID})
	if switched || a.Explorer.CurrentWorktreeID() != wt.ID {
		a.Explorer.ResetForWorktree(wt.ID, wt.Name, wt.Path)
		a.GitPanel.Status = nil
		a.GitPanel.Branches = nil
		a.Search.QuickOpenPaths = nil
		a.Search.ContentMatches = nil
	}
	a.GitPanel.WorktreeID = wt.ID
	a.GitPanel.HostKind = wt.HostKind

	for _, tab := range attachTabs {
		a.TermManager.Attach(context.Background(), tab.TerminalHandle, wt.ID)
	}

	a.persistLayoutAsync()
	if a.Invalidate != nil {
		a.Invalidate()
	}
	wtID := wt.ID
	go func() {
		cl := a.Client()
		if cl != nil {
			_ = cl.WorktreeActivate(context.Background(), wtID)
			a.hydrateWorktreeTerminals(context.Background(), cl, wtID)
		}
		a.loadExplorerDir(wtID, "")
		a.refreshGitStatus(wtID)
	}()
}

// reconcileRestoredTerminals verifies terminal tabs loaded from gorca-layout.json against
// live PTYs on orcad, clears dead handles so panes never hang on "Connecting to terminal stream…",
// and immediately attaches live active terminal tabs.
func (a *App) reconcileRestoredTerminals(ctx context.Context, cl *orcarpc.Client) {
	terms, err := cl.TerminalList(ctx, "")
	if err != nil {
		return
	}
	liveByHandle := make(map[string]orcarpc.TerminalInfo, len(terms))
	for _, t := range terms {
		if t.Handle != "" {
			liveByHandle[t.Handle] = t
		}
	}

	a.Layout.Lock()
	changed := false
	for _, pane := range a.Layout.AllWorkspacePanes() {
		if len(pane.Tabs) == 0 {
			continue
		}
		kept := make([]splittree.Tab, 0, len(pane.Tabs))
		for _, tab := range pane.Tabs {
			if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
				if live, ok := liveByHandle[tab.TerminalHandle]; ok {
					if (tab.Title == "" || tab.Title == "Terminal") && live.Title != "" {
						tab.Title = live.Title
						changed = true
					}
					if tab.WorktreeID == "" && live.WorktreeID != "" {
						tab.WorktreeID = live.WorktreeID
						changed = true
					}
					kept = append(kept, tab)
				} else {
					changed = true
				}
				continue
			}
			kept = append(kept, tab)
		}
		pane.Tabs = kept
		if len(pane.Tabs) == 0 {
			pane.ActiveTab = 0
		} else if pane.ActiveTab < 0 {
			pane.ActiveTab = 0
		} else if pane.ActiveTab >= len(pane.Tabs) {
			pane.ActiveTab = len(pane.Tabs) - 1
		}
	}
	var attachTabs []splittree.Tab
	for _, pane := range a.Layout.AllPanes() {
		if len(pane.Tabs) > 0 && pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
			active := pane.Tabs[pane.ActiveTab]
			if active.Kind == splittree.TabTerminal && active.TerminalHandle != "" {
				attachTabs = append(attachTabs, active)
			}
		}
	}
	a.Layout.Unlock()

	if a.TermManager != nil && a.TermManager.Attach != nil {
		for _, active := range attachTabs {
			a.TermManager.Attach(ctx, active.TerminalHandle, active.WorktreeID)
		}
	}

	if changed {
		a.persistLayoutAsync()
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}
}

func cleanBranchRef(b string) string {
	b = strings.TrimSpace(b)
	b = strings.TrimPrefix(b, "refs/heads/")
	b = strings.TrimPrefix(b, "refs/remotes/origin/")
	b = strings.TrimPrefix(b, "refs/remotes/")
	return b
}

// hydrateWorktreeTerminals checks for already-running live PTYs in the selected worktree
// and focuses or attaches one cleanly when switching spaces or opening the workbench.
func (a *App) hydrateWorktreeTerminals(ctx context.Context, cl *orcarpc.Client, wtID string) {
	if a.syncWorktreeSessionTabs(ctx, cl, wtID) {
		return
	}
	terms, err := cl.TerminalList(ctx, wtID)
	if err != nil || len(terms) == 0 {
		return
	}
	// If user already switched to another Space while TerminalList was in flight, do not mutate it.
	if a.Layout.ActiveWorkspaceID != "" && a.Layout.ActiveWorkspaceID != wtID {
		return
	}
	pane := a.Layout.FindPane(a.Layout.FocusedPaneID)
	if pane == nil {
		return
	}

	// If this Space's pane already has tabs, just ensure its active terminal tab is attached.
	if len(pane.Tabs) > 0 && !(len(pane.Tabs) == 1 && pane.Tabs[0].Kind == splittree.TabTerminal && pane.Tabs[0].TerminalHandle == "") {
		if pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
			tab := pane.Tabs[pane.ActiveTab]
			if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" && a.TermManager != nil && a.TermManager.Attach != nil {
				a.TermManager.Attach(ctx, tab.TerminalHandle, wtID)
			}
		}
		return
	}

	first := terms[0]
	if first.Handle == "" {
		return
	}
	title := first.Title
	if title == "" {
		title = "Terminal"
	}
	if a.TermManager != nil && a.TermManager.Attach != nil {
		a.TermManager.Attach(ctx, first.Handle, wtID)
	}
	if len(pane.Tabs) == 1 && pane.Tabs[0].Kind == splittree.TabTerminal && pane.Tabs[0].TerminalHandle == "" {
		pane.Tabs[0] = splittree.Tab{
			ID:             pane.Tabs[0].ID,
			Kind:           splittree.TabTerminal,
			Title:          title,
			WorktreeID:     wtID,
			TerminalHandle: first.Handle,
		}
		pane.ActiveTab = 0
	} else {
		a.Layout.OpenOrFocusTab(splittree.Tab{
			Kind:           splittree.TabTerminal,
			Title:          title,
			WorktreeID:     wtID,
			TerminalHandle: first.Handle,
		}, func(t splittree.Tab) bool {
			return t.Kind == splittree.TabTerminal && t.TerminalHandle == first.Handle
		})
	}
	a.persistLayoutAsync()
	if a.Invalidate != nil {
		a.Invalidate()
	}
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
			a.PostToast("orcad is not connected yet")
			return
		}
		if wtID == "" {
			wtID = a.Store.Snapshot().ActiveWorktreeID
		}
		if wtID != "" {
			if _, err := cl.SessionTabsCreateTerminal(context.Background(), wtID, ""); err == nil {
				if a.syncWorktreeSessionTabs(context.Background(), cl, wtID) {
					return
				}
			}
		}
		params := orcarpc.TerminalCreateParams{}
		if wtID != "" {
			params.Worktree = wtID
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
		if a.TermManager != nil && a.TermManager.Attach != nil {
			a.TermManager.Attach(context.Background(), info.Handle, wtID)
		}
		a.Layout.FocusedPaneID = paneID
		// Replace empty placeholder welcome tab cleanly if present
		if pane := a.Layout.FindPane(paneID); pane != nil && len(pane.Tabs) == 1 && pane.Tabs[0].Kind == splittree.TabTerminal && pane.Tabs[0].TerminalHandle == "" {
			pane.Tabs[0] = splittree.Tab{
				ID:             pane.Tabs[0].ID,
				Kind:           splittree.TabTerminal,
				Title:          title,
				WorktreeID:     wtID,
				TerminalHandle: info.Handle,
			}
			pane.ActiveTab = 0
		} else {
			a.Layout.OpenOrFocusTab(splittree.Tab{
				Kind:           splittree.TabTerminal,
				Title:          title,
				WorktreeID:     wtID,
				TerminalHandle: info.Handle,
			}, nil)
		}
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
			a.PostToast("orcad is not connected yet")
			return
		}
		if wtID == "" {
			wtID = a.Store.Snapshot().ActiveWorktreeID
		}
		if wtID == "" {
			a.PostToast("Open or select a project space first")
			return
		}
		agent := "claude"
		if agents, err := cl.AgentSessionAgents(context.Background()); err == nil && len(agents) > 0 {
			agent = agents[0].Key()
		}
		res, err := cl.AgentSessionCreate(context.Background(), orcarpc.AgentSessionCreateParams{
			WorktreeID: wtID,
			Agent:      agent,
		})
		if err != nil {
			a.PostToast("New chat failed: " + err.Error())
			return
		}
		a.Layout.FocusedPaneID = paneID
		a.openChatTab(wtID, res.SessionID, res.Fence, agent, res.Title)
	}()
}

func (a *App) chatFence(sessionID string) int {
	if sess, ok := a.Chats[sessionID]; ok && sess.Fence > 0 {
		return sess.Fence
	}
	return 1
}

func (a *App) openChatTab(wtID, sessionID string, fence int, agentID, title string) {
	if title == "" {
		title = "Chat (" + agentID + ")"
	}
	sess, exists := a.Chats[sessionID]
	if !exists {
		sess = chatpane.NewSessionState(sessionID, wtID, agentID)
		if fence > 0 {
			sess.Fence = fence
		}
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
	if agents, err := cl.AgentSessionAgents(context.Background()); err == nil {
		sess.Available = agents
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
		var attPaths []string
		for _, att := range atts {
			if p, err := cl.AgentSessionUploadAttachment(context.Background(), sessionID, att.Name, att.MimeType, att.Data); err == nil && p != "" {
				attPaths = append(attPaths, p)
			}
		}
		if err := cl.AgentSessionSend(context.Background(), sessionID, a.chatFence(sessionID), text, attPaths); err != nil {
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
			doc := editorpane.NewDocState(wtID, relPath, res.Content, res.BaselineSignature(), 0, res.IsBinary || res.Truncated, res.EffectiveSize())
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
	expSig := doc.ExpectedHash
	if force {
		expSig = ""
	}
	res, err := cl.FilesWriteIfUnchanged(context.Background(), doc.WorktreeID, doc.FilePath, doc.State.Buffer.String(), expSig, 0)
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

func (a *App) searchPathsAsync(query string) {
	go func() {
		cl := a.Client()
		snap := a.Store.Snapshot()
		if cl == nil || snap.ActiveWorktreeID == "" {
			return
		}
		paths, err := cl.FilesSearchPaths(context.Background(), snap.ActiveWorktreeID, query, 32)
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
			a.Search.ContentMatches = nil
			if a.Invalidate != nil {
				a.Invalidate()
			}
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
	res, err := cl.CreateMobilePairingOffer(context.Background(), relay, rotate, "")
	a.Pairing.Loading = false
	if err != nil {
		a.Pairing.ErrorMsg = err.Error()
	} else if !res.Available {
		a.Pairing.ErrorMsg = res.Reason + ": " + res.Guidance
	} else {
		a.Pairing.SetOffer(res)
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
		if d.Scope == "mobile" && d.LastSeenAt != nil && *d.LastSeenAt > 0 {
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
