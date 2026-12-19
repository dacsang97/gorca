package orcadserver

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// What a chat's turn announces to a paired phone: a prompt that waits for the
// user, and the end of a turn the user did not stop. Provider output replayed
// after a restart rebuilds the chat without announcing anything.
func TestStructuredRelayMobileNotifications(t *testing.T) {
	const pane = "structured-agent-session-chat:31e06f7d-89fe-499a-ae6c-0affe198748c"
	approval := agentwire.Event{Kind: agentwire.PromptOpened, Prompt: &agentwire.Prompt{
		RequestID: "approve", Kind: agentwire.PromptApproval, Title: "Run git status", ToolName: "Bash",
		Options: []agentwire.PromptOption{{ID: "allow", Label: "Allow", Intent: agentwire.AllowOnce}},
	}}
	question := agentwire.Event{Kind: agentwire.PromptOpened, Prompt: &agentwire.Prompt{
		RequestID: "ask", Kind: agentwire.PromptQuestion, Title: "Deploy target?",
		Questions: []agentwire.Question{{ID: "q", Text: "Deploy target?", FreeText: true}},
	}}
	success := agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Completed}
	failed := agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Failed, Error: "boom"}

	for _, scenario := range []string{"live", "failed", "cancelled", "relay-exit", "replay", "live-after-replay"} {
		t.Run(scenario, func(t *testing.T) {
			c := newScriptedChat(t)
			// Expire the common sink's cooldown between inputs to exercise the producer's own dedup.
			expireCooldown := func() {
				c.s.mobileNotifications.mu.Lock()
				clear(c.s.mobileNotifications.last)
				c.s.mobileNotifications.mu.Unlock()
			}
			var want []string
			switch scenario {
			case "live":
				c.feed("approval", approval)
				for _, prompt := range c.rec.PendingPrompts {
					prompt.Resolved = true
				}
				expireCooldown()
				c.feed("approval", approval)
				for _, prompt := range c.rec.PendingPrompts {
					if !prompt.Resolved {
						t.Fatal("duplicate provider request reopened a resolved prompt")
					}
				}
				c.feed("question", question)
				if c.rec.Status != "running" {
					t.Fatalf("a prompt settled the active turn: %s", c.rec.Status)
				}
				c.feed("success", success)
				expireCooldown()
				c.feed("success", success)
				want = []string{"needs-input", "needs-input", "finished"}
			case "failed":
				c.feed("failed", failed)
			case "cancelled":
				// The user pressed Stop: a prompt the provider still raises is
				// declined for them and the turn's end is not news.
				c.rec.Stopping = true
				c.feed("question", question)
				if len(c.drv.answers) != 1 || !c.drv.answers[0].Cancelled || len(c.rec.PendingPrompts) != 0 {
					t.Fatalf("prompt of a stopping turn was shown: answers=%+v", c.drv.answers)
				}
				c.feed("success", success)
			case "relay-exit":
				c.m.finalizeExitedRelay(c.rec.SessionID)
				c.feed("success", success)
			case "replay", "live-after-replay":
				c.replayBytes = int64(len("question\n"))
				if scenario == "replay" {
					c.replayBytes += int64(len("success\n"))
				}
				c.feed("question", question)
				c.feed("success", success)
				if len(c.rec.PendingPrompts) != 1 {
					t.Fatal("replay did not rebuild the pending prompt")
				}
				if scenario == "live-after-replay" {
					want = []string{"finished"}
				}
			}
			if c.rec.Status != "idle" || c.rec.AwaitingTurnEnd {
				t.Fatalf("turn did not settle: status=%s awaiting=%t", c.rec.Status, c.rec.AwaitingTurnEnd)
			}
			events := c.s.mobileNotifications.missed(0, nil)
			if len(events) != len(want) {
				t.Fatalf("got events %+v, want states %v", events, want)
			}
			for i, event := range events {
				if event.AgentState != want[i] || event.PaneKey != pane || event.WorktreeID != "workspace" {
					t.Fatalf("event %d: %+v, want %s for %s in workspace", i, event, want[i], pane)
				}
			}
		})
	}
}
