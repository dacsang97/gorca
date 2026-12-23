package shell

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestHostSplitLeafNavigationMovesKeyboardFocus(t *testing.T) {
	snapshot := func(version int, activeLeaf string) *orcarpc.SessionTabsSnapshot {
		parent := &orcarpc.TerminalParentLayout{ActiveLeafID: activeLeaf, Root: &orcarpc.TerminalLayoutNode{
			Type: "split", Direction: "horizontal",
			First:  &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "left"},
			Second: &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "right"},
		}}
		return &orcarpc.SessionTabsSnapshot{
			PublicationEpoch: "host", SnapshotVersion: version, ActiveTabID: "tab",
			Tabs: []orcarpc.SessionTabItem{
				{Type: "terminal", ID: "tab", ParentTabID: "tab", LeafID: "left", PtyID: "pty-left", ParentLayout: parent},
				{Type: "terminal", ID: "tab::right", ParentTabID: "tab", LeafID: "right", PtyID: "pty-right", ParentLayout: parent},
			},
		}
	}
	focusedLeaf := func(app *App) string {
		t.Helper()
		pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
		if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
			t.Fatalf("missing focused terminal pane %q", app.Layout.FocusedPaneID)
		}
		return pane.Tabs[pane.ActiveTab].LeafID
	}

	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt")
	app.applySessionTabsSnapshot("wt", snapshot(1, "right"), nil)
	if got := focusedLeaf(app); got != "right" {
		t.Fatalf("initial host focus leaf = %q, want right", got)
	}
	app.Layout.ToggleZoom(app.Layout.FocusedPaneID)
	app.applySessionTabsSnapshot("wt", snapshot(2, "left"), nil)
	if got := focusedLeaf(app); got != "left" {
		t.Fatalf("host leaf navigation did not move keyboard focus: leaf=%q pane=%q", got, app.Layout.FocusedPaneID)
	}
	if app.Layout.ZoomedPaneID != "" {
		t.Fatalf("host leaf navigation left the old leaf zoomed: %q", app.Layout.ZoomedPaneID)
	}
}

func TestSettledLocalSelectionReleasesToRepeatedHostLeaf(t *testing.T) {
	snapshot := func(version int, activeLeaf string) *orcarpc.SessionTabsSnapshot {
		parent := &orcarpc.TerminalParentLayout{ActiveLeafID: activeLeaf, Root: &orcarpc.TerminalLayoutNode{
			Type: "split", Direction: "horizontal",
			First: &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "left"},
			Second: &orcarpc.TerminalLayoutNode{
				Type: "split", Direction: "vertical",
				First:  &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "right"},
				Second: &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "third"},
			},
		}}
		row := func(id, leaf, pty string) orcarpc.SessionTabItem {
			return orcarpc.SessionTabItem{Type: "terminal", ID: id, ParentTabID: "tab", LeafID: leaf, PtyID: pty, ParentLayout: parent}
		}
		return &orcarpc.SessionTabsSnapshot{
			PublicationEpoch: "host", SnapshotVersion: version, ActiveTabID: "tab",
			Tabs: []orcarpc.SessionTabItem{
				row("tab", "left", "pty-left"),
				row("tab::right", "right", "pty-right"),
				row("tab::third", "third", "pty-third"),
			},
		}
	}
	focusedLeaf := func(app *App) string {
		t.Helper()
		pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
		if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
			t.Fatalf("missing focused terminal pane %q", app.Layout.FocusedPaneID)
		}
		return pane.Tabs[pane.ActiveTab].LeafID
	}

	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt")
	baseline := snapshot(1, "right")
	app.applySessionTabsSnapshot("wt", baseline, nil)
	baselineRevision := tabSnapshotRevision{epoch: "host", version: 1, hostTab: snapshotHostFocus(baseline)}
	app.tabSelection = &hostTabSelection{
		tab:         splittree.Tab{Kind: splittree.TabTerminal, WorktreeID: "wt", TerminalHandle: "pty-left"},
		started:     true,
		baseline:    baselineRevision,
		settleUntil: time.Now().Add(time.Second),
	}

	// While the click is settling, the host independently chooses another leaf;
	// the local projection still wins temporarily. Once the settle deadline
	// passes, a repeated copy of that same host snapshot must release to it.
	app.applySessionTabsSnapshot("wt", snapshot(2, "third"), nil)
	if got := focusedLeaf(app); got != "left" {
		t.Fatalf("settling local selection did not hold its leaf: %q", got)
	}
	app.tabSelection.settleUntil = time.Now().Add(-time.Millisecond)
	app.applySessionTabsSnapshot("wt", snapshot(2, "third"), nil)
	if got := focusedLeaf(app); got != "third" {
		t.Fatalf("settled selection did not release to repeated host focus: leaf=%q pane=%q", got, app.Layout.FocusedPaneID)
	}
}

// Switching between a two-pane terminal tab and a one-pane tab must reshape the
// panes in the click's frame and keep the hidden leaf's terminal attached.
func TestSplitAndSingleTabSwitchKeepsTerminalsAndReshapesAtOnce(t *testing.T) {
	parent := &orcarpc.TerminalParentLayout{ActiveLeafID: "left", Root: &orcarpc.TerminalLayoutNode{
		Type: "split", Direction: "horizontal",
		First:  &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "left"},
		Second: &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "right"},
	}}
	snapshot := func(version int, active string) *orcarpc.SessionTabsSnapshot {
		return &orcarpc.SessionTabsSnapshot{
			PublicationEpoch: "host", SnapshotVersion: version, ActiveTabID: active, ActiveGroupID: "main",
			TabGroups: []orcarpc.SessionTabGroup{{ID: "main", ActiveTabID: active, TabOrder: []string{"split", "single"}}},
			Tabs: []orcarpc.SessionTabItem{
				{Type: "terminal", ID: "split", Title: "Left", Status: "ready", Terminal: "h-left", ParentTabID: "split", LeafID: "left", ParentLayout: parent},
				{Type: "terminal", ID: "split::right", Title: "Right", Status: "ready", Terminal: "h-right", ParentTabID: "split", LeafID: "right", ParentLayout: parent},
				{Type: "terminal", ID: "single", Title: "Single", Status: "ready", Terminal: "h-single"},
			},
		}
	}
	app := NewApp(state.NewStore(nil), nil, "")
	var detached []string
	app.SetTerminalAdapter(TerminalAdapter{Detach: func(handle string) { detached = append(detached, handle) }})
	app.Layout.SwitchWorkspace("wt")
	app.applySessionTabsSnapshot("wt", snapshot(1, "split"), nil)
	if !app.Layout.Root.IsSplit {
		t.Fatal("active split tab did not show both panes")
	}
	app.applySessionTabsSnapshot("wt", snapshot(2, "single"), nil)
	if app.Layout.Root.IsSplit || len(detached) != 0 {
		t.Fatalf("switching to the single tab: split=%v detached=%v", app.Layout.Root.IsSplit, detached)
	}

	click := func(handle string) {
		t.Helper()
		pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
		for _, tab := range pane.Tabs {
			if tab.TerminalHandle == handle {
				app.selectWorkspaceTab(pane.PaneID, tab.ID)
				return
			}
		}
		t.Fatalf("no tab for %s in focused pane %+v", handle, pane.Tabs)
	}
	click("h-left")
	if !app.Layout.Root.IsSplit {
		t.Fatal("clicking the split tab waited for the host to show its panes")
	}
	if handle, _ := app.activeTabIdentity(); handle != "h-left" {
		t.Fatalf("focused terminal after clicking the split tab = %q", handle)
	}
	click("h-single")
	if app.Layout.Root.IsSplit {
		t.Fatal("clicking the single tab left it inside the split's pane")
	}
	if handle, _ := app.activeTabIdentity(); handle != "h-single" || len(detached) != 0 {
		t.Fatalf("after clicking the single tab: focused=%q detached=%v", handle, detached)
	}
}

func TestPaneReorderSurvivesTerminalSnapshot(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt")
	left := &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "left"}
	right := &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "right"}
	parent := &orcarpc.TerminalParentLayout{
		Root: &orcarpc.TerminalLayoutNode{
			Type: "split", Direction: "vertical", First: left, Second: right,
		},
		ActiveLeafID: "left",
	}
	snap := &orcarpc.SessionTabsSnapshot{
		ActiveTabID: "term", Tabs: []orcarpc.SessionTabItem{
			{Type: "terminal", ID: "term", ParentTabID: "term", LeafID: "left", PtyID: "pty-l", ParentLayout: parent, IsActive: true, Title: "Build"},
			{Type: "terminal", ID: "term::right", ParentTabID: "term", LeafID: "right", PtyID: "pty-r", ParentLayout: parent, Title: "Logs"},
		},
	}
	app.applySessionTabsSnapshot("wt", snap, nil)
	tt := newAppTester(app, func() { app.renderWorkbench(theme.Dark) }, 800, 500)
	tt.MoveTo(ui.Point{X: 80, Y: 14})
	grip, ok := tt.Find("Move pane")
	if !ok {
		t.Fatal("missing grip on a split terminal")
	}
	tt.Press(ui.Point{X: grip.X + grip.W/2, Y: grip.Y + grip.H/2}, 0)
	tt.MoveTo(ui.Point{X: 600, Y: 480})
	tt.Release(ui.Point{X: 600, Y: 480})

	path := t.TempDir() + "/layout.json"
	if err := app.Layout.SaveAtomic(path); err != nil {
		t.Fatal(err)
	}
	reloaded, err := splittree.LoadLayout(path)
	if err != nil {
		t.Fatal(err)
	}
	app.Layout = reloaded
	snap.Tabs[0].Title = "Build finished"
	app.applySessionTabsSnapshot("wt", snap, nil)
	root := app.Layout.Root
	if !root.IsSplit || root.Axis != splittree.AxisVertical ||
		root.First.Tabs[0].TerminalHandle != "pty-r" || root.Second.Tabs[0].TerminalHandle != "pty-l" ||
		root.Second.Tabs[0].Title != "Build finished" {
		t.Fatalf("refresh must keep the local arrangement and hydrate current terminal data: %+v", root)
	}

	parent.Root = &orcarpc.TerminalLayoutNode{Type: "split", Direction: "vertical", First: right, Second: left}
	app.applySessionTabsSnapshot("wt", snap, nil)
	if root := app.Layout.Root; root.Axis != splittree.AxisHorizontal || root.First.Tabs[0].TerminalHandle != "pty-r" {
		t.Fatalf("host topology change must supersede the local arrangement: %+v", root)
	}
	parent.Root = left
	snap.Tabs = snap.Tabs[:1]
	app.applySessionTabsSnapshot("wt", snap, nil)
	root = app.Layout.Root
	if root.IsSplit || len(root.Tabs) != 1 || root.Tabs[0].TerminalHandle != "pty-l" {
		t.Fatalf("host pane closure must supersede the local arrangement: %+v", root)
	}
}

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
	tester := newAppTester(app, app.View, 1000, 620)
	assertHeader := func(title string) ui.Rect {
		t.Helper()
		tester.Frame()
		// Pane captions can repeat tab titles without adding shared tab entries.
		var tabs []ui.AccessInfo
		for _, element := range tester.AccessAll() {
			if element.Role == ui.RoleTab {
				tabs = append(tabs, element)
			}
		}
		if len(tabs) != 2 || tabs[0].Name != title || tabs[1].Name != "notes.go" {
			t.Fatalf("shared header tabs: got %+v, want %q and notes.go", tabs, title)
		}
		return tabs[0].Bounds
	}
	assertHeader("Right shell")
	snap.ActiveTabID = "terminal::right"
	snap.TabGroups[0].ActiveTabID = "terminal"
	app.Layout.Root, app.Layout.FocusedPaneID = buildSplitTreeFromSessionTabs("wt", snap, nil)
	app.InvalidateViews()
	assertHeader("Right shell")
	app.focusWorkspacePane(app.Layout.Root.First.PaneID)
	tab := assertHeader("Left shell")
	tester.ClickAt(ui.Point{X: tab.X + tab.W/2, Y: tab.Y + tab.H/2})
	if handle, _ := app.activeTabIdentity(); handle != "pty-left" {
		t.Fatalf("clicking the projected header switched back to the old pane: %s", handle)
	}
}

func TestSwitchingTabsPreservesFocusedSplitPanel(t *testing.T) {
	leaf := func(id string) *orcarpc.TerminalLayoutNode {
		return &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: id}
	}
	parent := &orcarpc.TerminalParentLayout{ActiveLeafID: "bottom", Root: &orcarpc.TerminalLayoutNode{
		Type: "split", Direction: "vertical", First: leaf("left"),
		Second: &orcarpc.TerminalLayoutNode{Type: "split", Direction: "horizontal", First: leaf("right"), Second: leaf("bottom")},
	}}
	snap := &orcarpc.SessionTabsSnapshot{
		Worktree: "wt", ActiveTabID: "terminal::bottom", ActiveGroupID: "main",
		TabGroups: []orcarpc.SessionTabGroup{{ID: "main", ActiveTabID: "terminal", TabOrder: []string{"terminal", "editor"}}},
		Tabs: []orcarpc.SessionTabItem{
			{ID: "terminal", Type: "terminal", Title: "Left", ParentTabID: "terminal", LeafID: "left", PtyID: "pty-left", Terminal: "pty-left", ParentLayout: parent},
			{ID: "terminal::right", Type: "terminal", Title: "Right", ParentTabID: "terminal", LeafID: "right", PtyID: "pty-right", Terminal: "pty-right", ParentLayout: parent},
			{ID: "terminal::bottom", Type: "terminal", Title: "Bottom", ParentTabID: "terminal", LeafID: "bottom", PtyID: "pty-bottom", Terminal: "pty-bottom", ParentLayout: parent, IsActive: true},
			{ID: "editor", Type: "file", Title: "notes.go", RelativePath: "notes.go", Mode: "edit"},
		},
	}
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt")
	app.applySessionTabsSnapshot("wt", snap, nil)
	if handle, _ := app.activeTabIdentity(); handle != "pty-bottom" {
		t.Fatalf("expected initial focus on pty-bottom, got %q", handle)
	}

	// Focus the first panel locally, then switch away to the editor tab and back.
	app.focusWorkspacePane("pane-main-left")
	if handle, _ := app.activeTabIdentity(); handle != "pty-left" {
		t.Fatalf("expected focus on pty-left, got %q", handle)
	}

	h, ok := app.tabHeader()
	if !ok {
		t.Fatal("missing tab header")
	}
	app.selectWorkspaceTab(h.leaf.PaneID, "orca-editor")
	if _, id := app.activeTabIdentity(); id != "" || app.Layout.FindPane(app.Layout.FocusedPaneID).Tabs[app.Layout.FindPane(app.Layout.FocusedPaneID).ActiveTab].ID != "orca-editor" {
		t.Fatalf("did not switch to editor tab")
	}

	pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
	var termTabID string
	for _, tab := range pane.Tabs {
		if tab.Kind == splittree.TabTerminal {
			termTabID = tab.ID
			break
		}
	}
	if termTabID == "" {
		t.Fatal("missing terminal tab in pane after switching to editor")
	}
	app.selectWorkspaceTab(pane.PaneID, termTabID)
	if handle, _ := app.activeTabIdentity(); handle != "pty-left" {
		t.Fatalf("switching back jumped to %q instead of preserving pty-left", handle)
	}
}
