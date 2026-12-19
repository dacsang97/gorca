package orcadserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

func TestAccessGateOwnerGrantRequestDecideRedeem(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	b := e.mustCall(t, "bots.create", map[string]any{"name": "Guard", "purpose": "Watches the line."})["bot"].(map[string]any)
	id := b["id"].(string)
	ctx := context.Background()

	// Owner is allowed by default; outsiders are refused and a waiting request is recorded once.
	if ok, note := botInboundAllowed(ctx, id, "slack", "owner"); !ok || note != "" {
		t.Fatalf("owner gate: ok=%v note=%q", ok, note)
	}
	ok, note := botInboundAllowed(ctx, id, "slack", "U_STRANGER")
	if ok || note == "" {
		t.Fatalf("outsider gate: ok=%v note=%q", ok, note)
	}
	ok2, _ := botInboundAllowed(ctx, id, "slack", "U_STRANGER")
	if ok2 {
		t.Fatal("outsider allowed on repeat")
	}
	list := e.mustCall(t, "bots.access.list", nil)
	if list["ok"] != true {
		t.Fatalf("access.list: %v", list)
	}
	values := list["value"].([]any)
	if len(values) != 1 {
		t.Fatalf("want one waiting request, got %v", values)
	}
	req := values[0].(map[string]any)
	if req["requestId"] == "" || req["botId"] != id || req["source"] != "slack" {
		t.Fatalf("request shape: %v", req)
	}
	reqID := req["requestId"].(string)
	token, _ := req["reviewToken"].(string)
	if token == "" {
		// Older shapes don't expose the token; read it from the store for the redeem check.
		db, dbErr := e.srv.botItemsDB()
		if dbErr != nil {
			t.Fatal(dbErr)
		}
		if err := db.QueryRow(`SELECT token FROM bot_access_requests WHERE request_id = ?`, reqID).Scan(&token); err != nil {
			t.Fatal(err)
		}
	}

	// Redeem is single use and does not grant access; it only opens the owner's review.
	redeemed := e.mustCall(t, "bots.access.redeem", map[string]any{"token": token, "botId": id})
	if redeemed["kind"] != "redeemed" || redeemed["botId"] != id {
		t.Fatalf("redeem: %v", redeemed)
	}
	if again := e.mustCall(t, "bots.access.redeem", map[string]any{"token": token}); again["kind"] != "expired" {
		t.Fatalf("second redeem: %v", again)
	}
	if ok, _ := botInboundAllowed(ctx, id, "slack", "U_STRANGER"); ok {
		t.Fatal("redeem alone granted access")
	}

	// Only the owner decides: an agent/worker caller is refused and leaves the request waiting.
	e.wantErr(t, "bots.access.decide", map[string]any{"requestId": reqID, "decision": "granted", "callerInAgentSession": true}, "forbidden")
	if list := e.mustCall(t, "bots.access.list", nil)["value"].([]any); len(list) != 1 {
		t.Fatalf("request disappeared after refused decide: %v", list)
	}
	decided := e.mustCall(t, "bots.access.decide", map[string]any{"requestId": reqID, "decision": "granted"})
	if decided["ok"] != true {
		t.Fatalf("decide: %v", decided)
	}
	if ok, note := botInboundAllowed(ctx, id, "slack", "U_STRANGER"); !ok || note != "" {
		t.Fatalf("granted person gate: ok=%v note=%q", ok, note)
	}
	if len(e.mustCall(t, "bots.access.list", nil)["value"].([]any)) != 0 {
		t.Fatal("answered request still waiting")
	}
	// The grant is mirrored on the bot record members for other connectors and the UI.
	bots := e.mustCall(t, "bots.list", nil)["bots"].([]any)
	rec := bots[0].(map[string]any)
	members, _ := rec["members"].([]any)
	found := false
	for _, raw := range members {
		m, _ := raw.(map[string]any)
		if m != nil && m["id"] == "U_STRANGER" && m["source"] == "slack" {
			found = true
		}
	}
	if !found {
		t.Fatalf("grant missing from members: %v", members)
	}

	// A declined request stays refused and is removed from the queue.
	if ok, _ := botInboundAllowed(ctx, id, "linear", "U_OTHER"); ok {
		t.Fatal("unlisted linear person allowed")
	}
	reqs := e.mustCall(t, "bots.access.list", nil)["value"].([]any)
	var otherID string
	for _, raw := range reqs {
		m := raw.(map[string]any)
		if m["requester"].(map[string]any)["id"] == "U_OTHER" {
			otherID = m["requestId"].(string)
		}
	}
	if otherID == "" {
		t.Fatalf("other request missing: %v", reqs)
	}
	if out := e.mustCall(t, "bots.access.decide", map[string]any{"requestId": otherID, "decision": "declined"}); out["ok"] != true {
		t.Fatalf("decline: %v", out)
	}
	if ok, _ := botInboundAllowed(ctx, id, "linear", "U_OTHER"); ok {
		t.Fatal("declined person allowed")
	}

	// A member on the bot record grants only that connector.
	e.mustCall(t, "bots.update", map[string]any{
		"botId": id,
		"updates": map[string]any{"members": []any{
			map[string]any{"id": "U_RECORD", "name": "Record Person", "source": "discord"},
		}},
	})
	if ok, _ := botInboundAllowed(ctx, id, "discord", "U_RECORD"); !ok {
		t.Fatal("record member not allowed on its connector")
	}
	if ok, _ := botInboundAllowed(ctx, id, "github", "U_RECORD"); ok {
		t.Fatal("record member allowed on another connector")
	}
	// `withBotAccessServer` routes to a server even without the package registry.
	if ok, _ := botInboundAllowed(withBotAccessServer(ctx, e.srv), id, "slack", "U_STRANGER"); !ok {
		t.Fatal("explicit server context did not allow grant")
	}
}

func TestOutsiderCannotStartOrSteerAndOnlyOwnerDecides(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	b := e.mustCall(t, "bots.create", map[string]any{"name": "Line", "purpose": "Answers the line."})["bot"].(map[string]any)
	id := b["id"].(string)
	ctx := context.Background()

	// Simulate a connector inbound ask: the frozen gate refuses the outsider, so no work may
	// start for them, and records exactly one owner decision item.
	if ok, _ := botInboundAllowed(ctx, id, "slack", "U_GUEST"); ok {
		t.Fatal("outsider allowed to ask")
	}
	requests := e.mustCall(t, "bots.access.list", nil)["value"].([]any)
	if len(requests) != 1 {
		t.Fatalf("want one access request, got %v", requests)
	}
	reqID := requests[0].(map[string]any)["requestId"].(string)

	// Nothing a bot session holds may answer the request or create offers for the outsider.
	for _, method := range []string{"bots.access.decide", "bots.offer.answer", "bots.share.publish"} {
		_, rpcErr := e.call(t, method, map[string]any{"requestId": reqID, "decision": "granted", "botId": id, "text": "ok", "callerInAgentSession": true})
		if rpcErr == nil || rpcErr.Code != "forbidden" {
			t.Fatalf("%s from an agent: %v", method, rpcErr)
		}
	}
	// Only the owner's decision (no agent marker) grants access.
	if out := e.mustCall(t, "bots.access.decide", map[string]any{"requestId": reqID, "decision": "granted"}); out["ok"] != true {
		t.Fatalf("owner decide: %v", out)
	}
	if ok, _ := botInboundAllowed(ctx, id, "slack", "U_GUEST"); !ok {
		t.Fatal("owner grant not enforced")
	}
	// An expired or already answered request cannot be replayed.
	db, err := e.srv.botItemsDB()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE bot_access_requests SET status = 'declined' WHERE request_id = ?`, reqID); err != nil {
		t.Fatal(err)
	}
	if out := e.mustCall(t, "bots.access.decide", map[string]any{"requestId": reqID, "decision": "granted"}); out["ok"] == true {
		t.Fatalf("replayed decision: %v", out)
	}
}

func TestPhoneRPCsListProvisionAndDecideAccess(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	b := e.mustCall(t, "bots.create", map[string]any{"name": "PhoneBot", "purpose": "Runs from the phone."})["bot"].(map[string]any)
	id := b["id"].(string)
	ctx := context.Background()

	// Phone list answers the SharedBotsPhoneList shape.
	list := e.mustCall(t, "bots.shared.phoneList", nil)
	if _, ok := list["shares"].([]any); !ok {
		t.Fatalf("phoneList shares: %v", list)
	}
	if _, ok := list["requests"].([]any); !ok {
		t.Fatalf("phoneList requests: %v", list)
	}

	// An access request from a connector is accepted on the phone as the owner; the same grant
	// and request state changes as bots.access.decide.
	if ok, _ := botInboundAllowed(ctx, id, "slack", "U_PHONE_ASKER"); ok {
		t.Fatal("asker allowed before decision")
	}
	req := e.mustCall(t, "bots.access.list", nil)["value"].([]any)[0].(map[string]any)
	reqID := req["requestId"].(string)
	// A bot cannot decide through the phone method either.
	if _, rpcErr := e.call(t, "bots.shared.phoneAccept", map[string]any{"requestId": reqID, "callerInAgentSession": true}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("phoneAccept from agent: %v", rpcErr)
	}
	raw, _ := json.Marshal(map[string]any{"requestId": reqID})
	principal := &paired.Principal{DeviceID: "phone-1", Scope: "mobile"}
	out, rpcErr, handled := e.srv.dispatchBotsDomain(withRPCPrincipal(ctx, principal), localrpc.Request{Method: "bots.shared.phoneAccept", Params: raw})
	if !handled || rpcErr != nil {
		t.Fatalf("phoneAccept: handled=%v err=%v", handled, rpcErr)
	}
	if m, _ := out.(map[string]any); m["answered"] != true {
		t.Fatalf("phoneAccept answer: %v", out)
	}
	if ok, _ := botInboundAllowed(ctx, id, "slack", "U_PHONE_ASKER"); !ok {
		t.Fatal("phone accept did not update access state")
	}

	// Decline goes through the same path and leaves the person refused.
	if ok, _ := botInboundAllowed(ctx, id, "linear", "U_PHONE_DECLINE"); ok {
		t.Fatal("asker allowed before decline")
	}
	req2 := e.mustCall(t, "bots.access.list", nil)["value"].([]any)[0].(map[string]any)
	reqID2 := req2["requestId"].(string)
	if out := e.mustCall(t, "bots.shared.phoneDecline", map[string]any{"requestId": reqID2}); out["answered"] != true {
		t.Fatalf("phoneDecline: %v", out)
	}
	if ok, _ := botInboundAllowed(ctx, id, "linear", "U_PHONE_DECLINE"); ok {
		t.Fatal("phone decline granted access")
	}

	// Provisioning a share that doesn't exist is refused with the shared_bot error code.
	if _, rpcErr := e.call(t, "bots.shared.phoneProvision", map[string]any{"shareId": "share_missing", "sealKey": "k"}); rpcErr == nil || rpcErr.Code != "shared_bot_unknown" {
		t.Fatalf("phoneProvision unknown share: %v", rpcErr)
	}
}
