package orcacloud

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"
)

func secret() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

type result struct {
	account Account
	err     error
}

// SignIn follows Orca desktop's authorization code flow. Only a matching browser
// return may consume the attempt, and the verifier never enters the browser.
func (c *Client) SignIn(parent context.Context, open func(string) error) (Account, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return Account{}, errors.New("Can't start the local Orca sign-in callback.")
	}
	addr := ln.Addr().String()
	redirect := "http://" + addr + "/auth/callback"
	verifier, nonce, state := secret(), secret(), secret()
	digest := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"client_id": {"orca-desktop"}, "response_type": {"code"}, "scope": {"openid profile email offline_access"},
		"redirect_uri": {redirect}, "local_profile_id": {c.profile}, "nonce": {nonce}, "state": {state},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])},
	}
	done := make(chan result, 1)
	var used atomic.Bool
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 45 * time.Second, MaxHeaderBytes: 16384}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		q := r.URL.Query()
		if r.Method != "GET" || r.Host != addr || r.URL.Path != "/auth/callback" || q.Get("state") != state || (q.Get("code") == "" && !q.Has("error")) || !used.CompareAndSwap(false, true) {
			http.Error(w, "Invalid Orca sign-in response.", http.StatusBadRequest)
			return
		}
		var res result
		if q.Has("error") {
			res.err = errors.New("Orca sign-in was declined.")
		} else {
			var s session
			res.err = c.post(ctx, "session", map[string]string{"code": q.Get("code"), "codeVerifier": verifier, "nonce": nonce, "redirectUri": redirect, "state": state, "localProfileId": c.profile}, "", &s)
			if res.err == nil {
				if ctx.Err() != nil {
					res.err = ctx.Err()
				} else {
					res.account, res.err = c.save(s)
				}
			}
		}
		if res.err != nil {
			http.Error(w, "Sign-in failed. Return to GOrca to try again.", http.StatusBadRequest)
		} else {
			_, _ = io.WriteString(w, "Signed in to Orca Cloud. You can close this tab and return to GOrca.")
		}
		done <- res
	})
	go func() {
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			done <- result{err: errors.New("Orca sign-in callback stopped.")}
		}
	}()
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		if server.Shutdown(cleanup) != nil {
			_ = server.Close()
		}
	}()
	if err := open(c.base + "authorize?" + query.Encode()); err != nil {
		return Account{}, errors.New("Can't open the browser for Orca sign-in.")
	}
	select {
	case <-ctx.Done():
		return Account{}, ctx.Err()
	case res := <-done:
		return res.account, res.err
	}
}
