package automations

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/ui"
)

func eventSubmission(t *testing.T, d *EditorDraft) map[string]any {
	t.Helper()
	sub, msg := BuildEditorSubmission(d, MachineInfo{})
	if msg != "" {
		t.Fatal(msg)
	}
	return sub.Payload
}

func TestEventEditorCreateAndChangeScope(t *testing.T) {
	s := NewState()
	s.OpenCreateForBot("", "bot-1", nil)
	d := &s.Editor
	d.Name.Set("Review")
	d.PromptBuf.Set(ui.NewTextBuffer("Check this change."))
	d.Preset.Set("events")
	d.addEvent("github", "ci_failed")
	rule := d.events.Peek()[0]
	rule.in.Set("owner/repo")
	if _, msg := BuildEditorSubmission(d, MachineInfo{}); msg == "" {
		t.Fatal("a repository cannot stand in for a specific PR on CI failure")
	}
	rule.subject.Set("owner/repo#123")
	p := eventSubmission(t, d)
	if p["rrule"] != nil || p["dtstart"] != nil || !d.canReplyToEvent() {
		t.Fatalf("event-only PR created with wrong schedule or reply capability: %v", p)
	}
	rule.kind.Set("workflow_finished")
	rule.run.Set("123")
	if d.canReplyToEvent() {
		t.Fatal("a workflow run has no issue thread")
	}
	d.addEvent("discord", "mentioned")
	discord := d.events.Peek()[1]
	discord.in.Set("bad ID")
	if _, msg := BuildEditorSubmission(d, MachineInfo{}); msg == "" {
		t.Fatal("accepted an invalid Discord server")
	}
	discord.kind.Set("dm")
	discord.contains.Set("please review")
	d.Preset.Set("daily")
	p = eventSubmission(t, d)
	raw := p["on"].([]json.RawMessage)
	if !d.canReplyToEvent() || p["rrule"] == nil || len(raw) != 2 || bytes.Contains(raw[0], []byte(`"subject"`)) || bytes.Contains(raw[1], []byte(`"in"`)) || !bytes.Contains(raw[1], []byte(`"please review"`)) {
		t.Fatalf("mixed schedule submitted hidden filters or lost message filter: %v %s", p["rrule"], raw)
	}
}

func TestEventEditorWebhookDraftSurvivesPolling(t *testing.T) {
	s := NewState()
	polled(s, "completed")
	tt := mount(t, s, Callbacks{})
	s.OpenCreateForBot("", "bot-1", nil)
	d := &s.Editor
	d.Name.Set("Deploy")
	d.PromptBuf.Set(ui.NewTextBuffer("Check the deployment."))
	d.Preset.Set("events")
	d.addEvent("webhook", "call")
	hook := d.events.Peek()[0].hook
	hook.pick.Set("deployment.id, result")
	condition := hook.newCondition(webhookCondition{Op: "in"})
	hook.conditions.Set([]*draftCondition{condition})
	tt.Frame()
	if _, msg := BuildEditorSubmission(d, MachineInfo{}); msg == "" {
		t.Fatal("submitted an empty webhook condition")
	}
	condition.path.Set("deployment.state")
	condition.match.Set("failed, cancelled")
	polled(s, "dispatch_failed")
	tt.Frame()
	p := eventSubmission(t, d)
	raw := p["on"].([]json.RawMessage)
	if d.canReplyToEvent() || len(raw) != 1 || !bytes.Contains(raw[0], []byte(`"values":["failed","cancelled"]`)) ||
		!bytes.Contains(raw[0], []byte(`"pick":["deployment.id","result"]`)) || bytes.Contains(raw[0], []byte(`"id":`)) {
		t.Fatalf("webhook scope or fields lost while polling: %s", raw)
	}
	checkReactive(t, tt)
}

func TestEventEditorPreservesWebhookAndClearsLastRule(t *testing.T) {
	var item orcarpc.AutomationItem
	if err := json.Unmarshal([]byte(`{"id":"a","name":"Triage","prompt":"Triage the event.","bot":{"botId":"bot-1"},"on":[{"id":"wh-wh_abcdefghijklmnop","rev":7,"source":"webhook","event":"call","where":[{"path":"action","op":"in","values":["open","review,please"]}],"pick":["issue.title"],"subjectFrom":"issue.id","subject":"12","extra":{"future":true}}]}`), &item); err != nil {
		t.Fatal(err)
	}
	s := NewState()
	s.OpenEditModal(HostAutomationRow{Automation: item})
	d := &s.Editor
	d.Name.Set("Changed")
	if p := eventSubmission(t, d); p["on"] != nil || p["rrule"] != nil || d.canReplyToEvent() {
		t.Fatalf("renaming a webhook changed triggers or enabled replies: %v", p)
	}
	hook := d.events.Peek()[0]
	d.addEvent("discord", "dm")
	raw := eventSubmission(t, d)["on"].([]json.RawMessage)
	if len(raw) != 2 || !bytes.Equal(raw[0], item.On[0].Raw) {
		t.Fatalf("adding a sibling changed the webhook: %s", raw)
	}
	d.removeEvent(d.events.Peek()[1])
	hook.contains.Set("triage")
	raw = eventSubmission(t, d)["on"].([]json.RawMessage)
	for _, part := range []string{`"textContains":"triage"`, `"review,please"`, `"rev":7`, `"future":true`, `"pick":["issue.title"]`, `"subjectFrom":"issue.id"`} {
		if !bytes.Contains(raw[0], []byte(part)) {
			t.Fatalf("webhook lost %s: %s", part, raw)
		}
	}
	hook.contains.Set("")
	if p := eventSubmission(t, d); p["on"] != nil {
		t.Fatal("reverting edits would still bump the webhook revision")
	}
	d.removeEvent(hook)
	if _, msg := BuildEditorSubmission(d, MachineInfo{}); msg == "" {
		t.Fatal("allowed saving without any trigger")
	}
	d.Preset.Set("daily")
	d.TimeHHMM.Set("00:00")
	p := eventSubmission(t, d)
	on, _ := json.Marshal(p["on"])
	start, _ := p["dtstart"].(int64)
	if string(on) != "[]" || p["rrule"] == nil || start <= 0 || start >= eventOnlySentinelMS {
		t.Fatalf("removing the last rule did not activate the midnight schedule: %v", p)
	}
}

func TestEventEditorKeepsLegacyRulesAndWaitDeadline(t *testing.T) {
	s := NewState()
	item := orcarpc.AutomationItem{
		ID: "a", Name: "Check", Prompt: "Check this.", Bot: &orcarpc.AutomationBotWire{BotID: "bot-1"},
		On: []orcarpc.AutomationEventTriggerWire{{Source: "webhook", Event: "call"}},
	}
	s.OpenEditModal(HostAutomationRow{Automation: item})
	d := &s.Editor
	d.Name.Set("Renamed")
	if p := eventSubmission(t, d); p["on"] != nil {
		t.Fatal("a webhook summary replaced the host's complete rule")
	}
	d.addEvent("discord", "dm")
	if _, msg := BuildEditorSubmission(d, MachineInfo{}); msg == "" {
		t.Fatal("an incomplete webhook would be overwritten")
	}
	item.Once = json.RawMessage(`{"by":1800000000000}`)
	item.On = []orcarpc.AutomationEventTriggerWire{{Source: "discord", Event: "dm"}}
	s.OpenEditModal(HostAutomationRow{Automation: item})
	d.Name.Set("Wait for a message")
	p := eventSubmission(t, d)
	if !d.canReplyToEvent() || p["once"] != nil || p["on"] != nil || p["rrule"] != nil {
		t.Fatalf("saved wait lost the event or changed its deadline: %v", p)
	}
}
