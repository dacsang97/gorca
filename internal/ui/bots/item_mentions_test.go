package bots

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// The comment box picks before it posts, posts the link, keeps draft and picks until the post
// is taken, and an item's text reads by name.
func TestItemCommentPicksABotAndKeepsItUntilPosted(t *testing.T) {
	var posted []string
	s := NewState()
	s.SetBots([]Bot{{ID: "b", Name: "Scout"}})
	s.Details["b"] = &Detail{Items: []Item{{Number: 3, Title: "Ship", Status: "doing", Description: "owner [Bot: Ada](bot:a1) reviews"}}}
	cb := Callbacks{
		Palette:  theme.Dark,
		Mentions: func(string) []uikit.MentionCandidate { return []uikit.MentionCandidate{{ID: "a1", Name: "Ada"}} },
		LoadItemEvents: func(_ Bot, _ Item, done func([]ItemEvent, bool, error)) {
			var e ItemEvent
			e.Kind, e.Body.Text = "comment", "ask [Bot: Ada](bot:a1)"
			done([]ItemEvent{e}, false, nil)
		},
	}
	cb.OnItemChange = func(_ Bot, _ Item, _, text string) { posted = append(posted, text) }
	tt := mountBot(t, s, cb, "b", func(v *view) { v.itemPage(3) }, 420, 700)
	frames := func() { tt.Frame(); tt.Frame() }
	frames()
	if shown := strings.Join(tt.Texts(), "\n"); strings.Contains(shown, "bot:a1") || !tt.HasText("owner @Ada reviews") || !tt.HasText("ask @Ada") {
		t.Fatalf("item text: %q", tt.Texts())
	}
	if err := tt.Click("Reply to item"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Type("hỏi @Ad")
	frames()
	tt.Key(0, ui.KeyEnter)
	frames()
	const key = "item-b-3"
	if len(posted) != 0 || s.Drafts[key] != "hỏi @Ada " {
		t.Fatalf("Enter with the list open: posted %q, draft %q", posted, s.Drafts[key])
	}
	// A post that fails leaves the draft: the next one carries the same pick.
	for range 2 {
		tt.Key(0, ui.KeyEnter)
		frames()
	}
	if want := "hỏi [Bot: Ada](bot:a1) "; len(posted) != 2 || posted[0] != want || posted[1] != want {
		t.Fatalf("posted %q", posted)
	}
	// Once taken, the same words typed by hand are only words.
	delete(s.Drafts, key)
	s.Rev.Touch()
	frames()
	tt.Type("@Ada ")
	frames()
	tt.Key(0, ui.KeyEnter)
	frames()
	if got := posted[len(posted)-1]; got != "@Ada " {
		t.Fatalf("a typed name was sent as %q", got)
	}
}
