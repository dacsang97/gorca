package shell

import (
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// expandTerminalLayout projects an Orca terminal tab's pane tree into the
// workbench, while keeping unrelated tabs on the active terminal pane.
func expandTerminalLayout(paneID string, tabs []splittree.Tab, activeIdx int, items, rows []orcarpc.SessionTabItem, converted map[string]splittree.Tab) *splittree.Node {
	fallback := &splittree.Node{ID: "leaf-" + paneID, PaneID: paneID, Tabs: tabs, ActiveTab: activeIdx}
	if activeIdx < 0 || activeIdx >= len(items) || activeIdx >= len(tabs) {
		return fallback
	}
	active := items[activeIdx]
	layout := active.ParentLayout
	if active.Type != "terminal" || active.ParentTabID == "" || layout == nil || layout.Root == nil || layout.Root.Type != "split" || layout.ActiveLeafID == "" {
		return fallback
	}
	byLeaf := make(map[string]orcarpc.SessionTabItem)
	for _, row := range rows {
		if row.Type == "terminal" && row.ParentTabID == active.ParentTabID && row.LeafID != "" {
			byLeaf[row.LeafID] = row
		}
	}
	if row, ok := byLeaf[layout.ActiveLeafID]; ok {
		active = row
		tabs[activeIdx] = converted[row.ID]
	}
	var kept []splittree.Tab
	keptActive := -1
	for i, tab := range tabs {
		if _, ok := byLeaf[tab.LeafID]; ok && i != activeIdx {
			continue
		}
		if i == activeIdx {
			keptActive = len(kept)
		}
		kept = append(kept, tab)
	}
	if keptActive < 0 {
		return fallback
	}
	foundActive := false
	var build func(*orcarpc.TerminalLayoutNode, string) *splittree.Node
	build = func(n *orcarpc.TerminalLayoutNode, path string) *splittree.Node {
		if n == nil {
			return nil
		}
		if n.Type == "split" {
			first, second := build(n.First, path+"L"), build(n.Second, path+"R")
			if first == nil || second == nil || (n.Direction != "horizontal" && n.Direction != "vertical") {
				return nil
			}
			pct := float32(50)
			if n.Ratio > 0 && n.Ratio < 1 {
				pct = splittree.ClampPercent(float32(n.Ratio * 100))
			}
			axis := splittree.AxisVertical
			if n.Direction == "vertical" {
				axis = splittree.AxisHorizontal
			}
			return &splittree.Node{ID: "terminal-split-" + paneID + path, IsSplit: true, Axis: axis, Percent: pct, First: first, Second: second}
		}
		if n.Type != "leaf" {
			return nil
		}
		row, ok := byLeaf[n.LeafID]
		if !ok {
			return nil
		}
		p := &splittree.Node{ID: "terminal-leaf-" + paneID + "-" + n.LeafID, PaneID: paneID + "-" + n.LeafID}
		if n.LeafID == layout.ActiveLeafID {
			foundActive = true
			p.Tabs, p.ActiveTab = kept, keptActive
		} else {
			p.Tabs = []splittree.Tab{converted[row.ID]}
		}
		return p
	}
	tree := build(layout.Root, "")
	if tree == nil || !foundActive {
		return fallback
	}
	return tree
}

func terminalLayoutFocusedPane(root *splittree.Node, preferred string, rows []orcarpc.SessionTabItem) string {
	layout := splittree.Layout{Root: root}
	if layout.FindPane(preferred) != nil {
		return preferred
	}
	for _, row := range rows {
		if row.ParentLayout != nil && row.ParentLayout.ActiveLeafID != "" && (row.IsActive || row.LeafID == row.ParentLayout.ActiveLeafID) {
			id := preferred + "-" + row.ParentLayout.ActiveLeafID
			if layout.FindPane(id) != nil {
				return id
			}
		}
	}
	panes := layout.AllPanes()
	if len(panes) > 0 {
		return panes[0].PaneID
	}
	return ""
}
