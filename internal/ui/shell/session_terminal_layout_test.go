package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func TestTerminalParentLayoutPreservesFourLeaves(t *testing.T) {
	leaf := func(id string) *orcarpc.TerminalLayoutNode {
		return &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: id}
	}
	split := func(a, b *orcarpc.TerminalLayoutNode) *orcarpc.TerminalLayoutNode {
		return &orcarpc.TerminalLayoutNode{Type: "split", Direction: "horizontal", First: a, Second: b, Ratio: .4}
	}
	parent := &orcarpc.TerminalParentLayout{Root: split(split(leaf("a"), leaf("b")), split(leaf("c"), leaf("d"))), ActiveLeafID: "c"}
	snap := &orcarpc.SessionTabsSnapshot{ActiveTabID: "tab", Tabs: []orcarpc.SessionTabItem{
		{Type: "terminal", ID: "tab::a", ParentTabID: "tab", LeafID: "a", PtyID: "pty-a", ParentLayout: parent},
		{Type: "terminal", ID: "tab::b", ParentTabID: "tab", LeafID: "b", PtyID: "pty-b", ParentLayout: parent},
		{Type: "terminal", ID: "tab::c", ParentTabID: "tab", LeafID: "c", PtyID: "pty-c", ParentLayout: parent},
		{Type: "terminal", ID: "tab::d", ParentTabID: "tab", LeafID: "d", PtyID: "pty-d", ParentLayout: parent},
	}}
	root, focused := buildSplitTreeFromSessionTabs("wt", snap, nil)
	layout := &splittree.Layout{Root: root}
	panes := layout.AllPanes()
	if len(panes) != 4 {
		t.Fatalf("got %d panes, want 4", len(panes))
	}
	seen := make(map[string]bool)
	for _, pane := range panes {
		if len(pane.Tabs) != 1 {
			t.Fatalf("pane %s has %d tabs", pane.PaneID, len(pane.Tabs))
		}
		seen[pane.Tabs[0].TerminalHandle] = true
	}
	for _, id := range []string{"pty-a", "pty-b", "pty-c", "pty-d"} {
		if !seen[id] {
			t.Errorf("missing terminal %s", id)
		}
	}
	pane := layout.FindPane(focused)
	if pane == nil || pane.Tabs[pane.ActiveTab].LeafID != "c" {
		t.Fatalf("wrong focused pane %q", focused)
	}
}

func TestTerminalParentLayoutSplitsRightThenDown(t *testing.T) {
	leaf := func(id string) *orcarpc.TerminalLayoutNode {
		return &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: id}
	}
	parent := &orcarpc.TerminalParentLayout{ActiveLeafID: "bottom", Root: &orcarpc.TerminalLayoutNode{
		Type: "split", Direction: "vertical", First: leaf("left"),
		Second: &orcarpc.TerminalLayoutNode{Type: "split", Direction: "horizontal", First: leaf("right"), Second: leaf("bottom")},
	}}
	snap := &orcarpc.SessionTabsSnapshot{
		ActiveTabID: "tab", ActiveGroupID: "main",
		TabGroups: []orcarpc.SessionTabGroup{{ID: "main", ActiveTabID: "tab", TabOrder: []string{"tab"}}},
	}
	for _, id := range []string{"left", "right", "bottom"} {
		snap.Tabs = append(snap.Tabs, orcarpc.SessionTabItem{
			Type: "terminal", ID: "tab::" + id, ParentTabID: "tab", LeafID: id, PtyID: "pty-" + id, ParentLayout: parent,
		})
	}
	root, focused := buildSplitTreeFromSessionTabs("wt", snap, nil)
	if root == nil || !root.IsSplit || root.Axis != splittree.AxisHorizontal || root.Second == nil || !root.Second.IsSplit || root.Second.Axis != splittree.AxisVertical {
		t.Fatalf("expected a right split with its own downward split: %+v", root)
	}
	layout := &splittree.Layout{Root: root}
	if pane := layout.FindPane(focused); pane == nil || pane.Tabs[pane.ActiveTab].TerminalHandle != "pty-bottom" {
		t.Fatalf("expected focus on the newly split leaf, got %q", focused)
	}
}
