package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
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

func buildDistinctPackagedCompanionDir(
	t *testing.T,
	dir, versionTag string,
) (orcadPath, orcaPath, runtimeSHA, cliSHA string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	orcadName := "gorcad" + ext
	orcaName := "gorca" + ext
	orcadPath = filepath.Join(dir, orcadName)
	orcaPath = filepath.Join(dir, orcaName)

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	const dietTags = "ts_omit_aws,ts_omit_bird,ts_omit_capture,ts_omit_completion,ts_omit_dbus,ts_omit_drive,ts_omit_kube,ts_omit_ssh,ts_omit_synology,ts_omit_tap,ts_omit_wakeonlan,ts_omit_webclient"

	ldOrcad := fmt.Sprintf("-s -w -X github.com/dacsang97/gorca/internal/orcadserver.BuildVersion=%s", versionTag)
	cmdOrcad := exec.Command("go", "build", "-trimpath", "-tags="+dietTags, "-ldflags="+ldOrcad, "-o", orcadPath, "./cmd/gorcad")
	cmdOrcad.Dir = repoRoot
	cmdOrcad.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	orcad.HideConsoleWindow(cmdOrcad)
	if out, bErr := cmdOrcad.CombinedOutput(); bErr != nil {
		t.Fatalf("build distinct orcad (%s): %v\n%s", versionTag, bErr, string(out))
	}

	ldOrca := fmt.Sprintf("-s -w -X github.com/dacsang97/gorca/internal/orcacli.CLIVersion=%s", versionTag)
	cmdOrca := exec.Command("go", "build", "-trimpath", "-ldflags="+ldOrca, "-o", orcaPath, "./cmd/gorca")
	cmdOrca.Dir = repoRoot
	cmdOrca.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	orcad.HideConsoleWindow(cmdOrca)
	if out, bErr := cmdOrca.CombinedOutput(); bErr != nil {
		t.Fatalf("build distinct orca (%s): %v\n%s", versionTag, bErr, string(out))
	}

	noticeBytes, err := os.ReadFile(filepath.Join(repoRoot, "NOTICE"))
	if err != nil {
		noticeBytes = []byte("GOrca Apache-2.0\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "NOTICE"), noticeBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	orcadSig, err := orcad.SignatureInvariantDigestHex(orcadPath)
	if err != nil {
		t.Fatal(err)
	}
	orcaSig, err := orcad.SignatureInvariantDigestHex(orcaPath)
	if err != nil {
		t.Fatal(err)
	}
	noticeSum := sha256.Sum256(noticeBytes)
	man := orcad.NativeOrcadManifest{
		SchemaVersion: 1,
		Target:        runtime.GOOS + "-" + runtime.GOARCH,
		Version:       orcad.GoCandidateVersion,
		Files: map[string]string{
			orcadName: orcadSig,
			orcaName:  orcaSig,
			"NOTICE":  hex.EncodeToString(noticeSum[:]),
		},
	}
	manRaw, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, orcad.NativeManifestFileName), manRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	verified, err := orcad.VerifyPackagedOrcad(dir)
	if err != nil {
		t.Fatalf("VerifyPackagedOrcad(%s): %v", versionTag, err)
	}
	return verified.OrcadBinary, verified.OrcaCLIBinary, verified.RuntimeImageSHA256, verified.CLIImageSHA256
}

func makeMobileWebBundleFixture(t *testing.T, dir, label string) (webRoot, buildID string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	indexBytes := []byte(fmt.Sprintf("<!doctype html><html><head><title>Orca Mobile %s</title></head><body>%s</body></html>\n", label, label))
	if err := os.WriteFile(filepath.Join(dir, "index.html"), indexBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	indexSum := sha256.Sum256(indexBytes)
	buildSum := sha256.Sum256([]byte("mobile-web-build-" + label))
	buildID = hex.EncodeToString(buildSum[:])
	manifest := map[string]any{
		"schemaVersion": 1,
		"buildId":       buildID,
		"assets": []map[string]any{
			{
				"path":       "index.html",
				"sha256":     hex.EncodeToString(indexSum[:]),
				"byteLength": len(indexBytes),
			},
		},
		"catalogs": []any{},
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, buildID
}

func stageRealMobileWebToTemp(t *testing.T, srcDir, dstDir string) error {
	t.Helper()
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rErr := filepath.Rel(srcDir, path)
		if rErr != nil {
			return rErr
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		in, oErr := os.Open(path)
		if oErr != nil {
			return oErr
		}
		defer in.Close()
		out, cErr := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if cErr != nil {
			return cErr
		}
		_, cpErr := io.Copy(out, in)
		closeErr := out.Close()
		if cpErr != nil {
			return cpErr
		}
		return closeErr
	})
}

func readMobileWebManifestBuildID(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return ""
	}
	var m struct {
		BuildID string `json:"buildId"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	return strings.TrimSpace(m.BuildID)
}

func TestPhase6SupervisorUpgradeRollbackMobileWebBuildCLIAndDesktopQuit(t *testing.T) {
	_, _, ptyBin, watcherBin := resolveTestRuntimeBinaries(t)

	base := makeShortTempDir(t, "gp6-upg-")
	t.Setenv("HOME", base)
	t.Setenv("APPDATA", base)
	t.Setenv("ORCA_USER_DATA", filepath.Join(base, "empty-orca"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(base, "empty-orca"))

	// Build two genuinely distinct verified packaged runtime + standalone CLI generations (`incumbent` vs `candidate`).
	incDir := filepath.Join(base, "pkg-incumbent", "gorcad")
	candDir := filepath.Join(base, "pkg-candidate", "gorcad")
	incOrcad, _, incRuntimeSHA, incCLISHA := buildDistinctPackagedCompanionDir(t, incDir, "0.2.1-incumbent")
	candOrcad, _, candRuntimeSHA, candCLISHA := buildDistinctPackagedCompanionDir(t, candDir, "0.2.2-candidate")
	if incRuntimeSHA == candRuntimeSHA || incCLISHA == candCLISHA {
		t.Fatalf("expected distinct incumbent vs candidate digests: runtime=(%s, %s) cli=(%s, %s)",
			incRuntimeSHA, candRuntimeSHA, incCLISHA, candCLISHA)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// Prepare incumbent mobile-web bundle A and candidate mobile-web bundle B (preferring the freshly built
	// `orca-mobile-parity/out/mobile-web` bundle when present alongside this workspace!).
	webRootA, buildIDA := makeMobileWebBundleFixture(t, filepath.Join(base, "web-a"), "incumbent-v1")
	webRootB := ""
	buildIDB := ""
	// Stage real built `mobile-web` into `base/web-b` (outside macOS TCC-protected `~/Documents` so launchd-spawned `orcad` never blocks on TCC!).
	siblingBuiltWeb, _ := filepath.Abs(filepath.Join("..", "..", "..", "orca-mobile-parity", "out", "mobile-web"))
	stagedRealWeb := filepath.Join(base, "web-b")
	if bid := readMobileWebManifestBuildID(siblingBuiltWeb); bid != "" && bid != buildIDA && stageRealMobileWebToTemp(t, siblingBuiltWeb, stagedRealWeb) == nil {
		webRootB = stagedRealWeb
		buildIDB = bid
		t.Logf("using real built mobile-web bundle staged to %s (buildId=%s)", webRootB, buildIDB)
	} else {
		webRootB, buildIDB = makeMobileWebBundleFixture(t, stagedRealWeb, "candidate-v2")
	}

	profileDir := filepath.Join(base, "profile")
	projDir := filepath.Join(base, "proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "hello.txt"), []byte("Phase 6 Cross-Acceptance\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var (
		helperMu  sync.Mutex
		activeWeb = webRootA
		activeGen = "set-incumbent-a"
	)
	makeSupervisor := func(companionPath string) *orcad.Supervisor {
		return orcad.NewSupervisor(orcad.SupervisorOptions{
			UserDataDir:           profileDir,
			GoCompanion:           companionPath,
			RequireSignedManifest: true,
			BindMode:              orcad.BindModeLoopback,
			ResolveHelpers: func(context.Context) (orcad.NativeOrcadBundle, error) {
				helperMu.Lock()
				defer helperMu.Unlock()
				return orcad.NativeOrcadBundle{
					PtyHostBinary:    ptyBin,
					WatcherBinary:    watcherBin,
					WebClientRoot:    activeWeb,
					HelperGeneration: activeGen,
				}, nil
			},
			Probe: func(pctx context.Context, meta *orcad.RuntimeMetadata) error {
				lc, err := orcarpc.NewLocalClientFromMetadata(meta)
				if err != nil {
					return err
				}
				defer lc.Close()
				var st orcarpc.StatusResult
				if err := lc.Call(pctx, "status.get", map[string]any{}, &st); err != nil {
					return err
				}
				if st.RuntimeID != meta.RuntimeID || st.PID != meta.PID {
					return fmt.Errorf("probe identity mismatch: status=(%s,%d) meta=(%s,%d)",
						st.RuntimeID, st.PID, meta.RuntimeID, meta.PID)
				}
				return nil
			},
		})
	}

	// 1. Boot Incumbent Supervisor & verify live PID, RuntimeImageSHA256, standalone `orca` CLI launcher, paired Mobile E2EE v2, & live shell!
	supInc := makeSupervisor(incOrcad)
	defer func() {
		shutCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		_ = supInc.ShutdownRuntime(shutCtx)
		stop()
		killSidecarProcessesForTest(os.Getpid())
	}()

	incInfo, err := supInc.Start(ctx)
	if err != nil {
		t.Fatalf("supInc.Start: %v", err)
	}
	if incInfo.Metadata.RuntimeImageSHA256 != incRuntimeSHA {
		t.Fatalf("incumbent RuntimeImageSHA256 = %q, want %q", incInfo.Metadata.RuntimeImageSHA256, incRuntimeSHA)
	}
	incPID := incInfo.Metadata.PID

	launcherPath := filepath.Join(profileDir, "cli", "gorca-bin", "gorca")
	if runtime.GOOS == "windows" {
		launcherPath += ".exe"
	}
	if _, gotCLISHA := inspectInstalledCLILauncherTarget(launcherPath); gotCLISHA != incCLISHA {
		t.Fatalf("incumbent CLI launcher target SHA = %q, want standalone incumbent CLI %q", gotCLISHA, incCLISHA)
	}

	lcInc, err := orcarpc.NewLocalClientFromMetadata(incInfo.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	defer lcInc.Close()
	if err := lcInc.Call(ctx, "repo.add", map[string]any{"kind": "folder", "path": projDir}, nil); err != nil {
		t.Fatalf("repo.add: %v", err)
	}
	var wtList struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := lcInc.Call(ctx, "worktree.list", map[string]any{}, &wtList); err != nil || len(wtList.Worktrees) == 0 {
		t.Fatalf("worktree.list: %v", err)
	}
	wtID := wtList.Worktrees[0].ID

	offer, err := lcInc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "mobile",
		Address: "127.0.0.1",
	})
	if err != nil || !offer.Available {
		t.Fatalf("CreatePairingOffer: %v", err)
	}
	decodedOffer, err := orcarpc.DecodePairingOffer(offer.PairingURL)
	if err != nil {
		t.Fatal(err)
	}
	pinnedPub, err := orcarpc.DecodeBase64Key32(decodedOffer.PublicKeyB64)
	if err != nil {
		t.Fatal(err)
	}

	dialPairedMobile := func(endpoint string) *orcarpc.WSClient {
		ws := orcarpc.NewWSClient(orcarpc.WSClientConfig{
			Endpoint:         endpoint,
			DeviceToken:      decodedOffer.DeviceToken,
			PinnedDesktopPub: pinnedPub,
			DisableReconnect: true,
		})
		if cErr := ws.Connect(ctx); cErr != nil {
			t.Fatalf("paired Mobile connect(%s): %v", endpoint, cErr)
		}
		return ws
	}

	wsMob1 := dialPairedMobile(decodedOffer.Endpoint)
	defer wsMob1.Close()

	var man1 struct {
		Manifest struct {
			BuildID string `json:"buildId"`
		} `json:"manifest"`
	}
	if err := wsMob1.Call(ctx, "mobileWeb.bundle.manifest", map[string]any{}, &man1); err != nil || man1.Manifest.BuildID != buildIDA {
		t.Fatalf("incumbent mobileWeb.bundle.manifest buildId = %q, want %q (err=%v)", man1.Manifest.BuildID, buildIDA, err)
	}

	shellCmd := "/bin/sh"
	if runtime.GOOS == "windows" {
		shellCmd = "cmd.exe"
	}
	var createdTerm struct {
		Terminal orcarpc.TerminalInfo `json:"terminal"`
	}
	if err := wsMob1.Call(ctx, "terminal.create", map[string]any{
		"worktree": "id:" + wtID,
		"shell":    shellCmd,
		"cols":     90,
		"rows":     26,
	}, &createdTerm); err != nil || createdTerm.Terminal.Handle == "" || createdTerm.Terminal.PID == nil {
		t.Fatalf("terminal.create: %+v err=%v", createdTerm, err)
	}
	termHandle := createdTerm.Terminal.Handle
	origShellPID := *createdTerm.Terminal.PID

	// Record the incumbent detached PTY worker identity (`PID` + `SpawnerExecPath`) before upgrade.
	ptyClientBefore, err := ptyhost.Start(ctx, ptyBin, filepath.Join(profileDir, "native-pty"))
	if err != nil {
		t.Fatalf("ptyhost.Start attach before upgrade: %v", err)
	}
	legacyWorkerIdent := ptyClientBefore.Identity()
	_ = ptyClientBefore.Close()

	sentinel := "P6_SENTINEL_" + rand.Text()[:10]
	setCmd := fmt.Sprintf("GORCA_P6=%s; export GORCA_P6", sentinel)
	echoCmd := func(stage string) string {
		if runtime.GOOS == "windows" {
			return fmt.Sprintf("echo %s_%%GORCA_P6%%", stage)
		}
		return fmt.Sprintf("echo %s_${GORCA_P6}", stage)
	}
	if runtime.GOOS == "windows" {
		setCmd = fmt.Sprintf("set \"GORCA_P6=%s\"", sentinel)
	}
	mustSend(t, ctx, &orcarpc.Client{WS: wsMob1}, termHandle, setCmd)
	mustSend(t, ctx, &orcarpc.Client{WS: wsMob1}, termHandle, echoCmd("INCUMBENT"))
	waitForClientTerminalContains(t, ctx, &orcarpc.Client{WS: wsMob1}, termHandle, "INCUMBENT_"+sentinel)
	_ = wsMob1.Close()
	_ = lcInc.Close()

	// 2. Stage Candidate while Incumbent is running, shut down Incumbent daemon, and StartRuntimeImage(candidate)!
	supCand := makeSupervisor(candOrcad)
	if err := supCand.StagePackagedRuntimeImage(); err != nil {
		t.Fatalf("StagePackagedRuntimeImage(candidate): %v", err)
	}
	if err := supCand.VerifyRuntimeImage(candRuntimeSHA); err != nil {
		t.Fatalf("VerifyRuntimeImage(candidate): %v", err)
	}
	if err := supCand.VerifyRuntimeImage(incRuntimeSHA); err != nil {
		t.Fatalf("VerifyRuntimeImage(incumbent rollback): %v", err)
	}

	helperMu.Lock()
	activeWeb = webRootB
	activeGen = "set-candidate-b"
	helperMu.Unlock()

	if err := supInc.ShutdownRuntime(ctx); err != nil {
		t.Fatalf("supInc.ShutdownRuntime: %v", err)
	}
	candInfo, err := supCand.StartRuntimeImage(ctx, candRuntimeSHA)
	if err != nil {
		t.Fatalf("supCand.StartRuntimeImage: %v", err)
	}
	if candInfo.Metadata.RuntimeImageSHA256 != candRuntimeSHA || candInfo.Metadata.PID == incPID {
		t.Fatalf("candidate metadata mismatch: sha=%s (want %s), pid=%d (incPID=%d)",
			candInfo.Metadata.RuntimeImageSHA256, candRuntimeSHA, candInfo.Metadata.PID, incPID)
	}
	if _, gotCLISHA := inspectInstalledCLILauncherTarget(launcherPath); gotCLISHA != candCLISHA {
		t.Fatalf("candidate CLI launcher target SHA = %q, want standalone candidate CLI %q", gotCLISHA, candCLISHA)
	}

	// Verify standalone `orca status --json` executes against upgraded candidate daemon!
	cliExec := exec.CommandContext(ctx, launcherPath, "status", "--json")
	cliExec.Env = append(os.Environ(), "ORCA_USER_DATA="+profileDir, "ORCA_USER_DATA_PATH="+profileDir)
	orcad.HideConsoleWindow(cliExec)
	if out, cErr := cliExec.CombinedOutput(); cErr != nil || !bytes.Contains(out, []byte(candInfo.Metadata.RuntimeID)) {
		t.Fatalf("installed candidate CLI status --json failed (err=%v):\n%s", cErr, string(out))
	}

	// Verify paired Mobile reconnects WITHOUT re-pairing, sees `buildIDB`, sees surviving shell PID + sentinel,
	// AND exercises Phase 2 UTF-16 `terminal.subscribe` resume + `replayEnd` (`OpMetadata` 12)!
	candWS, ok := candInfo.Metadata.FindTransport("websocket")
	if !ok {
		t.Fatal("candidate metadata missing websocket transport")
	}
	wsMob2 := dialPairedMobile(candWS.Endpoint)
	defer wsMob2.Close()

	var man2 struct {
		Manifest struct {
			BuildID string `json:"buildId"`
		} `json:"manifest"`
	}
	if err := wsMob2.Call(ctx, "mobileWeb.bundle.manifest", map[string]any{}, &man2); err != nil || man2.Manifest.BuildID != buildIDB {
		t.Fatalf("candidate mobileWeb.bundle.manifest buildId = %q, want %q (err=%v)", man2.Manifest.BuildID, buildIDB, err)
	}

	var listAfterUpg struct {
		Terminals []orcarpc.TerminalInfo `json:"terminals"`
	}
	if err := wsMob2.Call(ctx, "terminal.list", map[string]any{"worktree": "id:" + wtID}, &listAfterUpg); err != nil {
		t.Fatalf("terminal.list after upgrade: %v", err)
	}
	var matchedTerm *orcarpc.TerminalInfo
	for i := range listAfterUpg.Terminals {
		if listAfterUpg.Terminals[i].Handle == termHandle {
			matchedTerm = &listAfterUpg.Terminals[i]
			break
		}
	}
	if matchedTerm == nil || matchedTerm.PID == nil || *matchedTerm.PID != origShellPID {
		t.Fatalf("shell PID changed across candidate upgrade: got %+v, want PID %d", matchedTerm, origShellPID)
	}

	ptyClientAfterUpg, err := ptyhost.Start(ctx, ptyBin, filepath.Join(profileDir, "native-pty"))
	if err != nil {
		t.Fatalf("ptyhost.Start attach after upgrade: %v", err)
	}
	afterUpgWorkerIdent := ptyClientAfterUpg.Identity()
	_ = ptyClientAfterUpg.Close()
	if !afterUpgWorkerIdent.SameInstance(legacyWorkerIdent) {
		t.Fatalf("legacy detached PTY worker restarted during daemon upgrade: before=%+v after=%+v", legacyWorkerIdent, afterUpgWorkerIdent)
	}

	// Contrast surviving legacy worker identity against a fresh candidate PTY worker spawned in a clean state dir!
	freshPtyDir := filepath.Join(base, "fresh-candidate-pty")
	freshClient, err := ptyhost.StartWithWorkerExec(ctx, candOrcad, ptyBin, freshPtyDir)
	if err != nil {
		t.Fatalf("connect fresh candidate PTY worker: %v", err)
	}
	freshIdent := freshClient.Identity()
	_, _ = ptyhost.RetireIdle(ctx, freshClient, freshIdent)
	_ = freshClient.Close()
	if freshIdent.PID == legacyWorkerIdent.PID {
		t.Fatalf("fresh candidate worker PID matched legacy worker PID %d", freshIdent.PID)
	}

	// Exercise Phase 2 UTF-16 `terminal.subscribe` -> `terminal.unsubscribe` -> offline output -> resume with `replayEnd: 1`!
	var (
		binMu      sync.Mutex
		termFrames = make(map[uint32][]orcarpc.TerminalStreamFrame)
	)
	wsMob2.SetBinaryHandler(func(raw []byte) {
		f, fErr := orcarpc.DecodeTerminalStreamFrame(raw)
		if fErr != nil {
			return
		}
		cp := f
		cp.Payload = append([]byte(nil), f.Payload...)
		binMu.Lock()
		termFrames[f.StreamID] = append(termFrames[f.StreamID], cp)
		binMu.Unlock()
	})
	subCtx1, cancelSub1 := context.WithCancel(ctx)
	subCh1, err := wsMob2.Subscribe(subCtx1, "terminal.subscribe", map[string]any{
		"terminal": termHandle,
		"cols":     90,
		"rows":     26,
		"client":   map[string]any{"id": "mob-p6", "kind": "mobile", "cols": 90, "rows": 26},
		"capabilities": map[string]any{
			"terminalBinaryStream": 1,
			"outputAck":            1,
			"replayEnd":            1,
		},
	})
	if err != nil {
		t.Fatalf("terminal.subscribe 1: %v", err)
	}
	var stream1ID uint32
	var stream1Token string
	for raw := range subCh1 {
		var ev struct {
			Type        string `json:"type"`
			StreamID    uint32 `json:"streamId"`
			StreamToken string `json:"streamToken"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.Type == "subscribed" {
			stream1ID = ev.StreamID
			stream1Token = ev.StreamToken
			break
		}
	}
	cancelSub1()
	if stream1ID == 0 || stream1Token == "" {
		t.Fatalf("missing streamId/streamToken on initial subscribe: id=%d tok=%q", stream1ID, stream1Token)
	}
	_ = wsMob2.Call(ctx, "terminal.unsubscribe", map[string]any{
		"terminal": termHandle,
		"streamId": stream1ID,
		"client":   map[string]any{"id": "mob-p6"},
	}, nil)

	binMu.Lock()
	var units1 uint64
	for _, f := range termFrames[stream1ID] {
		if f.Opcode == orcarpc.OpOutput {
			units1 += uint64(len(utf16.Encode([]rune(string(f.Payload)))))
		}
	}
	binMu.Unlock()

	mustSend(t, ctx, &orcarpc.Client{WS: wsMob2}, termHandle, echoCmd("CANDIDATE"))
	waitForClientTerminalContains(t, ctx, &orcarpc.Client{WS: wsMob2}, termHandle, "CANDIDATE_"+sentinel)

	subCtx2, cancelSub2 := context.WithCancel(ctx)
	defer cancelSub2()
	subCh2, err := wsMob2.Subscribe(subCtx2, "terminal.subscribe", map[string]any{
		"terminal": termHandle,
		"cols":     90,
		"rows":     26,
		"client":   map[string]any{"id": "mob-p6", "kind": "mobile", "cols": 90, "rows": 26},
		"resume":   map[string]any{"streamToken": stream1Token, "units": units1},
		"capabilities": map[string]any{
			"terminalBinaryStream": 1,
			"outputAck":            1,
			"replayEnd":            1,
		},
	})
	if err != nil {
		t.Fatalf("terminal.subscribe resume: %v", err)
	}
	var stream2ID uint32
	var resumedOK, replayEndFlag bool
	for raw := range subCh2 {
		var ev struct {
			Type      string `json:"type"`
			StreamID  uint32 `json:"streamId"`
			Resumed   bool   `json:"resumed"`
			ReplayEnd bool   `json:"replayEnd"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.Type == "subscribed" {
			stream2ID = ev.StreamID
			resumedOK = ev.Resumed
			replayEndFlag = ev.ReplayEnd
			break
		}
	}
	if !resumedOK || !replayEndFlag || stream2ID == 0 {
		t.Fatalf("expected resumed=true replayEnd=true on candidate subscribe, got resumed=%v replayEnd=%v id=%d",
			resumedOK, replayEndFlag, stream2ID)
	}
	gotBarrier := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !gotBarrier {
		binMu.Lock()
		for _, f := range termFrames[stream2ID] {
			if f.Opcode == orcarpc.OpMetadata && bytes.Contains(f.Payload, []byte(`"replayEnd":true`)) {
				gotBarrier = true
				break
			}
		}
		binMu.Unlock()
		if !gotBarrier {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !gotBarrier {
		t.Fatal("missing OpMetadata replayEnd barrier frame on resumed candidate stream")
	}
	_ = wsMob2.Close()

	// 3. Roll back from Candidate to Incumbent (`supCand.StartRuntimeImage(ctx, incRuntimeSHA)`)!
	helperMu.Lock()
	activeWeb = webRootA
	activeGen = "set-incumbent-a"
	helperMu.Unlock()

	if err := supCand.ShutdownRuntime(ctx); err != nil {
		t.Fatalf("supCand.ShutdownRuntime before rollback: %v", err)
	}
	rbInfo, err := supCand.StartRuntimeImage(ctx, incRuntimeSHA)
	if err != nil {
		t.Fatalf("rollback StartRuntimeImage(incumbent): %v", err)
	}
	if rbInfo.Metadata.RuntimeImageSHA256 != incRuntimeSHA || rbInfo.Metadata.PID == candInfo.Metadata.PID {
		t.Fatalf("rollback metadata mismatch: sha=%s (want %s) pid=%d",
			rbInfo.Metadata.RuntimeImageSHA256, incRuntimeSHA, rbInfo.Metadata.PID)
	}
	if _, gotCLISHA := inspectInstalledCLILauncherTarget(launcherPath); gotCLISHA != incCLISHA {
		t.Fatalf("rolled-back CLI launcher SHA = %q, want incumbent CLI %q", gotCLISHA, incCLISHA)
	}

	rbWS, ok := rbInfo.Metadata.FindTransport("websocket")
	if !ok {
		t.Fatal("rollback metadata missing websocket transport")
	}
	wsMob3 := dialPairedMobile(rbWS.Endpoint)
	defer wsMob3.Close()

	var man3 struct {
		Manifest struct {
			BuildID string `json:"buildId"`
		} `json:"manifest"`
	}
	if err := wsMob3.Call(ctx, "mobileWeb.bundle.manifest", map[string]any{}, &man3); err != nil || man3.Manifest.BuildID != buildIDA {
		t.Fatalf("rolled-back mobileWeb.bundle.manifest buildId = %q, want %q (err=%v)", man3.Manifest.BuildID, buildIDA, err)
	}

	// Confirm original shell PID + in-memory env var survived both upgrade AND rollback!
	mustSend(t, ctx, &orcarpc.Client{WS: wsMob3}, termHandle, echoCmd("ROLLBACK"))
	waitForClientTerminalContains(t, ctx, &orcarpc.Client{WS: wsMob3}, termHandle, "ROLLBACK_"+sentinel)

	// 4. Attach browser host -> verify `browser.screencast.v1` true -> simulate Desktop Quit -> verify browser revoked while terminal & files continue!
	lcRB, err := orcarpc.NewLocalClientFromMetadata(rbInfo.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	defer lcRB.Close()
	var attached struct {
		HostSessionID string `json:"hostSessionId"`
	}
	if err := lcRB.Call(ctx, "gorca.browserHost.attach", map[string]any{}, &attached); err != nil || attached.HostSessionID == "" {
		t.Fatalf("gorca.browserHost.attach on rolled-back runtime: %v", err)
	}
	var stWithDesktop orcarpc.StatusResult
	if err := wsMob3.Call(ctx, "status.get", map[string]any{}, &stWithDesktop); err != nil ||
		!slices.Contains(stWithDesktop.Capabilities, "browser.screencast.v1") || stWithDesktop.DesktopWindowStatus != "ready" {
		t.Fatalf("expected browser.screencast.v1 when desktop attached, got %+v err=%v", stWithDesktop, err)
	}

	// Simulate GOrca Desktop Quit (`detach` + `supCand.Stop()` leaving daemon alive!).
	if err := lcRB.Call(ctx, "gorca.browserHost.detach", map[string]any{"hostSessionId": attached.HostSessionID}, nil); err != nil {
		t.Fatalf("gorca.browserHost.detach: %v", err)
	}
	_ = supCand.Stop()

	var stAfterDesktopQuit orcarpc.StatusResult
	if err := wsMob3.Call(ctx, "status.get", map[string]any{}, &stAfterDesktopQuit); err != nil {
		t.Fatalf("status.get after Desktop Quit: %v", err)
	}
	if slices.Contains(stAfterDesktopQuit.Capabilities, "browser.screencast.v1") || stAfterDesktopQuit.DesktopWindowStatus != "unavailable" {
		t.Fatalf("browser.screencast.v1 remained advertised after Desktop Quit: %+v", stAfterDesktopQuit)
	}
	if err := wsMob3.Call(ctx, "browser.tabCreate", map[string]any{
		"worktree": "id:" + wtID,
		"url":      "http://127.0.0.1:3000",
	}, nil); err == nil || !strings.Contains(err.Error(), "browser_unavailable") {
		t.Fatalf("expected browser_unavailable after Desktop Quit, got %v", err)
	}

	var fileRead orcarpc.FileReadResult
	if err := wsMob3.Call(ctx, "files.read", map[string]any{
		"worktree":     "id:" + wtID,
		"relativePath": "hello.txt",
	}, &fileRead); err != nil || !strings.Contains(fileRead.Content, "Phase 6 Cross-Acceptance") {
		t.Fatalf("files.read failed after Desktop Quit: %+v err=%v", fileRead, err)
	}

	_ = supCand.ShutdownRuntime(ctx)
}
