package paired

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/nacl/secretbox"
)

const (
	handshakeTimeout         = 10 * time.Second
	readLimit                = 32 * 1024 * 1024
	outboundQueueSize        = 256
	controlOutboundQueueSize = 128
	pingHeartbeatEvery       = 15 * time.Second
	maxRetainedScratchBytes  = 256 * 1024
)

var errChPool = sync.Pool{
	New: func() any {
		return make(chan error, 1)
	},
}

type deviceTokenContextKey struct{}

// DeviceTokenFromContext returns the credential authenticated for this WebSocket.
// Dispatchers must authorize requests using this connection-bound value (or PrincipalFromContext)
// rather than any credential-like field supplied in a later RPC envelope.
func DeviceTokenFromContext(ctx context.Context) (string, bool) {
	token, ok := ctx.Value(deviceTokenContextKey{}).(string)
	return token, ok && token != ""
}

// MessageKind identifies the plaintext payload kind carried by an encrypted E2EE frame.
type MessageKind uint8

const (
	MessageText MessageKind = iota + 1
	MessageBinary
)

// Message is one authenticated plaintext frame received from a paired client.
type Message struct {
	Kind    MessageKind
	Payload []byte
}

// StreamDispatch handles authenticated frames. It may retain conn and send
// text or binary frames asynchronously until conn.Context() is canceled.
type StreamDispatch func(context.Context, *Connection, Message) error

type outboundMessage struct {
	kind         MessageKind
	payload      []byte
	compressible bool
	result       chan error
	queuedAt     time.Time
}

// Connection is an authenticated E2EE v2 (or legacy v1) WebSocket connection.
// Its send methods are safe for concurrent use and share one serialized encryption/write stream.
type Connection struct {
	ctx           context.Context
	cancel        context.CancelFunc
	conn          *websocket.Conn
	session       *serverSession
	controlWrites chan outboundMessage
	writes        chan outboundMessage
	done          chan struct{}
	once          sync.Once
	mu            sync.RWMutex
	principal     Principal

	// Diagnostics; diag and stalls are nil when the server has no DiagFunc.
	diag     DiagFunc
	stalls   *orcarpc.StallLog
	source   string
	bytesIn  atomic.Int64
	bytesOut atomic.Int64
}

// Context is canceled when the peer disconnects, is revoked, or the connection is closed.
func (c *Connection) Context() context.Context { return c.ctx }

// Principal returns the connection's authenticated Principal snapshot.
// Grants and ClientCapabilities are capacity-clipped copy-on-write slices.
func (c *Connection) Principal() Principal {
	c.mu.RLock()
	p := c.principal
	c.mu.RUnlock()
	return p
}

// SetClientCapabilities updates the dynamic client capability set (`runtime.clientCapabilities.update`).
func (c *Connection) SetClientCapabilities(caps []string) {
	c.mu.Lock()
	c.principal.ClientCapabilities = clipStrings(caps)
	c.mu.Unlock()
}

// SendText sends one encrypted text frame (automatically gzipping into a `0x7a` binary frame when negotiated & beneficial).
func (c *Connection) SendText(ctx context.Context, payload []byte) error {
	return c.send(ctx, MessageText, payload, true, false, true)
}

// SendBinary sends one encrypted binary frame.
func (c *Connection) SendBinary(ctx context.Context, payload []byte) error {
	return c.send(ctx, MessageBinary, payload, false, false, true)
}

// SendCompressibleBinary sends one encrypted binary frame (eligible for `0x7a` compression when negotiated).
func (c *Connection) SendCompressibleBinary(ctx context.Context, payload []byte) error {
	return c.send(ctx, MessageBinary, payload, true, false, false)
}

// SendCompressibleBinaryOwned sends one encrypted binary frame taking ownership of payload without copying.
// The caller must not mutate payload after calling this method.
func (c *Connection) SendCompressibleBinaryOwned(ctx context.Context, payload []byte) error {
	return c.send(ctx, MessageBinary, payload, true, true, false)
}

func (c *Connection) send(ctx context.Context, kind MessageKind, payload []byte, compressible bool, owned bool, highPriority bool) error {
	if ctx == nil {
		panic("paired: nil send context")
	}
	buf := payload
	if !owned {
		buf = append([]byte(nil), payload...)
	}
	result := errChPool.Get().(chan error)
	message := outboundMessage{kind: kind, payload: buf, compressible: compressible, result: result}
	if c.stalls != nil {
		message.queuedAt = time.Now()
	}
	targetCh := c.writes
	if highPriority && c.controlWrites != nil {
		targetCh = c.controlWrites
	}
	select {
	case targetCh <- message:
	case <-ctx.Done():
		errChPool.Put(result)
		return ctx.Err()
	case <-c.ctx.Done():
		errChPool.Put(result)
		return c.ctx.Err()
	}
	select {
	case err := <-result:
		errChPool.Put(result)
		return err
	case <-ctx.Done():
		// Never return result to errChPool here: runWriter still holds a reference to message.result.
		return ctx.Err()
	case <-c.ctx.Done():
		select {
		case err := <-result:
			errChPool.Put(result)
			return err
		default:
			return c.ctx.Err()
		}
	}
}

func (c *Connection) supportsCompressedFrames() bool {
	if os.Getenv("ORCA_DISABLE_MOBILE_COMPRESSED_FRAMES") == "1" {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return slices.Contains(c.principal.ClientCapabilities, "transport.compressed-frames.v1")
}

func (c *Connection) runWriter() {
	defer close(c.done)
	defer c.cancel()
	var (
		sealDst     []byte
		sealScratch []byte
	)
	for {
		var message outboundMessage
		queue := "control"
		select {
		case <-c.ctx.Done():
			return
		case message = <-c.controlWrites:
		default:
			select {
			case <-c.ctx.Done():
				return
			case message = <-c.controlWrites:
			case message = <-c.writes:
				queue = "bulk"
			}
		}
		if c.stalls != nil {
			if wait := time.Since(message.queuedAt); StallSendQueue.Stalled(wait) {
				c.ObserveStall(StallSendQueue, wait, fmt.Sprintf("%s %dB", queue, len(message.payload)))
			}
		}
		var (
			messageType websocket.MessageType
			frame       []byte
		)
		useCompression := message.compressible && !c.session.legacyV1 && c.supportsCompressedFrames()
		switch message.kind {
		case MessageText:
			if useCompression {
				if deflated, ok := orcarpc.MaybeDeflateCompressedFrame(orcarpc.CompressedKindText, message.payload); ok {
					messageType = websocket.MessageBinary
					frame, sealScratch = c.session.sealBinaryInto(sealDst, sealScratch, deflated)
					if cap(frame) <= maxRetainedScratchBytes {
						sealDst = frame
					}
					break
				}
			}
			messageType = websocket.MessageText
			frame = c.session.sealText(message.payload)
		case MessageBinary:
			if useCompression {
				if deflated, ok := orcarpc.MaybeDeflateCompressedFrame(orcarpc.CompressedKindBinary, message.payload); ok {
					messageType = websocket.MessageBinary
					frame, sealScratch = c.session.sealBinaryInto(sealDst, sealScratch, deflated)
					if cap(frame) <= maxRetainedScratchBytes {
						sealDst = frame
					}
					break
				}
			}
			messageType = websocket.MessageBinary
			frame, sealScratch = c.session.sealBinaryInto(sealDst, sealScratch, message.payload)
			if cap(frame) <= maxRetainedScratchBytes {
				sealDst = frame
			}
		default:
			message.result <- errors.New("paired: unsupported outbound message kind")
			continue
		}
		if cap(sealScratch) > maxRetainedScratchBytes {
			sealScratch = nil
		}
		writeStarted := time.Now()
		err := c.conn.Write(c.ctx, messageType, frame)
		if d := time.Since(writeStarted); c.stalls != nil && StallWrite.Stalled(d) {
			c.ObserveStall(StallWrite, d, fmt.Sprintf("%s %dB", queue, len(frame)))
		}
		c.bytesOut.Add(int64(len(frame)))
		message.result <- err
		if err != nil {
			return
		}
	}
}

func (c *Connection) runHeartbeat() {
	ticker := time.NewTicker(pingHeartbeatEvery)
	defer ticker.Stop()
	missed := 0
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			c.stalls.Flush(false)
			pingCtx, cancel := context.WithTimeout(c.ctx, 12*time.Second)
			started := time.Now()
			err := c.conn.Ping(pingCtx)
			cancel()
			if err != nil {
				missed++
				// A failed ping is reported however quickly it failed.
				c.stalls.Observe(string(StallPing), time.Since(started), fmt.Sprintf("missed %d: %v", missed, err))
				if missed >= 3 {
					c.close()
					return
				}
			} else {
				missed = 0
				c.ObserveStall(StallPing, time.Since(started), "")
			}
		}
	}
}

func (c *Connection) close() {
	c.once.Do(func() {
		c.cancel()
		_ = c.conn.CloseNow()
		<-c.done
	})
}

func (c *Connection) closeUnauthorized() {
	c.once.Do(func() {
		c.cancel()
		_ = c.conn.CloseNow()
		<-c.done
	})
}

// ServerOptions configures a full DeviceRegistry + SourceAdmissionGuard E2EE WebSocket server.
type ServerOptions struct {
	Key         *ecdh.PrivateKey
	KeyFunc     func() *ecdh.PrivateKey
	Registry    *DeviceRegistry
	SourceGuard *SourceAdmissionGuard
	Dispatch    StreamDispatch
	// Diag receives `paired_connection` open/close lines and rate-limited `paired_stall`
	// summaries. Optional.
	Diag DiagFunc
}

// NewWithRegistry serves Orca E2EE v2 (AES-256-GCM + XSalsa20-Poly1305) and Legacy v1 WebSockets
// backed by `DeviceRegistry` (bearer, ticket exchange, and Ed25519 device-key auth; per-frame revalidation;
// immediate stream teardown on revoke; `0x7a` compression; and `PublicSourceRefusal` TCP source admission).
func NewWithRegistry(opts ServerOptions) http.Handler {
	if opts.Key == nil && opts.KeyFunc == nil {
		panic("paired: nil ECDH private key")
	}
	if opts.Registry == nil {
		panic("paired: nil DeviceRegistry")
	}
	if opts.Dispatch == nil {
		panic("paired: nil dispatch callback")
	}
	if opts.Key != nil && len(opts.Key.PublicKey().Bytes()) != 32 {
		panic("paired: ECDH key must be X25519")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		activeKey := opts.Key
		if opts.KeyFunc != nil {
			if k := opts.KeyFunc(); k != nil {
				activeKey = k
			}
		}
		if activeKey == nil {
			http.Error(w, "Host E2EE key unavailable", http.StatusServiceUnavailable)
			return
		}
		var sourceClass string
		if opts.SourceGuard != nil {
			var allowed bool
			sourceClass, allowed = opts.SourceGuard.Admit(r.RemoteAddr, opts.Registry)
			if !allowed {
				http.Error(w, "Public network source refused by host policy", http.StatusForbidden)
				return
			}
		} else {
			sourceClass = ClassifyRemoteAddr(r.RemoteAddr)
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		conn.SetReadLimit(readLimit)
		auth := &registryAuthenticator{registry: opts.Registry, sourceClass: sourceClass, sourceGuard: opts.SourceGuard}
		serveConnection(r.Context(), conn, activeKey, auth, opts.Registry, opts.Dispatch, connPeer{addr: r.RemoteAddr, source: sourceClass, diag: opts.Diag})
	})
}

// New serves direct Orca E2EE v2 WebSockets with a unary request/response dispatcher.
func New(
	key *ecdh.PrivateKey,
	authenticate func(string) bool,
	dispatch func(context.Context, []byte) ([]byte, error),
) http.Handler {
	if dispatch == nil {
		panic("paired: nil dispatch callback")
	}
	return NewStreaming(key, authenticate, func(ctx context.Context, conn *Connection, message Message) error {
		response, err := dispatch(ctx, message.Payload)
		if err != nil || response == nil {
			return err
		}
		if message.Kind == MessageBinary {
			return conn.SendBinary(ctx, response)
		}
		return conn.SendText(ctx, response)
	})
}

// NewStreaming serves direct Orca E2EE v2 WebSockets with a callback authenticator.
func NewStreaming(
	key *ecdh.PrivateKey,
	authenticate func(string) bool,
	dispatch StreamDispatch,
) http.Handler {
	if key == nil {
		panic("paired: nil ECDH private key")
	}
	if authenticate == nil {
		panic("paired: nil authenticate callback")
	}
	if dispatch == nil {
		panic("paired: nil dispatch callback")
	}
	if len(key.PublicKey().Bytes()) != 32 {
		panic("paired: ECDH key must be X25519")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		conn.SetReadLimit(readLimit)
		auth := &callbackAuthenticator{fn: authenticate}
		serveConnection(r.Context(), conn, key, auth, nil, dispatch, connPeer{})
	})
}

type connectionAuthenticator interface {
	authenticateBearer(token, transport string, transcriptHash [32]byte, caps []string, legacyV1 bool) (Principal, AuthStatus)
	authenticateDeviceKey(deviceID, proofB64, transport string, transcriptHash [32]byte, caps []string) (Principal, AuthStatus)
	revalidate(p Principal) bool
}

type callbackAuthenticator struct {
	fn func(string) bool
}

func (a *callbackAuthenticator) authenticateBearer(token, transport string, transcriptHash [32]byte, caps []string, _ bool) (Principal, AuthStatus) {
	if token == "" || !a.fn(token) {
		return Principal{}, AuthUnauthorized
	}
	return Principal{
		ConnectionID:       "cb-conn",
		DeviceID:           "cb-device",
		Scope:              "runtime",
		Grants:             clipStrings([]string{"desktop-control"}),
		CredentialRevision: 1,
		Token:              token,
		TokenHash:          hashPairingToken(token),
		TranscriptHash:     transcriptHash,
		Transport:          transport,
		ClientCapabilities: clipStrings(caps),
	}, AuthOK
}

func (a *callbackAuthenticator) authenticateDeviceKey(_, _, _ string, _ [32]byte, _ []string) (Principal, AuthStatus) {
	return Principal{}, AuthUnauthorized
}

func (a *callbackAuthenticator) revalidate(p Principal) bool {
	return a.fn(p.Token)
}

type registryAuthenticator struct {
	control     *relayControl
	open        relayOpen
	registry    *DeviceRegistry
	sourceClass string
	sourceGuard *SourceAdmissionGuard
}

func (a *registryAuthenticator) authenticateBearer(token, transport string, transcriptHash [32]byte, caps []string, legacyV1 bool) (Principal, AuthStatus) {
	p, st := a.registry.authenticateBearer(token, transport, a.sourceClass, transcriptHash, caps, legacyV1, a.binding())
	if st == AuthOK && a.sourceClass == "public" && a.sourceGuard != nil {
		a.sourceGuard.NotePublicAuthenticated()
	}
	return p, st
}

func (a *registryAuthenticator) authenticateDeviceKey(deviceID, proofB64, transport string, transcriptHash [32]byte, caps []string) (Principal, AuthStatus) {
	p, st := a.registry.authenticateDeviceKey(deviceID, proofB64, transcriptHash, transport, a.sourceClass, caps, a.binding())
	if st == AuthOK && a.sourceClass == "public" && a.sourceGuard != nil {
		a.sourceGuard.NotePublicAuthenticated()
	}
	return p, st
}

func (a *registryAuthenticator) revalidate(p Principal) bool {
	return a.registry.RevalidatePrincipal(p)
}

func serveConnection(
	parent context.Context,
	conn *websocket.Conn,
	key *ecdh.PrivateKey,
	auth connectionAuthenticator,
	registry *DeviceRegistry,
	dispatch StreamDispatch,
	peer connPeer,
) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer conn.CloseNow()

	handshakeCtx, stopHandshake := context.WithTimeout(ctx, handshakeTimeout)
	session, principal, err := handshake(handshakeCtx, conn, key, auth)
	stopHandshake()
	if err != nil {
		return
	}

	tokenVal := principal.Token
	if tokenVal == "" {
		tokenVal = "device-key:" + principal.DeviceID
	}
	dispatchCtx := context.WithValue(ctx, deviceTokenContextKey{}, tokenVal)
	dispatchCtx = context.WithValue(dispatchCtx, principalContextKey{}, principal)
	connectionCtx, connectionCancel := context.WithCancel(dispatchCtx)
	connection := &Connection{
		ctx:           connectionCtx,
		cancel:        connectionCancel,
		conn:          conn,
		session:       session,
		controlWrites: make(chan outboundMessage, controlOutboundQueueSize),
		writes:        make(chan outboundMessage, outboundQueueSize),
		done:          make(chan struct{}),
		principal:     principal,
		source:        peer.source,
	}
	if peer.diag != nil {
		connection.diag = peer.diag
		connection.stalls = orcarpc.NewStallLog(connection.reportStall)
	}
	if registry != nil {
		if !registry.RegisterConnection(principal, connection) {
			connectionCancel()
			closeProtocol(conn, "Unauthorized")
			return
		}
		defer registry.UnregisterConnection(principal.DeviceID, connection)
	}
	go connection.runWriter()
	go connection.runHeartbeat()
	defer connection.close()

	opened := time.Now()
	connection.logLifecycle("open", map[string]any{"remote": peer.addr})
	closeReason := "server shutdown"
	defer func() {
		connection.stalls.Flush(true)
		connection.logLifecycle("close", map[string]any{
			"reason":     closeReason,
			"durationMs": time.Since(opened).Milliseconds(),
			"bytesIn":    connection.bytesIn.Load(),
			"bytesOut":   connection.bytesOut.Load(),
		})
	}()

	var openScratch []byte
	for {
		messageType, frame, err := conn.Read(connectionCtx)
		if err != nil {
			closeReason = err.Error()
			return
		}
		connection.bytesIn.Add(int64(len(frame)))
		var message Message
		switch messageType {
		case websocket.MessageText:
			message.Kind = MessageText
			message.Payload, err = session.openText(frame)
		case websocket.MessageBinary:
			message.Kind = MessageBinary
			message.Payload, openScratch, err = session.openBinaryWithScratch(openScratch, frame)
			if cap(openScratch) > maxRetainedScratchBytes {
				openScratch = nil
			}
			if err == nil && !session.legacyV1 {
				if kind, inflated, isCompressed, cErr := orcarpc.InflateCompressedFrame(message.Payload); isCompressed {
					if cErr != nil {
						closeReason = "invalid compressed frame"
						closeProtocol(conn, "Invalid compressed frame")
						return
					}
					if kind == orcarpc.CompressedKindText {
						message.Kind = MessageText
					} else {
						message.Kind = MessageBinary
					}
					message.Payload = inflated
				}
			}
		default:
			err = errors.New("paired: unsupported WebSocket message type")
		}
		if err != nil {
			closeReason = "invalid encrypted message"
			closeProtocol(conn, "Invalid encrypted message")
			return
		}
		if isAuthEnvelope(message.Payload) {
			closeReason = "invalid e2ee_auth"
			closeProtocol(conn, "Invalid e2ee_auth")
			return
		}
		// Per-frame revalidation against DeviceRegistry BEFORE dispatching text or binary!
		curPrincipal := connection.Principal()
		if !auth.revalidate(curPrincipal) {
			closeReason = "unauthorized"
			closeProtocol(conn, "Unauthorized")
			return
		}
		frameCtx := context.WithValue(connectionCtx, principalContextKey{}, curPrincipal)
		if err := dispatch(frameCtx, connection, message); err != nil {
			closeReason = "dispatch failed: " + err.Error()
			_ = conn.Close(websocket.StatusInternalError, "Dispatch failed")
			return
		}
	}
}

type serverSession struct {
	legacyV1   bool
	v1Shared   [32]byte
	cipherName string
	schedule   orcarpc.E2EEV2KeySchedule
	inbound    cipher.AEAD
	outbound   cipher.AEAD
	inCount    uint64
	outCount   uint64
}

func handshake(
	ctx context.Context,
	conn *websocket.Conn,
	key *ecdh.PrivateKey,
	auth connectionAuthenticator,
) (*serverSession, Principal, error) {
	messageType, helloBytes, err := conn.Read(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			_ = conn.Close(websocket.StatusCode(4002), "E2EE handshake timeout")
		}
		return nil, Principal{}, err
	}
	if messageType != websocket.MessageText {
		closeProtocol(conn, "Invalid handshake message")
		return nil, Principal{}, errors.New("paired: e2ee_hello must be text")
	}

	// Probe whether this is Legacy E2EE v1 (`{"type":"e2ee_hello","publicKeyB64":"..."}` without `v`).
	var probe map[string]json.RawMessage
	if err := decodeJSON(helloBytes, &probe); err != nil {
		closeProtocol(conn, "Invalid e2ee_hello")
		return nil, Principal{}, err
	}
	a, _ := auth.(*registryAuthenticator)
	if _, hasV := probe["v"]; !hasV {
		if a != nil && a.control != nil {
			return nil, Principal{}, errors.New("Relay requires E2EE v2")
		}
		return handshakeLegacyV1(ctx, conn, key, auth, helloBytes, probe)
	}

	hello, clientPublicKey, clientNonce, selectedCipher, emitCipherInReady, err := parseHelloV2(helloBytes, probe)
	if err != nil {
		closeProtocol(conn, "Invalid e2ee_hello v2")
		return nil, Principal{}, err
	}

	if a != nil && a.control != nil && (hello.Context.Transport != "relay" || hello.Context.RelayHostID != a.control.hostID) {
		return nil, Principal{}, errors.New("Relay host mismatch")
	}
	desktopNonce := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, desktopNonce); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "Handshake failed")
		return nil, Principal{}, fmt.Errorf("paired: desktop nonce: %w", err)
	}
	selection := orcarpc.E2EEV2Selection{
		Framing:      2,
		PayloadKinds: []string{"text", "binary"},
	}
	if emitCipherInReady {
		selection.Cipher = selectedCipher
	}
	ready := orcarpc.E2EEV2Ready{
		Type:                "e2ee_ready",
		V:                   2,
		DesktopPublicKeyB64: base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()),
		ClientNonceB64:      hello.ClientNonceB64,
		DesktopNonceB64:     base64.StdEncoding.EncodeToString(desktopNonce),
		Selection:           selection,
		Context:             hello.Context,
	}
	peer, err := ecdh.X25519().NewPublicKey(clientPublicKey)
	if err != nil {
		closeProtocol(conn, "Invalid e2ee_hello v2")
		return nil, Principal{}, fmt.Errorf("paired: client public key: %w", err)
	}
	if _, err := key.ECDH(peer); err != nil {
		closeProtocol(conn, "Invalid e2ee_hello v2")
		return nil, Principal{}, fmt.Errorf("paired: X25519 exchange: %w", err)
	}
	var clientPublic, desktopPrivate, shared [32]byte
	copy(clientPublic[:], clientPublicKey)
	copy(desktopPrivate[:], key.Bytes())
	box.Precompute(&shared, &clientPublic, &desktopPrivate)
	transcript := orcarpc.EncodeE2EEV2Transcript(
		hello,
		ready,
		clientPublicKey,
		key.PublicKey().Bytes(),
		clientNonce,
		desktopNonce,
	)
	schedule, err := orcarpc.DeriveE2EEV2KeySchedule(shared[:], transcript, clientNonce, desktopNonce)
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "Handshake failed")
		return nil, Principal{}, err
	}
	session, err := newServerSessionV2(schedule, selectedCipher)
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "Handshake failed")
		return nil, Principal{}, err
	}
	readyBytes, err := json.Marshal(ready)
	if err != nil {
		return nil, Principal{}, err
	}
	if err := conn.Write(ctx, websocket.MessageText, readyBytes); err != nil {
		return nil, Principal{}, err
	}

	messageType, authFrame, err := conn.Read(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			_ = conn.Close(websocket.StatusCode(4002), "E2EE handshake timeout")
		}
		return nil, Principal{}, err
	}
	if messageType != websocket.MessageText {
		closeProtocol(conn, "Invalid binary message before authentication")
		return nil, Principal{}, errors.New("paired: e2ee_auth must be text")
	}
	authPlaintext, err := session.openText(authFrame)
	if err != nil {
		closeProtocol(conn, "Unauthorized")
		return nil, Principal{}, err
	}

	parsedAuth, err := parseAuthV2(authPlaintext, schedule.TranscriptHash[:], hello.Context.Transport)
	if err != nil {
		sendAuthError(ctx, conn, session, "bad_auth", "")
		closeProtocol(conn, "Invalid e2ee_auth")
		return nil, Principal{}, err
	}

	var (
		principal Principal
		status    AuthStatus
	)
	if parsedAuth.isDeviceKey {
		principal, status = auth.authenticateDeviceKey(parsedAuth.deviceID, parsedAuth.deviceProofB64, hello.Context.Transport, schedule.TranscriptHash, parsedAuth.caps)
	} else {
		principal, status = auth.authenticateBearer(parsedAuth.deviceToken, hello.Context.Transport, schedule.TranscriptHash, parsedAuth.caps, false)
	}
	switch status {
	case AuthOK:
		if a != nil && a.control != nil {
			principal.relayControl, principal.relayOpen = a.control, a.open
		}
	case AuthRegistryUnavailable:
		sendAuthError(ctx, conn, session, "registry_unavailable", "")
		closeProtocol(conn, "Device registry unavailable")
		return nil, Principal{}, errors.New("paired: device registry unavailable")
	case AuthDeviceRevoked:
		sendAuthError(ctx, conn, session, "device_revoked", parsedAuth.deviceID)
		closeProtocol(conn, "Unauthorized")
		return nil, Principal{}, errors.New("paired: device key revoked")
	case AuthBadProof:
		sendAuthError(ctx, conn, session, "bad_proof", parsedAuth.deviceID)
		closeProtocol(conn, "Unauthorized")
		return nil, Principal{}, errors.New("paired: invalid device key proof")
	case AuthBadAuth:
		sendAuthError(ctx, conn, session, "bad_auth", "")
		closeProtocol(conn, "Invalid e2ee_auth")
		return nil, Principal{}, errors.New("paired: invalid e2ee_auth")
	default:
		sendAuthError(ctx, conn, session, "unauthorized", "")
		closeProtocol(conn, "Unauthorized")
		return nil, Principal{}, errors.New("paired: unauthorized credential")
	}

	authenticated := struct {
		Type              string `json:"type"`
		V                 int    `json:"v"`
		TranscriptHashB64 string `json:"transcriptHashB64"`
	}{"e2ee_authenticated", 2, base64.StdEncoding.EncodeToString(schedule.TranscriptHash[:])}
	plaintext, err := json.Marshal(authenticated)
	if err != nil {
		return nil, Principal{}, err
	}
	if err := conn.Write(ctx, websocket.MessageText, session.sealText(plaintext)); err != nil {
		return nil, Principal{}, err
	}
	return session, principal, nil
}

func handshakeLegacyV1(
	ctx context.Context,
	conn *websocket.Conn,
	key *ecdh.PrivateKey,
	auth connectionAuthenticator,
	helloBytes []byte,
	raw map[string]json.RawMessage,
) (*serverSession, Principal, error) {
	if !hasExactKeys(raw, "type", "publicKeyB64") {
		closeProtocol(conn, "Invalid e2ee_hello")
		return nil, Principal{}, errors.New("paired: invalid v1 e2ee_hello keys")
	}
	var v1Hello struct {
		Type         string `json:"type"`
		PublicKeyB64 string `json:"publicKeyB64"`
	}
	if err := decodeJSON(helloBytes, &v1Hello); err != nil || v1Hello.Type != "e2ee_hello" {
		closeProtocol(conn, "Invalid e2ee_hello")
		return nil, Principal{}, errors.New("paired: invalid v1 e2ee_hello")
	}
	clientPubBytes, err := decodeCanonicalBase64(v1Hello.PublicKeyB64, 32)
	if err != nil {
		closeProtocol(conn, "Invalid e2ee_hello")
		return nil, Principal{}, err
	}
	peer, err := ecdh.X25519().NewPublicKey(clientPubBytes)
	if err != nil {
		closeProtocol(conn, "Invalid e2ee_hello")
		return nil, Principal{}, err
	}
	if _, err := key.ECDH(peer); err != nil {
		closeProtocol(conn, "Invalid e2ee_hello")
		return nil, Principal{}, err
	}
	var clientPub, desktopPriv, shared [32]byte
	copy(clientPub[:], clientPubBytes)
	copy(desktopPriv[:], key.Bytes())
	box.Precompute(&shared, &clientPub, &desktopPriv)

	session := &serverSession{
		legacyV1: true,
		v1Shared: shared,
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"e2ee_ready"}`)); err != nil {
		return nil, Principal{}, err
	}

	msgType, authFrame, err := conn.Read(ctx)
	if err != nil {
		return nil, Principal{}, err
	}
	if msgType != websocket.MessageText {
		closeProtocol(conn, "Invalid e2ee_auth")
		return nil, Principal{}, errors.New("paired: v1 e2ee_auth must be text")
	}
	authPlain, err := session.openText(authFrame)
	if err != nil {
		closeProtocol(conn, "Unauthorized")
		return nil, Principal{}, err
	}
	var v1Auth struct {
		Type               string   `json:"type"`
		DeviceToken        string   `json:"deviceToken"`
		ClientCapabilities []string `json:"clientCapabilities,omitempty"`
	}
	if err := decodeJSON(authPlain, &v1Auth); err != nil || v1Auth.Type != "e2ee_auth" || v1Auth.DeviceToken == "" {
		sendAuthError(ctx, conn, session, "bad_auth", "")
		closeProtocol(conn, "Invalid e2ee_auth")
		return nil, Principal{}, errors.New("paired: invalid v1 e2ee_auth")
	}
	var zeroHash [32]byte
	principal, status := auth.authenticateBearer(v1Auth.DeviceToken, "direct", zeroHash, v1Auth.ClientCapabilities, true)
	if status != AuthOK {
		sendAuthError(ctx, conn, session, "unauthorized", "")
		closeProtocol(conn, "Unauthorized")
		return nil, Principal{}, errors.New("paired: unauthorized v1 token")
	}
	if err := conn.Write(ctx, websocket.MessageText, session.sealText([]byte(`{"type":"e2ee_authenticated"}`))); err != nil {
		return nil, Principal{}, err
	}
	return session, principal, nil
}

func newServerSessionV2(schedule orcarpc.E2EEV2KeySchedule, cipherName string) (*serverSession, error) {
	sess := &serverSession{
		cipherName: cipherName,
		schedule:   schedule,
	}
	if cipherName == orcarpc.E2EEV2CipherAES256GCM {
		inBlock, err := aes.NewCipher(schedule.MobileToDesktopKey[:])
		if err != nil {
			return nil, err
		}
		inbound, err := cipher.NewGCM(inBlock)
		if err != nil {
			return nil, err
		}
		outBlock, err := aes.NewCipher(schedule.DesktopToMobileKey[:])
		if err != nil {
			return nil, err
		}
		outbound, err := cipher.NewGCM(outBlock)
		if err != nil {
			return nil, err
		}
		sess.inbound = inbound
		sess.outbound = outbound
	}
	return sess, nil
}

func (s *serverSession) openText(frame []byte) ([]byte, error) {
	raw, err := decodeCanonicalBase64(string(frame), -1)
	if err != nil {
		return nil, err
	}
	return s.open(raw, orcarpc.PayloadKindText)
}

func (s *serverSession) openBinaryWithScratch(scratch, frame []byte) ([]byte, []byte, error) {
	if s.legacyV1 || s.cipherName == orcarpc.E2EEV2CipherXSalsa20 {
		pt, err := s.open(frame, orcarpc.PayloadKindBinary)
		return pt, scratch, err
	}
	pt, nextScratch, err := orcarpc.OpenAES256GCMFrameWithScratch(
		scratch,
		s.inbound,
		s.schedule.SessionID[:],
		orcarpc.DirMobileToDesktop,
		orcarpc.PayloadKindBinary,
		s.inCount,
		frame,
	)
	if err == nil {
		s.inCount++
	}
	return pt, nextScratch, err
}

func (s *serverSession) open(frame []byte, kind orcarpc.E2EEPayloadKind) ([]byte, error) {
	if s.legacyV1 {
		if len(frame) < 24+secretbox.Overhead {
			return nil, errors.New("paired: v1 frame too short")
		}
		var nonce [24]byte
		copy(nonce[:], frame[:24])
		pt, ok := secretbox.Open(nil, frame[24:], &nonce, &s.v1Shared)
		if !ok {
			return nil, errors.New("paired: v1 secretbox open failed")
		}
		return pt, nil
	}
	if s.cipherName == orcarpc.E2EEV2CipherXSalsa20 {
		plaintext, err := orcarpc.OpenXSalsa20Frame(
			&s.schedule.MobileToDesktopKey,
			s.schedule.SessionID[:],
			orcarpc.DirMobileToDesktop,
			kind,
			s.inCount,
			frame,
		)
		if err == nil {
			s.inCount++
		}
		return plaintext, err
	}
	plaintext, err := orcarpc.OpenAES256GCMFrame(
		s.inbound,
		s.schedule.SessionID[:],
		orcarpc.DirMobileToDesktop,
		kind,
		s.inCount,
		frame,
	)
	if err == nil {
		s.inCount++
	}
	return plaintext, err
}

func (s *serverSession) sealText(plaintext []byte) []byte {
	return []byte(base64.StdEncoding.EncodeToString(s.seal(plaintext, orcarpc.PayloadKindText)))
}

func (s *serverSession) sealBinaryInto(dst, scratch, plaintext []byte) ([]byte, []byte) {
	if s.legacyV1 || s.cipherName == orcarpc.E2EEV2CipherXSalsa20 {
		return s.seal(plaintext, orcarpc.PayloadKindBinary), scratch
	}
	frame, nextScratch := orcarpc.SealAES256GCMFrameInto(
		dst,
		scratch,
		s.outbound,
		s.schedule.SessionID[:],
		orcarpc.DirDesktopToMobile,
		orcarpc.PayloadKindBinary,
		s.outCount,
		plaintext,
	)
	s.outCount++
	return frame, nextScratch
}

func (s *serverSession) seal(plaintext []byte, kind orcarpc.E2EEPayloadKind) []byte {
	if s.legacyV1 {
		var nonce [24]byte
		_, _ = io.ReadFull(rand.Reader, nonce[:])
		out := make([]byte, 24, 24+secretbox.Overhead+len(plaintext))
		copy(out[:24], nonce[:])
		return secretbox.Seal(out, plaintext, &nonce, &s.v1Shared)
	}
	if s.cipherName == orcarpc.E2EEV2CipherXSalsa20 {
		frame := orcarpc.SealXSalsa20Frame(
			&s.schedule.DesktopToMobileKey,
			s.schedule.SessionID[:],
			orcarpc.DirDesktopToMobile,
			kind,
			s.outCount,
			plaintext,
		)
		s.outCount++
		return frame
	}
	frame := orcarpc.SealAES256GCMFrame(
		s.outbound,
		s.schedule.SessionID[:],
		orcarpc.DirDesktopToMobile,
		kind,
		s.outCount,
		plaintext,
	)
	s.outCount++
	return frame
}

func parseHelloV2(data []byte, raw map[string]json.RawMessage) (orcarpc.E2EEV2Hello, []byte, []byte, string, bool, error) {
	var hello orcarpc.E2EEV2Hello
	if !hasExactKeys(raw, "type", "v", "clientPublicKeyB64", "clientNonceB64", "capabilities", "context") {
		return hello, nil, nil, "", false, errors.New("paired: invalid e2ee_hello fields")
	}
	if err := decodeJSON(data, &hello); err != nil {
		return hello, nil, nil, "", false, err
	}
	if hello.Type != "e2ee_hello" || hello.V != 2 {
		return hello, nil, nil, "", false, errors.New("paired: invalid e2ee_hello type or version")
	}
	if hello.Context.Protocol != orcarpc.E2EEV2Protocol ||
		hello.Context.Initiator != "mobile" || hello.Context.Responder != "desktop" {
		return hello, nil, nil, "", false, errors.New("paired: invalid context endpoints")
	}
	var contextRaw map[string]json.RawMessage
	if err := json.Unmarshal(raw["context"], &contextRaw); err != nil {
		return hello, nil, nil, "", false, errors.New("paired: invalid context JSON")
	}
	switch hello.Context.Transport {
	case "direct":
		if hello.Context.RelayHostID != "" || !hasExactKeys(contextRaw, "protocol", "initiator", "responder", "transport") {
			return hello, nil, nil, "", false, errors.New("paired: invalid direct transport context")
		}
	case "relay":
		if hello.Context.RelayHostID == "" || !hasExactKeys(contextRaw, "protocol", "initiator", "responder", "transport", "relayHostId") {
			return hello, nil, nil, "", false, errors.New("paired: invalid relay transport context")
		}
	default:
		return hello, nil, nil, "", false, errors.New("paired: unsupported transport")
	}

	var capabilitiesRaw map[string]json.RawMessage
	if err := json.Unmarshal(raw["capabilities"], &capabilitiesRaw); err != nil {
		return hello, nil, nil, "", false, errors.New("paired: invalid capabilities JSON")
	}
	_, ciphersExplicit := capabilitiesRaw["ciphers"]
	if ciphersExplicit {
		if !hasExactKeys(capabilitiesRaw, "framing", "payloadKinds", "ciphers") {
			return hello, nil, nil, "", false, errors.New("paired: invalid capabilities fields")
		}
	} else if !hasExactKeys(capabilitiesRaw, "framing", "payloadKinds") {
		return hello, nil, nil, "", false, errors.New("paired: invalid capabilities fields")
	}
	if len(hello.Capabilities.Framing) != 1 || hello.Capabilities.Framing[0] != 2 ||
		len(hello.Capabilities.PayloadKinds) != 2 ||
		hello.Capabilities.PayloadKinds[0] != "text" || hello.Capabilities.PayloadKinds[1] != "binary" {
		return hello, nil, nil, "", false, errors.New("paired: incompatible capabilities")
	}

	// Upstream `mobile-e2ee-v2-desktop-session.ts:59-79`:
	// - If `ciphers` is omitted: omit `selection.cipher` from `ready` AND transcript, and use `xsalsa20-poly1305`!
	// - If `ciphers` is present: prefer `aes-256-gcm` if offered, else `xsalsa20-poly1305`!
	selectedCipher := orcarpc.E2EEV2CipherXSalsa20
	if ciphersExplicit {
		var ok bool
		selectedCipher, ok = negotiateCipherOffer(hello.Capabilities.Ciphers)
		if !ok {
			return hello, nil, nil, "", false, errors.New("paired: incompatible cipher offer")
		}
	}

	clientPublicKey, err := decodeCanonicalBase64(hello.ClientPublicKeyB64, 32)
	if err != nil {
		return hello, nil, nil, "", false, fmt.Errorf("paired: client public key: %w", err)
	}
	clientNonce, err := decodeCanonicalBase64(hello.ClientNonceB64, 32)
	if err != nil {
		return hello, nil, nil, "", false, fmt.Errorf("paired: client nonce: %w", err)
	}
	return hello, clientPublicKey, clientNonce, selectedCipher, ciphersExplicit, nil
}

func negotiateCipherOffer(ciphers []string) (string, bool) {
	if len(ciphers) == 0 || len(ciphers) > 2 {
		return "", false
	}
	hasAES := false
	hasXSalsa := false
	seen := make(map[string]struct{}, len(ciphers))
	for _, name := range ciphers {
		if name != orcarpc.E2EEV2CipherAES256GCM && name != orcarpc.E2EEV2CipherXSalsa20 {
			return "", false
		}
		if _, duplicate := seen[name]; duplicate {
			return "", false
		}
		seen[name] = struct{}{}
		if name == orcarpc.E2EEV2CipherAES256GCM {
			hasAES = true
		}
		if name == orcarpc.E2EEV2CipherXSalsa20 {
			hasXSalsa = true
		}
	}
	if hasAES {
		return orcarpc.E2EEV2CipherAES256GCM, true
	}
	if hasXSalsa {
		return orcarpc.E2EEV2CipherXSalsa20, true
	}
	return "", false
}

type parsedV2Auth struct {
	isDeviceKey    bool
	deviceToken    string
	deviceID       string
	deviceProofB64 string
	caps           []string
}

func parseAuthV2(data, transcriptHash []byte, transport string) (parsedV2Auth, error) {
	var raw map[string]json.RawMessage
	if err := decodeJSON(data, &raw); err != nil {
		return parsedV2Auth{}, err
	}
	var body struct {
		Type               string   `json:"type"`
		V                  int      `json:"v"`
		TranscriptHashB64  string   `json:"transcriptHashB64"`
		DeviceToken        string   `json:"deviceToken,omitempty"`
		DeviceID           string   `json:"deviceId,omitempty"`
		DeviceProofB64     string   `json:"deviceProofB64,omitempty"`
		ClientCapabilities []string `json:"clientCapabilities,omitempty"`
	}
	if err := decodeJSON(data, &body); err != nil {
		return parsedV2Auth{}, err
	}
	if body.Type != "e2ee_auth" || body.V != 2 {
		return parsedV2Auth{}, errors.New("paired: invalid e2ee_auth header")
	}
	gotHash, err := decodeCanonicalBase64(body.TranscriptHashB64, 32)
	if err != nil || subtle.ConstantTimeCompare(gotHash, transcriptHash) != 1 {
		return parsedV2Auth{}, errors.New("paired: e2ee_auth transcript mismatch")
	}

	_, hasToken := raw["deviceToken"]
	_, hasDevID := raw["deviceId"]
	_, hasProof := raw["deviceProofB64"]
	_, hasCaps := raw["clientCapabilities"]

	if hasDevID || hasProof {
		if hasToken || !hasDevID || !hasProof || body.DeviceID == "" || body.DeviceProofB64 == "" {
			return parsedV2Auth{}, errors.New("paired: invalid device-key e2ee_auth fields")
		}
		if hasCaps {
			if !hasExactKeys(raw, "type", "v", "transcriptHashB64", "deviceId", "deviceProofB64", "clientCapabilities") {
				return parsedV2Auth{}, errors.New("paired: unexpected fields in device-key e2ee_auth")
			}
		} else if !hasExactKeys(raw, "type", "v", "transcriptHashB64", "deviceId", "deviceProofB64") {
			return parsedV2Auth{}, errors.New("paired: unexpected fields in device-key e2ee_auth")
		}
		return parsedV2Auth{
			isDeviceKey:    true,
			deviceID:       body.DeviceID,
			deviceProofB64: body.DeviceProofB64,
			caps:           body.ClientCapabilities,
		}, nil
	}

	if !hasToken || body.DeviceToken == "" {
		return parsedV2Auth{}, errors.New("paired: missing deviceToken in e2ee_auth")
	}
	if transport == "relay" && hasCaps {
		return parsedV2Auth{}, errors.New("paired: clientCapabilities disallowed on relay bearer auth")
	}
	if hasCaps {
		if !hasExactKeys(raw, "type", "v", "transcriptHashB64", "deviceToken", "clientCapabilities") {
			return parsedV2Auth{}, errors.New("paired: unexpected fields in bearer e2ee_auth")
		}
	} else if !hasExactKeys(raw, "type", "v", "transcriptHashB64", "deviceToken") {
		return parsedV2Auth{}, errors.New("paired: unexpected fields in bearer e2ee_auth")
	}
	return parsedV2Auth{
		deviceToken: body.DeviceToken,
		caps:        body.ClientCapabilities,
	}, nil
}

func isAuthEnvelope(data []byte) bool {
	var envelope struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(data, &envelope) == nil && envelope.Type == "e2ee_auth"
}

func sendAuthError(ctx context.Context, conn *websocket.Conn, session *serverSession, code, deviceID string) {
	type errBody struct {
		Code     string `json:"code"`
		DeviceID string `json:"deviceId,omitempty"`
	}
	message := struct {
		Type  string  `json:"type"`
		Error errBody `json:"error"`
	}{
		Type:  "e2ee_error",
		Error: errBody{Code: code, DeviceID: deviceID},
	}
	plaintext, err := json.Marshal(message)
	if err == nil {
		_ = conn.Write(ctx, websocket.MessageText, session.sealText(plaintext))
	}
}

func closeProtocol(conn *websocket.Conn, reason string) {
	_ = conn.Close(websocket.StatusCode(4001), reason)
}

func decodeCanonicalBase64(value string, want int) ([]byte, error) {
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil || base64.StdEncoding.EncodeToString(decoded) != value {
		return nil, errors.New("non-canonical base64")
	}
	if want >= 0 && len(decoded) != want {
		return nil, fmt.Errorf("expected %d bytes, got %d", want, len(decoded))
	}
	return decoded, nil
}

func decodeJSON(data []byte, dst any) error {
	decoder := json.NewDecoder(bytesReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("paired: trailing JSON value")
	}
	return nil
}

func bytesReader(data []byte) io.Reader { return &byteReader{data: data} }

type byteReader struct{ data []byte }

func (r *byteReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func hasExactKeys(values map[string]json.RawMessage, keys ...string) bool {
	if len(values) != len(keys) {
		return false
	}
	for _, key := range keys {
		if _, ok := values[key]; !ok {
			return false
		}
	}
	return true
}
