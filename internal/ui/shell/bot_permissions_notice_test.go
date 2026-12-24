package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
)

// A bot's chat and a group's chat say next to the shield when a changed mode waits for the next
// turn, as their chat's stream tells of the running one.
func TestPermissionNoticeFollowsTheRunningTurn(t *testing.T) {
	for _, group := range []bool{false, true} {
		t.Run(fmt.Sprintf("group=%v", group), func(t *testing.T) {
			app := sampleBotsApp(t)
			// An online app: an offline chat shows no running turn.
			app.client = newTestLocalClient(t, func(context.Context, localrpc.Request) (any, *orcarpc.RPCError) { return nil, nil })
			queued := make(chan func(), 64)
			app.PostUI = func(fn func()) { queued <- fn }
			name := "bot"
			if group {
				name = "group"
				g := bots.Group{ID: "g1", Name: "Platform", Members: []bots.GroupMember{{BotID: "b1", SessionID: "sess_alpha"}}}
				app.Bots.Groups = []bots.Group{g}
				app.Bots.EnterRoom(g.ID, "")
				app.Bots.Room = bots.Room{Group: g}
			} else {
				app.Bots.SelectedID = "b1"
			}
			tt := newAppTester(app, app.View, 1500, 900)
			tt.changed()
			sess := app.chatSession("sess_alpha")
			if sess == nil {
				app.Chats["sess_alpha"] = chatpane.NewSessionState("sess_alpha", "ws1", "claude")
				sess = app.chatSession("sess_alpha")
				tt.changed()
			}
			frames := make(chan json.RawMessage)
			applied := make(chan struct{}, 8)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go sess.Follow(ctx, chatpane.Stream{
				Subscribe: func(context.Context) (<-chan json.RawMessage, func(context.Context), error) {
					return frames, nil, nil
				},
				Changed: func() { applied <- struct{}{} },
			})
			feed := func(frame string) {
				t.Helper()
				select {
				case frames <- json.RawMessage(frame):
				case <-time.After(5 * time.Second):
					t.Fatal("the frame was not read")
				}
				<-applied
				sess.Rev.Touch()
				tt.changed()
			}
			const notice = "Ask for approval applies to your next message"
			feed(`{"type":"snapshot","page":{"epoch":"e","items":[],"working":true,"turnPermissionMode":"full-access"}}`)
			if !tt.HasText(notice) {
				t.Fatalf("no notice: %q", tt.Texts())
			}
			snapshot(t, tt, "permission-next-message-"+name)
			feed(`{"type":"batch","working":true,"turnPermissionMode":"default","batch":{"cursor":{"epoch":"e","sequence":1},"items":[]}}`)
			if tt.HasText(notice) {
				t.Fatalf("the notice outlives the change: %q", tt.Texts())
			}
			feed(`{"type":"batch","working":true,"turnPermissionMode":"full-access","batch":{"cursor":{"epoch":"e","sequence":2},"items":[]}}`)
			feed(`{"type":"batch","working":false,"batch":{"cursor":{"epoch":"e","sequence":3},"items":[]}}`)
			if tt.HasText(notice) {
				t.Fatalf("the notice outlives the turn: %q", tt.Texts())
			}
		})
	}
}
