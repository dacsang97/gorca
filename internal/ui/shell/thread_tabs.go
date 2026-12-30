package shell

import (
	"cmp"
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// Only the installed machine owns the live split tree. Never use its tabs for
// another machine, even if the two machines share a checkout path.
func (a *App) threadTabs(machineID, workspaceID string) []sidebar.ThreadTab {
	a.rev.Track()
	a.Sidebar.Rev.Track()
	if workspaceID == "" || a.Sidebar.LegacySidebar || machineID != a.currentActiveMachineID() {
		return nil
	}
	layout := a.Layout
	layout.Rev.Track()
	layout.Lock()
	defer layout.Unlock()
	active := workspace.WorktreeIDsEqual(layout.ActiveWorkspaceID, workspaceID)
	root, focus := layout.Root, cmp.Or(layout.ZoomedPaneID, layout.FocusedPaneID)
	if !active {
		ws := layout.Workspaces[workspaceID]
		if ws == nil {
			ws = layout.Workspaces[a.sessionTabsStoreKeyLocked(workspaceID)]
		}
		if ws == nil {
			return nil
		}
		root, focus = ws.Root, cmp.Or(ws.ZoomedPaneID, ws.FocusedPaneID)
	}
	var rows []sidebar.ThreadTab
	var parents map[string]int
	tree := splittree.Layout{Root: root}
	// A split that contains an agent is not a plain terminal. Its close
	// button would otherwise also close the agent on the other side.
	var agentParents map[string]bool
	if a.Sidebar.ShowPlainTerminals && root != nil && root.IsSplit {
		tree.ForEachPane(func(pane *splittree.Node) {
			for _, tab := range pane.Tabs {
				if tab.Kind == splittree.TabTerminal && tab.RemoteTabID != "" && (tab.Agent != "" || a.agentOfTab(tab) != "") {
					if agentParents == nil {
						agentParents = make(map[string]bool)
					}
					agentParents[tab.CopyID()] = true
				}
			}
		})
	}
	tree.ForEachPane(func(pane *splittree.Node) {
		for index, tab := range pane.Tabs {
			if tab.ID == "" || tab.SavedOnly || tab.WorktreeID != "" && !workspace.WorktreeIDsEqual(tab.WorktreeID, workspaceID) {
				continue
			}
			front := pane.PaneID == focus && pane.ActiveTab == index
			var fallback string
			switch tab.Kind {
			case splittree.TabTerminal:
				// Agents already have a thread row with their own actions.
				if !a.Sidebar.ShowPlainTerminals || tab.Agent != "" || agentParents[tab.CopyID()] || a.agentOfTab(tab) != "" {
					continue
				}
				fallback = "Terminal"
			case splittree.TabBrowser:
				fallback = cmp.Or(tab.URL, "Browser")
			case splittree.TabEditor, splittree.TabDiff:
				fallback = "Editor"
				if tab.FilePath != "" {
					fallback = filepath.Base(tab.FilePath)
				}
			default:
				continue
			}
			row := sidebar.ThreadTab{
				MachineID: machineID, WorkspaceID: workspaceID, PaneID: pane.PaneID, TabID: tab.ID,
				Kind: tab.Kind, Title: cmp.Or(strings.TrimSpace(tab.CustomTitle), tab.DisplayTitle(), fallback),
				FilePath: tab.FilePath, Shell: tab.Shell, Active: active && front, Dirty: tab.Dirty,
			}
			if tab.Kind == splittree.TabTerminal && tab.RemoteTabID != "" {
				if parents == nil {
					parents = make(map[string]int)
				}
				if pos, ok := parents[tab.CopyID()]; ok {
					if front {
						rows[pos] = row
					}
					continue
				}
				parents[tab.CopyID()] = len(rows)
			}
			rows = append(rows, row)
		}
	})
	return rows
}

func threadTabTarget(row sidebar.ThreadTab) resourceTabTarget {
	return resourceTabTarget{kind: row.Kind, paneID: row.PaneID, tabID: row.TabID}
}

func (a *App) openThreadTab(row sidebar.ThreadTab) {
	if row.MachineID != a.currentActiveMachineID() || row.WorkspaceID == "" || row.TabID == "" {
		return
	}
	a.cancelMachineSwitch()
	a.focusResourceTab(row.WorkspaceID, threadTabTarget(row), false)
}

func (a *App) closeThreadTab(row sidebar.ThreadTab) {
	if row.MachineID != a.currentActiveMachineID() || row.WorkspaceID == "" || row.TabID == "" {
		return
	}
	layout := a.Layout
	layout.Lock()
	pane, index, tab := a.findResourceTabLocked(row.WorkspaceID, threadTabTarget(row))
	if pane == nil {
		layout.Unlock()
		return
	}
	// Apply the native pane-collapse rules to an inactive tree without
	// switching the workspace, moving focus or attaching its terminals.
	tree := layout
	var inactive *splittree.WorkspaceLayout
	if !workspace.WorktreeIDsEqual(layout.ActiveWorkspaceID, row.WorkspaceID) {
		inactive = layout.Workspaces[a.sessionTabsStoreKeyLocked(row.WorkspaceID)]
		tree = &splittree.Layout{Root: inactive.Root, FocusedPaneID: inactive.FocusedPaneID, ZoomedPaneID: inactive.ZoomedPaneID}
	}
	var removed []splittree.Tab
	closeAt := func(paneID string, i int) {
		if closed, ok := tree.CloseTab(paneID, i); ok {
			if closed.WorktreeID == "" {
				closed.WorktreeID = row.WorkspaceID
			}
			removed = append(removed, closed)
		}
	}
	if tab.Kind == splittree.TabTerminal && tab.RemoteTabID != "" && tree.Root.IsSplit {
		for _, leaf := range tree.AllPanes() {
			for i := len(leaf.Tabs) - 1; i >= 0; i-- {
				other := leaf.Tabs[i]
				if other.Kind == tab.Kind && other.RemoteTabID != "" && other.CopyID() == tab.CopyID() {
					closeAt(leaf.PaneID, i)
				}
			}
		}
	} else {
		closeAt(pane.PaneID, index)
	}
	if inactive != nil {
		inactive.Root, inactive.FocusedPaneID, inactive.ZoomedPaneID = tree.Root, tree.FocusedPaneID, tree.ZoomedPaneID
	}
	layout.Unlock()
	a.finishTabClose(removed...)
}
