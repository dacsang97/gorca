package chatpane

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// The list takes the keys while it shows: it picks without sending, and closing it leaves
// the agent running.
func TestMentionListTakesItsKeysFromTheComposer(t *testing.T) {
	var sent []string
	stopped := 0
	s := NewSessionState("group:g/", "", "")
	tt := newGroupView(t, s, GroupRoom{Name: "Crew", Working: true, Posts: groupPosts(1, 1), Names: []orcarpc.MentionName{{ID: "a", Name: "Ada"}}}, Callbacks{
		OnSend: func(_, _, text string, _ []PendingAttachment) { sent = append(sent, text) },
		OnStop: func(string) { stopped++ },
		Mentions: func() []uikit.MentionCandidate {
			return []uikit.MentionCandidate{{ID: "a", Name: "Ada"}, {ID: "p", Name: "Pam", Disabled: true, Detail: "Paused"}, {ID: "s", Name: "Sage Bot"}}
		},
	})
	if err := tt.Click("Message"); err != nil {
		t.Fatal(err)
	}
	listed := func() bool { _, ok := tt.Find("Mention suggestions"); return ok }
	typed := func(text string) {
		s.composer.Set("")
		tt.frames()
		tt.Type(text)
		tt.frames()
	}
	key := func(k ui.Key) {
		tt.Key(0, k)
		tt.frames()
	}

	typed("hỏi @")
	if !listed() || !tt.HasText("Sage Bot") || !tt.HasText("Paused") {
		t.Fatalf("no list: %q", tt.Texts())
	}
	// Down skips the paused member; Enter writes the name and sends nothing.
	key(ui.KeyDown)
	key(ui.KeyEnter)
	if got := s.composer.String(); got != "hỏi @Sage Bot " || len(sent) != 0 || listed() {
		t.Fatalf("after Enter: %q, sent %q, listed %v", got, sent, listed())
	}
	// With the list closed Enter sends what is written.
	key(ui.KeyEnter)
	if !slices.Equal(sent, []string{"hỏi @Sage Bot"}) {
		t.Fatalf("sent %q", sent)
	}
	s.SendReplied(nil)
	s.Rev.Touch()

	typed("@pa")
	key(ui.KeyEnter)
	if len(sent) != 2 || sent[1] != "@pa" {
		t.Fatalf("a paused member was picked: draft %q, sent %q", s.composer.String(), sent)
	}
	s.SendReplied(nil)
	s.Rev.Touch()

	typed("@ad")
	key(ui.KeyTab)
	if got := s.composer.String(); got != "@Ada " {
		t.Fatalf("after Tab: %q", got)
	}

	typed("@sa")
	key(ui.KeyEscape)
	if listed() || stopped != 0 || s.composer.String() != "@sa" {
		t.Fatalf("Escape: listed %v, stopped %d, draft %q", listed(), stopped, s.composer.String())
	}
	// The dismissed "@" stays closed; the next Escape is the pane's.
	tt.Type("g")
	tt.frames()
	if listed() {
		t.Fatalf("list opened again for a dismissed @: %q", tt.Texts())
	}
	key(ui.KeyEscape)
	if stopped != 1 {
		t.Fatalf("Escape with no list: stopped %d", stopped)
	}

	// The caret leaving the name closes the list, so Enter is the composer's again.
	typed("x @ad")
	for range 3 {
		key(ui.KeyLeft)
	}
	if listed() {
		t.Fatalf("list follows no mention: %q", tt.Texts())
	}
}

// The matcher counts bytes and the field runes.
func TestDraftMentionRangesCountRunes(t *testing.T) {
	var got [][2]int
	draftMentionRanges("hỏi @Trợ Lý rồi @Trợ Lý", []orcarpc.MentionName{{ID: "t", Name: "Trợ Lý"}}, func(start, end int) ui.TextRange {
		got = append(got, [2]int{start, end})
		return ui.TextRange{}
	})
	if !slices.Equal(got, [][2]int{{4, 11}, {16, 23}}) {
		t.Fatalf("ranges %v", got)
	}
}
