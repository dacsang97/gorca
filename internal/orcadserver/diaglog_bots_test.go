package orcadserver

import "testing"

func TestBotChatCreationIsAlwaysLoggedAndReadsAreNot(t *testing.T) {
	for _, m := range []string{"bots.session.start", "bots.chat.open", "bots.chat.reset", "agentSession.create"} {
		if !shouldLogMethodSuccess(m) {
			t.Errorf("%s creates a session and must be logged with its caller", m)
		}
	}
	for _, m := range []string{"bots.list", "bots.chatTree", "bots.items.owner.list"} {
		if shouldLogMethodSuccess(m) {
			t.Errorf("%s is a read polled by the UI and must not flood the log", m)
		}
	}
}
