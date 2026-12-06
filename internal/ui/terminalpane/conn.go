package terminalpane

import (
	"encoding/json"
	"io"
	"sync"
	"sync/atomic"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	maxConnBufferBytes    = 4 * 1024 * 1024 // 4 MiB bounded ring buffer
	pauseHighWatermark    = 3 * 1024 * 1024 // pause stream above 3 MiB
	pauseLowWatermark     = 1 * 1024 * 1024 // resume stream below 1 MiB
	maxPendingInputChunks = 128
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

	mu                 sync.Mutex
	cond               *sync.Cond
	buf                []byte
	closed             bool
	paused             bool
	seenFirstSnap      bool
	onResize           func(cols, rows int)
	onTitle            func(title string)
	onMobileState      func()
	inputSeq           uint64
	pendingInputs      []pendingInput
	lastCols           int
	lastRows           int
	appliedCols        int
	appliedRows        int
	pendingResizes     []pendingResize
	desktopCols        int
	desktopRows        int
	desktopActive      bool
	desktopFitMode     string
	claimOnNextWrite   bool
	viewportReady      bool
	seenViewportFit    bool
	seenViewportDriver bool
	mobileFit          bool
	mobileCols         int
	mobileRows         int
	mobileDriverID     string
	writeUnavailable   bool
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
	claim := c.remoteViewport && !ownershipKnown && c.canResizePairedViewport() && c.desktopActive
	c.mu.Unlock()

	if notify != nil {
		notify()
	}
	if claim {
		c.claimActiveDesktop()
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
			c.buf = c.buf[:0]
			c.pendingResizes = c.pendingResizes[:0]
			if sp.Cols > 0 && sp.Rows > 0 {
				c.lastCols = sp.Cols
				c.lastRows = sp.Rows
				c.appliedCols = sp.Cols
				c.appliedRows = sp.Rows
			}
			onResize := c.onResize
			onTitle := c.onTitle
			c.mu.Unlock()

			// Resize synchronously BEFORE any SnapshotChunk bytes enter Read().
			if onResize != nil && sp.Cols > 0 && sp.Rows > 0 {
				onResize(sp.Cols, sp.Rows)
			}
			if onTitle != nil && sp.LastTitle != "" {
				onTitle(sp.LastTitle)
			}
			if isResync {
				// RIS full terminal reset + restore Ghostty's sticky OSC 133 redraw=1 flag before replaying snapshot.
				c.appendOutput([]byte("\x1bc\x1b]133;A;redraw=1\a\x1b]133;C\a"))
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
			c.claimActiveDesktop()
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
			c.appendOutput(frame.Payload)
			if c.sender != nil {
				_ = c.sender.SendAck(c.streamID.Load(), len(frame.Payload))
			}
		}

	case orcarpc.OpOutputSpan:
		if span, err := orcarpc.DecodeOutputSpan(frame.Payload); err == nil {
			if len(span.Data) > 0 {
				c.appendOutput([]byte(span.Data))
			}
			ackBytes := span.RawLength
			if ackBytes <= 0 {
				ackBytes = len(span.Data)
			}
			if ackBytes > 0 && c.sender != nil {
				_ = c.sender.SendAck(c.streamID.Load(), ackBytes)
			}
		}

	case orcarpc.OpResized:
		var r orcarpc.ResizedPayload
		if json.Unmarshal(frame.Payload, &r) == nil && r.Cols > 0 && r.Rows > 0 {
			c.mu.Lock()
			c.lastCols, c.lastRows = r.Cols, r.Rows
			if c.mobileFit || c.mobileDriverID != "" {
				c.mobileCols, c.mobileRows = r.Cols, r.Rows
			}
			alreadyApplied := len(c.pendingResizes) == 0 && c.appliedCols == r.Cols && c.appliedRows == r.Rows
			var immediateResize func(int, int)
			if !alreadyApplied && c.onResize != nil {
				if len(c.buf) == 0 {
					c.appliedCols, c.appliedRows = r.Cols, r.Rows
					immediateResize = c.onResize
				} else {
					c.pendingResizes = append(c.pendingResizes, pendingResize{
						offset: len(c.buf),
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

func (c *OrcadTermConn) appendOutput(data []byte) {
	var shouldPause bool
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if len(c.buf)+len(data) > maxConnBufferBytes {
		// Drop oldest bytes to stay strictly bounded at 4 MiB.
		overflow := (len(c.buf) + len(data)) - maxConnBufferBytes
		if overflow >= len(c.buf) {
			c.buf = c.buf[:0]
			for i := range c.pendingResizes {
				c.pendingResizes[i].offset = 0
			}
		} else {
			c.buf = append(c.buf[:0], c.buf[overflow:]...)
			for i := range c.pendingResizes {
				c.pendingResizes[i].offset = max(0, c.pendingResizes[i].offset-overflow)
			}
		}
		if len(data) > maxConnBufferBytes {
			data = data[len(data)-maxConnBufferBytes:]
		}
	}
	c.buf = append(c.buf, data...)
	if !c.paused && len(c.buf) >= pauseHighWatermark {
		c.paused = true
		shouldPause = true
	}
	c.cond.Signal()
	c.mu.Unlock()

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
		for len(c.buf) == 0 && len(c.pendingResizes) == 0 && !c.closed {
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
		if len(c.buf) == 0 && c.closed {
			c.mu.Unlock()
			return 0, io.EOF
		}
		if len(c.buf) == 0 {
			c.mu.Unlock()
			continue
		}

		limit := len(c.buf)
		if len(c.pendingResizes) > 0 && c.pendingResizes[0].offset > 0 && c.pendingResizes[0].offset < limit {
			limit = c.pendingResizes[0].offset
		}
		n := copy(p, c.buf[:limit])
		if n == len(c.buf) {
			c.buf = c.buf[:0]
		} else {
			c.buf = append(c.buf[:0], c.buf[n:]...)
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
		if c.paused && len(c.buf) <= pauseLowWatermark {
			c.paused = false
			shouldResume = true
		}
		c.mu.Unlock()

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
		return c.resizePairedViewport(cols, rows)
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
	if c.lastCols == cols && c.lastRows == rows {
		c.mu.Unlock()
		return nil
	}
	c.lastCols, c.lastRows = cols, rows
	if c.seenFirstSnap && c.onResize != nil {
		// Apply the resize in the reader after all earlier output has been fed
		// to the terminal, but before any redraw caused by this request.
		c.pendingResizes = append(c.pendingResizes, pendingResize{
			offset: len(c.buf),
			cols:   cols,
			rows:   rows,
		})
		c.cond.Signal()
	}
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
	c.cond.Broadcast()
	c.mu.Unlock()

	if c.sender != nil {
		if sid := c.streamID.Load(); sid != 0 {
			_ = c.sender.Unsubscribe(sid)
		}
	}
	return nil
}
