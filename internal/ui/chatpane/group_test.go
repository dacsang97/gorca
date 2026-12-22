package chatpane

import (
	"fmt"
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func groupPosts(from, to int) []GroupPost {
	var out []GroupPost
	for i := from; i <= to; i++ {
		out = append(out, GroupPost{ID: fmt.Sprint("p", i), Text: fmt.Sprint("post ", i)})
	}
	return out
}

func groupTester(s *SessionState, room *GroupRoom, cb Callbacks) (*ui.Tester, func()) {
	cb.Palette = theme.Dark
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		RenderGroup(c, s, *room, cb)
	}, 800, 700)
	frames := func() { tt.Frame(); tt.Frame(); tt.Frame() }
	frames()
	return tt, frames
}

func TestGroupOpensAtTheNewestPostAndLeavesAReaderWhereTheyAre(t *testing.T) {
	s := NewSessionState("group:g/", "", "")
	s.ScrollToLatest()
	room := &GroupRoom{Name: "Eco", Posts: groupPosts(31, 90), HasOlder: true, OnOlder: func() {}}
	tt, frames := groupTester(s, room, Callbacks{})
	if !tt.HasText("post 90") || tt.HasText("post 31") {
		t.Fatalf("did not open at the newest post: %q", tt.Texts())
	}
	room.Posts = append(room.Posts, groupPosts(91, 91)...)
	frames()
	if !tt.HasText("post 91") {
		t.Fatalf("did not follow a new post: %q", tt.Texts())
	}
	tt.Scroll(400, 300, 0, -100000)
	frames()
	before, ok := tt.Find("post 31")
	if !ok || !tt.HasText("Load earlier messages") {
		t.Fatalf("scrolling up did not reach the first post: %q", tt.Texts())
	}
	room.Posts = append(room.Posts, groupPosts(92, 92)...)
	frames()
	if at, ok := tt.Find("post 31"); !ok || at != before {
		t.Fatalf("a new post moved the reader from %v to %v", before, at)
	}
	room.Posts = append(groupPosts(1, 30), room.Posts...)
	frames()
	if at, ok := tt.Find("post 31"); !ok || at.Y != before.Y {
		t.Fatalf("older posts moved the reading position from %v to %v", before, at)
	}
	s.ScrollToLatest()
	frames()
	if !tt.HasText("post 92") {
		t.Fatalf("reopening did not show the newest post: %q", tt.Texts())
	}
}

func TestGroupTurnShowsItsPartsAndItsBotCanBeMentioned(t *testing.T) {
	s := NewSessionState("group:g/", "", "")
	room := &GroupRoom{Name: "Eco", Posts: []GroupPost{
		{ID: "c", Text: "Ada asked Bo", Caption: true},
		{ID: "a", BotID: "a", Bot: "Ada", Parts: []string{"Sent it.", "The build is green."}, Worked: 10_000_000_000},
		{ID: "b", BotID: "b", Bot: "Bo", Note: "Ended without a reply"},
	}}
	var sent string
	tt, frames := groupTester(s, room, Callbacks{OnSend: func(_, _, text string, _ []PendingAttachment) { sent = text }})
	for _, want := range []string{"Ada asked Bo", "Sent it.", "The build is green.", "Worked for 10s", "Ended without a reply"} {
		if !tt.HasText(want) {
			t.Errorf("%q missing: %q", want, tt.Texts())
		}
	}
	if tt.HasText("Stop") || tt.HasText("Attach file") {
		t.Errorf("a control with nothing to act on shows: %q", tt.Texts())
	}
	if err := tt.Click("Reply to Bo"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	frames()
	if s.composer.String() != "@Bo " {
		t.Fatalf("composer %q", s.composer.String())
	}
	if err := tt.Click("Send"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	if sent != "@Bo" {
		t.Fatalf("sent %q", sent)
	}
	room.Working = true
	s.SendReplied(nil)
	stopped := false
	busy, _ := groupTester(s, room, Callbacks{OnStop: func(string) { stopped = true }})
	if err := busy.Click("Stop"); err != nil || !stopped {
		t.Fatal(err, slices.Clone(busy.Texts()))
	}
}

func TestGroupNamesOpenDetails(t *testing.T) {
	s := NewSessionState("group:g/", "", "")
	var opened []string
	room := &GroupRoom{
		Name: "Eco", Posts: []GroupPost{{ID: "a", BotID: "a1", Bot: "Ada", Parts: []string{"done"}}},
		OnBot: func(id string) { opened = append(opened, id) }, OnTitle: func() { opened = append(opened, "title") },
	}
	tt, frames := groupTester(s, room, Callbacks{})
	for _, label := range []string{"Show Ada", "Show Eco details"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		frames()
	}
	if !slices.Equal(opened, []string{"a1", "title"}) {
		t.Fatalf("opened %q", opened)
	}
}

// A group's composer shows the answering member's model and changes it in that member's chat.
func TestGroupPicksTheRespondersModel(t *testing.T) {
	member := NewSessionState("sess_ada", "", "claude")
	member.SetOptions(&orcarpc.ChatSessionOptions{Agent: "claude", Models: []orcarpc.ChatModel{{ID: "opus", Label: "Opus", IsDefault: true}, {ID: "haiku", Label: "Haiku"}}})
	member.link = linkLive
	var picked []string
	cb := Callbacks{Member: &MemberPicker{Chat: member, OnSetOption: func(id, key, value string) { picked = []string{id, key, value} }}}
	tt, frames := groupTester(NewSessionState("group:g/", "", ""), &GroupRoom{Name: "Eco"}, cb)
	if err := tt.Click("Model: Opus"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	frames()
	if err := tt.Click("Haiku"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	frames()
	if !slices.Equal(picked, []string{"sess_ada", "model", "haiku"}) {
		t.Fatalf("picked %q", picked)
	}
}

// A member's name with spaces is marked whole, in a reply and in the owner's words; quoted code
// and a markdown link's words are left alone.
func TestGroupMentionsAreMarked(t *testing.T) {
	s := NewSessionState("group:g/", "", "")
	s.mentions = []orcarpc.MentionName{{ID: "e", Name: "Agent Platform Engineer"}}
	for in, want := range map[string]string{
		"ask @Agent Platform Engineer now": "ask [**@Agent Platform Engineer**](mention:e) now",
		"`@Agent Platform Engineer`":       "`@Agent Platform Engineer`",
		"[@Agent Platform Engineer](u)":    "[@Agent Platform Engineer](u)",
		"nobody here":                      "nobody here",
	} {
		if got := s.linkMentions(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	spans := s.mentionSpans("hi @agent platform engineer!", theme.Dark.Accent)
	if len(spans) != 3 || spans[1].Text != "@agent platform engineer" || spans[2].Text != "!" {
		t.Fatalf("spans %+v", spans)
	}
}
