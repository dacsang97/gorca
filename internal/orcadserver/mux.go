package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/pierrec/lz4/v4"
)

const (
	defaultSnapshotScrollbackRows   = 2000
	maxSnapshotScrollbackRows       = 50000
	mobileDefaultSnapshotByteBudget = 512 * 1024
	snapshotChunkSize               = 64 * 1024
	maxCoalescedOutputBytes         = 32 * 1024
	maxPausedOutputCatchupBytes     = 1024 * 1024
	pausedCatchupBlockBytes         = 64 * 1024
	initialOutputCreditBytes        = 256 * 1024
	maxOutputCreditBytes            = 4 * 1024 * 1024
	maxHeldOutputFrames             = 512 // a viewer's pending queue
)

type terminalStream struct {
	desktopState        desktopStateDelivery
	id                  uint32
	subReqID            string
	conn                *paired.Connection
	streamToken         string
	handle              string
	isMobile            bool
	leaseOnly           bool
	snapshotByteBudget  int
	mobileClientID      string
	lastCols            int
	lastRows            int
	initialSnapshotSent bool
	pending             chan ptyhost.StreamFrame
	resync              atomic.Bool
	resyncWake          chan struct{}
	creditWake          chan struct{}
	cancel              context.CancelFunc
	mu                  sync.Mutex // serializes snapshots with output and display callbacks
	seq                 uint64
	paused              bool
	catchup             pausedOutput
	creditBytes         int
}

// A hidden desktop pane can catch up in one normal output frame if its
// snapshot boundary and geometry still match. Only the publisher sends it.
// Bytes are compressed in independent 64 KiB blocks: terminal output is
// highly repetitive, so retaining a larger exact replay window costs far
// less memory than keeping the raw PTY stream. Mobile and standalone
// subscribers intentionally never use this path.
type pausedOutput struct {
	base, seq  uint64
	cols, rows int
	rawBytes   int
	blocks     [][]byte
	blockRaw   []int
	compressed []bool
	tail       []byte
}

func compressPausedCatchupBlock(raw []byte) ([]byte, bool) {
	bound := lz4.CompressBlockBound(len(raw))
	dst := make([]byte, bound)
	compressor := vtCatchupCompressorPool.Get().(*lz4.Compressor)
	n, err := compressor.CompressBlock(raw, dst)
	vtCatchupCompressorPool.Put(compressor)
	if err == nil && n > 0 && n < len(raw) {
		return append([]byte(nil), dst[:n]...), true
	}
	return append([]byte(nil), raw...), false
}

var vtCatchupCompressorPool = sync.Pool{New: func() any { return new(lz4.Compressor) }}

func (d *pausedOutput) append(data []byte) {
	for len(data) > 0 {
		n := min(len(data), pausedCatchupBlockBytes-len(d.tail))
		d.tail = append(d.tail, data[:n]...)
		data = data[n:]
		d.rawBytes += n
		if len(d.tail) == pausedCatchupBlockBytes {
			packed, compressed := compressPausedCatchupBlock(d.tail)
			d.blocks = append(d.blocks, packed)
			d.blockRaw = append(d.blockRaw, len(d.tail))
			d.compressed = append(d.compressed, compressed)
			d.tail = d.tail[:0]
		}
	}
}

func (d *pausedOutput) decode() ([]byte, bool) {
	out := make([]byte, 0, d.rawBytes)
	for i, packed := range d.blocks {
		rawLen := d.blockRaw[i]
		if !d.compressed[i] {
			if len(packed) != rawLen {
				return nil, false
			}
			out = append(out, packed...)
			continue
		}
		end := len(out) + rawLen
		if end > cap(out) {
			return nil, false
		}
		out = out[:end]
		n, err := lz4.UncompressBlock(packed, out[len(out)-rawLen:end])
		if err != nil || n != rawLen {
			return nil, false
		}
	}
	out = append(out, d.tail...)
	if len(out) != d.rawBytes {
		return nil, false
	}
	return out, true
}

func (s *terminalStream) holdOutputLocked(first, last uint64, data []byte) {
	if s.resync.Load() {
		return
	}
	if s.isMobile || s.subReqID != "" || first == 0 {
		s.resync.Store(true)
		return
	}
	d := &s.catchup
	prev := max(s.seq, d.seq)
	if last <= prev {
		return // already covered by the snapshot or buffered output
	}
	if first != prev+1 || d.rawBytes+len(data) > maxPausedOutputCatchupBytes {
		s.resync.Store(true)
		return
	}
	if d.seq == 0 {
		d.base, d.cols, d.rows = s.seq, s.lastCols, s.lastRows
	}
	// Frame data can be shared across viewers. append copies it into blocks or
	// the short tail, so later reuse of the PTY frame backing cannot mutate
	// the retained replay.
	d.append(data)
	d.seq = last
}

type multiplex struct {
	server           *runtimeServer
	nextSubStreamID  atomic.Uint32
	mu               sync.Mutex
	streams          map[*paired.Connection]map[uint32]*terminalStream
	muxReqIDs        map[*paired.Connection]string
	unaryQueues      map[*paired.Connection]*pairedUnaryQueue
	appliedSeq       map[string]uint64
	metaDebounceMu   sync.Mutex
	metaDebouncers   map[string]*time.Timer
	mobileFitMu      sync.Mutex
	mobileFits       map[string]*mobileFitEntry
	desktopOwners    map[string]desktopViewportOwner
	autoRestoreFitMS *int64
	held             map[string]*heldOutput // guarded by mu
}

// heldOutput is a PTY's output routed while one of its resizes is in flight.
type heldOutput struct {
	holds    int
	frames   []ptyhost.StreamFrame
	overflow bool
}

// holdOutput queues handle's PTY output until release. A viewer switches grids
// at the OpResized boundary in its stream, but the program redraws as soon as
// the host applies the new size, before the host replies. Hold from before
// the resize until its boundary is queued. Bytes read before the resize but
// routed during it follow the boundary too: viewers parse them on the new
// grid, as a local emulator does when it resizes first.
func (m *multiplex) holdOutput(handle string) (release func()) {
	if m == nil {
		return func() {}
	}
	m.mu.Lock()
	h := m.held[handle]
	if h == nil {
		h = &heldOutput{}
		if m.held == nil {
			m.held = make(map[string]*heldOutput)
		}
		m.held[handle] = h
	}
	h.holds++
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if h.holds--; h.holds > 0 {
			return
		}
		delete(m.held, handle)
		for _, frame := range h.frames {
			m.deliverFrameLocked(frame)
		}
		if h.overflow {
			for _, streams := range m.streams {
				for _, s := range streams {
					if s.handle == handle && !s.leaseOnly {
						s.requestResync()
					}
				}
			}
		}
	}
}

// requestResync replaces the stream's lost output with a snapshot.
func (s *terminalStream) requestResync() {
	s.resync.Store(true)
	select {
	case s.resyncWake <- struct{}{}:
	default:
	}
}

func (m *multiplex) ensureConnectionStreamMap(c *paired.Connection) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.streams[c] != nil {
		return
	}
	m.streams[c] = make(map[uint32]*terminalStream)
	context.AfterFunc(c.Context(), func() {
		var orphanHandles []string
		var closedMobileHandles []string
		var closedDesktop []struct {
			handle   string
			streamID uint32
		}
		var tokensToRelease []string
		m.mu.Lock()
		closed := m.streams[c]
		delete(m.streams, c)
		delete(m.muxReqIDs, c)
		for _, s := range closed {
			s.cancel()
			if s.streamToken != "" {
				tokensToRelease = append(tokensToRelease, s.streamToken)
			}
			if s.isMobile {
				closedMobileHandles = append(closedMobileHandles, s.handle)
			} else if s.subReqID == "" {
				closedDesktop = append(closedDesktop, struct {
					handle   string
					streamID uint32
				}{handle: s.handle, streamID: s.id})
			}
			if !m.hasActiveSubscribersLocked(s.handle) {
				orphanHandles = append(orphanHandles, s.handle)
			}
		}
		for k := range m.appliedSeq {
			if len(k) > 0 && hasConnPrefix(k, c) {
				delete(m.appliedSeq, k)
			}
		}
		m.mu.Unlock()
		for _, mh := range closedMobileHandles {
			m.onMobileStreamClosed(mh)
		}
		if len(closedDesktop) > 0 {
			relCtx, relCancel := context.WithTimeout(context.Background(), time.Second)
			for _, d := range closedDesktop {
				m.releaseDesktopOwner(relCtx, d.handle, c, d.streamID)
			}
			relCancel()
		}
		if m.server.streamTokens != nil {
			for _, tok := range tokensToRelease {
				m.server.streamTokens.releaseLive(tok)
			}
		}
		if m.server.terminal != nil {
			for _, h := range orphanHandles {
				detachCtx, stop := context.WithTimeout(context.Background(), time.Second)
				_ = m.server.terminal.host.Detach(detachCtx, h)
				stop()
			}
		}
	})
}

// dispatch runs on the connection's read loop: no later frame from this client, including
// terminal input, is read until it returns. Slow frames are reported as dispatch stalls.
func (m *multiplex) dispatch(ctx context.Context, c *paired.Connection, msg paired.Message) error {
	started := time.Now()
	err := m.dispatchFrame(ctx, c, msg)
	if d := time.Since(started); paired.StallDispatch.Stalled(d) {
		c.ObserveStall(paired.StallDispatch, d, m.pairedFrameLabel(c, msg))
	}
	return err
}

// pairedFrameLabel names a frame by RPC method or terminal opcode and handle, never by payload.
func (m *multiplex) pairedFrameLabel(c *paired.Connection, msg paired.Message) string {
	if msg.Kind == paired.MessageText {
		var req struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(msg.Payload, &req) == nil && req.Method != "" {
			return req.Method
		}
		return "text"
	}
	if len(msg.Payload) > 0 {
		switch msg.Payload[0] {
		case orcarpc.PortForwardMagicByte:
			return "port-forward"
		case orcarpc.BrowserScreencastMagicByte:
			return "browser-screencast"
		}
	}
	frame, err := orcarpc.DecodeTerminalStreamFrame(msg.Payload)
	if err != nil {
		return "binary"
	}
	var op string
	switch frame.Opcode {
	case orcarpc.OpInput:
		op = "input"
	case orcarpc.OpResize:
		op = "resize"
	case orcarpc.OpClaimViewport:
		op = "claim-viewport"
	case orcarpc.OpSubscribe:
		return "terminal subscribe"
	case orcarpc.OpUnsubscribe:
		op = "unsubscribe"
	case orcarpc.OpSnapshotRequest:
		op = "snapshot-request"
	case orcarpc.OpAck:
		op = "ack"
	case orcarpc.OpSetOutputPaused:
		op = "set-output-paused"
	default:
		op = "op-" + strconv.Itoa(int(frame.Opcode))
	}
	m.mu.Lock()
	s := m.streams[c][frame.StreamID]
	m.mu.Unlock()
	if s == nil {
		return "terminal " + op
	}
	return "terminal " + op + " " + s.handle
}

func (m *multiplex) dispatchFrame(ctx context.Context, c *paired.Connection, msg paired.Message) error {
	if msg.Kind == paired.MessageText {
		var req localrpc.Request
		valid := json.Unmarshal(msg.Payload, &req) == nil && req.ID != "" && req.Method != ""
		if valid {
			principal := c.Principal()
			if rpcErr := m.server.validatePairedEnvelope(&principal, req); rpcErr != nil {
				b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcErr, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
				return c.SendText(ctx, b)
			}
			orderedSend := req.Method == "terminal.send" && principal.Scope == "mobile"
			if handled, forward, err := m.server.ensureMobileRelay().prepareForwardPairedFrame(ctx, c, req, msg.Payload); handled {
				if forward == nil {
					return err
				}
				if orderedSend {
					return m.enqueueMobileTerminalSend(ctx, c, req.ID, forward)
				}
				go forward()
				return nil
			}
			if orderedSend {
				return m.enqueueMobileTerminalSend(ctx, c, req.ID, func() {
					m.server.replyPaired(c, msg.Payload)
				})
			}
			if req.Method == "files.watch" || req.Method == "files.unwatch" {
				return m.connUnaryQueue(c).run(ctx, c, func() {
					_ = m.server.dispatchWatch(ctx, c, req)
				})
			}
			if handled, err := m.handleStreamingControlRPC(ctx, c, req); handled {
				return err
			}
			if req.Method == "terminal.multiplex" && m.server.terminal != nil {
				m.ensureConnectionStreamMap(c)
				m.registerMultiplexReqID(c, req.ID)
				b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Streaming: true, Result: json.RawMessage(`{"type":"ready"}`), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
				return c.SendText(ctx, b)
			}
		}
		return m.connUnaryQueue(c).run(ctx, c, func() { m.server.replyPaired(c, msg.Payload) })
	}

	if len(msg.Payload) > 0 && msg.Payload[0] == orcarpc.PortForwardMagicByte {
		return m.server.portForwards.handleBinary(ctx, c, msg.Payload)
	}
	if len(msg.Payload) > 0 && msg.Payload[0] == orcarpc.BrowserScreencastMagicByte {
		return nil
	}

	frame, err := orcarpc.DecodeTerminalStreamFrame(msg.Payload)
	if err != nil {
		return err
	}
	id := frame.StreamID
	var subscribe *orcarpc.MultiplexSubscribePayload
	if frame.Opcode == orcarpc.OpSubscribe {
		var p orcarpc.MultiplexSubscribePayload
		if id != 0 || json.Unmarshal(frame.Payload, &p) != nil || p.StreamID == 0 || p.Terminal == "" {
			return errors.New("invalid terminal subscribe frame")
		}
		subscribe, id = &p, p.StreamID
	}
	m.mu.Lock()
	streams := m.streams[c]
	s := streams[id]
	q := m.unaryQueues[c]
	var before chan struct{}
	if q != nil {
		before = q.attaching[id]
	}
	m.mu.Unlock()
	if streams == nil {
		return errors.New("terminal multiplex not opened")
	}
	if subscribe == nil && before == nil {
		return m.dispatchTerminal(ctx, c, s, frame)
	}

	// Inventory, passive attach and snapshot can all wait on the PTY control
	// lane. Only this stream's early input, resize or unsubscribe must wait
	// behind them. Bound that backlog with the connection's normal RPC limit.
	if q == nil {
		q = m.connUnaryQueue(c)
	}
	done := make(chan struct{})
	m.mu.Lock()
	if q.attaching == nil {
		q.attaching = make(map[uint32]chan struct{})
	}
	q.attaching[id] = done
	m.mu.Unlock()
	return q.run(ctx, c, func() {
		defer func() {
			m.mu.Lock()
			if q.attaching[id] == done {
				delete(q.attaching, id)
			}
			close(done)
			m.mu.Unlock()
		}()
		if before != nil {
			<-before
		}
		if ctx.Err() != nil {
			return
		}
		if subscribe != nil {
			_ = m.subscribe(ctx, c, *subscribe)
			return
		}
		m.mu.Lock()
		current := m.streams[c][id]
		m.mu.Unlock()
		_ = m.dispatchTerminal(ctx, c, current, frame)
	})
}

func (m *multiplex) dispatchTerminal(ctx context.Context, c *paired.Connection, s *terminalStream, frame orcarpc.TerminalStreamFrame) error {
	if s == nil {
		return nil
	}
	switch frame.Opcode {
	case orcarpc.OpUnsubscribe:
		shouldDetach := false
		wasMobile := s.isMobile
		m.mu.Lock()
		delete(m.streams[c], s.id)
		shouldDetach = !m.hasActiveSubscribersLocked(s.handle)
		m.mu.Unlock()
		s.cancel()
		if m.server.streamTokens != nil {
			m.server.streamTokens.releaseLive(s.streamToken)
		}
		if wasMobile {
			m.onMobileStreamClosed(s.handle)
		} else if s.subReqID == "" {
			m.releaseDesktopOwner(ctx, s.handle, c, s.id)
		}
		if shouldDetach {
			_ = m.server.terminal.host.Detach(ctx, s.handle)
		}
	case orcarpc.OpInput:
		// A retry of acknowledged input must not consume a newer OSC 11 probe.
		var key string
		var prev uint64
		if frame.Seq > 0 {
			key = connStreamKey(c, s.id, s.handle)
			m.mu.Lock()
			prev = m.appliedSeq[key]
			if frame.Seq <= prev {
				m.mu.Unlock()
				return sendTerm(ctx, c, orcarpc.OpInputAck, s.id, prev, nil)
			}
			m.mu.Unlock()
		}
		terminal := m.server.terminal
		backgroundReply := osc11Reply.Match(frame.Payload)
		if !backgroundReply || terminal.backgroundReplies.take(s.handle) {
			input := string(frame.Payload)
			if !backgroundReply && !m.server.inputGate.observe(s.handle, input) {
				return sendTerm(ctx, c, orcarpc.OpInputAck, s.id, prev, []byte{1})
			}
			writeStarted := time.Now()
			err := terminal.host.Write(ctx, s.handle, input)
			c.ObserveStall(paired.StallPTYWrite, time.Since(writeStarted), s.handle)
			if err != nil {
				return sendTerm(ctx, c, orcarpc.OpInputAck, s.id, prev, []byte{1})
			}
		}
		if key != "" {
			m.mu.Lock()
			if frame.Seq > m.appliedSeq[key] {
				m.appliedSeq[key] = frame.Seq
			}
			m.mu.Unlock()
		}
		return sendTerm(ctx, c, orcarpc.OpInputAck, s.id, frame.Seq, nil)
	case orcarpc.OpResize, orcarpc.OpClaimViewport:
		var dim orcarpc.ViewportSize
		if json.Unmarshal(frame.Payload, &dim) != nil || !validViewport(dim) {
			return streamNotice(ctx, c, s.id, "Invalid viewport dimensions")
		}
		if s.isMobile {
			release := m.holdOutput(s.handle)
			if err := m.server.terminal.host.Resize(ctx, s.handle, uint16(dim.Cols), uint16(dim.Rows)); err != nil {
				release()
				return streamNotice(ctx, c, s.id, "Could not resize native terminal")
			}
			m.markMobileViewport(ctx, s.handle, s.mobileClientID, dim.Cols, dim.Rows, true)
			m.notifyTerminalResized(ctx, s.handle, dim.Cols, dim.Rows, "apply-layout")
			release()
			return nil
		}
		// A desktop viewport claim can follow focus or layout automatically.
		// Only an explicit restore releases the phone's fit hold.
		if m.isMobileFitHeld(s.handle) {
			return nil
		}
		if frame.Opcode == orcarpc.OpResize {
			if owner, ok := m.activeDesktopOwner(s.handle); ok && (owner.conn != c || owner.streamID != s.id) {
				// Another active desktop window owns this PTY's size; keep its geometry
				// and notify this passive viewer so it can show a Fit action.
				m.emitDesktopFitToStream(ctx, c, s, "remote-desktop-fit", owner.cols, owner.rows)
				return nil
			}
		}
		release := m.holdOutput(s.handle)
		if err := m.server.terminal.host.Resize(ctx, s.handle, uint16(dim.Cols), uint16(dim.Rows)); err != nil {
			release()
			return streamNotice(ctx, c, s.id, "Could not resize native terminal")
		}
		m.setDesktopOwner(s.handle, desktopViewportOwner{
			conn:     c,
			streamID: s.id,
			cols:     dim.Cols,
			rows:     dim.Rows,
		})
		m.notifyTerminalResized(ctx, s.handle, dim.Cols, dim.Rows, "apply-layout")
		release()
		m.broadcastMobileStateToDesktop(ctx, s.handle, mobileFitEntry{
			Held: false,
			Cols: dim.Cols,
			Rows: dim.Rows,
		}, "desktop")
		return nil
	case orcarpc.OpSnapshotRequest:
		rows := defaultSnapshotScrollbackRows
		if len(frame.Payload) > 0 {
			var req struct {
				ScrollbackRows *int `json:"scrollbackRows"`
			}
			if json.Unmarshal(frame.Payload, &req) == nil && req.ScrollbackRows != nil {
				rows = max(0, min(*req.ScrollbackRows, maxSnapshotScrollbackRows))
			}
		}
		return m.snapshot(ctx, c, s, rows)
	case orcarpc.OpAck:
		var ack struct {
			Bytes int `json:"bytes"`
		}
		if json.Unmarshal(frame.Payload, &ack) == nil && ack.Bytes > 0 {
			s.mu.Lock()
			s.creditBytes = min(maxOutputCreditBytes, s.creditBytes+ack.Bytes)
			s.mu.Unlock()
			if s.creditWake != nil {
				select {
				case s.creditWake <- struct{}{}:
				default:
				}
			}
		}
		return nil
	case orcarpc.OpSetOutputCadence:
		return nil
	case orcarpc.OpSetOutputPaused:
		var p struct {
			Paused bool `json:"paused"`
		}
		if err := json.Unmarshal(frame.Payload, &p); err != nil {
			return err
		}
		s.setOutputPaused(p.Paused)
		if p.Paused && !s.isMobile && s.subReqID == "" {
			m.releaseDesktopOwner(ctx, s.handle, c, s.id)
		}
	}
	return nil
}

type pairedUnaryQueue struct {
	sem           chan struct{}
	terminalSends chan func()
	attaching     map[uint32]chan struct{} // last pending frame per opening stream, guarded by multiplex.mu
}

func (q *pairedUnaryQueue) acquire(ctx context.Context, c *paired.Connection) error {
	select {
	case q.sem <- struct{}{}:
	default:
		waitStarted := time.Now()
		select {
		case q.sem <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		c.ObserveStall(paired.StallRPCQueue, time.Since(waitStarted), fmt.Sprintf("%d RPCs in flight", cap(q.sem)))
	}
	return nil
}

// run admits work off the read loop without unbounded goroutines.
func (q *pairedUnaryQueue) run(ctx context.Context, c *paired.Connection, work func()) error {
	if err := q.acquire(ctx, c); err != nil {
		return err
	}
	go func() {
		defer func() { <-q.sem }()
		work()
	}()
	return nil
}

// Only the connection's read loop enqueues. Keep that loop available for stream
// ACKs while the worker preserves the mobile client's pipelined input order.
func (q *pairedUnaryQueue) enqueueTerminalSend(ctx context.Context, send func()) bool {
	if q.terminalSends == nil {
		sends := make(chan func(), 32)
		q.terminalSends = sends
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case send := <-sends:
					if ctx.Err() != nil {
						return
					}
					send()
				}
			}
		}()
	}
	select {
	case q.terminalSends <- send:
		return true
	default:
		return false
	}
}

func (m *multiplex) enqueueMobileTerminalSend(ctx context.Context, c *paired.Connection, id string, send func()) error {
	if m.connUnaryQueue(c).enqueueTerminalSend(c.Context(), send) {
		return nil
	}
	b, _ := json.Marshal(orcarpc.Response{ID: id, Error: rpcError("terminal_input_busy", "Too much pending terminal input"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
	return c.SendText(ctx, b)
}

func (m *multiplex) connUnaryQueue(c *paired.Connection) *pairedUnaryQueue {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unaryQueues == nil {
		m.unaryQueues = make(map[*paired.Connection]*pairedUnaryQueue)
	}
	q := m.unaryQueues[c]
	if q == nil {
		q = &pairedUnaryQueue{sem: make(chan struct{}, 32)}
		m.unaryQueues[c] = q
		context.AfterFunc(c.Context(), func() {
			m.mu.Lock()
			delete(m.unaryQueues, c)
			m.mu.Unlock()
		})
	}
	return q
}

func (m *multiplex) hasActiveSubscribersLocked(handle string) bool {
	for _, connStreams := range m.streams {
		for _, st := range connStreams {
			if st.handle == handle {
				return true
			}
		}
	}
	return false
}

// HasActiveUnpausedViewer reports whether `handle` currently has at least one connected,
// unpaused terminal stream (either a mobile/remote `terminal.subscribe` stream or a visible
// desktop `terminal.multiplex` stream). Paused desktop 12-pane LRU cache streams (`st.paused == true`)
// return false so finished background automation PTYs prune cleanly while hidden.
func (m *multiplex) HasActiveUnpausedViewer(handle string) bool {
	if m == nil || handle == "" {
		return false
	}
	var matched []*terminalStream
	m.mu.Lock()
	for conn, connStreams := range m.streams {
		if conn != nil && conn.Context().Err() != nil {
			continue
		}
		for _, st := range connStreams {
			if st != nil && st.handle == handle {
				matched = append(matched, st)
			}
		}
	}
	m.mu.Unlock()
	for _, st := range matched {
		st.mu.Lock()
		paused := st.paused
		st.mu.Unlock()
		if !paused {
			return true
		}
	}
	return false
}

func connStreamKey(c *paired.Connection, streamID uint32, handle string) string {
	return fmt.Sprintf("%p:%d:%s", c, streamID, handle)
}

func hasConnPrefix(key string, c *paired.Connection) bool {
	prefix := fmt.Sprintf("%p:", c)
	return len(key) >= len(prefix) && key[:len(prefix)] == prefix
}

// The stream needs an authoritative snapshot *after* it starts queueing
// output. Don't render another 2,000 rows while checking the passive attach.
func (t *terminals) attachStream(ctx context.Context, handle string, dim orcarpc.ViewportSize) error {
	return t.host.ForSession(handle).Call(ctx, "createOrAttach", struct {
		ptyhost.CreateRequest
		SkipSnapshot bool `json:"skipSnapshot"`
	}{
		CreateRequest: ptyhost.CreateRequest{SessionID: handle, AttachOnly: true, Cols: uint16(dim.Cols), Rows: uint16(dim.Rows)},
		SkipSnapshot:  true,
	}, nil)
}

func (m *multiplex) subscribe(ctx context.Context, c *paired.Connection, p orcarpc.MultiplexSubscribePayload) error {
	t := m.server.terminal
	records, err := t.listSessions(ctx)
	if err != nil {
		return streamNotice(ctx, c, p.StreamID, "Native host unavailable")
	}
	found := false
	dim := orcarpc.ViewportSize{}
	for _, session := range records.Sessions {
		if session.SessionID == p.Terminal {
			_, found = t.liveRecord(session)
			dim = orcarpc.ViewportSize{Cols: int(session.Cols), Rows: int(session.Rows)}
			break
		}
	}
	if !found {
		return streamNotice(ctx, c, p.StreamID, "Terminal not found")
	}
	if !validViewport(dim) {
		dim = orcarpc.ViewportSize{Cols: 80, Rows: 24}
	}
	// Attach passively at the session's current dimensions; viewport resize happens only on OpClaimViewport/OpResize.
	if err := t.attachStream(ctx, p.Terminal, dim); err != nil {
		return streamNotice(ctx, c, p.StreamID, "Could not attach native terminal")
	}
	principal := c.Principal()
	clientType := ""
	clientID := ""
	if p.Client != nil {
		clientType = p.Client.Type
		clientID = p.Client.ID
	}
	streamIsMobile := isMobileCaller(&principal, clientType)
	mobileID := ""
	if streamIsMobile {
		mobileID = resolveMobileClientID(&principal, clientID)
	}

	streamCtx, cancel := context.WithCancel(c.Context())
	s := &terminalStream{
		id:             p.StreamID,
		conn:           c,
		handle:         p.Terminal,
		isMobile:       streamIsMobile,
		mobileClientID: mobileID,
		lastCols:       dim.Cols,
		pending:        make(chan ptyhost.StreamFrame, 512),
		resyncWake:     make(chan struct{}, 1),
		creditWake:     make(chan struct{}, 1),
		creditBytes:    initialOutputCreditBytes,
		cancel:         cancel,
	}
	m.mu.Lock()
	streams := m.streams[c]
	if streams == nil {
		m.mu.Unlock()
		cancel()
		return c.Context().Err()
	}
	prev := streams[s.id]
	streams[s.id] = s
	m.mu.Unlock()
	if prev != nil {
		prev.cancel()
		if m.server.streamTokens != nil {
			m.server.streamTokens.releaseLive(prev.streamToken)
		}
	}
	if err := m.snapshot(streamCtx, c, s, defaultSnapshotScrollbackRows); err != nil {
		m.mu.Lock()
		if m.streams[c] != nil && m.streams[c][s.id] == s {
			delete(m.streams[c], s.id)
		}
		m.mu.Unlock()
		cancel()
		return err
	}
	if streamIsMobile {
		m.markMobileViewport(streamCtx, p.Terminal, mobileID, dim.Cols, dim.Rows, true)
	} else {
		m.emitInitialMobileStateToStream(streamCtx, c, s, dim.Cols, dim.Rows)
	}
	go m.publishStream(streamCtx, c, s)
	return nil
}

func (m *multiplex) snapshot(ctx context.Context, c *paired.Connection, s *terminalStream, scrollbackRows int) error {
	return m.snapshotWithKind(ctx, c, s, scrollbackRows, "")
}

type parsedHostSnapshot struct {
	CWD                   string
	Cols                  int
	Rows                  int
	Title                 string
	Seq                   uint64
	Alt                   bool
	KittyFlags            int
	Parts                 []string
	ScrollbackRows        int
	TruncatedByByteBudget bool
	RawReplay             bool
}

func mobileScrollbackCandidates(firstRows int) []int {
	if firstRows <= 0 {
		return []int{0}
	}
	base := []int{firstRows, 500, 250, 100, 25, 0}
	out := make([]int, 0, len(base))
	for _, r := range base {
		if r > firstRows {
			continue
		}
		if len(out) > 0 && out[len(out)-1] == r {
			continue
		}
		out = append(out, r)
	}
	if len(out) == 0 || out[len(out)-1] != 0 {
		out = append(out, 0)
	}
	return out
}

// mobileSnapshotClientJSONBytes bounds the UTF-8 byte size of the JSON event
// assembled by Orca Mobile's `rpc-client-terminal-binary-frame.ts` on `OpSnapshotEnd`,
// accounting for `\x1b` -> `\u001b` JSON escaping and widest metadata fields so the
// native `mobile-web-shell` bridge (`MOBILE_BRIDGE_MAX_FRAME_BYTES = 640 KiB`) never
// kills color-rich TUI snapshots (e.g. Oh My Pi) on frame overflow.
func mobileSnapshotClientJSONBytes(snap parsedHostSnapshot, streamID uint32, kind, reason, serialized string) int {
	eventType := "scrollback"
	if kind == "resized" {
		eventType = "resized"
	}
	wide := map[string]any{
		"kind":                  kind,
		"type":                  eventType,
		"streamId":              streamID,
		"cols":                  snap.Cols,
		"rows":                  snap.Rows,
		"displayMode":           "desktop",
		"reason":                reason,
		"seq":                   max(snap.Seq, uint64(9007199254740991)),
		"cwd":                   snap.CWD,
		"lastTitle":             snap.Title,
		"alternateScreen":       snap.Alt,
		"kittyKeyboardFlags":    snap.KittyFlags,
		"truncated":             false,
		"truncatedByByteBudget": false,
		"scrollbackRows":        defaultSnapshotScrollbackRows,
		"serialized":            serialized,
	}
	b, err := json.Marshal(wide)
	if err != nil {
		return len(serialized)*6 + 512
	}
	return len(b)
}

func (m *multiplex) fetchBudgetedSnapshot(ctx context.Context, s *terminalStream, scrollbackRows int, kind, reason string) (parsedHostSnapshot, bool) {
	if m == nil || m.server == nil || m.server.terminal == nil || m.server.terminal.host == nil || s == nil {
		return parsedHostSnapshot{}, false
	}
	useMobileBudget := s.isMobile || s.snapshotByteBudget > 0
	candidates := []int{scrollbackRows}
	if useMobileBudget {
		candidates = mobileScrollbackCandidates(scrollbackRows)
	}
	for _, rows := range candidates {
		b, err := m.server.terminal.host.Snapshot(ctx, s.handle, rows)
		var raw struct {
			SnapshotANSI          string `json:"snapshotAnsi"`
			PendingEscapeTailANSI string `json:"pendingEscapeTailAnsi"`
			ScrollbackANSI        string `json:"scrollbackAnsi"`
			Rehydrate             string `json:"rehydrateSequences"`
			Restore               string `json:"frameRestoreAnsi"`
			CWD                   string `json:"cwd"`
			Cols                  int    `json:"cols"`
			Rows                  int    `json:"rows"`
			Title                 string `json:"lastTitle"`
			Seq                   uint64 `json:"outputSequence"`
			Modes                 struct {
				Alt                bool  `json:"alternateScreen"`
				KittyKeyboardFlags *uint `json:"kittyKeyboardFlags"`
			} `json:"modes"`
		}
		if err != nil || json.Unmarshal(b, &raw) != nil || raw.Cols == 0 || raw.Rows == 0 {
			return parsedHostSnapshot{}, false
		}
		kittyFlags := 0
		if raw.Modes.KittyKeyboardFlags != nil {
			kittyFlags = int(*raw.Modes.KittyKeyboardFlags)
		}
		parts := snapshotParts(raw.Modes.Alt, raw.ScrollbackANSI, raw.SnapshotANSI, raw.Rehydrate, raw.Restore, raw.PendingEscapeTailANSI)
		snap := parsedHostSnapshot{
			CWD:            raw.CWD,
			Cols:           raw.Cols,
			Rows:           raw.Rows,
			Title:          raw.Title,
			Seq:            raw.Seq,
			Alt:            raw.Modes.Alt,
			KittyFlags:     kittyFlags,
			Parts:          parts,
			ScrollbackRows: rows,
			// A renderer reconstruction always contains at least the reset/clear
			// prelude; an empty body is the exact-original-byte fast path.
			RawReplay: raw.SnapshotANSI == "",
		}
		if !useMobileBudget {
			return snap, true
		}
		var totalLen int
		for _, p := range parts {
			totalLen += len(p)
		}
		var sb strings.Builder
		sb.Grow(totalLen)
		for _, p := range parts {
			sb.WriteString(p)
		}
		serialized := sb.String()
		overBudget := false
		if s.snapshotByteBudget > 0 {
			overBudget = mobileSnapshotClientJSONBytes(snap, s.id, kind, reason, serialized) > s.snapshotByteBudget
		} else {
			overBudget = len(serialized) > mobileDefaultSnapshotByteBudget
		}
		if !overBudget || rows == 0 {
			snap.TruncatedByByteBudget = rows < scrollbackRows || overBudget
			if overBudget && s.snapshotByteBudget > 0 {
				// Even zero scrollback exceeded the client's hard bridge cap; publish empty text
				// so `init()` still unblocks the surface and subsequent live PTY output repaints.
				snap.Parts = nil
			}
			return snap, true
		}
	}
	return parsedHostSnapshot{}, false
}

func (m *multiplex) snapshotWithKind(ctx context.Context, c *paired.Connection, s *terminalStream, scrollbackRows int, kind string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return m.snapshotWithKindLocked(ctx, c, s, scrollbackRows, kind)
}

func (m *multiplex) snapshotWithKindLocked(ctx context.Context, c *paired.Connection, s *terminalStream, scrollbackRows int, kind string) error {
	reason := ""
	if kind == "resized" {
		reason = "apply-layout"
	}
	snap, ok := m.fetchBudgetedSnapshot(ctx, s, scrollbackRows, kind, reason)
	if !ok {
		return streamNotice(ctx, c, s.id, "Terminal snapshot unavailable")
	}
	return m.sendParsedSnapshotLocked(ctx, c, s, snap, kind, reason)
}

func (m *multiplex) sendParsedSnapshotLocked(ctx context.Context, c *paired.Connection, s *terminalStream, snap parsedHostSnapshot, kind, reason string) error {
	s.seq = snap.Seq
	s.lastCols = snap.Cols
	s.lastRows = snap.Rows
	if m.server != nil && m.server.streamTokens != nil && s.streamToken != "" {
		if !s.initialSnapshotSent {
			s.initialSnapshotSent = true
			m.server.streamTokens.anchorLive(s.streamToken, snap.Seq, snap.Cols, snap.Rows)
		} else {
			m.server.streamTokens.invalidateStream(s.streamToken)
		}
	}
	var sbRowsPtr *int
	if s.isMobile || s.snapshotByteBudget > 0 {
		rows := snap.ScrollbackRows
		sbRowsPtr = &rows
	}
	header, _ := json.Marshal(orcarpc.SnapshotStartPayload{
		Kind:                  kind,
		DisplayMode:           "auto",
		Reason:                reason,
		Cols:                  snap.Cols,
		Rows:                  snap.Rows,
		Cwd:                   snap.CWD,
		LastTitle:             snap.Title,
		Seq:                   s.seq,
		TruncatedByByteBudget: snap.TruncatedByByteBudget,
		ScrollbackRows:        sbRowsPtr,
		AlternateScreen:       snap.Alt,
		KittyKeyboardFlags:    snap.KittyFlags,
		RawReplay:             snap.RawReplay,
	})
	if err := sendTerm(ctx, c, orcarpc.OpSnapshotStart, s.id, s.seq, header); err != nil {
		return err
	}
	for _, part := range snap.Parts {
		for len(part) > 0 {
			take := min(len(part), snapshotChunkSize)
			// Avoid splitting multi-byte UTF-8 sequences mid-rune across chunks.
			for take < len(part) && take > 0 && (part[take]&0xC0) == 0x80 {
				take--
			}
			if take == 0 {
				take = min(len(part), snapshotChunkSize)
			}
			if err := sendTerm(ctx, c, orcarpc.OpSnapshotChunk, s.id, s.seq, []byte(part[:take])); err != nil {
				return err
			}
			part = part[take:]
		}
	}
	return sendTerm(ctx, c, orcarpc.OpSnapshotEnd, s.id, s.seq, nil)
}

var screenSwitchOn = regexp.MustCompile(`\x1b\[\?(?:1049|1047|47)h`)

// snapshotParts orders the pieces of a host snapshot for replay on a client so
// that every piece lands on the screen it describes.
//
// A snapshot body that enters the alternate screen itself (the Go host) is
// replayed as sent: body, then modes, then cursor restore.
//
// Otherwise (the older Rust host) the body carries no screen switch and the
// switch plus the terminal modes arrive in Rehydrate/Restore, after the rows.
// Replayed as sent, an alternate-screen app (omp, pi, vim) draws onto the
// primary screen and the client ends on a blank alternate one, and per-screen
// state such as kitty keyboard flags lands on the wrong screen. So the client
// switches first, applies the modes, draws the body, and only then restores the
// cursor. The switch itself is dropped from Rehydrate/Restore: re-entering the
// alternate screen clears it.
func snapshotParts(alt bool, scrollback, body, rehydrate, restore, pending string) []string {
	if !alt || screenSwitchOn.MatchString(body) {
		return []string{scrollback, body, rehydrate, restore, pending}
	}
	rehydrate = screenSwitchOn.ReplaceAllString(rehydrate, "")
	restore = screenSwitchOn.ReplaceAllString(restore, "")
	return []string{scrollback, "\x1b[?1049h\x1b[H\x1b[2J", rehydrate, body, restore, pending}
}

type terminalSnapshotMetadata struct {
	Seq   uint64 `json:"outputSequence"`
	Modes struct {
		Alt bool `json:"alternateScreen"`
	} `json:"modes"`
}

// Zero scrollbackRows requests the host default, not an empty snapshot. Ask
// explicitly for metadata so viewport events don't serialize history on the
// same control socket as input. Older hosts return a full snapshot instead.
func (t *terminals) snapshotMetadata(ctx context.Context, handle string) terminalSnapshotMetadata {
	var reply struct {
		Snapshot terminalSnapshotMetadata `json:"snapshot"`
	}
	err := t.host.ForSession(handle).Call(ctx, "getSnapshot", struct {
		SessionID    string `json:"sessionId"`
		MetadataOnly bool   `json:"metadataOnly"`
	}{handle, true}, &reply)
	if err != nil {
		return terminalSnapshotMetadata{}
	}
	return reply.Snapshot
}

func (m *multiplex) notifyTerminalResized(ctx context.Context, handle string, cols, rows int, reason string) {
	m.notifyStreamsResized(ctx, handle, nil, cols, rows, reason)
}

// notifyStreamsResized tells handle's live viewers about its PTY grid; only,
// when set, limits the notice to that viewer.
func (m *multiplex) notifyStreamsResized(ctx context.Context, handle string, only *terminalStream, cols, rows int, reason string) {
	if m == nil || m.server == nil || m.server.terminal == nil || handle == "" {
		return
	}
	if m.server.streamTokens != nil {
		m.server.streamTokens.notePtyGeometry(handle, cols, rows)
	}
	var targets []*terminalStream
	m.mu.Lock()
	for _, connStreams := range m.streams {
		for _, st := range connStreams {
			if st.handle == handle && (only == nil || st == only) && st.conn != nil && st.conn.Context().Err() == nil {
				targets = append(targets, st)
			}
		}
	}
	m.mu.Unlock()
	if len(targets) == 0 {
		return
	}

	meta := m.server.terminal.snapshotMetadata(ctx, handle)
	resizedJSON, _ := json.Marshal(orcarpc.ResizedPayload{
		Cols:        cols,
		Rows:        rows,
		DisplayMode: "auto",
		Reason:      reason,
		Seq:         meta.Seq,
	})

	for _, st := range targets {
		if st.leaseOnly {
			continue
		}
		st.mu.Lock()
		widthChanged := st.lastCols > 0 && st.lastCols != cols
		st.lastCols = cols
		st.lastRows = rows
		st.mu.Unlock()

		// Mobile `terminal.subscribe` streams need a `kind: "resized"` buffer restream when column width changes
		// outside alternate screen so hard-wrapped lines re-render cleanly at the phone's width.
		if st.subReqID != "" && widthChanged && !meta.Modes.Alt {
			if m.snapshotWithKind(ctx, st.conn, st, defaultSnapshotScrollbackRows, "resized") == nil {
				continue
			}
		}
		// Enqueue OpResized in FIFO order with StreamDataFrame output so OpResized never overtakes
		// pre-resize PTY output still queued in st.pending. Callers hold the PTY's output
		// (holdOutput) across the resize, so its redraw for the new grid queues behind this.
		resizedFrame := ptyhost.StreamFrame{
			Kind: ptyhost.StreamEventFrame,
			Event: ptyhost.StreamEvent{
				Type:      "event",
				Event:     "resized",
				SessionID: handle,
			},
			Data: resizedJSON,
		}
		select {
		case st.pending <- resizedFrame:
		default:
			st.resync.Store(true)
			select {
			case st.resyncWake <- struct{}{}:
			default:
			}
		}
	}
}

func (m *multiplex) scheduleDebouncedTabMetaBroadcast(sessionID string) {
	if m == nil || m.server == nil || m.server.terminal == nil || sessionID == "" {
		return
	}
	m.metaDebounceMu.Lock()
	if m.metaDebouncers == nil {
		m.metaDebouncers = make(map[string]*time.Timer)
	}
	if _, pending := m.metaDebouncers[sessionID]; pending {
		m.metaDebounceMu.Unlock()
		return
	}
	m.metaDebouncers[sessionID] = time.AfterFunc(150*time.Millisecond, func() {
		m.metaDebounceMu.Lock()
		delete(m.metaDebouncers, sessionID)
		m.metaDebounceMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		rec, rpcErr := m.server.terminal.lookupLiveRecord(ctx, sessionID)
		cancel()
		if rpcErr == nil && rec.WorktreeID != "" {
			m.server.broadcastSessionTabsUpdated(rec.WorktreeID)
		}
	})
	m.metaDebounceMu.Unlock()
}

func streamFrameSeq(frame ptyhost.StreamFrame) (uint64, bool) {
	if frame.Seq > 0 {
		return frame.Seq, true
	}
	if len(frame.Event.Payload) == 0 {
		return 0, false
	}
	var p struct {
		Seq uint64 `json:"seq"`
	}
	if json.Unmarshal(frame.Event.Payload, &p) != nil {
		return 0, false
	}
	return p.Seq, p.Seq > 0
}

func (m *multiplex) routeEvents() {
	for frame := range m.server.terminal.host.Events() {
		if frame.Kind == ptyhost.StreamEventFrame && frame.Event.Event == "overflow" {
			m.server.terminal.backgroundReplies.forget(frame.Event.SessionID)
			m.markOverflowResync(frame.Event.SessionID)
			continue
		}
		if frame.Kind == ptyhost.StreamEventFrame && frame.Event.Event == "meta" {
			m.server.titleTurnTracker().observeMetaFrame(frame.Event.SessionID, frame.Event.Payload)
			m.scheduleDebouncedTabMetaBroadcast(frame.Event.SessionID)
			continue
		}
		if frame.Kind == ptyhost.StreamDataFrame && m.server.streamTokens != nil {
			if seq, ok := streamFrameSeq(frame); ok {
				m.server.streamTokens.notePtyOutput(frame.Event.SessionID, seq, frame.Data)
			}
		}
		if frame.Kind == ptyhost.StreamEventFrame && frame.Event.Event == "exit" {
			m.server.titleTurnTracker().forget(frame.Event.SessionID)
			if m.server.automations != nil {
				m.server.automations.RecordPTYExitFromFrame(frame.Event.SessionID, frame.Event.Payload)
			}
			// Publish the retirement proof before the client recovers its ended stream.
			// Do the workspace write off the shared PTY event reader.
			go m.routeTerminalExit(frame)
			continue
		}
		m.routeTerminalFrame(frame)
	}
}

func (m *multiplex) markOverflowResync(sessionID string) {
	if m != nil && m.server != nil && m.server.streamTokens != nil && sessionID != "" {
		m.server.streamTokens.bumpPtyEpoch(sessionID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, streams := range m.streams {
		for _, s := range streams {
			if sessionID != "" && s.handle != sessionID {
				continue
			}
			s.resync.Store(true)
			select {
			case s.resyncWake <- struct{}{}:
			default:
			}
		}
	}
}

func (m *multiplex) routeTerminalExit(frame ptyhost.StreamFrame) {
	handle := frame.Event.SessionID
	m.server.inputGate.forget(handle)
	worktree, err := m.server.applySessionTerminalExit(handle)
	if err != nil {
		m.server.logDiag("session_tab_exit_failed", map[string]any{"terminal": handle, "error": err.Error()})
	}
	m.routeTerminalFrame(frame)
	if worktree != "" {
		m.server.broadcastSessionTabsUpdated(worktree)
	}
}

func (m *multiplex) routeTerminalFrame(frame ptyhost.StreamFrame) {
	// Arm a single reply before any viewer receives the live probe.
	if frame.Kind == ptyhost.StreamDataFrame {
		m.server.terminal.backgroundReplies.observe(frame.Event.SessionID, frame.Data)
	} else if frame.Event.Event == "exit" {
		m.server.terminal.backgroundReplies.forget(frame.Event.SessionID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if h := m.held[frame.Event.SessionID]; h != nil {
		if frame.Kind != ptyhost.StreamDataFrame || len(h.frames) < maxHeldOutputFrames {
			h.frames = append(h.frames, frame)
		} else {
			h.overflow = true
		}
		return
	}
	m.deliverFrameLocked(frame)
}

func (m *multiplex) deliverFrameLocked(frame ptyhost.StreamFrame) {
	for _, streams := range m.streams {
		for _, s := range streams {
			if s.handle != frame.Event.SessionID {
				continue
			}
			if frame.Event.Event == "exit" {
				// Exit events always win: drain one slot if full so exit is delivered cleanly.
				select {
				case s.pending <- frame:
				default:
					select {
					case <-s.pending:
					default:
					}
					select {
					case s.pending <- frame:
					default:
					}
				}
				continue
			}
			if s.leaseOnly {
				continue
			}
			select {
			case s.pending <- frame:
			default:
				// Backpressure recovery: coalesce overflow into an atomic resync snapshot instead of killing the stream.
				s.requestResync()
			}
		}
	}
}

func (m *multiplex) publishStream(ctx context.Context, c *paired.Connection, s *terminalStream) {
	defer s.cancel()
	var (
		carried  *ptyhost.StreamFrame
		coalesce []byte
	)
	for {
		if s.resync.Load() {
			s.mu.Lock()
			s.catchup = pausedOutput{}
			replay := !s.paused && s.resync.Swap(false)
			if replay {
				s.creditBytes = max(s.creditBytes, initialOutputCreditBytes)
			}
			s.mu.Unlock()
			if replay && (carried == nil || carried.Event.Event != "exit") {
				carried = drainPendingDataFrames(s.pending)
			}
			if replay && carried == nil {
				kind := ""
				if s.isMobile || s.subReqID != "" {
					// Mobile replaces a live terminal only for the "resized"
					// snapshot class. Scrollback hydration is ignored after attach.
					kind = "resized"
				}
				if m.snapshotWithKind(ctx, c, s, defaultSnapshotScrollbackRows, kind) != nil {
					return
				}
			}
		}

		var frame ptyhost.StreamFrame
		if carried != nil {
			frame = *carried
			carried = nil
		} else {
			select {
			case <-ctx.Done():
				return
			case <-s.resyncWake:
				// A resume may have only buffered output, no new PTY frame.
			case frame = <-s.pending:
			}
		}

		if frame.Event.Event == "exit" {
			m.mu.Lock()
			connStreams := m.streams[c]
			if connStreams[s.id] != s {
				m.mu.Unlock()
				return
			}
			delete(connStreams, s.id)
			muxReqID := m.muxReqIDs[c]
			m.mu.Unlock()
			m.clearTerminalMobileState(s.handle)
			if m.server.streamTokens != nil {
				m.server.streamTokens.releaseLive(s.streamToken)
			}
			if s.subReqID != "" {
				// The standalone mobile subscription predates multiplex end verdicts.
				m.sendStreamEvent(ctx, c, s.subReqID, map[string]any{"type": "exit", "streamId": s.id})
				_ = streamNotice(ctx, c, s.id, "Terminal exited")
			} else if muxReqID != "" {
				// A binary error only reports a notice; it leaves Electron's PTY attached.
				m.sendStreamEvent(ctx, c, muxReqID, map[string]any{"type": "end", "streamId": s.id, "verdict": "exited"})
			}
			return
		}
		var seq uint64
		if frame.Kind == ptyhost.StreamDataFrame {
			seq, _ = streamFrameSeq(frame)
		}
		s.mu.Lock()
		// A live frame can win the select against the resume wake. Flush
		// first, under the same lock as the pause decision for that frame.
		if !s.paused && s.catchup.seq != 0 {
			d := s.catchup
			s.catchup = pausedOutput{}
			if s.resync.Load() || d.base != s.seq || d.cols != s.lastCols || d.rows != s.lastRows {
				s.resync.Store(true)
				s.mu.Unlock()
				continue
			}
			payload, ok := d.decode()
			if !ok {
				// A corrupt internal catchup block cannot be replayed safely;
				// fall back to the authoritative snapshot path.
				s.resync.Store(true)
				s.mu.Unlock()
				continue
			}
			// Resume replenishes at least one window, larger than this batch.
			if err := m.sendOutputLocked(ctx, c, s, d.seq, payload); err != nil {
				s.mu.Unlock()
				return
			}
		}
		if frame.Event.Event == "resized" {
			if s.catchup.seq != 0 {
				// Pre-resize bytes must never follow a resize on the wire.
				s.resync.Store(true)
			}
			seq := s.seq
			s.mu.Unlock()
			if err := sendTerm(ctx, c, orcarpc.OpResized, s.id, seq, frame.Data); err != nil {
				return
			}
			continue
		}
		if frame.Kind != ptyhost.StreamDataFrame {
			s.mu.Unlock()
			continue
		}
		if s.paused {
			s.holdOutputLocked(seq, seq, frame.Data)
			s.mu.Unlock()
			continue
		}
		if seq <= s.seq || s.resync.Load() {
			s.mu.Unlock()
			continue
		}
		if s.seq > 0 && seq > s.seq+1 {
			s.mu.Unlock()
			s.resync.Store(true)
			continue
		}
		s.mu.Unlock()

		// Non-blockingly coalesce ready StreamDataFrames up to 32 KiB (stopping before resized/exit or seq gaps).
		payload := frame.Data
		lastSeq := seq
		coalesced := false
		for len(payload) < maxCoalescedOutputBytes {
			select {
			case next := <-s.pending:
				if next.Kind != ptyhost.StreamDataFrame {
					carried = &next
					goto flushOutput
				}
				nextSeq, nextOK := streamFrameSeq(next)
				if !nextOK || nextSeq <= lastSeq {
					continue
				}
				if nextSeq != lastSeq+1 {
					s.resync.Store(true)
					goto flushOutput
				}
				if len(payload)+len(next.Data) > maxCoalescedOutputBytes {
					carried = &next
					goto flushOutput
				}
				if !coalesced {
					coalesce = append(coalesce[:0], payload...)
					coalesced = true
				}
				coalesce = append(coalesce, next.Data...)
				payload = coalesce
				lastSeq = nextSeq
			default:
				goto flushOutput
			}
		}

	flushOutput:
		// Wait for client OpAck credit window when exhausted.
		for {
			s.mu.Lock()
			if s.paused {
				s.holdOutputLocked(seq, lastSeq, payload)
				s.mu.Unlock()
				break
			}
			if s.resync.Load() || lastSeq <= s.seq {
				s.mu.Unlock()
				break
			}
			if s.creditBytes > 0 || s.creditWake == nil {
				err := m.sendOutputLocked(ctx, c, s, lastSeq, payload)
				s.mu.Unlock()
				if err != nil {
					return
				}
				break
			}
			s.mu.Unlock()
			waitStarted := time.Now()
			select {
			case <-ctx.Done():
				return
			case <-s.resyncWake:
			case <-s.creditWake:
			}
			c.ObserveStall(paired.StallOutputCredit, time.Since(waitStarted), s.handle)
		}
	}
}

func (m *multiplex) sendOutputLocked(ctx context.Context, c *paired.Connection, s *terminalStream, seq uint64, payload []byte) error {
	if m.server != nil && m.server.streamTokens != nil && s.streamToken != "" {
		m.server.streamTokens.noteOutput(s.streamToken, seq, s.lastCols, s.lastRows, payload)
	}
	if err := sendTerm(ctx, c, orcarpc.OpOutput, s.id, seq, payload); err != nil {
		return err
	}
	s.seq = seq
	s.creditBytes -= len(payload)
	return nil
}

func (s *terminalStream) setOutputPaused(paused bool) {
	s.mu.Lock()
	if s.paused == paused {
		s.mu.Unlock()
		return
	}
	s.paused = paused
	if !paused {
		s.creditBytes = max(s.creditBytes, initialOutputCreditBytes)
	}
	wake := !paused && (s.catchup.seq != 0 || s.resync.Load())
	s.mu.Unlock()

	if wake {
		select {
		case s.resyncWake <- struct{}{}:
		default:
		}
	}
	select {
	case s.creditWake <- struct{}{}:
	default:
	}
}

func (m *multiplex) sendStreamEvent(ctx context.Context, c *paired.Connection, reqID string, event map[string]any) {
	result, _ := json.Marshal(event)
	response, _ := json.Marshal(orcarpc.Response{
		ID: reqID, OK: true, Streaming: true, Result: result, Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id},
	})
	_ = c.SendText(ctx, response)
}

// Return an exit directly: putting it back could lose it to a full queue.
func drainPendingDataFrames(ch chan ptyhost.StreamFrame) *ptyhost.StreamFrame {
	for range len(ch) {
		select {
		case f := <-ch:
			if f.Event.Event == "exit" {
				return &f
			}
		default:
			return nil
		}
	}
	return nil
}

func validViewport(dim orcarpc.ViewportSize) bool {
	return dim.Cols > 0 && dim.Cols <= 1000 && dim.Rows > 0 && dim.Rows <= 500
}

func streamNotice(ctx context.Context, c *paired.Connection, id uint32, msg string) error {
	return sendTerm(ctx, c, orcarpc.OpError, id, 0, []byte(msg))
}

func sendTerm(ctx context.Context, c *paired.Connection, op orcarpc.TerminalStreamOpcode, id uint32, seq uint64, payload []byte) error {
	return c.SendCompressibleBinaryOwned(ctx, orcarpc.EncodeTerminalStreamFrame(orcarpc.TerminalStreamFrame{Opcode: op, StreamID: id, Seq: seq, Payload: payload}))
}
