package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	defaultSnapshotScrollbackRows = 2000
	maxSnapshotScrollbackRows     = 50000
	snapshotChunkSize             = 64 * 1024
	maxCoalescedOutputBytes       = 32 * 1024
	initialOutputCreditBytes      = 256 * 1024
	maxOutputCreditBytes          = 4 * 1024 * 1024
)

type terminalStream struct {
	id                  uint32
	subReqID            string
	conn                *paired.Connection
	streamToken         string
	handle              string
	isMobile            bool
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
	creditBytes         int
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
	autoRestoreFitMS *int64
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

func (m *multiplex) dispatch(ctx context.Context, c *paired.Connection, msg paired.Message) error {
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
				return m.server.dispatchWatch(ctx, c, req)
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
		b, err := m.server.servePairedAsync(ctx, c, m.connUnaryQueue(c).sem, msg.Payload)
		if err != nil || b == nil {
			return err
		}
		return c.SendText(ctx, b)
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
	m.mu.Lock()
	streams := m.streams[c]
	s := streams[frame.StreamID]
	m.mu.Unlock()
	if streams == nil {
		return errors.New("terminal multiplex not opened")
	}
	if frame.Opcode == orcarpc.OpSubscribe {
		var p orcarpc.MultiplexSubscribePayload
		if frame.StreamID != 0 || json.Unmarshal(frame.Payload, &p) != nil || p.StreamID == 0 || p.Terminal == "" {
			return errors.New("invalid terminal subscribe frame")
		}
		return m.subscribe(ctx, c, p)
	}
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
		}
		if shouldDetach {
			_ = m.server.terminal.host.Detach(ctx, s.handle)
		}
	case orcarpc.OpInput:
		// Stream input is a person's typing: hold orchestration deliveries for it.
		m.server.inputGate.observe(s.handle, frame.Payload)
		// Deduplicate sequenced inputs within this runtime session so reconnect retries never double-write.
		if frame.Seq > 0 {
			key := connStreamKey(c, s.id, s.handle)
			m.mu.Lock()
			prev := m.appliedSeq[key]
			if frame.Seq <= prev {
				m.mu.Unlock()
				return sendTerm(ctx, c, orcarpc.OpInputAck, s.id, prev, nil)
			}
			m.mu.Unlock()
			if err := m.server.terminal.host.Write(ctx, s.handle, string(frame.Payload)); err != nil {
				return sendTerm(ctx, c, orcarpc.OpInputAck, s.id, prev, []byte{1})
			}
			m.mu.Lock()
			if frame.Seq > m.appliedSeq[key] {
				m.appliedSeq[key] = frame.Seq
			}
			m.mu.Unlock()
			return sendTerm(ctx, c, orcarpc.OpInputAck, s.id, frame.Seq, nil)
		}
		if err := m.server.terminal.host.Write(ctx, s.handle, string(frame.Payload)); err != nil {
			return sendTerm(ctx, c, orcarpc.OpInputAck, s.id, frame.Seq, []byte{1})
		}
		return sendTerm(ctx, c, orcarpc.OpInputAck, s.id, frame.Seq, nil)
	case orcarpc.OpResize, orcarpc.OpClaimViewport:
		var dim orcarpc.ViewportSize
		if json.Unmarshal(frame.Payload, &dim) != nil || !validViewport(dim) {
			return streamNotice(ctx, c, s.id, "Invalid viewport dimensions")
		}
		if s.isMobile {
			if err := m.server.terminal.host.Resize(ctx, s.handle, uint16(dim.Cols), uint16(dim.Rows)); err != nil {
				return streamNotice(ctx, c, s.id, "Could not resize native terminal")
			}
			m.markMobileViewport(ctx, s.handle, s.mobileClientID, dim.Cols, dim.Rows, true)
			m.notifyTerminalResized(ctx, s.handle, dim.Cols, dim.Rows, "apply-layout")
			return nil
		}
		// A desktop viewport claim can follow focus or layout automatically.
		// Only an explicit restore releases the phone's fit hold.
		if m.isMobileFitHeld(s.handle) {
			return nil
		}
		if err := m.server.terminal.host.Resize(ctx, s.handle, uint16(dim.Cols), uint16(dim.Rows)); err != nil {
			return streamNotice(ctx, c, s.id, "Could not resize native terminal")
		}
		m.notifyTerminalResized(ctx, s.handle, dim.Cols, dim.Rows, "apply-layout")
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
	}
	return nil
}

type pairedUnaryQueue struct {
	sem           chan struct{}
	terminalSends chan func()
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
			_, found = t.record(session)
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
	if _, err := t.host.CreateOrAttach(ctx, ptyhost.CreateRequest{SessionID: p.Terminal, AttachOnly: true, Cols: uint16(dim.Cols), Rows: uint16(dim.Rows)}); err != nil {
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

func (m *multiplex) snapshotWithKind(ctx context.Context, c *paired.Connection, s *terminalStream, scrollbackRows int, kind string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return m.snapshotWithKindLocked(ctx, c, s, scrollbackRows, kind)
}

func (m *multiplex) snapshotWithKindLocked(ctx context.Context, c *paired.Connection, s *terminalStream, scrollbackRows int, kind string) error {
	b, err := m.server.terminal.host.Snapshot(ctx, s.handle, scrollbackRows)
	var snap struct {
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
	if err != nil || json.Unmarshal(b, &snap) != nil || snap.Cols == 0 || snap.Rows == 0 {
		return streamNotice(ctx, c, s.id, "Terminal snapshot unavailable")
	}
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
	kittyFlags := 0
	if snap.Modes.KittyKeyboardFlags != nil {
		kittyFlags = int(*snap.Modes.KittyKeyboardFlags)
	}
	header, _ := json.Marshal(orcarpc.SnapshotStartPayload{
		Kind:               kind,
		DisplayMode:        "auto",
		Cols:               snap.Cols,
		Rows:               snap.Rows,
		Cwd:                snap.CWD,
		LastTitle:          snap.Title,
		Seq:                s.seq,
		AlternateScreen:    snap.Modes.Alt,
		KittyKeyboardFlags: kittyFlags,
	})
	if err := sendTerm(ctx, c, orcarpc.OpSnapshotStart, s.id, s.seq, header); err != nil {
		return err
	}
	for _, part := range snapshotParts(snap.Modes.Alt, snap.ScrollbackANSI, snap.SnapshotANSI, snap.Rehydrate, snap.Restore, snap.PendingEscapeTailANSI) {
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

func (m *multiplex) notifyTerminalResized(ctx context.Context, handle string, cols, rows int, reason string) {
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
			if st.handle == handle && st.conn != nil && st.conn.Context().Err() == nil {
				targets = append(targets, st)
			}
		}
	}
	m.mu.Unlock()
	if len(targets) == 0 {
		return
	}

	var seq uint64
	altScreen := false
	if rawSnap, sErr := m.server.terminal.host.Snapshot(ctx, handle, 0); sErr == nil {
		var snapMeta struct {
			Seq   uint64 `json:"outputSequence"`
			Modes struct {
				Alt bool `json:"alternateScreen"`
			} `json:"modes"`
		}
		if json.Unmarshal(rawSnap, &snapMeta) == nil {
			seq = snapMeta.Seq
			altScreen = snapMeta.Modes.Alt
		}
	}

	resizedJSON, _ := json.Marshal(orcarpc.ResizedPayload{
		Cols:        cols,
		Rows:        rows,
		DisplayMode: "auto",
		Reason:      reason,
		Seq:         seq,
	})

	for _, st := range targets {
		st.mu.Lock()
		widthChanged := st.lastCols > 0 && st.lastCols != cols
		st.lastCols = cols
		st.lastRows = rows
		st.mu.Unlock()

		// Mobile `terminal.subscribe` streams need a `kind: "resized"` buffer restream when column width changes
		// outside alternate screen so hard-wrapped lines re-render cleanly at the phone's width.
		if st.subReqID != "" && widthChanged && !altScreen {
			if m.snapshotWithKind(ctx, st.conn, st, defaultSnapshotScrollbackRows, "resized") == nil {
				continue
			}
		}
		// Enqueue OpResized in FIFO order with StreamDataFrame output so OpResized never overtakes
		// pre-resize PTY output still queued in st.pending.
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
	m.mu.Lock()
	defer m.mu.Unlock()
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
			select {
			case s.pending <- frame:
			default:
				// Backpressure recovery: coalesce overflow into an atomic resync snapshot instead of killing the stream.
				s.resync.Store(true)
				select {
				case s.resyncWake <- struct{}{}:
				default:
				}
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
			replay := !s.paused && s.resync.Swap(false)
			if replay {
				s.creditBytes = max(s.creditBytes, initialOutputCreditBytes)
			}
			s.mu.Unlock()
			if replay {
				carried = nil
				drainPendingDataFrames(s.pending)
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
				continue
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
		if frame.Event.Event == "resized" {
			s.mu.Lock()
			seq := s.seq
			s.mu.Unlock()
			if err := sendTerm(ctx, c, orcarpc.OpResized, s.id, seq, frame.Data); err != nil {
				return
			}
			continue
		}
		if frame.Kind != ptyhost.StreamDataFrame {
			continue
		}
		seq, ok := streamFrameSeq(frame)
		if !ok {
			continue
		}

		s.mu.Lock()
		if s.paused {
			s.resync.Store(true)
			s.mu.Unlock()
			continue
		}
		if seq <= s.seq {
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
			paused := s.paused
			credit := s.creditBytes
			s.mu.Unlock()
			if paused {
				s.resync.Store(true)
				goto nextFrame
			}
			if credit > 0 || s.creditWake == nil {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-s.resyncWake:
				if !s.resync.Load() {
					continue
				}
				goto nextFrame
			case <-s.creditWake:
			}
		}

		s.mu.Lock()
		if lastSeq > s.seq && !s.paused {
			cols, rows, tok := s.lastCols, s.lastRows, s.streamToken
			if m.server != nil && m.server.streamTokens != nil && tok != "" {
				m.server.streamTokens.noteOutput(tok, lastSeq, cols, rows, payload)
			}
			err := sendTerm(ctx, c, orcarpc.OpOutput, s.id, lastSeq, payload)
			s.seq = lastSeq
			s.creditBytes -= len(payload)
			s.mu.Unlock()
			if err != nil {
				return
			}
		} else {
			if s.paused {
				s.resync.Store(true)
			}
			s.mu.Unlock()
		}
	nextFrame:
	}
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
	s.mu.Unlock()

	// An idle tab did not lose any output: keep its existing VT state. If
	// output was missed, its publisher replays once before sending new bytes.
	if !paused && s.resync.Load() {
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

func drainPendingDataFrames(ch chan ptyhost.StreamFrame) {
	for {
		select {
		case f := <-ch:
			if f.Event.Event == "exit" {
				select {
				case ch <- f:
				default:
				}
				return
			}
		default:
			return
		}
	}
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
