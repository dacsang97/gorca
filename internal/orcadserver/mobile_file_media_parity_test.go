package orcadserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/text/unicode/norm"
)

func TestWriteBase64ChunkPreservesExecutableMode(t *testing.T) {
	dir := t.TempDir()
	cat := catalog{repos: []orcarpc.RepoInfo{{ID: "folder", Kind: "folder", Path: dir}}}
	send := func(path, content string, appendChunk bool, mode *int) *orcarpc.RPCError {
		t.Helper()
		params := mustJSON(map[string]any{
			"worktree": "id:folder::" + dir, "relativePath": path,
			"contentBase64": base64.StdEncoding.EncodeToString([]byte(content)),
			"append":        appendChunk, "createMode": mode,
		})
		_, err, handled := cat.dispatchFilesExtra(t.Context(), nil, localrpc.Request{
			Method: "files.writeBase64Chunk", Params: params,
		})
		if !handled {
			t.Fatal("files.writeBase64Chunk not handled")
		}
		return err
	}
	mode := 0o500
	if err := send("script", "a", false, &mode); err != nil {
		t.Fatal(err)
	}
	if err := send("script", "b", true, nil); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "script")
	if got, err := os.ReadFile(script); err != nil || string(got) != "ab" {
		t.Fatalf("script content = %q, err = %v", got, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(script)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o700 {
			t.Fatalf("script mode = %o, want 700", got)
		}
	}
	for _, invalid := range []int{-1, 0o1000} {
		if err := send("invalid", "", false, &invalid); err == nil || err.Code != "invalid_argument" {
			t.Fatalf("mode %d: expected invalid_argument, got %v", invalid, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "invalid")); !os.IsNotExist(err) {
		t.Fatalf("invalid upload should not create a file: %v", err)
	}
}

func findLiveTestPtyHost(t *testing.T) string {
	t.Helper()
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
		t.Skip("orca-terminal-host binary not available for live Mobile parity test")
	}
	return ptyBin
}

func sampleTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(30 * x), G: uint8(30 * y), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sampleTestJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 12, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 12; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 220, G: uint8(18 * x), B: uint8(18 * y), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func startPairedMobileServerFixture(t *testing.T) (
	ctx context.Context,
	lc *orcarpc.LocalClient,
	wsMobA *orcarpc.WSClient,
	devIDA string,
	wsMobB *orcarpc.WSClient,
	wtA orcarpc.WorktreeInfo,
	wtB orcarpc.WorktreeInfo,
	fakeHome string,
) {
	t.Helper()
	ptyBin := findLiveTestPtyHost(t)
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	fakeHome = makeShortTestDir(t, "gp-p4-mob-")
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

	projA := filepath.Join(fakeHome, "proj-alpha")
	projB := filepath.Join(fakeHome, "proj-beta")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projB, 0o755); err != nil {
		t.Fatal(err)
	}

	var readyBuf bytes.Buffer
	runCtx, stopSrv := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- RunWithOptions(runCtx, srvRoot, "", ptyBin, "", &readyBuf, RunOptions{
			AllowDeferredImport: true,
		})
	}()
	t.Cleanup(func() {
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
	})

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

	var err error
	lc, err = orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lc.Close() })

	if err := lc.Call(ctx, "repo.add", map[string]any{"kind": "folder", "path": projA}, nil); err != nil {
		t.Fatalf("repo.add projA: %v", err)
	}
	if err := lc.Call(ctx, "repo.add", map[string]any{"kind": "folder", "path": projB}, nil); err != nil {
		t.Fatalf("repo.add projB: %v", err)
	}
	var wtList struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := lc.Call(ctx, "worktree.list", map[string]any{}, &wtList); err != nil || len(wtList.Worktrees) < 2 {
		t.Fatalf("worktree.list: %v (%+v)", err, wtList.Worktrees)
	}
	for _, w := range wtList.Worktrees {
		if strings.Contains(w.Path, "proj-alpha") {
			wtA = w
		} else if strings.Contains(w.Path, "proj-beta") {
			wtB = w
		}
	}
	if wtA.ID == "" || wtB.ID == "" {
		t.Fatalf("failed to resolve projA/projB worktrees: %+v", wtList.Worktrees)
	}

	pairMobile := func() (*orcarpc.WSClient, string) {
		offer, pErr := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
			Scope:   "mobile",
			Address: "127.0.0.1",
		})
		if pErr != nil || !offer.Available {
			t.Fatalf("CreatePairingOffer: %v", pErr)
		}
		dec, dErr := orcarpc.DecodePairingOffer(offer.PairingURL)
		if dErr != nil {
			t.Fatal(dErr)
		}
		pin, kErr := orcarpc.DecodeBase64Key32(dec.PublicKeyB64)
		if kErr != nil {
			t.Fatal(kErr)
		}
		ws := orcarpc.NewWSClient(orcarpc.WSClientConfig{
			Endpoint:         dec.Endpoint,
			DeviceToken:      dec.DeviceToken,
			PinnedDesktopPub: pin,
			DisableReconnect: true,
		})
		if cErr := ws.Connect(ctx); cErr != nil {
			t.Fatalf("ws.Connect: %v", cErr)
		}
		t.Cleanup(func() { _ = ws.Close() })
		return ws, dec.PairedDeviceID
	}

	wsMobA, devIDA = pairMobile()
	wsMobB, _ = pairMobile()
	return ctx, lc, wsMobA, devIDA, wsMobB, wtA, wtB, fakeHome
}

func TestMobileFileOpenAndDiffCallerNavigationAndInventory(t *testing.T) {
	ctx, lc, wsMob, _, _, wtA, _, _ := startPairedMobileServerFixture(t)

	pngBytes := sampleTestPNG(t)
	if err := os.MkdirAll(filepath.Join(wtA.Path, "src", "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtA.Path, "src", "app.ts"), []byte("export const answer = 42;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtA.Path, "README.md"), []byte("# Hello Mobile\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtA.Path, "src", "assets", "logo.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// Create an active desktop terminal tab so we can prove `navigation: "caller"` (and default)
	// registers the opened file/diff tab in `session.tabs.list` BEFORE replying while leaving desktop focus untouched.
	var createdTerm struct {
		Tab orcarpc.SessionTabItem `json:"tab"`
	}
	if err := lc.Call(ctx, "session.tabs.createTerminal", map[string]any{
		"worktree": "id:" + wtA.ID,
	}, &createdTerm); err != nil || createdTerm.Tab.ID == "" {
		t.Fatalf("session.tabs.createTerminal: %v", err)
	}

	var beforeSnap orcarpc.SessionTabsSnapshot
	if err := lc.Call(ctx, "session.tabs.list", map[string]any{"worktree": "id:" + wtA.ID}, &beforeSnap); err != nil {
		t.Fatalf("session.tabs.list before: %v", err)
	}
	desktopActiveTab := beforeSnap.ActiveTabID
	desktopActiveGroup := beforeSnap.ActiveGroupID
	if desktopActiveTab == "" {
		t.Fatalf("expected active desktop tab before files.open: %+v", beforeSnap)
	}

	// 1. Default (`navigation: "caller"`) `files.open` on code, markdown, and image files.
	type fileCase struct {
		rel         string
		wantKind    string
		wantTabType string
	}
	cases := []fileCase{
		{rel: "src/app.ts", wantKind: "text", wantTabType: "file"},
		{rel: "README.md", wantKind: "markdown", wantTabType: "markdown"},
		{rel: "src/assets/logo.png", wantKind: "image", wantTabType: "file"},
	}
	if runtime.GOOS != "windows" {
		const name = `report\draft.md`
		if err := os.WriteFile(filepath.Join(wtA.Path, name), []byte("# Draft\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Content string `json:"content"`
		}
		if err := wsMob.Call(ctx, "files.read", map[string]any{
			"worktree": "id:" + wtA.ID, "relativePath": name,
		}, &reply); err != nil || reply.Content != "# Draft\n" {
			t.Fatalf("files.read(%q) = %q, %v", name, reply.Content, err)
		}
		cases = append(cases, fileCase{rel: name, wantKind: "markdown", wantTabType: "markdown"})
	}
	for _, tc := range cases {
		var openReply struct {
			Worktree     string `json:"worktree"`
			RelativePath string `json:"relativePath"`
			Kind         string `json:"kind"`
			Opened       bool   `json:"opened"`
		}
		if err := wsMob.Call(ctx, "files.open", map[string]any{
			"worktree":     "id:" + wtA.ID,
			"relativePath": tc.rel,
			"line":         1,
			"column":       1,
		}, &openReply); err != nil {
			t.Fatalf("files.open(%s): %v", tc.rel, err)
		}
		if !openReply.Opened || openReply.RelativePath != tc.rel || openReply.Kind != tc.wantKind {
			t.Fatalf("files.open(%s) reply = %+v, want kind=%s opened=true", tc.rel, openReply, tc.wantKind)
		}

		// Tab MUST already exist in `session.tabs.list` immediately after reply, while desktop activeTabId stays untouched!
		var snap orcarpc.SessionTabsSnapshot
		if err := wsMob.Call(ctx, "session.tabs.list", map[string]any{"worktree": "id:" + wtA.ID}, &snap); err != nil {
			t.Fatalf("session.tabs.list after files.open(%s): %v", tc.rel, err)
		}
		if snap.ActiveTabID != desktopActiveTab || snap.ActiveGroupID != desktopActiveGroup {
			t.Fatalf("caller-scoped files.open stole desktop focus: got (%s, %s), want (%s, %s)",
				snap.ActiveTabID, snap.ActiveGroupID, desktopActiveTab, desktopActiveGroup)
		}
		if !slices.ContainsFunc(snap.Tabs, func(it orcarpc.SessionTabItem) bool {
			return it.Type == tc.wantTabType && it.RelativePath == tc.rel && it.Mode == "edit"
		}) {
			t.Fatalf("opened file %s missing from session.tabs.list inventory: %+v", tc.rel, snap.Tabs)
		}
	}

	// 2. `files.openDiff` preserves `mode: "diff"` and `diffSource: "staged"` (never turning diff into a regular edit tab).
	var diffReply struct {
		Worktree     string `json:"worktree"`
		RelativePath string `json:"relativePath"`
		Kind         string `json:"kind"`
		Opened       bool   `json:"opened"`
	}
	if err := wsMob.Call(ctx, "files.openDiff", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"relativePath": "src/app.ts",
		"staged":       true,
		"navigation":   "caller",
	}, &diffReply); err != nil {
		t.Fatalf("files.openDiff: %v", err)
	}
	if !diffReply.Opened || diffReply.Kind != "text" {
		t.Fatalf("unexpected files.openDiff reply: %+v", diffReply)
	}
	var afterDiff orcarpc.SessionTabsSnapshot
	if err := wsMob.Call(ctx, "session.tabs.list", map[string]any{"worktree": "id:" + wtA.ID}, &afterDiff); err != nil {
		t.Fatal(err)
	}
	if afterDiff.ActiveTabID != desktopActiveTab {
		t.Fatalf("files.openDiff stole desktop active tab: got %s, want %s", afterDiff.ActiveTabID, desktopActiveTab)
	}
	if !slices.ContainsFunc(afterDiff.Tabs, func(it orcarpc.SessionTabItem) bool {
		return it.Type == "file" && it.RelativePath == "src/app.ts" && it.Mode == "diff" && it.DiffSource == "staged"
	}) {
		t.Fatalf("staged diff tab missing or misclassified in session.tabs.list: %+v", afterDiff.Tabs)
	}

	// A missing path is only a diff target if Git knows about the change.
	if err := wsMob.Call(ctx, "files.openDiff", map[string]any{
		"worktree": "id:" + wtA.ID, "relativePath": "src/does-not-exist.ts",
	}, nil); err == nil || !strings.Contains(err.Error(), "ENOENT") {
		t.Fatalf("files.openDiff on unknown path: want ENOENT, got %v", err)
	}

	// 3. Negative cases: ENOENT, EISDIR, column-without-line, and renderer_unavailable when catalog has no store.
	if err := wsMob.Call(ctx, "files.open", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"relativePath": "src/does-not-exist.ts",
	}, nil); err == nil || !strings.Contains(err.Error(), "ENOENT") {
		t.Fatalf("expected ENOENT for missing file, got %v", err)
	}
	if err := wsMob.Call(ctx, "files.open", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"relativePath": "src/assets",
	}, nil); err == nil || !strings.Contains(err.Error(), "EISDIR") {
		t.Fatalf("expected EISDIR for directory, got %v", err)
	}
	if err := wsMob.Call(ctx, "files.open", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"relativePath": "src/app.ts",
		"column":       4,
	}, nil); err == nil {
		t.Fatal("expected error when column is passed without line")
	}

	headlessCat := catalog{repos: []orcarpc.RepoInfo{{ID: "folder", Kind: "folder", Path: wtA.Path}}}
	rawParams, _ := json.Marshal(map[string]any{"worktree": "id:folder::" + wtA.Path, "relativePath": "src/app.ts"})
	if _, rpcErr, handled := headlessCat.dispatchFilesExtra(ctx, nil, localrpc.Request{Method: "files.open", Params: rawParams}); !handled || rpcErr == nil || rpcErr.Code != "renderer_unavailable" {
		t.Fatalf("expected renderer_unavailable when store is nil, got handled=%v err=%+v", handled, rpcErr)
	}
}

func TestMissingDiffPathDistinguishesDeletedFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join("src", "app.ts")
	if err := os.Mkdir(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, path), []byte("app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if _, stderr, err := runGitCommand(t.Context(), dir, 5*time.Second, args...); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, stderr)
		}
	}
	git("init")
	git("add", "--", "src/app.ts")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "track app")
	if err := os.Remove(filepath.Join(dir, path)); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if gitReportsMissingDiffPath(t.Context(), root, filepath.Join("src", "*.ts")) {
		t.Fatal("a wildcard-shaped missing filename matched the deleted file")
	}
	if !gitReportsMissingDiffPath(t.Context(), root, path) {
		t.Fatal("unstaged deletion lost its diff")
	}
	git("add", "-u", "--", "src/app.ts")
	if !gitReportsMissingDiffPath(t.Context(), root, path) {
		t.Fatal("staged deletion lost its diff")
	}
}

func TestResolveTerminalDiagnosticFilePaths(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"spec", "Photos(3)"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"spec/calc_spec.rb", "math.cpp", "app.nim"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(file)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s, _ := newTestParityServer(t)
	s.catalog.server = s
	call := func(method string, params any) any {
		t.Helper()
		out, rpcErr := s.dispatchLocal(t.Context(), localrpc.Request{ID: method, Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		return out
	}
	call("repo.add", map[string]string{"path": root, "kind": "folder"})
	var listed worktreeList
	if err := json.Unmarshal(mustJSON(call("worktree.list", nil)), &listed); err != nil || len(listed.Worktrees) != 1 {
		t.Fatalf("expected one registered workspace, got %+v (%v)", listed, err)
	}

	for _, tc := range []struct {
		raw, path string
		directory bool
	}{
		{raw: "./spec/calc_spec.rb[1:3]", path: "spec/calc_spec.rb"},
		{raw: "./spec/calc_spec.rb[1:1,1:4]", path: "spec/calc_spec.rb"},
		{raw: "math.cpp(9)", path: "math.cpp"},
		{raw: "Loc: [math.cpp(9)]", path: "math.cpp"},
		{raw: "app.nim(12)   main", path: "app.nim"},
		{raw: "app.nim(12, 4) template/generic instantiation from here", path: "app.nim"},
		{raw: "./Photos(3)", path: "Photos(3)", directory: true},
	} {
		res := call("files.resolveTerminalPath", map[string]string{
			"worktree": "id:" + listed.Worktrees[0].ID,
			"pathText": tc.raw,
		}).(map[string]any)
		if res["exists"] != true || res["relativePath"] != tc.path || res["isDirectory"] != tc.directory {
			t.Errorf("%q: got %+v; want path %q, directory %t", tc.raw, res, tc.path, tc.directory)
		}
	}
}

func TestTerminalFileURIRejectsNetworkPaths(t *testing.T) {
	for _, input := range []string{
		"file://server/share/file",
		"file:////server/share/file",
		"file:///%5Cserver%5Cshare",
		"file://localhost/%5Cserver/share",
		"file://localhost%2Fshare/file",
	} {
		if path, isURI, rejected := parseTerminalInputPath(input); path != "" || !isURI || !rejected {
			t.Errorf("%s: got path %q, isURI %t, rejected %t", input, path, isURI, rejected)
		}
	}
	if path, isURI, rejected := parseTerminalInputPath("file://localhost/tmp/example"); path != filepath.FromSlash("/tmp/example") || !isURI || rejected {
		t.Errorf("local URI: got path %q, isURI %t, rejected %t", path, isURI, rejected)
	}
}

func TestResolveTerminalPathMacWorkspaceUnicodePrefix(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS local workspaces fold Unicode path spellings")
	}
	parent := t.TempDir()
	root := filepath.Join(parent, "Caf\u00e9")
	alias := filepath.Join(parent, "Cafe\u0301")
	suffix := "re\u0301sume\u0301.md"
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, suffix), []byte("workspace file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(alias, suffix)); os.IsNotExist(err) {
		t.Skip("test filesystem distinguishes NFC and NFD paths")
	} else if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(parent, "outside.md")
	if err := os.WriteFile(outside, []byte("not a workspace file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape.md")); err != nil {
		t.Fatal(err)
	}

	s, _ := newTestParityServer(t)
	s.catalog.server = s
	ctx := t.Context()
	call := func(method string, params any) any {
		t.Helper()
		out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: method, Method: method, Params: mustJSON(params)})
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		return out
	}
	call("repo.add", map[string]string{"path": root, "kind": "folder"})
	var listed worktreeList
	if err := json.Unmarshal(mustJSON(call("worktree.list", nil)), &listed); err != nil || len(listed.Worktrees) != 1 {
		t.Fatalf("expected one registered workspace, got %+v (%v)", listed, err)
	}
	wt := listed.Worktrees[0]
	canonRoot := canonicalExistingRoot(wt.Path)
	other := filepath.Join(filepath.Dir(canonRoot), norm.NFD.String(filepath.Base(canonRoot)))
	if other == canonRoot {
		other = filepath.Join(filepath.Dir(canonRoot), norm.NFC.String(filepath.Base(canonRoot)))
	}
	target := filepath.Join(other, suffix)
	res := call("files.resolveTerminalPath", map[string]string{
		"worktree": "id:" + wt.ID,
		"pathText": target + ":3:4",
	}).(map[string]any)
	open, _ := res["openTarget"].(map[string]any)
	if res["exists"] != true || res["worktree"] != wt.ID || res["relativePath"] != suffix ||
		open["kind"] != "worktree-file" || open["relativePath"] != suffix {
		t.Fatalf("alternate Unicode root spelling did not resolve to workspace file: %+v", res)
	}

	if _, ok := pathContainedWithinRoot(target, canonRoot, false); ok {
		t.Fatal("exact matching treated different Unicode spellings as equivalent")
	}
	wrongCase := filepath.Join(filepath.Dir(other), strings.ToLower(filepath.Base(other)), suffix)
	if _, ok := pathContainedWithinRoot(wrongCase, canonRoot, true); ok {
		t.Fatal("Unicode folding also folded case")
	}
	if _, ok := pathContainedWithinRoot(filepath.Join(other, "escape.md"), canonRoot, true); ok {
		t.Fatal("folded containment allowed a symlink to escape the registered root")
	}
	sibling := other + "-sibling"
	if err := os.Mkdir(sibling, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok := pathContainedWithinRoot(sibling, canonRoot, true); ok {
		t.Fatal("folded containment matched a partial root component")
	}
}

func TestMobileFileResolvePathsPreviewArtifactGrantsAndSavedAttachments(t *testing.T) {
	ctx, lc, wsMobA, devIDA, wsMobB, wtA, wtB, fakeHome := startPairedMobileServerFixture(t)

	// Populate workspace files, images, fake image, and an outside-of-workspace artifact file.
	subDir := filepath.Join(wtA.Path, "packages", "ui")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codeFile := filepath.Join(subDir, "button.tsx")
	if err := os.WriteFile(codeFile, []byte("export function Button() { return null; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pngBytes := sampleTestPNG(t)
	jpgBytes := sampleTestJPEG(t)
	if err := os.WriteFile(filepath.Join(wtA.Path, "diagram.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtA.Path, "photo.jpg"), jpgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtA.Path, "corrupt.png"), []byte("not actually a PNG image"), 0o644); err != nil {
		t.Fatal(err)
	}
	siblingFile := filepath.Join(wtB.Path, "shared.md")
	if err := os.WriteFile(siblingFile, []byte("# Shared Sibling Doc\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	outsideDir := filepath.Join(fakeHome, "outside-artifacts")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideNote := filepath.Join(outsideDir, "plan.md")
	const outsideOriginal = "# Read-Only Plan\nDo not allow Mobile write!\n"
	if err := os.WriteFile(outsideNote, []byte(outsideOriginal), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideImg := filepath.Join(outsideDir, "capture.png")
	if err := os.WriteFile(outsideImg, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Symlink(outsideNote, filepath.Join(wtA.Path, "escape-link.md"))
	}

	// 1. `files.pathsExist` returns an ordered array matching requested `relativePaths` (rejecting escape/missing cleanly).
	var existItems []struct {
		Exists bool   `json:"exists"`
		Error  string `json:"error"`
	}
	reqPaths := []string{"packages/ui/button.tsx", "packages/ui", "missing.ts", "../outside-artifacts/plan.md"}
	if runtime.GOOS != "windows" {
		reqPaths = append(reqPaths, "escape-link.md")
	}
	if err := wsMobA.Call(ctx, "files.pathsExist", map[string]any{
		"worktree":      "id:" + wtA.ID,
		"relativePaths": reqPaths,
	}, &existItems); err != nil {
		t.Fatalf("files.pathsExist: %v", err)
	}
	if len(existItems) != len(reqPaths) ||
		!existItems[0].Exists ||
		!existItems[1].Exists ||
		existItems[2].Exists ||
		existItems[3].Exists || existItems[3].Error == "" {
		t.Fatalf("unexpected files.pathsExist items: %+v", existItems)
	}
	if runtime.GOOS != "windows" && existItems[4].Exists {
		t.Fatalf("files.pathsExist followed symlink escaping workspace root: %+v", existItems[4])
	}

	// 2. Live terminal in subdirectory (`packages/ui`) resolves relative `./button.tsx:12:4` via authenticated PTY CWD,
	//    ignores unverified client `cwd` outside workspaces, resolves `file://` + `~/`, and resolves sibling worktree when `crossWorkspace: true`.
	shellCmd := "/bin/sh"
	if runtime.GOOS == "windows" {
		shellCmd = "cmd.exe"
	}
	var createdTerm struct {
		Terminal orcarpc.TerminalInfo `json:"terminal"`
	}
	if err := wsMobA.Call(ctx, "terminal.create", map[string]any{
		"worktree": "id:" + wtA.ID,
		"cwd":      subDir,
		"shell":    shellCmd,
	}, &createdTerm); err != nil {
		t.Fatalf("terminal.create in subdir: %v", err)
	}

	var resolvedInSubdir struct {
		Worktree     string `json:"worktree"`
		RelativePath string `json:"relativePath"`
		Exists       bool   `json:"exists"`
		IsDirectory  bool   `json:"isDirectory"`
		OpenTarget   struct {
			Kind         string `json:"kind"`
			RelativePath string `json:"relativePath"`
		} `json:"openTarget"`
	}
	if err := wsMobA.Call(ctx, "files.resolveTerminalPath", map[string]any{
		"worktree": "id:" + wtA.ID,
		"terminal": createdTerm.Terminal.Handle,
		"pathText": "./button.tsx:12:4",
		"cwd":      outsideDir, // untrusted client CWD outside workspace MUST NOT override live terminal CWD
	}, &resolvedInSubdir); err != nil {
		t.Fatalf("files.resolveTerminalPath subdir: %v", err)
	}
	if !resolvedInSubdir.Exists || resolvedInSubdir.RelativePath != "packages/ui/button.tsx" || resolvedInSubdir.OpenTarget.Kind != "worktree-file" {
		t.Fatalf("unexpected subdir resolution: %+v", resolvedInSubdir)
	}

	// Unverified client CWD pointing outside workspaces without live terminal must NOT grant relative access to outside files!
	var spoofedCWD struct {
		Exists bool `json:"exists"`
	}
	if err := wsMobA.Call(ctx, "files.resolveTerminalPath", map[string]any{
		"worktree": "id:" + wtA.ID,
		"pathText": "plan.md",
		"cwd":      outsideDir,
	}, &spoofedCWD); err != nil {
		t.Fatalf("files.resolveTerminalPath spoofed cwd: %v", err)
	}
	if spoofedCWD.Exists {
		t.Fatal("untrusted client CWD outside workspace resolved relative outside file!")
	}

	// Sibling worktree resolution (`crossWorkspace: true`) returns `worktree-file` owned by `wtB` (NOT an out-of-root grant).
	var resolvedSibling struct {
		Worktree     string `json:"worktree"`
		RelativePath string `json:"relativePath"`
		Exists       bool   `json:"exists"`
		OpenTarget   struct {
			Kind string `json:"kind"`
		} `json:"openTarget"`
	}
	if err := wsMobA.Call(ctx, "files.resolveTerminalPath", map[string]any{
		"worktree":       "id:" + wtA.ID,
		"pathText":       "file://" + filepath.ToSlash(siblingFile) + "#L3",
		"crossWorkspace": true,
	}, &resolvedSibling); err != nil {
		t.Fatalf("files.resolveTerminalPath sibling: %v", err)
	}
	if !resolvedSibling.Exists || resolvedSibling.Worktree != wtB.ID || resolvedSibling.RelativePath != "shared.md" || resolvedSibling.OpenTarget.Kind != "worktree-file" {
		t.Fatalf("unexpected sibling resolution: %+v (want wtB=%s)", resolvedSibling, wtB.ID)
	}

	// 3. `files.readPreview` & `files.readChatImage`: valid PNG/JPEG base64, corrupt blob rejected, >3 MiB paired budget -> `file_too_large` + `files.readChunk` base64 reconstruction.
	var imgPreview struct {
		Content  string `json:"content"`
		IsBinary bool   `json:"isBinary"`
		IsImage  bool   `json:"isImage"`
		MimeType string `json:"mimeType"`
	}
	if err := wsMobA.Call(ctx, "files.readPreview", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"relativePath": "diagram.png",
	}, &imgPreview); err != nil {
		t.Fatalf("files.readPreview png: %v", err)
	}
	decPNG, err := base64.StdEncoding.DecodeString(imgPreview.Content)
	if err != nil || !imgPreview.IsBinary || !imgPreview.IsImage || imgPreview.MimeType != "image/png" || !bytes.Equal(decPNG, pngBytes) {
		t.Fatalf("unexpected PNG preview: isImg=%v mime=%s bytesMatch=%v err=%v", imgPreview.IsImage, imgPreview.MimeType, bytes.Equal(decPNG, pngBytes), err)
	}

	var chatImg struct {
		Content  string `json:"content"`
		IsImage  bool   `json:"isImage"`
		MimeType string `json:"mimeType"`
	}
	if err := wsMobA.Call(ctx, "files.readChatImage", map[string]any{
		"worktree": "id:" + wtA.ID,
		"path":     "photo.jpg",
	}, &chatImg); err != nil {
		t.Fatalf("files.readChatImage jpg: %v", err)
	}
	decJPG, err := base64.StdEncoding.DecodeString(chatImg.Content)
	if err != nil || !chatImg.IsImage || chatImg.MimeType != "image/jpeg" || !bytes.Equal(decJPG, jpgBytes) {
		t.Fatalf("unexpected JPEG chat image: isImg=%v mime=%s bytesMatch=%v", chatImg.IsImage, chatImg.MimeType, bytes.Equal(decJPG, jpgBytes))
	}

	if err := wsMobA.Call(ctx, "files.readChatImage", map[string]any{
		"worktree": "id:" + wtA.ID,
		"path":     "corrupt.png",
	}, nil); err == nil || !strings.Contains(err.Error(), "not_an_image") {
		t.Fatalf("expected not_an_image for corrupt.png, got %v", err)
	}

	// Out-of-root non-image XML/plist or extensionless XML containing `<svg` must NEVER be exfiltrated via `files.readChatImage`.
	xmlWithSVG := filepath.Join(filepath.Dir(outsideNote), "secret-config.xml")
	extensionlessSVG := filepath.Join(filepath.Dir(outsideNote), "extensionless-xml")
	fakeXMLPayload := []byte("<?xml version=\"1.0\"?><config><!-- <svg>secret-token</svg> --></config>")
	if err := os.WriteFile(xmlWithSVG, fakeXMLPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extensionlessSVG, fakeXMLPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, blockedPath := range []string{xmlWithSVG, extensionlessSVG} {
		if err := wsMobA.Call(ctx, "files.readChatImage", map[string]any{
			"worktree": "id:" + wtA.ID,
			"path":     blockedPath,
		}, nil); err == nil || !strings.Contains(err.Error(), "not_an_image") {
			t.Fatalf("expected not_an_image for %s, got %v", blockedPath, err)
		}
	}

	// Large >3 MiB PNG exceeds paired single-reply budget (`file_too_large`) and reconstructs byte-identically via `files.stat` + `files.readChunk`.
	largePNG := append(append([]byte(nil), pngBytes...), bytes.Repeat([]byte{0x41, 0x00, 0xff, 0x7f}, 800*1024)...) // ~3.2 MiB with non-UTF8 binary tail
	if err := os.WriteFile(filepath.Join(wtA.Path, "huge.png"), largePNG, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := wsMobA.Call(ctx, "files.readPreview", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"relativePath": "huge.png",
	}, nil); err == nil || !strings.Contains(err.Error(), "file_too_large") {
		t.Fatalf("expected file_too_large on >3 MiB paired preview, got %v", err)
	}
	var stHuge struct {
		Size int64 `json:"size"`
	}
	if err := wsMobA.Call(ctx, "files.stat", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"relativePath": "huge.png",
	}, &stHuge); err != nil || stHuge.Size != int64(len(largePNG)) {
		t.Fatalf("files.stat huge.png: size=%d want=%d err=%v", stHuge.Size, len(largePNG), err)
	}
	var rebuilt bytes.Buffer
	for off := int64(0); off < stHuge.Size; {
		var chunkRes struct {
			ContentBase64 string `json:"contentBase64"`
			BytesRead     int    `json:"bytesRead"`
			EOF           bool   `json:"eof"`
		}
		if err := wsMobA.Call(ctx, "files.readChunk", map[string]any{
			"worktree":     "id:" + wtA.ID,
			"relativePath": "huge.png",
			"offset":       off,
			"length":       512 * 1024,
		}, &chunkRes); err != nil {
			t.Fatalf("files.readChunk at %d: %v", off, err)
		}
		rawChunk, dErr := base64.StdEncoding.DecodeString(chunkRes.ContentBase64)
		if dErr != nil || len(rawChunk) != chunkRes.BytesRead || chunkRes.BytesRead == 0 {
			t.Fatalf("invalid readChunk at %d: len=%d bytesRead=%d err=%v", off, len(rawChunk), chunkRes.BytesRead, dErr)
		}
		rebuilt.Write(rawChunk)
		off += int64(chunkRes.BytesRead)
		if chunkRes.EOF {
			break
		}
	}
	if !bytes.Equal(rebuilt.Bytes(), largePNG) {
		t.Fatalf("reconstructed huge.png mismatch: got %d bytes, want %d", rebuilt.Len(), len(largePNG))
	}

	// 4. Out-of-root terminal artifact (`~/outside-artifacts/plan.md`):
	//    - Mints `readOnly: true` grant scoped to `(devIDA, wtA.ID, canonicalPath)`.
	//    - Allows `statTerminalArtifact`, `readTerminalArtifact`, `readTerminalArtifactPreview`, `readTerminalArtifactChunk`.
	//    - Fails closed on `writeTerminalArtifact` without modifying `outsideNote` or creating temp files, while in-root `files.write` continues working.
	//    - Rejects wrong device (`wsMobB`), wrong worktree (`wtB`), wrong path (`outsideImg`), mutated file (`stale`), and revoked device!
	var resolvedOut struct {
		Exists     bool `json:"exists"`
		OpenTarget struct {
			Kind         string `json:"kind"`
			AbsolutePath string `json:"absolutePath"`
			GrantID      string `json:"grantId"`
			ReadOnly     bool   `json:"readOnly"`
		} `json:"openTarget"`
	}
	if err := wsMobA.Call(ctx, "files.resolveTerminalPath", map[string]any{
		"worktree": "id:" + wtA.ID,
		"pathText": "~/outside-artifacts/plan.md:2:1",
	}, &resolvedOut); err != nil {
		t.Fatalf("files.resolveTerminalPath ~/outside-artifacts/plan.md: %v", err)
	}
	if !resolvedOut.Exists || resolvedOut.OpenTarget.Kind != "absolute-file" || !resolvedOut.OpenTarget.ReadOnly || resolvedOut.OpenTarget.GrantID == "" {
		t.Fatalf("expected readOnly absolute-file grant, got %+v", resolvedOut)
	}
	grantID := resolvedOut.OpenTarget.GrantID
	canonOutPath := resolvedOut.OpenTarget.AbsolutePath

	var artRead struct {
		Content string `json:"content"`
	}
	if err := wsMobA.Call(ctx, "files.readTerminalArtifact", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"grantId":      grantID,
		"absolutePath": canonOutPath,
	}, &artRead); err != nil || artRead.Content != outsideOriginal {
		t.Fatalf("files.readTerminalArtifact: content=%q err=%v", artRead.Content, err)
	}

	// Denied `files.writeTerminalArtifact` MUST fail closed and leave `outsideNote` byte-identical on disk.
	if err := wsMobA.Call(ctx, "files.writeTerminalArtifact", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"grantId":      grantID,
		"absolutePath": canonOutPath,
		"content":      "PWNED\n",
	}, nil); err == nil {
		t.Fatal("files.writeTerminalArtifact succeeded on read-only out-of-root grant!")
	}
	if diskAfter, rErr := os.ReadFile(outsideNote); rErr != nil || string(diskAfter) != outsideOriginal {
		t.Fatalf("outside artifact modified after denied write: %q (%v)", string(diskAfter), rErr)
	}
	// Normal in-root Mobile `files.writeIfUnchanged` (and owner `files.write`) still work as authorized.
	var writeRes struct {
		OK      bool `json:"ok"`
		Written bool `json:"written"`
	}
	if err := wsMobA.Call(ctx, "files.writeIfUnchanged", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"relativePath": "packages/ui/button.tsx",
		"content":      "export function Button() { return <button />; }\n",
		"diskPrecondition": map[string]any{
			"expectedSignature": orcarpc.DiskBaselineSignature("export function Button() { return null; }\n"),
		},
	}, &writeRes); err != nil || !writeRes.OK || !writeRes.Written {
		t.Fatalf("in-root files.writeIfUnchanged failed: %+v err=%v", writeRes, err)
	}
	if err := lc.Call(ctx, "files.write", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"relativePath": "packages/ui/button.tsx",
		"content":      "export function Button() { return <button type=\"button\" />; }\n",
	}, nil); err != nil {
		t.Fatalf("owner in-root files.write failed: %v", err)
	}

	// Wrong device (`wsMobB`), wrong worktree (`wtB`), and wrong path (`outsideImg`) all fail closed.
	for _, neg := range []struct {
		label  string
		client *orcarpc.WSClient
		wt     string
		path   string
	}{
		{label: "wrong-device", client: wsMobB, wt: wtA.ID, path: canonOutPath},
		{label: "wrong-worktree", client: wsMobA, wt: wtB.ID, path: canonOutPath},
		{label: "wrong-path", client: wsMobA, wt: wtA.ID, path: outsideImg},
	} {
		if err := neg.client.Call(ctx, "files.readTerminalArtifact", map[string]any{
			"worktree":     "id:" + neg.wt,
			"grantId":      grantID,
			"absolutePath": neg.path,
		}, nil); err == nil {
			t.Fatalf("%s unexpectedly read terminal artifact grant!", neg.label)
		}
	}

	// Mutating the underlying file invalidates the grant (`terminal_file_grant_stale`).
	if err := os.WriteFile(outsideNote, []byte(outsideOriginal+"appended\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := wsMobA.Call(ctx, "files.readTerminalArtifactPreview", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"grantId":      grantID,
		"absolutePath": canonOutPath,
	}, nil); err == nil || !strings.Contains(err.Error(), "terminal_file_grant_stale") {
		t.Fatalf("expected terminal_file_grant_stale after file mutation, got %v", err)
	}

	// 5. Saved agent attachments (`agentSessionAttachment.uploadStart/Chunk/Commit`, `read`, `readTextChunk`):
	uploadAttachment := func(client *orcarpc.WSClient, name string, payload []byte) string {
		var started struct {
			UploadID       string `json:"uploadId"`
			MaxChunkBytes  int    `json:"maxChunkBytes"`
			ExpectedOffset int    `json:"expectedOffset"`
		}
		if err := client.Call(ctx, "agentSessionAttachment.uploadStart", map[string]any{
			"name":       name,
			"byteLength": len(payload),
		}, &started); err != nil || started.UploadID == "" || started.MaxChunkBytes <= 0 {
			t.Fatalf("uploadStart(%s): %+v err=%v", name, started, err)
		}
		for off := 0; off < len(payload); {
			end := min(off+started.MaxChunkBytes, len(payload))
			if err := client.Call(ctx, "agentSessionAttachment.uploadAppend", map[string]any{
				"uploadId":   started.UploadID,
				"offset":     off,
				"dataBase64": base64.StdEncoding.EncodeToString(payload[off:end]),
			}, nil); err != nil {
				t.Fatalf("uploadAppend(%s, %d): %v", name, off, err)
			}
			off = end
		}
		var committed struct {
			Attachment struct {
				Path string `json:"path"`
			} `json:"attachment"`
		}
		if err := client.Call(ctx, "agentSessionAttachment.uploadCommit", map[string]any{
			"uploadId": started.UploadID,
		}, &committed); err != nil || committed.Attachment.Path == "" {
			t.Fatalf("uploadCommit(%s): %+v err=%v", name, committed, err)
		}
		return committed.Attachment.Path
	}

	// Small saved image attachment (< 3 MiB): single-reply `agentSessionAttachment.read` returns base64 + `isImage: true` + `image/png`.
	smallAttPath := uploadAttachment(wsMobB, "screen.png", pngBytes)
	var smallAttRead struct {
		Content  string `json:"content"`
		IsBinary bool   `json:"isBinary"`
		IsImage  bool   `json:"isImage"`
		MimeType string `json:"mimeType"`
	}
	if err := wsMobB.Call(ctx, "agentSessionAttachment.read", map[string]any{
		"path": smallAttPath,
	}, &smallAttRead); err != nil {
		t.Fatalf("agentSessionAttachment.read small png: %v", err)
	}
	smallDec, err := base64.StdEncoding.DecodeString(smallAttRead.Content)
	if err != nil || !smallAttRead.IsBinary || !smallAttRead.IsImage || smallAttRead.MimeType != "image/png" || !bytes.Equal(smallDec, pngBytes) {
		t.Fatalf("unexpected small attachment read: %+v", smallAttRead)
	}

	// Large saved image attachment (> 3 MiB paired single-reply budget): `read` returns `file_too_large`,
	// and `readTextChunk` reconstructs the exact SHA-256 digest with `expectedSnapshot` validation!
	largeAttPath := uploadAttachment(wsMobB, "fullres.png", largePNG)
	if err := wsMobB.Call(ctx, "agentSessionAttachment.read", map[string]any{
		"path": largeAttPath,
	}, nil); err == nil || !strings.Contains(err.Error(), "file_too_large") {
		t.Fatalf("expected file_too_large for >3 MiB saved attachment, got %v", err)
	}

	var attBuf bytes.Buffer
	snap := ""
	for off := int64(0); ; {
		req := map[string]any{
			"path":   largeAttPath,
			"offset": off,
			"length": 512 * 1024,
		}
		if snap != "" {
			req["expectedSnapshot"] = snap
		}
		var chunk struct {
			Snapshot      string `json:"snapshot"`
			Size          int64  `json:"size"`
			ContentBase64 string `json:"contentBase64"`
			BytesRead     int    `json:"bytesRead"`
			EOF           bool   `json:"eof"`
		}
		if err := wsMobB.Call(ctx, "agentSessionAttachment.readTextChunk", req, &chunk); err != nil {
			t.Fatalf("agentSessionAttachment.readTextChunk at %d: %v", off, err)
		}
		if snap == "" {
			snap = chunk.Snapshot
		}
		raw, dErr := base64.StdEncoding.DecodeString(chunk.ContentBase64)
		if dErr != nil || len(raw) != chunk.BytesRead {
			t.Fatalf("decode attachment chunk at %d: %v", off, dErr)
		}
		attBuf.Write(raw)
		off += int64(chunk.BytesRead)
		if chunk.EOF {
			break
		}
	}
	wantSum := sha256.Sum256(largePNG)
	gotSum := sha256.Sum256(attBuf.Bytes())
	if gotSum != wantSum {
		t.Fatalf("reconstructed attachment sha256=%s, want %s", hex.EncodeToString(gotSum[:]), hex.EncodeToString(wantSum[:]))
	}

	// Invalid range & unauthorized arbitrary path outside attachment store are rejected.
	if err := wsMobB.Call(ctx, "agentSessionAttachment.readTextChunk", map[string]any{
		"path":   largeAttPath,
		"offset": -1,
		"length": 64,
	}, nil); err == nil {
		t.Fatal("expected error for negative attachment offset")
	}
	if err := wsMobB.Call(ctx, "agentSessionAttachment.readTextChunk", map[string]any{
		"path":   outsideNote,
		"offset": 0,
		"length": 64,
	}, nil); err == nil {
		t.Fatal("expected error when reading arbitrary path outside attachment store")
	}

	// 6. Revoking `devIDA` purges its out-of-root grants and closes its paired session immediately.
	var imgOutResolved struct {
		OpenTarget struct {
			GrantID      string `json:"grantId"`
			AbsolutePath string `json:"absolutePath"`
		} `json:"openTarget"`
	}
	if err := wsMobA.Call(ctx, "files.resolveTerminalPath", map[string]any{
		"worktree": "id:" + wtA.ID,
		"pathText": outsideImg,
	}, &imgOutResolved); err != nil || imgOutResolved.OpenTarget.GrantID == "" {
		t.Fatalf("mint image grant before revoke: %v (%+v)", err, imgOutResolved)
	}
	if err := lc.Call(ctx, "pairing.revokeDevice", map[string]any{"deviceId": devIDA}, nil); err != nil {
		t.Fatalf("pairing.revokeDevice: %v", err)
	}
	if err := lc.Call(ctx, "files.readTerminalArtifactPreview", map[string]any{
		"worktree":     "id:" + wtA.ID,
		"grantId":      imgOutResolved.OpenTarget.GrantID,
		"absolutePath": imgOutResolved.OpenTarget.AbsolutePath,
	}, nil); err == nil {
		t.Fatal("revoked device's grant remained readable after pairing.revokeDevice!")
	}
}
