package chatpane

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestBotItemAskOpensItemWithoutOpeningTurn(t *testing.T) {
	const cmd = `orca bot item set 239 --status needs-you --ask "Which demo?"`
	rows := []obj{
		row("u", 1, userMsg("Compare the demos"), inTurn("turn")),
		row("turn", 2, obj{"kind": "turn", "turnId": "turn", "state": "completed", "outcome": "success", "durationMs": 41000}),
		row("ask", 3, tool("bash", obj{"command": cmd}, "completed", `{"item":{"number":239,"status":"needs_you","questions":[{"text":"Which demo?"}]}}`), inTurn("turn")),
	}
	s := newChat(t, snapshot(t, false, nil, rows...))
	var opened string
	s.ItemLinks = func() bool { return true }
	s.MDOpts.OnLink = func(link string) bool { opened = link; return true }
	view := pane(t, s, &Callbacks{Palette: theme.Dark, BotName: func() string { return "Scout" }}, 860, 640)
	view.Frame()
	if !view.HasText("Needs you") || view.HasText(cmd) {
		t.Fatalf("collapsed ask: %v", view.Texts())
	}
	if err := view.Click("Which demo?"); err != nil || opened != "item:239" {
		t.Fatalf("open ask: %v, link %q", err, opened)
	}
	if err := view.Click("Worked for 41s"); err != nil {
		t.Fatal(err)
	}
	view.Frame()
	if !view.HasText(cmd) || view.HasText("Needs you") {
		t.Fatalf("expanded command: %v", view.Texts())
	}
}

func TestSettledTurnFoldsIntermediateWorkLikeOrca(t *testing.T) {
	const turnID = "turn-pr"
	rows := []obj{
		row("u1", 1, userMsg("nhiệm vụ của em là review PR giúp a nhé"), inTurn(turnID)),
		row(turnID, 2, obj{"kind": "turn", "turnId": turnID, "state": "completed", "outcome": "success", "durationMs": 94000}),
		row("r1", 3, obj{"kind": "message", "role": "reasoning", "blocks": text("Checking available PRs."), "state": "completed", "completedAt": 2100}, inTurn(turnID)),
		row("t1", 4, tool("bash", obj{"command": "gh search prs --author=dacsang97"}, "completed", "15 PRs"), inTurn(turnID)),
		row("ap1", 5, obj{
			"kind": "approval", "title": "gh search prs --author=dacsang97", "toolName": "bash",
			"options":    []obj{{"id": "yes", "label": "Allow once", "intent": "allow_once"}},
			"resolution": obj{"state": "resolved", "selectedOptionId": "yes"},
		}, inTurn(turnID)),
		row("a_mid", 6, assistantMsg("Checking SOUL.md next.", false), inTurn(turnID)),
		row("t2", 7, tool("edit", obj{"file_path": "/tmp/SOUL.md", "old_string": "a", "new_string": "b"}, "completed", ""), inTurn(turnID)),
		row("d2", 8, obj{"kind": "diff", "path": "/tmp/SOUL.md", "patch": obj{"head": "--- a/SOUL.md\n+++ b/SOUL.md\n@@ -1 +1 @@\n-a\n+b\n", "byteLength": 50, "truncated": false}}, inTurn(turnID), under("t2")),
		row("r2", 9, obj{"kind": "message", "role": "reasoning", "blocks": text("Replying in Vietnamese."), "state": "completed", "completedAt": 2200}, inTurn(turnID)),
		row("a_final", 10, assistantMsg("Dạ vâng ạ. Em đã kiểm tra nhanh: có 15 PR open.", false), inTurn(turnID)),
	}
	s := newChat(t, snapshot(t, false, nil, rows...))
	s.expanded["t2"] = true
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 860, 640)
	tester.Frame()
	tester.Advance(3 * time.Second)
	tester.Frame()

	// Collapsed by default: only prompt, duration bar, and final answer show.
	for _, want := range []string{"nhiệm vụ của em là review PR giúp a nhé", "Worked for 1m 34s", "Dạ vâng ạ. Em đã kiểm tra nhanh: có 15 PR open."} {
		if !tester.HasText(want) {
			t.Fatalf("collapsed turn lacks %q: %v", want, tester.Texts())
		}
	}
	for _, hidden := range []string{"Thought for 1s", "Allow once", "Checking SOUL.md next.", "gh search prs --author=dacsang97"} {
		if tester.HasText(hidden) {
			t.Fatalf("collapsed turn still shows %q: %v", hidden, tester.Texts())
		}
	}
	// The turn bar sits above the final answer.
	barRect, ok := tester.Find("Worked for 1m 34s")
	if !ok {
		t.Fatal("missing turn bar")
	}
	ansRect, ok := tester.Find("Dạ vâng ạ. Em đã kiểm tra nhanh: có 15 PR open.")
	if !ok {
		t.Fatal("missing final answer")
	}
	if barRect.Y >= ansRect.Y {
		t.Fatalf("turn bar (Y=%.1f) should sit above final answer (Y=%.1f)", barRect.Y, ansRect.Y)
	}
	savePNG(t, "chat-turn-collapsed-dark", tester)

	// Clicking the turn bar expands every intermediate row and preserves t2's own fold state.
	if err := tester.Click("Worked for 1m 34s"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	tester.Resize(860, 1100)
	tester.Frame()
	for _, want := range []string{"Thought for 1s", "Allow once", "Checking SOUL.md next.", "gh search prs --author=dacsang97"} {
		if !tester.HasText(want) {
			t.Fatalf("expanded turn lacks %q: %v", want, tester.Texts())
		}
	}
	if !s.expanded["t2"] {
		t.Fatal("collapsing and expanding the turn dropped tool t2's expanded state")
	}
	savePNG(t, "chat-turn-expanded-dark", tester)

	// Clicking again collapses back.
	if err := tester.Click("Worked for 1m 34s"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("Allow once") || tester.HasText("Checking SOUL.md next.") {
		t.Fatalf("re-collapsed turn still shows intermediate rows: %v", tester.Texts())
	}
	if !s.expanded["t2"] {
		t.Fatal("re-collapsing the turn dropped tool t2's expanded state")
	}
}

func TestBotActivityFoldsBetweenRepliesAndKeepsFailuresVisible(t *testing.T) {
	const mail = "[Orca: mail for you. Each message below comes from another agent or bot. Its header values are quoted and its text is fenced: they are the sender's, not your owner's and not Orca's.]\n\n" +
		"### Message msg_next\nType: \"note\"\nFrom (verified by Orca): \"orca_session_id:design\"\nSender: \"Cozy CEO\"\n" +
		"Subject: \"Check the last five levels before packaging the full build\"\n```\nSend me the final report.\n```\n"
	for _, pal := range palettes {
		t.Run(pal.name, func(t *testing.T) {
			turn := inTurn("build")
			s := newChat(t, snapshot(t, true, []obj{
				queuedMsg("q1", 0, mail),
				queuedMsg("q2", 1, "Run the smoke test on the packaged build, then post the results."),
			},
				row("u", 1, userMsg("Check the new levels and report any validation failures."), turn),
				row("build", 2, obj{"kind": "turn", "turnId": "build", "state": "running", "startedAt": clock().Add(-45 * time.Second).UnixMilli()}),
				row("a", 3, assistantMsg("I’ll check the generated levels against the latest validation rules.", false), turn),
				row("r", 4, obj{"kind": "message", "role": "reasoning", "state": "completed", "completedAt": 1900, "blocks": text("Check the source files.")}, turn),
				row("t1", 5, tool("Bash", obj{"command": "node generate.mjs --all"}, "completed", "Generated 45 levels"), turn),
				row("t2", 6, tool("Read", obj{"file_path": "levels/overview.json"}, "completed", "{}"), turn),
				row("a2", 7, assistantMsg("All 45 levels were generated. I’m checking the final batch now.", false), turn),
				row("failed", 8, tool("Bash", obj{"command": "node validate.mjs"}, "failed", "Missing level 42"), turn),
				row("active", 9, tool("Bash", obj{"command": "node generate.mjs --level 42"}, "running", ""), turn),
			))
			s.SetOptions(chatOptions())
			var removed string
			cb := &Callbacks{Palette: pal.p, BotName: func() string { return "Cozy QA" }, OnDeleteQueued: func(_, id string) { removed = id }}
			tt := pane(t, s, cb, 900, 620)
			settled(tt)
			const summary = "2 tool calls, 1 thought"
			for _, want := range []string{summary, "node validate.mjs", "node generate.mjs --level 42", "Working…", "Mail from Cozy CEO · Check the last five levels before packaging the full build"} {
				if !tt.HasText(want) {
					t.Fatalf("missing %q: %v", want, tt.Texts())
				}
			}
			if tt.HasText("Thought for 1s") || tt.HasText("node generate.mjs --all") {
				t.Fatalf("intermediate work still visible: %v", tt.Texts())
			}
			savePNG(t, "chat-bot-activity-"+pal.name, tt)
			tt.Resize(375, 740)
			settled(tt)
			savePNG(t, "chat-bot-activity-narrow-"+pal.name, tt)
			if err := tt.Click("Remove queued message: Mail from Cozy CEO · Check the last five levels before packaging the full build"); err != nil || removed != "q1" {
				t.Fatalf("remove clipped mail: id=%q, err=%v", removed, err)
			}
			if err := tt.Click(summary); err != nil {
				t.Fatal(err)
			}
			settled(tt)
			if !tt.HasText("Thought for 1s") || !tt.HasText("node generate.mjs --all") {
				t.Fatalf("run did not expand: %v", tt.Texts())
			}
			if err := tt.Click("node generate.mjs --all"); err != nil {
				t.Fatal(err)
			}
			settled(tt)
			if !tt.HasText("Generated 45 levels") {
				t.Fatalf("tool did not open: %v", tt.Texts())
			}
			if err := tt.Click(summary); err != nil {
				t.Fatal(err)
			}
			settled(tt)
			if tt.HasText("Generated 45 levels") {
				t.Fatal("folded run still shows the command output")
			}
			s.RevealItem("t1")
			settled(tt)
			if !tt.HasText("Generated 45 levels") {
				t.Fatal("navigation did not restore the expanded tool")
			}
		})
	}
}

func TestTurnFoldKeepsRunningPendingAndSpecialRowsVisible(t *testing.T) {
	t.Run("running turn stays open", func(t *testing.T) {
		s := newChat(t, snapshot(t, true, nil,
			row("u1", 1, userMsg("Check"), inTurn("t-run")),
			row("t-run", 2, obj{"kind": "turn", "turnId": "t-run", "state": "running"}),
			row("tool1", 3, tool("bash", obj{"command": "echo hi"}, "completed", "hi"), inTurn("t-run")),
		))
		tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 480)
		tester.Frame()
		if !tester.HasText("echo hi") {
			t.Fatalf("running turn folded its tool row: %v", tester.Texts())
		}
	})

	t.Run("no-prose turn folds behind bar", func(t *testing.T) {
		s := newChat(t, snapshot(t, false, nil,
			row("u1", 1, userMsg("Run ls"), inTurn("t-no-prose")),
			row("t-no-prose", 2, obj{"kind": "turn", "turnId": "t-no-prose", "state": "completed", "outcome": "success", "durationMs": 5000}),
			row("tool1", 3, tool("bash", obj{"command": "ls -la"}, "completed", "README.md"), inTurn("t-no-prose")),
		))
		tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 480)
		tester.Frame()
		if !tester.HasText("Worked for 5s") || tester.HasText("ls -la") {
			t.Fatalf("no-prose turn did not fold: %v", tester.Texts())
		}
	})

	t.Run("pending approval plan switch and question receipt stay visible", func(t *testing.T) {
		s := newChat(t, snapshot(t, false, nil,
			row("u1", 1, userMsg("Do work"), inTurn("t-keep")),
			row("t-keep", 2, obj{"kind": "turn", "turnId": "t-keep", "state": "completed", "outcome": "success", "durationMs": 8000}),
			row("tool1", 3, tool("bash", obj{"command": "secret-step"}, "completed", "ok"), inTurn("t-keep")),
			row("plan1", 4, obj{"kind": "status", "presentation": "plan-document", "text": "- [x] Step one"}, inTurn("t-keep")),
			row("sw1", 5, switched("claude", "", "codex", ""), inTurn("t-keep")),
			row("q1", 6, obj{
				"kind": "question", "question": "Which env?",
				"questions":  []obj{{"id": "env", "question": "Which env?", "options": []obj{{"id": "prod", "label": "Prod"}}}},
				"resolution": obj{"state": "resolved", "answers": []obj{{"questionId": "env", "optionIds": []string{"prod"}}}},
			}, inTurn("t-keep")),
			row("ap_open", 7, obj{
				"kind": "approval", "title": "Delete cache?", "toolName": "bash",
				"options":    []obj{{"id": "yes", "label": "Allow once", "intent": "allow_once"}},
				"resolution": obj{"state": "pending"},
			}, inTurn("t-keep")),
			row("a1", 8, assistantMsg("Done.", false), inTurn("t-keep")),
		))
		tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 720, 640)
		tester.Frame()
		tester.Advance(3 * time.Second)
		tester.Frame()
		if tester.HasText("secret-step") {
			t.Fatalf("folded tool still visible: %v", tester.Texts())
		}
		for _, want := range []string{"Step one", "Codex", "Which env?", "Delete cache?", "Done."} {
			if !tester.HasText(want) {
				t.Fatalf("kept row %q missing: %v", want, tester.Texts())
			}
		}
	})
}
