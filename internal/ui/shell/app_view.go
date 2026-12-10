package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/automations"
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
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

type RightPanelTab int

const (
	RightTabFiles RightPanelTab = iota
	RightTabGit
	RightTabSearch
)

const (
	leftSidebarMin  = 200
	workbenchMin    = 280
	rightSidebarMin = 280
	// MinWorkspaceWidth leaves room for the 40px app rail, both sidebars, resize seams, and the workbench.
	MinWorkspaceWidth = 808
)

// App owns Gorca's pure-MyGo desktop state and wires every surface to internal/state and internal/orcarpc.
type App struct {
	Store               *state.Store
	Supervisor          *orcad.Supervisor
	Layout              *splittree.Layout
	LayoutPath          string
	BaseLayoutPath      string
	Invalidate          func()
	PostUI              func(fn func())
	SetDockBadge        func(label string)
	OpenSafeURL         func(url string)
	CopyText            func(text string)
	BrowseFolder        func() (string, error)
	OnSwitchRemote      func(id string)
	ListRemoteServers   func(context.Context) ([]orcarpc.SavedRemoteSummary, error)
	AddRemoteServer     func(context.Context, string) error
	RemoveRemoteServer  func(string) error
	SharedRemoteCatalog bool
	CreateRemoteLink    func(context.Context, string, string, bool) (string, error)
	LocalMachineAccess  func(context.Context, string) ([]orcarpc.SanitizedPairedDevice, error)
	LoadMachineCatalog  func(context.Context, string) (sidebar.MachineCatalog, error)
	// ConnectMachine opens a client of its own to machine id ("" is this
	// computer, started if it is not running) for work on a machine other
	// than the active one; the caller closes it.
	ConnectMachine func(context.Context, string) (*orcarpc.Client, error)
	// PreferencesPath holds this app's theme and font size (see appPreferences).
	PreferencesPath   string
	prefsLoaded       atomic.Bool
	OnActivateMachine func(machineID, spaceID string, project *state.Project, after func())

	mu                 sync.RWMutex
	agentRefreshMu     sync.Mutex
	pairingRPCMu       sync.Mutex
	pairingWatchCtx    context.Context
	pairingWatchCancel context.CancelFunc
	client             *orcarpc.Client
	activeMachineID    string
	machineOrder       []string
	machineCatalogs    map[string]sidebar.MachineCatalog
	machineNames       map[string]string // user-given machine labels, by machine ID
	machineRefresh     chan struct{}
	pendingToasts      []string
	updates            updateNoticeState
	wakingTabs         map[string]bool
	sleepingWorkspaces map[string]bool
	localHookTitles    map[string]string
	localHookMessages  map[string]string
	sessionTabTitles   map[string]sessionTabTitleEntry
	inactiveTabTitles  map[string]map[string]string
	agentInventory     map[string]agentInventory
	settingsWindow     atomic.Pointer[mygo.Window]

	gitData         gitpane.PanelData
	gitStatusCancel context.CancelFunc

	catalogRefreshMu    sync.Mutex
	catalogEventRefresh struct {
		running bool
		pending *orcarpc.Client
	}
	tabEventRefresh      map[tabEventRefreshKey]bool // in flight; value marks a trailing refresh
	tabSnapshotRevisions map[string]tabSnapshotRevision
	tabSelection         *hostTabSelection
	tabSelectionQueued   *hostTabSelection
	tabSelectionSending  *hostTabSelection
	restoringTabs        map[string]*hostTabSelection
	tabSelectionRunning  bool
	agentEventRefresh    struct {
		running bool
		pending *orcarpc.Client
	}

	persistMu          sync.Mutex
	persistTimer       *time.Timer
	refreshInitMu      sync.Mutex
	refreshInitRunning bool
	refreshInitPending bool

	chatCancels      map[string]context.CancelFunc
	availStreamMu    sync.Mutex
	availStreamFor   *orcarpc.Client
	availStreamStop  context.CancelFunc
	lastBadge        string
	cachedPaletteVer uint64
	cachedPalette    []command.Item

	AddPathModalOpen bool
	AddPathInput     string
	terminalRename   *terminalRenameState

	Sidebar                *sidebar.State
	Automations            *automations.State
	activeSection          string
	autoPollMu             sync.Mutex
	autoPollCancel         context.CancelFunc
	hasActiveRemoteAutoRun atomic.Bool
	pendingAutoFocus       *pendingAutomationFocus
	Palette                command.State
	Explorer               *explorer.TreeState
	Search                 *explorer.SearchState
	searchClient           *orcarpc.Client
	searchWorktreeID       string
	GitPanel               *gitpane.PanelState
	settings               *settings.State
	Pairing                *pairing.State
	RightTab               RightPanelTab
	workspaceTabs          tabstrip.State
	workbenchFocusPane     string
	workbenchFocusTab      string
	workbenchFocusPending  bool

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
	Render            func(c *ui.Context, handle string, pal theme.Palette, onRetry, onNewTerm func(), onAction func(string), takeFocus func() bool)
	Status            func(handle string) (connected bool, attaching bool, errMsg string)
	Attach            func(ctx context.Context, handle, worktreeID string)
	Detach            func(handle string)
	DetachAll         func()
	SetVisibleHandles func(visible map[string]bool)
	ClearErr          func(handle string)
	SetFontSize       func(size int)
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
		Automations:    automations.NewState(),
		activeSection:  apprail.SectionWorkspaces,
		Explorer:       explorer.NewTreeState(),
		Search:         &explorer.SearchState{},
		GitPanel:       gitpane.NewPanelState(),
		settings:       settings.NewState(),
		Pairing:        pairing.NewState(),
		RightTab:       RightTabFiles,
		Migration:      &MigrationModalState{},
		Browsers:       make(map[string]*browserpane.State),
		Chats:          make(map[string]*chatpane.SessionState),
		Docs:           make(map[string]*editorpane.DocState),
		Diffs:          make(map[string]*gitpane.DiffReviewState),
		Comments:       make(map[string][]gitpane.ReviewComment),
		chatCancels:    make(map[string]context.CancelFunc),
		wakingTabs:     make(map[string]bool),
		machineRefresh: make(chan struct{}, 1),
	}
}

func (a *App) SetTerminalAdapter(adapter TerminalAdapter) {
	a.TermManager = &adapter
}

func (a *App) SetClient(c *orcarpc.Client) {
	a.replaceClient(c)
	a.refreshClientViews(c)
}

func (a *App) replaceClient(c *orcarpc.Client) {
	a.mu.Lock()
	if a.client == c {
		a.mu.Unlock()
		return
	}
	a.agentInventory = nil
	a.localHookTitles = nil
	a.localHookMessages = nil
	a.sessionTabTitles = nil
	a.sleepingWorkspaces = nil
	a.tabSelection, a.tabSelectionQueued, a.tabSnapshotRevisions = nil, nil, nil
	clear(a.restoringTabs)
	clear(a.wakingTabs)
	a.Migration = &MigrationModalState{ActiveProfileID: a.Migration.ActiveProfileID}
	a.client = c
	wtID := a.gitData.WorktreeID
	a.resetGitDataLocked(wtID)
	a.mu.Unlock()
	if wtID != "" {
		a.InvalidateViews()
		if c != nil {
			go a.refreshGitStatus(wtID)
		}
	}
}

func (a *App) refreshClientViews(c *orcarpc.Client) {
	if c != nil {
		go a.RefreshInitialData(context.Background())
		if a.settingsWindow.Load() != nil {
			go a.refreshSettingsHosts()
		}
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
	a.InvalidateViews()
}

func (a *App) postUI(fn func()) {
	if fn == nil {
		return
	}
	if a.PostUI != nil {
		a.PostUI(fn)
		return
	}
	fn()
}

func (a *App) persistLayoutAsync() {
	layout, path := a.Layout, a.LayoutPath
	if path == "" || layout == nil {
		return
	}
	a.persistMu.Lock()
	if a.persistTimer != nil {
		a.persistTimer.Stop()
	}
	a.persistTimer = time.AfterFunc(250*time.Millisecond, func() {
		a.persistMu.Lock()
		a.persistTimer = nil
		a.persistMu.Unlock()
		_ = layout.SaveAtomic(path)
	})
	a.persistMu.Unlock()
}

// UpdateTerminalTitle syncs OSC title changes from a live PTY into its open tab.
// Animated spinner glyphs are stripped before diffing so high-frequency title ticks
// never wake the GPU when the effective title is unchanged.
func (a *App) UpdateTerminalTitle(handle, title string) {
	cleaned := theme.NormalizeTerminalTitle(title)
	if handle == "" || cleaned == "" {
		return
	}
	changed := false
	a.Layout.Lock()
	for _, pane := range a.Layout.AllWorkspacePanes() {
		for i := range pane.Tabs {
			if pane.Tabs[i].Kind == splittree.TabTerminal && pane.Tabs[i].TerminalHandle == handle && pane.Tabs[i].CustomTitle == "" && pane.Tabs[i].GeneratedTitle == "" {
				if pane.Tabs[i].Title != cleaned {
					pane.Tabs[i].Title = cleaned
					changed = true
				}
			}
		}
	}
	a.Layout.Unlock()
	if changed && a.Invalidate != nil {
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
		if t := res.OpenTarget; rel == "" && t != nil && t.Kind == "absolute-file" && t.GrantID != "" {
			// Files outside every workspace come back with a read-only grant.
			a.openOutsideFile(cl, wtID, t.AbsolutePath, t.GrantID, max(line-1, 0), max(col-1, 0))
			return
		}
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
	if a.migrationRequired() {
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
			a.Search.OpenQuickOpen()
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
		if mods&ui.Alt != 0 {
			a.focusSidebarSearch()
		} else if shift {
			a.selectRightPanel(RightTabSearch, snap.ActiveWorktreeID)
		} else {
			return false // let terminalpane handle Cmd+F scrollback find
		}
	case ui.KeyB, ui.KeyBackslash:
		a.Layout.SidebarCollapsed = !a.Layout.SidebarCollapsed
		a.persistLayoutAsync()
	case ui.KeyComma:
		a.openSettingsWindow()
	default:
		return false
	}
	if a.Invalidate != nil {
		a.Invalidate()
	}
	return true
}

func (a *App) syncVisibleTerminals() {
	if a.TermManager == nil || a.TermManager.SetVisibleHandles == nil || a.Layout == nil {
		return
	}
	// Pause hidden PTY multiplex streams cleanly when viewing non-workbench sections (e.g. Automations).
	if a.currentSection() != apprail.SectionWorkspaces {
		a.TermManager.SetVisibleHandles(nil)
		return
	}
	visible := make(map[string]bool)
	a.Layout.Lock()
	for _, pane := range a.Layout.AllPanes() {
		if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
			continue
		}
		tab := pane.Tabs[pane.ActiveTab]
		if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
			visible[tab.TerminalHandle] = true
		}
	}
	a.Layout.Unlock()
	a.TermManager.SetVisibleHandles(visible)
}

func (a *App) renderBackgroundBrowsers(c *ui.Context) {
	if a.BrowserManager == nil || a.BrowserManager.RenderBackground == nil {
		return
	}
	// Keep active browser WebViews mounted in the 0x0 background host (visible = nil) while viewing Automations
	// so live agent browser automation and Mobile screencast streaming stay alive!
	if a.currentSection() != apprail.SectionWorkspaces {
		a.BrowserManager.RenderBackground(c, nil)
		return
	}
	a.mu.RLock()
	isLocal := a.activeMachineID == ""
	a.mu.RUnlock()
	var visible map[string]bool
	if isLocal && a.Layout != nil {
		visible = make(map[string]bool)
		a.Layout.Lock()
		for _, pane := range a.Layout.AllPanes() {
			if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
				continue
			}
			tab := pane.Tabs[pane.ActiveTab]
			if tab.Kind == splittree.TabBrowser && tab.DocFilePath == "" && tab.URL != "" {
				if k := browserStateKey(tab); k != "" {
					visible[k] = true
				}
				if tab.ActivePageID != "" {
					visible[tab.ActivePageID] = true
				}
				if tab.BrowserWorkspaceID != "" {
					visible[tab.BrowserWorkspaceID] = true
				}
				if tab.RemoteTabID != "" {
					visible[tab.RemoteTabID] = true
				}
			}
		}
		a.Layout.Unlock()
	}
	a.BrowserManager.RenderBackground(c, visible)
}

func (a *App) syncDockBadge(snap state.Snapshot) {
	if a.SetDockBadge == nil {
		return
	}
	blocked := 0
	for _, ag := range snap.Agents {
		if ag.ParentID == "" && ag.Urgency == state.UrgencyBlocked {
			blocked++
		}
	}
	label := ""
	if blocked > 0 {
		label = fmt.Sprintf("%d", blocked)
	}
	if label != a.lastBadge {
		a.lastBadge = label
		a.SetDockBadge(label)
	}
}

func (a *App) commandPaletteItems(snap state.Snapshot) []command.Item {
	if a.cachedPalette != nil && a.cachedPaletteVer == snap.Version {
		return a.cachedPalette
	}
	a.cachedPalette = buildCommandPaletteItems(snap)
	a.cachedPaletteVer = snap.Version
	return a.cachedPalette
}

// View builds the native shell: projects and agents on the left, workspace
// tabs and panes in the center, and an independent activity sidebar on the right.
func (a *App) View(c *ui.Context) {
	snap := a.Store.Drain()
	if cl := a.Client(); cl != a.searchClient || snap.ActiveWorktreeID != a.searchWorktreeID {
		a.searchClient, a.searchWorktreeID = cl, snap.ActiveWorktreeID
		a.Search.ResetResults()
	}
	a.syncVisibleTerminals()
	a.syncDockBadge(snap)

	if w := a.settingsWindow.Load(); w == nil || !w.IsFocused() {
		a.renderToasts(c)
	}
	pal := a.palette()
	c.SetTheme(pal.UITheme())

	if a.migrationRequired() {
		a.renderMigrationModal(c, pal)
		return
	}
	a.handleGlobalShortcuts(c, snap)
	a.Sidebar.SyncMachineScope(a.Layout, a.Layout.SidebarMachineScope)
	a.renderBackgroundBrowsers(c)

	ui.Row(c).Fill().Background(pal.BgChrome).Children(func() {
		railVisible := a.settings == nil || a.settings.ShowAppRail
		section := a.currentSection()
		if railVisible {
			apprail.Render(c, apprail.Props{
				ActiveSection:        section,
				SidebarCollapsed:     a.Layout.SidebarCollapsed,
				AutomationsAttention: a.Automations != nil && a.Automations.HasAttention(),
				PairedMobiles:        snap.Runtime.PairedMobiles,
				Palette:              pal,
				OnSelectWorkspaces: func() {
					nextSec, nextCol := apprail.HandleWorkspacesClick(a.currentSection(), a.Layout.SidebarCollapsed)
					if nextCol != a.Layout.SidebarCollapsed {
						a.Layout.SidebarCollapsed = nextCol
						a.persistLayoutAsync()
					}
					a.SetActiveSection(nextSec)
				},
				OnSelectAutomations: func() {
					nextSec, _ := apprail.HandleAutomationsClick(a.Layout.SidebarCollapsed)
					a.SetActiveSection(nextSec)
				},
				OnOpenPairing:  a.openPairing,
				OnOpenSettings: a.openSettingsWindow,
			})
		}

		if section == apprail.SectionAutomations {
			automations.Render(c, a.Automations, a.automationsCallbacks(snap, pal, railVisible))
			return
		}

		rightOpen := a.Layout.RightPanelVisible
		centerMin := float32(420)
		if rightOpen {
			centerMin = workbenchMin + rightSidebarMin + 1
		}
		renderCenter := func() {
			a.renderWorkspaceArea(c, snap, pal, rightOpen)
		}
		if a.Layout.SidebarCollapsed {
			sidebar.Render(c, a.Sidebar, snap, &a.Layout.SidebarSplitY, true, a.sidebarCallbacks(snap, pal))
			theme.VDivider(c, pal.BorderSubtle)
			renderCenter()
		} else {
			c.Key("gorca-main-hsplit")
			sp := pal.PaneSplit(c, ui.Split, &a.Layout.SidebarWidth,
				func() {
					sidebar.Render(c, a.Sidebar, snap, &a.Layout.SidebarSplitY, false, a.sidebarCallbacks(snap, pal))
				},
				renderCenter,
			).SplitLimits(ui.SplitLimits{FirstMin: leftSidebarMin, FirstMax: 420, SecondMin: centerMin}).Grow(1).FillHeight().MinWidth(0)
			if sp.Changed() {
				a.persistLayoutAsync()
			}
		}
	})

	// Modals & Command Palette
	if chosenID, ok := command.Palette(c, &a.Palette, a.commandPaletteItems(snap)); ok {
		a.dispatchCommand(chosenID, snap)
	}

	a.renderAddPathModal(c, pal)
	a.renderMigrationModal(c, pal)
	a.renderUpdateNotices(c, pal)
	a.renderTerminalRename(c, pal)

	explorer.RenderQuickOpenModal(c, a.Search, explorer.SearchCallbacks{
		Palette:       pal,
		WorktreeID:    snap.ActiveWorktreeID,
		OnSearchPaths: a.searchPathsAsync,
		OnOpenFileAtLine: func(relPath string, line, col int) {
			a.openSearchResult(snap.ActiveWorktreeID, relPath, line, col)
		},
	})

	var enableLAN func()
	if snap.Runtime.BindMode != "paired" && a.Supervisor.CanRestart() {
		enableLAN = func() { go a.restartOrcadBindMode(orcad.BindModeLAN) }
	}
	pairingCtx := a.pairingWatchCtx
	pairingReach := a.Pairing.Reach
	pairing.RenderModal(c, a.Pairing, pairing.Callbacks{
		Palette: pal,
		OnRequestOffer: func(relay, rotate bool) {
			go a.requestMobilePairingOfferWithReach(pairingCtx, pairingReach, relay, rotate)
		},
		OnChangeReach: func(reach string) {
			go a.requestMobilePairingOfferWithReach(pairingCtx, reach, true, false)
		},
		OnRefreshDevices: func() {
			go a.refreshPairedDevices(pairingCtx)
		},
		OnRemoveDevice: func(deviceID string) {
			go a.removePairedDevice(pairingCtx, deviceID)
		},
		OnClose: func() {
			if a.pairingWatchCancel != nil {
				a.pairingWatchCancel()
				a.pairingWatchCancel = nil
				a.pairingWatchCtx = nil
			}
		},
		OnCopyURL: func(u string) {
			if a.CopyText != nil {
				a.CopyText(u)
			}
			a.PostToast("Copied pairing URL")
		},
		OnEnableLAN: enableLAN,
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
		a.Search.OpenQuickOpen()
	}
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyF) {
		a.selectRightPanel(RightTabSearch, snap.ActiveWorktreeID)
	}
	if c.Shortcut(ui.Cmd|ui.Alt, ui.KeyF) {
		a.focusSidebarSearch()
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
		a.openSettingsWindow()
	}
}

func (a *App) closeRemoteTabsAsync(removed ...splittree.Tab) {
	cl := a.Client()
	if cl == nil {
		return
	}
	activeWorktreeID := a.Store.Snapshot().ActiveWorktreeID
	go func() {
		for _, tab := range removed {
			wtID := tab.WorktreeID
			if wtID == "" {
				wtID = activeWorktreeID
			}
			tabID := tab.RemoteTabID
			if tabID == "" && tab.Kind == splittree.TabChat {
				tabID = tab.SessionID
			}
			if tabID == "" && tab.SavedOnly {
				// Dormant rows have a saved presentation ID, not an attachable runtime identity.
				tabID = strings.TrimPrefix(tab.ID, "orca-")
			}
			if wtID != "" && (tabID != "" || tab.TerminalHandle != "") {
				if err := cl.SessionTabsClosePane(context.Background(), wtID, tabID, tab.LeafID, tab.TerminalHandle); err != nil {
					a.PostToast("Could not close tab: " + err.Error())
				}
			} else if tab.TerminalHandle != "" {
				if err := cl.TerminalClose(context.Background(), tab.TerminalHandle); err != nil {
					a.PostToast("Could not close terminal: " + err.Error())
				}
			}
		}
	}()
}

func (a *App) closeActiveTab() {
	a.Layout.Lock()
	// The shared header represents the active content of the whole split tree,
	// including panes hidden by zoom. Inactive entries are separate tabs.
	panes := a.Layout.AllPanes()
	removed := make([]splittree.Tab, 0, len(panes))
	for _, pane := range panes {
		if tab, ok := a.Layout.CloseTab(pane.PaneID, pane.ActiveTab); ok {
			removed = append(removed, tab)
		}
	}
	a.Layout.Unlock()
	if len(removed) == 0 {
		return
	}
	for _, tab := range removed {
		a.releaseTabContent(tab)
	}
	a.closeRemoteTabsAsync(removed...)
	a.persistLayoutAsync()
}

func (a *App) closePaneTab(paneID string, index int) {
	if removed, ok := a.Layout.CloseTab(paneID, index); ok {
		a.releaseTabContent(removed)
		a.closeRemoteTabsAsync(removed)
		a.persistLayoutAsync()
	}
}

func (a *App) releaseTabContent(tab splittree.Tab) {
	if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" && a.TermManager != nil && a.TermManager.Detach != nil {
		a.TermManager.Detach(tab.TerminalHandle)
	}
	if tab.Kind == splittree.TabBrowser {
		key := browserStateKey(tab)
		if a.BrowserManager != nil && a.BrowserManager.Close != nil {
			a.BrowserManager.Close(key)
		}
		a.mu.Lock()
		delete(a.Browsers, key)
		a.mu.Unlock()
	}
	if tab.Kind == splittree.TabEditor && tab.FilePath != "" {
		a.mu.Lock()
		delete(a.Docs, tab.WorktreeID+":"+tab.FilePath)
		a.mu.Unlock()
	}
	if tab.Kind == splittree.TabDiff && tab.FilePath != "" {
		a.mu.Lock()
		delete(a.Diffs, tab.WorktreeID+":"+tab.FilePath)
		delete(a.Diffs, tab.WorktreeID+":staged:"+tab.FilePath)
		delete(a.Diffs, tab.WorktreeID+":unstaged:"+tab.FilePath)
		a.mu.Unlock()
	}
	if tab.Kind == splittree.TabChat && tab.SessionID != "" {
		a.mu.Lock()
		delete(a.Chats, tab.SessionID)
		cancel := a.chatCancels[tab.SessionID]
		delete(a.chatCancels, tab.SessionID)
		a.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}

func (a *App) renderWorkspaceArea(c *ui.Context, snap state.Snapshot, p theme.Palette, rightOpen bool) {
	if !rightOpen {
		a.renderWorkspace(c, snap, p, c.TitleBar().Right)
		return
	}
	c.Key("gorca-right-hsplit")
	sp := p.PaneSplit(c, ui.SplitPercent, &a.Layout.RightPanelSplit,
		func() { a.renderWorkspace(c, snap, p, 0) },
		func() { a.renderRightSidebar(c, snap, p) },
	).SplitLimits(ui.SplitLimits{FirstMin: workbenchMin, SecondMin: rightSidebarMin}).Fill().MinWidth(0)
	if sp.Changed() {
		a.persistLayoutAsync()
	}
}

func (a *App) renderWorkspace(c *ui.Context, snap state.Snapshot, p theme.Palette, captionInset float32) {
	ui.Column(c).Fill().MinWidth(0).Background(p.BgChrome).Children(func() {
		ui.Column(c).FillWidth().Shrink(0).PaddingRight(captionInset).Children(func() {
			a.renderWorkspaceTabs(c, snap, p)
		})
		ui.Column(c).Fill().MinWidth(0).MinHeight(0).Background(p.BgPanel).Clip().Children(func() {
			if !snap.Runtime.Connected && snap.Runtime.LastError != "" {
				uikit.Alert(c, snap.Runtime.LastError, p, uikit.AlertProps{
					Tone:  uikit.ToneDanger,
					Flush: true,
					Actions: func() {
						if uikit.Button(c, "Runtime Info", p, uikit.ButtonProps{
							Variant: uikit.BtnDefault,
							Size:    theme.SizeSM,
						}).Clicked() {
							a.settings.ActiveTab = settings.TabRuntime
							a.openSettingsWindow()
						}
					},
				})
			}

			a.renderWorkbench(c, snap, p)
		})
	})
}

func (a *App) sidebarCallbacks(snap state.Snapshot, p theme.Palette) sidebar.Callbacks {
	var terminalTitles map[string]splittree.Tab
	var hookTitles map[string]string
	var sessionTitles map[string]sessionTabTitleEntry
	ensureActiveMaps := func() {
		if terminalTitles != nil {
			return
		}
		terminalTitles = make(map[string]splittree.Tab)
		hookTitles = a.currentLocalHookTitles()
		sessionTitles = a.currentSessionTabTitles()
		a.Layout.Lock()
		for _, pane := range a.Layout.AllWorkspacePanes() {
			for _, tab := range pane.Tabs {
				if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
					if _, exists := terminalTitles[tab.TerminalHandle]; !exists {
						terminalTitles[tab.TerminalHandle] = tab
					}
				}
			}
		}
		a.Layout.Unlock()
	}
	resolveActiveHandle := func(handle, provider string) string {
		ensureActiveMaps()
		tab := terminalTitles[handle]
		st := sessionTitles[handle]
		switch {
		case tab.CustomTitle != "":
			return tab.CustomTitle
		case st.custom != "":
			return st.custom
		case hookTitles[handle] != "":
			return hookTitles[handle]
		case tab.GeneratedTitle != "":
			return tab.GeneratedTitle
		case st.generated != "":
			return st.generated
		case orcarpc.ConversationTitleOrEmpty(tab.Title, provider) != "":
			return orcarpc.ConversationTitleOrEmpty(tab.Title, provider)
		case orcarpc.ConversationTitleOrEmpty(st.title, provider) != "":
			return orcarpc.ConversationTitleOrEmpty(st.title, provider)
		default:
			return ""
		}
	}
	a.mu.RLock()
	activeMachineID := a.activeMachineID
	a.mu.RUnlock()
	activeTermHandle, activeSessionID := a.activeTabIdentity()
	return sidebar.Callbacks{
		Palette: p,
		TerminalTitle: func(handle string) string {
			return resolveActiveHandle(handle, "")
		},
		MachineTerminalTitle: func(machineID, handle, provider string) string {
			if machineID == activeMachineID {
				return resolveActiveHandle(handle, provider)
			}
			return a.inactiveMachineTerminalTitle(machineID, handle)
		},
		TerminalSummary: func(machineID, handle string) string {
			if machineID != activeMachineID {
				return ""
			}
			return a.currentLocalHookMessage(handle)
		},
		OnOpenPalette: func() {
			a.Palette.Open = true
		},
		OnBrowseProject: a.triggerBrowseProjectFolder,
		OnSelectWorktree: func(wtID string) {
			a.activateWorktree(wtID)
		},
		Machines:             a.machineCatalogsForSidebar(snap),
		OnSelectMachineSpace: a.selectMachineSpace,
		OnOpenMachineProject: a.openMachineProject,
		OnRenameMachine:      a.renameMachine,
		OnConnectMachine: func(id string) {
			if a.OnActivateMachine != nil {
				a.OnActivateMachine(id, "", nil, nil)
			}
		},
		OnCreateSpace: func(repoID, name, baseBranch string, gitWorktree bool) {
			if cl := a.Client(); cl != nil {
				go a.createSpace(cl, repoID, name, baseBranch, gitWorktree)
			}
		},
		OnArchiveWorktree: func(wtID string) {
			go func() {
				if c := a.Client(); c != nil {
					_ = c.WorktreeArchive(context.Background(), wtID, true)
					a.RefreshInitialData(context.Background())
				}
			}()
		},
		OnRemoveWorktree: func(machineID, wtID string) {
			// Git deletes the whole checkout, which can take minutes; say so
			// now, since the row only leaves the sidebar once git is done.
			a.PostToast("Removing… the sidebar updates when Git finishes deleting the folder.")
			go a.changeMachineCatalogWithin(machineID, "Remove failed", worktreeRemoveWait, func(ctx context.Context, c *orcarpc.Client) error {
				return c.WorktreeRemove(ctx, wtID, false)
			})
		},
		OnRenameWorkspace: func(machineID, wtID, name string) {
			go a.changeMachineCatalog(machineID, "Rename failed", func(ctx context.Context, c *orcarpc.Client) error {
				return c.RenameWorkspace(ctx, wtID, name)
			})
		},
		OnRemoveProject: func(machineID, repoID string) {
			go a.changeMachineCatalog(machineID, "Remove Project failed", func(ctx context.Context, c *orcarpc.Client) error {
				return c.RepoRemove(ctx, repoID)
			})
		},
		OnSetProjectColor: func(machineID, repoID, color string) {
			go a.changeMachineCatalog(machineID, "Project color failed", func(ctx context.Context, c *orcarpc.Client) error {
				return c.RepoSetBadgeColor(ctx, repoID, color)
			})
		},
		OnJumpToAgent:        a.jumpToAgent,
		OnSetAgentUnread:     a.setAgentUnread,
		ActiveTerminalHandle: activeTermHandle,
		ActiveSessionID:      activeSessionID,
		OnToggleCollapse: func() {
			a.Layout.SidebarCollapsed = !a.Layout.SidebarCollapsed
			a.persistLayoutAsync()
		},
		OnSplitChanged: a.persistLayoutAsync,
		OnOpenPairing: func() {
			a.openPairing()
		},
		OnOpenSettings: a.openSettingsWindow,
		OnOpenMachines: a.openMachinesSettings,
		OnMachineScopeChanged: func(scope []string) {
			a.Layout.SidebarMachineScope = scope
			a.persistLayoutAsync()
		},
		OnFilterDismissed: func() {
			a.workbenchFocusPending = true
			if a.Invalidate != nil {
				a.Invalidate()
			}
		},
		RailVisible: a.settings == nil || a.settings.ShowAppRail,
		OnHideAutomationsChanged: func(hide bool) {
			if a.Sidebar != nil {
				a.Sidebar.HideAutomationWorkspaces = hide
			}
			a.saveAppPreferences()
		},
	}
}

// agentUrgencyByHandle maps each agent's terminal to its own live status, so a
// tab's spinner follows the agent instead of the status it was opened with.
func agentUrgencyByHandle(roots []*state.AgentItem) map[string]state.Urgency {
	out := make(map[string]state.Urgency)
	var walk func([]*state.AgentItem)
	walk = func(items []*state.AgentItem) {
		for _, a := range items {
			if a.TerminalHandle != "" && a.Urgency > out[a.TerminalHandle] {
				out[a.TerminalHandle] = a.Urgency
			}
			walk(a.Children)
		}
	}
	walk(roots)
	return out
}

func agentUnreadMaps(roots []*state.AgentItem) (byHandle, bySession map[string]bool) {
	byHandle = make(map[string]bool)
	bySession = make(map[string]bool)
	var walk func([]*state.AgentItem)
	walk = func(items []*state.AgentItem) {
		for _, a := range items {
			if a.Unread {
				if a.TerminalHandle != "" {
					byHandle[a.TerminalHandle] = true
				}
				if a.SessionID != "" {
					bySession[a.SessionID] = true
				}
			}
			walk(a.Children)
		}
	}
	walk(roots)
	return byHandle, bySession
}

func agentProvidersByIdentity(roots []*state.AgentItem) (byHandle, bySession map[string]string) {
	byHandle = make(map[string]string)
	bySession = make(map[string]string)
	var walk func([]*state.AgentItem)
	walk = func(items []*state.AgentItem) {
		for _, a := range items {
			// Prefer outer/root agent provider (e.g. omp wrapping pi) by keeping the first match.
			if a.Provider != "" {
				if a.TerminalHandle != "" && byHandle[a.TerminalHandle] == "" {
					byHandle[a.TerminalHandle] = a.Provider
				}
				if a.SessionID != "" && bySession[a.SessionID] == "" {
					bySession[a.SessionID] = a.Provider
				}
			}
			walk(a.Children)
		}
	}
	walk(roots)
	return byHandle, bySession
}

func (a *App) activeTabIdentity() (termHandle, sessionID string) {
	if a.Layout == nil {
		return "", ""
	}
	a.Layout.Lock()
	defer a.Layout.Unlock()
	leaf := a.Layout.FindPane(a.Layout.FocusedPaneID)
	if a.Layout.ZoomedPaneID != "" {
		leaf = a.Layout.FindPane(a.Layout.ZoomedPaneID)
	}
	if leaf == nil || leaf.ActiveTab < 0 || leaf.ActiveTab >= len(leaf.Tabs) {
		return "", ""
	}
	tab := leaf.Tabs[leaf.ActiveTab]
	switch tab.Kind {
	case splittree.TabTerminal:
		return tab.TerminalHandle, ""
	case splittree.TabChat:
		return "", tab.SessionID
	default:
		return "", ""
	}
}

func (a *App) syncActiveAgentKey() {
	if a.Store == nil {
		return
	}
	a.mu.RLock()
	machineID := a.activeMachineID
	a.mu.RUnlock()
	termHandle, sessionID := a.activeTabIdentity()
	key := ""
	if termHandle != "" || sessionID != "" {
		key = state.AgentAttentionKey(machineID, termHandle, sessionID, "")
	}
	a.Store.Enqueue(state.Event{Kind: state.EventActiveAgentSet, AgentKey: key})
}

func (a *App) setAgentUnread(ag *state.AgentItem, unread bool) {
	if a.Store == nil || ag == nil {
		return
	}
	key := ag.AttentionKey()
	if key == "" {
		return
	}
	a.Store.Enqueue(state.Event{Kind: state.EventAgentUnreadSet, AgentKey: key, Unread: unread})
}

func (a *App) renderWorkspaceTabs(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	leaf := a.Layout.FindPane(a.Layout.FocusedPaneID)
	if a.Layout.ZoomedPaneID != "" {
		leaf = a.Layout.FindPane(a.Layout.ZoomedPaneID)
	}
	if leaf == nil {
		return
	}
	zoomed := a.Layout.ZoomedPaneID == leaf.PaneID
	multiPane := a.Layout.Root.IsSplit && !zoomed
	c.Key("workspace-tabs:" + leaf.PaneID)
	urgencyByHandle := agentUrgencyByHandle(snap.Agents)
	unreadByHandle, unreadBySession := agentUnreadMaps(snap.Agents)
	providerByHandle, providerBySession := agentProvidersByIdentity(snap.Agents)
	var trailing func()
	if multiPane || !a.Layout.RightPanelVisible {
		trailing = func() {
			if multiPane {
				uikit.StyleActionIcon(c,
					ui.ButtonBase(c.Key("switch-pane")).Drag(splittree.PaneDrag{SourcePaneID: leaf.PaneID}),
					icons.SplitRight, p, uikit.ActionIconProps{
						BoxSize:   theme.ControlSM,
						GlyphSize: 14,
						Title:     "Switch pane",
						Tooltip:   "Switch pane · drag to swap",
					},
				).PopoverMenuButton(func(m *ui.Menu) {
					for i, pane := range a.Layout.AllPanes() {
						item := m.Item(fmt.Sprintf("Pane %d", i+1)).ID(pane.PaneID)
						if pane.PaneID == a.Layout.FocusedPaneID {
							item.Disabled(true)
						}
						if item.Chosen() {
							a.focusWorkspacePane(pane.PaneID)
						}
					}
				})
			}
			if !a.Layout.RightPanelVisible {
				a.renderRightSidebarToggle(c, snap, p)
			}
		}
	}
	tabstrip.Render(c, leaf, &a.workspaceTabs, tabstrip.Callbacks{
		Palette: p,
		Zoomed:  zoomed,
		Urgency: func(tab splittree.Tab) state.Urgency {
			if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
				if u, ok := urgencyByHandle[tab.TerminalHandle]; ok {
					return u
				}
				return state.UrgencyIdle // No agent reports for this terminal now.
			}
			return tab.Urgency
		},
		Unread: func(tab splittree.Tab) bool {
			if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
				return unreadByHandle[tab.TerminalHandle]
			}
			if tab.Kind == splittree.TabChat && tab.SessionID != "" {
				return unreadBySession[tab.SessionID]
			}
			return false
		},
		Agent: func(tab splittree.Tab) string {
			switch tab.Kind {
			case splittree.TabTerminal:
				if tab.TerminalHandle != "" {
					if prov := providerByHandle[tab.TerminalHandle]; prov != "" {
						return prov
					}
				}
				if tab.Agent != "" {
					return tab.Agent
				}
				return icons.InferAgentFromTitle(tab.Title)
			case splittree.TabChat:
				if tab.SessionID != "" {
					a.mu.RLock()
					sess := a.Chats[tab.SessionID]
					a.mu.RUnlock()
					if sess != nil && sess.AgentID != "" {
						return sess.AgentID
					}
					if prov := providerBySession[tab.SessionID]; prov != "" {
						return prov
					}
				}
				return tab.Agent
			default:
				return ""
			}
		},
		Shell: func(tab splittree.Tab) string {
			if tab.Shell != "" {
				return tab.Shell
			}
			if wt, ok := snap.WorktreeByID[tab.WorktreeID]; ok && wt.HostKind == "wsl" {
				return "wsl"
			}
			return ""
		},
		NewMenu:  func(m *ui.Menu) { a.buildNewTabMenu(m, leaf, snap.ActiveWorktreeID, zoomed, multiPane) },
		Trailing: trailing,
		OnSelect: func(paneID string, idx int) {
			if idx < 0 || idx >= len(leaf.Tabs) {
				return
			}
			// A refresh can replace the rendered leaf between pointer down
			// and click. Resolve the clicked tab by ID, not a stale index.
			a.selectWorkspaceTab(paneID, leaf.Tabs[idx].ID)
		},
		OnClose: func(paneID string, idx int) {
			if idx < 0 || idx >= len(leaf.Tabs) {
				return
			}
			id := leaf.Tabs[idx].ID
			pane := a.Layout.FindPane(paneID)
			if pane == nil {
				return
			}
			for i, tab := range pane.Tabs {
				if tab.ID == id {
					if i == pane.ActiveTab {
						a.closeActiveTab()
					} else {
						a.closePaneTab(paneID, i)
					}
					return
				}
			}
		},
		OnReorder: func(paneID string, from, to int) {
			a.Layout.MoveTab(paneID, from, paneID, to)
			a.persistLayoutAsync()
			a.publishCurrentSessionLayoutAsync()
		},
	})
}

func (a *App) selectWorkspaceTab(paneID, tabID string) {
	a.Layout.Lock()
	pane := a.Layout.FindPane(paneID)
	if pane == nil {
		a.Layout.Unlock()
		return
	}
	for idx, tab := range pane.Tabs {
		if tab.ID != tabID {
			continue
		}
		pane.ActiveTab = idx
		a.Layout.FocusedPaneID = paneID
		wake := tab.Kind == splittree.TabTerminal && tab.TerminalHandle == "" && tab.RemoteTabID != ""
		if wake {
			a.wakeSessionTabAsync(tab)
		} else {
			a.queueHostTabSelection(tab, "")
		}
		a.Layout.Unlock()
		a.syncActiveAgentKey()
		if !wake {
			a.activateTabContentAsync(tab)
		}
		return
	}
	a.Layout.Unlock()
}

// focusSidebarSearch opens the sidebar if it is folded and puts the cursor
// in its search field.
func (a *App) focusSidebarSearch() {
	if a.Layout.SidebarCollapsed {
		a.Layout.SidebarCollapsed = false
		a.persistLayoutAsync()
	}
	a.Sidebar.FocusFilter()
}

func (a *App) focusWorkspacePane(paneID string) {
	a.Layout.Lock()
	if paneID == a.Layout.FocusedPaneID {
		a.Layout.Unlock()
		return
	}
	pane := a.Layout.FindPane(paneID)
	if pane == nil {
		a.Layout.Unlock()
		return
	}
	a.Layout.FocusedPaneID = paneID
	a.persistLayoutAsync()
	if pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
		tab := pane.Tabs[pane.ActiveTab]
		if tab.Kind != splittree.TabTerminal || tab.TerminalHandle != "" {
			a.queueHostTabSelection(tab, "")
		}
	}
	a.Layout.Unlock()
	a.syncActiveAgentKey()
}

func (a *App) renderWorkbench(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	wtID := a.Layout.ActiveWorkspaceID
	sleeping, waking := a.workspaceTerminalSleepStatus(wtID)
	renderSleeping := func(c *ui.Context) {
		ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Column(c).Width(380).Gap(10).Children(func() {
				ui.Text(c, "Workspace terminals are asleep.").FontSize(theme.FontBase).TextColor(p.TextMuted)
				if waking {
					ui.Text(c, "Waking Workspace…").FontSize(theme.FontBase).TextColor(p.TextSecondary)
				} else if a.Client() == nil {
					ui.Text(c, "Reconnect to the host to wake this workspace.").FontSize(theme.FontBase).TextColor(p.TextSecondary)
				} else if welcomeActionRow(c, icons.Terminal, "Wake Workspace", "Restore the saved terminals and scrollback", "", true, p) {
					a.wakeWorkspaceAsync(wtID)
				}
			})
		})
	}
	paneID, tabID := a.Layout.FocusedPaneID, ""
	if pane := a.Layout.FindPane(paneID); pane != nil && pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
		tabID = pane.Tabs[pane.ActiveTab].ID
	}
	if paneID != a.workbenchFocusPane || tabID != a.workbenchFocusTab {
		a.workbenchFocusPane, a.workbenchFocusTab, a.workbenchFocusPending = paneID, tabID, true
	}
	splittree.Render(c, a.Layout, splittree.RenderCallbacks{
		Palette: p,
		OnFocus: a.focusWorkspacePane,
		OnSplit: func(paneID string, axis splittree.Axis) {
			a.splitPane(paneID, axis, snap.ActiveWorktreeID)
		},
		OnZoom: func(paneID string) {
			a.focusWorkspacePane(paneID)
			a.Layout.ToggleZoom(paneID)
			a.persistLayoutAsync()
		},
		OnCloseTab: a.closePaneTab,
		OnSwap: func(src, dst string) {
			a.Layout.SwapPanes(src, dst)
			a.persistLayoutAsync()
			a.publishCurrentSessionLayoutAsync()
		},
		OnDropTab: func(drag splittree.TabDrag, dstPaneID string) {
			a.Layout.MoveTab(drag.SourcePaneID, drag.TabIndex, dstPaneID, -1)
			a.persistLayoutAsync()
			a.publishCurrentSessionLayoutAsync()
		},
		OnChanged: func() {
			a.persistLayoutAsync()
			a.publishCurrentSessionLayoutAsync()
		},
		RenderLeaf: func(c *ui.Context, leaf *splittree.Node, _ bool) {
			if len(leaf.Tabs) == 0 || leaf.ActiveTab < 0 || leaf.ActiveTab >= len(leaf.Tabs) {
				if sleeping {
					renderSleeping(c)
					return
				}
				a.renderWelcomeWorkbench(c, snap, leaf.PaneID, p)
				return
			}

			tab := leaf.Tabs[leaf.ActiveTab]
			switch tab.Kind {
			case splittree.TabTerminal:
				if sleeping && tab.TerminalHandle == "" {
					renderSleeping(c)
					return
				}
				if tab.SavedOnly {
					ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Column(c).Width(380).Gap(10).Children(func() {
							ui.Text(c, "This terminal is still separate from GOrca.").FontSize(theme.FontBase).TextColor(p.TextMuted)
							if welcomeActionRow(c, icons.Terminal, "New Terminal", "Start a separate shell in this workspace", "mod+t", true, p) {
								a.createTerminalTabAsync(leaf.PaneID, tab.WorktreeID)
							}
						})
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
						func(action string) {
							if action == "Copy ID" {
								c.WriteClipboard(leaf.CopyID())
								return
							}
							a.terminalMenuAction(paneID, tab.ID, action)
						},
						func() bool {
							if a.workbenchFocusPending && paneID == a.Layout.FocusedPaneID {
								a.workbenchFocusPending = false
								return true
							}
							return false
						},
					)
				} else if tab.RemoteTabID != "" && tab.WorktreeID != "" {
					a.mu.RLock()
					restoring := a.restoringTabs[terminalWakeKey(tab)] != nil
					a.mu.RUnlock()
					ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Column(c).Width(380).Gap(10).Children(func() {
							ui.Text(c, "This terminal is not running.").FontSize(theme.FontBase).TextColor(p.TextMuted)
							if restoring {
								ui.Text(c, "Restoring terminal…").FontSize(theme.FontBase).TextColor(p.TextSecondary)
							} else if a.Client() == nil {
								ui.Text(c, "Reconnect to the host to restore this terminal.").FontSize(theme.FontBase).TextColor(p.TextSecondary)
							} else if welcomeActionRow(c, icons.Terminal, "Restore Terminal", "Ask the host to restore this terminal tab", "", true, p) {
								a.wakeSessionTabAsync(tab)
							}
						})
					})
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
				c.SetTheme(p.UIThemeForCode(a.settings.FontSize))
				editorpane.Render(c, doc, editorpane.Callbacks{
					Palette: p,
					OnSave: func(d *editorpane.DocState, force bool) {
						go a.saveEditorDoc(d, force)
					},
					OnReload: func(d *editorpane.DocState) {
						a.openFileAsync(d.WorktreeID, d.FilePath, 0, 0)
					},
				})
				c.SetTheme(p.UITheme())

			case splittree.TabDiff:
				key := fmt.Sprintf("%s:%s:%v", tab.WorktreeID, tab.FilePath, tab.DiffStaged)
				diffSt := a.Diffs[key]
				c.SetTheme(p.UIThemeForCode(a.settings.FontSize))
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
				c.SetTheme(p.UITheme())

			case splittree.TabBrowser:
				bState := a.ensureBrowserTabState(tab)
				bKey := browserStateKey(tab)
				browserpane.Render(c, bState, browserpane.Callbacks{
					Palette: p,
					OnNavigate: func(nextURL string) {
						leaf.Tabs[leaf.ActiveTab].URL = nextURL
						leaf.Tabs[leaf.ActiveTab].DocFilePath = ""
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
					OnRetryDocument: func() {
						a.loadBrowserDocument(a.Client(), bKey, bState, true)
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
	ui.Column(c).Fill().Padding(32).AlignItems(ui.Center).Justify(ui.Center).Background(p.BgPanel).Children(func() {
		card := ui.Column(c).Width(428).MaxWidthPercent(100).Radius(theme.RadiusLG).
			Background(p.BgSurface).Clip()
		p.Elevate(card, theme.ElevationCard)
		card.Children(func() {
			ui.Row(c).FillWidth().Padding(18, 18, 14, 18).Gap(12).AlignItems(ui.Center).Children(func() {
				if logo := icons.BrandLogo(); logo != nil {
					ui.Image(c, logo).Size(38, 38).Shrink(0)
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					title := "GOrca"
					if wt, ok := snap.WorktreeByID[snap.ActiveWorktreeID]; ok && wt.Name != "" {
						title = wt.Name
					}
					ui.Text(c, title).FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
					sub := "Native GPU terminal & coding-agent workbench"
					if wt, ok := snap.WorktreeByID[snap.ActiveWorktreeID]; ok && wt.Path != "" {
						sub = wt.Path
					}
					ui.Text(c, sub).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
				})
			})
			theme.HDivider(c, p.BorderSubtle)
			// Outer card RadiusLG (12) − container Padding (6) = inner row RadiusSM (6).
			ui.Column(c).FillWidth().Padding(6).Gap(2).Children(func() {
				if welcomeActionRow(c, icons.Terminal, "New Terminal", "Launch a live shell in the active space", "mod+t", true, p) {
					a.createTerminalTabAsync(paneID, snap.ActiveWorktreeID)
				}
				if welcomeActionRow(c, icons.FolderPlus, "Open Project Folder…", "Add a local git repository or directory", "mod+o", false, p) {
					a.triggerBrowseProjectFolder()
				}
				if welcomeActionRow(c, icons.Sparkles, "New Agent Chat", "Start a Claude, Codex, or ACP session", "", false, p) {
					a.createChatTabAsync(paneID, snap.ActiveWorktreeID)
				}
				if welcomeActionRow(c, icons.Search, "Quick Open File", "Jump directly to any file in this space", "mod+p", false, p) {
					a.Search.OpenQuickOpen()
				}
			})
		})
	})
}

func welcomeActionRow(c *ui.Context, glyph *ui.SVG, title, desc, hotkey string, primary bool, p theme.Palette) bool {
	b := ui.ButtonBase(c.Key("welcome-" + title)).FillWidth().PaddingX(10).PaddingY(8).Radius(theme.RadiusSM).
		Label(title).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)

	var bg ui.Color
	iconBg, iconCol, titleCol := p.FillTertiary, p.TextSecondary, p.TextPrimary
	if primary {
		bg = p.FillQuaternary
		iconBg, iconCol = p.FillSecondary, p.TextPrimary
	}
	if b.Pressed() {
		bg = p.FillSecondary
		iconCol = p.TextPrimary
	} else if b.Hovered() || b.Focused() {
		bg = p.FillTertiary
		iconBg = p.FillSecondary
		iconCol = p.TextPrimary
	}
	if bg.A > 0 {
		b.Background(bg)
	}
	theme.PressFeedback(c, b, b.Pressed(), false)

	b.Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Size(28, 28).Radius(theme.RadiusXS + 1).Shrink(0).
				Background(iconBg).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Icon(c, glyph).Size(14, 14).TextColor(iconCol)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(titleCol).SingleLine()
				ui.Text(c, desc).FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			})
			if hotkey != "" {
				uikit.Hotkey(c, hotkey, true, p)
			} else {
				ui.Icon(c, icons.ChevronRight).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
			}
		})
	})
	return b.Clicked()
}

func menuItemWithIcon(m *ui.Menu, label string, icon *ui.SVG) *ui.MenuItem {
	item := m.Item(label)
	if icon != nil {
		item.Content(func(content ui.MenuItemContent) {
			c := content.Context
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon).Size(14, 14).TextColor(content.Text).Shrink(0)
				ui.Text(c, label).TextColor(content.Text).SingleLine()
			})
		})
	}
	return item
}

func (a *App) buildNewTabMenu(m *ui.Menu, pane *splittree.Node, worktreeID string, zoomed, multiPane bool) {
	paneID := pane.PaneID
	if menuItemWithIcon(m, "Terminal", icons.Terminal).Shortcut(ui.Cmd, ui.KeyT).Chosen() {
		a.createTerminalTabAsync(paneID, worktreeID)
	}
	if menuItemWithIcon(m, "Browser", icons.Globe).Chosen() {
		a.createBrowserTabAsync(paneID, worktreeID)
	}
	if menuItemWithIcon(m, "Agent Chat", icons.Sparkles).Chosen() {
		a.createChatTabAsync(paneID, worktreeID)
	}
	m.Separator()
	a.buildInstalledAgentMenu(m, pane, worktreeID)
	m.Separator()
	if menuItemWithIcon(m, "Split Pane Right", icons.SplitRight).Shortcut(ui.Cmd, ui.KeyD).Chosen() {
		a.Layout.FocusedPaneID = paneID
		a.splitFocusedPane(splittree.AxisHorizontal, worktreeID)
	}
	if menuItemWithIcon(m, "Split Pane Down", icons.SplitDown).Shortcut(ui.Cmd|ui.Shift, ui.KeyD).Chosen() {
		a.Layout.FocusedPaneID = paneID
		a.splitFocusedPane(splittree.AxisVertical, worktreeID)
	}
	if multiPane || zoomed {
		label, glyph := "Zoom Pane", icons.Zoom
		if zoomed {
			label, glyph = "Unzoom Pane", icons.Unzoom
		}
		if menuItemWithIcon(m, label, glyph).Chosen() {
			a.Layout.ToggleZoom(paneID)
		}
	}
	m.Separator()
	if menuItemWithIcon(m, "Open Project Folder…", icons.FolderPlus).Shortcut(ui.Cmd, ui.KeyO).Chosen() {
		a.triggerBrowseProjectFolder()
	}
}

var rightActivities = [...]struct {
	control string
	label   string
	glyph   *ui.SVG
}{
	RightTabFiles:  {"Files sidebar", "Files", icons.File},
	RightTabGit:    {"Changes sidebar", "Changes", icons.Diff},
	RightTabSearch: {"Search sidebar", "Search", icons.Search},
}

func (a *App) renderRightActivity(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	git := a.gitPanelData()
	for i, item := range rightActivities {
		tab := RightPanelTab(i)
		active := a.RightTab == tab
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

func (a *App) renderAddPathModal(c *ui.Context, p theme.Palette) {
	trimmed := strings.TrimSpace(a.AddPathInput)
	var submitted bool
	confirmed := uikit.Modal(c, &a.AddPathModalOpen, p, uikit.ModalProps{
		Title:      "Open Project Folder",
		Subtitle:   "Enter an absolute path to a local git repository or directory.",
		Width:      460,
		OkText:     "Open Folder",
		OkDisabled: trimmed == "",
	}, func() {
		uikit.Field(c, "Directory path", "", "", p, func() {
			inp := uikit.Input(c, &a.AddPathInput, p, uikit.InputProps{
				Label:       "Directory path",
				Placeholder: "/Users/you/code/my-project",
				Prefix:      icons.Folder,
			})
			submitted = inp.Submitted()
		})
	})
	if (confirmed || submitted) && trimmed != "" {
		a.AddPathModalOpen = false
		a.AddPathInput = ""
		go a.addProjectFolder(trimmed)
	}
}

func (a *App) renderRightPanel(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		switch a.RightTab {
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
				WorktreeID:      snap.ActiveWorktreeID,
				OnSearchContent: a.searchContentAsync,
				OnOpenFileAtLine: func(relPath string, line, col int) {
					a.openSearchResult(snap.ActiveWorktreeID, relPath, line, col)
				},
			})
		}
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
		a.Search.OpenQuickOpen()
	case id == "file.search":
		a.selectRightPanel(RightTabSearch, snap.ActiveWorktreeID)
	case id == "sidebar.search":
		a.focusSidebarSearch()
	case id == "sidebar.toggle":
		a.Layout.SidebarCollapsed = !a.Layout.SidebarCollapsed
		a.persistLayoutAsync()
	case id == "rightpanel.toggle":
		a.setRightPanelVisible(!a.Layout.RightPanelVisible, snap.ActiveWorktreeID)
	case id == "automations.open":
		a.SetActiveSection(apprail.SectionAutomations)
	case id == "automations.new":
		a.SetActiveSection(apprail.SectionAutomations)
		if a.Automations != nil {
			a.Automations.OpenCreateModal(a.currentActiveMachineID(), a.automationMachineList(snap))
		}
	case id == "workspaces.open":
		a.SetActiveSection(apprail.SectionWorkspaces)
	case id == "pairing.open":
		a.openPairing()
	case id == "permissions.guide":
		a.openMacPermissionsGuide()
	case id == "settings.open":
		a.openSettingsWindow()
	case id == "updates.check":
		updater.CheckForUpdates()
	case strings.HasPrefix(id, "wt:"):
		a.activateWorktree(strings.TrimPrefix(id, "wt:"))
	}
}

// --- Async RPC Actions (never block UI goroutine) ---

func (a *App) triggerBrowseProjectFolder() {
	if a.migrationRequired() {
		return
	}
	cl := a.Client()
	if a.BrowseFolder == nil || (cl != nil && cl.Local == nil) {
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
		if a.Client() != cl {
			a.PostToast("The active machine changed. Open the folder again on the intended machine.")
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

// refreshInitialDataTimeout bounds one pass of RefreshInitialData.
const refreshInitialDataTimeout = 2 * time.Minute

func (a *App) RefreshInitialData(ctx context.Context) {
	a.refreshInitMu.Lock()
	if a.refreshInitRunning {
		a.refreshInitPending = true
		a.refreshInitMu.Unlock()
		return
	}
	a.refreshInitRunning = true
	a.refreshInitMu.Unlock()
	for {
		// One stalled host call must not hold every later refresh, a machine
		// switch's included, behind it.
		roundCtx, cancel := context.WithTimeout(ctx, refreshInitialDataTimeout)
		_ = a.refreshInitialDataWithWorktrees(roundCtx)
		cancel()
		a.refreshInitMu.Lock()
		if !a.refreshInitPending {
			a.refreshInitRunning = false
			a.refreshInitMu.Unlock()
			return
		}
		a.refreshInitPending = false
		a.refreshInitMu.Unlock()
	}
}

func (a *App) refreshActiveCatalog(ctx context.Context, cl *orcarpc.Client) []state.Worktree {
	// A startup refresh and a stream invalidation can overlap. Apply them in
	// request order so an older response cannot overwrite the newer catalog.
	a.catalogRefreshMu.Lock()
	defer a.catalogRefreshMu.Unlock()
	if a.Client() != cl {
		return nil
	}

	var repoNameByID map[string]string
	if repos, err := cl.RepoList(ctx); err == nil && a.Client() == cl {
		projs := make([]state.Project, 0, len(repos))
		repoNameByID = make(map[string]string, len(repos))
		for _, r := range repos {
			proj := sidebarProject(r)
			repoNameByID[r.ID] = proj.Name
			projs = append(projs, proj)
		}
		a.Store.Enqueue(state.Event{Kind: state.EventProjectsReplaced, Projects: projs})
	}
	if a.Client() != cl {
		return nil
	}
	wts, err := cl.WorktreeList(ctx)
	if err != nil || a.Client() != cl {
		return nil
	}
	items := make([]state.Worktree, 0, len(wts))
	for _, w := range wts {
		items = append(items, sidebarSpace(w, repoNameByID[w.RepoID]))
	}
	a.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: items})
	return items
}

func (a *App) refreshInitialDataWithWorktrees(ctx context.Context) []state.Worktree {
	cl := a.Client()
	if cl == nil {
		return nil
	}
	a.refreshProfilesAndSettings(ctx, cl)
	a.syncAllWorktreeSessionTabs(ctx, cl)
	if a.Client() != cl {
		return nil
	}
	a.reconcileRestoredTerminals(ctx, cl)

	items := a.refreshActiveCatalog(ctx, cl)
	if a.Client() != cl {
		return nil
	}
	if items != nil {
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
	a.refreshAgentsList(ctx, cl, true)
	if cl.Local != nil {
		a.refreshPairedDevices(ctx)
	}
	return items
}

func (a *App) refreshAgents(ctx context.Context, cl *orcarpc.Client) {
	a.refreshAgentsList(ctx, cl, true)
}

func (a *App) refreshAgentsList(ctx context.Context, cl *orcarpc.Client, fetchHookTitles bool) {
	a.agentRefreshMu.Lock()
	defer a.agentRefreshMu.Unlock()
	if a.Client() != cl || ctx.Err() != nil {
		return
	}
	if fetchHookTitles {
		a.refreshLocalHookProjection(ctx, cl)
	}
	a.mu.RLock()
	machineID := a.activeMachineID
	a.mu.RUnlock()
	if agents, err := readMachineAgents(ctx, cl, machineID); err == nil && a.Client() == cl {
		a.Store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: agents})
	}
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
	cl := a.Client()
	a.Layout.Lock()
	switched := a.Layout.ActiveWorkspaceID != wt.ID
	a.Layout.SwitchWorkspace(wt.ID)
	var attachTabs []splittree.Tab
	if a.TermManager != nil && a.TermManager.Attach != nil && cl != nil {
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
	a.syncActiveAgentKey()
	if switched || a.Explorer.CurrentWorktreeID() != wt.ID {
		a.Explorer.ResetForWorktree(wt.ID, wt.Name, wt.Path)
	}
	a.setGitWorktree(wt.ID)

	for _, tab := range attachTabs {
		a.TermManager.Attach(context.Background(), tab.TerminalHandle, wt.ID)
	}

	a.persistLayoutAsync()
	if a.Invalidate != nil {
		a.Invalidate()
	}
	wtID := wt.ID
	go a.refreshGitStatus(wtID)
	go func() {
		if cl == nil || a.Client() != cl {
			return
		}
		_ = cl.WorktreeActivate(context.Background(), wtID)
		if a.Client() != cl {
			return
		}
		a.hydrateWorktreeTerminals(context.Background(), cl, wtID)
		if a.Client() != cl {
			return
		}
		a.loadExplorerDir(wtID, "", false)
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

func (a *App) createSpace(cl *orcarpc.Client, repoID, name, baseBranch string, gitWorktree bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	wt, err := cl.WorkspaceCreate(ctx, repoID, name, baseBranch, gitWorktree)
	if err != nil {
		a.PostToast("Create Space failed: " + err.Error())
		return
	}
	mygo.RunOnMain(func() {
		if a.Client() != cl {
			a.requestMachineCatalogRefresh()
			return
		}
		if wt != nil && wt.ID != "" {
			a.activateWorktreeInfo(sidebarSpace(*wt, ""))
		}
		a.Store.Drain()
		go a.RefreshInitialData(context.Background())
	})
}

func (a *App) splitFocusedPane(axis splittree.Axis, wtID string) {
	a.splitPane(a.Layout.FocusedPaneID, axis, wtID)
}

func (a *App) splitPane(paneID string, axis splittree.Axis, wtID string) {
	if pane := a.Layout.FindPane(paneID); pane != nil && pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
		tab := pane.Tabs[pane.ActiveTab]
		if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
			a.splitTerminalPane(tab, axis)
			return
		}
	}
	newPaneID, ok := a.Layout.SplitPane(paneID, axis, splittree.Tab{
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
	if a.migrationRequired() {
		return
	}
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
		} else if cl.Local != nil {
			home, err := os.UserHomeDir()
			if err != nil {
				a.PostToast("Could not open a terminal in your home folder: " + err.Error())
				return
			}
			params.Cwd = home
		} else {
			a.PostToast("Open a workspace on this machine before creating a terminal")
			return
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
		termAgent := info.AgentIdentity
		if termAgent == "" {
			termAgent = info.LaunchAgent
		}
		// Replace empty placeholder welcome tab cleanly if present
		if pane := a.Layout.FindPane(paneID); pane != nil && len(pane.Tabs) == 1 && pane.Tabs[0].Kind == splittree.TabTerminal && pane.Tabs[0].TerminalHandle == "" {
			pane.Tabs[0] = splittree.Tab{
				ID:             pane.Tabs[0].ID,
				Kind:           splittree.TabTerminal,
				Title:          title,
				WorktreeID:     wtID,
				TerminalHandle: info.Handle,
				Agent:          termAgent,
				Shell:          info.Shell,
			}
			pane.ActiveTab = 0
		} else {
			a.Layout.OpenOrFocusTab(splittree.Tab{
				Kind:           splittree.TabTerminal,
				Title:          title,
				WorktreeID:     wtID,
				TerminalHandle: info.Handle,
				Agent:          termAgent,
				Shell:          info.Shell,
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
	a.postUI(func() {
		a.mu.Lock()
		var newSess *chatpane.SessionState
		var sessCtx context.Context
		if _, exists := a.Chats[sessionID]; !exists {
			sess := chatpane.NewSessionState(sessionID, wtID, agentID)
			if fence > 0 {
				sess.Fence = fence
			}
			var cancel context.CancelFunc
			sessCtx, cancel = context.WithCancel(context.Background())
			if a.chatCancels == nil {
				a.chatCancels = make(map[string]context.CancelFunc)
			}
			a.chatCancels[sessionID] = cancel
			a.Chats[sessionID] = sess
			newSess = sess
		}
		a.mu.Unlock()
		if newSess != nil {
			go a.streamChatSession(sessCtx, newSess)
		}
		a.Layout.OpenOrFocusTab(splittree.Tab{
			Kind:       splittree.TabChat,
			Title:      title,
			WorktreeID: wtID,
			SessionID:  sessionID,
			Agent:      agentID,
		}, func(t splittree.Tab) bool {
			return t.Kind == splittree.TabChat && t.SessionID == sessionID
		})
		if a.Invalidate != nil {
			a.Invalidate()
		}
	})
}

func (a *App) ensureAvailabilityStream(cl *orcarpc.Client) {
	if cl == nil {
		return
	}
	a.availStreamMu.Lock()
	if a.availStreamFor == cl {
		a.availStreamMu.Unlock()
		return
	}
	if a.availStreamStop != nil {
		a.availStreamStop()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.availStreamFor = cl
	a.availStreamStop = cancel
	a.availStreamMu.Unlock()

	go func() {
		avail, err := cl.AgentSessionSubscribeAvailability(ctx)
		if err != nil {
			return
		}
		for ev := range avail {
			a.mu.RLock()
			chats := make([]*chatpane.SessionState, 0, len(a.Chats))
			for _, s := range a.Chats {
				chats = append(chats, s)
			}
			a.mu.RUnlock()
			for _, s := range chats {
				s.ApplyAvailabilityEvent(ev)
			}
			if a.Invalidate != nil {
				a.Invalidate()
			}
		}
	}()
}

func (a *App) streamChatSession(ctx context.Context, sess *chatpane.SessionState) {
	cl := a.Client()
	if cl == nil {
		return
	}
	if agents, err := cl.AgentSessionAgents(ctx); err == nil {
		sess.Available = agents
	}
	a.ensureAvailabilityStream(cl)
	events, err := cl.AgentSessionSubscribe(ctx, sess.SessionID)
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

func (a *App) openFileAsync(wtID, relPath string, line, col int) {
	go func() {
		cl := a.Client()
		if cl == nil || wtID == "" || relPath == "" {
			return
		}
		if isOutsideWorkspacePath(relPath) {
			a.reopenOutsideFile(cl, wtID, relPath, line, col)
			return
		}
		doc := a.loadWorkspaceDoc(cl, wtID, relPath)
		if line > 0 || col > 0 {
			doc.GoTo(line, col)
		}
		a.Docs[wtID+":"+relPath] = doc
		tab := splittree.Tab{
			Kind:       splittree.TabEditor,
			Title:      path.Base(relPath),
			WorktreeID: wtID,
			FilePath:   relPath,
		}
		// As in Orca, the opened file belongs to the host's session; otherwise the
		// next host snapshot would rebuild the tabs without it.
		if hostTab, err := cl.SessionTabsOpenFile(context.Background(), wtID, relPath); err == nil && hostTab != nil && hostTab.ID != "" {
			tab.ID, tab.RemoteTabID = "orca-"+hostTab.ID, hostTab.ID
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

func (a *App) addSSHTarget(t orcarpc.SSHTarget) {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	if err := a.withMachineClient(ctx, "", func(ctx context.Context, cl *orcarpc.Client) error {
		_, err := cl.SSHAddTarget(ctx, t)
		return err
	}); err != nil {
		a.PostToast("Could not save SSH configuration: " + err.Error())
		return
	}
	a.refreshSettingsHosts()
}

func (a *App) removeSSHTarget(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	if err := a.withMachineClient(ctx, "", func(ctx context.Context, cl *orcarpc.Client) error {
		return cl.SSHRemoveTarget(ctx, id)
	}); err != nil {
		a.PostToast("Could not remove SSH configuration: " + err.Error())
		return
	}
	a.refreshSettingsHosts()
}

func (a *App) openPairing() {
	if a.pairingWatchCancel != nil {
		a.pairingWatchCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.pairingWatchCtx = ctx
	a.pairingWatchCancel = cancel
	a.Pairing.Open = true
	a.Pairing.Loading = true
	a.Pairing.Copied = false
	reach := a.Pairing.Reach
	go a.requestMobilePairingOfferWithReach(ctx, reach, true, false)
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for ctx.Err() == nil {
			hostTS := orcad.DetectTailscaleIPv4()
			hostLAN := orcad.DetectPrivateLANIPv4()
			a.postUI(func() {
				if ctx.Err() != nil {
					return
				}
				a.Pairing.HostTailscaleIP = hostTS
				a.Pairing.HostLANIP = hostLAN
			})
			a.refreshPairedDevices(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// Pairing administers this computer, even when the active workspace is remote.
func (a *App) withPairingOwner(ctx context.Context, fn func(*orcarpc.LocalClient) error) error {
	a.pairingRPCMu.Lock()
	defer a.pairingRPCMu.Unlock()
	return a.withHostOwner(ctx, fn)
}

// withHostOwner runs fn on this computer's runtime over its owner socket,
// whichever machine's workspace is open: settings that act on this computer
// (pairing, agent hooks, the Orchestrator skill) never go to a remote.
func (a *App) withHostOwner(ctx context.Context, fn func(*orcarpc.LocalClient) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if cl := a.Client(); cl != nil && cl.Local != nil {
		return fn(cl.Local)
	}
	if a.Supervisor == nil {
		return orcarpc.ErrOwnerLocalUnavailable
	}
	info, err := a.Supervisor.Start(ctx)
	if err != nil {
		return err
	}
	owner, err := orcarpc.NewLocalClientFromMetadata(info.Metadata)
	if err != nil {
		return err
	}
	defer owner.Close()
	return fn(owner)
}

// withHostOwnerClient is withHostOwner for the owner-only calls of
// orcarpc.Client, which a client holding only the owner socket serves.
func (a *App) withHostOwnerClient(ctx context.Context, fn func(context.Context, *orcarpc.Client) error) error {
	return a.withHostOwner(ctx, func(owner *orcarpc.LocalClient) error {
		return fn(ctx, &orcarpc.Client{Local: owner})
	})
}

func (a *App) requestMobilePairingOfferWithReach(ctx context.Context, reach string, relay, rotate bool) {
	if ctx == nil {
		return
	}
	var offer *orcarpc.CreatePairingOfferResult
	var err error
	if reach == "lan" {
		lanIP := orcad.DetectPrivateLANIPv4()
		if lanIP == "" {
			offer = &orcarpc.CreatePairingOfferResult{
				Available: false,
				Scope:     "mobile",
				Reason:    "lan_unavailable",
				Guidance:  "Connect this computer to Wi-Fi or Ethernet, or switch the network route above to Tailscale.",
			}
		} else {
			err = a.withPairingOwner(ctx, func(owner *orcarpc.LocalClient) error {
				var cErr error
				offer, cErr = owner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
					Scope: "mobile", Address: lanIP, Relay: &relay, Rotate: &rotate,
				})
				return cErr
			})
		}
	} else {
		err = a.withPairingOwner(ctx, func(owner *orcarpc.LocalClient) error {
			var cErr error
			offer, cErr = owner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
				Scope:          "mobile",
				RequireTailnet: reach == "tailnet",
				Relay:          &relay,
				Rotate:         &rotate,
			})
			return cErr
		})
	}
	a.postUI(func() {
		if ctx.Err() != nil || a.Pairing.Reach != reach {
			return
		}
		if err != nil {
			a.Pairing.Clear()
			a.Pairing.Loading = false
			a.Pairing.ErrorMsg = err.Error()
		} else {
			_ = a.Pairing.SetOffer(offer)
		}
	})
}

func (a *App) refreshPairedDevices(ctx context.Context) {
	_ = a.withPairingOwner(ctx, func(owner *orcarpc.LocalClient) error {
		devs, err := owner.ListPairedDevices(ctx)
		if err != nil {
			return err
		}
		mobileCount := 0
		for _, d := range devs {
			if d.Scope == "mobile" && d.LastSeenAt != nil && *d.LastSeenAt > 0 {
				mobileCount++
			}
		}
		a.postUI(func() {
			if ctx.Err() != nil {
				return
			}
			a.Pairing.Devices = devs
			a.Store.Enqueue(state.Event{Kind: state.EventPairedMobilesSet, PairedMobiles: mobileCount})
		})
		return nil
	})
}

func (a *App) removePairedDevice(ctx context.Context, deviceID string) {
	var result struct {
		Revoked bool `json:"revoked"`
	}
	err := a.withPairingOwner(ctx, func(owner *orcarpc.LocalClient) error {
		return owner.Call(ctx, "pairing.revokeDevice", map[string]string{"deviceId": deviceID}, &result)
	})
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		a.PostToast("Unpair failed: " + err.Error())
		return
	}
	a.refreshPairedDevices(ctx)
	if result.Revoked {
		a.PostToast("Device unpaired")
	} else {
		a.PostToast("Device was already unpaired")
	}
}

// restartOrcadBindMode restarts this computer's runtime on another listening
// mode. The workspace reconnects only when this computer's is the one open;
// another machine's stays as it is.
func (a *App) restartOrcadBindMode(mode orcad.BindMode) {
	if a.Supervisor == nil || !a.Supervisor.CanRestart() {
		return
	}
	previous := a.Client()
	localOpen := previous != nil && previous.Local != nil && a.isActiveMachine("")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, err := a.Supervisor.RestartWithBindMode(ctx, mode)
	if err != nil {
		a.PostToast("Restart orcad failed: " + err.Error())
		return
	}
	a.requestMachineCatalogRefresh()
	if !localOpen {
		a.InvalidateViews()
		a.PostToast("orcad restarted on " + info.BindHost)
		return
	}
	if a.Client() != previous {
		return
	}
	_ = previous.Close()
	cl, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{RuntimeInfo: info})
	if err != nil {
		a.PostToast("Reconnect failed: " + err.Error())
		return
	}
	if a.Client() != previous {
		_ = cl.Close()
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
	case "reposChanged", "worktreesChanged":
		a.requestActiveCatalogRefresh()
	case "agentListChanged":
		a.requestAgentRefresh()
	case "automationsChanged":
		go a.refreshMachineAutomations(context.Background(), a.currentActiveMachineID())
	}
}

func (a *App) requestActiveCatalogRefresh() {
	a.mu.Lock()
	a.catalogEventRefresh.pending = a.client
	if a.catalogEventRefresh.running || a.catalogEventRefresh.pending == nil {
		a.mu.Unlock()
		return
	}
	a.catalogEventRefresh.running = true
	a.mu.Unlock()

	go func() {
		for {
			a.mu.Lock()
			cl := a.catalogEventRefresh.pending
			a.catalogEventRefresh.pending = nil
			if cl == nil {
				a.catalogEventRefresh.running = false
				a.mu.Unlock()
				return
			}
			a.mu.Unlock()
			a.refreshActiveCatalog(context.Background(), cl)
		}
	}()
}
