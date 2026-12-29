package orcarpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

const (
	wsReadLimitBytes     = 32 * 1024 * 1024 // 32 MiB (supports large snapshots & diff payloads)
	wsWriteQueueSize     = 512
	wsHeartbeatPeriod    = 15 * time.Second
	wsReconnectMinWait   = 250 * time.Millisecond
	wsReconnectMaxWait   = 5 * time.Second
	wsCustomSetupTimeout = 15 * time.Second
	// wsStallThreshold is how long a frame may wait for, or spend in, a write before it is logged.
	wsStallThreshold = 200 * time.Millisecond
)

type WSClientConfig struct {
	HTTPClient         *http.Client
	Endpoint           string
	ResolveEndpoint    func() string
	DeviceToken        string
	PinnedDesktopPub   []byte
	ClientCapabilities []string
	DisableReconnect   bool
	ConnectTimeout     time.Duration
	TextHandler        func(string)
	OnConnected        func()
	OnDisconnected     func(err error)
	Logger             func(format string, args ...any)
	// Reauthorize issues a fresh credential when the runtime rejects the current one while
	// reconnecting, for example after the runtime took over another host's identity and devices.
	Reauthorize func(ctx context.Context) (deviceToken string, pinnedDesktopPub []byte, err error)
}

type wsWriteItem struct {
	isBinary bool
	text     string
	binary   []byte
	errCh    chan error
	callCtx  context.Context // checked before sealing
	queuedAt time.Time       // set when stalls are logged
	// Terminal input must follow its subscribe on the same writer.
	requiredWriter <-chan struct{}
}

type wsPendingCall struct {
	ch chan Response
}

type wsStreamSub struct {
	id     string
	method string
	params any
	events chan json.RawMessage
	ctx    context.Context
	cancel context.CancelFunc
	// lossless ends the stream when its reader falls a full buffer behind,
	// where other streams skip the frame.
	lossless bool
}

// WSClient implements Orca's single-mode E2EE v2 (aes-256-gcm) WebSocket transport.
// A single dedicated writer goroutine owns sealing + ws.Write so text RPCs and
// binary terminal frames strictly preserve the shared monotonic counter.
type WSClient struct {
	cfg WSClientConfig

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.RWMutex
	connected bool
	writeCh   chan wsWriteItem
	// writeDone closes when the writer of writeCh stops; a request still
	// queued then is never written.
	writeDone     <-chan struct{}
	conn          *websocket.Conn
	pending       map[string]*wsPendingCall
	subs          map[string]*wsStreamSub
	binaryHandler func([]byte)
	connEpoch     uint64
	connectedAt   time.Time

	reqSeq        atomic.Uint64
	legacyCipher  atomic.Bool
	lastRuntimeID atomic.Value // string

	// stalls logs slow heartbeats, calls and writes through cfg.Logger; nil without a Logger.
	stalls *StallLog
}

func NewWSClient(cfg WSClientConfig) *WSClient {
	if len(cfg.ClientCapabilities) == 0 {
		cfg.ClientCapabilities = WebRuntimeClientCapabilities
	}
	logStalls := cfg.Logger != nil
	if cfg.Logger == nil {
		cfg.Logger = func(string, ...any) {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &WSClient{
		cfg:     cfg,
		ctx:     ctx,
		cancel:  cancel,
		pending: make(map[string]*wsPendingCall),
		subs:    make(map[string]*wsStreamSub),
	}
	if logStalls {
		host := cfg.Endpoint
		if u, err := url.Parse(cfg.Endpoint); err == nil && u.Host != "" {
			host = u.Host
		}
		c.stalls = NewStallLog(func(kind string, s StallSummary) {
			c.cfg.Logger("orcarpc/ws: stall kind=%s endpoint=%s count=%d maxMs=%d totalMs=%d windowMs=%d detail=%q",
				kind, host, s.Count, s.Max.Milliseconds(), s.Total.Milliseconds(), s.Window.Milliseconds(), s.Detail)
		})
	}
	return c
}

func (c *WSClient) SetBinaryHandler(fn func([]byte)) {
	c.mu.Lock()
	c.binaryHandler = fn
	c.mu.Unlock()
}

// Connect dials the WebSocket, completes the E2EE v2 handshake + e2ee_auth, and starts
// background reader, single-writer, heartbeat, and reconnect loops.
func (c *WSClient) Connect(ctx context.Context) error {
	if err := c.dialAndStart(ctx); err != nil {
		return err
	}
	return nil
}

func (c *WSClient) IsConnected() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.connected
}

func (c *WSClient) Close() error {
	c.cancel()
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.connected = false
	for id, p := range c.pending {
		close(p.ch)
		delete(c.pending, id)
	}
	for id := range c.subs {
		c.removeSubscriptionLocked(id)
	}
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "client closing")
	}
	c.wg.Wait()
	return nil
}

func (c *WSClient) dialAndHandshake(ctx context.Context, legacyCipher bool) (*websocket.Conn, *ClientE2EEV2Session, error) {
	endpoint := c.cfg.Endpoint
	if c.cfg.ResolveEndpoint != nil {
		if dynamicEP := strings.TrimSpace(c.cfg.ResolveEndpoint()); dynamicEP != "" {
			endpoint = dynamicEP
		}
	}
	var dialOptions *websocket.DialOptions
	if c.cfg.HTTPClient != nil {
		dialOptions = &websocket.DialOptions{HTTPClient: c.cfg.HTTPClient}
	}
	conn, _, err := websocket.Dial(ctx, endpoint, dialOptions)
	if err != nil {
		return nil, nil, fmt.Errorf("orcarpc/ws: dial %s: %w", endpoint, err)
	}
	conn.SetReadLimit(wsReadLimitBytes)

	var (
		sess  *ClientE2EEV2Session
		hello E2EEV2Hello
	)
	if legacyCipher {
		sess, hello, err = NewLegacyClientE2EEV2Session("direct", "")
	} else {
		sess, hello, err = NewClientE2EEV2Session("direct", "")
	}
	if err != nil {
		_ = conn.CloseNow()
		return nil, nil, err
	}
	helloBytes, err := json.Marshal(hello)
	if err != nil {
		_ = conn.CloseNow()
		return nil, nil, err
	}
	if err := conn.Write(ctx, websocket.MessageText, helloBytes); err != nil {
		_ = conn.CloseNow()
		return nil, nil, fmt.Errorf("orcarpc/ws: write e2ee_hello: %w", err)
	}

	msgType, readyBytes, err := conn.Read(ctx)
	if err != nil {
		_ = conn.CloseNow()
		return nil, nil, fmt.Errorf("orcarpc/ws: read e2ee_ready: %w", err)
	}
	if msgType != websocket.MessageText {
		_ = conn.CloseNow()
		return nil, nil, errors.New("orcarpc/ws: expected text frame for e2ee_ready")
	}
	var ready E2EEV2Ready
	if err := json.Unmarshal(readyBytes, &ready); err != nil {
		_ = conn.CloseNow()
		return nil, nil, fmt.Errorf("orcarpc/ws: decode e2ee_ready: %w", err)
	}
	_, pinnedPub := c.credentials()
	if err := sess.CompleteHandshake(ready, pinnedPub); err != nil {
		_ = conn.CloseNow()
		return nil, nil, err
	}
	return conn, sess, nil
}

func (c *WSClient) LastMetaRuntimeID() string {
	v, _ := c.lastRuntimeID.Load().(string)
	return v
}

func (c *WSClient) dialAndStart(ctx context.Context) error {
	if c.cfg.ConnectTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.cfg.ConnectTimeout)
		defer cancel()
	} else if c.cfg.HTTPClient != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, wsCustomSetupTimeout)
		defer cancel()
	}
	useLegacy := c.legacyCipher.Load()
	conn, sess, err := c.dialAndHandshake(ctx, useLegacy)
	if err != nil && !useLegacy && strings.Contains(err.Error(), "Invalid e2ee_hello") {
		// Attached to an older Orca runtime before AES-256-GCM cipher negotiation (#54101):
		// fall back to legacy E2EE v2 (xsalsa20-poly1305, no `capabilities.ciphers`).
		conn, sess, err = c.dialAndHandshake(ctx, true)
		if err == nil {
			c.legacyCipher.Store(true)
		}
	}
	if err != nil {
		return err
	}

	// Counter 0 client -> server: encrypted e2ee_auth
	deviceToken, _ := c.credentials()
	authMsg := E2EEV2Auth{
		Type:               "e2ee_auth",
		V:                  2,
		TranscriptHashB64:  sess.TranscriptHashB64(),
		DeviceToken:        deviceToken,
		ClientCapabilities: c.cfg.ClientCapabilities,
	}
	authJSON, err := json.Marshal(authMsg)
	if err != nil {
		_ = conn.CloseNow()
		return err
	}
	sealedAuth, err := sess.SealText(string(authJSON))
	if err != nil {
		_ = conn.CloseNow()
		return err
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte(sealedAuth)); err != nil {
		_ = conn.CloseNow()
		return fmt.Errorf("orcarpc/ws: write e2ee_auth: %w", err)
	}

	// Counter 0 server -> client: encrypted e2ee_authenticated (or e2ee_error)
	msgType, authRespBytes, err := conn.Read(ctx)
	if err != nil {
		_ = conn.CloseNow()
		return fmt.Errorf("orcarpc/ws: read e2ee_authenticated: %w", err)
	}
	if msgType != websocket.MessageText {
		_ = conn.CloseNow()
		return errors.New("orcarpc/ws: expected text frame for e2ee_authenticated")
	}
	authRespPlain, err := sess.OpenText(string(authRespBytes))
	if err != nil {
		_ = conn.CloseNow()
		return fmt.Errorf("orcarpc/ws: decrypt e2ee_authenticated: %w", err)
	}
	var authResp struct {
		Type              string    `json:"type"`
		V                 int       `json:"v"`
		TranscriptHashB64 string    `json:"transcriptHashB64"`
		Error             *RPCError `json:"error,omitempty"`
	}
	if err := json.Unmarshal([]byte(authRespPlain), &authResp); err != nil {
		_ = conn.CloseNow()
		return fmt.Errorf("orcarpc/ws: decode e2ee_authenticated: %w", err)
	}
	if authResp.Type != "e2ee_authenticated" {
		_ = conn.CloseNow()
		if authResp.Error != nil {
			return fmt.Errorf("orcarpc/ws: e2ee auth rejected (%s)", authResp.Error.Code)
		}
		return fmt.Errorf("orcarpc/ws: unexpected auth response type %q", authResp.Type)
	}
	if authResp.TranscriptHashB64 != "" && authResp.TranscriptHashB64 != sess.TranscriptHashB64() {
		_ = conn.CloseNow()
		return errors.New("orcarpc/ws: transcriptHashB64 mismatch in e2ee_authenticated")
	}

	return c.startConnection(conn, sess, wsHeartbeatPeriod)
}

func (c *WSClient) startConnection(conn *websocket.Conn, sess *ClientE2EEV2Session, heartbeatPeriod time.Duration) error {
	writeCh := make(chan wsWriteItem, wsWriteQueueSize)
	connCtx, connCancel := context.WithCancel(c.ctx)

	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		connCancel()
		_ = conn.CloseNow()
		return c.ctx.Err()
	}
	c.conn = conn
	c.writeCh = writeCh
	c.writeDone = connCtx.Done()
	c.connected = true
	c.connectedAt = time.Now()
	c.connEpoch++
	epoch := c.connEpoch
	c.wg.Add(3)
	c.mu.Unlock()

	// Single serialized writer goroutine: guarantees monotonic E2EE v2 counter across text & binary!
	go func() {
		defer c.wg.Done()
		c.writerLoop(connCtx, conn, sess, writeCh)
	}()

	// Ping waits for a pong. Control frames don't use the E2EE counter, so
	// keep that wait off the single writer shared by RPCs and terminal input.
	go func() {
		defer c.wg.Done()
		ticker := time.NewTicker(heartbeatPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-ticker.C:
				c.stalls.Flush(false)
				pctx, cancel := context.WithTimeout(connCtx, 5*time.Second)
				started := time.Now()
				err := conn.Ping(pctx)
				cancel()
				rtt := time.Since(started)
				if err != nil {
					c.cfg.Logger("orcarpc/ws: heartbeat failed after %dms: %v; reconnecting", rtt.Milliseconds(), err)
					_ = conn.CloseNow()
					return
				}
				if rtt >= time.Second {
					c.stalls.Observe("ping", rtt, "")
				}
			}
		}
	}()

	// Reader + auto-reconnect supervisor goroutine.
	go func() {
		defer c.wg.Done()
		defer connCancel()
		c.readerLoop(connCtx, conn, sess, epoch)
	}()

	if c.cfg.OnConnected != nil {
		c.cfg.OnConnected()
	}
	return nil
}

func (c *WSClient) writerLoop(ctx context.Context, conn *websocket.Conn, sess *ClientE2EEV2Session, writeCh <-chan wsWriteItem) {
	var (
		sealDst     []byte
		sealScratch []byte
	)
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-writeCh:
			// Don't execute an expired action after the queue drains. Once
			// sealed, the frame must be sent to preserve counter ordering.
			if item.callCtx != nil && item.callCtx.Err() != nil {
				continue
			}
			if c.stalls != nil {
				if wait := time.Since(item.queuedAt); wait >= wsStallThreshold {
					c.stalls.Observe("send_queue", wait, fmt.Sprintf("%d queued", len(writeCh)))
				}
			}
			var err error
			writeStarted := time.Now()
			var size int
			if item.isBinary {
				var sealed []byte
				sealed, sealScratch, err = sess.SealBinaryInto(sealDst, sealScratch, item.binary)
				if err == nil {
					if cap(sealed) > cap(sealDst) {
						sealDst = sealed
					}
					size = len(sealed)
					err = conn.Write(ctx, websocket.MessageBinary, sealed)
				}
			} else {
				var sealed string
				sealed, err = sess.SealText(item.text)
				if err == nil {
					size = len(sealed)
					err = conn.Write(ctx, websocket.MessageText, []byte(sealed))
				}
			}
			if d := time.Since(writeStarted); c.stalls != nil && d >= wsStallThreshold {
				c.stalls.Observe("write", d, fmt.Sprintf("%dB", size))
			}
			if item.errCh != nil {
				item.errCh <- err
			}
			if err != nil {
				_ = conn.CloseNow()
				return
			}
		}
	}
}

func (c *WSClient) readerLoop(ctx context.Context, conn *websocket.Conn, sess *ClientE2EEV2Session, epoch uint64) {
	var (
		readErr     error
		openScratch []byte
	)
	for {
		msgType, data, err := conn.Read(ctx)
		if err != nil {
			readErr = err
			break
		}
		if msgType == websocket.MessageBinary {
			var pt []byte
			pt, openScratch, err = sess.OpenBinaryWithScratch(openScratch, data)
			if err != nil {
				readErr = err
				break
			}
			if kind, inflated, isCompressed, cErr := InflateCompressedFrame(pt); isCompressed {
				if cErr != nil {
					readErr = cErr
					break
				}
				if kind == CompressedKindText {
					c.dispatchText(string(inflated))
					continue
				}
				pt = inflated
			}
			c.mu.RLock()
			bh := c.binaryHandler
			c.mu.RUnlock()
			if bh != nil {
				bh(pt)
			}
			continue
		}
		if msgType == websocket.MessageText {
			pt, err := sess.OpenText(string(data))
			if err != nil {
				readErr = err
				break
			}
			c.dispatchText(pt)
		}
	}

	_ = conn.CloseNow()
	c.stalls.Flush(true)
	c.mu.Lock()
	if c.ctx.Err() == nil && c.connEpoch == epoch {
		c.cfg.Logger("orcarpc/ws: connection lost after %s: %v", time.Since(c.connectedAt).Round(time.Second), readErr)
	}
	if c.connEpoch == epoch {
		c.connected = false
		c.conn = nil
		// Fail any in-flight unary calls so callers don't hang across disconnects.
		for id, p := range c.pending {
			p.ch <- Response{
				ID:    id,
				OK:    false,
				Error: &RPCError{Code: "disconnected", Message: "websocket disconnected"},
			}
			delete(c.pending, id)
		}
	}
	c.mu.Unlock()

	if c.cfg.OnDisconnected != nil && c.ctx.Err() == nil {
		c.cfg.OnDisconnected(readErr)
	}

	// Auto-reconnect with exponential backoff unless client was closed or DisableReconnect is set.
	c.mu.Lock()
	canReconnect := c.ctx.Err() == nil && !c.cfg.DisableReconnect
	if canReconnect {
		c.wg.Add(1)
	}
	c.mu.Unlock()
	if canReconnect {
		go func() {
			defer c.wg.Done()
			c.reconnectLoop()
		}()
	}
}

func isPermanentAuthError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return errors.Is(err, errE2EEHostKeyMismatch) ||
		strings.Contains(msg, "device_revoked") ||
		strings.Contains(msg, "unauthorized") ||
		strings.Contains(msg, "bad_proof")
}

// credentials returns the device token and pinned desktop key used for the next handshake.
func (c *WSClient) credentials() (string, []byte) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg.DeviceToken, c.cfg.PinnedDesktopPub
}

// reauthorize swaps in a fresh credential from cfg.Reauthorize. It reports whether one was issued.
func (c *WSClient) reauthorize(cause error) bool {
	if c.cfg.Reauthorize == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	token, pub, err := c.cfg.Reauthorize(ctx)
	if err != nil || token == "" || len(pub) == 0 {
		c.cfg.Logger("orcarpc/ws: credential rejected (%v); re-pairing failed: %v", cause, err)
		return false
	}
	c.mu.Lock()
	c.cfg.DeviceToken, c.cfg.PinnedDesktopPub = token, pub
	c.mu.Unlock()
	c.cfg.Logger("orcarpc/ws: credential rejected (%v); re-paired with the runtime", cause)
	return true
}

func (c *WSClient) reconnectLoop() {
	wait := wsReconnectMinWait
	reauthorized := false
	outageStarted := time.Now()
	for attempt := 1; ; attempt++ {
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(wait):
		}
		if c.IsConnected() {
			return
		}
		dctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
		err := c.dialAndStart(dctx)
		cancel()
		if err == nil {
			c.cfg.Logger("orcarpc/ws: reconnected after %s (%d attempts)", time.Since(outageStarted).Round(time.Millisecond), attempt)
			c.replaySubscriptions()
			return
		}
		if isPermanentAuthError(err) {
			// Re-pair once per outage; a second rejection means the fresh credential is refused too.
			if reauthorized || !c.reauthorize(err) {
				return
			}
			reauthorized = true
			continue
		}
		wait *= 2
		if wait > wsReconnectMaxWait {
			wait = wsReconnectMaxWait
		}
	}
}

func (c *WSClient) replaySubscriptions() {
	c.mu.RLock()
	subs := make([]*wsStreamSub, 0, len(c.subs))
	for _, s := range c.subs {
		if s.ctx.Err() == nil {
			subs = append(subs, s)
		}
	}
	c.mu.RUnlock()
	for _, s := range subs {
		req := Request{
			ID:     s.id,
			Method: s.method,
			Params: s.params,
		}
		b, err := json.Marshal(req)
		if err == nil {
			_, _ = c.enqueueWrite(c.ctx, wsWriteItem{text: string(b), callCtx: s.ctx})
		}
	}
}

func (c *WSClient) dispatchText(plaintext string) {
	var resp Response
	if err := json.Unmarshal([]byte(plaintext), &resp); err != nil {
		return
	}
	if resp.Keepalive || resp.ID == "" {
		return
	}

	c.mu.Lock()
	if p, ok := c.pending[resp.ID]; ok {
		delete(c.pending, resp.ID)
		c.mu.Unlock()
		p.ch <- resp
		return
	}
	sub := c.subs[resp.ID]
	th := c.cfg.TextHandler
	if sub != nil {
		if resp.OK && len(resp.Result) > 0 {
			select {
			case sub.events <- resp.Result:
			default:
				// Never block WS reader loop on a slow subscriber.
				if sub.lossless {
					c.removeSubscriptionLocked(resp.ID)
					c.mu.Unlock()
					return
				}
			}
		}
		if !resp.OK && sub.lossless {
			// Its reader must learn the stream was refused, not just lost.
			reason := &RPCError{Code: "stream_failed", Message: "The host ended the stream"}
			if resp.Error != nil {
				reason = resp.Error
			}
			if end, err := json.Marshal(map[string]any{"type": "end", "error": reason}); err == nil {
				select {
				case sub.events <- end:
				default:
				}
			}
		}
		if !resp.Streaming && (!resp.OK || len(resp.Result) == 0 || isStreamEndResult(resp.Result)) {
			// Stream terminated by server.
			c.removeSubscriptionLocked(resp.ID)
		}
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	if th != nil {
		th(plaintext)
	}
}

func isStreamEndResult(result json.RawMessage) bool {
	var event struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(result, &event) == nil && event.Type == "end"
}

func (c *WSClient) enqueueWrite(ctx context.Context, item wsWriteItem) (<-chan struct{}, error) {
	c.mu.RLock()
	connected := c.connected
	ch := c.writeCh
	done := c.writeDone
	c.mu.RUnlock()
	if !connected || ch == nil {
		return nil, errors.New("orcarpc/ws: not connected")
	}
	if item.requiredWriter != nil && item.requiredWriter != done {
		return nil, errors.New("orcarpc/ws: terminal awaiting resubscription")
	}
	if c.stalls != nil {
		item.queuedAt = time.Now()
	}
	select {
	case ch <- item:
		return done, nil
	case <-done:
		return nil, errors.New("orcarpc/ws: not connected")
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	}
}

// SendRawText enqueues a pre-serialized JSON frame onto the single serialized WS writer goroutine.
func (c *WSClient) SendRawText(text string) error {
	_, err := c.enqueueWrite(c.ctx, wsWriteItem{text: text})
	return err
}

// SendBinary enqueues a binary frame onto the single serialized WS writer goroutine.
func (c *WSClient) SendBinary(payload []byte) error {
	cp := make([]byte, len(payload))
	copy(cp, payload)
	_, err := c.enqueueWrite(c.ctx, wsWriteItem{isBinary: true, binary: cp})
	return err
}

// Call executes an encrypted unary RPC call over the E2EE v2 WebSocket.
func (c *WSClient) Call(ctx context.Context, method string, params any, out any) error {
	return c.CallWithEnvelope(ctx, method, params, OrchestrationEnvelope{}, out)
}

// CallWithEnvelope is Call with orchestration's envelope fields beside the parameters.
func (c *WSClient) CallWithEnvelope(ctx context.Context, method string, params any, env OrchestrationEnvelope, out any) error {
	id := fmt.Sprintf("ws-%d", c.reqSeq.Add(1))
	req := Request{
		ID:                    id,
		Method:                method,
		Params:                params,
		OrchestrationEnvelope: env,
	}
	b, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("orcarpc/ws: marshal %s: %w", method, err)
	}
	started := time.Now()

	p := &wsPendingCall{ch: make(chan Response, 1)}
	c.mu.Lock()
	if !c.connected {
		c.mu.Unlock()
		return errors.New("orcarpc/ws: not connected")
	}
	c.pending[id] = p
	c.mu.Unlock()

	errCh := make(chan error, 1)
	writeDone, err := c.enqueueWrite(ctx, wsWriteItem{text: string(b), errCh: errCh, callCtx: ctx})
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	// The writer may stop (disconnect, failed ping, Close) with this request
	// still queued; it then never reports back, so wait on its end and on
	// the caller too.
	var werr error
	select {
	case werr = <-errCh:
	case <-writeDone:
		werr = errors.New("connection lost before the request was sent")
	case <-ctx.Done():
		werr = ctx.Err()
	}
	if werr != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("orcarpc/ws: send %s: %w", method, werr)
	}

	select {
	case resp, ok := <-p.ch:
		if !ok {
			return errors.New("orcarpc/ws: client closed")
		}
		// Methods ending in "wait" hold their reply on purpose.
		if d := time.Since(started); c.stalls != nil && d >= time.Second && !strings.HasSuffix(strings.ToLower(method), "wait") {
			c.stalls.Observe("call", d, method)
		}
		if resp.Meta != nil && resp.Meta.RuntimeID != "" {
			c.lastRuntimeID.Store(resp.Meta.RuntimeID)
		}
		if !resp.OK {
			if resp.Error != nil && resp.Error.Code == "reply_staged" && method != "rpc.readStagedReply" {
				env, sErr := c.fetchStagedReply(ctx, id, resp.Error.Data)
				if sErr != nil {
					return sErr
				}
				if env.Meta != nil && env.Meta.RuntimeID != "" {
					c.lastRuntimeID.Store(env.Meta.RuntimeID)
				}
				if !env.OK {
					if env.Error != nil {
						return env.Error
					}
					return fmt.Errorf("orcarpc/ws: staged %s failed", method)
				}
				if out != nil && len(env.Result) > 0 {
					if err := json.Unmarshal(env.Result, out); err != nil {
						return fmt.Errorf("orcarpc/ws: decode staged %s result: %w", method, err)
					}
				}
				return nil
			}
			if resp.Error != nil {
				return resp.Error
			}
			return fmt.Errorf("orcarpc/ws: %s failed", method)
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("orcarpc/ws: decode %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func (c *WSClient) removeSubscriptionLocked(id string) {
	if sub := c.subs[id]; sub != nil {
		delete(c.subs, id)
		sub.cancel()
		close(sub.events)
	}
}

// Subscribe opens a streaming RPC over E2EE v2 WS and returns a channel of raw JSON events.
// Subscriptions automatically replay after WS reconnects until ctx is canceled.
func (c *WSClient) Subscribe(ctx context.Context, method string, params any) (<-chan json.RawMessage, error) {
	sub, err := c.subscribe(ctx, method, params, false)
	if err != nil {
		return nil, err
	}
	return sub.events, nil
}

// SubscribeLossless is Subscribe for a stream whose frames build on one
// another: a reader that falls a full buffer behind gets its channel closed
// instead of a gap, and subscribes again for a fresh start. A host that
// refuses or fails the stream ends it with a frame
// `{"type":"end","error":{code,message}}`. id is the request id the host
// knows the stream by.
func (c *WSClient) SubscribeLossless(ctx context.Context, method string, params any) (id string, events <-chan json.RawMessage, err error) {
	sub, err := c.subscribe(ctx, method, params, true)
	if err != nil {
		return "", nil, err
	}
	return sub.id, sub.events, nil
}

func (c *WSClient) subscribe(ctx context.Context, method string, params any, lossless bool) (*wsStreamSub, error) {
	id := fmt.Sprintf("sub-%d", c.reqSeq.Add(1))
	req := Request{
		ID:     id,
		Method: method,
		Params: params,
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("orcarpc/ws: marshal subscribe %s: %w", method, err)
	}

	subCtx, cancel := context.WithCancel(ctx)
	sub := &wsStreamSub{
		id:       id,
		method:   method,
		params:   params,
		events:   make(chan json.RawMessage, 256),
		ctx:      subCtx,
		cancel:   cancel,
		lossless: lossless,
	}

	c.mu.Lock()
	if !c.connected {
		c.mu.Unlock()
		cancel()
		return nil, errors.New("orcarpc/ws: not connected")
	}
	c.subs[id] = sub
	c.mu.Unlock()

	errCh := make(chan error, 1)
	writeDone, err := c.enqueueWrite(ctx, wsWriteItem{text: string(b), errCh: errCh, callCtx: subCtx})
	if err != nil {
		c.mu.Lock()
		c.removeSubscriptionLocked(id)
		c.mu.Unlock()
		return nil, err
	}
	// A writer that stops before sending never reports back. The
	// subscription stays registered, so the next connection replays it.
	var werr error
	select {
	case werr = <-errCh:
	case <-writeDone:
	case <-ctx.Done():
		werr = ctx.Err()
	}
	if werr != nil {
		c.mu.Lock()
		c.removeSubscriptionLocked(id)
		c.mu.Unlock()
		return nil, fmt.Errorf("orcarpc/ws: send subscribe %s: %w", method, werr)
	}

	go func() {
		<-subCtx.Done()
		c.mu.Lock()
		c.removeSubscriptionLocked(id)
		c.mu.Unlock()
	}()

	return sub, nil
}

// DecodeBase64Key32 validates and decodes a canonical 32-byte base64 key.
func DecodeBase64Key32(b64 string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("expected 32-byte key, got %d", len(b))
	}
	return b, nil
}

func (c *WSClient) fetchStagedReply(ctx context.Context, expectedID string, errData json.RawMessage) (Response, error) {
	var meta struct {
		ReplyID string `json:"replyId"`
		Length  int    `json:"length"`
	}
	if err := json.Unmarshal(errData, &meta); err != nil || meta.ReplyID == "" || meta.Length <= 0 {
		return Response{}, errors.New("orcarpc/ws: malformed reply_staged metadata")
	}
	var sb strings.Builder
	if meta.Length < 64*1024*1024 {
		sb.Grow(meta.Length)
	}
	offset := 0
	for offset < meta.Length {
		var part struct {
			Text string `json:"text"`
		}
		if err := c.Call(ctx, "rpc.readStagedReply", map[string]any{
			"replyId": meta.ReplyID,
			"offset":  offset,
		}, &part); err != nil {
			return Response{}, err
		}
		partUnits := utf16CodeUnitLen(part.Text)
		if partUnits == 0 || offset+partUnits > meta.Length {
			return Response{}, errors.New("orcarpc/ws: invalid staged reply part length")
		}
		sb.WriteString(part.Text)
		offset += partUnits
	}
	var env Response
	if err := json.Unmarshal([]byte(sb.String()), &env); err != nil || env.Keepalive || env.ID != expectedID {
		return Response{}, errors.New("orcarpc/ws: invalid reassembled staged reply envelope")
	}
	return env, nil
}

func utf16CodeUnitLen(s string) int {
	units := 0
	for i := 0; i < len(s); {
		if s[i] < utf8.RuneSelf {
			units++
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
		i += sz
	}
	return units
}
