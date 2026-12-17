package ptyhost

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("GORCA_TEST_MOCK_PTY_BRIDGE") == "1" {
		runMockPtyBridgeProcess()
		os.Exit(0)
	}
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == "--pty-daemon-worker" && i+1 < len(os.Args) {
			dir := os.Args[i+1]
			ptyBin := ""
			nonce := ""
			for j := 1; j < len(os.Args); j++ {
				if os.Args[j] == "--pty-host" && j+1 < len(os.Args) {
					ptyBin = os.Args[j+1]
				}
				if os.Args[j] == "--launch-nonce" && j+1 < len(os.Args) {
					nonce = os.Args[j+1]
				}
			}
			os.Exit(RunDaemonWorker(dir, ptyBin, nonce))
		}
	}
	os.Exit(m.Run())
}

func runMockPtyBridgeProcess() {
	for _, arg := range os.Args[1:] {
		if arg == "--version" || arg == "-V" {
			fmt.Println("orca-terminal-host 0.2.0")
			return
		}
	}

	var outMu sync.Mutex
	writer := bufio.NewWriter(os.Stdout)
	sendRaw := func(kind uint8, payload []byte) {
		outMu.Lock()
		defer outMu.Unlock()
		var hdr [5]byte
		binary.BigEndian.PutUint32(hdr[0:4], uint32(len(payload)))
		hdr[4] = kind
		_, _ = writer.Write(hdr[:])
		_, _ = writer.Write(payload)
		_ = writer.Flush()
	}
	sendJSON := func(v any) {
		b, _ := json.Marshal(v)
		sendRaw(kindEvtJSON, b)
	}
	sendData := func(ptyID uint32, fgPgid int32, data []byte) {
		buf := make([]byte, 8+len(data))
		binary.BigEndian.PutUint32(buf[0:4], ptyID)
		binary.BigEndian.PutUint32(buf[4:8], uint32(fgPgid))
		copy(buf[8:], data)
		sendRaw(kindEvtData, buf)
	}

	reader := bufio.NewReader(os.Stdin)
	var hdr [5]byte
	fencedDisposals := make(map[uint32]int)
	for {
		if _, err := io.ReadFull(reader, hdr[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(hdr[0:4])
		kind := hdr[4]
		body := make([]byte, n)
		if _, err := io.ReadFull(reader, body); err != nil {
			return
		}
		switch kind {
		case kindCmdWrite:
			if len(body) >= 4 {
				ptyID := binary.BigEndian.Uint32(body[0:4])
				input := string(body[4:])
				if strings.Contains(input, "EXIT_NOW") {
					sendJSON(map[string]any{"event": "exit", "ptyId": ptyID, "exitCode": 0, "signal": nil})
				} else {
					sendData(ptyID, 4242, []byte("ECHO:"+input))
				}
			}
		case kindCmdJSON:
			var cmd struct {
				ID    *uint64 `json:"id"`
				Op    string  `json:"op"`
				PtyID uint32  `json:"ptyId"`
				File  string  `json:"file"`
			}
			if json.Unmarshal(body, &cmd) != nil {
				continue
			}
			switch cmd.Op {
			case "ping":
				sendJSON(map[string]any{
					"id": cmd.ID,
					"ok": true,
					"payload": map[string]any{
						"pong":     true,
						"protocol": "pty-bridge-v1",
						"version":  "0.2.0",
						"pid":      os.Getpid(),
					},
				})
			case "spawn":
				if cmd.File == "mock-fenced-shell" {
					fencedDisposals[cmd.PtyID] = 0
				}
				sendJSON(map[string]any{
					"id": cmd.ID,
					"ok": true,
					"payload": map[string]any{
						"ptyId":            cmd.PtyID,
						"pid":              os.Getpid(),
						"ptsName":          "/dev/ttys999",
						"pidStartIdentity": 123456789,
						"hasJob":           true,
					},
				})
				sendData(cmd.PtyID, 4242, []byte("\x1b]2;MockBridgeTitle\x07\x1b[>5uREADY$ "))
			case "dispose":
				attempt, fenced := fencedDisposals[cmd.PtyID]
				if fenced {
					fencedDisposals[cmd.PtyID]++
					if attempt == 0 {
						sendJSON(map[string]any{"id": cmd.ID, "ok": false, "error": "dispose refused"})
						continue
					}
				}
				sendJSON(map[string]any{"id": cmd.ID, "ok": true, "payload": map[string]any{}})
				if fenced && attempt == 2 {
					sendJSON(map[string]any{"event": "exit", "ptyId": cmd.PtyID, "exitCode": 1})
				}
			case "resize", "clear", "kill":
				sendJSON(map[string]any{"id": cmd.ID, "ok": true, "payload": map[string]any{}})
			case "shutdown":
				sendJSON(map[string]any{"id": cmd.ID, "ok": true, "payload": map[string]any{"shuttingDown": true}})
				return
			}
		}
	}
}

func makeShortPtyTestDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	d, err := os.MkdirTemp("/tmp", "gpty-")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(d, 0o700)
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func writeMockBridgeWrapper(t *testing.T, dir string) string {
	t.Helper()
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// On Windows, copy selfExe and pass GORCA_TEST_MOCK_PTY_BRIDGE=1 in parent env.
		dst := filepath.Join(dir, "orca-terminal-host.exe")
		raw, rErr := os.ReadFile(selfExe)
		if rErr != nil {
			t.Fatal(rErr)
		}
		if wErr := os.WriteFile(dst, raw, 0o755); wErr != nil {
			t.Fatal(wErr)
		}
		return dst
	}
	script := filepath.Join(dir, "orca-terminal-host")
	content := fmt.Sprintf("#!/bin/sh\nexport GORCA_TEST_MOCK_PTY_BRIDGE=1\nexec %q \"$@\"\n", selfExe)
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestPtyBridgeV1DetachedWorkerSurvivalVTAndRetirement(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	base := makeShortPtyTestDir(t)
	stateDir := filepath.Join(base, "state")
	binDir := filepath.Join(base, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mockBridgeBin := writeMockBridgeWrapper(t, binDir)
	if runtime.GOOS == "windows" {
		t.Setenv("GORCA_TEST_MOCK_PTY_BRIDGE", "1")
	}
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	if !IsBridgeBinary(ctx, mockBridgeBin) {
		t.Fatal("expected IsBridgeBinary=true for 0.2.0 mock binary")
	}

	// On Windows, clear GORCA_TEST_MOCK_PTY_BRIDGE right after probing only if worker uses selfExe;
	// instead keep a dedicated worker copy without mock env on Windows.
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper uses POSIX sh; Windows exercises real PE helper in Windows CI")
	}

	t.Setenv("GORCA_PTY_WORKER_SELF_EXEC", "1")
	client1, err := StartWithWorkerExec(ctx, selfExe, mockBridgeBin, stateDir)
	if err != nil {
		t.Fatalf("StartWithWorkerExec: %v", err)
	}
	defer func() { _ = client1.Close() }()

	res, err := client1.CreateOrAttach(ctx, CreateRequest{
		SessionID: "term_bridge_1",
		CWD:       base,
		Cols:      80,
		Rows:      24,
	})
	if err != nil || !res.IsNew {
		t.Fatalf("CreateOrAttach failed: res=%+v err=%v", res, err)
	}

	// Wait for initial prompt + OSC title + Kitty keyboard flags to land on stream
	deadline := time.Now().Add(3 * time.Second)
	sawPrompt := false
	for time.Now().Before(deadline) && !sawPrompt {
		select {
		case f := <-client1.Events():
			if f.Kind == StreamDataFrame && strings.Contains(string(f.Data), "READY$") {
				sawPrompt = true
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
	if !sawPrompt {
		t.Fatal("did not receive initial READY$ frame over binary-v1 stream")
	}

	// While session is alive, RetireIdle MUST return false (busy)!
	retiring, err := client1.RetireIdle(ctx, client1.Identity())
	if err != nil || retiring {
		t.Fatalf("expected RetireIdle=false while session is alive, got retiring=%v err=%v", retiring, err)
	}

	// Disconnect client1 completely (simulating Go `orcad` restart) and reconnect client2!
	workerIdentity := client1.Identity()
	_ = client1.Close()
	newBinDir := filepath.Join(base, "updated")
	if err := os.Mkdir(newBinDir, 0o700); err != nil {
		t.Fatal(err)
	}
	updatedBridgeBin := writeMockBridgeWrapper(t, newBinDir)

	client2, err := StartManagedWithWorkerExec(ctx, selfExe, updatedBridgeBin, stateDir)
	if err != nil {
		t.Fatalf("reconnect StartWithWorkerExec failed: %v", err)
	}
	defer func() { _ = client2.Close() }()
	if !client2.Identity().SameInstance(workerIdentity) {
		t.Fatalf("expected reconnected client to attach to surviving worker %+v, got %+v", workerIdentity, client2.Identity())
	}
	if client1.StaleBuild() || !client2.StaleBuild() {
		t.Fatalf("StaleBuild = %v for the fresh worker and %v for the busy older one; want false, true", client1.StaleBuild(), client2.StaleBuild())
	}

	if err := client2.Write(ctx, "term_bridge_1", "hello-vt\r\n"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	var vis struct {
		Snapshot vtSnapshotPayload `json:"snapshot"`
	}
	if err := client2.Call(ctx, "getSnapshot", map[string]any{
		"sessionId":         "term_bridge_1",
		"visibleProjection": true,
	}, &vis); err != nil {
		t.Fatalf("getSnapshot visibleProjection: %v", err)
	}
	if vis.Snapshot.LastTitle != "MockBridgeTitle" {
		t.Fatalf("lastTitle = %q, want MockBridgeTitle", vis.Snapshot.LastTitle)
	}
	if vis.Snapshot.Modes.KittyKeyboardFlags == nil || *vis.Snapshot.Modes.KittyKeyboardFlags != 5 {
		t.Fatalf("kittyKeyboardFlags = %v, want 5", vis.Snapshot.Modes.KittyKeyboardFlags)
	}
	if vis.Snapshot.VisibleProjection == nil || !strings.Contains(strings.Join(vis.Snapshot.VisibleProjection.Lines, "\n"), "ECHO:hello-vt") {
		t.Fatalf("visibleProjection missing ECHO:hello-vt: %+v", vis.Snapshot.VisibleProjection)
	}

	// Verify Resize invalidates stale rawPrimary cursor bytes and updates ListSessions LastTitle + cols/rows!
	if err := client2.Resize(ctx, "term_bridge_1", 88, 65); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	var resizedSnap struct {
		Snapshot vtSnapshotPayload `json:"snapshot"`
	}
	if err := client2.Call(ctx, "getSnapshot", map[string]any{
		"sessionId": "term_bridge_1",
	}, &resizedSnap); err != nil {
		t.Fatalf("getSnapshot after resize: %v", err)
	}
	if resizedSnap.Snapshot.Cols != 88 || resizedSnap.Snapshot.Rows != 65 || resizedSnap.Snapshot.SnapshotANSI == "" {
		t.Fatalf("expected reflowed SnapshotANSI at 88x65 after resize, got cols=%d rows=%d snapLen=%d", resizedSnap.Snapshot.Cols, resizedSnap.Snapshot.Rows, len(resizedSnap.Snapshot.SnapshotANSI))
	}
	listedAfter, err := client2.ListSessions(ctx)
	if err != nil || len(listedAfter.Sessions) != 1 || listedAfter.Sessions[0].LastTitle != "MockBridgeTitle" {
		t.Fatalf("expected ListSessions to surface LastTitle=MockBridgeTitle, got %+v err=%v", listedAfter, err)
	}

	// Kill the session, then verify CoordinateDaemonRetirement cleanly retires the idle worker!
	if err := client2.Kill(ctx, "term_bridge_1"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	var closedSnap struct {
		Snapshot vtSnapshotPayload `json:"snapshot"`
	}
	if err := client2.Call(ctx, "getSnapshot", map[string]any{"sessionId": "term_bridge_1"}, &closedSnap); err != nil {
		t.Fatalf("read exit evidence: %v", err)
	}
	if cause := closedSnap.Snapshot.Exit; cause == nil || !cause.Closed || cause.ExitCode != nil {
		t.Fatalf("explicitly closed PTY must not record a successful exit: %+v", cause)
	}
	if err := client2.Write(ctx, "term_bridge_1", "must not be accepted"); err == nil {
		t.Fatal("reading a retained exit snapshot must not make the PTY writable")
	}
	_ = client2.Close()

	upgraded, err := StartManagedWithWorkerExec(ctx, selfExe, updatedBridgeBin, stateDir)
	if err != nil {
		t.Fatalf("adopt idle worker upgrade: %v", err)
	}
	defer upgraded.Close()
	if upgraded.Identity().SameInstance(workerIdentity) || upgraded.Identity().EntryPath != updatedBridgeBin {
		t.Fatalf("did not replace idle worker with updated helper: %+v", upgraded.Identity())
	}
	if upgraded.StaleBuild() {
		t.Fatal("a worker started on the current build must not be reported stale")
	}

	ep, _ := hostEndpoint(stateDir)
	outcome, err := CoordinateDaemonRetirement(ctx, protocolVersion, ep, filepath.Join(stateDir, "host.token"), filepath.Join(stateDir, "host.pid"))
	if err != nil || outcome != RetirementRetiredIdle {
		t.Fatalf("CoordinateDaemonRetirement = (%q, %v), want (%q, nil)", outcome, err, RetirementRetiredIdle)
	}
}

func TestForceRetireHostReplacesABusyOlderWorker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell wrapper uses POSIX sh; Windows exercises real PE helper in Windows CI")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	base := makeShortPtyTestDir(t)
	stateDir := filepath.Join(base, "state")
	binDir := filepath.Join(base, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldBridge := writeMockBridgeWrapper(t, binDir)
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORCA_PTY_WORKER_SELF_EXEC", "1")

	old, err := StartWithWorkerExec(ctx, selfExe, oldBridge, stateDir)
	if err != nil {
		t.Fatalf("StartWithWorkerExec: %v", err)
	}
	if _, err := old.CreateOrAttach(ctx, CreateRequest{SessionID: "term_live", CWD: base, Cols: 80, Rows: 24}); err != nil {
		t.Fatalf("CreateOrAttach: %v", err)
	}
	oldIdentity := old.Identity()
	_ = old.Close()

	outcome, err := ForceRetireHost(ctx, stateDir)
	if err != nil || outcome != RetirementRetiredIdle {
		t.Fatalf("ForceRetireHost = (%q, %v), want (%q, nil)", outcome, err, RetirementRetiredIdle)
	}

	newDir := filepath.Join(base, "updated")
	if err := os.Mkdir(newDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fresh, err := StartManagedWithWorkerExec(ctx, selfExe, writeMockBridgeWrapper(t, newDir), stateDir)
	if err != nil {
		t.Fatalf("start after forced retirement: %v", err)
	}
	defer fresh.Close()
	if fresh.Identity().SameInstance(oldIdentity) || fresh.StaleBuild() {
		t.Fatalf("expected a fresh current worker, got %+v (stale %v)", fresh.Identity(), fresh.StaleBuild())
	}
	listed, err := fresh.ListSessions(ctx)
	if err != nil || len(listed.Sessions) != 0 {
		t.Fatalf("terminals of the retired worker survived: %+v, %v", listed, err)
	}
}

func TestWorkerStreamAttachAndResizeMetadataSkipHistory(t *testing.T) {
	vt := newVTState(40, 4, "")
	vt.Feed([]byte("old scrollback\r\n\x1b[?1049h"))
	seq := vt.Feed([]byte("live screen"))
	w := &daemonWorker{sessionsByHandle: map[string]*workerSession{
		"term_one": {sessionID: "term_one", incarnationID: "first", vt: vt, alive: true},
	}}
	call := func(method, payload string) []byte {
		t.Helper()
		result, err := w.handleControl(t.Context(), method, json.RawMessage(payload))
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	attach := call("createOrAttach", `{"sessionId":"term_one","attachOnly":true,"skipSnapshot":true}`)
	meta := call("getSnapshot", `{"sessionId":"term_one","metadataOnly":true}`)
	var reply struct {
		Snapshot vtSnapshotPayload `json:"snapshot"`
	}
	if json.Unmarshal(meta, &reply) != nil || reply.Snapshot.OutputSequence != seq || !reply.Snapshot.Modes.AlternateScreen {
		t.Fatalf("resize lost the live sequence or alternate screen: %s", meta)
	}
	for _, data := range [][]byte{attach, meta} {
		if strings.Contains(string(data), "live screen") || strings.Contains(string(data), "old scrollback") {
			t.Fatalf("stream control replayed terminal content: %s", data)
		}
	}
	full := call("createOrAttach", `{"sessionId":"term_one","attachOnly":true}`)
	if !strings.Contains(string(full), "live screen") {
		t.Fatalf("regular attachment did not return the screen: %s", full)
	}
	if _, err := w.handleControl(t.Context(), "createOrAttach", json.RawMessage(`{"sessionId":"missing","attachOnly":true,"skipSnapshot":true}`)); err == nil {
		t.Fatal("stream attached to a missing terminal")
	}
}

func TestWorkerFencedKillRequiresNativeExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t.Setenv("GORCA_TEST_MOCK_PTY_BRIDGE", "1")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	w := &daemonWorker{
		sessionsByHandle: make(map[string]*workerSession),
		sessionsByPtyID:  make(map[uint32]*workerSession),
	}
	bridge, _, err := StartBridge(ctx, binary, t.TempDir(), w.onPtyData, w.onPtyEvent)
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	w.bridge = bridge

	const sessionID = "term_fenced"
	create := json.RawMessage(`{"sessionId":"term_fenced","shellOverride":"mock-fenced-shell","historySeed":"prior terminal history"}`)
	created, err := w.handleControl(ctx, "createOrAttach", create)
	if err != nil {
		t.Fatal(err)
	}
	first := created.(CreateResult)
	if !first.HistorySeeded || !strings.Contains(string(first.Snapshot), "prior terminal history") {
		t.Fatalf("wake history missing from the new terminal snapshot: %+v", first)
	}

	checkAttached := func(incarnation string) {
		t.Helper()
		attached, err := w.handleControl(ctx, "createOrAttach", json.RawMessage(`{"sessionId":"term_fenced","attachOnly":true}`))
		if err != nil || attached.(CreateResult).IncarnationID != incarnation {
			t.Fatalf("original incarnation should still be attachable: %+v, %v", attached, err)
		}
	}
	for _, guard := range []string{"requireNoAgentOwner", "requireUnattached"} {
		payload := json.RawMessage(fmt.Sprintf(`{"sessionId":%q,"expectedIncarnationId":%q,%q:true}`, sessionID, first.IncarnationID, guard))
		if got, err := w.handleControl(ctx, "killFenced", payload); err != nil || got != (KillResult{Outcome: "skipped", Reason: "unsupported"}) {
			t.Fatalf("%s without worker evidence = %+v, %v; want skipped", guard, got, err)
		}
	}

	if got, err := w.killFenced(ctx, sessionID, first.IncarnationID, false); err == nil || !strings.Contains(err.Error(), "dispose refused") {
		t.Fatalf("bridge refusal = %+v, %v; want disposal error", got, err)
	}
	checkAttached(first.IncarnationID)

	waitCtx, stopWaiting := context.WithTimeout(ctx, 500*time.Millisecond)
	defer stopWaiting()
	if got, err := w.killFenced(waitCtx, sessionID, first.IncarnationID, false); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "confirm PTY exit") {
		t.Fatalf("dispose acknowledged without exit = %+v, %v; want unconfirmed exit error", got, err)
	}
	checkAttached(first.IncarnationID)

	if got, err := w.killFenced(ctx, sessionID, first.IncarnationID, false); err != nil || got.Outcome != "killed" {
		t.Fatalf("dispose with native exit = %+v, %v; want killed", got, err)
	}
	if got, err := w.killFenced(ctx, sessionID, first.IncarnationID, false); err != nil || got.Outcome != "already_gone" {
		t.Fatalf("repeated fenced kill = %+v, %v; want already gone", got, err)
	}

	recreated, err := w.handleControl(ctx, "createOrAttach", create)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := w.killFenced(ctx, sessionID, first.IncarnationID, false); err != nil || got != (KillResult{Outcome: "skipped", Reason: "incarnation_mismatch"}) {
		t.Fatalf("stale-incarnation kill = %+v, %v; want skipped", got, err)
	}
	checkAttached(recreated.(CreateResult).IncarnationID)
}

func TestManagedDaemonMatchesCurrentBuildChecksWorkerExecutableAndSymlinkUpdates(t *testing.T) {
	base := t.TempDir()
	bridgeBin := filepath.Join(base, "orca-terminal-host")
	workerV1 := filepath.Join(base, "image-v1", "orcad")
	workerV2 := filepath.Join(base, "image-v2", "orcad")
	currentLink := filepath.Join(base, "current")

	for _, p := range []string{bridgeBin, workerV1, workerV2} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("bin"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(workerV1, t0, t0)
	t2 := time.Now()
	_ = os.Chtimes(workerV2, t2, t2)

	if err := os.Symlink(filepath.Join(base, "image-v1"), currentLink); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	currentWorker := filepath.Join(currentLink, "orcad")

	ident := Identity{
		PID:             1234,
		StartedAtMS:     float64(t0.Add(time.Minute).UnixMilli()),
		EntryPath:       bridgeBin,
		SpawnerExecPath: workerV1,
	}
	if !managedDaemonMatchesCurrentBuild(ident, bridgeBin, currentWorker) {
		t.Fatal("expected daemon running image-v1 to match current -> image-v1")
	}

	// Flip `current` symlink to `image-v2` while `orca-terminal-host` (`EntryPath`) stays unchanged:
	// `managedDaemonMatchesCurrentBuild` must detect the updated Go worker binary so idle daemons retire!
	_ = os.Remove(currentLink)
	if err := os.Symlink(filepath.Join(base, "image-v2"), currentLink); err != nil {
		t.Fatal(err)
	}
	if managedDaemonMatchesCurrentBuild(ident, bridgeBin, currentWorker) {
		t.Fatal("expected outdated worker (image-v1) to mismatch after current -> image-v2 switch")
	}

	// Also verify older workers that stored the unresolved `current/orcad` symlink path retire via mtime check.
	legacyIdent := Identity{
		PID:             1234,
		StartedAtMS:     float64(t0.Add(time.Minute).UnixMilli()),
		EntryPath:       bridgeBin,
		SpawnerExecPath: currentWorker,
	}
	if managedDaemonMatchesCurrentBuild(legacyIdent, bridgeBin, currentWorker) {
		t.Fatal("expected legacy symlinked worker started before image-v2 mtime to mismatch")
	}
}
