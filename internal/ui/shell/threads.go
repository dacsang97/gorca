package shell

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

type threadState struct {
	// Protected by App.mu; cached entries are immutable after publication.
	history map[string]threadHistory
	pending map[sidebar.ThreadKey]bool
	// Only read and advanced on the desktop UI thread.
	openSequence uint64
	launcher     *threadLauncher
	// starting is set while a new thread is being created.
	starting atomic.Bool
}

type threadHistory struct {
	rows     []orcarpc.AgentHistoryThread
	next     time.Time
	loading  bool
	revision uint64
}

type threadFetch struct {
	machine  string
	revision uint64
}

func (a *App) loadThreads(machines []sidebar.MachineCatalog) ([]sidebar.Thread, bool) {
	type machineThreads struct {
		machine sidebar.MachineCatalog
		history []orcarpc.AgentHistoryThread
	}
	inputs := make([]machineThreads, 0, len(machines))
	var fetch []threadFetch
	now := time.Now()
	a.mu.Lock()
	if a.threads.history == nil {
		a.threads.history = make(map[string]threadHistory)
	}
	loading := false
	var activeInventory []hostTabSnapshot
	for _, m := range machines {
		cached := a.threads.history[m.ID]
		if !cached.loading && !now.Before(cached.next) && (m.Status == "" || m.Status == "Connected") &&
			(a.client != nil && m.ID == a.activeMachineID || a.ConnectMachine != nil) {
			cached.loading = true
			a.threads.history[m.ID] = cached
			fetch = append(fetch, threadFetch{m.ID, cached.revision})
		}
		if m.Active {
			for _, inventory := range a.hostTabSnapshots {
				activeInventory = append(activeInventory, inventory)
			}
		}
		loading = loading || cached.loading
		inputs = append(inputs, machineThreads{m, cached.rows})
	}
	a.mu.Unlock()
	if len(fetch) > 0 {
		go a.fetchThreadHistory(fetch)
	}

	rows := make(map[sidebar.ThreadKey]sidebar.Thread)
	for _, input := range inputs {
		var inventory []hostTabSnapshot
		if input.machine.Active {
			inventory = activeInventory
		}
		collectMachineThreads(rows, input.machine, input.history, inventory)
	}
	// A newly created chat can be used before its host inventory arrives.
	if a.Layout != nil {
		a.Layout.Lock()
		for _, pane := range a.Layout.AllWorkspacePanes() {
			for _, tab := range pane.Tabs {
				if tab.Kind != splittree.TabChat || tab.SessionID == "" || tab.SavedOnly {
					continue
				}
				for _, input := range inputs {
					if !input.machine.Active {
						continue
					}
					agent := state.AgentItem{ID: tab.SessionID, SessionID: tab.SessionID, Provider: tab.Agent, Name: tab.Title, WorktreeID: tab.WorktreeID}
					putThread(rows, input.machine, agent, false, "")
					break
				}
			}
		}
		a.Layout.Unlock()
	}
	if workers := a.structuredBotWorkerTerminals(); len(workers) > 0 {
		machineByID := make(map[string]sidebar.MachineCatalog, len(inputs))
		for _, in := range inputs {
			machineByID[in.machine.ID] = in.machine
		}
		for key, row := range rows {
			if row.Agent.TerminalHandle == "" {
				continue
			}
			w, ok := workers[sidebar.BotHomeKey(row.Agent.MachineID, row.Agent.TerminalHandle)]
			if !ok || w.SessionID == "" {
				continue
			}
			delete(rows, key)
			m, ok := machineByID[row.Agent.MachineID]
			if !ok {
				continue
			}
			ag := row.Agent
			ag.ID = w.SessionID
			ag.SessionID = w.SessionID
			ag.TerminalHandle = ""
			if w.Title != "" && orcarpc.ConversationTitleOrEmpty(ag.Name, ag.Provider) == "" {
				ag.Name = w.Title
			}
			putThread(rows, m, ag, row.Closed, "")
		}
	}
	out := make([]sidebar.Thread, 0, len(rows))
	a.mu.RLock()
	for key, row := range rows {
		row.Pending = a.threads.pending[key]
		out = append(out, row)
	}
	a.mu.RUnlock()
	// A terminal thread is named as its tab and its Activity row are. The host's
	// name for it is the terminal's own title, and a catalog carries the tab's
	// title only while another machine is open, so each machine switch renamed
	// the threads of both machines.
	for i := range out {
		ag := &out[i].Agent
		if ag.TerminalHandle == "" {
			continue
		}
		if title := orcarpc.NormalizeAgentTitle(a.machineTerminalTitle(ag.MachineID, ag.TerminalHandle, ag.Provider)); title != "" {
			ag.Name = title
		}
	}
	return out, loading
}

func (a *App) fetchThreadHistory(requests []threadFetch) {
	for _, request := range requests {
		id := request.machine
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		var rows []orcarpc.AgentHistoryThread
		err := a.withMachineClient(ctx, id, func(ctx context.Context, cl *orcarpc.Client) error {
			var err error
			rows, err = cl.AgentHistoryThreads(ctx)
			return err
		})
		cancel()
		a.mu.Lock()
		cached := a.threads.history[id]
		cached.loading = false
		if cached.revision == request.revision {
			if err == nil {
				cached.rows = rows
			}
			cached.next = time.Now().Add(30 * time.Second)
		}
		a.threads.history[id] = cached
		a.mu.Unlock()
		a.InvalidateViews()
	}
}

func collectMachineThreads(rows map[sidebar.ThreadKey]sidebar.Thread, m sidebar.MachineCatalog, history []orcarpc.AgentHistoryThread, inventory []hostTabSnapshot) {
	for _, chat := range history {
		// This machine's current tab snapshot takes precedence over an older
		// history read that still names the chat as open.
		open := chat.TabOpen
		for _, tabs := range inventory {
			if workspace.WorktreeIDsEqual(tabs.snap.Worktree, chat.WorktreeID) {
				open = slices.ContainsFunc(tabs.snap.Tabs, func(tab orcarpc.SessionTabItem) bool {
					return !tab.SavedOnly && tab.Type == "agent-session" && tab.SessionID == chat.SessionID
				})
				break
			}
		}
		putThread(rows, m, state.AgentItem{
			ID: chat.SessionID, SessionID: chat.SessionID, WorktreeID: chat.WorktreeID,
			Provider: chat.Agent, Name: chat.Title, UpdatedAt: chat.UpdatedAt,
		}, !open, "")
	}
	for _, root := range m.Agents {
		if root == nil || root.ParentID != "" || root.Role != "" {
			continue
		}
		if root.SessionID != "" && root.TerminalHandle == "" {
			// Activity can lag behind retirement. Don't let its old row
			// undo the newer empty tab inventory.
			stale := false
			for _, tabs := range inventory {
				if workspace.WorktreeIDsEqual(tabs.snap.Worktree, root.WorktreeID) {
					id, err := threadChatTab(tabs.snap, *root)
					stale = id == "" && err == nil
					break
				}
			}
			if stale {
				continue
			}
		}
		putThread(rows, m, *root, false, root.ChatTabID)
	}
	for _, tabs := range inventory {
		for _, tab := range tabs.snap.Tabs {
			if tab.SavedOnly {
				continue
			}
			ag := state.AgentItem{ID: tab.ID, WorktreeID: tabs.snap.Worktree, Name: tab.DisplayTitle()}
			switch tab.Type {
			case "agent-session":
				ag.SessionID, ag.Provider = tab.SessionID, tab.Agent
				if tab.UpdatedAt > 0 {
					ag.UpdatedAt = time.UnixMilli(tab.UpdatedAt)
				}
			case "terminal":
				ag.TerminalHandle, ag.Provider = tab.Terminal, tab.LaunchAgent
				if status := tab.AgentStatus; status != nil {
					if status.AgentType != "" {
						ag.Provider = status.AgentType
					}
					if status.StateStartedAt > 0 {
						ag.StateSince = time.UnixMilli(status.StateStartedAt)
					}
					ag.Urgency = state.ParseUrgency(status.State)
				}
				if ag.Provider == "" || ag.TerminalHandle == "" {
					continue
				}
			default:
				continue
			}
			putThread(rows, m, ag, false, tab.ID)
		}
	}
}

func putThread(rows map[sidebar.ThreadKey]sidebar.Thread, m sidebar.MachineCatalog, ag state.AgentItem, closed bool, hostTabID string) {
	if ag.WorktreeID == "" || ag.SessionID == "" && ag.TerminalHandle == "" {
		return
	}
	i := slices.IndexFunc(m.Spaces, func(wt state.Worktree) bool { return workspace.WorktreeIDsEqual(wt.ID, ag.WorktreeID) })
	if i < 0 || m.Spaces[i].Archived || m.Spaces[i].CreatedByAutomation {
		return
	}
	wt := m.Spaces[i]
	ag.MachineID, ag.WorktreeID = m.ID, wt.ID
	row := sidebar.Thread{Agent: ag, WorkspaceName: wt.Name, MachineName: m.Name, Closed: closed, HostTabID: hostTabID}
	row.ThreadHome = ag.SessionID != "" && ag.TerminalHandle == "" && sidebar.IsThreadHome(wt)
	row.Latest = ag.StateSince
	if row.Latest.IsZero() {
		row.Latest = ag.UpdatedAt
	}
	key := row.Key()
	if previous, exists := rows[key]; exists {
		if row.HostTabID == "" {
			row.HostTabID = previous.HostTabID
		}
		if ag.ChatTabID == "" && row.HostTabID == previous.HostTabID && ag.Provider == previous.Agent.Provider {
			row.Agent.CanForkTerminal = previous.Agent.CanForkTerminal
		}
		if previous.Latest.After(row.Latest) {
			row.Latest = previous.Latest
		}
		// An inventory/layout row fills gaps; it must not erase live status
		// and must not replace a newer title with a provider's startup label.
		if !previous.Closed && (row.Closed || ag.StateSince.IsZero() && !previous.Agent.StateSince.IsZero() ||
			ag.StateSince.IsZero() && ag.UpdatedAt.IsZero() && previous.Agent.Name != "") {
			previous.Latest, previous.HostTabID = row.Latest, row.HostTabID
			rows[key] = previous
			return
		}
		if orcarpc.ConversationTitleOrEmpty(row.Agent.Name, row.Agent.Provider) == "" && previous.Agent.Name != "" {
			row.Agent.Name = previous.Agent.Name
		}
	}
	rows[key] = row
}

func (a *App) threadPending(key sidebar.ThreadKey, pending bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if pending {
		if a.threads.pending[key] {
			return false
		}
		if a.threads.pending == nil {
			a.threads.pending = make(map[sidebar.ThreadKey]bool)
		}
		a.threads.pending[key] = true
	} else {
		delete(a.threads.pending, key)
	}
	return true
}

func (a *App) threadNavigationOrigin() [3]string {
	layout := a.Layout
	layout.Lock()
	defer layout.Unlock()
	paneID := layout.FocusedPaneID
	if layout.ZoomedPaneID != "" {
		paneID = layout.ZoomedPaneID
	}
	var tabID string
	if pane := layout.FindPane(paneID); pane != nil && pane.ActiveTab >= 0 && pane.ActiveTab < len(pane.Tabs) {
		tabID = pane.Tabs[pane.ActiveTab].ID
	}
	return [3]string{layout.ActiveWorkspaceID, paneID, tabID}
}

// beginThreadNavigation runs on the UI thread. A completed RPC may update
// history, but must not steal focus from a later selection or host switch.
func (a *App) beginThreadNavigation() func() bool {
	a.cancelMachineSwitch()
	a.threads.openSequence++
	seq, cl, machine := a.threads.openSequence, a.Client(), a.currentActiveMachineID()
	section, origin := a.currentSection(), a.threadNavigationOrigin()
	return func() bool {
		return seq == a.threads.openSequence && !a.settings.SwitchingMachine &&
			a.Client() == cl && a.currentActiveMachineID() == machine &&
			a.currentSection() == section && a.threadNavigationOrigin() == origin
	}
}

func (a *App) openThread(row sidebar.Thread) {
	ag := row.Agent
	if a.openBotAgent(&ag) {
		return
	}
	key := row.Key()
	if ag.TerminalHandle == "" && !a.threadPending(key, true) {
		return
	}
	current := a.beginThreadNavigation()
	if ag.TerminalHandle != "" {
		if a.needsBotPrimeOnMachine(ag.MachineID) && strings.HasPrefix(ag.TerminalHandle, "term_") && !a.isKnownLiveMachineTerminal(ag.MachineID, ag.TerminalHandle) {
			a.tryOpenBotAgentAsync(ag, func() {
				if current() {
					a.jumpToAgent(&ag)
				}
			})
			return
		}
		a.jumpToAgent(&ag)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		if a.needsBotPrimeOnMachine(ag.MachineID) {
			a.primeBotsForMachine(ctx, ag.MachineID)
		}
		err := a.withMachineClient(ctx, ag.MachineID, func(ctx context.Context, host *orcarpc.Client) error {
			return resolveThreadOpen(ctx, host, &ag)
		})
		a.postUI(func() {
			a.threadPending(key, false)
			a.InvalidateViews()
			if !current() {
				return
			}
			if a.openBotAgent(&ag) {
				return
			}
			if err != nil {
				a.PostToast("Could not open thread: " + err.Error())
				return
			}
			a.jumpToAgent(&ag)
		})
	}()
}

func threadChatTab(snap *orcarpc.SessionTabsSnapshot, ag state.AgentItem) (string, error) {
	if snap.Removed || !workspace.WorktreeIDsEqual(strings.TrimPrefix(snap.Worktree, "id:"), ag.WorktreeID) {
		return "", errors.New("the host did not return the requested workspace")
	}
	id := ""
	for _, tab := range snap.Tabs {
		if !tab.SavedOnly && tab.Type == "agent-session" && tab.SessionID == ag.SessionID {
			if id != "" && id != tab.ID {
				return "", errors.New("the conversation has more than one tab")
			}
			id = tab.ID
		}
	}
	return id, nil
}

func resolveThreadOpen(ctx context.Context, host *orcarpc.Client, ag *state.AgentItem) error {
	snap, err := host.SessionTabsList(ctx, ag.WorktreeID)
	if err != nil {
		return err
	}
	id, err := threadChatTab(snap, *ag)
	if err != nil || id != "" {
		ag.ChatTabID = id
		return err
	}
	wt, agent, err := host.AgentSessionReveal(ctx, ag.SessionID)
	if err != nil {
		return err
	}
	if !workspace.WorktreeIDsEqual(wt, ag.WorktreeID) {
		return errors.New("this conversation now belongs to a different workspace")
	}
	snap, err = host.SessionTabsList(ctx, ag.WorktreeID)
	if err != nil {
		return err
	}
	id, err = threadChatTab(snap, *ag)
	if err != nil {
		return err
	}
	if id == "" {
		return errors.New("the reopened chat tab is no longer available")
	}
	ag.Provider, ag.ChatTabID = agent, id
	return nil
}

func (a *App) closeThread(row sidebar.Thread) {
	ag, key := row.Agent, row.Key()
	if ag.SessionID == "" || ag.TerminalHandle != "" || row.Closed || !a.threadPending(key, true) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		retired := false
		err := a.withMachineClient(ctx, ag.MachineID, func(ctx context.Context, host *orcarpc.Client) error {
			snap, err := host.SessionTabsList(ctx, ag.WorktreeID)
			if err != nil {
				return err
			}
			id, err := threadChatTab(snap, ag)
			if err != nil || id == "" {
				return err // An already retired tab is not a new close target.
			}
			if row.HostTabID != "" && id != row.HostTabID {
				return errors.New("this conversation's tab changed; select it again")
			}
			err = host.CloseThreadTab(ctx, ag.WorktreeID, id)
			retired = err == nil
			return err
		})
		if err != nil {
			a.PostToast("Could not close thread: " + err.Error())
		} else {
			if retired {
				a.threadTabRetired(row)
				defer close(a.rememberClosedThread(row))
			}
			a.mu.RLock()
			cl := a.client
			active := a.activeMachineID == ag.MachineID
			a.mu.RUnlock()
			if active && cl != nil {
				a.syncWorktreeSessionTabs(ctx, cl, ag.WorktreeID)
				a.refreshAgents(ctx, cl)
			}
		}
		a.threadPending(key, false)
		a.InvalidateViews()
	}()
}

func (a *App) rememberThreadChat(machineID string, chat orcarpc.AgentHistoryThread) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.threads.history == nil {
		a.threads.history = make(map[string]threadHistory)
	}
	cached := a.threads.history[machineID]
	cached.revision++
	cached.next = time.Time{}
	cached.rows = append(slices.DeleteFunc(slices.Clone(cached.rows), func(saved orcarpc.AgentHistoryThread) bool {
		return saved.SessionID == chat.SessionID && workspace.WorktreeIDsEqual(saved.WorktreeID, chat.WorktreeID)
	}), chat)
	a.threads.history[machineID] = cached
}

func (a *App) threadTabRetired(row sidebar.Thread) {
	ag := row.Agent
	a.rememberThreadChat(ag.MachineID, orcarpc.AgentHistoryThread{
		SessionID: ag.SessionID, WorktreeID: ag.WorktreeID, Title: ag.Name, Agent: ag.Provider, UpdatedAt: row.Latest,
	})
	a.removeThreadAgent(ag)
}

func (a *App) removeThreadAgent(ag state.AgentItem) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if machine, ok := a.machineCatalogs[ag.MachineID]; ok {
		machine.Agents = slices.DeleteFunc(slices.Clone(machine.Agents), func(root *state.AgentItem) bool {
			return root != nil && root.SessionID == ag.SessionID && root.TerminalHandle == "" && workspace.WorktreeIDsEqual(root.WorktreeID, ag.WorktreeID)
		})
		a.machineCatalogs[ag.MachineID] = machine
	}
}

func threadAgents(ctx context.Context, host *orcarpc.Client) ([]orcarpc.RegisteredAgent, string, error) {
	agents, err := host.AgentSessionAgents(ctx)
	if err != nil {
		return nil, "", err
	}
	agents = slices.DeleteFunc(agents, func(candidate orcarpc.RegisteredAgent) bool {
		return !candidate.Runnable() || candidate.Key() == ""
	})
	if len(agents) == 0 {
		return nil, "", errors.New("no chat agent is installed on this host")
	}
	preferred := agents[0].Key()
	if len(agents) > 1 {
		settings, _ := host.AgentPermissions(ctx)
		if slices.ContainsFunc(agents, func(candidate orcarpc.RegisteredAgent) bool { return candidate.Key() == settings.DefaultAgent }) {
			preferred = settings.DefaultAgent
		}
	}
	return agents, preferred, nil
}

func createThread(ctx context.Context, host *orcarpc.Client, wtID string) (orcarpc.AgentHistoryThread, error) {
	_, agent, err := threadAgents(ctx, host)
	if err != nil {
		return orcarpc.AgentHistoryThread{}, err
	}
	return createThreadWithPrompt(ctx, host, wtID, agent, "")
}

func createThreadWithPrompt(ctx context.Context, host *orcarpc.Client, wtID, agent, prompt string) (orcarpc.AgentHistoryThread, error) {
	if wtID == "" {
		var err error
		wtID, err = host.ThreadHome(ctx)
		if err != nil {
			return orcarpc.AgentHistoryThread{}, err
		}
	}
	res, err := host.AgentSessionCreate(ctx, orcarpc.AgentSessionCreateParams{WorktreeID: wtID, Agent: agent, FirstMessage: prompt})
	if err != nil {
		return orcarpc.AgentHistoryThread{}, err
	}
	return orcarpc.AgentHistoryThread{
		SessionID: res.SessionID, WorktreeID: wtID, Agent: agent, Title: res.Title, UpdatedAt: time.Now(), TabOpen: true,
	}, nil
}

// The picker resolves the active host before dispatch. An empty machine ID
// means local, including when opening its Home from another machine.
func (a *App) startThread(machineID, wtID string) {
	a.startBranchThreadChat(machineID, wtID, "", "", "", "")
}

func (a *App) chatStart() string {
	a.Sidebar.Rev.Track()
	if choice := a.Sidebar.NewChatsStartIn; choice != "" {
		return choice
	}
	if a.Sidebar.ThreadsView {
		return "last"
	}
	return "new"
}

func (a *App) recentThreadTarget(machineID, worktreeID string) (string, string) {
	for _, host := range a.threadHosts() {
		if host.ID != machineID {
			continue
		}
		i := slices.IndexFunc(host.Spaces, func(w state.Worktree) bool { return w.ID == worktreeID })
		if i < 0 {
			break
		}
		repo := host.Spaces[i].RepoID
		if repo == "" {
			break
		}
		if a.chatStart() == "new" && slices.ContainsFunc(host.Projects, func(p state.Project) bool { return p.ID == repo && p.Kind == "git" }) {
			return worktreeID, repo
		}
		last := a.Sidebar.LastChatWorkspace[sidebar.BotHomeKey(machineID, repo)]
		homes := a.botHomeIDs()
		for _, w := range host.Spaces {
			if w.RepoID != repo || w.Archived || w.CreatedByAutomation || w.BotID != "" || homes[sidebar.BotHomeKey(machineID, w.ID)] || sidebar.IsThreadHome(w) {
				continue
			}
			if w.Active {
				return w.ID, ""
			}
			if w.ID == last || last == "" && w.IsMain {
				worktreeID = w.ID
			}
		}
		break
	}
	return worktreeID, ""
}

func (a *App) startBranchThreadChat(machineID, wtID, agent, prompt, newRepoID, baseBranch string) {
	if !a.threads.starting.CompareAndSwap(false, true) {
		return
	}
	current := a.beginThreadNavigation()
	a.InvalidateViews()
	go func() {
		wait := machineActionTimeout
		if newRepoID != "" {
			wait = createSpaceWait
		}
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		var chat orcarpc.AgentHistoryThread
		var created *orcarpc.WorktreeInfo
		err := a.withMachineClient(ctx, machineID, func(ctx context.Context, host *orcarpc.Client) error {
			var err error
			if newRepoID != "" {
				created, err = host.WorkspaceCreate(ctx, newRepoID, "", baseBranch, true)
				if err != nil {
					return err
				}
				if created == nil || created.ID == "" {
					return errors.New("the machine did not return the new workspace")
				}
				wtID = created.ID
			}
			if agent == "" {
				chat, err = createThread(ctx, host, wtID)
			} else {
				chat, err = createThreadWithPrompt(ctx, host, wtID, agent, prompt)
			}
			return err
		})
		if err == nil {
			a.rememberThreadChat(machineID, chat)
		}
		a.postUI(func() {
			a.threads.starting.Store(false)
			a.InvalidateViews()
			if err != nil {
				if created != nil && created.ID != "" {
					if a.isActiveMachine(machineID) {
						go a.RefreshInitialData(context.Background())
					} else {
						a.requestMachineCatalogRefresh()
					}
					a.PostToast("Workspace created, but the chat could not start: " + chatReason(err))
					return
				}
				a.PostToast("Could not start thread: " + chatReason(err))
				return
			}
			if current() {
				a.jumpToAgent(&state.AgentItem{
					ID: chat.SessionID, MachineID: machineID, WorktreeID: chat.WorktreeID, SessionID: chat.SessionID, Provider: chat.Agent, Name: chat.Title,
				})
			}
			// A refresh can auto-select the first workspace on an empty host.
			// Resolve the user's navigation intent before that happens.
			if a.isActiveMachine(machineID) {
				go a.RefreshInitialData(context.Background())
			} else {
				a.requestMachineCatalogRefresh()
			}
		})
	}()
}
