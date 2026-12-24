package shell

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
)

// A group's post uploads its images first and names them; a failed upload posts nothing and gives
// the message back. Both go to the machine the group is on, which need not be the open one.
func TestGroupPostUploadsItsImages(t *testing.T) {
	t.Run("open machine", func(t *testing.T) { testGroupPostUploadsItsImages(t, "") })
	t.Run("another machine", func(t *testing.T) { testGroupPostUploadsItsImages(t, "m2") })
}

func testGroupPostUploadsItsImages(t *testing.T, machineID string) {
	app := sampleBotsApp(t)
	var mu sync.Mutex
	var calls []string
	var post struct {
		Text   string
		Images []string
	}
	refuse := true
	owner := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "agentSessionAttachment.uploadStart":
			calls = append(calls, req.Method)
			if refuse {
				return nil, &orcarpc.RPCError{Code: "runtime_error", Message: "disk full"}
			}
			if !strings.Contains(string(req.Params), `"sess_member"`) {
				t.Errorf("uploaded to %s", req.Params)
			}
			return map[string]any{"uploadId": "u1"}, nil
		case "agentSessionAttachment.uploadCommit":
			return map[string]any{"path": "/store/u1/shot.png"}, nil
		case "bots.groups.send":
			calls = append(calls, req.Method)
			_ = json.Unmarshal(req.Params, &post)
		}
		return nil, nil
	})
	if machineID == "" {
		app.client = owner
	} else {
		app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			if strings.HasPrefix(req.Method, "agentSessionAttachment.") || req.Method == "bots.groups.send" {
				t.Errorf("%s went to the open machine", req.Method)
			}
			return nil, nil
		})
		app.botClients = map[string]*orcarpc.Client{machineID: owner}
	}
	queued := make(chan func(), 64)
	app.PostUI = func(fn func()) { queued <- fn }
	g := bots.Group{ID: "g1", Name: "Platform", MachineID: machineID, Members: []bots.GroupMember{{BotID: "b1", SessionID: "sess_member"}}}
	app.Bots.Groups = []bots.Group{g}
	app.Bots.EnterRoom("g1", "")
	app.Bots.Room = bots.Room{Group: g}
	tt := newAppTester(app, app.View, 1500, 900)
	tt.changed()
	sess := app.botsMeta.rooms["group:g1/"]
	sess.AttachPicked([]chatpane.PendingAttachment{{Name: "shot.png", Data: []byte("png")}})
	tt.changed()

	send := func(done func() bool) {
		t.Helper()
		if err := tt.Click("Send"); err != nil {
			t.Fatal(err, tt.Texts())
		}
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			for len(queued) > 0 {
				(<-queued)()
			}
			tt.changed()
			mu.Lock()
			ok := done()
			mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("calls %q, texts %q", calls, tt.Texts())
			}
		}
	}
	send(func() bool { return tt.HasText("Message not sent: disk full") })
	if _, ok := tt.Find("Remove shot.png"); !ok || slices.Contains(calls, "bots.groups.send") {
		t.Fatalf("after a failed upload: calls %q, texts %q", calls, tt.Texts())
	}
	mu.Lock()
	refuse = false
	mu.Unlock()
	send(func() bool { return slices.Contains(calls, "bots.groups.send") })
	mu.Lock()
	defer mu.Unlock()
	if post.Text != "" || !slices.Equal(post.Images, []string{"/store/u1/shot.png"}) {
		t.Fatalf("posted %+v", post)
	}
}

// The thumbnails of a bot's chat and of a group are read from the machine the bot or group is on.
func TestThumbnailsAreReadFromTheChatsMachine(t *testing.T) {
	const file = "/store/u1/shot.png"
	for _, group := range []bool{false, true} {
		name := "bot"
		if group {
			name = "group"
		}
		t.Run(name, func(t *testing.T) {
			app := sampleBotsApp(t)
			read := make(chan string, 8)
			app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
				if strings.HasPrefix(req.Method, "agentSessionAttachment.") {
					t.Errorf("%s went to the open machine", req.Method)
				}
				return nil, nil
			})
			app.botClients = map[string]*orcarpc.Client{"m2": newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
				if req.Method == "agentSessionAttachment.read" {
					read <- string(req.Params)
				}
				return nil, nil
			})}
			queued := make(chan func(), 64)
			app.PostUI = func(fn func()) { queued <- fn }
			if group {
				g := bots.Group{ID: "g1", Name: "Platform", MachineID: "m2", Members: []bots.GroupMember{{BotID: "b1", SessionID: "sess_alpha"}}}
				post := bots.Message{ID: "p1", Images: []struct{ Path string }{{file}}}
				post.Author.Kind = "owner"
				app.Bots.Groups = []bots.Group{g}
				app.Bots.EnterRoom(g.ID, "")
				app.Bots.Room = bots.Room{Group: g, Messages: []bots.Message{post}}
			} else {
				all := slices.Clone(app.Bots.Bots)
				all[0].MachineID = "m2"
				app.Bots.SetBots(all)
				app.Bots.SelectedID = "b1"
				sess := chatpane.NewSessionState("sess_alpha", "ws1", "claude")
				app.Chats["sess_alpha"] = sess
				frames := make(chan json.RawMessage, 1)
				frames <- json.RawMessage(`{"type":"snapshot","sessionId":"sess_alpha","fence":3,"page":{"sessionId":"sess_alpha","epoch":"e1","hasOlder":false,"working":false,"queuedMessages":[],
					"items":[{"itemId":"u1","revision":1,"sequence":1,"observedAt":1001,"body":{"kind":"message","role":"user","blocks":[{"type":"image-ref","path":"` + file + `"}]}}]}}`)
				applied := make(chan struct{}, 8)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				go sess.Follow(ctx, chatpane.Stream{
					Subscribe: func(context.Context) (<-chan json.RawMessage, func(context.Context), error) { return frames, nil, nil },
					Changed:   func() { applied <- struct{}{} },
				})
				select {
				case <-applied:
				case <-time.After(5 * time.Second):
					t.Fatal("the chat was not read")
				}
			}
			tt := newAppTester(app, app.View, 1500, 900)
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				for len(queued) > 0 {
					(<-queued)()
				}
				tt.changed()
				select {
				case params := <-read:
					if !strings.Contains(params, file) {
						t.Fatalf("read %s", params)
					}
					return
				default:
				}
				if time.Now().After(deadline) {
					t.Fatalf("no thumbnail was read: %q", tt.Texts())
				}
			}
		})
	}
}

// A picture over the host's preview limit is read in chunks, of one version of the file.
func TestReadChatPictureFallsBackToChunks(t *testing.T) {
	want := strings.Repeat("picture ", 100_000)
	app := sampleBotsApp(t)
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		var p struct {
			Path             string
			Offset, Length   int
			ExpectedSnapshot string
		}
		_ = json.Unmarshal(req.Params, &p)
		switch {
		case p.Path == "/store/gone.png":
			return nil, &orcarpc.RPCError{Code: "runtime_error", Message: "Not an attachment image"}
		case req.Method == "agentSessionAttachment.read":
			return nil, &orcarpc.RPCError{Code: "runtime_error", Message: "file_too_large"}
		case p.Offset > 0 && p.ExpectedSnapshot != "v1":
			return nil, &orcarpc.RPCError{Code: "runtime_error", Message: "no snapshot"}
		}
		end := min(p.Offset+p.Length, len(want))
		return map[string]any{"snapshot": "v1", "contentBase64": base64.StdEncoding.EncodeToString([]byte(want[p.Offset:end])), "eof": end == len(want)}, nil
	})
	got, err := app.readChatPicture("", "/store/big.png")
	if err != nil || string(got) != want {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	if _, err := app.readChatPicture("", "/store/gone.png"); err == nil {
		t.Fatal("a missing picture was read")
	}
}
