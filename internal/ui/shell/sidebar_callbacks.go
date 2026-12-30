package shell

import (
	"context"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// terminalTitles is where the names of the active machine's terminals come
// from, read once after each change for all the rows that show one.
type terminalTitles struct {
	tabs     map[string]splittree.Tab
	hooks    map[string]string
	sessions map[string]sessionTabTitleEntry
}

func (a *App) currentTerminalTitles() *terminalTitles {
	a.rev.Track()
	if a.titles != nil {
		return a.titles
	}
	t := &terminalTitles{
		tabs:     make(map[string]splittree.Tab),
		hooks:    a.currentLocalHookTitles(),
		sessions: a.currentSessionTabTitles(),
	}
	a.Layout.Lock()
	for _, pane := range a.Layout.AllWorkspacePanes() {
		for _, tab := range pane.Tabs {
			if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
				if _, exists := t.tabs[tab.TerminalHandle]; !exists {
					t.tabs[tab.TerminalHandle] = tab
				}
			}
		}
	}
	a.Layout.Unlock()
	a.titles = t
	return t
}

// terminalTitle is the name of a terminal of the active machine, "" when it has none of its own.
func (a *App) terminalTitle(handle, provider string) string {
	titles := a.currentTerminalTitles()
	tab, st := titles.tabs[handle], titles.sessions[handle]
	for _, title := range [...]string{tab.CustomTitle, st.custom, titles.hooks[handle], tab.GeneratedTitle, st.generated} {
		if title != "" {
			return title
		}
	}
	if title := orcarpc.ConversationTitleOrEmpty(tab.Title, provider); title != "" {
		return title
	}
	return orcarpc.ConversationTitleOrEmpty(st.title, provider)
}

// machineTerminalTitle is the title of a terminal on any machine: the open
// machine's comes from its tabs, another's from the tabs it last had here.
func (a *App) machineTerminalTitle(machineID, handle, provider string) string {
	if a.shownMachine() == machineID {
		return a.terminalTitle(handle, provider)
	}
	a.rev.Track()
	return a.inactiveMachineTerminalTitle(machineID, handle)
}

func (a *App) sidebarCallbacks(p theme.Palette) sidebar.Callbacks {
	handoff := ui.NewSignal[*workspaceHandoff](nil)
	renderBots := func() {
		cb := a.botsCallbacks(p)
		cb.RailVisible = rx.Const(false)
		cb.OnOpen = func() { a.SetActiveSection(apprail.SectionBots) }
		cb.OnEnable = func() {
			a.Bots.Busy["enable"] = true
			a.botsDo("Enabling Bots", "", "enable", botsCallTimeout, "settings.update", map[string]any{"gorcaBotsEnabled": true}, nil)
		}
		bots.RenderSidebar(a.Bots, cb, func() bool { return a.section() == apprail.SectionBots })
		// Folding Bots lasts across launches, as folding Projects does.
		ui.Watch(func() bool { a.Bots.Rev.Track(); return a.Bots.Folded }, func(folded, _ bool) {
			if a.Sidebar.BotsFolded != folded {
				a.Sidebar.BotsFolded = folded
				a.saveAppPreferences()
			}
		})
	}
	return sidebar.Callbacks{
		Snap:             a.snapshot,
		WorkspaceVisible: func() bool { return a.section() == apprail.SectionWorkspaces },
		BotHomes:         func() map[string]bool { a.rev.Track(); return a.botHomeIDs() },
		BotWorkspaces:    func() map[string]bool { a.rev.Track(); return a.botWorkspaceIDs() },
		BotOf: func(machineID, worktreeID string) *sidebar.BotMark {
			a.rev.Track()
			b := a.botOfWorkspace(machineID, worktreeID)
			if b == nil {
				return nil
			}
			bot := *b
			return &sidebar.BotMark{Name: bot.Name, Face: func(size float32) { bots.RenderFace(a.Bots, bot, size, p) }}
		},
		BotItems:       func() []sidebar.BotItemActivity { return a.botItemActivity(p) },
		OnOpenBotItem:  a.openActivityItem,
		OnMarkBotItems: a.markBotItems,
		RenderBots:     renderBots,
		ShowBots: func() bool {
			return true
		},
		BotsFolded: func() bool { a.Bots.Rev.Track(); return a.Bots.Folded },
		Palette:    p,
		TerminalTitle: func(handle string) string {
			return a.terminalTitle(handle, "")
		},
		MachineTerminalTitle: a.machineTerminalTitle,
		TerminalSummary: func(machineID, handle string) string {
			a.rev.Track()
			if a.shownMachine() != machineID {
				return ""
			}
			return a.currentLocalHookMessage(handle)
		},
		OnOpenPalette: func() {
			a.Palette.Open.Set(true)
		},
		OnBrowseProject:    func() { a.SetActiveSection(apprail.SectionWorkspaces); a.triggerBrowseProjectFolder() },
		OnProjectAction:    a.projectAction,
		OnWorkspaceAction:  a.workspaceAction,
		ProjectDiscoveries: func() map[string]int { a.rev.Track(); return a.projectBadges() },
		OnSelectWorktree: func(wtID string) {
			a.SetActiveSection(apprail.SectionWorkspaces)
			a.activateWorktree(wtID)
		},
		Machines: func() []sidebar.MachineCatalog { return a.machineCatalogsForSidebar(a.snapshot()) },
		OnSelectMachineSpace: func(id string, wt state.Worktree) {
			a.SetActiveSection(apprail.SectionWorkspaces)
			a.selectMachineSpace(id, wt)
		},
		OnOpenMachineProject: func(id string, project state.Project) {
			a.SetActiveSection(apprail.SectionWorkspaces)
			a.openWorkspaceForm(id, project)
		},
		OnRenameMachine: a.renameMachine,
		OnConnectMachine: func(id string) {
			if a.OnActivateMachine != nil {
				a.OnActivateMachine(MachineActivation{MachineID: id})
			}
		},
		OnCreateSpace:        func(ask sidebar.NewSpace, finish func(error) bool) { go a.createSpace(ask, finish) },
		OnNewSpaceTarget:     func(id string, project state.Project) { go a.loadNewSpaceChoices(id, project) },
		Hosts:                a.projectHosts,
		OnConnectHost:        a.connectProjectHost,
		OnAddProject:         a.openAddProject,
		OnSetProjectLocation: a.setProjectLocation,
		OnArchiveWorktree: func(wtID string) {
			go func() {
				if c := a.Client(); c != nil {
					_ = c.WorktreeArchive(context.Background(), wtID, true)
					a.RefreshInitialData(context.Background())
				}
			}()
		},
		CanHandToBot:    func() bool { return a.Bots != nil && a.botsMeta.enabled.Load() },
		RenderHandToBot: func() { a.renderHandToBot(p, handoff) },
		OnHandToBot: func(machineID string, wt state.Worktree) {
			handoff.Set(a.newWorkspaceHandoff(machineID, wt))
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
		OnJumpToAgent: func(ag *state.AgentItem) {
			if a.openBotAgent(ag) {
				return
			}
			if ag != nil && a.needsBotPrimeOnMachine(ag.MachineID) &&
				((ag.SessionID != "" && !a.isKnownWorkspaceChatTab(ag.MachineID, ag.SessionID)) ||
					(strings.HasPrefix(ag.TerminalHandle, "term_") && !a.isKnownLiveMachineTerminal(ag.MachineID, ag.TerminalHandle))) {
				a.tryOpenBotAgentAsync(*ag, func() { a.jumpToAgent(ag) })
				return
			}
			a.jumpToAgent(ag)
		},
		OnPeekAgent:          a.peekAgent,
		OnSetAgentUnread:     a.setAgentUnread,
		OnCloseAgent:         a.closeAgent,
		LoadThreads:          a.loadThreads,
		ThreadTabs:           a.threadTabs,
		OnOpenThreadTab:      a.openThreadTab,
		OnCloseThreadTab:     a.closeThreadTab,
		OnLaunchThread:       a.showThreadLauncher,
		OnStartThread:        a.startThread,
		StartingThread:       func() bool { a.rev.Track(); return a.threads.starting.Load() },
		OnOpenThread:         a.openThread,
		OnForkThreadTerminal: a.forkThreadTerminal,
		OnCloseThread:        a.closeThread,
		OnDeleteThread:       a.deleteThread,
		ActiveTerminalHandle: func() string { a.rev.Track(); handle, _ := a.activeTabIdentity(); return handle },
		ActiveSessionID:      func() string { a.rev.Track(); _, session := a.activeTabIdentity(); return session },
		OnToggleCollapse: func() {
			a.setSidebarCollapsed(!a.Layout.SidebarCollapsed)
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
		CanRestartDaemon:      func() bool { a.rev.Track(); return a.Supervisor.CanRestart() },
		OnMachineScopeChanged: func(scope []string) {
			a.Layout.SidebarMachineScope = scope
			a.persistLayoutAsync()
		},
		OnFilterDismissed:    func() { a.workbenchFocus.Set(true) },
		RailVisible:          a.railVisible,
		OnPreferencesChanged: a.saveAppPreferences,
		OnHideAutomationsChanged: func(hide bool) {
			if a.Sidebar != nil {
				a.Sidebar.HideAutomationWorkspaces = hide
			}
			a.saveAppPreferences()
		},
		OnHideBotWorkspacesChanged: func(hide bool) {
			if a.Sidebar != nil {
				a.Sidebar.HideBotWorkspaces = hide
			}
			a.saveAppPreferences()
		},
	}
}

// shownMachine is the ID of the machine whose workspaces are open, connected or
// not; "" is this computer.
func (a *App) shownMachine() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.activeMachineID
}
