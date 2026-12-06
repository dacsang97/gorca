package shell

import (
	"context"
	"errors"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
)

func TestMachineCatalogRefreshPreservesOfflineSpacesAndActiveOwnership(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{}
	app.ListRemoteServers = func(context.Context) ([]orcarpc.SavedRemoteSummary, error) {
		return []orcarpc.SavedRemoteSummary{{ID: "studio", Name: "Studio"}}, nil
	}
	offline := false
	app.LoadMachineCatalog = func(_ context.Context, id string) (sidebar.MachineCatalog, error) {
		if id != "studio" {
			t.Error("a passive probe must not replace the active catalog")
			return sidebar.MachineCatalog{}, errors.New("wrong machine")
		}
		if offline {
			return sidebar.MachineCatalog{}, errors.New("offline")
		}
		return sidebar.MachineCatalog{Projects: []state.Project{{ID: "repo", Name: "Studio project"}}, Spaces: []state.Worktree{{ID: "space", RepoID: "repo", Name: "Studio space"}}}, nil
	}
	snap := state.Snapshot{Runtime: state.RuntimeStatus{Connected: true}, Projects: []state.Project{{ID: "repo", Name: "Local project"}}}
	app.refreshMachineCatalogs(t.Context())
	machines := app.machineCatalogsForSidebar(snap)
	if len(machines) != 2 || !machines[0].Active || machines[0].Projects[0].Name != "Local project" || machines[1].Active || len(machines[1].Spaces) != 1 {
		t.Fatalf("incorrect independent machine catalogs: %+v", machines)
	}
	if got := app.machineProbeStatus("studio"); got != "" {
		t.Fatalf("Settings should see the inactive machine as reachable after the probe: %q", got)
	}
	offline = true
	app.refreshMachineCatalogs(t.Context())
	machines = app.machineCatalogsForSidebar(snap)
	if machines[1].Status != "Offline" || len(machines[1].Spaces) != 1 || machines[1].Spaces[0].Name != "Studio space" {
		t.Fatalf("offline refresh dropped the last known catalog: %+v", machines[1])
	}
	if got := app.machineProbeStatus("studio"); got != "Offline" {
		t.Fatalf("Settings should see the failed probe: %q", got)
	}
	app.OnSwitchRemote = func(id string) { t.Fatalf("retrying a background machine switched to %q", id) }
	app.retryMachineConnection("studio")
	select {
	case <-app.machineRefresh:
	default:
		t.Fatal("retry did not wake the machine catalog probe")
	}
	offline = false
	app.refreshMachineCatalogs(t.Context())
	if got := app.machineProbeStatus("studio"); got != "" {
		t.Fatalf("a successful retry should make the peer available: %q", got)
	}
	var machineID, spaceID string
	app.OnActivateMachine = func(machine, space string, _ *state.Project, _ func()) { machineID, spaceID = machine, space }
	app.selectMachineSpace("studio", machines[1].Spaces[0])
	if machineID != "studio" || spaceID != "space" {
		t.Fatalf("Space activation targeted the wrong machine: %q %q", machineID, spaceID)
	}
}

func TestRemoteAgentOpensOnlyAfterItsMachineIsSelected(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	var after func()
	app.OnActivateMachine = func(machine, space string, _ *state.Project, done func()) {
		if machine != "studio" || space != "studio-space" {
			t.Fatalf("agent targeted the wrong machine or space: %q %q", machine, space)
		}
		after = done
	}
	handle := ""
	app.SetTerminalAdapter(TerminalAdapter{Attach: func(_ context.Context, h, _ string) { handle = h }})
	app.jumpToAgent(&state.AgentItem{MachineID: "studio", WorktreeID: "studio-space", TerminalHandle: "remote-handle"})
	if after == nil || handle != "" {
		t.Fatalf("agent attached before the machine was ready: %q", handle)
	}
	app.Layout.SwitchWorkspace("studio-space")
	after()
	if handle != "remote-handle" {
		t.Fatalf("machine switch did not open the selected agent: %q", handle)
	}
}
