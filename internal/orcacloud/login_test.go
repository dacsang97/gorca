package orcacloud

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func isolatedClient(t *testing.T) *Client {
	t.Helper()
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	return New(t.TempDir(), "local-default")
}

func testSession() session {
	s := session{AccessToken: "access", RefreshToken: "refresh", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
	s.Cloud.UserID, s.Cloud.CloudProfileID, s.Cloud.Email = "owner", "cloud-profile", "owner@example.com"
	return s
}

func TestDesktopSignInAndSignOut(t *testing.T) {
	c := isolatedClient(t)
	query := make(chan url.Values, 1)
	revoked := make(chan bool, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid desktop request")
			w.WriteHeader(400)
			return
		}
		s := testSession()
		switch r.URL.Path {
		case "/session":
			q := <-query
			sum := sha256.Sum256([]byte(body["codeVerifier"]))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") || body["nonce"] != q.Get("nonce") || body["state"] != q.Get("state") || body["redirectUri"] != q.Get("redirect_uri") || body["localProfileId"] != c.profile || body["code"] != "accepted" {
				t.Error("exchange did not match browser request")
				w.WriteHeader(400)
				return
			}
			s.ExpiresAt = time.Now().Add(45 * time.Second).UnixMilli()
		case "/refresh":
			if body["refreshToken"] != s.RefreshToken {
				t.Error("missing refresh token")
			}
			s.AccessToken, s.RefreshToken = "next-access", "rotated"
		case "/logout":
			revoked <- body["refreshToken"] == "rotated" && r.Header.Get("Authorization") == "Bearer next-access"
			w.WriteHeader(204)
			return
		default:
			t.Error("unexpected request")
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(s)
	}))
	defer server.Close()
	c.base = server.URL + "/"
	a, err := c.SignIn(t.Context(), func(link string) error {
		u, err := url.Parse(link)
		if err != nil {
			return err
		}
		q := u.Query()
		if u.Path != "/authorize" || q.Get("client_id") != "orca-desktop" || q.Get("response_type") != "code" || q.Get("local_profile_id") != c.profile || q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" || q.Get("state") == "" || q.Has("code_verifier") || !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
			return errors.New("unexpected authorize URL")
		}
		query <- q
		for _, tc := range []struct {
			state  string
			status int
		}{{"stray", 400}, {q.Get("state"), 200}, {q.Get("state"), 400}} {
			response, e := http.Get(q.Get("redirect_uri") + "?code=accepted&state=" + tc.state)
			if e != nil {
				return e
			}
			_ = response.Body.Close()
			if response.StatusCode != tc.status {
				t.Errorf("callback status %d, expected %d", response.StatusCode, tc.status)
				return errors.New("callback status")
			}
		}
		return nil
	})
	if err != nil || a.Email != "owner@example.com" {
		t.Fatal("login", err)
	}
	other := New(t.TempDir(), c.profile)
	if got, err := other.Restore(t.Context()); err != nil || got.Email != "" {
		t.Fatal("session crossed roots", err)
	}
	if got, err := c.Restore(t.Context()); err != nil || time.Until(got.ExpiresAt) < time.Minute {
		t.Fatal("refresh", err)
	}
	if _, err := c.SignOut(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case ok := <-revoked:
		if !ok {
			t.Fatal("logout did not use rotated credentials")
		}
	default:
		t.Fatal("no logout")
	}
	if got, err := c.Restore(t.Context()); err != nil || got.Email != "" {
		t.Fatal("session survived logout", err)
	}
}

func TestCancelAndDenial(t *testing.T) {
	c := isolatedClient(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var callback string
	_, err := c.SignIn(ctx, func(link string) error {
		u, _ := url.Parse(link)
		callback = u.Query().Get("redirect_uri")
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if resp, e := http.Get(callback); e == nil {
		_ = resp.Body.Close()
		t.Fatal("listener still running")
	}
	_, err = c.SignIn(t.Context(), func(link string) error {
		u, _ := url.Parse(link)
		q := u.Query()
		resp, e := http.Get(q.Get("redirect_uri") + "?state=" + q.Get("state") + "&error=access_denied")
		if e != nil {
			return e
		}
		return resp.Body.Close()
	})
	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatal(err)
	}
	if a, e := c.Restore(t.Context()); e != nil || a.Email != "" {
		t.Fatal("signed in after denial")
	}
}

func TestRefreshFailures(t *testing.T) {
	c := isolatedClient(t)
	s := testSession()
	s.ExpiresAt = time.Now().UnixMilli()
	if _, err := c.save(s); err != nil {
		t.Fatal(err)
	}
	for i, code := range []int{307, 500, 401, 401} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/refresh" {
				t.Error("followed credential redirect")
			}
			if i == 3 {
				http.Error(w, `{"error":"invalid_refresh_token"}`, 401)
				return
			}
			w.Header().Set("Location", "/unexpected")
			http.Error(w, "private response", code)
		}))
		c.base = server.URL + "/"
		_, err := c.Restore(t.Context())
		server.Close()
		if err == nil || strings.Contains(err.Error(), "private response") {
			t.Fatal("unsafe failure", err)
		}
		saved, e := c.read()
		if e != nil || (saved.RefreshToken == "") != (i == 3) {
			t.Fatal("incorrect credential lifetime", code)
		}
	}
}

func TestVaultUnavailable(t *testing.T) {
	c := isolatedClient(t)
	keyring.MockInitWithError(errors.New("locked"))
	if _, err := c.save(testSession()); !errors.Is(err, errStorage) {
		t.Fatal(err)
	}
	if _, err := c.Restore(t.Context()); !errors.Is(err, errStorage) {
		t.Fatal(err)
	}
	if _, err := c.SignOut(t.Context()); !errors.Is(err, errStorage) {
		t.Fatal(err)
	}
}

func TestRelayGrantUsesDesktopSession(t *testing.T) {
	c := isolatedClient(t)
	s := testSession()
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if _, err := c.save(s); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RelayGrant(t.Context(), key, "1"); err == nil {
		t.Fatal("unentitled account authorized")
	}
	s.Capabilities.Flags.Relay = true
	if _, err := c.save(s); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.URL.Path != "/relay-token" || r.Header.Get("Authorization") != "Bearer "+s.AccessToken || json.NewDecoder(r.Body).Decode(&body) != nil || body["hostPublicKeyB64"] != key || len(body["relayHostId"]) != 16 {
			t.Error("bad relay grant exchange")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"relayToken": "short-lived", "expiresAt": time.Now().Add(time.Minute).UnixMilli()})
	}))
	defer server.Close()
	c.base = server.URL + "/"
	g, err := c.RelayGrant(t.Context(), key, "1")
	if err != nil || g.Token != "short-lived" || g.CloudProfileID != s.Cloud.CloudProfileID || g.ProfileID != c.profile {
		t.Fatalf("grant exchange failed: %v", err)
	}
}
