package shell

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func sidebarProject(r orcarpc.RepoInfo) state.Project {
	return state.Project{ID: r.ID, Name: r.Label(), Kind: r.Kind, Path: r.Path, HostKind: r.DerivedHostKind(), HostLabel: r.HostLabel, BadgeColor: r.BadgeColor}
}

func sidebarSpace(w orcarpc.WorktreeInfo, repoName string) state.Worktree {
	if w.RepoName != "" {
		repoName = w.RepoName
	}
	return state.Worktree{
		ID: w.ID, RepoID: w.RepoID, RepoName: repoName, Name: w.Label(), Path: w.Path,
		Branch: cleanBranchRef(w.Branch), HostKind: w.DerivedHostKind(), ParentWorktreeID: w.ParentWorktreeID,
		IsMain: w.IsMainWorktree, Archived: w.ArchivedFlag(),
		CreatedByAutomation: w.CreatedByAutomation, AutomationID: w.AutomationID, IsPinned: w.IsPinned,
	}
}

// ReadMachineCatalog intentionally never fetches tabs, attaches terminals or restores port forwards.
func ReadMachineCatalog(ctx context.Context, cl *orcarpc.Client, machineID string) (sidebar.MachineCatalog, error) {
	repos, err := cl.RepoList(ctx)
	if err != nil {
		return sidebar.MachineCatalog{}, err
	}
	spaces, err := cl.WorktreeList(ctx)
	if err != nil {
		return sidebar.MachineCatalog{}, err
	}
	result := sidebar.MachineCatalog{Projects: make([]state.Project, 0, len(repos)), Spaces: make([]state.Worktree, 0, len(spaces))}
	names := make(map[string]string, len(repos))
	for _, repo := range repos {
		result.Projects = append(result.Projects, sidebarProject(repo))
		names[repo.ID] = repo.Label()
	}
	for _, space := range spaces {
		result.Spaces = append(result.Spaces, sidebarSpace(space, names[space.RepoID]))
	}
	// An agent query failure must not hide reachable projects.
	if agents, err := readMachineAgents(ctx, cl, machineID); err == nil {
		result.Agents = state.BuildAgentTree(agents)
	}
	return result, nil
}

func readMachineAgents(ctx context.Context, cl *orcarpc.Client, machineID string) ([]state.AgentItem, error) {
	procs, err := cl.WorktreePS(ctx, "")
	if err != nil {
		return nil, err
	}
	agents := make([]state.AgentItem, 0, len(procs))
	for _, pr := range procs {
		ts := pr.UpdatedAt
		if ts == 0 {
			ts = pr.StateStartedAt
		}
		var updatedAt, stateSince time.Time
		if ts > 0 {
			updatedAt = time.UnixMilli(ts)
		}
		if pr.StateStartedAt > 0 {
			// Left zero otherwise: the store then keeps the time it first saw
			// this status, since UpdatedAt moves with every output line.
			stateSince = time.UnixMilli(pr.StateStartedAt)
		}
		name := orcarpc.NormalizeAgentTitle(pr.Name)
		if name == "" {
			name = orcarpc.NormalizeAgentTitle(pr.Agent)
		}
		agents = append(agents, state.AgentItem{
			ID: pr.ID, MachineID: machineID, Name: name, Provider: pr.Agent, Role: pr.Role,
			WorktreeID: pr.WorktreeID, WorktreeName: pr.WorktreeName, HostKind: pr.HostKind,
			TerminalHandle: pr.TerminalHandle, SessionID: pr.SessionID, ParentID: pr.ParentID,
			Status: pr.Status, Summary: pr.Summary, Urgency: state.ParseUrgency(pr.Status), UpdatedAt: updatedAt, StateSince: stateSince,
		})
	}
	return agents, nil
}

func (a *App) machineCatalogsForSidebar(snap state.Snapshot) []sidebar.MachineCatalog {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.LoadMachineCatalog == nil {
		return nil
	}
	ids := a.machineOrder
	if len(ids) == 0 {
		ids = []string{""}
	}
	out := make([]sidebar.MachineCatalog, 0, len(ids)+1)
	foundActive := false
	for _, id := range ids {
		m, loaded := a.machineCatalogs[id]
		if !loaded {
			m.Status = "Loading…"
		}
		m.ID = id
		if m.Name == "" && id == "" {
			m.Name = "This computer"
		}
		m.SavedName = m.Name
		if custom := a.machineNames[id]; custom != "" && id != "" {
			m.Name = custom
		}
		if id == a.activeMachineID && a.client != nil {
			m.Active = true
			m.Projects, m.Spaces = snap.Projects, snap.Worktrees
			m.Agents = snap.Agents
			m.Status = "Connected"
			if !snap.Runtime.Connected {
				m.Status = "Offline"
			}
			foundActive = true
		}
		out = append(out, m)
	}
	if !foundActive && a.client != nil {
		name := snap.Runtime.BindHost
		if name == "" {
			name = "Remote machine"
		}
		m := sidebar.MachineCatalog{ID: a.activeMachineID, Name: name, SavedName: name, Active: true, Projects: snap.Projects, Spaces: snap.Worktrees, Agents: snap.Agents}
		if !snap.Runtime.Connected {
			m.Status = "Offline"
		}
		if custom := a.machineNames[a.activeMachineID]; custom != "" && a.activeMachineID != "" {
			m.Name = custom
		}
		out = append(out, m)
	}
	return out
}

func (a *App) WatchMachineCatalogs(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		a.refreshMachineCatalogs(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-a.machineRefresh:
		}
	}
}

func (a *App) refreshMachineCatalogs(ctx context.Context) {
	if a.LoadMachineCatalog == nil || a.ListRemoteServers == nil {
		return
	}
	remotes, err := a.ListRemoteServers(ctx)
	machines := []sidebar.MachineCatalog{{Name: "This computer"}}
	for _, remote := range remotes {
		name := remote.Name
		if name == "" {
			name = remote.Host
		}
		if name == "" {
			name = "Remote machine"
		}
		m := sidebar.MachineCatalog{ID: remote.ID, Name: name, Host: remote.Host}
		if remote.Unavailable != "" {
			m.Status = "Unavailable"
		}
		machines = append(machines, m)
	}
	a.mu.Lock()
	if err != nil && len(a.machineOrder) > 0 {
		a.mu.Unlock()
		return // A transient catalog read must not remove saved machines.
	}
	next := make(map[string]sidebar.MachineCatalog, len(machines))
	order := make([]string, 0, len(machines))
	for _, m := range machines {
		if _, exists := next[m.ID]; exists {
			continue
		}
		if cached, ok := a.machineCatalogs[m.ID]; ok && m.Status != "Unavailable" {
			m.Projects, m.Spaces, m.Agents, m.Status = cached.Projects, cached.Spaces, cached.Agents, cached.Status
		} else if m.Status == "" {
			m.Status = "Loading…"
		}
		next[m.ID] = m
		order = append(order, m.ID)
	}
	a.machineOrder, a.machineCatalogs = order, next
	a.mu.Unlock()
	a.InvalidateViews()

	jobs := make(chan string)
	var workers sync.WaitGroup
	for range min(len(order), 4) {
		workers.Go(func() {
			for id := range jobs {
				a.mu.RLock()
				skip := (id == a.activeMachineID && a.client != nil) || a.machineCatalogs[id].Status == "Unavailable"
				a.mu.RUnlock()
				if skip {
					continue
				}
				probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				catalog, err := a.LoadMachineCatalog(probeCtx, id)
				cancel()
				if ctx.Err() != nil {
					return
				}
				persistedTitles := a.loadPersistedMachineTabTitles(id)
				a.mu.Lock()
				if persistedTitles != nil {
					if a.inactiveTabTitles == nil {
						a.inactiveTabTitles = make(map[string]map[string]string)
					}
					a.inactiveTabTitles[id] = persistedTitles
				}
				m := a.machineCatalogs[id]
				if err == nil {
					m.Projects, m.Spaces, m.Status = catalog.Projects, catalog.Spaces, ""
					if catalog.Agents != nil {
						stampAgentTreeTitles(catalog.Agents, persistedTitles)
						m.Agents = catalog.Agents
					}
				} else {
					m.Status = "Offline"
				}
				a.machineCatalogs[id] = m
				a.mu.Unlock()
				a.InvalidateViews()
			}
		})
	}
	for _, id := range order {
		select {
		case jobs <- id:
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return
		}
	}
	close(jobs)
	workers.Wait()
}

func (a *App) machineProbeStatus(id string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if m, ok := a.machineCatalogs[id]; ok {
		return m.Status
	}
	return "Loading…"
}

func (a *App) retryMachineConnection(id string) {
	if a.settings.ActiveRemoteID == id {
		if a.OnSwitchRemote != nil {
			a.OnSwitchRemote(id)
		}
		return
	}

	// Reuse the existing background probe queue. Retrying a peer must not
	// switch the workspace or start a competing catalog refresh.
	a.mu.Lock()
	m, ok := a.machineCatalogs[id]
	if !ok || m.Status != "Offline" {
		a.mu.Unlock()
		return
	}
	m.Status = "Loading…"
	a.machineCatalogs[id] = m
	a.mu.Unlock()
	a.requestMachineCatalogRefresh()
	a.InvalidateViews()
}

// RefreshMachineCatalogs asks the background probe to read every inactive
// machine again, as after this computer's runtime restarted.
func (a *App) RefreshMachineCatalogs() { a.requestMachineCatalogRefresh() }

func (a *App) requestMachineCatalogRefresh() {
	select {
	case a.machineRefresh <- struct{}{}:
	default:
	}
}

func machineLayoutPath(basePath, machineID string) string {
	if machineID == "" {
		return basePath
	}
	return profileScopedLayoutPath(basePath, fmt.Sprintf("machine-%x", sha256.Sum256([]byte(machineID))))
}

func (a *App) loadPersistedMachineTabTitles(machineID string) map[string]string {
	if a.BaseLayoutPath == "" {
		return nil
	}
	path := machineLayoutPath(a.BaseLayoutPath, machineID)
	if machineID == "" {
		path = profileScopedLayoutPath(path, a.Migration.ActiveProfileID)
	}
	layout, err := splittree.LoadLayout(path)
	if err != nil || layout == nil {
		return nil
	}
	titles := make(map[string]string)
	for _, pane := range layout.AllWorkspacePanes() {
		for _, tab := range pane.Tabs {
			if tab.Kind != splittree.TabTerminal || tab.TerminalHandle == "" {
				continue
			}
			if _, exists := titles[tab.TerminalHandle]; exists {
				continue
			}
			switch {
			case tab.CustomTitle != "":
				titles[tab.TerminalHandle] = tab.CustomTitle
			case tab.GeneratedTitle != "":
				titles[tab.TerminalHandle] = tab.GeneratedTitle
			}
		}
	}
	return titles
}

func (a *App) inactiveMachineTerminalTitle(machineID, handle string) string {
	if handle == "" {
		return ""
	}
	a.mu.RLock()
	if a.inactiveTabTitles != nil {
		if m, ok := a.inactiveTabTitles[machineID]; ok {
			t := m[handle]
			a.mu.RUnlock()
			return t
		}
	}
	a.mu.RUnlock()
	loaded := a.loadPersistedMachineTabTitles(machineID)
	a.mu.Lock()
	if a.inactiveTabTitles == nil {
		a.inactiveTabTitles = make(map[string]map[string]string)
	}
	if loaded == nil {
		loaded = map[string]string{}
	}
	a.inactiveTabTitles[machineID] = loaded
	a.mu.Unlock()
	return loaded[handle]
}

func stampAgentTreeTitles(roots []*state.AgentItem, titles map[string]string) {
	if len(titles) == 0 {
		return
	}
	var walk func(items []*state.AgentItem)
	walk = func(items []*state.AgentItem) {
		for _, it := range items {
			if it == nil {
				continue
			}
			if it.TerminalHandle != "" {
				if t := orcarpc.NormalizeAgentTitle(titles[it.TerminalHandle]); t != "" {
					it.Name = t
				}
			}
			walk(it.Children)
		}
	}
	walk(roots)
}

// SetMachineClient installs the new client and its own layout on the UI thread.
// A pending Space selection is resolved on the destination before this method runs.
func (a *App) SetMachineClient(c *orcarpc.Client, id string, target *orcarpc.WorktreeInfo, project *state.Project) {
	previous := a.Store.Drain()
	var outgoingTitles map[string]string
	a.mu.RLock()
	switching := a.activeMachineID != id && a.client != nil
	a.mu.RUnlock()
	if switching {
		cb := a.sidebarCallbacks(previous, theme.Dark)
		outgoingTitles = make(map[string]string)
		var handles []string
		if a.Layout != nil {
			a.Layout.Lock()
			for _, pane := range a.Layout.AllWorkspacePanes() {
				for _, tab := range pane.Tabs {
					if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
						handles = append(handles, tab.TerminalHandle)
					}
				}
			}
			a.Layout.Unlock()
		}
		a.mu.RLock()
		curMachineID := a.activeMachineID
		a.mu.RUnlock()
		for _, h := range handles {
			if t := cb.MachineTerminalTitle(curMachineID, h, ""); t != "" {
				outgoingTitles[h] = t
			}
		}
		stampAgentTreeTitles(previous.Agents, outgoingTitles)
	}
	a.mu.Lock()
	oldID := a.activeMachineID
	oldClient := a.client
	if oldID != id && oldClient != nil {
		if outgoingTitles != nil {
			if a.inactiveTabTitles == nil {
				a.inactiveTabTitles = make(map[string]map[string]string)
			}
			a.inactiveTabTitles[oldID] = outgoingTitles
		}
		if m, ok := a.machineCatalogs[oldID]; ok {
			m.Projects, m.Spaces, m.Agents, m.Status = previous.Projects, previous.Worktrees, previous.Agents, ""
			a.machineCatalogs[oldID] = m
		}
	}
	a.activeMachineID = id
	// The destination's last known catalog is what the sidebar showed for it
	// a moment ago; keep showing it until the new client's refresh replaces it.
	seed := a.machineCatalogs[id]
	a.mu.Unlock()
	if oldID != id {
		a.settings.ResetMachineHostSettings()
		a.replaceClient(nil)
		if a.LayoutPath != "" && oldClient != nil {
			_ = a.Layout.SaveAtomic(a.LayoutPath)
		}
		if a.BrowserManager != nil && a.BrowserManager.CloseAll != nil {
			a.BrowserManager.CloseAll()
		}
		a.LayoutPath = machineLayoutPath(a.BaseLayoutPath, id)
		if id == "" {
			a.LayoutPath = profileScopedLayoutPath(a.LayoutPath, a.Migration.ActiveProfileID)
		}
		layout, err := splittree.LoadLayout(a.LayoutPath)
		if err != nil || layout == nil {
			layout = splittree.NewDefaultLayout()
		}
		if a.Layout != nil {
			layout.SidebarWidth = a.Layout.SidebarWidth
			layout.SidebarSplitY = a.Layout.SidebarSplitY
			layout.SidebarCollapsed = a.Layout.SidebarCollapsed
		}
		a.Layout = layout
		a.Browsers = make(map[string]*browserpane.State)
		a.Chats = make(map[string]*chatpane.SessionState)
		a.Docs = make(map[string]*editorpane.DocState)
		a.Diffs = make(map[string]*gitpane.DiffReviewState)
		a.Comments = make(map[string][]gitpane.ReviewComment)
		a.Search.QuickOpenVisible = false
		a.Explorer.ResetForWorktree("", "", "")
		a.setGitWorktree("")
		a.Sidebar.CloseNewSpace()
		a.AddPathModalOpen = false
		a.AddPathInput = ""
		a.Store.Enqueue(state.Event{Kind: state.EventProjectsReplaced, Projects: seed.Projects})
		a.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: seed.Spaces})
		// After the cached spaces, which would otherwise make their first one
		// active: the live refresh or the target below chooses it.
		a.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet})
		a.Store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: flattenAgentTree(seed.Agents), Cached: true})
	}
	a.replaceClient(c)
	if target != nil {
		a.activateWorktreeInfo(sidebarSpace(*target, ""))
	}
	if project != nil {
		a.Sidebar.OpenNewSpace(*project)
	}
	a.Store.Drain()
	a.requestMachineCatalogRefresh()
	a.InvalidateViews()
	a.refreshClientViews(c)
}

func (a *App) selectMachineSpace(id string, space state.Worktree) {
	a.mu.RLock()
	active := id == a.activeMachineID && a.client != nil
	a.mu.RUnlock()
	if active {
		a.activateWorktreeInfo(space)
	} else if a.OnActivateMachine != nil {
		a.OnActivateMachine(id, space.ID, nil, nil)
	}
}

func (a *App) openMachineProject(id string, project state.Project) {
	a.mu.RLock()
	active := id == a.activeMachineID && a.client != nil
	a.mu.RUnlock()
	if active {
		a.Sidebar.OpenNewSpace(project)
	} else if a.OnActivateMachine != nil {
		a.OnActivateMachine(id, "", &project, nil)
	}
}

func (a *App) jumpToAgent(ag *state.AgentItem) {
	a.mu.RLock()
	active := ag.MachineID == a.activeMachineID
	a.mu.RUnlock()
	if !active {
		if a.OnActivateMachine != nil {
			a.OnActivateMachine(ag.MachineID, ag.WorktreeID, nil, func() { a.openAgentContent(ag) })
		}
		return
	}
	if ag.WorktreeID != "" {
		a.activateWorktree(ag.WorktreeID)
	}
	a.openAgentContent(ag)
}

// openAgentContent shows the agent's terminal and selects it on the host too.
// Without the host selection, the session-tab sync that follows a space
// switch rebuilds the layout around Orca's previously active tab and the
// agent's tab is lost again.
func (a *App) openAgentContent(ag *state.AgentItem) {
	if ag.TerminalHandle != "" {
		a.Layout.Lock()
		paneID, tabID := a.Layout.OpenOrFocusTab(splittree.Tab{
			Kind: splittree.TabTerminal, Title: ag.Name, WorktreeID: ag.WorktreeID,
			TerminalHandle: ag.TerminalHandle, Agent: ag.Provider, Urgency: ag.RolledUrgency,
		}, func(t splittree.Tab) bool {
			return t.Kind == splittree.TabTerminal && t.TerminalHandle == ag.TerminalHandle
		})
		selected := splittree.Tab{Kind: splittree.TabTerminal, WorktreeID: ag.WorktreeID, TerminalHandle: ag.TerminalHandle}
		if pane := a.Layout.FindPane(paneID); pane != nil {
			for _, t := range pane.Tabs {
				if t.ID == tabID {
					selected = t
					break
				}
			}
		}
		if selected.WorktreeID == "" {
			selected.WorktreeID = ag.WorktreeID
		}
		a.queueHostTabSelection(selected, "")
		a.Layout.Unlock()
		a.syncActiveAgentKey()
		a.persistLayoutAsync()
		if a.TermManager != nil && a.TermManager.Attach != nil {
			a.TermManager.Attach(context.Background(), ag.TerminalHandle, ag.WorktreeID)
		}
	} else if ag.SessionID != "" {
		a.openChatTab(ag.WorktreeID, ag.SessionID, 1, ag.Provider, ag.Name)
		a.syncActiveAgentKey()
	}
}

// flattenAgentTree lists every agent of a catalog's agent tree, parents
// before their children, without the tree links the store rebuilds.
func flattenAgentTree(roots []*state.AgentItem) []state.AgentItem {
	var out []state.AgentItem
	var walk func(items []*state.AgentItem)
	walk = func(items []*state.AgentItem) {
		for _, it := range items {
			if it == nil {
				continue
			}
			flat := *it
			flat.Children = nil
			out = append(out, flat)
			walk(it.Children)
		}
	}
	walk(roots)
	return out
}
