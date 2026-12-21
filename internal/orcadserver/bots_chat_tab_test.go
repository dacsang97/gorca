package orcadserver

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

// A bot's chat belongs to Bots: a workspace tab close leaves it open, and a chat an older build
// detached that way comes back when the bot's chat is opened.
func TestABotChatIsNotClosedAsAWorkspaceTab(t *testing.T) {
	e := newBotChatEnv(t)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Scout"})["bot"].(map[string]any)["id"].(string)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	wt := e.session(home).WorktreeID
	for _, tab := range []string{home, "agent-session:" + home} {
		_, err := e.srv.dispatch(t.Context(), nil, localrpc.Request{
			Method: "session.tabs.close",
			Params: mustJSON(map[string]string{"worktree": "id:" + wt, "tabId": tab, "reason": "user"}),
		})
		if err == nil || err.Code != "bot_chat_not_a_tab" || e.session(home).TabClosed {
			t.Fatalf("closing %q as a tab: err=%v closed=%v", tab, err, e.session(home).TabClosed)
		}
	}

	e.m.mu.Lock()
	e.m.sessions[home].TabClosed = true
	e.m.mu.Unlock()
	if got := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"]; got != home || e.session(home).TabClosed {
		t.Fatalf("reopened home chat: %v closed=%v", got, e.session(home).TabClosed)
	}
}

func TestBotChatsListTheHomeChatFirst(t *testing.T) {
	e := newBotChatEnv(t)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Scout"})["bot"].(map[string]any)["id"].(string)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	side := e.mustCall(t, "bots.session.start", map[string]any{"botId": id, "title": "Side job"})["sessionId"].(string)
	e.m.mu.Lock()
	e.m.sessions[home].UpdatedAt, e.m.sessions[side].UpdatedAt = 1, 2
	e.m.mu.Unlock()
	chats := e.mustCall(t, "bots.chats", map[string]any{"botId": id})["chats"].([]any)
	if len(chats) != 2 || chats[0].(map[string]any)["id"] != home || chats[1].(map[string]any)["id"] != side {
		t.Fatalf("chats: %v", chats)
	}
}
