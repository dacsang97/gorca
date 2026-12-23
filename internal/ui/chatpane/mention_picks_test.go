package chatpane

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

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
	s.picks.Add("then @Bo", uikit.MentionPick{Start: 5, End: 8, ID: "b", Name: "Bo"}, -1)
	s.putBack(&draft{text: "ask @Ada", picks: []uikit.MentionPick{{Start: 4, End: 8, ID: "a", Name: "Ada"}}})
	if got := uikit.LinkMentions(s.composer.String(), s.picks.List()); got != "ask [Bot: Ada](bot:a)\nthen [Bot: Bo](bot:b)" {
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

// A sent link reads "@Name" in the queue chip, on the clipboard and in the reply quote.
func TestShownCopiedAndQuotedTextsHideTheLink(t *testing.T) {
	const said = "ask [Bot: Ada](bot:a1) please"
	s := newChat(t, snapshot(t, true, []obj{queuedMsg("q1", 1, "then [Bot: Ada](bot:a1) again")}, row("u1", 1, userMsg(said))))
	cb := Callbacks{OnSend: func(_, _, _ string, _ []PendingAttachment) {}}
	tt := pane(t, s, &cb, 800, 700)
	tt.Frame()
	clean := func(what, text string) {
		t.Helper()
		if strings.Contains(text, "bot:a1") || !strings.Contains(text, "@Ada") {
			t.Errorf("%s: %q", what, text)
		}
	}
	for _, step := range []struct{ name, click string }{{"queue chip", ""}, {"copy", "Copy message"}, {"reply quote", "Reply to message"}} {
		if step.click != "" {
			if err := tt.Click(step.click); err != nil {
				t.Fatal(step.name, err)
			}
			tt.Frame()
		}
		clean(step.name, strings.Join(tt.Texts(), "\n"))
		if step.name == "copy" {
			clean("clipboard", tt.Clipboard())
		}
	}
	if s.reply == nil || s.reply.excerpt != "ask @Ada please" {
		t.Errorf("quote %+v", s.reply)
	}
}

// Enter right after a finished mention sends: after a pick, and in a group, which reads typed
// names, after a name only one member has.
func TestEnterSendsAfterAFinishedMention(t *testing.T) {
	ada := []uikit.MentionCandidate{{ID: "a1", Name: "Ada"}}
	for name, tc := range map[string]struct {
		members []uikit.MentionCandidate
		group   bool
		// typed is what is typed, "\n" an Enter and "\b" a Backspace.
		typed, want string
	}{
		"picked":                 {ada, false, "@Ad\n\b\n", "[Bot: Ada](bot:a1)"},
		"typed in a chat picks":  {ada, false, "@Ada\n", ""},
		"typed in a group sends": {ada, true, "hi @Ada\n", "hi @Ada"},
		"longer name in a group": {append(ada, uikit.MentionCandidate{ID: "l", Name: "Ada Lovelace"}), true, "hi @Ada\n", ""},
		"two of a name":          {append(ada, uikit.MentionCandidate{ID: "a2", Name: "Ada"}), true, "hi @Ada\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var sent string
			cb := Callbacks{
				OnSend:   func(_, _, text string, _ []PendingAttachment) { sent = text },
				Mentions: func() []uikit.MentionCandidate { return tc.members },
			}
			var tt *ui.Tester
			if tc.group {
				room := GroupRoom{Name: "Crew"}
				for _, c := range tc.members {
					room.Names = append(room.Names, orcarpc.MentionName{ID: c.ID, Name: c.Name})
				}
				tt = newGroupView(t, NewSessionState("group:g/", "", ""), room, cb).Tester
			} else {
				tt = pane(t, newChat(t, snapshot(t, false, nil)), &cb, 800, 700)
			}
			frames := func() { tt.Frame(); tt.Frame() }
			frames()
			if err := tt.Click("Message"); err != nil {
				t.Fatal(err, tt.Texts())
			}
			for _, r := range tc.typed {
				switch r {
				case '\n':
					tt.Key(0, ui.KeyEnter)
				case '\b':
					tt.Key(0, ui.KeyBackspace)
				default:
					tt.Type(string(r))
				}
				frames()
			}
			if strings.TrimSpace(sent) != tc.want {
				t.Fatalf("sent %q, want %q", sent, tc.want)
			}
		})
	}
}
