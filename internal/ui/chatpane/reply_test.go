package chatpane

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestReplyFormat(t *testing.T) {
	r := replyTarget{agent: "Claude", excerpt: "Một\n\nHai"}
	want := "> Replying to the earlier message from Claude:\n> Một\n>\n> Hai\n\n## Next\n- step"
	if got := r.message("## Next\n- step"); got != want {
		t.Fatal(got)
	}
	if got := replyExcerpt(want); got != "Next\nstep" {
		t.Fatal(got)
	}
	q, rest := splitReply(strings.ReplaceAll(want, "\n", "\r\n"))
	if q == nil || q.excerpt != r.excerpt || q.agent != "Claude" || rest != "## Next\r\n- step" {
		t.Fatal(q, rest)
	}
	if got := replyExcerpt(strings.Repeat("🌊", 501)); got != strings.Repeat("🌊", 499)+"…" {
		t.Fatal(got)
	}
	for _, raw := range []string{ownHead, ownHead + "\nordinary text", "> Replying to someone:\n> Hello"} {
		if q, rest := splitReply(raw); q != nil || rest != raw {
			t.Fatal(raw)
		}
	}
}

func TestReplyComposerRecovery(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil, row("a", 1, assistantMsg("Try again", false))))
	var sent, id string
	cb := Callbacks{Palette: theme.Light, BotName: rx.Const("Scout"), OnSend: func(_, mid, text string, _ []PendingAttachment) { sent, id = text, mid }}
	tt := pane(t, s, &cb, 375, 620)
	tt.Frame()
	if err := tt.Click("Reply to message"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	tt.Type("please")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	// A reply to a bot is attributed to the bot, as Orca's is.
	if sent != "> Replying to the earlier message from Scout:\n> Try again\n\nplease" || s.reply != nil {
		t.Fatal(sent, s.reply)
	}
	s.SendReplied(context.DeadlineExceeded)
	s.Rev.Touch()
	tt.Frame()
	if s.reply == nil || s.composer.String() != "please" {
		t.Fatal(tt.Texts())
	}
	s.feed(batch(t, testEpoch, true, row(id, 2, userMsg(sent))))
	tt.Frame()
	if s.reply != nil || s.composer.String() != "" || !tt.HasText("Replied to Scout · Try again") {
		t.Fatal(tt.Texts())
	}
	s.startReply(1, true)
	s.AddDraft("keep me")
	tt.Frame()
	if err := tt.Click("Cancel reply"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.reply != nil || s.composer.String() != "keep me" {
		t.Fatal(tt.Texts())
	}
}

func TestPromptNavigation(t *testing.T) {
	for _, w := range []float32{375, 768, 1440} {
		s := conversation(t, clock().Add(-12*time.Second).UnixMilli())
		stopped := false
		cb := Callbacks{Palette: theme.Dark, OnStop: func(string) { stopped = true }}
		tt := pane(t, s, &cb, w, 812)
		tt.Frame()
		s.startReply(0, true)
		tt.Frame()
		if err := tt.Click("Find prompts"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame()
		savePNG(t, fmt.Sprintf("prompt-list-%.0f", w), tt)
		tt.Type("BACKOFF")
		tt.Frame()
		if !tt.HasText("1 of 2 prompts") {
			t.Fatal(tt.Texts(), s.outline.query.Peek())
		}
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		tt.Frame()
		if first, _ := s.list.Visible(); s.outline.open.Peek() || first != 0 {
			t.Fatal(first, s.outline.open.Peek())
		}
		if err := tt.Click("Message"); err != nil {
			t.Fatal(err)
		}
		tt.Key(ui.Cmd, ui.KeyF)
		tt.Frame()
		if !s.outline.open.Peek() {
			t.Fatal("shortcut failed")
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if stopped || s.outline.open.Peek() || s.reply == nil {
			t.Fatal("Esc stopped the turn or lost the reply")
		}
	}
}
