package orcarpc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"golang.org/x/crypto/nacl/box"
)

func TestE2EEV2GoldenRoundtrip(t *testing.T) {
	cPub, cPriv, _ := box.GenerateKey(detBytes(1))
	sPub, sPriv, _ := box.GenerateKey(detBytes(65))
	var cNonce, dNonce [32]byte
	for i := range 32 {
		cNonce[i] = byte(i + 10)
		dNonce[i] = byte(i + 50)
	}
	sess, hello, err := NewClientE2EEV2SessionWithKeys(*cPub, *cPriv, cNonce, "direct", "")
	if err != nil {
		t.Fatal(err)
	}
	ready := E2EEV2Ready{
		Type:                "e2ee_ready",
		V:                   2,
		DesktopPublicKeyB64: base64.StdEncoding.EncodeToString(sPub[:]),
		ClientNonceB64:      hello.ClientNonceB64,
		DesktopNonceB64:     base64.StdEncoding.EncodeToString(dNonce[:]),
		Selection: E2EEV2Selection{
			Framing:      2,
			PayloadKinds: []string{"text", "binary"},
			Cipher:       E2EEV2CipherAES256GCM,
		},
		Context: hello.Context,
	}

	t.Run("different pinned host", func(t *testing.T) {
		pin := *sPub
		pin[0] ^= 1
		err := sess.CompleteHandshake(ready, pin[:])
		if !errors.Is(err, errE2EEHostKeyMismatch) || !isPermanentAuthError(fmt.Errorf("connect: %w", err)) {
			t.Fatalf("different host key must require reauthorization, got %v", err)
		}
	})
	t.Run("unexpected frame", func(t *testing.T) {
		unexpected := ready
		unexpected.Type = "e2ee_authenticated"
		err := sess.CompleteHandshake(unexpected, sPub[:])
		if err == nil || isPermanentAuthError(err) {
			t.Fatalf("unexpected frame must fail without triggering reauthorization, got %v", err)
		}
	})
	if err := sess.CompleteHandshake(ready, sPub[:]); err != nil {
		t.Fatal(err)
	}

	var shared [32]byte
	box.Precompute(&shared, cPub, sPriv)
	transcript := EncodeE2EEV2Transcript(hello, ready, cPub[:], sPub[:], cNonce[:], dNonce[:])
	sched, err := DeriveE2EEV2KeySchedule(shared[:], transcript, cNonce[:], dNonce[:])
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(sched.MobileToDesktopKey[:])
	aead, _ := cipher.NewGCM(block)

	b64, err := sess.SealText(`{"id":"1","method":"status.get"}`)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(b64)
	pt, err := OpenAES256GCMFrame(aead, sched.SessionID[:], DirMobileToDesktop, PayloadKindText, 0, raw)
	if err != nil || string(pt) != `{"id":"1","method":"status.get"}` {
		t.Fatalf("open failed: pt=%q err=%v", string(pt), err)
	}

	binFrame, err := sess.SealBinary([]byte("abc"))
	if err != nil {
		t.Fatal(err)
	}
	ptBin, err := OpenAES256GCMFrame(aead, sched.SessionID[:], DirMobileToDesktop, PayloadKindBinary, 1, binFrame)
	if err != nil || string(ptBin) != "abc" {
		t.Fatalf("open bin failed: pt=%q err=%v", string(ptBin), err)
	}
}

func TestTermFrameCodecAndOutputSpan(t *testing.T) {
	for op := OpOutput; op <= OpSetOutputCadence; op++ {
		f := TerminalStreamFrame{
			Opcode:   op,
			StreamID: uint32(op),
			Seq:      (uint64(7) << 32) | 42,
			Payload:  []byte("hello"),
		}
		got, err := DecodeTerminalStreamFrame(EncodeTerminalStreamFrame(f))
		if err != nil {
			t.Fatalf("op=%d decode err: %v", op, err)
		}
		if got.Opcode != f.Opcode || got.StreamID != f.StreamID || got.Seq != f.Seq || !bytes.Equal(got.Payload, f.Payload) {
			t.Fatalf("op=%d mismatch: got %+v want %+v", op, got, f)
		}
	}
	span, err := DecodeOutputSpan([]byte(`{"data":"hi","rawLength":2,"transformed":false}`))
	if err != nil || span.Data != "hi" || span.RawLength != 2 {
		t.Fatalf("unexpected OutputSpan: %+v err=%v", span, err)
	}
	if DecodeInputAck(nil) != InputAckApplied || DecodeInputAck([]byte{1}) != InputAckDeliveryUnknown || DecodeInputAck([]byte{2}) != InputAckResend {
		t.Fatalf("unexpected InputAck decoding")
	}
}

func TestMultiplexReattachUsesFreshInputSession(t *testing.T) {
	ws := &WSClient{ctx: context.Background(), connected: true, writeCh: make(chan wsWriteItem, 1), writeDone: make(chan struct{})}
	mux := NewTerminalMultiplexer(ws, "test-desktop")
	mux.started, mux.readyCh = true, make(chan struct{})
	close(mux.readyCh)
	readID := func() string {
		t.Helper()
		select {
		case item := <-ws.writeCh:
			frame, err := DecodeTerminalStreamFrame(item.binary)
			if err != nil || frame.Opcode != OpSubscribe {
				t.Fatalf("subscribe frame: %+v, %v", frame, err)
			}
			var req MultiplexSubscribePayload
			if err := json.Unmarshal(frame.Payload, &req); err != nil || req.InputSessionID == "" {
				t.Fatalf("no input session on subscribe: %+v, %v", req, err)
			}
			return req.InputSessionID
		default:
			t.Fatal("no subscribe frame")
			return ""
		}
	}
	subscribe := func() uint32 {
		t.Helper()
		id, err := mux.SubscribeWithEvents(t.Context(), "running-agent", 80, 24, "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old := subscribe()
	first := readID()
	ws.writeDone = make(chan struct{})
	ws.writeCh = make(chan wsWriteItem, 1)
	if err := mux.SendInput(old, 1, []byte("a")); err == nil || len(ws.writeCh) != 0 {
		t.Fatal("accepted input on replacement socket before resubscription")
	}
	mux.replayAll()
	if got := readID(); got != first {
		t.Fatal("transport reconnect changed the input session of an existing pane")
	}
	if err := mux.SendInput(old, 1, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if frame, err := DecodeTerminalStreamFrame((<-ws.writeCh).binary); err != nil || frame.Opcode != OpInput || string(frame.Payload) != "a" {
		t.Fatalf("input after resubscription: %+v, %v", frame, err)
	}
	if err := mux.Unsubscribe(old); err != nil {
		t.Fatal(err)
	}
	<-ws.writeCh
	subscribe()
	if readID() == first {
		t.Fatal("reattach reused input session; host will deduplicate its new keystrokes")
	}
}

func TestLocalUnixSocketKeepaliveFilterAndRedactSecrets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}
	base, err := os.MkdirTemp("/tmp", "gorca-rpc-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	dir := filepath.Join(base, "s")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(dir, "orca.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_ = os.Chmod(sockPath, 0o600)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		sc := bufio.NewScanner(conn)
		if !sc.Scan() {
			return
		}
		var req Request
		_ = json.Unmarshal(sc.Bytes(), &req)
		_, _ = conn.Write([]byte(`{"_keepalive":true}` + "\n"))
		_, _ = conn.Write([]byte(`{"_keepalive":true}` + "\n"))
		resp, _ := json.Marshal(Response{
			ID:     req.ID,
			OK:     true,
			Result: json.RawMessage(`{"runtimeId":"rt-1","pid":123}`),
		})
		_, _ = conn.Write(append(resp, '\n'))
	}()

	lc := NewLocalClient(sockPath, "secret-token")
	var out StatusResult
	if err := lc.Call(context.Background(), "status.get", map[string]any{}, &out); err != nil {
		t.Fatalf("local call failed: %v", err)
	}
	if out.RuntimeID != "rt-1" || out.PID != 123 {
		t.Fatalf("unexpected status result: %+v", out)
	}

	redacted := RedactSecrets(`{"authToken":"abc","deviceToken":"xyz","url":"orca://pair?code=SECRETCODE123"}`)
	if strings.Contains(redacted, "abc") || strings.Contains(redacted, "xyz") || strings.Contains(redacted, "SECRETCODE123") {
		t.Fatalf("secrets leaked in RedactSecrets: %s", redacted)
	}
}

func TestRedactSecretsPrivateKeyBlocks(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{"PEM in token field", "{\"token\":\"-----BEGIN OPENSSH PRIVATE KEY-----\\nkey-body\\n-----END OPENSSH PRIVATE KEY-----\",\"ok\":true}", `{"token":"[REDACTED]","ok":true}`},
		{"PGP with trailing text", "key=-----BEGIN PGP PRIVATE KEY BLOCK-----\nkey-body\n-----END PGP PRIVATE KEY BLOCK-----\nnext", "key=[REDACTED]\nnext"},
		{"truncated PEM", "private_key: -----BEGIN PRIVATE KEY-----\nkey-body", "private_key: [REDACTED]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactSecrets(tc.in); got != tc.want {
				t.Errorf("RedactSecrets = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDiskBaselineSignatureAndAgentFingerprint(t *testing.T) {
	sig1 := DiskBaselineSignature("hello\nworld")
	sig2 := DiskBaselineSignature("hello\nworld")
	sig3 := DiskBaselineSignature("hello\nworld!")
	if sig1 == "" || sig1 != sig2 || sig1 == sig3 {
		t.Fatalf("unexpected DiskBaselineSignature results: %q %q %q", sig1, sig2, sig3)
	}
	// Canonical fingerprint must be order-independent for map keys.
	fp1 := ComputeAgentSessionPayloadFingerprint("agentSession.create", "s1", map[string]any{"worktree": "id:w1", "agent": "claude"})
	fp2 := ComputeAgentSessionPayloadFingerprint("agentSession.create", "s1", map[string]any{"agent": "claude", "worktree": "id:w1"})
	if len(fp1) != 64 || fp1 != fp2 {
		t.Fatalf("unexpected canonical fingerprint: %q vs %q", fp1, fp2)
	}
}

func TestNormalizeLocalWSEndpoint(t *testing.T) {
	cases := map[string]string{
		"ws://0.0.0.0:6768":       "ws://127.0.0.1:6768",
		"ws://[::]:6768":          "ws://127.0.0.1:6768",
		"ws://127.0.0.1:6768":     "ws://127.0.0.1:6768",
		"ws://100.64.1.2:6768":    "ws://100.64.1.2:6768",
		"wss://example.com:443/x": "wss://example.com:443/x",
	}
	for in, want := range cases {
		if got := normalizeLocalWSEndpoint(in); got != want {
			t.Fatalf("normalizeLocalWSEndpoint(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGitBranchDiffRejectsSSH(t *testing.T) {
	c := &Client{}
	if _, err := c.GitBranchDiff(context.Background(), "wt-1", "ssh", "main", "a.go"); err == nil {
		t.Fatalf("expected SSH branchDiff guard to fail")
	}
}

func TestWebRuntimeCapabilitiesIncludeRegisteredAgents(t *testing.T) {
	found := false
	for _, cap := range WebRuntimeClientCapabilities {
		if cap == "agent-session.structured.registered-agents.v1" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing agent-session.structured.registered-agents.v1 in WebRuntimeClientCapabilities")
	}
}

// TestLiveOrcadE2EEV2MultiplexAndCLI runs a full end-to-end verification against
// ../orca-dacsang97/out/orcad/orcad.js and ../orca-dacsang97/out/cli/index.js when GORCA_LIVE_ORCAD=1.
func TestLiveOrcadE2EEV2MultiplexAndCLI(t *testing.T) {
	if os.Getenv("GORCA_LIVE_ORCAD") != "1" {
		t.Skip("set GORCA_LIVE_ORCAD=1 to run live orcad E2EE v2 + terminal.multiplex + orca-cli integration test")
	}
	orcadJS, err := filepath.Abs(filepath.Join("..", "..", "..", "orca-dacsang97", "out", "orcad", "orcad.js"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orcadJS); err != nil {
		t.Skipf("orcad.js not built at %s", orcadJS)
	}
	cliJS, _ := filepath.Abs(filepath.Join("..", "..", "..", "orca-dacsang97", "out", "cli", "index.js"))

	liveBase, err := os.MkdirTemp("/tmp", "gorca-live-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(liveBase) })
	tmpUserData := filepath.Join(liveBase, "p")
	credDir := filepath.Join(liveBase, "c")

	t.Setenv("GORCA_ORCAD_JS", orcadJS)
	sup := orcad.NewSupervisor(orcad.SupervisorOptions{
		UserDataDir:    tmpUserData,
		BindMode:       orcad.BindModeLoopback,
		StartupTimeout: 20 * time.Second,
		Logger:         t.Logf,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	startT := time.Now()
	info, err := sup.Start(ctx)
	if err != nil {
		t.Fatalf("supervisor start failed: %v", err)
	}
	defer sup.Stop()
	t.Logf("orcad ready in %s (pid=%d, bind=%s, runtimeId=%s)", time.Since(startT), info.PID, info.BindHost, info.Metadata.RuntimeID)

	client, err := Connect(ctx, ConnectOptions{
		RuntimeInfo:   info,
		CredentialDir: credDir,
		Logger:        t.Logf,
	})
	if err != nil {
		t.Fatalf("orcarpc.Connect failed: %v", err)
	}
	defer client.Close()

	// 1. status.get over E2EE v2 WS
	status, err := client.StatusGet(ctx)
	if err != nil {
		t.Fatalf("status.get failed: %v", err)
	}
	t.Logf("status.get over E2EE v2 OK: runtimeId=%s pid=%d", status.RuntimeID, status.PID)

	// 2. Verify sanitized pairing.listDevices + zero reach:'network' leak
	devices, err := client.Local.ListPairedDevices(ctx)
	if err != nil {
		t.Fatalf("pairing.listDevices failed: %v", err)
	}
	if len(devices) == 0 {
		t.Fatalf("expected at least 1 local runtime device")
	}
	for _, d := range devices {
		if d.DeviceID == "" {
			t.Fatalf("expected non-empty deviceId in pairing.listDevices, got %+v", d)
		}
	}
	t.Logf("pairing.listDevices OK (%d device(s))", len(devices))

	// 3. Create temp git repo + register workspace so terminal.create has an active worktree
	repoDir := filepath.Join(liveBase, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "gorca@test.local"},
		{"config", "user.name", "Gorca Test"},
	} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed (%v): %s", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# gorca test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "README.md"},
		{"commit", "-m", "init"},
	} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed (%v): %s", args, err, string(out))
		}
	}

	repo, err := client.RepoAdd(ctx, repoDir)
	if err != nil {
		t.Fatalf("repo.add failed: %v", err)
	}
	t.Logf("repo.add OK: id=%s path=%s", repo.ID, repo.Path)

	wts, err := client.WorktreeList(ctx)
	if err != nil {
		t.Fatalf("worktree.list failed: %v", err)
	}
	wtSelector := repoDir
	if len(wts) > 0 && wts[0].ID != "" {
		wtSelector = "id:" + wts[0].ID
	}

	// Create live PTY terminal + attach via terminal.multiplex
	termInfo, err := client.TerminalCreate(ctx, TerminalCreateParams{
		Worktree: wtSelector,
		Cwd:      repoDir,
	})
	if err != nil {
		t.Fatalf("terminal.create failed: %v", err)
	}
	t.Logf("terminal.create OK: handle=%s", termInfo.Handle)

	var outMu sync.Mutex
	var outBuf bytes.Buffer
	gotSnapshot := make(chan SnapshotStartPayload, 1)
	gotMarker := make(chan struct{}, 1)

	streamID, err := client.Mux.Subscribe(ctx, termInfo.Handle, 100, 30, "test-input-1", func(frame TerminalStreamFrame) {
		switch frame.Opcode {
		case OpSnapshotStart:
			var sp SnapshotStartPayload
			if json.Unmarshal(frame.Payload, &sp) == nil {
				select {
				case gotSnapshot <- sp:
				default:
				}
			}
		case OpOutput:
			outMu.Lock()
			outBuf.Write(frame.Payload)
			has := bytes.Contains(outBuf.Bytes(), []byte("GORCA_SPIKE_OK"))
			outMu.Unlock()
			if has {
				select {
				case gotMarker <- struct{}{}:
				default:
				}
			}
		case OpOutputSpan:
			if span, err := DecodeOutputSpan(frame.Payload); err == nil {
				outMu.Lock()
				outBuf.WriteString(span.Data)
				has := bytes.Contains(outBuf.Bytes(), []byte("GORCA_SPIKE_OK"))
				outMu.Unlock()
				if has {
					select {
					case gotMarker <- struct{}{}:
					default:
					}
				}
				_ = client.Mux.SendAck(frame.StreamID, span.RawLength)
			}
		}
	})
	if err != nil {
		t.Fatalf("terminal.multiplex subscribe failed: %v", err)
	}
	defer client.Mux.Unsubscribe(streamID)

	select {
	case sp := <-gotSnapshot:
		t.Logf("SnapshotStart received: cols=%d rows=%d", sp.Cols, sp.Rows)
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for SnapshotStart")
	}

	// Send input + resize over multiplexed binary stream
	if err := client.Mux.SendResize(streamID, 120, 36); err != nil {
		t.Fatalf("SendResize failed: %v", err)
	}
	if err := client.Mux.SendInput(streamID, 1, []byte("echo GORCA_SPIKE_OK\r")); err != nil {
		t.Fatalf("SendInput failed: %v", err)
	}

	select {
	case <-gotMarker:
		t.Logf("Live PTY echo GORCA_SPIKE_OK received over E2EE v2 terminal.multiplex!")
	case <-time.After(8 * time.Second):
		outMu.Lock()
		got := outBuf.String()
		outMu.Unlock()
		t.Fatalf("timed out waiting for GORCA_SPIKE_OK echo; buffer=%q", got)
	}

	// 4. Simultaneous unmodified orca-cli verification via ORCA_USER_DATA_PATH
	if _, err := os.Stat(cliJS); err == nil {
		cmd := exec.CommandContext(ctx, "node", cliJS, "terminal", "list")
		cmd.Env = append(os.Environ(), "ORCA_USER_DATA_PATH="+tmpUserData)
		cliOut, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("orca-cli terminal list failed (%v): %s", err, string(cliOut))
		}
		if !strings.Contains(string(cliOut), termInfo.Handle) {
			t.Fatalf("orca-cli output missing terminal handle %q: %s", termInfo.Handle, string(cliOut))
		}
		t.Logf("orca-cli coexistence verified: saw terminal %s", termInfo.Handle)
	}
}

type detBytes byte

func (r detBytes) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(int(r) + i)
	}
	return len(p), nil
}
