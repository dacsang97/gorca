package orcarpc

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const (
	TerminalStreamKind    byte = 0x74
	TerminalStreamVersion byte = 1
	TerminalHeaderBytes        = 16
)

type TerminalStreamOpcode uint8

const (
	OpOutput              TerminalStreamOpcode = 1
	OpSnapshotStart       TerminalStreamOpcode = 2
	OpSnapshotChunk       TerminalStreamOpcode = 3
	OpSnapshotEnd         TerminalStreamOpcode = 4
	OpResized             TerminalStreamOpcode = 5
	OpError               TerminalStreamOpcode = 6
	OpInput               TerminalStreamOpcode = 7
	OpResize              TerminalStreamOpcode = 8
	OpSubscribe           TerminalStreamOpcode = 9
	OpUnsubscribe         TerminalStreamOpcode = 10
	OpSnapshotRequest     TerminalStreamOpcode = 11
	OpMetadata            TerminalStreamOpcode = 12
	OpAck                 TerminalStreamOpcode = 13
	OpClaimViewport       TerminalStreamOpcode = 14
	OpOutputSpan          TerminalStreamOpcode = 15
	OpSetOutputPaused     TerminalStreamOpcode = 16
	OpWriteUnavailable    TerminalStreamOpcode = 17
	OpInputAck            TerminalStreamOpcode = 18
	OpPausedOutputDropped TerminalStreamOpcode = 19
	OpSetOutputCadence    TerminalStreamOpcode = 20
)

type TerminalStreamFrame struct {
	Opcode   TerminalStreamOpcode
	StreamID uint32
	Seq      uint64
	Payload  []byte
}

func EncodeTerminalStreamFrame(f TerminalStreamFrame) []byte {
	out := make([]byte, TerminalHeaderBytes+len(f.Payload))
	out[0] = TerminalStreamKind
	out[1] = TerminalStreamVersion
	out[2] = byte(f.Opcode)
	out[3] = 0
	binary.LittleEndian.PutUint32(out[4:8], f.StreamID)
	binary.LittleEndian.PutUint32(out[8:12], uint32(f.Seq>>32))
	binary.LittleEndian.PutUint32(out[12:16], uint32(f.Seq&0xffffffff))
	copy(out[TerminalHeaderBytes:], f.Payload)
	return out
}

func DecodeTerminalStreamFrame(b []byte) (TerminalStreamFrame, error) {
	if len(b) < TerminalHeaderBytes {
		return TerminalStreamFrame{}, errors.New("termframe: truncated header")
	}
	if b[0] != TerminalStreamKind || b[1] != TerminalStreamVersion {
		return TerminalStreamFrame{}, fmt.Errorf("termframe: invalid magic/version 0x%02x/%d", b[0], b[1])
	}
	op := TerminalStreamOpcode(b[2])
	if op < OpOutput || op > OpSetOutputCadence {
		return TerminalStreamFrame{}, fmt.Errorf("termframe: unknown opcode %d", op)
	}
	streamID := binary.LittleEndian.Uint32(b[4:8])
	seqHigh := uint64(binary.LittleEndian.Uint32(b[8:12]))
	seqLow := uint64(binary.LittleEndian.Uint32(b[12:16]))
	payload := make([]byte, len(b)-TerminalHeaderBytes)
	copy(payload, b[TerminalHeaderBytes:])
	return TerminalStreamFrame{
		Opcode:   op,
		StreamID: streamID,
		Seq:      (seqHigh << 32) | seqLow,
		Payload:  payload,
	}, nil
}

type OutputSpanPayload struct {
	Data        string `json:"data"`
	RawLength   int    `json:"rawLength"`
	Transformed bool   `json:"transformed,omitempty"`
}

func DecodeOutputSpan(payload []byte) (OutputSpanPayload, error) {
	var p OutputSpanPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return OutputSpanPayload{}, fmt.Errorf("termframe: decode OutputSpan: %w", err)
	}
	return p, nil
}

type SnapshotStartPayload struct {
	Kind                  string `json:"kind,omitempty"`
	Cols                  int    `json:"cols"`
	Rows                  int    `json:"rows"`
	DisplayMode           string `json:"displayMode,omitempty"`
	Reason                string `json:"reason,omitempty"`
	Seq                   uint64 `json:"seq,omitempty"`
	Cwd                   string `json:"cwd,omitempty"`
	Truncated             bool   `json:"truncated,omitempty"`
	TruncatedByByteBudget bool   `json:"truncatedByByteBudget,omitempty"`
	ScrollbackRows        *int   `json:"scrollbackRows,omitempty"`
	KittyKeyboardFlags    int    `json:"kittyKeyboardFlags,omitempty"`
	AlternateScreen       bool   `json:"alternateScreen,omitempty"`
	LastTitle             string `json:"lastTitle,omitempty"`
	Unavailable           string `json:"unavailable,omitempty"`
	// RawReplay marks a snapshot assembled from the program's original output
	// bytes rather than a renderer reconstruction. It is additive metadata:
	// old clients ignore it and continue to consume the same ANSI stream.
	RawReplay bool `json:"rawReplay,omitempty"`
}

type ResizedPayload struct {
	Cols        int    `json:"cols"`
	Rows        int    `json:"rows"`
	DisplayMode string `json:"displayMode,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Seq         uint64 `json:"seq,omitempty"`
}

type MultiplexClient struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type ViewportSize struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

type MultiplexStreamCapabilities struct {
	AckOutput             int `json:"ackOutput,omitempty"`
	DesktopViewportClaims int `json:"desktopViewportClaims,omitempty"`
	OutputPause           int `json:"outputPause,omitempty"`
	OutputPauseDropNotice int `json:"outputPauseDropNotice,omitempty"`
	WriteUnavailable      int `json:"writeUnavailable,omitempty"`
	InputAck              int `json:"inputAck,omitempty"`
	OutputCadence         int `json:"outputCadence,omitempty"`
}

type MultiplexSubscribePayload struct {
	Terminal       string                       `json:"terminal"`
	StreamID       uint32                       `json:"streamId"`
	Client         *MultiplexClient             `json:"client,omitempty"`
	Viewport       *ViewportSize                `json:"viewport,omitempty"`
	Capabilities   *MultiplexStreamCapabilities `json:"capabilities,omitempty"`
	OutputCadence  string                       `json:"outputCadence,omitempty"`
	InputSessionID string                       `json:"inputSessionId,omitempty"`
}

func DefaultDesktopMultiplexCapabilities() *MultiplexStreamCapabilities {
	return &MultiplexStreamCapabilities{
		AckOutput:             1,
		DesktopViewportClaims: 1,
		OutputPause:           1,
		OutputPauseDropNotice: 1,
		WriteUnavailable:      1,
		InputAck:              1,
		OutputCadence:         1,
	}
}

type InputAckKind string

const (
	InputAckApplied         InputAckKind = "applied"
	InputAckDeliveryUnknown InputAckKind = "delivery-unknown"
	InputAckResend          InputAckKind = "resend"
)

func DecodeInputAck(payload []byte) InputAckKind {
	if len(payload) == 0 {
		return InputAckApplied
	}
	switch payload[0] {
	case 2:
		return InputAckResend
	case 1:
		return InputAckDeliveryUnknown
	default:
		return InputAckApplied
	}
}

// TerminalFrameHandler receives decoded binary frames for one multiplexed terminal stream.
type TerminalFrameHandler func(frame TerminalStreamFrame)

type MultiplexDriverInfo struct {
	Kind     string `json:"kind"`
	ClientID string `json:"clientId,omitempty"`
}

// MultiplexResubscribing is a local event sent before replaying a stream on a new transport.
const MultiplexResubscribing = "resubscribing"

type MultiplexStreamEvent struct {
	Type     string               `json:"type"`
	StreamID uint32               `json:"streamId,omitempty"`
	Mode     string               `json:"mode,omitempty"`
	Cols     int                  `json:"cols,omitempty"`
	Rows     int                  `json:"rows,omitempty"`
	Driver   *MultiplexDriverInfo `json:"driver,omitempty"`
}

// TerminalEventHandler receives JSON control events (fit-override-changed, driver-changed) on terminal.multiplex.
type TerminalEventHandler func(ev MultiplexStreamEvent)

type muxSubscription struct {
	streamID     uint32
	req          MultiplexSubscribePayload
	handler      TerminalFrameHandler
	eventHandler TerminalEventHandler

	subscribeMu sync.Mutex
	writerDone  <-chan struct{}
}

// TerminalMultiplexer coordinates Orca's `terminal.multiplex` binary stream channel
// over an E2EE v2 WSClient, automatically opening `terminal.multiplex` and replaying
// active stream subscriptions on reconnect.
type TerminalMultiplexer struct {
	ws       *WSClient
	clientID string

	mu        sync.RWMutex
	started   bool
	readyCh   chan struct{}
	readyErr  error
	streams   map[uint32]*muxSubscription
	cancelMux context.CancelFunc

	nextID atomic.Uint32
}

func NewTerminalMultiplexer(ws *WSClient, clientID string) *TerminalMultiplexer {
	if clientID == "" {
		clientID = "gorca-desktop"
	}
	m := &TerminalMultiplexer{
		ws:       ws,
		clientID: clientID,
		streams:  make(map[uint32]*muxSubscription),
	}
	ws.SetBinaryHandler(m.handleBinary)
	return m
}

// EnsureStarted opens the `terminal.multiplex` streaming RPC if not already active.
// Concurrent callers wait on the same readyCh so none send OpSubscribe before "ready".
func (m *TerminalMultiplexer) EnsureStarted(ctx context.Context) error {
	m.mu.Lock()
	if m.started && m.readyCh != nil {
		ch := m.readyCh
		m.mu.Unlock()
		return m.waitReady(ctx, ch)
	}
	readyCh := make(chan struct{})
	m.started = true
	m.readyCh = readyCh
	m.readyErr = nil
	m.mu.Unlock()

	subCtx, cancel := context.WithCancel(context.Background())
	events, err := m.ws.Subscribe(subCtx, "terminal.multiplex", map[string]any{})
	if err != nil {
		cancel()
		m.mu.Lock()
		m.started = false
		m.readyErr = err
		m.readyCh = nil
		m.mu.Unlock()
		close(readyCh)
		return err
	}

	go func() {
		readySignaled := false
		defer func() {
			m.mu.Lock()
			m.started = false
			if !readySignaled {
				m.readyErr = errors.New("terminal.multiplex stream closed before ready")
				m.readyCh = nil
				close(readyCh)
			}
			m.mu.Unlock()
		}()
		for raw := range events {
			var ev MultiplexStreamEvent
			if json.Unmarshal(raw, &ev) != nil {
				continue
			}
			switch ev.Type {
			case "ready":
				if !readySignaled {
					readySignaled = true
					close(readyCh)
				} else {
					// Reconnected! Replay all active stream subscriptions.
					m.replayAll()
				}
			case "fit-override-changed", "driver-changed":
				if ev.StreamID != 0 {
					m.mu.RLock()
					sub := m.streams[ev.StreamID]
					m.mu.RUnlock()
					if sub != nil && sub.eventHandler != nil {
						sub.eventHandler(ev)
					}
				}
			}
		}
	}()

	m.mu.Lock()
	m.cancelMux = cancel
	m.mu.Unlock()

	return m.waitReady(ctx, readyCh)
}

func (m *TerminalMultiplexer) waitReady(ctx context.Context, readyCh <-chan struct{}) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	select {
	case <-readyCh:
		m.mu.RLock()
		err := m.readyErr
		m.mu.RUnlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *TerminalMultiplexer) Close() {
	m.mu.Lock()
	cancel := m.cancelMux
	m.cancelMux = nil
	m.started = false
	m.streams = make(map[uint32]*muxSubscription)
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Subscribe attaches to a terminal handle via opcode 9 Subscribe on control streamId=0.
func (m *TerminalMultiplexer) Subscribe(
	ctx context.Context,
	terminalHandle string,
	cols, rows int,
	inputSessionID string,
	handler TerminalFrameHandler,
) (uint32, error) {
	return m.SubscribeWithEvents(ctx, terminalHandle, cols, rows, inputSessionID, handler, nil)
}

// SubscribeWithEvents attaches to a terminal handle and delivers both binary frames and JSON fit/driver events.
func (m *TerminalMultiplexer) SubscribeWithEvents(
	ctx context.Context,
	terminalHandle string,
	cols, rows int,
	inputSessionID string,
	handler TerminalFrameHandler,
	eventHandler TerminalEventHandler,
) (uint32, error) {
	if err := m.EnsureStarted(ctx); err != nil {
		return 0, err
	}
	streamID := m.nextID.Add(1)
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	// The host deduplicates by PTY and input session. A new pane restarts
	// its sequence at 1; only a reconnect of this subscription reuses its ID.
	if inputSessionID == "" {
		inputSessionID = rand.Text()
	}
	req := MultiplexSubscribePayload{
		Terminal:       terminalHandle,
		StreamID:       streamID,
		Client:         &MultiplexClient{ID: m.clientID, Type: "desktop"},
		Viewport:       &ViewportSize{Cols: cols, Rows: rows},
		Capabilities:   DefaultDesktopMultiplexCapabilities(),
		OutputCadence:  "focused",
		InputSessionID: inputSessionID,
	}
	sub := &muxSubscription{
		streamID:     streamID,
		req:          req,
		handler:      handler,
		eventHandler: eventHandler,
	}
	m.mu.Lock()
	m.streams[streamID] = sub
	m.mu.Unlock()

	if err := m.sendSubscribe(sub); err != nil {
		m.mu.Lock()
		delete(m.streams, streamID)
		m.mu.Unlock()
		return 0, err
	}
	return streamID, nil
}

func (m *TerminalMultiplexer) sendSubscribe(sub *muxSubscription) error {
	payload, err := json.Marshal(sub.req)
	if err != nil {
		return err
	}
	frame := EncodeTerminalStreamFrame(TerminalStreamFrame{Opcode: OpSubscribe, Payload: payload})
	sub.subscribeMu.Lock()
	defer sub.subscribeMu.Unlock()
	done, err := m.ws.enqueueWrite(m.ws.ctx, wsWriteItem{isBinary: true, binary: frame})
	if err == nil {
		sub.writerDone = done
	}
	return err
}

func (m *TerminalMultiplexer) replayAll() {
	m.mu.RLock()
	subs := make([]*muxSubscription, 0, len(m.streams))
	for _, s := range m.streams {
		subs = append(subs, s)
	}
	m.mu.RUnlock()
	for _, sub := range subs {
		if sub.eventHandler != nil {
			sub.eventHandler(MultiplexStreamEvent{Type: MultiplexResubscribing, StreamID: sub.streamID})
		}
		_ = m.sendSubscribe(sub)
	}
}

func (m *TerminalMultiplexer) Unsubscribe(streamID uint32) error {
	m.mu.Lock()
	delete(m.streams, streamID)
	m.mu.Unlock()
	return m.ws.SendBinary(EncodeTerminalStreamFrame(TerminalStreamFrame{
		Opcode:   OpUnsubscribe,
		StreamID: streamID,
	}))
}

func (m *TerminalMultiplexer) SendInput(streamID uint32, seq uint64, data []byte) error {
	m.mu.RLock()
	sub := m.streams[streamID]
	m.mu.RUnlock()
	if sub == nil {
		return errors.New("terminal stream not subscribed")
	}
	sub.subscribeMu.Lock()
	done := sub.writerDone
	sub.subscribeMu.Unlock()
	frame := EncodeTerminalStreamFrame(TerminalStreamFrame{
		Opcode:   OpInput,
		StreamID: streamID,
		Seq:      seq,
		Payload:  data,
	})
	_, err := m.ws.enqueueWrite(m.ws.ctx, wsWriteItem{isBinary: true, binary: frame, requiredWriter: done})
	return err
}

func (m *TerminalMultiplexer) SendResize(streamID uint32, cols, rows int) error {
	payload, _ := json.Marshal(ViewportSize{Cols: cols, Rows: rows})
	return m.ws.SendBinary(EncodeTerminalStreamFrame(TerminalStreamFrame{
		Opcode:   OpResize,
		StreamID: streamID,
		Payload:  payload,
	}))
}

func (m *TerminalMultiplexer) SendClaimViewport(streamID uint32, cols, rows int) error {
	payload, _ := json.Marshal(ViewportSize{Cols: cols, Rows: rows})
	return m.ws.SendBinary(EncodeTerminalStreamFrame(TerminalStreamFrame{
		Opcode:   OpClaimViewport,
		StreamID: streamID,
		Payload:  payload,
	}))
}

func (m *TerminalMultiplexer) SendAck(streamID uint32, bytes int) error {
	payload, _ := json.Marshal(struct {
		Bytes int `json:"bytes"`
	}{Bytes: bytes})
	return m.ws.SendBinary(EncodeTerminalStreamFrame(TerminalStreamFrame{
		Opcode:   OpAck,
		StreamID: streamID,
		Payload:  payload,
	}))
}

func (m *TerminalMultiplexer) SendSetOutputPaused(streamID uint32, paused bool) error {
	payload, _ := json.Marshal(struct {
		Paused bool `json:"paused"`
	}{Paused: paused})
	return m.ws.SendBinary(EncodeTerminalStreamFrame(TerminalStreamFrame{
		Opcode:   OpSetOutputPaused,
		StreamID: streamID,
		Payload:  payload,
	}))
}

func (m *TerminalMultiplexer) SendSnapshotRequest(streamID uint32, requestID int) error {
	payload, _ := json.Marshal(struct {
		RequestID int `json:"requestId,omitempty"`
	}{RequestID: requestID})
	return m.ws.SendBinary(EncodeTerminalStreamFrame(TerminalStreamFrame{
		Opcode:   OpSnapshotRequest,
		StreamID: streamID,
		Payload:  payload,
	}))
}

func (m *TerminalMultiplexer) handleBinary(raw []byte) {
	frame, err := DecodeTerminalStreamFrame(raw)
	if err != nil {
		return
	}
	m.mu.RLock()
	sub := m.streams[frame.StreamID]
	m.mu.RUnlock()
	if sub != nil && sub.handler != nil {
		sub.handler(frame)
	}
}
