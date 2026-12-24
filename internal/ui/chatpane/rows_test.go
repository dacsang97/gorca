package chatpane

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func turnDone(id string, seq int) obj {
	return row(id, seq, obj{"kind": "turn", "turnId": id, "state": "completed", "outcome": "success", "durationMs": 3000})
}

func shows(tester *ui.Tester, label string) bool {
	_, ok := tester.Find(label)
	return ok
}

// drawn reports whether the frame paints anything in box.
func drawn(t *testing.T, tester *ui.Tester, box ui.Rect) bool {
	t.Helper()
	img := tester.Image()
	x0, y0, x1, y1 := int(box.X), int(box.Y), int(box.X+box.W), int(box.Y+box.H)
	if size := img.Bounds().Size(); x0 < 0 || y0 < 0 || x1 <= x0 || y1 <= y0 || x1 > size.X || y1 > size.Y {
		t.Fatalf("no box to look at in the frame: %+v", box)
	}
	first := img.RGBAAt(x0, y0)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if img.RGBAAt(x, y) != first {
				return true
			}
		}
	}
	return false
}

func TestCopyPutsTheMessageOnTheClipboardAndSaysSo(t *testing.T) {
	const asked, reply = "Fix the retry loop", "Use **backoff** here."
	for _, tc := range []struct {
		name, want string
		rows       []obj
	}{
		{"reply", reply, []obj{turnDone("turn-1", 1), row("a1", 2, assistantMsg(reply, false), inTurn("turn-1"))}},
		{"user message", asked, []obj{row("u1", 1, userMsg(asked), inTurn("turn-1")), turnDone("turn-1", 2)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newChat(t, snapshot(t, false, nil, tc.rows...))
			tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 520)
			tester.Frame()
			if err := tester.Click("Copy message"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if got := tester.Clipboard(); got != tc.want {
				t.Fatalf("clipboard = %q, want %q", got, tc.want)
			}
			if !shows(tester, "Copied") || shows(tester, "Copy message") {
				t.Fatalf("the copy is not confirmed: %v", tester.Texts())
			}
			tester.Advance(copiedFor + 100*time.Millisecond)
			tester.Frame()
			if shows(tester, "Copied") || !shows(tester, "Copy message") {
				t.Fatalf("the confirmation stays: %v", tester.Texts())
			}
		})
	}
}

// The actions of an older reply show under the pointer without moving a
// row; those of the latest always show.
func TestMessageActionsShowOnHoverWithoutMovingRows(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil,
		turnDone("turn-1", 1),
		row("a1", 2, assistantMsg("First answer.", false), inTurn("turn-1")),
		row("u2", 3, userMsg("Second question"), inTurn("turn-2")),
		turnDone("turn-2", 4),
		row("a2", 5, assistantMsg("Second answer.", false), inTurn("turn-2")),
	))
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 520)
	tester.Frame()
	labels := []string{"First answer.", "Copy message", "Scroll this message to top", "Second question", "Second answer.", "Message"}
	place := func() []ui.Rect {
		t.Helper()
		rects := make([]ui.Rect, len(labels))
		for i, label := range labels {
			rect, ok := tester.Find(label)
			if !ok {
				t.Fatalf("%q is not shown: %v", label, tester.Texts())
			}
			rects[i] = rect
		}
		return rects
	}
	hidden := place()
	// The first Copy belongs to the older reply; the latest reply's row
	// is the one under the last answer.
	older := hidden[1]
	latest := ui.Rect{X: hidden[4].X, Y: hidden[4].Y + hidden[4].H + 4, W: 60, H: 24}
	if drawn(t, tester, older) {
		t.Fatal("an older reply shows its actions without the pointer")
	}
	if !drawn(t, tester, latest) {
		t.Fatal("the latest reply does not show its actions")
	}

	tester.MoveTo(ui.Point{X: hidden[0].X + 10, Y: hidden[0].Y + hidden[0].H/2})
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	if shown := place(); !slices.Equal(hidden, shown) {
		t.Fatalf("showing the actions moved the layout:\n hidden %+v\n shown  %+v", hidden, shown)
	}
	if !drawn(t, tester, older) {
		t.Fatal("the reply under the pointer does not show its actions")
	}
	savePNG(t, "chat-actions-hover-dark", tester)

	tester.MoveTo(ui.Point{X: hidden[5].X + 10, Y: hidden[5].Y + hidden[5].H/2})
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	if drawn(t, tester, older) {
		t.Fatal("the actions stay once the pointer left")
	}
}

// A prompt asked to be shown comes into view, whether its row is there already or arrives later.
func TestRevealItemBringsThePromptIntoView(t *testing.T) {
	long := strings.Repeat("A line of the answer.\n\n", 60)
	ask := row("p1", 3, obj{"kind": "approval", "title": "Run the audit?", "toolName": "bash", "options": []obj{{"id": "allow", "label": "Allow once", "intent": "allow_once"}}}, inTurn("turn-1"))
	rows := []obj{
		row("u1", 1, userMsg("Audit"), inTurn("turn-1")),
		row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running"}),
		ask,
		row("a1", 4, assistantMsg(long, false), inTurn("turn-1")),
	}
	inView := func(tester *ui.Tester) bool {
		settle(tester)
		at, ok := tester.Find("Run the audit?")
		return ok && at.Y >= 0 && at.Y+at.H <= 520
	}
	s := newChat(t, snapshot(t, true, nil, rows...))
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 520)
	if inView(tester) {
		t.Fatal("the prompt is in view before it is asked for")
	}
	s.RevealItem("p1")
	if !inView(tester) {
		t.Fatal("the prompt of an open chat is not in view")
	}

	late := newChat(t, nil)
	late.RevealItem("p1")
	tester = pane(t, late, &Callbacks{Palette: theme.Dark}, 720, 520)
	settle(tester)
	if !late.feed(snapshot(t, true, nil, rows...)).fits {
		t.Fatal("the snapshot did not fit")
	}
	if !inView(tester) {
		t.Fatal("the prompt of a chat still loading is not in view")
	}
}

func TestScrollToTopBringsTheReplyToTheTopOfTheChat(t *testing.T) {
	long := strings.Repeat("A line of the answer.\n\n", 40)
	s := newChat(t, snapshot(t, false, nil,
		row("u1", 1, userMsg("Explain"), inTurn("turn-1")),
		turnDone("turn-1", 2),
		row("a1", 3, assistantMsg("The answer starts here.\n\n"+long, false), inTurn("turn-1")),
	))
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 520)
	tester.Frame()
	tester.Frame()
	if top, _ := tester.Find("The answer starts here."); top.Y+top.H > 0 {
		t.Fatalf("the reply's start is in view before scrolling: %+v", top)
	}
	if err := tester.Click("Scroll this message to top"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	tester.Frame()
	top, ok := tester.Find("The answer starts here.")
	if !ok || top.H <= 0 || top.Y < 0 || top.Y > 40 {
		t.Fatalf("the reply's start is at %+v (found=%v), want it at the top", top, ok)
	}
}

// The second press of a double click on Send lands on the Stop it became.
func TestDoubleClickOnSendDoesNotStopTheTurn(t *testing.T) {
	s := newChat(t, snapshot(t, true, nil,
		row("u1", 1, userMsg("Go"), inTurn("turn-1")),
		row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running"}),
	))
	stops := 0
	var sent []string
	cb := &Callbacks{
		Palette: theme.Dark,
		OnStop:  func(string) { stops++ },
		OnSend:  func(_, _, text string, _ []PendingAttachment) { sent = append(sent, text) },
	}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	if err := tester.Click("Message"); err != nil {
		t.Fatal(err)
	}
	tester.Type("and then lint")
	tester.Frame()
	send, ok := tester.Find("Send")
	if !ok {
		t.Fatalf("no Send over a message: %v", tester.Texts())
	}
	x, y := send.X+send.W/2, send.Y+send.H/2
	tester.ClickAt(ui.Point{X: x, Y: y})
	tester.ClickCount(ui.Point{X: x, Y: y}, 2)
	tester.Frame()
	if !slices.Equal(sent, []string{"and then lint"}) || stops != 0 {
		t.Fatalf("double click: sent %v, %d stops", sent, stops)
	}
	if !shows(tester, "Stop") {
		t.Fatalf("no Stop once the message went: %v", tester.Texts())
	}
	if !tester.Focused("Message") {
		t.Fatal("pressing Send took the focus from the message field")
	}

	// A press of its own, later, stops.
	tester.Advance(2 * time.Second)
	tester.ClickAt(ui.Point{X: x, Y: y})
	tester.Frame()
	if stops != 1 {
		t.Fatalf("a later click on Stop: %d stops", stops)
	}
}

func TestSettledTurnSaysHowItEnded(t *testing.T) {
	for _, tc := range []struct {
		body obj
		want string
	}{
		{obj{"state": "completed", "outcome": "success", "durationMs": 65000}, "Worked for 1m 05s"},
		{obj{"state": "completed", "outcome": "cancellation", "durationMs": 4000}, "Interrupted after 4s"},
		{obj{"state": "interrupted", "durationMs": 9000}, "Interrupted after 9s"},
		{obj{"state": "completed", "outcome": "failure", "startedAt": 1000, "completedAt": 4000}, "Failed after 3s"},
		{obj{"state": "completed", "outcome": "failure"}, "Failed"},
	} {
		tc.body["kind"], tc.body["turnId"] = "turn", "turn-1"
		s := newChat(t, snapshot(t, false, nil,
			row("u1", 1, userMsg("Go"), inTurn("turn-1")),
			row("turn-1", 2, tc.body),
		))
		tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 520)
		tester.Frame()
		if !shows(tester, tc.want) {
			t.Errorf("turn %v: no %q in %v", tc.body, tc.want, tester.Texts())
		}
	}
}

func TestApprovalAnswersToEnterAndEscape(t *testing.T) {
	type answer struct{ item, option string }
	open := func(t *testing.T) (s *SessionState, tester *ui.Tester, answers *[]answer, dismissed *[]string, stops *int) {
		t.Helper()
		s = approvalChat(t)
		answers, dismissed, stops = new([]answer), new([]string), new(int)
		cb := &Callbacks{
			Palette:         theme.Dark,
			OnStop:          func(string) { *stops++ },
			OnApprove:       func(_, itemID string, _ int, optionID string) { *answers = append(*answers, answer{itemID, optionID}) },
			OnDismissPrompt: func(_, itemID string, _ int) { *dismissed = append(*dismissed, itemID) },
		}
		tester = pane(t, s, cb, 720, 520)
		tester.Frame()
		return s, tester, answers, dismissed, stops
	}
	resolve := func(s *SessionState, state string) {
		s.feed(batch(t, testEpoch, true, row("ap1", 3, obj{
			"kind": "approval", "title": "Run a command?", "toolName": "Bash",
			"options":    []obj{{"id": "opt-allow", "label": "Allow once", "intent": "allow_once"}, {"id": "opt-deny", "label": "Deny", "intent": "reject_once"}},
			"resolution": obj{"state": state, "selectedOptionId": "opt-allow"},
		}, inTurn("turn-1"), revision(8))))
	}

	t.Run("enter", func(t *testing.T) {
		s, tester, answers, dismissed, _ := open(t)
		if !tester.Focused("Allow once") {
			t.Fatal("the approval's first option does not have the focus as it appears")
		}
		tester.Key(0, ui.KeyEnter)
		tester.Frame()
		if !slices.Equal(*answers, []answer{{"ap1", "opt-allow"}}) || len(*dismissed) != 0 {
			t.Fatalf("Enter: answers %+v, dismissed %v", *answers, *dismissed)
		}
		// Answered, the approval hands the keys on to the composer.
		resolve(s, "resolved")
		tester.Frame()
		tester.Frame()
		if !tester.Focused("Message") {
			t.Fatal("the focus did not go on to the composer once the approval was answered")
		}
	})

	t.Run("enter from the card", func(t *testing.T) {
		_, tester, answers, _, _ := open(t)
		// The command's text takes the focus from a click; Enter still
		// gives the first option.
		if err := tester.Click("rm -rf ./build"); err != nil {
			t.Fatal(err)
		}
		tester.Key(0, ui.KeyEnter)
		tester.Frame()
		if !slices.Equal(*answers, []answer{{"ap1", "opt-allow"}}) {
			t.Fatalf("Enter with the focus in the card: %+v", *answers)
		}
	})

	t.Run("escape", func(t *testing.T) {
		_, tester, answers, dismissed, stops := open(t)
		tester.Key(0, ui.KeyEscape)
		tester.Frame()
		if !slices.Equal(*dismissed, []string{"ap1"}) || len(*answers) != 0 {
			t.Fatalf("Escape: dismissed %v, answers %+v", *dismissed, *answers)
		}
		if *stops != 0 {
			t.Fatalf("Escape on the approval stopped the agent %d times", *stops)
		}
	})

	t.Run("a draft keeps the keys", func(t *testing.T) {
		s := newChat(t, snapshot(t, true, nil,
			row("u1", 1, userMsg("Clean up"), inTurn("turn-1")),
			row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running"}),
		))
		var answers []string
		cb := &Callbacks{Palette: theme.Dark, OnApprove: func(_, _ string, _ int, optionID string) { answers = append(answers, optionID) }}
		tester := pane(t, s, cb, 720, 520)
		tester.Frame()
		if err := tester.Click("Message"); err != nil {
			t.Fatal(err)
		}
		tester.Type("and also")
		tester.Frame()
		resolve(s, "pending")
		tester.Frame()
		tester.Frame()
		if !shows(tester, "Allow once") || !tester.Focused("Message") {
			t.Fatalf("an approval took the focus from a message being written: %v", tester.Texts())
		}
		tester.Type(" lint")
		tester.Frame()
		if s.composer.String() != "and also lint" || len(answers) != 0 {
			t.Fatalf("typing on: composer %q, answers %v", s.composer.String(), answers)
		}
	})
}

func TestLongUserMessageFoldsAndUnfolds(t *testing.T) {
	var long strings.Builder
	for range 30 {
		long.WriteString("One more line of a long request.\n")
	}
	text := strings.TrimSpace(long.String())
	s := newChat(t, snapshot(t, false, nil,
		row("u0", 1, userMsg("A short one"), inTurn("turn-1")),
		row("u1", 2, userMsg(text), inTurn("turn-1")),
	))
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 900)
	tester.Frame()
	tester.Frame()
	// shownHeight is how far the fold's button is below the message's start.
	shownHeight := func(button string) float32 {
		t.Helper()
		msg, ok := tester.Find(text)
		btn, found := tester.Find(button)
		if !ok || !found {
			t.Fatalf("no message under %q: %v", button, tester.Texts())
		}
		return btn.Y - msg.Y
	}
	folded := shownHeight("Show full message")
	if folded > userFoldHeight+16 {
		t.Fatalf("a folded message shows %v of itself, more than %v", folded, userFoldHeight)
	}
	savePNG(t, "chat-user-fold-dark", tester)
	if err := tester.Click("Show full message"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	tester.Frame()
	if shows(tester, "Show full message") {
		t.Fatalf("an unfolded message still offers to unfold: %v", tester.Texts())
	}
	if whole := shownHeight("Show less"); whole < 2*userFoldHeight {
		t.Fatalf("an unfolded message shows %v of itself, folded %v", whole, folded)
	}
	if err := tester.Click("Show less"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	tester.Frame()
	if again := shownHeight("Show full message"); again != folded {
		t.Fatalf("folded again, the message shows %v of itself, at first %v", again, folded)
	}

	// Long by its letters alone, a message that fits is left whole.
	fits := newChat(t, snapshot(t, false, nil, row("u1", 1, userMsg(strings.Repeat("word ", 122)), inTurn("turn-1"))))
	tester = pane(t, fits, &Callbacks{Palette: theme.Dark}, 1200, 900)
	tester.Frame()
	tester.Frame()
	if shows(tester, "Show full message") || shows(tester, "Show less") {
		t.Fatalf("a message that fits folds: %v", tester.Texts())
	}
}

func TestJumpToLatestShowsOnlyFarFromTheEnd(t *testing.T) {
	rows := make([]obj, 0, 40)
	for i := range 40 {
		rows = append(rows, row("m"+string(rune('A'+i)), 100+i, assistantMsg(strings.Repeat("line of the reply\n\n", 3), false)))
	}
	s := newChat(t, snapshot(t, false, nil, rows...))
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 520)
	tester.Frame()
	tester.Frame()
	settle := func() {
		tester.Advance(400 * time.Millisecond)
		tester.Frame()
		tester.Frame()
	}
	if shows(tester, "Jump to latest") {
		t.Fatal("the jump button shows at the end of the chat")
	}
	tester.Scroll(ui.Point{X: 300, Y: 200}, 0, -(jumpAfter - 8))
	settle()
	if shows(tester, "Jump to latest") {
		t.Fatalf("the jump button shows %d from the end, within %d", jumpAfter-8, jumpAfter)
	}
	tester.Scroll(ui.Point{X: 300, Y: 200}, 0, -16)
	settle()
	if !shows(tester, "Jump to latest") {
		t.Fatalf("no jump button %d from the end, past %d", jumpAfter+8, jumpAfter)
	}
	savePNG(t, "chat-jump-dark", tester)
	if err := tester.Click("Jump to latest"); err != nil {
		t.Fatal(err)
	}
	settle()
	if shows(tester, "Jump to latest") || !s.list.AtEnd() {
		t.Fatalf("after the jump: button shows=%v, at end=%v", shows(tester, "Jump to latest"), s.list.AtEnd())
	}
}

func TestFilesDroppedAnywhereOnThePaneAttach(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil, row("u1", 1, userMsg("Go"), inTurn("turn-1"))))
	s.SetOptions(chatOptions())
	s.Rev.Touch()
	tester := pane(t, s, &Callbacks{Palette: theme.Light}, 720, 520)
	tester.Frame()
	const title = "Drop to attach to this chat"
	if shows(tester, title) {
		t.Fatal("the drop target shows with nothing dragged")
	}
	// Over the timeline, far from the composer.
	if !tester.DragFiles(ui.Point{X: 360, Y: 120}) {
		t.Fatal("the pane does not take files dragged over its timeline")
	}
	tester.Frame()
	if !shows(tester, title) || !shows(tester, "Files are added to your message as paths the agent can read.") {
		t.Fatalf("no drop target while files are over the pane: %v", tester.Texts())
	}
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	savePNG(t, "chat-drop-light", tester)
	if !tester.DropFiles(ui.Point{X: 360, Y: 120}, "/tmp/shots/before.png") {
		t.Fatal("the pane did not take a file dropped on its timeline")
	}
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("before.png") || shows(tester, title) {
		t.Fatalf("after the drop: %v", tester.Texts())
	}
}

func TestMessageTimeTellsTheDayOnlyWhenItIsNotToday(t *testing.T) {
	now := time.Date(2026, time.December, 19, 10, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, time.December, 19, 9, 37, 0, 0, time.UTC), "9:37 AM"},
		{time.Date(2026, time.December, 19, 0, 0, 0, 0, time.UTC), "12:00 AM"},
		{time.Date(2026, time.December, 18, 23, 59, 0, 0, time.UTC), "Yesterday 11:59 PM"},
		{time.Date(2026, time.December, 10, 9, 37, 0, 0, time.UTC), "Dec 10, 9:37 AM"},
		{time.Date(2025, time.December, 31, 18, 5, 0, 0, time.UTC), "Dec 31, 2025, 6:05 PM"},
	} {
		if got := messageTime(tc.at, now); got != tc.want {
			t.Errorf("messageTime(%v) = %q, want %q", tc.at, got, tc.want)
		}
	}
}
