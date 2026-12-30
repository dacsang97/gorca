package chatpane

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func rowIDs(rows []*orcarpc.ChatItem) []string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ItemID
	}
	return ids
}

func TestStreamedReplyShowsItsWholeText(t *testing.T) {
	s := newChat(t, snapshot(t, true, nil,
		row("u1", 1, userMsg("Fix the bug"), inTurn("turn-1")),
		row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running"}),
		row("a1", 3, assistantMsg("Looking into ", true), inTurn("turn-1")),
	))
	grow := func(rev, from int, more string) {
		t.Helper()
		it := row("a1", 3, assistantMsg("", true), inTurn("turn-1"), revision(rev))
		it["textAppend"] = obj{"from": from, "text": more}
		if !s.feed(batch(t, testEpoch, true, it)).fits {
			t.Fatalf("append at %d did not fit", from)
		}
	}
	grow(2, 13, "it now")
	grow(3, 19, "… done ✅")

	cb := &Callbacks{Palette: theme.Dark}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	tester.Advance(3 * time.Second)
	tester.Frame()
	const want = "Looking into it now… done ✅"
	if !tester.HasText(want) {
		t.Fatalf("pane does not show %q: %v", want, tester.Texts())
	}

	done := row("a1", 3, assistantMsg(want+" All green.", false), inTurn("turn-1"), revision(4))
	turn := row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "completed", "outcome": "success", "durationMs": 65000}, revision(2))
	if res := s.feed(batch(t, testEpoch, false, done, turn)); !res.fits || !res.settled {
		t.Fatalf("closing batch: %+v", res)
	}
	tester.Frame()
	tester.Advance(3 * time.Second)
	tester.Frame()
	for _, text := range []string{want + " All green.", "Worked for 1m 05s"} {
		if !tester.HasText(text) {
			t.Fatalf("finished turn lacks %q: %v", text, tester.Texts())
		}
	}
	if tester.HasText("Stop") {
		t.Fatal("Stop still shows after the turn ended")
	}
}

func TestSendFailurePutsTheMessageBack(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil))
	var sent, ids []string
	cb := &Callbacks{Palette: theme.Dark, OnSend: func(_, id, text string, _ []PendingAttachment) {
		sent, ids = append(sent, text), append(ids, id)
	}}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	if err := tester.Click("Message"); err != nil {
		t.Fatal(err)
	}
	tester.Type("fix the")
	tester.Key(ui.Shift, ui.KeyEnter)
	tester.Type("tests")
	tester.Frame()
	if len(sent) != 0 || s.composer.String() != "fix the\ntests" {
		t.Fatalf("Shift+Enter: sent %v, composer %q", sent, s.composer.String())
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if !slices.Equal(sent, []string{"fix the\ntests"}) || s.composer.String() != "" {
		t.Fatalf("Enter: sent %v, composer %q", sent, s.composer.String())
	}

	// A second Enter cannot send while the first message is on its way.
	tester.Type("next")
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if len(sent) != 1 || s.composer.String() != "next" {
		t.Fatalf("send in flight: sent %v, composer %q", sent, s.composer.String())
	}

	const reason = "Message not sent: the chat is restarting"
	s.SendReplied(&orcarpc.RPCError{Code: "agent_session_conflict", Message: "the chat is restarting"})
	s.Rev.Touch()
	tester.Frame()
	if got := s.composer.String(); got != "fix the\ntests\nnext" {
		t.Fatalf("composer after the failure = %q", got)
	}
	if !tester.HasText(reason) {
		t.Fatalf("failure is not shown: %v", tester.Texts())
	}
	tester.Type("!")
	tester.Frame()
	if tester.HasText(reason) {
		t.Fatal("failure still shows after the message was edited")
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if len(sent) != 2 || !strings.HasSuffix(sent[1], "!") {
		t.Fatalf("resend: %v", sent)
	}
	if ids[0] == "" || ids[0] == ids[1] {
		t.Fatalf("each send needs an id of its own: %v", ids)
	}
	s.SendReplied(nil)
	s.Rev.Touch()
	tester.Frame()
	if s.composer.String() != "" || tester.HasText("Sending") {
		t.Fatalf("after the host took the message: composer %q, %v", s.composer.String(), tester.Texts())
	}
}

// sendFromComposer types text into the composer of a new chat, sends it
// and returns the id it went out under.
func sendFromComposer(t *testing.T, text string) (s *SessionState, tester *ui.Tester, id string) {
	t.Helper()
	s = newChat(t, snapshot(t, true, nil,
		row("u0", 1, userMsg("Earlier"), inTurn("turn-1")),
		row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running"}),
	))
	cb := &Callbacks{Palette: theme.Dark, OnSend: func(_, messageID, _ string, _ []PendingAttachment) { id = messageID }}
	tester = pane(t, s, cb, 720, 520)
	tester.Frame()
	if err := tester.Click("Message"); err != nil {
		t.Fatal(err)
	}
	tester.Type(text)
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if id == "" || s.composer.String() != "" {
		t.Fatalf("send: id %q, composer %q", id, s.composer.String())
	}
	return s, tester, id
}

func TestSendWithoutAnAnswerIsPutBackUnconfirmedUntilTheChatShowsIt(t *testing.T) {
	landsAsRow := func(s *SessionState, id string) {
		s.feed(batch(t, testEpoch, true, row(id, 3, userMsg("ship it"), inTurn("turn-2"))))
	}
	landsAsQueued := func(s *SessionState, id string) {
		var frame obj
		if err := json.Unmarshal(batch(t, testEpoch, true), &frame); err != nil {
			t.Fatal(err)
		}
		frame["queuedMessages"] = []obj{queuedMsg(id, 0, "ship it")}
		s.feed(raw(t, frame))
	}

	for name, lands := range map[string]func(*SessionState, string){"row": landsAsRow, "waiting entry": landsAsQueued} {
		t.Run("taken back when the chat shows it as a "+name, func(t *testing.T) {
			s, tester, id := sendFromComposer(t, "ship it")
			s.SendReplied(context.DeadlineExceeded)
			s.Rev.Touch()
			tester.Frame()
			if s.composer.String() != "ship it" || !tester.HasText(sendUnconfirmed) {
				t.Fatalf("unanswered send: composer %q, %v", s.composer.String(), tester.Texts())
			}
			if tester.HasText("Message not sent") {
				t.Fatal("an unanswered send is shown as not sent")
			}
			lands(s, id)
			tester.Frame()
			if s.composer.String() != "" || tester.HasText(sendUnconfirmed) {
				t.Fatalf("after the chat showed the message: composer %q, %v", s.composer.String(), tester.Texts())
			}
		})
	}

	t.Run("an edited draft stays", func(t *testing.T) {
		s, tester, id := sendFromComposer(t, "ship it")
		s.SendReplied(context.DeadlineExceeded)
		s.Rev.Touch()
		tester.Frame()
		tester.Type(" today")
		tester.Frame()
		landsAsRow(s, id)
		tester.Frame()
		if got := s.composer.String(); got != "ship it today" {
			t.Fatalf("composer = %q, want the user's edit kept", got)
		}
	})

	t.Run("replacing a file before late confirmation keeps the new draft", func(t *testing.T) {
		s := idleChat(t)
		s.sync(false)
		s.attach(PendingAttachment{Name: "original.txt"})
		var id string
		s.submit("ship it", Callbacks{OnSend: func(_, messageID, _ string, _ []PendingAttachment) { id = messageID }})
		s.SendReplied(context.DeadlineExceeded)
		s.sync(false)
		s.removeAttachment(0)
		s.attach(PendingAttachment{Name: "replacement.txt"})
		landsAsRow(s, id)
		s.sync(false)
		if len(s.attachments) != 1 || s.attachments[0].Name != "replacement.txt" || s.composer.String() != "ship it" || s.f.notice == sendUnconfirmed {
			t.Fatalf("draft after confirmation: %q, files %v, notice %q", s.composer.String(), s.attachments, s.f.notice)
		}
	})

	t.Run("only the message leaves a composer that held more", func(t *testing.T) {
		s, tester, id := sendFromComposer(t, "ship it")
		tester.Type("and tag it")
		tester.Frame()
		s.SendReplied(context.DeadlineExceeded)
		s.Rev.Touch()
		tester.Frame()
		if got := s.composer.String(); got != "ship it\nand tag it" {
			t.Fatalf("composer after the put back = %q", got)
		}
		landsAsRow(s, id)
		tester.Frame()
		if got := s.composer.String(); got != "and tag it" || tester.HasText(sendUnconfirmed) {
			t.Fatalf("composer = %q, %v", got, tester.Texts())
		}
	})

	t.Run("nothing is put back when the chat already shows it", func(t *testing.T) {
		s, tester, id := sendFromComposer(t, "ship it")
		landsAsRow(s, id)
		s.SendReplied(context.DeadlineExceeded)
		s.Rev.Touch()
		tester.Frame()
		if s.composer.String() != "" || tester.HasText(sendUnconfirmed) {
			t.Fatalf("composer %q, %v", s.composer.String(), tester.Texts())
		}
	})

	t.Run("a refusal stays not sent whatever the chat shows", func(t *testing.T) {
		s, tester, id := sendFromComposer(t, "ship it")
		s.SendReplied(&orcarpc.RPCError{Code: "agent_session_conflict", Message: "the chat is restarting"})
		s.Rev.Touch()
		tester.Frame()
		landsAsRow(s, id)
		tester.Frame()
		if s.composer.String() != "ship it" || !tester.HasText("Message not sent: the chat is restarting") {
			t.Fatalf("composer %q, %v", s.composer.String(), tester.Texts())
		}
	})
}

func TestQueuedMessagesFoldAndRemoveByID(t *testing.T) {
	s := newChat(t, snapshot(t, true,
		[]obj{queuedMsg("q-1", 0, "Also update the changelog"), queuedMsg("q-2", 1, "Then run the linter")},
		row("u1", 1, userMsg("Refactor"), inTurn("turn-1")),
		row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running"}),
	))
	var removed []string
	cb := &Callbacks{Palette: theme.Dark, OnDeleteQueued: func(_, id string) { removed = append(removed, id) }}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	for _, text := range []string{"Also update the changelog", "Then run the linter"} {
		if !tester.HasText(text) {
			t.Fatalf("queued message %q is not shown: %v", text, tester.Texts())
		}
	}
	if err := tester.Click("Collapse queued messages"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("2 queued") || tester.HasText("Then run the linter") {
		t.Fatalf("folded queue: %v", tester.Texts())
	}
	if err := tester.Click("Expand queued messages"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Remove queued message: Then run the linter"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !slices.Equal(removed, []string{"q-2"}) {
		t.Fatalf("removed %v, want [q-2]", removed)
	}

	frame := batch(t, testEpoch, true)
	var withQueue obj
	if err := json.Unmarshal(frame, &withQueue); err != nil {
		t.Fatal(err)
	}
	withQueue["queuedMessages"] = []obj{queuedMsg("q-1", 0, "Also update the changelog")}
	s.feed(raw(t, withQueue))
	tester.Frame()
	if tester.HasText("Then run the linter") || !tester.HasText("Also update the changelog") {
		t.Fatalf("rows do not follow the host's queue: %v", tester.Texts())
	}
}

func approvalChat(t *testing.T) *SessionState {
	t.Helper()
	return newChat(t, snapshot(t, true, nil,
		row("u1", 1, userMsg("Clean up"), inTurn("turn-1")),
		row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running"}),
		row("ap1", 3, obj{
			"kind": "approval", "title": "Run a command?", "toolName": "Bash", "detail": "rm -rf ./build",
			"options": []obj{
				{"id": "opt-allow", "label": "Allow once", "intent": "allow_once"},
				{"id": "opt-deny", "label": "Deny", "intent": "reject_once"},
			},
			"resolution": obj{"state": "pending", "selectedOptionId": nil},
		}, inTurn("turn-1"), revision(7)),
	))
}

func TestApprovalButtonAnswersWithItsOption(t *testing.T) {
	s := approvalChat(t)
	type answer struct {
		item   string
		rev    int
		option string
	}
	var answers []answer
	var dismissed []string
	cb := &Callbacks{
		Palette: theme.Dark,
		OnApprove: func(_, itemID string, revision int, optionID string) {
			answers = append(answers, answer{itemID, revision, optionID})
		},
		OnDismissPrompt: func(_, itemID string, _ int) { dismissed = append(dismissed, itemID) },
	}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	if !tester.HasText("rm -rf ./build") || !tester.HasText("Waiting for your answer") {
		t.Fatalf("approval is not shown as waiting: %v", tester.Texts())
	}
	if err := tester.Click("Allow once"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !slices.Equal(answers, []answer{{"ap1", 7, "opt-allow"}}) {
		t.Fatalf("answers = %+v", answers)
	}

	// The host refuses: the card says why and can be answered again.
	s.PromptAnswered("ap1", "Could not send your answer: the prompt changed")
	s.Rev.Touch()
	tester.Frame()
	if !tester.HasText("Could not send your answer: the prompt changed") {
		t.Fatalf("refusal is not shown: %v", tester.Texts())
	}
	if err := tester.Click("Dismiss"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !slices.Equal(dismissed, []string{"ap1"}) {
		t.Fatalf("dismissed = %v", dismissed)
	}

	resolved := row("ap1", 3, obj{
		"kind": "approval", "title": "Run a command?", "toolName": "Bash",
		"options":    []obj{{"id": "opt-allow", "label": "Allow once", "intent": "allow_once"}, {"id": "opt-deny", "label": "Deny", "intent": "reject_once"}},
		"resolution": obj{"state": "resolved", "selectedOptionId": "opt-deny"},
	}, inTurn("turn-1"), revision(8))
	s.feed(batch(t, testEpoch, true, resolved))
	tester.Frame()
	if tester.HasText("Allow once") || !tester.HasText("Deny") || !tester.HasText("Run a command?") {
		t.Fatalf("answered approval did not fold to what was chosen: %v", tester.Texts())
	}
}

// Focusing the composer moves nothing.
func TestComposerFocusKeepsTheLayout(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil, row("u1", 1, userMsg("Go"))))
	s.SetOptions(chatOptions())
	s.Rev.Touch()
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 520)
	tester.Frame()
	labels := []string{"Message", "Go", "Send", "Model: Sonnet 4.5"}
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
	idle := place()
	if err := tester.Click("Message"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	if focused := place(); !slices.Equal(idle, focused) {
		t.Fatalf("focus moved the layout:\n idle    %+v\n focused %+v", idle, focused)
	}
}

func TestStopShowsOnlyWhileWorking(t *testing.T) {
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
	if stop, ok := tester.Find("Stop"); !ok || stop.W != primarySize || stop.H != primarySize {
		t.Fatalf("no round Stop while the agent works: %+v %v", stop, tester.Texts())
	}
	if _, ok := tester.Find("Send"); ok {
		t.Fatal("Send shows beside Stop on an empty composer")
	}
	if err := tester.Click("Stop"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if stops != 1 {
		t.Fatalf("Stop clicked: %d stops", stops)
	}

	// Words in the composer turn the button back into Send: the host queues them.
	if err := tester.Click("Message"); err != nil {
		t.Fatal(err)
	}
	tester.Type("and then lint")
	tester.Frame()
	if _, ok := tester.Find("Stop"); ok {
		t.Fatal("Stop shows over a message waiting to be sent")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if stops != 2 {
		t.Fatalf("Esc in the composer: %d stops, want 2", stops)
	}
	if err := tester.Click("Send"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !slices.Equal(sent, []string{"and then lint"}) {
		t.Fatalf("sent while working = %v", sent)
	}
	s.SendReplied(nil)
	s.Rev.Touch()

	done := row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "interrupted", "outcome": "cancellation", "durationMs": 4000}, revision(2))
	s.feed(batch(t, testEpoch, false, done))
	tester.Frame()
	if _, ok := tester.Find("Stop"); ok {
		t.Fatal("Stop shows on a chat that works on nothing")
	}
	if !tester.HasText("Interrupted after 4s") {
		t.Fatalf("stopped turn is not marked: %v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if stops != 2 {
		t.Fatalf("Esc on an idle chat asked to stop: %d", stops)
	}
}

func TestQuestionSubmitsOnceEveryQuestionIsAnswered(t *testing.T) {
	s := newChat(t, snapshot(t, true, nil,
		row("turn-1", 1, obj{"kind": "turn", "turnId": "turn-1", "state": "running"}),
		row("q1", 2, obj{"kind": "question", "question": "Before I continue", "questions": []obj{
			{"id": "db", "header": "Storage", "question": "Which database?", "multiSelect": false, "options": []obj{
				{"id": "pg", "label": "PostgreSQL"}, {"id": "sqlite", "label": "SQLite"},
			}},
			{"id": "extras", "question": "What else?", "multiSelect": true, "options": []obj{
				{"id": "migrations", "label": "Migrations"}, {"id": "seed", "label": "Seed data"},
			}},
			{"id": "name", "question": "Schema name?", "multiSelect": false, "options": []obj{}, "freeTextQuestionId": "name"},
		}, "resolution": obj{"state": "pending", "selectedOptionId": nil}}, inTurn("turn-1"), revision(3)),
	))
	var got []orcarpc.QuestionAnswer
	cb := &Callbacks{Palette: theme.Dark, OnAnswer: func(_, _ string, _ int, answers []orcarpc.QuestionAnswer) { got = answers }}
	tester := pane(t, s, cb, 720, 900)
	tester.Frame()

	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	click("SQLite")
	click("PostgreSQL")
	click("Migrations")
	click("Seed data")
	click("Submit")
	if got != nil {
		t.Fatalf("submitted with a question unanswered: %+v", got)
	}
	click("Type your answer")
	tester.Type("app")
	tester.Frame()
	click("Submit")
	want := []orcarpc.QuestionAnswer{
		{QuestionID: "db", OptionIDs: []string{"pg"}},
		{QuestionID: "extras", OptionIDs: []string{"migrations", "seed"}},
		{QuestionID: "name", OptionIDs: []string{}, Other: "app"},
	}
	if len(got) != len(want) {
		t.Fatalf("answers = %+v", got)
	}
	for i := range want {
		if got[i].QuestionID != want[i].QuestionID || !slices.Equal(got[i].OptionIDs, want[i].OptionIDs) || got[i].Other != want[i].Other {
			t.Fatalf("answer %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	answered := row("q1", 2, obj{"kind": "question", "question": "Before I continue", "questions": []obj{
		{"id": "db", "question": "Which database?", "multiSelect": false, "options": []obj{{"id": "pg", "label": "PostgreSQL"}, {"id": "sqlite", "label": "SQLite"}}},
		{"id": "name", "question": "Schema name?", "multiSelect": false, "options": []obj{}, "freeTextQuestionId": "name"},
	}, "resolution": obj{"state": "resolved", "selectedOptionId": nil, "answers": []obj{
		{"questionId": "db", "optionIds": []string{"pg"}}, {"questionId": "name", "optionIds": []string{}, "other": "app"},
	}}}, inTurn("turn-1"), revision(4))
	s.feed(batch(t, testEpoch, true, answered))
	tester.Frame()
	if tester.HasText("SQLite") || !tester.HasText("PostgreSQL") || !tester.HasText("app") {
		t.Fatalf("answered question did not fold to its answers: %v", tester.Texts())
	}
}

func TestTimelineNestsToolRowsAndEndsATurnWithItsLine(t *testing.T) {
	s := newChat(t, snapshot(t, true, nil,
		row("u1", 1, userMsg("one"), inTurn("turn-1")),
		row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "completed", "outcome": "success"}),
		row("t1", 3, tool("apply_patch", obj{"changes": []obj{{"path": "a.go"}}}, "completed", ""), inTurn("turn-1")),
		row("d1", 4, obj{"kind": "diff", "path": "a.go", "patch": obj{"head": "@@ -1,1 +1,2 @@\n a\n+b\n", "byteLength": 20, "truncated": false}}, inTurn("turn-1"), under("t1")),
		row("a1", 5, assistantMsg("done", false), inTurn("turn-1")),
		row("empty", 6, assistantMsg("  ", false), inTurn("turn-1")),
		row("u2", 7, userMsg("two"), inTurn("turn-2")),
		row("turn-2", 8, obj{"kind": "turn", "turnId": "turn-2", "state": "running"}),
		row("task", 9, tool("Task", obj{"description": "Audit"}, "running", ""), inTurn("turn-2")),
		row("sub", 10, tool("Grep", obj{"pattern": "x"}, "completed", "hit"), inTurn("turn-2"), under("task")),
		row("orphan", 11, obj{"kind": "diff", "path": "b.go", "patch": obj{"head": "@@ -1,1 +1,1 @@\n-a\n+b\n", "byteLength": 20, "truncated": false}}, inTurn("turn-2"), under("gone")),
	))
	s.sync(false)
	if got, want := rowIDs(s.tl.rows), []string{"u1", "turn-1", "a1", "u2", "task", "orphan", "turn-2"}; !slices.Equal(got, want) {
		t.Fatalf("collapsed rows = %v, want %v", got, want)
	}
	if got := rowIDs(s.tl.children["t1"]); !slices.Equal(got, []string{"d1"}) {
		t.Fatalf("rows under the patch = %v", got)
	}
	if got := rowIDs(s.tl.children["task"]); !slices.Equal(got, []string{"sub"}) {
		t.Fatalf("rows under the agent = %v", got)
	}

	cb := &Callbacks{Palette: theme.Dark}
	tester := pane(t, s, cb, 720, 700)
	tester.Frame()
	if tester.HasText("Searched") {
		t.Fatalf("a sub-agent's row shows outside its tool: %v", tester.Texts())
	}
	if err := tester.Click("Agent Audit"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("Searched") {
		t.Fatalf("opening the agent's row does not show its rows: %v", tester.Texts())
	}
	if err := tester.Click("Worked"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if got, want := rowIDs(s.tl.rows), []string{"u1", "turn-1", "t1", "a1", "u2", "task", "orphan", "turn-2"}; !slices.Equal(got, want) {
		t.Fatalf("expanded rows = %v, want %v", got, want)
	}
	if err := tester.Click("Edited a.go"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, ok := tester.Find("Changes to a.go"); !ok {
		t.Fatalf("opening the edit does not show its diff: %v", tester.Texts())
	}
}

func TestToolSummaries(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		state string
		want  string
	}{
		{"Bash", `{"command":"go test ./..."}`, "completed", "Ran go test ./..."},
		{"shell", `{"command":["bash","-lc","make build"],"cwd":"/w"}`, "running", "Running make build"},
		{"Read", `{"file_path":"/w/main.go"}`, "completed", "Read /w/main.go"},
		{"Edit", `{"file_path":"/w/main.go","old_string":"a","new_string":"b"}`, "failed", "Tried to edit /w/main.go"},
		{"Write", `{"file_path":"/w/new.go","content":"package w\n"}`, "completed", "Wrote /w/new.go"},
		{"apply_patch", `{"changes":[{"path":"a.go"},{"path":"b.go"}]}`, "completed", "Edited 2 files"},
		{"Grep", `{"pattern":"TODO","path":"internal"}`, "completed", "Searched TODO in internal"},
		{"Glob", `{"pattern":"**/*.go"}`, "running", "Searching **/*.go"},
		{"WebFetch", `{"url":"https://go.dev/doc"}`, "completed", "Fetched go.dev/doc"},
		{"web_search", `{"query":"go 1.27 release notes"}`, "completed", "Searched the web go 1.27 release notes"},
		{"Task", `{"description":"Audit callers","prompt":"long\nprompt"}`, "running", "Agent Audit callers"},
		{"mcp__github__create_issue", `{"title":"Cap the wait"}`, "completed", "create_issue · github Cap the wait"},
		{"TodoWrite", `{"todos":[]}`, "completed", "Updated the plan"},
		{"execute", `{"command":"ls -la"}`, "completed", "Ran ls -la"},
		{"frobnicate", `{"description":"Does a thing"}`, "completed", "frobnicate Does a thing"},
	} {
		sum := summarizeTool(tc.name, json.RawMessage(tc.input))
		got := sum.verb(tc.state)
		if sum.target != "" {
			got += " " + sum.target
		}
		if got != tc.want {
			t.Errorf("%s %s = %q, want %q", tc.name, tc.input, got, tc.want)
		}
	}
}

func TestBotDiffPathAcrossHosts(t *testing.T) {
	for _, dir := range []string{`C:\Users\demo\`, `/home/demo/`, `\\server\share\`, ""} {
		name, folder := botDiffPath(dir + "item-239-reply.md")
		if name != "item-239-reply.md" || folder != dir {
			t.Fatalf("file label: %q in %q", name, folder)
		}
	}
}

func TestEditWithoutADiffRowDerivesItsDiff(t *testing.T) {
	for _, tc := range []struct {
		name, input    string
		added, removed int
	}{
		{"Edit", `{"file_path":"a.go","old_string":"one\ntwo\n","new_string":"one\n2\nthree\n"}`, 2, 1},
		{"MultiEdit", `{"file_path":"a.go","edits":[{"old_string":"a","new_string":"b"},{"old_string":"c\n","new_string":"c\nd\n"}]}`, 2, 1},
		{"Write", `{"file_path":"a.go","content":"package a\n\nvar X = 1\n"}`, 3, 0},
		{"Read", `{"file_path":"a.go"}`, 0, 0},
	} {
		files := inputDiffs(summarizeTool(tc.name, json.RawMessage(tc.input)), json.RawMessage(tc.input))
		added, removed := 0, 0
		for _, f := range files {
			added, removed = added+f.added, removed+f.removed
		}
		if added != tc.added || removed != tc.removed {
			t.Errorf("%s: +%d -%d, want +%d -%d", tc.name, added, removed, tc.added, tc.removed)
		}
	}
}

func TestShortenedRowIsReadWholeWhenOpened(t *testing.T) {
	short := tool("Bash", obj{"command": "make"}, "completed", "")
	short["output"] = obj{"head": "first lines", "byteLength": 90000, "truncated": true}
	s := newChat(t, snapshot(t, false, nil, row("t1", 1, short, func(it obj) { it["shortened"] = true })))
	var asked []string
	cb := &Callbacks{Palette: theme.Dark, OnLoadRow: func(_, itemID string) { asked = append(asked, itemID) }}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	if len(asked) != 0 {
		t.Fatalf("a folded row was read whole: %v", asked)
	}
	if err := tester.Click("Ran make"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	tester.Frame()
	if !slices.Equal(asked, []string{"t1"}) {
		t.Fatalf("asked for %v, want [t1] once", asked)
	}
	whole := &orcarpc.ChatItem{ItemID: "t1", Revision: 1, Sequence: 1, ObservedAt: 1001}
	whole.Body = orcarpc.ChatBody{
		Kind: "tool-call", Name: "Bash", Input: json.RawMessage(`{"command":"make"}`), State: "completed",
		Output: &orcarpc.ChatBounded{Head: "first lines\nand all the rest", ByteLength: 27},
	}
	s.RowLoaded("t1", whole, "")
	s.Rev.Touch()
	tester.Frame()
	if !tester.HasText("first lines\nand all the rest") {
		t.Fatalf("whole output is not shown: %v", tester.Texts())
	}
	tester.Frame()
	if len(asked) != 1 {
		t.Fatalf("a whole row was asked for again: %v", asked)
	}
}

func TestOptionsBarPicksAndShowsWhatIsInForce(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil))
	s.SetOptions(chatOptions())
	s.Rev.Touch()
	type pick struct{ key, value string }
	var picks []pick
	cb := &Callbacks{Palette: theme.Dark, OnSetOption: func(_, key, value string) { picks = append(picks, pick{key, value}) }}
	tester := pane(t, s, cb, 900, 600)
	tester.Frame()
	effort := func() string {
		t.Helper()
		slider, ok := tester.AccessByRole(ui.RoleSlider, "Effort")
		if !ok {
			t.Fatal("the picker has no effort slider")
		}
		return slider.Value
	}
	// No pick yet: the bar shows what the live conversation reports.
	openPicker(t, tester, "Model: Sonnet 4.5")
	if got := effort(); got != "Medium" {
		t.Fatalf("Sonnet runs at %q, want its default", got)
	}
	clickRow(t, tester, "Opus 4.1")
	// Opus has no Low effort, and takes no fast mode.
	if _, ok := tester.Find("Fast"); ok || effort() != "High" {
		t.Fatalf("Opus: Fast shows=%v, effort %q", ok, effort())
	}
	setEffort(t, tester, 2, 3)
	tester.Key(0, ui.KeyEscape)
	settle(tester)
	if !tester.HasText("Max") {
		t.Fatalf("the bar does not show the picked effort: %v", tester.Texts())
	}
	clickRow(t, tester, "Permissions: Ask every time")
	clickRow(t, tester, "Full access")
	openPicker(t, tester, "Model: Opus 4.1")
	clickRow(t, tester, "Default")
	clickRow(t, tester, "Fast")
	want := []pick{{"model", "opus"}, {"effort", "max"}, {"permissionMode", "full-access"}, {"model", ""}, {"fastMode", "true"}}
	if !slices.Equal(picks, want) {
		t.Fatalf("picks = %v, want %v", picks, want)
	}
	// Back on Sonnet, the Max pick made for Opus no longer applies.
	if got := effort(); got != "Medium" {
		t.Fatalf("effort is %q, want it back on the model's default", got)
	}
	tester.Key(0, ui.KeyEscape)
	settle(tester)
	if !tester.HasText("Medium Fast") {
		t.Fatalf("the bar does not show the effort and Fast in force: %v", tester.Texts())
	}
}

func TestChatThatCannotTakeAMessageSaysWhy(t *testing.T) {
	missing := false
	agent := orcarpc.RegisteredAgent{Agent: "claude", Name: "Claude", Available: &missing}
	agent.Unavailable = &struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}{Reason: "binary_not_found", Message: "Claude wasn't found on this computer."}

	s := newChat(t, snapshot(t, false, nil))
	s.SetAgents([]orcarpc.RegisteredAgent{agent})
	s.Rev.Touch()
	var sent []string
	offline := false
	cb := &Callbacks{Palette: theme.Dark, Offline: func() bool { return offline }, OnSend: func(_, _, text string, _ []PendingAttachment) { sent = append(sent, text) }}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	if !tester.HasText("Claude wasn't found on this computer.") {
		t.Fatalf("an agent that cannot run does not say why: %v", tester.Texts())
	}
	s.composer.Set("hello")
	tester.Frame()
	if err := tester.Click("Send"); err == nil {
		tester.Frame()
	}
	if len(sent) != 0 {
		t.Fatalf("sent to an agent that cannot run: %v", sent)
	}

	// The host reports the agent installed: the chat opens up.
	s.ApplyAvailabilityEvent(json.RawMessage(`{"type":"availability","agents":[{"agent":"claude","name":"Claude","available":true}]}`))
	s.Rev.Touch()
	tester.Frame()
	if err := tester.Click("Send"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !slices.Equal(sent, []string{"hello"}) {
		t.Fatalf("sent = %v", sent)
	}
	s.SendReplied(nil)
	s.Rev.Touch()

	offline = true
	s.Rev.Touch()
	tester.Frame()
	if !tester.HasText("Not connected to the host. You can send again once it is back.") {
		t.Fatalf("a lost host is not shown: %v", tester.Texts())
	}
	offline = false
	s.feed(json.RawMessage(`{"type":"end"}`))
	tester.Frame()
	if !tester.HasText("This chat is no longer on the host") || !tester.HasText("Start a new chat to continue.") {
		t.Fatalf("an ended chat is not shown: %v", tester.Texts())
	}
}

func TestOlderRowsLoadAtTheTopAndKeepThePlace(t *testing.T) {
	rows := make([]obj, 0, 40)
	for i := range 40 {
		rows = append(rows, row("m"+string(rune('A'+i)), 100+i, assistantMsg(strings.Repeat("line of the reply\n\n", 3), false)))
	}
	first := snapshot(t, false, nil, rows...)
	var frame obj
	if err := json.Unmarshal(first, &frame); err != nil {
		t.Fatal(err)
	}
	frame["page"].(obj)["hasOlder"] = true
	s := newChat(t, raw(t, frame))

	asked := 0
	cb := &Callbacks{Palette: theme.Dark, OnLoadOlder: func(string) { asked++ }}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	tester.Frame()
	if asked != 0 {
		t.Fatal("older rows were asked for while the list shows its end")
	}
	tester.Scroll(ui.Point{X: 300, Y: 200}, 0, -100000)
	tester.Frame()
	if asked != 1 {
		t.Fatalf("at the top: asked %d times, want 1", asked)
	}
	cursor, ok := s.OldestCursor()
	if !ok || cursor.Sequence != 100 || cursor.Epoch != testEpoch {
		t.Fatalf("cursor = %+v, %v", cursor, ok)
	}
	tester.Frame()
	if asked != 1 || !tester.HasText("Loading earlier messages…") {
		t.Fatalf("a read under way: asked %d, %v", asked, tester.Texts())
	}
	topBefore, ok := tester.Find("line of the reply")
	if !ok {
		t.Fatalf("no reply in view: %v", tester.Texts())
	}

	older := make([]orcarpc.ChatItem, 0, 10)
	for i := range 10 {
		it := orcarpc.ChatItem{ItemID: "old" + string(rune('A'+i)), Revision: 1, Sequence: 50 + i}
		it.Body = orcarpc.ChatBody{
			Kind: "message", Role: "assistant", State: "completed", CompletedAt: 1,
			Blocks: []orcarpc.ChatBlock{{Type: "text", Text: "an earlier reply"}},
		}
		older = append(older, it)
	}
	s.OlderLoaded(&orcarpc.ChatPage{Epoch: testEpoch, Items: older, HasOlder: false}, "")
	s.Rev.Touch()
	tester.Frame()
	tester.Frame()
	if got := len(s.tl.rows); got != 50 {
		t.Fatalf("rows after the merge = %d, want 50", got)
	}
	topAfter, _ := tester.Find("line of the reply")
	if topBefore.Y != topAfter.Y {
		t.Fatalf("the row in view moved from y=%v to y=%v as older rows came in", topBefore.Y, topAfter.Y)
	}
	if asked != 1 {
		t.Fatalf("asked again with nothing older left: %d", asked)
	}
}

func TestAttachmentsRideTheNextMessage(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil))
	type message struct {
		text  string
		files []PendingAttachment
	}
	var sent []message
	cb := &Callbacks{Palette: theme.Dark, OnSend: func(_, _, text string, files []PendingAttachment) {
		sent = append(sent, message{text, files})
	}}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	box, ok := tester.Find("Message")
	if !ok {
		t.Fatal("no composer")
	}
	x, y := box.X+box.W/2, box.Y+box.H/2
	if !tester.DropFiles(ui.Point{X: x, Y: y}, "/tmp/shots/before.png") {
		t.Fatal("the composer did not take a dropped file")
	}
	tester.Frame()
	if err := tester.Click("Message"); err != nil {
		t.Fatal(err)
	}
	tester.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, []byte("\x89PNG")))))
	tester.Command("paste")
	tester.Frame()
	for _, name := range []string{"before.png", "pasted-2.png"} {
		if _, ok := tester.Find("Remove " + name); !ok {
			t.Fatalf("attachment %q is not shown: %v", name, tester.Texts())
		}
	}
	if err := tester.Click("Send"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(sent) != 1 || len(sent[0].files) != 2 || sent[0].files[0].Path != "/tmp/shots/before.png" || string(sent[0].files[1].Data) != "\x89PNG" {
		t.Fatalf("sent = %+v", sent)
	}

	// The host refuses: the files come back with the message.
	s.SendFailed("Message not sent: upload failed")
	s.Rev.Touch()
	tester.Frame()
	for _, name := range []string{"before.png", "pasted-2.png"} {
		if _, ok := tester.Find("Remove " + name); !ok {
			t.Fatalf("attachment %q was not put back: %v", name, tester.Texts())
		}
	}

	// An agent that takes no files gets none.
	plain := NewSessionState("sess-2", "wt-1", "pi")
	runnable := true
	plain.SetAgents([]orcarpc.RegisteredAgent{{Agent: "pi", Available: &runnable}})
	plain.Rev.Touch()
	plain.feed(snapshot(t, false, nil))
	tester = pane(t, plain, cb, 720, 520)
	tester.Frame()
	if tester.DropFiles(ui.Point{X: x, Y: y}, "/tmp/shots/before.png") {
		t.Fatal("a chat whose agent takes no attachments took a dropped file")
	}
}

func TestEscapeClosesAnOpenMenuBeforeItStopsTheAgent(t *testing.T) {
	s := newChat(t, snapshot(t, true, nil,
		row("u1", 1, userMsg("Go"), inTurn("turn-1")),
		row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running"}),
	))
	s.SetOptions(chatOptions())
	s.Rev.Touch()
	stops := 0
	cb := &Callbacks{Palette: theme.Dark, OnStop: func(string) { stops++ }}
	tester := pane(t, s, cb, 900, 600)
	tester.Frame()
	if err := tester.Click("Model: Sonnet 4.5"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(300 * time.Millisecond)
	if _, ok := tester.Find("Opus 4.1"); !ok {
		t.Fatalf("model menu did not open: %v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Advance(300 * time.Millisecond)
	if _, ok := tester.Find("Opus 4.1"); ok || stops != 0 {
		t.Fatalf("Esc with the menu open: menu shows=%v, stops=%d", ok, stops)
	}
}
