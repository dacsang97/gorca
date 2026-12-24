package shell

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestRemoteAgentSidebarTitleConsistentBeforeAndAfterClick(t *testing.T) {
	tmp := t.TempDir()
	layoutPath := filepath.Join(tmp, "gorca-layout.json")
	store := state.NewStore(nil)
	app := NewApp(store, nil, layoutPath)
	t.Cleanup(app.FlushLayoutSaves)

	// Persist a custom title on remote machine "rem-custom" BEFORE ever clicking into it.
	customRemoteLayoutPath := machineLayoutPath(layoutPath, "rem-custom")
	customLayout := splittree.NewDefaultLayout()
	customLayout.Root.Tabs = []splittree.Tab{{
		ID:             "orca-t-custom",
		Kind:           splittree.TabTerminal,
		TerminalHandle: "term_custom",
		Title:          "Deploy production cluster",
		CustomTitle:    "Deploy production cluster",
	}}
	if err := customLayout.SaveAtomic(customRemoteLayoutPath); err != nil {
		t.Fatalf("SaveAtomic: %v", err)
	}

	// Simulate WatchMachineCatalogs having probed "rem-1" and "rem-custom" while "This computer" ("") is active.
	app.LoadMachineCatalog = func(context.Context, string, func(sidebar.MachineCatalog)) error { return nil }
	promptAgent := &state.AgentItem{
		ID:             "tab1:tab1",
		MachineID:      "rem-1",
		Name:           "Fix remote agent title mismatch", // derived from WorktreePS Prompt
		Provider:       "claude",
		WorktreeID:     "wt_rem",
		WorktreeName:   "main",
		TerminalHandle: "term_rem_prompt",
		Status:         "working",
		Urgency:        state.UrgencyWorking,
		RolledUrgency:  state.UrgencyWorking,
	}
	hooklessAgent := &state.AgentItem{
		ID:             "tab2:tab2",
		MachineID:      "rem-1",
		Name:           "claude", // ConversationName filtered out "Terminal" / "✳ Claude Code"
		Provider:       "claude",
		WorktreeID:     "wt_rem",
		WorktreeName:   "main",
		TerminalHandle: "term_rem_hookless",
		Status:         "working",
		Urgency:        state.UrgencyWorking,
		RolledUrgency:  state.UrgencyWorking,
	}
	customAgent := &state.AgentItem{
		ID:             "tab3:tab3",
		MachineID:      "rem-custom",
		Name:           "codex",
		Provider:       "codex",
		WorktreeID:     "wt_cust",
		WorktreeName:   "release",
		TerminalHandle: "term_custom",
		Status:         "working",
		Urgency:        state.UrgencyWorking,
		RolledUrgency:  state.UrgencyWorking,
	}

	app.mu.Lock()
	app.activeMachineID = ""
	app.machineOrder = []string{"", "rem-1", "rem-custom"}
	app.machineCatalogs = map[string]sidebar.MachineCatalog{
		"":           {ID: "", Name: "This computer"},
		"rem-1":      {ID: "rem-1", Name: "Build Box", Agents: []*state.AgentItem{promptAgent, hooklessAgent}},
		"rem-custom": {ID: "rem-custom", Name: "Prod Box", Agents: []*state.AgentItem{customAgent}},
	}
	app.mu.Unlock()

	app.Sidebar.SetActivity(true)
	renderSidebar := func(snap state.Snapshot) *appTester {
		return newAppTester(app, func() {
			cb := app.sidebarCallbacks(theme.Dark)
			cb.Snap = func() state.Snapshot { return snap }
			cb.RailVisible = func() bool { return false } // the grouped list also shows agents that run
			sidebar.RenderFull(app.Sidebar, cb)
		}, 300, 700)
	}

	// 1. BEFORE clicking into any remote machine:
	beforeSnap := app.Store.Drain()
	beforeView := renderSidebar(beforeSnap)
	if !beforeView.HasText("Fix remote agent title mismatch") {
		t.Fatalf("before click: missing prompt-derived title: %v", beforeView.Texts())
	}
	if !beforeView.HasText("Deploy production cluster") {
		t.Fatalf("before click: missing persisted custom title from machine layout: %v", beforeView.Texts())
	}
	if beforeView.HasText("Claude Code") || beforeView.HasText("~/project") || beforeView.HasText("Terminal 1") {
		t.Fatalf("before click: leaked non-conversation title: %v", beforeView.Texts())
	}

	// 2. CLICK into remote machine "rem-1": SetMachineClient + session.tabs sync + PTY attach OSC titles!
	remoteClient := &orcarpc.Client{}
	app.mu.Lock()
	app.client = remoteClient
	app.activeMachineID = "rem-1"
	app.mu.Unlock()

	store.Enqueue(state.Event{
		Kind:   state.EventAgentsReplaced,
		Agents: []state.AgentItem{*promptAgent, *hooklessAgent},
	})
	app.applySessionTabsSnapshot("wt_rem", &orcarpc.SessionTabsSnapshot{
		Worktree: "id:wt_rem",
		Tabs: []orcarpc.SessionTabItem{
			{
				Type:     "terminal",
				ID:       "t1",
				Title:    "✳ Claude Code",
				Status:   "ready",
				Terminal: "term_rem_prompt",
				AgentStatus: &orcarpc.SessionTabAgentStatus{
					State:     "working",
					AgentType: "claude",
					Prompt:    "Fix remote agent title mismatch.\nMore context",
				},
			},
			{
				Type:     "terminal",
				ID:       "t2",
				Title:    "~/Documents/Code/nakube",
				Status:   "ready",
				Terminal: "term_rem_hookless",
				AgentStatus: &orcarpc.SessionTabAgentStatus{
					State:     "working",
					AgentType: "claude",
				},
			},
		},
	}, nil)

	// Simulate PTY attach snapshot/OSC emitting identity & cwd titles on click:
	app.UpdateTerminalTitle("term_rem_prompt", "◐ Claude Code")
	app.UpdateTerminalTitle("term_rem_hookless", "✳ Claude Code")

	afterSnap := app.Store.Drain()
	afterView := renderSidebar(afterSnap)
	if !afterView.HasText("Fix remote agent title mismatch") {
		t.Fatalf("after click: prompt title changed unexpectedly: %v", afterView.Texts())
	}
	if afterView.HasText("Claude Code") || afterView.HasText("~/Documents/Code/nakube") {
		t.Fatalf("after click: non-conversation PTY title clobbered agent sidebar row: %v", afterView.Texts())
	}
	if !afterView.HasText("claude") {
		t.Fatalf("after click: hookless agent title changed from 'claude': %v", afterView.Texts())
	}

	// 3. SWITCH BACK to primary machine (""): titles on "rem-1" must remain identical!
	app.SetMachineClient(nil, MachineActivation{}, nil)
	app.mu.Lock()
	app.client = &orcarpc.Client{}
	app.mu.Unlock()
	backSnap := app.Store.Drain()
	backView := renderSidebar(backSnap)
	if !backView.HasText("Fix remote agent title mismatch") {
		t.Fatalf("after switching back: remote prompt title reverted: %v", backView.Texts())
	}
	if backView.HasText("Claude Code") {
		t.Fatalf("after switching back: leaked Claude Code identity title: %v", backView.Texts())
	}
}

func TestLocalHookTitlesUpdateOpenAntigravityTerminalTabs(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, filepath.Join(t.TempDir(), "layout.json"))
	invalidated := 0
	app.Invalidate = func() { invalidated++ }
	app.Layout.ActiveWorkspaceID = "wt-agy"
	app.Layout.Root = &splittree.Node{
		ID:     "leaf-1",
		PaneID: "pane-1",
		Tabs: []splittree.Tab{
			{
				ID:             "tab-agy",
				Kind:           splittree.TabTerminal,
				TerminalHandle: "term_agy_1",
				Title:          "agy --dangerously-skip-permissions",
			},
			{
				ID:             "tab-custom",
				Kind:           splittree.TabTerminal,
				TerminalHandle: "term_agy_2",
				Title:          "My Custom Tab",
				CustomTitle:    "My Custom Tab",
			},
		},
	}

	app.setLocalHookTitles(map[string]string{
		"term_agy_1": "Fix Antigravity chat title",
		"term_agy_2": "Should Not Override Custom",
	})

	if got := app.Layout.Root.Tabs[0].Title; got != "Fix Antigravity chat title" {
		t.Fatalf("open agy tab Title = %q, want %q", got, "Fix Antigravity chat title")
	}
	if got := app.Layout.Root.Tabs[0].GeneratedTitle; got != "Fix Antigravity chat title" {
		t.Fatalf("open agy tab GeneratedTitle = %q, want %q", got, "Fix Antigravity chat title")
	}
	if got := app.Layout.Root.Tabs[1].Title; got != "My Custom Tab" {
		t.Fatalf("custom-titled tab was overwritten: %q", got)
	}
	if invalidated == 0 {
		t.Fatalf("expected Invalidate() to be called when tab title updated")
	}
}

func TestTerminalSnapshotReplacesPreviousAgentTitle(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt")
	const handle = "term_shared"
	apply := func(agent, oscTitle string) {
		t.Helper()
		app.applySessionTabsSnapshot("wt", &orcarpc.SessionTabsSnapshot{
			Worktree: "wt",
			Tabs: []orcarpc.SessionTabItem{{
				ID: "tab", Type: "terminal", Status: "ready", Terminal: handle, Title: oscTitle,
				AgentStatus: &orcarpc.SessionTabAgentStatus{AgentType: agent, State: "done"},
			}},
		}, nil)
	}
	check := func(agent, title string) {
		t.Helper()
		if tab := app.Layout.Root.Tabs[0]; tab.Agent != agent || tab.Title != title {
			t.Fatalf("terminal displays %q / %q, want %q / %q", tab.Agent, tab.Title, agent, title)
		}
		app.touch()
		sb := app.sidebarCallbacks(theme.Dark)
		if got := sb.TerminalTitle(handle); got != title {
			t.Fatalf("Agent sidebar title = %q, want %q", got, title)
		}
	}

	app.setLocalHookTitles(map[string]string{handle: "Original task"})
	apply("codex", "Codex")
	check("codex", "Original task")
	app.setLocalHookTitles(nil)
	apply("claude", "✳ Review the migration")
	check("claude", "Review the migration")
	app.setLocalHookTitles(map[string]string{handle: "Check the migration plan"})
	apply("claude", "Claude Code")
	check("claude", "Check the migration plan")
}

func TestTerminalTitleClearsWhenAgentExitsOrSessionChanges(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("wt")
	const handle = "term_switch_work"
	apply := func(oscTitle string, status *orcarpc.SessionTabAgentStatus) {
		t.Helper()
		app.applySessionTabsSnapshot("wt", &orcarpc.SessionTabsSnapshot{
			Worktree: "wt",
			Tabs: []orcarpc.SessionTabItem{{
				ID:          "tab",
				Type:        "terminal",
				Status:      "ready",
				Terminal:    handle,
				Title:       oscTitle,
				LaunchAgent: "claude",
				AgentStatus: status,
			}},
		}, nil)
	}

	app.setLocalHookTitles(map[string]string{handle: "Old Claude task"})
	apply("Claude Code", &orcarpc.SessionTabAgentStatus{AgentType: "claude", State: "working"})
	if tab := app.Layout.Root.Tabs[0]; tab.Title != "Old Claude task" || tab.GeneratedTitle != "Old Claude task" {
		t.Fatalf("initial tab = %+v", tab)
	}

	// Exiting the agent back to the shell must drop the old task title even when LaunchAgent is set.
	app.applyLocalHookTitles(map[string]string{}, true)
	apply("zsh", nil)
	if tab := app.Layout.Root.Tabs[0]; tab.Title != "zsh" || tab.GeneratedTitle != "" {
		t.Fatalf("stale task title survived agent exit: %+v", tab)
	}

	// Live OSC updates from new non-agent work must apply once GeneratedTitle is cleared.
	app.UpdateTerminalTitle(handle, "vim main.go")
	if tab := app.Layout.Root.Tabs[0]; tab.Title != "vim main.go" {
		t.Fatalf("live OSC title blocked after exit: %+v", tab)
	}

	// Starting a new session with the same provider clears the old hook title before the next prompt.
	app.applyLocalHookTitles(map[string]string{handle: "New task"}, true)
	apply("Claude Code", &orcarpc.SessionTabAgentStatus{AgentType: "claude", State: "working"})
	if tab := app.Layout.Root.Tabs[0]; tab.Title != "New task" || tab.GeneratedTitle != "New task" {
		t.Fatalf("expected new task title, got %+v", tab)
	}
	app.applyLocalHookTitles(map[string]string{}, true)
	apply("Claude Code", &orcarpc.SessionTabAgentStatus{AgentType: "claude", State: "working"})
	if tab := app.Layout.Root.Tabs[0]; tab.Title != "Claude Code" || tab.GeneratedTitle != "" {
		t.Fatalf("old task title leaked across session reset: %+v", tab)
	}
}
