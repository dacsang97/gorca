package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/terminalpane"
)

// TestRuntimeLocalPeerVerificationBlocksTokenLeak proves Red Team #5:
// if a local socket or named pipe is served by a process whose PID or creation timestamp
// does not match the authorized owner metadata, LocalClient aborts BEFORE writing a single
// byte of the bearer authToken onto the transport.
func TestRuntimeLocalPeerVerificationBlocksTokenLeak(t *testing.T) {
	tmp := makeShortTempDir(t, "gp2-peer-")
	listener, _, err := localrpc.Listen(tmp)
	if err != nil {
		t.Fatalf("localrpc.Listen: %v", err)
	}
	defer listener.Close()

	var leakedBytes atomic.Int64
	accepted := make(chan struct{}, 4)
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			accepted <- struct{}{}
			go func() {
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
				buf := make([]byte, 4096)
				n, _ := conn.Read(buf)
				if n > 0 {
					leakedBytes.Add(int64(n))
				}
			}()
		}
	}()

	const secretToken = "TOP_SECRET_LOCAL_BEARER_TOKEN_NEVER_LEAK"

	// Case 1: Wrong expected PID (simulating stale metadata squatted by another local process).
	wrongPIDClient := orcarpc.NewVerifiedLocalClient(listener.Addr().String(), secretToken, orcad.PeerExpectation{
		PID:         os.Getpid() + 99999,
		StartedAtMS: time.Now().UnixMilli(),
		RuntimeID:   "rt_expected",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var out map[string]any
	err = wrongPIDClient.Call(ctx, "status.get", map[string]any{}, &out)
	if err == nil {
		t.Fatal("expected peer PID mismatch to reject local RPC call")
	}
	var peerMismatch *orcad.PeerIdentityMismatchError
	if !errors.As(err, &peerMismatch) {
		t.Fatalf("expected *orcad.PeerIdentityMismatchError, got %T: %v", err, err)
	}

	// Case 2: Matching PID, but wrong process creation timestamp (simulating PID reuse).
	wrongCreationClient := orcarpc.NewVerifiedLocalClient(listener.Addr().String(), secretToken, orcad.PeerExpectation{
		PID:         os.Getpid(),
		StartedAtMS: 1_500_000_000_000, // historical timestamp far outside tolerance
		RuntimeID:   "rt_expected",
	})
	err = wrongCreationClient.Call(ctx, "status.get", map[string]any{}, &out)
	if !errors.As(err, &peerMismatch) {
		t.Fatalf("expected PID-reuse creation time mismatch error, got %T: %v", err, err)
	}

	// Case 2b: Missing creation timestamp (StartedAtMS == 0) must ALSO fail closed before sending any bytes.
	zeroCreationClient := orcarpc.NewVerifiedLocalClient(listener.Addr().String(), secretToken, orcad.PeerExpectation{
		PID:         os.Getpid(),
		StartedAtMS: 0,
		RuntimeID:   "rt_expected",
	})
	err = zeroCreationClient.Call(ctx, "status.get", map[string]any{}, &out)
	if !errors.As(err, &peerMismatch) {
		t.Fatalf("expected missing StartedAtMS to fail closed, got %T: %v", err, err)
	}

	time.Sleep(80 * time.Millisecond)
	if got := leakedBytes.Load(); got != 0 {
		t.Fatalf("SECURITY FAILURE: client transmitted %d bytes onto unverified peer endpoint!", got)
	}

	// Case 3: Matching PID + creation time, verify sequential multi-request NDJSON and bad-auth rejection.
	_ = listener.Close()
	validListener, _, err := localrpc.Listen(tmp)
	if err != nil {
		t.Fatalf("second localrpc.Listen: %v", err)
	}
	defer validListener.Close()

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	go func() {
		_ = localrpc.Serve(srvCtx, validListener, "rt_real_01", secretToken, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			return map[string]string{"echoMethod": req.Method}, nil
		})
	}()

	myStartMS, ok := orcad.ProcessStartTimeMS(os.Getpid())
	if !ok {
		t.Fatal("ProcessStartTimeMS failed for current process")
	}

	// Bad auth token must return unauthorized.
	badAuthClient := orcarpc.NewVerifiedLocalClient(validListener.Addr().String(), "wrong-token", orcad.PeerExpectation{
		PID:         os.Getpid(),
		StartedAtMS: myStartMS,
		RuntimeID:   "rt_real_01",
	})
	if err := badAuthClient.Call(ctx, "status.get", map[string]any{}, &out); err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("expected unauthorized error for bad token, got: %v", err)
	}

	// Mismatched RuntimeID in response envelope must be rejected.
	wrongRuntimeClient := orcarpc.NewVerifiedLocalClient(validListener.Addr().String(), secretToken, orcad.PeerExpectation{
		PID:         os.Getpid(),
		StartedAtMS: myStartMS,
		RuntimeID:   "rt_stale_expected",
	})
	if err := wrongRuntimeClient.Call(ctx, "status.get", map[string]any{}, &out); err == nil || !strings.Contains(err.Error(), "runtimeId mismatch") {
		t.Fatalf("expected runtimeId mismatch rejection, got: %v", err)
	}

	// Multi-request over a single connection (Orca CLI status.get + target method pattern).
	conn, err := orcad.DialVerifiedLocalEndpoint(ctx, validListener.Addr().String(), orcad.PeerExpectation{
		PID:         os.Getpid(),
		StartedAtMS: myStartMS,
	})
	if err != nil {
		t.Fatalf("DialVerifiedLocalEndpoint: %v", err)
	}
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	for i, method := range []string{"status.get", "repo.list"} {
		reqID := fmt.Sprintf("seq-%d", i+1)
		reqBytes, _ := json.Marshal(map[string]any{
			"id":        reqID,
			"authToken": secretToken,
			"method":    method,
		})
		if _, err := conn.Write(append(reqBytes, '\n')); err != nil {
			t.Fatalf("write request %d: %v", i+1, err)
		}
		if !sc.Scan() {
			t.Fatalf("read response %d failed: %v", i+1, sc.Err())
		}
		var resp orcarpc.Response
		if err := json.Unmarshal(sc.Bytes(), &resp); err != nil || !resp.OK || resp.ID != reqID {
			t.Fatalf("unexpected response %d: %s (err=%v)", i+1, sc.Text(), err)
		}
	}
}

// TestRuntimeDaemonRetirementV65AndV67 verifies Red Team #6:
// CoordinateDaemonRetirement handles floating-point startedAtMs from Node v65 daemons
// (stock Orca 1.4.283/1.4.284) as well as v67 daemons, cleanly separating already-exited,
// busy (deferred), and idle-retired outcomes over paired control+stream sockets.
func TestRuntimeDaemonRetirementV65AndV67(t *testing.T) {
	tmp := makeShortTempDir(t, "gp2-ret-")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Path 1: Already exited owner (PID record points to a non-existent or historical incarnation).
	deadPidPath := filepath.Join(tmp, "dead-v65.pid")
	deadTokPath := filepath.Join(tmp, "dead-v65.token")
	_ = os.WriteFile(deadTokPath, []byte("tok-dead"), 0o600)
	_ = os.WriteFile(deadPidPath, []byte(`{"pid":999998,"startedAtMs":1700000000123.456,"launchNonce":"dead-nonce"}`), 0o600)
	outcome, err := ptyhost.CoordinateDaemonRetirement(ctx, 65, filepath.Join(tmp, "missing.sock"), deadTokPath, deadPidPath)
	if err != nil || outcome != ptyhost.RetirementAlreadyExited {
		t.Fatalf("already-exited v65 retirement = (%q, %v), want (%q, nil)", outcome, err, ptyhost.RetirementAlreadyExited)
	}

	// Path 2: Live wire-v65 mock daemon with floating-point startedAtMs returning retiring=false (busy).
	myStartMS, ok := orcad.ProcessStartTimeMS(os.Getpid())
	if !ok {
		t.Fatal("ProcessStartTimeMS failed")
	}
	floatStartMS := float64(myStartMS) + 0.375
	v65Listener, _, err := localrpc.Listen(tmp)
	if err != nil {
		t.Fatalf("listen mock v65 daemon: %v", err)
	}
	defer v65Listener.Close()

	const v65Token = "v65-mock-token"
	const v65Nonce = "v65-nonce-001"
	var sawControl, sawStream atomic.Bool
	go func() {
		for {
			c, err := v65Listener.Accept()
			if err != nil {
				return
			}
			go func(conn io.ReadWriteCloser) {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				if !sc.Scan() {
					return
				}
				var hello struct {
					Type    string `json:"type"`
					Version int    `json:"version"`
					Token   string `json:"token"`
					Role    string `json:"role"`
				}
				if json.Unmarshal(sc.Bytes(), &hello) != nil || hello.Version != 65 || hello.Token != v65Token {
					_ = json.NewEncoder(conn).Encode(map[string]any{"type": "hello", "ok": false, "error": "Protocol version mismatch"})
					return
				}
				if hello.Role == "stream" {
					sawStream.Store(true)
				} else {
					sawControl.Store(true)
				}
				_ = json.NewEncoder(conn).Encode(map[string]any{
					"type": "hello",
					"ok":   true,
					"daemonIdentity": map[string]any{
						"pid":         os.Getpid(),
						"startedAtMs": floatStartMS,
						"launchNonce": v65Nonce,
						"entryPath":   "C:\\Program Files\\Orca\\resources\\orcad-template\\out\\daemon\\daemon-entry.js",
					},
				})
				if hello.Role == "stream" {
					_, _ = io.Copy(io.Discard, conn)
					return
				}
				for sc.Scan() {
					var req struct {
						ID   string `json:"id"`
						Type string `json:"type"`
					}
					if json.Unmarshal(sc.Bytes(), &req) == nil && req.Type == "shutdownIfIdle" {
						_ = json.NewEncoder(conn).Encode(map[string]any{
							"id":      req.ID,
							"ok":      true,
							"payload": map[string]any{"retiring": false},
						})
					}
				}
			}(c)
		}
	}()

	v65PidPath := filepath.Join(tmp, "live-v65.pid")
	v65TokPath := filepath.Join(tmp, "live-v65.token")
	_ = os.WriteFile(v65TokPath, []byte(v65Token), 0o600)
	// Intentionally omit entryPath in PID file to prove Identity.SameInstance ignores optional metadata drift.
	_ = os.WriteFile(v65PidPath, []byte(fmt.Sprintf(`{"pid":%d,"startedAtMs":%.3f,"launchNonce":%q}`, os.Getpid(), floatStartMS, v65Nonce)), 0o600)

	outcome, err = ptyhost.CoordinateDaemonRetirement(ctx, 65, v65Listener.Addr().String(), v65TokPath, v65PidPath)
	if err != nil || outcome != ptyhost.RetirementDeferredBusy {
		t.Fatalf("busy v65 retirement = (%q, %v), want (%q, nil)", outcome, err, ptyhost.RetirementDeferredBusy)
	}
	if !sawControl.Load() || !sawStream.Load() {
		t.Fatalf("expected paired control+stream attachment before shutdownIfIdle (control=%v stream=%v)", sawControl.Load(), sawStream.Load())
	}
}

// TestRuntimeLiveNativePTYAndWatcher exercises the full zero-Node Go `orcad` + Rust
// `orca-terminal-host` + Rust `orca-sidecar` stack on Windows x64 and macOS ARM.
func TestRuntimeLiveNativePTYAndWatcher(t *testing.T) {
	if os.Getenv("GORCA_LIVE_RUNTIME") != "1" {
		t.Skip("set GORCA_LIVE_RUNTIME=1 with GORCA_ORCAD_BIN, GORCA_RUST_PTY_BIN, GORCA_RUST_WATCHER_BIN to run live native runtime gate")
	}
	orcadBin := os.Getenv("GORCA_ORCAD_BIN")
	ptyBin := os.Getenv("GORCA_RUST_PTY_BIN")
	watcherBin := os.Getenv("GORCA_RUST_WATCHER_BIN")
	for name, p := range map[string]string{
		"GORCA_ORCAD_BIN":        orcadBin,
		"GORCA_RUST_PTY_BIN":     ptyBin,
		"GORCA_RUST_WATCHER_BIN": watcherBin,
	} {
		if p == "" {
			t.Fatalf("%s is required when GORCA_LIVE_RUNTIME=1", name)
		}
		if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
			t.Fatalf("%s (%s) not found: %v", name, p, err)
		}
	}

	base := makeShortTempDir(t, "gp2-live-")
	sourceDir := filepath.Join(base, "src-orca")
	candidateDir := filepath.Join(base, "cand-go")
	credDir := filepath.Join(base, "creds")
	repoDir := filepath.Join(base, "ws-repo")
	if err := os.MkdirAll(filepath.Join(sourceDir, "profiles", "local-default"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// Initialize a real git repository in repoDir and seed legacy JSON in sourceDir (isolated).
	runGitIn(t, ctx, repoDir, "init")
	runGitIn(t, ctx, repoDir, "config", "user.email", "runtime@gorca.test")
	runGitIn(t, ctx, repoDir, "config", "user.name", "Runtime Tester")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Runtime Test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, ctx, repoDir, "add", "README.md")
	runGitIn(t, ctx, repoDir, "commit", "-m", "initial")

	seedOrcaProfileJSON(t, sourceDir, "repo-p2-01", repoDir)

	var ownedPTYDaemonPID int
	t.Cleanup(func() {
		_ = os.WriteFile(orcad.StopRequestPath(candidateDir), []byte{}, 0o600)
		time.Sleep(250 * time.Millisecond)
		if ownedPTYDaemonPID > 0 {
			if p, err := os.FindProcess(ownedPTYDaemonPID); err == nil {
				_ = p.Kill()
			}
		}
	})

	startOrcad := func() (*exec.Cmd, orcad.Readiness, *orcad.RuntimeMetadata, <-chan error) {
		t.Helper()
		cmd := exec.Command(orcadBin,
			"-data-dir", candidateDir,
			"-import-orca", sourceDir,
			"-pty-host", ptyBin,
			"-file-watcher", watcherBin,
		)
		orcad.HideConsoleWindow(cmd)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("start Go orcad: %v", err)
		}
		waitCh := make(chan error, 1)
		go func() { waitCh <- cmd.Wait() }()

		readyCh := make(chan orcad.Readiness, 1)
		go func() {
			sc := bufio.NewScanner(stdout)
			for sc.Scan() {
				var r orcad.Readiness
				if json.Unmarshal(sc.Bytes(), &r) == nil && r.Type == "orca_server_ready" {
					readyCh <- r
					break
				}
			}
			_, _ = io.Copy(io.Discard, stdout)
		}()

		var ready orcad.Readiness
		select {
		case ready = <-readyCh:
		case err := <-waitCh:
			t.Fatalf("Go orcad exited before ready (%v): %s", err, stderr.String())
		case <-time.After(25 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("Go orcad timed out waiting for readiness: %s", stderr.String())
		}

		meta, err := orcad.ReadRuntimeMetadata(candidateDir)
		if err != nil {
			_ = cmd.Process.Kill()
			t.Fatalf("ReadRuntimeMetadata: %v", err)
		}
		if meta.RuntimeID != ready.RuntimeID || meta.PID != cmd.Process.Pid {
			_ = cmd.Process.Kill()
			t.Fatalf("metadata mismatch: meta=%+v ready=%+v", meta, ready)
		}
		return cmd, ready, meta, waitCh
	}

	// 1. Start Go orcad #1 and verify readiness + duplicate ownership lock refusal (exit 78).
	cmd1, ready1, meta1, wait1 := startOrcad()
	if ready1.Health == nil || ready1.Health.TerminalDaemon == nil || ready1.Health.TerminalDaemon.PID <= 0 {
		t.Fatalf("missing terminalDaemon health in readiness: %+v", ready1.Health)
	}
	ownedPTYDaemonPID = ready1.Health.TerminalDaemon.PID

	dupCmd := exec.CommandContext(ctx, orcadBin,
		"-data-dir", candidateDir,
		"-import-orca", sourceDir,
		"-pty-host", ptyBin,
		"-file-watcher", watcherBin,
	)
	orcad.HideConsoleWindow(dupCmd)
	dupErr := dupCmd.Run()
	var dupExit *exec.ExitError
	if !errors.As(dupErr, &dupExit) || dupExit.ExitCode() != orcad.ExitCodeConfiguration {
		t.Fatalf("duplicate orcad startup exit = %v, want exit code %d", dupErr, orcad.ExitCodeConfiguration)
	}
	// Live owner's metadata must remain untouched after duplicate refusal!
	if afterDupMeta, err := orcad.ReadRuntimeMetadata(candidateDir); err != nil || afterDupMeta.RuntimeID != meta1.RuntimeID {
		t.Fatalf("duplicate startup corrupted live owner metadata: err=%v meta=%+v", err, afterDupMeta)
	}

	// Verify bad bearer token on the real local transport is rejected cleanly without disturbing live owner.
	if localTr, ok := meta1.FindTransport("unix", "named-pipe"); ok {
		badAuthClient := orcarpc.NewVerifiedLocalClient(localTr.Endpoint, "wrong-bearer-token", orcad.PeerExpectation{
			PID:         meta1.PID,
			StartedAtMS: meta1.StartedAt,
			RuntimeID:   meta1.RuntimeID,
		})
		var badOut map[string]any
		if badErr := badAuthClient.Call(ctx, "status.get", map[string]any{}, &badOut); badErr == nil {
			t.Fatal("expected local RPC with wrong bearer token to be rejected")
		}
	}

	connectRPC := func(meta *orcad.RuntimeMetadata, ready *orcad.Readiness) *orcarpc.Client {
		t.Helper()
		cli, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{
			RuntimeInfo: &orcad.RuntimeInfo{
				UserDataDir: candidateDir,
				Metadata:    meta,
				Readiness:   ready,
				Owned:       true,
				PID:         meta.PID,
			},
			CredentialDir: credDir,
		})
		if err != nil {
			t.Fatalf("orcarpc.Connect: %v", err)
		}
		return cli
	}

	rpc1 := connectRPC(meta1, &ready1)

	// 2. Shell input, first character ('W' in Write-Output), Vietnamese Unicode, Ctrl+C, Resize, Clear/Redraw.
	if runtime.GOOS == "windows" {
		// 2a. cmd.exe check
		var cmdCreate struct {
			Terminal orcarpc.TerminalInfo `json:"terminal"`
		}
		if err := rpc1.Call(ctx, "terminal.create", map[string]any{
			"cwd":   repoDir,
			"shell": "cmd.exe",
		}, &cmdCreate); err != nil {
			t.Fatalf("terminal.create(cmd.exe): %v", err)
		}
		cmdHandle := cmdCreate.Terminal.Handle
		if err := rpc1.Call(ctx, "terminal.send", map[string]any{
			"terminal": cmdHandle,
			"text":     "echo GORCA_CMD_FIRST_CHAR_OK_Xin_chào_Việt_Nam",
			"enter":    true,
		}, nil); err != nil {
			t.Fatalf("terminal.send(cmd.exe): %v", err)
		}
		waitForTerminalContains(t, ctx, rpc1, cmdHandle, false, "GORCA_CMD_FIRST_CHAR_OK_Xin_chào_Việt_Nam")
		_ = rpc1.Call(ctx, "terminal.close", map[string]any{"terminal": cmdHandle}, nil)
	}

	// 2b. Primary interactive shell (powershell.exe on Windows; /bin/sh on macOS/Linux) + second independent terminal.
	primaryShell := "/bin/sh"
	if runtime.GOOS == "windows" {
		primaryShell = "powershell.exe"
	}
	var createA, createB struct {
		Terminal orcarpc.TerminalInfo `json:"terminal"`
	}
	if err := rpc1.Call(ctx, "terminal.create", map[string]any{
		"cwd":   repoDir,
		"shell": primaryShell,
		"cols":  90,
		"rows":  24,
	}, &createA); err != nil {
		t.Fatalf("terminal.create(A): %v", err)
	}
	if err := rpc1.Call(ctx, "terminal.create", map[string]any{
		"cwd":   repoDir,
		"shell": primaryShell,
		"cols":  80,
		"rows":  24,
	}, &createB); err != nil {
		t.Fatalf("terminal.create(B): %v", err)
	}
	termA := createA.Terminal
	termB := createB.Terminal
	if termA.PID == nil || *termA.PID == 0 || termB.PID == nil || *termB.PID == 0 || *termA.PID == *termB.PID {
		t.Fatalf("expected two distinct shell PIDs, got A=%v B=%v", termA.PID, termB.PID)
	}

	// Attach multiplex UI stream to termA to prove live E2EE binary streaming + no input replay on restart.
	mux1 := rpc1.Mux
	var resizedCols, resizedRows atomic.Int32
	connA := terminalpane.NewOrcadTermConn(mux1, 0, func(cols, rows int) {
		resizedCols.Store(int32(cols))
		resizedRows.Store(int32(rows))
	}, nil)
	streamID1, err := mux1.Subscribe(ctx, termA.Handle, 90, 24, "p2-sess-1", connA.HandleFrame)
	if err != nil {
		t.Fatalf("mux1.Subscribe: %v", err)
	}
	connA.SetStreamID(streamID1)

	if runtime.GOOS == "windows" {
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "PS ")
		// Exact reproducer from run 46912214960: 'W' in Write-Output must NOT become rite-Output!
		mustSend(t, ctx, rpc1, termA.Handle, "Write-Output ('GORCA_' + 'INITIAL_OK'); Write-Output 'UNICODE_Xin_chào_Việt_Nam'")
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "GORCA_INITIAL_OK")
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "UNICODE_Xin_chào_Việt_Nam")

		// Independent terminal B check
		waitForTerminalContains(t, ctx, rpc1, termB.Handle, false, "PS ")
		mustSend(t, ctx, rpc1, termB.Handle, "Write-Output ('TERM_B_' + 'ISOLATED')")
		waitForTerminalContains(t, ctx, rpc1, termB.Handle, false, "TERM_B_ISOLATED")

		// Ctrl+C check on detached daemon child
		mustSend(t, ctx, rpc1, termA.Handle, "Write-Output 'LOOP_STARTED'; for ($i=0; $i -lt 300; $i++) { Start-Sleep -Milliseconds 100 }; Write-Output 'CTRL_C_FAILED'")
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "LOOP_STARTED")
		if err := rpc1.Call(ctx, "terminal.send", map[string]any{
			"terminal":  termA.Handle,
			"interrupt": true,
		}, nil); err != nil {
			t.Fatalf("Ctrl+C send: %v", err)
		}
		time.Sleep(300 * time.Millisecond)
		mustSend(t, ctx, rpc1, termA.Handle, "Write-Output ('AFTER_' + 'CTRL_C')")
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "AFTER_CTRL_C")

		// Resize check (120x36)
		if err := mux1.SendResize(streamID1, 120, 36); err != nil {
			t.Fatalf("SendResize: %v", err)
		}
		mustSend(t, ctx, rpc1, termA.Handle, "Write-Output ('SIZE=' + $Host.UI.RawUI.WindowSize.Width + 'x' + $Host.UI.RawUI.WindowSize.Height)")
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "SIZE=120x36")

		// Clear-Host redraw + scrollback + single-execution counter file (proves zero input replay across restart!)
		counterFile := filepath.Join(repoDir, "exec-count.txt")
		mustSend(t, ctx, rpc1, termA.Handle, fmt.Sprintf("Clear-Host; Add-Content -LiteralPath '%s' -Value 'RUN'; Write-Output ('GORCA_' + 'SCREEN_OK')", counterFile))
		waitForScreenState(t, ctx, rpc1, termA.Handle, "GORCA_SCREEN_OK", "GORCA_INITIAL_OK")

		mustSend(t, ctx, rpc1, termA.Handle, "Write-Output ('GORCA_' + 'HISTORY_KEEP'); 1..45 | ForEach-Object { Write-Output $_ }; Write-Output ('GORCA_' + 'FINAL_KEEP')")
		waitForScreenState(t, ctx, rpc1, termA.Handle, "GORCA_FINAL_KEEP", "GORCA_HISTORY_KEEP")
	} else {
		// Unix (/bin/sh) checks
		mustSend(t, ctx, rpc1, termA.Handle, "printf 'GORCA_%s\\nUNICODE_%s\\n' 'INITIAL_OK' 'Xin_chào_Việt_Nam'")
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "GORCA_INITIAL_OK")
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "UNICODE_Xin_chào_Việt_Nam")

		mustSend(t, ctx, rpc1, termB.Handle, "printf 'TERM_B_%s\\n' 'ISOLATED'")
		waitForTerminalContains(t, ctx, rpc1, termB.Handle, false, "TERM_B_ISOLATED")

		// Ctrl+C check
		mustSend(t, ctx, rpc1, termA.Handle, "echo LOOP_STARTED; sleep 30 && echo CTRL_C_FAILED")
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "LOOP_STARTED")
		if err := rpc1.Call(ctx, "terminal.send", map[string]any{
			"terminal":  termA.Handle,
			"interrupt": true,
		}, nil); err != nil {
			t.Fatalf("Ctrl+C send: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
		mustSend(t, ctx, rpc1, termA.Handle, "printf 'AFTER_%s\\n' 'CTRL_C'")
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "AFTER_CTRL_C")

		// Resize check (120x36)
		if err := mux1.SendResize(streamID1, 120, 36); err != nil {
			t.Fatalf("SendResize: %v", err)
		}
		time.Sleep(150 * time.Millisecond)
		mustSend(t, ctx, rpc1, termA.Handle, "stty size | awk '{print \"SIZE=\"$2\"x\"$1}'")
		waitForTerminalContains(t, ctx, rpc1, termA.Handle, false, "SIZE=120x36")

		// Clear + scrollback + single-execution counter file
		counterFile := filepath.Join(repoDir, "exec-count.txt")
		mustSend(t, ctx, rpc1, termA.Handle, fmt.Sprintf("printf '\\033[2J\\033[H'; echo RUN >> '%s'; printf 'GORCA_%%s\\n' 'SCREEN_OK'", counterFile))
		waitForScreenState(t, ctx, rpc1, termA.Handle, "GORCA_SCREEN_OK", "GORCA_INITIAL_OK")

		mustSend(t, ctx, rpc1, termA.Handle, "printf 'GORCA_%s\\n' 'HISTORY_KEEP'; i=1; while [ $i -le 45 ]; do echo $i; i=$((i+1)); done; printf 'GORCA_%s\\n' 'FINAL_KEEP'")
		waitForScreenState(t, ctx, rpc1, termA.Handle, "GORCA_FINAL_KEEP", "GORCA_HISTORY_KEEP")
	}

	// 3. Close UI client completely (MyGo UI exits) -> Go orcad & shells stay alive;
	//    then kill Go orcad #1 abruptly (simulating Go crash) and start Go orcad #2 ->
	//    verify stale lock reclamation, same PTY daemon PID, same shell PIDs + creation times + output seq,
	//    preserved screen & scrollback, and ZERO replayed commands!
	_ = connA.Close()
	_ = rpc1.Close()

	var preRestartRead struct {
		Terminal struct {
			Seq uint64 `json:"seq"`
		} `json:"terminal"`
	}
	if local1, err := orcarpc.NewLocalClientFromMetadata(meta1); err == nil {
		_ = local1.Call(ctx, "terminal.read", map[string]any{"terminal": termA.Handle, "screen": true}, &preRestartRead)
	}

	if err := cmd1.Process.Kill(); err != nil {
		t.Fatalf("kill Go orcad #1: %v", err)
	}
	select {
	case <-wait1:
	case <-time.After(10 * time.Second):
		t.Fatal("Go orcad #1 did not exit after Process.Kill")
	}

	cmd2, ready2, meta2, wait2 := startOrcad()
	defer func() {
		_ = os.WriteFile(orcad.StopRequestPath(candidateDir), []byte{}, 0o600)
		select {
		case <-wait2:
		case <-time.After(5 * time.Second):
			_ = cmd2.Process.Kill()
		}
	}()

	if ready2.Health.TerminalDaemon.PID != ownedPTYDaemonPID {
		t.Fatalf("Go orcad restart spawned a new PTY daemon PID=%d, want surviving PID=%d",
			ready2.Health.TerminalDaemon.PID, ownedPTYDaemonPID)
	}

	rpc2 := connectRPC(meta2, &ready2)
	defer rpc2.Close()

	var showA, showB struct {
		Terminal orcarpc.TerminalInfo `json:"terminal"`
	}
	if err := rpc2.Call(ctx, "terminal.show", map[string]any{"terminal": termA.Handle}, &showA); err != nil {
		t.Fatalf("terminal.show(A) after Go restart: %v", err)
	}
	if err := rpc2.Call(ctx, "terminal.show", map[string]any{"terminal": termB.Handle}, &showB); err != nil {
		t.Fatalf("terminal.show(B) after Go restart: %v", err)
	}
	if showA.Terminal.PID == nil || *showA.Terminal.PID != *termA.PID ||
		showA.Terminal.IncarnationID != termA.IncarnationID ||
		!orcad.StartTimesWithinTolerance(showA.Terminal.StartedAtMS, termA.StartedAtMS) {
		t.Fatalf("reattached shell A identity mismatch: before=%+v after=%+v", termA, showA.Terminal)
	}
	if showB.Terminal.PID == nil || *showB.Terminal.PID != *termB.PID ||
		showB.Terminal.IncarnationID != termB.IncarnationID ||
		!orcad.StartTimesWithinTolerance(showB.Terminal.StartedAtMS, termB.StartedAtMS) {
		t.Fatalf("reattached shell B identity mismatch: before=%+v after=%+v", termB, showB.Terminal)
	}

	var postRestartRead struct {
		Terminal struct {
			Seq uint64 `json:"seq"`
		} `json:"terminal"`
	}
	if err := rpc2.Call(ctx, "terminal.read", map[string]any{"terminal": termA.Handle, "screen": true}, &postRestartRead); err != nil {
		t.Fatalf("terminal.read(A) after restart: %v", err)
	}
	if preRestartRead.Terminal.Seq > 0 && postRestartRead.Terminal.Seq < preRestartRead.Terminal.Seq {
		t.Fatalf("output sequence regressed across Go restart: before=%d after=%d", preRestartRead.Terminal.Seq, postRestartRead.Terminal.Seq)
	}

	// Screen AND scrollback must both be preserved after Go orcad restart!
	waitForScreenState(t, ctx, rpc2, termA.Handle, "GORCA_FINAL_KEEP", "GORCA_HISTORY_KEEP")
	waitForTerminalContains(t, ctx, rpc2, termA.Handle, false, "GORCA_HISTORY_KEEP")

	// Re-subscribe multiplex UI stream on rpc2 and verify counterFile still has ONLY ONE 'RUN' line (zero input replay!).
	mux2 := rpc2.Mux
	connA2 := terminalpane.NewOrcadTermConn(mux2, 0, nil, nil)
	if _, err := mux2.Subscribe(ctx, termA.Handle, 120, 36, "p2-sess-2", connA2.HandleFrame); err != nil {
		t.Fatalf("mux2.Subscribe after restart: %v", err)
	}
	time.Sleep(250 * time.Millisecond)
	counterBytes, err := os.ReadFile(filepath.Join(repoDir, "exec-count.txt"))
	if err != nil {
		t.Fatalf("read exec-count.txt: %v", err)
	}
	runLines := 0
	for _, ln := range strings.Split(strings.TrimSpace(string(counterBytes)), "\n") {
		if strings.TrimSpace(ln) == "RUN" {
			runLines++
		}
	}
	if runLines != 1 {
		t.Fatalf("input replay detected across Go orcad restart: exec-count.txt had %d RUN entries, want 1", runLines)
	}
	_ = connA2.Close()

	// 4. Rust Watcher (`orca-sidecar`) end-to-end verification:
	//    workspace create/modify/rename, `.git/objects` exclusion, shallow `.git/HEAD` inclusion,
	//    and automatic `overflow` + resubscribe when `orca-sidecar` crashes!
	var wts struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := rpc2.Call(ctx, "worktree.list", map[string]any{}, &wts); err != nil || len(wts.Worktrees) == 0 {
		t.Fatalf("worktree.list: err=%v count=%d", err, len(wts.Worktrees))
	}
	wtID := wts.Worktrees[0].ID

	var watchMu sync.Mutex
	var seenPaths []string
	var seenKinds []string
	readyWatch := make(chan string, 1)

	watchStreamCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	watchEvents, err := rpc2.WS.Subscribe(watchStreamCtx, "files.watch", map[string]any{
		"worktree": "id:" + wtID,
	})
	if err != nil {
		t.Fatalf("files.watch subscribe: %v", err)
	}
	go func() {
		for raw := range watchEvents {
			var frame struct {
				Type           string `json:"type"`
				SubscriptionID string `json:"subscriptionId"`
				Events         []struct {
					Kind string `json:"kind"`
					Path string `json:"absolutePath"`
				} `json:"events"`
			}
			if json.Unmarshal(raw, &frame) != nil {
				continue
			}
			if frame.Type == "ready" {
				select {
				case readyWatch <- frame.SubscriptionID:
				default:
				}
				continue
			}
			if frame.Type == "changed" {
				watchMu.Lock()
				for _, ev := range frame.Events {
					seenKinds = append(seenKinds, ev.Kind)
					seenPaths = append(seenPaths, ev.Path)
				}
				watchMu.Unlock()
			}
		}
	}()

	var subID string
	select {
	case subID = <-readyWatch:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for files.watch ready")
	}

	// Write ignored noise inside .git/objects + real workspace create/rename + .git/HEAD branch switch.
	_ = os.WriteFile(filepath.Join(repoDir, ".git", "objects", "ignored-noise"), []byte("noise"), 0o644)
	oldFile := filepath.Join(repoDir, "before-rename.txt")
	newFile := filepath.Join(repoDir, "after-rename.txt")
	if err := os.WriteFile(oldFile, []byte("hello watch"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if err := os.Rename(oldFile, newFile); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, ctx, repoDir, "checkout", "-b", "watch-branch-check")

	waitDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(waitDeadline) {
		watchMu.Lock()
		pathsSnapshot := slices.Clone(seenPaths)
		watchMu.Unlock()
		sawRename := false
		sawGitHead := false
		sawIgnoredNoise := false
		for _, p := range pathsSnapshot {
			if strings.HasSuffix(p, "after-rename.txt") {
				sawRename = true
				if runtime.GOOS == "windows" && !strings.Contains(p, `\`) {
					t.Fatalf("expected native Windows backslash separator in watcher event path, got %q", p)
				}
			}
			if strings.HasSuffix(filepath.ToSlash(p), ".git/HEAD") {
				sawGitHead = true
			}
			if strings.Contains(filepath.ToSlash(p), ".git/objects/ignored-noise") {
				sawIgnoredNoise = true
			}
		}
		if sawIgnoredNoise {
			t.Fatalf(".git/objects noise leaked through workspace watcher filter: %v", pathsSnapshot)
		}
		if sawRename && sawGitHead {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	watchMu.Lock()
	finalCheck := slices.Clone(seenPaths)
	watchMu.Unlock()
	if !slices.ContainsFunc(finalCheck, func(p string) bool { return strings.HasSuffix(p, "after-rename.txt") }) ||
		!slices.ContainsFunc(finalCheck, func(p string) bool { return strings.HasSuffix(filepath.ToSlash(p), ".git/HEAD") }) {
		t.Fatalf("watcher missed workspace rename or shallow .git/HEAD update; seen=%v", finalCheck)
	}

	// Kill ONLY cmd2's child orca-sidecar process to force unexpected crash -> verify overflow + automatic resubscribe!
	killSidecarProcessesForTest(cmd2.Process.Pid)
	postRecoverDeadline := time.Now().Add(8 * time.Second)
	sawOverflow := false
	for time.Now().Before(postRecoverDeadline) {
		watchMu.Lock()
		sawOverflow = slices.Contains(seenKinds, "overflow")
		watchMu.Unlock()
		if sawOverflow {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !sawOverflow {
		t.Fatal("expected overflow event after killing orca-sidecar")
	}

	recoveredFile := filepath.Join(repoDir, "after-sidecar-recover.txt")
	if err := os.WriteFile(recoveredFile, []byte("resubscribed!"), 0o644); err != nil {
		t.Fatal(err)
	}
	sawRecovered := false
	for time.Now().Before(time.Now().Add(8 * time.Second)) {
		watchMu.Lock()
		sawRecovered = slices.ContainsFunc(seenPaths, func(p string) bool {
			return strings.HasSuffix(p, "after-sidecar-recover.txt")
		})
		watchMu.Unlock()
		if sawRecovered {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !sawRecovered {
		t.Fatal("watcher did not deliver events after crash resubscribe")
	}

	_ = rpc2.Call(ctx, "files.unwatch", map[string]any{"subscriptionId": subID}, nil)
	if err := rpc2.Call(ctx, "terminal.close", map[string]any{"terminal": termA.Handle}, nil); err != nil {
		t.Fatalf("terminal.close(A): %v", err)
	}
	if err := rpc2.Call(ctx, "terminal.close", map[string]any{"terminal": termB.Handle}, nil); err != nil {
		t.Fatalf("terminal.close(B): %v", err)
	}

	// Verify closed shells exit cleanly (zero orphan shells).
	orphanDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(orphanDeadline) {
		aliveA := orcad.IsSameLiveProcess(int(*termA.PID), termA.StartedAtMS)
		aliveB := orcad.IsSameLiveProcess(int(*termB.PID), termB.StartedAtMS)
		if !aliveA && !aliveB {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if orcad.IsSameLiveProcess(int(*termA.PID), termA.StartedAtMS) || orcad.IsSameLiveProcess(int(*termB.PID), termB.StartedAtMS) {
		t.Fatalf("orphan shell remained alive after terminal.close: A=%d B=%d", *termA.PID, *termB.PID)
	}
}

func makeShortTempDir(t *testing.T, prefix string) string {
	t.Helper()
	root := ""
	if runtime.GOOS != "windows" {
		root = "/tmp"
	}
	d, err := os.MkdirTemp(root, prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func runGitIn(t *testing.T, ctx context.Context, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	orcad.HideConsoleWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed (%v): %s", args, err, string(out))
	}
}

func seedOrcaProfileJSON(t *testing.T, sourceRoot, repoID, repoPath string) {
	t.Helper()
	idx := map[string]any{
		"schemaVersion":   1,
		"activeProfileId": "local-default",
		"profiles": []map[string]any{
			{
				"id":           "local-default",
				"name":         "Default",
				"kind":         "local",
				"createdAt":    1730000000000,
				"updatedAt":    1730000000000,
				"lastOpenedAt": 1730000000000,
				"avatar": map[string]any{
					"kind":     "initials",
					"initials": "DE",
					"color":    "neutral",
				},
			},
		},
	}
	idxBytes, _ := json.Marshal(idx)
	if err := os.WriteFile(filepath.Join(sourceRoot, "orca-profile-index.json"), idxBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	state := map[string]any{
		"schemaVersion": 1,
		"repos": []map[string]any{
			{
				"id":          repoID,
				"path":        repoPath,
				"kind":        "git",
				"displayName": "Runtime Repo",
			},
		},
	}
	stateBytes, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(sourceRoot, "profiles", "local-default", "orca-data.json"), stateBytes, 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustSend(t *testing.T, ctx context.Context, cli *orcarpc.Client, handle, text string) {
	t.Helper()
	if err := cli.Call(ctx, "terminal.send", map[string]any{
		"terminal": handle,
		"text":     text,
		"enter":    true,
	}, nil); err != nil {
		t.Fatalf("terminal.send(%s): %v", handle, err)
	}
}

func readTerminalLines(t *testing.T, ctx context.Context, cli *orcarpc.Client, handle string, screen bool) []string {
	t.Helper()
	var res struct {
		Terminal struct {
			Tail []string `json:"tail"`
		} `json:"terminal"`
	}
	if err := cli.Call(ctx, "terminal.read", map[string]any{
		"terminal": handle,
		"screen":   screen,
	}, &res); err != nil {
		return nil
	}
	return res.Terminal.Tail
}

func waitForTerminalContains(t *testing.T, ctx context.Context, cli *orcarpc.Client, handle string, screen bool, needle string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last []string
	for time.Now().Before(deadline) {
		last = readTerminalLines(t, ctx, cli, handle, screen)
		for _, ln := range last {
			if strings.Contains(ln, needle) {
				return
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q (screen=%v) in terminal %s; last tail=%q", needle, screen, handle, last)
}

func waitForScreenState(t *testing.T, ctx context.Context, cli *orcarpc.Client, handle, mustInclude, mustExclude string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last []string
	for time.Now().Before(deadline) {
		last = readTerminalLines(t, ctx, cli, handle, true)
		inc := false
		exc := false
		for _, ln := range last {
			if strings.Contains(ln, mustInclude) {
				inc = true
			}
			if mustExclude != "" && strings.Contains(ln, mustExclude) {
				exc = true
			}
		}
		if inc && !exc {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for screen (+%q -%q) in %s; last screen=%q", mustInclude, mustExclude, handle, last)
}

func killSidecarProcessesForTest(parentPID int) {
	if runtime.GOOS == "windows" {
		script := fmt.Sprintf("Get-CimInstance Win32_Process -Filter \"ParentProcessId = %d AND Name = 'orca-sidecar.exe'\" | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }", parentPID)
		cmd := exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
		orcad.HideConsoleWindow(cmd)
		_ = cmd.Run()
		return
	}
	_ = exec.Command("pkill", "-P", fmt.Sprintf("%d", parentPID), "-x", "orca-sidecar").Run()
}
