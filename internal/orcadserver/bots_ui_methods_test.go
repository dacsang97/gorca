package orcadserver

import (
	"context"
	"fmt"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

// Every bots.* method the desktop UI calls has a real handler: none is unrouted, none answers
// not_supported_yet or method_not_found, which would mean a button that can never work.
func TestEveryBotsMethodTheDesktopCallsHasARealHandler(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	methods := []string{
		"bots.list", "bots.create", "bots.update", "bots.delete", "bots.chats", "bots.chat.open", "bots.chats.search",
		"bots.chats.seen", "bots.chats.unseen", "bots.chatTree", "bots.connectors", "bots.activity", "bots.avatar.read",
		"bots.avatar.upload", "bots.groups.create", "bots.groups.list", "bots.groups.newThread", "bots.groups.read",
		"bots.groups.send", "bots.groups.stop", "bots.groups.update", "bots.home.restore", "bots.import.orca",
		"bots.import.sources", "bots.items.owner.comment", "bots.items.owner.commentWithAttachments", "bots.items.owner.list", "bots.items.owner.show",
		"bots.items.owner.status", "bots.kickoff.retry", "bots.lookAround.lookNow", "bots.lookAround.set",
		"bots.items.owner.mark", "bots.takeOver", "bots.sendRunAgain", "bots.offer.answer",
		"bots.offer.reserve", "bots.offer.create", "bots.offer.settle", "bots.offer.lookup", "bots.offer.reservation", "bots.offer.abandon",
		"bots.memory.edit", "bots.memory.forget", "bots.memory.history", "bots.memory.undo", "bots.session.start",
		"bots.skillProjects.scan", "bots.suggestions.start", "bots.suggestions.dismiss", "bots.tidyUp.now",
		"bots.tools.add", "bots.tools.connect", "bots.tools.details", "bots.tools.finishSignIn", "bots.tools.list",
		"bots.tools.remove", "bots.tools.setHostMcpServers", "bots.tools.update", "bots.work.list",
		"bots.discord.connectToken", "bots.discord.state", "bots.discord.guilds", "bots.discord.install",
		"bots.export.start", "bots.export.read", "bots.import.bundle", "bots.discord.join", "bots.discord.disconnect", "bots.discord.people", "bots.discord.unlink",
	}
	for _, m := range methods {
		_, rerr, handled := e.srv.dispatchBotsDomain(context.Background(), localrpc.Request{ID: "1", Method: m, Params: []byte(fmt.Sprintf(`{"botId":%q}`, e.alpha))})
		switch {
		case !handled:
			t.Errorf("%s is not routed", m)
		case rerr != nil && (rerr.Code == "not_supported_yet" || rerr.Code == "method_not_found"):
			t.Errorf("%s is a stub: %s", m, rerr.Code)
		}
	}
}
