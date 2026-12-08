package agenthooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func jsonLine(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestReadLastUserPromptFromAntigravityTranscript(t *testing.T) {
	path := writeTranscript(t,
		jsonLine(t, map[string]any{"source": "USER_EXPLICIT", "type": "USER_INPUT", "content": "<USER_REQUEST>\nfirst ask\n</USER_REQUEST>"}),
		jsonLine(t, map[string]any{"source": "MODEL", "type": "PLANNER_RESPONSE", "content": "working on it"}),
		jsonLine(t, map[string]any{"source": "USER", "type": "REQUEST", "content": "<ADDITIONAL_METADATA>x</ADDITIONAL_METADATA><USER_REQUEST> fix the sidebar </USER_REQUEST>"}),
		jsonLine(t, map[string]any{"source": "SYSTEM", "type": "USER_INPUT", "content": "not from the user"}),
		`not json`,
	)
	if got := ReadLastUserPromptFromTranscript(path); got != "fix the sidebar" {
		t.Fatalf("prompt = %q", got)
	}
	if got := ReadLastUserPromptFromTranscript(filepath.Join(t.TempDir(), "missing.jsonl")); got != "" {
		t.Fatalf("missing transcript prompt = %q", got)
	}
	if got := ReadLastUserPromptFromTranscript(""); got != "" {
		t.Fatalf("empty path prompt = %q", got)
	}
}

func TestReadLastAssistantFromTranscriptFormats(t *testing.T) {
	cases := []struct {
		name string
		line string
		want string
	}{
		{"agy planner response", jsonLine(t, map[string]any{"source": "MODEL", "type": "PLANNER_RESPONSE", "content": "All done."}), "All done."},
		{"assistant.message parts", jsonLine(t, map[string]any{"type": "assistant.message", "data": map[string]any{"content": []any{map[string]any{"type": "text", "text": " "}, map[string]any{"text": "second part"}}}}), "second part"},
		{"nested message", jsonLine(t, map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"text": "nested"}}}}), "nested"},
		{"role field", jsonLine(t, map[string]any{"role": "assistant", "content": "flat"}), "flat"},
		{"type assistant", jsonLine(t, map[string]any{"type": "assistant", "content": "typed"}), "typed"},
		{"user role", jsonLine(t, map[string]any{"role": "user", "content": "mine"}), ""},
		{"blank planner", jsonLine(t, map[string]any{"source": "MODEL", "type": "PLANNER_RESPONSE", "content": "  "}), ""},
	}
	for _, tc := range cases {
		if got := extractAssistantTextFromLine(tc.line); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The newest assistant line is found behind a long tool line, across many small chunks.
func TestTranscriptBackwardScanCrossesChunks(t *testing.T) {
	path := writeTranscript(t,
		`{"role":"assistant","content":"older"}`,
		jsonLine(t, map[string]any{"role": "assistant", "content": "latest 😀"}),
		jsonLine(t, map[string]any{"role": "tool", "content": strings.Repeat("x", 4096)}),
	)
	for _, chunk := range []int64{1, 7, 64, 1 << 16} {
		if got := scanFileLinesBackward(path, chunk, transcriptMaxScanBytes, extractAssistantTextFromLine); got != "latest 😀" {
			t.Fatalf("chunk %d: got %q", chunk, got)
		}
	}
	if got := ReadLastAssistantFromTranscript(path); got != "latest 😀" {
		t.Fatalf("default chunks: got %q", got)
	}
	// The scan budget bounds work: a match beyond it is treated as absent.
	if got := scanFileLinesBackward(path, 64, 1024, extractAssistantTextFromLine); got != "" {
		t.Fatalf("budget-limited scan = %q, want none", got)
	}
}

func TestNormalizeAntigravityTranscriptAndBackgroundFields(t *testing.T) {
	transcript := writeTranscript(t,
		jsonLine(t, map[string]any{"source": "USER_EXPLICIT", "type": "USER_INPUT", "content": "<USER_REQUEST>Summarize the logs</USER_REQUEST>"}),
		jsonLine(t, map[string]any{"source": "MODEL", "type": "PLANNER_RESPONSE", "content": "The logs show two errors."}),
	)
	tp := `"transcriptPath":` + jsonLine(t, transcript)

	ev := NormalizeAntigravityPayload("PreInvocation", []byte(`{"conversationId":"c1",`+tp+`}`), "", 0)
	if ev.TitleSource != "Summarize the logs" || ev.HasUserInput {
		t.Fatalf("prompt from transcript: %+v", ev)
	}
	ev = NormalizeAntigravityPayload("PreInvocation", []byte(`{"conversationId":"c1","lastUserInput":"typed prompt",`+tp+`}`), "", 0)
	if ev.TitleSource != "typed prompt" {
		t.Fatalf("lastUserInput must win over the transcript: %+v", ev)
	}

	ev = NormalizeAntigravityPayload("Stop", []byte(`{"conversationId":"c1","fullyIdle":true,`+tp+`}`), "", 0)
	if ev.Kind != KindTurnEnd || ev.LastAssistantMessage != "The logs show two errors." {
		t.Fatalf("final Stop: %+v", ev)
	}
	ev = NormalizeAntigravityPayload("Stop", []byte(`{"conversationId":"c1","fullyIdle":true,"last_assistant_message":"from payload",`+tp+`}`), "", 0)
	if ev.LastAssistantMessage != "from payload" {
		t.Fatalf("payload message must win: %+v", ev)
	}
	ev = NormalizeAntigravityPayload("Stop", []byte(`{"conversationId":"c1","fullyIdle":false,`+tp+`}`), "", 0)
	if ev.Kind != KindWorking || !ev.StopStillBusy || ev.LastAssistantMessage != "" {
		t.Fatalf("busy Stop: %+v", ev)
	}

	cmd := `"conversationId":"c1","stepIdx":2,"toolCall":{"name":"run_command","args":{"CommandLine":"sleep 600","IsDaemon":false}}`
	ev = NormalizeAntigravityPayload("PreToolUse", []byte(`{`+cmd+`}`), "", 0)
	if ev.BackgroundCommandKey != "c1:2" || ev.BackgroundCommandEnded {
		t.Fatalf("run_command PreToolUse: %+v", ev)
	}
	ev = NormalizeAntigravityPayload("PostToolUse", []byte(`{`+cmd+`}`), "", 0)
	if ev.BackgroundCommandKey != "c1:2" || !ev.BackgroundCommandEnded {
		t.Fatalf("run_command PostToolUse: %+v", ev)
	}
	ev = NormalizeAntigravityPayload("PreToolUse", []byte(`{"conversationId":"c1","stepIdx":3,"toolCall":{"name":"run_command","args":{"IsDaemon":true}}}`), "", 0)
	if ev.BackgroundCommandKey != "" {
		t.Fatalf("daemons are never expected to finish: %+v", ev)
	}
	ev = NormalizeAntigravityPayload("PreToolUse", []byte(`{"conversationId":"c1","stepIdx":4,"toolCall":{"name":"view_file","args":{}}}`), "", 0)
	if ev.BackgroundCommandKey != "" {
		t.Fatalf("only run_command is tracked: %+v", ev)
	}
}
