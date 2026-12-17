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
	"bots.slack.state":          true,
	"bots.github.state":         true,
	"bots.linear.state":         true,
	"bots.access.list":          true,
	"bots.share.status":         true,
	"bots.composio.apps":        true,
	"bots.avatar.read":          true,
	"bots.offer.lookup":         true,
	"bots.offer.reservation":    true,
	"bots.composio.connections": true,
	"bots.github.users":         true,
	"bots.linear.members":       true,
	"bots.slack.members":        true,
	"bots.skillProjects.scan":   true,

	// botsMobileNotFoundReads
	"bots.share.view": true,

	// botsMobileWriteStubs
	"bots.sendRunAgain":           true,
	"bots.kickoff.retry":          true,
	"bots.items.owner.mark":       true,
	"bots.takeOver":               true,
	"bots.offer.answer":           true,
	"bots.connect.start":          true,
	"bots.access.decide":          true,
	"bots.access.redeem":          true,
	"bots.avatar.upload":          true,
	"bots.offer.reserve":          true,
	"bots.offer.create":           true,
	"bots.offer.abandon":          true,
	"bots.offer.settle":           true,
	"bots.chats.seen":             true,
	"bots.connect.cancel":         true,
	"bots.connect.redeem":         true,
	"bots.connect.wait":           true,
	"bots.composio.add":           true,
	"bots.composio.app":           true,
	"bots.composio.cancelConnect": true,
	"bots.composio.checkLimit":    true,
	"bots.composio.connect":       true,
	"bots.composio.declineKey":    true,
	"bots.composio.disconnect":    true,
	"bots.composio.eventsByHand":  true,
	"bots.composio.eventsStatus":  true,
	"bots.composio.key":           true,
	"bots.composio.remove":        true,
	"bots.composio.removeKey":     true,
	"bots.composio.setKey":        true,
	"bots.composio.setUpEvents":   true,
	"bots.composio.startSetup":    true,
	"bots.composio.status":        true,
	"bots.github.setDefaultBot":   true,
	"bots.github.unlink":          true,
	"bots.linear.setDefaultBot":   true,
	"bots.linear.unlink":          true,
	"bots.googleSetup.answer":     true,
	"bots.googleSetup.read":       true,
	"bots.googleSetup.start":      true,
	"bots.share.prepare":          true,
	"bots.share.publish":          true,
	"bots.share.review":           true,
	"bots.share.stop":             true,
	"bots.slack.adoptApp":         true,
	"bots.slack.forgetGrant":      true,
	"bots.slack.handOff":          true,
	"bots.slack.remove":           true,
	"bots.slack.saveGrant":        true,
	"bots.slack.setPostAs":        true,
	"bots.slack.setUpApp":         true,
	"bots.tools.signIn.cancel":    true,
	"bots.tools.signIn.finish":    true,
	"bots.tools.signIn.start":     true,
	"bots.tools.signIn.wait":      true,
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
