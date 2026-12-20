package shell

import (
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui"
)

func TestStartupShowsLocalAndFastPeerBeforeSlowInventories(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	tabs, agents, releaseSlow := make(chan struct{}), make(chan struct{}), make(chan struct{})
	local := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "repo.list":
			return []orcarpc.RepoInfo{{ID: "repo", Name: "Local project"}}, nil
		case "worktree.list":
			return []orcarpc.WorktreeInfo{{ID: "space", RepoID: "repo", Name: "Local space"}}, nil
		case "terminal.list":
			return []orcarpc.TerminalInfo{{Handle: "term_local", WorktreeID: "space"}}, nil
		case "session.tabs.listAll":
			close(tabs)
			<-ctx.Done()
		}
		return nil, &orcarpc.RPCError{Code: "method_not_found", Message: req.Method}
	})
	fast := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "repo.list":
			return []orcarpc.RepoInfo{{ID: "repo", Name: "Fast project"}}, nil
		case "worktree.list":
			return []orcarpc.WorktreeInfo{{ID: "space", RepoID: "repo", Name: "Fast space"}}, nil
		case "worktree.ps":
			close(agents)
			<-ctx.Done()
		}
		return nil, &orcarpc.RPCError{Code: "method_not_found", Message: req.Method}
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.replaceClient(local)
	app.Store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: state.RuntimeStatus{Connected: true}})
	app.Layout.SwitchWorkspace("space")
	app.Layout.Root.Tabs = []splittree.Tab{{ID: "local", Kind: splittree.TabTerminal, TerminalHandle: "term_local", WorktreeID: "space", Title: "Local shell"}}
	attached := make(chan string, 1)
	app.SetTerminalAdapter(TerminalAdapter{Attach: func(_ context.Context, handle, _ string) { attached <- handle }})
	app.ListRemoteServers = func(context.Context) ([]orcarpc.SavedRemoteSummary, error) {
		return []orcarpc.SavedRemoteSummary{{ID: "slow", Name: "Slow peer"}, {ID: "fast", Name: "Fast peer"}}, nil
	}
	slowStarted := make(chan struct{})
	app.LoadMachineCatalog = func(ctx context.Context, id string, publish func(sidebar.MachineCatalog)) error {
		switch id {
		case "fast":
			return ReadMachineCatalog(ctx, fast, id, publish)
		case "slow":
			close(slowStarted)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-releaseSlow:
				return errors.New("peer offline")
			}
		default:
			t.Errorf("probed active machine %q", id)
			return errors.New("unexpected machine")
		}
	}
	redraw := make(chan struct{}, 1)
	app.Invalidate = func() {
		select {
		case redraw <- struct{}{}:
		default:
		}
	}
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	started := time.Now()
	workers.Go(func() { app.WatchMachineCatalogs(ctx) })
	workers.Go(func() { app.RefreshInitialData(ctx) })
	for _, waiting := range []chan struct{}{tabs, slowStarted, agents} {
		select {
		case <-waiting:
		case <-ctx.Done():
			t.Fatal("local refresh and independent remote probes did not make progress")
		}
	}
	select {
	case h := <-attached:
		if h != "term_local" {
			t.Fatalf("attached the wrong saved session: %s", h)
		}
	default:
		t.Fatal("visible terminal waited for all workspaces")
	}
	tester := ui.NewTester(app.View, 1160, 780)
	tester.Frame()
	for _, label := range []string{"Local project", "Fast project", "Slow peer"} {
		if !tester.HasText(label) {
			t.Fatalf("%q missing while tab and agent reads are blocked: %v", label, tester.Texts())
		}
	}
	t.Logf("local and fast remote visible in %v with tab, agent and slow peer requests still blocked", time.Since(started))
	if dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "startup.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}
	close(releaseSlow)
	for app.machineProbeStatus("slow") != "Offline" {
		select {
		case <-ctx.Done():
			t.Fatal("slow peer failure waited for another machine's agent inventory")
		case <-redraw:
		}
	}
	machines := app.machineCatalogsForSidebar(app.Store.Drain())
	if len(machines) != 3 || !machines[0].Active || machines[1].ID != "slow" || machines[2].ID != "fast" || len(machines[2].Spaces) != 1 || machines[2].Spaces[0].Name != "Fast space" {
		t.Fatalf("out-of-order responses changed ownership, order or spaces: %+v", machines)
	}
}

func TestStartupPreservesRestoredSelectionBeforeWorktreeList(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace("saved")
	app.SetMachineClient(nil, MachineActivation{}, nil)
	app.Store.Enqueue(state.Event{Kind: state.EventWorktreesReplaced, Worktrees: []state.Worktree{{ID: "first"}, {ID: "saved"}}})
	if got := app.Store.Drain().ActiveWorktreeID; got != "saved" {
		t.Fatalf("first catalog stole the visible workspace: %q", got)
	}
}

func TestStartupWithNoLocalConnectionStillLoadsPeers(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	app.ListRemoteServers = func(context.Context) ([]orcarpc.SavedRemoteSummary, error) {
		return []orcarpc.SavedRemoteSummary{{ID: "peer", Name: "Build server"}}, nil
	}
	done := make(chan struct{})
	app.LoadMachineCatalog = func(_ context.Context, id string, publish func(sidebar.MachineCatalog)) error {
		if id == "" {
			return errors.New("local runtime offline")
		}
		publish(sidebar.MachineCatalog{Projects: []state.Project{{ID: "repo", Name: "Build project"}}})
		close(done)
		return nil
	}
	var workers sync.WaitGroup
	workers.Go(func() { app.WatchMachineCatalogs(ctx) })
	defer func() { cancel(); workers.Wait() }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("saved machines were gated on a local connection")
	}
	if rows := app.machineCatalogsForSidebar(state.Snapshot{}); len(rows) != 2 || len(rows[1].Projects) != 1 || rows[1].Projects[0].Name != "Build project" {
		t.Fatalf("saved project unreachable after failed local boot: %+v", rows)
	}
}

func TestLateMachineProbeCannotOverwriteActiveCatalog(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{}
	app.machineCatalogs = map[string]sidebar.MachineCatalog{"studio": {ID: "studio", Status: "Loading…"}}
	app.LoadMachineCatalog = func(_ context.Context, id string, publish func(sidebar.MachineCatalog)) error {
		publish(sidebar.MachineCatalog{Projects: []state.Project{{Name: "First"}}})
		app.mu.Lock()
		app.activeMachineID = id
		app.machineCatalogs[id] = sidebar.MachineCatalog{ID: id, Projects: []state.Project{{Name: "Live"}}}
		app.mu.Unlock()
		publish(sidebar.MachineCatalog{Projects: []state.Project{{Name: "Stale"}}, Agents: []*state.AgentItem{{ID: "old"}}})
		return nil
	}
	app.probeMachine(t.Context(), "studio")
	if m := app.machineCatalogs["studio"]; len(m.Projects) != 1 || m.Projects[0].Name != "Live" || len(m.Agents) != 0 {
		t.Fatalf("passive probe overwrote the selected machine: %+v", m)
	}
}
