package orcadserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/coder/websocket"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestMobilePostConnectBundleAndCapabilityCompatibility(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	fakeHome := makeShortTestDir(t, "gp-mw-home-")
	t.Setenv("HOME", fakeHome)
	t.Setenv("APPDATA", fakeHome)
	t.Setenv("ORCA_USER_DATA", filepath.Join(fakeHome, "empty-orca"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(fakeHome, "empty-orca"))

	// Stage a verified multi-window mobile-web bundle (index.html + >48 KiB assets/app.js + .br + catalogs/en.json).
	bundleDir := filepath.Join(fakeHome, "mobile-web")
	if err := os.MkdirAll(filepath.Join(bundleDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "catalogs"), 0o755); err != nil {
		t.Fatal(err)
	}

	brotliCompress := func(b []byte) []byte {
		var buf bytes.Buffer
		bw := brotli.NewWriterLevel(&buf, brotli.BestSpeed)
		if _, err := bw.Write(b); err != nil {
			t.Fatal(err)
		}
		if err := bw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	indexBytes := []byte("<!doctype html><html><body>orca-mobile-web</body></html>")
	indexBrBytes := brotliCompress(indexBytes)
	// Build >100 KiB JS payload whose `.br` copy also spans multiple 48 KiB windows,
	// and write ONLY `assets/app.js.br` (no uncompressed `assets/app.js`) just like upstream `out/mobile-web`!
	var jsBuf bytes.Buffer
	for i := 0; i < 6000; i++ {
		jsBuf.WriteString("export const chunkSymbol_")
		jsBuf.WriteString(hex.EncodeToString([]byte{byte(i >> 8), byte(i), byte(i * 31), byte(i * 97)}))
		jsBuf.WriteString(" = ")
		jsBuf.WriteString(hex.EncodeToString(sha256.New().Sum([]byte{byte(i >> 8), byte(i)})))
		jsBuf.WriteString(";\n")
	}
	appBytes := jsBuf.Bytes()
	appBrBytes := brotliCompress(appBytes)
	catBytes := []byte(`{"host.updateNotice.title":"Update Orca"}`)

	shaHex := func(b []byte) string {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}
	for rel, data := range map[string][]byte{
		"index.html":       indexBytes,
		"index.html.br":    indexBrBytes,
		"assets/app.js.br": appBrBytes, // Deliberately `.br`-only (no `assets/app.js` on disk)!
		"catalogs/en.json": catBytes,
	} {
		if err := os.WriteFile(filepath.Join(bundleDir, filepath.FromSlash(rel)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	buildID := shaHex([]byte("index.html:" + shaHex(indexBytes) + "|assets/app.js:" + shaHex(appBytes)))
	manifestObj := map[string]any{
		"schemaVersion":                       1,
		"buildId":                             buildID,
		"desktopVersion":                      "1.4.214",
		"runtimeProtocolVersion":              3,
		"minCompatibleRuntimeProtocolVersion": 2,
		"pageVersion":                         4,
		"entrypoint":                          "index.html",
		"totalBytes":                          len(indexBytes) + len(appBytes),
		"assets": []map[string]any{
			{
				"path":             "index.html",
				"sha256":           shaHex(indexBytes),
				"byteLength":       len(indexBytes),
				"brotliByteLength": len(indexBrBytes),
				"contentType":      "text/html",
			},
			{
				"path":             "assets/app.js",
				"sha256":           shaHex(appBytes),
				"byteLength":       len(appBytes),
				"brotliByteLength": len(appBrBytes),
				"contentType":      "text/javascript",
			},
		},
		"catalogs": []map[string]any{
			{
				"locale":     "en",
				"path":       "catalogs/en.json",
				"sha256":     shaHex(catBytes),
				"byteLength": len(catBytes),
			},
		},
	}
	rawManifest, err := json.Marshal(manifestObj)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "manifest.json"), rawManifest, 0o644); err != nil {
		t.Fatal(err)
	}

	srvRoot := filepath.Join(fakeHome, "cand-srv")
	if err := os.MkdirAll(srvRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srvRoot, ".gorca-go-orcad"), []byte("gorca-go-orcad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ptyBin := ""
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	candPty := filepath.Join("..", "..", "resources", runtime.GOOS+"-"+runtime.GOARCH, "orcad", "orca-terminal-host"+ext)
	if absPty, aErr := filepath.Abs(candPty); aErr == nil {
		if st, sErr := os.Stat(absPty); sErr == nil && st.Mode().IsRegular() {
			ptyBin = absPty
		}
	}

	var readyBuf bytes.Buffer
	runCtx, stopSrv := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- RunWithOptions(runCtx, srvRoot, "", ptyBin, "", &readyBuf, RunOptions{
			AllowDeferredImport: true,
			WebClientRoot:       bundleDir,
		})
	}()
	defer func() {
		stopSrv()
		select {
		case <-doneCh:
		default:
		}
		if ptyBin != "" {
			cleanCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
			defer stop()
			if _, err := os.Stat(filepath.Join(srvRoot, "native-pty", "host.token")); err == nil {
				if host, hErr := ptyhost.Start(cleanCtx, ptyBin, filepath.Join(srvRoot, "native-pty")); hErr == nil {
					_, _ = ptyhost.RetireIdle(cleanCtx, host, host.Identity())
					_ = host.Close()
				}
			}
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
		if m, mErr := orcad.ReadRuntimeMetadata(srvRoot); mErr == nil && m.RuntimeID != "" {
			meta = m
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if meta == nil {
		t.Fatal("timed out waiting for runtime metadata")
	}

	// 1. Local owner socket keeps `GoCandidateVersion` (`gorca-go-dev`) while advertising `mobileWeb.bundle.v1`.
	lc, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	var localSt orcarpc.StatusResult
	if err := lc.Call(ctx, "status.get", map[string]any{}, &localSt); err != nil {
		t.Fatalf("local StatusGet failed: %v", err)
	}
	if localSt.AppVersion != orcad.GoCandidateVersion {
		t.Fatalf("local AppVersion = %q, want %q", localSt.AppVersion, orcad.GoCandidateVersion)
	}
	if !slices.Contains(localSt.Capabilities, MobileWebBundleCapability) {
		t.Fatalf("local status.get missing %q capability", MobileWebBundleCapability)
	}

	// 2. Pair an Orca Mobile client over E2EE v2 and verify post-connect status & bundle gates.
	offer, err := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "mobile",
		Address: "127.0.0.1",
	})
	if err != nil || !offer.Available || offer.Endpoint == nil {
		t.Fatalf("CreatePairingOffer failed: res=%+v err=%v", offer, err)
	}
	decoded, err := orcarpc.DecodePairingOffer(offer.PairingURL)
	if err != nil {
		t.Fatal(err)
	}
	expectedPub, err := base64.StdEncoding.DecodeString(decoded.PublicKeyB64)
	if err != nil {
		t.Fatal(err)
	}

	wsConn, _, err := websocket.Dial(ctx, decoded.Endpoint, nil)
	if err != nil {
		t.Fatalf("mobile dial %s failed: %v", decoded.Endpoint, err)
	}
	defer wsConn.CloseNow()
	wsConn.SetReadLimit(4 * 1024 * 1024)

	mobSess, hello, err := orcarpc.NewLegacyClientE2EEV2Session("direct", "")
	if err != nil {
		t.Fatal(err)
	}
	helloRaw, _ := json.Marshal(hello)
	if err := wsConn.Write(ctx, websocket.MessageText, helloRaw); err != nil {
		t.Fatal(err)
	}
	_, readyRaw, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ready orcarpc.E2EEV2Ready
	if err := json.Unmarshal(readyRaw, &ready); err != nil {
		t.Fatal(err)
	}
	if err := mobSess.CompleteHandshake(ready, expectedPub); err != nil {
		t.Fatalf("CompleteHandshake: %v", err)
	}

	authPlain, _ := json.Marshal(map[string]any{
		"type":              "e2ee_auth",
		"v":                 2,
		"transcriptHashB64": mobSess.TranscriptHashB64(),
		"deviceToken":       decoded.DeviceToken,
	})
	encAuth, _ := mobSess.SealText(string(authPlain))
	if err := wsConn.Write(ctx, websocket.MessageText, []byte(encAuth)); err != nil {
		t.Fatal(err)
	}
	if _, authRespRaw, err := wsConn.Read(ctx); err != nil {
		t.Fatal(err)
	} else if plain, oErr := mobSess.OpenText(string(authRespRaw)); oErr != nil {
		t.Fatalf("OpenText auth reply: %v", oErr)
	} else if !bytes.Contains([]byte(plain), []byte(`"e2ee_authenticated"`)) {
		t.Fatalf("unexpected auth reply: %s", plain)
	}

	callMobile := func(id, method string, params any, out any) {
		t.Helper()
		reqMap := map[string]any{
			"id":          id,
			"deviceToken": decoded.DeviceToken,
			"method":      method,
		}
		if params != nil {
			reqMap["params"] = params
		}
		rawReq, _ := json.Marshal(reqMap)
		sealed, sErr := mobSess.SealText(string(rawReq))
		if sErr != nil {
			t.Fatalf("%s SealText: %v", method, sErr)
		}
		if wErr := wsConn.Write(ctx, websocket.MessageText, []byte(sealed)); wErr != nil {
			t.Fatalf("%s Write: %v", method, wErr)
		}
		_, frame, rErr := wsConn.Read(ctx)
		if rErr != nil {
			t.Fatalf("%s Read: %v", method, rErr)
		}
		plain, oErr := mobSess.OpenText(string(frame))
		if oErr != nil {
			t.Fatalf("%s OpenText: %v", method, oErr)
		}
		var resp orcarpc.Response
		if uErr := json.Unmarshal([]byte(plain), &resp); uErr != nil {
			t.Fatalf("%s decode response: %v (%s)", method, uErr, plain)
		}
		if !resp.OK {
			t.Fatalf("%s returned RPC error: %+v", method, resp.Error)
		}
		if out != nil {
			if uErr := json.Unmarshal(resp.Result, out); uErr != nil {
				t.Fatalf("%s decode result: %v (%s)", method, uErr, string(resp.Result))
			}
		}
	}

	var mobSt orcarpc.StatusResult
	callMobile("m-status", "status.get", map[string]any{}, &mobSt)

	if mobSt.ProtocolVersion != 3 || mobSt.MinCompatibleMobileVersion != 2 {
		t.Fatalf("unexpected mobile protocol window: proto=%d minMobile=%d", mobSt.ProtocolVersion, mobSt.MinCompatibleMobileVersion)
	}
	if mobSt.AppVersion != PairedCompatAppVersion {
		t.Fatalf("mobile AppVersion = %q, want SemVer %q", mobSt.AppVersion, PairedCompatAppVersion)
	}
	if mobSt.RemoteUpdateSupport == nil || mobSt.RemoteUpdateSupport.Automatic || mobSt.RemoteUpdateSupport.InstallMode != "unsupported-headless-serve" {
		t.Fatalf("unexpected RemoteUpdateSupport: %+v", mobSt.RemoteUpdateSupport)
	}

	requiredCaps := []string{
		MobileWebBundleCapability,
		"pairing.e2ee-v2-aes256gcm.v1",
		"pairing.e2ee-v2-token-capabilities.v1",
		"pairing.ticket-exchange.v1",
		"terminal.ordered-input.v1",
		"terminal.create-shell-selection.v1",
		"mobile.tasks.v1",
		"mobile.project-admission.v1",
		"session-tabs.authoritative-inventory.v1",
		"files.mobile-write-if-unchanged.v1",
		"bots.mobile.v1",
		"bots.item-set-version.v1",
		"workspace-unread.host-raises.v1",
		"layout.intents.v1",
	}
	for _, wantCap := range requiredCaps {
		if !slices.Contains(mobSt.Capabilities, wantCap) {
			t.Fatalf("mobile status.get missing required capability %q", wantCap)
		}
	}
	for _, forbiddenCap := range []string{"updater.remote-control.v1", "browser.screencast.v1"} {
		if slices.Contains(mobSt.Capabilities, forbiddenCap) {
			t.Fatalf("mobile status.get must not advertise unsupported capability %q", forbiddenCap)
		}
	}

	// 3. Exercise full Orca Mobile bundle download RPC flow (`manifest`, `brotliRange`, `range`, `localeCatalog`, `updater.getStatus`).
	var manifestReply struct {
		Manifest struct {
			BuildID string `json:"buildId"`
		} `json:"manifest"`
		ChunkBytes int `json:"chunkBytes"`
		RangeBytes int `json:"rangeBytes"`
	}
	callMobile("m-manifest", "mobileWeb.bundle.manifest", nil, &manifestReply)
	if manifestReply.Manifest.BuildID != buildID || manifestReply.ChunkBytes != mobileWebBundleWindowBytes || manifestReply.RangeBytes != mobileWebBundleWindowBytes {
		t.Fatalf("unexpected manifest reply: %+v", manifestReply)
	}

	// Reassemble `assets/app.js.br` over `mobileWeb.bundle.brotliRange` across 2 windows.
	var gotBrotli []byte
	for offset := 0; ; offset += manifestReply.RangeBytes {
		var win struct {
			BuildID         string `json:"buildId"`
			Path            string `json:"path"`
			Offset          int    `json:"offset"`
			AssetByteLength int    `json:"assetByteLength"`
			SHA256          string `json:"sha256"`
			EOF             bool   `json:"eof"`
			DataBase64      string `json:"dataBase64"`
		}
		callMobile("m-br", "mobileWeb.bundle.brotliRange", map[string]any{
			"buildId": buildID,
			"path":    "assets/app.js",
			"offset":  offset,
		}, &win)
		if win.AssetByteLength != len(appBytes) || win.SHA256 != shaHex(appBytes) {
			t.Fatalf("brotliRange header mismatch: %+v", win)
		}
		chunk, dErr := base64.StdEncoding.DecodeString(win.DataBase64)
		if dErr != nil {
			t.Fatal(dErr)
		}
		gotBrotli = append(gotBrotli, chunk...)
		if win.EOF {
			break
		}
	}
	if !bytes.Equal(gotBrotli, appBrBytes) {
		t.Fatalf("reassembled brotli bytes mismatch: got %d bytes, want %d bytes", len(gotBrotli), len(appBrBytes))
	}

	// Reassemble `.br`-only `assets/app.js` over `mobileWeb.bundle.range` (gzip or identity) and verify SHA-256.
	var gotRaw []byte
	for offset := 0; ; offset += manifestReply.RangeBytes {
		var win struct {
			Encoding   string `json:"encoding"`
			EOF        bool   `json:"eof"`
			DataBase64 string `json:"dataBase64"`
		}
		callMobile("m-rng", "mobileWeb.bundle.range", map[string]any{
			"buildId": buildID,
			"path":    "assets/app.js",
			"offset":  offset,
		}, &win)
		rawWin, dErr := base64.StdEncoding.DecodeString(win.DataBase64)
		if dErr != nil {
			t.Fatal(dErr)
		}
		switch win.Encoding {
		case "identity":
			gotRaw = append(gotRaw, rawWin...)
		case "gzip":
			gr, gErr := gzip.NewReader(bytes.NewReader(rawWin))
			if gErr != nil {
				t.Fatalf("gzip reader: %v", gErr)
			}
			inflated, rErr := io.ReadAll(gr)
			_ = gr.Close()
			if rErr != nil {
				t.Fatalf("gzip inflate: %v", rErr)
			}
			gotRaw = append(gotRaw, inflated...)
		default:
			t.Fatalf("unexpected range encoding %q", win.Encoding)
		}
		if win.EOF {
			break
		}
	}
	if shaHex(gotRaw) != shaHex(appBytes) {
		t.Fatalf("reassembled raw asset SHA-256 mismatch")
	}

	// Verify legacy `mobileWeb.bundle.chunk` also succeeds on `.br`-only `assets/app.js`.
	var chunkWin struct {
		DataBase64 string `json:"dataBase64"`
	}
	callMobile("m-chk", "mobileWeb.bundle.chunk", map[string]any{
		"buildId": buildID,
		"path":    "assets/app.js",
		"offset":  0,
	}, &chunkWin)
	if firstChunk, dErr := base64.StdEncoding.DecodeString(chunkWin.DataBase64); dErr != nil || !bytes.Equal(firstChunk, appBytes[:mobileWebBundleWindowBytes]) {
		t.Fatalf("legacy chunk mismatch on .br-only asset (err=%v, len=%d)", dErr, len(firstChunk))
	}

	// Verify `mobileWeb.bundle.localeCatalog` fresh read + `knownSha256` hit.
	var catReply struct {
		Locale  string         `json:"locale"`
		SHA256  string         `json:"sha256"`
		Catalog map[string]any `json:"catalog"`
	}
	callMobile("m-cat-1", "mobileWeb.bundle.localeCatalog", map[string]any{"locale": "en"}, &catReply)
	if catReply.SHA256 != shaHex(catBytes) || catReply.Catalog["host.updateNotice.title"] != "Update Orca" {
		t.Fatalf("unexpected localeCatalog reply: %+v", catReply)
	}
	var catCached struct {
		Locale  string         `json:"locale"`
		SHA256  string         `json:"sha256"`
		Catalog map[string]any `json:"catalog"`
	}
	callMobile("m-cat-2", "mobileWeb.bundle.localeCatalog", map[string]any{
		"locale":      "en",
		"knownSha256": catReply.SHA256,
	}, &catCached)
	if catCached.Catalog != nil {
		t.Fatalf("expected nil catalog on matching knownSha256, got %+v", catCached)
	}

	// Verify `updater.getStatus` reports SemVer `PairedCompatAppVersion` to paired clients.
	var updSt struct {
		AppVersion string `json:"appVersion"`
	}
	callMobile("m-upd", "updater.getStatus", map[string]any{}, &updSt)
	if updSt.AppVersion != PairedCompatAppVersion {
		t.Fatalf("mobile updater.getStatus appVersion = %q, want %q", updSt.AppVersion, PairedCompatAppVersion)
	}

	// Verify folder-workspace `worktree.ps`, `worktree.list`, and `session.tabs.list` always emit
	// non-undefined `branch: ""`, `agents: []`, `tabs: []`, `linkedPR: null`, etc. (preventing `o.branch.replace` TypeError in mobile-web!).
	folderProj := filepath.Join(fakeHome, "plain-folder-proj")
	if err := os.MkdirAll(folderProj, 0o755); err != nil {
		t.Fatal(err)
	}
	var addedRepo struct {
		Repo orcarpc.RepoInfo `json:"repo"`
	}
	if err := lc.Call(ctx, "repo.add", map[string]any{"path": folderProj, "kind": "folder"}, &addedRepo); err != nil {
		t.Fatalf("repo.add folder failed: %v", err)
	}

	var psRaw map[string]any
	callMobile("m-ps", "worktree.ps", map[string]any{"limit": 10000, "acceptRowDelta": true}, &psRaw)
	wtSlice, _ := psRaw["worktrees"].([]any)
	if len(wtSlice) != 1 {
		t.Fatalf("expected 1 worktree.ps row for folder project, got %#v", psRaw)
	}
	rowMap, _ := wtSlice[0].(map[string]any)
	for _, requiredStringKey := range []string{"worktreeId", "repoId", "repo", "branch", "displayName", "path", "workspaceStatus", "comment", "preview", "status"} {
		if _, ok := rowMap[requiredStringKey].(string); !ok {
			t.Fatalf("worktree.ps row key %q missing or not a string (got %#v) — would crash mobile-web!", requiredStringKey, rowMap[requiredStringKey])
		}
	}
	for _, requiredBoolKey := range []string{"isArchived", "isMainWorktree", "hasHostSidebarActivity", "isPinned", "isActive", "unread", "hasAttachedPty"} {
		if _, ok := rowMap[requiredBoolKey].(bool); !ok {
			t.Fatalf("worktree.ps row key %q missing or not a bool (got %#v)", requiredBoolKey, rowMap[requiredBoolKey])
		}
	}
	if _, hasLinkedPR := rowMap["linkedPR"]; !hasLinkedPR {
		t.Fatalf("worktree.ps row missing explicit linkedPR: null key: %#v", rowMap)
	}
	if _, ok := rowMap["agents"].([]any); !ok {
		t.Fatalf("worktree.ps row missing explicit agents: [] array: %#v", rowMap["agents"])
	}
	if rowMap["workspaceKind"] != "folder-workspace" {
		t.Fatalf("worktree.ps workspaceKind = %#v, want folder-workspace", rowMap["workspaceKind"])
	}

	var tabsRaw map[string]any
	callMobile("m-tabs", "session.tabs.list", map[string]any{"worktree": rowMap["worktreeId"]}, &tabsRaw)
	if _, ok := tabsRaw["tabs"].([]any); !ok {
		t.Fatalf("session.tabs.list missing explicit tabs: [] array: %#v", tabsRaw)
	}
	if _, hasActiveTab := tabsRaw["activeTabId"]; !hasActiveTab {
		t.Fatalf("session.tabs.list missing explicit activeTabId: null key: %#v", tabsRaw)
	}

	// Subscribe to `session.tabs.subscribe`, then tap `+ terminal` (`session.tabs.createTerminal`) and verify
	// immediate live PTY handle (`terminal: "term_..."` when `orca-terminal-host` is present) + `"updated"` stream push!
	var subInitial map[string]any
	callMobile("m-sub-tabs", "session.tabs.subscribe", map[string]any{"worktree": "id:" + rowMap["worktreeId"].(string)}, &subInitial)
	if subInitial["type"] != "snapshot" {
		t.Fatalf("session.tabs.subscribe initial frame = %#v, want type=snapshot", subInitial)
	}

	createReqRaw, _ := json.Marshal(map[string]any{
		"id":          "m-create-term",
		"deviceToken": decoded.DeviceToken,
		"method":      "session.tabs.createTerminal",
		"params": map[string]any{
			"worktree":         "id:" + rowMap["worktreeId"].(string),
			"clientMutationId": "mobile-create:test-1",
			"activate":         false,
			"select":           true,
			"navigation":       "caller",
		},
	})
	encCreate, _ := mobSess.SealText(string(createReqRaw))
	if err := wsConn.Write(ctx, websocket.MessageText, []byte(encCreate)); err != nil {
		t.Fatal(err)
	}

	var (
		gotCreateReply bool
		gotUpdatedPush bool
		createdTabID   string
	)
	for !(gotCreateReply && gotUpdatedPush) {
		_, frame, rErr := wsConn.Read(ctx)
		if rErr != nil {
			t.Fatalf("read after createTerminal: %v", rErr)
		}
		plain, oErr := mobSess.OpenText(string(frame))
		if oErr != nil {
			t.Fatal(oErr)
		}
		var resp orcarpc.Response
		if uErr := json.Unmarshal([]byte(plain), &resp); uErr != nil {
			t.Fatal(uErr)
		}
		switch resp.ID {
		case "m-create-term":
			if !resp.OK {
				t.Fatalf("session.tabs.createTerminal failed: %+v", resp.Error)
			}
			var res struct {
				Tab struct {
					ID       string `json:"id"`
					Terminal string `json:"terminal"`
					Status   string `json:"status"`
					IsActive bool   `json:"isActive"`
				} `json:"tab"`
			}
			if err := json.Unmarshal(resp.Result, &res); err != nil {
				t.Fatal(err)
			}
			if res.Tab.ID == "" || !res.Tab.IsActive {
				t.Fatalf("unexpected created tab: %+v", res.Tab)
			}
			if ptyBin != "" && (!strings.HasPrefix(res.Tab.Terminal, "term_") || res.Tab.Status != "ready") {
				t.Fatalf("expected live PTY handle on created tab when ptyBin present, got %+v", res.Tab)
			}
			createdTabID = res.Tab.ID
			gotCreateReply = true
		case "m-sub-tabs":
			var upd map[string]any
			if err := json.Unmarshal(resp.Result, &upd); err != nil {
				t.Fatal(err)
			}
			if upd["type"] == "updated" {
				gotUpdatedPush = true
			}
		}
	}

	if createdTabID != "" {
		var closeRes map[string]any
		// Drain until m-close-term arrives (a subscribe push may arrive concurrently).
		sendMobileFrame := func(reqID, method string, params map[string]any, out any) {
			reqRaw, _ := json.Marshal(map[string]any{
				"id":          reqID,
				"deviceToken": decoded.DeviceToken,
				"method":      method,
				"params":      params,
			})
			encFrame, _ := mobSess.SealText(string(reqRaw))
			if err := wsConn.Write(ctx, websocket.MessageText, []byte(encFrame)); err != nil {
				t.Fatal(err)
			}
			for {
				_, frame, rErr := wsConn.Read(ctx)
				if rErr != nil {
					t.Fatal(rErr)
				}
				plain, oErr := mobSess.OpenText(string(frame))
				if oErr != nil {
					t.Fatal(oErr)
				}
				var resp orcarpc.Response
				if err := json.Unmarshal([]byte(plain), &resp); err != nil {
					t.Fatal(err)
				}
				if resp.ID == reqID {
					if !resp.OK {
						t.Fatalf("%s failed: %+v", method, resp.Error)
					}
					if out != nil && len(resp.Result) > 0 {
						if err := json.Unmarshal(resp.Result, out); err != nil {
							t.Fatal(err)
						}
					}
					return
				}
			}
		}

		// Create a 2nd terminal tab with `launchAgent: "claude"` AND a standalone PTY (so there are 3 tabs total),
		// verify Mobile agent icon metadata + `terminal.updateViewport` nested `{ viewport: { cols, rows } }`,
		// then close 1 tab at a time to verify closing 1 tab NEVER closes sibling tabs!
		var created2 struct {
			Tab struct {
				ID          string                         `json:"id"`
				Terminal    string                         `json:"terminal"`
				LaunchAgent string                         `json:"launchAgent"`
				AgentStatus *orcarpc.SessionTabAgentStatus `json:"agentStatus"`
			} `json:"tab"`
		}
		sendMobileFrame("m-create-term-a", "session.tabs.createTerminal", map[string]any{
			"worktree": "id:" + rowMap["worktreeId"].(string),
			"title":    "\u2733 Claude Code",
			"activate": true,
		}, &created2)
		if ptyBin != "" && created2.Tab.Terminal != "" {
			// Verify nested `terminal.updateViewport` (Mobile's exact wire payload) succeeds!
			var vpRes map[string]any
			sendMobileFrame("m-update-vp", "terminal.updateViewport", map[string]any{
				"terminal": created2.Tab.Terminal,
				"client":   map[string]any{"id": "mob-client-1", "type": "mobile"},
				"viewport": map[string]any{"cols": 88, "rows": 65},
			}, &vpRes)
			if vpRes["updated"] != true || vpRes["applied"] != true {
				t.Fatalf("expected updated=true and applied=true from terminal.updateViewport, got %+v", vpRes)
			}
			// Verify `session.tabs.list` surfaces `agentStatus.agentType == "claude"` on the live terminal tab!
			var snapWithAgent orcarpc.SessionTabsSnapshot
			sendMobileFrame("m-tabs-agent", "session.tabs.list", map[string]any{
				"worktree": "id:" + rowMap["worktreeId"].(string),
			}, &snapWithAgent)
			foundTabAgent := false
			for _, tb := range snapWithAgent.Tabs {
				if tb.ID == created2.Tab.ID && tb.AgentStatus != nil && tb.AgentStatus.AgentType == "claude" {
					foundTabAgent = true
				}
			}
			if !foundTabAgent {
				t.Fatalf("expected session.tabs.list to include agentStatus.agentType=claude for %s, got %+v", created2.Tab.ID, snapWithAgent.Tabs)
			}
			// Verify `worktree.ps` includes the running terminal agent icon row!
			var psWithAgent map[string]any
			sendMobileFrame("m-ps-agent", "worktree.ps", map[string]any{"limit": 100}, &psWithAgent)
			psRows, _ := psWithAgent["worktrees"].([]any)
			foundClaudeAgentRow := false
			for _, r := range psRows {
				rm, _ := r.(map[string]any)
				if rm["worktreeId"] == rowMap["worktreeId"] {
					ags, _ := rm["agents"].([]any)
					for _, ag := range ags {
						agm, _ := ag.(map[string]any)
						if agm["agentType"] == "claude" {
							foundClaudeAgentRow = true
						}
					}
				}
			}
			if !foundClaudeAgentRow {
				t.Fatalf("expected worktree.ps worktrees[].agents[] to include claude terminal agent, got %+v", psRows)
			}

			// Verify end-to-end Mobile-Fit hold & Desktop Restore banner event flow:
			// 1) Connect a real Gorca Desktop client (`orcarpc.Connect`) and subscribe via `SubscribeWithEvents`.
			deskClient, dErr := orcarpc.Connect(ctx, orcarpc.ConnectOptions{
				RuntimeInfo:   &orcad.RuntimeInfo{UserDataDir: srvRoot, Metadata: meta},
				CredentialDir: t.TempDir(),
				ClientID:      "gorca-desktop-test",
			})
			if dErr != nil {
				t.Fatalf("Desktop orcarpc.Connect failed: %v", dErr)
			}
			defer deskClient.Close()

			muxEventsCh := make(chan orcarpc.MultiplexStreamEvent, 16)
			snapshots := make(chan orcarpc.SnapshotStartPayload, 4)
			deskStreamID, dSubErr := deskClient.Mux.SubscribeWithEvents(
				ctx,
				created2.Tab.Terminal,
				132,
				42,
				"desk-sess-1",
				func(frame orcarpc.TerminalStreamFrame) {
					if frame.Opcode != orcarpc.OpSnapshotStart {
						return
					}
					var snap orcarpc.SnapshotStartPayload
					if json.Unmarshal(frame.Payload, &snap) == nil {
						select {
						case snapshots <- snap:
						default:
						}
					}
				},
				func(ev orcarpc.MultiplexStreamEvent) {
					select {
					case muxEventsCh <- ev:
					default:
					}
				},
			)
			if dSubErr != nil {
				t.Fatalf("Desktop SubscribeWithEvents failed: %v", dSubErr)
			}

			waitFitMode := func(wantMode string) orcarpc.MultiplexStreamEvent {
				timeout := time.After(3 * time.Second)
				for {
					select {
					case ev := <-muxEventsCh:
						if ev.Type == "fit-override-changed" && ev.Mode == wantMode {
							return ev
						}
					case <-timeout:
						t.Fatalf("timed out waiting for fit-override-changed mode=%q on desktop multiplex", wantMode)
					}
				}
			}
			readSnapshot := func() orcarpc.SnapshotStartPayload {
				t.Helper()
				select {
				case snap := <-snapshots:
					return snap
				case <-ctx.Done():
					t.Fatal("timed out waiting for a desktop snapshot")
					return orcarpc.SnapshotStartPayload{}
				}
			}
			snapshotAfterLayout := func(id int) orcarpc.SnapshotStartPayload {
				t.Helper()
				// The request follows the layout frame on the same socket.
				if err := deskClient.Mux.SendSnapshotRequest(deskStreamID, id); err != nil {
					t.Fatal(err)
				}
				return readSnapshot()
			}

			// Initial attach sees mobile-fit (88x65) already set by m-update-vp above!
			initFitEv := waitFitMode("mobile-fit")
			if initFitEv.Cols != 88 || initFitEv.Rows != 65 {
				t.Fatalf("expected initial mobile-fit 88x65 on desktop attach, got %+v", initFitEv)
			}
			_ = readSnapshot() // discard the initial attach snapshot before requesting another

			// Neither passive layout nor a focus claim may take the phone's viewport.
			var vpAfterClaim struct {
				Applied bool `json:"applied"`
			}
			if err := deskClient.Call(ctx, "terminal.updateViewport", map[string]any{
				"terminal": created2.Tab.Terminal,
				"client":   map[string]any{"id": "gorca-desktop-test", "type": "desktop"},
				"viewport": orcarpc.ViewportSize{Cols: 132, Rows: 42},
				"claim":    true,
			}, &vpAfterClaim); err != nil || vpAfterClaim.Applied {
				t.Fatalf("desktop viewport claim under phone fit: applied=%v err=%v", vpAfterClaim.Applied, err)
			}
			if err := deskClient.Mux.SendResize(deskStreamID, 132, 42); err != nil {
				t.Fatalf("Desktop SendResize failed: %v", err)
			}
			if err := deskClient.Mux.SendClaimViewport(deskStreamID, 132, 42); err != nil {
				t.Fatalf("Desktop SendClaimViewport failed: %v", err)
			}
			if snap := snapshotAfterLayout(1); snap.Cols != 88 || snap.Rows != 65 {
				t.Fatalf("desktop layout clobbered mobile 88x65 PTY: got %dx%d", snap.Cols, snap.Rows)
			}
			var dispMode map[string]any
			if err := deskClient.Call(ctx, "terminal.getDisplayMode", map[string]any{"terminal": created2.Tab.Terminal}, &dispMode); err != nil {
				t.Fatal(err)
			}
			if dispMode["isPhoneFitted"] != true {
				t.Fatalf("expected isPhoneFitted=true while held in mobile-fit, got %+v", dispMode)
			}

			// 3) Desktop user clicks "Restore" -> TerminalRestoreFit + SendClaimViewport(132, 42) reclaims PTY to 132x42!
			restored, rErr := deskClient.TerminalRestoreFit(ctx, created2.Tab.Terminal, nil)
			if rErr != nil || !restored {
				t.Fatalf("TerminalRestoreFit failed: restored=%v err=%v", restored, rErr)
			}
			if err := deskClient.Mux.SendClaimViewport(deskStreamID, 132, 42); err != nil {
				t.Fatalf("Desktop SendClaimViewport after restore failed: %v", err)
			}
			if snap := snapshotAfterLayout(2); snap.Cols != 132 || snap.Rows != 42 {
				t.Fatalf("expected desktop 132x42 PTY after restore: got %dx%d", snap.Cols, snap.Rows)
			}
			_ = waitFitMode("desktop-fit")

			var dispModeAfter map[string]any
			if err := deskClient.Call(ctx, "terminal.getDisplayMode", map[string]any{"terminal": created2.Tab.Terminal}, &dispModeAfter); err != nil {
				t.Fatal(err)
			}
			if dispModeAfter["isPhoneFitted"] != false {
				t.Fatalf("expected isPhoneFitted=false after TerminalRestoreFit, got %+v", dispModeAfter)
			}
		}

		var standaloneTerm struct {
			Terminal orcarpc.TerminalInfo `json:"terminal"`
		}
		if ptyBin != "" {
			sendMobileFrame("m-create-standalone", "terminal.create", map[string]any{
				"worktree": "id:" + rowMap["worktreeId"].(string),
				"title":    "Standalone Shell",
			}, &standaloneTerm)
		}

		// Close ONLY createdTabID while created2 (+ standaloneTerm if ptyBin != "") are open!
		sendMobileFrame("m-close-term", "session.tabs.close", map[string]any{
			"worktree": "id:" + rowMap["worktreeId"].(string),
			"tabId":    createdTabID,
			"reason":   "user",
		}, &closeRes)
		if closeRes["closed"] != true || closeRes["retirementConfirmed"] != true {
			t.Fatalf("expected closed=true and retirementConfirmed=true from session.tabs.close, got %+v", closeRes)
		}

		wantAfterFirstClose := 1
		if ptyBin != "" && standaloneTerm.Terminal.Handle != "" {
			wantAfterFirstClose = 2
		}
		var afterFirstClose orcarpc.SessionTabsSnapshot
		sendMobileFrame("m-list-after-first-close", "session.tabs.list", map[string]any{
			"worktree": "id:" + rowMap["worktreeId"].(string),
		}, &afterFirstClose)
		if len(afterFirstClose.Tabs) != wantAfterFirstClose {
			t.Fatalf("closing 1 tab must leave %d sibling tab(s) open, got %d: %+v", wantAfterFirstClose, len(afterFirstClose.Tabs), afterFirstClose.Tabs)
		}

		// Close standaloneTerm (if present) — created2 MUST STILL stay open!
		if ptyBin != "" && standaloneTerm.Terminal.Handle != "" {
			var closeStandaloneRes map[string]any
			sendMobileFrame("m-close-standalone", "session.tabs.close", map[string]any{
				"worktree": "id:" + rowMap["worktreeId"].(string),
				"tabId":    standaloneTerm.Terminal.Handle,
				"reason":   "user",
			}, &closeStandaloneRes)

			var afterSecondClose orcarpc.SessionTabsSnapshot
			sendMobileFrame("m-list-after-second-close", "session.tabs.list", map[string]any{
				"worktree": "id:" + rowMap["worktreeId"].(string),
			}, &afterSecondClose)
			if len(afterSecondClose.Tabs) != 1 || afterSecondClose.Tabs[0].ID != created2.Tab.ID {
				t.Fatalf("closing standalone PTY must leave created2 (%s) open, got %+v", created2.Tab.ID, afterSecondClose.Tabs)
			}
		}

		// Close the remaining tab (`created2`) via `session.tabs.closeLifecycle` -> must leave 0 tabs!
		targetCloseID := created2.Tab.Terminal
		if targetCloseID == "" {
			targetCloseID = created2.Tab.ID
		}
		var closeLifeRes map[string]any
		sendMobileFrame("m-close-lifecycle", "session.tabs.closeLifecycle", map[string]any{
			"worktree": "id:" + rowMap["worktreeId"].(string),
			"tabId":    targetCloseID,
			"reason":   "process-exit",
		}, &closeLifeRes)
		if closeLifeRes["closed"] != true || closeLifeRes["retirementConfirmed"] != true {
			t.Fatalf("expected retirementConfirmed from session.tabs.closeLifecycle, got %+v", closeLifeRes)
		}
		var afterLifecycleSnap orcarpc.SessionTabsSnapshot
		sendMobileFrame("m-list-after-lifecycle", "session.tabs.list", map[string]any{
			"worktree": "id:" + rowMap["worktreeId"].(string),
		}, &afterLifecycleSnap)
		if len(afterLifecycleSnap.Tabs) != 0 {
			t.Fatalf("expected 0 tabs after closing last tab (must not resurrect from tabsByWorktree), got %+v", afterLifecycleSnap.Tabs)
		}

		// Verify paged `files.readDir` (`limit: 500`) used by Orca Mobile explorer succeeds.
		var dirPage struct {
			Entries []orcarpc.DirEntry `json:"entries"`
			Total   int                `json:"total"`
			HasMore bool               `json:"hasMore"`
		}
		sendMobileFrame("m-paged-readdir", "files.readDir", map[string]any{
			"worktree":     "id:" + rowMap["worktreeId"].(string),
			"relativePath": "",
			"limit":        500,
		}, &dirPage)
		if dirPage.HasMore {
			t.Fatalf("unexpected hasMore on empty test repo: %+v", dirPage)
		}
	}

	// Also verify `agent.launchReplay` with Mobile's `intent` envelope returns canonical `AgentLaunchResult`.
	var launchRes struct {
		Outcome struct {
			Kind      string `json:"kind"`
			SessionID string `json:"sessionId"`
			Handle    string `json:"handle"`
		} `json:"outcome"`
		WorktreeID string `json:"worktreeId"`
		Receipt    struct {
			Mode   string `json:"mode"`
			Reason string `json:"reason"`
		} `json:"receipt"`
	}
	// Drain any `m-sub-tabs` updated push alongside `m-launch` by reading until `m-launch` arrives!
	launchReqRaw, _ := json.Marshal(map[string]any{
		"id":          "m-launch",
		"deviceToken": decoded.DeviceToken,
		"method":      "agent.launchReplay",
		"params": map[string]any{
			"operationId": "op-mobile-launch-1",
			"intent": map[string]any{
				"agent":   "claude",
				"surface": "chat",
				"target": map[string]any{
					"kind":     "existing",
					"worktree": "id:" + rowMap["worktreeId"].(string),
				},
			},
		},
	})
	encLaunch, _ := mobSess.SealText(string(launchReqRaw))
	if err := wsConn.Write(ctx, websocket.MessageText, []byte(encLaunch)); err != nil {
		t.Fatal(err)
	}
	for {
		_, frame, rErr := wsConn.Read(ctx)
		if rErr != nil {
			t.Fatal(rErr)
		}
		plain, oErr := mobSess.OpenText(string(frame))
		if oErr != nil {
			t.Fatal(oErr)
		}
		var resp orcarpc.Response
		if err := json.Unmarshal([]byte(plain), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.ID == "m-launch" {
			if !resp.OK {
				t.Fatalf("agent.launchReplay failed: %+v", resp.Error)
			}
			if err := json.Unmarshal(resp.Result, &launchRes); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if launchRes.Outcome.Kind != "structured" || launchRes.Outcome.Handle == "" || launchRes.WorktreeID != rowMap["worktreeId"] || launchRes.Receipt.Mode != "structured" {
		t.Fatalf("unexpected agent.launchReplay result: %+v", launchRes)
	}
	wsConn.CloseNow()

	// 4. Verify `LocalClient` with `SetUserDataRoot` (used by `Gorca` desktop pairing UI) automatically
	// recovers when `orcad` restarts under a new socket name (`o-<newPID>-*.sock`)!
	reloadingLC, err := orcarpc.ConnectLocal(ctx, srvRoot)
	if err != nil {
		t.Fatalf("ConnectLocal failed: %v", err)
	}
	firstRuntimeID := meta.RuntimeID
	stopSrv()
	<-doneCh

	var readyBuf2 bytes.Buffer
	runCtx2, stopSrv2 := context.WithCancel(ctx)
	doneCh2 := make(chan error, 1)
	go func() {
		doneCh2 <- RunWithOptions(runCtx2, srvRoot, "", "", "", &readyBuf2, RunOptions{
			AllowDeferredImport: true,
			WebClientRoot:       bundleDir,
		})
	}()
	defer func() {
		stopSrv2()
		<-doneCh2
	}()

	deadline2 := time.Now().Add(8 * time.Second)
	restarted := false
	for time.Now().Before(deadline2) {
		if m2, mErr := orcad.ReadRuntimeMetadata(srvRoot); mErr == nil && m2.RuntimeID != "" && m2.RuntimeID != firstRuntimeID {
			restarted = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !restarted {
		t.Fatal("timed out waiting for restarted orcad runtime metadata")
	}

	offerAfterRestart, err := reloadingLC.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "mobile",
		Address: "127.0.0.1",
	})
	if err != nil || !offerAfterRestart.Available {
		t.Fatalf("LocalClient failed to auto-reload new daemon socket after restart: res=%+v err=%v", offerAfterRestart, err)
	}
}
