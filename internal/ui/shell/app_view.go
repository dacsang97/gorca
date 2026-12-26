package shell

import (
	"context"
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
	"github.com/dacsang97/gorca/internal/ui/pairing"
	"github.com/dacsang97/gorca/internal/ui/rx"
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

const (
	leftSidebarMin  = 200
	workbenchMin    = 280
	rightSidebarMin = 280
	// MinWorkspaceWidth leaves room for the 40px app rail, both sidebars, resize seams, and the workbench.
	MinWorkspaceWidth = 808
)

// App owns Gorca's pure-MyGo desktop state and wires every surface to internal/state and internal/orcarpc.
type App struct {
	// rev is touched on the UI thread after a change of the App: see Refresh.
	rev rx.Rev
	// refreshing is set while a refresh asked for has not run yet.
	refreshing atomic.Bool
	// titles names the terminals for the sidebar; nil until read after a change.
	titles       *terminalTitles
	chatRedraws  sync.Map // of *chatpane.SessionState: a redraw is on its way
	chatStatuses map[string]chatStatus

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
	terminalOSCTitles  map[string]string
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
	chatClients       map[string]*orcarpc.Client
	chatMachines      map[string]string
	editorMachines    map[*editorpane.DocState]string
	botClients        map[string]*orcarpc.Client
	botDialMu         sync.Mutex
	botDialWait       map[string]*sync.Mutex
	remoteLaunchers   map[*orcarpc.Client]*launcherHost
	availStreamMu     sync.Mutex
	availStreamFor    *orcarpc.Client
	availStreamStop   context.CancelFunc
	availStreams      map[*orcarpc.Client]context.CancelFunc
	lastBadgeVer      uint64
	lastBadge         string
	cachedPaletteVer  uint64
	cachedPalette     []command.Item
	cachedAgentIdxVer uint64
	cachedAgentIdx    *agentTabIndex
	visibleTermBuf    map[string]bool

	projectDialog    *projectMembersDialog
	discovery        projectDiscovery
	discoveryRunning atomic.Bool
	AddPathModalOpen *ui.Signal[bool]
	AddPathInput     *ui.Signal[string]
	terminalRename   terminalRenameState

	Sidebar                *sidebar.State
	Automations            *automations.State
	Bots                   *bots.State
	botsMeta               botsMeta
	activeSection          string
	autoPollMu             sync.Mutex
	autoPollCancel         context.CancelFunc
	hasActiveRemoteAutoRun atomic.Bool
	pendingAutoFocus       *pendingAutomationFocus
	Palette                *command.State
	Explorer               *explorer.TreeState
	Search                 *explorer.SearchState
	searchClient           *orcarpc.Client
	searchWorktreeID       string
	GitPanel               *gitpane.PanelState
	settings               *settings.State
	Pairing                *pairing.State
	RightTab               RightPanelTab
	workspaceTabs          *tabstrip.State
	// workbenchFocus asks the terminal on screen to take the keyboard.
	workbenchFocus *ui.Signal[bool]
	peek           peekState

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

// TerminalSizingOwner names another client the daemon reports as controlling a
// terminal's viewport. It never carries a client-supplied name.
type TerminalSizingOwner uint8

const (
	TerminalSizingNone TerminalSizingOwner = iota
	TerminalSizingMobile
	TerminalSizingOtherWindow
)

// TerminalAdapter decouples headless shell tests (which don't load libghostty-vt)
// from live desktop terminal sessions.
type TerminalAdapter struct {
	// Render shows the terminal of handle for as long as the view calling it lasts.
	Render            func(handle string, props TerminalViewProps)
	Status            func(handle string) (connected bool, attaching bool, errMsg string)
	Attach            func(ctx context.Context, handle, worktreeID string)
	Detach            func(handle string)
	DetachAll         func()
	SetVisibleHandles func(visible map[string]bool)
	ClearErr          func(handle string)
	SetFontSize       func(size int)
	OpenPeek          func(ctx context.Context, client *orcarpc.Client, ownClient bool, machineID, handle string, onDismiss func()) (render func(theme.Palette), close func(), err error)
	// SizingOwner reports the other client the daemon says controls handle's
	// viewport. It is followed.
	SizingOwner func(handle string) TerminalSizingOwner
	// RestoreFit runs the daemon reclaim action for handle.
	RestoreFit func(handle string)
}

// TerminalViewProps is what the shell gives a terminal's view. Its conditions are followed.
type TerminalViewProps struct {
	Palette theme.Palette
	// ContinueInChat adds the hand-off row to the terminal's menu.
	ContinueInChat func() bool
	// WantsFocus asks for the keyboard focus; OnFocusTaken runs once the terminal has it.
	WantsFocus   func() bool
	OnFocusTaken func()
	OnRetry      func()
	OnNewTerm    func()
	OnAction     func(label string)
}

func NewApp(store *state.Store, sup *orcad.Supervisor, layoutPath string) *App {
	layout, err := splittree.LoadLayout(layoutPath)
	if err != nil {
		layout = splittree.NewDefaultLayout()
	}
	return &App{
		Store:            store,
		Supervisor:       sup,
		Layout:           layout,
		LayoutPath:       layoutPath,
		BaseLayoutPath:   layoutPath,
		Sidebar:          sidebar.NewState(),
		Automations:      automations.NewState(),
		Bots:             bots.NewState(),
		activeSection:    apprail.SectionWorkspaces,
		Explorer:         explorer.NewTreeState(),
		Search:           explorer.NewSearchState(),
		GitPanel:         gitpane.NewPanelState(),
		settings:         settings.NewState(),
		Pairing:          pairing.NewState(),
		RightTab:         RightTabFiles,
		Palette:          command.NewState(),
		workspaceTabs:    tabstrip.NewState(),
		workbenchFocus:   ui.NewSignal(false),
		peek:             newPeekState(),
		botsMeta:         botsMeta{files: newBotFilesPanel()},
		chatStatuses:     make(map[string]chatStatus),
		AddPathModalOpen: ui.NewSignal(false),
		AddPathInput:     ui.NewSignal(""),
		terminalRename:   terminalRenameState{name: ui.NewSignal(""), open: ui.NewSignal(false)},
		Migration:        &MigrationModalState{},
		Browsers:         make(map[string]*browserpane.State),
		Chats:            make(map[string]*chatpane.SessionState),
		Docs:             make(map[string]*editorpane.DocState),
		docLoads:         make(map[string]*editorDocLoad),
		Diffs:            make(map[string]*gitpane.DiffReviewState),
		Comments:         make(map[string][]gitpane.ReviewComment),
		chatCancels:      make(map[string]context.CancelFunc),
		chatClients:      make(map[string]*orcarpc.Client),
		chatMachines:     make(map[string]string),
		editorMachines:   make(map[*editorpane.DocState]string),
		botClients:       make(map[string]*orcarpc.Client),
		botDialWait:      make(map[string]*sync.Mutex),
		remoteLaunchers:  make(map[*orcarpc.Client]*launcherHost),
		availStreams:     make(map[*orcarpc.Client]context.CancelFunc),
		wakingTabs:       make(map[string]bool),
		machineRefresh:   make(chan struct{}, 1),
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
	a.terminalOSCTitles = nil
	a.sessionTabTitles = nil
	a.sleepingWorkspaces = nil
	a.tabSelection, a.tabSelectionQueued, a.tabSnapshotRevisions = nil, nil, nil
	a.hostTabSnapshots = nil
	if a.tabSelectionCancel != nil {
		a.tabSelectionCancel()
	}
	clear(a.restoringTabs)
	clear(a.wakingTabs)
	old := a.client
	for id, cancel := range a.chatCancels {
		if chCl := a.chatClients[id]; chCl == nil || chCl == old {
			cancel()
			delete(a.chatCancels, id)
			delete(a.chatClients, id)
			delete(a.chatMachines, id)
		}
	}
	if old != nil {
		a.availStreamMu.Lock()
		if a.availStreamFor == old && a.availStreamStop != nil {
			a.availStreamStop()
			a.availStreamStop = nil
			a.availStreamFor = nil
		}
		if stop := a.availStreams[old]; stop != nil {
			stop()
			delete(a.availStreams, old)
		}
		a.availStreamMu.Unlock()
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

// persistLayoutAsync shows and saves a change of the layout. Any goroutine may call it.
func (a *App) persistLayoutAsync() {
	a.InvalidateViews()
	a.saveLayoutSoon()
}

// saveLayoutSoon saves the layout once its changes pause.
func (a *App) saveLayoutSoon() {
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
	a.mu.Lock()
	if a.terminalOSCTitles == nil {
		a.terminalOSCTitles = make(map[string]string)
	}
	a.terminalOSCTitles[handle] = cleaned
	a.mu.Unlock()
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
	if changed {
		a.InvalidateViews()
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
		a.Palette.Open.Set(!a.Palette.Open.Peek())
	case ui.KeyP:
		if shift {
			a.Palette.Open.Set(!a.Palette.Open.Peek())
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
		a.setSidebarCollapsed(!a.Layout.SidebarCollapsed)
	case ui.KeyComma:
		a.openSettings()
	default:
		return false
	}
	a.InvalidateViews()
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
