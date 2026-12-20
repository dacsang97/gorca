package orcarpc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

// A staged switch goes to the host as Orca's target selection and comes
// back as the host stored it; clearing sends an explicit null.
func TestAgentSessionSetTargetStagesAndClears(t *testing.T) {
	const reason = "Gemini CLI isn't installed on this computer."
	answer := `{"ok":true,"value":{"stagedTargetSelection":{"agent":"codex","label":"Codex","modelLabel":"GPT-5","options":{"model":"gpt-5","fastMode":"true"},"permissionMode":"ask"}}}`
	client, stop := serveRenameFixture(t, func(renameFixtureRequest) Response {
		return Response{OK: true, Result: json.RawMessage(answer)}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	staged, err := client.AgentSessionSetTarget(ctx, "sess_1", &ChatTarget{
		Agent: "codex", Options: map[string]string{"model": "gpt-5", "fastMode": "true", "bogus": "x"}, PermissionMode: "ask",
		// The host names agents and models; a caller's labels are not sent.
		Label: "ignored", ModelLabel: "ignored",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := &ChatTarget{
		Agent: "codex", Label: "Codex", ModelLabel: "GPT-5",
		Options: map[string]string{"model": "gpt-5", "fastMode": "true"}, PermissionMode: "ask",
	}
	if !reflect.DeepEqual(staged, want) {
		t.Fatalf("staged %+v, want %+v", staged, want)
	}

	answer = `{"ok":true,"value":{"stagedTargetSelection":null}}`
	if cleared, err := client.AgentSessionSetTarget(ctx, "sess_1", nil); err != nil || cleared != nil {
		t.Fatalf("clearing returned %+v, %v", cleared, err)
	}

	answer = `{"ok":false,"refusal":{"code":"structured_agent_session_unsupported","message":"` + reason + `"}}`
	_, err = client.AgentSessionSetTarget(ctx, "sess_1", &ChatTarget{Agent: "gemini"})
	var refusal *AgentSessionRefusal
	if !errors.As(err, &refusal) || refusal.Code != "structured_agent_session_unsupported" || err.Error() != reason {
		t.Fatalf("a refused pick returned %v, want the host's words", err)
	}

	requests := stop()
	if len(requests) != 3 {
		t.Fatalf("the host was sent %d requests", len(requests))
	}
	first := requests[0]
	envelope, _ := first.Params["envelope"].(map[string]any)
	selection, _ := first.Params["targetSelection"].(map[string]any)
	operation, _ := envelope["clientOperationId"].(string)
	if first.Method != "agentSession.setTargetSelection" || envelope["sessionId"] != "sess_1" || operation == "" ||
		!reflect.DeepEqual(selection, map[string]any{
			"agent": "codex", "permissionMode": "ask",
			"options": map[string]any{"model": "gpt-5", "fastMode": "true", "bogus": "x"},
		}) {
		t.Fatalf("staging sent %+v", first)
	}
	if selection, sent := requests[1].Params["targetSelection"]; !sent || selection != nil {
		t.Fatalf("clearing sent %+v, want an explicit null selection", requests[1].Params)
	}
}

// `agentSession.options` names the chat's agent and the switch staged for
// its next message.
func TestAgentSessionOptionsReportTheStagedTarget(t *testing.T) {
	answer := `{"agent":"claude","models":[],"current":{"model":"opus","stagedTarget":{"agent":"codex","label":"Codex","options":{"model":"gpt-5","effort":"high"},"modelLabel":"GPT-5"}}}`
	client, stop := serveRenameFixture(t, func(renameFixtureRequest) Response {
		return Response{OK: true, Result: json.RawMessage(answer)}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	options, err := client.AgentSessionOptions(ctx, "sess_1")
	if err != nil {
		t.Fatal(err)
	}
	want := &ChatTarget{Agent: "codex", Label: "Codex", ModelLabel: "GPT-5", Options: map[string]string{"model": "gpt-5", "effort": "high"}}
	if options.Agent != "claude" || options.Current.Model != "opus" || !reflect.DeepEqual(options.Current.StagedTarget, want) {
		t.Fatalf("options: agent=%q current=%+v", options.Agent, options.Current)
	}

	answer = `{"models":[],"current":{}}`
	options, err = client.AgentSessionOptions(ctx, "sess_1")
	if err != nil || options.Current.StagedTarget != nil {
		t.Fatalf("a chat with nothing staged reported %+v (%v)", options.Current.StagedTarget, err)
	}
	stop()
}

// The journal decodes the divider of an agent switch, and follows the
// chat's agent and its staged switch from the frames that carry them.
func TestChatJournalFollowsAnAgentSwitch(t *testing.T) {
	var j ChatJournal
	snapshot := chatSnapshot(false, chatMessageRow("ask", 1, "user", "hi", 0))
	page := snapshot["page"].(map[string]any)
	page["agent"] = "claude"
	page["stagedTarget"] = map[string]any{"agent": "codex", "label": "Codex", "options": map[string]any{}}
	if !j.Apply(chatFrameJSON(t, snapshot)) {
		t.Fatal("the snapshot was refused")
	}
	if j.Agent != "claude" || j.StagedTarget == nil || j.StagedTarget.Agent != "codex" || j.StagedTarget.Label != "Codex" {
		t.Fatalf("after the snapshot: agent=%q staged=%+v", j.Agent, j.StagedTarget)
	}

	divider := map[string]any{
		"itemId": "harness-switch:fence-3", "revision": 0, "sequence": 2, "observedAt": 2,
		"body": map[string]any{
			"kind": "status", "presentation": "harness-switched", "text": "Switched from Claude to Codex",
			"harnessSwitch": map[string]any{"fromAgent": "claude", "toAgent": "codex", "fromModel": "Opus 4.7", "toModel": "GPT-5"},
		},
	}
	batch := chatBatch(true, divider)
	batch["fence"], batch["agent"], batch["stagedTarget"] = 3, "codex", nil
	if !j.Apply(chatFrameJSON(t, batch)) {
		t.Fatal("the batch was refused")
	}
	if j.Agent != "codex" || j.StagedTarget != nil || j.Fence != 3 {
		t.Fatalf("after the switch: agent=%q staged=%+v fence=%d", j.Agent, j.StagedTarget, j.Fence)
	}
	row := j.Row("harness-switch:fence-3")
	if row == nil {
		t.Fatal("the journal holds no divider")
	}
	body := row.Body
	want := ChatHarnessSwitch{FromAgent: "claude", ToAgent: "codex", FromModel: "Opus 4.7", ToModel: "GPT-5"}
	if body.Kind != "status" || body.Presentation != "harness-switched" || body.Text != "Switched from Claude to Codex" ||
		body.HarnessSwitch == nil || *body.HarnessSwitch != want || row.TurnItemID() != "" {
		t.Fatalf("divider: %+v (switch %+v)", body, body.HarnessSwitch)
	}

	// A host that says nothing of the agent leaves what the journal knows.
	if !j.Apply(chatFrameJSON(t, chatBatch(false))) || j.Agent != "codex" {
		t.Fatalf("a batch without an agent left agent=%q", j.Agent)
	}
}
