package paired

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type relayBinding struct {
	Host   string `json:"relayHostId"`
	Device string `json:"relayDeviceId"`
	Owner  string `json:"ownerIdentityKey"`
}

func (a *registryAuthenticator) binding() *relayBinding {
	if a.control == nil {
		return nil
	}
	return &relayBinding{a.control.hostID, a.open.RelayDeviceID, a.control.owner}
}

// Check the binding before promoting an exchange or retiring a pairing ticket.
func (d *DeviceEntry) matchesRelay(expected *relayBinding) bool {
	if expected == nil {
		return d.PairingReach != "relay"
	}
	var b relayBinding
	return d.Scope == "mobile" && d.PairingReach == "relay" && json.Unmarshal(d.RelayBinding, &b) == nil && b == *expected
}

func (r *DeviceRegistry) relayBound(caller, device, host, owner string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	for _, d := range r.devices {
		if d.Scope != "mobile" || (caller != "" && d.DeviceID != caller) {
			continue
		}
		if d.matchesRelay(&relayBinding{host, device, owner}) {
			return true
		}
	}
	return false
}

func (r *DeviceRegistry) bindRelay(b relayBinding) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	for i := range r.devices {
		d := &r.devices[i]
		if d.DeviceID == b.Device && d.PairingReach == "relay" && d.Scope == "mobile" {
			d.RelayBinding, _ = json.Marshal(b)
			return r.saveLocked()
		}
	}
	return errRelayOffline
}

func (c *relayControl) endpoint() map[string]any {
	return map[string]any{"v": 1, "directorUrl": c.host.director, "cellUrl": c.origin, "assignmentEpoch": c.epoch, "relayHostId": c.hostID, "e2eeFraming": 2}
}

func relayHash(s string) bool {
	_, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(s) == 43 && !strings.ContainsAny(s, "\r\n")
}

func (h *RelayHost) CreateOffer(ctx context.Context, ownerApp bool, endpoint, key string) (orcarpc.CreatePairingOfferResult, error) {
	var empty orcarpc.CreatePairingOfferResult
	c := h.active()
	if c == nil {
		return empty, errRelayOffline
	}
	r := h.opts.Registry
	out, err := r.CreateOffer(CreateOfferRequest{Scope: "mobile", Reach: "relay", OwnerApp: ownerApp, Rotate: true, TTL: MobileOfferTTL}, endpoint, key, nil)
	if err != nil {
		return empty, err
	}
	success := false
	defer func() {
		if !success {
			_, _ = r.RevokeDevice(out.DeviceID)
		}
	}()
	reqID, err := orcad.NewUUIDv4()
	if err != nil {
		return empty, err
	}
	reply, err := c.request(ctx, map[string]any{"type": "invite-create", "reqId": reqID, "relayDeviceId": out.DeviceID}, "invite-created")
	if err != nil {
		return empty, err
	}
	token, _ := reply["inviteToken"].(string)
	expires, _ := reply["expiresAt"].(float64)
	now := time.Now().UnixMilli()
	if !relayHash(token) || int64(expires) <= now || int64(expires) > now+630000 || h.active() != c {
		return empty, errRelayOffline
	}
	if err = r.bindRelay(relayBinding{c.hostID, out.DeviceID, c.owner}); err != nil {
		return empty, err
	}
	const prefix = "orca://pair?code="
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(out.PairingURL, prefix))
	var offer map[string]any
	if err != nil || json.Unmarshal(raw, &offer) != nil {
		return empty, errRelayOffline
	}
	relay := c.endpoint()
	relay["inviteToken"], relay["inviteExpiresAt"] = token, expires
	offer["relay"] = relay
	raw, err = json.Marshal(offer)
	if err != nil {
		return empty, err
	}
	out.PairingURL = prefix + base64.RawURLEncoding.EncodeToString(raw)
	mode := "automatic"
	out.Endpoint, out.ConnectionMode = nil, &mode
	out.ExpiresAt = min(out.ExpiresAt, int64(expires))
	success = true
	return out, nil
}

func (h *RelayHost) PhoneRPC(ctx context.Context, p *Principal, method string, raw json.RawMessage) (map[string]any, error) {
	out := map[string]any{"v": 1, "relay": nil}
	if p == nil || p.relayControl == nil || h == nil || h.active() != p.relayControl {
		if method == "pairing.getEndpoints" {
			return out, nil
		}
		return nil, errRelayOffline
	}
	c, op := p.relayControl, p.relayOpen
	var q struct{ ReqID, NewResumeTokenHash, ExpectedCurrentHash, InstallReqID, ResumeConfirmReqID string }
	if len(raw) > 0 && json.Unmarshal(raw, &q) != nil {
		return nil, errors.New("invalid Relay request")
	}
	if method == "pairing.provisionRelay" {
		if op.Kind != "invite" || !relayHash(q.NewResumeTokenHash) || (q.ExpectedCurrentHash != "" && !relayHash(q.ExpectedCurrentHash)) {
			return nil, errors.New("invalid Relay credentials")
		}
		msg := map[string]any{"type": "device-credential-install", "v": 1, "reqId": q.ReqID, "relayDeviceId": op.RelayDeviceID, "newResumeTokenHash": q.NewResumeTokenHash, "authorization": map[string]string{"mode": "relay-basis", "basisConnId": op.ConnID}}
		if q.ExpectedCurrentHash != "" {
			msg["expectedCurrentHash"] = q.ExpectedCurrentHash
		}
		return c.request(ctx, msg, "device-credential-installed")
	}
	out["relay"] = c.endpoint()
	var err error
	if q.InstallReqID != "" {
		out["installStatus"], err = c.request(ctx, map[string]any{"type": "device-credential-install-status", "v": 1, "reqId": q.InstallReqID, "relayDeviceId": op.RelayDeviceID}, "device-credential-install-status-result")
		if err != nil {
			return nil, err
		}
	}
	if q.ResumeConfirmReqID != "" {
		if op.Kind != "resume" {
			return nil, errors.New("Relay resume unavailable")
		}
		out["resumeConfirmation"], err = c.request(ctx, map[string]any{"type": "device-resume-confirm", "v": 1, "reqId": q.ResumeConfirmReqID, "basisConnId": op.ConnID}, "device-resume-confirmed")
	}
	return out, err
}
