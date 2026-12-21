package shell

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"runtime"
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
	"github.com/dacsang97/gorca/internal/ui/bots"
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
	Store          *state.Store
	Supervisor     *orcad.Supervisor
	Layout         *splittree.Layout
	LayoutPath     string
	BaseLayoutPath string
	Invalidate     func()
	PostUI         func(fn func())
	SetDockBadge   func(label string)
	CloudRoot      string
	OpenCloudURL   func(string) error
	cloud          *cloudProfile
	OpenSafeURL    func(url string)
	CopyText       func(text string)
	BrowseFolder   func() (string, error)
	// BrowseFiles opens the system's picker for files to attach; nil when there is none.
	BrowseFiles         func() ([]string, error)
	OnSwitchRemote      func(id string)
	ListRemoteServers   func(context.Context) ([]orcarpc.SavedRemoteSummary, error)
	AddRemoteServer     func(context.Context, string) error
	RemoveRemoteServer  func(string) error
	SharedRemoteCatalog bool
	CreateRemoteLink    func(context.Context, string, string, bool) (string, error)
	LocalMachineAccess  func(context.Context, string) ([]orcarpc.SanitizedPairedDevice, error)
	LoadMachineCatalog  func(context.Context, string, func(sidebar.MachineCatalog)) error
	// ConnectMachine opens a client of its own to machine id ("" is this
	// computer, started if it is not running) for work on a machine other
	// than the active one; the caller closes it.
	ConnectMachine func(context.Context, string) (*orcarpc.Client, error)
	// PreferencesPath holds this app's theme and font size (see appPreferences).
	PreferencesPath       string
	prefsLoaded           atomic.Bool
	OnActivateMachine     func(MachineActivation)
	OnCancelMachineSwitch func()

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
	firstCatalog       sync.Once
	pendingToasts      []string
	updates            updateNoticeState
	wakingTabs         map[string]bool
	sleepingWorkspaces map[string]bool
	localHookTitles    map[string]string
	localHookMessages  map[string]string
	sessionTabTitles   map[string]sessionTabTitleEntry
	inactiveTabTitles  map[string]map[string]string
	launcher           launcherHost
	agentSurfaceSaves  atomic.Uint64
	agentSurfaceSaving sync.Mutex
	shellInventory     map[string]shellChoiceInventory

	settingsReturnSection string
	settingsWatchCancel   context.CancelFunc

	gitData         gitpane.PanelData
	gitStatusCancel context.CancelFunc

	catalogRefreshMu      sync.Mutex
	workspaceActivationMu sync.Mutex
	catalogEventRefresh   struct {
		running bool
		pending *orcarpc.Client
	}
	tabEventRefresh      map[tabEventRefreshKey]bool // in flight; value marks a trailing refresh
	tabSnapshotRevisions map[string]tabSnapshotRevision
	hostTabSnapshots     map[string]hostTabSnapshot // last host publication per workspace, before local projection
	tabSelection         *hostTabSelection
	tabSelectionQueued   *hostTabSelection
	tabSelectionSending  *hostTabSelection
	restoringTabs        map[string]*hostTabSelection
	tabSelectionRunning  bool
	tabSelectionCancel   context.CancelFunc
	agentEventRefresh    struct {
		running bool
		pending *orcarpc.Client
	}

	resourceOpenSeq    uint64 // UI thread: supersedes an in-flight Resource Manager click
	threads            threadState
	persistMu          sync.Mutex
	persistTimer       *time.Timer
	layoutWrites       map[string]*layoutWrite
	refreshInitMu      sync.Mutex
	refreshInitRunning bool
	refreshInitPending bool
	refreshInitCancel  context.CancelFunc

	chatCancels       map[string]context.CancelFunc
	availStreamMu     sync.Mutex
	availStreamFor    *orcarpc.Client
	availStreamStop   context.CancelFunc
	lastBadgeVer      uint64
	lastBadge         string
	cachedPaletteVer  uint64
	cachedPalette     []command.Item
	cachedAgentIdxVer uint64
	cachedAgentIdx    *agentTabIndex
	visibleTermBuf    map[string]bool
	visibleBrowserBuf map[string]bool

	projectDialog    *projectMembersDialog
	discovery        projectDiscovery
	AddPathModalOpen bool
	AddPathInput     string
	terminalRename   *terminalRenameState

	Sidebar                *sidebar.State
	Automations            *automations.State
	Bots                   *bots.State
	botsMeta               botsMeta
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
	docLoads       map[string]*editorDocLoad
	Diffs          map[string]*gitpane.DiffReviewState
	Comments       map[string][]gitpane.ReviewComment
}

// editorDocLoad is the per-read token for an editor hydration in flight. Its
// identity distinguishes overlapping reads without exposing a blank document.
// It must occupy memory: pointers to distinct zero-sized values may compare equal.
type editorDocLoad struct {
	_ byte
}

// TerminalAdapter decouples headless shell tests (which don't load libghostty-vt)
// from live desktop terminal sessions.
type TerminalAdapter struct {
	// Render's continueInChat adds the hand-off row to the terminal's menu.
	Render            func(c *ui.Context, handle string, pal theme.Palette, onRetry, onNewTerm func(), onAction func(string), continueInChat bool, takeFocus func() bool)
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
		Bots:           bots.NewState(),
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
		docLoads:       make(map[string]*editorDocLoad),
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
	a.launcher = launcherHost{}
	a.shellInventory = nil
	a.localHookTitles = nil
	a.localHookMessages = nil
	a.sessionTabTitles = nil
	a.sleepingWorkspaces = nil
	a.tabSelection, a.tabSelectionQueued, a.tabSnapshotRevisions = nil, nil, nil
	a.hostTabSnapshots = nil
	if a.tabSelectionCancel != nil {
		a.tabSelectionCancel()
	}
	clear(a.restoringTabs)
	clear(a.wakingTabs)
	for id, cancel := range a.chatCancels {
		cancel()
		delete(a.chatCancels, id)
	}
	// Reads tied to the previous client cannot populate these tabs.
	clear(a.docLoads)
	a.Migration = &MigrationModalState{ActiveProfileID: a.Migration.ActiveProfileID}
	a.refreshInitMu.Lock()
	if a.refreshInitCancel != nil {
		a.refreshInitCancel()
	}
	a.refreshInitMu.Unlock()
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
		if a.currentSection() == apprail.SectionSettings {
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
	if strings.Contains(msg, context.DeadlineExceeded.Error()) {
		// Toast text can contain credentials, file paths or command output.
		if _, file, line, ok := runtime.Caller(1); ok {
			log.Printf("gorca: context deadline exceeded (toast at %s:%d)", filepath.Base(file), line)
		}
	}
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
	var timer *time.Timer
	timer = time.AfterFunc(250*time.Millisecond, func() {
		a.persistMu.Lock()
		defer a.persistMu.Unlock()
		if a.persistTimer == timer {
			a.persistTimer = nil
			a.queueLayoutWriteLocked(layout, path)
		}
	})
	a.persistTimer = timer
	a.persistMu.Unlock()
}

type layoutWrite struct {
	layout *splittree.Layout
	again  bool
	done   chan struct{}
}

// SaveAtomic syncs the file to disk. Serialize those writes per path off the
// UI thread, retaining the latest layout for a return before the rename.
func (a *App) queueLayoutWriteLocked(layout *splittree.Layout, path string) {
	if pending := a.layoutWrites[path]; pending != nil {
		pending.layout, pending.again = layout, true
		return
	}
	if a.layoutWrites == nil {
		a.layoutWrites = make(map[string]*layoutWrite)
	}
	write := &layoutWrite{layout: layout, done: make(chan struct{})}
	a.layoutWrites[path] = write
	go func() {
		for {
			_ = layout.SaveAtomic(path)
			a.persistMu.Lock()
			if !write.again {
				delete(a.layoutWrites, path)
				close(write.done)
				a.persistMu.Unlock()
				return
			}
			layout, write.again = write.layout, false
			a.persistMu.Unlock()
		}
	}()
}

func (a *App) saveOutgoingLayout() {
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	if a.persistTimer != nil {
		a.persistTimer.Stop()
		a.persistTimer = nil
	}
	a.queueLayoutWriteLocked(a.Layout, a.LayoutPath)
}

// FlushLayoutSaves waits for outgoing machine writes before the desktop exits.
func (a *App) FlushLayoutSaves() {
	a.persistMu.Lock()
	if a.persistTimer != nil {
		a.persistTimer.Stop()
		a.persistTimer = nil
		a.queueLayoutWriteLocked(a.Layout, a.LayoutPath)
	}
	for len(a.layoutWrites) > 0 {
		for _, write := range a.layoutWrites {
			a.persistMu.Unlock()
			<-write.done
			a.persistMu.Lock()
			break
		}
	}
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

// OpenTerminalFileLink opens a file or reveals a folder resolved by the terminal's host.
func (a *App) OpenTerminalFileLink(wtID, terminalHandle, rawLink string) {
	cl := a.Client()
	if wtID == "" {
		wtID = a.Store.Snapshot().ActiveWorktreeID
	}
	if cl == nil || wtID == "" || rawLink == "" {
		return
	}
	go func() {
		pathPart, line, col := orcarpc.SplitTerminalFileLocation(rawLink)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res, err := cl.FilesResolveTerminalPath(ctx, wtID, terminalHandle, pathPart)
		if a.Client() != cl {
			return
		}
		if err != nil || res == nil || !res.Exists {
			a.PostToast("Could not resolve terminal path: " + pathPart)
			return
		}
		targetWT := wtID
		if res.Worktree != "" {
			targetWT = strings.TrimPrefix(res.Worktree, "id:")
		}
		rel := res.RelativePath
		if res.IsDirectory {
			a.postUI(func() {
				if a.Client() != cl {
					return
				}
				wt := a.Store.Snapshot().WorktreeByID[targetWT]
				if (rel != "" || (wt.Path != "" && wt.Path == res.AbsolutePath)) &&
					a.Explorer.RevealDirectory(targetWT, rel) {
					a.selectRightPanel(RightTabFiles, targetWT)
					a.InvalidateViews()
				} else if a.isLocalWorktree(cl, targetWT) && filepath.IsAbs(res.AbsolutePath) {
					// Reveal rather than launch: a directory may be an app bundle.
					mygo.Shell.ShowItemInFolder(res.AbsolutePath)
				} else {
					a.PostToast("Folder is outside the current workspace: " + pathPart)
				}
			})
			return
		}
		if t := res.OpenTarget; rel == "" && t != nil && t.Kind == "absolute-file" && t.GrantID != "" {
			// Files outside every workspace come back with a read-only grant.
			a.openOutsideFile(cl, wtID, t.AbsolutePath, t.GrantID, max(line-1, 0), max(col-1, 0))
			return
		}
		if rel == "" {
			rel = pathPart
		}
		a.openFileAsync(targetWT, rel, max(line-1, 0), max(col-1, 0))
	}()
}

// HandleAppShortcut routes allowed Cmd/Ctrl shortcuts intercepted while focus is inside a terminal.
func (a *App) HandleAppShortcut(mods ui.Modifiers, key ui.Key) bool {
	if mods&ui.Cmd == 0 {
		return false
	}
	if a.migrationRequired() {
		return false
	}
	if a.currentSection() == apprail.SectionSettings {
		if key == ui.KeyW {
			a.backFromSettings()
			return true
		}
		return key == ui.KeyComma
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
		a.openSettings()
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
	if a.visibleTermBuf == nil {
		a.visibleTermBuf = make(map[string]bool)
	} else {
		clear(a.visibleTermBuf)
	}
	a.Layout.Lock()
	collect := func(pane *splittree.Node) {
		if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
			return
		}
		tab := pane.Tabs[pane.ActiveTab]
		if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
			a.visibleTermBuf[tab.TerminalHandle] = true
		}
	}
	var zoomed *splittree.Node
	if a.Layout.ZoomedPaneID != "" {
		zoomed = a.Layout.FindPane(a.Layout.ZoomedPaneID)
	}
	if zoomed != nil {
		collect(zoomed)
	} else {
		a.Layout.ForEachPane(collect)
	}
	a.Layout.Unlock()
	a.TermManager.SetVisibleHandles(a.visibleTermBuf)
}

func (a *App) renderBackgroundBrowsers(c *ui.Context) {
	if a.BrowserManager == nil || a.BrowserManager.RenderBackground == nil {
		return
	}
	// Keep active browser WebViews mounted in the 0x0 background host (visible = nil) while viewing Settings or Automations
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
		if a.visibleBrowserBuf != nil {
			clear(a.visibleBrowserBuf)
		}
		a.Layout.Lock()
		a.Layout.ForEachPane(func(pane *splittree.Node) {
			if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
				return
			}
			tab := pane.Tabs[pane.ActiveTab]
			if tab.Kind == splittree.TabBrowser && tab.DocFilePath == "" && tab.URL != "" {
				if a.visibleBrowserBuf == nil {
					a.visibleBrowserBuf = make(map[string]bool)
				}
				if k := browserStateKey(tab); k != "" {
					a.visibleBrowserBuf[k] = true
				}
				if tab.ActivePageID != "" {
					a.visibleBrowserBuf[tab.ActivePageID] = true
				}
				if tab.BrowserWorkspaceID != "" {
					a.visibleBrowserBuf[tab.BrowserWorkspaceID] = true
				}
				if tab.RemoteTabID != "" {
					a.visibleBrowserBuf[tab.RemoteTabID] = true
				}
			}
		})
		a.Layout.Unlock()
		if len(a.visibleBrowserBuf) > 0 {
			visible = a.visibleBrowserBuf
		}
	}
	a.BrowserManager.RenderBackground(c, visible)
}

func (a *App) syncDockBadge(snap state.Snapshot) {
	if a.SetDockBadge == nil {
		return
	}
	if snap.Version != 0 && a.lastBadgeVer == snap.Version {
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
		label = strconv.Itoa(blocked)
	}
	if snap.Version != 0 {
		a.lastBadgeVer = snap.Version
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
	a.syncCloudProfile()
	a.syncExplorerWorkspaceScope(snap)
	scopeWorktree, _ := a.explorerScopeFor(snap)
	if cl := a.Client(); cl != a.searchClient || scopeWorktree.ID != a.searchWorktreeID {
		a.searchClient, a.searchWorktreeID = cl, scopeWorktree.ID
		a.Search.ResetResults()
	}
	// The sidebar and tab strip can change the active pane during this frame.
	defer a.syncVisibleTerminals()
	a.syncDockBadge(snap)

	a.renderToasts(c)
	pal := a.palette()
	c.SetTheme(pal.UITheme())

	if a.migrationRequired() {
		a.renderMigrationModal(c, pal)
		return
	}
	if a.currentSection() != apprail.SectionSettings && a.Bots.NewBot == nil {
		a.handleGlobalShortcuts(c, snap)
	}
	a.Sidebar.SyncMachineScope(a.Layout, a.Layout.SidebarMachineScope)
	a.renderBackgroundBrowsers(c)

	ui.Row(c).Fill().Background(pal.BgChrome).Children(func() {
		railVisible := a.settings == nil || a.settings.ShowAppRail
		section := a.currentSection()
		if railVisible {
			showSidebar := func(activity bool) {
				wasThreads := a.Sidebar.ThreadsSelected
				a.Sidebar.SetActivity(activity)
				if wasThreads {
					a.saveAppPreferences()
				}
				a.SetActiveSection(apprail.SectionWorkspaces)
				if a.Layout.SidebarCollapsed {
					a.Layout.SidebarCollapsed = false
					a.persistLayoutAsync()
				}
			}
			apprail.Render(c, apprail.Props{
				ActiveSection:        section,
				SidebarCollapsed:     a.Layout.SidebarCollapsed,
				AutomationsAttention: a.Automations != nil && a.Automations.HasAttention(),
				ShowBots:             a.botsMeta.enabled.Load(),
				BotsAttention:        a.botsAttention(),
				PairedMobiles:        snap.Runtime.PairedMobiles,
				Palette:              pal,
				ActivityActive:       a.Sidebar.Activity,
				ActivityAttention:    sidebar.HasAttention(snap, a.machineCatalogsForSidebar(snap)),
				OnSelectActivity: func() {
					if a.Sidebar.Activity && section == apprail.SectionWorkspaces && !a.Layout.SidebarCollapsed {
						a.Layout.SidebarCollapsed = true
						a.persistLayoutAsync()
						return
					}
					showSidebar(true)
				},
				OnSelectWorkspaces: func() {
					if a.Sidebar.Activity || a.Sidebar.ThreadsSelected {
						showSidebar(false)
						return
					}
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
				OnSelectBots:   func() { a.SetActiveSection(apprail.SectionBots) },
				OnOpenPairing:  a.openPairing,
				OnOpenSettings: a.openSettings,
			})
		}

		a.pollBotsMeta(section == apprail.SectionBots)
		if section == apprail.SectionSettings {
			a.renderSettings(c, snap, pal)
			return
		}
		if section == apprail.SectionAutomations {
			automations.Render(c, a.Automations, a.automationsCallbacks(snap, pal, railVisible))
			return
		}

		rightOpen := a.Layout.RightPanelVisible
		centerMin := float32(420)
		if section == apprail.SectionBots {
			rightOpen = a.Bots.HasDetail() && !a.Bots.Panel.Hidden
		}
		if rightOpen {
			centerMin = workbenchMin + rightSidebarMin + 1
		}
		renderCenter := func() {
			if section == apprail.SectionBots {
				cb := a.botsCallbacks(pal, railVisible)
				cb.Embedded = !a.Layout.SidebarCollapsed && !a.Sidebar.Activity && !a.Sidebar.ThreadsSelected
				bots.Render(c, a.Bots, cb)
				return
			}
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

	// Workspace overlays and shortcuts must not act on hidden tabs.
	if a.currentSection() == apprail.SectionSettings {
		return
	}
	if a.Bots.NewBot != nil {
		a.renderNewBot(c, pal)
	}
	// Modals & Command Palette
	if chosenID, ok := command.Palette(c, &a.Palette, a.commandPaletteItems(snap)); ok {
		a.dispatchCommand(chosenID, snap)
	}

	a.renderAddPathModal(c, pal)
	a.renderProjectMembers(c, pal)
	a.renderMigrationModal(c, pal)
	a.renderUpdateNotices(c, pal)
	a.renderTerminalRename(c, pal)

	explorer.RenderQuickOpenModal(c, a.Search, explorer.SearchCallbacks{
		Palette:        pal,
		WorktreeID:     scopeWorktree.ID,
		CanToggleScope: a.explorerCanToggleScope(snap),
		ScopeIsActive:  a.Explorer.ActiveWorkspaceScope(),
		OnToggleScope:  func() { a.toggleExplorerWorkspaceScope(snap) },
		OnSearchPaths:  a.searchPathsAsync,
		OnOpenFileAtLine: func(relPath string, line, col int) {
			a.openSearchResult(scopeWorktree.ID, relPath, line, col)
		},
	})

	var enableLAN func()
	if snap.Runtime.BindMode != "paired" && a.Supervisor.CanRestart() {
		enableLAN = func() { go a.restartOrcadBindMode(orcad.BindModeLAN) }
	}
	pairingCtx := a.pairingWatchCtx
	pairingReach := a.Pairing.Reach
	pairing.RenderModal(c, a.Pairing, pairing.Callbacks{
		CloudEmail: a.cloudEmail(),
		OnCloudSettings: func() {
			if a.pairingWatchCancel != nil {
				a.pairingWatchCancel()
				a.pairingWatchCancel = nil
				a.pairingWatchCtx = nil
			}
			a.Pairing.Clear()
			a.Pairing.Open = false
			a.openCloudSettings()
		},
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
		a.openSettings()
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
	ui.Column(c).Fill().MinWidth(0).Background(p.BgBase).Children(func() {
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
							a.openSettings()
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
	// Bots are this computer's: a window on a remote server shows none, so Projects keeps the column.
	renderBots := func(c *ui.Context) {
		cb := a.botsCallbacks(p, false)
		cb.OnOpen = func() { a.SetActiveSection(apprail.SectionBots) }
		cb.OnEnable = func() {
			a.Bots.Busy["enable"] = true
			a.botsDo("Enabling Bots", "", "enable", botsCallTimeout, "settings.update", map[string]any{"gorcaBotsEnabled": true}, nil)
		}
		bots.RenderSidebar(c, a.Bots, cb, a.currentSection() == apprail.SectionBots)
		// Folding Bots lasts across launches, as folding Projects does.
		if a.Sidebar != nil && a.Sidebar.BotsFolded != a.Bots.Folded {
			a.Sidebar.BotsFolded = a.Bots.Folded
			a.saveAppPreferences()
		}
	}
	if cl := a.Client(); cl != nil && cl.Local == nil {
		renderBots = nil
	}
	return sidebar.Callbacks{
		BotHomes:   a.botHomeIDs(),
		RenderBots: renderBots,
		BotsFolded: a.Bots.Folded,
		Palette:    p,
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
		OnBrowseProject:    func() { a.SetActiveSection(apprail.SectionWorkspaces); a.triggerBrowseProjectFolder() },
		OnProjectAction:    a.projectAction,
		OnWorkspaceAction:  a.workspaceAction,
		ProjectDiscoveries: a.projectBadges(),
		OnSelectWorktree: func(wtID string) {
			a.SetActiveSection(apprail.SectionWorkspaces)
			a.activateWorktree(wtID)
		},
		Machines: a.machineCatalogsForSidebar(snap),
		OnSelectMachineSpace: func(id string, wt state.Worktree) {
			a.SetActiveSection(apprail.SectionWorkspaces)
			a.selectMachineSpace(id, wt)
		},
		OnOpenMachineProject: func(id string, project state.Project) {
			a.SetActiveSection(apprail.SectionWorkspaces)
			a.openMachineProject(id, project)
		},
		OnRenameMachine: a.renameMachine,
		OnConnectMachine: func(id string) {
			if a.OnActivateMachine != nil {
				a.OnActivateMachine(MachineActivation{MachineID: id})
			}
		},
		OnCreateSpace: func(repoID, name, baseBranch string, gitWorktree bool, finish func(error) bool) {
			if cl := a.Client(); cl != nil {
				go a.createSpace(cl, repoID, name, baseBranch, gitWorktree, finish)
			} else {
				finish(errors.New("Connect to a machine before creating a workspace."))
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
		OnUpdateWorkspace: func(machineID, wtID, field string, value any) {
			go a.changeMachineCatalog(machineID, "Update workspace failed", func(ctx context.Context, c *orcarpc.Client) error {
				return c.UpdateWorkspace(ctx, wtID, field, value)
			})
		},
		OnRemoveWorktree: func(machineID, wtID string) {
			// Git deletes the whole checkout, which can take minutes; say so
			// now, since the row only leaves the sidebar once git is done.
			a.PostToast("Removing workspace…")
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
		OnCloseAgent:         a.closeAgent,
		ThreadsEnabled:       a.settings != nil && a.settings.ExperimentalThreads,
		LoadThreads:          a.loadThreads,
		OnOpenThread:         a.openThread,
		OnCloseThread:        a.closeThread,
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
		OnOpenSettings:        a.openSettings,
		OnOpenMachines:        a.openMachinesSettings,
		LoadResources:         a.loadResources,
		LoadRemoteResources:   a.loadRemoteResources,
		RunResourceAction:     a.runResourceAction,
		OnOpenResourcePTY:     a.openResourcePTY,
		OnOpenResourceSurface: a.openResourceSurface,
		CanRestartDaemon:      a.Supervisor.CanRestart(),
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
		RailVisible:          a.settings == nil || a.settings.ShowAppRail,
		OnPreferencesChanged: a.saveAppPreferences,
		OnHideAutomationsChanged: func(hide bool) {
			if a.Sidebar != nil {
				a.Sidebar.HideAutomationWorkspaces = hide
			}
			a.saveAppPreferences()
		},
	}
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
