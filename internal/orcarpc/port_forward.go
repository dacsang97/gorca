package orcarpc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	PortForwardMagicByte   byte = 0x6e // 'n'
	PortForwardWireVersion byte = 0x01
	PortForwardHeaderSize       = 16

	MaxPortForwardDataBytes    = 64 * 1024
	MaxPortForwardControlBytes = 1024
	DefaultStreamWindowBytes   = 256 * 1024
	DefaultConnWindowBytes     = 4 * 1024 * 1024
)

type PortForwardOpcode uint8

const (
	PFOpOpen         PortForwardOpcode = 1
	PFOpOpened       PortForwardOpcode = 2
	PFOpData         PortForwardOpcode = 3
	PFOpWindowUpdate PortForwardOpcode = 4
	PFOpHalfClose    PortForwardOpcode = 5
	PFOpClose        PortForwardOpcode = 6
	PFOpError        PortForwardOpcode = 7
	PFOpPing         PortForwardOpcode = 8
	PFOpPong         PortForwardOpcode = 9
)

// PortForwardFrame represents one `0x6e` v1 binary tunnel frame (`browser-network-tunnel-protocol.ts`).
type PortForwardFrame struct {
	Opcode           PortForwardOpcode
	TunnelGeneration uint32
	StreamID         uint32
	Payload          []byte
}

// EncodePortForwardFrame encodes a 16-byte Big-Endian `0x6e` v1 header followed by `f.Payload`.
func EncodePortForwardFrame(f PortForwardFrame) []byte {
	out := make([]byte, PortForwardHeaderSize+len(f.Payload))
	out[0] = PortForwardMagicByte
	out[1] = PortForwardWireVersion
	out[2] = byte(f.Opcode)
	out[3] = 0
	binary.BigEndian.PutUint32(out[4:8], f.TunnelGeneration)
	binary.BigEndian.PutUint32(out[8:12], f.StreamID)
	binary.BigEndian.PutUint32(out[12:16], uint32(len(f.Payload)))
	copy(out[PortForwardHeaderSize:], f.Payload)
	return out
}

// DecodePortForwardFrame decodes a `0x6e` v1 binary tunnel frame.
func DecodePortForwardFrame(raw []byte) (PortForwardFrame, error) {
	if len(raw) < PortForwardHeaderSize {
		return PortForwardFrame{}, errors.New("portforward: frame shorter than 16-byte header")
	}
	if raw[0] != PortForwardMagicByte || raw[1] != PortForwardWireVersion || raw[3] != 0 {
		return PortForwardFrame{}, errors.New("portforward: invalid frame magic, version, or reserved byte")
	}
	op := PortForwardOpcode(raw[2])
	if op < PFOpOpen || op > PFOpPong {
		return PortForwardFrame{}, fmt.Errorf("portforward: unsupported opcode %d", op)
	}
	gen := binary.BigEndian.Uint32(raw[4:8])
	if gen == 0 {
		return PortForwardFrame{}, errors.New("portforward: tunnelGeneration must be >= 1")
	}
	streamID := binary.BigEndian.Uint32(raw[8:12])
	pLen := binary.BigEndian.Uint32(raw[12:16])
	if int(pLen)+PortForwardHeaderSize != len(raw) {
		return PortForwardFrame{}, fmt.Errorf("portforward: payload length mismatch (%d vs %d)", pLen, len(raw)-PortForwardHeaderSize)
	}
	if op == PFOpData && pLen > MaxPortForwardDataBytes {
		return PortForwardFrame{}, errors.New("portforward: data frame exceeds 64 KiB")
	}
	if op != PFOpData && pLen > MaxPortForwardControlBytes {
		return PortForwardFrame{}, errors.New("portforward: control frame exceeds 1024 bytes")
	}
	return PortForwardFrame{
		Opcode:           op,
		TunnelGeneration: gen,
		StreamID:         streamID,
		Payload:          append([]byte(nil), raw[PortForwardHeaderSize:]...),
	}, nil
}

// EncodePortForwardOpenPayload encodes `port (u16BE) || hostLen (u16BE) || hostUTF8`.
func EncodePortForwardOpenPayload(port uint16, host string) []byte {
	hb := []byte(host)
	out := make([]byte, 4+len(hb))
	binary.BigEndian.PutUint16(out[0:2], port)
	binary.BigEndian.PutUint16(out[2:4], uint16(len(hb)))
	copy(out[4:], hb)
	return out
}

// DecodePortForwardOpenPayload decodes `port (u16BE) || hostLen (u16BE) || hostUTF8`.
func DecodePortForwardOpenPayload(payload []byte) (uint16, string, error) {
	if len(payload) < 4 {
		return 0, "", errors.New("portforward: open payload too short")
	}
	port := binary.BigEndian.Uint16(payload[0:2])
	hLen := int(binary.BigEndian.Uint16(payload[2:4]))
	if port == 0 || 4+hLen != len(payload) || hLen == 0 {
		return 0, "", errors.New("portforward: malformed open payload")
	}
	return port, string(payload[4:]), nil
}

// EncodePortForwardWindowDelta encodes a 4-byte Big-Endian window delta.
func EncodePortForwardWindowDelta(delta uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], delta)
	return b[:]
}

// DecodePortForwardWindowDelta decodes a 4-byte Big-Endian window delta.
func DecodePortForwardWindowDelta(payload []byte) (uint32, error) {
	if len(payload) != 4 {
		return 0, errors.New("portforward: window update payload must be 4 bytes")
	}
	delta := binary.BigEndian.Uint32(payload)
	if delta == 0 || delta > 16*1024*1024 {
		return 0, errors.New("portforward: window update delta out of range")
	}
	return delta, nil
}

// NormalizeLoopbackForwardHost normalizes `"localhost"`, `"127.0.0.1"`, `"::1"`, `"[::1]"` to a dialable loopback host,
// returning `("", false)` for any non-loopback address (`runtime-environment-port-forward-records.ts`).
func NormalizeLoopbackForwardHost(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "localhost":
		return "localhost", true
	case "127.0.0.1":
		return "127.0.0.1", true
	case "::1", "[::1]":
		return "::1", true
	default:
		return "", false
	}
}

// PortForwardSpec matches one entry in `pairedPortForwards[envId].forwards`.
type PortForwardSpec struct {
	LocalPort  int    `json:"localPort"`
	RemoteHost string `json:"remoteHost"`
	RemotePort int    `json:"remotePort"`
	Label      string `json:"label,omitempty"`
}

// SavedEnvironmentPortForwards matches `pairedPortForwards[envId]` in `profile-state.db`.
type SavedEnvironmentPortForwards struct {
	HostKeyFingerprint string            `json:"hostKeyFingerprint"`
	Forwards           []PortForwardSpec `json:"forwards"`
}

// ActivePortForward describes a live restored TCP port forward on the local machine.
type ActivePortForward struct {
	Spec           PortForwardSpec `json:"spec"`
	BoundLocalPort int             `json:"boundLocalPort"`
}

type clientForwardStream struct {
	id         uint32
	conn       net.Conn
	openedCh   chan error
	doneCh     chan struct{}
	openedOnce sync.Once
	closeOnce  sync.Once
	sendWin    atomic.Int64
	winWake    chan struct{}
}

// PortForwardSession manages a dedicated `network.portForward` E2EE v2 tunnel and local TCP listeners
// for one verified remote server.
type PortForwardSession struct {
	env        ResolvedRemoteEnvironment
	ws         *WSClient
	tunnelGen  atomic.Uint32
	nextStream atomic.Uint32
	windowV2   atomic.Bool
	connWin    atomic.Int64
	connWake   chan struct{}

	mu        sync.Mutex
	streams   map[uint32]*clientForwardStream
	listeners []net.Listener
	active    []ActivePortForward
	closed    bool
}

// RestoreSavedPortForwards parses the `pairedPortForwards` domain JSON for `env.ID`, verifies `HostKeyFingerprint`
// AND `"network.portForward.v1"` in `remoteCapabilities`, and activates local loopback listeners tunneling over `network.portForward`.
// If `HostKeyFingerprint` does not match (host key rotated) or capability is absent, returns `(nil, nil)` without dialing.
func RestoreSavedPortForwards(
	ctx context.Context,
	env ResolvedRemoteEnvironment,
	remoteCapabilities []string,
	pairedPortForwardsJSON []byte,
) (*PortForwardSession, error) {
	if len(pairedPortForwardsJSON) == 0 || !slices.Contains(remoteCapabilities, "network.portForward.v1") {
		return nil, nil
	}
	var all map[string]SavedEnvironmentPortForwards
	if err := json.Unmarshal(pairedPortForwardsJSON, &all); err != nil {
		return nil, err
	}
	entry, ok := all[env.ID]
	if !ok || len(entry.Forwards) == 0 {
		return nil, nil
	}
	// Upstream `runtime-environment-host-key.ts`: if server re-paired to a different host key, forget old forwards!
	if entry.HostKeyFingerprint == "" || entry.HostKeyFingerprint != env.HostKeyFingerprint {
		return nil, nil
	}

	var validSpecs []PortForwardSpec
	for _, f := range entry.Forwards {
		normHost, ok := NormalizeLoopbackForwardHost(f.RemoteHost)
		if !ok || f.LocalPort <= 0 || f.LocalPort > 65535 || f.RemotePort <= 0 || f.RemotePort > 65535 {
			continue
		}
		f.RemoteHost = normHost
		validSpecs = append(validSpecs, f)
	}
	if len(validSpecs) == 0 {
		return nil, nil
	}
	return OpenPortForwardSession(ctx, env, validSpecs)
}

// OpenPortForwardSession opens a dedicated `network.portForward` E2EE v2 connection to `env` and binds `specs` on `127.0.0.1`.
func OpenPortForwardSession(ctx context.Context, env ResolvedRemoteEnvironment, specs []PortForwardSpec) (*PortForwardSession, error) {
	pfs := &PortForwardSession{
		env:      env,
		connWake: make(chan struct{}, 1),
		streams:  make(map[uint32]*clientForwardStream),
	}
	ws := NewWSClient(WSClientConfig{
		HTTPClient:         env.HTTPClient,
		Endpoint:           env.URL,
		DeviceToken:        env.DeviceToken,
		PinnedDesktopPub:   env.PinnedDesktopPub,
		ClientCapabilities: []string{"network.portForward.v1"},
	})
	ws.SetBinaryHandler(pfs.handleBinaryFrame)
	if err := ws.Connect(ctx); err != nil {
		return nil, err
	}
	pfs.ws = ws

	events, err := ws.Subscribe(ctx, "network.portForward", map[string]any{})
	if err != nil {
		_ = ws.Close()
		return nil, err
	}
	var ready struct {
		Type             string   `json:"type"`
		TunnelGeneration uint32   `json:"tunnelGeneration"`
		Capabilities     []string `json:"capabilities"`
	}
	select {
	case raw, ok := <-events:
		if !ok || json.Unmarshal(raw, &ready) != nil || ready.Type != "ready" || ready.TunnelGeneration == 0 {
			_ = ws.Close()
			return nil, errors.New("portforward: remote host did not acknowledge network.portForward ready")
		}
	case <-ctx.Done():
		_ = ws.Close()
		return nil, ctx.Err()
	case <-time.After(10 * time.Second):
		_ = ws.Close()
		return nil, errors.New("portforward: timed out waiting for network.portForward ready")
	}

	pfs.tunnelGen.Store(ready.TunnelGeneration)
	if slices.Contains(ready.Capabilities, "network.browserTunnel.window.v2") {
		pfs.windowV2.Store(true)
		pfs.connWin.Store(DefaultConnWindowBytes)
	}

	// Keep updating tunnelGeneration if WSClient auto-reconnects and replays network.portForward!
	go func() {
		for raw := range events {
			var nextReady struct {
				Type             string   `json:"type"`
				TunnelGeneration uint32   `json:"tunnelGeneration"`
				Capabilities     []string `json:"capabilities"`
			}
			if json.Unmarshal(raw, &nextReady) == nil && nextReady.Type == "ready" && nextReady.TunnelGeneration > 0 {
				pfs.tunnelGen.Store(nextReady.TunnelGeneration)
				if slices.Contains(nextReady.Capabilities, "network.browserTunnel.window.v2") {
					pfs.windowV2.Store(true)
					pfs.connWin.Store(DefaultConnWindowBytes)
				}
			}
		}
	}()

	for _, spec := range specs {
		if _, err := pfs.listen(spec); err != nil {
			_ = pfs.Close()
			return nil, err
		}
	}
	return pfs, nil
}

// listen binds spec on this computer's loopback and returns the bound port. A
// LocalPort of 0, or one already taken, binds an ephemeral port instead.
func (p *PortForwardSession) listen(spec PortForwardSpec) (int, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(spec.LocalPort))
	if err != nil {
		ln, err = net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return 0, err
		}
	}
	boundPort := ln.Addr().(*net.TCPAddr).Port
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = ln.Close()
		return 0, errors.New("portforward: session closed")
	}
	p.listeners = append(p.listeners, ln)
	p.active = append(p.active, ActivePortForward{Spec: spec, BoundLocalPort: boundPort})
	p.mu.Unlock()
	go p.acceptLoop(ln, spec)
	return boundPort, nil
}

func (p *PortForwardSession) ActiveForwards() []ActivePortForward {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ActivePortForward(nil), p.active...)
}

func (p *PortForwardSession) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	lns := p.listeners
	p.listeners = nil
	streams := make([]*clientForwardStream, 0, len(p.streams))
	for id, st := range p.streams {
		streams = append(streams, st)
		delete(p.streams, id)
	}
	p.mu.Unlock()

	for _, ln := range lns {
		_ = ln.Close()
	}
	for _, st := range streams {
		st.closeLocal()
	}
	if p.ws != nil {
		return p.ws.Close()
	}
	return nil
}

func (p *PortForwardSession) acceptLoop(ln net.Listener, spec PortForwardSpec) {
	for {
		tcpConn, err := ln.Accept()
		if err != nil {
			return
		}
		go p.serveLocalConn(tcpConn, spec)
	}
}

func (p *PortForwardSession) serveLocalConn(tcpConn net.Conn, spec PortForwardSpec) {
	streamID := p.nextStream.Add(1)
	if streamID > 65536 {
		p.resetTunnelOnExhaustion()
		streamID = p.nextStream.Add(1)
		if streamID > 65536 {
			_ = tcpConn.Close()
			return
		}
	}
	st := &clientForwardStream{
		id:       streamID,
		conn:     tcpConn,
		openedCh: make(chan error, 1),
		doneCh:   make(chan struct{}),
		winWake:  make(chan struct{}, 1),
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = tcpConn.Close()
		return
	}
	p.streams[streamID] = st
	p.mu.Unlock()

	defer func() {
		p.mu.Lock()
		delete(p.streams, streamID)
		p.mu.Unlock()
		st.closeLocal()
	}()

	gen := p.tunnelGen.Load()
	openFrame := EncodePortForwardFrame(PortForwardFrame{
		Opcode:           PFOpOpen,
		TunnelGeneration: gen,
		StreamID:         streamID,
		Payload:          EncodePortForwardOpenPayload(uint16(spec.RemotePort), spec.RemoteHost),
	})
	if err := p.ws.SendBinary(openFrame); err != nil {
		return
	}

	select {
	case err := <-st.openedCh:
		if err != nil {
			return
		}
	case <-time.After(10 * time.Second):
		_ = p.ws.SendBinary(EncodePortForwardFrame(PortForwardFrame{
			Opcode: PFOpClose, TunnelGeneration: gen, StreamID: streamID,
		}))
		return
	}

	buf := make([]byte, 32*1024)
	for {
		n, rErr := tcpConn.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			for len(chunk) > 0 {
				take := min(len(chunk), MaxPortForwardDataBytes)
				for st.sendWin.Load() <= 0 || (p.windowV2.Load() && p.connWin.Load() < 8192) {
					select {
					case <-st.winWake:
					case <-p.connWake:
					case <-st.doneCh:
						return
					case <-p.ws.ctx.Done():
						return
					}
				}
				if avail := int(st.sendWin.Load()); avail > 0 && take > avail {
					take = avail
				}
				if p.windowV2.Load() {
					if cAvail := int(p.connWin.Load()); cAvail > 0 && take > cAvail {
						take = cAvail
					}
				}
				st.sendWin.Add(-int64(take))
				if p.windowV2.Load() {
					charge := int64(max(take, 8192))
					p.connWin.Add(-charge)
				}
				err := p.ws.SendBinary(EncodePortForwardFrame(PortForwardFrame{
					Opcode:           PFOpData,
					TunnelGeneration: p.tunnelGen.Load(),
					StreamID:         streamID,
					Payload:          chunk[:take],
				}))
				if err != nil {
					return
				}
				chunk = chunk[take:]
			}
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				_ = p.ws.SendBinary(EncodePortForwardFrame(PortForwardFrame{
					Opcode: PFOpHalfClose, TunnelGeneration: p.tunnelGen.Load(), StreamID: streamID,
				}))
				// Wait until remote side closes or errors.
				<-st.doneCh
			} else {
				_ = p.ws.SendBinary(EncodePortForwardFrame(PortForwardFrame{
					Opcode: PFOpClose, TunnelGeneration: p.tunnelGen.Load(), StreamID: streamID,
				}))
			}
			return
		}
	}
}

func (p *PortForwardSession) handleBinaryFrame(raw []byte) {
	if len(raw) == 0 || raw[0] != PortForwardMagicByte {
		return
	}
	f, err := DecodePortForwardFrame(raw)
	if err != nil || f.TunnelGeneration != p.tunnelGen.Load() {
		return
	}
	if f.Opcode == PFOpPing {
		_ = p.ws.SendBinary(EncodePortForwardFrame(PortForwardFrame{
			Opcode: PFOpPong, TunnelGeneration: f.TunnelGeneration, StreamID: 0, Payload: f.Payload,
		}))
		return
	}
	if f.Opcode == PFOpWindowUpdate && f.StreamID == 0 {
		if delta, dErr := DecodePortForwardWindowDelta(f.Payload); dErr == nil {
			p.connWin.Add(int64(delta))
			select {
			case p.connWake <- struct{}{}:
			default:
			}
		}
		return
	}

	p.mu.Lock()
	st := p.streams[f.StreamID]
	p.mu.Unlock()
	if st == nil {
		return
	}

	switch f.Opcode {
	case PFOpOpened:
		st.openedOnce.Do(func() {
			// Grant initial stream receive window to server upon PFOpOpened (matching browser-network-tunnel-client-stream-frames.ts:55).
			_ = p.ws.SendBinary(EncodePortForwardFrame(PortForwardFrame{
				Opcode:           PFOpWindowUpdate,
				TunnelGeneration: f.TunnelGeneration,
				StreamID:         f.StreamID,
				Payload:          EncodePortForwardWindowDelta(DefaultStreamWindowBytes),
			}))
			st.openedCh <- nil
		})
	case PFOpWindowUpdate:
		if delta, dErr := DecodePortForwardWindowDelta(f.Payload); dErr == nil {
			st.sendWin.Add(int64(delta))
			select {
			case st.winWake <- struct{}{}:
			default:
			}
		}
	case PFOpData:
		if len(f.Payload) > 0 {
			_, _ = st.conn.Write(f.Payload)
			// Replenish stream window (and connection window when window.v2 is active).
			_ = p.ws.SendBinary(EncodePortForwardFrame(PortForwardFrame{
				Opcode:           PFOpWindowUpdate,
				TunnelGeneration: f.TunnelGeneration,
				StreamID:         f.StreamID,
				Payload:          EncodePortForwardWindowDelta(uint32(len(f.Payload))),
			}))
			if p.windowV2.Load() {
				charge := uint32(max(len(f.Payload), 8192))
				_ = p.ws.SendBinary(EncodePortForwardFrame(PortForwardFrame{
					Opcode:           PFOpWindowUpdate,
					TunnelGeneration: f.TunnelGeneration,
					StreamID:         0,
					Payload:          EncodePortForwardWindowDelta(charge),
				}))
			}
		}
	case PFOpHalfClose:
		if tc, ok := st.conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	case PFOpClose, PFOpError:
		st.openedOnce.Do(func() {
			msg := "stream closed"
			if len(f.Payload) > 0 {
				msg = string(f.Payload)
			}
			st.openedCh <- errors.New(msg)
		})
		st.closeLocal()
	}
}

func (s *clientForwardStream) closeLocal() {
	s.closeOnce.Do(func() {
		close(s.doneCh)
		_ = s.conn.Close()
	})
}

func (p *PortForwardSession) resetTunnelOnExhaustion() {
	p.mu.Lock()
	if p.closed || p.nextStream.Load() <= 65536 {
		p.mu.Unlock()
		return
	}
	oldWS := p.ws
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nextWS := NewWSClient(WSClientConfig{
		HTTPClient:         p.env.HTTPClient,
		Endpoint:           p.env.URL,
		DeviceToken:        p.env.DeviceToken,
		PinnedDesktopPub:   p.env.PinnedDesktopPub,
		ClientCapabilities: []string{"network.portForward.v1"},
	})
	nextWS.SetBinaryHandler(p.handleBinaryFrame)
	if nextWS.Connect(ctx) != nil {
		return
	}
	events, err := nextWS.Subscribe(ctx, "network.portForward", map[string]any{})
	if err != nil {
		_ = nextWS.Close()
		return
	}
	var ready struct {
		Type             string   `json:"type"`
		TunnelGeneration uint32   `json:"tunnelGeneration"`
		Capabilities     []string `json:"capabilities"`
	}
	select {
	case raw, ok := <-events:
		if !ok || json.Unmarshal(raw, &ready) != nil || ready.Type != "ready" || ready.TunnelGeneration == 0 {
			_ = nextWS.Close()
			return
		}
	case <-ctx.Done():
		_ = nextWS.Close()
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = nextWS.Close()
		return
	}
	p.ws = nextWS
	p.tunnelGen.Store(ready.TunnelGeneration)
	p.nextStream.Store(0)
	p.mu.Unlock()
	if oldWS != nil {
		_ = oldWS.Close()
	}
}
