package shell

import (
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
