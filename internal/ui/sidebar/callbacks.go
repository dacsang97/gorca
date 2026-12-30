package sidebar

import (
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/hostpicker"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

// Callbacks connects the sidebar to the window. Render takes it once per
// mount, so which functions are nil is fixed then. The sidebar follows the
// functions that say what to show, the ones listed first and the titles; nil
// is the zero value. They are read again when a signal they read changes and
// when State.Rev is touched.
type Callbacks struct {
	// Snap is the catalog of the window's active machine.
	Snap func() state.Snapshot
	// Machines lists every machine; none shows Snap as one machine.
	Machines func() []MachineCatalog
	// BotHomes holds the bots' home workspaces of every machine, by BotHomeKey.
	// BotWorkspaces holds workspaces created or owned by bots, hidden from Projects when HideBotWorkspaces is on.
	// BotOf is the bot whose home a workspace is, nil for any other workspace.
	BotHomes       func() map[string]bool
	BotWorkspaces  func() map[string]bool
	BotOf          func(machineID, worktreeID string) *BotMark
	BotItems       func() []BotItemActivity
	OnOpenBotItem  func(BotItemActivity)
	OnMarkBotItems func([]BotItemActivity, BotItemAction)
	// RenderBots makes the Bots section above Projects, once per mount; nil when this window never
	// shows bots. ShowBots reports whether the section shows now; nil is always.
	// BotsFolded reports that section folded to its header.
	RenderBots       func()
	ShowBots         func() bool
	BotsFolded       func() bool
	CanRestartDaemon func() bool
	// WorkspaceVisible reports whether workspace content is on screen. Nil is true; a hidden
	// workspace keeps its catalog and tab identity, but none of its rows is selected.
	WorkspaceVisible func() bool
	// Active agent identity for the currently focused pane/tab on the active machine.
	ActiveTerminalHandle func() string
	ActiveSessionID      func() string
	ActiveAgentID        func() string
	// ProjectDiscoveries is the count of unseen repositories, keyed by project ID.
	ProjectDiscoveries func() map[string]int
	// RailVisible indicates the 40px Left App Rail is mounted at x = 0 so macOS
	// header padding adjusts from 76px -> 36px (40 + 36 = 76px) and collapsed rail 72px -> 48px.
	RailVisible func() bool

	Palette              theme.Palette
	TerminalTitle        func(handle string) string
	MachineTerminalTitle func(machineID, handle, provider string) string
	TerminalSummary      func(machineID, handle string) string // owner-local last assistant text
	// LoadThreads returns the threads known now and whether more are loading.
	// The sidebar calls it after each change while Projects shows, never from a
	// binding, so it may start a load.
	LoadThreads      func([]MachineCatalog) ([]Thread, bool)
	ThreadTabs       func(machineID, workspaceID string) []ThreadTab
	OnOpenThreadTab  func(ThreadTab)
	OnCloseThreadTab func(ThreadTab)
	// OnStartThread starts a chat in a workspace of a machine and opens it. An empty workspace is
	// the machine's Home, and an empty machine is local.
	OnLaunchThread func(machineID, worktreeID string)
	OnStartThread  func(machineID, worktreeID string)
	StartingThread func() bool

	OnOpenPalette    func()
	OnBrowseProject  func()
	OnSelectWorktree func(worktreeID string)
	// OnCreateSpace makes a workspace on any machine. finish reports whether the form still waited.
	OnCreateSpace     func(ask NewSpace, finish func(error) bool)
	OnArchiveWorktree func(worktreeID string)
	OnUpdateWorkspace func(machineID, worktreeID, field string, value any)
	CanHandToBot      func() bool
	OnHandToBot       func(machineID string, worktree state.Worktree)
	RenderHandToBot   func()
	// OnRemoveWorktree, OnRemoveProject and OnSetProjectColor act on the
	// machine that holds the item (machineID "" is this computer), whichever
	// machine is active.
	OnRemoveWorktree func(machineID, worktreeID string)
	// OnRenameWorkspace renames a Space (worktree or folder workspace) on the
	// machine that holds it; name is trimmed and not empty.
	OnRenameWorkspace func(machineID, worktreeID, name string)
	// OnRemoveProject removes a project (repo) from the list; files stay on disk.
	OnRemoveProject func(machineID, repoID string)
	// OnSetProjectColor stores a project color (#rrggbb).
	OnSetProjectColor     func(machineID, repoID, color string)
	OnJumpToAgent         func(agent *state.AgentItem)
	OnPeekAgent           func(agent *state.AgentItem)
	OnSetAgentUnread      func(agent *state.AgentItem, unread bool)
	OnCloseAgent          func(agent *state.AgentItem) // closes the agent's own tab on its machine
	OnOpenThread          func(Thread)
	OnForkThreadTerminal  func(Thread)
	OnCloseThread         func(Thread)
	OnDeleteThread        func(Thread)
	OnToggleCollapse      func()
	OnSplitChanged        func()
	OnOpenPairing         func()
	OnOpenSettings        func()
	OnOpenMachines        func(add bool)
	LoadResources         func(cleanup bool, done func(ResourceSnapshot, error))
	LoadRemoteResources   func(machineID string, done func(ResourceSnapshot, error))
	RunResourceAction     func(action, id string, ptys orcarpc.EndResourcePTYs, done func(error))
	OnOpenResourcePTY     func(orcarpc.ResourcePTY)
	OnOpenResourceSurface func(ResourceSurface)

	OnSelectMachineSpace func(machineID string, space state.Worktree)
	// OnOpenMachineProject opens the workspace form on a project of any machine.
	OnOpenMachineProject func(machineID string, project state.Project)
	// OnNewSpaceTarget tells that the form moved to another project or machine, to load its
	// branches and agents.
	OnNewSpaceTarget func(machineID string, project state.Project)
	// Hosts lists the computers a workspace can be on, with the ones to connect to first.
	Hosts         func() []hostpicker.Host
	OnConnectHost func(hostpicker.Host)
	// OnAddProject and OnSetProjectLocation ask for a folder, of any machine or of one, and
	// give placed the project it became.
	OnAddProject         func(machineID string, placed func(machineID string, project state.Project))
	OnSetProjectLocation func(machineID, project string, placed func(machineID string, project state.Project))
	// OnProjectAction dispatches operations on a project or workspace group:
	// add, create, clone, scan, manage, rename, or detach.
	OnProjectAction func(machineID string, project state.Project, action string)
	// OnWorkspaceAction opens a new terminal or agent for a workspace.
	OnWorkspaceAction func(machineID string, worktree state.Worktree, action string)
	OnConnectMachine  func(machineID string)
	// OnRenameMachine sets the label GOrca shows for a saved machine; ""
	// restores the saved name.
	OnRenameMachine func(machineID, label string)
	// OnMachineScopeChanged receives the scope after the user changes it, so
	// it can be saved; nil means all machines.
	OnMachineScopeChanged func(scope []string)
	// OnFilterDismissed returns the focus to the workspace when Escape leaves
	// an empty filter field.
	OnFilterDismissed func()
	// OnHideAutomationsChanged persists changes to `HideAutomationWorkspaces`.
	OnHideAutomationsChanged func(hide bool)
	// OnHideBotWorkspacesChanged persists changes to `HideBotWorkspaces`.
	OnHideBotWorkspacesChanged func(hide bool)
	OnPreferencesChanged       func()
}

func workspaceVisible(cb Callbacks) bool {
	return cb.WorkspaceVisible == nil || cb.WorkspaceVisible()
}

// get calls an optional prop; nil is the zero value.
func get[T any](fn func() T) (v T) {
	if fn != nil {
		v = fn()
	}
	return v
}

func saveOptions(cb Callbacks) {
	if cb.OnPreferencesChanged != nil {
		cb.OnPreferencesChanged()
	}
}

func (s *State) resetFilters(cb Callbacks) {
	s.ClearFilter()
	if !s.Activity && cb.OnMachineScopeChanged != nil {
		cb.OnMachineScopeChanged(nil)
	}
	saveOptions(cb)
}
