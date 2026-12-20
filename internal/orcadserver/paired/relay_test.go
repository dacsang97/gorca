package paired

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/crypto/nacl/box"
)

func testRelayChallenge(t *testing.T, origin string, g orcarpc.RelaySession, key *ecdh.PrivateKey) (relayChallenge, string) {
	t.Helper()
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var nonce [24]byte
	rand.Read(nonce[:])
	secret := make([]byte, 32)
	rand.Read(secret)
	now := time.Now().UnixMilli()
	field := func(b []byte) []byte { return append(binary.BigEndian.AppendUint32(nil, uint32(len(b))), b...) }
	const domain = "orca-relay-host-proof/v1"
	var transcript []byte
	for _, f := range []struct {
		name  string
		value []byte
	}{
		{"protocol", []byte(domain)}, {"version", []byte{1}}, {"relayOrigin", []byte(origin)}, {"relayEphemeralPublicKey", pub[:]}, {"challengeNonce", nonce[:]}, {"challengeId", []byte("challenge")}, {"userId", []byte(g.UserID)}, {"profileId", []byte(g.CloudProfileID)}, {"organizationId", []byte(g.OrganizationID)}, {"relayHostId", []byte(g.HostID)}, {"hostPublicKey", key.PublicKey().Bytes()}, {"assignmentEpoch", relayUint(3)}, {"previousGeneration", nil}, {"resumeRequested", []byte{0}}, {"issuedAt", relayUint(now)}, {"expiresAt", relayUint(now + 9000)},
	} {
		transcript = append(transcript, field([]byte(f.name))...)
		transcript = append(transcript, field(f.value)...)
	}
	plain := append([]byte("orca-relay-host-challenge/v1\x00"), field(transcript)...)
	cipher := box.Seal(nil, append(plain, secret...), &nonce, (*[32]byte)(key.PublicKey().Bytes()), priv)
	mac := hmac.New(sha256.New, secret)
	mac.Write(append([]byte(domain+"\x00ack\x00"), transcript...))
	enc := base64.StdEncoding.EncodeToString
	return relayChallenge{"host-challenge", "challenge", enc(pub[:]), enc(nonce[:]), enc(cipher), now + 9000}, enc(mac.Sum(nil))
}

func TestRelayMobilePairing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	root := t.TempDir()
	ident, err := LoadOrCreateHostIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := LoadDeviceRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(ident.Key.PublicKey().Bytes())
	g := orcarpc.RelaySession{UserID: "user", CloudProfileID: "profile", ProfileID: "local", SessionID: "desktop", HostID: base64.RawURLEncoding.EncodeToString(hash[:])[:16], Token: "lease", ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	mux := http.NewServeMux()
	server := httptest.NewTLSServer(mux)
	defer server.Close()
	ch, proof := testRelayChallenge(t, server.URL, g, ident.Key)
	if _, err := relayProof(ch, g, "https://other.invalid", 3, ident.Key); err == nil {
		t.Fatal("accepted foreign origin")
	}
	mux.HandleFunc("/v1/assign", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer lease" {
			t.Error("bad grant")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"v": 1, "assignmentEpoch": 3, "cellUrl": server.URL, "lease": "assignment"})
	})
	const ticket = "0123456789012345678901234567890123456789012"
	phone := make(chan *websocket.Conn, 1)
	ready := make(chan string, 1)
	mux.HandleFunc("/v1/host/data/mobile", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Orca-Host-Data-Ticket") != ticket || r.Header.Get("X-Orca-Host-Data-Generation") != "7" {
			t.Error("missing data ticket")
		}
		w.Header().Set("X-Orca-Data-Attached", "1")
		ws, e := websocket.Accept(w, r, nil)
		if e == nil {
			phone <- ws
		}
	})
	mux.HandleFunc("/v1/host/control", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer lease" {
			t.Error("missing control authorization")
		}
		ws, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer ws.CloseNow()
		var hello, ack, invite map[string]any
		if wsjson.Read(ctx, ws, &hello) != nil || hello["relayHostId"] != g.HostID || wsjson.Write(ctx, ws, ch) != nil || wsjson.Read(ctx, ws, &ack) != nil || ack["proofB64"] != proof {
			t.Error("invalid host proof")
			return
		}
		_ = wsjson.Write(ctx, ws, map[string]any{"type": "host-hello-ack", "v": 1, "generation": 7})
		if wsjson.Read(ctx, ws, &invite) != nil || invite["type"] != "invite-create" {
			return
		}
		_ = wsjson.Write(ctx, ws, map[string]any{"type": "invite-created", "reqId": invite["reqId"], "inviteToken": ticket, "expiresAt": time.Now().Add(time.Minute).UnixMilli()})
		select {
		case id := <-ready:
			_ = wsjson.Write(ctx, ws, map[string]any{"type": "conn-open", "connId": "mobile", "relayDeviceId": id, "kind": "invite", "connTicket": ticket})
		case <-ctx.Done():
			return
		}
		var install map[string]any
		if wsjson.Read(ctx, ws, &install) != nil || install["type"] != "device-credential-install" || install["relayDeviceId"] != invite["relayDeviceId"] {
			t.Error("missing provision")
			return
		}
		_ = wsjson.Write(ctx, ws, map[string]any{"type": "device-credential-installed", "reqId": install["reqId"], "v": 1})
		_, _, _ = ws.Read(ctx)
	})
	var host *RelayHost
	host = NewRelayHost(ServerOptions{Registry: reg, KeyFunc: func() *ecdh.PrivateKey { return ident.Key }, Dispatch: func(ctx context.Context, conn *Connection, msg Message) error {
		p := conn.Principal()
		out, e := host.PhoneRPC(ctx, &p, "pairing.provisionRelay", msg.Payload)
		if e != nil {
			return e
		}
		data, _ := json.Marshal(out)
		return conn.SendText(ctx, data)
	}})
	host.director, host.client = server.URL, server.Client()
	defer host.Stop()
	if err = host.Configure(ctx, g); err != nil {
		t.Fatal(err)
	}
	for !host.Ready() {
		select {
		case <-ctx.Done():
			t.Fatal("host offline")
		case <-time.After(time.Millisecond * 10):
		}
	}
	out, err := host.CreateOffer(ctx, true, "ws://127.0.0.1:6768", ident.PublicKeyB64)
	if err != nil {
		t.Fatal(err)
	}
	offer, err := orcarpc.DecodePairingOffer(out.PairingURL)
	if err != nil || out.Endpoint != nil || reg.HasActiveNetworkDevices() || reg.relayBound(out.DeviceID, out.DeviceID, g.HostID, "other") {
		t.Fatal("invalid relay offer")
	}
	if _, st := reg.AuthenticateBearer(offer.DeviceToken, "direct", "local", [32]byte{}, nil, false); st == AuthOK {
		t.Fatal("relay ticket on direct connection")
	}
	ready <- out.DeviceID
	var ws *websocket.Conn
	select {
	case ws = <-phone:
	case <-ctx.Done():
		t.Fatal("data attach failed")
	}
	defer ws.CloseNow()
	session, hello, err := orcarpc.NewClientE2EEV2Session("relay", g.HostID)
	if err != nil {
		t.Fatal(err)
	}
	var response orcarpc.E2EEV2Ready
	if wsjson.Write(ctx, ws, hello) != nil || wsjson.Read(ctx, ws, &response) != nil || session.CompleteHandshake(response, ident.Key.PublicKey().Bytes()) != nil {
		t.Fatal("mobile handshake failed")
	}
	roundTrip := func(req map[string]any, expected string) {
		t.Helper()
		data, _ := json.Marshal(req)
		frame, e := session.SealText(string(data))
		if e != nil || ws.Write(ctx, websocket.MessageText, []byte(frame)) != nil {
			t.Fatal("write failed")
		}
		_, raw, e := ws.Read(ctx)
		if e != nil {
			t.Fatal(e)
		}
		plain, e := session.OpenText(string(raw))
		if e != nil || !strings.Contains(plain, expected) {
			t.Fatalf("expected %s: %v", expected, e)
		}
	}
	roundTrip(map[string]any{"type": "e2ee_auth", "v": 2, "deviceToken": offer.DeviceToken, "transcriptHashB64": session.TranscriptHashB64()}, "e2ee_authenticated")
	roundTrip(map[string]any{"reqId": "install", "newResumeTokenHash": ticket}, "install")
	host.StopSession("old")
	if !host.Ready() {
		t.Fatal("stale logout stopped active session")
	}
	host.StopSession(g.SessionID)
	if _, _, e := ws.Read(ctx); e == nil || ctx.Err() != nil || host.Ready() {
		t.Fatal("logout failed to disconnect mobile")
	}
}

func TestRelayDeviceBindingSurvivesTicketRetirement(t *testing.T) {
	root := t.TempDir()
	reg, err := LoadDeviceRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	out, err := reg.CreateOffer(CreateOfferRequest{Scope: "mobile", Reach: "relay"}, "ws://127.0.0.1:6768", base64.StdEncoding.EncodeToString(make([]byte, 32)), nil)
	if err != nil {
		t.Fatal(err)
	}
	offer, err := orcarpc.DecodePairingOffer(out.PairingURL)
	if err != nil {
		t.Fatal(err)
	}
	binding := relayBinding{"host", out.DeviceID, "owner"}
	if err = reg.bindRelay(binding); err != nil {
		t.Fatal(err)
	}
	auth := &registryAuthenticator{registry: reg, sourceClass: "relay", control: &relayControl{hostID: "host", owner: "other"}, open: relayOpen{RelayDeviceID: out.DeviceID}}
	var transcript [32]byte
	if _, st := auth.authenticateBearer(offer.DeviceToken, "relay", transcript, nil, false); st == AuthOK {
		t.Fatal("accepted wrong owner")
	}
	auth.control.owner = "owner"
	caller, st := auth.authenticateBearer(offer.DeviceToken, "relay", transcript, nil, false)
	if st != AuthOK {
		t.Fatal(st)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(action string) string {
		return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, append([]byte("orca-device-proof/v1\x00"+action+"\x00"), transcript[:]...)))
	}
	id, _, err := reg.RegisterDeviceKey(caller, base64.StdEncoding.EncodeToString(pub), sign("register"), "phone", false)
	if err != nil {
		t.Fatal(err)
	}
	if p, st := auth.authenticateDeviceKey(id, sign("auth"), "relay", transcript, nil); st != AuthOK || p.DeviceID != id {
		t.Fatal("device key rejected", st)
	}
	reg.Reload()
	if reg.HasActiveNetworkDevices() || !reg.relayBound(id, out.DeviceID, "host", "owner") || reg.relayBound(out.DeviceID, out.DeviceID, "host", "owner") {
		t.Fatal("incorrect relay binding after ticket retirement")
	}
	if _, err = reg.RevokeDevice(id); err != nil || reg.relayBound("", out.DeviceID, "host", "owner") {
		t.Fatal("revocation failed", err)
	}
}
