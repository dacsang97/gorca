package shell

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestPeekAgentSameHostAndDismissRestoresFocus(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	active := &orcarpc.Client{Mux: &orcarpc.TerminalMultiplexer{}}
	app.mu.Lock()
	app.client, app.activeMachineID = active, ""
	app.mu.Unlock()

	var (
		mu       sync.Mutex
		opened   []string
		ownFlags []bool
		closed   atomic.Int32
	)
	ready := make(chan struct{}, 2)
	app.SetTerminalAdapter(TerminalAdapter{
		OpenPeek: func(_ context.Context, cl *orcarpc.Client, ownClient bool, machineID, handle string, _ func()) (func(theme.Palette), func(), error) {
			if cl != active {
				t.Errorf("same-host peek did not reuse active client")
			}
			mu.Lock()
			opened = append(opened, machineID+":"+handle)
			ownFlags = append(ownFlags, ownClient)
			mu.Unlock()
			ready <- struct{}{}
			return func(theme.Palette) {}, func() { closed.Add(1) }, nil
		},
	})

	app.peekAgent(&state.AgentItem{ID: "ag1", Name: "Worker 1", TerminalHandle: "term-1", MachineID: ""})
	if !app.peek.open.Peek() {
		t.Fatal("peek overlay did not open")
	}
	select {
	case <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for peek attach")
	}
	waitPeekSettled(t, app)

	mu.Lock()
	if len(opened) != 1 || opened[0] != ":term-1" || ownFlags[0] {
		mu.Unlock()
		t.Fatalf("unexpected open state: opened=%v own=%v", opened, ownFlags)
	}
	mu.Unlock()

	app.dismissPeek()
	if app.peek.open.Peek() {
		t.Fatal("peek overlay remained open after dismiss")
	}
	if !app.workbenchFocus.Peek() {
		t.Fatal("dismissPeek did not restore workbench focus")
	}
	deadline := time.Now().Add(2 * time.Second)
	for closed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if closed.Load() != 1 {
		t.Fatalf("closed=%d, want 1", closed.Load())
	}
}

func TestPeekAgentCrossHostUsesScopedClientAndJumpSkipsFocusRestore(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	active := &orcarpc.Client{Mux: &orcarpc.TerminalMultiplexer{}}
	remote := &orcarpc.Client{Mux: &orcarpc.TerminalMultiplexer{}}
	app.mu.Lock()
	app.client, app.activeMachineID = active, "local"
	app.mu.Unlock()

	var connectedID string
	app.ConnectMachine = func(_ context.Context, id string) (*orcarpc.Client, error) {
		connectedID = id
		return remote, nil
	}

	var (
		gotClient *orcarpc.Client
		gotOwn    bool
		closed    atomic.Int32
		jumped    *state.AgentItem
	)
	ready := make(chan struct{}, 1)
	app.SetTerminalAdapter(TerminalAdapter{
		OpenPeek: func(_ context.Context, cl *orcarpc.Client, ownClient bool, _, _ string, _ func()) (func(theme.Palette), func(), error) {
			gotClient, gotOwn = cl, ownClient
			ready <- struct{}{}
			return func(theme.Palette) {}, func() { closed.Add(1) }, nil
		},
	})
	app.OnActivateMachine = func(m MachineActivation) {
		jumped = m.Agent
	}

	ag := &state.AgentItem{ID: "ag-remote", Name: "Remote Worker", TerminalHandle: "term-r", MachineID: "studio", WorktreeID: "wt-r"}
	app.peekAgent(ag)
	select {
	case <-ready:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cross-host peek attach")
	}
	waitPeekSettled(t, app)

	if connectedID != "studio" || gotClient != remote || !gotOwn {
		t.Fatalf("cross-host peek wrong client: connectedID=%q own=%v sameAsRemote=%v", connectedID, gotOwn, gotClient == remote)
	}
	if app.shownMachine() != "local" {
		t.Fatalf("peek switched active machine to %q", app.shownMachine())
	}

	app.workbenchFocus.Set(false)
	app.jumpFromPeek()
	if app.peek.open.Peek() {
		t.Fatal("peek remained open after jumpFromPeek")
	}
	if app.workbenchFocus.Peek() {
		t.Fatal("jumpFromPeek should not restore focus to the previous pane")
	}
	if jumped == nil || jumped.ID != "ag-remote" {
		t.Fatalf("jumpFromPeek did not navigate to remote agent: %+v", jumped)
	}
}

func TestPeekAgentDiscardsStaleAsyncResultAndSurfacesError(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.mu.Lock()
	app.client, app.activeMachineID = &orcarpc.Client{Mux: &orcarpc.TerminalMultiplexer{}}, ""
	app.mu.Unlock()

	releaseFirst := make(chan struct{})
	firstClosed := make(chan struct{})
	app.SetTerminalAdapter(TerminalAdapter{
		OpenPeek: func(_ context.Context, _ *orcarpc.Client, _ bool, _, handle string, _ func()) (func(theme.Palette), func(), error) {
			if handle == "term-1" {
				<-releaseFirst
				return func(theme.Palette) {}, func() { close(firstClosed) }, nil
			}
			return nil, nil, errors.New("boom")
		},
	})

	app.peekAgent(&state.AgentItem{ID: "ag1", TerminalHandle: "term-1"})
	app.peekAgent(&state.AgentItem{ID: "ag2", TerminalHandle: "term-2"})
	waitPeekSettled(t, app)

	app.peek.mu.Lock()
	errMsg := app.peek.errMsg
	handle := app.peek.handle
	app.peek.mu.Unlock()
	if handle != "term-2" || errMsg != "boom" {
		t.Fatalf("expected second peek error, got handle=%q err=%q", handle, errMsg)
	}

	close(releaseFirst)
	select {
	case <-firstClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("stale peek session was not closed")
	}
}

func waitPeekSettled(t *testing.T, app *App) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.peek.mu.Lock()
		loading := app.peek.loading
		app.peek.mu.Unlock()
		if !loading {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for peek state to settle")
}
