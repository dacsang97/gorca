package orcadserver

import (
	"fmt"
	"testing"

	"github.com/dacsang97/gorca/internal/agenthooks"
)

func TestAntigravitySwarmWaitHoldsPane(t *testing.T) {
	m := &agentHookManager{}
	var b paneHookBinding
	send := func(event, payload string) {
		m.applyEventLocked(&b, *agenthooks.NormalizeAntigravityPayload(event, []byte(payload), "", 0))
	}
	send("PreInvocation", `{"conversationId":"child","parentConversationId":"lead"}`)
	if b.Active {
		t.Fatal("first child callback claimed the pane")
	}
	send("PreInvocation", `{"conversationId":"lead","lastUserInput":"start swarm"}`)
	send("PreToolUse", `{"conversationId":"lead","toolCall":{"name":"swarm_wait"}}`)
	send("PostToolUse", `{"conversationId":"lead","toolCall":{"name":"post_message"}}`)
	send("Stop", `{"conversationId":"lead","fullyIdle":true,"terminationReason":"TERMINAL_CUSTOM_HOOK"}`)
	send("Stop", `{"conversationId":"child","rootConversationId":"lead","fullyIdle":true}`)
	if b.ActiveSessionID != "lead" || b.State != "working" || b.CurrentTurnEnded {
		t.Fatalf("parked lead stopped early: %s %s", b.ActiveSessionID, b.State)
	}
	send("PreInvocation", `{"conversationId":"lead"}`)
	send("PreToolUse", `{"conversationId":"lead","toolCall":{"name":"swarm_wait"}}`)
	send("Stop", `{"conversationId":"lead","fullyIdle":true,"terminationReason":"USER_CANCELED"}`)
	if b.State != "done" {
		t.Fatal("canceled swarm did not settle")
	}
}

func TestAntigravityOSCSettlesOnlyAfterLastHelper(t *testing.T) {
	m := &agentHookManager{}
	var b paneHookBinding
	send := func(event, payload string) {
		m.applyEventLocked(&b, *agenthooks.NormalizeAntigravityPayload(event, []byte(payload), "", 0))
	}
	send("PreInvocation", `{"conversationId":"lead","lastUserInput":"start helpers"}`)
	send("PreToolUse", `{"conversationId":"lead","toolCall":{"name":"invoke_subagent"}}`)
	send("PreInvocation", `{"conversationId":"one"}`)
	send("PreInvocation", `{"conversationId":"two"}`)
	send("Stop", `{"conversationId":"lead","fullyIdle":false}`)
	stamp := b.AntigravityHelperHoldMS
	raw := fmt.Sprintf(`{"state":"done","programStateAt":%d}`, stamp)
	send("Stop", `{"conversationId":"one","fullyIdle":true}`)
	if b.antigravityProgramDoneAt(raw, stamp+3000) != 0 {
		t.Fatal("pane settled with one helper still open")
	}
	send("Stop", `{"conversationId":"two","fullyIdle":true}`)
	if b.antigravityProgramDoneAt(raw, b.AntigravityHelpersIdleMS) != 0 {
		t.Fatal("pane settled inside parent wake grace")
	}
	if b.antigravityProgramDoneAt(raw, b.AntigravityHelpersIdleMS+3000) == 0 {
		t.Fatal("pane did not settle after helpers ended")
	}
	send("PreInvocation", `{"conversationId":"lead"}`)
	if b.antigravityProgramDoneAt(raw, stamp+4000) != 0 {
		t.Fatal("stale OSC verdict settled the resumed lead")
	}
}
