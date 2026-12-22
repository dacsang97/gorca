package chatpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func kickoffMsg() obj {
	return obj{"kind": "message", "role": "user", "origin": "bot-created", "blocks": text("Orca: you were just created.")}
}

// A new bot's Home shows its setup while Orca's kickoff runs, gives way the moment the bot speaks,
// and offers Try again once the turn ends without a word.
func TestBotFirstScreenFollowsTheKickoffTurn(t *testing.T) {
	s := newChat(t, snapshot(t, true, nil, row("k", 1, kickoffMsg())))
	retried := ""
	cb := Callbacks{Palette: theme.Light, BotName: rx.Const("Scout"), OnRetryKickoff: func(sid string) { retried = sid }}
	tt := pane(t, s, &cb, 420, 620)
	tt.Frame()
	if !tt.HasText("Scout") || !tt.HasText("Create bot") || !tt.HasText("First message") || tt.HasText("Try again") {
		t.Fatal(tt.Texts())
	}

	s.feed(batch(t, testEpoch, false, row("w", 2, obj{"kind": "status", "tone": "error", "text": "Agent exited before replying"})))
	tt.Frame()
	if !tt.HasText("Couldn’t finish setting up") || !tt.HasText("Agent exited before replying") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("Try again"); err != nil || retried != s.SessionID {
		t.Fatal(err, retried, tt.Texts())
	}

	s.feed(batch(t, testEpoch, false, row("a", 3, assistantMsg("Hi, I'm Scout.", false))))
	tt.Frame()
	if tt.HasText("Create bot") || !tt.HasText("Hi, I'm Scout.") {
		t.Fatal(tt.Texts())
	}
}

func TestKickoffScreenEndsWhenTheOwnerWrites(t *testing.T) {
	s := newChat(t, snapshot(t, true, nil, row("k", 1, kickoffMsg()), row("u", 2, userMsg("hello?"))))
	s.sync(false)
	if len(s.tl.rows) != 2 {
		t.Fatalf("rows: %d", len(s.tl.rows))
	}
	if _, ok := kickoffScreen(s.tl.rows, true); ok {
		t.Fatal("the owner's message must end the first screen")
	}
	s = newChat(t, snapshot(t, true, nil, row("k", 1, kickoffMsg()), row("t", 2, tool("Read", obj{"path": "README.md"}, "running", ""))))
	s.sync(false)
	fs, ok := kickoffScreen(s.tl.rows, true)
	if !ok || !fs.started || fs.failed {
		t.Fatalf("a tool call means the agent is up: %+v %v", fs, ok)
	}
}
