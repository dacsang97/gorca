package paired

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const directorOrigin = "https://relay.onorca.dev"

var (
	errRelayOffline = errors.New("Orca Relay is offline")
	relayHTTP       = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

// RelayHost owns one authenticated control socket and the data sockets it admits.
// Only a desktop grant renews the lease. Losing the desktop stops the host.
type RelayHost struct {
	client     *http.Client
	opts       ServerOptions
	director   string
	mu         sync.Mutex
	grant      orcarpc.RelaySession
	timer      *time.Timer
	cancel     context.CancelFunc
	current    *relayControl
	generation uint64
}

func NewRelayHost(opts ServerOptions) *RelayHost {
	return &RelayHost{opts: opts, director: directorOrigin, client: relayHTTP}
}

type relayControl struct {
	ctx               context.Context
	socket            *websocket.Conn
	host              *RelayHost
	origin            string
	epoch, generation int64
	owner, hostID     string
	mu                sync.Mutex
	replies           map[string]chan map[string]any
	slots             chan struct{}
}

type relayOpen struct {
	ConnID, ConnTicket, Kind, RelayDeviceID string
	AttachDeadlineMs                        int64
}

func (h *RelayHost) active() *relayControl {
	h.mu.Lock()
	defer h.mu.Unlock()
	if time.Now().UnixMilli() >= h.grant.ExpiresAt {
		return nil
	}
	return h.current
}

func (h *RelayHost) Stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopLocked()
}

func (h *RelayHost) stopLocked() {
	if h.timer != nil {
		h.timer.Stop()
	}
	if h.cancel != nil {
		h.cancel()
	}
	h.cancel = nil
	h.generation++
	h.grant = orcarpc.RelaySession{}
	h.current = nil
}

func (h *RelayHost) Configure(parent context.Context, g orcarpc.RelaySession) error {
	key := h.opts.KeyFunc()
	if key == nil {
		return errRelayOffline
	}
	digest := sha256.Sum256(key.PublicKey().Bytes())
	if g.HostID != base64.RawURLEncoding.EncodeToString(digest[:])[:16] || g.UserID == "" || g.CloudProfileID == "" || g.Token == "" || len(g.Token) > 8192 || g.ExpiresAt <= time.Now().UnixMilli() {
		return errors.New("invalid Relay authorization")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cancel != nil && h.grant.SessionID == g.SessionID && h.grant.Owner() == g.Owner() && h.grant.HostID == g.HostID && h.grant.ProfileID == g.ProfileID {
		changed := h.grant.Token != g.Token
		h.grant = g
		h.scheduleExpiry()
		if changed && h.current != nil {
			ctl := h.current
			go func() {
				if ctl.send(map[string]any{"type": "auth-refresh", "relayJwt": g.Token}) != nil {
					_ = ctl.socket.CloseNow()
				}
			}()
		}
		return nil
	}
	h.stopLocked()
	ctx, cancel := context.WithCancel(parent)
	h.cancel, h.grant = cancel, g
	h.scheduleExpiry()
	go h.run(ctx, h.generation)
	return nil
}

func (h *RelayHost) run(ctx context.Context, gen uint64) {
	backoff := time.Second
	for ctx.Err() == nil {
		h.mu.Lock()
		if gen != h.generation {
			h.mu.Unlock()
			return
		}
		g := h.grant
		h.mu.Unlock()
		if time.Now().UnixMilli() >= g.ExpiresAt {
			return
		}
		attempt, cancel := context.WithCancel(ctx)
		ctl, opens, err := h.connect(attempt, g)
		if err == nil {
			h.mu.Lock()
			if gen != h.generation {
				h.mu.Unlock()
				cancel()
				_ = ctl.socket.CloseNow()
				return
			}
			h.current = ctl
			h.mu.Unlock()
			backoff = time.Second
			for _, op := range opens {
				ctl.attach(op)
			}
			ctl.read()
			h.mu.Lock()
			if h.current == ctl {
				h.current = nil
			}
			h.mu.Unlock()
			_ = ctl.socket.CloseNow()
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(30*time.Second, backoff*2)
	}
}

func (h *RelayHost) connect(parent context.Context, g orcarpc.RelaySession) (*relayControl, []relayOpen, error) {
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	payload, _ := json.Marshal(map[string]any{"v": 1, "relayHostId": g.HostID})
	req, err := http.NewRequestWithContext(ctx, "POST", h.director+"/v1/assign", bytes.NewReader(payload))
	if err != nil {
		return nil, nil, errRelayOffline
	}
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := h.client.Do(req)
	if err != nil {
		return nil, nil, errRelayOffline
	}
	defer res.Body.Close()
	var a struct {
		V               int
		CellURL, Lease  string
		AssignmentEpoch *int64
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&a) != nil || a.V != 1 || a.AssignmentEpoch == nil || *a.AssignmentEpoch < 0 || a.Lease == "" {
		return nil, nil, errRelayOffline
	}
	u, err := url.Parse(a.CellURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || a.CellURL != "https://"+u.Host {
		return nil, nil, errRelayOffline
	}
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+g.Token)
	headers.Set("X-Orca-Host-Capabilities", "pending-conn-details")
	socket, _, err := websocket.Dial(ctx, "wss://"+u.Host+"/v1/host/control", &websocket.DialOptions{HTTPClient: h.client, HTTPHeader: headers})
	if err != nil {
		return nil, nil, errRelayOffline
	}
	success := false
	defer func() {
		if !success {
			_ = socket.CloseNow()
		}
	}()
	socket.SetReadLimit(64 << 10)
	key := h.opts.KeyFunc()
	if key == nil {
		return nil, nil, errRelayOffline
	}
	hello := map[string]any{"type": "host-hello", "v": 1, "relayHostId": g.HostID, "hostPublicKeyB64": base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), "assignmentEpoch": *a.AssignmentEpoch, "appVersion": g.Version}
	var challenge relayChallenge
	if wsjson.Write(ctx, socket, hello) != nil || wsjson.Read(ctx, socket, &challenge) != nil {
		return nil, nil, errRelayOffline
	}
	proof, err := relayProof(challenge, g, a.CellURL, *a.AssignmentEpoch, key)
	if err != nil {
		return nil, nil, err
	}
	var ack struct {
		Type         string
		V            int
		Generation   *int64
		PendingConns []relayOpen
	}
	if wsjson.Write(ctx, socket, map[string]any{"type": "host-challenge-ack", "challengeId": challenge.ChallengeID, "proofB64": proof}) != nil || wsjson.Read(ctx, socket, &ack) != nil || ack.Type != "host-hello-ack" || ack.V != 1 || ack.Generation == nil || *ack.Generation < 0 {
		return nil, nil, errRelayOffline
	}
	success = true
	return &relayControl{ctx: parent, socket: socket, host: h, origin: a.CellURL, epoch: *a.AssignmentEpoch, generation: *ack.Generation, owner: g.Owner(), hostID: g.HostID, replies: map[string]chan map[string]any{}, slots: make(chan struct{}, 8)}, ack.PendingConns, nil
}

func (c *relayControl) send(v any) error {
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	return wsjson.Write(ctx, c.socket, v)
}

func (c *relayControl) keepAlive() {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
			err := c.socket.Ping(ctx)
			cancel()
			if err != nil {
				_ = c.socket.CloseNow()
				return
			}
		}
	}
}

func (c *relayControl) read() {
	go c.keepAlive()
	go c.flushRevocations()
	for c.ctx.Err() == nil {
		var msg map[string]any
		err := wsjson.Read(c.ctx, c.socket, &msg)
		if err != nil {
			return
		}
		switch msg["type"] {
		case "ping":
			if c.send(map[string]any{"type": "pong", "t": msg["t"]}) != nil {
				return
			}
		case "conn-open":
			data, _ := json.Marshal(msg)
			var op relayOpen
			if json.Unmarshal(data, &op) == nil {
				c.attach(op)
			}
		case "drain":
			return
		default:
			id, _ := msg["reqId"].(string)
			if id == "" && msg["type"] == "control-error" {
				return
			}
			c.mu.Lock()
			if ch := c.replies[id]; ch != nil {
				select {
				case ch <- msg:
				default:
				}
			}
			c.mu.Unlock()
		}
	}
}

func (c *relayControl) request(ctx context.Context, msg map[string]any, expect string) (map[string]any, error) {
	id, _ := msg["reqId"].(string)
	if id == "" || len(id) > 128 {
		return nil, errors.New("invalid Relay request ID")
	}
	ch := make(chan map[string]any, 1)
	c.mu.Lock()
	if c.replies[id] != nil {
		c.mu.Unlock()
		return nil, errors.New("Relay request already pending")
	}
	c.replies[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.replies, id); c.mu.Unlock() }()
	if c.send(msg) != nil {
		return nil, errRelayOffline
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, errRelayOffline
	case <-time.After(12 * time.Second):
		return nil, errRelayOffline
	case reply := <-ch:
		if reply["type"] != expect {
			return nil, errors.New("Orca Relay refused the request")
		}
		delete(reply, "type")
		return reply, nil
	}
}

func (c *relayControl) attach(op relayOpen) {
	if op.ConnID == "" || op.ConnID == "." || op.ConnID == ".." || len(op.ConnID) > 128 || !relayHash(op.ConnTicket) || op.RelayDeviceID == "" || (op.Kind != "invite" && op.Kind != "resume") {
		return
	}
	if !c.host.opts.Registry.relayBound("", op.RelayDeviceID, c.hostID, c.owner) {
		return
	}
	select {
	case c.slots <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-c.slots }()
		ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
		defer cancel()
		headers := http.Header{}
		headers.Set("X-Orca-Host-Data-Ticket", op.ConnTicket)
		headers.Set("X-Orca-Host-Data-Generation", fmt.Sprint(c.generation))
		endpoint := "wss" + strings.TrimPrefix(c.origin, "https") + "/v1/host/data/" + url.PathEscape(op.ConnID)
		socket, res, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: c.host.client, HTTPHeader: headers})
		if err != nil {
			return
		}
		defer socket.CloseNow()
		if res.Header.Get("X-Orca-Data-Attached") != "1" {
			if wsjson.Write(ctx, socket, map[string]any{"v": 1, "type": "host-data-auth", "connTicket": op.ConnTicket, "generation": c.generation}) != nil {
				return
			}
		}
		socket.SetReadLimit(readLimit)
		opts := c.host.opts
		key := opts.KeyFunc()
		if key == nil {
			return
		}
		auth := &registryAuthenticator{registry: opts.Registry, sourceClass: "relay", control: c, open: op}
		serveConnection(c.ctx, socket, key, auth, opts.Registry, opts.Dispatch, connPeer{source: "relay", diag: opts.Diag})
	}()
}

func (h *RelayHost) scheduleExpiry() {
	if h.timer != nil {
		h.timer.Stop()
	}
	h.timer = time.AfterFunc(time.Until(time.UnixMilli(h.grant.ExpiresAt)), func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if time.Now().UnixMilli() >= h.grant.ExpiresAt {
			h.stopLocked()
		}
	})
}

func (h *RelayHost) StopSession(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if id != "" && h.grant.SessionID == id {
		h.stopLocked()
	}
}
func (h *RelayHost) Ready() bool       { return h.active() != nil }
func (h *RelayHost) SessionID() string { h.mu.Lock(); defer h.mu.Unlock(); return h.grant.SessionID }
