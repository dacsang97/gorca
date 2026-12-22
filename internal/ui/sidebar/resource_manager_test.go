package sidebar

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSidebarResourceManager(t *testing.T) {
	s := NewState()
	var action string
	var scope orcarpc.EndResourcePTYs
	cb := Callbacks{
		Palette: theme.Dark, RailVisible: rx.Const(true), CanRestartDaemon: rx.Const(true),
		LoadResources: func(_ bool, done func(ResourceSnapshot, error)) {
			done(ResourceSnapshot{ResourceUsage: orcarpc.ResourceUsage{DaemonRSSKiB: 10240, PTYs: []orcarpc.ResourcePTY{
				{ID: "term_1", Incarnation: "first", Title: "Build terminal", Orphan: true},
				{ID: "term_2", Incarnation: "second", Title: "Workspace terminal"},
			}}}, nil)
		},
		RunResourceAction: func(name, _ string, ptys orcarpc.EndResourcePTYs, done func(error)) {
			action, scope = name, ptys
			done(nil)
		},
	}
	tester := newTester(t, func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(240), style.Height(style.Fill)).Children(func() { Render(s, nil, withSnap(state.Snapshot{}, cb)) })
		})
	}, 870, 620)
	click := func(name string) {
		t.Helper()
		if err := tester.Click(name); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	click("Resource Manager")
	if !tester.HasText("10 MB") {
		t.Fatal("resources did not show resident memory")
	}
	click("PTYs")
	if !tester.HasText("Workspace terminal") {
		t.Fatal("PTY inventory omitted a running workspace terminal")
	}
	click("Cleanup")
	click("End all")
	if action != "" {
		t.Fatal("cleanup ran without confirmation")
	}
	click("Confirm")
	if action != "orphans" || !scope.OrphansOnly || len(scope.PTYs) != 1 || scope.PTYs[0].ID != "term_1" || scope.PTYs[0].Incarnation != "first" {
		t.Fatalf("orphan cleanup selected the wrong terminals: %q %+v", action, scope)
	}
	if !s.resources.open.Peek() {
		click("Resource Manager")
	}
	click("More actions")
	click("Restart local daemon…")
	click("Cancel")
	if action != "orphans" {
		t.Fatal("cancel restarted the daemon")
	}
	if !s.resources.open.Peek() {
		click("Resource Manager")
	}
	click("More actions")
	click("Kill all sessions…")
	click("Confirm")
	if action != "all" || !scope.All {
		t.Fatalf("confirmed kill all did not target all local sessions: %q %+v", action, scope)
	}
	if !s.resources.open.Peek() {
		click("Resource Manager")
	}
	click("More actions")
	click("Restart local daemon…")
	click("Confirm")
	if action != "restart" {
		t.Fatalf("confirmed restart requested %q", action)
	}
}

func TestSidebarResourceMachinePickerFollowsAndPins(t *testing.T) {
	s := NewState()
	var loaded string
	var pending func(ResourceSnapshot, error)
	cb := Callbacks{
		Palette: theme.Dark, RailVisible: rx.Const(true),
		Machines:            rx.Const([]MachineCatalog{{Name: "Local"}, {ID: "studio", Name: "Studio", Active: true, Status: "Connected"}, {ID: "offline", Name: "Offline Host", Status: "Offline"}}),
		LoadResources:       func(_ bool, done func(ResourceSnapshot, error)) { loaded = "local"; done(ResourceSnapshot{}, nil) },
		LoadRemoteResources: func(id string, done func(ResourceSnapshot, error)) { loaded, pending = id, done },
	}
	tester := newTester(t, func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Justify(style.End)).Children(func() {
			renderSidebarFooter(s, state.Snapshot{}, cb)
			renderResourceConfirmation(&s.resources, theme.Dark, cb)
		})
	}, 820, 700)
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	click("Resource Manager")
	if loaded != "studio" {
		t.Fatalf("follow loaded %q", loaded)
	}
	click("Resource machine")
	if tester.HasText("Offline Host") {
		t.Fatal("picker offered an offline machine")
	}
	click("Local machine")
	if loaded != "local" {
		t.Fatalf("pin loaded %q", loaded)
	}
	pending(ResourceSnapshot{ResourceUsage: orcarpc.ResourceUsage{DaemonRSSKiB: 999 << 10}}, nil)
	tester.Frame()
	if tester.HasText("999 MB") {
		t.Fatal("late remote reply replaced pinned local data")
	}
	click("Resource machine")
	click("Studio")
	pending(ResourceSnapshot{}, nil)
	tester.Frame()
	click("PTYs")
	click("Show local machine")
	if loaded != "local" {
		t.Fatalf("PTYs local gate loaded %q", loaded)
	}
}

func TestSidebarResourceTreeGroupsAndRevealsExactTargets(t *testing.T) {
	s := NewState()
	cpu := 3.0
	report := ResourceSnapshot{
		ResourceUsage: orcarpc.ResourceUsage{
			TotalMemoryKiB: 16 * 1024 * 1024,
			Processes:      []orcarpc.ResourceProcess{{Title: "Orcad", RSSKiB: 420 * 1024}},
			PTYs: []orcarpc.ResourcePTY{
				{ID: "term_build", Incarnation: "build-live", WorktreeID: "wt_app", Title: "Build terminal", RSSKiB: 20 * 1024, CPUPercent: &cpu, Agent: "claude"},
				{ID: "term_test", WorktreeID: "wt_other", Title: "Test terminal", RSSKiB: 10 * 1024},
			},
		},
		Projects: map[string]ResourceProject{
			"wt_app":   {ProjectID: "repo_app", ProjectName: "App project", WorktreeName: "Feature space"},
			"wt_other": {ProjectID: "repo_other", ProjectName: "Other project", WorktreeName: "Main space"},
		},
		Surfaces: []ResourceSurface{{WorktreeID: "wt_app", TabID: "browser-1", PaneID: "pane-2", Title: "GitHub · Pull requests", Kind: "browser"}},
	}
	var term, pane, tab string
	cb := Callbacks{
		Palette: theme.Dark, RailVisible: rx.Const(true),
		LoadResources:         func(_ bool, done func(ResourceSnapshot, error)) { done(report, nil) },
		OnOpenResourcePTY:     func(row orcarpc.ResourcePTY) { term = row.ID },
		OnOpenResourceSurface: func(row ResourceSurface) { pane, tab = row.PaneID, row.TabID },
	}
	tester := newTester(t, func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(226), style.Height(style.Fill)).Children(func() { Render(s, nil, withSnap(state.Snapshot{}, cb)) })
		})
	}, 520, 680)
	click := func(name string) {
		t.Helper()
		if err := tester.Click(name); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	click("Resource Manager")
	for _, name := range []string{"App project", "Feature space", "Other project", "Orcad", "3%", "/ 16 GB"} {
		if !tester.HasText(name) {
			t.Fatalf("resource manager missing %q", name)
		}
	}
	click("Sort by Mem")
	rows := tester.Texts()
	other, app := slices.Index(rows, "Other project"), slices.Index(rows, "App project")
	if other < 0 || app < 0 || other >= app {
		t.Fatalf("ascending memory sort should show the smaller project first, got %v", rows)
	}
	click("Collapse App project")
	if tester.HasText("Build terminal") || !tester.HasText("GOrca") {
		t.Fatal("collapsing a project must not hide GOrca or show the project's terminals")
	}
	click("Expand App project")
	if err := tester.Click("Open Test terminal"); err == nil {
		t.Fatal("offered a navigation action for a PTY without a verified incarnation")
	}
	click("Open GitHub · Pull requests")
	if pane != "pane-2" || tab != "browser-1" {
		t.Fatalf("revealed wrong browser tab: %q/%q", pane, tab)
	}
	click("Resource Manager")
	click("PTYs")
	click("Open Build terminal")
	if term != "term_build" {
		t.Fatalf("revealed wrong terminal: %q", term)
	}
}
