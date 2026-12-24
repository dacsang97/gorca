package shell

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

// A status event has the lists tell at once that a bot waits for the owner, then that it is done;
// a reload that read the chats before the event does not bring the old state back.
func TestBotListsFollowStatusEvents(t *testing.T) {
	app := sampleBotsApp(t)
	var live atomic.Value
	live.Store("needs-you")
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		status := "running"
		if live.Load() == "idle" {
			status = "idle"
		}
		switch req.Method {
		case "bots.chats":
			return map[string]any{"chats": []any{
				map[string]any{"id": "sess_alpha", "home": true, "status": status, "updatedAt": 2},
				// A group's member chat is not in the tree; its own row tells that it waits.
				map[string]any{"id": "sess_member", "groupId": "g", "status": status, "needsReply": live.Load() == "needs-you", "updatedAt": 1},
			}}, nil
		case "bots.chatTree":
			return map[string]any{"chats": []any{map[string]any{"chatId": "sess_alpha", "live": live.Load()}}}, nil
		case "agentSession.history":
			approval := func(id, state string) map[string]any {
				return map[string]any{"itemId": id, "body": map[string]any{"kind": "approval", "toolName": "bash", "detail": "ls " + id, "resolution": map[string]any{"state": state}}}
			}
			question := map[string]any{"itemId": "q", "body": map[string]any{"kind": "question", "question": "Which env?"}}
			return map[string]any{"ok": true, "page": map[string]any{"items": []any{approval("old", "resolved"), question, approval("now", "pending")}}}, nil
		}
		return nil, nil
	})
	queued := make(chan func(), 64)
	app.PostUI = func(fn func()) { queued <- fn }
	chat := func() bots.Chat {
		chats := app.Bots.Detail("b1").Chats
		if len(chats) == 0 {
			return bots.Chat{}
		}
		return chats[0]
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !ok() {
			select {
			case fn := <-queued:
				fn()
			case <-deadline:
				t.Fatalf("%s: %+v", what, chat())
			}
		}
	}
	event := func(worktree string) {
		raw, _ := json.Marshal(map[string]any{"type": "status", "session": map[string]any{"sessionId": "sess_alpha", "worktreeId": worktree, "status": "running"}})
		app.HandleSessionStatus(raw)
		(<-queued)()
	}

	event("wt-of-a-project")
	if len(app.botsMeta.rereads) != 0 {
		t.Fatal("another chat's event read a bot again")
	}
	event("folder:ws1")
	event("folder:ws1")
	if len(app.botsMeta.rereads) != 1 {
		t.Fatalf("reads waiting: %v", app.botsMeta.rereads)
	}
	until("waits for the owner", func() bool { return chat().NeedsReply })
	if want := (bots.ChatAsk{ItemID: "now", Approval: true, Tool: "bash", Text: "ls now"}); chat().Ask != want {
		t.Fatalf("asks %+v", chat().Ask)
	}
	if member := app.Bots.Detail("b1").Chats[1]; !member.NeedsReply || member.Ask.ItemID != "now" {
		t.Fatalf("the group's member chat: %+v", member)
	}
	old := time.Now().Add(-time.Minute)
	stale := map[string]*bots.Detail{"b1": {}}
	app.keepNewerChats(stale, old)
	if len(stale["b1"].Chats) != 2 || !stale["b1"].Chats[0].NeedsReply {
		t.Fatalf("an older reload dropped the state: %+v", stale["b1"].Chats)
	}

	live.Store("idle")
	raw, _ := json.Marshal(map[string]any{"type": "snapshot", "sessions": []any{map[string]any{"sessionId": "sess_alpha", "worktreeId": "folder:ws1", "status": "idle"}}})
	app.HandleSessionStatus(raw)
	until("done", func() bool { return chat().Status == "idle" && !chat().NeedsReply })
}
