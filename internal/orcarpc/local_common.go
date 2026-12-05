package orcarpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// LocalClient communicates with orcad over the owner-only local NDJSON socket or Named Pipe.
// Before sending the bearer authToken, it verifies the kernel peer's OS account, PID, and creation time.
// When `userDataRoot` is set, `Call` automatically refreshes `orca-runtime.json` if the daemon restarted.
type LocalClient struct {
	mu                  sync.RWMutex
	userDataRoot        string
	endpoint            string
	authToken           string
	expected            orcad.PeerExpectation
	expectedSource      *ExpectedRuntimeSource
	ensureRuntime       func(context.Context) (*orcad.RuntimeMetadata, error)
	requirePeerIdentity bool
	reqSeq              atomic.Uint64
}

func (c *LocalClient) SetExpectedRuntimeSource(src *ExpectedRuntimeSource) {
	if c != nil {
		c.mu.Lock()
		c.expectedSource = src
		c.mu.Unlock()
	}
}

// SetEnsureRuntime wires an optional supervisor callback so LocalClient can respawn or re-attach
// `orcad` automatically if its Unix socket / Named Pipe disappeared while the desktop UI stayed open.
func (c *LocalClient) SetEnsureRuntime(fn func(context.Context) (*orcad.RuntimeMetadata, error)) {
	if c != nil {
		c.mu.Lock()
		c.ensureRuntime = fn
		c.mu.Unlock()
	}
}

// SetUserDataRoot enables automatic local socket refresh from `<dir>/orca-runtime.json`
// whenever the detached `orcad` daemon restarts under a new PID/socket name.
func (c *LocalClient) SetUserDataRoot(dir string) {
	if c != nil {
		c.mu.Lock()
		c.userDataRoot = strings.TrimSpace(dir)
		c.mu.Unlock()
	}
}

func (c *LocalClient) applyRuntimeMetadata(meta *orcad.RuntimeMetadata) bool {
	if meta == nil || meta.PID <= 0 || meta.StartedAt <= 0 || meta.RuntimeID == "" {
		return false
	}
	tr, ok := meta.FindTransport("unix", "named-pipe")
	if !ok || tr.Endpoint == "" {
		return false
	}
	c.mu.Lock()
	changed := c.endpoint != tr.Endpoint || c.authToken != meta.AuthToken || c.expected.PID != meta.PID || c.expected.RuntimeID != meta.RuntimeID
	c.endpoint = tr.Endpoint
	c.authToken = meta.AuthToken
	c.requirePeerIdentity = true
	c.expected = orcad.PeerExpectation{
		PID:         meta.PID,
		StartedAtMS: meta.StartedAt,
		RuntimeID:   meta.RuntimeID,
	}
	c.mu.Unlock()
	return changed
}

func (c *LocalClient) reloadFromUserDataRoot() bool {
	c.mu.RLock()
	dir := c.userDataRoot
	c.mu.RUnlock()
	if dir == "" {
		return false
	}
	meta, err := orcad.ReadRuntimeMetadata(dir)
	if err != nil {
		return false
	}
	return c.applyRuntimeMetadata(meta)
}

func (c *LocalClient) recoverConn(ctx context.Context) (net.Conn, error) {
	tryDialCurrent := func() (net.Conn, error) {
		c.mu.RLock()
		ep := c.endpoint
		exp := c.expected
		c.mu.RUnlock()
		if ep == "" {
			return nil, errors.New("orcarpc/local: missing endpoint")
		}
		return dialLocalEndpoint(ctx, ep, exp)
	}

	c.mu.RLock()
	hasRoot := c.userDataRoot != ""
	ensureFn := c.ensureRuntime
	c.mu.RUnlock()

	if hasRoot {
		for attempt := 0; attempt < 6; attempt++ {
			if attempt > 0 {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(150 * time.Millisecond):
				}
			}
			c.reloadFromUserDataRoot()
			if conn, err := tryDialCurrent(); err == nil {
				return conn, nil
			}
		}
	}
	if ensureFn != nil {
		if meta, err := ensureFn(ctx); err == nil && meta != nil {
			c.applyRuntimeMetadata(meta)
			if conn, dErr := tryDialCurrent(); dErr == nil {
				return conn, nil
			}
		}
	}
	return nil, errors.New("orcarpc/local: recovery unsuccessful")
}

func ConnectLocal(ctx context.Context, userDataRoot string) (*LocalClient, error) {
	_ = ctx
	meta, err := orcad.ReadRuntimeMetadata(userDataRoot)
	if err != nil {
		return nil, err
	}
	lc, err := NewLocalClientFromMetadata(meta)
	if err != nil {
		return nil, err
	}
	lc.SetUserDataRoot(userDataRoot)
	return lc, nil
}

func (c *LocalClient) Close() error { return nil }

func NewLocalClient(endpoint, authToken string) *LocalClient {
	return &LocalClient{
		endpoint:  endpoint,
		authToken: authToken,
	}
}

func NewVerifiedLocalClient(endpoint, authToken string, expected orcad.PeerExpectation) *LocalClient {
	return &LocalClient{
		endpoint:            endpoint,
		authToken:           authToken,
		expected:            expected,
		requirePeerIdentity: true,
	}
}

func NewLocalClientFromMetadata(meta *orcad.RuntimeMetadata) (*LocalClient, error) {
	if meta == nil {
		return nil, errors.New("orcarpc/local: nil runtime metadata")
	}
	if meta.PID <= 0 || meta.StartedAt <= 0 || meta.RuntimeID == "" {
		return nil, errors.New("orcarpc/local: runtime metadata missing pid, startedAt, or runtimeId")
	}
	tr, ok := meta.FindTransport("unix", "named-pipe")
	if !ok || tr.Endpoint == "" {
		return nil, errors.New("orcarpc/local: runtime metadata has no local socket or named-pipe transport")
	}
	return &LocalClient{
		endpoint:            tr.Endpoint,
		authToken:           meta.AuthToken,
		requirePeerIdentity: true,
		expected: orcad.PeerExpectation{
			PID:         meta.PID,
			StartedAtMS: meta.StartedAt,
			RuntimeID:   meta.RuntimeID,
		},
	}, nil
}

// Call executes a single unary NDJSON RPC call over the verified local owner transport.
func (c *LocalClient) Call(ctx context.Context, method string, params any, out any) error {
	if c == nil {
		return errors.New("orcarpc/local: missing endpoint")
	}
	c.mu.RLock()
	endpoint := c.endpoint
	authToken := c.authToken
	expected := c.expected
	expectedSource := c.expectedSource
	requirePeer := c.requirePeerIdentity
	c.mu.RUnlock()

	if endpoint == "" {
		return errors.New("orcarpc/local: missing endpoint")
	}
	if requirePeer && (expected.PID <= 0 || expected.StartedAtMS <= 0) {
		return &orcad.PeerIdentityMismatchError{Reason: "missing required expected peer pid or creation time"}
	}
	conn, err := dialLocalEndpoint(ctx, endpoint, expected)
	if err != nil {
		if rConn, rErr := c.recoverConn(ctx); rErr == nil {
			conn = rConn
			err = nil
			c.mu.RLock()
			endpoint = c.endpoint
			authToken = c.authToken
			expected = c.expected
			c.mu.RUnlock()
		}
	}
	if err != nil {
		return err
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	id := fmt.Sprintf("local-%d", c.reqSeq.Add(1))
	req := Request{
		ID:                    id,
		AuthToken:             authToken,
		Method:                method,
		Params:                params,
		ExpectedRuntimeSource: expectedSource,
	}
	line, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("orcarpc/local: marshal %s: %w", method, err)
	}
	if len(line)+1 > MaxLocalFrameBytes {
		return fmt.Errorf("orcarpc/local: request %s exceeds %d byte limit", method, MaxLocalFrameBytes)
	}
	line = append(line, '\n')
	if _, err := conn.Write(line); err != nil {
		return fmt.Errorf("orcarpc/local: write %s: %w", method, err)
	}

	resp, err := readLocalResponse(conn, id, expected.RuntimeID)
	if err != nil {
		return fmt.Errorf("orcarpc/local: read %s: %w", method, err)
	}
	if !resp.OK {
		if resp.Error != nil {
			return resp.Error
		}
		return fmt.Errorf("orcarpc/local: %s failed without error detail", method)
	}
	if out != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			return fmt.Errorf("orcarpc/local: decode %s result: %w", method, err)
		}
	}
	return nil
}

func readLocalResponse(conn net.Conn, wantID, wantRuntimeID string) (Response, error) {
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), MaxLocalFrameBytes)
	for sc.Scan() {
		raw := sc.Bytes()
		if len(raw) == 0 {
			continue
		}
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			return Response{}, fmt.Errorf("invalid ndjson frame: %w", err)
		}
		if resp.Keepalive {
			continue
		}
		if resp.ID != "" && resp.ID != wantID {
			continue
		}
		if wantRuntimeID != "" {
			if resp.Meta == nil || resp.Meta.RuntimeID != wantRuntimeID {
				gotID := ""
				if resp.Meta != nil {
					gotID = resp.Meta.RuntimeID
				}
				return Response{}, fmt.Errorf("runtimeId mismatch: got %q, want %q", gotID, wantRuntimeID)
			}
		}
		return resp, nil
	}
	if err := sc.Err(); err != nil {
		return Response{}, err
	}
	return Response{}, errors.New("connection closed before response")
}

// CreatePairingOfferParams mirrors ref/orca PairingCreateOfferParamsSchema (including fork `reach`).
type CreatePairingOfferParams struct {
	Scope               string `json:"scope"`
	Address             string `json:"address,omitempty"`
	Relay               *bool  `json:"relay,omitempty"`
	EmbeddedTailnetOnly bool   `json:"embeddedTailnetOnly,omitempty"`
	Reach               string `json:"reach,omitempty"`
	GrantDesktopControl *bool  `json:"grantDesktopControl,omitempty"`
	Rotate              *bool  `json:"rotate,omitempty"`
}

// CreatePairingOfferResult mirrors ref/orca PairingCreateOfferResult.
type CreatePairingOfferResult struct {
	Available      bool    `json:"available"`
	Scope          string  `json:"scope,omitempty"`
	PairingURL     string  `json:"pairingUrl,omitempty"`
	Endpoint       *string `json:"endpoint,omitempty"`
	DeviceID       string  `json:"deviceId,omitempty"`
	WebClientURL   *string `json:"webClientUrl,omitempty"`
	ConnectionMode *string `json:"connectionMode,omitempty"`
	QR             *string `json:"qr,omitempty"`
	Reason         string  `json:"reason,omitempty"`
	Guidance       string  `json:"guidance,omitempty"`
}

// SanitizedPairedDevice mirrors `PairingDeviceSummary` in `pairing-device-admin-contract.ts` (tokens stripped server-side).
type SanitizedPairedDevice struct {
	DeviceID   string `json:"deviceId"`
	Name       string `json:"name"`
	Scope      string `json:"scope"`
	PairedAt   int64  `json:"pairedAt"`
	LastSeenAt *int64 `json:"lastSeenAt"`
}

func (d *SanitizedPairedDevice) UnmarshalJSON(raw []byte) error {
	type alias SanitizedPairedDevice
	var decoded struct {
		alias
		LegacyID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	*d = SanitizedPairedDevice(decoded.alias)
	if d.DeviceID == "" && decoded.LegacyID != "" {
		d.DeviceID = decoded.LegacyID
	}
	return nil
}

type ListDevicesResult struct {
	Devices []SanitizedPairedDevice `json:"devices"`
}

func (c *LocalClient) CreatePairingOffer(ctx context.Context, params CreatePairingOfferParams) (*CreatePairingOfferResult, error) {
	var res CreatePairingOfferResult
	if err := c.Call(ctx, "pairing.createOffer", params, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *LocalClient) ListPairedDevices(ctx context.Context) ([]SanitizedPairedDevice, error) {
	var res ListDevicesResult
	if err := c.Call(ctx, "pairing.listDevices", nil, &res); err != nil {
		return nil, err
	}
	return res.Devices, nil
}
