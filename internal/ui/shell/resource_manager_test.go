package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func TestResourceTerminalFocusesHiddenSplitLeafInOtherWorkspace(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("current")
	const target = "other"
	parent := &orcarpc.TerminalParentLayout{ActiveLeafID: "left", Root: &orcarpc.TerminalLayoutNode{
		Type: "split", Direction: "horizontal",
		First:  &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "left"},
		Second: &orcarpc.TerminalLayoutNode{Type: "leaf", LeafID: "right"},
	}}
	app.applySessionTabsSnapshot(target, &orcarpc.SessionTabsSnapshot{
		Worktree: target, ActiveTabID: "browser",
		Tabs: []orcarpc.SessionTabItem{
			{Type: "browser", ID: "browser", IsActive: true},
			{Type: "terminal", ID: "tab", ParentTabID: "tab", LeafID: "left", ParentLayout: parent, Terminal: "term_left", Status: "ready"},
			{Type: "terminal", ID: "tab::right", ParentTabID: "tab", LeafID: "right", ParentLayout: parent, Terminal: "term_right", Status: "ready", IncarnationID: "right-live"},
		},
	}, nil)

	term := orcarpc.TerminalInfo{Handle: "term_right", WorktreeID: target, LeafID: "right", IncarnationID: "right-live"}
	selection := resourceTabTarget{kind: splittree.TabTerminal, term: &term}
	if app.focusResourceTab("current", selection, false) {
		t.Fatal("focused a terminal outside the requested worktree")
	}
	if !app.focusResourceTab(target, selection, false) {
		t.Fatal("the live leaf of an inactive split was not selectable")
	}
	if got := app.Layout.ActiveWorkspaceID; got != target {
		t.Fatalf("active workspace = %q, want %q", got, target)
	}
	pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
	if pane == nil || pane.Tabs[pane.ActiveTab].TerminalHandle != term.Handle {
		t.Fatalf("focus did not reach the requested split leaf: %+v", pane)
	}
	if !app.Layout.Root.IsSplit {
		t.Fatal("focusing a hidden split leaf discarded the sibling pane")
	}
}

func TestResourceBrowserReturnsToLocalAndSelectsExistingTab(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	local := app.Layout
	local.SwitchWorkspace("native")
	const url = "https://example.test"
	local.Root.Tabs = []splittree.Tab{
		{ID: "browser-left", Kind: splittree.TabBrowser, WorktreeID: "native", URL: url},
	}
	paneID, ok := local.SplitPane(local.FocusedPaneID, splittree.AxisHorizontal,
		splittree.Tab{ID: "browser-right", Kind: splittree.TabBrowser, WorktreeID: "native", URL: url})
	if !ok {
		t.Fatal("could not create the local browser split")
	}
	pane := local.FindPane(paneID)
	browserID := pane.Tabs[0].ID
	pane.Tabs = append(pane.Tabs, splittree.Tab{ID: "chat", Kind: splittree.TabChat, WorktreeID: "native", SessionID: "existing-session"})
	pane.ActiveTab = 1
	local.SwitchWorkspace("other")
	app.Layout = splittree.NewDefaultLayout()
	app.Layout.SwitchWorkspace("remote-space")
	app.activeMachineID = "remote"

	var handoff MachineActivation
	app.OnActivateMachine = func(request MachineActivation) { handoff = request }
	var browser sidebar.ResourceSurface
	for _, surface := range resourceSurfaces(local) {
		if surface.TabID == browserID {
			browser = surface
		}
	}
	if browser.WorktreeID != "native" || browser.PaneID != paneID {
		t.Fatalf("inactive local browser missing its destination: %+v", browser)
	}
	app.openResourceSurface(browser)
	if handoff.MachineID != "" || handoff.After == nil || app.Layout.ActiveWorkspaceID != "remote-space" {
		t.Fatalf("click did not wait for a local machine handoff: %+v", handoff)
	}
	app.Layout, app.activeMachineID = local, ""
	handoff.After()
	if local.ActiveWorkspaceID != "native" || local.FocusedPaneID != paneID || pane.Tabs[pane.ActiveTab].ID != browserID {
		t.Fatalf("wrong existing browser selected: workspace=%q pane=%q tab=%+v", local.ActiveWorkspaceID, local.FocusedPaneID, pane.Tabs[pane.ActiveTab])
	}
	app.openResourceSurface(sidebar.ResourceSurface{WorktreeID: "native", PaneID: paneID, TabID: "chat", Kind: "chat", SessionID: "existing-session"})
	if got := pane.Tabs[pane.ActiveTab].SessionID; got != "existing-session" {
		t.Fatalf("focused chat session = %q", got)
	}
	local.CloseTab(paneID, 0)
	local.SwitchWorkspace("other")
	app.openResourceSurface(browser)
	if local.ActiveWorkspaceID != "other" || len(pane.Tabs) != 1 || pane.Tabs[0].ID != "chat" {
		t.Fatal("stale resource navigated to a different tab or recreated the closed browser")
	}
}

func TestResourcePTYRejectsStaleIncarnation(t *testing.T) {
	row := orcarpc.ResourcePTY{ID: "term_shared", WorktreeID: "local", Incarnation: "old"}
	term := &orcarpc.TerminalInfo{Handle: row.ID, WorktreeID: row.WorktreeID, IncarnationID: "new"}
	if resourcePTYMatches(row, term) {
		t.Fatal("a recycled handle selected a different terminal incarnation")
	}
	term.IncarnationID = row.Incarnation
	term.WorktreeID = "different"
	if resourcePTYMatches(row, term) {
		t.Fatal("an exact handle could bypass worktree identity")
	}
	term.WorktreeID = row.WorktreeID
	if !resourcePTYMatches(row, term) {
		t.Fatal("matching live terminal did not verify")
	}
}
