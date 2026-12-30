package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBotChatTreeOwnSearchUnseenSeen(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Scout"})["bot"].(map[string]any)
	id := bot["id"].(string)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	side := e.mustCall(t, "bots.session.start", map[string]any{"botId": id, "title": "Side job"})["sessionId"].(string)

	// An unattended side-chat turn (mail/automation/connector) marks the thread unseen; Home never is.
	body, _ := json.Marshal("nightly run")
	if _, rpcErr := e.m.submitTurn(withBotTurnUnattended(context.Background()), side, body, ""); rpcErr != nil {
		t.Fatalf("side turn: %+v", rpcErr)
	}
	e.claude(side, claudeInit, claudeResult("Nightly report ready.\n\n**NO_REPLY**", "u-side"))
	waitFor(t, "side turn outcome", func() bool { return e.session(side).Bot.Outcomes != nil && len(e.session(side).Bot.Outcomes) > 0 })
	waitFor(t, "side thread unseen", func() bool { return e.session(side).Bot.Unseen })

	// A cancelled wait recorded on the bot rides along on the tree and rows.
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"cancelledWait": map[string]any{"automationId": "auto_wait_1", "at": 1700000000000}}})

	tree := e.mustCall(t, "bots.chatTree", map[string]any{"botId": id})
	chats := tree["chats"].([]any)
	if len(chats) != 2 {
		t.Fatalf("chatTree chats = %d: %v", len(chats), chats)
	}
	first := chats[0].(map[string]any)
	if first["chatId"] != home || first["origin"] != "home" || first["live"] != "idle" {
		t.Fatalf("Home is not first: %v", first)
	}
	var sideRow map[string]any
	for _, raw := range chats {
		c := raw.(map[string]any)
		if c["chatId"] == side {
			sideRow = c
		}
		for _, k := range []string{"running", "finished"} {
			if _, ok := c[k].([]any); !ok {
				t.Fatalf("chat row lacks %s array: %v", k, c)
			}
		}
		if _, ok := c["runningTotal"]; !ok {
			t.Fatalf("chat row lacks runningTotal: %v", c)
		}
		if cw, ok := c["cancelledWaits"].([]any); ok && len(cw) == 0 {
			t.Fatalf("cancelledWaits present but empty: %v", c)
		}
	}
	if sideRow == nil || sideRow["origin"] != "side" || sideRow["closed"] != false || sideRow["unseen"] != true || sideRow["preview"] != "Nightly report ready." {
		t.Fatalf("side chat row: %v", sideRow)
	}
	if _, ok := tree["workspaceChats"].(map[string]any); !ok {
		t.Fatalf("chatTree lacks workspaceChats: %v", tree)
	}
	if _, ok := tree["people"].([]any); !ok {
		t.Fatalf("chatTree lacks people: %v", tree)
	}
	if cw, ok := tree["cancelledWaits"].([]any); !ok || len(cw) != 1 {
		t.Fatalf("chatTree cancelledWaits: %v", tree["cancelledWaits"])
	}

	// Own chats: one open side chat for the bot, with its title; Home is left out; no othersWork.
	own := e.mustCall(t, "bots.chats.own", map[string]any{"botIds": []string{id}})
	rowsByBot, _ := own["chats"].(map[string]any)
	rows, _ := rowsByBot[id].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["title"] != "Side job" || !strings.HasPrefix(rows[0].(map[string]any)["paneKey"].(string), "chat:") {
		t.Fatalf("own chats: %v", own)
	}
	if _, ok := own["othersWork"].(map[string]any); !ok {
		t.Fatalf("own lacks othersWork: %v", own)
	}

	// Unseen counts the new thread once, then seen clears it.
	unseen := e.mustCall(t, "bots.chats.unseen", nil)["unseen"].(map[string]any)
	if unseen[id] != float64(1) {
		t.Fatalf("unseen before seen: %v", unseen)
	}
	if out := e.mustCall(t, "bots.chats.seen", map[string]any{"sessionIds": []string{side, "sess_unknown"}}); out["ok"] != true {
		t.Fatalf("seen: %v", out)
	}
	if e.session(side).Bot.Unseen {
		t.Fatal("seen did not clear the thread's unseen flag")
	}
	if unseen := e.mustCall(t, "bots.chats.unseen", nil)["unseen"].(map[string]any); len(unseen) != 0 {
		t.Fatalf("unseen after seen: %v", unseen)
	}

	turn := e.send(t, withBotTurnUnattended(context.Background()), side, "another run")
	e.claude(side, claudeResult("NO_REPLY", "u-quiet"))
	if e.waitOutcome(t, side, turn) != "quiet" || e.session(side).Bot.Unseen {
		t.Fatal("a silent background wake marked the side chat as new")
	}
	if note, _ := e.srv.botRecentOtherChatsNote(id, home); strings.Contains(note, botQuietMarker) {
		t.Fatalf("a quiet result primed the next prompt: %s", note)
	}
	if found := e.mustCall(t, "bots.chats.search", map[string]any{"botId": id, "query": botQuietMarker}); len(found["chats"].([]any)) != 0 {
		t.Fatal("search matched a hidden control marker")
	}

	// Search matches titles, previews, and conversation text; unknown text matches nothing.
	found := e.mustCall(t, "bots.chats.search", map[string]any{"botId": id, "query": "side"})
	chatsFound := found["chats"].([]any)
	matches := found["matches"].([]any)
	if len(chatsFound) != 1 || chatsFound[0].(map[string]any)["chatId"] != side || len(matches) != 1 || matches[0].(map[string]any)["chatId"] != side || matches[0].(map[string]any)["workerKeys"] != nil || found["more"] != float64(0) {
		t.Fatalf("search by title: %v", found)
	}
	found = e.mustCall(t, "bots.chats.search", map[string]any{"botId": id, "query": "NIGHTLY REPORT"})
	if len(found["chats"].([]any)) != 1 {
		t.Fatalf("search by conversation text: %v", found)
	}
	found = e.mustCall(t, "bots.chats.search", map[string]any{"botId": id, "query": "nothing matches this"})
	if len(found["chats"].([]any)) != 0 || len(found["matches"].([]any)) != 0 || found["more"] != float64(0) {
		t.Fatalf("search miss: %v", found)
	}
	e.wantErr(t, "bots.chats.search", map[string]any{"botId": id, "query": "   "}, "invalid_argument")
	e.wantErr(t, "bots.chats.search", map[string]any{"botId": id, "query": "x", "limit": 200}, "invalid_argument")
}
