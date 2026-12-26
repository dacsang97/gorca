package shell

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo"
)

func sidebarProject(r orcarpc.RepoInfo) state.Project {
	kind := r.Kind
	if kind == "" {
		kind = "git"
	}
	return state.Project{Hidden: r.HiddenAt != nil, ID: r.ID, ProjectGroupID: r.ProjectGroupID, ProjectGroupOrder: r.ProjectGroupOrder, Name: r.Label(), Kind: kind, Path: r.Path, HostKind: r.DerivedHostKind(), HostLabel: r.HostLabel, BadgeColor: r.BadgeColor}
}

func sidebarSpace(w orcarpc.WorktreeInfo, repoName string) state.Worktree {
	return catalogSpace(w, repoName, nil)
}

func catalogSpace(w orcarpc.WorktreeInfo, repoName string, cl *orcarpc.Client) state.Worktree {
	other := false
	if origin := w.CreatorProvenance; origin != nil && (origin.Kind == "host" || origin.Kind == "paired-device" && origin.DeviceID != "") {
		other = origin.Kind != "host"
		if cl != nil && origin.DeviceID == cl.DeviceID && origin.Kind == "paired-device" {
			other = false
		}
		if cl != nil && cl.Local == nil {
			other = cl.DeviceID != "" && (origin.Kind != "paired-device" || origin.DeviceID != cl.DeviceID)
		}
	}
	if w.RepoName != "" {
		repoName = w.RepoName
	}
	var botID string
	if w.BotOwner != nil && !w.BotOwner.Released {
		botID = w.BotOwner.BotID
	}
	return state.Worktree{
		ID: w.ID, RepoID: w.RepoID, RepoName: repoName, Name: w.Label(), Path: w.Path,
		Branch: cleanBranchRef(w.Branch), HostKind: w.DerivedHostKind(), ParentWorktreeID: w.ParentWorktreeID,
		BotID:  botID,
		IsMain: w.IsMainWorktree, Archived: w.ArchivedFlag(),
		Detached: cleanBranchRef(w.Branch) == "" && strings.TrimSpace(w.Head) != "", Sleeping: w.Sleeping, OtherClient: other,
		Comment: w.Comment, PRState: w.PRState, Active: w.Active, LastActivityAt: w.LastActivityAt, WorkspaceStatus: w.WorkspaceStatus,
		CreatedByCLI:        w.CLIProvenance != nil && w.CLIProvenance.Kind == "created-by-cli",
		CreatedByAutomation: w.CreatedByAutomation || w.AutomationProvenance != nil && w.AutomationProvenance.Kind == "created-by-automation", AutomationID: w.AutomationID, IsPinned: w.IsPinned,
	}
}

// ReadMachineCatalog intentionally never fetches tabs, attaches terminals or restores port forwards.
// Publish usable spaces immediately; worktree.ps can be expensive on busy hosts.
func ReadMachineCatalog(ctx context.Context, cl *orcarpc.Client, machineID string, publish func(sidebar.MachineCatalog)) error {
	repos, err := cl.RepoList(ctx)
	if err != nil {
		return err
	}
	spaces, err := cl.WorktreeList(ctx)
	if err != nil {
		return err
	}
	result := sidebar.MachineCatalog{Projects: make([]state.Project, 0, len(repos)), Spaces: make([]state.Worktree, 0, len(spaces))}
	names := make(map[string]string, len(repos))
	for _, repo := range repos {
		result.Projects = append(result.Projects, sidebarProject(repo))
		names[repo.ID] = repo.Label()
	}
	for _, space := range spaces {
		row := catalogSpace(space, names[space.RepoID], cl)
		row.Active = false
		result.Spaces = append(result.Spaces, row)
	}
	publish(result)
	// A failed agent query leaves the previous agent list intact. A successful
	// empty list, in contrast, must clear agents that have since stopped.
	if agents, activity, err := readMachineAgents(ctx, cl, machineID); err == nil {
		result.Spaces = slices.Clone(result.Spaces)
		for i := range result.Spaces {
			if a, ok := activity[result.Spaces[i].ID]; ok {
				result.Spaces[i].ApplyActivity(a)
			}
		}
		result.Agents = state.BuildAgentTree(agents)
		publish(result)
	}
	return nil
}

func readMachineAgents(ctx context.Context, cl *orcarpc.Client, machineID string) ([]state.AgentItem, map[string]state.WorkspaceActivity, error) {
	summaries, err := cl.WorktreePSSummaries(ctx)
	if err != nil {
		return nil, nil, err
	}
	activity := make(map[string]state.WorkspaceActivity, len(summaries))
	for _, wt := range summaries {
		a := state.WorkspaceActivity{Sleeping: !wt.HasHostSidebarActivity && wt.LiveTerminalCount == 0 && !wt.HasAttachedPty && len(wt.Agents) == 0, Status: wt.WorkspaceStatus, Unread: wt.Unread}
		if wt.Bot != nil {
			a.BotID = wt.Bot.ID
		}
		if wt.LinkedPR != nil {
			a.PRState = wt.LinkedPR.State
		}
		if wt.LastOutputAt != nil {
			a.LastOutputAt = *wt.LastOutputAt
		}
		for _, agent := range wt.Agents {
			a.Urgency = state.MaxUrgency(a.Urgency, state.ParseUrgency(agent.State))
			a.LastOutputAt = max(a.LastOutputAt, agent.UpdatedAt)
		}
		activity[wt.WorktreeID] = a
	}
	procs := orcarpc.WorkspaceProcesses(summaries, "")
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
			TerminalHandle: pr.TerminalHandle, SessionID: pr.SessionID, ChatTabID: pr.ChatTabID, ParentID: pr.ParentID,
			Status: pr.Status, Summary: pr.Summary, Urgency: state.ParseUrgency(pr.Status), UpdatedAt: updatedAt, StateSince: stateSince,
		})
	}
	return agents, activity, nil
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
		m.Agents = a.filterCatalogAgentsForBotWorkers(m.ID, m.Agents)
		out = append(out, m)
	}
	if !foundActive && a.client != nil {
		name := snap.Runtime.BindHost
		if name == "" {
			name = "Remote machine"
		}
		m := sidebar.MachineCatalog{ID: a.activeMachineID, Name: name, SavedName: name, Active: true, Projects: snap.Projects, Spaces: snap.Worktrees, Agents: a.filterCatalogAgentsForBotWorkers(a.activeMachineID, snap.Agents)}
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
	// A successful connection wakes us on its first active catalog. With no
	// connection, let the user reach a saved machine even if local boot failed.
	if a.Client() == nil {
		a.requestMachineCatalogRefresh()
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-a.machineRefresh:
		}
		a.refreshMachineCatalogs(ctx)
		go a.discoverProjectRepos(ctx)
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
				a.probeMachine(ctx, id)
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

func (a *App) probeMachine(ctx context.Context, id string) {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	publish := func(catalog sidebar.MachineCatalog) {
		if ctx.Err() != nil {
			return
		}
		var titles map[string]string
		if len(catalog.Agents) != 0 {
			titles = a.loadPersistedMachineTabTitles(id)
			stampAgentTreeTitles(catalog.Agents, titles)
		}
		a.mu.Lock()
		m, ok := a.machineCatalogs[id]
		if !ok || (a.client != nil && id == a.activeMachineID) {
			a.mu.Unlock()
			return
		}
		wasOffline := m.Status != "" && m.Status != "Connected"
		m.Status = catalog.Status
		becameOnline := wasOffline && (m.Status == "" || m.Status == "Connected")
		if m.Status == "" {
			m.Projects, m.Spaces = catalog.Projects, catalog.Spaces
			if catalog.Agents != nil {
				m.Agents = catalog.Agents
			}
			if titles != nil {
				if a.inactiveTabTitles == nil {
					a.inactiveTabTitles = make(map[string]map[string]string)
				}
				a.inactiveTabTitles[id] = titles
			}
		}
		a.machineCatalogs[id] = m
		a.mu.Unlock()
		if becameOnline {
			a.botsMeta.lastPoll.Store(0)
		}
		a.InvalidateViews()
	}
	if err := a.LoadMachineCatalog(probeCtx, id, publish); err != nil {
		publish(sidebar.MachineCatalog{Status: "Offline"})
	}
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

// MachineActivation carries one sidebar selection through destination validation.
// An agent must be selected before the restored workspace attaches its tabs.
type MachineActivation struct {
	MachineID string
	SpaceID   string
	Project   *state.Project
	Agent     *state.AgentItem
	After     func()
}

// SetMachineClient installs the new client and its own layout on the UI thread.
// A pending Space selection is resolved on the destination before this method runs.
func (a *App) SetMachineClient(c *orcarpc.Client, request MachineActivation, target *orcarpc.WorktreeInfo) {
	id := request.MachineID
	previous := a.Store.Drain()
	var outgoingTitles map[string]string
	a.mu.RLock()
	switching := a.activeMachineID != id && a.client != nil
	a.mu.RUnlock()
	if switching {
		outgoingTitles = make(map[string]string)
		a.titles = nil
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
		for _, h := range handles {
			if t := a.terminalTitle(h, ""); t != "" {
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
	// Evict any pooled bot client for the newly active machine so it switches onto the primary client.
	var staleBotCl *orcarpc.Client
	if a.botClients != nil {
		staleBotCl = a.botClients[id]
		delete(a.botClients, id)
		if staleBotCl != nil {
			delete(a.remoteLaunchers, staleBotCl)
			a.stopChatStreamsLocked(staleBotCl)
		}
	}
	// The destination's last known catalog is what the sidebar showed for it
	// a moment ago; keep showing it until the new client's refresh replaces it.
	seed, known := a.machineCatalogs[id]
	a.mu.Unlock()
	if staleBotCl != nil {
		go staleBotCl.Close()
	}
	if oldID != id {
		a.settings.ResetMachineHostSettings()
		if a.ConnectMachine == nil {
			a.resetBotsForMachine()
		} else {
			a.botsMeta.lastPoll.Store(0)
			if a.botsMeta.polling.Load() {
				a.botsMeta.repoll.Store(true)
			}
		}
		a.replaceClient(nil)
		a.Layout.Lock()
		width, split, collapsed := a.Layout.SidebarWidth, a.Layout.SidebarSplitY, a.Layout.SidebarCollapsed
		a.Layout.Unlock()
		if a.LayoutPath != "" && oldClient != nil {
			a.saveOutgoingLayout()
		}
		if a.BrowserManager != nil && a.BrowserManager.CloseAll != nil {
			a.BrowserManager.CloseAll()
		}
		a.LayoutPath = machineLayoutPath(a.BaseLayoutPath, id)
		if id == "" {
			a.LayoutPath = profileScopedLayoutPath(a.LayoutPath, a.Migration.ActiveProfileID)
		}
		var layout *splittree.Layout
		a.persistMu.Lock()
		if write := a.layoutWrites[a.LayoutPath]; write != nil {
			layout = write.layout
		}
		a.persistMu.Unlock()
		if layout == nil {
			layout, _ = splittree.LoadLayout(a.LayoutPath)
			if layout == nil {
				layout = splittree.NewDefaultLayout()
			}
		}
		layout.Lock()
		layout.SidebarWidth, layout.SidebarSplitY, layout.SidebarCollapsed = width, split, collapsed
		layout.Unlock()
		a.Layout = layout
		a.Browsers = make(map[string]*browserpane.State)
		a.mu.Lock()
		a.stopChatStreamsLocked(nil)
		clear(a.chatMachines)
		a.Chats = make(map[string]*chatpane.SessionState)
		a.Docs = make(map[string]*editorpane.DocState)
		a.mu.Unlock()
		a.Diffs = make(map[string]*gitpane.DiffReviewState)
		a.Comments = make(map[string][]gitpane.ReviewComment)
		a.Search.QuickOpenVisible.Set(false)
		a.Explorer.ResetForWorktree("", "", "")
		a.setGitWorktree("")
		a.Sidebar.CloseNewSpace()
		a.projectDialog = nil
		a.AddPathModalOpen.Set(false)
		a.AddPathInput.Set("")
		a.Store.Enqueue(state.Event{Kind: state.EventProjectsReplaced, Projects: seed.Projects})
		a.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: seed.Spaces})
		// After the cached spaces, which would otherwise make their first one
		// active: the live refresh or the target below chooses it.
		a.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet})
		a.Store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: flattenAgentTree(seed.Agents), Cached: true})
	}
	// Seed the selection before the first worktree event. Otherwise the
	// store selects row one while the saved terminal is still reconnecting.
	if oldClient == nil && target == nil && request.Agent == nil && a.Layout.ActiveWorkspaceID != "" {
		a.Store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: a.Layout.ActiveWorkspaceID})
	}
	a.replaceClient(c)
	if target != nil {
		a.activateWorktreeTarget(sidebarSpace(*target, ""), request.Agent, true)
	} else if request.Agent != nil {
		a.openAgentContent(request.Agent)
	}
	if request.Project != nil {
		a.openWorkspaceForm(*request.Project)
	}
	a.Store.Drain()
	if request.After != nil {
		request.After()
	}
	// The outgoing live catalog was captured above. Probing all inactive
	// machines after every click would immediately reconnect to that host.
	if !known && oldClient != nil {
		a.requestMachineCatalogRefresh()
	}
	a.InvalidateViews()
	a.refreshClientViews(c)
}

func (a *App) selectMachineSpace(id string, space state.Worktree) {
	a.mu.RLock()
	active := id == a.activeMachineID && a.client != nil
	a.mu.RUnlock()
	if active {
		a.cancelMachineSwitch()
		a.activateWorktreeInfo(space)
	} else if a.OnActivateMachine != nil {
		a.OnActivateMachine(MachineActivation{MachineID: id, SpaceID: space.ID})
	}
}

func (a *App) openMachineProject(id string, project state.Project) {
	a.mu.RLock()
	active := id == a.activeMachineID && a.client != nil
	a.mu.RUnlock()
	if active {
		a.cancelMachineSwitch()
		a.openWorkspaceForm(project)
	} else if a.OnActivateMachine != nil {
		a.OnActivateMachine(MachineActivation{MachineID: id, Project: &project})
	}
}

func (a *App) openWorkspaceForm(project state.Project) {
	a.Sidebar.OpenNewSpace(project)
	cl := a.Client()
	if project.Kind != "git" || cl == nil {
		return
	}
	for _, wt := range a.Store.Snapshot().Worktrees {
		if wt.RepoID != project.ID || !wt.IsMain {
			continue
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			branches, err := cl.GitLocalBranches(ctx, wt.ID)
			if err != nil {
				return
			}
			mygo.RunOnMain(func() {
				if a.Client() == cl {
					a.Sidebar.SetBaseBranches(project.ID, branches)
					a.InvalidateViews()
				}
			})
		}()
		break
	}
}

func (a *App) cancelMachineSwitch() {
	if a.OnCancelMachineSwitch != nil {
		a.OnCancelMachineSwitch()
	}
}

func (a *App) jumpToAgent(ag *state.AgentItem) {
	a.SetActiveSection(apprail.SectionWorkspaces)
	a.mu.RLock()
	active := ag.MachineID == a.activeMachineID
	a.mu.RUnlock()
	if !active {
		if a.OnActivateMachine != nil {
			a.OnActivateMachine(MachineActivation{MachineID: ag.MachineID, SpaceID: ag.WorktreeID, Agent: ag})
		}
		return
	}
	a.cancelMachineSwitch()
	a.openAgentContent(ag)
}

func (a *App) openAgentContent(ag *state.AgentItem) {
	a.activateWorktreeTarget(a.worktreeInfo(ag.WorktreeID), ag, false)
}

// Queue host navigation under the layout lock so an old host publication
// cannot land between the local selection and its projection.
func (a *App) selectAgentTabLocked(ag *state.AgentItem) splittree.Tab {
	tab := splittree.Tab{Title: ag.Name, WorktreeID: ag.WorktreeID, Agent: ag.Provider}
	if tab.WorktreeID == "" {
		tab.WorktreeID = a.Layout.ActiveWorkspaceID
	}
	if ag.TerminalHandle != "" {
		tab.Kind, tab.TerminalHandle, tab.Urgency = splittree.TabTerminal, ag.TerminalHandle, ag.RolledUrgency
	} else {
		tab.Kind, tab.SessionID, tab.RemoteTabID = splittree.TabChat, ag.SessionID, ag.ChatTabID
		if tab.Title == "" {
			tab.Title = "Chat (" + ag.Provider + ")"
		}
	}
	match := func(t splittree.Tab) bool {
		if tab.Kind == splittree.TabTerminal {
			return t.Kind == tab.Kind && t.TerminalHandle == tab.TerminalHandle
		}
		return t.Kind == tab.Kind && t.SessionID == tab.SessionID
	}
	for _, pane := range a.Layout.AllPanes() {
		for i := range pane.Tabs {
			if !match(pane.Tabs[i]) {
				continue
			}
			pane.ActiveTab = i
			a.focusPaneLocked(pane.PaneID)
			selected := &pane.Tabs[i]
			if selected.WorktreeID == "" {
				selected.WorktreeID = tab.WorktreeID
			}
			if tab.Kind == splittree.TabChat && tab.RemoteTabID != "" {
				selected.RemoteTabID = tab.RemoteTabID
			}
			if selected.RemoteTabID == "" {
				a.resolveCachedHostAgentTabLocked(selected)
			}
			tab = *selected
			a.updateCachedHostLeafFocusLocked(tab)
			a.queueHostTabSelection(tab, "")
			return tab
		}
	}
	// An inactive split tab shows only one leaf in the native pane tree; resolve
	// its hidden sibling leaves from the cached host snapshot without creating a
	// synthetic single-pane tab.
	if a.resolveCachedHostAgentTabLocked(&tab) {
		a.updateCachedHostLeafFocusLocked(tab)
		a.queueHostTabSelection(tab, "")
		return tab
	}
	paneID, _ := a.Layout.OpenOrFocusTab(tab, nil)
	if pane := a.Layout.FindPane(paneID); pane != nil {
		a.focusPaneLocked(paneID)
		tab = pane.Tabs[pane.ActiveTab]
	}
	a.queueHostTabSelection(tab, "")
	return tab
}

func (a *App) resolveCachedHostAgentTabLocked(tab *splittree.Tab) bool {
	if tab.WorktreeID == "" {
		return false
	}
	storeKey := a.sessionTabsStoreKeyLocked(tab.WorktreeID)
	a.mu.RLock()
	cached := a.hostTabSnapshots[storeKey]
	a.mu.RUnlock()
	if cached.snap == nil {
		return false
	}
	lookup := *tab
	lookup.RemoteTabID = ""
	for _, row := range cached.snap.Tabs {
		if row.SavedOnly || row.Status == "pending-handle" || !selectionMatchesRow(lookup, row) {
			continue
		}
		tab.WorktreeID = storeKey
		tab.RemoteTabID = row.ID
		tab.LeafID = row.LeafID
		return true
	}
	return false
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
