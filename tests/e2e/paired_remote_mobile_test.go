package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func mustFileSHA256(t *testing.T, p string) string {
	t.Helper()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func startGoOrcadProcess(t *testing.T, orcadBin, ptyBin, watcherBin, candDir string, extraArgs ...string) (*exec.Cmd, orcad.Readiness, *orcad.RuntimeMetadata, <-chan error) {
	t.Helper()
	args := []string{"-data-dir", candDir}
	if ptyBin != "" {
		args = append(args, "-pty-host", ptyBin)
	}
	if watcherBin != "" {
		args = append(args, "-file-watcher", watcherBin)
	}
	args = append(args, extraArgs...)

	cmd := exec.Command(orcadBin, args...)
	orcad.HideConsoleWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start orcad: %v", err)
	}
	readyCh := make(chan orcad.Readiness, 1)
	waitCh := make(chan error, 1)
	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			var r orcad.Readiness
			if json.Unmarshal(sc.Bytes(), &r) == nil && r.Type == "orca_server_ready" {
				select {
				case readyCh <- r:
				default:
				}
				break
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
	}()
	go func() {
		<-stdoutDone
		waitCh <- cmd.Wait()
		close(waitCh)
	}()
	var ready orcad.Readiness
	select {
	case ready = <-readyCh:
	case wErr := <-waitCh:
		t.Fatalf("orcad exited before ready (%v): %s", wErr, stderr.String())
	case <-time.After(25 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("orcad readiness timed out: %s", stderr.String())
	}
	meta, err := orcad.ReadRuntimeMetadata(candDir)
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("ReadRuntimeMetadata: %v", err)
	}
	return cmd, ready, meta, waitCh
}

func stopGoOrcadProcess(t *testing.T, candDir string, cmd *exec.Cmd, waitCh <-chan error) {
	t.Helper()
	_ = os.WriteFile(orcad.StopRequestPath(candDir), []byte{}, 0o600)
	select {
	case <-waitCh:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("orcad did not stop on .orcad-stop-request")
	}
}

func TestLiveCutoverFallbackPortShellRestartMobileResumeAndRevoke(t *testing.T) {
	orcadBin := os.Getenv("GORCA_TEST_GO_ORCAD_BIN")
	ptyBin := os.Getenv("GORCA_TEST_RUST_PTY_BIN")
	watcherBin := os.Getenv("GORCA_TEST_RUST_WATCHER_BIN")
	if orcadBin == "" || ptyBin == "" {
		t.Skip("set GORCA_TEST_GO_ORCAD_BIN and GORCA_TEST_RUST_PTY_BIN for live paired remote/mobile E2E")
	}

	bindIP := strings.TrimSpace(os.Getenv("GORCA_TEST_BIND_IP"))
	if bindIP == "" {
		if ts := orcad.DetectTailscaleIPv4(); ts != "" {
			bindIP = ts
		} else {
			bindIP = "127.0.0.1"
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	base := makeShortTempDir(t, "gp4-live-")
	sourceDir := filepath.Join(base, "src-orca")
	candDir := filepath.Join(base, "cand-gorca")
	gitRepo := filepath.Join(base, "repo-p4")
	t.Setenv("ORCA_USER_DATA", sourceDir)
	t.Setenv("ORCA_USER_DATA_PATH", sourceDir)

	if err := os.MkdirAll(gitRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, ctx, gitRepo, "init")
	runGitIn(t, ctx, gitRepo, "config", "user.email", "paired@gorca.test")
	runGitIn(t, ctx, gitRepo, "config", "user.name", "Paired Tester")
	if err := os.WriteFile(filepath.Join(gitRepo, "hello.txt"), []byte("paired-remote-ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, ctx, gitRepo, "add", "hello.txt")
	runGitIn(t, ctx, gitRepo, "commit", "-m", "init")

	// Start a real loopback TCP service on this host to verify saved `pairedPortForwards` byte delivery!
	svcLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer svcLn.Close()
	svcPort := svcLn.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, aErr := svcLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				n, _ := conn.Read(buf)
				_, _ = conn.Write([]byte("SVC_ACK:" + string(buf[:n])))
			}(c)
		}
	}()

	// Pick a free port != 6768 for `mobile-ws-fallback-port.json` AND a free local forward port.
	fbProbe, err := net.Listen("tcp4", net.JoinHostPort(bindIP, "0"))
	if err != nil {
		t.Fatalf("bind %s:0 failed: %v", bindIP, err)
	}
	persistedFallbackPort := fbProbe.Addr().(*net.TCPAddr).Port
	_ = fbProbe.Close()

	fwdProbe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	savedLocalForwardPort := fwdProbe.Addr().(*net.TCPAddr).Port
	_ = fwdProbe.Close()

	// Seed source Orca identity, profiles, paired devices (`dev-desk-saved` + `Mobile 12/3/2026`), fallback port, and saved remotes!
	seedIdentRoot := filepath.Join(base, "seed-ident")
	origIdent, err := paired.LoadOrCreateHostIdentity(seedIdentRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sourceDir, "profiles", "local-default"), 0o700); err != nil {
		t.Fatal(err)
	}
	idxJSON := `{"schemaVersion":1,"activeProfileId":"local-default","profiles":[{"id":"local-default","name":"Default","kind":"local","createdAt":1700000000000,"updatedAt":1700000000000,"lastOpenedAt":1700000000000,"avatar":{"kind":"initials","initials":"DE","color":"neutral"}}]}`
	if err := os.WriteFile(filepath.Join(sourceDir, "orca-profile-index.json"), []byte(idxJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	hostFP := orcarpc.HostKeyFingerprint(origIdent.PublicKeyB64)
	pfMapJSON, _ := json.Marshal(map[string]orcarpc.SavedEnvironmentPortForwards{
		"env-self-tailnet": {
			HostKeyFingerprint: hostFP,
			Forwards: []orcarpc.PortForwardSpec{
				{LocalPort: savedLocalForwardPort, RemoteHost: "127.0.0.1", RemotePort: svcPort, Label: "Host Echo"},
			},
		},
	})
	reposJSON, _ := json.Marshal([]map[string]any{
		{"id": "repo-p4", "path": gitRepo, "displayName": "Paired Repo", "badgeColor": "#22c55e", "addedAt": 1, "kind": "git"},
	})
	srcDBPath := filepath.Join(sourceDir, "profiles", "local-default", "profile-state.db")
	writeSQLiteV3Profile(t, srcDBPath, "local-default", map[string]string{
		"repos":                     string(reposJSON),
		"projects":                  `[]`,
		"projectHostSetups":         `[]`,
		"projectGroups":             `[]`,
		"folderWorkspaces":          `[]`,
		"worktreeMeta":              `{}`,
		"workspaceSession":          `{}`,
		"workspaceSessionsByHostId": `{}`,
		"remoteLayoutSnapshots":     `{}`,
		"pairedPortForwards":        string(pfMapJSON),
		"settings":                  `{"theme":"dark"}`,
	})
	// Checkpoint WAL before recording baseline SHA-256 of source profile-state.db.
	for _, fn := range []string{paired.KeypairFileName, paired.HostInstallationFileName} {
		raw, rErr := os.ReadFile(filepath.Join(seedIdentRoot, fn))
		if rErr != nil {
			t.Fatal(rErr)
		}
		if err := os.WriteFile(filepath.Join(sourceDir, fn), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fbJSON, _ := json.Marshal(map[string]int{"port": persistedFallbackPort})
	if err := os.WriteFile(filepath.Join(sourceDir, paired.FallbackPortFileName), fbJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	const savedDesktopToken = "saved-paired-desktop-bearer-token-p4"
	const savedMobileToken = "saved-paired-mobile-1203-bearer-token-p4"
	devicesJSON := `[` +
		`{"deviceId":"dev-desk-saved","name":"Paired MacBook","token":"` + savedDesktopToken + `","scope":"runtime","pairedAt":1700000000000,"lastSeenAt":1700000002000,"pairingReach":"network","grants":["desktop-control"]},` +
		`{"deviceId":"dev-mob-saved","name":"Mobile 12/3/2026","token":"` + savedMobileToken + `","scope":"mobile","pairedAt":1700000000000,"lastSeenAt":1700000005000,"pairingReach":"network"}` +
		`]`
	if err := os.WriteFile(filepath.Join(sourceDir, paired.DevicesFileName), []byte(devicesJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	accSessionPath := filepath.Join(sourceDir, "profiles", "local-default", "account-session.json.enc")
	if err := os.WriteFile(accSessionPath, []byte("CLOUD_SESSION_CIPHERTEXT_P4"), 0o600); err != nil {
		t.Fatal(err)
	}

	savedEndpointURL := "ws://" + net.JoinHostPort(bindIP, strconv.Itoa(persistedFallbackPort))
	envsJSON := `{"version":1,"environments":[` +
		`{"id":"env-self-tailnet","name":"Tailnet Host","createdAt":100,"pairingRevision":100,"preferredEndpointId":"ep-direct","pairedDeviceId":"dev-desk-saved","endpoints":[{"id":"ep-direct","kind":"websocket","endpoint":"` + savedEndpointURL + `","deviceToken":"` + savedDesktopToken + `","publicKeyB64":"` + origIdent.PublicKeyB64 + `"}]},` +
		`{"id":"env-unreadable-v99","name":"Future Link","futureSchemaFlag":true,"createdAt":101,"preferredEndpointId":"ep-x","endpoints":[]}` +
		`]}`
	if err := os.WriteFile(filepath.Join(sourceDir, "orca-environments.json"), []byte(envsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "orca-environment-sidecar.json"), []byte(`{"version":1,"entries":{"env-unreadable-v99":{"futureOverlay":123}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	origDBSHA := mustFileSHA256(t, srcDBPath)
	origKeySHA := mustFileSHA256(t, filepath.Join(sourceDir, paired.KeypairFileName))
	origAccSHA := mustFileSHA256(t, accSessionPath)

	// 1. Launch Go `orcad #1` with `-confirm-cutover` and `-bind <bindIP>` (NO MyGo UI running!).
	cmd1, ready1, _, wait1 := startGoOrcadProcess(t, orcadBin, ptyBin, watcherBin, candDir,
		"-import-orca", sourceDir, "-confirm-cutover", "-bind", bindIP, "-refuse-public")

	var ptyDaemonPID int
	if ready1.Health != nil && ready1.Health.TerminalDaemon != nil {
		ptyDaemonPID = ready1.Health.TerminalDaemon.PID
	}
	t.Cleanup(func() {
		cleanCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if _, sErr := os.Stat(filepath.Join(candDir, "native-pty", "host.token")); sErr == nil {
			if h, hErr := ptyhost.Start(cleanCtx, ptyBin, filepath.Join(candDir, "native-pty")); hErr == nil {
				_, _ = ptyhost.RetireIdle(cleanCtx, h, h.Identity())
				_ = h.Close()
			}
		}
		if ptyDaemonPID > 0 {
			if p, fErr := os.FindProcess(ptyDaemonPID); fErr == nil {
				_ = p.Kill()
			}
		}
	})

	if ready1.BoundEndpoint != savedEndpointURL {
		stopGoOrcadProcess(t, candDir, cmd1, wait1)
		t.Fatalf("expected Go orcad to bind persisted fallback endpoint %s, got %s", savedEndpointURL, ready1.BoundEndpoint)
	}

	// Verify source Orca workspace DB is untouched while source identity rotated & cloud session detached!
	if mustFileSHA256(t, srcDBPath) != origDBSHA {
		t.Fatal("source profile-state.db was modified during ConfirmCutover!")
	}
	if mustFileSHA256(t, filepath.Join(sourceDir, paired.KeypairFileName)) == origKeySHA {
		t.Fatal("source orca-e2ee-keypair.json was not rotated during ConfirmCutover!")
	}
	if _, err := os.Stat(accSessionPath); !os.IsNotExist(err) {
		t.Fatal("source account-session.json.enc was not detached during ConfirmCutover!")
	}

	// 2. Connect pre-paired Desktop client using migrated `orca-environments.json` over `savedEndpointURL` (ZERO re-pairing, ZERO UI running)!
	cat, err := orcarpc.ReadSavedRemoteCatalog(candDir)
	if err != nil {
		t.Fatal(err)
	}
	resolvedEnv, err := cat.Resolve("env-self-tailnet")
	if err != nil {
		t.Fatal(err)
	}
	deskClient, err := cat.Connect(ctx, "env-self-tailnet", orcarpc.ConnectOptions{})
	if err != nil {
		t.Fatalf("SavedRemoteCatalog.Connect over %s failed: %v", savedEndpointURL, err)
	}

	// Restore saved port forwards and verify real TCP bytes reach `svcLn`!
	pfSess, err := orcarpc.RestoreSavedPortForwards(ctx, resolvedEnv, deskClient.Capabilities, pfMapJSON)
	if err != nil || pfSess == nil {
		t.Fatalf("RestoreSavedPortForwards failed: %v", err)
	}
	fwdConn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(savedLocalForwardPort)), 4*time.Second)
	if err != nil {
		t.Fatalf("dial forwarded port: %v", err)
	}
	_ = fwdConn.SetDeadline(time.Now().Add(4 * time.Second))
	_, _ = fwdConn.Write([]byte("HELLO_THROUGH_TUNNEL"))
	ackBytes, err := io.ReadAll(fwdConn)
	_ = fwdConn.Close()
	if err != nil || string(ackBytes) != "SVC_ACK:HELLO_THROUGH_TUNNEL" {
		t.Fatalf("unexpected port-forward response: %q (err=%v)", string(ackBytes), err)
	}
	_ = pfSess.Close()

	// Create a live Rust PTY shell via off-host `deskClient` and set an in-memory shell marker!
	termInfo, err := deskClient.TerminalCreate(ctx, orcarpc.TerminalCreateParams{Cwd: gitRepo})
	if err != nil || termInfo.Handle == "" {
		t.Fatalf("remote TerminalCreate failed: %v", err)
	}
	setEnvCmd := "export P4_SURVIVE=KEEP_SHELL_777; echo P4_READY_777"
	if runtime.GOOS == "windows" {
		setEnvCmd = "$env:P4_SURVIVE='KEEP_SHELL_777'; Write-Output 'P4_READY_777'"
	}
	if err := deskClient.Call(ctx, "terminal.send", map[string]any{
		"terminal": termInfo.Handle,
		"text":     setEnvCmd,
		"enter":    true,
	}, nil); err != nil {
		t.Fatalf("terminal.send failed: %v", err)
	}
	waitForClientTerminalContains(t, ctx, deskClient, termInfo.Handle, "P4_READY_777")

	// 3. Connect pre-paired iOS `Mobile 12/3/2026` directly to `savedEndpointURL` (ZERO re-pairing)!
	origPubBytes, _ := orcarpc.DecodeBase64Key32(origIdent.PublicKeyB64)
	mobWS := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         savedEndpointURL,
		DeviceToken:      savedMobileToken,
		PinnedDesktopPub: origPubBytes,
	})
	if err := mobWS.Connect(ctx); err != nil {
		t.Fatalf("Mobile 12/3/2026 failed to connect over %s: %v", savedEndpointURL, err)
	}

	// Open Mobile `terminal.openInputSession` and send sequenced input `seq: 1`!
	var openInRes struct {
		InputSessionID string `json:"inputSessionId"`
	}
	if err := mobWS.Call(ctx, "terminal.openInputSession", map[string]any{"terminal": termInfo.Handle}, &openInRes); err != nil || openInRes.InputSessionID == "" {
		t.Fatalf("terminal.openInputSession failed: %v (%+v)", err, openInRes)
	}
	var mobSeq1Cmd string
	if runtime.GOOS == "windows" {
		mobSeq1Cmd = "Write-Output ('MOB_ONCE_' + 'ONLY_901')"
	} else {
		mobSeq1Cmd = "printf 'MOB_ONCE_%s\\n' ONLY_901"
	}
	var sendRes1 struct {
		Send struct {
			Accepted bool `json:"accepted"`
		} `json:"send"`
	}
	if err := mobWS.Call(ctx, "terminal.send", map[string]any{
		"terminal": termInfo.Handle,
		"text":     mobSeq1Cmd,
		"enter":    true,
		"inputSequence": map[string]any{
			"sessionId": openInRes.InputSessionID,
			"seq":       1,
		},
	}, &sendRes1); err != nil || !sendRes1.Send.Accepted {
		t.Fatalf("mobile sequenced terminal.send #1 failed: %v (%+v)", err, sendRes1)
	}
	waitForClientTerminalContains(t, ctx, deskClient, termInfo.Handle, "MOB_ONCE_ONLY_901")

	// Subscribe via Mobile `terminal.subscribe` (`outputAck: 1`) -> capture `streamToken`, disconnect, emit output, and resume!
	subEvents, err := mobWS.Subscribe(ctx, "terminal.subscribe", map[string]any{
		"terminal":     termInfo.Handle,
		"capabilities": map[string]any{"terminalBinaryStream": 1, "outputAck": 1},
	})
	if err != nil {
		t.Fatalf("mobile terminal.subscribe: %v", err)
	}
	var subReady struct {
		Type        string `json:"type"`
		StreamID    uint32 `json:"streamId"`
		StreamToken string `json:"streamToken"`
	}
	select {
	case raw := <-subEvents:
		if err := json.Unmarshal(raw, &subReady); err != nil || subReady.StreamToken == "" {
			t.Fatalf("expected streamToken in terminal.subscribe ready: %s (%v)", raw, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for mobile terminal.subscribe ready")
	}

	// Wait for initial snapshot end so we know baseline seq, then disconnect mobWS!
	snapEndSeqCh := make(chan uint64, 1)
	mobWS.SetBinaryHandler(func(b []byte) {
		if f, fErr := orcarpc.DecodeTerminalStreamFrame(b); fErr == nil && f.Opcode == orcarpc.OpSnapshotEnd {
			select {
			case snapEndSeqCh <- f.Seq:
			default:
			}
		}
	})
	// Trigger a small output so streamToken records at least one live chunk before disconnect, OR disconnect after ack!
	var baseSeq uint64
	select {
	case baseSeq = <-snapEndSeqCh:
	case <-time.After(3 * time.Second):
	}
	_, _ = baseSeq, mobWS.Call(ctx, "terminal.ackOutput", map[string]any{"streamToken": subReady.StreamToken, "units": baseSeq}, nil)

	// Emit a chunk WHILE Mobile is still subscribed, ack `baseSeq`, then close `mobWS` so retained ring holds the unacked chunk!
	gotLiveChunk := make(chan uint64, 1)
	mobWS.SetBinaryHandler(func(b []byte) {
		if f, fErr := orcarpc.DecodeTerminalStreamFrame(b); fErr == nil && f.Opcode == orcarpc.OpOutput && bytes.Contains(f.Payload, []byte("RESUME_CHUNK_555")) {
			select {
			case gotLiveChunk <- f.Seq:
			default:
			}
		}
	})
	_ = deskClient.Call(ctx, "terminal.send", map[string]any{"terminal": termInfo.Handle, "text": "echo RESUME_CHUNK_555", "enter": true}, nil)
	select {
	case <-gotLiveChunk:
	case <-time.After(5 * time.Second):
		t.Fatal("did not observe RESUME_CHUNK_555 on mobile stream")
	}
	_ = mobWS.Close()
	time.Sleep(150 * time.Millisecond) // allow server disconnect callback to retain `streamToken`

	// Emit output WHILE Mobile is completely disconnected -> `notePtyOutput` must buffer it in `retained`!
	_ = deskClient.Call(ctx, "terminal.send", map[string]any{"terminal": termInfo.Handle, "text": "echo OFFLINE_MISSED_778", "enter": true}, nil)
	waitForClientTerminalContains(t, ctx, deskClient, termInfo.Handle, "OFFLINE_MISSED_778")

	// Verify `deskClient` (`dev-desk-saved`) CANNOT claim Mobile's `streamToken`!
	deskSubEv, err := deskClient.WS.Subscribe(ctx, "terminal.subscribe", map[string]any{
		"terminal": termInfo.Handle,
		"resume":   map[string]any{"streamToken": subReady.StreamToken, "units": baseSeq},
	})
	if err != nil {
		t.Fatal(err)
	}
	rawDeskSub := <-deskSubEv
	if bytes.Contains(rawDeskSub, []byte(`"resumed":true`)) {
		t.Fatalf("cross-device streamToken resume MUST be rejected! got %s", rawDeskSub)
	}

	// Reconnect Mobile (`mobWS2`) and resume using `subReady.StreamToken` -> MUST succeed (`resumed: true`)!
	mobWS2 := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         savedEndpointURL,
		DeviceToken:      savedMobileToken,
		PinnedDesktopPub: origPubBytes,
	})
	if err := mobWS2.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	// Room for the live output that can arrive before the replayed chunk is
	// read; a dropped frame here is a test artifact, not a lost resume.
	resumedChunks := make(chan string, 1024)
	mobWS2.SetBinaryHandler(func(b []byte) {
		if f, fErr := orcarpc.DecodeTerminalStreamFrame(b); fErr == nil && f.Opcode == orcarpc.OpOutput {
			select {
			case resumedChunks <- string(f.Payload):
			default:
			}
		}
	})
	mobSubEv2, err := mobWS2.Subscribe(ctx, "terminal.subscribe", map[string]any{
		"terminal":     termInfo.Handle,
		"capabilities": map[string]any{"terminalBinaryStream": 1, "outputAck": 1},
		"resume":       map[string]any{"streamToken": subReady.StreamToken, "units": baseSeq},
	})
	if err != nil {
		t.Fatal(err)
	}
	rawMobSub2 := <-mobSubEv2
	if !bytes.Contains(rawMobSub2, []byte(`"resumed":true`)) {
		t.Fatalf("expected Mobile owner streamToken resume to succeed (`resumed:true`), got %s", rawMobSub2)
	}
	sawOfflineMissed := false
	resumeDeadline := time.After(4 * time.Second)
	for !sawOfflineMissed {
		select {
		case chunkStr := <-resumedChunks:
			if strings.Contains(chunkStr, "OFFLINE_MISSED_778") {
				sawOfflineMissed = true
			}
		case <-resumeDeadline:
			t.Fatal("resumed Mobile stream did not deliver OFFLINE_MISSED_778 emitted while disconnected!")
		}
	}
	_ = mobWS2.Close()
	_ = deskClient.Close()

	// 4. Restart Go `orcad` (`cmd1` -> `cmd2`) while Rust `orca-terminal-host` stays alive!
	stopGoOrcadProcess(t, candDir, cmd1, wait1)
	cmd2, ready2, meta2, wait2 := startGoOrcadProcess(t, orcadBin, ptyBin, watcherBin, candDir,
		"-bind", bindIP, "-refuse-public")

	if ready2.BoundEndpoint != savedEndpointURL {
		stopGoOrcadProcess(t, candDir, cmd2, wait2)
		t.Fatalf("after restart, Go orcad must keep persisted fallback endpoint %s, got %s", savedEndpointURL, ready2.BoundEndpoint)
	}

	// Reconnect saved Desktop & Mobile clients after Go `orcad` restart:
	deskClient2, err := cat.Connect(ctx, "env-self-tailnet", orcarpc.ConnectOptions{})
	if err != nil {
		t.Fatalf("reconnect SavedRemoteCatalog after Go orcad restart failed: %v", err)
	}
	defer deskClient2.Close()

	mobWS3 := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         savedEndpointURL,
		DeviceToken:      savedMobileToken,
		PinnedDesktopPub: origPubBytes,
	})
	if err := mobWS3.Connect(ctx); err != nil {
		t.Fatalf("Mobile reconnect after Go orcad restart failed: %v", err)
	}
	defer mobWS3.Close()

	// Verify the EXACT SAME shell (`termInfo.Handle` + `IncarnationID` + `$P4_SURVIVE == KEEP_SHELL_777`) survived Go `orcad` restart!
	termsAfter, err := deskClient2.TerminalList(ctx, "")
	if err != nil || len(termsAfter) != 1 || termsAfter[0].Handle != termInfo.Handle || termsAfter[0].IncarnationID != termInfo.IncarnationID {
		t.Fatalf("live Rust PTY shell did not survive Go orcad restart! before=%+v after=%+v err=%v", termInfo, termsAfter, err)
	}
	checkSurviveCmd := "printf 'CHECK_%s\\n' \"$P4_SURVIVE\""
	if runtime.GOOS == "windows" {
		checkSurviveCmd = "Write-Output ('CHECK_' + $env:P4_SURVIVE)"
	}
	_ = deskClient2.Call(ctx, "terminal.send", map[string]any{"terminal": termInfo.Handle, "text": checkSurviveCmd, "enter": true}, nil)
	waitForClientTerminalContains(t, ctx, deskClient2, termInfo.Handle, "CHECK_KEEP_SHELL_777")

	// Retry Mobile's pre-restart `inputSequence (sessionId, seq: 1)` -> MUST deduplicate (`deduplicated: true`) without re-executing!
	var retrySendRes struct {
		Send struct {
			Accepted     bool `json:"accepted"`
			Deduplicated bool `json:"deduplicated"`
		} `json:"send"`
	}
	if err := mobWS3.Call(ctx, "terminal.send", map[string]any{
		"terminal": termInfo.Handle,
		"text":     mobSeq1Cmd,
		"enter":    true,
		"inputSequence": map[string]any{
			"sessionId": openInRes.InputSessionID,
			"seq":       1,
		},
	}, &retrySendRes); err != nil || !retrySendRes.Send.Accepted || !retrySendRes.Send.Deduplicated {
		t.Fatalf("expected pre-restart inputSequence retry to be deduplicated across Go orcad restart, got %+v (err=%v)", retrySendRes, err)
	}

	// 5. Mid-stream Revoke: open a live `terminal.multiplex` subscription on `deskClient2`, then revoke `dev-desk-saved` via owner socket!
	disconnectedCh := make(chan struct{}, 1)
	deskRevokeWS := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         savedEndpointURL,
		DeviceToken:      savedDesktopToken,
		PinnedDesktopPub: origPubBytes,
		OnDisconnected: func(error) {
			select {
			case disconnectedCh <- struct{}{}:
			default:
			}
		},
	})
	if err := deskRevokeWS.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	defer deskRevokeWS.Close()
	if _, err := deskRevokeWS.Subscribe(ctx, "terminal.multiplex", map[string]any{}); err != nil {
		t.Fatal(err)
	}

	ownerLocal2, err := orcarpc.NewLocalClientFromMetadata(meta2)
	if err != nil {
		t.Fatal(err)
	}
	var revokeOut map[string]any
	if err := ownerLocal2.Call(ctx, "pairing.revokeDevice", map[string]any{"deviceId": "dev-desk-saved"}, &revokeOut); err != nil {
		t.Fatalf("pairing.revokeDevice failed: %v", err)
	}
	select {
	case <-disconnectedCh:
	case <-time.After(4 * time.Second):
		t.Fatal("active E2EE stream on dev-desk-saved did not close immediately upon pairing.revokeDevice!")
	}

	// Verify revoked credential fails to reconnect!
	revokedAttempt := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         savedEndpointURL,
		DeviceToken:      savedDesktopToken,
		PinnedDesktopPub: origPubBytes,
	})
	if err := revokedAttempt.Connect(ctx); err == nil {
		revokedAttempt.Close()
		t.Fatal("revoked device credential was accepted on reconnect!")
	}

	// Close test shell cleanly, stop `cmd2`, and verify CLI `-rollback-cutover` restores source Orca byte-for-byte!
	_ = mobWS3.Call(ctx, "terminal.close", map[string]any{"terminal": termInfo.Handle}, nil)
	stopGoOrcadProcess(t, candDir, cmd2, wait2)

	rbCmd := exec.CommandContext(ctx, orcadBin, "-data-dir", candDir, "-import-orca", sourceDir, "-rollback-cutover")
	orcad.HideConsoleWindow(rbCmd)
	if rbOut, rbErr := rbCmd.CombinedOutput(); rbErr != nil {
		t.Fatalf("orcad -rollback-cutover failed (%v): %s", rbErr, rbOut)
	}
	if mustFileSHA256(t, filepath.Join(sourceDir, paired.KeypairFileName)) != origKeySHA {
		t.Fatal("CLI -rollback-cutover did not restore exact source orca-e2ee-keypair.json!")
	}
	if mustFileSHA256(t, accSessionPath) != origAccSHA {
		t.Fatal("CLI -rollback-cutover did not restore exact source account-session.json.enc!")
	}
}

// TestLiveCrossHostRemoteInterop runs from one real host (e.g. Windows `pcwin` 100.101.61.8 or macOS 100.99.209.25)
// against a live off-host peer (Go `orcad` OR stock Node `orcad`) over real Tailscale/LAN (`GORCA_TEST_REMOTE_PAIRING_URL`).
func TestLiveCrossHostRemoteInterop(t *testing.T) {
	pairingURL := strings.TrimSpace(os.Getenv("GORCA_TEST_REMOTE_PAIRING_URL"))
	if pairingURL == "" {
		t.Skip("set GORCA_TEST_REMOTE_PAIRING_URL to run live cross-host Tailscale/LAN remote E2E")
	}
	offer, err := orcarpc.DecodePairingOffer(pairingURL)
	if err != nil {
		t.Fatalf("DecodePairingOffer: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Materialize a real `orca-environments.json` catalog entry from the peer's offer and connect via `SavedRemoteCatalog`!
	catDir := makeShortTempDir(t, "gp4-xhost-")
	envs := map[string]any{
		"version": 1,
		"environments": []map[string]any{
			{
				"id":                  "cross-host-peer",
				"name":                "Cross-Host Peer",
				"createdAt":           1700000000000,
				"pairingRevision":     1700000000000,
				"preferredEndpointId": "ep-tailnet",
				"pairedDeviceId":      offer.PairedDeviceID,
				"endpoints": []map[string]any{
					{
						"id":           "ep-tailnet",
						"kind":         "websocket",
						"endpoint":     offer.Endpoint,
						"deviceToken":  offer.DeviceToken,
						"publicKeyB64": offer.PublicKeyB64,
					},
				},
			},
		},
	}
	envBytes, _ := json.Marshal(envs)
	if err := os.WriteFile(filepath.Join(catDir, "orca-environments.json"), envBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	cat, err := orcarpc.ReadSavedRemoteCatalog(catDir)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := cat.Connect(ctx, "cross-host-peer", orcarpc.ConnectOptions{})
	if err != nil {
		t.Fatalf("cross-host Connect to %s failed: %v", offer.Endpoint, err)
	}
	defer cl.Close()

	st, err := cl.StatusGet(ctx)
	if err != nil || st == nil {
		t.Fatalf("cross-host StatusGet failed: %v", err)
	}
	t.Logf("Connected cross-host to %s: platform=%s version=%s runtimeId=%s caps=%d",
		offer.Endpoint, st.HostPlatform, st.AppVersion, st.RuntimeID, len(st.Capabilities))

	repos, err := cl.RepoList(ctx)
	if err != nil {
		t.Fatalf("cross-host RepoList: %v", err)
	}
	wts, err := cl.WorktreeList(ctx)
	if err != nil {
		t.Fatalf("cross-host WorktreeList: %v", err)
	}
	t.Logf("Cross-host catalog: %d repos, %d worktrees", len(repos), len(wts))

	if wantCwd := strings.TrimSpace(os.Getenv("GORCA_TEST_REMOTE_CWD")); wantCwd != "" {
		wtArg := ""
		if len(wts) == 0 {
			_ = cl.Call(ctx, "repo.add", map[string]any{"path": wantCwd}, nil)
			wts, _ = cl.WorktreeList(ctx)
		}
		if len(wts) > 0 {
			wtArg = wts[0].ID
		} else {
			wtArg = wantCwd
		}
		term, err := cl.TerminalCreate(ctx, orcarpc.TerminalCreateParams{Worktree: wtArg, Cwd: wantCwd})
		if err != nil {
			t.Fatalf("cross-host TerminalCreate(%s): %v", wantCwd, err)
		}
		defer func() { _ = cl.TerminalClose(context.Background(), term.Handle) }()

		cmdText := "echo XHOST_PTY_OK_2026"
		if st.HostPlatform == "win32" {
			cmdText = "Write-Output 'XHOST_PTY_OK_2026'"
		}
		if err := cl.Call(ctx, "terminal.send", map[string]any{"terminal": term.Handle, "text": cmdText, "enter": true}, nil); err != nil {
			t.Fatalf("cross-host terminal.send: %v", err)
		}
		waitForClientTerminalContains(t, ctx, cl, term.Handle, "XHOST_PTY_OK_2026")

		// Disconnect and reconnect to the SAME remote shell!
		_ = cl.Close()
		cl2, err := cat.Connect(ctx, "cross-host-peer", orcarpc.ConnectOptions{})
		if err != nil {
			t.Fatalf("cross-host reconnect failed: %v", err)
		}
		defer cl2.Close()
		waitForClientTerminalContains(t, ctx, cl2, term.Handle, "XHOST_PTY_OK_2026")
		_ = cl2.TerminalClose(ctx, term.Handle)
	}

	if remotePortStr := strings.TrimSpace(os.Getenv("GORCA_TEST_REMOTE_ECHO_PORT")); remotePortStr != "" {
		remotePort, _ := strconv.Atoi(remotePortStr)
		resolved, _ := cat.Resolve("cross-host-peer")
		freeLn, _ := net.Listen("tcp4", "127.0.0.1:0")
		localPort := freeLn.Addr().(*net.TCPAddr).Port
		_ = freeLn.Close()
		pfJSON, _ := json.Marshal(map[string]orcarpc.SavedEnvironmentPortForwards{
			"cross-host-peer": {
				HostKeyFingerprint: resolved.HostKeyFingerprint,
				Forwards:           []orcarpc.PortForwardSpec{{LocalPort: localPort, RemoteHost: "127.0.0.1", RemotePort: remotePort}},
			},
		})
		pfSess, err := orcarpc.RestoreSavedPortForwards(ctx, resolved, cl.Capabilities, pfJSON)
		if err != nil || pfSess == nil {
			t.Fatalf("cross-host RestoreSavedPortForwards failed: %v", err)
		}
		defer pfSess.Close()

		c, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)), 5*time.Second)
		if err != nil {
			t.Fatalf("cross-host port-forward dial: %v", err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = c.Write([]byte("XHOST_PORT_FORWARD_PING"))
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		reply, err := io.ReadAll(c)
		_ = c.Close()
		if err != nil || !bytes.Contains(reply, []byte("XHOST_PORT_FORWARD_PING")) {
			t.Fatalf("unexpected cross-host port-forward reply: %q (err=%v)", string(reply), err)
		}
	}
}

func TestBidirectionalTailscaleAndStockNodeInterop(t *testing.T) {
	sshTarget := strings.TrimSpace(os.Getenv("GORCA_TEST_BIDIR_SSH_TARGET"))
	orcadBin := strings.TrimSpace(os.Getenv("GORCA_TEST_GO_ORCAD_BIN"))
	ptyBin := strings.TrimSpace(os.Getenv("GORCA_TEST_RUST_PTY_BIN"))
	watcherBin := strings.TrimSpace(os.Getenv("GORCA_TEST_RUST_WATCHER_BIN"))
	if runtime.GOOS != "darwin" || sshTarget == "" || orcadBin == "" || ptyBin == "" {
		t.Skip("set GORCA_TEST_BIDIR_SSH_TARGET, GORCA_TEST_GO_ORCAD_BIN, and GORCA_TEST_RUST_PTY_BIN on macOS to run bidirectional Tailscale + stock Node E2E")
	}

	macTailscaleIP := orcad.DetectTailscaleIPv4()
	if macTailscaleIP == "" {
		t.Fatal("Tailscale IPv4 not detected on macOS")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// Start a real TCP echo listener on macOS 127.0.0.1 for `pcwin -> macOS` port-forward verification!
	macEchoLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer macEchoLn.Close()
	macEchoPort := macEchoLn.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, aErr := macEchoLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	runRemoteWindowsCrossHost := func(label, pairingURL, remoteCWD string, echoPort int) {
		t.Helper()
		psBody := "$ErrorActionPreference = 'Stop'\r\n" +
			"$env:GORCA_TEST_REMOTE_PAIRING_URL = '" + pairingURL + "'\r\n" +
			"$env:GORCA_TEST_REMOTE_CWD = '" + remoteCWD + "'\r\n" +
			"$env:GORCA_TEST_REMOTE_ECHO_PORT = '" + strconv.Itoa(echoPort) + "'\r\n" +
			"& 'C:\\Users\\DACSANG\\AppData\\Local\\Temp\\gorca-p2-e2e\\e2e-p4-win.exe' '-test.v' '-test.run' '^TestLiveCrossHostRemoteInterop$'\r\n" +
			"exit $LASTEXITCODE\r\n"
		localPS := filepath.Join(t.TempDir(), "xhost-leg.ps1")
		if err := os.WriteFile(localPS, []byte(psBody), 0o600); err != nil {
			t.Fatal(err)
		}
		scpCmd := exec.CommandContext(ctx, "scp", localPS, sshTarget+":C:/Users/DACSANG/AppData/Local/Temp/gorca-p2-e2e/xhost-leg.ps1")
		if out, err := scpCmd.CombinedOutput(); err != nil {
			t.Fatalf("%s scp failed (%v): %s", label, err, orcarpc.RedactSecrets(string(out)))
		}
		sshCmd := exec.CommandContext(ctx, "ssh", sshTarget, "powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "C:/Users/DACSANG/AppData/Local/Temp/gorca-p2-e2e/xhost-leg.ps1")
		out, err := sshCmd.CombinedOutput()
		t.Logf("[%s]\n%s", label, orcarpc.RedactSecrets(string(out)))
		if err != nil {
			t.Fatalf("%s failed (%v)", label, err)
		}
	}

	// --- LEG A: Windows `pcwin` (100.101.61.8) -> macOS (100.99.209.25) Go `orcad` over real Tailscale ---
	macBase := makeShortTempDir(t, "gp4-macgo-")
	macSrc := filepath.Join(macBase, "src")
	macCand := filepath.Join(macBase, "cand")
	macRepo := filepath.Join(macBase, "repo")
	_ = os.MkdirAll(macSrc, 0o700)
	_ = os.MkdirAll(macRepo, 0o755)
	runGitIn(t, ctx, macRepo, "init")
	runGitIn(t, ctx, macRepo, "config", "user.email", "p4@gorca.test")
	runGitIn(t, ctx, macRepo, "config", "user.name", "P4")
	_ = os.WriteFile(filepath.Join(macRepo, "README.md"), []byte("# Mac\n"), 0o644)
	runGitIn(t, ctx, macRepo, "add", "README.md")
	runGitIn(t, ctx, macRepo, "commit", "-m", "init")
	_ = os.WriteFile(filepath.Join(macSrc, "orca-data.json"), []byte(`{"schemaVersion":1,"repos":[{"id":"mac-r1","path":"`+macRepo+`","displayName":"Mac Repo","badgeColor":"blue","addedAt":1,"kind":"git"}]}`), 0o600)
	t.Setenv("ORCA_USER_DATA", macSrc)
	t.Setenv("ORCA_USER_DATA_PATH", macSrc)

	cmdMacGo, readyMacGo, metaMacGo, waitMacGo := startGoOrcadProcess(t, orcadBin, ptyBin, watcherBin, macCand,
		"-import-orca", macSrc, "-bind", macTailscaleIP, "-refuse-public")
	t.Cleanup(func() {
		cleanCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if _, sErr := os.Stat(filepath.Join(macCand, "native-pty", "host.token")); sErr == nil {
			if h, hErr := ptyhost.Start(cleanCtx, ptyBin, filepath.Join(macCand, "native-pty")); hErr == nil {
				_, _ = ptyhost.RetireIdle(cleanCtx, h, h.Identity())
				_ = h.Close()
			}
		}
		if readyMacGo.Health != nil && readyMacGo.Health.TerminalDaemon != nil && readyMacGo.Health.TerminalDaemon.PID > 0 {
			if p, fErr := os.FindProcess(readyMacGo.Health.TerminalDaemon.PID); fErr == nil {
				_ = p.Kill()
			}
		}
	})
	macOwnerLocal, err := orcarpc.NewLocalClientFromMetadata(metaMacGo)
	if err != nil {
		stopGoOrcadProcess(t, macCand, cmdMacGo, waitMacGo)
		t.Fatal(err)
	}
	grantDC := true
	macOfferRes, err := macOwnerLocal.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:               "runtime",
		Reach:               "network",
		Address:             macTailscaleIP,
		GrantDesktopControl: &grantDC,
	})
	if err != nil || !macOfferRes.Available {
		stopGoOrcadProcess(t, macCand, cmdMacGo, waitMacGo)
		t.Fatalf("mac Go orcad CreatePairingOffer failed: %v (%+v)", err, macOfferRes)
	}
	runRemoteWindowsCrossHost("Windows pcwin -> macOS Go orcad (Tailscale)", macOfferRes.PairingURL, macRepo, macEchoPort)
	stopGoOrcadProcess(t, macCand, cmdMacGo, waitMacGo)

	// --- LEG B: Windows `pcwin` (100.101.61.8) -> macOS (100.99.209.25) Stock Node `orcad.js` over real Tailscale ---
	resRoot := strings.TrimSpace(os.Getenv("GORCA_TEST_STOCK_RESOURCES_DIR"))
	if resRoot != "" {
		nodeUserData := makeShortTempDir(t, "gp4-node-")
		nodeSup := orcad.NewSupervisor(orcad.SupervisorOptions{
			UserDataDir:    nodeUserData,
			ResourceDirs:   []string{resRoot},
			BindMode:       orcad.BindModeAuto,
			ExplicitBindIP: macTailscaleIP,
		})
		nodeInfo, nErr := nodeSup.Start(ctx)
		if nErr != nil {
			t.Fatalf("start stock Node orcad: %v", nErr)
		}
		nodeLocal, nErr := orcarpc.NewLocalClientFromMetadata(nodeInfo.Metadata)
		if nErr != nil {
			_ = nodeSup.Stop()
			t.Fatal(nErr)
		}
		nodeOffer, nErr := nodeLocal.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
			Scope:               "runtime",
			Reach:               "network",
			Address:             macTailscaleIP,
			GrantDesktopControl: &grantDC,
		})
		if nErr != nil || !nodeOffer.Available {
			_ = nodeSup.Stop()
			t.Fatalf("stock Node orcad CreatePairingOffer failed: %v (%+v)", nErr, nodeOffer)
		}
		runRemoteWindowsCrossHost("Windows pcwin -> macOS Stock Node orcad.js (Tailscale)", nodeOffer.PairingURL, macRepo, macEchoPort)
		_ = nodeSup.Stop()
	}

	// --- LEG C: macOS (100.99.209.25) Desktop + Mobile -> Windows `pcwin` (100.101.61.8) Go `orcad.exe` over real Tailscale ---
	winHostPS := `$ErrorActionPreference = 'Stop'
$base = Join-Path $env:TEMP ('gp4-winsrv-' + [guid]::NewGuid().ToString('N').Substring(0,8))
$src = Join-Path $base 'src'
$cand = Join-Path $base 'cand'
$repo = Join-Path $base 'repo'
New-Item -ItemType Directory -Force -Path $src, $repo | Out-Null
$repoEsc = $repo.Replace('\', '\\')
[System.IO.File]::WriteAllText((Join-Path $src 'orca-data.json'), ('{"schemaVersion":1,"repos":[{"id":"win-r1","path":"' + $repoEsc + '","displayName":"Win Repo","badgeColor":"green","addedAt":1,"kind":"folder"}]}'), [System.Text.UTF8Encoding]::new($false))

# Seed pre-paired Desktop + Mobile credentials before starting Go orcad.exe on Windows!
New-Item -ItemType Directory -Force -Path $cand | Out-Null
Set-Content -Path (Join-Path $cand '.gorca-go-orcad') -Value "gorca-go-orcad` + "`n" + `" -NoNewline -Encoding ASCII
$devs = '[{"deviceId":"mac-desk-1","name":"Mac Peer","token":"win-host-desk-secret-p4","scope":"runtime","pairedAt":1700000000000,"lastSeenAt":1700000002000,"pairingReach":"network","grants":["desktop-control"]},{"deviceId":"ios-mob-1","name":"Mobile 12/3/2026","token":"win-host-mob-secret-p4","scope":"mobile","pairedAt":1700000000000,"lastSeenAt":1700000005000,"pairingReach":"network"}]'
[System.IO.File]::WriteAllText((Join-Path $cand 'orca-devices.json'), $devs, [System.Text.UTF8Encoding]::new($false))

# Start TCP echo listener on Windows 127.0.0.1:0
$echoLn = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 0)
$echoLn.Start()
$echoPort = ([System.Net.IPEndPoint]$echoLn.LocalEndpoint).Port
# Use async accept task on $echoLn in this process
$acceptTask = $echoLn.AcceptTcpClientAsync()

$orcadExe = 'C:\Users\DACSANG\AppData\Local\Temp\gorca-p2-e2e\orcad-p4-win.exe'
$ptyExe = 'C:\Users\DACSANG\AppData\Local\Temp\gorca-p2-rust\native\orca-terminal-host\target\release\orca-terminal-host.exe'
$watchExe = 'C:\Users\DACSANG\AppData\Local\Temp\gorca-p2-rust\native\orca-sidecar\target\release\orca-sidecar.exe'

$psi = New-Object System.Diagnostics.ProcessStartInfo
$psi.FileName = $orcadExe
$psi.Arguments = ('-data-dir "{0}" -import-orca "{1}" -pty-host "{2}" -file-watcher "{3}" -bind 100.101.61.8 -port 0 -refuse-public' -f $cand, $src, $ptyExe, $watchExe)
$psi.UseShellExecute = $false
$psi.CreateNoWindow = $true
$psi.RedirectStandardOutput = $true
$psi.RedirectStandardError = $true
$proc = [System.Diagnostics.Process]::Start($psi)
$readyLine = $proc.StandardOutput.ReadLine()
if (-not $readyLine) {
    $errTxt = $proc.StandardError.ReadToEnd()
    $echoLn.Stop()
    throw ("orcad-p4-win failed: " + $errTxt)
}
$kp = Get-Content -Raw (Join-Path $cand 'orca-e2ee-keypair.json') | ConvertFrom-Json
$readyObj = $readyLine | ConvertFrom-Json
$stopMarker = Join-Path $base 'stop-test.flag'
$info = @{
    endpoint = $readyObj.boundEndpoint
    publicKeyB64 = $kp.publicKeyB64
    repoPath = $repo
    echoPort = $echoPort
    stopMarker = $stopMarker
    candDir = $cand
    baseDir = $base
    ptyPid = $readyObj.health.terminalDaemon.pid
} | ConvertTo-Json -Compress
[Console]::Out.WriteLine("WIN_HOST_READY:" + $info)
[Console]::Out.Flush()

$deadline = (Get-Date).AddSeconds(45)
while ((Get-Date) -lt $deadline -and -not (Test-Path $stopMarker)) {
    if ($acceptTask.IsCompleted) {
        try {
            $cl = $acceptTask.GetAwaiter().GetResult()
            $st = $cl.GetStream()
            $buf = New-Object byte[] 4096
            $n = $st.Read($buf, 0, $buf.Length)
            if ($n -gt 0) { $st.Write($buf, 0, $n) }
            $cl.Close()
        } catch {}
        $acceptTask = $echoLn.AcceptTcpClientAsync()
    }
    Start-Sleep -Milliseconds 50
}
$echoLn.Stop()
Set-Content -Path (Join-Path $cand '.orcad-stop-request') -Value '' -NoNewline
$proc.WaitForExit(8000) | Out-Null
if (-not $proc.HasExited) { $proc.Kill() }
if ($readyObj.health -and $readyObj.health.terminalDaemon -and $readyObj.health.terminalDaemon.pid) { Stop-Process -Id $readyObj.health.terminalDaemon.pid -Force -ErrorAction SilentlyContinue }
Start-Sleep -Milliseconds 300
Remove-Item -Recurse -Force $base -ErrorAction SilentlyContinue
`
	localWinHostPS := filepath.Join(t.TempDir(), "win-host-serve.ps1")
	if err := os.WriteFile(localWinHostPS, []byte(winHostPS), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(ctx, "scp", localWinHostPS, sshTarget+":C:/Users/DACSANG/AppData/Local/Temp/gorca-p2-e2e/win-host-serve.ps1").CombinedOutput(); err != nil {
		t.Fatalf("scp win-host-serve.ps1: %v: %s", err, out)
	}

	winCmd := exec.CommandContext(ctx, "ssh", sshTarget, "powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "C:/Users/DACSANG/AppData/Local/Temp/gorca-p2-e2e/win-host-serve.ps1")
	winStdout, err := winCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var winStderr bytes.Buffer
	winCmd.Stderr = &winStderr
	if err := winCmd.Start(); err != nil {
		t.Fatal(err)
	}

	type winReadyInfo struct {
		Endpoint     string `json:"endpoint"`
		PublicKeyB64 string `json:"publicKeyB64"`
		RepoPath     string `json:"repoPath"`
		EchoPort     int    `json:"echoPort"`
		StopMarker   string `json:"stopMarker"`
	}
	winReadyCh := make(chan winReadyInfo, 1)
	go func() {
		sc := bufio.NewScanner(winStdout)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if after, ok := strings.CutPrefix(line, "WIN_HOST_READY:"); ok {
				var info winReadyInfo
				if json.Unmarshal([]byte(after), &info) == nil {
					winReadyCh <- info
					break
				}
			}
		}
		_, _ = io.Copy(io.Discard, winStdout)
	}()

	var winInfo winReadyInfo
	select {
	case winInfo = <-winReadyCh:
	case <-time.After(25 * time.Second):
		_ = winCmd.Process.Kill()
		t.Fatalf("timed out waiting for Windows Go orcad host: %s", winStderr.String())
	}
	defer func() {
		_ = exec.CommandContext(context.Background(), "ssh", sshTarget, "powershell", "-NoProfile", "-Command", "New-Item -ItemType File -Force -Path '"+winInfo.StopMarker+"' | Out-Null").Run()
		_ = winCmd.Wait()
	}()

	t.Logf("[macOS -> Windows pcwin Go orcad.exe] endpoint=%s repo=%s echoPort=%d", winInfo.Endpoint, winInfo.RepoPath, winInfo.EchoPort)

	// Dial from macOS to Windows `pcwin` over Tailscale via `SavedRemoteCatalog`!
	winCatDir := makeShortTempDir(t, "gp4-wincat-")
	winEnvs, _ := json.Marshal(map[string]any{
		"version": 1,
		"environments": []map[string]any{
			{
				"id":                  "pcwin-remote",
				"name":                "Windows pcwin",
				"createdAt":           1700000000000,
				"pairingRevision":     1700000000000,
				"preferredEndpointId": "ep1",
				"pairedDeviceId":      "mac-desk-1",
				"endpoints": []map[string]any{
					{
						"id":           "ep1",
						"kind":         "websocket",
						"endpoint":     winInfo.Endpoint,
						"deviceToken":  "win-host-desk-secret-p4",
						"publicKeyB64": winInfo.PublicKeyB64,
					},
				},
			},
		},
	})
	_ = os.WriteFile(filepath.Join(winCatDir, "orca-environments.json"), winEnvs, 0o600)
	winCat, err := orcarpc.ReadSavedRemoteCatalog(winCatDir)
	if err != nil {
		t.Fatal(err)
	}
	macToWinClient, err := winCat.Connect(ctx, "pcwin-remote", orcarpc.ConnectOptions{})
	if err != nil {
		t.Fatalf("macOS -> Windows pcwin Connect over Tailscale (%s) failed: %v", winInfo.Endpoint, err)
	}
	defer macToWinClient.Close()

	// Create a real Windows ConPTY PowerShell session from macOS over Tailscale!
	winTerm, err := macToWinClient.TerminalCreate(ctx, orcarpc.TerminalCreateParams{Cwd: winInfo.RepoPath})
	if err != nil {
		t.Fatalf("macOS -> Windows TerminalCreate failed: %v", err)
	}
	if err := macToWinClient.Call(ctx, "terminal.send", map[string]any{
		"terminal": winTerm.Handle,
		"text":     "Write-Output 'MAC_TO_WIN_TAILSCALE_OK_999'",
		"enter":    true,
	}, nil); err != nil {
		t.Fatal(err)
	}
	waitForClientTerminalContains(t, ctx, macToWinClient, winTerm.Handle, "MAC_TO_WIN_TAILSCALE_OK_999")

	// Also connect `Mobile 12/3/2026` from macOS -> Windows `pcwin` over Tailscale and verify live shell visibility!
	winPubBytes, _ := orcarpc.DecodeBase64Key32(winInfo.PublicKeyB64)
	mobToWin := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         winInfo.Endpoint,
		DeviceToken:      "win-host-mob-secret-p4",
		PinnedDesktopPub: winPubBytes,
	})
	if err := mobToWin.Connect(ctx); err != nil {
		t.Fatalf("Mobile -> Windows pcwin Connect over Tailscale failed: %v", err)
	}
	var mobWinTerms struct {
		Terminals []orcarpc.TerminalInfo `json:"terminals"`
	}
	if err := mobToWin.Call(ctx, "terminal.list", map[string]any{}, &mobWinTerms); err != nil || len(mobWinTerms.Terminals) != 1 {
		t.Fatalf("Mobile -> Windows terminal.list failed: %v (%+v)", err, mobWinTerms)
	}
	_ = mobToWin.Close()

	// Forward TCP bytes from macOS 127.0.0.1 -> Tailscale -> Windows 127.0.0.1:<echoPort>!
	winResolved, _ := winCat.Resolve("pcwin-remote")
	macFwdProbe, _ := net.Listen("tcp4", "127.0.0.1:0")
	macFwdLocalPort := macFwdProbe.Addr().(*net.TCPAddr).Port
	_ = macFwdProbe.Close()
	winPFJSON, _ := json.Marshal(map[string]orcarpc.SavedEnvironmentPortForwards{
		"pcwin-remote": {
			HostKeyFingerprint: winResolved.HostKeyFingerprint,
			Forwards:           []orcarpc.PortForwardSpec{{LocalPort: macFwdLocalPort, RemoteHost: "127.0.0.1", RemotePort: winInfo.EchoPort}},
		},
	})
	winPFSess, err := orcarpc.RestoreSavedPortForwards(ctx, winResolved, macToWinClient.Capabilities, winPFJSON)
	if err != nil || winPFSess == nil {
		t.Fatalf("macOS -> Windows RestoreSavedPortForwards failed: %v", err)
	}
	cFwd, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(macFwdLocalPort)), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = cFwd.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = cFwd.Write([]byte("MAC_TO_WIN_TUNNEL_OK"))
	buf := make([]byte, 64)
	nRead, rErr := cFwd.Read(buf)
	_ = cFwd.Close()
	_ = winPFSess.Close()
	if rErr != nil || string(buf[:nRead]) != "MAC_TO_WIN_TUNNEL_OK" {
		t.Fatalf("unexpected macOS -> Windows port-forward reply: %q (err=%v)", string(buf[:nRead]), rErr)
	}

	_ = macToWinClient.TerminalClose(ctx, winTerm.Handle)
}

func waitForClientTerminalContains(t *testing.T, ctx context.Context, cl *orcarpc.Client, handle, needle string) {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		var out struct {
			Terminal struct {
				Tail []string `json:"tail"`
			} `json:"terminal"`
		}
		if err := cl.Call(ctx, "terminal.read", map[string]any{"terminal": handle}, &out); err == nil {
			joined := strings.Join(out.Terminal.Tail, "\n")
			if strings.Contains(joined, needle) {
				return
			}
		}
		time.Sleep(120 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for terminal %s output containing %q", handle, needle)
}
