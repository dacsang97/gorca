package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui"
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

func TestTerminalParentProjectionDoesNotDuplicateActiveLeafTab(t *testing.T) {
	parent := &orcarpc.TerminalParentLayout{
		Root:         &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "a"},
		ActiveLeafID: "a",
	}
	snap := &orcarpc.SessionTabsSnapshot{
		ActiveTabID:   "tab",
		ActiveGroupID: "main",
		TabGroups: []orcarpc.SessionTabGroup{{
			ID: "main", ActiveTabID: "tab", TabOrder: []string{"tab", "tab::a"},
		}},
		Tabs: []orcarpc.SessionTabItem{{
			Type: "terminal", ID: "tab::a", ParentTabID: "tab", LeafID: "a", PtyID: "pty-a", ParentLayout: parent,
		}},
	}
	root, _ := buildSplitTreeFromSessionTabs("wt", snap, nil)
	if root == nil {
		t.Fatal("missing projected terminal pane")
	}
	if len(root.Tabs) != 1 {
		t.Fatalf("projected parent/child rows into %d tabs, want 1", len(root.Tabs))
	}
	if root.Tabs[0].ID != "orca-tab::a" || root.Tabs[0].TerminalHandle != "pty-a" {
		t.Fatalf("wrong projected tab: %+v", root.Tabs[0])
	}
}

func TestTerminalProjectionDeduplicatesUnorderedRows(t *testing.T) {
	a := orcarpc.SessionTabItem{Type: "terminal", ID: "term-a", Terminal: "pty-a"}
	b := orcarpc.SessionTabItem{Type: "terminal", ID: "term-b", Terminal: "pty-b"}
	snap := &orcarpc.SessionTabsSnapshot{ActiveTabID: b.ID, Tabs: []orcarpc.SessionTabItem{a, a, b}}

	root, _ := buildSplitTreeFromSessionTabs("wt", snap, nil)
	if root == nil || len(root.Tabs) != 2 {
		t.Fatalf("duplicate terminal row did not collapse: %+v", root)
	}
	if root.Tabs[0].ID != "orca-term-a" || root.ActiveTab != 1 || root.Tabs[1].ID != "orca-term-b" {
		t.Fatalf("deduplication changed tab order or focus: %+v", root)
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

func TestSplitTerminalHeaderKeepsOneEntryPerTab(t *testing.T) {
	parent := &orcarpc.TerminalParentLayout{ActiveLeafID: "right", Root: &orcarpc.TerminalLayoutNode{
		Type: "split", Direction: "vertical",
		First:  &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "left"},
		Second: &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "right"},
	}}
	snap := &orcarpc.SessionTabsSnapshot{
		ActiveTabID: "editor", ActiveGroupID: "main",
		TabGroups: []orcarpc.SessionTabGroup{{ID: "main", ActiveTabID: "editor", TabOrder: []string{"terminal", "editor"}}},
		Tabs: []orcarpc.SessionTabItem{
			{ID: "terminal", Type: "terminal", Title: "Left shell", ParentTabID: "terminal", LeafID: "left", PtyID: "pty-left", ParentLayout: parent},
			{ID: "terminal::right", Type: "terminal", Title: "Right shell", ParentTabID: "terminal", LeafID: "right", PtyID: "pty-right", ParentLayout: parent},
			{ID: "editor", Type: "file", Title: "notes.go", RelativePath: "notes.go", Mode: "edit"},
		},
	}
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.Root, app.Layout.FocusedPaneID = buildSplitTreeFromSessionTabs("wt", snap, nil)
	tester := ui.NewTester(app.View, 1000, 620)
	assertHeader := func(title, hidden string) {
		t.Helper()
		tester.Frame()
		if tester.HasText(hidden) || !tester.HasText(title) || !tester.HasText("notes.go") {
			t.Fatal("header must show one terminal tab alongside the editor")
		}
	}
	assertHeader("Right shell", "Left shell")
	snap.ActiveTabID = "terminal::right"
	snap.TabGroups[0].ActiveTabID = "terminal"
	app.Layout.Root, app.Layout.FocusedPaneID = buildSplitTreeFromSessionTabs("wt", snap, nil)
	assertHeader("Right shell", "Left shell")
	app.focusWorkspacePane(app.Layout.Root.First.PaneID)
	assertHeader("Left shell", "Right shell")
}
