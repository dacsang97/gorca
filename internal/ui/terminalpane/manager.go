package terminalpane

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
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
	RestorePending            bool
	menuOpen                  bool
	menuX, menuY              float32

	onRestore       func()
	onRestoreAll    func()
	mobileHoldCount func() int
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
	OnOpenFilePath func(worktreeID, rawLink string)
	OnToast        func(msg string)
	OnTitleChanged func(handle, title string)
	OnInvalidate   func()
}

// Manager owns the pool of active *terminal.Terminal panes backed by orcad's terminal.multiplex.
type Manager struct {
	client *orcarpc.Client
	cb     ManagerCallbacks

	mu            sync.Mutex
	fontSize      int
	lastFontApply time.Time
	fontTimer     *time.Timer
	sessions      map[string]*PaneSession
	attaching     map[string]bool
	errors        map[string]string
}

func NewManager(client *orcarpc.Client, cb ManagerCallbacks) *Manager {
	return &Manager{
		client:    client,
		cb:        cb,
		fontSize:  13,
		sessions:  make(map[string]*PaneSession),
		attaching: make(map[string]bool),
		errors:    make(map[string]string),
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
			t.SetFont(terminal.Font{Size: float32(size)})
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
			t.SetFont(terminal.Font{Size: float32(curSize)})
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
			termMu.Lock()
			t := termRef
			termMu.Unlock()
			if t != nil {
				t.Resize(cols, rows)
			}
		},
		func(title string) {
			if m.cb.OnTitleChanged != nil {
				m.cb.OnTitleChanged(handle, title)
			}
		},
	)

	sess := &PaneSession{
		Handle:          handle,
		WorktreeID:      worktreeID,
		Conn:            conn,
		mobileHoldCount: m.MobileHoldCount,
	}
	sess.onRestore = func() {
		m.RestoreFitAsync(context.Background(), handle)
	}
	sess.onRestoreAll = func() {
		st := conn.MobileState()
		m.RestoreAllFitsAsync(context.Background(), st.DesktopCols, st.DesktopRows)
	}
	conn.SetOnMobileStateChanged(func() {
		if m.cb.OnInvalidate != nil {
			m.cb.OnInvalidate()
		}
	})

	m.mu.Lock()
	fontSize := m.fontSize
	m.mu.Unlock()
	if fontSize <= 0 {
		fontSize = 13
	}
	lightTerm, darkTerm := theme.TerminalThemes()

	opts := terminal.Options{
		Conn:             conn,
		ResizeByConn:     true,
		ShellIntegration: true,
		NoExitMessage:    true,
		Font:             terminal.Font{Size: float32(fontSize)},
		Theme:            lightTerm,
		DarkTheme:        darkTerm,
		CopyOnSelect:     terminal.CopyOnSelectClipboard,
		RightClick:       terminal.RightClickIgnore,
		OnSearch: func(s terminal.SearchStatus) {
			sess.SearchInfo = s
		},
		OpenLink: func(link string) bool {
			return HandleOpenLink(link, LinkCallbacks{
				OpenSafeURL: m.cb.OnOpenSafeURL,
				OpenFilePath: func(rawPath string) {
					if m.cb.OnOpenFilePath != nil {
						m.cb.OnOpenFilePath(worktreeID, rawPath)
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
			// Intercept clipboard images and save via clipboard.saveImageAsTempFile (never polluting git worktree).
			pngBytes, err := d.Read(transfer.PNG)
			if err != nil || len(pngBytes) == 0 {
				return false
			}
			go func() {
				path, serr := client.ClipboardSaveImageAsTempFile(context.Background(), pngBytes, "image/png")
				if serr != nil {
					if m.cb.OnToast != nil {
						m.cb.OnToast("Image paste failed: " + serr.Error())
					}
					return
				}
				termMu.Lock()
				t := termRef
				termMu.Unlock()
				if t != nil && path != "" {
					t.Paste(path)
				}
			}()
			return true
		},
		OnDrop: func(paths []string) bool {
			if len(paths) == 0 {
				return false
			}
			quoted := make([]string, 0, len(paths))
			for _, p := range paths {
				quoted = append(quoted, shellQuote(p))
			}
			termMu.Lock()
			t := termRef
			termMu.Unlock()
			if t != nil {
				t.Paste(strings.Join(quoted, " "))
				return true
			}
			return false
		},
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			if isAppShortcutAllowedOverTerminal(mods, key) {
				if m.cb.OnAppShortcut != nil {
					return m.cb.OnAppShortcut(mods, key)
				}
			}
			return false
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

	streamID, err := client.Mux.SubscribeWithEvents(ctx, handle, 100, 32, "gorca-"+handle, conn.HandleFrame, conn.HandleMultiplexEvent)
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
	m.mu.Unlock()
	log.Printf("gorca/term: attached handle=%s worktree=%s streamID=%d", handle, worktreeID, streamID)
	return sess, nil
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
	if sess.Conn != nil {
		_ = sess.Conn.Close()
	}
	if sess.Term != nil {
		_ = sess.Term.Close()
	}
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	handles := make([]string, 0, len(m.sessions))
	for h := range m.sessions {
		handles = append(handles, h)
	}
	m.mu.Unlock()
	for _, h := range handles {
		m.Detach(h)
	}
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

// RestoreFitAsync reclaims a single terminal from mobile-fit back to the Desktop window's dimensions.
func (m *Manager) RestoreFitAsync(ctx context.Context, handle string) {
	m.mu.Lock()
	sess := m.sessions[handle]
	client := m.client
	if sess == nil || sess.RestorePending {
		m.mu.Unlock()
		return
	}
	sess.RestorePending = true
	sess.OverlayCollapsedForDriver = ""
	m.mu.Unlock()

	if m.cb.OnInvalidate != nil {
		m.cb.OnInvalidate()
	}

	go func() {
		defer func() {
			m.mu.Lock()
			if cur := m.sessions[handle]; cur != nil {
				cur.RestorePending = false
			}
			m.mu.Unlock()
			if m.cb.OnInvalidate != nil {
				m.cb.OnInvalidate()
			}
		}()
		var cols, rows int
		if sess.Conn != nil {
			cols, rows = sess.Conn.ClaimDesktopViewport(0, 0)
		}
		if client != nil {
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			var vp *orcarpc.ViewportSize
			if cols > 0 && rows > 0 {
				vp = &orcarpc.ViewportSize{Cols: cols, Rows: rows}
			}
			_, _ = client.TerminalRestoreFit(rctx, handle, vp)
			cancel()
		}
	}()
}

// RestoreAllFitsAsync reclaims all mobile-fitted terminals back to Desktop dimensions.
func (m *Manager) RestoreAllFitsAsync(ctx context.Context, fallbackCols, fallbackRows int) {
	m.mu.Lock()
	client := m.client
	var targets []*PaneSession
	for _, s := range m.sessions {
		if s != nil && s.HasMobileOverlay() && !s.RestorePending {
			s.RestorePending = true
			s.OverlayCollapsedForDriver = ""
			targets = append(targets, s)
			if fallbackCols <= 0 || fallbackRows <= 0 {
				st := s.MobileState()
				if st.DesktopCols > 0 && st.DesktopRows > 0 {
					fallbackCols, fallbackRows = st.DesktopCols, st.DesktopRows
				}
			}
		}
	}
	m.mu.Unlock()
	if len(targets) == 0 {
		return
	}
	if m.cb.OnInvalidate != nil {
		m.cb.OnInvalidate()
	}

	go func() {
		defer func() {
			m.mu.Lock()
			for _, t := range targets {
				t.RestorePending = false
			}
			m.mu.Unlock()
			if m.cb.OnInvalidate != nil {
				m.cb.OnInvalidate()
			}
		}()
		if client != nil {
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = client.TerminalRestoreAllFits(rctx)
			cancel()
		}
		for _, t := range targets {
			var cols, rows int
			if t.Conn != nil {
				cols, rows = t.Conn.ClaimDesktopViewport(fallbackCols, fallbackRows)
			}
			if client != nil && cols > 0 && rows > 0 {
				rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_, _ = client.TerminalRestoreFit(rctx, t.Handle, &orcarpc.ViewportSize{Cols: cols, Rows: rows})
				cancel()
			}
		}
	}()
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

func shellQuote(p string) string {
	if !strings.ContainsAny(p, " \t\n'\"\\$`()&;|<>") {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}
