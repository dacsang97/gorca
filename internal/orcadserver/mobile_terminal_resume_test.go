package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestMain(m *testing.M) {
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == "--agent-relay-worker" && i+1 < len(os.Args) {
			if err := RunAgentRelayWorker(os.Args[i+1]); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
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
			os.Exit(ptyhost.RunDaemonWorker(dir, ptyBin, nonce))
		}
	}
	os.Exit(m.Run())
}

func jsTextDecoderUTF16Len(s string) uint64 {
	return uint64(len(utf16.Encode([]rune(s))))
}

func TestStreamTokenManagerUTF16ResumeAndFallbacks(t *testing.T) {
	// 1. Verify WHATWG UTF-8 -> UTF-16 unit calculation across ASCII, CJK, emoji surrogate pairs, and split bytes.
	sample := "ASCII-你好世界-😀🚀- café\r\n"
	if got, want := whatwgUTF16Units([]byte(sample)), jsTextDecoderUTF16Len(sample); got != want {
		t.Fatalf("whatwgUTF16Units(%q) = %d, want %d", sample, got, want)
	}
	// Split 4-byte emoji F0 9F 98 80 into [F0 9F] (1 maximal subpart -> 1 U+FFFD) and [98 80] (2 continuations -> 2 U+FFFD).
	emoji := []byte("😀")
	if got := whatwgUTF16Units(emoji[:2]); got != 1 {
		t.Fatalf("split prefix F0 9F units = %d, want 1", got)
	}
	if got := whatwgUTF16Units(emoji[2:]); got != 2 {
		t.Fatalf("split tail 98 80 units = %d, want 2", got)
	}

	// 2. Reproduce the exact bug where UTF-16 `units` (e.g. >1200) vastly exceeds `ptySeq` (e.g. 25),
	//    covering both 0-missed-chunk resume and multi-chunk disconnected output + half-open socket drops.
	mgr := newStreamTokenManager()
	const (
		devA  = "dev-mobile-a"
		devB  = "dev-mobile-b"
		ptyID = "term_UTF16_TEST"
	)
	mgr.notePtyGeometry(ptyID, 80, 24)
	tok := mgr.registerLive(devA, ptyID, 5, 80, 24)
	mgr.anchorLive(tok, 5, 80, 24)

	var clientUnitsAtSeq20 uint64
	var clientUnitsAtSeq22 uint64
	for seq := uint64(6); seq <= 22; seq++ {
		chunk := []byte(fmt.Sprintf("[%02d] 你好😀-%s\r\n", seq, strings.Repeat("x", 64)))
		mgr.notePtyOutput(ptyID, seq, chunk)
		mgr.noteOutput(tok, seq, 80, 24, chunk)
		if seq == 20 {
			// Simulate client having processed up to seq 20 while seq 21..22 were lost in dead TCP buffer.
			clientUnitsAtSeq20 = mgr.live[tok].sentUnits
		}
		if seq == 22 {
			clientUnitsAtSeq22 = mgr.live[tok].sentUnits
		}
	}
	if clientUnitsAtSeq20 <= 1000 {
		t.Fatalf("expected cumulative UTF-16 units > 1000 while ptySeq=20, got %d", clientUnitsAtSeq20)
	}

	// Emit chunks 23..25 while Mobile is disconnected.
	for seq := uint64(23); seq <= 25; seq++ {
		chunk := []byte(fmt.Sprintf("[%02d] offline-🚀\r\n", seq))
		mgr.notePtyOutput(ptyID, seq, chunk)
	}
	mgr.releaseLive(tok)

	// Wrong device cannot spend or claim devA's token.
	if _, _, ok := mgr.claimResume(tok, devB, ptyID, clientUnitsAtSeq20, 25, 80, 24); ok {
		t.Fatal("wrong device claimed streamToken")
	}

	// Valid resume from checkpoint seq=20 (`clientUnitsAtSeq20` > 1000, `currentPtySeq` = 25):
	// must replay chunks 21..25 (5 chunks) and anchor at ptySeq=25 (never setting anchorSeq=units!).
	missed, anchor, ok := mgr.claimResume(tok, devA, ptyID, clientUnitsAtSeq20, 25, 80, 24)
	if !ok || len(missed) != 5 || anchor != 25 {
		t.Fatalf("claimResume = (len=%d, anchor=%d, ok=%v), want (5, 25, true)", len(missed), anchor, ok)
	}
	if missed[0].EndSeq != 21 || missed[4].EndSeq != 25 {
		t.Fatalf("unexpected missed seq range: %d..%d", missed[0].EndSeq, missed[4].EndSeq)
	}
	// Single-use token cannot be reused.
	if _, _, ok := mgr.claimResume(tok, devA, ptyID, clientUnitsAtSeq20, 25, 80, 24); ok {
		t.Fatal("reused spent streamToken")
	}

	// 3. Zero-missed-chunk resume (`units == clientUnitsAtSeq22` > 1200, `currentPtySeq == 22`)
	//    must return `anchor == 22` (NOT `clientUnitsAtSeq22`!).
	tokZero := mgr.registerLive(devA, ptyID, 22, 80, 24)
	mgr.notePtyOutput(ptyID, 26, []byte(strings.Repeat("😀", 700))) // 1400 UTF-16 units in 1 chunk!
	mgr.noteOutput(tokZero, 26, 80, 24, []byte(strings.Repeat("😀", 700)))
	zeroUnits := mgr.live[tokZero].sentUnits
	if zeroUnits != 1400 {
		t.Fatalf("zeroUnits = %d, want 1400", zeroUnits)
	}
	mgr.releaseLive(tokZero)
	missedZero, anchorZero, ok := mgr.claimResume(tokZero, devA, ptyID, zeroUnits, 26, 80, 24)
	if !ok || len(missedZero) != 0 || anchorZero != 26 {
		t.Fatalf("0-chunk claimResume = (len=%d, anchor=%d, ok=%v), want (0, 26, true); clientUnitsAtSeq22=%d",
			len(missedZero), anchorZero, ok, clientUnitsAtSeq22)
	}

	// 4. Unit mismatch / unrecorded offset fails closed -> full snapshot fallback.
	tokBadUnit := mgr.registerLive(devA, ptyID, 26, 80, 24)
	mgr.notePtyOutput(ptyID, 27, []byte("hello"))
	mgr.noteOutput(tokBadUnit, 27, 80, 24, []byte("hello"))
	mgr.releaseLive(tokBadUnit)
	if _, _, ok := mgr.claimResume(tokBadUnit, devA, ptyID, 99999, 27, 80, 24); ok {
		t.Fatal("mismatched units should fall back to full snapshot")
	}

	// 5. Resize while disconnected (even resize narrow and back to 80x24!) bumps epoch -> fallback.
	tokResize := mgr.registerLive(devA, ptyID, 27, 80, 24)
	mgr.releaseLive(tokResize)
	mgr.notePtyGeometry(ptyID, 60, 24)
	mgr.notePtyGeometry(ptyID, 80, 24)
	if _, _, ok := mgr.claimResume(tokResize, devA, ptyID, 0, 27, 80, 24); ok {
		t.Fatal("resize while disconnected must invalidate raw chunk resume")
	}

	// 6. Mid-stream snapshot (`invalidateStream`) and ring eviction (`> maxPtyOutputRingBytes`) -> fallback.
	tokMid := mgr.registerLive(devA, ptyID, 27, 80, 24)
	mgr.invalidateStream(tokMid)
	mgr.releaseLive(tokMid)
	if _, _, ok := mgr.claimResume(tokMid, devA, ptyID, 0, 27, 80, 24); ok {
		t.Fatal("mid-stream snapshot invalidated token must not resume")
	}

	tokEvict := mgr.registerLive(devA, ptyID, 27, 80, 24)
	mgr.releaseLive(tokEvict)
	bigChunk := bytes.Repeat([]byte("A"), 32*1024)
	for seq := uint64(28); seq <= 40; seq++ {
		mgr.notePtyOutput(ptyID, seq, bigChunk)
	}
	if _, _, ok := mgr.claimResume(tokEvict, devA, ptyID, 0, 40, 80, 24); ok {
		t.Fatal("evicted ring window must fall back to full snapshot")
	}
}

func TestMobileTerminalUnsubscribeUTF16ResumeAndReplayEndBarrier(t *testing.T) {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	ptyBin := strings.TrimSpace(os.Getenv("GORCA_TEST_RUST_PTY_BIN"))
	if ptyBin == "" {
		if cfg, err := os.UserConfigDir(); err == nil {
			activePath := filepath.Join(cfg, "GOrca", "orca-helpers", "pty-bridge-v1", runtime.GOOS+"-"+runtime.GOARCH, "active.json")
			if raw, rErr := os.ReadFile(activePath); rErr == nil {
				var rec struct {
					Dir string `json:"directory"`
				}
				if json.Unmarshal(raw, &rec) == nil && rec.Dir != "" {
					cand := filepath.Join(filepath.Dir(activePath), rec.Dir, "orca-terminal-host"+ext)
					if st, sErr := os.Stat(cand); sErr == nil && st.Mode().IsRegular() {
						ptyBin = cand
					}
				}
			}
		}
	}
	if ptyBin == "" {
		cand := filepath.Join("..", "..", "resources", runtime.GOOS+"-"+runtime.GOARCH, "orcad", "orca-terminal-host"+ext)
		if abs, err := filepath.Abs(cand); err == nil {
			if st, sErr := os.Stat(abs); sErr == nil && st.Mode().IsRegular() {
				ptyBin = abs
			}
		}
	}
	if ptyBin == "" {
		t.Skip("orca-terminal-host binary not available for live Mobile terminal resume test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	fakeHome := makeShortTestDir(t, "gp-p2-res-")
	t.Setenv("HOME", fakeHome)
	t.Setenv("APPDATA", fakeHome)
	t.Setenv("ORCA_USER_DATA", filepath.Join(fakeHome, "empty-orca"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(fakeHome, "empty-orca"))
	t.Setenv("GORCA_PTY_WORKER_SELF_EXEC", "1")

	srvRoot := filepath.Join(fakeHome, "srv")
	if err := os.MkdirAll(srvRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(srvRoot, ".gorca-go-orcad"), []byte("gorca-go-orcad\n"), 0o600)

	projDir := filepath.Join(fakeHome, "proj")
	_ = os.MkdirAll(projDir, 0o755)

	var readyBuf bytes.Buffer
	runCtx, stopSrv := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- RunWithOptions(runCtx, srvRoot, "", ptyBin, "", &readyBuf, RunOptions{
			AllowDeferredImport: true,
		})
	}()
	defer func() {
		stopSrv()
		select {
		case <-doneCh:
		case <-time.After(3 * time.Second):
		}
		cleanCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		if host, hErr := ptyhost.Start(cleanCtx, ptyBin, filepath.Join(srvRoot, "native-pty")); hErr == nil {
			if list, lErr := host.ListSessions(cleanCtx); lErr == nil {
				for _, s := range list.Sessions {
					_ = host.Kill(cleanCtx, s.SessionID)
				}
			}
			_, _ = ptyhost.RetireIdle(cleanCtx, host, host.Identity())
			_ = host.Close()
		}
	}()

	var meta *orcad.RuntimeMetadata
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case rErr := <-doneCh:
			t.Fatalf("RunWithOptions exited early: %v", rErr)
		default:
		}
		if m, err := orcad.ReadRuntimeMetadata(srvRoot); err == nil && m.RuntimeID != "" {
			meta = m
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if meta == nil {
		t.Fatal("timed out waiting for runtime metadata")
	}

	lc, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	defer lc.Close()

	_ = lc.Call(ctx, "repo.add", map[string]any{"kind": "folder", "path": projDir}, nil)
	var wtList struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := lc.Call(ctx, "worktree.list", map[string]any{}, &wtList); err != nil || len(wtList.Worktrees) == 0 {
		t.Fatalf("worktree.list: %v", err)
	}
	wtID := wtList.Worktrees[0].ID

	offer, err := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "mobile",
		Address: "127.0.0.1",
	})
	if err != nil || !offer.Available {
		t.Fatalf("CreatePairingOffer: %v", err)
	}
	decoded, err := orcarpc.DecodePairingOffer(offer.PairingURL)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := orcarpc.DecodeBase64Key32(decoded.PublicKeyB64)
	if err != nil {
		t.Fatal(err)
	}

	wsMob := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         decoded.Endpoint,
		DeviceToken:      decoded.DeviceToken,
		PinnedDesktopPub: pin,
		DisableReconnect: true,
	})
	if err := wsMob.Connect(ctx); err != nil {
		t.Fatalf("wsMob.Connect: %v", err)
	}
	defer wsMob.Close()

	var mobSt orcarpc.StatusResult
	if err := wsMob.Call(ctx, "status.get", map[string]any{}, &mobSt); err != nil {
		t.Fatalf("mobile status.get: %v", err)
	}
	if !slices.Contains(mobSt.Capabilities, TerminalSubscribeReplayEndCapability) {
		t.Fatalf("mobile status.get missing %q capability", TerminalSubscribeReplayEndCapability)
	}

	shellCmd := "/bin/sh"
	if runtime.GOOS == "windows" {
		shellCmd = "cmd.exe"
	}
	var created struct {
		Terminal orcarpc.TerminalInfo `json:"terminal"`
	}
	if err := wsMob.Call(ctx, "terminal.create", map[string]any{
		"worktree": "id:" + wtID,
		"shell":    shellCmd,
		"cols":     90,
		"rows":     28,
	}, &created); err != nil {
		t.Fatalf("terminal.create: %v", err)
	}
	handle := created.Terminal.Handle

	var (
		frameMu        sync.Mutex
		framesByStream = make(map[uint32][]orcarpc.TerminalStreamFrame)
		bytesByStream  = make(map[uint32]int)
	)
	wsMob.SetBinaryHandler(func(raw []byte) {
		f, fErr := orcarpc.DecodeTerminalStreamFrame(raw)
		if fErr != nil {
			return
		}
		cp := f
		cp.Payload = append([]byte(nil), f.Payload...)
		frameMu.Lock()
		framesByStream[f.StreamID] = append(framesByStream[f.StreamID], cp)
		bytesByStream[f.StreamID] += len(raw)
		frameMu.Unlock()
	})

	waitCond := func(desc string, fn func() bool) {
		t.Helper()
		dl := time.Now().Add(15 * time.Second)
		for time.Now().Before(dl) {
			if fn() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}

	// Seed rich scrollback (> 4.5 KiB) via a single compact loop (< 160 bytes of TTY input, well below Darwin's 1024-byte
	// MAX_INPUT canonical queue even under heavy multi-package CPU load) and wait until `PRE_HISTORY_39_` settles.
	preHistCmd := fmt.Sprintf("i=0; while [ $i -lt 40 ]; do echo \"PRE_HISTORY_${i}_你好世界_😀_%s\"; i=$((i+1)); done", strings.Repeat("H", 72))
	if runtime.GOOS == "windows" {
		preHistCmd = fmt.Sprintf("for /L %%i in (0,1,39) do @echo PRE_HISTORY_%%i_你好世界_😀_%s", strings.Repeat("H", 72))
	}
	if err := lc.Call(ctx, "terminal.send", map[string]any{
		"terminal": handle,
		"text":     preHistCmd,
		"enter":    true,
	}, nil); err != nil {
		t.Fatalf("terminal.send preHistCmd: %v", err)
	}
	waitCond("PRE_HISTORY_39 settled before subscribe 1", func() bool {
		var rd struct {
			Terminal struct {
				Tail []string `json:"tail"`
			} `json:"terminal"`
		}
		if err := lc.Call(ctx, "terminal.read", map[string]any{"terminal": handle, "scrollbackRows": 500}, &rd); err != nil {
			return false
		}
		return strings.Contains(strings.Join(rd.Terminal.Tail, "\n"), "PRE_HISTORY_39_")
	})

	// 1. Initial subscribe (`stream 1`)
	subCtx1, cancelSub1 := context.WithCancel(ctx)
	defer cancelSub1()
	subCh1, err := wsMob.Subscribe(subCtx1, "terminal.subscribe", map[string]any{
		"terminal":     handle,
		"viewport":     map[string]any{"cols": 90, "rows": 28},
		"client":       map[string]any{"type": "mobile", "id": "mob-client-1"},
		"capabilities": map[string]any{"terminalBinaryStream": 1, "outputAck": 1, "replayEnd": 1},
	})
	if err != nil {
		t.Fatalf("subscribe 1: %v", err)
	}
	var sub1 struct {
		StreamID    uint32 `json:"streamId"`
		StreamToken string `json:"streamToken"`
		Resumed     bool   `json:"resumed"`
	}
	select {
	case msg := <-subCh1:
		_ = json.Unmarshal(msg, &sub1)
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for subscribed 1")
	}
	if sub1.StreamToken == "" || sub1.Resumed {
		t.Fatalf("unexpected sub1: %+v", sub1)
	}

	// Wait for initial OpSnapshotEnd, then push >1200 UTF-16 code units of live output (<30 PTY chunks).
	waitCond("stream 1 snapshot end", func() bool {
		frameMu.Lock()
		defer frameMu.Unlock()
		for _, f := range framesByStream[sub1.StreamID] {
			if f.Opcode == orcarpc.OpSnapshotEnd {
				return true
			}
		}
		return false
	})

	liveBatchCmd := fmt.Sprintf("i=0; while [ $i -lt 12 ]; do echo \"LIVE_BATCH_${i}_你好_😀🚀_%s\"; i=$((i+1)); done", strings.Repeat("Z", 84))
	if runtime.GOOS == "windows" {
		liveBatchCmd = fmt.Sprintf("for /L %%i in (0,1,11) do @echo LIVE_BATCH_%%i_你好_😀🚀_%s", strings.Repeat("Z", 84))
	}
	if err := lc.Call(ctx, "terminal.send", map[string]any{
		"terminal": handle,
		"text":     liveBatchCmd,
		"enter":    true,
	}, nil); err != nil {
		t.Fatalf("terminal.send liveBatchCmd: %v", err)
	}
	var stream1Units uint64
	waitCond("stream 1 live output > 1200 UTF-16 units", func() bool {
		frameMu.Lock()
		defer frameMu.Unlock()
		var u uint64
		var combined bytes.Buffer
		for _, f := range framesByStream[sub1.StreamID] {
			if f.Opcode == orcarpc.OpOutput {
				u += whatwgUTF16Units(f.Payload)
				combined.Write(f.Payload)
			}
		}
		stream1Units = u
		return bytes.Contains(combined.Bytes(), []byte("LIVE_BATCH_11_")) && u > 1200
	})
	time.Sleep(80 * time.Millisecond)
	frameMu.Lock()
	stream1Units = 0
	for _, f := range framesByStream[sub1.StreamID] {
		if f.Opcode == orcarpc.OpOutput {
			stream1Units += whatwgUTF16Units(f.Payload)
		}
	}
	fullAttachBytes := bytesByStream[sub1.StreamID]
	stream1FrameCount := len(framesByStream[sub1.StreamID])
	frameMu.Unlock()

	// 2. Unsubscribe using Mobile's real `{ subscriptionId, client: { id } }` contract (no `terminal` or `streamId`!).
	if err := wsMob.Call(ctx, "terminal.unsubscribe", map[string]any{
		"subscriptionId": handle + ":mob-client-1",
		"client":         map[string]any{"id": "mob-client-1"},
	}, nil); err != nil {
		t.Fatalf("terminal.unsubscribe: %v", err)
	}
	cancelSub1()

	// 3. Emit missed output while unsubscribed, and verify stream 1 receives ZERO leaked frames!
	_ = lc.Call(ctx, "terminal.send", map[string]any{
		"terminal": handle,
		"text":     "echo MISSED_WHILE_OFFLINE_你好😀",
		"enter":    true,
	}, nil)
	time.Sleep(200 * time.Millisecond)
	frameMu.Lock()
	if got := len(framesByStream[sub1.StreamID]); got != stream1FrameCount {
		frameMu.Unlock()
		t.Fatalf("unsubscribed stream 1 leaked %d extra frames", got-stream1FrameCount)
	}
	frameMu.Unlock()

	// 4. Resubscribe (`stream 2`) with `resume: { streamToken, units: stream1Units }` + `replayEnd: 1`!
	subCtx2, cancelSub2 := context.WithCancel(ctx)
	defer cancelSub2()
	subCh2, err := wsMob.Subscribe(subCtx2, "terminal.subscribe", map[string]any{
		"terminal":     handle,
		"viewport":     map[string]any{"cols": 90, "rows": 28},
		"client":       map[string]any{"type": "mobile", "id": "mob-client-1"},
		"capabilities": map[string]any{"terminalBinaryStream": 1, "outputAck": 1, "replayEnd": 1},
		"resume": map[string]any{
			"streamToken": sub1.StreamToken,
			"units":       stream1Units,
		},
	})
	if err != nil {
		t.Fatalf("subscribe 2: %v", err)
	}
	var sub2 struct {
		StreamID       uint32 `json:"streamId"`
		StreamToken    string `json:"streamToken"`
		Resumed        bool   `json:"resumed"`
		ReplayEnd      bool   `json:"replayEnd"`
		ReplayedChunks int    `json:"replayedChunks"`
	}
	select {
	case msg := <-subCh2:
		_ = json.Unmarshal(msg, &sub2)
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for subscribed 2")
	}
	if !sub2.Resumed || !sub2.ReplayEnd || sub2.StreamToken == "" {
		t.Fatalf("expected resumed=true & replayEnd=true on sub2, got %+v", sub2)
	}

	// Wait for OpMetadata `replayEnd` barrier on stream 2, THEN send live output to prove:
	// (a) missed output arrived BEFORE `OpMetadata(replayEnd)`,
	// (b) live output arrives AFTER `OpMetadata(replayEnd)` and is NOT frozen by `s.seq = stream1Units`!
	waitCond("stream 2 OpMetadata replayEnd barrier", func() bool {
		frameMu.Lock()
		defer frameMu.Unlock()
		for _, f := range framesByStream[sub2.StreamID] {
			if f.Opcode == orcarpc.OpMetadata && bytes.Contains(f.Payload, []byte(`"replayEnd":true`)) {
				return true
			}
		}
		return false
	})
	resumeWireBytes := func() int {
		frameMu.Lock()
		defer frameMu.Unlock()
		return bytesByStream[sub2.StreamID]
	}()
	if resumeWireBytes*100 >= fullAttachBytes*70 {
		t.Fatalf("expected differential resume wire bytes (%d) to be >=30%% smaller than full attach (%d)", resumeWireBytes, fullAttachBytes)
	}

	_ = lc.Call(ctx, "terminal.send", map[string]any{
		"terminal": handle,
		"text":     "echo POST_BARRIER_LIVE_OK",
		"enter":    true,
	}, nil)
	waitCond("stream 2 post-barrier live output", func() bool {
		frameMu.Lock()
		defer frameMu.Unlock()
		var beforeBarrier, afterBarrier bytes.Buffer
		sawBarrier := false
		for _, f := range framesByStream[sub2.StreamID] {
			if f.Opcode == orcarpc.OpSnapshotStart {
				t.Fatalf("resumed stream unexpectedly emitted OpSnapshotStart")
			}
			if f.Opcode == orcarpc.OpMetadata && bytes.Contains(f.Payload, []byte(`"replayEnd":true`)) {
				sawBarrier = true
				continue
			}
			if f.Opcode == orcarpc.OpOutput {
				if !sawBarrier {
					beforeBarrier.Write(f.Payload)
				} else {
					afterBarrier.Write(f.Payload)
				}
			}
		}
		return sawBarrier &&
			bytes.Contains(beforeBarrier.Bytes(), []byte("MISSED_WHILE_OFFLINE")) &&
			bytes.Contains(afterBarrier.Bytes(), []byte("POST_BARRIER_LIVE_OK"))
	})

	// 5. Also verify 0-chunk empty replay emits `OpMetadata(replayEnd: true, replayedUnits: 0)` before live output!
	time.Sleep(80 * time.Millisecond)
	frameMu.Lock()
	var stream2Units uint64
	for _, f := range framesByStream[sub2.StreamID] {
		if f.Opcode == orcarpc.OpOutput {
			stream2Units += whatwgUTF16Units(f.Payload)
		}
	}
	frameMu.Unlock()
	_ = wsMob.Call(ctx, "terminal.unsubscribe", map[string]any{
		"subscriptionId": handle + ":mob-client-1",
		"client":         map[string]any{"id": "mob-client-1"},
	}, nil)
	cancelSub2()

	subCtx3, cancelSub3 := context.WithCancel(ctx)
	defer cancelSub3()
	subCh3, err := wsMob.Subscribe(subCtx3, "terminal.subscribe", map[string]any{
		"terminal":     handle,
		"viewport":     map[string]any{"cols": 90, "rows": 28},
		"client":       map[string]any{"type": "mobile", "id": "mob-client-1"},
		"capabilities": map[string]any{"terminalBinaryStream": 1, "outputAck": 1, "replayEnd": 1},
		"resume": map[string]any{
			"streamToken": sub2.StreamToken,
			"units":       stream2Units,
		},
	})
	if err != nil {
		t.Fatalf("subscribe 3 (0-chunk replay): %v", err)
	}
	var sub3 struct {
		StreamID       uint32 `json:"streamId"`
		Resumed        bool   `json:"resumed"`
		ReplayEnd      bool   `json:"replayEnd"`
		ReplayedChunks int    `json:"replayedChunks"`
	}
	select {
	case msg := <-subCh3:
		_ = json.Unmarshal(msg, &sub3)
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for subscribed 3")
	}
	if !sub3.Resumed || !sub3.ReplayEnd || sub3.ReplayedChunks != 0 {
		t.Fatalf("expected 0-chunk resumed stream on sub3, got %+v", sub3)
	}
	waitCond("stream 3 empty-replay OpMetadata barrier", func() bool {
		frameMu.Lock()
		defer frameMu.Unlock()
		for _, f := range framesByStream[sub3.StreamID] {
			if f.Opcode == orcarpc.OpMetadata &&
				bytes.Contains(f.Payload, []byte(`"replayEnd":true`)) &&
				bytes.Contains(f.Payload, []byte(`"replayedUnits":0`)) {
				return true
			}
		}
		return false
	})
}

func TestMobileTerminalSnapshotByteBudgetLeaseOnlyAndQueryReply(t *testing.T) {
	// 1. Unit-verify `fetchBudgetedSnapshot` against Orca Mobile's 640 KiB `mobile-web-shell` bridge frame cap
	//    on a 2000-row 24-bit TrueColor + OSC 8 TUI buffer (matching Oh My Pi `omp` output where `\x1b` -> `\u001b`
	//    expands 6x in JSON and would otherwise trigger `BridgeHostSubscriptions` `cancel(id, 'overflow')`).
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	ptyBin := strings.TrimSpace(os.Getenv("GORCA_TEST_RUST_PTY_BIN"))
	if ptyBin == "" {
		if cfg, err := os.UserConfigDir(); err == nil {
			activePath := filepath.Join(cfg, "GOrca", "orca-helpers", "pty-bridge-v1", runtime.GOOS+"-"+runtime.GOARCH, "active.json")
			if raw, rErr := os.ReadFile(activePath); rErr == nil {
				var rec struct {
					Dir string `json:"directory"`
				}
				if json.Unmarshal(raw, &rec) == nil && rec.Dir != "" {
					cand := filepath.Join(filepath.Dir(activePath), rec.Dir, "orca-terminal-host"+ext)
					if st, sErr := os.Stat(cand); sErr == nil && st.Mode().IsRegular() {
						ptyBin = cand
					}
				}
			}
		}
	}
	if ptyBin == "" {
		cand := filepath.Join("..", "..", "resources", runtime.GOOS+"-"+runtime.GOARCH, "orcad", "orca-terminal-host"+ext)
		if abs, err := filepath.Abs(cand); err == nil {
			if st, sErr := os.Stat(abs); sErr == nil && st.Mode().IsRegular() {
				ptyBin = abs
			}
		}
	}
	if ptyBin == "" {
		t.Skip("orca-terminal-host binary not available for live Mobile snapshotByteBudget test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	fakeHome := makeShortTestDir(t, "gp-omp-mob-")
	t.Setenv("HOME", fakeHome)
	t.Setenv("APPDATA", fakeHome)
	t.Setenv("ORCA_USER_DATA", filepath.Join(fakeHome, "empty-orca"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(fakeHome, "empty-orca"))
	t.Setenv("GORCA_PTY_WORKER_SELF_EXEC", "1")

	srvRoot := filepath.Join(fakeHome, "srv")
	_ = os.MkdirAll(srvRoot, 0o700)
	_ = os.WriteFile(filepath.Join(srvRoot, ".gorca-go-orcad"), []byte("gorca-go-orcad\n"), 0o600)
	projDir := filepath.Join(fakeHome, "proj")
	_ = os.MkdirAll(projDir, 0o755)

	var readyBuf bytes.Buffer
	runCtx, stopSrv := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- RunWithOptions(runCtx, srvRoot, "", ptyBin, "", &readyBuf, RunOptions{
			AllowDeferredImport: true,
		})
	}()
	defer func() {
		stopSrv()
		select {
		case <-doneCh:
		case <-time.After(3 * time.Second):
		}
		cleanCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		if host, hErr := ptyhost.Start(cleanCtx, ptyBin, filepath.Join(srvRoot, "native-pty")); hErr == nil {
			if list, lErr := host.ListSessions(cleanCtx); lErr == nil {
				for _, s := range list.Sessions {
					_ = host.Kill(cleanCtx, s.SessionID)
				}
			}
			_, _ = ptyhost.RetireIdle(cleanCtx, host, host.Identity())
			_ = host.Close()
		}
	}()

	var meta *orcad.RuntimeMetadata
	for time.Now().Before(time.Now().Add(8 * time.Second)) {
		if m, err := orcad.ReadRuntimeMetadata(srvRoot); err == nil && m.RuntimeID != "" {
			meta = m
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if meta == nil {
		t.Fatal("timed out waiting for runtime metadata")
	}

	lc, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	defer lc.Close()

	_ = lc.Call(ctx, "repo.add", map[string]any{"kind": "folder", "path": projDir}, nil)
	var wtList struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := lc.Call(ctx, "worktree.list", map[string]any{}, &wtList); err != nil || len(wtList.Worktrees) == 0 {
		t.Fatalf("worktree.list: %v", err)
	}
	wtID := wtList.Worktrees[0].ID

	// Write a tiny helper script that dumps 1,400 rows of per-cell 24-bit RGB SGRs (>1.2 MiB when JSON-escaped!)
	// ending with `OMP_BOTTOM_PROMPT_READY`.
	floodScript := filepath.Join(fakeHome, "omp_flood.sh")
	var scriptSB strings.Builder
	scriptSB.WriteString("#!/bin/sh\ni=0\nwhile [ $i -lt 1600 ]; do\n")
	scriptSB.WriteString("  printf '\\033[38;2;248;79;204;48;2;15;18;22mA\\033[38;2;210;86;219mB\\033[38;2;175;93;233mC\\033[38;2;130;112;242mD\\033[38;2;90;145;238mE\\033[38;2;40;186;232mF\\033[38;2;0;255;136mG\\033[38;2;253;92;12mH\\033[38;2;248;79;204mI\\033[38;2;210;86;219mJ\\033[38;2;175;93;233mK\\033[38;2;130;112;242mL\\033[38;2;90;145;238mM\\033[38;2;40;186;232mN\\033[38;2;0;255;136mO\\033[38;2;253;92;12mP_%04d\\033[0m\\r\\n' \"$i\"\n")
	scriptSB.WriteString("  i=$((i+1))\ndone\nprintf 'OMP_BOTTOM_PROMPT_READY\\r\\n'\n")
	_ = os.WriteFile(floodScript, []byte(scriptSB.String()), 0o755)

	shellCmd := "/bin/sh"
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell RGB flood script runs on Unix")
	}
	var created struct {
		Terminal orcarpc.TerminalInfo `json:"terminal"`
	}
	if err := lc.Call(ctx, "terminal.create", map[string]any{
		"worktree": "id:" + wtID,
		"shell":    shellCmd,
		"cols":     140,
		"rows":     40,
	}, &created); err != nil {
		t.Fatalf("terminal.create: %v", err)
	}
	handle := created.Terminal.Handle

	if err := lc.Call(ctx, "terminal.send", map[string]any{
		"terminal": handle,
		"text":     floodScript,
		"enter":    true,
	}, nil); err != nil {
		t.Fatal(err)
	}

	waitCond := func(desc string, fn func() bool) {
		t.Helper()
		dl := time.Now().Add(15 * time.Second)
		for time.Now().Before(dl) {
			if fn() {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", desc)
	}
	waitCond("OMP_BOTTOM_PROMPT_READY settled", func() bool {
		var rd struct {
			Terminal struct {
				Tail []string `json:"tail"`
			} `json:"terminal"`
		}
		if err := lc.Call(ctx, "terminal.read", map[string]any{"terminal": handle, "screen": true}, &rd); err != nil {
			return false
		}
		return strings.Contains(strings.Join(rd.Terminal.Tail, "\n"), "OMP_BOTTOM_PROMPT_READY")
	})

	offer, err := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "mobile",
		Address: "127.0.0.1",
	})
	if err != nil || !offer.Available {
		t.Fatalf("CreatePairingOffer: %v", err)
	}
	decoded, _ := orcarpc.DecodePairingOffer(offer.PairingURL)
	pin, _ := orcarpc.DecodeBase64Key32(decoded.PublicKeyB64)
	wsMob := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         decoded.Endpoint,
		DeviceToken:      decoded.DeviceToken,
		PinnedDesktopPub: pin,
		DisableReconnect: true,
	})
	if err := wsMob.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	defer wsMob.Close()

	var (
		frameMu        sync.Mutex
		framesByStream = make(map[uint32][]orcarpc.TerminalStreamFrame)
		totalFrames    int
	)
	wsMob.SetBinaryHandler(func(raw []byte) {
		f, fErr := orcarpc.DecodeTerminalStreamFrame(raw)
		if fErr != nil {
			return
		}
		cp := f
		cp.Payload = append([]byte(nil), f.Payload...)
		frameMu.Lock()
		framesByStream[f.StreamID] = append(framesByStream[f.StreamID], cp)
		totalFrames++
		frameMu.Unlock()
	})

	// A. Lease-only subscribe (Native Chat covered view on `omp`): must NOT resize the 140x40 desktop PTY
	//    and must NOT emit binary snapshot frames.
	leaseCtx, cancelLease := context.WithCancel(ctx)
	defer cancelLease()
	leaseCh, err := wsMob.Subscribe(leaseCtx, "terminal.subscribe", map[string]any{
		"terminal":     handle,
		"client":       map[string]any{"type": "mobile", "id": "mob-omp-1"},
		"capabilities": map[string]any{"terminalBinaryStream": 1, "mobileInputLeaseOnly": 1},
	})
	if err != nil {
		t.Fatalf("lease subscribe: %v", err)
	}
	var leaseSub struct {
		Type     string  `json:"type"`
		StreamID *uint32 `json:"streamId"`
	}
	select {
	case msg := <-leaseCh:
		_ = json.Unmarshal(msg, &leaseSub)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for lease subscribed")
	}
	if leaseSub.Type != "subscribed" || leaseSub.StreamID != nil {
		t.Fatalf("expected lease-only subscribed with streamId=nil, got %+v", leaseSub)
	}
	time.Sleep(80 * time.Millisecond)
	frameMu.Lock()
	gotLeaseBinary := totalFrames
	frameMu.Unlock()
	if gotLeaseBinary != 0 {
		t.Fatalf("lease-only subscription emitted %d unexpected binary frames", gotLeaseBinary)
	}
	var screenCheck struct {
		Terminal struct {
			Cols int `json:"cols"`
			Rows int `json:"rows"`
		} `json:"terminal"`
	}
	_ = lc.Call(ctx, "terminal.read", map[string]any{"terminal": handle, "screen": true}, &screenCheck)
	if screenCheck.Terminal.Cols != 140 || screenCheck.Terminal.Rows != 40 {
		t.Fatalf("lease-only subscribe resized desktop PTY to %dx%d, want 140x40", screenCheck.Terminal.Cols, screenCheck.Terminal.Rows)
	}

	// B. Switch to Terminal view with Orca Mobile's `mobile-web-shell` `snapshotByteBudget` (< 640 KiB):
	//    must resize to 46x32, evict the lease-only stream, and trim scrollback so the JSON-serialized
	//    client event strictly fits inside `budget` while preserving `OMP_BOTTOM_PROMPT_READY`.
	const mobileBridgeBudget = 640*1024 - 512
	viewCtx, cancelView := context.WithCancel(ctx)
	defer cancelView()
	viewCh, err := wsMob.Subscribe(viewCtx, "terminal.subscribe", map[string]any{
		"terminal":           handle,
		"viewport":           map[string]any{"cols": 46, "rows": 32},
		"client":             map[string]any{"type": "mobile", "id": "mob-omp-1"},
		"capabilities":       map[string]any{"terminalBinaryStream": 1, "outputAck": 1, "replayEnd": 1},
		"snapshotByteBudget": mobileBridgeBudget,
	})
	if err != nil {
		t.Fatalf("view subscribe: %v", err)
	}
	var viewSub struct {
		StreamID uint32 `json:"streamId"`
		Cols     int    `json:"cols"`
		Rows     int    `json:"rows"`
	}
	select {
	case msg := <-viewCh:
		_ = json.Unmarshal(msg, &viewSub)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for view subscribed")
	}
	if viewSub.StreamID == 0 || viewSub.Cols != 46 || viewSub.Rows != 32 {
		t.Fatalf("unexpected viewSub: %+v", viewSub)
	}
	waitCond("view OpSnapshotEnd", func() bool {
		frameMu.Lock()
		defer frameMu.Unlock()
		for _, f := range framesByStream[viewSub.StreamID] {
			if f.Opcode == orcarpc.OpSnapshotEnd {
				return true
			}
		}
		return false
	})

	frameMu.Lock()
	streamFrames := append([]orcarpc.TerminalStreamFrame(nil), framesByStream[viewSub.StreamID]...)
	frameMu.Unlock()

	var snapMeta map[string]any
	var snapText strings.Builder
	for _, f := range streamFrames {
		switch f.Opcode {
		case orcarpc.OpSnapshotStart:
			_ = json.Unmarshal(f.Payload, &snapMeta)
		case orcarpc.OpSnapshotChunk:
			snapText.Write(f.Payload)
		}
	}
	if snapMeta == nil {
		t.Fatal("missing OpSnapshotStart")
	}
	if snapMeta["truncatedByByteBudget"] != true {
		t.Fatalf("expected truncatedByByteBudget=true on RGB flood snapshot, got meta=%+v", snapMeta)
	}
	clientAssembled := map[string]any{
		"type":       "scrollback",
		"streamId":   viewSub.StreamID,
		"serialized": snapText.String(),
	}
	for k, v := range snapMeta {
		clientAssembled[k] = v
	}
	assembledJSON, _ := json.Marshal(clientAssembled)
	if len(assembledJSON) > mobileBridgeBudget {
		t.Fatalf("client-assembled snapshot JSON = %d bytes, exceeds mobileBridgeBudget %d", len(assembledJSON), mobileBridgeBudget)
	}
	if !strings.Contains(snapText.String(), "OMP_BOTTOM_PROMPT_READY") {
		t.Fatalf("budgeted snapshot lost visible viewport prompt OMP_BOTTOM_PROMPT_READY (len=%d)", snapText.Len())
	}

	// C. Verify `terminal.send` with `inputKind: "query-reply"` succeeds cleanly.
	var sendRes struct {
		Send struct {
			Accepted bool `json:"accepted"`
		} `json:"send"`
	}
	if err := wsMob.Call(ctx, "terminal.send", map[string]any{
		"terminal":  handle,
		"text":      "\x1b[12;1R",
		"enter":     false,
		"inputKind": "query-reply",
		"client":    map[string]any{"type": "mobile", "id": "mob-omp-1"},
	}, &sendRes); err != nil || !sendRes.Send.Accepted {
		t.Fatalf("query-reply terminal.send failed: err=%v res=%+v", err, sendRes)
	}
}
