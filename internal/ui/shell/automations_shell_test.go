package shell

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui"
)

func TestShellRailSwitchPreservesBackgroundWebViewPausesPTYAndRestoresSidebarCollapsed(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{
		Kind: state.EventProjectsReplaced,
		Projects: []state.Project{
			{ID: "repo1", Name: "gorca", Kind: "git", Path: "/code/gorca"},
		},
	})
	store.Enqueue(state.Event{
		Kind: state.EventWorktreesReplaced,
		Worktrees: []state.Worktree{
			{ID: "wt1", RepoID: "repo1", Name: "main", Branch: "main", Path: "/code/gorca", IsMain: true},
		},
	})
	store.Enqueue(state.Event{Kind: state.EventActiveWorktreeSet, WorktreeID: "wt1"})

	app := NewApp(store, nil, filepath.Join(t.TempDir(), "layout.json"))
	defer app.stopRemoteAutomationsPoller()

	app.Layout.SidebarCollapsed = true
	app.Layout.Lock()
	pane := app.Layout.AllPanes()[0]
	pane.Tabs = []splittree.Tab{
		{
			ID:           "tab-browser",
			Kind:         splittree.TabBrowser,
			Title:        "Docs",
			WorktreeID:   "wt1",
			URL:          "https://example.com",
			ActivePageID: "page-1",
			RemoteTabID:  "rem-b1",
		},
		{
			ID:             "tab-term",
			Kind:           splittree.TabTerminal,
			Title:          "Shell",
			WorktreeID:     "wt1",
			TerminalHandle: "term_1",
		},
	}
	pane.ActiveTab = 0
	app.Layout.Unlock()

	var lastBrowserVisible map[string]bool
	browserRenderCalls := 0
	app.BrowserManager = &BrowserAdapter{
		RenderBackground: func(visibleKeys func() map[string]bool) {
			ui.WatchFunc(visibleKeys, func(visible, _ map[string]bool) {
				browserRenderCalls++
				lastBrowserVisible = visible
			}, nil)
		},
	}

	var lastTermVisible map[string]bool
	app.SetTerminalAdapter(TerminalAdapter{
		SetVisibleHandles: func(visible map[string]bool) {
			lastTermVisible = visible
		},
	})

	tester := newAppTester(app, func() {
		app.View()
	}, 1200, 760)
	tester.Frame()

	if len(lastBrowserVisible) == 0 {
		t.Fatalf("expected active browser tab visible on Workspaces view, got %v", lastBrowserVisible)
	}
	if !app.Layout.SidebarCollapsed {
		t.Fatal("expected initial SidebarCollapsed == true")
	}

	// Click Automations in the 40px Left App Rail!
	if err := tester.Click("Automations"); err != nil {
		t.Fatalf("Click(Automations): %v", err)
	}
	tester.Frame()

	if app.currentSection() != apprail.SectionAutomations {
		t.Fatalf("expected section='automations', got %q", app.currentSection())
	}
	// Critical: RenderBackground MUST still be called with `visible == nil` so WebViews stay alive in 0x0 background host!
	if lastBrowserVisible != nil {
		t.Fatalf("expected BrowserManager.RenderBackground(c, nil) on Automations view, got %v", lastBrowserVisible)
	}
	// Critical: SetVisibleHandles MUST receive `nil` so hidden PTY streams pause cleanly!
	if lastTermVisible != nil {
		t.Fatalf("expected TermManager.SetVisibleHandles(nil) on Automations view, got %v", lastTermVisible)
	}
	if !app.Layout.SidebarCollapsed {
		t.Fatal("switching to Automations must NOT mutate SidebarCollapsed")
	}

	// Return to Workspaces -> SidebarCollapsed must remain `true` and browser tab becomes visible again!
	if err := tester.Click("Workspaces"); err != nil {
		t.Fatalf("Click(Workspaces): %v", err)
	}
	tester.Frame()

	if app.currentSection() != apprail.SectionWorkspaces || !app.Layout.SidebarCollapsed {
		t.Fatalf("expected return to Workspaces with preserved SidebarCollapsed=true, got sec=%s col=%v", app.currentSection(), app.Layout.SidebarCollapsed)
	}
	if len(lastBrowserVisible) == 0 {
		t.Fatal("expected browser tab visible again upon returning to Workspaces")
	}
}

func TestShellOpenAutomationSessionCrossMachineHandoffAndPostHydrationFocus(t *testing.T) {
	store := state.NewStore(nil)
	app := NewApp(store, nil, filepath.Join(t.TempDir(), "layout.json"))
	defer app.stopRemoteAutomationsPoller()

	app.SetActiveSection(apprail.SectionAutomations)

	var activatedMachine, activatedSpace string
	var afterHook func()
	app.OnActivateMachine = func(request MachineActivation) {
		activatedMachine = request.MachineID
		activatedSpace = request.SpaceID
		afterHook = request.After
	}

	var attachedTermHandle string
	app.SetTerminalAdapter(TerminalAdapter{
		Attach: func(_ context.Context, handle, _ string) {
			attachedTermHandle = handle
		},
	})
	_ = attachedTermHandle

	wsRem := "repo-rem::/srv/api"
	ptyRem := "term_REMOTE_99"
	paneRem := "tab-auto-99:tab-auto-99"
	app.openAutomationRunSession("studio-mac", orcarpc.AutomationItem{
		ID:      "auto-rem-99",
		Name:    "Remote Sweep",
		AgentID: "claude",
	}, orcarpc.AutomationRunItem{
		ID:              "run-rem-99",
		AutomationID:    "auto-rem-99",
		Status:          "completed",
		WorkspaceID:     &wsRem,
		SessionKind:     "terminal",
		TerminalPtyID:   &ptyRem,
		TerminalPaneKey: &paneRem,
	})

	if app.currentSection() != apprail.SectionWorkspaces {
		t.Fatalf("expected Open Session to switch rail back to Workspaces, got %q", app.currentSection())
	}
	if activatedMachine != "studio-mac" || activatedSpace != wsRem {
		t.Fatalf("expected OnActivateMachine('studio-mac', %q), got machine=%q space=%q", wsRem, activatedMachine, activatedSpace)
	}

	// Simulate machine switch completing and `session.tabs.list` hydrating two terminal tabs (where tab 2 is the automation PTY)!
	app.mu.Lock()
	app.activeMachineID = "studio-mac"
	app.mu.Unlock()
	app.Layout.ActiveWorkspaceID = wsRem

	activeFirst := "tab-shell-1"
	app.applySessionTabsSnapshot(wsRem, &orcarpc.SessionTabsSnapshot{
		Worktree:      wsRem,
		ActiveGroupID: "g1",
		ActiveTabID:   activeFirst,
		TabGroups: []orcarpc.SessionTabGroup{
			{ID: "g1", ActiveTabID: activeFirst, TabOrder: []string{"tab-shell-1", "tab-auto-99"}},
		},
		Tabs: []orcarpc.SessionTabItem{
			{ID: "tab-shell-1", Type: "terminal", Title: "Shell", Terminal: "term_SHELL_1", PtyID: "term_SHELL_1", IsActive: true},
			{ID: "tab-auto-99", Type: "terminal", Title: "Remote Sweep", Terminal: ptyRem, PtyID: ptyRem},
		},
	}, []orcarpc.TerminalInfo{
		{Handle: "term_SHELL_1", PtyID: "term_SHELL_1", TabID: "tab-shell-1", LeafID: "tab-shell-1", WorktreeID: wsRem},
		{Handle: ptyRem, PtyID: ptyRem, TabID: "tab-auto-99", LeafID: "tab-auto-99", WorktreeID: wsRem},
	})
	if afterHook != nil {
		afterHook()
	}

	app.Layout.Lock()
	panes := app.Layout.AllPanes()
	focusedTab := panes[0].Tabs[panes[0].ActiveTab]
	app.Layout.Unlock()

	if focusedTab.TerminalHandle != ptyRem {
		t.Fatalf("expected post-hydration focus on automation terminal %q, got %+v", ptyRem, focusedTab)
	}
}

func TestShellPreferencesRoundTripAndDarwinRailHeaderClearance(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "prefs.json")
	store := state.NewStore(nil)
	app1 := NewApp(store, nil, filepath.Join(t.TempDir(), "layout.json"))
	app1.PreferencesPath = prefsPath
	app1.settings.ShowAppRail = false
	app1.Sidebar.HideAutomationWorkspaces = true
	app1.saveAppPreferences()

	app2 := NewApp(store, nil, filepath.Join(t.TempDir(), "layout2.json"))
	app2.PreferencesPath = prefsPath
	app2.LoadAppPreferences()
	if app2.settings.ShowAppRail != false || !app2.Sidebar.HideAutomationWorkspaces {
		t.Fatalf("expected ShowAppRail=false and HideAutomationWorkspaces=true after LoadAppPreferences, got rail=%v hide=%v",
			app2.settings.ShowAppRail, app2.Sidebar.HideAutomationWorkspaces)
	}

	// Verify darwin traffic-light clearance (x >= 76px) on Automations header with RailVisible=true!
	appRailOn := NewApp(store, nil, filepath.Join(t.TempDir(), "layout3.json"))
	defer appRailOn.stopRemoteAutomationsPoller()
	appRailOn.SetActiveSection(apprail.SectionAutomations)

	tester := newAppTester(appRailOn, func() {
		appRailOn.View()
	}, 1100, 720)
	tester.SetTitleBar(ui.TitleBar{Height: 46, Left: 72})
	tester.Frame()

	if runtime.GOOS == "darwin" {
		titleRect, ok := tester.Find("Automations")
		// Note: tester.Find("Automations") matches either the rail button (at y >= 46) or header text (at x >= 76).
		// Check `Refresh automations` in the header bar!
		refreshRect, hasRefresh := tester.Find("Refresh automations")
		if !ok || !hasRefresh || refreshRect.X < 76 {
			t.Fatalf("expected darwin header controls to clear 76px traffic lights, got title=%+v refresh=%+v", titleRect, refreshRect)
		}
	}

	// Switch to Workspaces with ShowAppRail=true: Pair Orca Mobile & Open Settings must live ONLY in the 40px rail (no duplicates in sidebar footer).
	appRailOn.SetActiveSection(apprail.SectionWorkspaces)
	tester.Frame()
	var qrCount, gearCount int
	for _, n := range tester.AccessAll() {
		switch n.Name {
		case "Pair Orca Mobile":
			qrCount++
			if n.Bounds.X >= apprail.RailWidth {
				t.Fatalf("expected Pair Orca Mobile inside 40px rail when ShowAppRail=true, got bounds=%+v", n.Bounds)
			}
		case "Open Settings":
			gearCount++
			if n.Bounds.X >= apprail.RailWidth {
				t.Fatalf("expected Open Settings inside 40px rail when ShowAppRail=true, got bounds=%+v", n.Bounds)
			}
		}
	}
	if qrCount != 1 || gearCount != 1 {
		t.Fatalf("expected exactly 1 Pair Orca Mobile and 1 Open Settings when rail is visible, got qr=%d gear=%d", qrCount, gearCount)
	}

	// Hide App Rail: fallback Pair Orca Mobile & Open Settings appear in sidebar footer.
	appRailOn.settings.ShowAppRail = false
	tester.changed()
	if _, ok := tester.Find("Pair Orca Mobile"); !ok {
		t.Fatal("expected fallback Pair Orca Mobile in sidebar footer when ShowAppRail=false")
	}
	if _, ok := tester.Find("Open Settings"); !ok {
		t.Fatal("expected fallback Open Settings in sidebar footer when ShowAppRail=false")
	}
}

func TestActivityRailAndIndependentPreferences(t *testing.T) {
	dir := t.TempDir()
	app := NewApp(state.NewStore(nil), nil, filepath.Join(dir, "layout.json"))
	app.PreferencesPath = filepath.Join(dir, "preferences.json")
	app.Layout.SidebarCollapsed = true
	tester := newAppTester(app, app.View, 1100, 720)
	for _, label := range []string{"Activity", "Unreads", "Workspaces", "Workspace options", "Hide detached HEAD"} {
		if err := tester.Click(label); err != nil {
			t.Fatalf("%v: %v", err, tester.Texts())
		}
		tester.Frame()
	}
	if app.Layout.SidebarCollapsed || app.Sidebar.Activity || tester.HasText("Activity options") {
		t.Fatal("Workspaces should restore Projects")
	}
	restored := NewApp(state.NewStore(nil), nil, filepath.Join(dir, "other.json"))
	restored.PreferencesPath = app.PreferencesPath
	restored.LoadAppPreferences()
	if !restored.Sidebar.UnreadOnly || !restored.Sidebar.HideDetached || restored.Sidebar.Activity {
		t.Fatalf("unexpected restored preferences %+v", restored.Sidebar.Preferences)
	}
}

func TestSidebarWorkspaceOrigins(t *testing.T) {
	local := &orcarpc.Client{Local: &orcarpc.LocalClient{}, DeviceID: "self"}
	paired := &orcarpc.Client{DeviceID: "self"}
	row := orcarpc.WorktreeInfo{Head: "aabbccdd", CreatorProvenance: &orcarpc.WorkspaceProvenance{Kind: "host"}}
	if w := catalogSpace(row, "", local); w.OtherClient || !w.Detached {
		t.Fatalf("local facts %+v", w)
	}
	if !catalogSpace(row, "", paired).OtherClient {
		t.Fatal("server-created workspace should be foreign on paired client")
	}
	row.CreatorProvenance = &orcarpc.WorkspaceProvenance{Kind: "paired-device", DeviceID: "self"}
	for _, cl := range []*orcarpc.Client{paired, local} {
		if catalogSpace(row, "", cl).OtherClient {
			t.Fatal("own workspace considered foreign")
		}
	}
	row.CreatorProvenance.DeviceID = "elsewhere"
	if !catalogSpace(row, "", paired).OtherClient || !catalogSpace(row, "", local).OtherClient {
		t.Fatal("foreign workspace considered local")
	}
	if w := catalogSpace(orcarpc.WorktreeInfo{}, "", paired); w.Detached || w.OtherClient {
		t.Fatal("absent metadata should not hide offline workspaces")
	}
}
