package main

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/dacsang97/gorca/internal/ui/terminalpane"
	"github.com/egoist/mygo/ui"
)

func TestHelperRestartRecoversWorkspaceAfterFailedStartup(t *testing.T) {
	store := state.NewStore(nil)
	store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: state.RuntimeStatus{
		LastError: "orcad exited with configuration error (code 78)",
	}})
	store.Drain()
	app := shell.NewApp(store, nil, "")
	defer app.SetClient(nil)
	terms := terminalpane.NewManager(nil, terminalpane.ManagerCallbacks{})
	defer terms.CloseAll()
	if _, err := terms.EnsureAttached(t.Context(), "old-terminal", "workspace"); err == nil {
		t.Fatal("expected terminal attach to fail without a runtime client")
	}

	restart := captureHelperWorkspaceRestart(app, "")
	refreshes := make(chan func(), 1)
	app.RefreshVia(func(fn func()) { refreshes <- fn })
	store.SetInvalidate(app.InvalidateViews)
	tester := ui.NewTester(app.View, 1280, 720)
	tester.Frame()
	const startupError = "orcad exited with configuration error (code 78)"
	if !slices.Contains(tester.Texts(), startupError) {
		t.Fatal("fixture must render the failed-startup banner")
	}
	recovered := helperRecoveryClient(t)
	adopted, err := restart.adopt(recovered, terms, state.RuntimeStatus{RuntimeID: recovered.RuntimeID, PID: 123})
	if err != nil || !adopted || app.Client() != recovered {
		t.Fatalf("restarted runtime was not installed into failed local workspace: adopted=%v err=%v", adopted, err)
	}
	runtime := store.Drain().Runtime
	if !runtime.Connected || runtime.LastError != "" || runtime.RuntimeID != recovered.RuntimeID || runtime.PID != 123 {
		t.Fatalf("workspace still shows failed startup after restart: %+v", runtime)
	}
	if _, _, attachError := terms.Status("old-terminal"); attachError != "" {
		t.Fatalf("terminal retry remains blocked by the old connection error: %s", attachError)
	}
	var status orcarpc.StatusResult
	if err := app.Client().Call(t.Context(), "status.get", nil, &status); err != nil || status.RuntimeID != recovered.RuntimeID {
		t.Fatalf("recovered workspace cannot reach the runtime: status=%+v err=%v", status, err)
	}
	select {
	case refresh := <-refreshes:
		refresh()
	default:
		t.Fatal("the restart did not ask for a refresh of the window")
	}
	tester.Frame()
	if slices.Contains(tester.Texts(), startupError) {
		t.Fatal("failed-startup banner remains visible after successful restart")
	}
}

func TestHelperRestartPreservesPairedWorkspace(t *testing.T) {
	for _, connected := range []bool{false, true} {
		t.Run(map[bool]string{false: "failed remote startup", true: "connected remote"}[connected], func(t *testing.T) {
			store := state.NewStore(nil)
			store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: state.RuntimeStatus{BindMode: "paired", RuntimeID: "remote-runtime"}})
			store.Drain()
			app := shell.NewApp(store, nil, "")
			defer app.SetClient(nil)
			var remote *orcarpc.Client
			if connected {
				remote = &orcarpc.Client{RuntimeID: "remote-runtime"}
				app.SetClient(remote)
			}
			restart := captureHelperWorkspaceRestart(app, "saved-server")
			terms := terminalpane.NewManager(nil, terminalpane.ManagerCallbacks{})
			defer terms.CloseAll()
			adopted, err := restart.adopt(&orcarpc.Client{RuntimeID: "local-runtime"}, terms, state.RuntimeStatus{RuntimeID: "local-runtime"})
			if adopted || err != nil || app.Client() != remote || store.Drain().Runtime.RuntimeID != "remote-runtime" {
				t.Fatalf("local helper restart replaced paired workspace: adopted=%v err=%v", adopted, err)
			}
		})
	}
}

func TestHelperRestartCannotOverwriteNewerMachineConnection(t *testing.T) {
	store := state.NewStore(nil)
	app := shell.NewApp(store, nil, "")
	defer app.SetClient(nil)
	restart := captureHelperWorkspaceRestart(app, "")
	nextMachine := &orcarpc.Client{RuntimeID: "newer-machine"}
	app.SetClient(nextMachine)
	terms := terminalpane.NewManager(nil, terminalpane.ManagerCallbacks{})
	defer terms.CloseAll()
	adopted, err := restart.adopt(&orcarpc.Client{RuntimeID: "restarted-local"}, terms, state.RuntimeStatus{})
	if adopted || err == nil || app.Client() != nextMachine {
		t.Fatalf("helper restart stole a newer machine connection: adopted=%v err=%v", adopted, err)
	}
}

func helperRecoveryClient(t *testing.T) *orcarpc.Client {
	t.Helper()
	listener, kind, err := localrpc.Listen(privateTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	const runtimeID, token = "recovered-runtime", "fixture-owner"
	go func() {
		defer close(done)
		_ = localrpc.Serve(ctx, listener, runtimeID, token, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			if req.Method == "status.get" {
				return orcarpc.StatusResult{RuntimeID: runtimeID}, nil
			}
			return nil, &orcarpc.RPCError{Code: "method_not_found", Message: "Unknown method: " + req.Method}
		})
	}()
	t.Cleanup(func() {
		cancel()
		_ = listener.Close()
		<-done
	})
	startedAt, _ := orcad.ProcessStartTimeMS(os.Getpid())
	local, err := orcarpc.NewLocalClientFromMetadata(&orcad.RuntimeMetadata{
		RuntimeID: runtimeID, AuthToken: token, PID: os.Getpid(), StartedAt: startedAt,
		Transports: []orcad.RuntimeTransport{{Kind: kind, Endpoint: listener.Addr().String()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	client := &orcarpc.Client{RuntimeID: runtimeID, Local: local}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// privateTempDir is a temporary folder only its owner can enter, as the folder of a runtime's
// socket is: a socket in a shared-mode folder is refused.
func privateTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}
