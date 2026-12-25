package agenthooks

import (
	"encoding/json"
	"os"
	"testing"
)

func TestClaudeChildLifecycleFixtures(t *testing.T) {
	for _, tt := range []struct {
		payload, id, state, label, teammate string
	}{
		{`{"hook_event_name":"SubagentStart","session_id":"lead","agent_id":"a1585ba7d93704919","agent_type":"general-purpose"}`, "a1585ba7d93704919", "working", "general-purpose", ""},
		{`{"hook_event_name":"PermissionRequest","session_id":"lead","agent_id":"a1585ba7d93704919","agent_type":"general-purpose","tool_name":"Bash","tool_input":{"command":"private"}}`, "a1585ba7d93704919", "waiting", "general-purpose", ""},
		{`{"hook_event_name":"PostToolBatch","session_id":"lead","agent_id":"a1585ba7d93704919","agent_type":"general-purpose","tool_calls":[]}`, "a1585ba7d93704919", "working", "general-purpose", ""},
		{`{"hook_event_name":"StopFailure","session_id":"lead","agent_id":"a1585ba7d93704919"}`, "a1585ba7d93704919", "done", "", ""},
		{`{"hook_event_name":"SubagentStop","session_id":"lead","agent_id":"a1585ba7d93704919","agent_type":"general-purpose","last_assistant_message":"private"}`, "a1585ba7d93704919", "done", "general-purpose", ""},
		{`{"hook_event_name":"TeammateIdle","session_id":"lead","teammate_name":"review-worker","team_name":"workers"}`, "", "idle", "", "review-worker"},
	} {
		ev := NormalizeClaudePayload([]byte(tt.payload), "rt", 911)
		if ev == nil || ev.Kind != KindChildUpdate || ev.Provider != ProviderClaude || ev.SessionID != "lead" ||
			ev.ChildID != tt.id || ev.ChildState != tt.state || ev.ChildLabel != tt.label || ev.ChildTeammateName != tt.teammate {
			t.Fatalf("%s: unexpected child update %+v", tt.payload, ev)
		}
		if ev.ToolInput != "" || ev.ToolName != "" || ev.LastAssistantMessage != "" || ev.TitleSource != "" {
			t.Fatalf("child update exposed foreground payload fields: %+v", ev)
		}
	}
	if ev := NormalizeClaudePayload([]byte(`{"hook_event_name":"Stop","session_id":"lead","agent_id":"a1585ba7d93704919"}`), "", 0); ev != nil {
		t.Fatalf("Claude child Stop without lifecycle evidence became foreground: %+v", ev)
	}
}

func TestCodexChildHookFixtures(t *testing.T) {
	const lead = "019a8f4b-2c1d-7e00-9a00-000000000000"
	const child = "019a8f4b-2c1d-7e00-9a00-000000000001"
	for _, tt := range []struct {
		event, fields, state, label string
	}{
		{"SubagentStart", `,"agent_type":"explorer"`, "working", "explorer"},
		{"PermissionRequest", `,"tool_name":"Bash","tool_input":{"command":"private"}`, "waiting", ""},
		{"PreToolUse", `,"tool_name":"request_user_input"`, "waiting", ""},
		{"PostToolUse", `,"tool_name":"Bash"`, "working", ""},
		{"SubagentStop", `,"last_assistant_message":"private"`, "done", ""},
	} {
		raw := `{"hook_event_name":"` + tt.event + `","session_id":"` + lead + `","agent_id":"` + child + `"` + tt.fields + `}`
		ev := NormalizeCodexPayload([]byte(raw), "rt", 911)
		if ev == nil || ev.Kind != KindChildUpdate || ev.Provider != ProviderCodex || ev.ChildState != tt.state ||
			ev.ChildID != child || ev.SessionID != lead || ev.ChildLabel != tt.label || ev.AgentPID != 911 || ev.TargetRuntimeID != "rt" {
			t.Fatalf("%s: unexpected child update %+v", tt.event, ev)
		}
		if ev.ToolInput != "" || ev.ToolName != "" || ev.LastAssistantMessage != "" || ev.CodexTranscriptPath != "" {
			t.Fatalf("child update exposed foreground payload fields: %+v", ev)
		}
	}
	for _, raw := range []string{
		`{"hook_event_name":"SubagentStart","session_id":"lead"}`,
		`{"hook_event_name":"SessionStart","session_id":"child","agent_id":"child"}`,
		`{"hook_event_name":"PermissionRequest","agent_id":"child"}`,
	} {
		if ev := NormalizeCodexPayload([]byte(raw), "", 0); ev != nil {
			t.Fatalf("invalid or unbound child event %s became %+v", raw, ev)
		}
	}
}

func TestClaudeChildHookInstallVersionGate(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home := t.TempDir()
	for _, tt := range []struct {
		version            string
		start, idle, batch bool
	}{
		{"2.1.118", true, true, true},
		{"2.0.42", false, false, false},
	} {
		if err := InstallClaudeHooks(home, "darwin", tt.version, nil); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(claudeSettingsJSONPath(home))
		if err != nil {
			t.Fatal(err)
		}
		var settings struct {
			Hooks map[string]json.RawMessage `json:"hooks"`
		}
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]bool{
			"SubagentStart": tt.start, "TeammateIdle": tt.idle, "PostToolBatch": tt.batch, "SubagentStop": true,
		} {
			if _, got := settings.Hooks[name]; got != want {
				t.Errorf("Claude %s: hook %s installed = %v; want %v", tt.version, name, got, want)
			}
		}
	}
}

func TestClaudePromptHookRetainsAsyncWhenVersionIsUnknown(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home := t.TempDir()
	for _, step := range []struct {
		version string
		async   bool
	}{
		{"", false},
		{"2.1.280", true},
		{"", true},
		{"2.1.279", false},
		{"", false},
	} {
		if err := InstallClaudeHooks(home, "darwin", step.version, nil); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(claudeSettingsJSONPath(home))
		if err != nil {
			t.Fatal(err)
		}
		var settings struct {
			Hooks map[string][]struct {
				Hooks []struct {
					Async bool `json:"async"`
				} `json:"hooks"`
			} `json:"hooks"`
		}
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
		groups := settings.Hooks["UserPromptSubmit"]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].Async != step.async {
			t.Fatalf("Claude %q: want one prompt hook with async=%v, got %+v", step.version, step.async, groups)
		}
	}
}

func TestClaudeChildToolHooksAreNotLifecycleEvidence(t *testing.T) {
	for event, want := range map[string]bool{
		"SubagentStart": false, "SubagentStop": false,
		"PreToolUse": true, "PermissionRequest": true, "PostToolUse": true, "PostToolBatch": true,
	} {
		raw := `{"hook_event_name":"` + event + `","session_id":"lead","agent_id":"a1b1d1b5d1b0ecfc9","agent_type":"web-fetch","tool_name":"WebFetch"}`
		ev := NormalizeClaudePayload([]byte(raw), "", 0)
		if ev == nil || ev.ChildToolActivity != want {
			t.Fatalf("%s: want ChildToolActivity=%v, got %+v", event, want, ev)
		}
	}
}
