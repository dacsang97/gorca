package shell

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

func (a *App) dispatchCommand(id string, snap state.Snapshot) {
	switch {
	case id == "project.open":
		a.triggerBrowseProjectFolder()
	case id == "term.new":
		a.createTerminalTabAsync(a.Layout.FocusedPaneID, snap.ActiveWorktreeID)
	case id == "tab.reopen":
		a.reopenClosedTab()
	case id == "chat.new":
		a.createChatTabAsync(a.Layout.FocusedPaneID, snap.ActiveWorktreeID)
	case id == "pane.split.right":
		a.splitFocusedPane(splittree.AxisHorizontal, snap.ActiveWorktreeID)
	case id == "pane.split.down":
		a.splitFocusedPane(splittree.AxisVertical, snap.ActiveWorktreeID)
	case id == "pane.zoom":
		a.Layout.ToggleZoom(a.Layout.FocusedPaneID)
		a.layoutChanged()
	case id == "file.quickopen":
		a.Search.OpenQuickOpen()
	case id == "file.search":
		a.selectRightPanel(RightTabSearch, snap.ActiveWorktreeID)
	case id == "sidebar.search":
		a.focusSidebarSearch()
	case id == "sidebar.toggle":
		a.setSidebarCollapsed(!a.Layout.SidebarCollapsed)
	case id == "rightpanel.toggle" && a.currentSection() == apprail.SectionBots && a.Bots.HasDetail():
		a.Bots.Panel.Hidden = !a.Bots.Panel.Hidden
		a.InvalidateViews()
	case id == "rightpanel.toggle":
		a.setRightPanelVisible(!a.Layout.RightPanelVisible, snap.ActiveWorktreeID)
	case id == "automations.open":
		a.SetActiveSection(apprail.SectionAutomations)
	case id == "automations.new":
		if a.currentSection() == apprail.SectionBots && a.Bots.GroupID == "" {
			if b := a.botByID(a.Bots.SelectedID); b != nil {
				a.newBotAutomation(*b)
				return
			}
		}
		a.newWorkspaceAutomation(a.currentActiveMachineID(), snap.WorktreeByID[snap.ActiveWorktreeID])
	case id == "workspaces.open":
		a.SetActiveSection(apprail.SectionWorkspaces)
	case id == "pairing.open":
		a.openPairing()
	case id == "permissions.guide":
		a.openMacPermissionsGuide()
	case id == "settings.open":
		a.openSettings()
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
	// The system's own chooser only knows this computer.
	if a.BrowseFolder == nil || (cl != nil && cl.Local == nil) || len(ui.Untrack(a.projectHosts)) > 1 {
		a.openAddProject(a.currentActiveMachineID(), nil)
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
	if a.Client() != cl {
		return
	}
	wts := a.refreshActiveCatalog(context.Background(), cl)
	a.postUI(func() {
		if a.Client() != cl {
			return
		}
		a.showAddedProject(*repo, projectCheckout(wts, repo.ID, dirPath))
	})
}

// showAddedProject opens checkout, the folder of a project just added on the active machine.
func (a *App) showAddedProject(repo orcarpc.RepoInfo, checkout state.Worktree) {
	snap := a.Store.Drain()
	a.Sidebar.RevealWorkspacePath(a.currentActiveMachineID(), snap.Projects, repo.ID)
	a.activateWorktreeInfo(checkout)
	a.Layout.Lock()
	a.Layout.RightPanelVisible = true
	a.Layout.Unlock()
	a.RightTab = RightTabFiles
	a.PostToast("Opened project: " + repo.Label())
	if repo.Kind == "folder" {
		a.openProjectMembers(sidebarProject(repo), "initial")
	}
	go a.RefreshInitialData(context.Background())
}

func projectCheckout(rows []state.Worktree, repoID, path string) state.Worktree {
	var main state.Worktree
	for _, wt := range rows {
		if wt.RepoID != repoID || wt.Archived {
			continue
		}
		if wt.IsMain {
			main = wt
		}
		_, _, instance, _ := workspace.SplitWorktreeID(wt.ID)
		if instance == "" && workspace.PathsEqual(wt.Path, path) {
			return wt
		}
	}
	return main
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
	for {
		// One stalled host call must not hold every later refresh, a machine
		// switch's included, behind it.
		roundCtx, cancel := context.WithTimeout(ctx, refreshInitialDataTimeout)
		a.refreshInitCancel = cancel
		a.refreshInitMu.Unlock()
		_ = a.refreshInitialDataWithWorktrees(roundCtx)
		cancel()
		a.refreshInitMu.Lock()
		a.refreshInitCancel = nil
		if !a.refreshInitPending {
			a.refreshInitRunning = false
			a.refreshInitMu.Unlock()
			return
		}
		a.refreshInitPending = false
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
		items = append(items, catalogSpace(w, repoNameByID[w.RepoID], cl))
	}
	a.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: items})
	return items
}

func (a *App) refreshInitialDataWithWorktrees(ctx context.Context) []state.Worktree {
	cl := a.Client()
	if cl == nil {
		return nil
	}
	// Publish the active machine before tab restoration, terminal inventory
	// or background probes. A slow session.tabs.listAll must not leave the
	// sidebar empty. Even a failed local read should let saved peers load.
	before := a.selectedCheckoutID()
	items := a.refreshActiveCatalog(ctx, cl)
	if a.Client() != cl {
		return nil
	}
	a.firstCatalog.Do(a.requestMachineCatalogRefresh)
	a.refreshProfilesAndSettings(ctx, cl)
	if a.Client() != cl || ctx.Err() != nil {
		return nil
	}
	// Reattach the saved visible panes before asking for every workspace's
	// tabs. A failed inventory is not evidence that a saved shell has exited.
	a.reconcileRestoredTerminals(ctx, cl)
	if a.Client() != cl || ctx.Err() != nil {
		return nil
	}
	a.syncAllWorktreeSessionTabs(ctx, cl)
	if a.Client() != cl || ctx.Err() != nil {
		return nil
	}
	if items != nil && a.selectedCheckoutID() == before {
		a.reconcileWorkspaceSelection(items)
	}
	a.refreshAgentsList(ctx, cl, true)
	if cl.Local != nil {
		a.refreshPairedDevices(ctx)
	}
	return items
}

func (a *App) reconcileWorkspaceSelection(items []state.Worktree) {
	cur := a.Store.Snapshot().ActiveWorktreeID
	wt := state.SelectedWorkspace(items, cur)
	if wt.ID != "" {
		if wt.ID != cur || a.selectedCheckoutID() != wt.ID {
			a.activateWorktreeInfo(wt)
		}
		return
	}
	if a.selectedCheckoutID() == "" && cur == "" {
		return
	}
	a.Layout.Lock()
	a.Layout.LeaveWorkspace()
	a.Layout.Unlock()
	a.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet})
	a.Explorer.ResetForWorktree("", "", "")
	a.setGitWorktree("")
	a.persistLayoutAsync()
	a.InvalidateViews()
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
	if agents, activity, err := readMachineAgents(ctx, cl, machineID); err == nil && a.Client() == cl {
		a.Store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: agents, Activity: activity})
	}
}

func (a *App) ActivateWorktree(wtID string) {
	a.activateWorktree(wtID)
}

// Git always follows the active checkout, even when the Explorer is
// displaying its parent project or a different checkout is being restored.
func (a *App) selectedCheckoutID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.gitData.WorktreeID
}

func (a *App) worktreeInfo(wtID string) state.Worktree {
	wt := a.Store.Snapshot().WorktreeByID[wtID]
	if wt.ID == "" {
		wt.ID = wtID
	}
	return wt
}

func (a *App) activateWorktree(wtID string) {
	a.activateWorktreeInfo(a.worktreeInfo(wtID))
}

func (a *App) activateWorktreeInfo(wt state.Worktree) {
	if wt.ID == "" {
		return
	}
	a.activateWorktreeTarget(wt, nil, false)
}

func (a *App) activateWorktreeTarget(wt state.Worktree, agent *state.AgentItem, machineSwitch bool) {
	a.activateWorktreeContent(wt, agent, nil, machineSwitch)
}

// Explicit workspace activation also refreshes the current workspace (e.g. on
// reconnect). Content jumps only need that work when crossing workspaces.
func (a *App) activateWorktreeContent(wt state.Worktree, agent *state.AgentItem, resource *resourceTabTarget, machineSwitch bool) bool {
	cl := a.Client()
	a.Layout.Lock()
	var selected splittree.Tab
	var resourcePane *splittree.Node
	var resourceIndex int
	if resource != nil {
		resourcePane, resourceIndex, selected = a.findResourceTabLocked(wt.ID, *resource)
		if selected.Kind == "" {
			a.Layout.Unlock()
			return false
		}
	}
	switched := wt.ID != "" && !workspace.WorktreeIDsEqual(a.Layout.ActiveWorkspaceID, wt.ID)
	if switched {
		a.Layout.SwitchWorkspace(wt.ID)
	}
	// Select before collecting terminals or announcing focus: the previously
	// selected tab must not attach or have its unread marker cleared.
	if resource != nil {
		if resourcePane != nil {
			resourcePane.ActiveTab = resourceIndex
			a.focusPaneLocked(resourcePane.PaneID)
		}
		a.queueHostTabSelection(selected, "")
	} else if agent != nil {
		if agent.TerminalHandle != "" || agent.SessionID != "" {
			selected = a.selectAgentTabLocked(agent)
		} else if !switched && !machineSwitch {
			a.Layout.Unlock()
			return false
		}
	}
	var attachTabs []splittree.Tab
	// A restored layout may already name the destination, but the newly
	// installed machine still needs its workspace panels and Store selection.
	activate := switched || (agent == nil && resource == nil) || (machineSwitch && wt.ID != "")
	if activate && a.TermManager != nil && a.TermManager.Attach != nil && cl != nil {
		a.Layout.ForEachPane(func(pane *splittree.Node) {
			if pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
				tab := pane.Tabs[pane.ActiveTab]
				if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" && tab.TerminalHandle != selected.TerminalHandle {
					attachTabs = append(attachTabs, tab)
				}
			}
		})
	}
	a.Layout.Unlock()

	if activate {
		a.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: wt.ID})
		a.setGitWorktree(wt.ID)
		a.postUI(func() {
			if a.Client() != cl || a.selectedCheckoutID() != wt.ID {
				return
			}
			if wt.RepoID != "" && wt.ID != "" && !wt.Archived && !wt.CreatedByAutomation && wt.BotID == "" && !sidebar.IsThreadHome(wt) {
				key := sidebar.BotHomeKey(a.currentActiveMachineID(), wt.RepoID)
				if a.Sidebar.LastChatWorkspace[key] != wt.ID {
					if a.Sidebar.LastChatWorkspace == nil {
						a.Sidebar.LastChatWorkspace = make(map[string]string)
					}
					a.Sidebar.LastChatWorkspace[key] = wt.ID
					a.saveAppPreferences()
				}
			}
			snap := a.Store.Snapshot()
			snap.ActiveWorktreeID = wt.ID
			if _, known := snap.WorktreeByID[wt.ID]; !known {
				snap.WorktreeByID = maps.Clone(snap.WorktreeByID)
				if snap.WorktreeByID == nil {
					snap.WorktreeByID = make(map[string]state.Worktree)
				}
				snap.WorktreeByID[wt.ID] = wt
			}
			a.syncExplorerWorkspaceScope(snap)
		})
	}
	projected := (resource != nil || agent != nil) && selected.RemoteTabID != "" && a.showHostTabLocally(selected)
	a.syncActiveAgentKey()
	if projected {
		// The projection may reshape the split and has attached its active tabs.
		attachTabs = nil
	} else if selected.Kind != "" {
		a.activateTabContentAsync(selected)
	}

	for _, tab := range attachTabs {
		a.TermManager.Attach(context.Background(), tab.TerminalHandle, wt.ID)
	}

	a.persistLayoutAsync()
	a.InvalidateViews()
	if !activate || cl == nil {
		return selected.Kind != ""
	}
	wtID := wt.ID
	go a.refreshGitStatus(wtID)
	go func() {
		// Serialize activation writes so a slower previous request cannot
		// overwrite the user's latest selection on the runtime.
		a.workspaceActivationMu.Lock()
		if a.Client() != cl || a.selectedCheckoutID() != wtID {
			a.workspaceActivationMu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := cl.WorktreeActivate(ctx, wtID)
		cancel()
		a.workspaceActivationMu.Unlock()
		if err != nil && a.Client() == cl && a.selectedCheckoutID() == wtID {
			a.PostToast("Activate workspace failed: " + err.Error())
		}
		if a.Client() != cl || a.selectedCheckoutID() != wtID {
			return
		}
		// The machine's initial sync already reads every space. A live agent
		// was attached above; don't race it with a second inventory restore.
		if !machineSwitch || selected.Kind == "" {
			a.hydrateWorktreeTerminals(context.Background(), cl, wtID)
		}
	}()
	return selected.Kind != ""
}

// reconcileRestoredTerminals verifies terminal tabs loaded from gorca-layout.json against
// live PTYs on orcad, clears dead handles so panes never hang on "Connecting to terminal stream…",
// and immediately attaches live active terminal tabs.
func (a *App) reconcileRestoredTerminals(ctx context.Context, cl *orcarpc.Client) {
	// On a fresh profile there are no handles to validate. The full tab
	// sync will fetch its own live inventory when the host returns tabs.
	a.Layout.Lock()
	hasHandles := false
	for _, pane := range a.Layout.AllWorkspacePanes() {
		for _, tab := range pane.Tabs {
			if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
				hasHandles = true
				break
			}
		}
		if hasHandles {
			break
		}
	}
	a.Layout.Unlock()
	if !hasHandles {
		return
	}
	terms, err := cl.TerminalList(ctx, "")
	if err != nil || ctx.Err() != nil || a.Client() != cl {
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
		a.InvalidateViews()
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
	if a.syncWorktreeSessionTabs(ctx, cl, wtID) || a.Client() != cl {
		return
	}
	terms, err := cl.TerminalList(ctx, wtID)
	if err != nil || len(terms) == 0 || a.Client() != cl {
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
	a.InvalidateViews()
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
		// The host owns the panes: one made only here is gone with its next
		// snapshot, which puts the new terminal over the tab that was split.
		if cl := a.Client(); cl != nil {
			if source := hostGroupTab(pane); source.WorktreeID != "" {
				a.splitHostGroup(cl, source, axis)
				return
			}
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

// hostGroupTab is a tab of the pane that the host lists, the active one first.
func hostGroupTab(pane *splittree.Node) splittree.Tab {
	tabs := append([]splittree.Tab{pane.Tabs[pane.ActiveTab]}, pane.Tabs...)
	for _, tab := range tabs {
		if tab.RemoteTabID != "" && tab.WorktreeID != "" {
			return tab
		}
	}
	return splittree.Tab{}
}

// splitHostGroup opens a terminal in a new pane beside the one holding tab.
func (a *App) splitHostGroup(cl *orcarpc.Client, tab splittree.Tab, axis splittree.Axis) {
	go func() {
		if err := cl.SessionTabsSplitTerminal(context.Background(), tab.WorktreeID, tab.CopyID(), string(axis)); err != nil {
			a.PostToast("Could not split pane: " + err.Error())
			return
		}
		a.syncWorktreeSessionTabs(context.Background(), cl, tab.WorktreeID)
	}()
}

func (a *App) createTerminalTabAsync(paneID, wtID string) {
	a.createTerminalTabWithShellAsync(paneID, wtID, "", "")
}

func (a *App) createTerminalTabWithShellAsync(paneID, wtID, groupID, shell string) {
	if a.migrationRequired() {
		return
	}
	cl := a.Client()
	if wtID == "" {
		wtID = a.Store.Snapshot().ActiveWorktreeID
	}
	go func() {
		if cl == nil {
			a.PostToast("orcad is not connected yet")
			return
		}
		if wtID != "" {
			if _, err := cl.SessionTabsCreateTerminalWithShell(context.Background(), wtID, groupID, shell); err == nil {
				if a.syncWorktreeSessionTabs(context.Background(), cl, wtID) {
					return
				}
			}
		}
		params := orcarpc.TerminalCreateParams{Shell: shell}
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
		a.postUI(func() {
			if a.Client() != cl {
				return
			}
			a.Layout.Lock()
			if a.Layout.ActiveWorkspaceID != "" && !workspace.WorktreeIDsEqual(a.Layout.ActiveWorkspaceID, wtID) {
				a.Layout.Unlock()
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
			a.Layout.Unlock()
			a.persistLayoutAsync()
			a.InvalidateViews()
		})
	}()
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
		a.mu.Lock()
		a.shellInventory = nil
		a.mu.Unlock()
		go a.RefreshInitialData(context.Background())
	case "reposChanged", "worktreesChanged":
		a.requestActiveCatalogRefresh()
	case "agentListChanged":
		a.requestAgentRefresh()
	case "botsChanged":
		a.botsMeta.lastPoll.Store(0)
		a.InvalidateViews()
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
			before := a.selectedCheckoutID()
			items := a.refreshActiveCatalog(context.Background(), cl)
			if items != nil && before != "" && a.Client() == cl && a.selectedCheckoutID() == before && state.SelectedWorkspace(items, before).ID != before {
				a.reconcileWorkspaceSelection(items)
			}
		}
	}()
}
