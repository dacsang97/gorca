package shell

import (
	"context"
	"reflect"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// localSessionLayout maps persisted pane tabs to authoritative runtime rows. Never
// publish a partial tree: doing so would silently move or hide an unresolved tab.
func (a *App) localSessionLayout(wtID string, snap *orcarpc.SessionTabsSnapshot, terms []orcarpc.TerminalInfo) ([]orcarpc.SessionTabGroup, *orcarpc.TabGroupLayoutNode, string, string) {
	a.Layout.Lock()
	defer a.Layout.Unlock()
	var root *splittree.Node
	var focused string
	if workspace.WorktreeIDsEqual(a.Layout.ActiveWorkspaceID, wtID) {
		root, focused = a.Layout.Root, a.Layout.FocusedPaneID
	} else {
		for id, ws := range a.Layout.Workspaces {
			if ws != nil && workspace.WorktreeIDsEqual(id, wtID) {
				root, focused = ws.Root, ws.FocusedPaneID
				break
			}
		}
	}
	if root == nil || !root.IsSplit {
		return nil, nil, "", ""
	}
	byID := make(map[string]orcarpc.SessionTabItem, len(snap.Tabs))
	byHandle := make(map[string]string, len(terms))
	for _, row := range snap.Tabs {
		byID[row.ID] = row
		if row.Terminal != "" {
			byHandle[row.Terminal] = row.ID
		}
		if row.PtyID != "" {
			byHandle[row.PtyID] = row.ID
		}
	}
	for _, term := range terms {
		for _, row := range snap.Tabs {
			if row.Type == "terminal" && ((term.LeafID != "" && row.LeafID == term.LeafID) || (term.PtyID != "" && row.PtyID == term.PtyID) || (term.TabID != "" && (row.ID == term.TabID || row.ParentTabID == term.TabID))) {
				byHandle[term.Handle] = row.ID
				break
			}
		}
	}
	var groups []orcarpc.SessionTabGroup
	used := make(map[string]bool, len(snap.Tabs))
	activeGroup, activeTab := "", ""
	var build func(*splittree.Node) *orcarpc.TabGroupLayoutNode
	build = func(n *splittree.Node) *orcarpc.TabGroupLayoutNode {
		if n == nil {
			return nil
		}
		if n.IsSplit {
			first, second := build(n.First), build(n.Second)
			if first == nil || second == nil {
				return nil
			}
			return &orcarpc.TabGroupLayoutNode{Type: "split", Direction: string(n.Axis), Ratio: float64(splittree.ClampPercent(n.Percent)) / 100, First: first, Second: second}
		}
		if n.PaneID == "" || len(n.Tabs) == 0 {
			return nil
		}
		groupID := strings.TrimPrefix(n.PaneID, "pane-")
		if groupID == "" {
			groupID = n.PaneID
		}
		g := orcarpc.SessionTabGroup{ID: groupID}
		for i, tab := range n.Tabs {
			id := tab.RemoteTabID
			if _, ok := byID[id]; !ok {
				id = byHandle[tab.TerminalHandle]
			}
			if id == "" || used[id] {
				return nil
			}
			used[id] = true
			g.TabOrder = append(g.TabOrder, id)
			if i == n.ActiveTab {
				g.ActiveTabID = id
			}
		}
		if g.ActiveTabID == "" {
			g.ActiveTabID = g.TabOrder[0]
		}
		if n.PaneID == focused {
			activeGroup, activeTab = g.ID, g.ActiveTabID
		}
		groups = append(groups, g)
		return &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: g.ID}
	}
	layout := build(root)
	if layout == nil || len(groups) < 2 {
		return nil, nil, "", ""
	}
	if activeGroup == "" {
		activeGroup, activeTab = groups[0].ID, groups[0].ActiveTabID
	}
	// Keep runtime-only tabs accessible rather than removing them from the graph.
	for i := range groups {
		if groups[i].ID == activeGroup {
			for _, row := range snap.Tabs {
				if !used[row.ID] {
					groups[i].TabOrder = append(groups[i].TabOrder, row.ID)
				}
			}
			break
		}
	}
	return groups, layout, activeGroup, activeTab
}

func (a *App) publishLocalSessionLayout(ctx context.Context, cl *orcarpc.Client, wtID string, snap *orcarpc.SessionTabsSnapshot, terms []orcarpc.TerminalInfo) bool {
	if cl == nil || cl.Local == nil || snap == nil || snap.Removed {
		return false
	}
	for _, row := range snap.Tabs {
		if row.ParentLayout != nil && row.ParentLayout.Root != nil && row.ParentLayout.Root.Type == "split" {
			return false
		}
	}
	groups, layout, activeGroup, activeTab := a.localSessionLayout(wtID, snap, terms)
	if layout == nil {
		return false
	}
	if reflect.DeepEqual(groups, snap.TabGroups) && reflect.DeepEqual(layout, snap.TabGroupLayout) && activeGroup == snap.ActiveGroupID && activeTab == snap.ActiveTabID {
		return true
	}
	return cl.SessionTabsPublishLayout(ctx, wtID, groups, layout, activeGroup, activeTab) == nil
}

func (a *App) publishCurrentSessionLayoutAsync() {
	cl := a.Client()
	if cl == nil || cl.Local == nil {
		return
	}
	wtID := a.Layout.ActiveWorkspaceID
	if wtID == "" {
		return
	}
	go func() {
		ctx := context.Background()
		snap, err := cl.SessionTabsList(ctx, wtID)
		if err != nil {
			return
		}
		terms, _ := cl.TerminalList(ctx, wtID)
		a.publishLocalSessionLayout(ctx, cl, wtID, snap, terms)
	}()
}
