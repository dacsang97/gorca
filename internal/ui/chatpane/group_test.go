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

// groupView is a headless group chat whose room and answering member can change, as the shell's do.
type groupView struct {
	*ui.Tester
	room   *ui.Signal[GroupRoom]
	member *ui.Signal[*SessionState]
}

func (g groupView) frames() {
	g.Frame()
	g.Frame()
	g.Frame()
}

func (g groupView) change(edit func(*GroupRoom)) {
	room := g.room.Peek()
	edit(&room)
	g.room.Set(room)
	g.frames()
}

func newGroupView(t *testing.T, s *SessionState, room GroupRoom, cb Callbacks) groupView {
	t.Helper()
	cb.Palette = theme.Dark
	g := groupView{room: ui.NewSignalFunc(room, nil), member: ui.NewSignal[*SessionState](nil)}
	if cb.OnSetMemberOption != nil {
		cb.Member = g.member.Get
	}
	g.Tester = ui.NewTester(func() {
		ui.Current().SetTheme(theme.Dark.UITheme())
		RenderGroup(s, g.room.Get, cb)
	}, 800, 700)
	t.Cleanup(func() { checkReactive(t, g.Tester) })
	g.frames()
	return g
}

func TestGroupOpensAtTheNewestPostAndLeavesAReaderWhereTheyAre(t *testing.T) {
	s := NewSessionState("group:g/", "", "")
	s.ScrollToLatest()
	tt := newGroupView(t, s, GroupRoom{Name: "Crew", Posts: groupPosts(31, 90), HasOlder: true, OnOlder: func() {}}, Callbacks{})
	if !tt.HasText("post 90") || tt.HasText("post 31") {
		t.Fatalf("did not open at the newest post: %q", tt.Texts())
	}
	tt.change(func(r *GroupRoom) { r.Posts = append(r.Posts, groupPosts(91, 91)...) })
	if !tt.HasText("post 91") {
		t.Fatalf("did not follow a new post: %q", tt.Texts())
	}
	tt.Scroll(ui.Point{X: 400, Y: 300}, 0, -100000)
	tt.frames()
	before, ok := tt.Find("post 31")
	if !ok || !tt.HasText("Load earlier messages") {
		t.Fatalf("scrolling up did not reach the first post: %q", tt.Texts())
	}
	tt.change(func(r *GroupRoom) { r.Posts = append(r.Posts, groupPosts(92, 92)...) })
	if at, ok := tt.Find("post 31"); !ok || at != before {
		t.Fatalf("a new post moved the reader from %v to %v", before, at)
	}
	tt.change(func(r *GroupRoom) { r.Posts = append(groupPosts(1, 30), r.Posts...) })
	if at, ok := tt.Find("post 31"); !ok || at.Y != before.Y {
		t.Fatalf("older posts moved the reading position from %v to %v", before, at)
	}
	s.ScrollToLatest()
	tt.frames()
	if !tt.HasText("post 92") {
		t.Fatalf("reopening did not show the newest post: %q", tt.Texts())
	}
}

func TestGroupTurnShowsItsPartsAndItsBotCanBeMentioned(t *testing.T) {
	s := NewSessionState("group:g/", "", "")
	var sent string
	stopped := false
	tt := newGroupView(t, s, GroupRoom{Name: "Crew", Posts: []GroupPost{
		{ID: "c", Text: "Ada asked Bo", Caption: true},
		{ID: "a", BotID: "a", Bot: "Ada", Parts: []string{"Sent it.", "The build is green."}, Worked: 10_000_000_000},
		{ID: "b", BotID: "b", Bot: "Bo", Note: "Ended without a reply"},
	}}, Callbacks{
		OnSend: func(_, _, text string, _ []PendingAttachment) { sent = text },
		OnStop: func(string) { stopped = true },
	})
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
	tt.frames()
	if s.composer.String() != "@Bo " {
		t.Fatalf("composer %q", s.composer.String())
	}
	if err := tt.Click("Send"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	if sent != "@Bo" {
		t.Fatalf("sent %q", sent)
	}
	s.SendReplied(nil)
	s.Rev.Touch()
	tt.change(func(r *GroupRoom) { r.Working = true })
	if err := tt.Click("Stop"); err != nil || !stopped {
		t.Fatal(err, slices.Clone(tt.Texts()))
	}
}

// A turn drawn as working shows its reply when it lands, and the room's name follows a rename.
func TestGroupFollowsAWorkingTurnAndARename(t *testing.T) {
	s := NewSessionState("group:g/", "", "")
	tt := newGroupView(t, s, GroupRoom{Name: "Crew", Working: true, Posts: []GroupPost{{ID: "a", BotID: "a", Bot: "Ada", Note: "Waiting for a reply…", Working: true}}}, Callbacks{OnStop: func(string) {}})
	if !tt.HasText("Working…") || !tt.HasText("Waiting for a reply…") {
		t.Fatalf("a working turn: %q", tt.Texts())
	}
	tt.change(func(r *GroupRoom) {
		r.Name, r.Working = "Night crew", false
		r.Posts = []GroupPost{{ID: "a", BotID: "a", Bot: "Ada", Parts: []string{"All green."}, Worked: 3_000_000_000}}
	})
	for _, want := range []string{"Night crew", "All green.", "Worked for 3s"} {
		if !tt.HasText(want) {
			t.Errorf("%q missing: %q", want, tt.Texts())
		}
	}
	for _, gone := range []string{"Working…", "Waiting for a reply…", "Stop"} {
		if tt.HasText(gone) {
			t.Errorf("%q still shows: %q", gone, tt.Texts())
		}
	}
}

func TestGroupNamesOpenDetails(t *testing.T) {
	var opened []string
	tt := newGroupView(t, NewSessionState("group:g/", "", ""), GroupRoom{
		Name: "Crew", Posts: []GroupPost{{ID: "a", BotID: "a1", Bot: "Ada", Parts: []string{"done"}}},
		OnBot: func(id string) { opened = append(opened, id) }, OnTitle: func() { opened = append(opened, "title") },
	}, Callbacks{})
	for _, label := range []string{"Show Ada", "Show Crew details"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.frames()
	}
	if !slices.Equal(opened, []string{"a1", "title"}) {
		t.Fatalf("opened %q", opened)
	}
}

// A group's composer shows the answering member's model, changes it in that member's chat, and
// follows who would answer.
func TestGroupPicksTheRespondersModel(t *testing.T) {
	member := func(id, model string) *SessionState {
		m := NewSessionState(id, "", "claude")
		m.SetOptions(&orcarpc.ChatSessionOptions{Agent: "claude", Models: []orcarpc.ChatModel{{ID: model, Label: model, IsDefault: true}, {ID: "haiku", Label: "Haiku"}}})
		m.link = linkLive
		return m
	}
	ada, bo := member("sess_ada", "Opus"), member("sess_bo", "Sonnet")
	var picked []string
	tt := newGroupView(t, NewSessionState("group:g/", "", ""), GroupRoom{Name: "Crew"}, Callbacks{
		OnSetMemberOption: func(id, key, value string) { picked = []string{id, key, value} },
	})
	if tt.HasText("Opus") {
		t.Fatalf("a model shows with no one to answer: %q", tt.Texts())
	}
	for _, step := range []struct {
		member *SessionState
		shown  string
	}{{ada, "Model: Opus"}, {bo, "Model: Sonnet"}} {
		tt.member.Set(step.member)
		tt.frames()
		if _, ok := tt.Find(step.shown); !ok {
			t.Fatalf("%q missing: %q", step.shown, tt.Texts())
		}
	}
	if err := tt.Click("Model: Sonnet"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.frames()
	if err := tt.Click("Haiku"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.frames()
	if !slices.Equal(picked, []string{"sess_bo", "model", "haiku"}) {
		t.Fatalf("picked %q", picked)
	}
	tt.member.Set(nil)
	tt.frames()
	if tt.HasText("Haiku") || tt.HasText("Sonnet") {
		t.Fatalf("the picker stayed with several to answer: %q", tt.Texts())
	}
}

// A member's name with spaces is marked whole, in a reply and in the owner's words; quoted code
// and a markdown link's words are left alone.
func TestGroupMentionsAreMarked(t *testing.T) {
	s := NewSessionState("group:g/", "", "")
	s.mentions = []orcarpc.MentionName{{ID: "e", Name: "Release Notes Writer"}}
	for in, want := range map[string]string{
		"ask @Release Notes Writer now": "ask [**@Release Notes Writer**](mention:e) now",
		"`@Release Notes Writer`":       "`@Release Notes Writer`",
		"[@Release Notes Writer](u)":    "[@Release Notes Writer](u)",
		"nobody here":                   "nobody here",
	} {
		if got := s.linkMentions(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	spans := s.mentionSpans("hi @release notes writer!", theme.Dark.Accent)
	if len(spans) != 3 || spans[1].Text != "@release notes writer" || spans[2].Text != "!" {
		t.Fatalf("spans %+v", spans)
	}
}
