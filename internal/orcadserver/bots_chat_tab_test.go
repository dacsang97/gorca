package orcadserver

import (
	"encoding/json"
	"strings"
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

func TestBotChatsReattachAfterHomeRestoreAndOpen(t *testing.T) {
	ctx := t.Context()
	e := newBotChatEnv(t)
	created := e.mustCall(t, "bots.create", map[string]any{"name": "Samwise"})["bot"].(map[string]any)
	id := created["id"].(string)
	oldFW := created["folderWorkspaceId"].(string)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	side := e.mustCall(t, "bots.session.start", map[string]any{"botId": id, "title": "Side"})["sessionId"].(string)
	retired := e.mustCall(t, "bots.session.start", map[string]any{"botId": id, "title": "Old"})["sessionId"].(string)
	e.m.mu.Lock()
	e.m.sessions[retired].Bot.Retired = true
	e.m.sessions[retired].TabClosed = true
	e.m.sessions[retired].WorkspaceRemoved = true
	e.m.mu.Unlock()

	if _, rpcErr, _ := e.srv.catalog.removeFolderWorkspaceByID(ctx, oldFW); rpcErr != nil {
		t.Fatalf("removeFolderWorkspaceByID: %+v", rpcErr)
	}
	if !e.session(home).WorkspaceRemoved || !e.session(home).TabClosed {
		t.Fatalf("expected removed home chat to be marked detached: %+v", e.session(home))
	}
	restored := e.mustCall(t, "bots.home.restore", map[string]any{"botId": id})["bot"].(map[string]any)
	newWT := "folder:" + restored["folderWorkspaceId"].(string)
	if newWT == "folder:"+oldFW {
		t.Fatal("expected restore to assign a new folderWorkspaceId")
	}

	assertListed := func(stage string) {
		t.Helper()
		for _, sid := range []string{home, side} {
			rec := e.session(sid)
			if rec.WorktreeID != newWT || rec.TabClosed || rec.WorkspaceRemoved {
				t.Fatalf("%s: session %s = (wt=%q closed=%v removed=%v), want (wt=%q closed=false removed=false)",
					stage, sid, rec.WorktreeID, rec.TabClosed, rec.WorkspaceRemoved, newWT)
			}
		}
		if rec := e.session(retired); !rec.Bot.Retired || !rec.TabClosed || !rec.WorkspaceRemoved {
			t.Fatalf("%s: retired chat was reattached: %+v", stage, rec)
		}
		out, rpcErr := e.srv.dispatch(ctx, nil, localrpc.Request{
			Method: "session.tabs.list",
			Params: mustJSON(map[string]string{"worktree": newWT}),
		})
		if rpcErr != nil {
			t.Fatalf("%s: session.tabs.list: %+v", stage, rpcErr)
		}
		raw, _ := json.Marshal(out)
		var res struct {
			Tabs []struct {
				SessionID string `json:"sessionId"`
			} `json:"tabs"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, tab := range res.Tabs {
			got[tab.SessionID] = true
		}
		if !got[home] || !got[side] || got[retired] {
			t.Fatalf("%s: session.tabs.list = %v, want {%s, %s} without %s", stage, got, home, side, retired)
		}
	}
	assertListed("after restore")

	// Simulate an already-orphaned profile restored by an older build, then healed by bots.chat.open.
	e.m.mu.Lock()
	for _, sid := range []string{home, side} {
		e.m.sessions[sid].WorktreeID = "folder:" + oldFW
		e.m.sessions[sid].TabClosed = true
		e.m.sessions[sid].WorkspaceRemoved = true
	}
	e.m.mu.Unlock()
	if got := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"]; got != home {
		t.Fatalf("bots.chat.open = %v, want %s", got, home)
	}
	assertListed("after bots.chat.open")
}

func TestDirectRemovalOfBotAndGroupHomeWorkspaceIsRefused(t *testing.T) {
	ctx := t.Context()
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Samwise"})["bot"].(map[string]any)
	botFW := strings.TrimPrefix(bot["folderWorkspaceId"].(string), "folder:")
	for _, req := range []localrpc.Request{
		{Method: "worktree.rm", Params: mustJSON(map[string]string{"worktree": "id:folder:" + botFW})},
		{Method: "folderWorkspace.delete", Params: mustJSON(map[string]string{"id": botFW})},
		{Method: "folderWorkspace.remove", Params: mustJSON(map[string]string{"id": "folder:" + botFW})},
	} {
		if _, rpcErr := e.srv.dispatch(ctx, nil, req); rpcErr == nil || rpcErr.Code != "invalid_argument" {
			t.Fatalf("%s on bot home: got %+v, want invalid_argument", req.Method, rpcErr)
		}
	}
	group := e.mustCall(t, "bots.groups.create", map[string]any{"name": "Crew", "botIds": []string{bot["id"].(string)}})["group"].(map[string]any)
	groupFW := strings.TrimPrefix(group["folderWorkspaceId"].(string), "folder:")
	if _, rpcErr := e.srv.dispatch(ctx, nil, localrpc.Request{
		Method: "folderWorkspace.delete",
		Params: mustJSON(map[string]string{"id": groupFW}),
	}); rpcErr == nil || rpcErr.Code != "invalid_argument" {
		t.Fatalf("folderWorkspace.delete on group home: got %+v, want invalid_argument", rpcErr)
	}
}

// A bot's side chat can be deleted for good; its live Home Chat cannot.
func TestDeletingABotChatSparesItsHome(t *testing.T) {
	e := newBotChatEnv(t)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Scout"})["bot"].(map[string]any)["id"].(string)
	home := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	side := e.mustCall(t, "bots.session.start", map[string]any{"botId": id})["sessionId"].(string)
	del := func(session string) string {
		_, err := e.srv.dispatch(t.Context(), nil, localrpc.Request{Method: "agentSession.delete", Params: mustJSON(map[string]string{"sessionId": session})})
		if err == nil {
			return ""
		}
		return err.Code
	}
	if code := del(home); code != "chat_delete_home" || !e.session(home).Bot.Home {
		t.Fatalf("deleting the Home Chat: code %q", code)
	}
	if code := del(side); code != "" {
		t.Fatalf("deleting a side chat was refused: %s", code)
	}
	chats, _ := json.Marshal(e.mustCall(t, "bots.chats", map[string]any{"botId": id, "all": true})["chats"])
	if strings.Contains(string(chats), side) || !strings.Contains(string(chats), home) {
		t.Fatalf("chats after the delete: %s", chats)
	}
}

// A chat at rest reports how its newest turn ended, so a finished or failed turn reaches Activity.
func TestLastTurnOutcomeIsTheNewestReceipt(t *testing.T) {
	rec := &persistedAgentSession{}
	if state, _ := lastTurnOutcome(rec); state != "" {
		t.Fatalf("a chat that ran no turn reports %q", state)
	}
	rec.TurnReceipts = map[string]agentTurnCompletionReceipt{
		"a": {Status: "failed", FinishedAt: 10},
		"b": {Status: "completed", FinishedAt: 30},
	}
	if state, at := lastTurnOutcome(rec); state != "done" || at != 30 {
		t.Fatalf("outcome %q at %d", state, at)
	}
	rec.TurnReceipts["c"] = agentTurnCompletionReceipt{Status: "failed", FinishedAt: 40}
	if state, at := lastTurnOutcome(rec); state != "failed" || at != 40 {
		t.Fatalf("outcome %q at %d", state, at)
	}
	rec.TurnReceipts["d"] = agentTurnCompletionReceipt{Status: "cancelled", FinishedAt: 50}
	if state, _ := lastTurnOutcome(rec); state != "" {
		t.Fatalf("a cancelled turn reports %q", state)
	}
}
