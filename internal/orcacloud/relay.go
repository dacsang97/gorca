package orcacloud

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// RelayGrant uses the same rotating profile session as Cloud webhooks.
func (c *Client) RelayGrant(ctx context.Context, publicKey, version string) (orcarpc.RelaySession, error) {
	var g orcarpc.RelaySession
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(key) != 32 {
		return g, errors.New("Mobile pairing key unavailable.")
	}
	if _, err := c.Restore(ctx); err != nil {
		return g, err
	}
	s, err := c.read()
	if err != nil {
		return g, err
	}
	if s.AccessToken == "" {
		return g, errExpired
	}
	if !s.Capabilities.Flags.Relay {
		return g, errors.New("Orca Relay is unavailable for this account.")
	}
	hash := sha256.Sum256(key)
	id := base64.RawURLEncoding.EncodeToString(hash[:])[:16]
	var answer struct {
		RelayToken string
		ExpiresAt  int64
	}
	err = request(ctx, "POST", c.base+"relay-token", s.AccessToken, map[string]string{"relayHostId": id, "hostPublicKeyB64": publicKey}, &answer)
	if err != nil {
		return g, errors.New("Could not authorize Orca Relay. Check your account and connection.")
	}
	if answer.RelayToken == "" || answer.ExpiresAt <= time.Now().UnixMilli() {
		return g, errInvalid
	}
	return orcarpc.RelaySession{ProfileID: c.profile, UserID: s.Cloud.UserID, CloudProfileID: s.Cloud.CloudProfileID, OrganizationID: s.Cloud.ActiveOrgID, Token: answer.RelayToken, ExpiresAt: answer.ExpiresAt, HostID: id, Version: version}, nil
}
