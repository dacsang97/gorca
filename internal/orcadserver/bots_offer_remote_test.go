package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestBotOfferPairedCLI(t *testing.T) {
	// A real bot CLI has an implicit home worktree, which is not --worktree.
	// It must stay on the caller's socket and offer the peer as a destination.
	far := newMailEnv(t)
	out := filepath.Join(t.TempDir(), "result")
	t.Setenv("E2E_OUT", out)
	r := startE2ERuntime(t, `  gorca bot create --offer --on "$(cat "$E2E_OUT.id")" --name Scout --purpose 'Watch CI' --json > "$E2E_OUT.tmp" 2>&1
  mv "$E2E_OUT.tmp" "$E2E_OUT"`)
	_, server := pairWithServer(t, &runtimeServer{root: r.root}, far.srv, false)
	if err := os.WriteFile(out+".id", []byte(server.ID), 0o600); err != nil {
		t.Fatal(err)
	}
	sid := r.homeChatTurn(t, "Scout")
	result := waitFile(t, out)
	var reply struct {
		Result struct {
			Offered bool   `json:"offered"`
			OfferID string `json:"offerId"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(result), &reply) != nil || !reply.Result.Offered {
		t.Fatalf("CLI offer: %s", result)
	}
	item, err := r.cl.AgentSessionItem(t.Context(), sid, "bot-create-offer:"+reply.Result.OfferID)
	if err != nil {
		t.Fatal(err)
	}
	card := item.Body.BotCreateOfferOf()
	if card == nil || card.Proposal.Destination == nil || card.Proposal.Destination.InstallationID != far.srv.identity.Descriptor.InstallationID || card.Proposal.Agent != "claude" || item.Body.BotCreateOfferWithAgent != nil || item.Body.Presentation != "turn-notice" {
		t.Fatalf("offer was not a remote-only card: %+v", item.Body)
	}
	if bots, err := far.srv.readBots(t.Context()); err != nil || botNameTaken(bots, "Scout", "") {
		t.Fatalf("offer created a bot without approval: %v", err)
	}
}

func offerOwnerRPC(t *testing.T, s *runtimeServer) orcarpc.BotOfferRPC {
	t.Helper()
	return func(method string, params, out any) error {
		res, err, ok := s.dispatchBotsDomain(withDesktopApp(t.Context()), localRequest(method, params))
		if !ok {
			t.Fatalf("unhandled method %s", method)
		}
		if err != nil {
			return err
		}
		if out != nil {
			return json.Unmarshal(mustJSON(res), out)
		}
		return nil
	}
}

func offerTestIdentity(t *testing.T, s *runtimeServer) string {
	t.Helper()
	identity, err := paired.LoadOrCreateHostIdentity(s.root)
	if err != nil {
		t.Fatal(err)
	}
	s.identMu.Lock()
	s.identity = identity
	s.identMu.Unlock()
	return identity.Descriptor.InstallationID
}

func TestBotOfferPairedReceiptReplayAndDeletion(t *testing.T) {
	home, far := newMailEnv(t), newMailEnv(t)
	home.srv.id, far.srv.id = "rt_source", "rt_destination"
	sourceID := offerTestIdentity(t, home.srv)
	_, peer := pairWithServer(t, home.srv, far.srv, false)
	t.Cleanup(home.srv.remoteOrchestration().closeAll)
	far.srv.runCtx = t.Context()
	args := map[string]any{"callerToolToken": "tt_alpha", "on": peer.ID, "name": "Beta", "purpose": "Watch CI"}
	if out := home.mustCall(t, "bots.createOffer", args); out["offered"] != false {
		t.Fatalf("destination name collision: %v", out)
	}
	args["name"] = "Release reviewer"
	out := home.mustCall(t, "bots.createOffer", args)
	if out["offered"] != true {
		t.Fatal(out)
	}
	rec := home.session(home.alphaHome)
	it := rec.Items[len(rec.Items)-1]
	var body orcarpc.ChatBody
	if err := json.Unmarshal(mustJSON(journalWireBody(&rec, it, false)), &body); err != nil {
		t.Fatal(err)
	}
	card := body.BotCreateOfferOf()
	if card == nil || card.Proposal.Destination == nil || card.Proposal.Destination.InstallationID != far.srv.identity.Descriptor.InstallationID {
		t.Fatalf("missing destination: %+v", body)
	}
	catalog, err := orcarpc.ReadSavedRemoteCatalog(home.srv.root)
	if err != nil {
		t.Fatal(err)
	}
	cl, err := catalog.Connect(t.Context(), peer.ID, orcarpc.ConnectOptions{DisableReconnect: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	destination := func(method string, params, out any) error { return cl.Call(t.Context(), method, params, out) }
	source := offerOwnerRPC(t, home.srv)
	create := map[string]any{"name": card.Proposal.Name, "agent": card.Proposal.Agent, "seed": map[string]string{"purpose": card.Proposal.Purpose}}
	key := orcarpc.BotOfferKey{BotID: card.BotID, OfferID: card.OfferID}
	var reserved orcarpc.BotOfferState
	if err := source("bots.offer.reserve", map[string]any{"offer": key, "destinationInstallationId": card.Proposal.Destination.InstallationID, "create": create}, &reserved); err != nil {
		t.Fatal(err)
	}
	home.wantErr(t, "bots.create", map[string]any{"name": "Local duplicate", "fromOffer": key}, "invalid_argument")
	// Two approvers submit concurrently. Neither reply has reached the source.
	submit := map[string]any{"reservation": reserved.Reservation, "create": create}
	var replies [2]orcarpc.BotOfferState
	done := make(chan error, 2)
	for i := range replies {
		go func() { done <- destination("bots.offer.create", submit, &replies[i]) }()
	}
	for range replies {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if replies[0].Result == nil || replies[1].Result == nil || *replies[0].Result != *replies[1].Result || replies[0].Result.State != "created" {
		t.Fatalf("different receipts: %+v", replies)
	}
	id, err := orcarpc.AcceptRemoteBotOffer(source, destination, sourceID, *card, create)
	if err != nil || id != replies[0].Result.BotID {
		t.Fatalf("recover lost reply: %q %v", id, err)
	}
	sid := far.homeChat(t, id)
	waitBotWork(t, far.srv)
	if len(far.sendsTo(sid)) != 1 || !strings.Contains(far.lastSend(t).text, "Watch CI") {
		t.Fatalf("wrong kickoff: %+v", far.sendsTo(sid))
	}
	far.claude(sid, claudeInit, claudeResult("Ready.", "remote-ready"))
	waitFor(t, "kickoff settlement", func() bool { return !far.session(sid).AwaitingTurnEnd })
	far.mustCall(t, "bots.delete", map[string]any{"botId": id, "deleteFolder": true})
	var deleted orcarpc.BotOfferState
	if err := destination("bots.offer.create", submit, &deleted); err != nil || deleted.Result == nil || deleted.Result.State != "deleted" || deleted.Result.BotID != id {
		t.Fatalf("recreated deleted bot: %+v %v", deleted, err)
	}
	if err := source("bots.offer.settle", deleted, nil); err != nil {
		t.Fatal(err)
	}
	var stale orcarpc.BotOfferState
	if err := source("bots.offer.settle", replies[0], &stale); err != nil || stale.Result == nil || stale.Result.State != "deleted" {
		t.Fatalf("late receipt resurrected deletion: %+v %v", stale, err)
	}
}

func TestBotOfferAbandonAndAuthorization(t *testing.T) {
	src := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	dst := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	offerTestIdentity(t, src.srv)
	destinationID := offerTestIdentity(t, dst.srv)
	bot := src.mustCall(t, "bots.create", map[string]string{"name": "Source"})["bot"].(map[string]any)
	key := orcarpc.BotOfferKey{BotID: bot["id"].(string), OfferID: "offer-1"}
	create := map[string]any{"name": "Receiver"}
	request := map[string]any{"offer": key, "destinationInstallationId": destinationID, "create": create}
	source, destination := offerOwnerRPC(t, src.srv), offerOwnerRPC(t, dst.srv)
	var state orcarpc.BotOfferState
	if err := source("bots.offer.reserve", request, &state); err != nil {
		t.Fatal(err)
	}
	r := state.Reservation
	var missing *orcarpc.BotOfferState
	if err := destination("bots.offer.lookup", r, &missing); err != nil || missing != nil {
		t.Fatalf("unknown attempt: %+v %v", missing, err)
	}
	submit := map[string]any{"reservation": r, "create": create}
	for _, method := range []string{"reserve", "reservation", "settle", "lookup", "create", "abandon", "answer"} {
		for _, principal := range []*paired.Principal{nil, {Scope: "runtime", PairingReach: "network", ClientCapabilities: []string{orcarpc.CLIAgentCallerClientCapability}}, {Scope: "runtime", SourceClass: "loopback"}} {
			if _, e := src.callAs(t, principal, "bots.offer."+method, submit); e == nil || e.Code != "forbidden" {
				t.Fatalf("%s accepted non-owner: %v", method, e)
			}
		}
	}
	if _, e := src.callAs(t, &paired.Principal{Scope: "mobile"}, "bots.offer.reserve", request); e == nil || e.Code != "forbidden" {
		t.Fatalf("phone reserved a bot: %v", e)
	}
	if err := source("bots.offer.create", submit, nil); err == nil {
		t.Fatal("wrong destination accepted")
	}
	if err := destination("bots.offer.create", map[string]any{"reservation": r, "create": map[string]string{"name": "Edited"}}, nil); err == nil {
		t.Fatal("digest mismatch accepted")
	}
	var receipt orcarpc.BotOfferState
	if err := destination("bots.offer.abandon", r, &receipt); err != nil || receipt.Result == nil || receipt.Result.State != "abandoned" {
		t.Fatalf("abandon: %+v %v", receipt, err)
	}
	if err := source("bots.offer.settle", receipt, nil); err != nil {
		t.Fatal(err)
	}
	if err := source("bots.offer.reserve", request, &state); err != nil || state.Reservation.AttemptID == r.AttemptID {
		t.Fatalf("new attempt: %+v %v", state, err)
	}
	if err := source("bots.offer.settle", receipt, nil); err == nil {
		t.Fatal("old receipt dropped a newer reservation")
	}
	var late orcarpc.BotOfferState
	if err := destination("bots.offer.create", submit, &late); err != nil || late.Result == nil || late.Result.State != "abandoned" {
		t.Fatalf("late create crossed abandonment: %+v %v", late, err)
	}
	if err := destination("bots.offer.abandon", state.Reservation, &receipt); err != nil {
		t.Fatal(err)
	}
	if err := source("bots.offer.settle", receipt, nil); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"name": "Local", "fromOffer": key}
	first := src.mustCall(t, "bots.create", params)["bot"].(map[string]any)
	if got := src.mustCall(t, "bots.create", params)["bot"].(map[string]any); got["id"] != first["id"] {
		t.Fatal("duplicate local creation after release")
	}
}

func TestBotOfferAnswerQueuesBehindOwnerTurn(t *testing.T) {
	e := newMailEnv(t)
	sid := e.alphaHome
	e.send(t, context.Background(), sid, "Check the queue")
	owner := offerOwnerRPC(t, e.srv)
	params := map[string]any{"botId": e.alpha, "sessionId": e.betaHome, "text": "Dismiss", "dismissedConnector": "github"}
	if err := owner("bots.offer.answer", params, nil); err == nil {
		t.Fatal("answered a different bot's card")
	}
	params["sessionId"] = sid
	var result struct {
		Sent bool `json:"sent"`
	}
	if err := owner("bots.offer.answer", params, &result); err != nil || !result.Sent {
		t.Fatalf("answer: %+v %v", result, err)
	}
	rec := e.session(sid)
	if len(e.sendsTo(sid)) != 1 || len(rec.QueuedMessages) != 1 || !rec.QueuedMessages[0].CardAnswer || rec.QueuedMessages[0].Owner {
		t.Fatalf("answer steered turn: %+v", rec.QueuedMessages)
	}
	e.claude(sid, claudeInit, claudeResult("Checked.", "checked"))
	waitFor(t, "card answer", func() bool { return len(e.sendsTo(sid)) == 2 })
	if !strings.Contains(e.lastSend(t).text, "The user dismissed the GitHub connection offer.") || strings.Contains(e.lastSend(t).text, botPersonLabel) {
		t.Fatal(e.lastSend(t).text)
	}
	rec = e.session(sid)
	if botLastAsk(&rec) != "" {
		t.Fatal("card answer appeared as the owner's prompt")
	}
	for _, item := range rec.Items {
		if item.Origin == "card-answer" && journalWireBody(&rec, item, false)["origin"] == "card-answer" {
			return
		}
	}
	t.Fatal("answer was presented as a typed message")
}
