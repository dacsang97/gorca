// Package orcacloud owns desktop sign-in. Only the account summary leaves the package.
package orcacloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

const (
	authBase = "https://login.onorca.dev/v1/desktop/auth/"
	service  = "GOrca Orca Cloud"
)

var (
	errStorage = errors.New("Can't access this profile's system credential store.")
	errInvalid = errors.New("Orca Cloud returned an invalid session.")
	errExpired = errors.New("Orca Cloud session expired. Sign in again.")
)

type Account struct {
	Relay     bool
	Email     string
	ExpiresAt time.Time
}

type session struct {
	Capabilities struct {
		Flags struct {
			Relay   bool `json:"relay.use"`
			HostKey bool `json:"connector.hostKey"`
		} `json:"flags"`
	} `json:"capabilities"`
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresAt    int64  `json:"expiresAt"`
	Cloud        struct {
		ActiveOrgID    string `json:"activeOrgId"`
		CloudProfileID string `json:"cloudProfileId"`
		UserID         string `json:"userId"`
		Email          string `json:"email"`
	} `json:"cloud"`
}

func (s session) valid() bool {
	return s.AccessToken != "" && s.RefreshToken != "" && s.ExpiresAt > 0 && s.Cloud.UserID != "" && s.Cloud.CloudProfileID != "" && s.Cloud.Email != ""
}

func (s session) account() Account {
	return Account{Relay: s.Capabilities.Flags.Relay, Email: s.Cloud.Email, ExpiresAt: time.UnixMilli(s.ExpiresAt)}
}

type Client struct {
	profile, key, base, connector, dir string
	mu                                 sync.Mutex
}

func New(root, profile string) *Client {
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(root+"\x00"+profile)))
	return &Client{profile: profile, key: key, base: authBase, connector: "https://connector.orca.dev/v1/connector/", dir: filepath.Join(root, "gorca-cloud", key)}
}

var transport = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c *Client) post(ctx context.Context, endpoint string, body map[string]string, bearer string, out *session) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return errInvalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+endpoint, bytes.NewReader(payload))
	if err != nil {
		return errInvalid
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := transport.Do(req)
	if err != nil {
		return errors.New("Can't reach Orca Cloud. Check your connection and try again.")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized && endpoint == "refresh" {
		var failure struct{ Error string }
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure) == nil && failure.Error == "invalid_refresh_token" {
			return errExpired
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Orca Cloud rejected %s (HTTP %d).", endpoint, resp.StatusCode)
	}
	if out != nil && (json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out) != nil || !out.valid() || out.ExpiresAt <= time.Now().UnixMilli()) {
		return errInvalid
	}
	return nil
}

func (c *Client) read() (session, error) {
	raw, err := keyring.Get(service, c.key)
	if errors.Is(err, keyring.ErrNotFound) {
		return session{}, nil
	}
	if err != nil {
		return session{}, errStorage
	}
	var s session
	if json.Unmarshal([]byte(raw), &s) != nil || !s.valid() {
		return session{}, errInvalid
	}
	return s, nil
}

func (c *Client) save(s session) (Account, error) {
	data, err := json.Marshal(s)
	if err != nil || keyring.Set(service, c.key, string(data)) != nil {
		return Account{}, errStorage
	}
	return s.account(), nil
}

func (c *Client) forget() error {
	if err := keyring.Delete(service, c.key); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return errStorage
	}
	return nil
}

// Restore refreshes only near expiry. A temporary network failure keeps the saved login.
func (c *Client) Restore(ctx context.Context) (Account, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	old, err := c.read()
	if err != nil || old.RefreshToken == "" {
		return Account{}, err
	}
	if time.Until(old.account().ExpiresAt) > time.Minute {
		return old.account(), nil
	}
	var next session
	err = c.post(ctx, "refresh", map[string]string{"refreshToken": old.RefreshToken}, "", &next)
	if err == nil || errors.Is(err, errExpired) {
		// A profile switch may have completed another login while this request was in flight.
		current, readErr := c.read()
		if readErr != nil {
			return Account{}, readErr
		}
		if current.RefreshToken != old.RefreshToken {
			if current.RefreshToken == "" {
				return Account{}, nil
			}
			return current.account(), nil
		}
	}
	if errors.Is(err, errExpired) {
		if e := c.forget(); e != nil {
			return Account{}, e
		}
		return Account{}, err
	}
	if err != nil {
		return old.account(), err
	}
	if next.Cloud.UserID != old.Cloud.UserID || next.Cloud.CloudProfileID != old.Cloud.CloudProfileID {
		return old.account(), errInvalid
	}
	return c.save(next)
}

func (c *Client) SignOut(ctx context.Context) (Account, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	old, err := c.read()
	if err != nil && !errors.Is(err, errInvalid) {
		return Account{}, err
	}
	if err := c.forget(); err != nil {
		return old.account(), err
	}
	if old.RefreshToken != "" && c.post(ctx, "logout", map[string]string{"refreshToken": old.RefreshToken}, old.AccessToken, nil) != nil {
		return Account{}, errors.New("Signed out locally. Orca Cloud could not confirm revocation.")
	}
	return Account{}, nil
}
