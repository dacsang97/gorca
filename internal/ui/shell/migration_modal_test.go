package shell

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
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
	ln, kind, err := localrpc.Listen(privateTempDir(t))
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
	tester := newAppTester(app, app.View, 820, 480)
	if err := tester.Click("Start fresh"); err != nil {
		t.Fatal(err)
	}
	waitMigration(t, func() bool {
		tester.Frame()
		btn, ok := tester.AccessNamed("Restart Orcad")
		return ok && !btn.Disabled
	})
	if err := tester.Click("Restart Orcad"); err != nil || helperAction != "restart" || !app.migrationRequired() {
		t.Fatalf("restart should use the existing managed runtime action without bypassing setup: action=%q, err=%v", helperAction, err)
	}
}

const (
	migrationSeed  = `{"schemaVersion":1,"repos":[]}`
	unreadableSeed = `{"schemaVersion":1,"repos":`

	// Cold import and opening the committed SQLite store are separate stages.
	migrationFixtureStageTimeout = 30 * time.Second
)

func TestStartupTakesOverOrcaWithoutAsking(t *testing.T) {
	app, _, root, _ := newMigrationFixture(t, "", migrationSeed, false)
	// Check the notice before rendering: a frame hands pending toasts to the UI.
	app.mu.RLock()
	toasts := append([]string(nil), app.pendingToasts...)
	app.mu.RUnlock()
	if len(toasts) != 1 || toasts[0] != orcaImportNotice {
		t.Fatalf("expected one notice that the Orca profile arrived, got %q", toasts)
	}
	app.refreshProfilesAndSettings(t.Context(), app.Client())
	app.mu.RLock()
	repeated := len(app.pendingToasts)
	app.mu.RUnlock()
	if repeated != 1 {
		t.Fatalf("the import notice repeated on refresh: %d toasts", repeated)
	}
	tester := newAppTester(app, app.View, 820, 480)
	tester.Frame()
	if tester.HasText("Set up GOrca") || tester.HasText("Quit Orca to finish switching") {
		t.Fatalf("GOrca asked before taking over a closed Orca: %v", tester.Texts())
	}
	commit, err := profile.ReadMigrationCommit(root)
	if err != nil || !commit.CutoverHandedOff {
		t.Fatalf("the default profile should take over Orca's pairings: %+v, %v", commit, err)
	}
}

func TestStartupWaitsForOrcaToQuitThenTakesOver(t *testing.T) {
	app, _, root, lease := newMigrationFixture(t, "", migrationSeed, true)
	tester := newAppTester(app, app.View, 820, 480)
	if !tester.HasText("Quit Orca to finish switching") {
		t.Fatalf("a running Orca should only ask the user to quit it: %v", tester.Texts())
	}
	for _, choice := range []string{"Start fresh", "Import profile", "Check & import"} {
		if _, ok := tester.AccessNamed(choice); ok {
			t.Fatalf("waiting for Orca must not ask about importing, found %q", choice)
		}
	}
	tester.Key(0, ui.KeyEscape)
	if !tester.HasText("Quit Orca to finish switching") || tester.HasText("New tab") {
		t.Fatal("Escape bypassed the Orca handoff")
	}
	if profile.HasCommittedMigration(root) {
		t.Fatal("GOrca took over while Orca was still running")
	}
	lease.Release()
	waitMigrationFor(t, 15*time.Second, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		return !app.Migration.Required
	})
	commit, err := profile.ReadMigrationCommit(root)
	if err != nil || !commit.CutoverHandedOff {
		t.Fatalf("after Orca quit, GOrca should take over its pairings: %+v, %v", commit, err)
	}
	tester.Frame()
	if tester.HasText("Quit Orca to finish switching") {
		t.Fatal("the handoff screen stayed after Orca quit")
	}
}

func TestReimportAsksToQuitOrcaOnlyToMovePairings(t *testing.T) {
	app, _, root, _ := newMigrationFixture(t, "", migrationSeed, false)
	// Orca opens again after GOrca took over.
	lease, err := orcad.AcquireProfileStateRuntimeAdmission(os.Getenv("ORCA_USER_DATA_PATH"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Release)
	app.mu.Lock()
	app.Migration.Open = true
	app.mu.Unlock()
	app.loadMigrationPreview("")
	waitMigration(t, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		return !app.Migration.Loading && app.Migration.Preview != nil && len(app.Migration.Preview.LiveBlockers) == 1
	})
	tester := newAppTester(app, app.View, 820, 600)
	if tester.HasText("Quit Orca to move pairings") {
		t.Fatal("copying the workspace again must not require quitting Orca")
	}
	const handoff = "Transfer Mobile & Remote Server pairings to GOrca"
	box, ok := tester.AccessByRole(ui.RoleCheckBox, handoff)
	if !ok || box.Checked {
		t.Fatalf("pairing transfer must be offered but not preselected on re-import: %+v", box)
	}
	if err := tester.Click(handoff); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("Quit Orca to move pairings") {
		t.Fatalf("moving pairings while Orca runs must explain why Orca has to quit: %v", tester.Texts())
	}
	if _, ok := tester.AccessNamed("Check & import"); !ok {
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
	if _, err := profile.ReadMigrationCommit(root); err != nil {
		t.Fatalf("re-import did not commit: %v", err)
	}
	if err := lease.AssertActive(); err != nil {
		t.Fatalf("re-import disturbed the running Orca: %v", err)
	}
}

func TestStartupFreshProfileAllowsProjectsAndLocalTerminal(t *testing.T) {
	ptyBinary := os.Getenv("GORCA_TEST_RUST_PTY_BIN")
	// Orca data GOrca cannot read stops automatic import and leaves the setup choice to the user.
	app, client, _, _ := newMigrationFixture(t, ptyBinary, unreadableSeed, false)
	tester := newAppTester(app, app.View, 820, 480)
	if !tester.HasText("Set up GOrca") || !tester.HasText("Could not complete setup") {
		t.Fatalf("an unreadable Orca profile should show setup with the reason: %v", tester.Texts())
	}
	sourceState := filepath.Join(os.Getenv("ORCA_USER_DATA_PATH"), "orca-data.json")
	if err := tester.Click("Start fresh"); err != nil {
		t.Fatal(err)
	}
	waitForCompletedSetup(t, app)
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
		case <-time.After(10 * time.Second):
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

// newMigrationFixture starts a GOrca runtime on first launch from a source Orca profile seeded with
// seed. With orcaRunning, a simulated Orca holds the source profile; release the returned lease to quit it.
func newMigrationFixture(t *testing.T, ptyBinary, seed string, orcaRunning bool) (*App, *orcarpc.Client, string, *orcad.AccessLease) {
	t.Helper()
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "orca-data.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := paired.LoadOrCreateHostIdentity(source); err != nil {
		t.Fatal(err)
	}
	var lease *orcad.AccessLease
	if orcaRunning {
		var err error
		if lease, err = orcad.AcquireProfileStateRuntimeAdmission(source); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(lease.Release)
	}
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
	waitMigrationReady(t, root, ready, done)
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
	refreshLater(t, app)
	app.replaceClient(client)
	app.refreshProfilesAndSettings(ctx, client)
	waitMigration(t, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		m := app.Migration
		return !m.Required || (!m.Loading && m.Preview != nil)
	})
	return app, client, root, lease
}

func waitMigrationReady(t *testing.T, root string, ready migrationReadyWriter, done <-chan struct{}) {
	t.Helper()
	timer := time.NewTimer(migrationFixtureStageTimeout)
	defer timer.Stop()
	committed := false
	for {
		select {
		case <-ready:
			return
		case <-done:
			t.Fatal("fixture Orcad stopped before readiness")
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-timer.C:
			// On cold Windows runners import can consume most of the first
			// interval. Grant one more only if the profile was actually committed.
			if committed || !profile.HasCommittedMigration(root) {
				t.Fatalf("fixture Orcad stalled before readiness (profile committed: %t)", committed)
			}
			committed = true
			timer.Reset(migrationFixtureStageTimeout)
		}
	}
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
	waitMigrationFor(t, 3*time.Second, ready)
}

func waitMigrationFor(t *testing.T, timeout time.Duration, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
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

// The desktop pairs itself with the runtime before Orca quits. Taking over Orca replaces the runtime's
// identity and paired devices, so when the desktop's connection drops afterwards it must pair again on
// its own instead of staying locked out until Orcad restarts.
func TestDesktopReconnectsAfterTakingOverOrcaPairings(t *testing.T) {
	app, _, root, lease := newMigrationFixture(t, "", migrationSeed, true)
	// The fixture's App waits for Orca to quit and then imports on its own. Detach it and let its wait
	// end first: otherwise it races the desktop's import below and, on Windows, still holds the Orca
	// profile while the test removes it.
	app.mu.RLock()
	waiting := app.Migration
	app.mu.RUnlock()
	app.replaceClient(nil)
	waitMigrationFor(t, 15*time.Second, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		return !waiting.waitingForOrca
	})
	// The Orca being replaced has a paired phone, so its device list replaces the runtime's.
	source := os.Getenv("ORCA_USER_DATA_PATH")
	srcIdent, err := paired.LoadOrCreateHostIdentity(source)
	if err != nil {
		t.Fatal(err)
	}
	srcReg, err := paired.LoadDeviceRegistry(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcReg.CreateOffer(paired.CreateOfferRequest{Scope: "mobile", Reach: "this-computer"},
		"ws://127.0.0.1:6768", srcIdent.PublicKeyB64, &srcIdent.Descriptor); err != nil {
		t.Fatal(err)
	}
	meta, err := orcad.ReadRuntimeMetadata(root)
	if err != nil {
		t.Fatal(err)
	}
	ws, ok := meta.FindTransport("websocket")
	if !ok {
		t.Fatal("runtime has no websocket transport")
	}
	// The first connection goes through a proxy the test can cut, like a dropped socket on Windows.
	proxy := newDroppableProxy(t, strings.TrimPrefix(ws.Endpoint, "ws://"))
	viaProxy := *meta
	viaProxy.Transports = append([]orcad.RuntimeTransport(nil), meta.Transports...)
	for i := range viaProxy.Transports {
		if viaProxy.Transports[i].Kind == "websocket" {
			viaProxy.Transports[i].Endpoint = "ws://" + proxy.addr
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	desktop, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{
		RuntimeInfo:   &orcad.RuntimeInfo{UserDataDir: root, Metadata: &viaProxy, Owned: true},
		CredentialDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("connect desktop before Orca quits: %v", err)
	}
	defer desktop.Close()

	lease.Release()
	if _, err := desktop.ProfileRunImportWithOptions(ctx, "", true); err != nil {
		t.Fatalf("take over Orca: %v", err)
	}
	if commit, err := profile.ReadMigrationCommit(root); err != nil || !commit.CutoverHandedOff {
		t.Fatalf("expected Orca pairings to move: %+v, %v", commit, err)
	}

	proxy.dropAll()
	var lastErr error
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		callCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		var st orcarpc.StatusResult
		lastErr = desktop.WS.Call(callCtx, "status.get", map[string]any{}, &st)
		stop()
		if lastErr == nil {
			return
		}
	}
	t.Fatalf("desktop stayed locked out after taking over Orca: %v", lastErr)
}

// droppableProxy forwards TCP connections to target and can cut every open one at once.
type droppableProxy struct {
	addr  string
	mu    sync.Mutex
	conns []net.Conn
}

func newDroppableProxy(t *testing.T, target string) *droppableProxy {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	p := &droppableProxy{addr: ln.Addr().String()}
	t.Cleanup(p.dropAll)
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp4", target)
			if err != nil {
				_ = in.Close()
				continue
			}
			p.mu.Lock()
			p.conns = append(p.conns, in, out)
			p.mu.Unlock()
			go func() { _, _ = io.Copy(out, in); _ = out.Close() }()
			go func() { _, _ = io.Copy(in, out); _ = in.Close() }()
		}
	}()
	return p
}

func (p *droppableProxy) dropAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		_ = c.Close()
	}
	p.conns = nil
}

func TestHelperBackgroundOrcaTrayProcess(t *testing.T) {
	src := os.Getenv("GORCA_TEST_TRAY_ORCA_SOURCE")
	ready := os.Getenv("GORCA_TEST_TRAY_ORCA_READY")
	if src == "" || ready == "" {
		return
	}
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGTERM, os.Interrupt)
	lease, err := orcad.AcquireProfileStateRuntimeAdmission(src)
	if err != nil {
		os.Exit(2)
	}
	defer lease.Release()
	_ = os.WriteFile(ready, []byte("ready"), 0o600)
	time.Sleep(60 * time.Second)
	os.Exit(0)
}

func TestQuitOrcaButtonTerminatesBackgroundProcessAndCompletesTakeover(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "orca-data.json"), []byte(migrationSeed), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := paired.LoadOrCreateHostIdentity(source); err != nil {
		t.Fatal(err)
	}
	readyFile := filepath.Join(t.TempDir(), "tray.ready")
	bgOrca := exec.Command(os.Args[0], "-test.run=^TestHelperBackgroundOrcaTrayProcess$")
	bgOrca.Env = append(os.Environ(),
		"GORCA_TEST_TRAY_ORCA_SOURCE="+source,
		"GORCA_TEST_TRAY_ORCA_READY="+readyFile,
	)
	orcad.HideConsoleWindow(bgOrca)
	if err := bgOrca.Start(); err != nil {
		t.Fatal(err)
	}
	bgExited := make(chan error, 1)
	go func() { bgExited <- bgOrca.Wait() }()
	t.Cleanup(func() {
		if bgOrca.Process != nil {
			_ = bgOrca.Process.Kill()
		}
	})
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
	}
	if _, err := os.Stat(readyFile); err != nil {
		t.Fatal("background Orca fixture did not acquire source profile lease")
	}
	bgPID := bgOrca.Process.Pid
	bgStartMS, ok := orcad.ProcessStartTimeMS(bgPID)
	if !ok {
		t.Fatal("could not read background Orca start timestamp")
	}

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
	go func() {
		defer close(done)
		_ = orcadserver.RunWithOptions(ctx, root, "", "", "", ready, orcadserver.RunOptions{
			AllowDeferredImport: true, PinnedBind: "127.0.0.1", RefusePublic: true,
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitMigrationReady(t, root, ready, done)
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
	refreshLater(t, app)
	app.replaceClient(client)
	app.refreshProfilesAndSettings(ctx, client)
	waitMigration(t, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		return app.Migration.Required && !app.Migration.Loading && app.Migration.Preview != nil
	})

	tester := newAppTester(app, app.View, 820, 480)
	if !tester.HasText("Quit Orca to finish switching") {
		t.Fatalf("expected Quit Orca handoff screen, got %v", tester.Texts())
	}
	if err := tester.Click("Quit Orca"); err != nil {
		t.Fatalf("expected Quit Orca button on handoff screen: %v", err)
	}

	select {
	case <-bgExited:
	case <-time.After(8 * time.Second):
		t.Fatal("background Orca process was not terminated by Quit Orca")
	}
	if orcad.IsSameLiveProcess(bgPID, bgStartMS) {
		t.Fatalf("background Orca PID %d remained alive", bgPID)
	}

	waitMigrationFor(t, 15*time.Second, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		if app.Migration.ActionError != "" {
			t.Fatalf("Quit Orca & import failed: %s", app.Migration.ActionError)
		}
		return !app.Migration.Required
	})
	commit, err := profile.ReadMigrationCommit(root)
	if err != nil || !commit.CutoverHandedOff {
		t.Fatalf("expected pairings cutover after Quit Orca, got %+v err=%v", commit, err)
	}
}
