package chatpane

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// checkReactive fails for what a view may not do: read state outside a
// binding, write a signal while it is made, or follow nothing in an effect.
func checkReactive(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if at := tester.Untracked(); len(at) > 0 {
		t.Errorf("untracked reads: %v", at)
	}
	if at := tester.OwnedWrites(); len(at) > 0 {
		t.Errorf("writes in views: %v", at)
	}
	if at := tester.StaticEffects(); len(at) > 0 {
		t.Errorf("effects that follow nothing: %v", at)
	}
}

// longChat is a chat of n settled rows and a reply being written under them.
func longChat(t *testing.T, n int) *SessionState {
	t.Helper()
	rows := []obj{row("turn-0", 1, obj{"kind": "turn", "turnId": "turn-0", "state": "completed", "outcome": "success", "durationMs": 1000})}
	for i := range n {
		seq, id := 2+i, fmt.Sprintf("m%d", i)
		switch i % 4 {
		case 0:
			rows = append(rows, row(id, seq, userMsg(fmt.Sprintf("Question %d", i))))
		case 1:
			rows = append(rows, row(id, seq, tool("Bash", obj{"command": fmt.Sprintf("echo %d", i)}, "completed", "done")))
		default:
			rows = append(rows, row(id, seq, assistantMsg(fmt.Sprintf("Answer %d with **some** words and `code`.", i), false)))
		}
	}
	rows = append(rows,
		row("last-turn", n+10, obj{"kind": "turn", "turnId": "last-turn", "state": "running"}),
		row("live", n+11, assistantMsg("Writing", true), inTurn("last-turn")))
	return newChat(t, snapshot(t, true, nil, rows...))
}

// since is the work done between two counts.
func since(now, before ui.Stats) ui.Stats {
	return ui.Stats{
		Frames: now.Frames - before.Frames, Made: now.Made - before.Made, Measured: now.Measured - before.Measured,
		Arranged: now.Arranged - before.Arranged, Shaped: now.Shaped - before.Shaped, Painted: now.Painted - before.Painted,
		Bindings: now.Bindings - before.Bindings,
	}
}

func settled(tester *ui.Tester) {
	tester.Frame()
	tester.Advance(3 * time.Second)
	tester.Frame()
}

func TestAStreamingReplyUpdatesOnlyItsOwnRow(t *testing.T) {
	const words = 40
	s := longChat(t, 200)
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 600)
	settled(tester)
	if shown := len(s.tl.rows); shown < 200 {
		t.Fatalf("%d rows", shown)
	}
	stream := func(from, to int) ui.Stats {
		before := tester.Stats()
		for i := from; i < to; i++ {
			it := row("live", 211, assistantMsg("Writing"+strings.Repeat(" more", i+1), true), inTurn("last-turn"), revision(i+2))
			if !s.feed(batch(t, testEpoch, true, it)).fits {
				t.Fatalf("frame %d did not fit", i)
			}
			tester.Frame()
		}
		return since(tester.Stats(), before)
	}
	spent := stream(0, words)
	t.Logf("%d frames of a streaming reply: %+v", words, spent)
	if spent.Measured > 20*words {
		t.Errorf("%d nodes measured for %d words", spent.Measured, words)
	}
	if spent.Made > 2*words {
		t.Errorf("%d nodes made for %d words", spent.Made, words)
	}
	if spent.Shaped > 4*words {
		t.Errorf("%d texts shaped for %d words: rows that did not change were shaped again", spent.Shaped, words)
	}
	settled(tester)
	if !tester.HasText("Writing more more") {
		t.Fatalf("the reply did not grow: %v", tester.Texts())
	}
	checkReactive(t, tester)
}

func TestAnUnrelatedTouchMakesNothing(t *testing.T) {
	s := conversation(t, clock().UnixMilli())
	s.SetOptions(chatOptions())
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 900, 1900)
	settled(tester)
	before := tester.Stats()
	s.Rev.Touch()
	tester.Frame()
	if spent := since(tester.Stats(), before); spent.Made != 0 || spent.Shaped != 0 {
		t.Fatalf("a touch that changed nothing cost %+v", spent)
	}
	checkReactive(t, tester)
}

func TestChangingOneRowLeavesTheOthers(t *testing.T) {
	s := newChat(t, snapshot(t, true, nil,
		row("u1", 1, userMsg("Go"), inTurn("turn-1")),
		row("a1", 2, assistantMsg("First answer.", false), inTurn("turn-1")),
		row("t1", 3, tool("Bash", obj{"command": "make"}, "running", ""), inTurn("turn-1")),
		row("a2", 4, assistantMsg("Second answer.", false), inTurn("turn-1")),
		row("turn-1", 5, obj{"kind": "turn", "turnId": "turn-1", "state": "running"}),
	))
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 520)
	settled(tester)
	boxes := func() []ui.Rect {
		var out []ui.Rect
		for _, text := range []string{"Go", "First answer.", "Second answer."} {
			at, ok := tester.Find(text)
			if !ok {
				t.Fatalf("no %q: %v", text, tester.Texts())
			}
			out = append(out, at)
		}
		return out
	}
	was, before := boxes(), tester.Stats()
	s.feed(batch(t, testEpoch, true, row("t1", 3, tool("Bash", obj{"command": "make"}, "failed", ""), inTurn("turn-1"), revision(2))))
	tester.Frame()
	spent := since(tester.Stats(), before)
	if !tester.HasText("make, failed") {
		t.Fatalf("the row does not show its change: %v", tester.Texts())
	}
	// Its mark alone is another thing now.
	if spent.Made > 3 {
		t.Fatalf("one row's change made %d nodes", spent.Made)
	}
	if now := boxes(); !slices.Equal(was, now) {
		t.Fatalf("the other rows moved: %v, now %v", was, now)
	}
}

// remounted is a window that shows s while on holds.
func remounted(s *SessionState, on *ui.Signal[bool], w, h float32) *ui.Tester {
	return ui.NewTester(func() {
		ui.Current().SetTheme(theme.Dark.UITheme())
		ui.Show(on, func() { Render(s, Callbacks{Palette: theme.Dark}) })
	}, w, h)
}

func TestAChatShownAgainIsAsItWasLeft(t *testing.T) {
	s := longChat(t, 200)
	on := ui.NewSignal(true)
	tester := remounted(s, on, 720, 600)
	settled(tester)
	if err := tester.Click("Message"); err != nil {
		t.Fatal(err)
	}
	tester.Type("half a thought")
	tester.Scroll(ui.Point{X: 300, Y: 200}, 0, -3000)
	settled(tester)
	first, _ := s.list.Visible()
	if first == 0 || s.list.AtEnd() {
		t.Fatalf("scrolled to row %d, at end %v", first, s.list.AtEnd())
	}
	command := ""
	for _, it := range s.tl.rows[first+1:] {
		if it.Body.Kind == "tool-call" {
			command = s.derive(it).tool.target
			break
		}
	}
	if err := tester.Click("Ran " + command); err != nil {
		t.Fatal(err)
	}
	settled(tester)
	anchor, ok := tester.Find("Ran " + command)
	if !ok || !tester.HasText("Output") {
		t.Fatalf("the card did not open: %v", tester.Texts())
	}

	for _, grown := range []bool{false, true} {
		on.Set(false)
		settled(tester)
		if s.list != nil || tester.HasText("Output") {
			t.Fatal("the pane still shows")
		}
		if grown {
			// The reply went on while the chat was out of view.
			s.feed(batch(t, testEpoch, true, row("live", 211, assistantMsg("Writing"+strings.Repeat("\n\nmore", 30), true), inTurn("last-turn"), revision(2))))
		}
		on.Set(true)
		settled(tester)
		now, _ := tester.Find("Ran " + command)
		if d := now.Y - anchor.Y; d < -1 || d > 1 {
			t.Errorf("shown again (grown=%v), the card is at %v, was at %v", grown, now, anchor)
		}
		if !tester.HasText("Output") {
			t.Errorf("the open card is folded: %v", tester.Texts())
		}
		if field, _ := tester.AccessNamed("Message"); s.composer.String() != "half a thought" || field.Value != "half a thought" {
			t.Errorf("the draft is %q, shown as %q", s.composer.String(), field.Value)
		}
	}
	checkReactive(t, tester)

	// A chat left at its end opens at its end, however it grew.
	s.list.ScrollToEnd()
	settled(tester)
	on.Set(false)
	settled(tester)
	s.feed(batch(t, testEpoch, true, row("live", 211, assistantMsg("Writing"+strings.Repeat("\n\nlater", 60), true), inTurn("last-turn"), revision(3))))
	on.Set(true)
	settled(tester)
	if !s.list.AtEnd() {
		first, last := s.list.Visible()
		t.Errorf("a chat left at its end opens at rows %d to %d of %d", first, last, len(s.tl.rows))
	}
}

func TestOlderRowsReadWhileAwayKeepTheRowBeingRead(t *testing.T) {
	s := longChat(t, 200)
	on := ui.NewSignal(true)
	tester := remounted(s, on, 720, 600)
	settled(tester)
	tester.Scroll(ui.Point{X: 300, Y: 200}, 0, -3000)
	settled(tester)
	first, _ := s.list.Visible()
	reading := s.tl.ids[first]
	on.Set(false)
	settled(tester)

	page := orcarpc.ChatPage{Epoch: testEpoch}
	for i := range 12 {
		var it orcarpc.ChatItem
		if err := json.Unmarshal(raw(t, row(fmt.Sprintf("old%d", i), i-100, assistantMsg("An older answer.", false))), &it); err != nil {
			t.Fatal(err)
		}
		page.Items = append(page.Items, it)
	}
	s.OlderLoaded(&page, "")
	s.Rev.Touch()
	on.Set(true)
	settled(tester)
	if first, _ = s.list.Visible(); s.tl.ids[first] != reading {
		t.Fatalf("opens at %q, was at %q", s.tl.ids[first], reading)
	}
	if len(s.tl.ids) < 212 {
		t.Fatalf("%d rows after the older ones came", len(s.tl.ids))
	}
	checkReactive(t, tester)
}

func TestARefusedApprovalIsAnsweredAgainFromTheKeyboard(t *testing.T) {
	s := approvalChat(t)
	answers := 0
	cb := &Callbacks{Palette: theme.Dark, OnApprove: func(string, string, int, string) { answers++ }}
	tester := pane(t, s, cb, 720, 520)
	settled(tester)
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if answers != 1 {
		t.Fatalf("Enter answered %d times", answers)
	}
	tester.Key(0, ui.KeyEnter)
	if answers != 1 {
		t.Fatal("Enter answered again before the host did")
	}
	s.PromptAnswered("ap1", "the host is busy")
	s.Rev.Touch()
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	if answers != 2 {
		t.Fatalf("after a refusal Enter answered %d times in all, want 2", answers)
	}
}

func TestEnterInAnUnfinishedCompositionDoesNotSend(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil))
	var sent []string
	cb := &Callbacks{Palette: theme.Dark, OnSend: func(_, _, text string, _ []PendingAttachment) { sent = append(sent, text) }}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	if err := tester.Click("Message"); err != nil {
		t.Fatal(err)
	}
	tester.Compose("にほん", 3)
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if len(sent) != 0 {
		t.Fatalf("sent %q while composing", sent)
	}
	tester.Compose("", 0)
	tester.Type("日本")
	tester.Key(0, ui.KeyEnter)
	if !slices.Equal(sent, []string{"日本"}) {
		t.Fatalf("sent %q", sent)
	}
}

func TestTheGlyphOfAWrappedNoticeIsOnItsFirstLine(t *testing.T) {
	var glyph ui.Element
	tester := ui.NewTester(func() {
		ui.Row().Style(style.Width(200), style.Align(style.Start)).Children(func() {
			glyph = leadGlyph(icons.CircleX, rowGlyph, 2, theme.Dark.Danger)
			ui.Text("The test run failed: go test exited with status 1.").Style(style.Grow(1), style.MinWidth(0))
		})
	}, 300, 200)
	tester.Frame()
	if at := glyph.Bounds(); at.Y != 2 {
		t.Fatalf("the glyph is at %v", at)
	}
}
