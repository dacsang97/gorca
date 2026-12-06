package pushgateway_test

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/pushgateway"
	"golang.org/x/crypto/nacl/box"
)

func TestGatewayHTTPContract(t *testing.T) {
	var challenges, sessions, sends atomic.Int32
	var mu sync.Mutex
	var proof, fingerprint string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.EscapedPath() {
		case "POST /v1/host/challenge":
			if r.Header.Get("Authorization") != "" {
				t.Error("challenge unexpectedly authenticated")
			}
			challenges.Add(1)
			proof, fingerprint = issueChallenge(t, w, r, "http://"+r.Host)
		case "POST /v1/host/session":
			checkJSON(t, r, map[string]any{"v": 1, "challengeId": "challenge-fixture", "proofB64": proof})
			if proof == "" || r.Header.Get("Authorization") != "" {
				t.Error("invalid session handshake")
			}
			token := "first-token"
			if sessions.Add(1) > 1 {
				token = "fresh-token"
			}
			writeJSON(t, w, map[string]any{"hostFingerprint": fingerprint, "sessionToken": token, "expiresAt": time.Now().Add(time.Hour).UnixMilli()})
		case "POST /v1/devices":
			if r.Header.Get("Authorization") != "Bearer first-token" {
				t.Error("registration did not use the issued bearer")
			}
			checkJSON(t, r, map[string]any{"v": 1, "deviceId": "fixture-phone", "platform": "ios", "token": "1234abcd", "apnsEnvironment": "sandbox"})
			writeJSON(t, w, map[string]any{"registrationId": "fixture/a"})
		case "POST /v1/send":
			checkJSON(t, r, map[string]any{"v": 1, "registrationIds": []string{"fixture/a"}, "notification": fixtureNotification()})
			if sends.Add(1) == 1 {
				if r.Header.Get("Authorization") != "Bearer first-token" {
					t.Error("send did not reuse the cached session")
				}
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Header.Get("Authorization") != "Bearer fresh-token" {
				t.Error("send did not refresh the unauthorized session")
			}
			writeJSON(t, w, map[string]any{"results": []map[string]string{{"registrationId": "fixture/a", "status": "queued"}}})
		case "DELETE /v1/devices/fixture%2Fa":
			if r.Header.Get("Authorization") != "Bearer fresh-token" {
				t.Error("delete did not reuse the fresh session")
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected gateway request: %s %s", r.Method, r.URL.EscapedPath())
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client := newFixtureClient(t, server)
	registration, err := client.Register(t.Context(), "fixture-phone", "ios", "1234abcd", "sandbox")
	if err != nil || registration != "fixture/a" {
		t.Fatalf("Register = %q, %v", registration, err)
	}
	results, err := client.Send(t.Context(), []string{registration}, fixtureNotification())
	if err != nil || len(results) != 1 || results[0] != (pushgateway.Result{RegistrationID: registration, Status: "queued"}) {
		t.Fatalf("Send = %v, %v", results, err)
	}
	if err := client.Delete(t.Context(), registration); err != nil {
		t.Fatalf("Delete of absent registration: %v", err)
	}
	if challenges.Load() != 2 || sessions.Load() != 2 || sends.Load() != 2 {
		t.Fatalf("unexpected call counts: %d challenges, %d sessions, %d sends", challenges.Load(), sessions.Load(), sends.Load())
	}
}

func TestGatewayRejectsMismatchedChallengeOrigin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/host/challenge" {
			t.Errorf("mismatched challenge elicited %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		issueChallenge(t, w, r, "https://other-gateway.invalid")
	}))
	defer server.Close()
	_, err := newFixtureClient(t, server).Register(t.Context(), "fixture-phone", "ios", "1234abcd", "sandbox")
	if !errors.Is(err, pushgateway.ErrRejected) {
		t.Fatalf("Register = %v, want permanent rejection", err)
	}
}

func TestGatewayDoesNotFollowRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("redirected request reached another origin")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	_, err := newFixtureClient(t, server).Register(t.Context(), "fixture-phone", "ios", "1234abcd", "sandbox")
	if err == nil || errors.Is(err, pushgateway.ErrRejected) {
		t.Fatalf("Register = %v, want retryable redirect failure", err)
	}
}

func fixtureNotification() map[string]any {
	return map[string]any{"notificationSeq": 1, "notificationEpoch": "fixture", "source": "agent-task-complete", "agentState": "needs-input", "title": "Input needed", "body": "Fixture"}
}

func newFixtureClient(t *testing.T, server *httptest.Server) *pushgateway.Client {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	client, err := pushgateway.New(server.URL+"/", key, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// Build the server-side envelope with the NaCl box API, independent of the client parser and opener.
func issueChallenge(t *testing.T, w http.ResponseWriter, r *http.Request, origin string) (proof, fingerprint string) {
	t.Helper()
	var request struct {
		V         int    `json:"v"`
		PublicKey string `json:"hostPublicKeyB64"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&request); err != nil || request.V != 1 || r.Header.Get("Content-Type") != "application/json" {
		t.Errorf("invalid challenge request: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return "", ""
	}
	host, err := base64.StdEncoding.DecodeString(request.PublicKey)
	if err != nil || len(host) != 32 {
		t.Error("invalid challenge host public key")
		w.WriteHeader(http.StatusBadRequest)
		return "", ""
	}
	gatewayPublic, gatewaySecret, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Error(err)
		w.WriteHeader(http.StatusInternalServerError)
		return "", ""
	}
	var nonce [24]byte
	var secret [32]byte
	rand.Read(nonce[:])
	rand.Read(secret[:])
	hostDigest := sha256.Sum256(host)
	fingerprint = base64.RawURLEncoding.EncodeToString(hostDigest[:])[:16]
	now := uint64(time.Now().UnixMilli())
	expires := now + 10_000
	var transcript []byte
	for _, field := range []struct {
		name  string
		value []byte
	}{
		{"protocol", []byte("orca-push-host-proof/v1")},
		{"version", []byte{1}},
		{"gatewayOrigin", []byte(origin)},
		{"hostFingerprint", []byte(fingerprint)},
		{"hostPublicKey", host},
		{"gatewayEphemeralPublicKey", gatewayPublic[:]},
		{"challengeId", []byte("challenge-fixture")},
		{"challengeNonce", nonce[:]},
		{"issuedAt", binary.BigEndian.AppendUint64(nil, now)},
		{"expiresAt", binary.BigEndian.AppendUint64(nil, expires)},
	} {
		transcript = binary.BigEndian.AppendUint32(transcript, uint32(len(field.name)))
		transcript = append(transcript, field.name...)
		transcript = binary.BigEndian.AppendUint32(transcript, uint32(len(field.value)))
		transcript = append(transcript, field.value...)
	}
	plaintext := binary.BigEndian.AppendUint32([]byte("orca-push-host-challenge/v1\x00"), uint32(len(transcript)))
	plaintext = append(plaintext, transcript...)
	plaintext = append(plaintext, secret[:]...)
	ciphertext := box.Seal(nil, plaintext, &nonce, (*[32]byte)(host), gatewaySecret)
	writeJSON(t, w, map[string]any{
		"challengeId":                  "challenge-fixture",
		"gatewayEphemeralPublicKeyB64": base64.StdEncoding.EncodeToString(gatewayPublic[:]),
		"nonceB64":                     base64.StdEncoding.EncodeToString(nonce[:]),
		"ciphertextB64":                base64.StdEncoding.EncodeToString(ciphertext),
		"expiresAt":                    expires,
	})
	mac := hmac.New(sha256.New, secret[:])
	mac.Write([]byte("orca-push-host-proof/v1\x00ack\x00"))
	mac.Write(transcript)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)), fingerprint
}

func writeJSON(t *testing.T, w http.ResponseWriter, body any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Error(err)
	}
}

func checkJSON(t *testing.T, r *http.Request, want any) {
	t.Helper()
	var actual any
	if err := json.NewDecoder(r.Body).Decode(&actual); err != nil {
		t.Errorf("invalid %s body: %v", r.URL.Path, err)
		return
	}
	gotBytes, _ := json.Marshal(actual)
	wantBytes, _ := json.Marshal(want)
	if !bytes.Equal(gotBytes, wantBytes) || r.Header.Get("Content-Type") != "application/json" {
		t.Errorf("unexpected %s body: got %s, want %s", r.URL.Path, gotBytes, wantBytes)
	}
}
