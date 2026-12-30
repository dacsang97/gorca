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
	"github.com/dacsang97/gorca/internal/ui/linkguard"
	"github.com/dacsang97/gorca/internal/ui/rx"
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
	ReadOnly                  bool
	SearchOpen                bool
	SearchText                string
	SearchInfo                terminal.SearchStatus
	OverlayCollapsedForDriver string
	restorePending            atomic.Bool
	linkPreview               terminalLinkPreview
	openLink                  func(string) bool

	lastUsedNano atomic.Int64

	onRestore       func()
	onRestoreAll    func()
	mobileHoldCount func() int
	attachments     terminalAttachments

	// rev tells the view that the session's state changed: the find bar,
	// the link preview and the viewport overlay follow it, never output.
	rev rx.Rev
	// context is the window showing the session, nil while none does.
	context atomic.Pointer[ui.Context]
	mounted ui.Element // the terminal's element there; UI thread
}

// mount connects the session to the view showing it, and returns what disconnects it.
func (s *PaneSession) mount(c *ui.Context, term ui.Element) (unmount func()) {
	s.context.Store(c)
	s.mounted = term
	s.linkPreview.since = c.Now()
	if s.Conn != nil {
		s.Conn.setViewChanged(s.changed)
	}
	return func() {
		// A view made anew in another place takes the session before the old one goes.
		if s.mounted != term {
			return
		}
		s.clearLinkPreview()
		s.linkPreview.hover = linkHover{}
		s.context.Store(nil)
		s.mounted = ui.Element{}
		if s.Conn != nil {
			s.Conn.setViewChanged(nil)
			s.Conn.setDesktopActive(false, false)
		}
	}
}

// gridChanged clears a link preview laid over the old grid, from any goroutine.
func (s *PaneSession) gridChanged() {
	if c := s.context.Load(); c != nil {
		grid := s.linkPreviewGrid()
		c.Post(func() {
			if s.linkPreview.card.raw != "" && s.linkPreview.grid != grid {
				s.dismissLinkPreview()
			}
		})
	}
}

// changed has the view read the session's state again, from any goroutine.
func (s *PaneSession) changed() {
	if c := s.context.Load(); c != nil {
		c.Post(s.rev.Touch)
	}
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
	OnAppShortcut func(mods ui.Modifiers, key ui.Key) bool
	// OnOpenURL opens a vetted http(s) link from worktreeID's terminal.
	OnOpenURL      func(worktreeID, safeURL string)
	OnOpenFilePath func(worktreeID, terminalHandle, rawLink string)
	OnToast        func(msg string)
	OnTitleChanged func(handle, title string)
	// OnSizingOwnerChanged runs when the daemon-reported client controlling a
	// terminal's viewport changes. It may run from any goroutine.
	OnSizingOwnerChanged func()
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
	parked         map[*orcarpc.Client]map[string]*PaneSession
	attaching      map[string]*PaneSession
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
		parked:         make(map[*orcarpc.Client]map[string]*PaneSession),
		attaching:      make(map[string]*PaneSession),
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
			for _, s := range m.sessions {
				// Hidden panes drain at the same clock while their brief stream
				// grace ends. Their server stream is paused after that grace, so
				// this does not turn into continuous background rendering work;
				// it only prevents a parse burst when the pane is revealed.
				if s != nil && s.Conn != nil {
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

// FontSize returns the configured terminal font size in DIPs.
func (m *Manager) FontSize() int {
	m.mu.Lock()
	size := m.fontSize
	m.mu.Unlock()
	if size == 0 {
		return 13
	}
	return size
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
		live := m.liveTerminalsLocked()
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
		live := m.liveTerminalsLocked()
		m.mu.Unlock()
		for _, t := range live {
			t.SetFont(terminalFont(curSize))
		}
	})
	m.mu.Unlock()
}

func (m *Manager) liveTerminalsLocked() []*terminal.Terminal {
	live := make([]*terminal.Terminal, 0, len(m.sessions))
	add := func(sessions map[string]*PaneSession) {
		for _, s := range sessions {
			if s != nil && s.Term != nil {
				live = append(live, s.Term)
			}
		}
	}
	add(m.sessions)
	for _, sessions := range m.parked {
		add(sessions)
	}
	return live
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
	go closeSessions(sessions)
}

// SwitchClient keeps the old machine's emulators only for the lifetime of
// that exact transport. Handles and even runtime IDs may recur after restart.
func (m *Manager) SwitchClient(next *orcarpc.Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if next == m.client {
		return
	}
	if m.client != nil && len(m.sessions) != 0 {
		for _, s := range m.sessions {
			s.Conn.setDesktopActive(false, false)
			s.Conn.setVisibility(false, false)
		}
		m.parked[m.client] = m.sessions
	}
	m.client = next
	m.sessions = m.parked[next]
	delete(m.parked, next)
	if m.sessions == nil {
		m.sessions = make(map[string]*PaneSession)
	}
	clear(m.attaching)
	clear(m.errors)
	clear(m.lastSizes)
	clear(m.visibleHandles)
}

// ForgetClient releases a parked transport without disturbing a later selection.
func (m *Manager) ForgetClient(client *orcarpc.Client) {
	m.mu.Lock()
	sessions := m.parked[client]
	delete(m.parked, client)
	m.mu.Unlock()
	closeSessions(sessions)
}

func closeSessions(sessions map[string]*PaneSession) {
	for _, s := range sessions {
		s.close()
	}
}

func (s *PaneSession) close() {
	if s.Conn != nil {
		_ = s.Conn.Close()
	}
	if s.Term != nil {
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
	return m.sessions[handle], m.attaching[handle] != nil, m.errors[handle]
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
	if _, ok := m.sessions[handle]; ok || m.attaching[handle] != nil {
		m.mu.Unlock()
		return
	}
	sess := &PaneSession{Handle: handle, WorktreeID: worktreeID}
	m.attaching[handle] = sess
	delete(m.errors, handle)
	client := m.client
	m.mu.Unlock()

	go func() {
		_, err := m.attachLockedClaimed(ctx, client, sess)
		if onDone != nil && !errors.Is(err, errAttachSuperseded) {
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
	if m.attaching[handle] != nil {
		m.mu.Unlock()
		return nil, nil
	}
	sess := &PaneSession{Handle: handle, WorktreeID: worktreeID}
	m.attaching[handle] = sess
	delete(m.errors, handle)
	client := m.client
	m.mu.Unlock()

	return m.attachLockedClaimed(ctx, client, sess)
}

var errAttachSuperseded = errors.New("terminal attachment superseded")

func (m *Manager) attachLockedClaimed(ctx context.Context, client *orcarpc.Client, sess *PaneSession) (*PaneSession, error) {
	handle, worktreeID := sess.Handle, sess.WorktreeID
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}

	fail := func(err error) (*PaneSession, error) {
		m.mu.Lock()
		if client != m.client || m.attaching[handle] != sess {
			m.mu.Unlock()
			return nil, errAttachSuperseded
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

	active := func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.client == client && (m.attaching[handle] == sess || m.sessions[handle] == sess)
	}
	var termRef *terminal.Terminal
	var termMu sync.Mutex

	conn := NewOrcadTermConn(
		client.Mux,
		0,
		func(cols, rows int) {
			if cols > 0 && rows > 0 {
				m.mu.Lock()
				if m.client == client && (m.attaching[handle] == sess || m.sessions[handle] == sess) {
					m.lastSizes[handle] = [2]int{cols, rows}
				}
				m.mu.Unlock()
			}
			termMu.Lock()
			t := termRef
			termMu.Unlock()
			if t != nil {
				applyTerminalSize(t, cols, rows)
				sess.gridChanged()
			}
		},
		func(title string) {
			if m.cb.OnTitleChanged != nil && active() {
				m.cb.OnTitleChanged(handle, title)
			}
		},
	)
	conn.remoteViewport = client.Local == nil
	conn.handle = handle
	conn.EnableOutputClock(m.clockWake)

	now := time.Now()
	sess.Conn = conn
	sess.mobileHoldCount = m.MobileHoldCount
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
		if active() {
			m.sessionsChanged()
			if m.cb.OnSizingOwnerChanged != nil {
				m.cb.OnSizingOwnerChanged()
			}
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
			sess.rev.Touch()
		},
		OnHoverLink: sess.hoverLink,
		OpenLink: func(link string) bool {
			return linkguard.Open(link, linkguard.Callbacks{
				OpenSafeURL: func(safeURL string) {
					if m.cb.OnOpenURL != nil {
						m.cb.OnOpenURL(worktreeID, safeURL)
					}
				},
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
		OnScroll: func(int) bool {
			sess.dismissLinkPreview()
			return false
		},
		OnZoom: func(terminal.Zoom) bool {
			sess.dismissLinkPreview()
			return false
		},
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			if sess.takeLinkPreviewKey(mods, key) {
				return true
			}
			// On Windows, Ctrl+V is the default ActionPaste keybind (which invokes
			// OnPaste with preferText=true so text+image clipboards paste text
			// instead of uploading an image). Non-Windows platforms use Ctrl+V
			// specifically to paste clipboard image/file attachments into agent TUIs.
			if runtime.GOOS != "windows" && mods == ui.Ctrl && key == ui.KeyV && sess.pasteClipboardAttachment() {
				return true
			}
			return m.handleTerminalKey(sess.Term, mods, key)
		},
	}

	if m.cb.OnOpenURL != nil {
		sess.openLink = opts.OpenLink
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
	conn.feedSnapshot = t.Feed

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
	if client != m.client || m.attaching[handle] != sess {
		m.mu.Unlock()
		sess.close()
		return nil, errAttachSuperseded
	}
	delete(m.attaching, handle)
	delete(m.errors, handle)
	m.sessions[handle] = sess
	conn.setVisibility(m.visibleHandles[handle], m.windowVisible)
	m.ensureOutputClockLocked()
	evict := m.evictLRULocked()
	m.mu.Unlock()
	for _, old := range evict {
		go old.close()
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
	for h, sess := range m.sessions {
		sess.Conn.setVisibility(m.visibleHandles[h], visible)
	}
	m.mu.Unlock()
}

// SetVisibleHandles updates the currently visible terminal handles, enforcing the 12-pane LRU
// and pausing streams that stay hidden beyond the switching grace period.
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
	now := time.Now().UnixNano()
	for h, sess := range m.sessions {
		if visible[h] == m.visibleHandles[h] {
			continue
		}
		if visible[h] {
			sess.lastUsedNano.Store(now)
		}
		sess.Conn.setVisibility(visible[h], m.windowVisible)
	}
	clear(m.visibleHandles)
	for h, shown := range visible {
		if shown {
			m.visibleHandles[h] = true
		}
	}
	evict := m.evictLRULocked()
	m.mu.Unlock()

	for _, old := range evict {
		go old.close()
	}
}

func (m *Manager) evictLRULocked() []*PaneSession {
	total := len(m.sessions)
	for _, sessions := range m.parked {
		total += len(sessions)
	}
	if total <= maxAttachedTerminals {
		return nil
	}
	type candidate struct {
		sessions map[string]*PaneSession
		handle   string
		sess     *PaneSession
		used     int64
	}
	var cands []candidate
	add := func(sessions map[string]*PaneSession, visible map[string]bool) {
		for h, s := range sessions {
			if !visible[h] {
				cands = append(cands, candidate{sessions, h, s, s.lastUsedNano.Load()})
			}
		}
	}
	add(m.sessions, m.visibleHandles)
	for _, sessions := range m.parked {
		add(sessions, nil)
	}
	sort.Slice(cands, func(i, j int) bool {
		return cands[i].used < cands[j].used
	})
	need := total - maxAttachedTerminals
	if need > len(cands) {
		need = len(cands)
	}
	var evicted []*PaneSession
	for i := 0; i < need; i++ {
		delete(cands[i].sessions, cands[i].handle)
		evicted = append(evicted, cands[i].sess)
	}
	return evicted
}

// DetachAll detaches every warm and visible terminal session (e.g. on profile switch).
func (m *Manager) DetachAll() {
	m.detachAll(closeSessions)
}

func (m *Manager) detachAll(release func(map[string]*PaneSession)) {
	m.mu.Lock()
	sessions := m.sessions
	m.sessions = make(map[string]*PaneSession)
	clear(m.attaching)
	clear(m.errors)
	clear(m.visibleHandles)
	parked := m.parked
	m.parked = make(map[*orcarpc.Client]map[string]*PaneSession)
	m.mu.Unlock()
	release(sessions)
	for _, old := range parked {
		release(old)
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
	if ok && sess != nil {
		sess.close()
	}
}

// CloseAll is for desktop exit, when the transports also close. The socket
// disconnect releases all subscriptions. Sending individual unsubscribes
// here could block quit on a full writer queue before the socket is closed.
// Use DetachAll instead when keeping the transport.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	if m.clockStarted && m.clockStop != nil {
		close(m.clockStop)
		m.clockStop = nil
		m.clockStarted = false
	}
	m.mu.Unlock()
	m.detachAll(func(sessions map[string]*PaneSession) {
		for _, s := range sessions {
			if s.Conn != nil {
				s.Conn.closeLocal()
			}
			if s.Term != nil {
				_ = s.Term.Close()
			}
		}
	})
}

// SizingOwner reports the other client the daemon says controls handle's
// viewport: "mobile" for a paired phone, "desktop" for another desktop window,
// or "" when this client owns it. A phone's fit held after it disconnects is
// not ownership and reports "".
func (m *Manager) SizingOwner(handle string) string {
	sess := m.Get(handle)
	if sess == nil {
		return ""
	}
	st := sess.MobileState()
	switch {
	case st.MobileDriving:
		return "mobile"
	case st.RemoteDesktopFit:
		return "desktop"
	}
	return ""
}

// RestoreFit runs the daemon reclaim action for handle.
func (m *Manager) RestoreFit(handle string) {
	m.restoreFitAsync(context.Background(), handle)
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

// sessionsChanged has every pane on screen read its overlay again: each
// offers to restore all while others are held too.
func (m *Manager) sessionsChanged() {
	m.mu.Lock()
	shown := make([]*PaneSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		shown = append(shown, s)
	}
	m.mu.Unlock()
	for _, s := range shown {
		s.changed()
	}
}

func (m *Manager) restoreViewportsAsync(ctx context.Context, client *orcarpc.Client, targets []*PaneSession) {
	m.sessionsChanged()
	go func() {
		for _, sess := range targets {
			err := restoreViewport(ctx, client, sess)
			sess.restorePending.Store(false)
			if err != nil && m.cb.OnToast != nil {
				m.cb.OnToast("Could not take back terminal: " + err.Error())
			}
			m.sessionsChanged()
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

// applyTerminalSize applies the grid the host confirmed, after the frame that
// measured it. An idle PTY may write nothing after SIGWINCH, so an empty write
// has the terminal draw the new grid.
func applyTerminalSize(t *terminal.Terminal, cols, rows int) {
	t.Resize(cols, rows)
	t.Feed(nil)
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
	if key == ui.KeyT && mods == ui.Ctrl|ui.Shift {
		return true
	}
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
