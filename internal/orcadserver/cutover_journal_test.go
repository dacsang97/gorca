package orcadserver

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
)

func makeShortTestDir(t *testing.T, prefix string) string {
	t.Helper()
	base := ""
	if runtime.GOOS != "windows" {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func seedRealisticOrcaSourceRoot(t *testing.T, srcRoot string) (*paired.HostIdentity, string) {
	t.Helper()
	if err := os.MkdirAll(srcRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(srcRoot, "orca-data.json"), []byte(`{"schemaVersion":1,"repos":[]}`), 0o600)
	_ = os.WriteFile(filepath.Join(srcRoot, "account-session.json.enc"), []byte("electron-cloud-session"), 0o600)

	ident, err := paired.LoadOrCreateHostIdentity(srcRoot)
	if err != nil {
		t.Fatalf("LoadOrCreateHostIdentity: %v", err)
	}
	reg, err := paired.LoadDeviceRegistry(srcRoot)
	if err != nil {
		t.Fatalf("LoadDeviceRegistry: %v", err)
	}
	offer, err := reg.CreateOffer(paired.CreateOfferRequest{
		Scope: "mobile",
		Reach: "network",
	}, "ws://127.0.0.1:6768", ident.PublicKeyB64, &ident.Descriptor)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	devs := reg.ListSanitizedDevices()
	if len(devs) == 0 {
		t.Fatalf("expected seeded paired device (offer=%+v)", offer)
	}
	// Seed both `relayBinding` AND `pushRegistration` on the device row so `pairing.revokeDevice` enqueues BOTH outboxes!
	devFile := filepath.Join(srcRoot, paired.DevicesFileName)
	if rawDevs, rErr := os.ReadFile(devFile); rErr == nil {
		var rows []map[string]any
		if json.Unmarshal(rawDevs, &rows) == nil && len(rows) > 0 {
			rows[0]["relayBinding"] = map[string]any{"relayUrl": "wss://relay.stably.ai", "relayId": "rel_1"}
			rows[0]["pushRegistration"] = map[string]any{"registrationId": "push_reg_1"}
			if patched, mErr := json.MarshalIndent(rows, "", "  "); mErr == nil {
				_ = orcad.WritePrivateFileAtomic(devFile, patched)
			}
		}
	}
	return ident, devs[0].DeviceID
}

func startInProcessMockStockPtyDaemon(t *testing.T, sourceRoot string, wireVer int, busy bool) (chan struct{}, func()) {
	t.Helper()
	runtimeDir := filepath.Join(sourceRoot, "daemon")
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(runtimeDir))
	suffix := hex.EncodeToString(sum[:])[:12]

	var ln net.Listener
	var err error
	if runtime.GOOS == "windows" {
		ln, err = listenMockPipe(fmt.Sprintf(`\\.\pipe\orca-terminal-host-v%d-%s`, wireVer, suffix))
	} else {
		sockPath := filepath.Join(runtimeDir, fmt.Sprintf("daemon-v%d.sock", wireVer))
		_ = os.Remove(sockPath)
		ln, err = net.Listen("unix", sockPath)
		if err == nil {
			_ = os.Chmod(sockPath, 0o600)
		}
	}
	if err != nil {
		t.Fatalf("listen mock stock PTY daemon: %v", err)
	}

	pid := os.Getpid()
	startedMS, ok := orcad.ProcessStartTimeMS(pid)
	if !ok {
		t.Fatal("ProcessStartTimeMS failed")
	}
	token := "mock_pty_tok_12345"
	nonce := "nonce_mock_v65"
	pidDoc, _ := json.Marshal(map[string]any{
		"pid":         pid,
		"startedAtMs": float64(startedMS),
		"launchNonce": nonce,
	})
	_ = os.WriteFile(filepath.Join(runtimeDir, fmt.Sprintf("daemon-v%d.pid", wireVer)), pidDoc, 0o600)
	_ = os.WriteFile(filepath.Join(runtimeDir, fmt.Sprintf("daemon-v%d.token", wireVer)), []byte(token+"\n"), 0o600)

	retiredCh := make(chan struct{})
	go func() {
		for {
			conn, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				if !sc.Scan() {
					return
				}
				var hello struct {
					Type  string `json:"type"`
					Token string `json:"token"`
					Role  string `json:"role"`
				}
				if json.Unmarshal(sc.Bytes(), &hello) != nil || hello.Token != token {
					return
				}
				ack, _ := json.Marshal(map[string]any{
					"type": "hello",
					"ok":   true,
					"daemonIdentity": map[string]any{
						"pid":         pid,
						"startedAtMs": math.Round(float64(startedMS)),
						"launchNonce": nonce,
					},
				})
				_, _ = c.Write(append(ack, '\n'))
				if hello.Role == "stream" {
					_, _ = bufio.NewReader(c).ReadByte()
					return
				}
				for sc.Scan() {
					var req struct {
						ID   string `json:"id"`
						Type string `json:"type"`
					}
					if json.Unmarshal(sc.Bytes(), &req) != nil {
						return
					}
					if req.Type == "shutdownIfIdle" {
						retiring := !busy
						resp, _ := json.Marshal(map[string]any{
							"id":      req.ID,
							"type":    "response",
							"ok":      true,
							"payload": map[string]any{"retiring": retiring},
						})
						_, _ = c.Write(append(resp, '\n'))
						if retiring {
							// Remove PID record & close listener to simulate daemon exit when running in-process!
							_ = os.Remove(filepath.Join(runtimeDir, fmt.Sprintf("daemon-v%d.pid", wireVer)))
							_ = ln.Close()
							select {
							case <-retiredCh:
							default:
								close(retiredCh)
							}
							return
						}
					}
				}
			}(conn)
		}
	}()
	return retiredCh, func() { _ = ln.Close() }
}

func TestCutoverJournalCrashRecoveryBusyPtyAndSafeRollback(t *testing.T) {
	ctx := context.Background()
	base := makeShortTestDir(t, "gp6-jrn-")
	t.Setenv("HOME", base)
	t.Setenv("APPDATA", base)

	// --- 1. Busy source PTY daemon (`retiring: false`) must abort cutover BEFORE touching source identity! ---
	srcBusy := filepath.Join(base, "src-busy")
	candBusy := filepath.Join(base, "cand-busy")
	origBusyIdent, _ := seedRealisticOrcaSourceRoot(t, srcBusy)
	_, closeBusy := startInProcessMockStockPtyDaemon(t, srcBusy, 65, true)
	defer closeBusy()

	_, err := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            srcBusy,
		CandidateRoot:         candBusy,
		RequireExclusiveFence: true,
		ConfirmCutover:        true,
	})
	if !errors.Is(err, profile.ErrSourcePtyBusy) {
		t.Fatalf("expected ErrSourcePtyBusy when source PTY has active shells, got %v", err)
	}
	afterBusyPub, _, _ := paired.ReadExistingHostPublicKeyB64(srcBusy)
	if afterBusyPub != origBusyIdent.PublicKeyB64 {
		t.Fatal("source host identity was modified despite busy PTY refusal!")
	}
	closeBusy()

	// --- 1a-2. Busy source PTY daemon WITH MISSING `.pid` file (`ENOENT`) MUST STILL FAIL CLOSED via live socket/pipe! ---
	srcMissingPid := filepath.Join(base, "src-missing-pid")
	candMissingPid := filepath.Join(base, "cand-missing-pid")
	seedRealisticOrcaSourceRoot(t, srcMissingPid)
	_, closeMissingPid := startInProcessMockStockPtyDaemon(t, srcMissingPid, 65, true)
	_ = os.Remove(filepath.Join(srcMissingPid, "daemon", "daemon-v65.pid"))
	_, errMissingPid := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            srcMissingPid,
		CandidateRoot:         candMissingPid,
		RequireExclusiveFence: true,
		ConfirmCutover:        true,
	})
	closeMissingPid()
	if !errors.Is(errMissingPid, profile.ErrSourcePtyBusy) {
		t.Fatalf("expected ErrSourcePtyBusy even when .pid file was deleted on live daemon, got %v", errMissingPid)
	}

	// --- 1b. Live IDLE source PTY daemon subprocess (`retiring: true`) retires via paired control+stream and exits cleanly! ---
	srcIdle := filepath.Join(base, "src-idle")
	candIdle := filepath.Join(base, "cand-idle")
	seedRealisticOrcaSourceRoot(t, srcIdle)
	startSubprocessMockIdlePtyDaemon(t, ctx, srcIdle, 65)

	if _, err := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            srcIdle,
		CandidateRoot:         candIdle,
		RequireExclusiveFence: true,
		ConfirmCutover:        true,
	}); err != nil {
		t.Fatalf("expected live idle PTY daemon to retire cleanly during cutover, got %v", err)
	}
	jIdle, err := profile.ReadCutoverJournal(candIdle)
	if err != nil || jIdle.SourcePtyRetirement.Outcome != "retired_idle" {
		t.Fatalf("expected sourcePtyRetirement.outcome=retired_idle, got %+v err=%v", jIdle, err)
	}

	// --- 2. Crash right between candidate commit and source rotation -> ReconcilePendingCutoverJournal finishes fencing deterministically! ---
	srcCrash := filepath.Join(base, "src-crash")
	candCrash := filepath.Join(base, "cand-crash")
	origCrashIdent, _ := seedRealisticOrcaSourceRoot(t, srcCrash)

	_, crashErr := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            srcCrash,
		CandidateRoot:         candCrash,
		RequireExclusiveFence: true,
		ConfirmCutover:        true,
		FaultAfterCommitBeforeSourceFence: func() error {
			return errors.New("simulated_power_loss_mid_cutover")
		},
	})
	if crashErr == nil || !strings.Contains(crashErr.Error(), "simulated_power_loss_mid_cutover") {
		t.Fatalf("expected injected fault error, got %v", crashErr)
	}
	jMid, err := profile.ReadCutoverJournal(candCrash)
	if err != nil || jMid.State != "source_fencing" {
		t.Fatalf("expected journal in source_fencing state, got %+v err=%v", jMid, err)
	}
	// Before recovery, source still holds original unrotated pubkey!
	if curPub, _, _ := paired.ReadExistingHostPublicKeyB64(srcCrash); curPub != origCrashIdent.PublicKeyB64 {
		t.Fatalf("expected unrotated source before recovery, got %q", curPub)
	}

	// Reboot / restart recovery!
	if err := profile.ReconcilePendingCutoverJournal(ctx, candCrash); err != nil {
		t.Fatalf("ReconcilePendingCutoverJournal failed: %v", err)
	}
	jRec, err := profile.ReadCutoverJournal(candCrash)
	if err != nil || jRec.State != "committed" {
		t.Fatalf("expected journal state=committed after recovery, got %+v err=%v", jRec, err)
	}
	rotPub, _, _ := paired.ReadExistingHostPublicKeyB64(srcCrash)
	if rotPub != jRec.ExpectedRotatedSourcePublicKeyB64 || rotPub == origCrashIdent.PublicKeyB64 {
		t.Fatalf("source pubkey %q != expected journaled rotated key %q", rotPub, jRec.ExpectedRotatedSourcePublicKeyB64)
	}
	if _, sErr := os.Stat(filepath.Join(srcCrash, "account-session.json.enc")); !errors.Is(sErr, os.ErrNotExist) {
		t.Fatal("expected source account-session.json.enc detached after recovery")
	}

	// --- 3. Post-cutover device revoke -> Rollback MUST sync revoke (NEVER resurrecting revoked device/grant)! ---
	srcRev := filepath.Join(base, "src-rev")
	candRev := filepath.Join(base, "cand-rev")
	origRevIdent, devID := seedRealisticOrcaSourceRoot(t, srcRev)
	if _, err := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            srcRev,
		CandidateRoot:         candRev,
		RequireExclusiveFence: true,
		ConfirmCutover:        true,
	}); err != nil {
		t.Fatalf("ImportFromOrcaSource ConfirmCutover: %v", err)
	}

	cat, err := openCandidateCatalog(ctx, candRev, "", RunOptions{ParallelDevSnapshot: true})
	if err != nil {
		t.Fatalf("openCandidateCatalog: %v", err)
	}
	t.Cleanup(func() { _ = cat.Close() })
	ident, _ := paired.LoadOrCreateHostIdentity(candRev)
	reg, _ := paired.LoadDeviceRegistry(candRev)
	srv := &runtimeServer{
		id:       "rt_p6_rev",
		root:     candRev,
		identity: ident,
		registry: reg,
		catalog:  cat,
	}

	// Revoke paired device in Gorca after cutover!
	if _, rpcErr := srv.dispatchLocal(ctx, localrpc.Request{
		ID:     "rev1",
		Method: "pairing.revokeDevice",
		Params: json.RawMessage(`{"deviceId":` + strconvQuote(devID) + `}`),
	}); rpcErr != nil {
		t.Fatalf("pairing.revokeDevice: %v", rpcErr)
	}
	jAfterRev, _ := profile.ReadCutoverJournal(candRev)
	if jAfterRev.PostActivationMutations == 0 {
		t.Fatal("expected postActivationMutations > 0 after pairing.revokeDevice")
	}

	// Execute rollback with an arbitrary wrong `sourceRoot` first: MUST fail closed!
	wrongDir := filepath.Join(base, "wrong-src")
	_ = os.MkdirAll(wrongDir, 0o700)
	if _, wrongErr := srv.dispatchLocal(ctx, localrpc.Request{
		ID:     "rb_wrong",
		Method: "profile.rollbackCutover",
		Params: json.RawMessage(`{"sourceRoot":` + strconvQuote(wrongDir) + `}`),
	}); wrongErr == nil {
		t.Fatal("expected profile.rollbackCutover to reject arbitrary sourceRoot mismatch")
	}

	// Execute rollback via `profile.rollbackCutover`: must succeed because zero workspace edits occurred,
	// AND must carry BOTH relay & push revocations back to `srcRev` instead of restoring the stale pre-revoke backup!
	if _, rpcErr := srv.dispatchLocal(ctx, localrpc.Request{
		ID:     "rb1",
		Method: "profile.rollbackCutover",
		Params: json.RawMessage(`{"sourceRoot":` + strconvQuote(srcRev) + `}`),
	}); rpcErr != nil {
		t.Fatalf("profile.rollbackCutover after revoke failed: %v", rpcErr)
	}

	restoredSrcIdent, _ := paired.LoadOrCreateHostIdentity(srcRev)
	if restoredSrcIdent.PublicKeyB64 != origRevIdent.PublicKeyB64 {
		t.Fatalf("expected original host key restored to source on security-synced rollback")
	}
	restoredSrcReg, err := paired.LoadDeviceRegistry(srcRev)
	if err != nil {
		t.Fatalf("LoadDeviceRegistry(srcRev): %v", err)
	}
	for _, d := range restoredSrcReg.ListSanitizedDevices() {
		if d.DeviceID == devID {
			t.Fatalf("CRITICAL SECURITY REGRESSION: revoked device %s was resurrected on source Orca by rollback!", devID)
		}
	}
	if _, err := os.Stat(filepath.Join(srcRev, paired.RelayRevokeOutboxFileName)); err != nil {
		t.Fatalf("expected relay revoke outbox synced to source Orca on rollback: %v", err)
	}
	if _, err := os.Stat(filepath.Join(srcRev, paired.PushUnregisterOutboxFileName)); err != nil {
		t.Fatalf("expected push unregister outbox synced to source Orca on rollback: %v", err)
	}
	candPostRbPub, _, _ := paired.ReadExistingHostPublicKeyB64(candRev)
	if candPostRbPub == origRevIdent.PublicKeyB64 {
		t.Fatal("candidate Gorca retained transferred source key after rollback!")
	}

	// --- 4. Post-cutover workspace write -> Rollback MUST refuse safely (`ErrRollbackPostCutoverWritesExist`), preserving Go state! ---
	srcWS := filepath.Join(base, "src-ws")
	candWS := filepath.Join(base, "cand-ws")
	seedRealisticOrcaSourceRoot(t, srcWS)
	if _, err := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            srcWS,
		CandidateRoot:         candWS,
		RequireExclusiveFence: true,
		ConfirmCutover:        true,
	}); err != nil {
		t.Fatal(err)
	}
	wsStore, err := profile.OpenCandidateStore(ctx, candWS)
	if err != nil {
		t.Fatal(err)
	}
	_, err = wsStore.MutateDomains(ctx, []string{"settings"}, func(_ map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		return map[string]json.RawMessage{"settings": json.RawMessage(`{"theme":"post-cutover-edit"}`)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rbErr := profile.RollbackSourceCutover(ctx, candWS, srcWS)
	if !errors.Is(rbErr, profile.ErrRollbackPostCutoverWritesExist) {
		t.Fatalf("expected ErrRollbackPostCutoverWritesExist after Go workspace edit, got %v", rbErr)
	}
	// Verify Go workspace edit is 100% preserved!
	rawSaved, _ := wsStore.ReadRawDomain(ctx, "settings")
	if !strings.Contains(string(rawSaved), "post-cutover-edit") {
		t.Fatalf("expected Go workspace state preserved after refused rollback, got %s", string(rawSaved))
	}

	// --- 5. Post-cutover orchestration / sidecar mutation ALSO blocks rollback (`ErrRollbackPostCutoverWritesExist`)! ---
	srcOrch := filepath.Join(base, "src-orch")
	candOrch := filepath.Join(base, "cand-orch")
	seedRealisticOrcaSourceRoot(t, srcOrch)
	if _, err := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            srcOrch,
		CandidateRoot:         candOrch,
		RequireExclusiveFence: true,
		ConfirmCutover:        true,
	}); err != nil {
		t.Fatal(err)
	}
	orchHub := newOrchestrationHub(candOrch)
	orchSrv := &runtimeServer{id: "rt_p6_orch", root: candOrch, orchestration: orchHub}
	if _, rpcErr, handled := orchSrv.dispatchOrchestration(ctx, nil, localrpc.Request{
		ID:     "o1",
		Method: "orchestration.runCreate",
		Params: json.RawMessage(`{"title":"post-cutover run"}`),
	}); !handled || rpcErr != nil {
		t.Fatalf("orchestration.runCreate: handled=%v err=%v", handled, rpcErr)
	}
	if rbOrchErr := profile.RollbackSourceCutover(ctx, candOrch, srcOrch); !errors.Is(rbOrchErr, profile.ErrRollbackPostCutoverWritesExist) {
		t.Fatalf("expected ErrRollbackPostCutoverWritesExist after orchestration mutation, got %v", rbOrchErr)
	}
}

func startSubprocessMockIdlePtyDaemon(t *testing.T, ctx context.Context, sourceRoot string, wireVer int) {
	t.Helper()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperIdlePtyDaemon$")
	cmd.Env = append(os.Environ(),
		"GORCA_HELPER_IDLE_PTY_ROOT="+sourceRoot,
		fmt.Sprintf("GORCA_HELPER_IDLE_PTY_VER=%d", wireVer),
	)
	orcad.HideConsoleWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	sc := bufio.NewScanner(stdout)
	ready := make(chan struct{})
	go func() {
		if sc.Scan() && strings.TrimSpace(sc.Text()) == "READY" {
			close(ready)
		}
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for helper idle PTY daemon subprocess")
	}
}

func TestHelperIdlePtyDaemon(t *testing.T) {
	sourceRoot := os.Getenv("GORCA_HELPER_IDLE_PTY_ROOT")
	if sourceRoot == "" {
		return
	}
	wireVer := 65
	retiredCh, closeFn := startInProcessMockStockPtyDaemon(t, sourceRoot, wireVer, false)
	defer closeFn()
	fmt.Println("READY")
	select {
	case <-retiredCh:
		time.Sleep(30 * time.Millisecond)
		os.Exit(0)
	case <-time.After(15 * time.Second):
		os.Exit(1)
	}
}
