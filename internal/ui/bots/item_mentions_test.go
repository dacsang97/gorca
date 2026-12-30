package bots

import (
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// The comment box picks before it posts, posts the link, keeps draft and picks until the post
// is taken, and an item's text reads by name.
func TestItemCommentPicksABotAndKeepsItUntilPosted(t *testing.T) {
	var posted []string
	offline := ui.NewSignal(false)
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
	cb.HostUnavailable = func(string) string { return choose(offline.Get(), "Offline", "") }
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
	before, _ := tt.Find("Reply to item")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Type("Dòng thứ hai")
	frames()
	after, _ := tt.Find("Reply to item")
	if len(posted) != 0 || s.Drafts[key] != "hỏi @Ada \nDòng thứ hai" || after.H <= before.H {
		t.Fatalf("multiline draft %q, height %v to %v, posted %v", s.Drafts[key], before.H, after.H, posted)
	}
	offline.Set(true)
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyEscape)
	frames()
	if len(posted) != 0 || !tt.Focused("Reply to item") || s.Drafts[key] != "hỏi @Ada \nDòng thứ hai" {
		t.Fatal("offline reply lost or sent", posted, s.Drafts[key])
	}
	offline.Set(false)
	frames()
	// A post that fails leaves the draft: the next one carries the same pick.
	for range 2 {
		tt.Key(0, ui.KeyEnter)
		frames()
	}
	if want := "hỏi [Bot: Ada](bot:a1) \nDòng thứ hai"; len(posted) != 2 || posted[0] != want || posted[1] != want {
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

// The list goes with its comment box as the item page scrolls the box out of sight.
func TestItemMentionListClosesAsItsBoxScrollsAway(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b", Name: "Scout"}})
	s.Details["b"] = &Detail{Items: []Item{{Number: 3, Title: "Ship", Status: "doing"}}}
	cb := Callbacks{
		Palette:  theme.Dark,
		Mentions: func(string) []uikit.MentionCandidate { return []uikit.MentionCandidate{{ID: "a1", Name: "Ada"}} },
		LoadItemEvents: func(_ Bot, _ Item, done func([]ItemEvent, bool, error)) {
			events := make([]ItemEvent, 40)
			for i := range events {
				events[i].Kind = "comment"
				events[i].Body.Text = "a note"
			}
			done(events, false, nil)
		},
	}
	tt := mountBot(t, s, cb, "b", func(v *view) { v.itemPage(3) }, 420, 400)
	frames := func() { tt.Frame(); tt.Frame() }
	frames()
	if err := tt.Click("Reply to item"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Type("@")
	frames()
	if !tt.HasText("Ada") {
		t.Fatalf("no list: %q", tt.Texts())
	}
	tt.Scroll(ui.Point{X: 200, Y: 300}, 0, 1000)
	frames()
	frames()
	if tt.HasText("Ada") {
		t.Fatalf("the list outlived its box: %q", tt.Texts())
	}
}

// The list belongs to a focused box: a kept draft ending in "@" opens none by itself, and
// one open goes as the focus leaves.
func TestItemMentionListNeedsTheFocus(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b", Name: "Scout"}})
	s.Details["b"] = &Detail{Items: []Item{{Number: 3, Title: "Ship", Status: "doing"}}}
	s.Drafts["item-b-3"] = "ask @"
	cb := Callbacks{
		Palette:  theme.Dark,
		Mentions: func(string) []uikit.MentionCandidate { return []uikit.MentionCandidate{{ID: "a1", Name: "Ada"}} },
	}
	tt := mountBot(t, s, cb, "b", func(v *view) { v.itemPage(3) }, 420, 500)
	frames := func() { tt.Frame(); tt.Frame(); tt.Advance(time.Second) }
	frames()
	if tt.HasText("Ada") {
		t.Fatalf("a list on a box nobody is in: %q", tt.Texts())
	}
	// A draft changed from outside, as a failed post or a remade page does.
	s.Drafts["item-b-3"] = "ask @A"
	s.Rev.Touch()
	frames()
	if tt.HasText("Ada") {
		t.Fatalf("a list opened by a change to an unfocused box: %q", tt.Texts())
	}
	if err := tt.Click("Reply to item"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyBackspace)
	frames()
	if !tt.HasText("Ada") {
		t.Fatalf("no list in the focused box: %q", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: 10, Y: 450})
	frames()
	if tt.HasText("Ada") {
		t.Fatalf("the list stayed after the focus left: %q", tt.Texts())
	}
}
