package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func copyFileMode(t *testing.T, src, dst string, mode os.FileMode) string {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open %s: %v", src, err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		t.Fatalf("create %s: %v", dst, err)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	_ = out.Close()
	_ = os.Chmod(dst, mode)
	return hex.EncodeToString(h.Sum(nil))
}

func copyFileAndSigHash(t *testing.T, src, dst string, mode os.FileMode) string {
	t.Helper()
	copyFileMode(t, src, dst, mode)
	sigSHA, err := orcad.SignatureInvariantDigestHex(dst)
	if err != nil {
		t.Fatalf("SignatureInvariantDigestHex(%s): %v", dst, err)
	}
	return sigSHA
}

func stageVerifiedNativeBundle(t *testing.T, resRoot string) orcad.NativeOrcadBundle {
	t.Helper()
	orcadBin, orcaBin, ptyBin, watcherBin := resolveTestRuntimeBinaries(t)
	orcadDir := filepath.Join(resRoot, "orcad")
	if err := os.MkdirAll(orcadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	files := map[string]string{
		"orcad" + ext:              copyFileAndSigHash(t, orcadBin, filepath.Join(orcadDir, "orcad"+ext), 0o755),
		"orca" + ext:               copyFileAndSigHash(t, orcaBin, filepath.Join(orcadDir, "orca"+ext), 0o755),
		"orca-terminal-host" + ext: copyFileAndSigHash(t, ptyBin, filepath.Join(orcadDir, "orca-terminal-host"+ext), 0o755),
		"orca-sidecar" + ext:       copyFileAndSigHash(t, watcherBin, filepath.Join(orcadDir, "orca-sidecar"+ext), 0o755),
	}
	man := orcad.NativeOrcadManifest{
		SchemaVersion: 1,
		Target:        runtime.GOOS + "-" + runtime.GOARCH,
		Version:       orcad.GoCandidateVersion,
		Files:         files,
	}
	manRaw, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(orcadDir, orcad.NativeManifestFileName), manRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	verified, err := orcad.ResolveBundledNativeOrcad(true, resRoot)
	if err != nil {
		t.Fatalf("ResolveBundledNativeOrcad failed: %v", err)
	}
	return verified
}

// TestPackagedCutoverZeroRepairingUIQuitSurvivalAndNodeFreeTree exercises the full
// packaged supervisor + confirmed cutover contract end-to-end:
//  1. Verified SHA-256-sealed native bundle (`orcad` + `orca` + `orca-terminal-host` + `orca-sidecar`, zero Node/Bun).
//  2. Confirmed cutover from a realistic SQLite v3 installed-Orca profile preserving local workspaces, tabs,
//     outgoing Remote Orca Servers + saved `pairedPortForwards`, AND incoming paired Desktop + Mobile devices!
//  3. Pre-existing paired Desktop & Mobile clients reconnect immediately over E2EE v2 WITHOUT re-pairing,
//     while source Orca's rotated identity cannot impersonate Gorca.
//  4. Quitting MyGo UI (`Supervisor.Stop()`) leaves Go `orcad`, active Rust PTY shells, and paired Mobile/Desktop live!
//     Replacing the packaged binary and reopening the UI leaves the runtime PID unchanged.
//  5. Native profile-scoped `orca` CLI invoked inside the live shell PTY talks to Go `orcad`, and process-tree audit
//     confirms zero `node`/`bun`/`electron` processes!
func TestPackagedCutoverZeroRepairingUIQuitSurvivalAndNodeFreeTree(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	base := makeShortTempDir(t, "gp6-e2e-")
	t.Setenv("HOME", base)
	t.Setenv("APPDATA", base)
	t.Setenv("ORCA_USER_DATA", filepath.Join(base, "empty"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(base, "empty"))
	resRoot := filepath.Join(base, "bundle-resources")
	bundle := stageVerifiedNativeBundle(t, resRoot)

	// 1. Start a remote Go `orcad` acting as a saved outgoing Remote Orca Server + local TCP echo service on that remote!
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	echoPort := echoLn.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, aErr := echoLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	remoteProfile := filepath.Join(base, "remote-srv")
	remCmd, remReady, remMeta, remWait := startGoOrcadProcess(
		t, bundle.OrcadBinary, bundle.PtyHostBinary, bundle.WatcherBinary, remoteProfile,
		"-orca-cli", bundle.OrcaCLIBinary,
		"--bind", "127.0.0.1",
	)
	defer stopGoOrcadProcess(t, remoteProfile, remCmd, remWait)
	remLocal, err := orcarpc.NewLocalClientFromMetadata(remMeta)
	if err != nil {
		t.Fatal(err)
	}
	remOffer, err := remLocal.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "runtime",
		Address: "127.0.0.1",
		Reach:   "this-computer",
	})
	if err != nil || !remOffer.Available {
		t.Fatalf("remote CreatePairingOffer: %v", err)
	}
	remParsedCode := mustDecodeOfferCodeJSON(t, remOffer.PairingURL)
	remPubB64 := fmt.Sprint(remParsedCode["publicKeyB64"])

	// 2. Seed realistic installed-Orca source root (`srcOrca`) with SQLite v3 DB + local repo + saved tabs + outgoing remote + incoming paired Desktop & Mobile!
	localRepo := filepath.Join(base, "local-repo")
	_ = os.MkdirAll(localRepo, 0o755)
	runGitIn(t, ctx, localRepo, "init")
	_ = os.WriteFile(filepath.Join(localRepo, "README.md"), []byte("# Cutover Repo\n"), 0o644)
	runGitIn(t, ctx, localRepo, "config", "user.email", "p6@gorca.dev")
	runGitIn(t, ctx, localRepo, "config", "user.name", "P6")
	runGitIn(t, ctx, localRepo, "add", "README.md")
	runGitIn(t, ctx, localRepo, "commit", "-m", "init")

	srcOrca := filepath.Join(base, "src-orca")
	_ = os.MkdirAll(filepath.Join(srcOrca, "profiles", "local-default"), 0o700)
	_ = os.WriteFile(filepath.Join(srcOrca, "orca-profile-index.json"), []byte(`{"schemaVersion":1,"activeProfileId":"local-default","profiles":[{"id":"local-default","name":"Personal","kind":"local","createdAt":1700000000000,"updatedAt":1700000000000,"lastOpenedAt":1700000000000,"avatar":{"kind":"initials","initials":"P","color":"neutral"}}]}`), 0o600)
	_ = os.WriteFile(filepath.Join(srcOrca, "profiles", "local-default", "profile-state.db.authority"), []byte("{}\n"), 0o600)
	_ = os.WriteFile(filepath.Join(srcOrca, "account-session.json.enc"), []byte("cloud-session-cipher"), 0o600)

	// Pick an ephemeral free TCP port for fallback-port preservation across cutover!
	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cutoverPort := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()
	_ = os.WriteFile(filepath.Join(srcOrca, paired.FallbackPortFileName), []byte(fmt.Sprintf(`{"port":%d}`, cutoverPort)), 0o600)

	localForwardPortLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	localForwardPort := localForwardPortLn.Addr().(*net.TCPAddr).Port
	_ = localForwardPortLn.Close()

	dbPath := filepath.Join(srcOrca, "profiles", "local-default", "profile-state.db")
	srcDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	reposJSON, _ := json.Marshal([]map[string]any{{
		"id":              "repo_cutover_1",
		"path":            localRepo,
		"displayName":     "local-repo",
		"badgeColor":      "#22c55e",
		"addedAt":         1700000000000,
		"kind":            "git",
		"executionHostId": "local",
	}})
	pfDomainJSON, _ := json.Marshal(map[string]orcarpc.SavedEnvironmentPortForwards{
		"env_rem_1": {
			HostKeyFingerprint: orcarpc.HostKeyFingerprint(remPubB64),
			Forwards: []orcarpc.PortForwardSpec{{
				LocalPort:  localForwardPort,
				RemoteHost: "127.0.0.1",
				RemotePort: echoPort,
				Label:      "echo",
			}},
		},
	})
	hashStr := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	_, err = srcDB.Exec(`
		PRAGMA user_version = 3;
		CREATE TABLE profile_state_meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);
		CREATE TABLE profile_state_documents (
			domain TEXT PRIMARY KEY NOT NULL, payload TEXT NOT NULL,
			domain_version INTEGER NOT NULL, revision INTEGER NOT NULL,
			updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL
		);
		CREATE TABLE profile_state_automation_runs_meta (
			domain TEXT PRIMARY KEY NOT NULL, presence TEXT NOT NULL,
			domain_version INTEGER NOT NULL, revision INTEGER NOT NULL,
			updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL
		);
		CREATE TABLE profile_state_automation_runs (
			run_id TEXT PRIMARY KEY NOT NULL, ordinal INTEGER NOT NULL,
			payload TEXT NOT NULL, content_hash TEXT NOT NULL,
			revision INTEGER NOT NULL, updated_at INTEGER NOT NULL
		);
		INSERT INTO profile_state_meta(key, value) VALUES ('profile_id', 'local-default'), ('revision', '5');
	`)
	if err != nil {
		_ = srcDB.Close()
		t.Fatalf("seed source sqlite db: %v", err)
	}
	for dom, payload := range map[string]string{
		"repos":                     string(reposJSON),
		"projects":                  `[]`,
		"projectHostSetups":         `[]`,
		"projectGroups":             `[]`,
		"folderWorkspaces":          `[]`,
		"worktreeMeta":              `{}`,
		"workspaceSession":          `{}`,
		"workspaceSessionsByHostId": `{}`,
		"remoteLayoutSnapshots":     `{}`,
		"settings":                  `{"theme":"dark"}`,
		"pairedPortForwards":        string(pfDomainJSON),
	} {
		if _, iErr := srcDB.Exec(
			`INSERT INTO profile_state_documents(domain, payload, domain_version, revision, updated_at, content_hash) VALUES (?, ?, 1, 5, 1700000000000, ?)`,
			dom, payload, hashStr(payload),
		); iErr != nil {
			_ = srcDB.Close()
			t.Fatalf("insert %s: %v", dom, iErr)
		}
	}
	_ = srcDB.Close()
	srcDBBeforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	// Outgoing saved remote catalog in source Orca
	envDoc, _ := json.Marshal(map[string]any{
		"version": 1,
		"environments": []map[string]any{{
			"id":                  "env_rem_1",
			"name":                "RemoteMacBox",
			"source":              "manual",
			"pairedDeviceId":      remParsedCode["pairedDeviceId"],
			"createdAt":           1700000000000,
			"pairingRevision":     1,
			"preferredEndpointId": "ep_1",
			"endpoints": []map[string]any{{
				"id":           "ep_1",
				"kind":         "websocket",
				"endpoint":     remReady.Endpoint,
				"deviceToken":  remParsedCode["deviceToken"],
				"publicKeyB64": remPubB64,
			}},
		}},
	})
	sidecarDoc, _ := json.Marshal(map[string]any{
		"version": 1,
		"entries": map[string]any{
			"env_rem_1": map[string]any{
				"binding": map[string]any{
					"createdAt":           1700000000000,
					"pairingRevision":     1,
					"preferredEndpointId": "ep_1",
				},
			},
		},
	})
	_ = os.WriteFile(filepath.Join(srcOrca, "orca-environments.json"), envDoc, 0o600)
	_ = os.WriteFile(filepath.Join(srcOrca, "orca-environment-sidecar.json"), sidecarDoc, 0o600)

	// Incoming paired Desktop + Mobile devices on source Orca BEFORE cutover!
	origSrcIdent, err := paired.LoadOrCreateHostIdentity(srcOrca)
	if err != nil {
		t.Fatal(err)
	}
	srcReg, err := paired.LoadDeviceRegistry(srcOrca)
	if err != nil {
		t.Fatal(err)
	}
	endpointStr := fmt.Sprintf("ws://127.0.0.1:%d", cutoverPort)
	deskOffer, err := srcReg.CreateOffer(paired.CreateOfferRequest{Scope: "runtime", Reach: "this-computer"}, endpointStr, origSrcIdent.PublicKeyB64, &origSrcIdent.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	mobOffer, err := srcReg.CreateOffer(paired.CreateOfferRequest{Scope: "mobile", Reach: "this-computer"}, endpointStr, origSrcIdent.PublicKeyB64, &origSrcIdent.Descriptor)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Launch packaged Gorca Supervisor (detached Go `orcad`, `RequireSignedManifest: true`) and execute confirmed cutover!
	candRoot := filepath.Join(base, "gorca-orcad-profile")
	t.Setenv("ORCA_USER_DATA", srcOrca)
	t.Setenv("ORCA_USER_DATA_PATH", srcOrca)

	// Perform confirmed cutover into `candRoot` BEFORE starting the listener!
	if _, err := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            srcOrca,
		CandidateRoot:         candRoot,
		RequireExclusiveFence: true,
		ConfirmCutover:        true,
	}); err != nil {
		t.Fatalf("ImportFromOrcaSource ConfirmCutover: %v", err)
	}

	// Verify 100% of source Orca's `profile-state.db` bytes are untouched AND source host identity rotated!
	srcDBAfterBytes, err := os.ReadFile(dbPath)
	if err != nil || !bytes.Equal(srcDBBeforeBytes, srcDBAfterBytes) {
		t.Fatal("source Orca profile-state.db was mutated during cutover!")
	}
	rotatedSrcPub, _, _ := paired.ReadExistingHostPublicKeyB64(srcOrca)
	if rotatedSrcPub == origSrcIdent.PublicKeyB64 {
		t.Fatal("source Orca host identity was not rotated on cutover!")
	}

	opts := orcad.SupervisorOptions{
		UserDataDir:           candRoot,
		RequireSignedManifest: true,
		GoCompanion:           bundle.OrcadBinary,
		ResolveHelpers: func(context.Context) (orcad.NativeOrcadBundle, error) {
			return orcad.NativeOrcadBundle{
				PtyHostBinary:    bundle.PtyHostBinary,
				WatcherBinary:    bundle.WatcherBinary,
				HelperGeneration: "test",
			}, nil
		},
		ResourceDirs:   []string{resRoot},
		BindMode:       orcad.BindModeLoopback,
		StartupTimeout: 20 * time.Second,
		Probe: func(pctx context.Context, meta *orcad.RuntimeMetadata) error {
			lc, lErr := orcarpc.NewLocalClientFromMetadata(meta)
			if lErr != nil {
				return lErr
			}
			var st orcarpc.StatusResult
			return lc.Call(pctx, "status.get", map[string]any{}, &st)
		},
		Logger: t.Logf,
	}
	sup := orcad.NewSupervisor(opts)
	rtInfo, err := sup.Start(ctx)
	if err != nil {
		t.Fatalf("Supervisor.Start packaged native bundle failed: %v", err)
	}
	defer func() { _ = sup.ShutdownRuntime(context.Background()) }()

	// 4. Verify BOTH pre-existing paired Desktop AND paired Mobile clients connect to Gorca WITHOUT re-pairing!
	wsDesktop := dialWSFromPairingOffer(t, ctx, deskOffer.PairingURL)
	defer wsDesktop.Close()
	wsMobile := dialWSFromPairingOffer(t, ctx, mobOffer.PairingURL)
	defer wsMobile.Close()

	var wtRes struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := wsDesktop.Call(ctx, "worktree.list", map[string]any{}, &wtRes); err != nil || len(wtRes.Worktrees) == 0 {
		t.Fatalf("paired Desktop worktree.list after cutover failed: %v (%+v)", err, wtRes)
	}
	wtID := wtRes.Worktrees[0].ID

	var mobStatus orcarpc.StatusResult
	if err := wsMobile.Call(ctx, "status.get", map[string]any{}, &mobStatus); err != nil || mobStatus.DeviceScope != "mobile" {
		t.Fatalf("paired Mobile status.get after cutover failed: %v (%+v)", err, mobStatus)
	}

	// 5. Verify outgoing saved Remote Orca Server + saved `pairedPortForwards` work immediately without re-entering access link!
	catOut, err := orcarpc.ReadSavedRemoteCatalog(candRoot)
	if err != nil {
		t.Fatalf("ReadSavedRemoteCatalog: %v", err)
	}
	resolvedRem, err := catOut.Resolve("env_rem_1")
	if err != nil {
		t.Fatalf("Resolve env_rem_1: %v", err)
	}
	remClient, err := catOut.Connect(ctx, "env_rem_1", orcarpc.ConnectOptions{
		CredentialDir: filepath.Join(base, "ui-cred"),
	})
	if err != nil {
		t.Fatalf("outgoing saved remote Connect failed: %v", err)
	}
	defer remClient.Close()

	candStore, err := profile.OpenCandidateStore(ctx, candRoot)
	if err != nil {
		t.Fatal(err)
	}
	rawPF, _ := candStore.ReadRawDomain(ctx, "pairedPortForwards")
	pfSess, err := orcarpc.RestoreSavedPortForwards(ctx, resolvedRem, remClient.Capabilities, rawPF)
	if err != nil {
		t.Fatalf("RestoreSavedPortForwards: %v", err)
	}
	defer pfSess.Close()

	pfConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localForwardPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial restored port forward: %v", err)
	}
	_, _ = pfConn.Write([]byte("hello-p6-tunnel"))
	buf := make([]byte, 15)
	if _, err := io.ReadFull(pfConn, buf); err != nil || string(buf) != "hello-p6-tunnel" {
		t.Fatalf("unexpected port forward echo: %q err=%v", string(buf), err)
	}
	_ = pfConn.Close()

	// 6. Create a live Rust PTY shell, THEN call `sup.Stop()` (simulating quitting MyGo UI!),
	//    and prove Go `orcad`, Rust PTY, paired Mobile/Desktop, AND native `orca` CLI inside the shell stay 100% ALIVE!
	shellCmd := "/bin/zsh"
	if runtime.GOOS == "windows" {
		shellCmd = "powershell.exe"
	} else if _, err := os.Stat(shellCmd); err != nil {
		shellCmd = "/bin/sh"
	}
	var createTerm struct {
		Terminal orcarpc.TerminalInfo `json:"terminal"`
	}
	if err := wsDesktop.Call(ctx, "terminal.create", map[string]any{
		"worktree": wtID,
		"shell":    shellCmd,
		"cols":     100,
		"rows":     25,
	}, &createTerm); err != nil {
		t.Fatalf("terminal.create: %v", err)
	}
	owner, err := orcarpc.NewLocalClientFromMetadata(rtInfo.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	requireUpdateBusy(t, ctx, owner, "terminal")

	// Close the desktop UI, then move its runtime payload like an installer replacing the app.
	if err := sup.Stop(); err != nil {
		t.Fatalf("sup.Stop: %v", err)
	}
	previousBundle := bundle.OrcadBinary + ".previous"
	if err := os.Rename(bundle.OrcadBinary, previousBundle); err != nil {
		t.Fatalf("replace packaged runtime while it owns a live terminal: %v", err)
	}
	if err := sup.StagePackagedRuntimeImage(); err == nil {
		t.Fatal("preflight accepted a missing replacement runtime")
	}

	// Paired Mobile & Desktop must STILL work while MyGo UI is completely closed!
	if err := wsMobile.Call(ctx, "status.get", map[string]any{}, &mobStatus); err != nil {
		t.Fatalf("paired Mobile lost connection when MyGo UI quit: %v", err)
	}
	cliOutFile := filepath.Join(base, "p6-cli-out.json")
	var lineToSend string
	if runtime.GOOS == "windows" {
		lineToSend = fmt.Sprintf("orca status --json | Out-File -Encoding utf8 '%s'\r", cliOutFile)
	} else {
		lineToSend = fmt.Sprintf("orca status --json > %q\r", cliOutFile)
	}
	time.Sleep(300 * time.Millisecond)
	if err := wsDesktop.Call(ctx, "terminal.send", map[string]any{
		"terminal": createTerm.Terminal.Handle,
		"text":     lineToSend,
	}, nil); err != nil {
		t.Fatalf("terminal.send after UI quit: %v", err)
	}
	waitCLI := time.Now().Add(15 * time.Second)
	for time.Now().Before(waitCLI) {
		if b, rErr := os.ReadFile(cliOutFile); rErr == nil && strings.Contains(string(b), rtInfo.Metadata.RuntimeID) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	cliBytes, err := os.ReadFile(cliOutFile)
	if err != nil || !strings.Contains(string(cliBytes), rtInfo.Metadata.RuntimeID) {
		t.Fatalf("native orca CLI inside shell did not report live runtime %s after UI quit: %q (%v)", rtInfo.Metadata.RuntimeID, string(cliBytes), err)
	}
	copyFileMode(t, previousBundle, bundle.OrcadBinary, 0o755)
	if _, err := orcad.VerifyPackagedOrcad(bundle.Dir); err != nil {
		t.Fatalf("verify replacement bundle: %v", err)
	}
	if reopened, err := orcad.NewSupervisor(opts).Start(ctx); err != nil || reopened.PID != rtInfo.PID || reopened.Metadata.RuntimeID != rtInfo.Metadata.RuntimeID {
		t.Fatalf("reopened desktop did not reattach to the same live runtime: %+v (%v)", reopened, err)
	}

	// 7. Process-tree audit: verify running Go `orcad` PID has ZERO `node`, `bun`, or `electron` children!
	assertZeroNodeBunElectronChildren(t, ctx, rtInfo.PID)

	if err := wsDesktop.Call(ctx, "terminal.close", map[string]any{"terminal": createTerm.Terminal.Handle}, nil); err != nil {
		t.Fatal(err)
	}
	restartCtx, cancelRestart := context.WithTimeout(ctx, 8*time.Second)
	defer cancelRestart()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := owner.Call(restartCtx, "gorca.update.restartIfIdle", nil, nil)
		if err == nil {
			break
		}
		var rpcErr *orcarpc.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != "update_busy" {
			t.Fatal(err)
		}
		select {
		case <-restartCtx.Done():
			t.Fatalf("idle restart was not accepted after closing the terminal: %v", err)
		case <-ticker.C:
		}
	}
	for orcad.IsSameLiveProcess(rtInfo.PID, rtInfo.Metadata.StartedAt) {
		select {
		case <-restartCtx.Done():
			t.Fatal("incumbent did not exit")
		case <-ticker.C:
		}
	}
	if err := os.Remove(bundle.OrcadBinary); err != nil {
		t.Fatal(err)
	}
	restored, err := sup.StartRuntimeImage(ctx, rtInfo.Metadata.RuntimeImageSHA256)
	if err != nil {
		t.Fatalf("cached incumbent could not start without a valid replacement bundle: %v", err)
	}
	if restored.Metadata.RuntimeID == rtInfo.Metadata.RuntimeID || restored.Metadata.RuntimeImageSHA256 != rtInfo.Metadata.RuntimeImageSHA256 {
		t.Fatalf("rollback did not start the incumbent executable as a new runtime: runtime=%q image=%q", restored.Metadata.RuntimeID, restored.Metadata.RuntimeImageSHA256)
	}
}

// TestRealChildProcessSupervisorExitAndDeferredFirstBootCutoverRebind proves:
//  1. When a real MyGo UI child process calls `Supervisor.Start(ctx)` (`BindModeAuto`) and then terminates
//     via `os.Exit(0)`, the detached Go `orcad` survives with ZERO `SIGPIPE` / pipe coupling!
//  2. On first packaged boot when an installed Orca profile exists, `orcad` starts in `migrationRequired: true`
//     on an ephemeral loopback port (NOT silently committing `ConfirmCutover: false`, and NOT grabbing source's port yet).
//  3. Invoking `profile.runImport(confirmCutover: true)` performs the full continuity cutover AND dynamically rebinds
//     `orcad` onto source Orca's port so pre-paired Mobile/Desktop clients connect immediately with zero re-pairing!
//  4. Invoking `profile.rollbackCutover` restores source Orca AND releases source Orca's port immediately!
func TestRealChildProcessSupervisorExitAndDeferredFirstBootCutoverRebind(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	base := makeShortTempDir(t, "gp6-sub-")
	t.Setenv("HOME", base)
	t.Setenv("APPDATA", base)
	resRoot := filepath.Join(base, "bundle-res")
	bundle := stageVerifiedNativeBundle(t, resRoot)

	// Seed installed Orca profile at default platform path inside `base` with a pre-paired Mobile device on `srcPort`!
	var srcOrca string
	switch runtime.GOOS {
	case "darwin":
		srcOrca = filepath.Join(base, "Library", "Application Support", "orca")
	default:
		srcOrca = filepath.Join(base, "orca")
	}
	if err := os.MkdirAll(srcOrca, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(srcOrca, "orca-data.json"), []byte(`{"schemaVersion":1,"repos":[]}`), 0o600)

	portProbe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srcPort := portProbe.Addr().(*net.TCPAddr).Port
	_ = portProbe.Close()
	_ = os.WriteFile(filepath.Join(srcOrca, paired.FallbackPortFileName), []byte(fmt.Sprintf(`{"port":%d}`, srcPort)), 0o600)

	origSrcIdent, err := paired.LoadOrCreateHostIdentity(srcOrca)
	if err != nil {
		t.Fatal(err)
	}
	srcReg, err := paired.LoadDeviceRegistry(srcOrca)
	if err != nil {
		t.Fatal(err)
	}
	mobOffer, err := srcReg.CreateOffer(
		paired.CreateOfferRequest{Scope: "mobile", Reach: "this-computer"},
		fmt.Sprintf("ws://127.0.0.1:%d", srcPort),
		origSrcIdent.PublicKeyB64,
		&origSrcIdent.Descriptor,
	)
	if err != nil {
		t.Fatal(err)
	}

	candRoot := filepath.Join(base, "gorca-cand")
	defer func() {
		stopCmd := exec.Command(bundle.OrcadBinary, "-data-dir", candRoot, "--complete-managed-stop")
		orcad.HideConsoleWindow(stopCmd)
		_ = stopCmd.Run()
	}()

	// Spawn a REAL child process that starts `orcad` via `Supervisor` (`BindModeAuto`, `RequireSignedManifest: true`)
	// and immediately exits via `os.Exit(0)`!
	uiCmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperSupervisorLauncherProcess$")
	uiCmd.Env = append(os.Environ(),
		"HOME="+base,
		"APPDATA="+base,
		"ORCA_USER_DATA="+srcOrca,
		"ORCA_USER_DATA_PATH="+srcOrca,
		"GORCA_P6_HELPER_CAND="+candRoot,
		"GORCA_P6_HELPER_RES="+resRoot,
	)
	orcad.HideConsoleWindow(uiCmd)
	outBytes, err := uiCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("real child-process Supervisor launcher failed (%v): %s", err, string(outBytes))
	}

	// `uiCmd` has now completely exited (`os.Exit(0)`)! Verify `orcad` is still alive and responsive with zero SIGPIPE!
	meta, err := orcad.ReadRuntimeMetadata(candRoot)
	if err != nil {
		t.Fatalf("ReadRuntimeMetadata after Supervisor process exited: %v", err)
	}
	lc, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	var plistBefore orcarpc.ProfileListResult
	if err := lc.Call(ctx, "profile.list", map[string]any{}, &plistBefore); err != nil {
		t.Fatalf("profile.list after Supervisor process exit failed: %v", err)
	}
	if !plistBefore.MigrationRequired {
		t.Fatalf("expected migrationRequired=true on first boot before user confirms cutover, got %+v", plistBefore)
	}
	// While migrationRequired=true, `srcPort` MUST still be free (not hijacked before cutover confirmation)!
	checkFreeLn, fErr := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", srcPort))
	if fErr != nil {
		t.Fatalf("expected srcPort %d to remain free while migrationRequired=true, got %v", srcPort, fErr)
	}
	_ = checkFreeLn.Close()

	// Now confirm full continuity cutover via `profile.runImport`!
	var plistAfter orcarpc.ProfileListResult
	if err := lc.Call(ctx, "profile.runImport", map[string]any{
		"sourceRoot":     srcOrca,
		"confirmCutover": true,
	}, &plistAfter); err != nil {
		t.Fatalf("profile.runImport(confirmCutover=true) failed: %v", err)
	}
	if plistAfter.MigrationRequired {
		t.Fatalf("expected migrationRequired=false after profile.runImport, got %+v", plistAfter)
	}

	// Pre-paired Mobile device MUST now connect directly to `srcPort` without re-pairing!
	wsMob := dialWSFromPairingOffer(t, ctx, mobOffer.PairingURL)
	var mobSt orcarpc.StatusResult
	if err := wsMob.Call(ctx, "status.get", map[string]any{}, &mobSt); err != nil || mobSt.DeviceScope != "mobile" {
		_ = wsMob.Close()
		t.Fatalf("paired Mobile failed to connect on rebound cutover port %d: %v (%+v)", srcPort, err, mobSt)
	}
	_ = wsMob.Close()

	// Now invoke `profile.rollbackCutover` and prove `srcPort` is IMMEDIATELY released so reopened stock Orca can bind it!
	var rbRes map[string]any
	if err := lc.Call(ctx, "profile.rollbackCutover", map[string]any{"sourceRoot": srcOrca}, &rbRes); err != nil {
		t.Fatalf("profile.rollbackCutover failed: %v", err)
	}
	reclaimLn, rErr := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", srcPort))
	if rErr != nil {
		t.Fatalf("expected srcPort %d released immediately after profile.rollbackCutover, got %v", srcPort, rErr)
	}
	_ = reclaimLn.Close()
}

func TestHelperSupervisorLauncherProcess(t *testing.T) {
	candRoot := os.Getenv("GORCA_P6_HELPER_CAND")
	resRoot := os.Getenv("GORCA_P6_HELPER_RES")
	if candRoot == "" || resRoot == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sup := orcad.NewSupervisor(orcad.SupervisorOptions{
		UserDataDir:           candRoot,
		RequireSignedManifest: true,
		ResourceDirs:          []string{resRoot},
		BindMode:              orcad.BindModeAuto,
		StartupTimeout:        15 * time.Second,
		Probe: func(pctx context.Context, meta *orcad.RuntimeMetadata) error {
			lc, err := orcarpc.NewLocalClientFromMetadata(meta)
			if err != nil {
				return err
			}
			var st orcarpc.StatusResult
			return lc.Call(pctx, "status.get", map[string]any{}, &st)
		},
	})
	if _, err := sup.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "helper Supervisor.Start failed: %v\n", err)
		os.Exit(1)
	}
	_ = sup.Stop()
	os.Exit(0)
}

func mustDecodeOfferCodeJSON(t *testing.T, pairingURL string) map[string]any {
	t.Helper()
	idx := strings.Index(pairingURL, "code=")
	if idx < 0 {
		t.Fatalf("missing code= in %s", pairingURL)
	}
	code := pairingURL[idx+5:]
	if amp := strings.IndexByte(code, '&'); amp >= 0 {
		code = code[:amp]
	}
	// RawURLEncoding decode via stdlib json after padding if needed
	rem := len(code) % 4
	if rem > 0 {
		code += strings.Repeat("=", 4-rem)
	}
	code = strings.NewReplacer("-", "+", "_", "/").Replace(code)
	var out map[string]any
	raw, err := decodeBase64Std(code)
	if err != nil || json.Unmarshal(raw, &out) != nil {
		t.Fatalf("decode offer code failed: %v", err)
	}
	return out
}

func decodeBase64Std(s string) ([]byte, error) {
	// reuse json base64 unmarshaling without extra import
	var b []byte
	err := json.Unmarshal([]byte(`"`+s+`"`), &b)
	return b, err
}

func assertZeroNodeBunElectronChildren(t *testing.T, ctx context.Context, rootPID int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		psCmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			fmt.Sprintf("Get-CimInstance Win32_Process -Filter 'ParentProcessId = %d' | ForEach-Object { \"$($_.Name)|$($_.ExecutablePath)\" }", rootPID))
		orcad.HideConsoleWindow(psCmd)
		out, err := psCmd.CombinedOutput()
		if err == nil {
			lower := strings.ToLower(string(out))
			for _, bad := range []string{"node.exe|", "bun.exe|", "electron.exe|", `\programs\orca\orca.exe`} {
				if strings.Contains(lower, bad) {
					t.Fatalf("forbidden child process %q found under Go orcad pid %d:\n%s", bad, rootPID, string(out))
				}
			}
		}
		return
	}
	psCmd := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,comm=")
	out, err := psCmd.CombinedOutput()
	if err == nil {
		pidStr := fmt.Sprintf("%d", rootPID)
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 3 && fields[1] == pidStr {
				comm := strings.ToLower(filepath.Base(fields[2]))
				if comm == "node" || comm == "bun" || comm == "electron" {
					t.Fatalf("forbidden child process %q found under Go orcad pid %d: %s", comm, rootPID, line)
				}
			}
		}
	}
}
