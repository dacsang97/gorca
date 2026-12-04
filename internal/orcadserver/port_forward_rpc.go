package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const maxActiveTunnelStreams = 256

type serverTunnelWriteItem struct {
	data      []byte
	halfClose bool
}

type serverTunnelStream struct {
	id         uint32
	dialCancel context.CancelFunc
	mu         sync.Mutex
	conn       net.Conn
	closed     bool
	writeCh    chan serverTunnelWriteItem
	doneCh     chan struct{}
	sendWin    atomic.Int64
	winWake    chan struct{}
	closeOnce  sync.Once
}

func (s *serverTunnelStream) close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		conn := s.conn
		s.mu.Unlock()
		if s.dialCancel != nil {
			s.dialCancel()
		}
		close(s.doneCh)
		if conn != nil {
			_ = conn.Close()
		}
	})
}

type serverTunnelSession struct {
	wsConn          *paired.Connection
	gen             uint32
	allowClientDial bool
	windowV2        bool
	connWin         atomic.Int64
	connWake        chan struct{}
	mu              sync.Mutex
	streams         map[uint32]*serverTunnelStream
	openedIDs       map[uint32]bool
	closed          bool
}

func (t *serverTunnelSession) closeAll() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	list := make([]*serverTunnelStream, 0, len(t.streams))
	for id, st := range t.streams {
		list = append(list, st)
		delete(t.streams, id)
	}
	t.mu.Unlock()
	for _, st := range list {
		st.close()
	}
}

type portForwardHub struct {
	server  *runtimeServer
	nextGen atomic.Uint32
	mu      sync.Mutex
	tunnels map[*paired.Connection]map[uint32]*serverTunnelSession
}

func newPortForwardHub(s *runtimeServer) *portForwardHub {
	return &portForwardHub{
		server:  s,
		tunnels: make(map[*paired.Connection]map[uint32]*serverTunnelSession),
	}
}

func (h *portForwardHub) registerTunnelSession(c *paired.Connection, kindSlot uint32, sess *serverTunnelSession) {
	h.mu.Lock()
	byGen := h.tunnels[c]
	first := byGen == nil
	if first {
		byGen = make(map[uint32]*serverTunnelSession)
		h.tunnels[c] = byGen
	}
	// Close only a prior session of the SAME tunnel kind (`0` = portForward, `1` = browserTunnel), never the sibling kind!
	for g, prev := range byGen {
		if prev.allowClientDial == (kindSlot == 0) {
			delete(byGen, g)
			go prev.closeAll()
		}
	}
	byGen[sess.gen] = sess
	h.mu.Unlock()
	if first {
		context.AfterFunc(c.Context(), func() {
			var toClose []*serverTunnelSession
			h.mu.Lock()
			if m := h.tunnels[c]; m != nil {
				for _, s := range m {
					toClose = append(toClose, s)
				}
				delete(h.tunnels, c)
			}
			h.mu.Unlock()
			for _, s := range toClose {
				s.closeAll()
			}
		})
	}
}

func (h *portForwardHub) attach(ctx context.Context, c *paired.Connection, req localrpc.Request) error {
	principal := c.Principal()
	if rpcErr := authorizeCallerForMethod(&principal, "network.portForward"); rpcErr != nil {
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcErr, Meta: &orcarpc.EnvelopeMeta{RuntimeID: h.server.id}})
		return c.SendText(ctx, b)
	}
	if !principal.HasCapability("network.portForward.v1") {
		b, _ := json.Marshal(orcarpc.Response{
			ID:    req.ID,
			OK:    false,
			Error: rpcError("invalid_argument", "Client must advertise network.portForward.v1 capability"),
			Meta:  &orcarpc.EnvelopeMeta{RuntimeID: h.server.id},
		})
		return c.SendText(ctx, b)
	}

	gen := h.nextGen.Add(1)
	winV2 := principal.HasCapability("network.browserTunnel.window.v2")
	sess := &serverTunnelSession{
		wsConn:          c,
		gen:             gen,
		allowClientDial: true,
		windowV2:        winV2,
		connWake:        make(chan struct{}, 1),
		streams:         make(map[uint32]*serverTunnelStream),
		openedIDs:       make(map[uint32]bool),
	}
	if winV2 {
		sess.connWin.Store(16 * 1024 * 1024)
	}
	h.registerTunnelSession(c, 0, sess)

	var caps []string
	if winV2 {
		caps = []string{"network.browserTunnel.window.v2"}
	}
	readyPayload, _ := json.Marshal(map[string]any{
		"type":             "ready",
		"tunnelGeneration": gen,
		"capabilities":     caps,
	})
	respBytes, _ := json.Marshal(orcarpc.Response{
		ID:        req.ID,
		OK:        true,
		Streaming: true,
		Result:    readyPayload,
		Meta:      &orcarpc.EnvelopeMeta{RuntimeID: h.server.id},
	})
	return c.SendText(ctx, respBytes)
}

func (h *portForwardHub) attachBrowserTunnel(ctx context.Context, c *paired.Connection, req localrpc.Request) error {
	principal := c.Principal()
	if rpcErr := authorizeCallerForMethod(&principal, "network.browserTunnel"); rpcErr != nil {
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcErr, Meta: &orcarpc.EnvelopeMeta{RuntimeID: h.server.id}})
		return c.SendText(ctx, b)
	}
	if !principal.HasCapability("network.browserTunnel.v1") {
		b, _ := json.Marshal(orcarpc.Response{
			ID:    req.ID,
			OK:    false,
			Error: rpcError("runtime_error", "browser_tunnel_capability_required"),
			Meta:  &orcarpc.EnvelopeMeta{RuntimeID: h.server.id},
		})
		return c.SendText(ctx, b)
	}
	if !principal.HasCapability("browser.clientHost.v1") {
		b, _ := json.Marshal(orcarpc.Response{
			ID:    req.ID,
			OK:    false,
			Error: rpcError("runtime_error", "browser_client_host_capability_required"),
			Meta:  &orcarpc.EnvelopeMeta{RuntimeID: h.server.id},
		})
		return c.SendText(ctx, b)
	}
	var p struct {
		AuthorityRuntimeID string `json:"authorityRuntimeId"`
	}
	_ = json.Unmarshal(req.Params, &p)
	if p.AuthorityRuntimeID != "" && p.AuthorityRuntimeID != h.server.id {
		b, _ := json.Marshal(orcarpc.Response{
			ID:    req.ID,
			OK:    false,
			Error: rpcError("runtime_error", "browser_tunnel_identity_mismatch"),
			Meta:  &orcarpc.EnvelopeMeta{RuntimeID: h.server.id},
		})
		return c.SendText(ctx, b)
	}

	gen := h.nextGen.Add(1)
	winV2 := principal.HasCapability("network.browserTunnel.window.v2")
	sess := &serverTunnelSession{
		wsConn:          c,
		gen:             gen,
		allowClientDial: false,
		windowV2:        winV2,
		connWake:        make(chan struct{}, 1),
		streams:         make(map[uint32]*serverTunnelStream),
		openedIDs:       make(map[uint32]bool),
	}
	if winV2 {
		sess.connWin.Store(16 * 1024 * 1024)
	}
	h.registerTunnelSession(c, 1, sess)

	readyMap := map[string]any{
		"type":             "ready",
		"tunnelGeneration": gen,
	}
	if winV2 {
		readyMap["capabilities"] = []string{"network.browserTunnel.window.v2"}
	}
	readyPayload, _ := json.Marshal(readyMap)
	respBytes, _ := json.Marshal(orcarpc.Response{
		ID:        req.ID,
		OK:        true,
		Streaming: true,
		Result:    readyPayload,
		Meta:      &orcarpc.EnvelopeMeta{RuntimeID: h.server.id},
	})
	return c.SendText(ctx, respBytes)
}

func (h *portForwardHub) handleBinary(ctx context.Context, c *paired.Connection, raw []byte) error {
	f, err := orcarpc.DecodePortForwardFrame(raw)
	if err != nil {
		return err
	}
	h.mu.Lock()
	var sess *serverTunnelSession
	if byGen := h.tunnels[c]; byGen != nil {
		sess = byGen[f.TunnelGeneration]
	}
	h.mu.Unlock()
	if sess == nil {
		return nil
	}
	switch f.Opcode {
	case orcarpc.PFOpPing:
		return c.SendBinary(ctx, orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
			Opcode: orcarpc.PFOpPong, TunnelGeneration: sess.gen, StreamID: 0, Payload: f.Payload,
		}))
	case orcarpc.PFOpPong:
		return nil
	case orcarpc.PFOpOpen:
		if !sess.allowClientDial {
			_ = c.SendBinary(ctx, orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
				Opcode: orcarpc.PFOpError, TunnelGeneration: sess.gen, StreamID: f.StreamID, Payload: []byte("browser_tunnel_client_open_forbidden"),
			}))
			return nil
		}
		if f.StreamID == 0 || f.StreamID > 65536 {
			return nil
		}
		dialCtx, dialCancel := context.WithTimeout(sess.wsConn.Context(), 5*time.Second)
		st := &serverTunnelStream{
			id:         f.StreamID,
			dialCancel: dialCancel,
			writeCh:    make(chan serverTunnelWriteItem, 128),
			doneCh:     make(chan struct{}),
			winWake:    make(chan struct{}, 1),
		}
		sess.mu.Lock()
		if sess.closed {
			sess.mu.Unlock()
			dialCancel()
			return nil
		}
		if sess.openedIDs[f.StreamID] {
			sess.mu.Unlock()
			dialCancel()
			_ = c.SendBinary(ctx, orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
				Opcode: orcarpc.PFOpError, TunnelGeneration: sess.gen, StreamID: f.StreamID, Payload: []byte("stream_id_reused"),
			}))
			return nil
		}
		if len(sess.streams) >= maxActiveTunnelStreams {
			sess.mu.Unlock()
			dialCancel()
			_ = c.SendBinary(ctx, orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
				Opcode: orcarpc.PFOpError, TunnelGeneration: sess.gen, StreamID: f.StreamID, Payload: []byte("stream_limit_exceeded"),
			}))
			return nil
		}
		sess.openedIDs[f.StreamID] = true
		sess.streams[f.StreamID] = st
		sess.mu.Unlock()
		go h.openStream(sess, st, dialCtx, f.Payload)
		return nil
	case orcarpc.PFOpWindowUpdate:
		delta, dErr := orcarpc.DecodePortForwardWindowDelta(f.Payload)
		if dErr != nil {
			return nil
		}
		if f.StreamID == 0 {
			sess.connWin.Add(int64(delta))
			select {
			case sess.connWake <- struct{}{}:
			default:
			}
			return nil
		}
		sess.mu.Lock()
		st := sess.streams[f.StreamID]
		sess.mu.Unlock()
		if st != nil {
			st.sendWin.Add(int64(delta))
			select {
			case st.winWake <- struct{}{}:
			default:
			}
		}
		return nil
	case orcarpc.PFOpData:
		// Always return connection-level credit BEFORE stream lookup so closing-stream data never leaks client credit!
		if sess.windowV2 && len(f.Payload) > 0 {
			charge := uint32(max(len(f.Payload), 8192))
			_ = c.SendBinary(ctx, orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
				Opcode:           orcarpc.PFOpWindowUpdate,
				TunnelGeneration: sess.gen,
				StreamID:         0,
				Payload:          orcarpc.EncodePortForwardWindowDelta(charge),
			}))
		}
		sess.mu.Lock()
		st := sess.streams[f.StreamID]
		sess.mu.Unlock()
		if st != nil && len(f.Payload) > 0 {
			cp := append([]byte(nil), f.Payload...)
			select {
			case st.writeCh <- serverTunnelWriteItem{data: cp}:
			default:
				st.close()
			}
		}
		return nil
	case orcarpc.PFOpHalfClose:
		sess.mu.Lock()
		st := sess.streams[f.StreamID]
		sess.mu.Unlock()
		if st != nil {
			select {
			case st.writeCh <- serverTunnelWriteItem{halfClose: true}:
			default:
				st.close()
			}
		}
		return nil
	case orcarpc.PFOpClose, orcarpc.PFOpError:
		sess.mu.Lock()
		st := sess.streams[f.StreamID]
		delete(sess.streams, f.StreamID)
		sess.mu.Unlock()
		if st != nil {
			st.close()
		}
		return nil
	}
	return nil
}

func dialLoopbackTarget(ctx context.Context, dialHost string, port int) (net.Conn, error) {
	var d net.Dialer
	if dialHost == "localhost" {
		if c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
			return c, nil
		}
		return d.DialContext(ctx, "tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
	}
	return d.DialContext(ctx, "tcp", net.JoinHostPort(dialHost, strconv.Itoa(port)))
}

func (h *portForwardHub) openStream(sess *serverTunnelSession, st *serverTunnelStream, dialCtx context.Context, openPayload []byte) {
	streamID := st.id
	defer func() {
		sess.mu.Lock()
		if sess.streams[streamID] == st {
			delete(sess.streams, streamID)
		}
		sess.mu.Unlock()
		st.close()
	}()

	sendErr := func(code string) {
		_ = sess.wsConn.SendBinary(sess.wsConn.Context(), orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
			Opcode:           orcarpc.PFOpError,
			TunnelGeneration: sess.gen,
			StreamID:         streamID,
			Payload:          []byte(code),
		}))
	}

	port, rawHost, err := orcarpc.DecodePortForwardOpenPayload(openPayload)
	if err != nil {
		sendErr("invalid_open")
		return
	}
	dialHost, ok := orcarpc.NormalizeLoopbackForwardHost(rawHost)
	if !ok || int(port) == h.server.wsPort {
		sendErr("destination_blocked")
		return
	}

	tcpConn, err := dialLoopbackTarget(dialCtx, dialHost, int(port))
	st.dialCancel()
	if err != nil {
		select {
		case <-st.doneCh:
			return
		default:
			sendErr("connect_refused")
			return
		}
	}

	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		_ = tcpConn.Close()
		return
	}
	st.conn = tcpConn
	st.mu.Unlock()

	// Dedicated writer goroutine drains `st.writeCh` so `handleBinary` never blocks `conn.Read`!
	go func() {
		for {
			select {
			case <-st.doneCh:
				return
			case item := <-st.writeCh:
				if len(item.data) > 0 {
					if _, wErr := tcpConn.Write(item.data); wErr != nil {
						st.close()
						return
					}
					_ = sess.wsConn.SendBinary(sess.wsConn.Context(), orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
						Opcode:           orcarpc.PFOpWindowUpdate,
						TunnelGeneration: sess.gen,
						StreamID:         streamID,
						Payload:          orcarpc.EncodePortForwardWindowDelta(uint32(len(item.data))),
					}))
				}
				if item.halfClose {
					if tc, ok := tcpConn.(*net.TCPConn); ok {
						_ = tc.CloseWrite()
					}
				}
			}
		}
	}()

	if err := sess.wsConn.SendBinary(sess.wsConn.Context(), orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
		Opcode:           orcarpc.PFOpOpened,
		TunnelGeneration: sess.gen,
		StreamID:         streamID,
	})); err != nil {
		return
	}
	if err := sess.wsConn.SendBinary(sess.wsConn.Context(), orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
		Opcode:           orcarpc.PFOpWindowUpdate,
		TunnelGeneration: sess.gen,
		StreamID:         streamID,
		Payload:          orcarpc.EncodePortForwardWindowDelta(orcarpc.DefaultStreamWindowBytes),
	})); err != nil {
		return
	}

	buf := make([]byte, 32*1024)
	for {
		n, rErr := tcpConn.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			for len(chunk) > 0 {
				take := min(len(chunk), orcarpc.MaxPortForwardDataBytes)
				for st.sendWin.Load() <= 0 || (sess.windowV2 && sess.connWin.Load() < 8192) {
					select {
					case <-st.winWake:
					case <-sess.connWake:
					case <-st.doneCh:
						return
					case <-sess.wsConn.Context().Done():
						return
					}
				}
				if avail := int(st.sendWin.Load()); avail > 0 && take > avail {
					take = avail
				}
				if sess.windowV2 {
					if cAvail := int(sess.connWin.Load()); cAvail > 0 && take > cAvail {
						take = cAvail
					}
				}
				st.sendWin.Add(-int64(take))
				if sess.windowV2 {
					sess.connWin.Add(-int64(max(take, 8192)))
				}
				err := sess.wsConn.SendBinary(sess.wsConn.Context(), orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
					Opcode:           orcarpc.PFOpData,
					TunnelGeneration: sess.gen,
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
				_ = sess.wsConn.SendBinary(sess.wsConn.Context(), orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
					Opcode: orcarpc.PFOpHalfClose, TunnelGeneration: sess.gen, StreamID: streamID,
				}))
			}
			_ = sess.wsConn.SendBinary(sess.wsConn.Context(), orcarpc.EncodePortForwardFrame(orcarpc.PortForwardFrame{
				Opcode: orcarpc.PFOpClose, TunnelGeneration: sess.gen, StreamID: streamID,
			}))
			return
		}
	}
}
