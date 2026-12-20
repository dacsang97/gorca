package shell

import (
	"context"
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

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

// closeAgent closes the terminal or chat tab an agent runs in. In a split tab
// it closes only the agent's pane.
func (a *App) closeAgent(ag *state.AgentItem) {
	if ag == nil || ag.TerminalHandle == "" && ag.SessionID == "" {
		return
	}
	if a.isActiveMachine(ag.MachineID) && a.closeAgentTab(ag.TerminalHandle, ag.SessionID, ag.ChatTabID) ||
		ag.TerminalHandle == "" && ag.WorktreeID == "" {
		return
	}
	// The agent's tab is not open here: another machine, or another Space.
	machineID, wtID, handle := ag.MachineID, ag.WorktreeID, ag.TerminalHandle
	chatTabID := ag.ChatTabID
	if chatTabID == "" {
		chatTabID = ag.SessionID
	}
	go a.changeMachineCatalog(machineID, "Could not close agent", func(ctx context.Context, c *orcarpc.Client) error {
		switch {
		case wtID == "" && handle != "":
			return c.TerminalClose(ctx, handle)
		case handle != "":
			return c.SessionTabsClosePane(ctx, wtID, "", "", handle)
		default:
			return c.SessionTabsClosePane(ctx, wtID, chatTabID, "", "")
		}
	})
}

// closeAgentTab closes the open tab showing an agent's terminal or chat.
func (a *App) closeAgentTab(handle, sessionID, chatTabID string) bool {
	a.Layout.Lock()
	var (
		removed splittree.Tab
		closed  bool
	)
	for _, pane := range a.Layout.AllPanes() {
		for i, tab := range pane.Tabs {
			if handle != "" && tab.Kind == splittree.TabTerminal && tab.TerminalHandle == handle ||
				handle == "" && tab.Kind == splittree.TabChat && tab.SessionID == sessionID &&
					(chatTabID == "" || tab.RemoteTabID == "" || chatTabID == tab.RemoteTabID) {
				removed, closed = a.Layout.CloseTab(pane.PaneID, i)
				break
			}
		}
		if closed {
			break
		}
	}
	a.Layout.Unlock()
	if !closed {
		return false
	}
	if removed.Kind == splittree.TabChat && removed.RemoteTabID == "" {
		removed.RemoteTabID = chatTabID
	}
	a.releaseTabContent(removed)
	a.closeRemoteTabsAsync(removed)
	a.persistLayoutAsync()
	return true
}

func (a *App) releaseTabContent(tab splittree.Tab) {
	if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" && a.TermManager != nil && a.TermManager.Detach != nil {
		a.TermManager.Detach(tab.TerminalHandle)
	}
	if tab.Kind == splittree.TabBrowser {
		a.closeBrowserWebViews(tab)
		a.mu.Lock()
		delete(a.Browsers, browserStateKey(tab))
		a.mu.Unlock()
	}
	if tab.Kind == splittree.TabEditor && tab.FilePath != "" {
		a.mu.Lock()
		key := tab.WorktreeID + ":" + tab.FilePath
		delete(a.Docs, key)
		delete(a.docLoads, key)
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

// agentTabIndex caches per-snapshot agent lookups used by renderWorkspaceTabs
// in a single tree walk instead of allocating five maps on every UI frame.
type agentTabIndex struct {
	urgencyByHandle   map[string]state.Urgency
	unreadByHandle    map[string]bool
	unreadBySession   map[string]bool
	providerByHandle  map[string]string
	providerBySession map[string]string
}

func buildAgentTabIndex(roots []*state.AgentItem) *agentTabIndex {
	idx := &agentTabIndex{
		urgencyByHandle:   make(map[string]state.Urgency),
		unreadByHandle:    make(map[string]bool),
		unreadBySession:   make(map[string]bool),
		providerByHandle:  make(map[string]string),
		providerBySession: make(map[string]string),
	}
	var walk func([]*state.AgentItem)
	walk = func(items []*state.AgentItem) {
		for _, a := range items {
			if a.TerminalHandle != "" && a.Urgency > idx.urgencyByHandle[a.TerminalHandle] {
				idx.urgencyByHandle[a.TerminalHandle] = a.Urgency
			}
			if a.Unread {
				if a.TerminalHandle != "" {
					idx.unreadByHandle[a.TerminalHandle] = true
				}
				if a.SessionID != "" {
					idx.unreadBySession[a.SessionID] = true
				}
			}
			// Prefer outer/root agent provider (e.g. omp wrapping pi) by keeping the first match.
			if a.Provider != "" {
				if a.TerminalHandle != "" && idx.providerByHandle[a.TerminalHandle] == "" {
					idx.providerByHandle[a.TerminalHandle] = a.Provider
				}
				if a.SessionID != "" && idx.providerBySession[a.SessionID] == "" {
					idx.providerBySession[a.SessionID] = a.Provider
				}
			}
			walk(a.Children)
		}
	}
	walk(roots)
	return idx
}

func (a *App) agentTabIndex(snap state.Snapshot) *agentTabIndex {
	if snap.Version != 0 && a.cachedAgentIdx != nil && a.cachedAgentIdxVer == snap.Version {
		return a.cachedAgentIdx
	}
	idx := buildAgentTabIndex(snap.Agents)
	if snap.Version != 0 {
		a.cachedAgentIdx = idx
		a.cachedAgentIdxVer = snap.Version
	}
	return idx
}

// agentUrgencyByHandle maps each agent's terminal to its own live status, so a
// tab's spinner follows the agent instead of the status it was opened with.
func agentUrgencyByHandle(roots []*state.AgentItem) map[string]state.Urgency {
	return buildAgentTabIndex(roots).urgencyByHandle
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
	focused := leaf
	// Before the host confirms a split focus change, the outer tab list
	// still lives on the previously selected leaf of that same terminal.
	if len(leaf.Tabs) == 1 && leaf.Tabs[0].Kind == splittree.TabTerminal && leaf.Tabs[0].RemoteTabID != "" {
		parent := leaf.Tabs[0].CopyID()
		for _, pane := range a.Layout.AllPanes() {
			if len(pane.Tabs) < 2 || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
				continue
			}
			tab := pane.Tabs[pane.ActiveTab]
			if tab.Kind == splittree.TabTerminal && tab.RemoteTabID != "" && tab.CopyID() == parent {
				leaf = pane
				break
			}
		}
	}
	c.Key("workspace-tabs:" + leaf.PaneID)
	agentIdx := a.agentTabIndex(snap)
	urgencyByHandle := agentIdx.urgencyByHandle
	unreadByHandle, unreadBySession := agentIdx.unreadByHandle, agentIdx.unreadBySession
	agent, shell := a.tabIconResolvers(snap)
	var trailing func()
	if multiPane || !a.Layout.RightPanelVisible {
		trailing = func() {
			if multiPane {
				uikit.StyleActionIcon(c,
					ui.ButtonBase(c.Key("switch-pane")),
					icons.SplitRight, p, uikit.ActionIconProps{
						BoxSize:   theme.ControlSM,
						GlyphSize: 14,
						Title:     "Switch pane",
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
	header := leaf
	if focused != leaf {
		projected := *leaf
		projected.Tabs = append([]splittree.Tab(nil), leaf.Tabs...)
		projected.Tabs[leaf.ActiveTab] = focused.Tabs[0]
		header = &projected
	}
	tabstrip.Render(c, header, &a.workspaceTabs, tabstrip.Callbacks{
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
		Agent:          agent,
		Shell:          shell,
		ContinueInChat: a.continueInChatOffer(agent),
		NewTab: func() tabstrip.Launcher {
			return a.newTabLauncher(focused, snap.ActiveWorktreeID, zoomed, multiPane)
		},
		Trailing: trailing,
		OnSelect: func(paneID string, idx int) {
			if idx < 0 || idx >= len(leaf.Tabs) {
				return
			}
			// A refresh can replace the rendered leaf between pointer down
			// and click. Resolve the clicked tab by ID, not a stale index.
			if focused != leaf && idx == leaf.ActiveTab {
				a.selectWorkspaceTab(focused.PaneID, focused.Tabs[0].ID)
				return
			}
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
		a.focusPaneLocked(paneID)
		wake := tab.Kind == splittree.TabTerminal && tab.TerminalHandle == "" && tab.RemoteTabID != ""
		if wake {
			a.wakeSessionTabAsync(tab)
		} else {
			a.queueHostTabSelection(tab, "")
		}
		a.Layout.Unlock()
		// A host tab's panes come from the host's layout; reshape them now
		// rather than when the host confirms. That also activates the tabs.
		shown := !wake && tab.RemoteTabID != "" && a.showHostTabLocally(tab)
		a.syncActiveAgentKey()
		if !wake && !shown {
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

func (a *App) focusPaneLocked(paneID string) {
	a.Layout.FocusedPaneID = paneID
	if a.Layout.ZoomedPaneID != "" && a.Layout.ZoomedPaneID != paneID {
		a.Layout.ZoomedPaneID = ""
	}
}

func (a *App) tabIconResolvers(snap state.Snapshot) (agent, shell func(splittree.Tab) string) {
	idx := a.agentTabIndex(snap)
	agent = func(tab splittree.Tab) string {
		switch tab.Kind {
		case splittree.TabTerminal:
			return idx.providerByHandle[tab.TerminalHandle]
		case splittree.TabChat:
			if tab.SessionID != "" {
				// The chat's own stream tells of a switch of agents before
				// the host's tab inventory is read again.
				if sess := a.chatSession(tab.SessionID); sess != nil {
					if agent := sess.Agent(); agent != "" {
						return agent
					}
				}
				return idx.providerBySession[tab.SessionID]
			}
		}
		return ""
	}
	shell = func(tab splittree.Tab) string {
		if tab.Shell != "" {
			return tab.Shell
		}
		if wt, ok := snap.WorktreeByID[tab.WorktreeID]; ok && wt.HostKind == "wsl" {
			return "wsl"
		}
		return ""
	}
	return agent, shell
}

func (a *App) focusWorkspacePane(paneID string) {
	a.Layout.Lock()
	if paneID == a.Layout.FocusedPaneID && (a.Layout.ZoomedPaneID == "" || a.Layout.ZoomedPaneID == paneID) {
		a.Layout.Unlock()
		return
	}
	pane := a.Layout.FindPane(paneID)
	if pane == nil {
		a.Layout.Unlock()
		return
	}
	a.focusPaneLocked(paneID)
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
