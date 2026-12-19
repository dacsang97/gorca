package shell

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestLoadChatsTabFillsDetailAndIsIdempotent(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	client := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		mu.Lock()
		calls[req.Method]++
		mu.Unlock()
		switch req.Method {
		case "bots.chatTree":
			return map[string]any{
				"chats": []any{map[string]any{
					"chatId": "sess_home", "title": "Home Chat", "origin": "home", "live": "idle",
					"lastActiveAt": 10, "unread": false, "closed": false,
					"running": []any{}, "runningTotal": 0, "finished": []any{}, "finishedTotal": 0, "failedTotal": 0,
				}},
				"workspaceChats": map[string]any{},
				"people":         []any{},
				"cancelledWaits": []any{map[string]any{"automationId": "auto_1", "at": 5}},
			}, nil
		case "bots.chats.own":
			return map[string]any{"chats": map[string]any{"b1": []any{map[string]any{"paneKey": "chat:sess_side", "title": "Side"}}}, "othersWork": map[string]any{}}, nil
		case "bots.chats.unseen":
			return map[string]any{"unseen": map[string]any{"b1": 1}}, nil
		}
		return nil, &orcarpc.RPCError{Code: "method_not_found", Message: req.Method}
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = client
	app.botsMeta.enabled.Store(true)

	b := bots.Bot{ID: "b1", Name: "Alpha"}
	d := &bots.Detail{Loaded: map[string]bool{}}
	app.loadChatsTab(b, d)
	if !d.TabLoaded(bots.TabChats) {
		t.Fatal("Chats tab not marked loaded")
	}
	if len(d.ChatTree.Chats) != 1 || d.ChatTree.Chats[0].ChatID != "sess_home" || len(d.ChatTree.CancelledWaits) != 1 {
		t.Fatalf("tree: %+v", d.ChatTree)
	}
	if len(d.ChatRows["b1"]) != 1 || d.ChatRows["b1"][0].Title != "Side" {
		t.Fatalf("rows: %+v", d.ChatRows)
	}
	if d.Unseen["b1"] != 1 {
		t.Fatalf("unseen: %+v", d.Unseen)
	}
	// A second load does nothing (Detail.Loaded guards it).
	app.loadChatsTab(b, d)
	mu.Lock()
	defer mu.Unlock()
	for _, m := range []string{"bots.chatTree", "bots.chats.own", "bots.chats.unseen"} {
		if calls[m] != 1 {
			t.Fatalf("%s called %d times, want 1", m, calls[m])
		}
	}
}

func TestEmbeddedBotChatKeepsLiveControlsWithoutRepeatingIdentity(t *testing.T) {
	sess := chatpane.NewSessionState("sess_home", "wt", "claude")
	sess.Model = "test-model"
	sess.Running = true
	var canceled string
	cb := chatpane.Callbacks{
		Palette:       theme.Dark,
		AssistantName: "Preview Bot",
		OnCancel:      func(sessionID string) { canceled = sessionID },
	}
	tester := ui.NewTester(func(c *ui.Context) { chatpane.Render(c, sess, cb) }, 900, 800)
	tester.Frame()
	got := strings.Join(tester.Texts(), "\n")
	if strings.Contains(got, "Preview Bot") || !strings.Contains(got, "test-model") || !strings.Contains(got, "Streaming") {
		t.Fatalf("embedded chat repeated its identity or lost session status:\n%s", got)
	}
	if err := tester.Click("Cancel"); err != nil {
		t.Fatalf("Click(Cancel): %v", err)
	}
	tester.Frame()
	if canceled != "sess_home" {
		t.Fatalf("cancel called for %q", canceled)
	}
}

func TestBotMentionProviderAndComposerSelectsBot(t *testing.T) {
	var mu sync.Mutex
	opened := ""
	sentSID, sentText := "", ""
	done := make(chan struct{}, 1)
	client := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "bots.roster":
			return map[string]any{"bots": []any{
				map[string]any{"id": "b1", "name": "Alpha", "paused": false},
				map[string]any{"id": "b2", "name": "Beta", "paused": true},
				map[string]any{"id": "b3", "name": "Gamma", "paused": false},
			}}, nil
		case "bots.chat.open":
			var p struct {
				BotID string `json:"botId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			opened = p.BotID
			mu.Unlock()
			return map[string]any{"sessionId": "sess_bot", "botId": p.BotID, "created": false}, nil
		case "agentSession.send":
			var p struct {
				Envelope struct {
					SessionID string `json:"sessionId"`
				} `json:"envelope"`
				Body struct {
					Blocks []struct {
						Text string `json:"text"`
					} `json:"blocks"`
				} `json:"body"`
			}
			_ = json.Unmarshal(req.Params, &p)
			text := ""
			for _, bl := range p.Body.Blocks {
				text += bl.Text
			}
			mu.Lock()
			sentSID, sentText = p.Envelope.SessionID, text
			mu.Unlock()
			select {
			case done <- struct{}{}:
			default:
			}
			return map[string]any{"ok": true}, nil
		}
		return nil, &orcarpc.RPCError{Code: "method_not_found", Message: req.Method}
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = client
	app.botsMeta.enabled.Store(true)
	app.Bots.SetBots([]bots.Bot{{ID: "b1", Name: "Alpha"}, {ID: "b2", Name: "Beta", Paused: true}, {ID: "b3", Name: "Gamma"}})

	// Roster is the mention provider's source; paused bots are not offered.
	app.loadBotMentionRoster()
	targets := app.botMentionTargets()
	if len(targets) != 2 || targets[0].ID != "b1" || targets[1].ID != "b3" {
		t.Fatalf("mention targets from roster: %+v", targets)
	}

	sess := chatpane.NewSessionState("sess_main", "wt", "claude")
	sess.Composer.Set("please @alp")
	cb := app.chatCallbacks(theme.Dark)
	tester := ui.NewTester(func(c *ui.Context) { chatpane.Render(c, sess, cb) }, 900, 800)
	tester.Frame()
	texts := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(texts, "Mention a bot") || !strings.Contains(texts, "Alpha") {
		t.Fatalf("mention picker missing matching target:\n%s", texts)
	}
	if strings.Contains(texts, "Beta") || strings.Contains(texts, "Gamma") {
		t.Fatalf("mention picker ignored the query or offered a paused bot:\n%s", texts)
	}
	// With no query yet, both unpaused bots are offered (and still not the paused one).
	sess.Composer.Set("@")
	tester.Frame()
	texts = strings.Join(tester.Texts(), "\n")
	if !strings.Contains(texts, "Alpha") || !strings.Contains(texts, "Gamma") || strings.Contains(texts, "Beta") {
		t.Fatalf("mention picker with an empty query:\n%s", texts)
	}
	sess.Composer.Set("please @alp")
	tester.Frame()
	if err := tester.Click("Alpha"); err != nil {
		t.Fatalf("Click(Alpha): %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("mention did not open/send to the bot chat (opened=%q)", opened)
	}
	mu.Lock()
	gotOpened, gotSID, gotText := opened, sentSID, sentText
	mu.Unlock()
	if gotOpened != "b1" || gotSID != "sess_bot" || strings.TrimSpace(gotText) != "please" {
		t.Fatalf("mention action: opened=%q sentSID=%q text=%q", gotOpened, gotSID, gotText)
	}
	if got := sess.Composer.String(); got != "" {
		t.Fatalf("composer not cleared after mention: %q", got)
	}

	// Bots off: no mention targets are offered.
	app.botsMeta.enabled.Store(false)
	if got := app.botMentionTargets(); len(got) != 0 {
		t.Fatalf("mention targets with bots off: %+v", got)
	}
	// Paused bot: refused with a toast before any RPC.
	app.botsMeta.enabled.Store(true)
	before := len(app.pendingToasts)
	app.mentionBot("b2", "hi")
	apps := app.pendingToasts
	if len(apps) <= before || !strings.Contains(apps[len(apps)-1], "paused") {
		t.Fatalf("paused mention not refused: %v", apps)
	}
}
