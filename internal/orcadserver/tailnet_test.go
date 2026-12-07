package orcadserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

func TestEmbeddedTailnetPairingAndOutbound(t *testing.T) {
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	control := &testcontrol.Server{
		DERPMap:        integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		DNSConfig:      &tailcfg.DNSConfig{Proxied: true},
		MagicDNSDomain: "test-gorca.ts.net",
		RequireAuth:    true,
	}
	control.HTTPTestServer = httptest.NewServer(control)
	t.Cleanup(control.HTTPTestServer.Close)
	t.Setenv("TS_CONTROL_URL", control.HTTPTestServer.URL)
	t.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")
	for _, name := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CLIENT_SECRET", "TS_CLIENT_ID", "TS_ID_TOKEN", "TS_AUDIENCE", "TSNET_FORCE_LOGIN"} {
		t.Setenv(name, "")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()

	start := func(root string) (*orcarpc.LocalClient, orcad.Readiness, func()) {
		t.Helper()
		daemonCtx, stop := context.WithCancel(ctx)
		ready := make(chan orcad.Readiness, 1)
		done := make(chan error, 1)
		go func() {
			done <- RunWithOptions(daemonCtx, root, "", "", "", readyWriter(ready), RunOptions{InitEmptyDevProfile: true, NoPairing: true})
		}()
		closeDaemon := sync.OnceFunc(func() {
			stop()
			if err := <-done; err != nil {
				t.Errorf("orcad shutdown: %v", err)
			}
		})
		t.Cleanup(closeDaemon)
		var rd orcad.Readiness
		select {
		case rd = <-ready:
		case err := <-done:
			done <- err
			t.Fatalf("orcad exited before readiness: %v", err)
		case <-ctx.Done():
			t.Fatal("orcad did not become ready")
		}
		if !strings.HasPrefix(rd.BoundEndpoint, "ws://127.0.0.1:") {
			t.Fatalf("unexpected native bind: %s", rd.BoundEndpoint)
		}
		owner, err := orcarpc.ConnectLocal(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return owner, rd, closeDaemon
	}
	await := func(owner *orcarpc.LocalClient, predicate func(orcarpc.TailnetStatus) bool) orcarpc.TailnetStatus {
		t.Helper()
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			st, err := owner.TailnetStatus(ctx)
			if err == nil && predicate(st) {
				return st
			}
			select {
			case <-ctx.Done():
				t.Fatalf("tailnet state %q did not reach expected state: %v", st.State, err)
			case <-ticker.C:
			}
		}
	}
	join := func(owner *orcarpc.LocalClient) orcarpc.TailnetStatus {
		t.Helper()
		if _, err := owner.SetTailnetEnabled(ctx, true); err != nil {
			t.Fatal(err)
		}
		signIn := await(owner, func(st orcarpc.TailnetStatus) bool { return st.LoginURL != "" })
		if !control.CompleteAuth(signIn.LoginURL) {
			t.Fatal("test coordination server rejected sign-in")
		}
		return await(owner, func(st orcarpc.TailnetStatus) bool { return st.State == "running" })
	}

	rootA, rootB := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	a, rdA, stopA := start(rootA)
	b, _, _ := start(rootB)
	if status, err := a.TailnetStatus(ctx); err != nil || status.Enabled {
		t.Fatalf("embedded node is not off by default: enabled=%t, err=%v", status.Enabled, err)
	}
	aNode := join(a)
	bNode := join(b)
	controlURL, err := url.Parse(control.HTTPTestServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(aNode.Account, "@fake-control.example.net") || aNode.Tailnet != control.MagicDNSDomain ||
		aNode.ControlServer != controlURL.Host || !strings.HasPrefix(aNode.PreferredHostname, "gorca-") {
		t.Fatalf("owner status did not include the enrolled account and configured node details: %+v", aNode)
	}
	if aNode.Endpoint == bNode.Endpoint {
		t.Fatal("profiles shared a Tailscale identity")
	}
	var direct struct{ Endpoints []string }
	if err := a.Call(ctx, "pairing.getDirectEndpoints", nil, &direct); err != nil ||
		!slices.Equal(direct.Endpoints, []string{aNode.Endpoint, rdA.Endpoint}) {
		t.Fatalf("expected both embedded and native endpoints, got %v: %v", direct.Endpoints, err)
	}
	mobile, err := a.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{Scope: "mobile", Reach: "network"})
	if err != nil || !mobile.Available || mobile.Endpoint == nil || *mobile.Endpoint != aNode.Endpoint {
		t.Fatalf("mobile pairing did not advertise embedded node: %v", err)
	}
	link, err := a.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{Scope: "runtime", Reach: "network", EmbeddedTailnetOnly: true})
	if err != nil || !link.Available || link.Endpoint == nil || *link.Endpoint != aNode.Endpoint {
		t.Fatalf("desktop pairing did not advertise embedded node: %v", err)
	}
	pairURL, err := url.Parse(link.PairingURL)
	if err != nil {
		t.Fatal("invalid desktop pairing URL")
	}
	code, err := base64.RawURLEncoding.DecodeString(pairURL.Query().Get("code"))
	if err != nil {
		t.Fatal("invalid desktop pairing code")
	}
	var creds struct{ DeviceToken, PublicKeyB64, PairedDeviceID string }
	if json.Unmarshal(code, &creds) != nil || creds.DeviceToken == "" || creds.PublicKeyB64 == "" {
		t.Fatal("desktop pairing code has no authentication material")
	}
	u, err := url.Parse(aNode.Endpoint)
	if err != nil || aNode.DNSName == "" {
		t.Fatal("node is missing its MagicDNS name or endpoint")
	}
	// net/http treats a Unicode dot as an ASCII dot when dialing. It must
	// select the same embedded route before doing that conversion.
	u.Host = net.JoinHostPort(strings.ReplaceAll(aNode.DNSName, ".", "\u3002"), u.Port())
	record := fmt.Sprintf(`{"version":1,"environments":[{"id":"lab","name":"Lab","createdAt":1,"pairingRevision":1,"preferredEndpointId":"main","pairedDeviceId":%q,"endpoints":[{"id":"main","kind":"websocket","endpoint":%q,"deviceToken":%q,"publicKeyB64":%q}]}]}`, creds.PairedDeviceID, u.String(), creds.DeviceToken, creds.PublicKeyB64)
	if err := orcad.WritePrivateFileAtomic(filepath.Join(rootB, "orca-environments.json"), []byte(record)); err != nil {
		t.Fatal(err)
	}
	catalog, err := orcarpc.ReadSavedRemoteCatalog(rootB)
	if err != nil {
		t.Fatal(err)
	}
	httpClient := orcarpc.TailnetHTTPClient(u.String(), rootB, nil)
	if httpClient == nil {
		t.Fatal("MagicDNS did not select the embedded route")
	}
	remote, err := catalog.Connect(ctx, "lab", orcarpc.ConnectOptions{RemoteHTTPClient: httpClient})
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	if remote.RuntimeID != rdA.RuntimeID || remote.Local != nil {
		t.Fatal("outbound connection did not reach the paired remote runtime")
	}
	if _, err := remote.RepoList(ctx); err != nil {
		t.Fatal(err)
	}
	if err := remote.WS.Call(ctx, "gorca.tailnet.status", nil, nil); err == nil {
		t.Fatal("paired remote could read owner-only tailnet status")
	}
	if err := remote.WS.Call(ctx, "gorca.tailnet.signOut", nil, nil); err == nil {
		t.Fatal("paired remote could sign out the embedded node")
	}
	pin, err := orcarpc.DecodeBase64Key32(creds.PublicKeyB64)
	if err != nil {
		t.Fatal("invalid host key")
	}
	byIP := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: aNode.Endpoint, DeviceToken: creds.DeviceToken, PinnedDesktopPub: pin,
		HTTPClient: orcarpc.TailnetHTTPClient(aNode.Endpoint, rootB, nil),
	})
	if err := byIP.Connect(ctx); err != nil {
		t.Fatal("embedded connection via Tailscale IP:", err)
	}
	_ = byIP.Close()
	unpaired := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: aNode.Endpoint, DeviceToken: "not-a-pairing-token", PinnedDesktopPub: pin,
		HTTPClient: orcarpc.TailnetHTTPClient(aNode.Endpoint, rootB, nil),
	})
	defer unpaired.Close()
	if err := unpaired.Connect(ctx); err == nil {
		t.Fatal("tailnet access bypassed Orca pairing")
	}
	bad, restricted, renamed := "bad.name", true, "ORCAD-renamed"
	if _, err := a.ConfigureTailnet(ctx, orcarpc.TailnetSettingsPatch{Hostname: &bad}); err == nil {
		t.Fatal("accepted a multi-label preferred hostname")
	}
	settings, err := a.ConfigureTailnet(ctx, orcarpc.TailnetSettingsPatch{Hostname: &renamed, AccountOnly: &restricted})
	if err != nil || !settings.AccountOnly || settings.PreferredHostname != "orcad-renamed" {
		t.Fatalf("could not save tailnet controls: %v", err)
	}
	updated := await(a, func(st orcarpc.TailnetStatus) bool {
		return st.State == "running" && slices.ContainsFunc(control.AllNodes(), func(n *tailcfg.Node) bool {
			return n.Hostinfo.Valid() && n.Hostinfo.Hostname() == "orcad-renamed"
		})
	})
	get := func(endpoint string) int {
		t.Helper()
		client := orcarpc.TailnetHTTPClient(endpoint, rootB, nil)
		for {
			// Running can precede the peer learning the restarted node's path.
			attempt, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
			req, err := http.NewRequestWithContext(attempt, http.MethodGet, strings.Replace(endpoint, "ws://", "http://", 1), nil)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err == nil {
				resp.Body.Close()
				cancel()
				return resp.StatusCode
			}
			cancel()
			select {
			case <-ctx.Done():
				t.Fatal(err)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	if code := get(updated.Endpoint); code != http.StatusForbidden {
		t.Fatalf("different Tailscale account was not forbidden: HTTP %d", code)
	}
	var host, peer *tailcfg.Node
	for _, node := range control.AllNodes() {
		switch node.Hostinfo.Hostname() {
		case "orcad-renamed":
			host = node
		case bNode.PreferredHostname:
			peer = node
		}
	}
	if host == nil || peer == nil || host.User == peer.User {
		t.Fatal("expected two distinct test accounts before changing peer ownership")
	}
	originalUser := peer.User
	peer.User = host.User
	control.UpdateNode(peer.Clone())
	for get(updated.Endpoint) == http.StatusForbidden {
		select {
		case <-ctx.Done():
			t.Fatal("same-account peer was not admitted")
		case <-time.After(25 * time.Millisecond):
		}
	}
	peer.User = originalUser
	control.UpdateNode(peer)
	stopA()
	a, _, _ = start(rootA)
	if fresh := await(a, func(st orcarpc.TailnetStatus) bool { return st.State == "running" }); !fresh.AccountOnly || fresh.PreferredHostname != "orcad-renamed" || fresh.Endpoint != aNode.Endpoint {
		t.Fatal("tailnet controls did not survive daemon restart")
	}
	restricted = false
	if _, err := a.ConfigureTailnet(ctx, orcarpc.TailnetSettingsPatch{AccountOnly: &restricted}); err != nil {
		t.Fatal(err)
	}
	ready := await(a, func(st orcarpc.TailnetStatus) bool { return st.State == "running" })
	if code := get(ready.Endpoint); code == http.StatusForbidden {
		t.Fatal("disabling account-only did not allow the other tailnet account")
	}
	if _, err := b.SetTailnetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if orcad.TailnetEnabled(rootB) {
		t.Fatal("disable did not clear auto-start")
	}
	if client, err := catalog.Connect(ctx, "lab", orcarpc.ConnectOptions{RemoteHTTPClient: httpClient}); err == nil {
		client.Close()
		t.Fatal("an embedded dial succeeded after disable")
	}
	if _, err := os.Stat(filepath.Join(rootB, "embedded-tailnet", "tailscaled.state")); err != nil {
		t.Fatal("disable did not preserve the node state")
	}
	signedOut, err := a.SignOutTailnet(ctx)
	if err != nil || signedOut.Enabled || signedOut.Account != "" || signedOut.Endpoint != "" || orcad.TailnetEnabled(rootA) {
		t.Fatalf("sign-out did not stop serving and clear the displayed identity: %v", err)
	}
	if _, err := a.SetTailnetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	await(a, func(st orcarpc.TailnetStatus) bool { return st.State == "needs-login" && st.LoginURL != "" })
}

func TestHostTailscaleWorksWithoutForcingEmbeddedTailscale(t *testing.T) {
	control := &testcontrol.Server{
		DERPMap:        integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		DNSConfig:      &tailcfg.DNSConfig{Proxied: true},
		MagicDNSDomain: "test-gorca-host.ts.net",
		RequireAuth:    true,
	}
	control.HTTPTestServer = httptest.NewServer(control)
	t.Cleanup(control.HTTPTestServer.Close)
	t.Setenv("TS_CONTROL_URL", control.HTTPTestServer.URL)
	t.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")

	prevDetector := detectHostTailscaleIPv4
	fakeHostTS := "100.88.77.66"
	detectHostTailscaleIPv4 = func() string { return fakeHostTS }
	t.Cleanup(func() { detectHostTailscaleIPv4 = prevDetector })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	start := func(root string) (*orcarpc.LocalClient, orcad.Readiness, func()) {
		t.Helper()
		daemonCtx, stop := context.WithCancel(ctx)
		ready := make(chan orcad.Readiness, 1)
		done := make(chan error, 1)
		go func() {
			done <- RunWithOptions(daemonCtx, root, "", "", "", readyWriter(ready), RunOptions{InitEmptyDevProfile: true, NoPairing: true})
		}()
		closeDaemon := sync.OnceFunc(func() {
			stop()
			if err := <-done; err != nil {
				t.Errorf("orcad shutdown: %v", err)
			}
		})
		t.Cleanup(closeDaemon)
		var rd orcad.Readiness
		select {
		case rd = <-ready:
		case err := <-done:
			t.Fatalf("orcad exited before readiness: %v", err)
		case <-ctx.Done():
			t.Fatal("orcad did not become ready")
		}
		owner, err := orcarpc.ConnectLocal(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return owner, rd, closeDaemon
	}

	hostRoot := filepath.Join(t.TempDir(), "host")
	clientRoot := filepath.Join(t.TempDir(), "client")
	hostOwner, hostReady, stopHost := start(hostRoot)
	clientOwner, _, _ := start(clientRoot)

	// 1. With Embedded Tailscale OFF and Host Tailscale ON, "Share this machine -> Tailscale" (RequireTailnet)
	// and Mobile Pairing QR both advertise the host's Tailscale IP without demanding Embedded Tailscale.
	grant := true
	shareOffer, err := hostOwner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope: "runtime", Reach: "network", RequireTailnet: true, GrantDesktopControl: &grant,
	})
	if err != nil || !shareOffer.Available || shareOffer.Endpoint == nil || !strings.HasPrefix(*shareOffer.Endpoint, "ws://100.88.77.66:") {
		t.Fatalf("RequireTailnet did not use host Tailscale when embedded node was disabled: %+v, err=%v", shareOffer, err)
	}
	mobileOffer, err := hostOwner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope: "mobile", Reach: "network",
	})
	if err != nil || !mobileOffer.Available || mobileOffer.Endpoint == nil || !strings.HasPrefix(*mobileOffer.Endpoint, "ws://100.88.77.66:") {
		t.Fatalf("mobile pairing did not use host Tailscale: %+v, err=%v", mobileOffer, err)
	}

	// 2. Restarting host orcad while the network pairing offer is still unscanned (LastSeenAt == 0)
	// must keep the network listener open (0.0.0.0) so pasting the link still connects!
	_ = hostOwner.Close()
	stopHost()
	hostOwner, hostReady, _ = start(hostRoot)
	if !strings.HasPrefix(hostReady.BoundEndpoint, "ws://0.0.0.0:") {
		t.Fatalf("expected restart with unexpired pending network offer to bind 0.0.0.0, got %s", hostReady.BoundEndpoint)
	}

	// 3. Even if Embedded Tailscale is toggled ON in needs-login (unconnected) on both machines,
	// pairing offers and outbound TailnetHTTPClient fall back to the host network instead of failing.
	if _, err := hostOwner.SetTailnetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := clientOwner.SetTailnetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	shareWhileNeedsLogin, err := hostOwner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope: "runtime", Reach: "network", RequireTailnet: true, GrantDesktopControl: &grant,
	})
	if err != nil || !shareWhileNeedsLogin.Available || shareWhileNeedsLogin.Endpoint == nil || !strings.HasPrefix(*shareWhileNeedsLogin.Endpoint, "ws://100.88.77.66:") {
		t.Fatalf("RequireTailnet failed when embedded Tailscale was needs-login and host Tailscale was active: %+v, err=%v", shareWhileNeedsLogin, err)
	}

	// Rewrite advertised host IP to 127.0.0.1:<boundPort> only for local loopback test transport verification,
	// while exercising TailnetHTTPClient's fallback when embedded Tailscale is enabled & needs-login.
	offerURL, err := url.Parse(*shareWhileNeedsLogin.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	localReachableLink := rewriteOfferEndpointForTest(t, shareWhileNeedsLogin.PairingURL, "ws://127.0.0.1:"+offerURL.Port())
	if _, err := orcarpc.AddRemoteAccessLink(ctx, clientRoot, localReachableLink, orcarpc.ConnectOptions{
		RemoteHTTPClient: orcarpc.TailnetHTTPClient("ws://100.88.77.66:"+offerURL.Port(), clientRoot, nil),
	}); err != nil {
		t.Fatalf("AddRemoteAccessLink with TailnetHTTPClient fallback failed: %v", err)
	}

	// 4. When NEITHER host Tailscale NOR embedded Tailscale is active, RequireTailnet reports tailnet_not_ready.
	fakeHostTS = ""
	_ = hostOwner.SetTailnetEnabled
	if _, err := hostOwner.SetTailnetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	noTS, err := hostOwner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope: "runtime", Reach: "network", RequireTailnet: true,
	})
	if err != nil || noTS.Available || noTS.Reason != "tailnet_not_ready" {
		t.Fatalf("expected tailnet_not_ready when no Tailscale is active, got %+v, err=%v", noTS, err)
	}
}

func rewriteOfferEndpointForTest(t *testing.T, pairingURL, newEndpoint string) string {
	t.Helper()
	u, err := url.Parse(pairingURL)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(u.Query().Get("code"))
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	payload["endpoint"] = newEndpoint
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("code", base64.RawURLEncoding.EncodeToString(encoded))
	u.RawQuery = q.Encode()
	return u.String()
}
