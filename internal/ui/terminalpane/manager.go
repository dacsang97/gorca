package terminalpane

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const (
	maxAttachedTerminals = 12
	hiddenPauseGrace     = 500 * time.Millisecond
	outputClockPeriod    = 33 * time.Millisecond // ~30 Hz background streaming coalescer
)

// PaneSession holds one live MyGo *terminal.Terminal attached to an orcad PTY via OrcadTermConn.
type PaneSession struct {
	Handle                    string
	WorktreeID                string
	Term                      *terminal.Terminal
	Conn                      *OrcadTermConn
	SearchOpen                bool
	SearchText                string
	SearchInfo                terminal.SearchStatus
	OverlayCollapsedForDriver string
	restorePending            atomic.Bool
	menuOpen                  bool
	menuX, menuY              float32

	attachedAt   time.Time
	lastUsedNano atomic.Int64
	pauseTimer   *time.Timer

	onRestore       func()
	onRestoreAll    func()
	mobileHoldCount func() int
	attachments     terminalAttachments
	dropFocus       bool
	clipboard       ui.Services
}

func (s *PaneSession) MobileState() MobileOverlayState {
	if s == nil || s.Conn == nil {
		return MobileOverlayState{}
	}
	return s.Conn.MobileState()
}

func (s *PaneSession) HasMobileOverlay() bool {
	st := s.MobileState()
	return st.MobileDriving || st.MobileFit
}

func (s *PaneSession) MobileHoldCount() int {
	if s != nil && s.mobileHoldCount != nil {
		return s.mobileHoldCount()
	}
	if s.HasMobileOverlay() {
		return 1
	}
	return 0
}

func (s *PaneSession) TriggerRestore() {
	if s != nil && s.onRestore != nil {
		s.onRestore()
	}
}

func (s *PaneSession) TriggerRestoreAll() {
	if s != nil && s.onRestoreAll != nil {
		s.onRestoreAll()
	}
}

type ManagerCallbacks struct {
	OnAppShortcut  func(mods ui.Modifiers, key ui.Key) bool
	OnOpenSafeURL  func(safeURL string)
	OnOpenFilePath func(worktreeID, terminalHandle, rawLink string)
	OnToast        func(msg string)
	OnTitleChanged func(handle, title string)
	OnInvalidate   func()
}

// Manager owns the pool of active *terminal.Terminal panes backed by orcad's terminal.multiplex.
type Manager struct {
	client *orcarpc.Client
	cb     ManagerCallbacks

	mu             sync.Mutex
	fontSize       int
	lastFontApply  time.Time
	fontTimer      *time.Timer
	sessions       map[string]*PaneSession
	attaching      map[string]bool
	errors         map[string]string
	lastSizes      map[string][2]int
	visibleHandles map[string]bool
	windowVisible  bool
	clockStop      chan struct{}
	clockStarted   bool
	clockWake      chan struct{} // poked when output is deferred to the clock; never closed
}

func NewManager(client *orcarpc.Client, cb ManagerCallbacks) *Manager {
	return &Manager{
		client:         client,
		cb:             cb,
		fontSize:       theme.DefaultCodeFontSize,
		sessions:       make(map[string]*PaneSession),
		attaching:      make(map[string]bool),
		errors:         make(map[string]string),
		lastSizes:      make(map[string][2]int),
		visibleHandles: make(map[string]bool),
		clockWake:      make(chan struct{}, 1),
		windowVisible:  true,
	}
}

func (m *Manager) ensureOutputClockLocked() {
	if m.clockStarted {
		return
	}
	m.clockStarted = true
	stop := make(chan struct{})
	m.clockStop = stop
	go func() {
		// Sleep until some output is deferred. Flush the first post-idle batch immediately,
		// then coalesce subsequent bursts relative to the last flush while output keeps arriving.
		// An idle terminal costs zero timer wakeups.
		var lastFlush time.Time
		timer := time.NewTimer(outputClockPeriod)
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		for {
			select {
			case <-stop:
				return
			case <-m.clockWake:
			}
			if !lastFlush.IsZero() {
				if elapsed := time.Since(lastFlush); elapsed < outputClockPeriod {
					timer.Reset(outputClockPeriod - elapsed)
					select {
					case <-stop:
						if !timer.Stop() {
							select {
							case <-timer.C:
							default:
							}
						}
						return
					case <-timer.C:
					}
				}
			}
			m.mu.Lock()
			if !m.windowVisible {
				m.mu.Unlock()
				continue // SetWindowVisible pokes the clock again on restore; keep lastFlush untouched.
			}
			var conns []*OrcadTermConn
			for h, s := range m.sessions {
				if s != nil && s.Conn != nil && (len(m.visibleHandles) == 0 || m.visibleHandles[h]) {
					conns = append(conns, s.Conn)
				}
			}
			lastFlush = time.Now()
			m.mu.Unlock()
			for _, c := range conns {
				c.FlushPendingOutput()
			}
		}
	}()
}

// wakeOutputClock asks the output clock for a flush without blocking; one pending poke is enough.
func wakeOutputClock(wake chan<- struct{}) {
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

// SetFontSize updates the terminal font size in DIPs across all active and future PTY views.
// Single steps apply immediately; rapid multi-clicks coalesce over 75ms so zsh never gets
// interrupted mid-prompt-redraw by back-to-back SIGWINCH bursts.
func (m *Manager) SetFontSize(size int) {
	if size < 10 {
		size = 10
	} else if size > 24 {
		size = 24
	}
	const coalesceWindow = 75 * time.Millisecond
	now := time.Now()

	m.mu.Lock()
	m.fontSize = size
	if m.fontTimer != nil {
		m.fontTimer.Stop()
		m.fontTimer = nil
	}
	if now.Sub(m.lastFontApply) >= coalesceWindow {
		m.lastFontApply = now
		live := make([]*terminal.Terminal, 0, len(m.sessions))
		for _, s := range m.sessions {
			if s != nil && s.Term != nil {
				live = append(live, s.Term)
			}
		}
		m.mu.Unlock()
		for _, t := range live {
			t.SetFont(terminalFont(size))
		}
		return
	}
	m.fontTimer = time.AfterFunc(coalesceWindow, func() {
		m.mu.Lock()
		m.fontTimer = nil
		m.lastFontApply = time.Now()
		curSize := m.fontSize
		live := make([]*terminal.Terminal, 0, len(m.sessions))
		for _, s := range m.sessions {
			if s != nil && s.Term != nil {
				live = append(live, s.Term)
			}
		}
		m.mu.Unlock()
		for _, t := range live {
			t.SetFont(terminalFont(curSize))
		}
		if m.cb.OnInvalidate != nil {
			m.cb.OnInvalidate()
		}
	})
	m.mu.Unlock()
}

func (m *Manager) SetClient(client *orcarpc.Client) {
	m.mu.Lock()
	m.client = client
	m.mu.Unlock()
}

// RebindClient drops local subscriptions so visible panes reattach to the same
// daemon-owned terminal handles using the replacement connection.
func (m *Manager) RebindClient(client *orcarpc.Client) {
	m.mu.Lock()
	sessions := m.sessions
	m.client = client
	m.sessions = make(map[string]*PaneSession)
	clear(m.attaching)
	clear(m.errors)
	m.mu.Unlock()
	for _, s := range sessions {
		_ = s.Conn.Close()
		_ = s.Term.Close()
	}
}

func (m *Manager) Get(handle string) *PaneSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[handle]
}

// Status reports the live session, whether an attach is currently in flight, and any last error.
func (m *Manager) Status(handle string) (*PaneSession, bool, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[handle], m.attaching[handle], m.errors[handle]
}

// ClearError resets a failed attach state so the user can retry.
func (m *Manager) ClearError(handle string) {
	m.mu.Lock()
	delete(m.errors, handle)
	m.mu.Unlock()
}

// EnsureAttachedAsync claims the attaching slot synchronously so callers on the UI frame loop
// can safely trigger lazy attaches without spawning duplicate goroutines.
func (m *Manager) EnsureAttachedAsync(ctx context.Context, handle, worktreeID string, onDone func(error)) {
	if handle == "" {
		return
	}
	m.mu.Lock()
	if _, ok := m.sessions[handle]; ok || m.attaching[handle] {
		m.mu.Unlock()
		return
	}
	m.attaching[handle] = true
	delete(m.errors, handle)
	client := m.client
	m.mu.Unlock()

	go func() {
		_, err := m.attachLockedClaimed(ctx, client, handle, worktreeID)
		if onDone != nil {
			onDone(err)
		}
	}()
}

// EnsureAttached creates or retrieves the *terminal.Terminal attached to handle via terminal.multiplex.
func (m *Manager) EnsureAttached(ctx context.Context, handle, worktreeID string) (*PaneSession, error) {
	m.mu.Lock()
	if existing, ok := m.sessions[handle]; ok {
		m.mu.Unlock()
		return existing, nil
	}
	if m.attaching[handle] {
		m.mu.Unlock()
		return nil, nil
	}
	m.attaching[handle] = true
	delete(m.errors, handle)
	client := m.client
	m.mu.Unlock()

	return m.attachLockedClaimed(ctx, client, handle, worktreeID)
}

func (m *Manager) attachLockedClaimed(ctx context.Context, client *orcarpc.Client, handle, worktreeID string) (*PaneSession, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}

	fail := func(err error) (*PaneSession, error) {
		m.mu.Lock()
		if client != m.client {
			m.mu.Unlock()
			return nil, err
		}
		delete(m.attaching, handle)
		if err != nil {
			m.errors[handle] = err.Error()
		}
		m.mu.Unlock()
		return nil, err
	}

	if client == nil || client.Mux == nil {
		return fail(fmt.Errorf("orcad client not connected"))
	}

	var termRef *terminal.Terminal
	var termMu sync.Mutex

	conn := NewOrcadTermConn(
		client.Mux,
		0,
		func(cols, rows int) {
			if cols > 0 && rows > 0 {
				m.mu.Lock()
				m.lastSizes[handle] = [2]int{cols, rows}
				m.mu.Unlock()
			}
			termMu.Lock()
			t := termRef
			termMu.Unlock()
			if t != nil {
				m.applyTerminalSize(t, cols, rows)
			}
		},
		func(title string) {
			if m.cb.OnTitleChanged != nil {
				m.cb.OnTitleChanged(handle, title)
			}
		},
	)
	conn.remoteViewport = client.Local == nil
	conn.EnableOutputClock(m.clockWake)

	now := time.Now()
	sess := &PaneSession{
		Handle:          handle,
		WorktreeID:      worktreeID,
		Conn:            conn,
		attachedAt:      now,
		mobileHoldCount: m.MobileHoldCount,
	}
	sess.lastUsedNano.Store(now.UnixNano())
	sess.attachments.notify = m.cb.OnToast
	if client.Local == nil {
		sess.attachments.upload = client.StageTerminalAttachment
	}
	sess.onRestore = func() {
		m.restoreFitAsync(context.Background(), handle)
	}
	sess.onRestoreAll = func() {
		m.restoreAllFitsAsync(context.Background())
	}
	conn.SetOnMobileStateChanged(func() {
		if m.cb.OnInvalidate != nil {
			m.cb.OnInvalidate()
		}
	})

	m.mu.Lock()
	fontSize := m.fontSize
	m.mu.Unlock()
	lightTerm, darkTerm := theme.TerminalThemes()

	opts := terminal.Options{
		Conn:             conn,
		ResizeByConn:     true,
		ShellIntegration: true,
		NoExitMessage:    true,
		Scrollback:       2 << 20,  // 2 MiB client scrollback cap
		ImageLimit:       32 << 20, // 32 MiB client image cap
		Font:             terminalFont(fontSize),
		Theme:            lightTerm,
		DarkTheme:        darkTerm,
		CopyOnSelect:     terminal.CopyOnSelectClipboard,
		RightClick:       terminal.RightClickIgnore,
		Keybinds:         terminalKeybinds(),
		OnSearch: func(s terminal.SearchStatus) {
			sess.SearchInfo = s
		},
		OpenLink: func(link string) bool {
			return HandleOpenLink(link, LinkCallbacks{
				OpenSafeURL: m.cb.OnOpenSafeURL,
				OpenFilePath: func(rawPath string) {
					if m.cb.OnOpenFilePath != nil {
						m.cb.OnOpenFilePath(worktreeID, handle, rawPath)
					}
				},
				OnRejectedLink: func(bad, reason string) {
					if m.cb.OnToast != nil {
						m.cb.OnToast("Blocked terminal link: " + reason)
					}
				},
			})
		},
		OnPaste: func(d transfer.Data) bool {
			return sess.attachments.paste(d, true, sess.Term.Paste)
		},
		OnDrop: sess.dropAttachmentPaths,
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			if mods == ui.Ctrl && key == ui.KeyV && sess.pasteClipboardAttachment() {
				return true
			}
			return m.handleTerminalKey(sess.Term, mods, key)
		},
	}

	t, err := terminal.New(opts)
	if err != nil {
		_ = conn.Close()
		return fail(fmt.Errorf("init libghostty-vt terminal: %w", err))
	}
	termMu.Lock()
	termRef = t
	termMu.Unlock()
	sess.Term = t

	m.mu.Lock()
	initCols, initRows := 100, 32
	if sz, ok := m.lastSizes[handle]; ok && sz[0] > 0 && sz[1] > 0 {
		initCols, initRows = sz[0], sz[1]
	}
	m.mu.Unlock()

	streamID, err := client.Mux.SubscribeWithEvents(ctx, handle, initCols, initRows, "", conn.HandleFrame, conn.HandleMultiplexEvent)
	if err != nil {
		_ = conn.Close()
		_ = t.Close()
		return fail(fmt.Errorf("subscribe %s: %w", handle, err))
	}
	conn.SetStreamID(streamID)

	m.mu.Lock()
	if client != m.client {
		m.mu.Unlock()
		_ = conn.Close()
		_ = t.Close()
		return nil, errors.New("Orcad connection changed during terminal attach")
	}
	delete(m.attaching, handle)
	delete(m.errors, handle)
	m.sessions[handle] = sess
	m.ensureOutputClockLocked()
	evict := m.evictLRULocked()
	m.mu.Unlock()
	for _, old := range evict {
		if old.pauseTimer != nil {
			old.pauseTimer.Stop()
		}
		if old.Conn != nil {
			_ = old.Conn.Close()
		}
		if old.Term != nil {
			_ = old.Term.Close()
		}
	}
	log.Printf("gorca/term: attached handle=%s worktree=%s streamID=%d", handle, worktreeID, streamID)
	return sess, nil
}

// SetWindowVisible pauses all streams when the window is hidden/minimized and resumes visible panes on restore.
func (m *Manager) SetWindowVisible(visible bool) {
	m.mu.Lock()
	if m.windowVisible == visible {
		m.mu.Unlock()
		return
	}
	m.windowVisible = visible
	vis := make(map[string]bool, len(m.visibleHandles))
	for k, v := range m.visibleHandles {
		vis[k] = v
	}
	m.mu.Unlock()
	m.applyVisibility(vis, visible)
	wakeOutputClock(m.clockWake) // flush output that arrived while hidden
}

// SetVisibleHandles updates the currently visible terminal handles, enforcing the 12-pane LRU
// and server-pausing hidden warm panes after the 500 ms post-attach grace window.
func (m *Manager) SetVisibleHandles(visible map[string]bool) {
	m.mu.Lock()
	// Fast check: skip if the visible set has not changed.
	same := len(visible) == len(m.visibleHandles)
	if same {
		for k := range visible {
			if !m.visibleHandles[k] {
				same = false
				break
			}
		}
	}
	if same {
		m.mu.Unlock()
		return
	}
	next := make(map[string]bool, len(visible))
	now := time.Now().UnixNano()
	for k, v := range visible {
		if v {
			next[k] = true
			if sess := m.sessions[k]; sess != nil {
				sess.lastUsedNano.Store(now)
			}
		}
	}
	m.visibleHandles = next
	winVis := m.windowVisible
	evict := m.evictLRULocked()
	m.mu.Unlock()
	wakeOutputClock(m.clockWake) // flush output that arrived while these panes were hidden

	for _, old := range evict {
		if old.pauseTimer != nil {
			old.pauseTimer.Stop()
		}
		if old.Conn != nil {
			_ = old.Conn.Close()
		}
		if old.Term != nil {
			_ = old.Term.Close()
		}
	}
	m.applyVisibility(next, winVis)
}

func (m *Manager) applyVisibility(visible map[string]bool, winVisible bool) {
	var toPause []*OrcadTermConn
	var toResume []*OrcadTermConn
	now := time.Now()

	m.mu.Lock()
	for h, sess := range m.sessions {
		if sess == nil || sess.Conn == nil {
			continue
		}
		isVis := winVisible && visible[h]
		if isVis {
			if sess.pauseTimer != nil {
				sess.pauseTimer.Stop()
				sess.pauseTimer = nil
			}
			toResume = append(toResume, sess.Conn)
			continue
		}
		if !winVisible || now.Sub(sess.attachedAt) >= hiddenPauseGrace {
			if sess.pauseTimer != nil {
				sess.pauseTimer.Stop()
				sess.pauseTimer = nil
			}
			toPause = append(toPause, sess.Conn)
		} else if sess.pauseTimer == nil {
			rem := hiddenPauseGrace - now.Sub(sess.attachedAt)
			handle := h
			s := sess
			s.pauseTimer = time.AfterFunc(rem, func() {
				m.mu.Lock()
				s.pauseTimer = nil
				stillHidden := !m.windowVisible || !m.visibleHandles[handle]
				stillLive := m.sessions[handle] == s
				m.mu.Unlock()
				if stillLive && stillHidden && s.Conn != nil {
					s.Conn.SetServerPaused(true)
				}
			})
		}
	}
	m.mu.Unlock()

	for _, c := range toResume {
		c.SetServerPaused(false)
	}
	for _, c := range toPause {
		c.SetServerPaused(true)
	}
}

func (m *Manager) evictLRULocked() []*PaneSession {
	if len(m.sessions) <= maxAttachedTerminals {
		return nil
	}
	type candidate struct {
		handle string
		sess   *PaneSession
		used   int64
	}
	var cands []candidate
	for h, s := range m.sessions {
		if m.visibleHandles[h] {
			continue
		}
		cands = append(cands, candidate{handle: h, sess: s, used: s.lastUsedNano.Load()})
	}
	sort.Slice(cands, func(i, j int) bool {
		return cands[i].used < cands[j].used
	})
	need := len(m.sessions) - maxAttachedTerminals
	if need > len(cands) {
		need = len(cands)
	}
	var evicted []*PaneSession
	for i := 0; i < need; i++ {
		delete(m.sessions, cands[i].handle)
		evicted = append(evicted, cands[i].sess)
	}
	return evicted
}

// DetachAll detaches every warm and visible terminal session (e.g. on profile switch).
func (m *Manager) DetachAll() {
	m.mu.Lock()
	sessions := m.sessions
	m.sessions = make(map[string]*PaneSession)
	clear(m.attaching)
	clear(m.errors)
	clear(m.visibleHandles)
	m.mu.Unlock()
	for _, s := range sessions {
		if s == nil {
			continue
		}
		if s.pauseTimer != nil {
			s.pauseTimer.Stop()
		}
		if s.Conn != nil {
			_ = s.Conn.Close()
		}
		if s.Term != nil {
			_ = s.Term.Close()
		}
	}
}

// Detach closes the local *terminal.Terminal and unsubscribes from terminal.multiplex without leaks.
func (m *Manager) Detach(handle string) {
	m.mu.Lock()
	sess, ok := m.sessions[handle]
	delete(m.sessions, handle)
	delete(m.attaching, handle)
	delete(m.errors, handle)
	m.mu.Unlock()
	if !ok || sess == nil {
		return
	}
	if sess.pauseTimer != nil {
		sess.pauseTimer.Stop()
	}
	if sess.Conn != nil {
		_ = sess.Conn.Close()
	}
	if sess.Term != nil {
		_ = sess.Term.Close()
	}
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	if m.clockStarted && m.clockStop != nil {
		close(m.clockStop)
		m.clockStop = nil
		m.clockStarted = false
	}
	m.mu.Unlock()
	m.DetachAll()
}

// MobileHoldCount returns the number of attached terminal panes currently controlled by or sized for mobile.
func (m *Manager) MobileHoldCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, s := range m.sessions {
		if s != nil && s.HasMobileOverlay() {
			count++
		}
	}
	return count
}

func (m *Manager) restoreFitAsync(ctx context.Context, handle string) {
	m.mu.Lock()
	sess, client := m.sessions[handle], m.client
	m.mu.Unlock()
	if sess != nil && sess.restorePending.CompareAndSwap(false, true) {
		m.restoreViewportsAsync(ctx, client, []*PaneSession{sess})
	}
}

func (m *Manager) restoreAllFitsAsync(ctx context.Context) {
	m.mu.Lock()
	client := m.client
	var targets []*PaneSession
	for _, sess := range m.sessions {
		if sess.HasMobileOverlay() && sess.restorePending.CompareAndSwap(false, true) {
			targets = append(targets, sess)
		}
	}
	m.mu.Unlock()
	if len(targets) > 0 {
		m.restoreViewportsAsync(ctx, client, targets)
	}
}

func (m *Manager) restoreViewportsAsync(ctx context.Context, client *orcarpc.Client, targets []*PaneSession) {
	if m.cb.OnInvalidate != nil {
		m.cb.OnInvalidate()
	}
	go func() {
		for _, sess := range targets {
			err := restoreViewport(ctx, client, sess)
			sess.restorePending.Store(false)
			if err != nil && m.cb.OnToast != nil {
				m.cb.OnToast("Could not take back terminal: " + err.Error())
			}
			if m.cb.OnInvalidate != nil {
				m.cb.OnInvalidate()
			}
		}
	}()
}

func restoreViewport(ctx context.Context, client *orcarpc.Client, sess *PaneSession) error {
	if sess.HasMobileOverlay() {
		// ClaimViewport alone does not release the mobile driver on Electron.
		// Wait for the unary release before claiming geometry on this stream.
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, err := client.TerminalRestoreFit(rctx, sess.Handle, nil); err != nil {
			return err
		}
	}
	return sess.Conn.claimDesktopViewport(false)
}

func (m *Manager) applyTerminalSize(t *terminal.Terminal, cols, rows int) {
	t.Resize(cols, rows)
	// ResizeByConn applies the grid after the frame that measured it. An idle
	// PTY may emit no output after SIGWINCH, so explicitly request the next frame.
	if m.cb.OnInvalidate != nil {
		m.cb.OnInvalidate()
	}
}

func terminalKeybinds() []terminal.Keybind {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return []terminal.Keybind{{Mods: ui.Super, Key: ui.KeyBackspace, Action: terminal.ActionScrollToBottom}}
}

func (m *Manager) handleTerminalKey(t *terminal.Terminal, mods ui.Modifiers, key ui.Key) bool {
	if runtime.GOOS == "darwin" && mods == ui.Super && key == ui.KeyBackspace {
		t.Send([]byte{0x15}) // Ctrl+U: kill the input line, as in Orca Electron.
		// Send bypasses MyGo's usual scroll-to-live on keypress. Let the
		// binding below OnKey return to the live prompt without pressing Enter.
		return false
	}
	return isAppShortcutAllowedOverTerminal(mods, key) && m.cb.OnAppShortcut != nil &&
		m.cb.OnAppShortcut(mods, key)
}

func isAppShortcutAllowedOverTerminal(mods ui.Modifiers, key ui.Key) bool {
	if mods&ui.Cmd == 0 {
		return false
	}
	switch key {
	case ui.KeyK, ui.KeyP, ui.KeyW, ui.KeyT, ui.KeyD, ui.KeyF, ui.KeyB, ui.KeyO, ui.KeyComma, ui.KeyBackslash:
		return true
	default:
		return false
	}
}
