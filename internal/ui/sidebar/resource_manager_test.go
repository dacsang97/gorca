package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestSidebarResourceManager(t *testing.T) {
	s := NewState()
	split := float32(55)
	var action string
	var scope orcarpc.EndResourcePTYs
	cb := Callbacks{
		Palette: theme.Dark, RailVisible: true, CanRestartDaemon: true,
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
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().Children(func() {
			ui.Column(c).Width(240).FillHeight().Children(func() { Render(c, s, state.Snapshot{}, &split, false, cb) })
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
	if !tester.HasText("10.0 MiB") {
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
	if !s.resources.open {
		click("Resource Manager")
	}
	click("More actions")
	click("Restart local daemon…")
	click("Cancel")
	if action != "orphans" {
		t.Fatal("cancel restarted the daemon")
	}
	if !s.resources.open {
		click("Resource Manager")
	}
	click("More actions")
	click("Kill all sessions…")
	click("Confirm")
	if action != "all" || !scope.All {
		t.Fatalf("confirmed kill all did not target all local sessions: %q %+v", action, scope)
	}
	if !s.resources.open {
		click("Resource Manager")
	}
	click("More actions")
	click("Restart local daemon…")
	click("Confirm")
	if action != "restart" {
		t.Fatalf("confirmed restart requested %q", action)
	}
}
