package chatpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A bot's finished reply takes Copy, Reply, Fork (when offered), Scroll this message to top and
// the time, left to right; the owner's own message keeps Reply before Copy.
func TestMessageActionsOrderForBotReplies(t *testing.T) {
	// The reply alone: the owner's message has a Copy and a Reply of its own.
	rows := []obj{
		row("a1", 1, assistantMsg("All green.", false), inTurn("turn-1")),
		turnDone("turn-1", 2),
	}
	s := newChat(t, snapshot(t, false, nil, rows...))
	s.SetOptions(chatOptions())
	s.Rev.Touch()
	forked := ""
	cb := &Callbacks{Palette: theme.Dark, BotName: rx.Const("Ana"), RenderFork: func(sid string, it func() *orcarpc.ChatItem, p theme.Palette) {
		ui.ButtonBase().Label("Fork from here").Style(style.Width(20), style.Height(20))
		forked = ui.Untrack(it).ItemID
	}}
	tester := pane(t, s, cb, 900, 640)
	tester.Frame()
	tester.Frame()
	xOf := func(label string) float32 {
		t.Helper()
		r, ok := tester.Find(label)
		if !ok {
			t.Fatalf("no %q: %v", label, tester.Texts())
		}
		return r.X
	}
	if forked != "a1" {
		t.Fatalf("fork offered for %q", forked)
	}
	copyX, replyX, forkX, topX := xOf("Copy message"), xOf("Reply to message"), xOf("Fork from here"), xOf("Scroll this message to top")
	if !(copyX < replyX && replyX < forkX && forkX < topX) {
		t.Fatalf("order: copy %v, reply %v, fork %v, top %v", copyX, replyX, forkX, topX)
	}

	// Without Fork the row has no stand-in for it.
	plain := pane(t, s, &Callbacks{Palette: theme.Dark, BotName: rx.Const("Ana")}, 900, 640)
	plain.Frame()
	plain.Frame()
	if _, ok := plain.Find("Fork from here"); ok {
		t.Fatal("a Fork button without an offer")
	}
}

// Copy and Reply leave out visual lines; a reply to a bot is attributed to the bot.
func TestBotReplyCopyAndQuoteLeaveOutVisualLines(t *testing.T) {
	reply := "Here is the chart.\n\n::orca-visual{file=\"usage.html\" title=\"Usage\"}\n\nDone."
	s := newChat(t, snapshot(t, false, nil,
		row("a1", 1, assistantMsg(reply, false), inTurn("turn-1")),
		turnDone("turn-1", 2)))
	s.SetOptions(chatOptions())
	s.Rev.Touch()
	tester := pane(t, s, &Callbacks{Palette: theme.Dark, BotName: rx.Const("Ana")}, 900, 640)
	tester.Frame()
	tester.Frame()
	if err := tester.Click("Copy message"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if got := tester.Clipboard(); got != "Here is the chart.\n\nDone." {
		t.Fatalf("clipboard = %q", got)
	}
	if err := tester.Click("Reply to message"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.reply == nil || s.reply.id != "a1" || s.reply.agent != "Ana" || s.reply.excerpt == "" {
		t.Fatalf("reply target: %+v", s.reply)
	}
	for in, want := range map[string]string{
		"a\n::orca-visual{file=\"x.html\"}\nb":      "a\nb",
		"```\n::orca-visual{file=\"x.html\"}\n```":  "```\n::orca-visual{file=\"x.html\"}\n```",
		"::orca-visual{file=\"../x.html\"}":         "::orca-visual{file=\"../x.html\"}",
		"see ::orca-visual{file=\"x.html\"} inline": "see ::orca-visual{file=\"x.html\"} inline",
		"::orca-webhook{hook=\"wh_abc\"}\n\nnext":   "next",
		"no directive here":                         "no directive here",
	} {
		if got := withoutVisualDirectiveLines(in); got != want {
			t.Errorf("withoutVisualDirectiveLines(%q) = %q, want %q", in, got, want)
		}
	}
}
