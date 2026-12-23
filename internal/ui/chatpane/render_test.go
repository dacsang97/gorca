package chatpane

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/dacsang97/gorca/internal/ui/rx"
)

const replyWithCode = "The reader now subscribes again after a dropped frame, waiting **300ms** first and doubling up to a cap.\n\n" +
	"```go\nfor ctx.Err() == nil {\n\tframes, err := subscribe(ctx)\n\tif err == nil {\n\t\tread(frames)\n\t}\n\twait = min(wait*2, retryCap)\n}\n```\n\n" +
	"- `Follow` owns the loop\n- the shell only wires the RPC calls\n"

// conversation is a chat with one finished turn and one under way, holding
// every kind of row. startedAt is when the running turn began.
func conversation(t *testing.T, startedAt int64) *SessionState {
	t.Helper()
	const t1, t2 = "turn-1", "turn-2"
	exit := 1
	failedTest := tool("Bash", obj{"command": "go test ./internal/ui/chatpane/"}, "failed",
		"--- FAIL: TestFollowSubscribesAgain (0.01s)\n    model_test.go:42: subscribed 1 times, want 2\nFAIL\nexit status 1")
	failedTest["exitCode"] = exit
	s := newChat(t, snapshot(t, true, nil,
		row("u1", 1, obj{"kind": "message", "role": "user", "blocks": []obj{
			{"type": "text", "text": "Add retry with backoff to the stream reader and make the tests pass."},
			{"type": "image-ref", "path": "/tmp/attachments/stream-diagram.png"},
		}}, inTurn(t1)),
		row(t1, 2, obj{"kind": "turn", "turnId": t1, "state": "completed", "outcome": "success", "startedAt": 1000, "completedAt": 66000, "durationMs": 65000}),
		row("r1", 3, obj{"kind": "message", "role": "reasoning", "blocks": text("The loop exits on the first error, so a dropped frame ends the chat. It needs a backoff."), "state": "completed", "completedAt": 1500}, inTurn(t1)),
		row("a1", 4, assistantMsg("I'll read the stream loop first.", false), inTurn(t1)),
		row("t1", 5, tool("Read", obj{"file_path": "/Users/dev/gorca/internal/ui/shell/chat_actions.go"}, "completed", "package shell\n"), inTurn(t1)),
		row("t2", 6, tool("Grep", obj{"pattern": "AgentSessionSubscribe", "path": "internal"}, "completed", "internal/orcarpc/domains_chat.go:246"), inTurn(t1)),
		row("plan", 7, obj{"kind": "status", "presentation": "plan-document", "text": "- [x] Read the stream loop\n- [~] Subscribe again with backoff\n- [ ] Cover it with a test"}, inTurn(t1)),
		row("t3", 8, tool("Edit", obj{
			"file_path":  "/Users/dev/gorca/internal/ui/chatpane/model.go",
			"old_string": "\tfor raw := range frames {\n\t\ts.apply(raw)\n\t}",
			"new_string": "\tfor raw := range frames {\n\t\tif !s.apply(raw) {\n\t\t\treturn false\n\t\t}\n\t}",
		}, "completed", ""), inTurn(t1)),
		row("t4", 9, tool("apply_patch", obj{"changes": []obj{{"path": "internal/ui/shell/chat_actions.go", "kind": "update"}}}, "completed", ""), inTurn(t1)),
		row("d4", 10, obj{"kind": "diff", "path": "internal/ui/shell/chat_actions.go", "patch": obj{
			"head":       "--- a/internal/ui/shell/chat_actions.go\n+++ b/internal/ui/shell/chat_actions.go\n@@ -160,6 +160,7 @@\n func (a *App) streamChatSession(ctx context.Context) {\n-\tevents, err := cl.AgentSessionSubscribe(ctx, id)\n-\tif err != nil {\n+\tsess.Follow(ctx, chatpane.Stream{\n+\t\tSubscribe: subscribe,\n+\t})\n \t\treturn\n \t}\n",
			"byteLength": 260, "truncated": false,
		}}, inTurn(t1), under("t4")),
		row("t5", 11, failedTest, inTurn(t1)),
		row("warn", 12, obj{"kind": "status", "tone": "warning", "text": "Rate limited. Retrying in 5s (2/5)."}, inTurn(t1)),
		row("a2", 13, assistantMsg(replyWithCode, false), inTurn(t1)),
		row("err", 14, obj{"kind": "status", "tone": "error", "text": "The test run failed: go test exited with status 1."}, inTurn(t1)),

		row("u2", 15, userMsg("Now cap the wait at five seconds."), inTurn(t2)),
		row(t2, 16, obj{"kind": "turn", "turnId": t2, "state": "running", "startedAt": startedAt}),
		row("r2", 17, obj{"kind": "message", "role": "reasoning", "blocks": text("Where is the cap defined?"), "state": "running"}, inTurn(t2)),
		row("t6", 18, tool("Bash", obj{"command": "go vet ./internal/ui/..."}, "running", ""), inTurn(t2)),
		row("t7", 19, tool("Task", obj{"description": "Audit callers of retryCap", "prompt": "List every caller."}, "running", ""), inTurn(t2)),
		row("t7a", 20, tool("Grep", obj{"pattern": "retryCap"}, "completed", "model.go:150"), inTurn(t2), under("t7")),
		row("t8", 21, tool("mcp__github__create_issue", obj{"title": "Cap the stream retry wait"}, "completed", "#412"), inTurn(t2)),
		row("t9", 22, tool("WebFetch", obj{"url": "https://pkg.go.dev/context#WithCancel"}, "completed", "func WithCancel"), inTurn(t2)),
		row("a3", 23, assistantMsg("The cap lives in `model.go`. I'm setting it to **five seconds**:\n\n```go\nconst retryCap = 5 * time.Second\n```\n", true), inTurn(t2)),
	))
	s.SetOptions(chatOptions())
	s.Rev.Touch()
	return s
}

func TestRenderScenes(t *testing.T) {
	for _, pal := range palettes {
		t.Run(pal.name, func(t *testing.T) {
			cb := &Callbacks{Palette: pal.p, Context: rx.Const(Context{
				Machine: "Evan's MacBook Pro", Folder: "gorca / stream-retry", FolderPath: "/Users/dev/gorca-worktrees/stream-retry", Branch: "feat/stream-retry-backoff",
			})}

			empty := newChat(t, snapshot(t, false, nil))
			empty.SetOptions(chatOptions())
			empty.Rev.Touch()
			tester := pane(t, empty, cb, 900, 640)
			tester.Frame()
			if !tester.HasText("Start a chat with Claude") {
				t.Fatalf("empty chat does not name its agent: %v", tester.Texts())
			}
			savePNG(t, "chat-empty-"+pal.name, tester)

			long := conversation(t, clock().Add(-12*time.Second).UnixMilli())
			long.expanded["turn-1"] = true
			long.expanded["t4"] = true
			long.expanded["t5"] = true
			long.expanded["r1"] = true
			tester = pane(t, long, cb, 900, 1900)
			tester.Frame()
			// A reply being written comes in over a moment.
			tester.Advance(3 * time.Second)
			long.feed(batch(t, testEpoch, true, row("turn-2", 16, obj{"kind": "turn", "turnId": "turn-2", "state": "running", "startedAt": clock().Add(-12 * time.Second).UnixMilli()}, revision(2))))
			tester.Frame()
			for _, want := range []string{"Working…", "12s", "Worked for 1m 05s", "Thinking…", "Thought for 1s", "exit 1", "Tasks", "1/3"} {
				if !tester.HasText(want) {
					t.Fatalf("conversation lacks %q: %v", want, tester.Texts())
				}
			}
			savePNG(t, "chat-conversation-"+pal.name, tester)

			tester.Resize(900, 720)
			tester.Frame()
			savePNG(t, "chat-conversation-window-"+pal.name, tester)

			// A narrow split still shows every row whole.
			tester.Resize(380, 1900)
			tester.Frame()
			tester.Frame()
			savePNG(t, "chat-conversation-narrow-"+pal.name, tester)

			approval := newChat(t, snapshot(t, true, nil,
				row("u1", 1, userMsg("Clean the build cache."), inTurn("turn-1")),
				row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running", "startedAt": clock().Add(-4 * time.Second).UnixMilli()}),
				row("old", 3, obj{"kind": "approval", "title": "Read files outside the workspace?", "toolName": "Read", "options": []obj{
					{"id": "yes", "label": "Allow once", "intent": "allow_once"}, {"id": "no", "label": "Deny", "intent": "reject_once"},
				}, "resolution": obj{"state": "resolved", "selectedOptionId": "yes"}}, inTurn("turn-1")),
				row("ap1", 4, obj{
					"kind": "approval", "title": "Run a command?", "toolName": "Bash",
					"detail": "rm -rf ./build ./dist && go clean -cache -testcache\ncwd: /Users/dev/gorca",
					"options": []obj{
						{"id": "allow", "label": "Allow once", "intent": "allow_once"},
						{"id": "always", "label": "Always allow", "intent": "allow_always"},
						{"id": "deny", "label": "Deny", "intent": "reject_once"},
					}, "resolution": obj{"state": "pending", "selectedOptionId": nil},
				}, inTurn("turn-1")),
			))
			approval.SetOptions(chatOptions())
			approval.Rev.Touch()
			tester = pane(t, approval, cb, 900, 640)
			tester.Frame()
			savePNG(t, "chat-approval-"+pal.name, tester)

			question := newChat(t, snapshot(t, true, nil,
				row("u1", 1, userMsg("Set up persistence."), inTurn("turn-1")),
				row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running", "startedAt": clock().Add(-9 * time.Second).UnixMilli()}),
				row("q0", 3, obj{"kind": "question", "question": "Which language?", "questions": []obj{
					{"id": "lang", "question": "Which language?", "multiSelect": false, "options": []obj{{"id": "go", "label": "Go"}, {"id": "rust", "label": "Rust"}}},
				}, "resolution": obj{"state": "resolved", "selectedOptionId": nil, "answers": []obj{{"questionId": "lang", "optionIds": []string{"go"}}}}}, inTurn("turn-1")),
				row("q1", 4, obj{"kind": "question", "question": "Before I continue", "questions": []obj{
					{"id": "db", "header": "Storage", "question": "Which database should the service use?", "multiSelect": false, "options": []obj{
						{"id": "pg", "label": "PostgreSQL", "description": "Runs as its own server; best for several writers."},
						{"id": "sqlite", "label": "SQLite", "description": "One file next to the binary."},
					}},
					{"id": "extras", "header": "Extras", "question": "What else should I set up?", "multiSelect": true, "options": []obj{
						{"id": "migrations", "label": "Migrations"}, {"id": "seed", "label": "Seed data"}, {"id": "backup", "label": "Nightly backup"},
					}},
					{
						"id": "name", "header": "Naming", "question": "What should the schema be called?", "multiSelect": false, "options": []obj{},
						"freeTextQuestionId": "name", "freeTextInput": obj{"initialValue": "app"},
					},
				}, "resolution": obj{"state": "pending", "selectedOptionId": nil}}, inTurn("turn-1")),
			))
			question.SetOptions(chatOptions())
			question.Rev.Touch()
			tester = pane(t, question, cb, 900, 900)
			tester.Frame()
			if err := tester.Click("PostgreSQL"); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click("Migrations"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			tester.Frame()
			savePNG(t, "chat-question-"+pal.name, tester)

			queued := newChat(t, snapshot(t, true,
				[]obj{queuedMsg("q-1", 0, "Also update the changelog"), queuedMsg("q-2", 1, "Then run the linter over the whole module and fix what it reports")},
				row("u1", 1, userMsg("Refactor the stream reader."), inTurn("turn-1")),
				row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "running", "startedAt": clock().Add(-75 * time.Second).UnixMilli()}),
				row("a1", 3, assistantMsg("Working through the reader now.", true), inTurn("turn-1")),
			))
			queued.SetOptions(chatOptions())
			queued.Rev.Touch()
			queued.composer.Set("Ship it once the tests pass")
			queued.Fail("The host refused the message: the chat is restarting. Try again in a moment.")
			queued.Rev.Touch()
			tester = pane(t, queued, cb, 900, 640)
			tester.Frame()
			tester.Advance(3 * time.Second)
			tester.Frame()
			savePNG(t, "chat-queue-error-"+pal.name, tester)

			// A chat that came over from Codex, with the picker over it.
			var picking *SessionState
			host := onHost(&Callbacks{Palette: pal.p, Context: cb.Context}, &picking, nil)
			came := clock().Add(-3 * time.Minute)
			picking = newChat(t, snapshot(t, false, nil,
				row("u1", 1, userMsg("Hello"), inTurn("turn-1"), observedAt(came.Add(-time.Minute))),
				row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "completed", "outcome": "cancellation", "startedAt": 1000, "completedAt": 8000}),
				row("a1", 3, assistantMsg("Hi! What should we build?", false), inTurn("turn-1"), observedAt(came.Add(-time.Minute))),
				row("sw", 4, switched("codex", "GPT-5.2 Codex", "claude", "Sonnet 4.5"), observedAt(came)),
				row("u2", 5, userMsg("Pick up where Codex left off."), inTurn("turn-2"), observedAt(came)),
				row("turn-2", 6, obj{"kind": "turn", "turnId": "turn-2", "state": "completed", "outcome": "success", "durationMs": 4000}),
				row("a2", 7, assistantMsg("Reading the stream loop it was changing.", false), inTurn("turn-2"), observedAt(came)),
			))
			picking.SetAgents(hostAgents())
			picking.Rev.Touch()
			picking.SetOptions(chatOptions())
			picking.Rev.Touch()
			tester = pane(t, picking, host, 900, 640)
			tester.Frame()
			savePNG(t, "chat-switch-divider-"+pal.name, tester)
			openPicker(t, tester, "Model: Sonnet 4.5")
			savePNG(t, "chat-picker-"+pal.name, tester)

			// OpenCode lists the same models under two providers.
			clickAgentTile(t, tester, "OpenCode")
			savePNG(t, "chat-picker-providers-"+pal.name, tester)
			clickAgentTile(t, tester, "Gemini")
			savePNG(t, "chat-picker-unavailable-"+pal.name, tester)

			tester.Type("claude son")
			settle(tester)
			savePNG(t, "chat-picker-search-"+pal.name, tester)
			tester.Type("zzz")
			settle(tester)
			savePNG(t, "chat-picker-search-empty-"+pal.name, tester)

			clickAgentTile(t, tester, "Codex")
			clickModel(t, tester, "GPT-5.2")
			savePNG(t, "chat-picker-staged-"+pal.name, tester)
			picking.TargetPicked(nil, "Codex can't ask before it acts, so this chat stays on Claude while it asks for approval.")
			picking.Rev.Touch()
			settle(tester)
			savePNG(t, "chat-picker-refused-"+pal.name, tester)
			tester.Key(0, ui.KeyEscape)
			settle(tester)
			savePNG(t, "chat-picker-refused-closed-"+pal.name, tester)
			if at, ok := tester.Find("Model: GPT-5.2"); ok {
				tester.MoveTo(ui.Point{X: at.X + at.W/2, Y: at.Y + at.H/2})
				tester.Advance(2 * time.Second)
				tester.Frame()
				savePNG(t, "chat-picker-trigger-tooltip-"+pal.name, tester)
				tester.MoveTo(ui.Point{X: 0, Y: 0})
			}

			// A narrow split keeps the picker inside the pane.
			picking.TargetPicked(nil, "")
			picking.Rev.Touch()
			tester.Resize(380, 640)
			settle(tester)
			openPicker(t, tester, "Model: Sonnet 4.5")
			clickAgentTile(t, tester, "OpenCode")
			savePNG(t, "chat-picker-narrow-"+pal.name, tester)
			tester.Key(0, ui.KeyEscape)
			tester.Frame()

			const gone = `{"type":"end","error":{"code":"not_found","message":"Agent session not found"}}`
			missing := newChat(t, []byte(gone))
			tester = pane(t, missing, cb, 900, 640)
			tester.Frame()
			savePNG(t, "chat-missing-"+pal.name, tester)

			unsure := newChat(t, snapshot(t, false, nil,
				row("u1", 1, userMsg("Hello"), inTurn("turn-1")),
				row("turn-1", 2, obj{"kind": "turn", "turnId": "turn-1", "state": "completed", "outcome": "success", "durationMs": 3000}),
				row("a1", 3, assistantMsg("Hi! What should we build?", false), inTurn("turn-1")),
			))
			unsure.SetOptions(chatOptions())
			unsure.Rev.Touch()
			unsure.sending = &draft{id: "msg_1", text: "Ship it once the tests pass"}
			unsure.SendReplied(context.DeadlineExceeded)
			unsure.Rev.Touch()
			tester = pane(t, unsure, cb, 900, 640)
			tester.Frame()
			savePNG(t, "chat-unconfirmed-"+pal.name, tester)
			unsure.feed([]byte(gone))
			tester.Frame()
			savePNG(t, "chat-ended-"+pal.name, tester)
		})
	}
}
