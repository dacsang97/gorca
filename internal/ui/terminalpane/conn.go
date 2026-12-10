package terminalpane

import (
	"bytes"
	"encoding/json"
	"io"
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
	compactBufThreshold   = 32 * 1024 // compact c.buf when rpos >= 32 KiB
	ackCoalesceThreshold  = 32 * 1024 // flush OpAck at 1/8th of 256 KiB window or buffer drain
	echoBypassWindow      = 200 * time.Millisecond
	resizeDragThrottle    = 65 * time.Millisecond
)

// MultiplexSender abstracts the subset of orcarpc.TerminalMultiplexer needed by OrcadTermConn.
type MultiplexSender interface {
	SendInput(streamID uint32, seq uint64, data []byte) error
	SendResize(streamID uint32, cols, rows int) error
	SendClaimViewport(streamID uint32, cols, rows int) error
	SendAck(streamID uint32, bytes int) error
	SendSetOutputPaused(streamID uint32, paused bool) error
	Unsubscribe(streamID uint32) error
}

type pendingInput struct {
	seq  uint64
	data []byte
	sent bool
}

type pendingResize struct {
	offset int
	cols   int
	rows   int
}

// OrcadTermConn bridges Orca's `terminal.multiplex` binary stream to MyGo's
// `plugins/terminal` `Options.Conn` (`io.ReadWriteCloser` + `Resize(cols, rows int) error`).
//
// Critical reliability invariants:
//   - Reconnect-transparent: transient WS errors NEVER propagate out of Read or Write
//     (because plugins/terminal permanently ends the *Terminal on any I/O error).
//     io.EOF is returned ONLY on Close() (pane closed or PTY exited).
//   - Handles BOTH OpOutput (1) and JSON-wrapped OpOutputSpan (15) with Ack tracking.
//   - On OpSnapshotStart (2): synchronously resets (on resync) and calls onResize(cols, rows)
//     BEFORE delivering any OpSnapshotChunk bytes so initial/resync frames never render at 80x24.
//   - Bounded 4 MiB output buffer with negotiated SetOutputPaused (opcode 16) backpressure.
type OrcadTermConn struct {
	sender         MultiplexSender
	streamID       atomic.Uint32
	remoteViewport bool // set before the connection is published
	viewportMu     sync.Mutex

	mu                   sync.Mutex
	cond                 *sync.Cond
	buf                  []byte
	rpos                 int
	unackedBytes         int
	closed               bool
	paused               bool
	serverPaused         bool
	useOutputClock       atomic.Bool
	clockWake            chan<- struct{} // set with useOutputClock, before the connection is published
	lastDesktopInputNano atomic.Int64
	pendingClockSignal   bool
	lastResizeSentAt     time.Time
	resizeTimer          *time.Timer
	pendingDragCols      int
	pendingDragRows      int
	seenFirstSnap        bool
	onResize             func(cols, rows int)
	onTitle              func(title string)
	onMobileState        func()
	inputSeq             uint64
	pendingInputs        []pendingInput
	lastCols             int
	lastRows             int
	appliedCols          int
	appliedRows          int
	pendingResizes       []pendingResize
	desktopCols          int
	desktopRows          int
	requestedCols        int
	requestedRows        int
	desktopActive        bool
	desktopWindowActive  bool
	desktopFitMode       string
	claimOnNextWrite     bool
	viewportReady        bool
	seenViewportFit      bool
	seenViewportDriver   bool
	mobileFit            bool
	mobileCols           int
	mobileRows           int
	mobileDriverID       string
	writeUnavailable     bool
}

func NewOrcadTermConn(sender MultiplexSender, streamID uint32, onResize func(cols, rows int), onTitle func(string)) *OrcadTermConn {
	c := &OrcadTermConn{
		sender:   sender,
		onResize: onResize,
		onTitle:  onTitle,
	}
	c.streamID.Store(streamID)
	c.cond = sync.NewCond(&c.mu)
	return c
}

func (c *OrcadTermConn) SetStreamID(id uint32) {
	c.streamID.Store(id)
}

func (c *OrcadTermConn) StreamID() uint32 {
	return c.streamID.Load()
}

func (c *OrcadTermConn) SetOnMobileStateChanged(fn func()) {
	c.mu.Lock()
	c.onMobileState = fn
	c.mu.Unlock()
}

// MobileOverlayState reflects the live mobile-fit hold and active mobile driver status for this PTY.
type MobileOverlayState struct {
	MobileFit        bool
	RemoteDesktopFit bool
	MobileDriving    bool
	DriverClientID   string
	MobileCols       int
	MobileRows       int
	DesktopCols      int
	DesktopRows      int
}

func (c *OrcadTermConn) MobileState() MobileOverlayState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return MobileOverlayState{
		MobileFit:        c.mobileFit,
		RemoteDesktopFit: c.desktopFitMode == "remote-desktop-fit",
		MobileDriving:    c.mobileDriverID != "",
		DriverClientID:   c.mobileDriverID,
		MobileCols:       c.mobileCols,
		MobileRows:       c.mobileRows,
		DesktopCols:      c.desktopCols,
		DesktopRows:      c.desktopRows,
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
	ownershipKnown := c.seenViewportFit && c.seenViewportDriver
	switch ev.Type {
	case orcarpc.MultiplexResubscribing:
		c.viewportReady, c.seenViewportFit, c.seenViewportDriver = false, false, false
		c.requestedCols, c.requestedRows = 0, 0
	case "fit-override-changed":
		c.seenViewportFit = true
		if c.remoteViewport && ev.Mode != c.desktopFitMode {
			c.desktopFitMode = ev.Mode
			changed = true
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
		notify = c.onMobileState
	}
	syncViewport := c.remoteViewport && !ownershipKnown && c.canResizePairedViewport() && c.desktopWindowActive
	c.mu.Unlock()

	if notify != nil {
		notify()
	}
	if syncViewport {
		c.syncPairedViewport()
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
		if json.Unmarshal(frame.Payload, &sp) == nil {
			c.mu.Lock()
			isResync := c.seenFirstSnap
			c.seenFirstSnap = true
			c.viewportReady = false
			if sp.DisplayMode == "phone" {
				c.mobileFit = true
			}
			c.rpos = 0
			c.buf = c.buf[:0]
			c.pendingResizes = c.pendingResizes[:0]
			wasClientPaused := c.paused
			c.paused = false
			resumeServer := wasClientPaused && !c.serverPaused && c.sender != nil
			sid := c.streamID.Load()
			sender := c.sender
			if sp.Cols > 0 && sp.Rows > 0 {
				c.lastCols = sp.Cols
				c.lastRows = sp.Rows
				if c.requestedCols == sp.Cols && c.requestedRows == sp.Rows {
					c.requestedCols, c.requestedRows = 0, 0
				}
				c.appliedCols = sp.Cols
				c.appliedRows = sp.Rows
			}
			onResize := c.onResize
			onTitle := c.onTitle
			c.mu.Unlock()

			if resumeServer && sid != 0 {
				_ = sender.SendSetOutputPaused(sid, false)
			}
			// Resize synchronously BEFORE any SnapshotChunk bytes enter Read().
			if onResize != nil && sp.Cols > 0 && sp.Rows > 0 {
				onResize(sp.Cols, sp.Rows)
			}
			if onTitle != nil && sp.LastTitle != "" {
				onTitle(sp.LastTitle)
			}
			if isResync {
				// Cancel half-open APC/OSC/DCS + release stuck DEC ?2026 hold + RIS full reset + clear scrollback before replaying snapshot.
				c.appendOutput([]byte("\x18\x1b\\\x1b[?2026l\x1bc\x1b[3J\x1b]133;A;redraw=1\a\x1b]133;C\a"))
			}
		}

	case orcarpc.OpSnapshotChunk:
		if len(frame.Payload) > 0 {
			c.appendOutput(frame.Payload)
		}

	case orcarpc.OpSnapshotEnd:
		if c.remoteViewport {
			c.mu.Lock()
			c.viewportReady = true
			c.mu.Unlock()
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
		// If the desktop view already measured a different viewport while the initial snapshot was streaming,
		// apply that desktop resize cleanly now that the initial snapshot has finished replaying.
		c.mu.Lock()
		needPostSnapResize := !c.mobileFit && c.mobileDriverID == "" &&
			c.desktopCols > 0 && c.desktopRows > 0 &&
			(c.desktopCols != c.lastCols || c.desktopRows != c.lastRows)
		dCols, dRows := c.desktopCols, c.desktopRows
		c.mu.Unlock()
		if needPostSnapResize {
			_ = c.Resize(dCols, dRows)
		}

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
			c.lastCols, c.lastRows = r.Cols, r.Rows
			if c.requestedCols == r.Cols && c.requestedRows == r.Rows {
				c.requestedCols, c.requestedRows = 0, 0
			}
			if c.mobileFit || c.mobileDriverID != "" {
				c.mobileCols, c.mobileRows = r.Cols, r.Rows
			}
			alreadyApplied := len(c.pendingResizes) == 0 && c.appliedCols == r.Cols && c.appliedRows == r.Rows
			var immediateResize func(int, int)
			if !alreadyApplied && c.onResize != nil {
				unreadLen := len(c.buf) - c.rpos
				if unreadLen == 0 {
					c.appliedCols, c.appliedRows = r.Cols, r.Rows
					immediateResize = c.onResize
				} else {
					c.pendingResizes = append(c.pendingResizes, pendingResize{
						offset: unreadLen,
						cols:   r.Cols,
						rows:   r.Rows,
					})
					c.cond.Signal()
				}
			}
			notify := c.onMobileState
			isMob := c.mobileFit || c.mobileDriverID != ""
			c.mu.Unlock()
			if immediateResize != nil {
				immediateResize(r.Cols, r.Rows)
			}
			if isMob && notify != nil {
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
// with a 200 ms 120 Hz instant-echo bypass after desktop keystrokes. Deferred output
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

// SetServerPaused pauses or resumes server-side streaming for hidden tabs or minimized windows.
func (c *OrcadTermConn) SetServerPaused(paused bool) {
	c.mu.Lock()
	if c.closed || c.serverPaused == paused {
		c.mu.Unlock()
		return
	}
	c.serverPaused = paused
	effPaused := c.paused || c.serverPaused
	sid := c.streamID.Load()
	sender := c.sender
	c.mu.Unlock()
	if sender != nil && sid != 0 {
		_ = sender.SendSetOutputPaused(sid, effPaused)
	}
}

func (c *OrcadTermConn) appendStreamOutput(data []byte) {
	if !c.useOutputClock.Load() {
		c.appendOutput(data)
		return
	}
	lastIn := c.lastDesktopInputNano.Load()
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
	if c.rpos >= compactBufThreshold || (c.rpos > 0 && len(c.buf)+len(data) > maxConnBufferBytes) {
		c.compactBufLocked()
	}
	unreadLen := len(c.buf) - c.rpos
	if unreadLen+len(data) > maxConnBufferBytes {
		// Drop oldest unread bytes to stay strictly bounded at 4 MiB.
		overflow := (unreadLen + len(data)) - maxConnBufferBytes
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
	if signalNow {
		c.pendingClockSignal = false
		c.cond.Signal()
	} else {
		c.pendingClockSignal = true
	}
	c.mu.Unlock()
	if !signalNow {
		wakeOutputClock(c.clockWake)
	}

	if shouldPause && c.sender != nil {
		_ = c.sender.SendSetOutputPaused(c.streamID.Load(), true)
	}
}

func (c *OrcadTermConn) handleInputAck(appliedSeq uint64, kind orcarpc.InputAckKind) {
	c.mu.Lock()
	c.writeUnavailable = false
	keep := c.pendingInputs[:0]
	for _, p := range c.pendingInputs {
		if p.seq > appliedSeq {
			keep = append(keep, p)
		}
	}
	c.pendingInputs = keep
	var toResend []pendingInput
	if kind == orcarpc.InputAckResend && len(c.pendingInputs) > 0 {
		toResend = append([]pendingInput(nil), c.pendingInputs...)
	}
	c.mu.Unlock()

	if c.sender != nil {
		sid := c.streamID.Load()
		for _, p := range toResend {
			_ = c.sender.SendInput(sid, p.seq, p.data)
		}
	}
}

func (c *OrcadTermConn) replayUnsentInputs() {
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
			if c.sender.SendInput(sid, p.seq, p.data) == nil {
				c.markInputSent(p.seq)
			}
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
		for len(c.buf)-c.rpos == 0 && len(c.pendingResizes) == 0 && !c.closed {
			c.cond.Wait()
		}
		// Fire any stream-ordered resizes positioned at byte offset 0 BEFORE delivering subsequent output bytes.
		var due []pendingResize
		for len(c.pendingResizes) > 0 && c.pendingResizes[0].offset <= 0 {
			r := c.pendingResizes[0]
			c.pendingResizes = c.pendingResizes[1:]
			c.appliedCols, c.appliedRows = r.cols, r.rows
			due = append(due, r)
		}
		onResize := c.onResize
		if len(due) > 0 && onResize != nil {
			c.mu.Unlock()
			last := due[len(due)-1]
			onResize(last.cols, last.rows)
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
		n := copy(p, c.buf[c.rpos:c.rpos+limit])
		c.rpos += n
		if c.rpos >= len(c.buf) {
			c.buf = c.buf[:0]
			c.rpos = 0
		} else if c.rpos >= compactBufThreshold {
			c.compactBufLocked()
		}
		for i := range c.pendingResizes {
			c.pendingResizes[i].offset = max(0, c.pendingResizes[i].offset-n)
		}
		var readyAfter []pendingResize
		for len(c.pendingResizes) > 0 && c.pendingResizes[0].offset <= 0 {
			r := c.pendingResizes[0]
			c.pendingResizes = c.pendingResizes[1:]
			c.appliedCols, c.appliedRows = r.cols, r.rows
			readyAfter = append(readyAfter, r)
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
		if shouldResume && c.sender != nil {
			_ = c.sender.SendSetOutputPaused(c.streamID.Load(), false)
		}
		if len(readyAfter) > 0 && onResize != nil {
			// Apply resize boundary right after returning this pre-resize slice?
			// Wait: caller processes returned p[:n] AFTER Read returns, so push readyAfter back at offset 0
			// to fire at the start of the NEXT Read() call after caller has fed p[:n] into libghostty-vt!
			c.mu.Lock()
			c.pendingResizes = append(readyAfter, c.pendingResizes...)
			c.cond.Signal()
			c.mu.Unlock()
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
	c.lastDesktopInputNano.Store(time.Now().UnixNano())
	if c.remoteViewport {
		c.mu.Lock()
		claim := c.claimOnNextWrite
		c.claimOnNextWrite = false
		c.mu.Unlock()
		if claim {
			c.claimActiveDesktop()
		}
	}
	cp := make([]byte, len(p))
	copy(cp, p)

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
	c.pendingInputs = append(c.pendingInputs, pendingInput{seq: seq, data: cp})
	c.mu.Unlock()

	if c.sender != nil {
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
	if cols <= 0 || rows <= 0 {
		return nil
	}
	if c.remoteViewport {
		return c.updatePairedViewport(cols, rows)
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.desktopCols, c.desktopRows = cols, rows
	if c.mobileFit || c.mobileDriverID != "" {
		c.mu.Unlock()
		return nil
	}
	// Suppress spurious SIGWINCH when only font pixel metrics (cellW/cellH) changed without changing grid cols×rows.
	// Do not resize the local emulator here: output already written for the old grid can still be in flight.
	// ResizeByConn applies the grid only when orcad's FIFO OpResized boundary arrives.
	inFlight := c.requestedCols > 0 && c.requestedRows > 0
	if (inFlight && c.requestedCols == cols && c.requestedRows == rows) || (!inFlight && c.lastCols == cols && c.lastRows == rows) {
		c.mu.Unlock()
		return nil
	}
	c.requestedCols, c.requestedRows = cols, rows
	now := time.Now()
	if c.resizeTimer != nil {
		c.resizeTimer.Stop()
		c.resizeTimer = nil
	}
	if !c.lastResizeSentAt.IsZero() && now.Sub(c.lastResizeSentAt) < resizeDragThrottle {
		c.pendingDragCols, c.pendingDragRows = cols, rows
		c.resizeTimer = time.AfterFunc(resizeDragThrottle, func() {
			c.mu.Lock()
			c.resizeTimer = nil
			if c.closed {
				c.mu.Unlock()
				return
			}
			dCols, dRows := c.pendingDragCols, c.pendingDragRows
			c.lastResizeSentAt = time.Now()
			sender := c.sender
			sid := c.streamID.Load()
			c.mu.Unlock()
			if sender != nil && dCols > 0 && dRows > 0 {
				_ = sender.SendResize(sid, dCols, dRows)
			}
		})
		c.mu.Unlock()
		return nil
	}
	c.lastResizeSentAt = now
	c.mu.Unlock()

	if c.sender != nil {
		sid := c.streamID.Load()
		_ = c.sender.SendResize(sid, cols, rows)
	}
	return nil
}

// Close detaches the multiplexed stream and unblocks Read with io.EOF.
func (c *OrcadTermConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	if c.resizeTimer != nil {
		c.resizeTimer.Stop()
		c.resizeTimer = nil
	}
	c.cond.Broadcast()
	c.mu.Unlock()

	if c.sender != nil {
		if sid := c.streamID.Load(); sid != 0 {
			_ = c.sender.Unsubscribe(sid)
		}
	}
	return nil
}
