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
)

// LocalClient communicates with orcad over the owner-only local NDJSON socket or Named Pipe.
// It enforces MaxLocalFrameBytes, filters {"_keepalive":true} heartbeats, and validates socket ownership on Unix.
type LocalClient struct {
	endpoint  string
	authToken string
	reqSeq    atomic.Uint64
}

func NewLocalClient(endpoint, authToken string) *LocalClient {
	return &LocalClient{
		endpoint:  endpoint,
		authToken: authToken,
	}
}

// Call executes a single unary NDJSON RPC call over the local owner transport.
func (c *LocalClient) Call(ctx context.Context, method string, params any, out any) error {
	if c == nil || c.endpoint == "" {
		return errors.New("orcarpc/local: missing endpoint")
	}
	conn, err := dialLocalEndpoint(ctx, c.endpoint)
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
		ID:        id,
		AuthToken: c.authToken,
		Method:    method,
		Params:    params,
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

	resp, err := readLocalResponse(conn, id)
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

func readLocalResponse(conn net.Conn, wantID string) (Response, error) {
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
