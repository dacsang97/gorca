package orcadserver

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func firstNonLoopbackLocalIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet == nil || ipNet.IP == nil {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 != nil && !v4.IsLoopback() && !v4.IsUnspecified() {
				return v4.String()
			}
		}
	}
	return ""
}

func TestMobilePairingSkipsShadowedPortsAndSelfVerifiesEndpointKey(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	fakeHome := makeShortTestDir(t, "gp-qr-home-")
	t.Setenv("HOME", fakeHome)
	t.Setenv("APPDATA", fakeHome)
	// Deferred import discovers its source from these variables; a Gorca terminal points them
	// at the live Gorca profile, so keep the test inside its fake home.
	t.Setenv("ORCA_USER_DATA", filepath.Join(fakeHome, "no-orca"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(fakeHome, "no-orca"))

	// 1. Expired or near-expiry unscanned mobile offers are never reused by CreateOffer.
	regDir := makeShortTestDir(t, "gp-qr-exp-")
	ident, err := paired.LoadOrCreateHostIdentity(regDir)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := paired.LoadDeviceRegistry(regDir)
	if err != nil {
		t.Fatal(err)
	}
	offer1, err := reg.CreateOffer(paired.CreateOfferRequest{Scope: "mobile", Reach: "network"}, "ws://127.0.0.1:6768", ident.PublicKeyB64, &ident.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	// Force offer1's expiry to 30 seconds from now (inside the 5-minute safety margin).
	soonExp := time.Now().Add(30 * time.Second).UnixMilli()
	rawDevs, err := orcarpcDecodeDevicesFileForTest(regDir)
	if err != nil {
		t.Fatal(err)
	}
	rawDevs[0]["offerExpiresAt"] = soonExp
	bDevs, _ := json.MarshalIndent(rawDevs, "", "  ")
	if err := orcad.WritePrivateFileAtomic(filepath.Join(regDir, paired.DevicesFileName), bDevs); err != nil {
		t.Fatal(err)
	}
	reg.Reload()

	offer2, err := reg.CreateOffer(paired.CreateOfferRequest{Scope: "mobile", Reach: "network"}, "ws://127.0.0.1:6768", ident.PublicKeyB64, &ident.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	if offer2.DeviceID == offer1.DeviceID {
		t.Fatalf("CreateOffer reused near-expiry unscanned offer %s", offer1.DeviceID)
	}

	localIP := firstNonLoopbackLocalIPv4()
	if localIP == "" {
		return
	}

	// 2. Startup port ladder must skip a port whose specific interface IP (<localIP>:<port>) or wildcard (0.0.0.0:<port>) is occupied!
	// Find a free port in 6770..6795 to occupy on <localIP>.
	var shadowLn net.Listener
	shadowPort := 0
	for p := 6770; p <= 6795; p++ {
		ln, lErr := net.Listen("tcp4", net.JoinHostPort(localIP, strconv.Itoa(p)))
		if lErr == nil {
			shadowLn = ln
			shadowPort = p
			break
		}
	}
	if shadowLn != nil {
		defer shadowLn.Close()
		candDir := makeShortTestDir(t, "gp-qr-lad-")
		_ = orcad.WritePrivateFileAtomic(filepath.Join(candDir, paired.FallbackPortFileName), []byte(`{"port":`+strconv.Itoa(shadowPort)+`}`))
		dynLn, oErr := paired.OpenHostListener(candDir, paired.ListenerOptions{HasNetDevices: true})
		if oErr != nil {
			t.Fatalf("OpenHostListener failed: %v", oErr)
		}
		gotPort := dynLn.Port()
		_ = dynLn.Close()
		if gotPort == shadowPort {
			t.Fatalf("OpenHostListener bound shadowed port %d despite %s:%d already listening!", gotPort, localIP, shadowPort)
		}
	}

	// 3. Live `pairing.createOffer` self-verifies advertised endpoint E2EE identity and automatically rebinds if shadowed post-startup!
	srvRoot := filepath.Join(fakeHome, "cand-srv")
	var readyBuf bytes.Buffer
	runCtx, stopSrv := context.WithCancel(ctx)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- RunWithOptions(runCtx, srvRoot, "", "", "", &readyBuf, RunOptions{
			AllowDeferredImport: true,
		})
	}()
	defer func() {
		stopSrv()
		select {
		case <-doneCh:
		default:
		}
	}()

	var meta *orcad.RuntimeMetadata
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case rErr := <-doneCh:
			t.Fatalf("RunWithOptions exited early: %v", rErr)
		default:
		}
		if m, mErr := orcad.ReadRuntimeMetadata(srvRoot); mErr == nil && m.RuntimeID != "" {
			meta = m
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if meta == nil {
		t.Fatal("timed out waiting for runtime metadata")
	}

	lc, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}

	// First network offer widens to 0.0.0.0:<portA>.
	firstOffer, err := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "mobile",
		Address: localIP,
	})
	if err != nil || !firstOffer.Available || firstOffer.Endpoint == nil {
		t.Fatalf("initial CreatePairingOffer failed: res=%+v err=%v", firstOffer, err)
	}
	_, portAStr, _ := net.SplitHostPort((*firstOffer.Endpoint)[len("ws://"):])
	portA, _ := strconv.Atoi(portAStr)

	// On BSD/macOS where binding <localIP>:<portA> over 0.0.0.0:<portA> succeeds, spin up a rogue E2EE server with a DIFFERENT key!
	rogueLn, rogueErr := net.Listen("tcp4", net.JoinHostPort(localIP, strconv.Itoa(portA)))
	if rogueErr == nil {
		defer rogueLn.Close()
		rogueKey, _ := ecdh.X25519().GenerateKey(rand.Reader)
		rogueSrv := &http.Server{
			Handler: paired.New(rogueKey, func(string) bool { return false }, func(context.Context, []byte) ([]byte, error) { return nil, nil }),
		}
		defer rogueSrv.Close()
		go func() { _ = rogueSrv.Serve(rogueLn) }()

		// Requesting a mobile offer now MUST detect the rogue key on <localIP>:<portA> and automatically rebind to a clean port!
		healedOffer, hErr := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
			Scope:   "mobile",
			Address: localIP,
		})
		if hErr != nil || !healedOffer.Available || healedOffer.Endpoint == nil {
			t.Fatalf("healed CreatePairingOffer failed: res=%+v err=%v", healedOffer, hErr)
		}
		if *healedOffer.Endpoint == *firstOffer.Endpoint {
			t.Fatalf("CreatePairingOffer kept shadowed endpoint %s instead of rebinding!", *healedOffer.Endpoint)
		}
		firstOffer = healedOffer
	}

	// Simulate exact Orca Mobile handshake (`NewLegacyClientE2EEV2Session` without `ciphers` + bearer token + `status.get` + `pairing.exchangeTicket`)!
	decodedOffer, err := orcarpc.DecodePairingOffer(firstOffer.PairingURL)
	if err != nil {
		t.Fatalf("DecodePairingOffer: %v", err)
	}
	expectedPub, err := base64.StdEncoding.DecodeString(decodedOffer.PublicKeyB64)
	if err != nil {
		t.Fatal(err)
	}
	wsConn, _, err := websocket.Dial(ctx, decodedOffer.Endpoint, nil)
	if err != nil {
		t.Fatalf("mobile WebSocket dial %s failed: %v", decodedOffer.Endpoint, err)
	}
	defer wsConn.CloseNow()

	mobSess, hello, err := orcarpc.NewLegacyClientE2EEV2Session("direct", "")
	if err != nil {
		t.Fatal(err)
	}
	helloRaw, _ := json.Marshal(hello)
	if err := wsConn.Write(ctx, websocket.MessageText, helloRaw); err != nil {
		t.Fatal(err)
	}
	_, readyRaw, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ready orcarpc.E2EEV2Ready
	if err := json.Unmarshal(readyRaw, &ready); err != nil {
		t.Fatal(err)
	}
	if err := mobSess.CompleteHandshake(ready, expectedPub); err != nil {
		t.Fatalf("mobile E2EE v2 CompleteHandshake failed (would trigger QR expired on phone!): %v", err)
	}
	authPayload, _ := json.Marshal(map[string]any{
		"type":              "e2ee_auth",
		"v":                 2,
		"transcriptHashB64": mobSess.TranscriptHashB64(),
		"deviceToken":       decodedOffer.DeviceToken,
	})
	encAuth, err := mobSess.SealText(string(authPayload))
	if err != nil {
		t.Fatal(err)
	}
	if err := wsConn.Write(ctx, websocket.MessageText, []byte(encAuth)); err != nil {
		t.Fatal(err)
	}
	_, authReplyRaw, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	authReplyPlain, err := mobSess.OpenText(string(authReplyRaw))
	if err != nil {
		t.Fatal(err)
	}
	var authReply struct {
		Type string `json:"type"`
		V    int    `json:"v"`
	}
	if json.Unmarshal([]byte(authReplyPlain), &authReply) != nil || authReply.Type != "e2ee_authenticated" || authReply.V != 2 {
		t.Fatalf("mobile e2ee_auth rejected: %s", authReplyPlain)
	}

	// Send `status.get` and `pairing.exchangeTicket` just like `startPreProfilePairing` on Orca Mobile.
	statusReq, _ := json.Marshal(map[string]any{
		"id":          "mob-1",
		"deviceToken": decodedOffer.DeviceToken,
		"method":      "status.get",
		"params":      map[string]any{},
	})
	encStatus, _ := mobSess.SealText(string(statusReq))
	if err := wsConn.Write(ctx, websocket.MessageText, []byte(encStatus)); err != nil {
		t.Fatal(err)
	}
	_, statusRespFrame, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	statusRespPlain, err := mobSess.OpenText(string(statusRespFrame))
	if err != nil {
		t.Fatal(err)
	}
	var statusResp orcarpc.Response
	if json.Unmarshal([]byte(statusRespPlain), &statusResp) != nil || !statusResp.OK {
		t.Fatalf("mobile status.get failed: %s", statusRespPlain)
	}

	var newTokBytes [24]byte
	_, _ = rand.Read(newTokBytes[:])
	newToken := hex.EncodeToString(newTokBytes[:])
	exReq, _ := json.Marshal(map[string]any{
		"id":          "mob-2",
		"deviceToken": decodedOffer.DeviceToken,
		"method":      "pairing.exchangeTicket",
		"params":      map[string]any{"deviceToken": newToken},
	})
	encEx, _ := mobSess.SealText(string(exReq))
	if err := wsConn.Write(ctx, websocket.MessageText, []byte(encEx)); err != nil {
		t.Fatal(err)
	}
	_, exRespFrame, err := wsConn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	exRespPlain, err := mobSess.OpenText(string(exRespFrame))
	if err != nil {
		t.Fatal(err)
	}
	var exResp orcarpc.Response
	if json.Unmarshal([]byte(exRespPlain), &exResp) != nil || !exResp.OK {
		t.Fatalf("mobile pairing.exchangeTicket failed: %s", exRespPlain)
	}
}

func orcarpcDecodeDevicesFileForTest(root string) ([]map[string]any, error) {
	var out []map[string]any
	raw, err := os.ReadFile(filepath.Join(root, paired.DevicesFileName))
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(raw, &out)
}

func TestPinnedBindMismatchReportsTruthfulReasonAndDeletedRootSelfStops(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	localIP := firstNonLoopbackLocalIPv4()
	if localIP != "" {
		// Find a distinct local IPv4 (or synthetic private IPv4 if only one interface is up) to verify
		// pinned-bind mismatch is never misreported as "answered by another process".
		otherLocalIP := ""
		if ifaces, err := net.Interfaces(); err == nil {
			for _, iface := range ifaces {
				if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
					continue
				}
				addrs, _ := iface.Addrs()
				for _, a := range addrs {
					if ipNet, ok := a.(*net.IPNet); ok && ipNet != nil && ipNet.IP != nil {
						if v4 := ipNet.IP.To4(); v4 != nil && !v4.IsLoopback() && !v4.IsUnspecified() && v4.String() != localIP {
							otherLocalIP = v4.String()
							break
						}
					}
				}
				if otherLocalIP != "" {
					break
				}
			}
		}

		fakeHome := makeShortTestDir(t, "gp-pin-home-")
		t.Setenv("HOME", fakeHome)
		t.Setenv("APPDATA", fakeHome)
		// Deferred import discovers its source from these variables; a Gorca terminal points them
		// at the live Gorca profile, so keep the test inside its fake home.
		t.Setenv("ORCA_USER_DATA", filepath.Join(fakeHome, "no-orca"))
		t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(fakeHome, "no-orca"))
		srvRoot := filepath.Join(fakeHome, "pinned-srv")
		runCtx, stopSrv := context.WithCancel(ctx)
		doneCh := make(chan error, 1)
		go func() {
			doneCh <- RunWithOptions(runCtx, srvRoot, "", "", "", nil, RunOptions{
				AllowDeferredImport: true,
				InitEmptyDevProfile: true,
				PinnedBind:          localIP,
				RefusePublic:        true,
			})
		}()

		var meta *orcad.RuntimeMetadata
		for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
			if m, err := orcad.ReadRuntimeMetadata(srvRoot); err == nil && m.RuntimeID != "" {
				meta = m
				break
			}
		}
		if meta == nil {
			stopSrv()
			t.Fatal("timed out waiting for pinned runtime metadata")
		}
		lc, err := orcarpc.NewLocalClientFromMetadata(meta)
		if err != nil {
			stopSrv()
			t.Fatal(err)
		}

		// Requesting the pinned interface itself succeeds cleanly.
		okOffer, err := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
			Scope:   "mobile",
			Address: localIP,
		})
		if err != nil || !okOffer.Available {
			stopSrv()
			t.Fatalf("expected offer on pinned interface %s to succeed, got %+v err=%v", localIP, okOffer, err)
		}

		if otherLocalIP != "" {
			mismatchOffer, mErr := lc.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
				Scope:   "mobile",
				Address: otherLocalIP,
			})
			if mErr != nil {
				stopSrv()
				t.Fatalf("CreatePairingOffer on %s failed: %v", otherLocalIP, mErr)
			}
			if mismatchOffer.Available || mismatchOffer.Reason != "pinned_bind_mismatch" {
				stopSrv()
				t.Fatalf("expected pinned_bind_mismatch when pinned to %s and requesting %s, got %+v", localIP, otherLocalIP, mismatchOffer)
			}
		}
		_ = lc.Close()

		// Deleting srvRoot (on Unix) or unlinking orcad.lock + orca-runtime.json (on Windows where
		// .runtime.lock holds an exclusive LockFileEx handle until RunWithOptions exits) MUST cause
		// orcad to self-stop cleanly without recreating metadata or holding its port!
		if runtime.GOOS == "windows" {
			if err := os.Remove(filepath.Join(srvRoot, orcad.OrcadLockFileName)); err != nil {
				stopSrv()
				t.Fatal(err)
			}
			_ = os.Remove(filepath.Join(srvRoot, "orca-runtime.json"))
		} else if err := os.RemoveAll(srvRoot); err != nil {
			stopSrv()
			t.Fatal(err)
		}
		select {
		case runErr := <-doneCh:
			stopSrv()
			if runErr != nil {
				t.Fatalf("expected clean self-stop when profile root/lock removed, got %v", runErr)
			}
		case <-time.After(5 * time.Second):
			stopSrv()
			t.Fatal("orcad stayed alive after its profile root and orcad.lock were deleted")
		}
		if runtime.GOOS == "windows" {
			if _, statErr := os.Stat(filepath.Join(srvRoot, "orca-runtime.json")); !os.IsNotExist(statErr) {
				t.Fatalf("orca-runtime.json remained after self-stop: %v", statErr)
			}
			if err := os.RemoveAll(srvRoot); err != nil {
				t.Fatalf("expected all Windows file locks on %s released after self-stop: %v", srvRoot, err)
			}
		} else if _, statErr := os.Stat(srvRoot); !os.IsNotExist(statErr) {
			t.Fatalf("deleted profile root %s was resurrected by background ticker", srvRoot)
		}
	}
}
