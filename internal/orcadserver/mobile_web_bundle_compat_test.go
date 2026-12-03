package orcadserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestMobilePostConnectBundleAndCapabilityCompatibility(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	fakeHome := makeShortPhase6Dir(t, "gp-mw-home-")
	t.Setenv("HOME", fakeHome)
	t.Setenv("APPDATA", fakeHome)

	// Stage a verified multi-window mobile-web bundle (index.html + >48 KiB assets/app.js + .br + catalogs/en.json).
	bundleDir := filepath.Join(fakeHome, "mobile-web")
	if err := os.MkdirAll(filepath.Join(bundleDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "catalogs"), 0o755); err != nil {
		t.Fatal(err)
	}

	indexBytes := []byte("<!doctype html><html><body>orca-mobile-web</body></html>")
	indexBrBytes := []byte("br-index-compressed")
	appBytes := bytes.Repeat([]byte("console.log('orca-mobile-chunk');\n"), 2000) // ~68 KiB (> 49152 window)
	appBrBytes := bytes.Repeat([]byte("br-window-payload-"), 3000)                // ~54 KiB (> 49152 window)
	catBytes := []byte(`{"host.updateNotice.title":"Update Orca"}`)

	shaHex := func(b []byte) string {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}
	for rel, data := range map[string][]byte{
		"index.html":       indexBytes,
		"index.html.br":    indexBrBytes,
		"assets/app.js":    appBytes,
		"assets/app.js.br": appBrBytes,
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
	var readyBuf bytes.Buffer
	runCtx, stopSrv := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- RunWithOptions(runCtx, srvRoot, "", "", "", &readyBuf, RunOptions{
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

	// Reassemble `assets/app.js` over `mobileWeb.bundle.range` and verify SHA-256.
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
		if win.Encoding != "identity" {
			t.Fatalf("unexpected range encoding %q", win.Encoding)
		}
		chunk, dErr := base64.StdEncoding.DecodeString(win.DataBase64)
		if dErr != nil {
			t.Fatal(dErr)
		}
		gotRaw = append(gotRaw, chunk...)
		if win.EOF {
			break
		}
	}
	if shaHex(gotRaw) != shaHex(appBytes) {
		t.Fatalf("reassembled raw asset SHA-256 mismatch")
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
}
