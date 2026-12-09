package shell

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
)

// A machine's custom name stays in this app's preferences and replaces the
// saved link's name in the sidebar, keeping the saved name for the dialog.
func TestMachineNamesPersistAndRelabelSidebar(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gorca-preferences.json")
	app := NewApp(state.NewStore(nil), nil, "")
	app.PreferencesPath = path
	app.renameMachine("studio", "  Build box ")
	if app.settings.MachineNames["studio"] != "Build box" {
		t.Fatalf("settings not updated: %v", app.settings.MachineNames)
	}

	next := NewApp(state.NewStore(nil), nil, "")
	next.PreferencesPath = path
	next.LoadAppPreferences()
	next.LoadMachineCatalog = func(_ context.Context, _ string) (sidebar.MachineCatalog, error) {
		return sidebar.MachineCatalog{}, nil
	}
	next.machineOrder = []string{"", "studio"}
	next.machineCatalogs = map[string]sidebar.MachineCatalog{
		"":       {Name: "This computer"},
		"studio": {ID: "studio", Name: "Studio"},
	}
	machines := next.machineCatalogsForSidebar(state.Snapshot{})
	if len(machines) != 2 || machines[1].Name != "Build box" || machines[1].SavedName != "Studio" || machines[0].Name != "This computer" {
		t.Fatalf("sidebar machines: %+v", machines)
	}

	next.renameMachine("studio", "")
	if _, ok := next.settings.MachineNames["studio"]; ok {
		t.Fatal("an empty name must restore the saved name")
	}
	if got := next.machineCatalogsForSidebar(state.Snapshot{}); got[1].Name != "Studio" {
		t.Fatalf("reset sidebar name: %q", got[1].Name)
	}
}
