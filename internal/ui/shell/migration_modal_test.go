package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo/ui"
)

func TestStartupCanRestartAnOlderRuntime(t *testing.T) {
	ln, kind, err := localrpc.Listen(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const runtimeID, token = "older-orcad-fixture", "fixture-owner"
	go func() {
		_ = localrpc.Serve(t.Context(), ln, runtimeID, token, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			return nil, &orcarpc.RPCError{Code: "method_not_found", Message: "Unknown method: " + req.Method}
		})
	}()
	t.Cleanup(func() { _ = ln.Close() })
	startedAt, _ := orcad.ProcessStartTimeMS(os.Getpid())
	local, err := orcarpc.NewLocalClientFromMetadata(&orcad.RuntimeMetadata{
		RuntimeID: runtimeID, AuthToken: token, PID: os.Getpid(), StartedAt: startedAt,
		Transports: []orcad.RuntimeTransport{{Kind: kind, Endpoint: ln.Addr().String()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(state.NewStore(nil), nil, "")
	app.replaceClient(&orcarpc.Client{Local: local})
	app.Migration.Open, app.Migration.Required = true, true
	app.settings.CanRestartHelpers = true
	var helperAction string
	app.settings.RunHelperAction = func(action string) { helperAction = action }
	tester := ui.NewTester(app.View, 820, 480)
	if err := tester.Click("Start fresh"); err != nil {
		t.Fatal(err)
	}
	waitMigration(t, func() bool {
		tester.Frame()
		btn, ok := tester.Access("Restart Orcad")
		return ok && !btn.Disabled
	})
	if err := tester.Click("Restart Orcad"); err != nil || helperAction != "restart" || !app.migrationRequired() {
		t.Fatalf("restart should use the existing managed runtime action without bypassing setup: action=%q, err=%v", helperAction, err)
	}
}

const (
	migrationSeed  = `{"schemaVersion":1,"repos":[]}`
	unreadableSeed = `{"schemaVersion":1,"repos":`
)

func TestStartupImportsOrcaWhileOrcaRuns(t *testing.T) {
	app, _, root, lease := newMigrationFixture(t, "", migrationSeed)
	// Check the notice before rendering: a frame hands pending toasts to the UI.
	app.mu.RLock()
	toasts := append([]string(nil), app.pendingToasts...)
	app.mu.RUnlock()
	if len(toasts) != 1 || toasts[0] != orcaImportNotice(true) {
		t.Fatalf("expected one notice pointing to the pairing move, got %q", toasts)
	}
	app.refreshProfilesAndSettings(t.Context(), app.Client())
	app.mu.RLock()
	repeated := len(app.pendingToasts)
	app.mu.RUnlock()
	if repeated != 1 {
		t.Fatalf("the import notice repeated on refresh: %d toasts", repeated)
	}
	tester := ui.NewTester(app.View, 820, 480)
	tester.Frame()
	if tester.HasText("Set up GOrca") {
		t.Fatalf("GOrca asked about importing instead of bringing Orca over: %v", tester.Texts())
	}
	commit, err := profile.ReadMigrationCommit(root)
	if err != nil || commit.CutoverHandedOff {
		t.Fatalf("startup should copy Orca without moving its pairings: %+v, %v", commit, err)
	}
	if err := lease.AssertActive(); err != nil {
		t.Fatalf("importing disturbed the running Orca: %v", err)
	}
	if after, err := os.ReadFile(filepath.Join(os.Getenv("ORCA_USER_DATA_PATH"), "orca-data.json")); err != nil || string(after) != migrationSeed {
		t.Fatalf("importing changed Orca's data: %v", err)
	}
}

func TestReimportAsksToQuitOrcaOnlyToMovePairings(t *testing.T) {
	app, _, root, lease := newMigrationFixture(t, "", migrationSeed)
	app.mu.Lock()
	app.Migration.Open = true
	app.mu.Unlock()
	app.loadMigrationPreview("")
	waitMigration(t, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		return !app.Migration.Loading && app.Migration.Preview != nil && len(app.Migration.Preview.LiveBlockers) == 1
	})
	tester := ui.NewTester(app.View, 820, 600)
	if tester.HasText("Quit Orca to move pairings") {
		t.Fatal("copying the workspace must not require quitting Orca")
	}
	const handoff = "Transfer Mobile & Remote Server pairings to GOrca"
	box, ok := tester.AccessByRole(ui.RoleCheckBox, handoff)
	if !ok || box.Checked {
		t.Fatalf("pairing transfer must be offered but not preselected: %+v", box)
	}
	if err := tester.Click(handoff); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("Quit Orca to move pairings") {
		t.Fatalf("moving pairings while Orca runs must explain why Orca has to quit: %v", tester.Texts())
	}
	if _, ok := tester.Access("Check & import"); !ok {
		t.Fatal("moving pairings while Orca runs should offer Check & import")
	}
	if err := tester.Click(handoff); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Import profile"); err != nil {
		t.Fatal(err)
	}
	waitMigration(t, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		if app.Migration.ActionError != "" {
			t.Fatalf("re-import while Orca runs failed: %s", app.Migration.ActionError)
		}
		return !app.Migration.Open && app.Migration.Action == ""
	})
	if commit, err := profile.ReadMigrationCommit(root); err != nil || commit.CutoverHandedOff {
		t.Fatalf("re-import should not move pairings: %+v, %v", commit, err)
	}
	if err := lease.AssertActive(); err != nil {
		t.Fatalf("re-import disturbed the running Orca: %v", err)
	}
}

func TestStartupFreshProfileAllowsProjectsAndLocalTerminal(t *testing.T) {
	ptyBinary := os.Getenv("GORCA_TEST_RUST_PTY_BIN")
	// Orca data GOrca cannot read stops automatic import and leaves the setup choice to the user.
	app, client, _, lease := newMigrationFixture(t, ptyBinary, unreadableSeed)
	tester := ui.NewTester(app.View, 820, 480)
	if !tester.HasText("Set up GOrca") || !tester.HasText("Could not complete setup") {
		t.Fatalf("an unreadable Orca profile should show setup with the reason: %v", tester.Texts())
	}
	sourceState := filepath.Join(os.Getenv("ORCA_USER_DATA_PATH"), "orca-data.json")
	if err := tester.Click("Start fresh"); err != nil {
		t.Fatal(err)
	}
	waitForCompletedSetup(t, app)
	if err := lease.AssertActive(); err != nil {
		t.Fatalf("start fresh disturbed the source runtime: %v", err)
	}
	if after, err := os.ReadFile(sourceState); err != nil || string(after) != unreadableSeed {
		t.Fatalf("start fresh changed source data: %v", err)
	}
	ctx := t.Context()
	t.Run("TerminalBeforeAddingProject", func(t *testing.T) {
		if ptyBinary == "" {
			t.Skip("set GORCA_TEST_RUST_PTY_BIN to exercise the real native terminal host")
		}
		created := make(chan string, 1)
		app.SetTerminalAdapter(TerminalAdapter{Attach: func(_ context.Context, handle, _ string) { created <- handle }})
		if !app.HandleAppShortcut(ui.Cmd, ui.KeyT) {
			t.Fatal("new terminal shortcut was not available after startup")
		}
		select {
		case handle := <-created:
			t.Cleanup(func() { _ = client.TerminalClose(ctx, handle) })
			info, err := client.TerminalShow(ctx, handle)
			if err != nil {
				t.Fatal(err)
			}
			home, err := os.UserHomeDir()
			if err != nil {
				t.Fatal(err)
			}
			if info.Cwd != home || info.WorktreeID != "" {
				t.Fatalf("new terminal should start in %q with no workspace, got %+v", home, info)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("new terminal was not attached")
		}
	})

	project := t.TempDir()
	app.BrowseFolder = func() (string, error) { return project, nil }
	if !app.HandleAppShortcut(ui.Cmd, ui.KeyO) {
		t.Fatal("open project shortcut was not available after startup")
	}
	waitMigration(t, func() bool {
		repos, err := client.RepoList(ctx)
		return err == nil && len(repos) == 1 && repos[0].Path == project
	})
	if _, err := client.ProfileStartFresh(ctx); err == nil {
		t.Fatal("starting fresh again would replace the existing project catalog")
	} else if rpcErr := new(orcarpc.RPCError); !errors.As(err, &rpcErr) || rpcErr.Code != "profile_already_initialized" {
		t.Fatalf("unexpected repeated start fresh error: %v", err)
	}
}

// newMigrationFixture starts a GOrca runtime on first launch while a simulated Orca keeps running
// on a source profile seeded with seed.
func newMigrationFixture(t *testing.T, ptyBinary, seed string) (*App, *orcarpc.Client, string, *orcad.AccessLease) {
	t.Helper()
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "orca-data.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := paired.LoadOrCreateHostIdentity(source); err != nil {
		t.Fatal(err)
	}
	lease, err := orcad.AcquireProfileStateRuntimeAdmission(source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Release)
	t.Setenv("ORCA_USER_DATA_PATH", source)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "candidate")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	ready := make(migrationReadyWriter, 1)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = orcadserver.RunWithOptions(ctx, root, "", ptyBinary, "", ready, orcadserver.RunOptions{
			AllowDeferredImport: true, PinnedBind: "127.0.0.1", RefusePublic: true, OrcadBinary: os.Getenv("GORCA_TEST_GO_ORCAD_BIN"),
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		if runErr != nil {
			t.Error(runErr)
		}
		if _, err := os.Stat(filepath.Join(root, "native-pty", "host.token")); ptyBinary != "" && err == nil {
			ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
			defer stop()
			host, err := ptyhost.Start(ctx, ptyBinary, filepath.Join(root, "native-pty"))
			if err == nil {
				_, err = ptyhost.RetireIdle(ctx, host, host.Identity())
				_ = host.Close()
			}
			if err != nil {
				t.Errorf("retire fixture PTY: %v", err)
			}
		}
	})
	startup, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	select {
	case <-done:
		t.Fatalf("fixture Orcad stopped before readiness: %v", runErr)
	case <-startup.Done():
		t.Fatalf("fixture Orcad did not report readiness: %v", startup.Err())
	case <-ready:
	}
	meta, err := orcad.ReadRuntimeMetadata(root)
	if err != nil {
		t.Fatal(err)
	}
	local, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	client := &orcarpc.Client{Local: local}
	app := NewApp(state.NewStore(nil), nil, "")
	app.replaceClient(client)
	app.refreshProfilesAndSettings(ctx, client)
	waitMigration(t, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		m := app.Migration
		return !m.Required || (!m.Loading && m.Preview != nil && len(m.Preview.LiveBlockers) == 1)
	})
	return app, client, root, lease
}

// RunWithOptions writes a readiness record once the listeners are running.
// Signal receipt without closing a pipe that the runtime is still writing to.
type migrationReadyWriter chan struct{}

func (w migrationReadyWriter) Write(p []byte) (int, error) {
	select {
	case w <- struct{}{}:
	default:
	}
	return len(p), nil
}

func waitForCompletedSetup(t *testing.T, app *App) {
	t.Helper()
	waitMigration(t, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		if app.Migration.ActionError != "" {
			t.Fatalf("profile setup failed: %s", app.Migration.ActionError)
		}
		return !app.Migration.Required
	})
}

func waitMigration(t *testing.T, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("timed out waiting for migration state")
		}
	}
}
