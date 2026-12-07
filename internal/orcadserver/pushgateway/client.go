// Package pushgateway delivers notifications through the Orca push service.
package pushgateway

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const DefaultOrigin = "https://push.onorca.dev"

const (
	requestTimeout = 15 * time.Second
	requestLimit   = 16 << 10
	responseLimit  = 64 << 10
	renewalMargin  = time.Minute
	maxEpoch       = 1<<53 - 1
)

// ErrRejected marks a permanent refusal of the request as written.
var ErrRejected = errors.New("push gateway rejected request")

type Client struct {
	origin      string
	key         *ecdh.PrivateKey
	http        http.Client
	fingerprint string
	hostPublic  string

	mu          sync.Mutex
	session     session
	pending     *handshake
	negative    error
	negativeAt  time.Time
	negativeTTL time.Duration
}

type session struct {
	Token       string `json:"sessionToken"`
	ExpiresAt   int64  `json:"expiresAt"`
	Fingerprint string `json:"hostFingerprint"`
}

type handshake struct {
	done   chan struct{}
	result session
	err    error
}

type Result struct {
	RegistrationID string `json:"registrationId"`
	Status         string `json:"status"`
}

func New(origin string, key *ecdh.PrivateKey, httpClient *http.Client) (*Client, error) {
	if key == nil || key.Curve() != ecdh.X25519() {
		return nil, errors.New("push gateway requires an X25519 host key")
	}
	origin = strings.TrimSpace(origin)
	if origin == "" {
		origin = DefaultOrigin
	}
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") || u.ForceQuery || u.RawQuery != "" || strings.Contains(origin, "#") {
		return nil, errors.New("invalid push gateway origin")
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1")) {
		return nil, errors.New("push gateway requires HTTPS outside loopback")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return nil, errors.New("invalid push gateway port")
		}
		if !(u.Scheme == "https" && n == 443 || u.Scheme == "http" && n == 80) {
			host = net.JoinHostPort(host, strconv.FormatUint(n, 10))
		} else if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	httpCopy := *httpClient
	// Do not replay proofs, session tokens or phone tokens through redirects.
	httpCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	httpCopy.Jar = nil
	public := key.PublicKey().Bytes()
	sum := sha256.Sum256(public)
	return &Client{
		origin: u.Scheme + "://" + host, key: key, http: httpCopy,
		fingerprint: base64.RawURLEncoding.EncodeToString(sum[:12]), hostPublic: base64.StdEncoding.EncodeToString(public),
	}, nil
}

func (c *Client) Register(ctx context.Context, deviceID, platform, token, apnsEnvironment string) (string, error) {
	body := struct {
		V               int    `json:"v"`
		DeviceID        string `json:"deviceId"`
		Platform        string `json:"platform"`
		Token           string `json:"token"`
		APNSEnvironment string `json:"apnsEnvironment,omitempty"`
	}{1, deviceID, platform, token, apnsEnvironment}
	var response struct {
		RegistrationID string `json:"registrationId"`
	}
	if err := c.authorized(ctx, http.MethodPost, "/v1/devices", body, &response); err != nil {
		return "", err
	}
	if !validID(response.RegistrationID) {
		return "", fmt.Errorf("%w: invalid registration response", ErrRejected)
	}
	return response.RegistrationID, nil
}

func (c *Client) Send(ctx context.Context, registrationIDs []string, notification any) ([]Result, error) {
	body := struct {
		V               int      `json:"v"`
		RegistrationIDs []string `json:"registrationIds"`
		Notification    any      `json:"notification"`
	}{1, registrationIDs, notification}
	var response struct {
		Results []Result `json:"results"`
	}
	if err := c.authorized(ctx, http.MethodPost, "/v1/send", body, &response); err != nil {
		return nil, err
	}
	if response.Results == nil || len(response.Results) > 64 {
		return nil, fmt.Errorf("%w: invalid send response", ErrRejected)
	}
	for _, result := range response.Results {
		if !validID(result.RegistrationID) {
			return nil, fmt.Errorf("%w: invalid send result registration", ErrRejected)
		}
		switch result.Status {
		case "queued", "dead", "rate_limited", "error":
		default:
			return nil, fmt.Errorf("%w: invalid send result status", ErrRejected)
		}
	}
	return response.Results, nil
}

func (c *Client) Delete(ctx context.Context, registrationID string) error {
	if !validID(registrationID) || registrationID == "." || registrationID == ".." {
		return fmt.Errorf("%w: invalid registration id", ErrRejected)
	}
	return c.authorized(ctx, http.MethodDelete, "/v1/devices/"+url.PathEscape(registrationID), nil, nil)
}

func validID(id string) bool { return len(id) > 0 && len(id) <= 512 }

func (c *Client) authorized(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%w: cannot encode request", ErrRejected)
		}
		if len(payload) > requestLimit {
			return fmt.Errorf("%w: request exceeds gateway size limit", ErrRejected)
		}
	}
	var stale string
	for range 2 {
		s, err := c.ensureSession(ctx, stale)
		if err != nil {
			return err
		}
		err = c.request(ctx, method, path, s.Token, payload, out, false)
		if !errors.Is(err, statusError(http.StatusUnauthorized)) {
			return err
		}
		stale = s.Token
	}
	// A fresh session also failed. Invalidate it without attempting a third request.
	c.mu.Lock()
	c.invalidate(stale)
	c.mu.Unlock()
	return statusError(http.StatusUnauthorized)
}

func (c *Client) invalidate(stale string) {
	if stale != "" && c.session.Token == stale {
		c.session = session{}
	}
}

func (c *Client) ensureSession(ctx context.Context, stale string) (session, error) {
	if err := ctx.Err(); err != nil {
		return session{}, err
	}
	c.mu.Lock()
	c.invalidate(stale)
	if c.session.ExpiresAt > time.Now().Add(renewalMargin).UnixMilli() {
		s := c.session
		c.mu.Unlock()
		return s, nil
	}
	if age := time.Since(c.negativeAt); age >= 0 && age < c.negativeTTL {
		err := c.negative
		c.mu.Unlock()
		return session{}, err
	}
	if p := c.pending; p != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return session{}, ctx.Err()
		case <-p.done:
			return p.result, p.err
		}
	}
	p := &handshake{done: make(chan struct{})}
	c.pending = p
	c.mu.Unlock()

	p.result, p.err = c.openSession(ctx)

	c.mu.Lock()
	c.pending = nil
	switch {
	case p.err == nil:
		c.session = p.result
		c.negative, c.negativeTTL = nil, 0
	case errors.Is(p.err, ErrRejected):
		c.negative, c.negativeAt, c.negativeTTL = p.err, time.Now(), 30*time.Second
	case errors.Is(p.err, statusError(http.StatusTooManyRequests)):
		c.negative, c.negativeAt, c.negativeTTL = p.err, time.Now(), time.Minute
	}
	close(p.done)
	c.mu.Unlock()
	return p.result, p.err
}

func (c *Client) openSession(ctx context.Context) (session, error) {
	payload, _ := json.Marshal(struct {
		V             int    `json:"v"`
		HostPublicKey string `json:"hostPublicKeyB64"`
	}{1, c.hostPublic})
	var challenge hostChallenge
	if err := c.request(ctx, http.MethodPost, "/v1/host/challenge", "", payload, &challenge, true); err != nil {
		return session{}, err
	}
	proof := c.answer(challenge, time.Now().UnixMilli())
	if proof == "" {
		return session{}, fmt.Errorf("%w: host challenge did not verify", ErrRejected)
	}
	payload, _ = json.Marshal(struct {
		V           int    `json:"v"`
		ChallengeID string `json:"challengeId"`
		Proof       string `json:"proofB64"`
	}{1, challenge.ID, proof})
	var s session
	if err := c.request(ctx, http.MethodPost, "/v1/host/session", "", payload, &s, true); err != nil {
		return session{}, err
	}
	if s.Fingerprint != c.fingerprint || len(s.Token) == 0 || len(s.Token) > 1024 ||
		strings.ContainsAny(s.Token, " \t\r\n") || s.ExpiresAt <= time.Now().UnixMilli() || s.ExpiresAt > maxEpoch {
		return session{}, fmt.Errorf("%w: invalid host session", ErrRejected)
	}
	return s, nil
}

type statusError int

func (e statusError) Error() string { return fmt.Sprintf("push gateway returned HTTP %d", int(e)) }

func (c *Client) request(ctx context.Context, method, path, token string, payload []byte, out any, strict bool) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	if method == http.MethodDelete && code == http.StatusNotFound {
		return nil
	}
	if code < 200 || code >= 300 {
		if code >= 500 || code/100 == 3 || code == http.StatusTooManyRequests || code == http.StatusUnauthorized && token != "" {
			return statusError(code)
		}
		return fmt.Errorf("%w: %v", ErrRejected, statusError(code))
	}
	if out == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if err != nil {
		return err
	}
	if len(data) > responseLimit || !json.Valid(data) {
		return errors.New("invalid push gateway JSON response")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if strict {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(out); err != nil {
		return fmt.Errorf("%w: invalid response shape", ErrRejected)
	}
	return nil
}
