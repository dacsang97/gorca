//go:build !mygo_nowebview

package browserhost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/browserpane"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	defaultViewportWidth  = 1280
	defaultViewportHeight = 800
	minViewportWidth      = 320
	minViewportHeight     = 240
	maxViewportWidth      = 2400
	maxViewportHeight     = 2160
)

type captureSpec struct {
	active        bool
	generation    uint64
	format        string
	quality       int
	maxWidth      int
	maxHeight     int
	minIntervalMS int
}

type managedPage struct {
	pageID      string
	workspaceID string
	worktreeID  string
	tabID       string
	hosted      bool // true when registered via local orcad browserHost

	wv        *mygo.WebView
	offFns    []func()
	stopCh    chan struct{}
	stopOnce  sync.Once
	wakeCh    chan struct{}
	loadReady chan struct{}
	loadOnce  sync.Once

	mu  sync.Mutex
	url string // what the page shows, following its own navigations
	// requested is the URL last asked of the page. The pane asks every frame,
	// so comparing against url would pull the page back from each link it follows.
	requested string
	title     string
	viewportW int
	viewportH int
	capture   captureSpec

	chrome pageChrome
}

func (mp *managedPage) wake() {
	select {
	case mp.wakeCh <- struct{}{}:
	default:
	}
}

func (mp *managedPage) markLoaded() {
	mp.loadOnce.Do(func() {
		close(mp.loadReady)
	})
}

func (mp *managedPage) closeStop() {
	mp.stopOnce.Do(func() {
		close(mp.stopCh)
	})
}

type Manager struct {
	getWindow  func() *mygo.Window
	invalidate func()

	mu            sync.Mutex
	closed        bool
	pages         map[string]*managedPage
	aliases       map[string]string
	hostSessionID string
	pushClient    *orcarpc.LocalClient
	bridgeCancel  context.CancelFunc
	hooks         shell.BrowserHooks

	OnFramePushed func(push orcarpc.BrowserHostFramePush, rawImage []byte)
	OnPageChanged func(state orcarpc.BrowserHostPageState)
}

func NewManager(getWindow func() *mygo.Window, invalidate func()) *Manager {
	return &Manager{
		getWindow:  getWindow,
		invalidate: invalidate,
		pages:      make(map[string]*managedPage),
		aliases:    make(map[string]string),
	}
}

func (m *Manager) triggerInvalidate() {
	if m.invalidate != nil {
		m.invalidate()
	}
}

func (m *Manager) resolvePageLocked(key string) *managedPage {
	if key == "" {
		return nil
	}
	if mp := m.pages[key]; mp != nil {
		return mp
	}
	if canonical := m.aliases[key]; canonical != "" {
		return m.pages[canonical]
	}
	return nil
}

func (m *Manager) bindAliasesLocked(mp *managedPage) {
	if mp == nil {
		return
	}
	if mp.workspaceID != "" {
		m.aliases[mp.workspaceID] = mp.pageID
	}
	if mp.tabID != "" {
		m.aliases[mp.tabID] = mp.pageID
	}
}

func (m *Manager) removePageLocked(mp *managedPage) {
	if mp == nil {
		return
	}
	delete(m.pages, mp.pageID)
	for alias, target := range m.aliases {
		if target == mp.pageID {
			delete(m.aliases, alias)
		}
	}
}

func (m *Manager) snapshotPageState(mp *managedPage) orcarpc.BrowserHostPageState {
	mp.mu.Lock()
	st := orcarpc.BrowserHostPageState{
		PageID:         mp.pageID,
		WorkspaceID:    mp.workspaceID,
		WorktreeID:     mp.worktreeID,
		TabID:          mp.tabID,
		URL:            mp.url,
		Title:          mp.title,
		ViewportWidth:  mp.viewportW,
		ViewportHeight: mp.viewportH,
		ZoomFactor:     1,
	}
	wv := mp.wv
	mp.mu.Unlock()

	if wv != nil && !wv.IsDestroyed() {
		if pg := wv.Page(); pg != nil {
			if liveURL := strings.TrimSpace(pg.URL()); liveURL != "" {
				st.URL = liveURL
			}
			st.Loading = pg.IsLoading()
			st.CanGoBack = pg.CanGoBack()
			st.CanGoForward = pg.CanGoForward()
			if zf := pg.ZoomFactor(); zf > 0 {
				st.ZoomFactor = zf
			}
		}
	}
	return st
}

func (m *Manager) notifyPageChanged(mp *managedPage) {
	if mp == nil {
		return
	}
	st := m.snapshotPageState(mp)
	if m.OnPageChanged != nil {
		m.OnPageChanged(st)
	}
	m.mu.Lock()
	pc := m.pushClient
	sid := m.hostSessionID
	m.mu.Unlock()
	if pc != nil && sid != "" && mp.hosted {
		go func(state orcarpc.BrowserHostPageState, sessionID string, client *orcarpc.LocalClient) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = client.Call(ctx, "gorca.browserHost.syncPages", map[string]any{
				"hostSessionId": sessionID,
				"pages":         []orcarpc.BrowserHostPageState{state},
			}, nil)
		}(st, sid, pc)
	}
}

func (m *Manager) ensureManagedPage(
	pageID, workspaceID, worktreeID, tabID, rawURL string,
	hosted bool,
	vw, vh int,
) (*managedPage, error) {
	safeURL := "about:blank"
	if strings.TrimSpace(rawURL) != "" {
		var ok bool
		safeURL, ok = browserpane.SafeBrowserURL(rawURL)
		if !ok {
			return nil, errors.New("only http://, https://, and about:blank URLs are permitted")
		}
	}
	if pageID == "" {
		return nil, errors.New("browser pageId is required")
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errors.New("browser host is shutting down")
	}
	existing := m.resolvePageLocked(pageID)
	if existing != nil && existing.wv != nil && !existing.wv.IsDestroyed() {
		if workspaceID != "" {
			existing.workspaceID = workspaceID
		}
		if worktreeID != "" {
			existing.worktreeID = worktreeID
		}
		if tabID != "" {
			existing.tabID = tabID
		}
		if hosted {
			existing.hosted = true
		}
		m.bindAliasesLocked(existing)
		m.mu.Unlock()

		existing.mu.Lock()
		if vw > 0 {
			existing.viewportW = clampInt(vw, minViewportWidth, maxViewportWidth)
		}
		if vh > 0 {
			existing.viewportH = clampInt(vh, minViewportHeight, maxViewportHeight)
		}
		prevURL := existing.url
		shouldNav := strings.TrimSpace(rawURL) != "" && safeURL != prevURL
		if shouldNav {
			existing.url = safeURL
			existing.requested = safeURL
		}
		existing.mu.Unlock()

		if shouldNav {
			if pg := existing.wv.Page(); pg != nil {
				_ = pg.LoadURL(safeURL)
			}
		}
		m.triggerInvalidate()
		existing.wake()
		return existing, nil
	}
	m.mu.Unlock()

	win := m.getWindow()
	if win == nil {
		return nil, errors.New("desktop browser window is unavailable")
	}
	wv, err := win.NewWebView(mygo.WebViewOptions{
		URL: safeURL,
		Page: mygo.PageOptions{
			Untrusted:            true,
			BackgroundThrottling: mygo.ThrottlingOff,
			// F12 and Inspect open the page's inspector, as in Orca.
			DevTools: mygo.DevToolsEnabled,
		},
	})
	if err != nil || wv == nil {
		if err == nil {
			err = errors.New("failed to allocate embedded WebView")
		}
		return nil, err
	}

	initW := defaultViewportWidth
	initH := defaultViewportHeight
	if vw > 0 {
		initW = clampInt(vw, minViewportWidth, maxViewportWidth)
	}
	if vh > 0 {
		initH = clampInt(vh, minViewportHeight, maxViewportHeight)
	}

	mp := &managedPage{
		pageID:      pageID,
		workspaceID: workspaceID,
		worktreeID:  worktreeID,
		tabID:       tabID,
		hosted:      hosted,
		wv:          wv,
		stopCh:      make(chan struct{}),
		wakeCh:      make(chan struct{}, 1),
		loadReady:   make(chan struct{}),
		url:         safeURL,
		requested:   safeURL,
		viewportW:   initW,
		viewportH:   initH,
	}
	if safeURL == "about:blank" {
		mp.markLoaded()
	}

	if pg := wv.Page(); pg != nil {
		// Permit cross-origin http(s)/about:blank navigations on Untrusted pages while blocking file:/javascript:/custom schemes.
		offWillNav := pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
			if _, ok := browserpane.SafeBrowserURL(e.URL); !ok {
				e.PreventDefault()
				if e.UserInitiated && externalAppURL(e.URL) {
					m.askExternalApp(mp, e.URL)
				}
				return
			}
			m.mu.Lock()
			route := m.hooks.RouteNavigation
			m.mu.Unlock()
			if route != nil && route(mp.pageID, e.URL) {
				e.PreventDefault()
				return
			}
			mp.clearLoadError()
		})
		// Prevent embedded page title changes from clobbering the host GOrca window title.
		offTitle := pg.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
			e.PreventDefault()
			mp.mu.Lock()
			mp.title = strings.TrimSpace(e.Title)
			mp.mu.Unlock()
			mp.wake()
			m.notifyPageChanged(mp)
			m.triggerInvalidate()
		})
		offDidNav := pg.OnDidNavigate(func(navURL string) {
			if safe, ok := browserpane.SafeBrowserURL(navURL); ok {
				mp.mu.Lock()
				mp.url = safe
				mp.mu.Unlock()
			}
			// A new document has none of the last one's matches.
			mp.chrome.mu.Lock()
			mp.chrome.findSeq++
			mp.chrome.find = browserpane.FindResult{}
			mp.chrome.mu.Unlock()
			mp.wake()
			m.notifyPageChanged(mp)
			m.triggerInvalidate()
		})
		offFinish := pg.OnDidFinishLoad(func() {
			// A challenge answered on the way (sign-in) can fail a load the page then finishes.
			mp.clearLoadError()
			mp.markLoaded()
			mp.wake()
			m.notifyPageChanged(mp)
			m.triggerInvalidate()
		})
		offFail := pg.OnDidFailLoad(func(e *mygo.LoadError) {
			if e != nil {
				mp.chrome.mu.Lock()
				mp.chrome.loadErr = &browserpane.LoadFailure{URL: e.URL, Code: e.Code, Description: loadFailureText(e.Code, e.Description)}
				mp.chrome.mu.Unlock()
			}
			mp.markLoaded()
			mp.wake()
			m.notifyPageChanged(mp)
			m.triggerInvalidate()
		})
		mp.offFns = append(mp.offFns, offWillNav, offTitle, offDidNav, offFinish, offFail)
		mp.offFns = append(mp.offFns, m.installChrome(mp, pg)...)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		destroyManagedPage(mp)
		return nil, errors.New("browser host is shutting down")
	}
	if raced := m.resolvePageLocked(pageID); raced != nil && raced.wv != nil && !raced.wv.IsDestroyed() {
		m.mu.Unlock()
		destroyManagedPage(mp)
		return raced, nil
	}
	m.pages[pageID] = mp
	m.bindAliasesLocked(mp)
	m.mu.Unlock()

	go m.captureLoop(mp)
	m.triggerInvalidate()
	m.notifyPageChanged(mp)
	return mp, nil
}

func destroyManagedPage(mp *managedPage) {
	if mp == nil {
		return
	}
	mp.closeStop()
	for _, off := range mp.offFns {
		if off != nil {
			off()
		}
	}
	if mp.wv != nil && !mp.wv.IsDestroyed() {
		mp.wv.Destroy()
	}
}

func (m *Manager) closePageByKey(key string, forceHosted bool) {
	m.mu.Lock()
	mp := m.resolvePageLocked(key)
	if mp == nil || (mp.hosted && !forceHosted) {
		m.mu.Unlock()
		return
	}
	m.removePageLocked(mp)
	m.mu.Unlock()
	destroyManagedPage(mp)
	m.triggerInvalidate()
}

// Adapter returns the `shell.BrowserAdapter` wired into GOrca's native UI shell.
func (m *Manager) Adapter() shell.BrowserAdapter {
	return shell.BrowserAdapter{
		Render: func(c *ui.Context, key, targetURL string) bool {
			safeURL, ok := browserpane.SafeBrowserURL(targetURL)
			if key == "" || !ok {
				return false
			}
			m.mu.Lock()
			mp := m.resolvePageLocked(key)
			m.mu.Unlock()
			if mp == nil || mp.wv == nil || mp.wv.IsDestroyed() {
				created, err := m.ensureManagedPage(key, "", "", "", safeURL, false, 0, 0)
				if err != nil || created == nil {
					return false
				}
				mp = created
			} else {
				mp.mu.Lock()
				// A pane that follows the page asks for what it already shows.
				changed := mp.requested != safeURL && mp.url != safeURL
				mp.requested = safeURL
				if changed {
					mp.url = safeURL
				}
				mp.mu.Unlock()
				if changed {
					mp.clearLoadError()
					if pg := mp.wv.Page(); pg != nil {
						_ = pg.LoadURL(safeURL)
					}
				}
			}
			ui.WebView(c, mp.wv).Grow(1)
			return true
		},
		RenderBackground: func(c *ui.Context, visibleKeys map[string]bool) {
			m.RenderBackground(c, visibleKeys)
		},
		Navigate: func(key, targetURL string) {
			safeURL, ok := browserpane.SafeBrowserURL(targetURL)
			if !ok {
				return
			}
			m.mu.Lock()
			mp := m.resolvePageLocked(key)
			m.mu.Unlock()
			if mp == nil || mp.wv == nil || mp.wv.IsDestroyed() {
				return
			}
			mp.mu.Lock()
			mp.url, mp.requested = safeURL, safeURL
			mp.mu.Unlock()
			mp.clearLoadError()
			if pg := mp.wv.Page(); pg != nil {
				_ = pg.LoadURL(safeURL)
			}
			mp.wake()
		},
		Close: func(key string) {
			m.closePageByKey(key, false)
		},
		Live:     m.live,
		Command:  m.command,
		Answer:   m.answer,
		SetHooks: m.setHooks,
		CloseAll: func() {
			// CloseAll runs when switching the desktop UI to view a remote server; keep local orcad-hosted pages alive!
			m.mu.Lock()
			var transient []*managedPage
			for _, mp := range m.pages {
				if !mp.hosted {
					transient = append(transient, mp)
				}
			}
			for _, mp := range transient {
				m.removePageLocked(mp)
			}
			m.mu.Unlock()
			for _, mp := range transient {
				destroyManagedPage(mp)
			}
		},
	}
}

// RenderBackground places any live hosted/streamed WebView not currently shown in a visible desktop split pane
// at `(0, 0)` with exact `(viewportW, viewportH)` DIPs **under** GOrca's opaque root chrome (`IgnoreInput` + `AccessHidden`).
func (m *Manager) RenderBackground(c *ui.Context, visibleKeys map[string]bool) {
	m.mu.Lock()
	if len(m.pages) == 0 {
		m.mu.Unlock()
		return
	}
	candidates := make([]*managedPage, 0, len(m.pages))
	for _, mp := range m.pages {
		if mp == nil || mp.wv == nil || mp.wv.IsDestroyed() {
			continue
		}
		if visibleKeys != nil && (visibleKeys[mp.pageID] ||
			(mp.workspaceID != "" && visibleKeys[mp.workspaceID]) ||
			(mp.tabID != "" && visibleKeys[mp.tabID])) {
			continue
		}
		mp.mu.Lock()
		keepMounted := mp.hosted || mp.capture.active
		mp.mu.Unlock()
		if keepMounted {
			candidates = append(candidates, mp)
		}
	}
	m.mu.Unlock()

	if len(candidates) == 0 {
		return
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].pageID < candidates[j].pageID
	})
	winW, winH := c.Size()
	for _, mp := range candidates {
		mp.mu.Lock()
		vw := float32(max(minViewportWidth, mp.viewportW))
		vh := float32(max(minViewportHeight, mp.viewportH))
		mp.mu.Unlock()
		sx, sy := float32(1), float32(1)
		if winW > 64 && vw > winW {
			sx = winW / vw
		}
		if winH > 64 && vh > winH {
			sy = winH / vh
		}
		wv := mp.wv
		ui.Box(c).
			Key("gorca-bg-wv-"+mp.pageID).
			Absolute().
			Left(0).
			Top(0).
			Size(vw, vh).
			Scale(sx, sy).
			IgnoreInput(true).
			AccessHidden(true).
			Children(func() {
				ui.WebView(c, wv).Grow(1)
			})
	}
}

// CaptureOnce captures a live screenshot + DOM viewport metadata from `pageID` (even while inactive/backgrounded).
func (m *Manager) CaptureOnce(
	ctx context.Context,
	pageID, format string,
	quality, maxWidth, maxHeight int,
) ([]byte, orcarpc.BrowserScreencastFrameMeta, orcarpc.BrowserHostPageState, error) {
	m.mu.Lock()
	mp := m.resolvePageLocked(pageID)
	m.mu.Unlock()
	if mp == nil || mp.wv == nil || mp.wv.IsDestroyed() {
		return nil, orcarpc.BrowserScreencastFrameMeta{}, orcarpc.BrowserHostPageState{}, errors.New("browser page not found")
	}

	pngBytes, err := mp.wv.CapturePage()
	if err != nil {
		return nil, orcarpc.BrowserScreencastFrameMeta{}, orcarpc.BrowserHostPageState{}, err
	}
	encoded, imgW, imgH, err := TranscodeCapturedPNG(pngBytes, format, quality, maxWidth, maxHeight)
	if err != nil {
		return nil, orcarpc.BrowserScreencastFrameMeta{}, orcarpc.BrowserHostPageState{}, err
	}

	var dom domViewportMetrics
	if pg := mp.wv.Page(); pg != nil {
		evalCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		if val, eErr := pg.EvalContext(evalCtx, buildViewportMetricsJS()); eErr == nil {
			dom = parseDOMViewportMetrics(val)
		}
		cancel()
	}

	mp.mu.Lock()
	devW := mp.viewportW
	devH := mp.viewportH
	if dom.InnerWidth > 0 && dom.InnerHeight > 0 {
		devW = dom.InnerWidth
		devH = dom.InnerHeight
	}
	if dom.Title != "" {
		mp.title = dom.Title
	}
	if safe, ok := browserpane.SafeBrowserURL(dom.Href); ok && safe != "" {
		mp.url = safe
	}
	mp.mu.Unlock()

	st := m.snapshotPageState(mp)
	meta := orcarpc.BrowserScreencastFrameMeta{
		OffsetTop:       0,
		PageScaleFactor: 1,
		DeviceWidth:     max(1, devW),
		DeviceHeight:    max(1, devH),
		ImageWidth:      imgW,
		ImageHeight:     imgH,
		ScrollOffsetX:   dom.ScrollX,
		ScrollOffsetY:   dom.ScrollY,
		Timestamp:       float64(time.Now().UnixMilli()) / 1000.0,
		ZoomFactor:      st.ZoomFactor,
	}
	return encoded, meta, st, nil
}

func (m *Manager) captureLoop(mp *managedPage) {
	var (
		lastHash    [32]byte
		hasLastHash bool
		lastGen     uint64
		stillCount  int
	)
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	defer timer.Stop()

	for {
		mp.mu.Lock()
		spec := mp.capture
		mp.mu.Unlock()

		var waitDur time.Duration
		if !spec.active {
			waitDur = 30 * time.Second
		} else {
			baseMS := max(33, spec.minIntervalMS)
			if stillCount >= 6 {
				waitDur = max(time.Duration(baseMS)*time.Millisecond, 250*time.Millisecond)
			} else {
				waitDur = time.Duration(baseMS) * time.Millisecond
			}
		}
		timer.Reset(waitDur)

		select {
		case <-mp.stopCh:
			return
		case <-mp.wakeCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			stillCount = 0
		case <-timer.C:
		}

		mp.mu.Lock()
		spec = mp.capture
		mp.mu.Unlock()
		if !spec.active || mp.wv == nil || mp.wv.IsDestroyed() {
			continue
		}

		pngBytes, err := mp.wv.CapturePage()
		if err != nil || len(pngBytes) == 0 {
			continue
		}
		sum := sha256.Sum256(pngBytes)
		if hasLastHash && spec.generation == lastGen && sum == lastHash {
			stillCount++
			continue
		}

		encoded, imgW, imgH, err := TranscodeCapturedPNG(pngBytes, spec.format, spec.quality, spec.maxWidth, spec.maxHeight)
		if err != nil || len(encoded) == 0 {
			continue
		}

		var dom domViewportMetrics
		if pg := mp.wv.Page(); pg != nil {
			evalCtx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
			if val, eErr := pg.EvalContext(evalCtx, buildViewportMetricsJS()); eErr == nil {
				dom = parseDOMViewportMetrics(val)
			}
			cancel()
		}

		mp.mu.Lock()
		devW, devH := mp.viewportW, mp.viewportH
		if dom.InnerWidth > 0 && dom.InnerHeight > 0 {
			devW, devH = dom.InnerWidth, dom.InnerHeight
		}
		if dom.Title != "" {
			mp.title = dom.Title
		}
		if safe, ok := browserpane.SafeBrowserURL(dom.Href); ok && safe != "" {
			mp.url = safe
		}
		mp.mu.Unlock()

		st := m.snapshotPageState(mp)
		fmtName := strings.ToLower(strings.TrimSpace(spec.format))
		if fmtName != "png" {
			fmtName = "jpeg"
		}
		meta := orcarpc.BrowserScreencastFrameMeta{
			OffsetTop:       0,
			PageScaleFactor: 1,
			DeviceWidth:     max(1, devW),
			DeviceHeight:    max(1, devH),
			ImageWidth:      imgW,
			ImageHeight:     imgH,
			ScrollOffsetX:   dom.ScrollX,
			ScrollOffsetY:   dom.ScrollY,
			Timestamp:       float64(time.Now().UnixMilli()) / 1000.0,
			ZoomFactor:      st.ZoomFactor,
		}

		lastHash = sum
		hasLastHash = true
		lastGen = spec.generation
		stillCount = 0

		m.mu.Lock()
		pc := m.pushClient
		sid := m.hostSessionID
		m.mu.Unlock()

		push := orcarpc.BrowserHostFramePush{
			HostSessionID: sid,
			PageID:        mp.pageID,
			Format:        fmtName,
			Metadata:      meta,
			ImageBase64:   base64.StdEncoding.EncodeToString(encoded),
			Page:          &st,
		}
		if m.OnFramePushed != nil {
			m.OnFramePushed(push, encoded)
		}
		if pc != nil && sid != "" {
			pushCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = pc.Call(pushCtx, "gorca.browserHost.pushFrame", push, nil)
			cancel()
		}
	}
}

// ExecuteCommand executes one `orcarpc.BrowserHostCommand` against the embedded `mygo.WebView` pool.
func (m *Manager) ExecuteCommand(ctx context.Context, cmd orcarpc.BrowserHostCommand) orcarpc.BrowserHostCommandReply {
	reply := orcarpc.BrowserHostCommandReply{
		CommandID: cmd.CommandID,
		OK:        true,
	}
	fail := func(code, msg string) orcarpc.BrowserHostCommandReply {
		return orcarpc.BrowserHostCommandReply{
			CommandID:    cmd.CommandID,
			OK:           false,
			ErrorCode:    code,
			ErrorMessage: msg,
		}
	}

	switch cmd.Kind {
	case "ensurePage":
		mp, err := m.ensureManagedPage(cmd.PageID, cmd.WorkspaceID, cmd.WorktreeID, cmd.TabID, cmd.URL, true, cmd.ViewportWidth, cmd.ViewportHeight)
		if err != nil {
			return fail("browser_error", err.Error())
		}
		// Give initial attachment / layout one render tick, and wait briefly for initial load when URL != about:blank.
		waitTimer := time.NewTimer(1500 * time.Millisecond)
		select {
		case <-mp.loadReady:
		case <-waitTimer.C:
		case <-ctx.Done():
		}
		waitTimer.Stop()
		st := m.snapshotPageState(mp)
		reply.Page = &st
		return reply

	case "closePage":
		m.closePageByKey(cmd.PageID, true)
		return reply

	case "setCapture":
		m.mu.Lock()
		mp := m.resolvePageLocked(cmd.PageID)
		m.mu.Unlock()
		if mp == nil && cmd.CaptureActive && cmd.URL != "" {
			var err error
			mp, err = m.ensureManagedPage(cmd.PageID, cmd.WorkspaceID, cmd.WorktreeID, cmd.TabID, cmd.URL, true, cmd.ViewportWidth, cmd.ViewportHeight)
			if err != nil {
				return fail("browser_error", err.Error())
			}
		}
		if mp == nil {
			if !cmd.CaptureActive {
				return reply
			}
			return fail("not_found", "Browser page is not registered on this host.")
		}
		mp.mu.Lock()
		viewportChanged := false
		if cmd.ViewportWidth > 0 {
			nw := clampInt(cmd.ViewportWidth, minViewportWidth, maxViewportWidth)
			if nw != mp.viewportW {
				mp.viewportW = nw
				viewportChanged = true
			}
		}
		if cmd.ViewportHeight > 0 {
			nh := clampInt(cmd.ViewportHeight, minViewportHeight, maxViewportHeight)
			if nh != mp.viewportH {
				mp.viewportH = nh
				viewportChanged = true
			}
		}
		mp.capture.active = cmd.CaptureActive
		if cmd.CaptureActive {
			mp.capture.generation++
			mp.capture.format = cmd.Format
			mp.capture.quality = cmd.Quality
			mp.capture.maxWidth = cmd.MaxWidth
			mp.capture.maxHeight = cmd.MaxHeight
			mp.capture.minIntervalMS = cmd.MinFrameIntervalMS
		}
		mp.mu.Unlock()
		if viewportChanged || cmd.CaptureActive {
			m.triggerInvalidate()
		}
		mp.wake()
		st := m.snapshotPageState(mp)
		reply.Page = &st
		return reply
	}

	m.mu.Lock()
	mp := m.resolvePageLocked(cmd.PageID)
	m.mu.Unlock()
	if mp == nil && cmd.URL != "" {
		mp, _ = m.ensureManagedPage(cmd.PageID, cmd.WorkspaceID, cmd.WorktreeID, cmd.TabID, cmd.URL, true, cmd.ViewportWidth, cmd.ViewportHeight)
	}
	if mp == nil || mp.wv == nil || mp.wv.IsDestroyed() {
		return fail("not_found", "Browser page is not available on this host.")
	}
	pg := mp.wv.Page()
	if pg == nil {
		return fail("browser_error", "Browser page surface is unavailable.")
	}

	switch cmd.Kind {
	case "goto":
		safeURL, ok := browserpane.SafeBrowserURL(cmd.URL)
		if !ok {
			return fail("invalid_argument", "Only http://, https://, and about:blank URLs are allowed.")
		}
		mp.mu.Lock()
		mp.url = safeURL
		mp.mu.Unlock()
		if err := pg.LoadURL(safeURL); err != nil {
			return fail("browser_error", err.Error())
		}
		// Wait briefly for navigation commit so reply reflects settled URL/title when fast.
		time.Sleep(40 * time.Millisecond)

	case "back":
		pg.GoBack()
		time.Sleep(25 * time.Millisecond)

	case "forward":
		pg.GoForward()
		time.Sleep(25 * time.Millisecond)

	case "reload":
		if cmd.IgnoreCache {
			pg.ReloadIgnoringCache()
		} else {
			pg.Reload()
		}

	case "stop":
		pg.Stop()

	case "viewport":
		mp.mu.Lock()
		if cmd.ViewportWidth > 0 {
			mp.viewportW = clampInt(cmd.ViewportWidth, minViewportWidth, maxViewportWidth)
		}
		if cmd.ViewportHeight > 0 {
			mp.viewportH = clampInt(cmd.ViewportHeight, minViewportHeight, maxViewportHeight)
		}
		mp.mu.Unlock()
		m.triggerInvalidate()

	case "mouseClick":
		evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := pg.EvalContext(evalCtx, buildClickJS(cmd.X, cmd.Y, cmd.Radius, cmd.Button))
		cancel()
		if err != nil {
			return fail("browser_error", err.Error())
		}

	case "mouseMove":
		evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := pg.EvalContext(evalCtx, buildPointerEventJS("move", cmd.X, cmd.Y, cmd.Button))
		cancel()
		if err != nil {
			return fail("browser_error", err.Error())
		}

	case "mouseDown":
		evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := pg.EvalContext(evalCtx, buildPointerEventJS("down", cmd.X, cmd.Y, cmd.Button))
		cancel()
		if err != nil {
			return fail("browser_error", err.Error())
		}

	case "mouseUp":
		evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := pg.EvalContext(evalCtx, buildPointerEventJS("up", cmd.X, cmd.Y, cmd.Button))
		cancel()
		if err != nil {
			return fail("browser_error", err.Error())
		}

	case "mouseWheel":
		evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := pg.EvalContext(evalCtx, buildWheelJS(cmd.X, cmd.Y, cmd.DeltaX, cmd.DeltaY))
		cancel()
		if err != nil {
			return fail("browser_error", err.Error())
		}
		reply.Positioned = true

	case "keyboardInsertText":
		evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := pg.EvalContext(evalCtx, buildInsertTextJS(cmd.Text))
		cancel()
		if err != nil {
			return fail("browser_error", err.Error())
		}

	case "keypress":
		evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := pg.EvalContext(evalCtx, buildKeypressJS(cmd.Key, cmd.Modifiers))
		cancel()
		if err != nil {
			return fail("browser_error", err.Error())
		}

	default:
		return fail("unsupported_capability", "Unsupported browser host command: "+cmd.Kind)
	}

	mp.wake()
	st := m.snapshotPageState(mp)
	reply.Page = &st
	return reply
}

// StartLocalBridge maintains the owner-authenticated `localrpc` browser-host session with local `orcad`,
// automatically re-attaching across in-place `orcad` runtime image restarts and detaching cleanly on `Shutdown()`.
func (m *Manager) StartLocalBridge(ctx context.Context, dial func(context.Context) (*orcarpc.LocalClient, error)) {
	if dial == nil {
		return
	}
	bridgeCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	if m.bridgeCancel != nil {
		m.bridgeCancel()
	}
	m.bridgeCancel = cancel
	m.mu.Unlock()

	go func() {
		for {
			if bridgeCtx.Err() != nil {
				return
			}
			m.runOneBridgeSession(bridgeCtx, dial)
			select {
			case <-bridgeCtx.Done():
				return
			case <-time.After(400 * time.Millisecond):
			}
		}
	}()
}

func (m *Manager) runOneBridgeSession(ctx context.Context, dial func(context.Context) (*orcarpc.LocalClient, error)) {
	pollClient, err := dial(ctx)
	if err != nil || pollClient == nil {
		return
	}
	defer pollClient.Close()

	pushClient, err := dial(ctx)
	if err != nil || pushClient == nil {
		return
	}
	defer pushClient.Close()

	m.mu.Lock()
	hostedPages := make([]*managedPage, 0, len(m.pages))
	for _, mp := range m.pages {
		if mp.hosted {
			hostedPages = append(hostedPages, mp)
		}
	}
	m.mu.Unlock()

	existingStates := make([]orcarpc.BrowserHostPageState, 0, len(hostedPages))
	for _, mp := range hostedPages {
		existingStates = append(existingStates, m.snapshotPageState(mp))
	}

	var attached struct {
		HostSessionID string `json:"hostSessionId"`
	}
	attachCtx, cancelAttach := context.WithTimeout(ctx, 5*time.Second)
	err = pollClient.Call(attachCtx, "gorca.browserHost.attach", map[string]any{
		"pages": existingStates,
	}, &attached)
	cancelAttach()
	if err != nil || attached.HostSessionID == "" {
		return
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.hostSessionID = attached.HostSessionID
	m.pushClient = pushClient
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		if m.hostSessionID == attached.HostSessionID {
			m.hostSessionID = ""
			m.pushClient = nil
		}
		m.mu.Unlock()
		detCtx, cancelDet := context.WithTimeout(context.Background(), 750*time.Millisecond)
		_ = pushClient.Call(detCtx, "gorca.browserHost.detach", map[string]any{
			"hostSessionId": attached.HostSessionID,
		}, nil)
		cancelDet()
	}()

	for {
		if ctx.Err() != nil {
			return
		}
		var next struct {
			Commands []orcarpc.BrowserHostCommand `json:"commands"`
		}
		pollCtx, cancelPoll := context.WithTimeout(ctx, 25*time.Second)
		err := pollClient.Call(pollCtx, "gorca.browserHost.nextCommand", map[string]any{
			"hostSessionId": attached.HostSessionID,
			"waitMs":        15000,
		}, &next)
		cancelPoll()
		if err != nil {
			if bytes.Contains([]byte(err.Error()), []byte("method_not_found")) {
				time.Sleep(2 * time.Second)
			}
			return
		}
		for _, cmd := range next.Commands {
			go func(c orcarpc.BrowserHostCommand) {
				cmdCtx, cancelCmd := context.WithTimeout(ctx, 20*time.Second)
				rep := m.ExecuteCommand(cmdCtx, c)
				cancelCmd()
				rep.HostSessionID = attached.HostSessionID
				repCtx, cancelRep := context.WithTimeout(context.Background(), 5*time.Second)
				_ = pushClient.Call(repCtx, "gorca.browserHost.reply", rep, nil)
				cancelRep()
			}(cmd)
		}
	}
}

// Shutdown detaches the browser host from `orcad` and destroys all embedded `mygo.WebView` instances.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	cancel := m.bridgeCancel
	m.bridgeCancel = nil
	pc := m.pushClient
	sid := m.hostSessionID
	m.pushClient = nil
	m.hostSessionID = ""
	all := make([]*managedPage, 0, len(m.pages))
	for _, mp := range m.pages {
		all = append(all, mp)
	}
	clear(m.pages)
	clear(m.aliases)
	m.mu.Unlock()

	if pc != nil && sid != "" {
		detCtx, cancelDet := context.WithTimeout(context.Background(), 750*time.Millisecond)
		_ = pc.Call(detCtx, "gorca.browserHost.detach", map[string]any{"hostSessionId": sid}, nil)
		cancelDet()
	}
	if cancel != nil {
		cancel()
	}
	for _, mp := range all {
		destroyManagedPage(mp)
	}
}
