package chatpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestPairedBotOfferIgnoresLocalNamesAndHidesCardAnswers(t *testing.T) {
	const host = "a3726ef1-0613-47a4-831c-ce0764261a9e"
	payload := raw(t, obj{"botId": "proposer", "offerId": "proposal", "proposal": obj{"name": "Scout", "agent": "codex", "purpose": "Read CI", "destination": obj{"version": 1, "label": "Studio", "installationId": host}}})
	offer := row("offer", 1, obj{"kind": "status", "text": "Older clients see a notice", "presentation": "turn-notice", "providerFrame": obj{"provider": "orca", "kind": orcarpc.BotOfferDestinationFrame, "payload": obj{"head": string(payload), "truncated": false, "byteLength": len(payload)}}})
	answer := userMsg("Answered privately")
	answer["origin"] = "card-answer"
	queued := userMsg("Another private answer")
	queued["origin"] = "card-answer"
	s := newChat(t, snapshot(t, true, []obj{{"messageId": "waiting", "position": 1, "body": queued}}, offer, row("answer", 2, answer)))
	var received string
	cb := &Callbacks{Palette: theme.Dark, ResolveSender: func(string) SenderInfo { return SenderInfo{Name: "Scout", BotID: "local"} }, OnAcceptBotOffer: func(card orcarpc.ChatBotCreateOffer, done func()) {
		if d := card.Proposal.Destination; d != nil {
			received = d.InstallationID
		}
		done()
	}}
	view := pane(t, s, cb, 900, 640)
	settled(view)
	if !view.HasText("On Studio") || !view.HasText("Create bot") || view.HasText("Answered privately") || view.HasText("Another private answer") {
		t.Fatalf("remote card or answer visibility: %v", view.Texts())
	}
	if err := view.Click("Create bot"); err != nil {
		t.Fatal(err)
	}
	view.Frame()
	checkReactive(t, view)
	if received != host || !view.HasText("Created") {
		t.Fatalf("approval targeted %q, visible: %v", received, view.Texts())
	}
}
