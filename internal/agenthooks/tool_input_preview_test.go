package agenthooks

import (
	"strings"
	"testing"
)

func TestDeriveToolInputPreviewFollowsOrcaKeys(t *testing.T) {
	cases := []struct {
		name, tool string
		input      any
		want       string
	}{
		{"string input is its own preview", "Bash", "  ls -la  ", "ls -la"},
		{"first listed key wins", "Read", map[string]any{"path": "b.go", "file_path": "a.go"}, "a.go"},
		{"blank keys are skipped", "run_command", map[string]any{"CommandLine": "  ", "command": "make"}, "make"},
		{"notebook path takes precedence", "NotebookEdit", map[string]any{"notebook_path": "analysis.ipynb", "file_path": "old.ipynb"}, "analysis.ipynb"},
		{"notebook path falls back", "NotebookEdit", map[string]any{"notebook_path": " ", "file_path": "old.ipynb"}, "old.ipynb"},
		{"Claude skill", "Skill", map[string]any{"skill": "code-review"}, "code-review"},
		{"Qwen skill", "skill", map[string]any{"skill": "code-review"}, "code-review"},
		{"Gemini skill", "activate_skill", map[string]any{"name": "code-review"}, "code-review"},
		{"Codex patch shows first file", "apply_patch", map[string]any{"command": "*** Begin Patch\r\n*** Update File: path with spaces.go\r\n*** Add File: other.go\r\n*** End Patch"}, "path with spaces.go"},
		{"explicit patch path wins", "apply_patch", map[string]any{"path": "explicit.go", "command": "*** Begin Patch\n*** Delete File: other.go\n*** End Patch"}, "explicit.go"},
		{"partial patch is not previewed", "apply_patch", map[string]any{"command": "*** Begin Patch\n*** Update File: partial.go"}, ""},
		{"unknown tool has no preview", "Mystery", map[string]any{"command": "x"}, ""},
		{"no tool name has no preview", "", map[string]any{"command": "x"}, ""},
		{"lines fold to one", "Bash", map[string]any{"command": "go test \\\r\n\r\n  ./..."}, "go test \\   ./..."},
	}
	for _, c := range cases {
		if got := DeriveToolInputPreview(c.tool, c.input); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	if got := DeriveFallbackToolInputPreview(map[string]any{"url": "https://x", "query": "q"}); got != "q" {
		t.Errorf("fallback keys follow Orca's order: got %q", got)
	}
	long := strings.Repeat("é", MaxToolInputRunes+20)
	if got := DeriveToolInputPreview("Bash", long); len([]rune(got)) != MaxToolInputRunes {
		t.Errorf("preview not capped at %d runes: %d", MaxToolInputRunes, len([]rune(got)))
	}
}

func TestToolHooksCarryAnInputPreview(t *testing.T) {
	claude := NormalizeClaudePayload([]byte(`{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":{"command":"rm -rf build"}}`), "", 0)
	if claude == nil || claude.Kind != KindBlocked || claude.ToolName != "Bash" || claude.ToolInput != "rm -rf build" {
		t.Fatalf("claude permission event = %+v", claude)
	}
	codex := NormalizeCodexPayload([]byte(`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"exec_command","arguments":{"cmd":"cargo test"}}`), "", 0)
	if codex == nil || codex.ToolInput != "cargo test" {
		t.Fatalf("codex tool event = %+v", codex)
	}
	agy := NormalizeAntigravityPayload("PreToolUse", []byte(`{"conversationId":"c","toolCall":{"name":"custom_tool","args":{"path":"/repo/a.go"}}}`), "", 0)
	if agy == nil || agy.ToolInput != "/repo/a.go" {
		t.Fatalf("antigravity tool event falls back to common keys: %+v", agy)
	}
	stop := NormalizeClaudePayload([]byte(`{"hook_event_name":"Stop","session_id":"s","last_assistant_message":"done"}`), "", 0)
	if stop == nil || stop.ToolInput != "" {
		t.Fatalf("stop carries no tool input: %+v", stop)
	}
}
