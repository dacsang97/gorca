package terminalpane

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	maxConnBufferBytes    = 4 * 1024 * 1024 // 4 MiB bounded ring buffer
	pauseHighWatermark    = 3 * 1024 * 1024 // pause stream above 3 MiB
	pauseLowWatermark     = 1 * 1024 * 1024 // resume stream below 1 MiB
	maxPendingInputChunks = 128
	ackCoalesceThreshold  = 32 * 1024 // flush OpAck at 1/8th of 256 KiB window or buffer drain
	echoBypassWindow      = 200 * time.Millisecond
	resizeDragThrottle    = 65 * time.Millisecond
	// inputAckStall is the keystroke-to-InputAck round trip logged as typing lag.
	inputAckStall = 300 * time.Millisecond
)

// MultiplexSender abstracts the subset of orcarpc.TerminalMultiplexer needed by OrcadTermConn.
type MultiplexSender interface {
	SendInput(streamID uint32, seq uint64, data []byte) error
	SendResize(streamID uint32, cols, rows int) error
	SendClaimViewport(streamID uint32, cols, rows int) error
	SendAck(streamID uint32, bytes int) error
	SendSetOutputPaused(streamID uint32, paused bool) error
	SendSnapshotRequest(streamID uint32, requestID int) error
	Unsubscribe(streamID uint32) error
}

type pendingInput struct {
	seq      uint64
	data     []byte
	sent     bool
	queuedAt int64 // UnixNano of the keystroke
}

type pendingResize struct {
	offset  int
	cols    int
	rows    int
	initial bool
}

// OrcadTermConn bridges Orca's `terminal.multiplex` binary stream to MyGo's
// `plugins/terminal` `Options.Conn` (`io.ReadWriteCloser` + `Resize(cols, rows int) error`).
//
// Critical reliability invariants:
//   - Reconnect-transparent: transient WS errors NEVER propagate out of Read or Write
//     (because plugins/terminal permanently ends the *Terminal on any I/O error).
//     io.EOF is returned ONLY on Close() (pane closed or PTY exited).
//   - Handles BOTH OpOutput (1) and JSON-wrapped OpOutputSpan (15) with Ack tracking.
//   - The reader applies snapshot and live resize boundaries before handing the
//     next chunk to the emulator, after it has parsed the previous Read.
//   - Bounded 4 MiB output buffer with negotiated SetOutputPaused (opcode 16) backpressure.
type OrcadTermConn struct {
	sender         MultiplexSender
	streamID       atomic.Uint32
	remoteViewport bool // set before the connection is published
	viewportMu     sync.Mutex
	readOnly       bool // set before the connection is published; drops input, resize, and viewport claims
	pauseMu        sync.Mutex
	inputMu        sync.Mutex // serialize new keystrokes with reconnect replay

	mu                  sync.Mutex
	cond                *sync.Cond
	buf                 []byte
	rpos                int
	outputRevision      uint64 // advances when bytes are handed to the terminal
	unackedBytes        int
	closed              bool
	paused              bool
	serverPaused        bool
	pausedOutputDropped bool
	pauseTimer          *time.Timer
	hidden              bool
	useOutputClock      atomic.Bool
	clockWake           chan<- struct{} // set with useOutputClock, before the connection is published
	lastInteractionNano atomic.Int64
	pendingClockSignal  bool
	lastResizeSentAt    time.Time
	resizeTimer         *time.Timer
	seenFirstSnap       bool
	replaying           bool
	replayBytes         int // excludes live output already queued after SnapshotEnd
	snapshotRawReplay   bool
	feedSnapshot        func([]byte)
	onResize            func(cols, rows int)
	onTitle             func(title string)
	onMobileState       func()
	viewChanged         func() // the pane on screen, which shows the mobile state
	nextOutput          func() // runs once, as the next bytes reach the terminal
	inputSeq            uint64
	pendingInputs       []pendingInput
	lastCols            int
	lastRows            int
	pendingResizes      []pendingResize
	desktopCols         int
	desktopRows         int
	requestedCols       int
	requestedRows       int
	resubscribing       bool
	desktopActive       bool
	desktopWindowActive bool
	desktopFitMode      string
	claimOnNextWrite    bool
	viewportReady       bool
	seenViewportFit     bool
	seenViewportDriver  bool
	mobileFit           bool
	mobileCols          int
	mobileRows          int
	mobileDriverID      string
	writeUnavailable    bool

	// handle labels diagnostics; set before the connection is published.
	handle string
	stalls *orcarpc.StallLog
}

func NewOrcadTermConn(sender MultiplexSender, streamID uint32, onResize func(cols, rows int), onTitle func(string)) *OrcadTermConn {
	c := &OrcadTermConn{
		sender:   sender,
		onResize: onResize,
		onTitle:  onTitle,
	}
	c.streamID.Store(streamID)
	c.cond = sync.NewCond(&c.mu)
	c.stalls = orcarpc.NewStallLog(func(kind string, s orcarpc.StallSummary) {
		log.Printf("gorca/term: stall kind=%s handle=%s streamID=%d count=%d maxMs=%d totalMs=%d windowMs=%d detail=%q",
			kind, c.handle, c.streamID.Load(), s.Count, s.Max.Milliseconds(), s.Total.Milliseconds(), s.Window.Milliseconds(), s.Detail)
	})
	return c
}

func (c *OrcadTermConn) SetStreamID(id uint32) {
	c.streamID.Store(id)
}

func (c *OrcadTermConn) StreamID() uint32 {
	return c.streamID.Load()
}

func (c *OrcadTermConn) ReadOnly() bool {
	return c.readOnly
}

func (c *OrcadTermConn) SetOnMobileStateChanged(fn func()) {
	c.mu.Lock()
	c.onMobileState = fn
	c.mu.Unlock()
}

func (c *OrcadTermConn) setViewChanged(fn func()) {
	c.mu.Lock()
	c.viewChanged = fn
	c.mu.Unlock()
}

// onNextOutput runs fn once more bytes reach the terminal; nil forgets the last one asked for. fn must not block.
func (c *OrcadTermConn) onNextOutput(fn func()) {
	c.mu.Lock()
	c.nextOutput = fn
	c.mu.Unlock()
}

// mobileStateNotifyLocked returns what tells the owner and the view of a change of the mobile state.
func (c *OrcadTermConn) mobileStateNotifyLocked() func() {
	owner, view := c.onMobileState, c.viewChanged
	return func() {
		if owner != nil {
			owner()
		}
		if view != nil {
			view()
		}
	}
}

// MobileOverlayState reflects the live mobile-fit hold and active mobile driver status for this PTY.
type MobileOverlayState struct {
	MobileFit        bool
	RemoteDesktopFit bool
	RemoteViewport   bool
	MobileDriving    bool
	DriverClientID   string
	MobileCols       int
	MobileRows       int
	DesktopCols      int
	DesktopRows      int
	LastCols         int
	LastRows         int
}

func (c *OrcadTermConn) MobileState() MobileOverlayState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return MobileOverlayState{
		MobileFit:        c.mobileFit,
		RemoteDesktopFit: c.desktopFitMode == "remote-desktop-fit",
		RemoteViewport:   c.remoteViewport,
		MobileDriving:    c.mobileDriverID != "",
		DriverClientID:   c.mobileDriverID,
		MobileCols:       c.mobileCols,
		MobileRows:       c.mobileRows,
		DesktopCols:      c.desktopCols,
		DesktopRows:      c.desktopRows,
		LastCols:         c.lastCols,
		LastRows:         c.lastRows,
	}
}

// HandleMultiplexEvent processes JSON fit-override-changed and driver-changed events from terminal.multiplex.
func (c *OrcadTermConn) HandleMultiplexEvent(ev orcarpc.MultiplexStreamEvent) {
	var notify func()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	changed := false
	refitLocal := false
	ownershipKnown := c.seenViewportFit && c.seenViewportDriver
	switch ev.Type {
	case orcarpc.MultiplexResubscribing:
		c.viewportReady, c.seenViewportFit, c.seenViewportDriver = false, false, false
		c.requestedCols, c.requestedRows = 0, 0
		c.resubscribing = true
		// Bytes already queued from the old subscription have no sequence
		// boundary against the replacement snapshot. Discard an incomplete
		// replay wholesale rather than splicing it into the next snapshot.
		c.rpos = 0
		c.buf = c.buf[:0]
		c.pendingResizes = c.pendingResizes[:0]
		c.pendingClockSignal = false
		c.replaying = false
		c.replayBytes = 0
		c.pausedOutputDropped = false
		c.unackedBytes = 0
		// Queued resizes update lastCols/lastRows before the reader applies
		// them. Forget that geometry with the queue so the replacement snapshot
		// reapplies the grid even when its dimensions are numerically equal.
		c.lastCols, c.lastRows = 0, 0
		c.lastResizeSentAt = time.Time{}
		if c.resizeTimer != nil {
			c.resizeTimer.Stop()
			c.resizeTimer = nil
		}
	case "fit-override-changed":
		c.seenViewportFit = true
		prevMode := c.desktopFitMode
		if ev.Mode != c.desktopFitMode {
			c.desktopFitMode = ev.Mode
			changed = true
		}
		if !c.readOnly && !c.remoteViewport && prevMode == "remote-desktop-fit" && ev.Mode == "desktop-fit" && c.desktopWindowActive && c.desktopCols > 0 && c.desktopRows > 0 && (c.desktopCols != c.lastCols || c.desktopRows != c.lastRows) {
			refitLocal = true
		}
		nextFit := ev.Mode == "mobile-fit"
		if c.mobileFit != nextFit {
			c.mobileFit = nextFit
			changed = true
		}
		if nextFit && ev.Cols > 0 && ev.Rows > 0 && (c.mobileCols != ev.Cols || c.mobileRows != ev.Rows) {
			c.mobileCols = ev.Cols
			c.mobileRows = ev.Rows
			changed = true
		}
		if !nextFit && (c.mobileCols != 0 || c.mobileRows != 0) {
			c.mobileCols = 0
			c.mobileRows = 0
			changed = true
		}
	case "driver-changed":
		c.seenViewportDriver = true
		nextDriver := ""
		if ev.Driver != nil && ev.Driver.Kind == "mobile" {
			nextDriver = ev.Driver.ClientID
			if nextDriver == "" {
				nextDriver = "mobile"
			}
		}
		if c.mobileDriverID != nextDriver {
			c.mobileDriverID = nextDriver
			changed = true
		}
	}
	if changed {
		notify = c.mobileStateNotifyLocked()
	}
	syncViewport := !c.readOnly && c.remoteViewport && !ownershipKnown && c.canResizePairedViewport() && c.desktopWindowActive
	c.mu.Unlock()

	if notify != nil {
		notify()
	}
	if syncViewport {
		c.syncPairedViewport()
	}
	if refitLocal {
		go c.resizeLocalViewport(0, 0)
	}
}

// HandleFrame processes one decoded TerminalStreamFrame from orcad.
func (c *OrcadTermConn) HandleFrame(frame orcarpc.TerminalStreamFrame) {
	if c.streamID.Load() == 0 && frame.StreamID != 0 {
		c.streamID.Store(frame.StreamID)
	}
	switch frame.Opcode {
	case orcarpc.OpSnapshotStart:
		var sp orcarpc.SnapshotStartPayload
		if json.Unmarshal(frame.Payload, &sp) == nil && sp.Unavailable == "" {
			c.mu.Lock()
			c.pausedOutputDropped = false
			replacing := c.seenFirstSnap
			c.replaying = true
			c.replayBytes = 0
			c.snapshotRawReplay = sp.RawReplay
			c.seenFirstSnap = true
			c.viewportReady = false
			if sp.DisplayMode == "phone" {
				c.mobileFit = true
			}
			c.rpos = 0
			c.buf = c.buf[:0]
			c.pendingClockSignal = false
			if replacing {
				// Cancel incomplete escapes, reset the VT and clear scrollback.
				c.buf = append(c.buf, snapshotResetPrefix...)
			}
			needsResize := len(c.pendingResizes) != 0 || c.lastCols != sp.Cols || c.lastRows != sp.Rows
			c.pendingResizes = c.pendingResizes[:0]
			resumeServer := c.paused && !c.serverPaused
			c.paused = false
			if sp.Cols > 0 && sp.Rows > 0 {
				c.lastCols = sp.Cols
				c.lastRows = sp.Rows
				if c.requestedCols == sp.Cols && c.requestedRows == sp.Rows {
					c.requestedCols, c.requestedRows = 0, 0
				}
				if needsResize && c.onResize != nil {
					// Size a fresh grid immediately. Only replacement grids
					// have a previous frame to protect until SnapshotEnd.
					c.pendingResizes = append(c.pendingResizes, pendingResize{cols: sp.Cols, rows: sp.Rows, initial: !replacing})
					if !replacing {
						c.cond.Signal()
					}
				}
			}
			onTitle := c.onTitle
			c.mu.Unlock()

			if resumeServer {
				c.syncPause()
			}
			if onTitle != nil && sp.LastTitle != "" {
				onTitle(sp.LastTitle)
			}
		}

	case orcarpc.OpSnapshotChunk:
		if len(frame.Payload) > 0 {
			c.appendOutput(frame.Payload)
		}

	case orcarpc.OpSnapshotEnd:
		c.mu.Lock()
		if c.replaying {
			c.replaying = false
			c.replayBytes = len(c.buf) - c.rpos
			c.cond.Signal()
		}
		c.viewportReady = true
		restorePause := c.resubscribing && c.serverPaused
		c.resubscribing = false
		c.mu.Unlock()
		if restorePause {
			c.syncPause()
		}
		if c.remoteViewport {
			c.syncPairedViewport()
		}
		// Flush ONLY inputs that failed locally before leaving the client (`sent == false`).
		// Inputs already written to the wire (`sent == true`) are never blindly replayed on
		// OpSnapshotEnd (preventing duplicate command execution across Go orcad restarts);
		// those resend only if the same runtime explicitly sends InputAckResend.
		c.replayUnsentInputs()
		if c.remoteViewport {
			return
		}
		// Reconcile the latest measurement against the replacement snapshot.
		c.resizeLocalViewport(0, 0)

	case orcarpc.OpOutput:
		if len(frame.Payload) > 0 {
			c.appendStreamOutput(frame.Payload)
			c.recordAckBytes(len(frame.Payload))
		}

	case orcarpc.OpOutputSpan:
		if span, err := orcarpc.DecodeOutputSpan(frame.Payload); err == nil {
			if len(span.Data) > 0 {
				c.appendStreamOutput([]byte(span.Data))
			}
			ackBytes := span.RawLength
			if ackBytes <= 0 {
				ackBytes = len(span.Data)
			}
			if ackBytes > 0 {
				c.recordAckBytes(ackBytes)
			}
		}

	case orcarpc.OpResized:
		var r orcarpc.ResizedPayload
		if json.Unmarshal(frame.Payload, &r) == nil && r.Cols > 0 && r.Rows > 0 {
			c.mu.Lock()
			if c.lastCols != r.Cols || c.lastRows != r.Rows {
				c.queueResizeLocked(r.Cols, r.Rows)
			}
			c.lastCols, c.lastRows = r.Cols, r.Rows
			if c.requestedCols == r.Cols && c.requestedRows == r.Rows {
				c.requestedCols, c.requestedRows = 0, 0
			}
			if c.mobileFit || c.mobileDriverID != "" {
				c.mobileCols, c.mobileRows = r.Cols, r.Rows
			}
			notify := c.mobileStateNotifyLocked()
			shouldNotify := c.mobileFit || c.mobileDriverID != "" || c.remoteViewport || c.desktopFitMode == "remote-desktop-fit"
			c.mu.Unlock()
			if shouldNotify {
				notify()
			}
		}

	case orcarpc.OpMetadata:
		var meta struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(frame.Payload, &meta) == nil && meta.Title != "" {
			c.mu.Lock()
			onTitle := c.onTitle
			c.mu.Unlock()
			if onTitle != nil {
				onTitle(meta.Title)
			}
		}

	case orcarpc.OpInputAck:
		kind := orcarpc.DecodeInputAck(frame.Payload)
		c.handleInputAck(frame.Seq, kind)

	case orcarpc.OpPausedOutputDropped:
		// Paired Orca signals gaps instead of replaying them on resume.
		// The notice can cross the resume frame in flight.
		c.mu.Lock()
		c.pausedOutputDropped = true
		resumed := !c.paused && !c.serverPaused
		c.mu.Unlock()
		if resumed {
			c.syncPause()
		}

	case orcarpc.OpWriteUnavailable:
		c.mu.Lock()
		c.writeUnavailable = true
		c.mu.Unlock()

	case orcarpc.OpError:
		// Surface stream error as non-fatal notice inside terminal without killing *Terminal.
		if len(frame.Payload) > 0 {
			msg := "\r\n\x1b[33m[orcad stream notice] " + string(frame.Payload) + "\x1b[0m\r\n"
			c.appendOutput([]byte(msg))
		}
	}
}

// c.mu must be held. Even an empty buffer can have a chunk still in the parser.
func (c *OrcadTermConn) queueResizeLocked(cols, rows int) {
	if c.onResize != nil {
		c.pendingResizes = append(c.pendingResizes, pendingResize{offset: len(c.buf) - c.rpos, cols: cols, rows: rows})
		c.cond.Signal()
	}
}

func (c *OrcadTermConn) recordAckBytes(n int) {
	if n <= 0 || c.sender == nil {
		return
	}
	var flush int
	c.mu.Lock()
	c.unackedBytes += n
	if c.unackedBytes >= ackCoalesceThreshold {
		flush = c.unackedBytes
		c.unackedBytes = 0
	}
	c.mu.Unlock()
	if flush > 0 {
		_ = c.sender.SendAck(c.streamID.Load(), flush)
	}
}

func (c *OrcadTermConn) compactBufLocked() {
	if c.rpos == 0 {
		return
	}
	if c.rpos >= len(c.buf) {
		c.buf = c.buf[:0]
		c.rpos = 0
		return
	}
	n := copy(c.buf, c.buf[c.rpos:])
	c.buf = c.buf[:n]
	c.rpos = 0
}

// EnableOutputClock opts this connection into the manager-wide 30 Hz output coalescer
// with a 200 ms instant-echo bypass after keystrokes or reveal. Deferred output
// pokes wake so the clock only runs while some output is waiting.
func (c *OrcadTermConn) EnableOutputClock(wake chan<- struct{}) {
	c.clockWake = wake
	c.useOutputClock.Store(true)
}

// FlushPendingOutput wakes Read() if background output accumulated since the last clock tick.
func (c *OrcadTermConn) FlushPendingOutput() {
	c.mu.Lock()
	if c.pendingClockSignal && !c.closed {
		c.pendingClockSignal = false
		c.cond.Signal()
	}
	c.mu.Unlock()
}

// Delay a tab's pause from the time it leaves the screen, not when it
// attached. A quick round trip then needs neither a wire pause nor a replay.
func (c *OrcadTermConn) setVisibility(visible, windowVisible bool) {
	if c.readOnly {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.hidden = !visible || !windowVisible
	if c.hidden && windowVisible {
		if c.pauseTimer == nil && !c.serverPaused {
			var timer *time.Timer
			timer = time.AfterFunc(hiddenPauseGrace, func() {
				c.mu.Lock()
				if c.pauseTimer != timer {
					c.mu.Unlock()
					return
				}
				c.pauseTimer = nil
				c.serverPaused = true
				c.mu.Unlock()
				c.syncPause()
			})
			c.pauseTimer = timer
		}
		return
	}
	if c.pauseTimer != nil {
		c.pauseTimer.Stop()
		c.pauseTimer = nil
	}
	if !c.hidden {
		c.lastInteractionNano.Store(time.Now().UnixNano())
		if c.pendingClockSignal {
			c.pendingClockSignal = false
			c.cond.Signal()
		}
	}
	if c.serverPaused != c.hidden {
		c.serverPaused = c.hidden
		// A saturated websocket writer must not stall the UI thread.
		go c.syncPause()
	}
}

// Serialize timer, UI and backpressure changes. Read the current state
// after acquiring the writer so a stale pause cannot win over a reveal.
func (c *OrcadTermConn) syncPause() {
	c.pauseMu.Lock()
	defer c.pauseMu.Unlock()
	c.mu.Lock()
	paused, closed := c.paused || c.serverPaused, c.closed
	restore := !paused && c.pausedOutputDropped
	if restore {
		c.pausedOutputDropped = false
	}
	c.mu.Unlock()
	if sid := c.streamID.Load(); !closed && c.sender != nil && sid != 0 {
		if err := c.sender.SendSetOutputPaused(sid, paused); err == nil && restore {
			_ = c.sender.SendSnapshotRequest(sid, 0)
		}
	}
}

func (c *OrcadTermConn) appendStreamOutput(data []byte) {
	if !c.useOutputClock.Load() {
		c.appendOutput(data)
		return
	}
	lastIn := c.lastInteractionNano.Load()
	instant := (lastIn > 0 && time.Now().UnixNano()-lastIn <= int64(echoBypassWindow)) ||
		bytes.Contains(data, []byte("\x1b[?2026l"))
	c.appendOutputWithSignal(data, instant)
}

func (c *OrcadTermConn) appendOutput(data []byte) {
	c.appendOutputWithSignal(data, true)
}

func (c *OrcadTermConn) appendOutputWithSignal(data []byte, signalNow bool) {
	var shouldPause bool
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.rpos > 0 && (len(c.buf)+len(data) > cap(c.buf) || len(c.buf)+len(data) > maxConnBufferBytes) {
		c.compactBufLocked()
	}
	unreadLen := len(c.buf) - c.rpos
	if unreadLen+len(data) > maxConnBufferBytes {
		// Drop oldest unread bytes to stay strictly bounded at 4 MiB.
		overflow := (unreadLen + len(data)) - maxConnBufferBytes
		c.replayBytes = max(0, c.replayBytes-overflow)
		if overflow >= unreadLen {
			c.buf = c.buf[:0]
			c.rpos = 0
			for i := range c.pendingResizes {
				c.pendingResizes[i].offset = 0
			}
		} else {
			c.rpos += overflow
			c.compactBufLocked()
			for i := range c.pendingResizes {
				c.pendingResizes[i].offset = max(0, c.pendingResizes[i].offset-overflow)
			}
		}
		if len(data) > maxConnBufferBytes {
			data = data[len(data)-maxConnBufferBytes:]
		}
	}
	c.buf = append(c.buf, data...)
	unreadLen = len(c.buf) - c.rpos
	if !c.paused && unreadLen >= pauseHighWatermark {
		c.paused = true
		shouldPause = !c.serverPaused
	}
	// Oversized snapshots must still drain within the connection's byte cap.
	if c.replaying && unreadLen >= pauseHighWatermark {
		c.replaying = false
		c.replayBytes = unreadLen
	}
	// Hidden panes never signal their reader immediately, so every deferred
	// batch—including instant-echo output—must wake the clock while the brief
	// server-stream grace is still draining it.
	deferred := c.hidden || !signalNow
	if !c.replaying {
		if (signalNow && !c.hidden) || unreadLen >= pauseHighWatermark {
			c.pendingClockSignal = false
			c.cond.Signal()
		} else {
			c.pendingClockSignal = true
		}
	}
	c.mu.Unlock()
	if deferred {
		wakeOutputClock(c.clockWake)
	}

	if shouldPause {
		c.syncPause()
	}
}

func (c *OrcadTermConn) handleInputAck(appliedSeq uint64, kind orcarpc.InputAckKind) {
	now := time.Now().UnixNano()
	var slowest time.Duration
	c.mu.Lock()
	c.writeUnavailable = false
	keep := c.pendingInputs[:0]
	for _, p := range c.pendingInputs {
		if p.seq > appliedSeq {
			keep = append(keep, p)
		} else if rtt := time.Duration(now - p.queuedAt); rtt > slowest {
			slowest = rtt
		}
	}
	c.pendingInputs = keep
	unacked := len(c.pendingInputs)
	var toResend []pendingInput
	if kind == orcarpc.InputAckResend && len(c.pendingInputs) > 0 {
		toResend = append([]pendingInput(nil), c.pendingInputs...)
	}
	c.mu.Unlock()
	if slowest >= inputAckStall {
		c.stalls.Observe("input_ack", slowest, fmt.Sprintf("%d still unacked", unacked))
	} else {
		c.stalls.Flush(false)
	}

	if c.sender != nil {
		sid := c.streamID.Load()
		for _, p := range toResend {
			if p.sent {
				_ = c.sender.SendInput(sid, p.seq, p.data)
			}
		}
	}
}

func (c *OrcadTermConn) replayUnsentInputs() {
	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	c.mu.Lock()
	var unsent []pendingInput
	keep := c.pendingInputs[:0]
	for _, p := range c.pendingInputs {
		if !p.sent {
			unsent = append(unsent, p)
			keep = append(keep, p)
		}
		// Drop unacked already-sent inputs across a fresh SnapshotEnd (new stream/runtime).
	}
	c.pendingInputs = keep
	c.mu.Unlock()
	if c.sender != nil {
		sid := c.streamID.Load()
		for _, p := range unsent {
			if c.sender.SendInput(sid, p.seq, p.data) != nil {
				break
			}
			c.markInputSent(p.seq)
		}
	}
}

func (c *OrcadTermConn) markInputSent(seq uint64) {
	c.mu.Lock()
	for i := range c.pendingInputs {
		if c.pendingInputs[i].seq == seq {
			c.pendingInputs[i].sent = true
			break
		}
	}
	c.mu.Unlock()
}

// Read blocks until output bytes arrive or Close() is called. Never returns transient WS errors.
func (c *OrcadTermConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		for !c.closed {
			if c.replaying {
				if len(c.pendingResizes) > 0 && c.pendingResizes[0].initial {
					break
				}
			} else if len(c.buf) != c.rpos || len(c.pendingResizes) > 0 {
				break
			}
			c.cond.Wait()
		}
		if len(c.pendingResizes) > 0 && c.pendingResizes[0].offset == 0 {
			// With no output between boundaries, only the latest grid is needed.
			i := 1
			for i < len(c.pendingResizes) && c.pendingResizes[i].offset == 0 {
				i++
			}
			r := c.pendingResizes[i-1]
			c.pendingResizes = c.pendingResizes[i:]
			c.mu.Unlock()
			c.onResize(r.cols, r.rows)
			continue
		}
		unreadLen := len(c.buf) - c.rpos
		if unreadLen == 0 && c.closed {
			c.mu.Unlock()
			return 0, io.EOF
		}
		if unreadLen == 0 {
			c.mu.Unlock()
			continue
		}

		limit := unreadLen
		if len(c.pendingResizes) > 0 && c.pendingResizes[0].offset > 0 && c.pendingResizes[0].offset < limit {
			limit = c.pendingResizes[0].offset
		}
		// Never let the snapshot parser consume a live synchronized-output
		// frame queued behind it, even if both fit in the same read.
		if c.replayBytes > 0 && c.feedSnapshot != nil {
			limit = min(limit, c.replayBytes)
		}
		var replay []byte
		var rawReplay bool
		n := limit
		if c.replayBytes > 0 && limit > len(p) && c.feedSnapshot != nil {
			replay = c.buf[c.rpos : c.rpos+limit : c.rpos+limit]
			rawReplay = c.snapshotRawReplay
			c.buf = c.buf[c.rpos+limit:]
			c.rpos = 0
		} else {
			n = copy(p, c.buf[c.rpos:c.rpos+limit])
			c.rpos += n
		}
		c.replayBytes = 0
		c.outputRevision++
		if fn := c.nextOutput; fn != nil {
			c.nextOutput = nil
			fn()
		}
		if c.rpos >= len(c.buf) {
			c.buf = c.buf[:0]
			c.rpos = 0
		}
		for i := range c.pendingResizes {
			c.pendingResizes[i].offset = max(0, c.pendingResizes[i].offset-n)
		}
		var shouldResume bool
		remaining := len(c.buf) - c.rpos
		if c.paused && remaining <= pauseLowWatermark {
			c.paused = false
			shouldResume = !c.serverPaused
		}
		var flushAck int
		if remaining == 0 && c.unackedBytes > 0 {
			flushAck = c.unackedBytes
			c.unackedBytes = 0
		}
		c.mu.Unlock()

		if flushAck > 0 && c.sender != nil {
			_ = c.sender.SendAck(c.streamID.Load(), flushAck)
		}
		if shouldResume {
			c.syncPause()
		}
		if replay != nil {
			if rawReplay {
				// Exact original output may contain application-owned synchronized
				// output sequences; replay it in one write rather than rewriting them.
				c.feedSnapshot(replay)
			} else {
				feedRenderedSnapshotHeld(c.feedSnapshot, replay)
			}
			continue
		}
		return n, nil
	}
}

// Write queues user keystrokes for InputAck-tracked delivery over terminal.multiplex.
// Transient send errors are absorbed (buffered for replay on reconnect) so *Terminal stays alive.
func (c *OrcadTermConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if c.readOnly {
		return len(p), nil
	}
	now := time.Now().UnixNano()
	c.lastInteractionNano.Store(now)
	c.mu.Lock()
	claim := c.claimOnNextWrite
	c.claimOnNextWrite = false
	c.mu.Unlock()
	if claim {
		c.claimActiveDesktop()
	}
	cp := make([]byte, len(p))
	copy(cp, p)

	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, io.EOF
	}
	if c.mobileDriverID != "" {
		// Stock Orca behavior: desktop typing is paused while phone is actively driving; click "Take back" to resume.
		c.mu.Unlock()
		return len(p), nil
	}
	c.inputSeq++
	seq := c.inputSeq
	if len(c.pendingInputs) >= maxPendingInputChunks {
		c.pendingInputs = c.pendingInputs[1:]
	}
	// A higher sequence would make the host discard the buffered prefix.
	waitForReplay := c.resubscribing || (len(c.pendingInputs) > 0 && !c.pendingInputs[len(c.pendingInputs)-1].sent)
	c.pendingInputs = append(c.pendingInputs, pendingInput{seq: seq, data: cp, queuedAt: now})
	c.mu.Unlock()

	if !waitForReplay && c.sender != nil {
		// Swallow transient WS errors; unsent inputs flush after SnapshotEnd on reconnect.
		if c.sender.SendInput(c.streamID.Load(), seq, cp) == nil {
			c.markInputSent(seq)
		}
	}
	return len(p), nil
}

// Resize satisfies plugins/terminal's optional Resize(cols, rows int) error interface.
// Local desktop resizes remain passive. A paired pane must claim its measured
// grid to apply it; passive Resize only registers dimensions with Orca Electron.
func (c *OrcadTermConn) Resize(cols, rows int) error {
	if c.readOnly || cols <= 0 || rows <= 0 {
		return nil
	}
	if c.remoteViewport {
		return c.updatePairedViewport(cols, rows)
	}
	c.resizeLocalViewport(cols, rows)
	return nil
}

func (c *OrcadTermConn) resizeLocalViewport(cols, rows int) {
	c.viewportMu.Lock()
	defer c.viewportMu.Unlock()
	c.mu.Lock()
	measured := cols > 0 && rows > 0
	var measuredChanged bool
	if measured {
		measuredChanged = cols != c.desktopCols || rows != c.desktopRows
		c.desktopCols, c.desktopRows = cols, rows
	} else {
		cols, rows = c.desktopCols, c.desktopRows
	}
	if c.desktopFitMode == "remote-desktop-fit" {
		notify := c.mobileStateNotifyLocked()
		c.mu.Unlock()
		if measuredChanged {
			notify()
		}
		return
	}
	if c.closed || c.resubscribing || c.mobileFit || c.mobileDriverID != "" ||
		c.resizeTimer != nil || cols == 0 || rows == 0 || c.sender == nil {
		c.mu.Unlock()
		return
	}
	// Compare with the last successfully sent size until the server confirms it.
	// Comparing only with the confirmed size would miss a reversal in flight.
	prevCols, prevRows := c.requestedCols, c.requestedRows
	if (prevCols == cols && prevRows == rows) ||
		(prevCols == 0 && c.lastCols == cols && c.lastRows == rows) {
		c.mu.Unlock()
		return
	}
	now := time.Now()
	if wait := resizeDragThrottle - now.Sub(c.lastResizeSentAt); wait > 0 {
		var timer *time.Timer
		timer = time.AfterFunc(wait, func() {
			c.mu.Lock()
			if c.resizeTimer != timer {
				c.mu.Unlock()
				return
			}
			c.resizeTimer = nil
			c.mu.Unlock()
			c.resizeLocalViewport(0, 0)
		})
		c.resizeTimer = timer
		c.mu.Unlock()
		return
	}
	c.requestedCols, c.requestedRows = cols, rows
	c.lastResizeSentAt = now
	c.mu.Unlock()

	if err := c.sender.SendResize(c.streamID.Load(), cols, rows); err != nil {
		c.mu.Lock()
		if c.requestedCols == cols && c.requestedRows == rows {
			if c.lastCols == prevCols && c.lastRows == prevRows {
				prevCols, prevRows = 0, 0
			}
			c.requestedCols, c.requestedRows = prevCols, prevRows
		}
		c.mu.Unlock()
	}
}

// Close detaches the multiplexed stream and unblocks Read with io.EOF.
func (c *OrcadTermConn) Close() error {
	if c.closeLocal() && c.sender != nil {
		if sid := c.streamID.Load(); sid != 0 {
			_ = c.sender.Unsubscribe(sid)
		}
	}
	return nil
}

// closeLocal stops the reader and timers once, without writing to the socket.
func (c *OrcadTermConn) closeLocal() bool {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return false
	}
	c.closed = true
	if c.pauseTimer != nil {
		c.pauseTimer.Stop()
		c.pauseTimer = nil
	}
	if c.replaying {
		c.buf = nil
		c.pendingResizes = nil
	}
	if c.resizeTimer != nil {
		c.resizeTimer.Stop()
		c.resizeTimer = nil
	}
	c.cond.Broadcast()
	c.mu.Unlock()
	c.stalls.Flush(true)
	return true
}
