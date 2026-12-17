package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestBotHostDefaultsValidationAndOldRecords(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	// Old record without hostId reads as local.
	if got := botHostOf(botRecord{"id": "old"}); got != botLocalHostID {
		t.Fatalf("botHostOf(old) = %q, want local", got)
	}
	// Default create stores local.
	out := e.mustCall(t, "bots.create", map[string]any{"name": "Local bot"})
	if host := botString(out["bot"].(map[string]any), "hostId"); host != botLocalHostID {
		t.Fatalf("default hostId = %q", host)
	}
	list := e.mustCall(t, "bots.list", map[string]any{})["bots"].([]any)
	found := false
	for _, raw := range list {
		b := raw.(map[string]any)
		if b["name"] == "Local bot" {
			found = true
			if b["hostId"] != botLocalHostID {
				t.Fatalf("listed hostId = %v", b["hostId"])
			}
		}
	}
	if !found {
		t.Fatal("created bot missing from list")
	}
	// An old record with no hostId is listed as local.
	bots, err := e.srv.readBots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	delete(bots[0], "hostId")
	if err := e.srv.mutateBotDomains(context.Background(), func(d *botDomains) error {
		d.Bots[0] = bots[0]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	list = e.mustCall(t, "bots.list", map[string]any{})["bots"].([]any)
	if host := list[0].(map[string]any)["hostId"]; host != botLocalHostID {
		t.Fatalf("old record listed hostId = %v", host)
	}
	// Invalid and unpaired host ids are refused.
	if _, rpcErr := e.call(t, "bots.create", map[string]any{"name": "Bad", "hostId": "bad host/../x"}); rpcErr == nil || rpcErr.Code != "invalid_argument" {
		t.Fatalf("bad hostId: %v", rpcErr)
	}
	if _, rpcErr := e.call(t, "bots.create", map[string]any{"name": "Unpaired", "hostId": "studio"}); rpcErr == nil || rpcErr.Code != "bots_host_unpaired" {
		t.Fatalf("unpaired hostId: %v", rpcErr)
	}
	// A paired host that advertises the bots capability can take a bot record.
	e.srv.botsHostHooks = &botsHostHooks{
		paired: func(id string) bool { return id == "studio" },
		hostInfo: func(context.Context, string) (botHostInfo, error) {
			return botHostInfo{HostID: "local", Capabilities: []string{botHostCapability}, Computer: "Studio"}, nil
		},
	}
	created := e.mustCall(t, "bots.create", map[string]any{"name": "Remote", "hostId": "studio"})
	remoteBot := created["bot"].(map[string]any)
	if remoteBot["hostId"] != "studio" {
		t.Fatalf("remote hostId = %v", remoteBot["hostId"])
	}
	// A bot stays on its computer: changing hostId is refused.
	if _, rpcErr := e.call(t, "bots.update", map[string]any{
		"botId": remoteBot["id"], "updates": map[string]any{"hostId": "local"},
	}); rpcErr == nil || rpcErr.Code != "invalid_argument" || !strings.Contains(rpcErr.Message, "stays on the computer") {
		t.Fatalf("host move: %v", rpcErr)
	}
}

func TestBotCreateOfferOnSelectsPairedHost(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	e.srv.botsHostHooks = &botsHostHooks{
		paired: func(id string) bool { return id == "studio" },
		hostInfo: func(context.Context, string) (botHostInfo, error) {
			return botHostInfo{HostID: "local", Capabilities: []string{botHostCapability}, Computer: "Studio"}, nil
		},
	}
	// Unpaired host is refused when proposing from a bot chat (Orca CLI `bot create --offer --on`).
	if _, rpcErr := e.call(t, "bots.createOffer", map[string]any{
		"callerSessionId": e.alphaHome, "name": "Offered", "purpose": "Helps.", "on": "nowhere",
	}); rpcErr == nil || rpcErr.Code != "bots_host_unpaired" {
		t.Fatalf("offer on unpaired host: %v", rpcErr)
	}
	out := e.mustCall(t, "bots.createOffer", map[string]any{
		"callerSessionId": e.alphaHome, "name": "Offered", "purpose": "Helps.", "on": "studio",
	})
	offerID, _ := out["offerId"].(string)
	created := e.mustCall(t, "bots.create", map[string]any{
		"fromOffer": map[string]any{"botId": e.alpha, "offerId": offerID},
	})
	if host := botString(created["bot"].(map[string]any), "hostId"); host != "studio" {
		t.Fatalf("created from offer hostId = %q", host)
	}
}

func TestBotHostCapabilityHandshakeRefusesOldPeer(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	// An older peer answers method_not_found: the refusal names the update.
	e.srv.botsHostHooks = &botsHostHooks{
		paired: func(id string) bool { return id == "oldbox" },
		hostInfo: func(context.Context, string) (botHostInfo, error) {
			return botHostInfo{}, &orcarpc.RPCError{Code: "method_not_found", Message: "Unknown method: bots.host.info"}
		},
	}
	if _, rpcErr := e.call(t, "bots.create", map[string]any{"name": "Old", "hostId": "oldbox"}); rpcErr == nil || rpcErr.Code != "bots_host_update_required" || !strings.Contains(rpcErr.Message, "Update the paired computer") {
		t.Fatalf("old peer create: %v", rpcErr)
	}
	// A peer whose info lacks the bots capability is refused the same way.
	e.srv.botsHostHooks.hostInfo = func(context.Context, string) (botHostInfo, error) {
		return botHostInfo{HostID: "local", Capabilities: []string{"some.other.v1"}}, nil
	}
	if _, rpcErr := e.call(t, "bots.create", map[string]any{"name": "Old2", "hostId": "oldbox"}); rpcErr == nil || rpcErr.Code != "bots_host_update_required" {
		t.Fatalf("capability missing: %v", rpcErr)
	}
	// bots.host.info works even with bots off and reports the capability.
	raw, _ := json.Marshal(map[string]any{})
	out, rpcErr, handled := e.srv.dispatchBotsDomain(context.Background(), localrpc.Request{Method: "bots.host.info", Params: raw})
	if !handled || rpcErr != nil {
		t.Fatalf("bots.host.info: handled=%v err=%v", handled, rpcErr)
	}
	info := asMap(out)
	if info["hostId"] != botLocalHostID || !containsFold(stringSlice(info["capabilities"]), botHostCapability) {
		t.Fatalf("host info: %v", info)
	}
}

func stringSlice(v any) []string {
	var out []string
	if list, ok := v.([]any); ok {
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	}
	if list, ok := v.([]string); ok {
		out = list
	}
	return out
}

func TestBotsPairedScopeAndHostAccessGate(t *testing.T) {
	if _, ok := extensionPermissionTable["bots.host.info"]; !ok {
		t.Fatal("bots.host.info missing from extension permission table")
	}
	if _, ok := extensionPermissionTable["bots.remote.ask"]; !ok {
		t.Fatal("bots.remote.ask missing from extension permission table")
	}
	if _, ok := extensionPermissionTable["bots.heldAsks"]; !ok {
		t.Fatal("bots.heldAsks missing from extension permission table")
	}
	if got := permissionForMethod("pairing.setBotsHostAccess"); got != permPairingAdmin {
		t.Fatalf("pairing.setBotsHostAccess permission = %q", got)
	}
	owner := (*paired.Principal)(nil)
	if err := authorizeCallerForMethod(owner, "bots.list"); err != nil {
		t.Fatalf("local owner denied: %v", err)
	}
	phone := &paired.Principal{DeviceID: "phone", Scope: "mobile"}
	if err := authorizeCallerForMethod(phone, "bots.list"); err != nil {
		t.Fatalf("mobile allowlisted bots.list denied: %v", err)
	}
	if err := authorizeCallerForMethod(phone, "bots.chats.open"); err == nil || err.Code != "forbidden" {
		t.Fatalf("mobile non-allowlisted bots method: %v", err)
	}
	peer := &paired.Principal{DeviceID: "peer", Scope: "runtime"}
	for _, method := range []string{"bots.list", "bots.groups.create", "bots.host.info", "bots.remote.ask", "bots.heldAsks"} {
		if err := authorizeCallerForMethod(peer, method); err == nil || err.Code != "forbidden" || !strings.Contains(err.Message, BotHostAccessGrant) {
			t.Fatalf("ungranted paired desktop %s: %v", method, err)
		}
	}
	peer.Grants = []string{BotHostAccessGrant}
	for _, method := range []string{"bots.list", "bots.groups.create", "bots.host.info", "bots.remote.ask", "bots.heldAsks"} {
		if err := authorizeCallerForMethod(peer, method); err != nil {
			t.Fatalf("granted paired desktop %s denied: %v", method, err)
		}
	}
	// A non-bots method is unaffected by the bots grant.
	peer.Grants = nil
	if err := authorizeCallerForMethod(peer, "repo.list"); err != nil {
		t.Fatalf("non-bots method denied: %v", err)
	}
}

func TestBotsHeldAsksVisibleOnlyToHostDesktop(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	raw, _ := json.Marshal(map[string]any{})
	_, rpcErr, handled := e.srv.dispatchBotsDomain(withRPCPrincipal(context.Background(), &paired.Principal{DeviceID: "phone", Scope: "mobile"}), localrpc.Request{Method: "bots.heldAsks", Params: raw})
	if !handled || rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("phone heldAsks: handled=%v err=%v", handled, rpcErr)
	}
}

func TestPairingSetBotsHostAccessIsDispatchedOwnerOnly(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	// Owner-only pairing admin permission: a paired desktop without the grant is refused.
	peer := &paired.Principal{DeviceID: "desk", Scope: "runtime", Grants: []string{BotHostAccessGrant}}
	if err := authorizeCallerForMethod(peer, "pairing.setBotsHostAccess"); err == nil || err.Code != "forbidden" {
		t.Fatalf("paired desktop host switch: %v", err)
	}
	// Local owner reaches the handler (invalid payload is an argument error, not method_not_found).
	_, rpcErr := e.srv.dispatchOwnerPairing(context.Background(), localrpc.Request{Method: "pairing.setBotsHostAccess", Params: json.RawMessage(`{}`)})
	if rpcErr == nil || rpcErr.Code != "invalid_argument" {
		t.Fatalf("host switch handler: %v", rpcErr)
	}
}

func TestBotHostUnavailableErrorMapping(t *testing.T) {
	if !errors.Is(botHostCapabilityError(&orcarpc.RPCError{Code: "method_not_found"}), errBotHostUpdateNeeded) {
		t.Fatal("method_not_found should map to bots_host_update_required")
	}
	if !errors.Is(botHostCapabilityError(errors.New("boom")), errBotHostUnavailable) {
		t.Fatal("other errors map to unavailable")
	}
}
