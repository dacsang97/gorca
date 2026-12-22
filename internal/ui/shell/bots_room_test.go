package shell

import (
	"encoding/json"
	"slices"
	"testing"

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
