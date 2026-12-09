package shell

import (
	"context"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

// Work on a machine runs on that machine: the open workspace's client for the
// active one, a client of its own for any other, whichever is active.
func TestWithMachineClientRoutesToTheNamedMachine(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	active := &orcarpc.Client{}
	app.mu.Lock()
	app.client, app.activeMachineID = active, "studio"
	app.mu.Unlock()
	var connected []string
	app.ConnectMachine = func(_ context.Context, id string) (*orcarpc.Client, error) {
		connected = append(connected, id)
		return &orcarpc.Client{}, nil
	}

	var used *orcarpc.Client
	run := func(id string) {
		used = nil
		if err := app.withMachineClient(t.Context(), id, func(_ context.Context, cl *orcarpc.Client) error {
			used = cl
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	run("studio")
	if used != active || len(connected) != 0 {
		t.Fatalf("the active machine's work opened another client: %v", connected)
	}
	run("")
	if used == nil || used == active || len(connected) != 1 || connected[0] != "" {
		t.Fatalf("this computer's work ran on the active remote: %v", connected)
	}
	run("laptop")
	if used == active || len(connected) != 2 || connected[1] != "laptop" {
		t.Fatalf("another machine's work ran on the active one: %v", connected)
	}

	// Settings show this computer's runtime while a remote's workspace is open.
	snap := state.Snapshot{Runtime: state.RuntimeStatus{Connected: true, BindMode: "paired", BindHost: "studio.tail"}}
	if rt := app.localRuntimeStatus(snap); rt.BindMode == "paired" || rt.BindHost == "studio.tail" {
		t.Fatalf("Settings were given the remote's runtime: %+v", rt)
	}
	app.mu.Lock()
	app.activeMachineID = ""
	app.mu.Unlock()
	if rt := app.localRuntimeStatus(snap); rt != snap.Runtime {
		t.Fatalf("Settings lost this computer's live runtime: %+v", rt)
	}
}
