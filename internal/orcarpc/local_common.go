package orcarpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// LocalClient communicates with orcad over the owner-only local NDJSON socket or Named Pipe.
// Before sending the bearer authToken, it verifies the kernel peer's OS account, PID, and creation time.
type LocalClient struct {
	endpoint            string
	authToken           string
	expected            orcad.PeerExpectation
	expectedSource      *ExpectedRuntimeSource
	requirePeerIdentity bool
	reqSeq              atomic.Uint64
}

func (c *LocalClient) SetExpectedRuntimeSource(src *ExpectedRuntimeSource) {
	if c != nil {
		c.expectedSource = src
	}
}

func ConnectLocal(ctx context.Context, userDataRoot string) (*LocalClient, error) {
	_ = ctx
	meta, err := orcad.ReadRuntimeMetadata(userDataRoot)
	if err != nil {
		return nil, err
	}
	return NewLocalClientFromMetadata(meta)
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
	if c == nil || c.endpoint == "" {
		return errors.New("orcarpc/local: missing endpoint")
	}
	if c.requirePeerIdentity && (c.expected.PID <= 0 || c.expected.StartedAtMS <= 0) {
		return &orcad.PeerIdentityMismatchError{Reason: "missing required expected peer pid or creation time"}
	}
	conn, err := dialLocalEndpoint(ctx, c.endpoint, c.expected)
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
		AuthToken:             c.authToken,
		Method:                method,
		Params:                params,
		ExpectedRuntimeSource: c.expectedSource,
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

	resp, err := readLocalResponse(conn, id, c.expected.RuntimeID)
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

// SanitizedPairedDevice mirrors pairing.listDevices (tokens stripped server-side).
type SanitizedPairedDevice struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Scope      string `json:"scope"`
	Reach      string `json:"reach"`
	PairedAt   int64  `json:"pairedAt"`
	LastSeenAt int64  `json:"lastSeenAt"`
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
	if err := c.Call(ctx, "pairing.listDevices", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return res.Devices, nil
}
