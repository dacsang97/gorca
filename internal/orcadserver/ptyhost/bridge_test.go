package ptyhost

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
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
			case "resize", "clear", "dispose", "kill":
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
	_ = client2.Close()

	upgraded, err := StartManagedWithWorkerExec(ctx, selfExe, updatedBridgeBin, stateDir)
	if err != nil {
		t.Fatalf("adopt idle worker upgrade: %v", err)
	}
	defer upgraded.Close()
	if upgraded.Identity().SameInstance(workerIdentity) || upgraded.Identity().EntryPath != updatedBridgeBin {
		t.Fatalf("did not replace idle worker with updated helper: %+v", upgraded.Identity())
	}

	ep, _ := hostEndpoint(stateDir)
	outcome, err := CoordinateDaemonRetirement(ctx, protocolVersion, ep, filepath.Join(stateDir, "host.token"), filepath.Join(stateDir, "host.pid"))
	if err != nil || outcome != RetirementRetiredIdle {
		t.Fatalf("CoordinateDaemonRetirement = (%q, %v), want (%q, nil)", outcome, err, RetirementRetiredIdle)
	}
}
