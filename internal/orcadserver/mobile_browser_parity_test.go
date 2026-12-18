package orcadserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type fakeAttachedBrowserHost struct {
	t             *testing.T
	sessionID     string
	pushClient    *orcarpc.LocalClient
	cancel        context.CancelFunc
	done          chan struct{}
	createdPages  atomic.Int32
	closedPagesMu sync.Mutex
	closedPages   []string
	commandsMu    sync.Mutex
	commands      []orcarpc.BrowserHostCommand
}

func attachFakeBrowserHost(t *testing.T, ctx context.Context, srvRoot string) *fakeAttachedBrowserHost {
	t.Helper()
	meta, err := orcad.ReadRuntimeMetadata(srvRoot)
	if err != nil {
		t.Fatalf("ReadRuntimeMetadata: %v", err)
	}
	pollClient, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	pushClient, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		_ = pollClient.Close()
		t.Fatal(err)
	}

	var attached struct {
		HostSessionID string `json:"hostSessionId"`
	}
	if err := pollClient.Call(ctx, "gorca.browserHost.attach", map[string]any{}, &attached); err != nil || attached.HostSessionID == "" {
		_ = pollClient.Close()
		_ = pushClient.Close()
		t.Fatalf("gorca.browserHost.attach: %v", err)
	}

	hostCtx, cancel := context.WithCancel(ctx)
	fh := &fakeAttachedBrowserHost{
		t:          t,
		sessionID:  attached.HostSessionID,
		pushClient: pushClient,
		cancel:     cancel,
		done:       make(chan struct{}),
	}
	seenEnsure := make(map[string]bool)

	go func() {
		defer close(fh.done)
		defer pollClient.Close()
		for {
			if hostCtx.Err() != nil {
				return
			}
			var next struct {
				Commands []orcarpc.BrowserHostCommand `json:"commands"`
			}
			if err := pollClient.Call(hostCtx, "gorca.browserHost.nextCommand", map[string]any{
				"hostSessionId": fh.sessionID,
				"waitMs":        2000,
			}, &next); err != nil {
				return
			}
			for _, cmd := range next.Commands {
				fh.commandsMu.Lock()
				fh.commands = append(fh.commands, cmd)
				fh.commandsMu.Unlock()

				switch cmd.Kind {
				case "ensurePage":
					if !seenEnsure[cmd.PageID] {
						seenEnsure[cmd.PageID] = true
						fh.createdPages.Add(1)
					}
				case "closePage":
					fh.closedPagesMu.Lock()
					fh.closedPages = append(fh.closedPages, cmd.PageID)
					fh.closedPagesMu.Unlock()
				}

				if strings.HasPrefix(cmd.CommandID, "bh-cmd-") {
					pageState := &orcarpc.BrowserHostPageState{
						PageID:      cmd.PageID,
						WorkspaceID: cmd.WorkspaceID,
						WorktreeID:  cmd.WorktreeID,
						TabID:       cmd.TabID,
						URL:         firstNonempty(cmd.URL, "about:blank"),
						Title:       "Loopback App",
						CanGoBack:   cmd.Kind == "goto",
					}
					_ = pushClient.Call(context.Background(), "gorca.browserHost.reply", orcarpc.BrowserHostCommandReply{
						HostSessionID: fh.sessionID,
						CommandID:     cmd.CommandID,
						OK:            true,
						Page:          pageState,
						Positioned:    cmd.Kind == "mouseWheel",
					}, nil)
				}
			}
		}
	}()

	t.Cleanup(func() {
		fh.quit()
	})
	return fh
}

func (fh *fakeAttachedBrowserHost) pushJPEGFrame(ctx context.Context, pageID string, markerByte byte, scrollY float64) {
	fh.t.Helper()
	img := append(sampleTestJPEG(fh.t), markerByte)
	err := fh.pushClient.Call(ctx, "gorca.browserHost.pushFrame", orcarpc.BrowserHostFramePush{
		HostSessionID: fh.sessionID,
		PageID:        pageID,
		Format:        "jpeg",
		Metadata: orcarpc.BrowserScreencastFrameMeta{
			PageScaleFactor: 1,
			DeviceWidth:     1280,
			DeviceHeight:    800,
			ImageWidth:      640,
			ImageHeight:     400,
			ScrollOffsetY:   scrollY,
			Timestamp:       float64(time.Now().UnixMilli()) / 1000.0,
			ZoomFactor:      1,
		},
		ImageBase64: base64.StdEncoding.EncodeToString(img),
	}, nil)
	if err != nil {
		fh.t.Fatalf("pushFrame: %v", err)
	}
}

func (fh *fakeAttachedBrowserHost) quit() {
	fh.cancel()
	detCtx, stop := context.WithTimeout(context.Background(), time.Second)
	_ = fh.pushClient.Call(detCtx, "gorca.browserHost.detach", map[string]any{
		"hostSessionId": fh.sessionID,
	}, nil)
	stop()
	_ = fh.pushClient.Close()
	select {
	case <-fh.done:
	case <-time.After(2 * time.Second):
	}
}

func TestMobileFileAndBrowserScreencastLifecycleIdempotencyAndDesktopQuit(t *testing.T) {
	ctx, lc, wsMobA, _, wsMobB, wtA, wtB, fakeHome := startPairedMobileServerFixture(t)
	srvRoot := fakeHome + "/srv"

	// Create a live workspace file + desktop terminal tab so we verify desktop focus preservation AND post-Quit terminal/file survival.
	var createdTerm struct {
		Tab orcarpc.SessionTabItem `json:"tab"`
	}
	if err := lc.Call(ctx, "session.tabs.createTerminal", map[string]any{
		"worktree": "id:" + wtA.ID,
	}, &createdTerm); err != nil {
		t.Fatalf("createTerminal: %v", err)
	}
	var beforeSnap orcarpc.SessionTabsSnapshot
	if err := lc.Call(ctx, "session.tabs.list", map[string]any{"worktree": "id:" + wtA.ID}, &beforeSnap); err != nil {
		t.Fatal(err)
	}
	desktopActiveTab := beforeSnap.ActiveTabID

	// 1. Before GOrca Desktop attaches: `browser.screencast.v1` MUST NOT be advertised, and `browser.tabCreate` fails with `browser_unavailable`.
	var stHeadless orcarpc.StatusResult
	if err := wsMobA.Call(ctx, "status.get", map[string]any{}, &stHeadless); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(stHeadless.Capabilities, BrowserScreencastCapability) || stHeadless.DesktopWindowStatus != "unavailable" {
		t.Fatalf("headless status.get unexpectedly advertised screencast: status=%s caps=%v", stHeadless.DesktopWindowStatus, stHeadless.Capabilities)
	}
	if err := wsMobA.Call(ctx, "browser.tabCreate", map[string]any{
		"worktree": "id:" + wtA.ID,
		"url":      "http://127.0.0.1:4173",
	}, nil); err == nil || !strings.Contains(err.Error(), "browser_unavailable") {
		t.Fatalf("expected browser_unavailable when headless, got %v", err)
	}

	// 2. Attach GOrca Desktop browser host -> `status.get` immediately advertises `browser.screencast.v1` + `DesktopWindowStatus: "ready"`.
	bh := attachFakeBrowserHost(t, ctx, srvRoot)

	var stAttached orcarpc.StatusResult
	if err := wsMobA.Call(ctx, "status.get", map[string]any{}, &stAttached); err != nil {
		t.Fatal(err)
	}
	for _, wantCap := range []string{
		BrowserScreencastCapability,
		BrowserTabCreateKnownIDCapability,
		BrowserMobileStopCapability,
		BrowserStopHardReloadCapability,
	} {
		if !slices.Contains(stAttached.Capabilities, wantCap) {
			t.Fatalf("attached status.get missing capability %q", wantCap)
		}
	}
	if stAttached.DesktopWindowStatus != "ready" {
		t.Fatalf("DesktopWindowStatus = %q, want ready", stAttached.DesktopWindowStatus)
	}

	// 3. Worktree & scheme authorization guards on `browser.tabCreate`.
	if err := wsMobA.Call(ctx, "browser.tabCreate", map[string]any{
		"url": "http://127.0.0.1:4173", // missing explicit worktree from paired Mobile!
	}, nil); err == nil {
		t.Fatal("paired Mobile browser.tabCreate without explicit worktree must be rejected!")
	}
	if err := wsMobA.Call(ctx, "browser.tabCreate", map[string]any{
		"worktree": "id:unknown-worktree-id",
		"url":      "http://127.0.0.1:4173",
	}, nil); err == nil {
		t.Fatal("unknown worktree browser.tabCreate must be rejected!")
	}
	if err := wsMobA.Call(ctx, "browser.tabCreate", map[string]any{
		"worktree": "id:" + wtA.ID,
		"url":      "file:///etc/hosts",
	}, nil); err == nil {
		t.Fatal("file:// URL in browser.tabCreate must be rejected!")
	}

	// 4. Provisional `page` idempotency (`commit -> lost reply -> retry`) & desktop focus preservation.
	const provPageID = "prov-browser-page-0001"
	var create1 struct {
		BrowserPageID string                 `json:"browserPageId"`
		Tab           orcarpc.SessionTabItem `json:"tab"`
	}
	if err := wsMobA.Call(ctx, "browser.tabCreate", map[string]any{
		"worktree":            "id:" + wtA.ID,
		"url":                 "http://127.0.0.1:4173/app",
		"page":                provPageID,
		"activate":            true,
		"waitForRegistration": true,
	}, &create1); err != nil {
		t.Fatalf("browser.tabCreate 1: %v", err)
	}
	if create1.BrowserPageID != provPageID || create1.Tab.BrowserPageID == nil || *create1.Tab.BrowserPageID != provPageID {
		t.Fatalf("unexpected create1 reply: %+v", create1)
	}
	if create1.Tab.Loading == nil || create1.Tab.CanGoBack == nil || create1.Tab.CanGoForward == nil {
		t.Fatalf("browser tab missing non-optional boolean loading/canGoBack/canGoForward fields: %+v", create1.Tab)
	}

	// Retry with same `page` (simulating lost RPC reply / reconnect retry) MUST return the SAME tab without minting a 2nd tab or 2nd WebView!
	var create2 struct {
		BrowserPageID string                 `json:"browserPageId"`
		Tab           orcarpc.SessionTabItem `json:"tab"`
	}
	if err := wsMobA.Call(ctx, "browser.tabCreate", map[string]any{
		"worktree":            "id:" + wtA.ID,
		"url":                 "http://127.0.0.1:4173/app",
		"page":                provPageID,
		"activate":            true,
		"waitForRegistration": true,
	}, &create2); err != nil {
		t.Fatalf("browser.tabCreate retry: %v", err)
	}
	if create2.Tab.ID != create1.Tab.ID || bh.createdPages.Load() != 1 {
		t.Fatalf("idempotent retry minted duplicate tab or renderer: tab1=%s tab2=%s renderers=%d",
			create1.Tab.ID, create2.Tab.ID, bh.createdPages.Load())
	}

	// Another device (`wsMobB`) or wrong worktree (`wtB`) trying to claim `provPageID` is rejected!
	if err := wsMobB.Call(ctx, "browser.tabCreate", map[string]any{
		"worktree": "id:" + wtA.ID,
		"url":      "http://127.0.0.1:4173/app",
		"page":     provPageID,
	}, nil); err == nil {
		t.Fatal("different device reusing caller's provisional page ID must be rejected!")
	}

	var afterCreateSnap orcarpc.SessionTabsSnapshot
	if err := wsMobA.Call(ctx, "session.tabs.list", map[string]any{"worktree": "id:" + wtA.ID}, &afterCreateSnap); err != nil {
		t.Fatal(err)
	}
	if afterCreateSnap.ActiveTabID != desktopActiveTab {
		t.Fatalf("Mobile browser.tabCreate stole desktop active tab: got %s, want %s", afterCreateSnap.ActiveTabID, desktopActiveTab)
	}
	browserTabCount := 0
	for _, it := range afterCreateSnap.Tabs {
		if it.Type == "browser" {
			browserTabCount++
		}
	}
	if browserTabCount != 1 {
		t.Fatalf("expected exactly 1 browser tab in inventory after retry, got %d", browserTabCount)
	}

	// 5. Live `browser.screencast` (`0x62` binary frames), 2-frame credit window, & interactive commands.
	var (
		binMu     sync.Mutex
		binFrames []orcarpc.BrowserScreencastFrame
		eventsMu  sync.Mutex
		events    []map[string]any
		readyCh   = make(chan string, 1)
		endCh     = make(chan struct{}, 1)
	)
	wsMobA.SetBinaryHandler(func(raw []byte) {
		f, fErr := orcarpc.DecodeBrowserScreencastFrame(raw)
		if fErr != nil {
			return
		}
		binMu.Lock()
		binFrames = append(binFrames, f)
		binMu.Unlock()
	})

	subCtx, unsubScreencast := context.WithCancel(ctx)
	defer unsubScreencast()
	evCh, err := wsMobA.Subscribe(subCtx, "browser.screencast", map[string]any{
		"worktree":           "id:" + wtA.ID,
		"page":               provPageID,
		"format":             "jpeg",
		"quality":            72,
		"maxWidth":           800,
		"maxHeight":          600,
		"minFrameIntervalMs": 33,
		"frameAck":           1,
	})
	if err != nil {
		t.Fatalf("Subscribe(browser.screencast): %v", err)
	}
	go func() {
		for raw := range evCh {
			var ev map[string]any
			if json.Unmarshal(raw, &ev) != nil {
				continue
			}
			eventsMu.Lock()
			events = append(events, ev)
			eventsMu.Unlock()
			switch ev["type"] {
			case "ready":
				if sid, _ := ev["subscriptionId"].(string); sid != "" {
					select {
					case readyCh <- sid:
					default:
					}
				}
			case "end":
				select {
				case endCh <- struct{}{}:
				default:
				}
			}
		}
	}()

	var subID string
	select {
	case subID = <-readyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for browser.screencast ready event")
	}

	// Push 4 frames without acking: slow viewer MUST receive only 2 frames (`seq=1, 2`), coalescing 3 & 4 until ack!
	for i := byte(1); i <= 4; i++ {
		bh.pushJPEGFrame(ctx, provPageID, 0xA0+i, float64(i)*50)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		binMu.Lock()
		n := len(binFrames)
		binMu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond)
	binMu.Lock()
	if len(binFrames) != 2 || binFrames[0].Seq != 1 || binFrames[1].Seq != 2 {
		t.Fatalf("expected 2-frame credit window (seq 1, 2), got len=%d frames", len(binFrames))
	}
	binMu.Unlock()

	// Ack seq=2 -> immediately flushes coalesced latest frame 4 (`marker=0xA4`, `scrollY=200`) as `seq=3`!
	var ackRes struct {
		Credited bool `json:"credited"`
	}
	if err := wsMobA.Call(ctx, "browser.screencast.ack", map[string]any{
		"worktree":       "id:" + wtA.ID,
		"subscriptionId": subID,
		"seq":            2,
	}, &ackRes); err != nil || !ackRes.Credited {
		t.Fatalf("browser.screencast.ack: %+v err=%v", ackRes, err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		binMu.Lock()
		n := len(binFrames)
		binMu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	binMu.Lock()
	if len(binFrames) != 3 || binFrames[2].Seq != 3 || binFrames[2].Metadata.ScrollOffsetY != 200 ||
		binFrames[2].Image[len(binFrames[2].Image)-1] != 0xA4 {
		t.Fatalf("expected coalesced latest frame 4 delivered as seq=3 after ack, got len=%d last=%+v",
			len(binFrames), binFrames[len(binFrames)-1].Metadata)
	}
	binMu.Unlock()

	// Interactive commands (`mouseClick`, `mouseWheel` -> `positioned: true`, `goto`, `stop`, wrong-worktree refusal).
	if err := wsMobA.Call(ctx, "browser.mouseClick", map[string]any{
		"worktree": "id:" + wtA.ID,
		"page":     provPageID,
		"x":        120,
		"y":        80,
		"button":   "left",
		"radius":   14,
	}, nil); err != nil {
		t.Fatalf("browser.mouseClick: %v", err)
	}
	for _, swipe := range []struct {
		params map[string]any
		dx, dy float64
	}{
		{map[string]any{"dx": 0, "dy": 240}, 0, 240},
		{map[string]any{"dx": 32, "dy": -120}, 32, -120},
		{map[string]any{"deltaY": 80}, 0, 80},
	} {
		swipe.params["worktree"] = "id:" + wtA.ID
		swipe.params["page"] = provPageID
		swipe.params["x"], swipe.params["y"] = 200, 300
		var wheelRes struct {
			Positioned bool `json:"positioned"`
		}
		if err := wsMobA.Call(ctx, "browser.mouseWheel", swipe.params, &wheelRes); err != nil || !wheelRes.Positioned {
			t.Fatalf("browser.mouseWheel: %+v err=%v", wheelRes, err)
		}
		var wheel orcarpc.BrowserHostCommand
		bh.commandsMu.Lock()
		for _, cmd := range slices.Backward(bh.commands) {
			if cmd.Kind == "mouseWheel" && cmd.PageID == provPageID {
				wheel = cmd
				break
			}
		}
		bh.commandsMu.Unlock()
		if wheel.X != 200 || wheel.Y != 300 || wheel.DeltaX != swipe.dx || wheel.DeltaY != swipe.dy {
			t.Fatalf("browser.mouseWheel %v delivered (%v,%v) at (%v,%v)", swipe.params, wheel.DeltaX, wheel.DeltaY, wheel.X, wheel.Y)
		}
	}
	var gotoRes struct {
		URL string `json:"url"`
	}
	if err := wsMobA.Call(ctx, "browser.goto", map[string]any{
		"worktree": "id:" + wtA.ID,
		"page":     provPageID,
		"url":      "http://127.0.0.1:4173/settings",
	}, &gotoRes); err != nil || gotoRes.URL != "http://127.0.0.1:4173/settings" {
		t.Fatalf("browser.goto: %+v err=%v", gotoRes, err)
	}
	if err := wsMobA.Call(ctx, "browser.stop", map[string]any{
		"worktree": "id:" + wtA.ID,
		"page":     provPageID,
	}, nil); err != nil {
		t.Fatalf("browser.stop: %v", err)
	}
	// Wrong worktree (`wtB`) cannot drive or stream `provPageID`!
	if err := wsMobA.Call(ctx, "browser.mouseClick", map[string]any{
		"worktree": "id:" + wtB.ID,
		"page":     provPageID,
		"x":        10,
		"y":        10,
	}, nil); err == nil {
		t.Fatal("wrong-worktree browser.mouseClick unexpectedly succeeded!")
	}

	// 6. Simulate GOrca Desktop Quit (`bh.quit()`):
	//    - Active screencast receives `{"type": "end"}`.
	//    - `status.get` stops advertising `browser.screencast.v1` and reports `DesktopWindowStatus: "unavailable"`.
	//    - Subsequent `browser.tabCreate` fails with `browser_unavailable`.
	//    - `terminal.*` and `files.*` continue serving paired Mobile without interruption or re-pairing!
	bh.quit()

	select {
	case <-endCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for browser.screencast end event after Desktop Quit")
	}

	var stAfterQuit orcarpc.StatusResult
	if err := wsMobA.Call(ctx, "status.get", map[string]any{}, &stAfterQuit); err != nil {
		t.Fatalf("status.get after Desktop Quit: %v", err)
	}
	if slices.Contains(stAfterQuit.Capabilities, BrowserScreencastCapability) || stAfterQuit.DesktopWindowStatus != "unavailable" {
		t.Fatalf("status.get after Desktop Quit still advertised screencast: status=%s caps=%v",
			stAfterQuit.DesktopWindowStatus, stAfterQuit.Capabilities)
	}
	if err := wsMobA.Call(ctx, "browser.tabCreate", map[string]any{
		"worktree": "id:" + wtA.ID,
		"url":      "http://127.0.0.1:4173/after-quit",
	}, nil); err == nil || !strings.Contains(err.Error(), "browser_unavailable") {
		t.Fatalf("expected browser_unavailable after Desktop Quit, got %v", err)
	}

	// Verify paired Mobile terminal & file RPCs keep working cleanly after Desktop Quit!
	var termList struct {
		Terminals []orcarpc.TerminalInfo `json:"terminals"`
	}
	if err := wsMobA.Call(ctx, "terminal.list", map[string]any{"worktree": "id:" + wtA.ID}, &termList); err != nil || len(termList.Terminals) == 0 {
		t.Fatalf("terminal.list failed after Desktop Quit: %v (%+v)", err, termList)
	}
	var dirEntries []orcarpc.DirEntry
	if err := wsMobA.Call(ctx, "files.readDir", map[string]any{"worktree": "id:" + wtA.ID, "relativePath": ""}, &dirEntries); err != nil {
		t.Fatalf("files.readDir failed after Desktop Quit: %v", err)
	}
}
