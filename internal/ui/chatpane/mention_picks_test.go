package chatpane

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// draftOf writes "@Ada" picked at rune 3 of "hỏi @Ada nhé".
func draftOf() *draftPicks {
	d := &draftPicks{}
	d.add("hỏi @Ada ", mentionPick{Start: 4, End: 8, ID: "a1", Name: "Ada"}, 9)
	d.sync("hỏi @Ada nhé", 12)
	return d
}

func wire(d *draftPicks) string { return linkPicks(d.text, d.picks) }

func TestPicksFollowTheDraftsEdits(t *testing.T) {
	const link = "[Bot: Ada](bot:a1)"
	for name, edit := range map[string]struct {
		text  string
		caret int
		want  string
	}{
		"before":             {"xin hỏi @Ada nhé", 4, "xin hỏi " + link + " nhé"},
		"after":              {"hỏi @Ada nhé!", 13, "hỏi " + link + " nhé!"},
		"inside":             {"hỏi @Aa nhé", 6, "hỏi @Aa nhé"},
		"removed":            {"hỏi nhé", 4, "hỏi nhé"},
		"run into":           {"hỏi @Adax nhé", 9, "hỏi @Adax nhé"},
		"punctuated":         {"hỏi @Ada, nhé", 9, "hỏi " + link + ", nhé"},
		"same name in front": {"hỏi @Ada @Ada nhé", 9, "hỏi @Ada " + link + " nhé"},
		"same name behind":   {"hỏi @Ada @Ada nhé", 13, "hỏi " + link + " @Ada nhé"},
	} {
		d := draftOf()
		d.sync(edit.text, edit.caret)
		if got := wire(d); got != edit.want {
			t.Errorf("%s: %q, want %q", name, got, edit.want)
		}
	}

	d := draftOf()
	d.sync("hỏi @Adax nhé", 9)
	d.sync("hỏi @Ada nhé", 8)
	if got := wire(d); got != "hỏi "+link+" nhé" {
		t.Errorf("a name run into and freed again: %q", got)
	}

	// An undo or a paste brings a removed pick back; typing the same draft again does not.
	d = draftOf()
	d.sync("", 0)
	d.sync("hỏi @Ada nhé", 12)
	if got := wire(d); got != "hỏi "+link+" nhé" {
		t.Errorf("undo of a cleared draft: %q", got)
	}
	d.sync("", 0)
	for i, text := 1, []rune("hỏi @Ada nhé"); i <= len(text); i++ {
		d.sync(string(text[:i]), i)
	}
	if got := wire(d); got != "hỏi @Ada nhé" {
		t.Errorf("a draft typed again by hand: %q", got)
	}
	d = draftOf()
	d.sync("hỏi @da nhé", 5)
	d.undoing = true
	d.sync("hỏi @Ada nhé", 6)
	if got := wire(d); got != "hỏi "+link+" nhé" {
		t.Errorf("undo of one letter: %q", got)
	}
}

// Only a picked name is sent as a link, a message the host did not take keeps its picks, and
// a slash command is sent as written.
func TestComposerSendsPickedBotsAsLinks(t *testing.T) {
	var sent []string
	s := newChat(t, snapshot(t, false, nil, row("u1", 1, userMsg("ask [Bot: Ada](bot:a1) please")), row("a1", 2, assistantMsg("I can ask [Bot: Ada](bot:a1).", false))))
	cb := Callbacks{
		OnSend:   func(_, _, text string, _ []PendingAttachment) { sent = append(sent, text) },
		Mentions: func() []uikit.MentionCandidate { return []uikit.MentionCandidate{{ID: "a1", Name: "Ada"}} },
	}
	tt := pane(t, s, &cb, 800, 700)
	frames := func() { tt.Frame(); tt.Frame() }
	frames()
	// A sent message reads by name, its link nowhere.
	if shown := strings.Join(tt.Texts(), "\n"); strings.Contains(shown, "bot:a1") {
		t.Fatalf("raw link shows: %q", tt.Texts())
	}
	if !tt.HasText("ask @Ada please") {
		t.Fatalf("no mention in the timeline: %q", tt.Texts())
	}
	if err := tt.Click("Message"); err != nil {
		t.Fatal(err)
	}
	key := func(mods ui.Modifiers, k ui.Key) { tt.Key(mods, k); frames() }
	typed := func(text string) { tt.Type(text); frames() }

	typed("@Ada hi")
	key(0, ui.KeyEnter)
	s.SendReplied(nil)
	s.Rev.Touch()
	frames()

	typed("hỏi @Ad")
	key(0, ui.KeyEnter) // picks
	typed("nhé")
	key(0, ui.KeyEnter) // sends
	s.SendReplied(context.DeadlineExceeded)
	s.Rev.Touch()
	frames()
	if got := s.composer.String(); got != "hỏi @Ada nhé" {
		t.Fatalf("put back %q", got)
	}
	key(0, ui.KeyEnter)
	s.SendReplied(nil)
	s.Rev.Touch()
	frames()

	typed("/review @Ad")
	key(0, ui.KeyTab)
	key(0, ui.KeyEnter)

	want := []string{"@Ada hi", "hỏi [Bot: Ada](bot:a1) nhé", "hỏi [Bot: Ada](bot:a1) nhé", "/review @Ada"}
	if !slices.Equal(sent, want) {
		t.Fatalf("sent %q, want %q", sent, want)
	}
}

// A message put back ahead of one typed since keeps both messages' picks.
func TestPutBackShiftsBothMessagesPicks(t *testing.T) {
	s := NewSessionState("s", "w", "claude")
	s.composer.Set("then @Bo")
	s.picks.add("then @Bo", mentionPick{Start: 5, End: 8, ID: "b", Name: "Bo"}, -1)
	s.putBack(&draft{text: "ask @Ada", picks: []mentionPick{{Start: 4, End: 8, ID: "a", Name: "Ada"}}})
	if got := linkPicks(s.composer.String(), s.picks.picks); got != "ask [Bot: Ada](bot:a)\nthen [Bot: Bo](bot:b)" {
		t.Fatalf("put back %q", got)
	}
}

// A picked bot that paused or went before the send is said so, and the message still goes.
func TestComposerSaysWhenAPickedBotCannotBeAsked(t *testing.T) {
	var sent []string
	offered := []uikit.MentionCandidate{{ID: "a1", Name: "Ada"}}
	s := newChat(t, snapshot(t, false, nil))
	cb := Callbacks{
		OnSend:   func(_, _, text string, _ []PendingAttachment) { sent = append(sent, text) },
		Mentions: func() []uikit.MentionCandidate { return offered },
	}
	tt := pane(t, s, &cb, 800, 700)
	frames := func() { s.Rev.Touch(); tt.Frame(); tt.Frame() }
	frames()
	if err := tt.Click("Message"); err != nil {
		t.Fatal(err)
	}
	tt.Type("@Ad")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	frames()
	offered = []uikit.MentionCandidate{{ID: "a1", Name: "Ada", Disabled: true}}
	frames()
	if !tt.HasText("Ada is paused") {
		t.Fatalf("no paused hint: %q", tt.Texts())
	}
	offered = []uikit.MentionCandidate{}
	frames()
	if !tt.HasText("Ada no longer exists; this message won't reach it") {
		t.Fatalf("no deleted hint: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	if !slices.Equal(sent, []string{"[Bot: Ada](bot:a1)"}) {
		t.Fatalf("sent %q", sent)
	}
}
