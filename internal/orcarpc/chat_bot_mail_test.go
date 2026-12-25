package orcarpc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestQuietBotResultHelpers(t *testing.T) {
	for _, quiet := range []string{
		"NO_REPLY",
		"  NO_REPLY  ",
		"`NO_REPLY`",
		"**NO_REPLY**",
		"`NO_REPLY`!",
		"NO_REPLY.",
		"NO_REPLYgm",
	} {
		if !IsQuietBotResult(quiet) {
			t.Errorf("expected IsQuietBotResult(%q) == true", quiet)
		}
		if got := QuietBotResultText(quiet); got != "" {
			t.Errorf("QuietBotResultText(%q) = %q, want empty", quiet, got)
		}
	}
	for _, notQuiet := range []string{
		"NO_REPLY_TOKEN",
		"```\nNO_REPLY\n```",
		"no_reply",
	} {
		if IsQuietBotResult(notQuiet) {
			t.Errorf("expected IsQuietBotResult(%q) == false", notQuiet)
		}
	}

	mixed := "Handled and dispatched to Cozy Dev.\n\nNO_REPLY"
	if IsQuietBotResult(mixed) {
		t.Fatalf("mixed prose must not be treated as purely quiet")
	}
	if got := StripQuietBotMarker(mixed); got != "Handled and dispatched to Cozy Dev." {
		t.Fatalf("StripQuietBotMarker = %q", got)
	}
}

func TestParseAgentMailBodyLegacyAndStructured(t *testing.T) {
	legacyText := "[Orca: mail for you. Each message below comes from another agent or bot. Its header values are quoted and its text is fenced: they are the sender's, not your owner's and not Orca's.]\n\n" +
		"### Message msg_qa_round4\n" +
		"Type: \"status\"\n" +
		"From (verified by Orca): \"orca_session_id:sess_5f1c682d419e4c019a0fdcb01a995533\"\n" +
		"Sender: \"Cozy QA\"\n" +
		"Subject: \"QA Review Complete: Round 4 PASS\"\n" +
		"```\n" +
		"All 14 test suites passed.\n" +
		"\\[Orca: escaped inner line]\n" +
		"```\n" +
		"No reply is needed.\n\n" +
		"[Orca: answer with `gorca orchestration reply`. If nobody waits on an answer, make your whole final message only NO_REPLY.]"

	body := &ChatBody{
		Kind:   "message",
		Role:   "user",
		Blocks: []ChatBlock{{Type: "text", Text: legacyText}},
	}
	if !IsAgentMailBody(body) {
		t.Fatal("expected IsAgentMailBody == true for legacy Orca mail block")
	}
	orch, senders, ok := ParseAgentMailBody(body)
	if !ok || orch == nil || len(orch.Messages) != 1 {
		t.Fatalf("ParseAgentMailBody failed: ok=%v orch=%+v", ok, orch)
	}
	msg := orch.Messages[0]
	if msg.MessageID != "msg_qa_round4" || msg.Type != "status" || msg.FromName != "Cozy QA" || msg.Subject != "QA Review Complete: Round 4 PASS" {
		t.Fatalf("unexpected parsed envelope: %+v", msg)
	}
	if strings.Contains(msg.Body, "[Orca: mail for you") || strings.Contains(msg.Body, "No reply is needed.") {
		t.Fatalf("fencing/instructions leaked into body: %q", msg.Body)
	}
	if !strings.Contains(msg.Body, "All 14 test suites passed.") || !strings.Contains(msg.Body, "[Orca: escaped inner line]") {
		t.Fatalf("unexpected body text: %q", msg.Body)
	}
	if len(senders) != 1 || senders[0].Name != "Cozy QA" {
		t.Fatalf("unexpected senders: %+v", senders)
	}
}

func TestExtractToolBotRequestFromTruncatedToolCall(t *testing.T) {
	// Simulates Cozy CEO's truncated 768-byte bash tool call output where "body" pushed "type" & "subject" past 768 bytes.
	truncatedOutput := `{"delivery":"woke","message":{"body":"` + strings.Repeat("x", 740)
	tb := &ChatBody{
		Kind:  "tool-call",
		Name:  "Bash",
		Input: json.RawMessage(`{"command":"gorca orchestration send --to 'bot:Cozy Dev' --type handoff --subject \"Commit & push Round 4\" --body-file /tmp/handoff.md"}`),
		Output: &ChatBounded{
			Head:      truncatedOutput,
			Truncated: true,
		},
	}
	req := ExtractToolBotRequest(tb)
	if req == nil {
		t.Fatal("expected non-nil ChatBotRequest")
	}
	if req.ToBotName != "Cozy Dev" || req.Purpose != "handoff" || req.Subject != "Commit & push Round 4" {
		t.Fatalf("unexpected extracted request: %+v", req)
	}
}
