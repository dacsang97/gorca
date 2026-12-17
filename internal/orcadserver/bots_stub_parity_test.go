package orcadserver

import "testing"

// pendingBotsStubs is the complete list of bots.* methods the bots RPC layer still stubs:
// the union of botsMobileReadStubs, botsMobileWriteStubs and botsMobileNotFoundReads.
//
// Phase 1 owns this constant. Later phases implementing a stub delete its name from here and
// from the matching stub map in bots_rpc.go; TestPendingBotsStubsMatchTheStubMaps fails loudly
// in either direction so the remaining stub surface stays visible.
var pendingBotsStubs = map[string]bool{
	// botsMobileReadStubs
	"bots.chatTree":             true,
	"bots.chats.own":            true,
	"bots.chats.search":         true,
	"bots.chats.unseen":         true,
	"bots.access.list":          true,
	"bots.share.status":         true,
	"bots.offer.lookup":         true,
	"bots.offer.reservation":    true,
	"bots.composio.connections": true,

	"bots.skillProjects.scan": true,

	// botsMobileNotFoundReads
	"bots.share.view": true,

	// botsMobileWriteStubs
	"bots.sendRunAgain":     true,
	"bots.kickoff.retry":    true,
	"bots.items.owner.mark": true,
	"bots.takeOver":         true,
	"bots.offer.answer":     true,
	"bots.access.decide":    true,
	"bots.access.redeem":    true,
	"bots.offer.reserve":    true,
	"bots.offer.create":     true,
	"bots.offer.abandon":    true,
	"bots.offer.settle":     true,
	"bots.chats.seen":       true,
	"bots.share.prepare":    true,
	"bots.share.publish":    true,
	"bots.share.review":     true,
	"bots.share.stop":       true,
}

func TestPendingBotsStubsMatchTheStubMaps(t *testing.T) {
	actual := map[string]bool{}
	for m := range botsMobileReadStubs {
		actual[m] = true
	}
	for m := range botsMobileWriteStubs {
		actual[m] = true
	}
	for m := range botsMobileNotFoundReads {
		actual[m] = true
	}
	for m := range actual {
		if !pendingBotsStubs[m] {
			t.Errorf("%s is a stub in bots_rpc.go but missing from pendingBotsStubs; add it or remove the stub", m)
		}
	}
	for m := range pendingBotsStubs {
		if !actual[m] {
			t.Errorf("%s is in pendingBotsStubs but is no longer a stub in bots_rpc.go; delete it from pendingBotsStubs", m)
		}
	}
}
