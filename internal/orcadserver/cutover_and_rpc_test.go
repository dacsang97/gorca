package orcadserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
	_ "modernc.org/sqlite"
)

func sha256FileHex(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func createMinimalOrcaSource(t *testing.T, srcRoot string, hostIdent *paired.HostIdentity, mobileToken string, pfJSON string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(srcRoot, "profiles", "local-default"), 0o700); err != nil {
		t.Fatal(err)
	}
	idxJSON := `{"schemaVersion":1,"activeProfileId":"local-default","profiles":[{"id":"local-default","name":"Default","kind":"local","createdAt":1700000000000,"updatedAt":1700000000000,"lastOpenedAt":1700000000000,"avatar":{"kind":"initials","initials":"DE","color":"neutral"}}]}`
	if err := os.WriteFile(filepath.Join(srcRoot, "orca-profile-index.json"), []byte(idxJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(srcRoot, "profiles", "local-default", "profile-state.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA user_version=3;`,
		`CREATE TABLE profile_state_meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);`,
		`CREATE TABLE profile_state_documents (domain TEXT PRIMARY KEY NOT NULL, payload TEXT NOT NULL, domain_version INTEGER NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL);`,
		`CREATE TABLE profile_state_automation_runs_meta (domain TEXT PRIMARY KEY NOT NULL, presence TEXT NOT NULL, domain_version INTEGER NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL);`,
		`CREATE TABLE profile_state_automation_runs (run_id TEXT PRIMARY KEY NOT NULL, ordinal INTEGER NOT NULL, payload TEXT NOT NULL, content_hash TEXT NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL);`,
		`INSERT INTO profile_state_meta(key, value) VALUES ('profile_id', 'local-default'), ('revision', '3');`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	putDoc := func(domain, payload string) {
		sum := sha256.Sum256([]byte(payload))
		h := hex.EncodeToString(sum[:])
		if _, err := db.Exec(`INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash) VALUES(?,?,1,3,1700000000000,?)`, domain, payload, h); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{
		"repos":                     `[{"id":"repo-1","path":"/tmp/demo-repo","displayName":"Demo Repo","badgeColor":"blue","addedAt":1,"kind":"git"}]`,
		"projects":                  `[]`,
		"projectHostSetups":         `[]`,
		"projectGroups":             `[]`,
		"folderWorkspaces":          `[]`,
		"worktreeMeta":              `{}`,
		"workspaceSession":          `{}`,
		"workspaceSessionsByHostId": `{}`,
		"remoteLayoutSnapshots":     `{}`,
		"settings":                  `{"theme":"dark"}`,
	} {
		putDoc(k, v)
	}
	emptyRunsSum := sha256.Sum256([]byte("[]"))
	if _, err := db.Exec(`INSERT INTO profile_state_automation_runs_meta(domain,presence,domain_version,revision,updated_at,content_hash) VALUES('automationRuns','rows',1,3,1700000000000,?)`, hex.EncodeToString(emptyRunsSum[:])); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if pfJSON != "" {
		putDoc("pairedPortForwards", pfJSON)
	}
	// Checkpoint WAL into main DB file so source DB SHA-256 comparison is deterministic.
	_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	_ = db.Close()

	// Copy host identity files into srcRoot
	for _, fn := range []string{paired.KeypairFileName, paired.HostInstallationFileName} {
		raw, err := os.ReadFile(filepath.Join(hostIdent.Root, fn))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcRoot, fn), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	devicesJSON := `[{"deviceId":"mob-1203","name":"Mobile 12/3/2026","token":"` + mobileToken + `","scope":"mobile","pairedAt":1700000000000,"lastSeenAt":1700000005000,"pairingReach":"network","futureField":"keep-me"}]`
	if err := os.WriteFile(filepath.Join(srcRoot, paired.DevicesFileName), []byte(devicesJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	// Cloud session file to verify detach on cutover + exact byte restore on rollback!
	accPath := filepath.Join(srcRoot, "profiles", "local-default", "account-session.json.enc")
	if err := os.WriteFile(accPath, []byte("SEALED_CLOUD_ACCOUNT_BLOB_V1"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Outgoing environments with both a valid record and an unreadable future record + future sidecar entry!
	envsJSON := `{"version":1,"environments":[` +
		`{"id":"env-valid","name":"Win Remote","createdAt":10,"pairingRevision":10,"preferredEndpointId":"ep1","pairedDeviceId":"dev-remote-1","endpoints":[{"id":"ep1","kind":"websocket","endpoint":"ws://100.101.61.8:6768","deviceToken":"secret-out-tok","publicKeyB64":"` + hostIdent.PublicKeyB64 + `"}]},` +
		`{"id":"env-future","name":"Future v99","unknownTopField":true,"createdAt":11,"preferredEndpointId":"ep2","endpoints":[]}` +
		`]}`
	sidecarJSON := `{"version":1,"entries":{"env-future":{"futureSidecarSchema":{"v":99}}}}`
	if err := os.WriteFile(filepath.Join(srcRoot, "orca-environments.json"), []byte(envsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "orca-environment-sidecar.json"), []byte(sidecarJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func TestCutoverHandoffZeroRepairingAndByteExactRollback(t *testing.T) {
	base := t.TempDir()
	seedIdentDir := filepath.Join(base, "seed-ident")
	origIdent, err := paired.LoadOrCreateHostIdentity(seedIdentDir)
	if err != nil {
		t.Fatal(err)
	}

	srcRoot := filepath.Join(base, "source-orca")
	t.Setenv("ORCA_USER_DATA", srcRoot)
	t.Setenv("ORCA_USER_DATA_PATH", srcRoot)
	const mobileToken = "mobile-1203-live-bearer-token-secret"
	srcDBPath := createMinimalOrcaSource(t, srcRoot, origIdent, mobileToken, "")

	origDBSHA := sha256FileHex(t, srcDBPath)
	origKeypairSHA := sha256FileHex(t, filepath.Join(srcRoot, paired.KeypairFileName))
	origDevicesSHA := sha256FileHex(t, filepath.Join(srcRoot, paired.DevicesFileName))
	origInstSHA := sha256FileHex(t, filepath.Join(srcRoot, paired.HostInstallationFileName))
	origAccSHA := sha256FileHex(t, filepath.Join(srcRoot, "profiles", "local-default", "account-session.json.enc"))

	candRoot := filepath.Join(base, "gorca-candidate")
	if _, err := candidateRoot(candRoot, srcRoot); err != nil {
		t.Fatal(err)
	}

	// Execute cutover import (`ConfirmCutover: true`). The deadline only bounds a
	// hang; a loaded CI runner can need well over 10s for boot plus the RPC checks.
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	readyCh := make(chan orcad.Readiness, 1)
	doneCh := make(chan error, 1)
	srvCtx, srvCancel := context.WithCancel(ctx)
	// A failure before the explicit stop below must still stop orcad, or its
	// runtime lock keeps TempDir from being removed on Windows.
	serverStopped := false
	defer func() {
		if !serverStopped {
			srvCancel()
			<-doneCh
		}
	}()
	go func() {
		doneCh <- RunWithOptions(srvCtx, candRoot, srcRoot, "", "", readyWriter(readyCh), RunOptions{
			ConfirmCutover: true,
			PinnedBind:     "127.0.0.1",
			PinnedPort:     0,
		})
	}()

	var ready orcad.Readiness
	select {
	case ready = <-readyCh:
	case err := <-doneCh:
		t.Fatalf("Go orcad cutover boot failed: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for Go orcad readiness")
	}

	// 1. Source workspace SQLite DB MUST remain 100% untouched!
	if gotDBSHA := sha256FileHex(t, srcDBPath); gotDBSHA != origDBSHA {
		t.Fatalf("source profile-state.db was mutated! got %s want %s", gotDBSHA, origDBSHA)
	}

	// 2. Source Orca identity MUST be rotated & cloud session detached so reopening source Orca cannot collide!
	if rotatedKeySHA := sha256FileHex(t, filepath.Join(srcRoot, paired.KeypairFileName)); rotatedKeySHA == origKeypairSHA {
		t.Fatal("source orca-e2ee-keypair.json was NOT rotated during ConfirmCutover")
	}
	if _, err := os.Stat(filepath.Join(srcRoot, "profiles", "local-default", "account-session.json.enc")); !os.IsNotExist(err) {
		t.Fatal("source account-session.json.enc was NOT detached during ConfirmCutover")
	}

	// 3. Outgoing catalog in candidate root preserved BOTH valid record AND unreadable future record + sidecar!
	cat, err := orcarpc.ReadSavedRemoteCatalog(candRoot)
	if err != nil {
		t.Fatal(err)
	}
	summaries := cat.Summaries()
	if len(summaries) != 2 {
		t.Fatalf("expected 2 outgoing remote summaries (valid + unreadable), got %+v", summaries)
	}
	if summaries[0].ID != "env-valid" || summaries[0].Unavailable != "" {
		t.Fatalf("expected env-valid available, got %+v", summaries[0])
	}
	if summaries[1].ID != "env-future" || summaries[1].Unavailable == "" {
		t.Fatalf("expected env-future preserved as unavailable, got %+v", summaries[1])
	}
	candSidecarRaw, err := os.ReadFile(filepath.Join(candRoot, "orca-environment-sidecar.json"))
	if err != nil || !bytes.Contains(candSidecarRaw, []byte("futureSidecarSchema")) {
		t.Fatalf("futureSidecarSchema lost in candidate sidecar: %s (%v)", candSidecarRaw, err)
	}

	// 4. Existing paired iOS Orca Mobile (`Mobile 12/3/2026`) connects directly to Go `orcad` with ZERO re-pairing!
	mobWS := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         ready.Endpoint,
		DeviceToken:      mobileToken,
		PinnedDesktopPub: origIdent.Key.PublicKey().Bytes(),
	})
	if err := mobWS.Connect(ctx); err != nil {
		t.Fatalf("paired Mobile failed to connect after cutover without re-pairing: %v", err)
	}
	var mobStatus orcarpc.StatusResult
	if err := mobWS.Call(ctx, "status.get", map[string]any{}, &mobStatus); err != nil {
		t.Fatal(err)
	}
	if mobStatus.DeviceScope != "mobile" || mobStatus.PairedDeviceID != "mob-1203" {
		t.Fatalf("unexpected mobile status: %+v", mobStatus)
	}
	if mobStatus.HostDescriptor == nil || mobStatus.HostDescriptor.InstallationID != origIdent.InstallationID {
		t.Fatalf("host installationId did not carry across cutover: got %+v want %s", mobStatus.HostDescriptor, origIdent.InstallationID)
	}
	// Non-delegated mobile CAN call `pairing.getDirectEndpoints`, CANNOT call `pairing.createOffer` or `network.portForward`!
	var epRes map[string]any
	if err := mobWS.Call(ctx, "pairing.getDirectEndpoints", map[string]any{}, &epRes); err != nil {
		t.Fatalf("non-delegated mobile should be allowed pairing.getDirectEndpoints: %v", err)
	}
	if err := mobWS.Call(ctx, "pairing.createOffer", map[string]any{"scope": "mobile"}, &epRes); err == nil || !strings.Contains(err.Error(), "not available to mobile") {
		t.Fatalf("mobile must be denied pairing.createOffer, got %v", err)
	}
	if err := mobWS.Call(ctx, "network.portForward", map[string]any{}, &epRes); err == nil || !strings.Contains(err.Error(), "not available to mobile") {
		t.Fatalf("mobile must be denied network.portForward, got %v", err)
	}
	mobWS.Close()

	// Stop Go `orcad` and verify `RollbackSourceCutover` restores byte-for-byte SHA-256 on source Orca!
	srvCancel()
	serverStopped = true
	if err := <-doneCh; err != nil {
		t.Fatal(err)
	}

	if err := profile.RollbackSourceCutover(ctx, candRoot, srcRoot); err != nil {
		t.Fatalf("RollbackSourceCutover failed: %v", err)
	}
	if sha256FileHex(t, filepath.Join(srcRoot, paired.KeypairFileName)) != origKeypairSHA {
		t.Fatal("rollback did not restore exact source orca-e2ee-keypair.json")
	}
	if sha256FileHex(t, filepath.Join(srcRoot, paired.DevicesFileName)) != origDevicesSHA {
		t.Fatal("rollback did not restore exact source orca-devices.json")
	}
	if sha256FileHex(t, filepath.Join(srcRoot, paired.HostInstallationFileName)) != origInstSHA {
		t.Fatal("rollback did not restore exact source host-installation.json")
	}
	if sha256FileHex(t, filepath.Join(srcRoot, "profiles", "local-default", "account-session.json.enc")) != origAccSHA {
		t.Fatal("rollback did not restore exact source account-session.json.enc")
	}
}

func TestPortForwardPermissionsStagedReplyStreamTokensAndInputLedger(t *testing.T) {
	// 1. Start a real target TCP echo service on 127.0.0.1:<targetPort>.
	echoLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	targetPort := echoLn.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// Pick a free local port for `RestoreSavedPortForwards` to bind on the client side.
	freeLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	clientForwardPort := freeLn.Addr().(*net.TCPAddr).Port
	_ = freeLn.Close()

	base := t.TempDir()
	srcSeed := filepath.Join(base, "isolated-src")
	_ = os.MkdirAll(srcSeed, 0o700)
	_ = os.WriteFile(filepath.Join(srcSeed, "orca-data.json"), []byte(`{"schemaVersion":1,"repos":[]}`), 0o600)
	t.Setenv("ORCA_USER_DATA", srcSeed)
	t.Setenv("ORCA_USER_DATA_PATH", srcSeed)
	candRoot := filepath.Join(base, "remote-host-cand")
	if _, err := candidateRoot(candRoot, srcSeed); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	readyCh := make(chan orcad.Readiness, 1)
	doneCh := make(chan error, 1)
	srvCtx, srvCancel := context.WithCancel(ctx)
	defer func() {
		srvCancel()
		<-doneCh
	}()
	go func() {
		doneCh <- RunWithOptions(srvCtx, candRoot, srcSeed, "", "", readyWriter(readyCh), RunOptions{
			PinnedBind: "127.0.0.1",
			PinnedPort: 0,
		})
	}()

	ready := <-readyCh
	meta, err := orcad.ReadRuntimeMetadata(candRoot)
	if err != nil {
		t.Fatal(err)
	}
	ownerLocal, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}

	// Mint a `scope: "runtime"` offer WITHOUT `desktop-control` grant!
	noDC := false
	offerRes, err := ownerLocal.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:               "runtime",
		Reach:               "this-computer",
		Address:             "127.0.0.1",
		GrantDesktopControl: &noDC,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Verify diagnostic redaction strips secret tokens & pairing codes!
	redacted := orcarpc.RedactSecrets(offerRes.PairingURL + ` {"deviceToken":"secret123"}`)
	if strings.Contains(redacted, "secret123") || strings.Contains(redacted, offerRes.PairingURL) {
		t.Fatalf("RedactSecrets leaked secret material: %s", redacted)
	}

	offer, err := orcarpc.DecodePairingOffer(offerRes.PairingURL)
	if err != nil {
		t.Fatal(err)
	}
	pubBytes, _ := orcarpc.DecodeBase64Key32(offer.PublicKeyB64)

	// Connect as a paired remote desktop client (`runtime-paired` without `desktop-control`):
	pairedWS := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         ready.Endpoint,
		DeviceToken:      offer.DeviceToken,
		PinnedDesktopPub: pubBytes,
	})
	if err := pairedWS.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	defer pairedWS.Close()

	// Verify permission boundaries on `runtime-paired`:
	// - `desktop.controlStatus` -> forbidden (needs `desktop-control` grant!)
	// - `pairing.listDevices` -> forbidden (`pairing-admin` is owner-only!)
	// - `profile.runImport` -> forbidden (`pairing-admin` is owner-only!)
	var dummy map[string]any
	if err := pairedWS.Call(ctx, "desktop.controlStatus", map[string]any{}, &dummy); err == nil || !strings.Contains(err.Error(), "desktop-control") {
		t.Fatalf("expected desktop-control refusal when grant is absent, got %v", err)
	}
	if err := pairedWS.Call(ctx, "pairing.listDevices", map[string]any{}, &dummy); err == nil || !strings.Contains(err.Error(), "pairing-admin") {
		t.Fatalf("expected pairing-admin refusal for paired desktop, got %v", err)
	}
	if err := pairedWS.Call(ctx, "profile.runImport", map[string]any{}, &dummy); err == nil || !strings.Contains(err.Error(), "pairing-admin") {
		t.Fatalf("expected profile.runImport refusal for paired desktop, got %v", err)
	}

	// 2. Verify `RestoreSavedPortForwards` (`0x6e` binary tunnel + `HostKeyFingerprint` check + 256 KiB payload echo)!
	fp := orcarpc.HostKeyFingerprint(offer.PublicKeyB64)
	resolvedEnv := orcarpc.ResolvedRemoteEnvironment{
		ID:                 "env-remote-1",
		Name:               "Remote Lab",
		URL:                ready.Endpoint,
		DeviceToken:        offer.DeviceToken,
		PinnedDesktopPub:   pubBytes,
		PublicKeyB64:       offer.PublicKeyB64,
		HostKeyFingerprint: fp,
		PairedDeviceID:     offer.PairedDeviceID,
	}

	// Mismatched HostKeyFingerprint MUST NOT activate forwards:
	wrongPFJSON, _ := json.Marshal(map[string]orcarpc.SavedEnvironmentPortForwards{
		"env-remote-1": {
			HostKeyFingerprint: "00000000000000000000000000000000",
			Forwards:           []orcarpc.PortForwardSpec{{LocalPort: clientForwardPort, RemoteHost: "127.0.0.1", RemotePort: targetPort}},
		},
	})
	if pfNil, err := orcarpc.RestoreSavedPortForwards(ctx, resolvedEnv, ServerAdvertisedCapabilities, wrongPFJSON); err != nil || pfNil != nil {
		t.Fatalf("expected nil PortForwardSession on mismatched HostKeyFingerprint, got %v, %v", pfNil, err)
	}

	// Matching HostKeyFingerprint activates local listener and tunnels bytes to target service!
	validPFJSON, _ := json.Marshal(map[string]orcarpc.SavedEnvironmentPortForwards{
		"env-remote-1": {
			HostKeyFingerprint: fp,
			Forwards: []orcarpc.PortForwardSpec{
				{LocalPort: clientForwardPort, RemoteHost: "127.0.0.1", RemotePort: targetPort},
			},
		},
	})
	pfSess, err := orcarpc.RestoreSavedPortForwards(ctx, resolvedEnv, ServerAdvertisedCapabilities, validPFJSON)
	if err != nil || pfSess == nil || len(pfSess.ActiveForwards()) != 1 {
		t.Fatalf("RestoreSavedPortForwards failed: sess=%v err=%v", pfSess, err)
	}
	defer pfSess.Close()

	dialed, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", jsonNumber(clientForwardPort)), 3*time.Second)
	if err != nil {
		t.Fatalf("dial local forwarded port: %v", err)
	}
	_ = dialed.SetDeadline(time.Now().Add(4 * time.Second))
	payload := bytes.Repeat([]byte("PORT_FORWARD_0x6E_STREAM_OK!"), 9500) // ~266 KiB (> 256 KiB stream window -> exercises window updates!)
	errCh := make(chan error, 1)
	go func() {
		_, wErr := dialed.Write(payload)
		if tc, ok := dialed.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		errCh <- wErr
	}()
	echoed, err := io.ReadAll(dialed)
	_ = dialed.Close()
	if err != nil || <-errCh != nil || !bytes.Equal(echoed, payload) {
		t.Fatalf("port-forward echoed %d bytes (err=%v), want exact %d bytes", len(echoed), err, len(payload))
	}

	// Also verify dialing Orcad's own WS port through port-forward is blocked (`destination_blocked`)!
	orcadPort := parseURLPort(t, ready.Endpoint)
	selfLoopPortLn, _ := net.Listen("tcp4", "127.0.0.1:0")
	selfLoopPort := selfLoopPortLn.Addr().(*net.TCPAddr).Port
	_ = selfLoopPortLn.Close()
	blockedPFJSON, _ := json.Marshal(map[string]orcarpc.SavedEnvironmentPortForwards{
		"env-remote-1": {
			HostKeyFingerprint: fp,
			Forwards:           []orcarpc.PortForwardSpec{{LocalPort: selfLoopPort, RemoteHost: "127.0.0.1", RemotePort: orcadPort}},
		},
	})
	blockedSess, err := orcarpc.RestoreSavedPortForwards(ctx, resolvedEnv, ServerAdvertisedCapabilities, blockedPFJSON)
	if err != nil || blockedSess == nil {
		t.Fatal(err)
	}
	defer blockedSess.Close()
	blockedConn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", jsonNumber(selfLoopPort)), 2*time.Second)
	if err == nil {
		_ = blockedConn.SetReadDeadline(time.Now().Add(2 * time.Second))
		b, _ := io.ReadAll(blockedConn)
		_ = blockedConn.Close()
		if len(b) > 0 {
			t.Fatalf("expected connection to Orcad's own WS port to be immediately closed by destination_blocked, got %d bytes", len(b))
		}
	}

	// 3. Verify oversize staged reply (`reply_staged` + device-bound `rpc.readStagedReply`):
	store := newStagedReplyStore()
	bigObj := map[string]string{"blob": strings.Repeat("UTF16_😀_CHUNK_", 350_000)}
	bigRaw, _ := json.Marshal(bigObj)
	fullRaw, _ := json.Marshal(orcarpc.Response{ID: "r1", OK: true, Result: bigRaw})
	stagedBytes, wasStaged := store.maybeStageOversizeResponse(
		"r1",
		"rt-1",
		paired.Principal{DeviceID: "dev-A", ClientCapabilities: []string{"rpc.staged-reply.v1"}},
		fullRaw,
		bigRaw,
	)
	if !wasStaged {
		t.Fatal("expected >4 MiB reply to be staged")
	}
	var stagedEnv orcarpc.Response
	_ = json.Unmarshal(stagedBytes, &stagedEnv)
	if stagedEnv.Error == nil || stagedEnv.Error.Code != "reply_staged" {
		t.Fatalf("unexpected staged envelope: %s", stagedBytes)
	}
	var stagedData struct {
		ReplyID     string `json:"replyId"`
		Length      int    `json:"length"`
		PartOffsets []int  `json:"partOffsets"`
	}
	_ = json.Unmarshal(stagedEnv.Error.Data, &stagedData)
	if stagedData.Length <= 0 || len(stagedData.PartOffsets) < 2 {
		t.Fatalf("expected length and multi-part partOffsets in staged handle: %+v", stagedData)
	}

	// Device B MUST be denied reading Device A's staged reply!
	if _, rpcErr := store.readChunk("dev-B", json.RawMessage(`{"replyId":"`+stagedData.ReplyID+`","offset":0}`)); rpcErr == nil || rpcErr.Code != "not_found" {
		t.Fatalf("cross-device readStagedReply must fail with not_found, got %+v", rpcErr)
	}
	// Device A reads all UTF-16 chunks (`{"text": part}`) cleanly without splitting emoji surrogate pairs!
	var reassembled strings.Builder
	off := 0
	for off < stagedData.Length {
		params, _ := json.Marshal(map[string]any{"replyId": stagedData.ReplyID, "offset": off})
		out, rpcErr := store.readChunk("dev-A", params)
		if rpcErr != nil {
			t.Fatalf("owner readChunk at %d failed: %+v", off, rpcErr)
		}
		m := out.(map[string]any)
		partText := m["text"].(string)
		partUnits := len(utf16.Encode([]rune(partText)))
		if partUnits == 0 {
			t.Fatal("empty staged reply part")
		}
		reassembled.WriteString(partText)
		off += partUnits
	}
	if reassembled.String() != string(fullRaw) {
		t.Fatalf("reassembled staged reply envelope mismatch (len=%d vs %d)", reassembled.Len(), len(fullRaw))
	}

	// 4. Verify `streamTokenManager` cross-device, cross-PTY, and offline `notePtyOutput` capture:
	stm := newStreamTokenManager()
	tokA := stm.registerLive("dev-A", "term_1", 10, 80, 24)
	chunk11 := []byte("chunk-11\n")
	stm.notePtyOutput("term_1", 11, chunk11)
	stm.noteOutput(tokA, 11, 80, 24, chunk11)
	units11 := whatwgUTF16Units(chunk11)
	if stm.ackOutput(tokA, "dev-B", units11) {
		t.Fatal("wrong deviceId should not get credited on ackOutput")
	}
	if !stm.ackOutput(tokA, "dev-A", units11) {
		t.Fatal("owning deviceId should get credited on ackOutput")
	}
	stm.releaseLive(tokA)
	// Output emitted WHILE `tokA` is disconnected (`retained`) MUST be captured!
	stm.notePtyOutput("term_1", 12, []byte("offline-chunk-12\n"))

	// Device B attempting to claim tokA MUST fail AND MUST NOT spend Device A's token!
	if _, _, ok := stm.claimResume(tokA, "dev-B", "term_1", units11, 12, 80, 24); ok {
		t.Fatal("Device B must not resume Device A's streamToken")
	}
	// Device A claiming tokA for `term_1` from UTF-16 `units11` receives offline missed chunk 12!
	missed, anchorSeq, ok := stm.claimResume(tokA, "dev-A", "term_1", units11, 12, 80, 24)
	if !ok || anchorSeq != 12 || len(missed) != 1 || string(missed[0].Data) != "offline-chunk-12\n" {
		t.Fatalf("unexpected resumed chunks: ok=%v anchor=%d missed=%+v", ok, anchorSeq, missed)
	}
	// Replay of spent token by Device A must now return false:
	if _, _, ok := stm.claimResume(tokA, "dev-A", "term_1", units11, 12, 80, 24); ok {
		t.Fatal("spent streamToken must not be reusable")
	}

	// 5. Verify persistent `inputSessionLedger` across daemon restarts & incarnation checks:
	ledgerDir := filepath.Join(base, "ledger")
	_ = os.MkdirAll(ledgerDir, 0o700)
	l1 := newInputSessionLedger(ledgerDir)
	termRec := orcarpc.TerminalInfo{Handle: "term_1", PtyID: "term_1", IncarnationID: "inc-1", StartedAtMS: 1700000000000}
	sid, err := l1.openSession("dev-A", termRec)
	if err != nil {
		t.Fatal(err)
	}
	sha := computeTerminalInputSHA("echo hi", true, false)
	if _, decision := l1.checkBeforeWrite(sid, 1, "dev-A", termRec, sha); decision != inputWriteNew {
		t.Fatalf("first seq=1 write should be allowed: %s", decision)
	}
	l1.recordApplied(sid, 1, sha, 8)

	// Reload ledger from disk (simulating Go `orcad` restart while Rust PTY stays alive):
	l2 := newInputSessionLedger(ledgerDir)
	if prev, decision := l2.checkBeforeWrite(sid, 1, "dev-A", termRec, sha); decision != inputWriteRetry || prev.BytesWritten != 8 {
		t.Fatalf("retry of seq=1 after daemon restart must deduplicate without re-writing: prev=%+v decision=%s", prev, decision)
	}
	// Sequence gap (`seq: 5` when `MaxSeq == 1`) MUST be rejected and block the session!
	if _, decision := l2.checkBeforeWrite(sid, 5, "dev-A", termRec, sha); decision != inputWriteGap {
		t.Fatalf("sequence gap (seq != MaxSeq+1) must be rejected: %s", decision)
	}
	if _, decision := l1.checkBeforeWrite(sid, 2, "dev-B", termRec, sha); decision != inputWriteRefused {
		t.Fatal("cross-device inputSequence must be rejected")
	}
	reincarnated := termRec
	reincarnated.IncarnationID = "inc-2"
	if _, decision := l1.checkBeforeWrite(sid, 2, "dev-A", reincarnated, sha); decision != inputWriteRefused {
		t.Fatal("inputSequence against reincarnated PTY must be rejected")
	}
}

func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func parseURLPort(t *testing.T, rawURL string) int {
	t.Helper()
	trimmed := strings.TrimPrefix(strings.TrimPrefix(rawURL, "ws://"), "wss://")
	_, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		t.Fatal(err)
	}
	var p int
	_ = json.Unmarshal([]byte(portStr), &p)
	return p
}
