package shell

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func TestRapidMachineReturnKeepsLatestLayoutPerHost(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, filepath.Join(t.TempDir(), "layout.json"))
	t.Cleanup(app.FlushLayoutSaves)
	selectTab := func(handle string) {
		app.Layout.Lock()
		defer app.Layout.Unlock()
		app.Layout.SwitchWorkspace("shared-space")
		app.Layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: handle}, nil)
	}
	switchTo := func(machine string) {
		app.client = &orcarpc.Client{}
		app.SetMachineClient(nil, MachineActivation{MachineID: machine}, nil)
	}
	selectTab("first")
	switchTo("studio")
	selectTab("remote")
	switchTo("")
	if got, _ := app.activeTabIdentity(); got != "first" {
		t.Fatalf("quick return lost the outgoing tab: %q", got)
	}
	selectTab("latest")
	switchTo("studio")
	if got, _ := app.activeTabIdentity(); got != "remote" {
		t.Fatalf("another machine's layout leaked into this one: %q", got)
	}
	app.FlushLayoutSaves()
	switchTo("")
	if got, _ := app.activeTabIdentity(); got != "latest" {
		t.Fatalf("an older save replaced the last selection: %q", got)
	}
}

// Opening another machine keeps its last known projects and agents in view
// until its own refresh lands, instead of an empty sidebar, and does not
// take its finished agents for newly finished ones.
func TestMachineSwitchKeepsDestinationCatalogUntilRefresh(t *testing.T) {
	store := state.NewStore(nil)
	app := NewApp(store, nil, filepath.Join(t.TempDir(), "gorca-layout.json"))
	t.Cleanup(app.FlushLayoutSaves)
	app.LoadMachineCatalog = func(context.Context, string) (sidebar.MachineCatalog, error) {
		return sidebar.MachineCatalog{}, nil
	}
	store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: []state.AgentItem{
		{ID: "local-agent", Name: "Local agent", TerminalHandle: "term_local", Status: "done"},
	}})
	store.Drain()

	parent := &state.AgentItem{ID: "parent", MachineID: "studio", Name: "Remote review", TerminalHandle: "term_parent", Status: "done", Urgency: state.UrgencyDone, RolledUrgency: state.UrgencyDone}
	child := &state.AgentItem{ID: "child", MachineID: "studio", ParentID: "parent", Name: "Sub agent", TerminalHandle: "term_child", Status: "working", Urgency: state.UrgencyWorking, RolledUrgency: state.UrgencyWorking}
	parent.Children = []*state.AgentItem{child}
	app.mu.Lock()
	app.client = &orcarpc.Client{}
	app.machineOrder = []string{"", "studio"}
	app.machineCatalogs = map[string]sidebar.MachineCatalog{
		"": {Name: "This computer"},
		"studio": {
			ID: "studio", Name: "Studio",
			Projects: []state.Project{{ID: "repo", Name: "Studio project"}},
			Spaces:   []state.Worktree{{ID: "space", RepoID: "repo", Name: "Studio space"}},
			Agents:   []*state.AgentItem{parent},
		},
	}
	app.mu.Unlock()

	app.SetMachineClient(nil, MachineActivation{MachineID: "studio"}, nil)
	app.mu.Lock()
	app.client = &orcarpc.Client{}
	app.mu.Unlock()
	snap := store.Drain()

	if len(snap.Projects) != 1 || snap.Projects[0].Name != "Studio project" || len(snap.Worktrees) != 1 {
		t.Fatalf("switch dropped the destination's known projects: %+v %+v", snap.Projects, snap.Worktrees)
	}
	if len(snap.Agents) != 1 || snap.Agents[0].ID != "parent" || len(snap.Agents[0].Children) != 1 {
		t.Fatalf("switch dropped the destination's known agents: %+v", snap.Agents)
	}
	if snap.ActiveWorktreeID != "" {
		t.Fatalf("the cached spaces chose the active space %q before the machine's refresh", snap.ActiveWorktreeID)
	}
	if snap.Agents[0].Unread {
		t.Fatal("a known finished agent became unread just by opening its machine")
	}
	var studio sidebar.MachineCatalog
	for _, m := range app.machineCatalogsForSidebar(snap) {
		if m.ID == "studio" {
			studio = m
		}
	}
	if !studio.Active || len(studio.Agents) != 1 {
		t.Fatalf("the active machine shows no agents while it refreshes: %+v", studio)
	}

	// The live list then replaces the cached one; an agent it adds that is
	// already done was not seen finishing, so it is not unread either.
	store.Enqueue(state.Event{Kind: state.EventAgentsReplaced, Agents: []state.AgentItem{
		{ID: "parent", MachineID: "studio", Name: "Remote review", TerminalHandle: "term_parent", Status: "done"},
		{ID: "other", MachineID: "studio", Name: "Other", TerminalHandle: "term_other", Status: "done"},
	}})
	snap = store.Drain()
	if len(snap.Agents) != 2 {
		t.Fatalf("live agents did not replace the cached list: %+v", snap.Agents)
	}
	for _, a := range snap.Agents {
		if a.Unread {
			t.Fatalf("agent %q became unread on the first live load after a switch", a.ID)
		}
	}
}
