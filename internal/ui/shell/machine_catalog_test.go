package shell

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func TestMachineCatalogRefreshPreservesOfflineSpacesAndActiveOwnership(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{}
	app.ListRemoteServers = func(context.Context) ([]orcarpc.SavedRemoteSummary, error) {
		return []orcarpc.SavedRemoteSummary{{ID: "studio", Name: "Studio"}}, nil
	}
	offline := false
	app.LoadMachineCatalog = func(_ context.Context, id string, publish func(sidebar.MachineCatalog)) error {
		if id != "studio" {
			t.Error("a passive probe must not replace the active catalog")
			return errors.New("wrong machine")
		}
		if offline {
			return errors.New("offline")
		}
		publish(sidebar.MachineCatalog{Projects: []state.Project{{ID: "repo", Name: "Studio project"}}, Spaces: []state.Worktree{{ID: "space", RepoID: "repo", Name: "Studio space"}}})
		return nil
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
	app.OnActivateMachine = func(request MachineActivation) { machineID, spaceID = request.MachineID, request.SpaceID }
	app.selectMachineSpace("studio", machines[1].Spaces[0])
	if machineID != "studio" || spaceID != "space" {
		t.Fatalf("Space activation targeted the wrong machine: %q %q", machineID, spaceID)
	}
}

func TestRemoteAgentOpensOnlyAfterItsMachineIsSelected(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, filepath.Join(t.TempDir(), "layout.json"))
	layout := splittree.NewDefaultLayout()
	layout.SwitchWorkspace("studio-space")
	layout.OpenOrFocusTab(splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: "previous"}, nil)
	if err := layout.SaveAtomic(machineLayoutPath(app.BaseLayoutPath, "studio")); err != nil {
		t.Fatal(err)
	}
	var request MachineActivation
	app.OnActivateMachine = func(r MachineActivation) { request = r }
	var attached []string
	app.SetTerminalAdapter(TerminalAdapter{Attach: func(_ context.Context, h, _ string) { attached = append(attached, h) }})
	app.jumpToAgent(&state.AgentItem{MachineID: "studio", WorktreeID: "studio-space", TerminalHandle: "remote-handle"})
	if request.MachineID != "studio" || request.SpaceID != "studio-space" || len(attached) != 0 {
		t.Fatalf("agent routed incorrectly or attached before validation: %+v %v", request, attached)
	}
	app.SetMachineClient(nil, request, &orcarpc.WorktreeInfo{ID: "studio-space"})
	if len(attached) != 1 || attached[0] != "remote-handle" {
		t.Fatalf("wrong terminal selection after restore: %v", attached)
	}
	if app.Store.Snapshot().ActiveWorktreeID != "studio-space" || app.Explorer.CurrentWorktreeID() != "studio-space" {
		t.Fatal("restored layout skipped workspace activation")
	}
	app.FlushLayoutSaves()
}

func TestActiveAgentJumpCancelsPendingRemoteSwitch(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	var pending string
	app.OnActivateMachine = func(r MachineActivation) { pending = r.MachineID }
	app.OnCancelMachineSwitch = func() { pending = "" }
	app.jumpToAgent(&state.AgentItem{MachineID: "studio", TerminalHandle: "remote"})
	app.jumpToAgent(&state.AgentItem{TerminalHandle: "local"})
	if handle, _ := app.activeTabIdentity(); pending != "" || handle != "local" {
		t.Fatalf("latest click must keep local terminal selected, pending=%q selected=%q", pending, handle)
	}
}

func TestProjectCheckoutPrefersExactLocationOverSiblingAndSharedSession(t *testing.T) {
	rows := []state.Worktree{
		{ID: "p::/repo-other", RepoID: "p", Path: "/repo-other"},
		{ID: "p::/repo::workspace:session", RepoID: "p", Path: "/repo"},
		{ID: "p::/repo", RepoID: "p", Path: "/repo", IsMain: true},
	}
	for path, want := range map[string]string{"/repo": "p::/repo", "/repo-other": "p::/repo-other", "/alias": "p::/repo"} {
		if wt := projectCheckout(rows, "p", path); wt.ID != want {
			t.Fatalf("open %s selected %s", path, wt.ID)
		}
	}
}
