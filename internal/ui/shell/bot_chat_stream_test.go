package shell

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func botChatStreamClient(t *testing.T, text string) *orcarpc.Client {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(paired.NewStreaming(key, func(token string) bool { return token == "test-device" }, func(ctx context.Context, conn *paired.Connection, msg paired.Message) error {
		var req orcarpc.Request
		if err := json.Unmarshal(msg.Payload, &req); err != nil {
			return err
		}
		res := orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{}`)}
		switch req.Method {
		case "agentSession.agents":
			res.Result = json.RawMessage(`{"agents":[{"id":"claude","available":true}]}`)
		case "agentSession.subscribeAvailability":
			res.Streaming = true
			res.Result = json.RawMessage(`{"type":"availability","agents":[]}`)
		case "agentSession.subscribe":
			res.Streaming = true
			res.Result, _ = json.Marshal(map[string]any{
				"type": "snapshot", "fence": 3,
				"page": map[string]any{"epoch": "chat", "working": false, "hasOlder": false, "items": []any{
					map[string]any{"itemId": "reply", "revision": 0, "sequence": 1, "body": map[string]any{
						"kind": "message", "role": "assistant", "completedAt": 1,
						"blocks": []any{map[string]any{"type": "text", "text": text}},
					}},
				}},
			})
		}
		raw, err := json.Marshal(res)
		if err != nil {
			return err
		}
		return conn.SendText(ctx, raw)
	}))
	t.Cleanup(server.Close)
	ws := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: "ws" + strings.TrimPrefix(server.URL, "http"), DeviceToken: "test-device",
		PinnedDesktopPub: key.PublicKey().Bytes(), DisableReconnect: true,
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := ws.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	cl := &orcarpc.Client{WS: ws}
	t.Cleanup(func() { _ = cl.Close() })
	return cl
}

func TestRemoteBotChatShowsItsConversation(t *testing.T) {
	for _, pooled := range []bool{true, false} {
		t.Run(map[bool]string{true: "cached", false: "dialed"}[pooled], func(t *testing.T) {
			app := NewApp(state.NewStore(nil), nil, "")
			cl := botChatStreamClient(t, "Remote bot conversation")
			b := bots.Bot{ID: "remote-bot", MachineID: "remote", WorkspaceID: "folder:home", ChatSessionID: "remote-session", Agent: "claude", Name: "Remote bot"}
			app.Bots.SetBots([]bots.Bot{b})
			if pooled {
				app.botClients[b.MachineID] = cl
			} else {
				app.ConnectMachine = func(context.Context, string) (*orcarpc.Client, error) { return cl, nil }
			}
			queued := make(chan func(), 64)
			app.PostUI = func(fn func()) { queued <- fn }
			t.Cleanup(func() {
				app.mu.Lock()
				for _, cancel := range app.chatCancels {
					cancel()
				}
				app.mu.Unlock()
			})
			tester := newAppTester(app, func() {
				ui.Current().SetTheme(theme.Dark.UITheme())
				app.renderBotChat(b, theme.Dark)
			}, 900, 600)
			defer tester.Close()
			deadline := time.After(3 * time.Second)
			for !tester.HasText("Remote bot conversation") {
				select {
				case fn := <-queued:
					fn()
					tester.Frame()
				case <-deadline:
					t.Fatalf("remote bot never showed its conversation: %v", tester.Texts())
				}
			}
			if tester.HasText("Loading conversation…") || app.chatSession(b.ChatSessionID).CurrentFence() != 3 {
				t.Fatal("remote chat did not apply its host snapshot")
			}
		})
	}
}

// Switching the workspace machine discards its SessionStates. A bot on another
// machine must subscribe into the new state, rather than keep feeding the old one.
func TestRemoteBotChatSurvivesMachineAndClientChanges(t *testing.T) {
	for _, change := range []string{"drop", "promote", "other-machine"} {
		t.Run(change, func(t *testing.T) {
			app := NewApp(state.NewStore(nil), nil, "")
			app.botsMeta.lastPoll.Store(time.Now().UnixMilli())
			old := botChatStreamClient(t, "Before switching")
			next := botChatStreamClient(t, "After switching")
			b := bots.Bot{ID: "remote-bot", MachineID: "remote", WorkspaceID: "folder:home", ChatSessionID: "remote-session", Agent: "claude", Name: "Remote bot"}
			app.Bots.SetBots([]bots.Bot{b})
			app.botClients[b.MachineID] = old
			app.ConnectMachine = func(context.Context, string) (*orcarpc.Client, error) { return next, nil }
			queued := make(chan func(), 128)
			app.PostUI = func(fn func()) { queued <- fn }
			t.Cleanup(func() {
				app.mu.Lock()
				app.stopChatStreamsLocked(nil)
				app.mu.Unlock()
			})
			tester := newAppTester(app, func() {
				ui.Current().SetTheme(theme.Dark.UITheme())
				app.renderBotChat(b, theme.Dark)
			}, 900, 600)
			defer tester.Close()
			shows := func(text string) {
				t.Helper()
				deadline := time.After(3 * time.Second)
				for !tester.HasText(text) {
					select {
					case fn := <-queued:
						fn()
						tester.Frame()
					case <-deadline:
						t.Fatalf("bot did not show %q: %v", text, tester.Texts())
					}
				}
			}
			shows("Before switching")
			switch change {
			case "drop":
				app.dropBotClient(b.MachineID, old)
			case "promote":
				app.SetMachineClient(next, MachineActivation{MachineID: b.MachineID}, nil)
			case "other-machine":
				app.SetMachineClient(next, MachineActivation{MachineID: "another-machine"}, nil)
				// The original bot connection remains cached, but its old state is gone.
			}
			tester.changed()
			if change == "other-machine" {
				shows("Before switching")
				if app.chatSession(b.ChatSessionID).CurrentFence() != 3 {
					t.Fatal("the new chat state never received a snapshot")
				}
			} else {
				shows("After switching")
			}
		})
	}
}
