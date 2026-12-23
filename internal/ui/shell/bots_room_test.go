package shell

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

func TestRoomPostsKeepsReplyAndAnswerOnceAndSaysHowAWordlessTurnEnded(t *testing.T) {
	msg := bots.Message{ID: "m", Text: "status?", CreatedAt: 1000, Turns: []bots.Turn{
		{BotName: "A", Reply: "Sent it.", Answer: "Green.", State: "done", DurationMs: 500},
		{BotName: "B", Reply: "Same words.", Answer: "Same words.", State: "done"},
		{BotName: "C", Outcome: "superseded", State: "done"},
	}}
	posts := roomPosts([]bots.Message{msg})
	if len(posts) != 4 || posts[0].Caption || posts[0].Text != "status?" {
		t.Fatalf("%+v", posts)
	}
	if !slices.Equal(posts[1].Parts, []string{"Sent it.", "Green."}) || !slices.Equal(posts[2].Parts, []string{"Same words."}) {
		t.Errorf("parts %q %q", posts[1].Parts, posts[2].Parts)
	}
	if posts[3].Note != "Stopped before replying" || posts[1].ID == posts[2].ID {
		t.Errorf("%+v", posts)
	}
}

// A hand-off says who asked whom before the asked turn, and a cap says the room paused.
func TestRoomPostsCaptionHandOffs(t *testing.T) {
	posts := roomPosts([]bots.Message{{ID: "m", Text: "go", PausedAfter: 1, Turns: []bots.Turn{
		{BotID: "a", BotName: "Ada", Reply: "@Zed look", State: "done"},
		{BotID: "z", BotName: "Zed", HandedBy: "a", Reply: "Looked.", State: "done"},
	}}})
	var captions []string
	for _, p := range posts {
		if p.Caption {
			captions = append(captions, p.Text)
		}
	}
	if !slices.Equal(captions, []string{"Ada asked Zed", "Paused after 1 hand-offs. Reply to continue."}) || !posts[2].Caption || posts[3].BotID != "z" {
		t.Fatalf("captions %q in %+v", captions, posts)
	}
}

// Captions read as Orca words them, and an automation's post is never the owner's bubble.
func TestRoomPostWordsCaptionsAndAutomationRuns(t *testing.T) {
	items := bots.Message{ID: "i", Text: `Ada read a change to its items: Your owner updated (item 4 "Docs")`}
	items.Author.Kind, items.Author.Name = "bot", "Ada"
	if p := roomPost(items); !p.Caption || p.Text != "Ada read an update to its items" || p.Tip != items.Text {
		t.Errorf("items caption: %+v", p)
	}
	var run bots.Message
	if err := json.Unmarshal([]byte(`{"id":"r","author":{"kind":"owner"},"text":"Check the build.","automationRun":{"trigger":"scheduled","automation":{"name":"Nightly check"}}}`), &run); err != nil {
		t.Fatal(err)
	}
	if p := roomPost(run); !p.Caption || p.Text != "Scheduled · Nightly check" || p.Tip != "Check the build." {
		t.Errorf("automation post: %+v", p)
	}
}

// The group's chat and the sidebar follow the room, the draft and the group clicked: nothing shown
// stays from before.
func TestGroupChatAndSidebarFollowTheRoom(t *testing.T) {
	app := sampleBotsApp(t)
	var mu sync.Mutex
	var sent []string
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		if req.Method == "bots.groups.send" {
			mu.Lock()
			defer mu.Unlock()
			sent = append(sent, string(req.Params))
		}
		return nil, nil
	})
	queued := make(chan func(), 64)
	app.PostUI = func(fn func()) { queued <- fn }
	group := func(id, name string) bots.Group {
		g := bots.Group{ID: id, Name: name, Members: []bots.GroupMember{{BotID: "b1"}, {BotID: "b2"}}}
		g.ReplyMode.Kind = "mentions"
		return g
	}
	platform, design := group("g1", "Platform"), group("g2", "Design")
	app.Bots.Groups = []bots.Group{platform, design}
	app.Bots.Details["b1"].Chats = []bots.Chat{{ID: "sess_alpha", Home: true, UpdatedAt: 1, LastAnswer: "Still looking."}}
	open := func(g bots.Group, msgs ...bots.Message) {
		app.Bots.EnterRoom(g.ID, "")
		app.Bots.Room = bots.Room{Group: g, Messages: msgs}
	}
	post := bots.Message{ID: "m", Sequence: 1, Text: "status?", Turns: []bots.Turn{{BotID: "b1", BotName: "Alpha", State: "running"}}}
	open(platform, post)

	tt := newAppTester(app, app.View, 1500, 900)
	tt.changed()
	has := func(want ...string) {
		t.Helper()
		for _, w := range want {
			if _, ok := tt.Find(w); !ok && !tt.HasText(w) {
				t.Fatalf("%q missing: %q", w, tt.Texts())
			}
		}
	}
	gone := func(unwanted ...string) {
		t.Helper()
		for _, w := range unwanted {
			if _, ok := tt.Find(w); ok || tt.HasText(w) {
				t.Fatalf("%q still shows: %q", w, tt.Texts())
			}
		}
	}
	has("status?", "Working…", "Stop", "Still looking.", "Replies: Mentions, else first bot", "Permissions for Alpha: Ask for approval")

	// The turn answers, the bot says more and the group gets a newer post.
	post.Turns[0] = bots.Turn{BotID: "b1", BotName: "Alpha", State: "done", Reply: "All green."}
	app.Bots.Room.Messages = []bots.Message{post}
	app.Bots.Details["b1"].Chats[0].LastAnswer = "Shipped the build."
	app.Bots.Groups[0].Latest = &struct {
		AuthorName *string
		Text       string
		At         int64
	}{nil, "status?", 2}
	tt.changed()
	has("All green.", "Shipped the build.", "You: status?")
	gone("Waiting for a reply…", "Still looking.")

	// Naming another bot shows its permission in place of the first's.
	if err := tt.Click("Message"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Type("@Beta ship it")
	tt.changed()
	gone("Permissions for Alpha: Ask for approval")
	if !slices.ContainsFunc(tt.Texts(), func(text string) bool { return strings.HasPrefix(text, "Permissions for Beta") }) {
		if _, ok := tt.Find("Permissions for Beta: " + bots.PermissionName("")); !ok {
			t.Fatalf("Beta's permission does not show: %q", tt.Texts())
		}
	}

	// Another group is another chat, with its own draft.
	open(design, bots.Message{ID: "d", Sequence: 1, Text: "mockups?"})
	tt.changed()
	has("mockups?", "Design")
	gone("All green.")
	if got := app.botsMeta.rooms["group:g2/"].Draft(); got != "" {
		t.Fatalf("the draft followed to another group: %q", got)
	}
	open(platform, post)
	tt.changed()
	has("All green.")
	if err := tt.Click("Send"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := len(sent)
		mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 || !strings.Contains(sent[0], `"g1"`) || !strings.Contains(sent[0], "@Beta ship it") {
		t.Fatalf("sent %q", sent)
	}
	tt.checkRetained(t)
}

// The details beside a group follow the bot clicked, and give way to the group again.
func TestGroupDetailsFollowTheBotClicked(t *testing.T) {
	app := sampleBotsApp(t)
	g := bots.Group{ID: "g1", Name: "Platform", Members: []bots.GroupMember{{BotID: "b1"}, {BotID: "b2"}}}
	app.Bots.Groups = []bots.Group{g}
	app.Bots.EnterRoom("g1", "")
	app.Bots.Room = bots.Room{Group: g}
	tt := newAppTester(app, app.View, 1500, 900)
	tt.changed()
	for _, step := range []struct{ click, want string }{
		{"Details of Alpha", "Platform / Alpha"},
		{"Back to group", "Members"},
		{"Details of Beta", "Platform / Beta"},
		{"Back to group", "Members"},
	} {
		if err := tt.Click(step.click); err != nil {
			t.Fatal(step.click, err, tt.Texts())
		}
		tt.changed()
		if !tt.HasText(step.want) {
			t.Fatalf("after %s: %q missing: %q", step.click, step.want, tt.Texts())
		}
	}
	tt.checkRetained(t)
}
