package orcacloud

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
)

type connector struct {
	client  *Client
	user    string
	token   string
	expires time.Time
}

type refusal struct {
	status int
	code   string
}

func (r refusal) Error() string {
	if r.code != "" {
		return fmt.Sprintf("Orca Cloud connector returned %s (HTTP %d).", r.code, r.status)
	}
	return fmt.Sprintf("Orca Cloud connector returned HTTP %d.", r.status)
}

func (r refusal) Is(target error) bool {
	other, ok := target.(refusal)
	return ok && other.status == r.status && (other.code == "" || other.code == r.code)
}

var connectorHTTP = &http.Client{Timeout: 70 * time.Second, CheckRedirect: transport.CheckRedirect}

func request(ctx context.Context, method, endpoint, bearer string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return errInvalid
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := connectorHTTP.Do(req)
	if err != nil {
		return errors.New("Could not reach the Orca Cloud connector.")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure)
		return refusal{status: resp.StatusCode, code: failure.Error}
	}
	if out != nil && json.NewDecoder(io.LimitReader(resp.Body, 3<<20)).Decode(out) != nil {
		return errors.New("Unreadable Orca Cloud connector response.")
	}
	return nil
}

// Each GOrca profile has its own machine identity. Never claim the installation
// ID of an Electron instance, whose hello would replace its registered bots.
func (c *Client) hostIdentity() (ed25519.PrivateKey, error) {
	raw, err := keyring.Get(service+" host", c.key)
	if errors.Is(err, keyring.ErrNotFound) {
		raw = secret()
		err = keyring.Set(service+" host", c.key, raw)
	}
	seed, e := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || e != nil || len(seed) != ed25519.SeedSize {
		return nil, errStorage
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func (x *connector) mint(ctx context.Context) error {
	c := x.client
	if _, err := c.Restore(ctx); err != nil {
		return err
	}
	s, err := c.read()
	if err != nil {
		return err
	}
	if s.Cloud.UserID == "" || s.Cloud.UserID != x.user {
		return errExpired
	}
	private, err := c.hostIdentity()
	if err != nil {
		return err
	}
	enc := base64.RawURLEncoding.EncodeToString
	public := enc(private.Public().(ed25519.PublicKey))
	hash := sha256.Sum256([]byte(public))
	machine := enc(hash[:])
	body := map[string]any{"machineId": machine}
	if s.Capabilities.Flags.HostKey {
		nonce := secret()[:22]
		now := time.Now().UnixMilli()
		message := strings.Join([]string{"orca-connector-host-proof/v1", x.user, machine, public, strconv.FormatInt(now, 10), nonce, "mint"}, "\n")
		body["hostKey"] = map[string]any{"publicKey": public, "nonce": nonce, "signedAt": now, "signature": enc(ed25519.Sign(private, []byte(message)))}
	}
	var auth struct {
		ConnectorToken string
		ExpiresAt      int64
	}
	if err := request(ctx, "POST", c.base+"connector-token", s.AccessToken, body, &auth); err != nil {
		return err
	}
	if auth.ConnectorToken == "" || auth.ExpiresAt <= time.Now().UnixMilli() {
		return errInvalid
	}
	x.token, x.expires = auth.ConnectorToken, time.UnixMilli(auth.ExpiresAt)
	return nil
}

func (x *connector) call(ctx context.Context, method, path string, body, out any) error {
	if time.Until(x.expires) < 30*time.Second {
		if err := x.mint(ctx); err != nil {
			return err
		}
	}
	err := request(ctx, method, x.client.connector+path, x.token, body, out)
	if errors.Is(err, refusal{status: 401}) {
		x.expires = time.Time{}
		if mintErr := x.mint(ctx); mintErr != nil {
			return mintErr
		}
		err = request(ctx, method, x.client.connector+path, x.token, body, out)
		if errors.Is(err, refusal{status: 401}) {
			x.expires = time.Time{}
		}
	}
	return err
}
