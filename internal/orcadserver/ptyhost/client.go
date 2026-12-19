package ptyhost

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	maxFrameBytes   = 16 * 1024 * 1024
	binaryFraming   = "binary-v1"
	binaryFramingV2 = "binary-v2"
)

// StreamKind identifies a binary stream frame body.
type StreamKind uint8

const (
	StreamEventFrame  StreamKind = 1
	StreamDataFrame   StreamKind = 2
	StreamDataV2Frame StreamKind = 3
)

// StreamEvent is the common metadata carried by both binary-v1 frame kinds.
// Payload remains JSON because event-specific payloads differ.
type StreamEvent struct {
	Type      string          `json:"type"`
	Event     string          `json:"event"`
	SessionID string          `json:"sessionId"`
	Payload   json.RawMessage `json:"payload"`
}

// StreamFrame is emitted by Events. Data is populated only for StreamDataFrame
// and is owned by the frame, so callers may retain it without copying.
// Seq is populated directly for binary-v2 data frames (0 when legacy binary-v1 JSON metadata carries seq).
type StreamFrame struct {
	Kind  StreamKind
	Seq   uint64
	Event StreamEvent
	Data  []byte
}

// RPCError is an authenticated daemon error response.
type RPCError struct {
	Method  string
	Message string
}

func (e *RPCError) Error() string { return fmt.Sprintf("PTY %s: %s", e.Method, e.Message) }

// Each control socket has ordered NDJSON replies. The gate covers the entire
// request and recovery; mu lets Close interrupt I/O without waiting for it.
type controlLane struct {
	gate   chan struct{}
	mu     sync.Mutex
	conn   net.Conn
	reader *bufio.Scanner
	reqSeq uint64
}

func newControlLane(conn net.Conn) controlLane {
	var reader *bufio.Scanner
	if conn != nil {
		reader = controlScanner(conn)
	}
	return controlLane{gate: make(chan struct{}, 1), conn: conn, reader: reader}
}

// Client owns a stream and two control lanes to the same authenticated worker.
// Open the input socket on first use; inventory-only clients never need it.
type Client struct {
	control     controlLane
	input       controlLane
	stream      net.Conn
	clientID    string
	identity    Identity
	wireVersion int

	endpoint string
	token    string
	peer     orcad.PeerExpectation

	closed      atomic.Bool
	done        chan struct{}
	events      chan StreamFrame
	streamErrMu sync.Mutex
	streamErr   error
	// A managed client is a stable facade over independently owned workers.
	managed  *managedPrimary
	draining *drainingHosts
}

// Dial authenticates a paired protocol-v68 (falling back to v67 for legacy 0.1.0 hosts) control and binary-v2/v1 stream connection to endpoint.
func Dial(ctx context.Context, endpoint, token string) (*Client, error) {
	c, err := DialOptions(ctx, endpoint, token, protocolVersion, binaryFramingV2, orcad.PeerExpectation{})
	if err != nil && strings.Contains(err.Error(), "Protocol version mismatch") {
		return DialOptions(ctx, endpoint, token, 67, binaryFraming, orcad.PeerExpectation{})
	}
	return c, err
}

// DialOptions authenticates a paired control and stream connection with explicit wire version,
// stream framing (e.g. "binary-v1" for live v67, or "" for v65/v67 idle retirement), and OS peer verification.
func DialOptions(ctx context.Context, endpoint, token string, wireVersion int, streamFraming string, expectedPeer orcad.PeerExpectation) (*Client, error) {
	if endpoint == "" || token == "" {
		return nil, errors.New("PTY endpoint and token are required")
	}
	if wireVersion <= 0 {
		wireVersion = protocolVersion
	}
	clientID, err := newClientID()
	if err != nil {
		return nil, fmt.Errorf("create PTY client identity: %w", err)
	}
	control, err := dialEndpoint(ctx, endpoint, expectedPeer)
	if err != nil {
		return nil, fmt.Errorf("dial PTY control endpoint: %w", err)
	}
	identity, _, err := exchangeHello(ctx, control, wireVersion, token, clientID, "control", "")
	if err != nil {
		_ = control.Close()
		return nil, fmt.Errorf("authenticate PTY control endpoint: %w", err)
	}
	// Once control hello succeeded, pin the stream socket to the exact same OS PID and creation time.
	streamPeer := expectedPeer
	if streamPeer.PID <= 0 {
		streamPeer.PID = identity.PID
	}
	if streamPeer.StartedAtMS <= 0 && identity.StartedAtMS > 0 {
		streamPeer.StartedAtMS = int64(math.Round(identity.StartedAtMS))
	}
	stream, err := dialEndpoint(ctx, endpoint, streamPeer)
	if err != nil {
		_ = control.Close()
		return nil, fmt.Errorf("dial PTY stream endpoint: %w", err)
	}
	streamIdentity, acceptedFraming, err := exchangeHello(ctx, stream, wireVersion, token, clientID, "stream", streamFraming)
	if err != nil {
		_ = stream.Close()
		_ = control.Close()
		return nil, fmt.Errorf("authenticate PTY stream endpoint: %w", err)
	}
	if streamFraming == binaryFramingV2 && acceptedFraming == "" {
		// Pre-upgrade v0.2.0 daemon workers decline unknown streamFraming with "" and sink
		// that socket into io.Copy(io.Discard). Close the dead stream socket and redial binary-v1.
		_ = stream.Close()
		stream, err = dialEndpoint(ctx, endpoint, streamPeer)
		if err != nil {
			_ = control.Close()
			return nil, fmt.Errorf("redial PTY binary-v1 stream endpoint: %w", err)
		}
		streamIdentity, acceptedFraming, err = exchangeHello(ctx, stream, wireVersion, token, clientID, "stream", binaryFraming)
		if err != nil {
			_ = stream.Close()
			_ = control.Close()
			return nil, fmt.Errorf("authenticate PTY binary-v1 stream endpoint: %w", err)
		}
		if acceptedFraming != binaryFraming {
			_ = stream.Close()
			_ = control.Close()
			return nil, fmt.Errorf("daemon declined %s stream framing", binaryFraming)
		}
	} else if streamFraming != "" && acceptedFraming != streamFraming {
		_ = stream.Close()
		_ = control.Close()
		return nil, fmt.Errorf("daemon declined %s stream framing", streamFraming)
	}
	if !streamIdentity.SameInstance(identity) {
		_ = stream.Close()
		_ = control.Close()
		return nil, errors.New("PTY control and stream endpoints have different daemon identities")
	}

	c := &Client{
		control: newControlLane(control), input: newControlLane(nil), stream: stream, clientID: clientID, identity: identity,
		endpoint: endpoint, token: token, peer: streamPeer, wireVersion: wireVersion,
		done: make(chan struct{}), events: make(chan StreamFrame, 512),
	}
	if acceptedFraming == binaryFraming || acceptedFraming == binaryFramingV2 {
		go c.readStream()
	} else {
		go c.drainTextStream()
	}
	return c, nil
}

// Identity returns the daemon identity authenticated by both paired connections.
func (c *Client) Identity() Identity {
	if c.managed != nil {
		if current := c.managed.current.Load(); current != nil {
			return current.identity
		}
		return Identity{}
	}
	return c.identity
}

// Events includes output from every adopted terminal, ordered per session.
func (c *Client) Events() <-chan StreamFrame {
	if c.draining != nil {
		return c.draining.events
	}
	return c.events
}

// StreamError returns the terminal stream-reader error after Events closes.
func (c *Client) StreamError() error {
	if c.managed != nil {
		if current := c.managed.current.Load(); current != nil {
			return current.StreamError()
		}
		return nil
	}
	c.streamErrMu.Lock()
	defer c.streamErrMu.Unlock()
	return c.streamErr
}

func controlScanner(conn net.Conn) *bufio.Scanner {
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), maxFrameBytes)
	return scanner
}

// A lost reply leaves the outcome unknown: reconnect only for the next request.
func (c *Client) controlConn(ctx context.Context, lane *controlLane) (net.Conn, error) {
	lane.mu.Lock()
	conn := lane.conn
	lane.mu.Unlock()
	if conn != nil {
		return conn, nil
	}
	conn, err := dialEndpoint(ctx, c.endpoint, c.peer)
	if err != nil {
		return nil, fmt.Errorf("redial PTY control endpoint: %w", err)
	}
	lane.mu.Lock()
	if c.closed.Load() {
		lane.mu.Unlock()
		_ = conn.Close()
		return nil, net.ErrClosed
	}
	lane.conn = conn
	lane.mu.Unlock()

	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	id, _, err := exchangeHello(ctx, conn, c.wireVersion, c.token, c.clientID, "control", "")
	if !stop() {
		_ = lane.close()
		return nil, ctx.Err()
	}
	if err != nil {
		_ = lane.close()
		return nil, fmt.Errorf("reauthenticate PTY control endpoint: %w", err)
	}
	if !id.SameInstance(c.identity) {
		_ = lane.close()
		return nil, errors.New("PTY control endpoint no longer matches the stream daemon")
	}
	lane.reader = controlScanner(conn)
	return conn, nil
}

func (lane *controlLane) close() error {
	lane.mu.Lock()
	conn := lane.conn
	lane.conn = nil
	lane.mu.Unlock()
	if conn != nil {
		return conn.Close()
	}
	return nil
}

// defaultCallTimeout bounds a PTY call whose context has no deadline.
var defaultCallTimeout = 30 * time.Second

// Call sends {id,type,payload} on the control connection and decodes the reply's payload into out.
func (c *Client) Call(ctx context.Context, method string, payload, out any) error {
	if method == "" {
		return errors.New("PTY method is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.managed != nil {
		if method == "listSessions" {
			return c.managed.list(ctx, out)
		}
		if current := c.managed.current.Load(); current != nil {
			return current.Call(ctx, method, payload, out)
		}
		return errPrimaryIdle
	}
	// Every PTY method is a short request/reply. Bound callers that pass no
	// deadline (debounced broadcasts run on a background context): a worker
	// that stops reading would otherwise block the write forever while this
	// call holds its lane and the caller holds the terminals lock, hanging all of
	// orcad's RPCs.
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultCallTimeout)
		defer cancel()
	}
	// A large snapshot or inventory must not queue keystrokes behind its
	// serialization, transfer and decoding. All input still shares one FIFO.
	lane := &c.control
	if method == "write" {
		lane = &c.input
	}
	select {
	case lane.gate <- struct{}{}:
		defer func() { <-lane.gate }()
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return net.ErrClosed
	}
	if c.closed.Load() {
		return net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	conn, err := c.controlConn(ctx, lane)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := setContextDeadline(conn, ctx); err != nil {
		_ = lane.close()
		return err
	}
	matched := false
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer func() {
		// Scanner cannot resume after an I/O error. A partial write, late
		// reply or racing cancellation also makes this socket unsafe to reuse.
		if !stop() || !matched || lane.reader.Err() != nil {
			_ = lane.close()
			lane.reader = nil
			return
		}
		_ = conn.SetDeadline(time.Time{})
	}()

	lane.reqSeq++
	id := fmt.Sprintf("go-%d", lane.reqSeq)
	request := struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Payload any    `json:"payload,omitempty"`
	}{id, method, payload}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return contextOrIOError(ctx, fmt.Errorf("write PTY %s request: %w", method, err))
	}
	if !lane.reader.Scan() {
		if err := lane.reader.Err(); err != nil {
			return contextOrIOError(ctx, fmt.Errorf("read PTY %s response: %w", method, err))
		}
		return contextOrIOError(ctx, io.ErrUnexpectedEOF)
	}
	var response struct {
		ID      string          `json:"id"`
		OK      bool            `json:"ok"`
		Payload json.RawMessage `json:"payload"`
		Error   string          `json:"error"`
	}
	if err := json.Unmarshal(lane.reader.Bytes(), &response); err != nil {
		return fmt.Errorf("decode PTY %s response: %w", method, err)
	}
	if response.ID != id {
		return fmt.Errorf("PTY %s response id mismatch: got %q, want %q", method, response.ID, id)
	}
	matched = true
	if !response.OK {
		return &RPCError{Method: method, Message: response.Error}
	}
	if out != nil && len(response.Payload) != 0 && string(response.Payload) != "null" {
		if err := json.Unmarshal(response.Payload, out); err != nil {
			return fmt.Errorf("decode PTY %s payload: %w", method, err)
		}
	}
	return nil
}

// Close terminates all sockets and closes Events after the reader exits.
func (c *Client) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	close(c.done)
	if c.managed != nil {
		return c.managed.close()
	}
	streamErr := c.stream.Close()
	return errors.Join(c.control.close(), c.input.close(), streamErr)
}

func (c *Client) drainTextStream() {
	defer close(c.events)
	_, _ = io.Copy(io.Discard, c.stream)
}

func (c *Client) readStream() {
	defer close(c.events)
	for {
		frame, err := readBinaryFrame(c.stream)
		if err != nil {
			if !c.closed.Load() {
				c.streamErrMu.Lock()
				c.streamErr = err
				c.streamErrMu.Unlock()
			}
			return
		}
		select {
		case c.events <- frame:
		case <-c.done:
			return
		}
	}
}

func readBinaryFrame(reader io.Reader) (StreamFrame, error) {
	var header [5]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return StreamFrame{}, err
	}
	kind := StreamKind(header[0])
	length := int(uint32(header[1])<<24 | uint32(header[2])<<16 | uint32(header[3])<<8 | uint32(header[4]))
	if length > maxFrameBytes {
		return StreamFrame{}, errors.New("PTY stream frame exceeds 16 MiB")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		return StreamFrame{}, err
	}
	var metadata, data []byte
	switch kind {
	case StreamEventFrame:
		metadata = body
	case StreamDataFrame:
		if len(body) < 2 {
			return StreamFrame{}, errors.New("PTY data frame is missing metadata length")
		}
		metaLen := int(body[0])<<8 | int(body[1])
		if metaLen > len(body)-2 {
			return StreamFrame{}, errors.New("PTY data frame metadata length exceeds frame")
		}
		metadata, data = body[2:2+metaLen], body[2+metaLen:]
	case StreamDataV2Frame:
		if len(body) < 10 {
			return StreamFrame{}, errors.New("PTY binary-v2 data frame is truncated")
		}
		seq := binary.BigEndian.Uint64(body[0:8])
		handleLen := int(binary.BigEndian.Uint16(body[8:10]))
		if 10+handleLen > len(body) {
			return StreamFrame{}, errors.New("PTY binary-v2 handle length exceeds frame")
		}
		handle := string(body[10 : 10+handleLen])
		rawData := body[10+handleLen:]
		return StreamFrame{
			Kind: StreamDataFrame,
			Seq:  seq,
			Event: StreamEvent{
				Type:      "event",
				Event:     "data",
				SessionID: handle,
			},
			Data: rawData,
		}, nil
	default:
		return StreamFrame{}, fmt.Errorf("unknown PTY stream frame kind %d", kind)
	}
	var event StreamEvent
	if err := json.Unmarshal(metadata, &event); err != nil {
		return StreamFrame{}, fmt.Errorf("decode PTY stream metadata: %w", err)
	}
	return StreamFrame{Kind: kind, Event: event, Data: data}, nil
}

func exchangeHello(ctx context.Context, conn net.Conn, wireVersion int, token, clientID, role, framing string) (Identity, string, error) {
	if err := setContextDeadline(conn, ctx); err != nil {
		return Identity{}, "", err
	}
	defer conn.SetDeadline(time.Time{})
	hello := struct {
		Type          string `json:"type"`
		Version       int    `json:"version"`
		Token         string `json:"token"`
		ClientID      string `json:"clientId"`
		Role          string `json:"role"`
		StreamFraming string `json:"streamFraming,omitempty"`
	}{"hello", wireVersion, token, clientID, role, framing}
	if err := json.NewEncoder(conn).Encode(hello); err != nil {
		return Identity{}, "", err
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), controlLineLimit)
	var response struct {
		Type          string   `json:"type"`
		OK            bool     `json:"ok"`
		Error         string   `json:"error"`
		Identity      Identity `json:"daemonIdentity"`
		StreamFraming string   `json:"streamFraming"`
	}
	if err := readControlReply(scanner, &response); err != nil {
		return Identity{}, "", err
	}
	if response.Type != "hello" || !response.OK {
		if response.Error == "" {
			response.Error = "invalid hello response"
		}
		return Identity{}, "", errors.New(response.Error)
	}
	if response.Identity.PID <= 0 || response.Identity.StartedAtMS <= 0 || response.Identity.LaunchNonce == "" {
		return Identity{}, "", errors.New("hello response omitted daemon identity")
	}
	return response.Identity, response.StreamFraming, nil
}

func setContextDeadline(conn net.Conn, ctx context.Context) error {
	if deadline, ok := ctx.Deadline(); ok {
		return conn.SetDeadline(deadline)
	}
	return conn.SetDeadline(time.Time{})
}

func contextOrIOError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

func newClientID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return "gorca-" + hex.EncodeToString(bytes[:]), nil
}
