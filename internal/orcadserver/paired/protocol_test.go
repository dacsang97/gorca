package paired

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/nacl/secretbox"
)

func TestPairingOfferPrefersLANOverSSLCon(t *testing.T) {
	ifaces := []net.Interface{
		{Index: 1, Name: "sslcon VPN", Flags: net.FlagUp},
		{Index: 2, Name: "Ethernet", Flags: net.FlagUp},
	}
	addrs := func(iface *net.Interface) ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.IPv4(192, 168, 1, byte(iface.Index)), Mask: net.CIDRMask(24, 32)}}, nil
	}
	if host := candidatePairingLANHost(ifaces, addrs); host != "192.168.1.2" {
		t.Fatalf("pairing advertised %s instead of Ethernet", host)
	}
	if host := candidatePairingLANHost(ifaces[:1], addrs); host != "192.168.1.1" {
		t.Fatalf("pairing advertised %s instead of the only private interface", host)
	}
}

func TestE2EEV2XSalsaOmittedCiphersAndRelayContext(t *testing.T) {
	root := t.TempDir()
	ident, err := LoadOrCreateHostIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := LoadDeviceRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	offerRes, err := reg.CreateOffer(CreateOfferRequest{Scope: "mobile", Reach: "network"}, "ws://127.0.0.1:6768", ident.PublicKeyB64, nil)
	if err != nil {
		t.Fatal(err)
	}
	offer, err := orcarpc.DecodePairingOffer(offerRes.PairingURL)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(NewWithRegistry(ServerOptions{
		Key:      ident.Key,
		Registry: reg,
		Dispatch: func(ctx context.Context, conn *Connection, msg Message) error {
			p := conn.Principal()
			if p.Scope != "mobile" || p.Transport != "relay" {
				t.Errorf("unexpected principal: %+v", p)
			}
			// Enable compressed frames dynamically on relay connection (matching runtime.clientCapabilities.update)
			conn.SetClientCapabilities([]string{"transport.compressed-frames.v1"})
			big := strings.Repeat("MOBILE_E2EE_OK_", 200)
			resp, _ := json.Marshal(map[string]any{"echo": string(msg.Payload), "pad": big})
			return conn.SendText(ctx, resp)
		},
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	wsConn, _, err := websocket.Dial(ctx, testEndpoint(srv), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer wsConn.CloseNow()

	// Omit `capabilities.ciphers` and bind `relay` context (`relay-host-99`)!
	sess, hello, err := orcarpc.NewLegacyClientE2EEV2Session("relay", "relay-host-99")
	if err != nil {
		t.Fatal(err)
	}
	helloBytes, _ := json.Marshal(hello)
	if err := wsConn.Write(ctx, websocket.MessageText, helloBytes); err != nil {
		t.Fatal(err)
	}

	_, readyRaw, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var rawReadyMap map[string]json.RawMessage
	if err := json.Unmarshal(readyRaw, &rawReadyMap); err != nil {
		t.Fatal(err)
	}
	var selMap map[string]json.RawMessage
	if err := json.Unmarshal(rawReadyMap["selection"], &selMap); err != nil {
		t.Fatal(err)
	}
	if _, hasCipher := selMap["cipher"]; hasCipher {
		t.Fatalf("e2ee_ready must omit selection.cipher when hello omits capabilities.ciphers: %s", readyRaw)
	}

	var ready orcarpc.E2EEV2Ready
	if err := json.Unmarshal(readyRaw, &ready); err != nil {
		t.Fatal(err)
	}
	if err := sess.CompleteHandshake(ready, ident.Key.PublicKey().Bytes()); err != nil {
		t.Fatal(err)
	}

	authPlain, _ := json.Marshal(map[string]any{
		"type":              "e2ee_auth",
		"v":                 2,
		"transcriptHashB64": sess.TranscriptHashB64(),
		"deviceToken":       offer.DeviceToken,
	})
	sealedAuth, err := sess.SealText(string(authPlain))
	if err != nil {
		t.Fatal(err)
	}
	if err := wsConn.Write(ctx, websocket.MessageText, []byte(sealedAuth)); err != nil {
		t.Fatal(err)
	}
	_, authReplyRaw, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	authReplyPt, err := sess.OpenText(string(authReplyRaw))
	if err != nil || !strings.Contains(authReplyPt, `"e2ee_authenticated"`) {
		t.Fatalf("unexpected auth reply: %s (%v)", authReplyPt, err)
	}

	sealedPing, _ := sess.SealText(`{"ping":"mobile"}`)
	if err := wsConn.Write(ctx, websocket.MessageText, []byte(sealedPing)); err != nil {
		t.Fatal(err)
	}
	mt2, replyRaw, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if mt2 != websocket.MessageBinary {
		t.Fatalf("expected compressed binary frame (0x7a), got messageType=%v", mt2)
	}
	innerPt, err := sess.OpenBinary(replyRaw)
	if err != nil {
		t.Fatal(err)
	}
	kind, inflated, isComp, err := orcarpc.InflateCompressedFrame(innerPt)
	if err != nil || !isComp || kind != orcarpc.CompressedKindText {
		t.Fatalf("expected 0x7a compressed text frame: isComp=%v kind=%d err=%v", isComp, kind, err)
	}
	if !strings.Contains(string(inflated), "MOBILE_E2EE_OK_") {
		t.Fatalf("unexpected inflated payload: %s", inflated)
	}
}

func TestLegacyV1HandshakeAndSecretbox(t *testing.T) {
	root := t.TempDir()
	ident, err := LoadOrCreateHostIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := LoadDeviceRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	offerRes, err := reg.CreateOffer(CreateOfferRequest{Scope: "mobile", Reach: "network"}, "ws://127.0.0.1:6768", ident.PublicKeyB64, nil)
	if err != nil {
		t.Fatal(err)
	}
	offer, _ := orcarpc.DecodePairingOffer(offerRes.PairingURL)

	srv := httptest.NewServer(NewWithRegistry(ServerOptions{
		Key:      ident.Key,
		Registry: reg,
		Dispatch: func(ctx context.Context, conn *Connection, msg Message) error {
			return conn.SendText(ctx, []byte(`{"legacy":"v1-ok"}`))
		},
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	wsConn, _, err := websocket.Dial(ctx, testEndpoint(srv), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer wsConn.CloseNow()

	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	helloV1, _ := json.Marshal(map[string]any{
		"type":         "e2ee_hello",
		"publicKeyB64": base64.StdEncoding.EncodeToString(pub[:]),
	})
	if err := wsConn.Write(ctx, websocket.MessageText, helloV1); err != nil {
		t.Fatal(err)
	}
	_, readyRaw, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(readyRaw) != `{"type":"e2ee_ready"}` {
		t.Fatalf("unexpected v1 ready: %s", readyRaw)
	}

	var srvPub, shared [32]byte
	copy(srvPub[:], ident.Key.PublicKey().Bytes())
	box.Precompute(&shared, &srvPub, priv)

	sealV1 := func(pt string) []byte {
		var n [24]byte
		_, _ = rand.Read(n[:])
		out := make([]byte, 24, 24+secretbox.Overhead+len(pt))
		copy(out[:24], n[:])
		sealed := secretbox.Seal(out, []byte(pt), &n, &shared)
		return []byte(base64.StdEncoding.EncodeToString(sealed))
	}
	openV1 := func(raw []byte) string {
		combined, err := base64.StdEncoding.DecodeString(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		var n [24]byte
		copy(n[:], combined[:24])
		pt, ok := secretbox.Open(nil, combined[24:], &n, &shared)
		if !ok {
			t.Fatal("failed to open v1 frame")
		}
		return string(pt)
	}

	if err := wsConn.Write(ctx, websocket.MessageText, sealV1(`{"type":"e2ee_auth","deviceToken":"`+offer.DeviceToken+`"}`)); err != nil {
		t.Fatal(err)
	}
	_, authReply, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(openV1(authReply), `"e2ee_authenticated"`) {
		t.Fatalf("v1 auth failed")
	}
	if err := wsConn.Write(ctx, websocket.MessageText, sealV1(`{"hello":"v1"}`)); err != nil {
		t.Fatal(err)
	}
	_, rpcReply, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if openV1(rpcReply) != `{"legacy":"v1-ok"}` {
		t.Fatalf("unexpected v1 rpc reply")
	}
}

func TestTicketExchangeEd25519DeviceKeyAndCascadeRevoke(t *testing.T) {
	root := t.TempDir()
	ident, err := LoadOrCreateHostIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	seedJSON := `[{"deviceId":"dev-parent","name":"Mobile 12/3/2026","token":"initial-ticket-token","scope":"mobile","pairedAt":1700000000000,"lastSeenAt":1700000001000,"pairingReach":"network","ticket":true,"relayBinding":{"relayHostId":"rh-1","grantId":"g-1"},"pushRegistration":{"registrationId":"push-reg-1"}}]`
	if err := os.WriteFile(filepath.Join(root, DevicesFileName), []byte(seedJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	reg, err := LoadDeviceRegistry(root)
	if err != nil {
		t.Fatal(err)
	}

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edPubB64 := base64.StdEncoding.EncodeToString(edPub)

	streamClosed := make(chan struct{})
	srv := httptest.NewServer(NewWithRegistry(ServerOptions{
		Key:      ident.Key,
		Registry: reg,
		Dispatch: func(ctx context.Context, conn *Connection, msg Message) error {
			var req struct {
				Op string `json:"op"`
			}
			_ = json.Unmarshal(msg.Payload, &req)
			p := conn.Principal()
			if req.Op == "holdStream" {
				go func() {
					<-conn.Context().Done()
					close(streamClosed)
				}()
				return conn.SendText(ctx, []byte(`{"streaming":true}`))
			}
			return conn.SendText(ctx, []byte(`{"deviceId":"`+p.DeviceID+`"}`))
		},
	}))
	defer srv.Close()

	// 1. ExchangeTicket promotion:
	promotedHex := strings.Repeat("ab", 32)
	var th [32]byte
	p1, st := reg.AuthenticateBearer("initial-ticket-token", "direct", "tailnet", th, nil, false)
	if st != AuthOK {
		t.Fatalf("expected AuthOK, got %v", st)
	}
	if _, err := reg.ExchangeTicket(p1, promotedHex); err != nil {
		t.Fatal(err)
	}

	clPromoted := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         testEndpoint(srv),
		DeviceToken:      promotedHex,
		PinnedDesktopPub: ident.Key.PublicKey().Bytes(),
	})
	if err := clPromoted.Connect(t.Context()); err != nil {
		t.Fatalf("promoted token connect failed: %v", err)
	}
	defer clPromoted.Close()

	clOld := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         testEndpoint(srv),
		DeviceToken:      "initial-ticket-token",
		PinnedDesktopPub: ident.Key.PublicKey().Bytes(),
	})
	if err := clOld.Connect(t.Context()); err == nil {
		clOld.Close()
		t.Fatal("retired ticket token should be rejected after exchangeToken promotion")
	}

	// 2. Register Ed25519 device-key and authenticate over WebSocket using `deviceId` + `deviceProofB64`!
	regMsg := append([]byte("orca-device-proof/v1\x00register\x00"), th[:]...)
	regSig := ed25519.Sign(edPriv, regMsg)
	p2, st2 := reg.AuthenticateBearer(promotedHex, "direct", "tailnet", th, nil, false)
	if st2 != AuthOK {
		t.Fatal(st2)
	}
	childID, _, err := reg.RegisterDeviceKey(p2, edPubB64, base64.StdEncoding.EncodeToString(regSig), "iPhone Key", false)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	wsKeyConn, _, err := websocket.Dial(ctx, testEndpoint(srv), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer wsKeyConn.CloseNow()

	sess, hello, err := orcarpc.NewClientE2EEV2Session("direct", "")
	if err != nil {
		t.Fatal(err)
	}
	hb, _ := json.Marshal(hello)
	_ = wsKeyConn.Write(ctx, websocket.MessageText, hb)
	_, wb, err := wsKeyConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ready orcarpc.E2EEV2Ready
	if err := json.Unmarshal(wb, &ready); err != nil {
		t.Fatal(err)
	}
	if err := sess.CompleteHandshake(ready, ident.Key.PublicKey().Bytes()); err != nil {
		t.Fatal(err)
	}
	thBytes, _ := base64.StdEncoding.DecodeString(sess.TranscriptHashB64())
	authMsg := append([]byte("orca-device-proof/v1\x00auth\x00"), thBytes...)
	authSig := ed25519.Sign(edPriv, authMsg)
	authJSON, _ := json.Marshal(map[string]any{
		"type":              "e2ee_auth",
		"v":                 2,
		"transcriptHashB64": sess.TranscriptHashB64(),
		"deviceId":          childID,
		"deviceProofB64":    base64.StdEncoding.EncodeToString(authSig),
	})
	sealedAuth, _ := sess.SealText(string(authJSON))
	_ = wsKeyConn.Write(ctx, websocket.MessageText, []byte(sealedAuth))
	_, authAckRaw, err := wsKeyConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	authAckPt, err := sess.OpenText(string(authAckRaw))
	if err != nil || !strings.Contains(authAckPt, `"e2ee_authenticated"`) {
		t.Fatalf("Ed25519 device-key auth failed: %s (%v)", authAckPt, err)
	}

	holdFrame, _ := sess.SealText(`{"op":"holdStream"}`)
	_ = wsKeyConn.Write(ctx, websocket.MessageText, []byte(holdFrame))
	_, _, err = wsKeyConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Revoke parent `dev-parent` -> must cascade-revoke `childID`, close active stream immediately, and write outboxes!
	revoked, err := reg.RevokeDevice("dev-parent")
	if err != nil {
		t.Fatal(err)
	}
	if len(revoked) != 2 {
		t.Fatalf("expected cascade revoke of parent + forked child (2 devices), got %v", revoked)
	}
	select {
	case <-streamClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("active E2EE stream was not closed immediately on RevokeDevice")
	}

	if _, err := os.Stat(filepath.Join(root, RelayRevokeOutboxFileName)); err != nil {
		t.Fatalf("expected %s to be written on revoke: %v", RelayRevokeOutboxFileName, err)
	}
	if _, err := os.Stat(filepath.Join(root, PushUnregisterOutboxFileName)); err != nil {
		t.Fatalf("expected %s to be written on revoke: %v", PushUnregisterOutboxFileName, err)
	}
}

func TestFallbackPortPersistenceAndPublicSourceRefusal(t *testing.T) {
	root := t.TempDir()

	probeLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	persistedPort := probeLn.Addr().(*net.TCPAddr).Port
	_ = probeLn.Close()

	fbBytes, _ := json.Marshal(map[string]int{"port": persistedPort})
	if err := os.WriteFile(filepath.Join(root, FallbackPortFileName), fbBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Even when 6768 may be free, OpenHostListener MUST try persistedPort first so paired clients keep their saved port!
	dynLn, err := OpenHostListener(root, ListenerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer dynLn.Close()
	if dynLn.Port() != persistedPort {
		t.Fatalf("expected OpenHostListener to reuse persisted fallback port %d first, got %d", persistedPort, dynLn.Port())
	}

	reg, err := LoadDeviceRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := LoadSourceAdmissionGuard(root, false, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if cls, ok := guard.Admit("8.8.8.8:51234", reg); ok || cls != "public" {
		t.Fatalf("expected public IP 8.8.8.8 to be refused by default, got class=%q allowed=%v", cls, ok)
	}
	if cls, ok := guard.Admit("100.101.61.8:51234", reg); !ok || cls != "tailnet" {
		t.Fatalf("expected Tailscale IP 100.101.61.8 to be admitted as tailnet, got class=%q allowed=%v", cls, ok)
	}
	if cls, ok := guard.Admit("192.168.1.25:51234", reg); !ok || cls != "private" {
		t.Fatalf("expected RFC1918 IP 192.168.1.25 to be admitted as private, got class=%q allowed=%v", cls, ok)
	}
	if cls, ok := guard.Admit("127.0.0.1:51234", reg); !ok || cls != "loopback" {
		t.Fatalf("expected loopback IP to be admitted, got class=%q allowed=%v", cls, ok)
	}

	ident, err := LoadOrCreateHostIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewWithRegistry(ServerOptions{
		Key:         ident.Key,
		Registry:    reg,
		SourceGuard: guard,
		Dispatch: func(ctx context.Context, c *Connection, m Message) error {
			return nil
		},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	req.RemoteAddr = "203.0.113.42:44123"
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 Forbidden for public peer IP, got %d", rec.Code)
	}
}
