package shell

import (
	"context"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/editorpane"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestFullShellCompositeWorkstationRender(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventRuntimeStatus,
		Runtime: state.RuntimeStatus{
			Connected:       true,
			Owned:           true,
			PID:             4242,
			RuntimeID:       "rt-test",
			BindHost:        "100.64.0.1",
			BindMode:        "auto",
			PairedMobiles:   1,
			SafeStorageWarn: true,
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventProjectsReplaced,
		Projects: []state.Project{
			{ID: "p1", Name: "gorca", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventWorktreesReplaced,
		Worktrees: []state.Worktree{
			{ID: "wt1", RepoID: "p1", Name: "main", Branch: "main", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventAgentsReplaced,
		Agents: []state.AgentItem{
			{ID: "ag1", Name: "Claude Code", WorktreeID: "wt1", Status: "working"},
			{ID: "ag2", Name: "Worker 1", WorktreeID: "wt1", ParentID: "ag1", Status: "blocked"},
		},
	})

	app := NewApp(store, nil, "")
	app.Explorer.ResetForWorktree("wt1", "gorca", "/work/gorca")
	app.Explorer.LoadDirectory("wt1", "", false, func() ([]orcarpc.DirEntry, error) {
		return []orcarpc.DirEntry{{Name: "main.go", Path: "main.go"}}, nil
	}, nil)
	app.Docs["wt1:main.go"] = editorpane.NewDocState("wt1", "main.go", "package main\nfunc main(){}\n", "h1", 1, false, 27)
	app.Chats["c1"] = chatpane.NewSessionState("c1", "wt1", "claude")
	app.Diffs["wt1:main.go:false"] = gitpane.NewDiffReviewState("wt1", "local", "main.go", false, &orcarpc.GitDiffResult{
		Kind:            "text",
		OriginalContent: "a\n",
		ModifiedContent: "b\n",
	}, nil)

	p1 := app.Layout.FocusedPaneID
	app.Layout.SplitPane(p1, splittree.AxisHorizontal, splittree.Tab{Kind: splittree.TabChat, Title: "Chat", SessionID: "c1"})
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabEditor, Title: "main.go", WorktreeID: "wt1", FilePath: "main.go"}, nil)
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabDiff, Title: "± main.go", WorktreeID: "wt1", FilePath: "main.go"}, nil)

	tester := newAppTester(app, app.View, 1440, 900)
	tester.Frame()

	// Exercise Right Panel (Files / Git / Search), New Menu, Command Palette, and Pairing.
	app.Layout.RightPanelVisible = true
	app.RightTab = RightTabFiles
	tester.changed()
	app.RightTab = RightTabGit
	tester.changed()
	app.RightTab = RightTabSearch
	tester.changed()

	if err := tester.Click("New tab"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Browser"); err != nil {
		t.Fatal(err)
	}

	app.Palette.Open.Set(true)
	tester.Frame()
	app.Palette.Open.Set(false)

	app.Pairing.Open = true
	tester.changed()
	app.Pairing.Open = false
	tester.changed()
	tester.checkRetained(t)
}

func TestSharedWorkspaceHeaderFollowsSplitPaneSelection(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	left := app.Layout.FocusedPaneID
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabEditor, Title: "left-only.go", FilePath: "left-only.go"}, nil)
	app.Layout.SplitPane(left, splittree.AxisHorizontal, splittree.Tab{Kind: splittree.TabEditor, Title: "right-only.go", FilePath: "right-only.go"})
	tester := newAppTester(app, app.View, 1000, 620)
	tester.Frame()
	if !tester.HasText("Close right-only.go") || tester.HasText("Close left-only.go") || !tester.HasText("left-only.go") {
		t.Fatal("pane headers should show both titles, while the shared header shows the focused pane’s tabs")
	}
	if err := tester.Click("Switch pane"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if err := tester.Click("Pane 1"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if app.Layout.FocusedPaneID != left || !tester.HasText("Close left-only.go") || tester.HasText("Close right-only.go") {
		t.Fatal("switching panes did not update the shared header")
	}
	title, ok := tester.Find("right-only.go")
	if !ok {
		t.Fatal("right pane title disappeared after switching focus")
	}
	tester.ClickAt(ui.Point{X: title.X + title.W/2, Y: title.Y + title.H/2})
	if app.Layout.FocusedPaneID == left || !tester.HasText("Close right-only.go") {
		t.Fatal("clicking the pane title did not focus its pane")
	}
}

func TestWorkspaceTabCloseIncludesZoomHiddenPanes(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("other")
	app.Layout.OpenOrFocusTab(splittree.Tab{ID: "other-tab", Kind: splittree.TabEditor, Title: "Other"}, nil)
	app.Layout.SwitchWorkspace("current")
	left := app.Layout.FocusedPaneID
	app.Layout.OpenOrFocusTab(splittree.Tab{ID: "keep", Kind: splittree.TabEditor, Title: "Keep"}, nil)
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: "left", Title: "Left"}, nil)
	right, _ := app.Layout.SplitPane(left, splittree.AxisHorizontal, splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: "right", Title: "Right"})
	bottom, _ := app.Layout.SplitPane(right, splittree.AxisVertical, splittree.Tab{Kind: splittree.TabEditor, Title: "Bottom"})
	app.Layout.ToggleZoom(bottom)
	var detached []string
	app.SetTerminalAdapter(TerminalAdapter{Detach: func(handle string) { detached = append(detached, handle) }})

	tester := newAppTester(app, app.View, 1000, 620)
	if err := tester.Click("Close Bottom"); err != nil {
		t.Fatal(err)
	}
	if panes := app.Layout.AllPanes(); len(panes) != 1 || len(panes[0].Tabs) != 1 || panes[0].Tabs[0].ID != "keep" {
		t.Fatalf("expected only the inactive tab to survive, got %+v", app.Layout.Root)
	}
	if app.Layout.FocusedPaneID != left || app.Layout.ZoomedPaneID != "" {
		t.Fatalf("unexpected focus/zoom after closing splits: %q/%q", app.Layout.FocusedPaneID, app.Layout.ZoomedPaneID)
	}
	if len(detached) != 2 || detached[0] != "left" || detached[1] != "right" {
		t.Fatalf("closed tab did not detach both terminals: %v", detached)
	}
	app.Layout.SwitchWorkspace("other")
	if tabs := app.Layout.Root.Tabs; len(tabs) != 1 || tabs[0].ID != "other-tab" {
		t.Fatalf("closing the current workspace tab affected another workspace: %+v", tabs)
	}
}

func TestWorkspaceCloseInactiveTabKeepsActiveTab(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.OpenOrFocusTab(splittree.Tab{ID: "inactive", Kind: splittree.TabEditor, Title: "Inactive"}, nil)
	app.Layout.OpenOrFocusTab(splittree.Tab{ID: "active", Kind: splittree.TabEditor, Title: "Active"}, nil)
	before := len(app.Layout.Root.Tabs)
	tester := newAppTester(app, app.View, 1000, 620)
	if err := tester.Click("Close Inactive"); err != nil {
		t.Fatal(err)
	}
	pane := app.Layout.Root
	if len(pane.Tabs) != before-1 || pane.Tabs[pane.ActiveTab].ID != "active" {
		t.Fatalf("closing the inactive tab changed the active tab: %+v", pane)
	}
	for _, tab := range pane.Tabs {
		if tab.ID == "inactive" {
			t.Fatal("the requested inactive tab survived")
		}
	}
}

func TestClosePaneControlAndTerminalCloseTabShortcut(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	left := app.Layout.FocusedPaneID
	app.Layout.SplitPane(left, splittree.AxisHorizontal, splittree.Tab{Kind: splittree.TabEditor, Title: "Right"})
	bottom, _ := app.Layout.SplitPane(left, splittree.AxisVertical, splittree.Tab{Kind: splittree.TabEditor, Title: "Bottom"})
	app.Layout.ToggleZoom(bottom)
	tester := newAppTester(app, app.View, 1000, 620)
	if err := tester.Click("Close active tab in pane"); err != nil {
		t.Fatal(err)
	}
	if app.Layout.FindPane(bottom) != nil || len(app.Layout.AllPanes()) != 2 {
		t.Fatalf("pane close should remove only the targeted split")
	}

	if !app.HandleAppShortcut(ui.Cmd, ui.KeyW) {
		t.Fatal("terminal did not handle the close-tab shortcut")
	}
	if panes := app.Layout.AllPanes(); len(panes) != 1 || len(panes[0].Tabs) != 0 {
		t.Fatalf("shortcut did not close the remaining split tab: %+v", app.Layout.Root)
	}
}

func TestWorkspaceActionsRemainReachableWithOverflowingTabs(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	for _, name := range []string{"architecture-overview.md", "workspace-configuration.md", "integration-checklist.md", "release-notes.md", "contributing-guide.md"} {
		app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabEditor, Title: name, FilePath: name}, nil)
	}
	tester := newAppTester(app, app.View, MinWorkspaceWidth, 500)
	tester.Frame()
	if err := tester.Click("Close contributing-guide.md"); err != nil {
		t.Fatalf("active tab should be scrolled into view: %v", err)
	}
	if err := tester.Click("New tab"); err != nil {
		t.Fatal(err)
	}
	if !tester.HasText("Split Pane Right") {
		t.Fatalf("the New tab launcher did not open: %v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if err := tester.Click("Toggle right sidebar"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Changes sidebar"); err != nil {
		t.Fatal(err)
	}
	if !app.Layout.RightPanelVisible || app.RightTab != RightTabGit {
		t.Fatal("right activity button did not open Changes")
	}
	if err := tester.Click("Close release-notes.md"); err != nil {
		t.Fatalf("opening the sidebar hid the active tab's close button: %v", err)
	}
}

func TestRightSidebarActionsStayInSidebarHeader(t *testing.T) {
	const captionWidth = 138 // Three 46-DIP Windows caption buttons.
	app := NewApp(state.NewStore(nil), nil, "")
	activePane := app.Layout.FocusedPaneID
	tester := newAppTester(app, app.View, MinWorkspaceWidth, 500)
	tester.SetTitleBar(ui.TitleBar{Height: theme.HeaderH, Right: captionWidth})
	tester.Frame()
	newTab, newTabFound := tester.Find("New tab")
	show, showFound := tester.Find("Toggle right sidebar")
	if !newTabFound || !showFound || newTab.X+newTab.W+theme.Space1 > show.X || show.X+show.W > MinWorkspaceWidth-captionWidth {
		t.Fatalf("New tab must sit before Show sidebar and clear of the caption buttons: new=%+v show=%+v", newTab, show)
	}
	if tester.HasText("Search sidebar") {
		t.Fatal("sidebar activities should be hidden when closed")
	}
	if err := tester.Click("Toggle right sidebar"); err != nil {
		t.Fatal(err)
	}
	for _, activity := range []struct {
		label   string
		tab     RightPanelTab
		content string
	}{
		{"Files sidebar", RightTabFiles, "No folder open"},
		{"Changes sidebar", RightTabGit, "No worktree selected"},
		{"Search sidebar", RightTabSearch, "Search in workspace"},
	} {
		bounds, found := tester.Find(activity.label)
		if !found || bounds.X+bounds.W > MinWorkspaceWidth-captionWidth || bounds.Y+bounds.H > theme.HeaderH {
			t.Fatalf("%s is not in the caption-safe sidebar header: %+v", activity.label, bounds)
		}
		if err := tester.Click(activity.label); err != nil {
			t.Fatal(err)
		}
		content, found := tester.Find(activity.content)
		newTab, tabFound := tester.Find("New tab")
		if !found || !tabFound || content.X < newTab.X+newTab.W || content.Y < theme.HeaderH {
			t.Fatalf("%s did not open in a separate sidebar: content=%+v tab=%+v", activity.label, content, newTab)
		}
		if !app.Layout.RightPanelVisible || app.RightTab != activity.tab || app.Layout.FocusedPaneID != activePane {
			t.Fatalf("%s changed the workspace pane instead of only selecting the sidebar tool", activity.label)
		}
	}
	hide, hideFound := tester.Find("Toggle right sidebar")
	search, searchFound := tester.Find("Search sidebar")
	if !hideFound || !searchFound || hide.X < search.X+search.W || hide.X+hide.W > MinWorkspaceWidth-captionWidth || hide.Y != search.Y {
		t.Fatalf("hide button is not at the right of the sidebar header: hide=%+v search=%+v", hide, search)
	}
	if err := tester.Click("Toggle right sidebar"); err != nil {
		t.Fatal(err)
	}
	if app.Layout.RightPanelVisible || tester.HasText("Search across files") {
		t.Fatal("toggle did not close the sidebar")
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyF)
	if !app.Layout.RightPanelVisible || app.RightTab != RightTabSearch {
		t.Fatal("workspace search shortcut did not reopen Search")
	}
}

func TestRightSidebarResizeMovesItsHeaderActions(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	tester := newAppTester(app, app.View, 1440, 640)
	tester.Frame()
	if err := tester.Click("Toggle right sidebar"); err != nil {
		t.Fatal(err)
	}
	title, titleFound := tester.Find("Files sidebar")
	rail, railFound := tester.Find("Search sidebar")
	if !titleFound || !railFound {
		t.Fatal("Search sidebar or its activity button is missing")
	}
	divider := title.X - theme.Space2 - 0.5
	tester.Press(ui.Point{X: divider, Y: 240}, 0)
	tester.MoveTo(ui.Point{X: divider - 96, Y: 240})
	tester.Release(ui.Point{X: divider - 96, Y: 240})
	resized, panelFound := tester.Find("Files sidebar")
	action, actionFound := tester.Find("Search sidebar")
	if !panelFound || !actionFound || resized.X >= title.X || action.Y != rail.Y || action.X-rail.X != resized.X-title.X {
		t.Fatalf("resizing displaced the header action: panel %v → %v; action %v → %v", title, resized, rail, action)
	}
}

func TestActiveProfileAppearsInSettings(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Migration.ActiveProfileID = "local-default"
	app.Migration.Profiles = []orcarpc.ProfileSummaryItem{{ID: "local-default", Name: "Local default"}}
	workspace := newAppTester(app, app.View, 1000, 620)
	workspace.Frame()
	if workspace.HasText("local-default") {
		t.Fatal("profile leaked into the workspace header")
	}
	if err := workspace.Click("Open Settings"); err != nil {
		t.Fatal(err)
	}
	workspace.Frame()
	if err := workspace.Click("Profiles"); err != nil {
		t.Fatal(err)
	}
	if !workspace.HasText("local-default") || !workspace.HasText("Active") {
		t.Fatal("active profile is missing from Settings")
	}
}

func TestSettingsPageShowsLiveRuntime(t *testing.T) {
	store := state.NewStore(nil)
	app := NewApp(store, nil, "")
	app.openSettings()
	tester := newAppTester(app, app.View, 700, 450)
	tester.Frame()
	if err := tester.Click("Runtime"); err != nil {
		t.Fatal(err)
	}
	if !tester.HasText("Disconnected") {
		t.Fatal("Runtime page did not show the initial connection state")
	}

	store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: state.RuntimeStatus{
		Connected: true, PID: 4242, BindHost: "127.0.0.1", BindMode: "loopback", SafeStorageWarn: true,
	}})
	tester.Frame()
	if !tester.HasText("Connected") || !tester.HasText("Sign in again") {
		t.Fatalf("Settings did not show the runtime update: %v", tester.Texts())
	}
	if err := tester.Click("Dismiss"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("Sign in again") {
		t.Fatal("Dismissing the warning left it visible in Settings")
	}
	if err := tester.Click("Details"); err != nil || !tester.HasText("PID 4242") {
		t.Fatalf("Runtime diagnostics did not show the current process: %v", err)
	}

	if err := tester.Click("Shortcuts"); err != nil {
		t.Fatal(err)
	}
	tester.Scroll(ui.Point{X: 460, Y: 320}, 0, 800)
	shortcut, ok := tester.Find("Find in terminal")
	if !ok || shortcut.W == 0 || shortcut.H == 0 || shortcut.Y+shortcut.H > 450 {
		t.Fatalf("last keyboard shortcut is not visible after scrolling: %+v", shortcut)
	}
}

func TestBuildSplitTreeFromSessionTabsSyncsGroupsAndHandles(t *testing.T) {
	snap := &orcarpc.SessionTabsSnapshot{
		Worktree:      "id:wt1",
		ActiveGroupID: "g2",
		ActiveTabID:   "t2",
		TabGroupLayout: &orcarpc.TabGroupLayoutNode{
			Type:      "split",
			Direction: "horizontal",
			Ratio:     0.6,
			First:     &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "g1"},
			Second:    &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "g2"},
		},
		TabGroups: []orcarpc.SessionTabGroup{
			{ID: "g1", ActiveTabID: "t1", TabOrder: []string{"t1", "t3"}},
			{ID: "g2", ActiveTabID: "t2", TabOrder: []string{"t2"}},
		},
		Tabs: []orcarpc.SessionTabItem{
			{Type: "terminal", ID: "t1", Title: "OMP > \U000f0b79 ZCODE", LeafID: "leaf-1"},
			{Type: "file", ID: "t2", Title: "main.go", RelativePath: "main.go", Mode: "edit", IsActive: true},
			{Type: "agent-session", ID: "t3", Title: "Claude", SessionID: "sess-1", Agent: "claude"},
		},
	}
	terms := []orcarpc.TerminalInfo{
		{Handle: "term_abc", LeafID: "leaf-1", WorktreeID: "wt1"},
	}

	root, focused := buildSplitTreeFromSessionTabs("wt1", snap, terms)
	if root == nil || !root.IsSplit || root.Percent != 60 {
		t.Fatalf("expected horizontal split 60%%, got %+v", root)
	}
	if focused != "pane-g2" {
		t.Fatalf("expected focused pane-g2, got %q", focused)
	}
	if len(root.First.Tabs) != 2 || root.First.Tabs[0].TerminalHandle != "term_abc" {
		t.Fatalf("expected t1 resolved to term_abc + t3 in g1, got %+v", root.First.Tabs)
	}
	if root.First.Tabs[0].Title != "OMP > ZCODE" {
		t.Fatalf("expected PUA glyph stripped from title, got %q", root.First.Tabs[0].Title)
	}
	if len(root.Second.Tabs) != 1 || root.Second.Tabs[0].Kind != splittree.TabEditor || root.Second.Tabs[0].FilePath != "main.go" {
		t.Fatalf("expected editor tab in g2, got %+v", root.Second.Tabs)
	}
}

func TestWorkbenchRendersSleepingTerminalsInsteadOfSeparateShells(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{}
	app.Layout.SwitchWorkspace("wt")
	snap := orcarpc.SessionTabsSnapshot{
		Worktree: "wt", ActiveTabID: "saved",
		Tabs: []orcarpc.SessionTabItem{{Type: "terminal", ID: "saved", SavedOnly: true}},
	}
	tester := newAppTester(app, func() {
		app.renderWorkbench(theme.Dark)
	}, 800, 500)
	app.applySessionTabsSnapshot("wt", &snap, nil)
	tester.Frame()
	if !tester.HasText("This terminal is still separate from GOrca.") {
		t.Fatal("a saved-only tab is not necessarily asleep")
	}
	snap.TerminalsSleeping = true
	app.applySessionTabsSnapshot("wt", &snap, nil)
	tester.Frame()
	if !tester.HasText("Wake Workspace") || tester.HasText("New Terminal") {
		t.Fatalf("sleep did not replace the unrelated shell action: %v", tester.Texts())
	}
	snap.TerminalsSleeping = false
	snap.Tabs[0].SavedOnly = false
	snap.Tabs[0].Terminal, snap.Tabs[0].PtyID = "term_restored", "term_restored"
	app.TermManager = &TerminalAdapter{Render: func(handle string, _ TerminalViewProps) {
		ui.Text(handle)
	}}
	app.applySessionTabsSnapshot("wt", &snap, nil)
	tester.Frame()
	if !tester.HasText("term_restored") || tester.HasText("Wake Workspace") {
		t.Fatalf("wake did not replace the sleeping view with the restored terminal: %v", tester.Texts())
	}
}

func TestWorkbenchShowsPendingTerminalAndAttachesReadyHandle(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{}
	app.Layout.SwitchWorkspace("wt")
	var attached []string
	app.SetTerminalAdapter(TerminalAdapter{
		Attach: func(_ context.Context, handle, _ string) { attached = append(attached, handle) },
		Render: func(handle string, _ TerminalViewProps) {
			ui.Text(handle)
		},
	})
	tester := newAppTester(app, func() {
		app.renderWorkbench(theme.Dark)
	}, 800, 500)
	snap := orcarpc.SessionTabsSnapshot{Worktree: "wt", ActiveTabID: "pending", Tabs: []orcarpc.SessionTabItem{{
		ID: "pending", Type: "terminal", LeafID: "left", ParentTabID: "split",
		Status: "pending-handle", PtyID: "historical-pty", IsActive: true,
	}}}
	terms := []orcarpc.TerminalInfo{{Handle: "sibling-handle", LeafID: "right", TabID: "split", Connected: true}}
	app.applySessionTabsSnapshot("wt", &snap, terms)
	tester.Frame()
	if len(attached) != 0 || !tester.HasText("Restore Terminal") || tester.HasText("sibling-handle") {
		t.Fatalf("pending pane attached or did not offer restoration: attached=%v, view=%v", attached, tester.Texts())
	}

	snap.Tabs[0].Status, snap.Tabs[0].Terminal = "ready", "live-handle"
	app.applySessionTabsSnapshot("wt", &snap, terms)
	tester.Frame()
	if len(attached) != 1 || attached[0] != "live-handle" || !tester.HasText("live-handle") || tester.HasText("Restore Terminal") {
		t.Fatalf("ready pane did not attach its own handle: attached=%v, view=%v", attached, tester.Texts())
	}
}

func TestSplitSnapshotDoesNotStealPaneFocusOrResetDivider(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt")
	left := &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "left"}
	right := &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "right"}
	first := orcarpc.SessionTabItem{Type: "terminal", ID: "one"}
	second := orcarpc.SessionTabItem{Type: "terminal", ID: "two"}
	leftGroup := orcarpc.SessionTabGroup{ID: "left", TabOrder: []string{"one"}}
	rightGroup := orcarpc.SessionTabGroup{ID: "right", TabOrder: []string{"two"}}
	snapshot := &orcarpc.SessionTabsSnapshot{
		Worktree: "wt", ActiveGroupID: "left", ActiveTabID: "one",
		TabGroups: []orcarpc.SessionTabGroup{leftGroup}, Tabs: []orcarpc.SessionTabItem{first},
	}
	app.applySessionTabsSnapshot("wt", snapshot, nil)
	if app.Layout.FocusedPaneID != "pane-left" {
		t.Fatalf("single group lost its pane identity: %s", app.Layout.FocusedPaneID)
	}
	snapshot.ActiveGroupID, snapshot.ActiveTabID = "right", "two"
	snapshot.TabGroups = append(snapshot.TabGroups, rightGroup)
	snapshot.Tabs = append(snapshot.Tabs, second)
	snapshot.TabGroupLayout = &orcarpc.TabGroupLayoutNode{Type: "split", Direction: "horizontal", Ratio: .5, First: left, Second: right}
	app.applySessionTabsSnapshot("wt", snapshot, nil)
	if app.Layout.FocusedPaneID != "pane-right" {
		t.Fatalf("new split did not receive focus: %s", app.Layout.FocusedPaneID)
	}
	app.focusWorkspacePane("pane-left")
	app.Layout.Root.Percent = 63
	app.applySessionTabsSnapshot("wt", snapshot, nil)
	if app.Layout.FocusedPaneID != "pane-left" || app.Layout.Root.Percent != 63 {
		t.Fatalf("refresh restored the daemon's focus or size: %s, %v", app.Layout.FocusedPaneID, app.Layout.Root.Percent)
	}
	snapshot.Tabs[0].AgentStatus = &orcarpc.SessionTabAgentStatus{Prompt: "Sửa sidebar Agents. Giữ layout."}
	snapshot.Tabs[1].AgentStatus = &orcarpc.SessionTabAgentStatus{Prompt: "Kiểm tra terminal"}
	app.applySessionTabsSnapshot("wt", snapshot, nil)
	snapshot.Tabs[0].AgentStatus.Prompt = "Follow-up"
	app.applySessionTabsSnapshot("wt", snapshot, nil)
	tabsView := newAppTester(app, func() {
		app.renderWorkspaceTabs(theme.Dark)
	}, 900, 50)
	if !tabsView.HasText("Sửa sidebar Agents") || tabsView.HasText("Kiểm tra terminal") {
		t.Fatalf("tab strip did not keep the focused pane's first prompt title: %v", tabsView.Texts())
	}
	app.focusWorkspacePane("pane-right")
	tabsView.Frame()
	if !tabsView.HasText("Kiểm tra terminal") || tabsView.HasText("Sửa sidebar Agents") {
		t.Fatalf("tab strip did not switch to the newly focused pane's title: %v", tabsView.Texts())
	}

	app.Layout.ToggleZoom("pane-right")
	app.Layout.SwitchWorkspace("other")
	app.applySessionTabsSnapshot("wt", snapshot, nil)
	app.Layout.SwitchWorkspace("wt")
	if app.Layout.ZoomedPaneID != "pane-right" || app.Layout.FocusedPaneID != "pane-right" {
		t.Fatal("a background refresh lost the zoomed pane on return")
	}
}

func TestSavedOnlyTerminalCannotAttachUsingSourceIdentity(t *testing.T) {
	snap := &orcarpc.SessionTabsSnapshot{Tabs: []orcarpc.SessionTabItem{
		{ID: "saved", Type: "terminal", Title: "Saved terminal", LeafID: "reused-id", SavedOnly: true},
	}}
	root, _ := buildSplitTreeFromSessionTabs("wt", snap, []orcarpc.TerminalInfo{
		{Handle: "other-terminal", LeafID: "reused-id"},
	})
	tab := root.Tabs[0]
	if tab.ID != "orca-saved" || !tab.SavedOnly || tab.TerminalHandle != "" || tab.RemoteTabID != "" {
		t.Fatalf("saved tab acquired a runtime target: %+v", tab)
	}
}

func TestTerminalMenuRenamesAndClosesClickedTab(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt1")
	snapshot := &orcarpc.SessionTabsSnapshot{Worktree: "wt1", ActiveTabID: "t2", Tabs: []orcarpc.SessionTabItem{
		{Type: "terminal", ID: "t1", Title: "Shell 1", LeafID: "t1"},
		{Type: "terminal", ID: "t2", Title: "Shell 2", LeafID: "t2"},
	}}
	terms := []orcarpc.TerminalInfo{
		{Handle: "term_1", LeafID: "t1", TabID: "t1", WorktreeID: "wt1"},
		{Handle: "term_2", LeafID: "t2", TabID: "t2", WorktreeID: "wt1"},
	}
	app.applySessionTabsSnapshot("wt1", snapshot, terms)
	paneID := app.Layout.Root.PaneID
	app.terminalMenuAction(paneID, "orca-t1", "Rename")
	tt := newAppTester(app, func() { app.renderTerminalRename(theme.Dark) }, 500, 400)
	if err := tt.Click("Terminal name"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Type("Build shell")
	if err := tt.Click("Rename"); err != nil {
		t.Fatal(err)
	}
	app.UpdateTerminalTitle("term_1", "OSC title")
	app.applySessionTabsSnapshot("wt1", snapshot, terms)
	if tabs := app.Layout.Root.Tabs; len(tabs) != 2 || tabs[0].Title != "Build shell" || tabs[1].Title != "Shell 2" {
		t.Fatalf("rename did not survive sync or changed the other tab: %+v", tabs)
	}
	app.UpdateTerminalTitle("term_2", "Live agent title")
	snap := state.Snapshot{Agents: []*state.AgentItem{
		{ID: "first", Provider: "omp", Name: "Stale first", TerminalHandle: "term_1"},
		{ID: "second", Provider: "omp", Name: "Stale second", TerminalHandle: "term_2"},
	}}
	app.Sidebar.SetActivity(true)
	agentsView := newAppTester(app, func() {
		cb := app.sidebarCallbacks(theme.Dark)
		cb.Snap = func() state.Snapshot { return snap }
		cb.RailVisible = func() bool { return false } // the grouped list also shows agents that run
		sidebar.RenderFull(app.Sidebar, cb)
	}, 260, 600)
	if !agentsView.HasText("Build shell") || !agentsView.HasText("Live agent title") {
		t.Fatalf("sidebar did not show the two current pane titles: %v", agentsView.Texts())
	}
	app.terminalMenuAction(paneID, "orca-t1", "Close")
	if tabs := app.Layout.Root.Tabs; len(tabs) != 1 || tabs[0].ID != "orca-t2" {
		t.Fatalf("close did not target the clicked tab: %+v", tabs)
	}
}

func TestApplySessionTabsSnapshotClosesAllTabsAndDetachesTerminals(t *testing.T) {
	store := state.NewStore(nil)
	app := NewApp(store, nil, "")
	var detached []string
	app.SetTerminalAdapter(TerminalAdapter{
		Detach: func(handle string) {
			detached = append(detached, handle)
		},
	})
	app.Layout.SwitchWorkspace("wt1")

	app.applySessionTabsSnapshot("wt1", &orcarpc.SessionTabsSnapshot{
		Worktree:    "wt1",
		ActiveTabID: "t2",
		Tabs: []orcarpc.SessionTabItem{
			{Type: "terminal", ID: "t1", Title: "Shell 1", LeafID: "t1"},
			{Type: "terminal", ID: "t2", Title: "Shell 2", LeafID: "t2", IsActive: true},
		},
	}, []orcarpc.TerminalInfo{
		{Handle: "term_1", LeafID: "t1", TabID: "t1", WorktreeID: "wt1"},
		{Handle: "term_2", LeafID: "t2", TabID: "t2", WorktreeID: "wt1"},
	})

	panes := app.Layout.AllPanes()
	if len(panes) != 1 || len(panes[0].Tabs) != 2 {
		t.Fatalf("expected 2 open tabs on desktop after sync, got %+v", panes)
	}

	// Remote closes t2 -> 1 tab left; term_2 must be detached.
	app.applySessionTabsSnapshot("wt1", &orcarpc.SessionTabsSnapshot{
		Worktree:    "wt1",
		ActiveTabID: "t1",
		Tabs: []orcarpc.SessionTabItem{
			{Type: "terminal", ID: "t1", Title: "Shell 1", LeafID: "t1", IsActive: true},
		},
	}, []orcarpc.TerminalInfo{
		{Handle: "term_1", LeafID: "t1", TabID: "t1", WorktreeID: "wt1"},
	})
	panes = app.Layout.AllPanes()
	if len(panes) != 1 || len(panes[0].Tabs) != 1 || panes[0].Tabs[0].TerminalHandle != "term_1" {
		t.Fatalf("expected only term_1 remaining after closing t2 remotely, got %+v", panes[0].Tabs)
	}
	if len(detached) != 1 || detached[0] != "term_2" {
		t.Fatalf("expected term_2 detached, got %v", detached)
	}

	// Remote closes the LAST tab (t1) -> 0 tabs left; desktop must clear pane tabs and detach term_1!
	app.applySessionTabsSnapshot("wt1", &orcarpc.SessionTabsSnapshot{
		Worktree: "wt1",
		Tabs:     []orcarpc.SessionTabItem{},
	}, nil)
	panes = app.Layout.AllPanes()
	if len(panes) != 1 || len(panes[0].Tabs) != 0 {
		t.Fatalf("expected 0 open tabs on desktop after closing last remote tab, got %+v", panes[0].Tabs)
	}
	if len(detached) != 2 || detached[1] != "term_1" {
		t.Fatalf("expected term_1 detached when last tab closed, got %v", detached)
	}
}

func TestSplitSnapshotOwnerLocalHookTitlesAndSidebar(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt_hooks")
	app.setLocalHookTitles(map[string]string{
		"term_left":  "Audit daemon hook receiver",
		"term_right": "Validate Codex trust slots",
	})

	snap := &orcarpc.SessionTabsSnapshot{
		Worktree:      "wt_hooks",
		ActiveGroupID: "left",
		ActiveTabID:   "t_left",
		TabGroupLayout: &orcarpc.TabGroupLayoutNode{
			Type:      "split",
			Direction: "horizontal",
			Ratio:     0.5,
			First:     &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "left"},
			Second:    &orcarpc.TabGroupLayoutNode{Type: "leaf", GroupID: "right"},
		},
		TabGroups: []orcarpc.SessionTabGroup{
			{ID: "left", ActiveTabID: "t_left", TabOrder: []string{"t_left"}},
			{ID: "right", ActiveTabID: "t_right", TabOrder: []string{"t_right"}},
		},
		Tabs: []orcarpc.SessionTabItem{
			{
				Type: "terminal", ID: "t_left", Title: "Terminal", LeafID: "t_left", PtyID: "term_left", Terminal: "term_left",
				AgentStatus: &orcarpc.SessionTabAgentStatus{State: "working", Prompt: "", AgentType: "claude"},
			},
			{
				Type: "terminal", ID: "t_right", Title: "Terminal", LeafID: "t_right", PtyID: "term_right", Terminal: "term_right",
				AgentStatus: &orcarpc.SessionTabAgentStatus{State: "done", Prompt: "", AgentType: "codex"},
			},
		},
	}
	terms := []orcarpc.TerminalInfo{
		{Handle: "term_left", PtyID: "term_left", TabID: "t_left", LeafID: "t_left", WorktreeID: "wt_hooks"},
		{Handle: "term_right", PtyID: "term_right", TabID: "t_right", LeafID: "t_right", WorktreeID: "wt_hooks"},
	}
	app.applySessionTabsSnapshot("wt_hooks", snap, terms)

	tabsView := newAppTester(app, func() {
		app.renderWorkspaceTabs(theme.Dark)
	}, 900, 50)
	if !tabsView.HasText("Audit daemon hook receiver") || tabsView.HasText("Validate Codex trust slots") {
		t.Fatalf("focused left pane did not show owner-local hook title: %v", tabsView.Texts())
	}

	app.focusWorkspacePane("pane-right")
	tabsView.Frame()
	if !tabsView.HasText("Validate Codex trust slots") || tabsView.HasText("Audit daemon hook receiver") {
		t.Fatalf("focused right pane did not show owner-local hook title: %v", tabsView.Texts())
	}

	// Sidebar TerminalTitle callback resolves both handles identically.
	sb := app.sidebarCallbacks(theme.Dark)
	if got := sb.TerminalTitle("term_left"); got != "Audit daemon hook receiver" {
		t.Fatalf("sidebar left title=%q", got)
	}
	if got := sb.TerminalTitle("term_right"); got != "Validate Codex trust slots" {
		t.Fatalf("sidebar right title=%q", got)
	}

	// Manual rename overrides managed title and survives subsequent snapshot refreshes & hook disable.
	if rightPane := app.Layout.FindPane("pane-right"); rightPane != nil {
		rightPane.Tabs[0].Title = "Pinned Manual Name"
		rightPane.Tabs[0].CustomTitle = "Pinned Manual Name"
	}
	app.setLocalHookTitles(map[string]string{}) // Simulate hook disable clearing live map.
	app.applySessionTabsSnapshot("wt_hooks", snap, terms)
	app.touch()

	if sb2 := app.sidebarCallbacks(theme.Dark); sb2.TerminalTitle("term_right") != "Pinned Manual Name" {
		t.Fatalf("manual rename did not win: %q", sb2.TerminalTitle("term_right"))
	}
	if sb2 := app.sidebarCallbacks(theme.Dark); sb2.TerminalTitle("term_left") != "Audit daemon hook receiver" {
		t.Fatalf("left tab's first derived title did not survive disable: %q", sb2.TerminalTitle("term_left"))
	}
}

func TestDesignSystemThemeToggleCollapsedRailAndLiveFontSize(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventProjectsReplaced,
		Projects: []state.Project{
			{ID: "repo-1", Name: "nakube", HostKind: "local"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventWorktreesReplaced,
		Worktrees: []state.Worktree{
			{ID: "wt-1", RepoID: "repo-1", Name: "main", Branch: "main", Path: "/work/nakube", HostKind: "local", Active: true},
		},
	})
	store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: "wt-1"})

	app := NewApp(store, nil, "")
	var propagatedFontSize int
	app.SetTerminalAdapter(TerminalAdapter{
		SetFontSize: func(size int) { propagatedFontSize = size },
	})

	app.openSettings()
	settingsTester := newAppTester(app, app.View, 840, 640)
	settingsTester.Frame()

	if err := settingsTester.Click("Light"); err != nil {
		t.Fatalf("switch to Light: %v", err)
	}
	if app.settings.ThemeMode != theme.ModeLight {
		t.Fatal("expected Light palette after clicking Light")
	}

	if err := settingsTester.Click("Increase font size"); err != nil {
		t.Fatalf("increase font size: %v", err)
	}
	if app.settings.FontSize != 15 || propagatedFontSize != 15 {
		t.Fatalf("expected live font size 15 propagated to TermManager, got state=%d term=%d", app.settings.FontSize, propagatedFontSize)
	}
	if err := settingsTester.Click("Reset"); err != nil {
		t.Fatalf("reset font size: %v", err)
	}
	if app.settings.FontSize != 14 || propagatedFontSize != 14 {
		t.Fatalf("expected Orca's default font size after reset, got state=%d term=%d", app.settings.FontSize, propagatedFontSize)
	}

	if err := settingsTester.Click("Back to app"); err != nil {
		t.Fatal(err)
	}
	wsTester := newAppTester(app, app.View, 1280, 800)
	wsTester.Frame()

	// Toggle sidebar into Herdr's collapsed Space Rail and back.
	if err := wsTester.Click("Toggle sidebar"); err != nil {
		t.Fatalf("collapse sidebar: %v", err)
	}
	wsTester.Frame()
	if !app.Layout.SidebarCollapsed {
		t.Fatal("expected sidebar collapsed into Space Rail")
	}
	if err := wsTester.Click("Expand sidebar"); err != nil {
		t.Fatalf("expand sidebar: %v", err)
	}
	wsTester.Frame()
	if app.Layout.SidebarCollapsed {
		t.Fatal("expected sidebar expanded")
	}

	// The right sidebar actions stay available after toggling the left sidebar.
	app.Layout.RightPanelVisible = true
	wsTester.changed()
	for _, activity := range []string{"Changes sidebar", "Search sidebar", "Files sidebar"} {
		if err := wsTester.Click(activity); err != nil {
			t.Fatalf("right sidebar activity %q: %v", activity, err)
		}
		wsTester.Frame()
	}
}

// A file opened from the Files panel exists only on this desktop. A host
// snapshot (sent repeatedly while an agent runs) must not close it or move the
// pane's selection back to the agent tab.
func TestHostSnapshotKeepsLocallyOpenedFileTab(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{}
	app.Layout.SwitchWorkspace("wt")
	snap := orcarpc.SessionTabsSnapshot{
		Worktree: "wt", ActiveTabID: "agent",
		Tabs: []orcarpc.SessionTabItem{{Type: "terminal", ID: "agent", LeafID: "agent", Terminal: "term_agent", PtyID: "term_agent", Status: "ready", Title: "claude"}},
	}
	app.applySessionTabsSnapshot("wt", &snap, nil)
	app.Docs["wt:README.md"] = &editorpane.DocState{WorktreeID: "wt", FilePath: "README.md"}
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabEditor, Title: "README.md", WorktreeID: "wt", FilePath: "README.md"}, nil)

	snap.SnapshotVersion = 2
	snap.Tabs[0].Title = "claude working"
	app.applySessionTabsSnapshot("wt", &snap, nil)

	pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
	if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
		t.Fatalf("no focused pane after snapshot: %+v", app.Layout.Root)
	}
	if got := pane.Tabs[pane.ActiveTab]; got.Kind != splittree.TabEditor || got.FilePath != "README.md" {
		t.Fatalf("host snapshot closed or deselected the local file tab: %+v", pane.Tabs)
	}
	if len(pane.Tabs) != 2 || pane.Tabs[0].TerminalHandle != "term_agent" {
		t.Fatalf("expected the agent tab and one file tab, got %+v", pane.Tabs)
	}
	app.applySessionTabsSnapshot("wt", &snap, nil)
	if pane = app.Layout.FindPane(app.Layout.FocusedPaneID); len(pane.Tabs) != 2 {
		t.Fatalf("repeated snapshots duplicated the local file tab: %+v", pane.Tabs)
	}
}

func TestSessionTabsHydrateAgentAndShellMetadata(t *testing.T) {
	snap := &orcarpc.SessionTabsSnapshot{
		Worktree:    "wt1",
		ActiveTabID: "t-claude",
		Tabs: []orcarpc.SessionTabItem{
			{
				Type:     "terminal",
				ID:       "t-claude",
				LeafID:   "leaf-claude",
				Terminal: "term_claude",
				Status:   "ready",
				Title:    "\u2733 Implement tab icons",
				AgentStatus: &orcarpc.SessionTabAgentStatus{
					State:     "working",
					AgentType: "claude",
					Prompt:    "Implement tab icons",
				},
			},
			{
				Type:     "terminal",
				ID:       "t-omp",
				LeafID:   "leaf-omp",
				Terminal: "term_omp",
				Status:   "ready",
				Title:    "OMP > \U000f0b79 ZCODE",
			},
			{
				Type:     "terminal",
				ID:       "t-pwsh",
				LeafID:   "leaf-pwsh",
				Terminal: "term_pwsh",
				Status:   "ready",
				Title:    "pwsh",
			},
			{
				Type:      "agent-session",
				ID:        "t-chat",
				SessionID: "sess-codex",
				Agent:     "codex",
				Title:     "Codex review",
			},
		},
	}
	terms := []orcarpc.TerminalInfo{
		{Handle: "term_claude", LeafID: "leaf-claude", WorktreeID: "wt1", Shell: "/bin/zsh", AgentIdentity: "claude"},
		{Handle: "term_omp", LeafID: "leaf-omp", WorktreeID: "wt1", Shell: "/bin/zsh"},
		{Handle: "term_pwsh", LeafID: "leaf-pwsh", WorktreeID: "wt1", Shell: "pwsh.exe"},
	}

	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{}
	app.Layout.SwitchWorkspace("wt1")
	app.applySessionTabsSnapshot("wt1", snap, terms)

	pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
	if pane == nil || len(pane.Tabs) != 4 {
		t.Fatalf("expected 4 hydrated tabs, got %+v", pane)
	}
	if pane.Tabs[0].Agent != "claude" || pane.Tabs[0].Shell != "/bin/zsh" {
		t.Fatalf("expected claude terminal metadata, got agent=%q shell=%q", pane.Tabs[0].Agent, pane.Tabs[0].Shell)
	}
	if pane.Tabs[1].Agent != "omp" {
		t.Fatalf("expected OMP inferred from raw terminal title before glyph stripping, got %q", pane.Tabs[1].Agent)
	}
	if pane.Tabs[2].Agent != "" || pane.Tabs[2].Shell != "pwsh.exe" {
		t.Fatalf("expected plain PowerShell tab metadata, got agent=%q shell=%q", pane.Tabs[2].Agent, pane.Tabs[2].Shell)
	}
	if pane.Tabs[3].Kind != splittree.TabChat || pane.Tabs[3].Agent != "codex" {
		t.Fatalf("expected chat tab agent=codex, got kind=%v agent=%q", pane.Tabs[3].Kind, pane.Tabs[3].Agent)
	}

	// Subsequent snapshot without TerminalInfo preserves cached Shell via restoreCustomTabTitles.
	snap.SnapshotVersion = 2
	app.applySessionTabsSnapshot("wt1", snap, nil)
	pane = app.Layout.FindPane(app.Layout.FocusedPaneID)
	if pane.Tabs[2].Shell != "pwsh.exe" {
		t.Fatalf("expected Shell preserved across terminal-less snapshot, got %q", pane.Tabs[2].Shell)
	}
}
