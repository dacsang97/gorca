package shell

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) closeRemoteTabsAsync(removed ...splittree.Tab) {
	a.closeRemoteTabs(nil, removed)
}

func (a *App) closeRemoteTabs(done chan struct{}, removed []splittree.Tab) {
	cl := a.Client()
	if cl == nil {
		if done != nil {
			close(done)
		}
		return
	}
	activeWorktreeID := a.Store.Snapshot().ActiveWorktreeID
	go func() {
		if done != nil {
			defer close(done)
		}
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
	focus := firstNonEmptyString(a.Layout.ZoomedPaneID, a.Layout.FocusedPaneID)
	focusedIndex := -1
	for _, pane := range panes {
		if tab, ok := a.Layout.CloseTab(pane.PaneID, pane.ActiveTab); ok {
			if pane.PaneID == focus {
				focusedIndex = len(removed)
			}
			removed = append(removed, tab)
		}
	}
	a.Layout.Unlock()
	if len(removed) == 0 {
		return
	}
	// The first undo of a shared header restores the pane the user was viewing.
	if focusedIndex >= 0 && focusedIndex < len(removed)-1 {
		focused := removed[focusedIndex]
		copy(removed[focusedIndex:], removed[focusedIndex+1:])
		removed[len(removed)-1] = focused
	}
	a.finishTabClose(removed...)
}

func (a *App) closePaneTab(paneID string, index int) {
	a.Layout.Lock()
	removed, ok := a.Layout.CloseTab(paneID, index)
	a.Layout.Unlock()
	if ok {
		a.finishTabClose(removed)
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
	tab := closedAgentTab(*ag)
	go a.changeMachineCatalog(machineID, "Could not close agent", func(ctx context.Context, c *orcarpc.Client) error {
		var err error
		switch {
		case wtID == "" && handle != "":
			err = c.TerminalClose(ctx, handle)
		case handle != "":
			err = c.SessionTabsClosePane(ctx, wtID, "", "", handle)
		default:
			err = c.SessionTabsClosePane(ctx, wtID, chatTabID, "", "")
		}
		if err == nil {
			a.rememberClosedTab(tab)
		}
		return err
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
	a.finishTabClose(removed)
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

// agentTabIndex holds the agent lookups of the tabs, made in a single walk of
// the tree for each snapshot.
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

// tabHeader is the pane whose tabs the window's header lists.
type tabHeader struct {
	// leaf is a copy of the pane, with the focused split of its terminal in the active tab's place.
	leaf splittree.Node
	// focusedID is the pane in use, which may be another split of the active tab.
	focusedID, focusedTabID string
}

func (a *App) tabHeader() (tabHeader, bool) {
	a.rev.Track()
	a.Layout.Rev.Track()
	a.Layout.Lock()
	defer a.Layout.Unlock()
	leaf := a.Layout.FindPane(a.Layout.FocusedPaneID)
	if a.Layout.ZoomedPaneID != "" {
		leaf = a.Layout.FindPane(a.Layout.ZoomedPaneID)
	}
	if leaf == nil {
		return tabHeader{}, false
	}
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
	h := tabHeader{leaf: *leaf, focusedID: focused.PaneID}
	h.leaf.Tabs = slices.Clone(leaf.Tabs)
	if focused != leaf {
		h.focusedTabID = focused.Tabs[0].ID
		h.leaf.Tabs[leaf.ActiveTab] = focused.Tabs[0]
	}
	return h, true
}

func (a *App) renderWorkspaceTabs(p theme.Palette) {
	header := func() tabHeader { h, _ := a.tabHeader(); return h }
	shown := func() string { return header().leaf.PaneID }
	zoomed := func() bool { h := header(); return h.focusedID != "" && a.Layout.ZoomedPaneID == h.focusedID }
	multiPane := func() bool { return a.Layout.Root.IsSplit && !zoomed() }
	index := func(read func(*agentTabIndex) bool) bool { return read(a.agentTabIndex(a.snapshot())) }
	ui.Show(func() bool { return shown() != "" }, func() {
		tabstrip.Render(func() splittree.Node { return header().leaf }, a.workspaceTabs, tabstrip.Callbacks{
			Palette: p,
			Zoomed:  zoomed,
			Urgency: func(tab splittree.Tab) state.Urgency {
				if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
					if u, ok := a.agentTabIndex(a.snapshot()).urgencyByHandle[tab.TerminalHandle]; ok {
						return u
					}
					return state.UrgencyIdle // No agent reports for this terminal now.
				}
				return tab.Urgency
			},
			Unread: func(tab splittree.Tab) bool {
				return index(func(idx *agentTabIndex) bool {
					if tab.Kind == splittree.TabTerminal && tab.TerminalHandle != "" {
						return idx.unreadByHandle[tab.TerminalHandle]
					}
					return tab.Kind == splittree.TabChat && tab.SessionID != "" && idx.unreadBySession[tab.SessionID]
				})
			},
			Agent:          a.agentOfTab,
			Shell:          a.shellOfTab,
			ContinueInChat: a.continueInChatOffer(a.agentOfTab),
			NewTab: func() tabstrip.Launcher {
				h, isZoomed, several := header(), zoomed(), multiPane()
				a.Layout.Lock()
				pane := a.Layout.FindPane(h.focusedID)
				a.Layout.Unlock()
				if pane == nil {
					return tabstrip.Launcher{}
				}
				return a.newTabLauncher(pane, a.snapshot().ActiveWorktreeID, isZoomed, several)
			},
			Trailing: func() {
				a.renderTerminalSizingIndicator(p)
				ui.Show(multiPane, func() { a.renderPaneSwitcher(p) })
				ui.Show(func() bool { a.rev.Track(); return !a.Layout.RightPanelVisible }, func() { a.renderRightSidebarToggle(p) })
			},
			OnSelect: func(paneID string, idx int) {
				h := header()
				if idx < 0 || idx >= len(h.leaf.Tabs) {
					return
				}
				if h.focusedTabID != "" && idx == h.leaf.ActiveTab {
					a.selectWorkspaceTab(h.focusedID, h.focusedTabID)
					return
				}
				a.selectWorkspaceTab(paneID, h.leaf.Tabs[idx].ID)
			},
			OnClose: func(paneID string, idx int) {
				a.Layout.Lock()
				pane := a.Layout.FindPane(paneID)
				ok := pane != nil && idx >= 0 && idx < len(pane.Tabs)
				active := ok && idx == pane.ActiveTab
				a.Layout.Unlock()
				if active {
					a.closeActiveTab()
				} else if ok {
					a.closePaneTab(paneID, idx)
				}
			},
			OnReorder: func(paneID string, from, to int) {
				a.Layout.MoveTab(paneID, from, paneID, to)
				a.layoutChanged()
				a.publishCurrentSessionLayoutAsync()
			},
		})
	})
}

// renderTerminalSizingIndicator shows which other client the daemon reports as
// controlling the active terminal's viewport, with the reclaim action beside
// it. A held phone fit whose client disconnected is not ownership and shows
// nothing here.
func (a *App) renderTerminalSizingIndicator(p theme.Palette) {
	state := func() (string, TerminalSizingOwner) {
		a.rev.Track()
		h, ok := a.tabHeader()
		if !ok || h.leaf.ActiveTab < 0 || h.leaf.ActiveTab >= len(h.leaf.Tabs) || a.TermManager == nil || a.TermManager.SizingOwner == nil {
			return "", TerminalSizingNone
		}
		tab := h.leaf.Tabs[h.leaf.ActiveTab]
		if tab.Kind != splittree.TabTerminal || tab.TerminalHandle == "" {
			return "", TerminalSizingNone
		}
		return tab.TerminalHandle, a.TermManager.SizingOwner(tab.TerminalHandle)
	}
	ui.Show(func() bool {
		_, owner := state()
		return owner != TerminalSizingNone
	}, func() {
		handle, owner := state()
		label, action, icon := "Sized by phone", "Take back", icons.Smartphone
		if owner == TerminalSizingOtherWindow {
			label, action, icon = "Sized by another window", "Fit this window", icons.Desktop
		}
		ui.Row().Style(s.Height(theme.TabH), s.Padding(0, 4, 0, 8), s.Gap(6), s.Radius(theme.RadiusPill), s.Align(s.Center), s.Background(p.FillTertiary)).Children(func() {
			ui.Icon(icon).Style(s.Width(13), s.Height(13), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(label).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(p.TextPrimary), s.SingleLine(true))
			uikit.Button(action, p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(func() {
				if a.TermManager != nil && a.TermManager.RestoreFit != nil {
					a.TermManager.RestoreFit(handle)
				}
			})
		})
	})
}

func (a *App) renderPaneSwitcher(p theme.Palette) {
	uikit.StyleActionIcon(ui.ButtonBase().Key("switch-pane"), icons.SplitRight, p, uikit.ActionIconProps{
		BoxSize:   theme.ControlSM,
		GlyphSize: 14,
		Title:     "Switch pane",
	}).PopoverMenuButton(func(m *ui.Menu) {
		for i, pane := range a.Layout.AllPanes() {
			id := pane.PaneID
			item := m.Item(fmt.Sprintf("Pane %d", i+1)).ID(id).OnClick(func() { a.focusWorkspacePane(id) })
			if id == a.Layout.FocusedPaneID {
				item.Disabled(true)
			}
		}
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
		a.layoutChanged()
		return
	}
	a.Layout.Unlock()
}

// focusSidebarSearch opens the sidebar if it is folded and puts the cursor
// in its search field.
func (a *App) focusSidebarSearch() {
	a.setSidebarCollapsed(false)
	a.Sidebar.FocusFilter()
}

func (a *App) focusPaneLocked(paneID string) {
	a.Layout.FocusedPaneID = paneID
	if a.Layout.ZoomedPaneID != "" && a.Layout.ZoomedPaneID != paneID {
		a.Layout.ZoomedPaneID = ""
	}
}

// agentOfTab is the coding agent running in a tab, "" for none.
func (a *App) agentOfTab(tab splittree.Tab) string {
	idx := a.agentTabIndex(a.snapshot())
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

// shellOfTab is the shell of a terminal tab, where it is known.
func (a *App) shellOfTab(tab splittree.Tab) string {
	if tab.Shell != "" {
		return tab.Shell
	}
	if wt, ok := a.snapshot().WorktreeByID[tab.WorktreeID]; ok && wt.HostKind == "wsl" {
		return "wsl"
	}
	return ""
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
		a.updateCachedHostLeafFocusLocked(tab)
		if tab.Kind != splittree.TabTerminal || tab.TerminalHandle != "" {
			a.queueHostTabSelection(tab, "")
		}
	}
	a.Layout.Unlock()
	a.syncActiveAgentKey()
}
