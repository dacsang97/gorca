package shell

import (
	"fmt"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// workingApp is a window with several workspaces and agents, two panes of
// terminals and both sidebars.
func workingApp(t *testing.T) (*App, []state.AgentItem) {
	store := state.NewStore(nil)
	projects := []state.Project{{ID: "p1", Name: "Orbit", Path: "/repos/orbit"}}
	var worktrees []state.Worktree
	var agents []state.AgentItem
	for i := range 8 {
		id := fmt.Sprintf("wt%d", i)
		worktrees = append(worktrees, state.Worktree{ID: id, RepoID: "p1", Name: "Space " + id, Branch: "feat/" + id, Path: "/repos/" + id})
		agents = append(agents, state.AgentItem{ID: "agent-" + id, WorktreeID: id, TerminalHandle: "pty-" + id, Provider: "claude", Name: "Task " + id, Status: "working"})
	}
	store.Enqueue(state.Event{Kind: state.EventProjectsReplaced, Projects: projects})
	store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: worktrees})
	store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: agents})
	app := NewApp(store, nil, "")
	t.Cleanup(app.stopRemoteAutomationsPoller)
	app.Layout.SwitchWorkspace("wt0")
	first := app.Layout.FocusedPaneID
	app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, Title: "Left", TerminalHandle: "pty-wt0", WorktreeID: "wt0"}, nil)
	app.Layout.SplitPane(first, splittree.AxisHorizontal, splittree.Tab{Kind: splittree.TabTerminal, Title: "Right", TerminalHandle: "pty-right", WorktreeID: "wt0"})
	app.Layout.RightPanelVisible = true
	return app, agents
}

func TestRefreshWithoutAChangeBuildsNothing(t *testing.T) {
	app, _ := workingApp(t)
	queued := make(chan func(), 16)
	app.PostUI = func(fn func()) { queued <- fn }
	tester := newAppTester(app, app.View, 1440, 900)
	for _, section := range []string{apprail.SectionWorkspaces, apprail.SectionAutomations, apprail.SectionSettings, apprail.SectionWorkspaces} {
		app.SetActiveSection(section)
		tester.changed()
		// Advancing the animation clock doesn't complete the initial catalog read.
		if section == apprail.SectionAutomations {
			deadline := time.After(3 * time.Second)
			for app.Automations.CatalogLoading {
				select {
				case fn := <-queued:
					fn()
					tester.Frame()
				case <-deadline:
					t.Fatal("automation catalog did not settle")
				}
			}
		}
		tester.Advance(time.Second)
		before := tester.Stats()
		for range 5 {
			tester.changed()
		}
		if after := tester.Stats(); after.Made != before.Made {
			t.Errorf("%s: refreshes that change nothing made %d elements", section, after.Made-before.Made)
		}
	}
	tester.checkRetained(t)
}

func TestAnAgentsChangeLeavesTheWorkbenchAlone(t *testing.T) {
	app, agents := workingApp(t)
	panes := 0
	app.SetTerminalAdapter(TerminalAdapter{Render: func(string, TerminalViewProps) { panes++ }})
	tester := newAppTester(app, app.View, 1440, 900)
	tester.Advance(time.Second)
	if panes != 2 {
		t.Fatalf("the window made %d terminals, want 2", panes)
	}
	made := tester.Stats().Made
	agents[3].Status = "done"
	app.Store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: agents})
	tester.Frame()
	tester.Advance(time.Second)
	if panes != 2 {
		t.Errorf("an agent's change remade the terminals: %d made", panes)
	}
	if n := tester.Stats().Made - made; n > 10 {
		t.Errorf("an agent's change made %d elements, want those of its own mark at most", n)
	}
	// The other agents still work: their marks turn as they paint, and nothing else runs.
	before := tester.Stats()
	tester.Advance(time.Second)
	after := tester.Stats()
	if after.Made != before.Made || after.Measured != before.Measured || after.Bindings != before.Bindings {
		t.Errorf("a second of working agents made %d elements, measured %d and ran %d bindings",
			after.Made-before.Made, after.Measured-before.Measured, after.Bindings-before.Bindings)
	}
	tester.checkRetained(t)
}
