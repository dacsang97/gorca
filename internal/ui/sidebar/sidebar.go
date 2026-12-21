package sidebar

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type State struct {
	Preferences
	Activity                  bool
	activityQuery             string
	activityTargets           []*state.AgentItem
	threadQuery               string
	threadTargets             []Thread
	threadsList               ui.ListState
	scopeExempt               *state.AgentItem
	optionsOpen, statusOpen   bool
	newWorkspaceMenu          bool
	optionsPage, projectQuery string
	focusPending              bool

	ProjectsList ui.ListState
	AgentsList   ui.ListState

	// botsDrag is a drag of the Bots/Projects seam; projectsListHeight is the Projects list's
	// height in the last frame, which bounds how far the seam goes down.
	botsDrag           botsDrag
	projectsListHeight float32

	CollapsedParents  map[string]bool
	collapsedProjects map[string]bool
	projectMenus      map[string]*bool // open state of each sidebar context menu
	removeTarget      removeTarget     // item a Remove menu action waits to confirm
	removeOpen        bool
	renameTarget      renameTarget // Space a Rename menu action is renaming
	renameName        string
	renameOpen        bool
	machineRename     uikit.MachineRename // machine a Rename Machine action is renaming
	collapsedStatuses map[state.Urgency]bool
	pinnedAgents      map[string]bool

	// MachineScope holds the keys of the machines the sidebar shows. Empty
	// shows every machine; scopeOnline stands for every reachable one.
	MachineScope []string
	// FilterQuery narrows Projects by project, space, branch and path names.
	FilterQuery string

	// HideAutomationWorkspaces hides spaces created by `new_per_run` automations unless active or needing attention.
	HideAutomationWorkspaces bool

	scopeOwner      any
	scopeOpen       bool
	resources       resourceManager
	filterField     ui.Handle
	filterFocused   bool
	filterCursor    int
	filterTargets   []projectRow
	lastQuery       string
	newSpaceOpen    bool
	newSpaceProject state.Project
	newSpaceName    string
	newSpaceBase    string
	newSpaceMode    int
	createPending   bool
	createError     string
	draftID         uint64
	branchMenu      bool
	baseBranches    []string

	cachedRowsVer        uint64
	cachedRowsHostFilter string
	cachedRows           []projectRow
}

func NewState() *State {
	return &State{
		Preferences:      Preferences{AgentSortMode: "priority", ShowIdleAgents: true},
		CollapsedParents: make(map[string]bool),
	}
}

// OpenNewSpace opens a fresh form, defaulting to the shared project directory.
func (s *State) OpenNewSpace(project state.Project) {
	s.CloseNewSpace()
	s.newSpaceProject = project
	s.newSpaceOpen = true
}

// FocusFilter reveals and focuses search in the current view.
func (s *State) FocusFilter() {
	if s.Activity {
		s.HideSearch = false
	}
	s.focusPending = true
	s.filterField.Focus()
}

func (s *State) SetActivity(on bool) {
	s.Activity = on
	s.ThreadsSelected = false
	s.threadTargets = nil
	s.newWorkspaceMenu = false
	s.statusOpen = false
	s.filterFocused = false
	s.optionsOpen, s.scopeOpen = false, false
	s.filterCursor = 0
	s.filterTargets = nil
	s.activityTargets = nil
	s.scopeExempt = nil
	s.lastQuery = ""
}

func (s *State) query() *string {
	if s.ThreadsSelected {
		return &s.threadQuery
	}
	if s.Activity {
		return &s.activityQuery
	}
	return &s.FilterQuery
}

func (s *State) scope() *[]string {
	if s.Activity {
		return &s.ActivityMachines
	}
	return &s.MachineScope
}

// FilterActive reports whether the text, status or machine scope narrows the
// sidebar.
func (s *State) FilterActive() bool {
	return *s.query() != "" || s.filterCount() > 0
}

// ClearFilter resets the current view without changing the other view.
func (s *State) ClearFilter() {
	if s.Activity {
		s.activityQuery = ""
		s.ActivityMachines = nil
		s.ActivityScope = Scope{}
		s.UnreadOnly = false
		s.ShowIdleAgents = true
		s.Status = ""
		s.filterCursor = 0
		return
	}
	s.ProjectScope = Scope{}
	s.HideAutomationWorkspaces = false
	s.HideSleeping, s.IncludeSleepingMain, s.HideDefault, s.HideDetached = false, false, false, false
	s.FilterQuery = ""
	s.FilterAttention, s.FilterRunning = false, false
	s.MachineScope = nil
	s.filterCursor = 0
}

// SyncMachineScope loads a saved scope whenever owner, the layout that keeps
// it, changes; within one owner the sidebar's own changes stand.
func (s *State) SyncMachineScope(owner any, scope []string) {
	if owner == s.scopeOwner {
		return
	}
	s.scopeOwner = owner
	s.MachineScope = slices.Clone(scope)
}

func (s *State) filter() projectFilter {
	f := newProjectFilter(s.FilterQuery, s.FilterAttention, s.FilterRunning)
	f.scope = s.ProjectScope
	f.hideSleeping = s.HideSleeping
	f.includeMain = s.IncludeSleepingMain
	f.hideDefault = s.HideDefault
	f.hideDetached = s.HideDetached
	f.scope.HideAutomation = s.HideAutomationWorkspaces
	return f
}

// CloseNewSpace discards the form when switching projects or execution hosts.
func (s *State) CloseNewSpace() {
	s.newSpaceOpen = false
	s.newSpaceProject = state.Project{}
	s.newSpaceName = ""
	s.newSpaceBase = ""
	s.newSpaceMode = 0
	s.draftID++
	s.createPending = false
	s.createError = ""
	s.baseBranches = nil
	s.branchMenu = false
}

type Callbacks struct {
	// RenderBots draws the Bots section above Projects; nil when this window shows no bots.
	// BotsFolded reports that section folded to its header.
	RenderBots           func(*ui.Context)
	BotsFolded           bool
	BotHomes             map[string]bool
	Palette              theme.Palette
	TerminalTitle        func(handle string) string
	MachineTerminalTitle func(machineID, handle, provider string) string
	TerminalSummary      func(machineID, handle string) string // owner-local last assistant text
	OnOpenPalette        func()
	OnBrowseProject      func()
	OnSelectWorktree     func(worktreeID string)
	OnCreateSpace        func(repoID, name, baseBranch string, gitWorktree bool, finish func(error) bool)
	OnArchiveWorktree    func(worktreeID string)
	OnUpdateWorkspace    func(machineID, worktreeID, field string, value any)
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
	OnSetAgentUnread      func(agent *state.AgentItem, unread bool)
	OnCloseAgent          func(agent *state.AgentItem) // closes the agent's own tab on its machine
	ThreadsEnabled        bool
	LoadThreads           func([]MachineCatalog) ([]Thread, bool)
	OnOpenThread          func(Thread)
	OnCloseThread         func(Thread)
	OnToggleCollapse      func()
	OnSplitChanged        func()
	OnOpenPairing         func()
	OnOpenSettings        func()
	OnOpenMachines        func(add bool)
	LoadResources         func(cleanup bool, done func(ResourceSnapshot, error))
	LoadRemoteResources   func(machineID string, done func(ResourceSnapshot, error))
	RunResourceAction     func(action, id string, ptys orcarpc.EndResourcePTYs, done func(error))
	CanRestartDaemon      bool
	OnOpenResourcePTY     func(orcarpc.ResourcePTY)
	OnOpenResourceSurface func(ResourceSurface)

	// Active agent identity for the currently focused pane/tab on the active machine.
	ActiveTerminalHandle string
	ActiveSessionID      string
	ActiveAgentID        string

	Machines             []MachineCatalog
	OnSelectMachineSpace func(machineID string, space state.Worktree)
	OnOpenMachineProject func(machineID string, project state.Project)
	// OnProjectAction dispatches operations on a project or workspace group:
	// add, create, clone, scan, manage, rename, or detach.
	OnProjectAction func(machineID string, project state.Project, action string)
	// OnWorkspaceAction opens a new terminal or agent for a workspace.
	OnWorkspaceAction func(machineID string, worktree state.Worktree, action string)
	// ProjectDiscoveries is the count of unseen repositories, keyed by project ID.
	ProjectDiscoveries map[string]int
	OnConnectMachine   func(machineID string)
	// OnRenameMachine sets the label GOrca shows for a saved machine; ""
	// restores the saved name.
	OnRenameMachine func(machineID, label string)
	// OnMachineScopeChanged receives the scope after the user changes it, so
	// it can be saved; nil means all machines.
	OnMachineScopeChanged func(scope []string)
	// OnFilterDismissed returns the focus to the workspace when Escape leaves
	// an empty filter field.
	OnFilterDismissed func()
	// RailVisible indicates the 40px Left App Rail is mounted at x = 0 so macOS
	// header padding adjusts from 76px -> 36px (40 + 36 = 76px) and collapsed rail 72px -> 48px.
	RailVisible bool
	// OnHideAutomationsChanged persists changes to `HideAutomationWorkspaces`.
	OnHideAutomationsChanged func(hide bool)
	OnPreferencesChanged     func()
}

// Render shows one full-height sidebar body. Older layouts retain their split position.
func Render(c *ui.Context, s *State, snap state.Snapshot, _ *float32, collapsed bool, cb Callbacks) {
	p := cb.Palette
	if collapsed {
		renderCollapsedRail(c, s, snap, p, cb)
		renderNewSpaceDialog(c, s, cb)
		renderRemoveDialog(c, s, cb)
		renderRenameDialog(c, s, cb)
		uikit.MachineRenameDialog(c, &s.machineRename, cb.Palette, cb.OnRenameMachine)
		return
	}
	if len(cb.Machines) == 0 {
		_, name := machineSection(snap)
		cb.Machines = []MachineCatalog{{Name: name, Active: true, Projects: snap.Projects, Spaces: snap.Worktrees, Agents: snap.Agents}}
	}
	ui.Column(c).Fill().MinWidth(0).Clip().Background(p.BgSidebar).Children(func() {
		leftPad := float32(8)
		if runtime.GOOS == "darwin" {
			leftPad = 76
			if cb.RailVisible {
				leftPad = 36
			}
		}
		ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(leftPad).PaddingRight(5).
			Gap(8).AlignItems(ui.Center).Shrink(0).DragWindow().Children(func() {
			if runtime.GOOS != "darwin" {
				ui.Text(c, "GOrca").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Shrink(0)
			}
			ui.Box(c).Grow(1).MinWidth(0)
			if cb.ThreadsEnabled && uikit.ActionIcon(c, icons.MessageSquare, p, uikit.ActionIconProps{
				BoxSize: theme.ControlSM, GlyphSize: 15, Title: "Threads", Active: s.ThreadsSelected,
				Tooltip: "Show or hide Threads",
			}).Clicked() {
				selected := !s.ThreadsSelected
				s.SetActivity(false)
				s.ThreadsSelected = selected
				saveOptions(cb)
			}
			if uikit.ActionIcon(c, icons.PanelLeftClose, p, uikit.ActionIconProps{
				BoxSize:   theme.ControlSM,
				GlyphSize: 16,
				Title:     "Toggle sidebar",
				Tooltip:   "Fold sidebar (⌘B)",
			}).Clicked() && cb.OnToggleCollapse != nil {
				cb.OnToggleCollapse()
			}
		})

		if !s.Activity || !s.HideSearch {
			renderSearchRow(c, s, p, cb)
		}
		if s.ThreadsSelected && cb.ThreadsEnabled {
			c.Key("threads")
			renderThreads(c, s, cb)
		} else if s.Activity {
			c.Key("activity")
			renderAgentsSection(c, s, s.activitySnapshot(snap, cb), cb)
		} else {
			if botsShown(cb) {
				renderBotsSplit(c, s, cb)
			}
			c.Key("projects")
			renderProjectsSection(c, s, snap, cb, len(s.MachineScope) > 0)
		}
		theme.HDivider(c, p.BorderSubtle)
		renderSidebarFooter(c, s, snap, p, cb)
	})

	renderResourceConfirmation(c, &s.resources, p, cb)
	renderNewSpaceDialog(c, s, cb)
	renderRemoveDialog(c, s, cb)
	renderRenameDialog(c, s, cb)
	uikit.MachineRenameDialog(c, &s.machineRename, cb.Palette, cb.OnRenameMachine)
}

// SetBaseBranches ignores results for a project whose form has closed.
func (s *State) SetBaseBranches(repoID string, branches []string) {
	if s.newSpaceOpen && s.newSpaceProject.ID == repoID {
		s.baseBranches = branches
	}
}

func renderNewSpaceDialog(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	project := s.newSpaceProject
	gitProject := project.Kind == "git"
	name := strings.TrimSpace(s.newSpaceName)
	submitted := false
	okText := "Create workspace"
	if s.createPending {
		okText = "Creating…"
	}
	confirmed := uikit.Modal(c, &s.newSpaceOpen, p, uikit.ModalProps{
		Title: "New workspace", Subtitle: ProjectLabel(project), Width: 460,
		OkText: okText, OkDisabled: name == "" || s.createPending, OnClose: s.CloseNewSpace,
	}, func() {
		if s.createPending {
			ui.Text(c, "Creating "+name+"…").FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
			return
		}
		if s.createError != "" {
			ui.Text(c, s.createError).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
		}
		if gitProject {
			uikit.Segmented(c, &s.newSpaceMode, []string{"Shared folder", "Git worktree"}, p, uikit.SegmentedProps{Block: true})
		}
		isGit := gitProject && s.newSpaceMode == 1
		hint := "Use the same files with separate tabs and terminals."
		if project.Kind == "folder" {
			hint = "This folder has no Git checkout. Workspaces share files and keep separate tabs and terminals."
		}
		if isGit {
			hint = "Use a separate checkout. An existing local branch with this name will be reused."
		}
		uikit.Field(c, "Name", hint, "", p, func() {
			input := uikit.Input(c, &s.newSpaceName, p, uikit.InputProps{Label: "Workspace name", Placeholder: "Workspace name"})
			submitted = input.Submitted()
		})
		if isGit {
			uikit.Field(c, "Base branch (optional)", "Leave blank to start a new branch from the current checkout.", "", p, func() {
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						input := uikit.Input(c, &s.newSpaceBase, p, uikit.InputProps{Label: "Base branch", Placeholder: "HEAD"})
						submitted = submitted || input.Submitted()
					})
					if len(s.baseBranches) == 0 {
						return
					}
					btn := uikit.ActionIcon(c, icons.ChevronDown, p, uikit.ActionIconProps{Title: "Choose base branch", BoxSize: 26, GlyphSize: 14})
					if btn.Clicked() {
						s.branchMenu = !s.branchMenu
					}
					ui.PopoverBase(c, btn, &s.branchMenu, func(panel ui.Element) {
						uikit.StyleMenuPopup(panel, 240, p)
						panel.Children(func() {
							ui.Scroll(c).FillWidth().MaxHeight(220).Children(func() {
								for _, branch := range s.baseBranches {
									if scopeRow(c, branch, branch, icons.Branch, branch == s.newSpaceBase, false, p) {
										s.newSpaceBase = branch
										s.branchMenu = false
									}
								}
							})
						})
					})
				})
			})
		}
	})
	if (confirmed || submitted) && name != "" && s.newSpaceOpen && !s.createPending {
		gitWorktree := gitProject && s.newSpaceMode == 1
		base := ""
		if gitWorktree {
			base = strings.TrimSpace(s.newSpaceBase)
		}
		if cb.OnCreateSpace != nil {
			draft := s.draftID
			s.createPending, s.createError = true, ""
			cb.OnCreateSpace(project.ID, name, base, gitWorktree, func(err error) bool {
				if s.draftID != draft || !s.createPending {
					return false
				}
				if err != nil {
					s.createPending = false
					s.createError = err.Error()
				} else {
					s.CloseNewSpace()
				}
				return true
			})
		}
	}
}

func renderCollapsedRail(c *ui.Context, s *State, snap state.Snapshot, p theme.Palette, cb Callbacks) {
	railW := float32(48)
	topPad := float32(10)
	if runtime.GOOS == "darwin" {
		if !cb.RailVisible {
			railW = 76
		}
		topPad = 0
	}

	ui.Column(c).Width(railW).FillHeight().Shrink(0).Background(p.BgSidebar).
		PaddingTop(topPad).PaddingX(6).PaddingBottom(8).Gap(4).AlignItems(ui.Center).Children(func() {
		if runtime.GOOS == "darwin" {
			ui.Box(c).FillWidth().Height(theme.HeaderH).Shrink(0).DragWindow()
		}
		if uikit.ActionIcon(c, icons.PanelLeftOpen, p, uikit.ActionIconProps{
			BoxSize:      theme.ControlMD,
			GlyphSize:    16,
			Title:        "Expand sidebar",
			Tooltip:      "Expand sidebar (⌘B)",
			TooltipRight: true,
		}).Clicked() && cb.OnToggleCollapse != nil {
			cb.OnToggleCollapse()
		}
		searchProps := uikit.ActionIconProps{
			BoxSize:      theme.ControlMD,
			GlyphSize:    15,
			Title:        "Command Palette",
			Tooltip:      "Search or run (⌘K)",
			TooltipRight: true,
		}
		if s.FilterActive() {
			searchProps.Dot = p.Accent
			searchProps.Tooltip = "Search or run (⌘K) · Projects filter on"
		}
		if uikit.ActionIcon(c, icons.Search, p, searchProps).Clicked() && cb.OnOpenPalette != nil {
			cb.OnOpenPalette()
		}
		if uikit.ActionIcon(c, icons.Plus, p, uikit.ActionIconProps{
			BoxSize:      theme.ControlMD,
			GlyphSize:    15,
			Title:        "Open Project Folder",
			Tooltip:      "Open project folder (⌘O)",
			TooltipRight: true,
		}).Clicked() && cb.OnBrowseProject != nil {
			cb.OnBrowseProject()
		}

		// Compact Space quick-jump avatars (Herdr rail style)
		rows := s.cachedProjectRows(snap)
		shown := 0
		if len(rows) > 0 {
			ui.Box(c).Width(24).Height(1).Margin(3, 0).Background(p.BorderSubtle)
		}
		for _, r := range rows {
			if r.isHeader || r.isNestedWT || r.worktree.ID == "" {
				continue
			}
			if shown >= 7 {
				break
			}
			shown++
			wt := r.worktree
			title := wt.Name
			if r.project.Name != "" {
				title = r.project.Name
			} else if title == "" && wt.Path != "" {
				title = filepath.Base(wt.Path)
			}
			c.Key("rail-wt:" + wt.ID)
			btn := ui.ButtonBase(c).Size(32, 30).Radius(theme.RadiusSM).
				AlignItems(ui.Center).Justify(ui.Center).
				Label(title).Description(title).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
			ui.TooltipBase(c, btn, func(tipEl ui.Element) {
				tipEl.AttachTo(btn, ui.AnchorEnd, ui.AnchorStart).MarginStart(6).
					Padding(4, 8).Radius(theme.RadiusSM).
					Background(p.BgElevated).TextColor(p.TextPrimary)
				p.Elevate(tipEl, theme.ElevationTooltip)
				tipEl.Children(func() {
					ui.Text(c, title).FontSize(theme.FontXS + 0.5).TextColor(p.TextPrimary).SingleLine()
				})
			})
			if wt.Active {
				btn.Background(p.BgSidebarActive)
			} else if btn.Hovered() || btn.Focused() {
				btn.Background(p.BgHover)
			}
			btn.Children(func() {
				uikit.SpaceAvatar(c, theme.ProjectColor(r.project.BadgeColor, r.colorIdx), 18)
				switch {
				case wt.RolledUrgency == state.UrgencyBlocked, wt.RolledUrgency == state.UrgencyWorking:
					ui.Box(c).Absolute().Top(3).Right(3).Size(6, 6).
						Radius(theme.RadiusPill).Background(p.UrgencyColor(wt.RolledUrgency))
				case wt.RolledUnread:
					ui.Box(c).Absolute().Top(3).Right(3).Size(6, 6).
						Radius(theme.RadiusPill).Background(p.Warning)
				}
			})
			projectContextMenu(c, s, btn, "rail:"+wt.ID, activeMachineID(cb.Machines), r.project, r.colorIdx, cb)
			if btn.Clicked() && cb.OnSelectWorktree != nil {
				cb.OnSelectWorktree(wt.ID)
			}
		}

		if !cb.RailVisible {
			ui.Box(c).FillHeight()

			if uikit.ActionIcon(c, icons.QrCode, p, uikit.ActionIconProps{
				BoxSize:      theme.ControlMD,
				GlyphSize:    15,
				Title:        "Pair Orca Mobile",
				BadgeCount:   snap.Runtime.PairedMobiles,
				TooltipRight: true,
			}).Clicked() && cb.OnOpenPairing != nil {
				cb.OnOpenPairing()
			}
			if uikit.ActionIcon(c, icons.Gear, p, uikit.ActionIconProps{
				BoxSize:      theme.ControlMD,
				GlyphSize:    15,
				Title:        "Open Settings",
				Tooltip:      "Settings (⌘,)",
				TooltipRight: true,
			}).Clicked() && cb.OnOpenSettings != nil {
				cb.OnOpenSettings()
			}
		}
	})
}

func renderSidebarFooter(c *ui.Context, s *State, snap state.Snapshot, p theme.Palette, cb Callbacks) {
	ui.Row(c).FillWidth().Height(theme.FooterH).PaddingX(5).Gap(4).
		AlignItems(ui.Center).Shrink(0).Background(p.BgSidebar).Children(func() {
		if s.ThreadsSelected {
			ui.Box(c).Grow(1)
		} else {
			renderScopeButton(c, s, snap, p, cb)
		}
		if cb.LoadResources != nil {
			renderResourceManager(c, &s.resources, &s.scopeOpen, p, cb)
		}

		if !cb.RailVisible {
			if uikit.ActionIcon(c, icons.QrCode, p, uikit.ActionIconProps{
				BoxSize:    theme.ControlSM,
				GlyphSize:  14,
				Title:      "Pair Orca Mobile",
				BadgeCount: snap.Runtime.PairedMobiles,
			}).Clicked() && cb.OnOpenPairing != nil {
				cb.OnOpenPairing()
			}

			if uikit.ActionIcon(c, icons.Gear, p, uikit.ActionIconProps{
				BoxSize:   theme.ControlSM,
				GlyphSize: 14,
				Title:     "Open Settings",
				Tooltip:   "Settings (⌘,)",
			}).Clicked() && cb.OnOpenSettings != nil {
				cb.OnOpenSettings()
			}
		}
	})
}

// activeMachineID is the ID of the machine whose workspace is open; the
// collapsed rail lists only its projects.
func activeMachineID(machines []MachineCatalog) string {
	for _, m := range machines {
		if m.Active {
			return m.ID
		}
	}
	return ""
}
