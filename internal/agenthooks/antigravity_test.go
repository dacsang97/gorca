package agenthooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const antigravityUserHooksJSON = `{
  "orca-status": {
    "Stop": [
      { "type": "command", "command": "/bin/sh -c 'orca stop'", "timeout": 10 }
    ]
  },
  "my-bundle": {
    "PreToolUse": [
      { "matcher": "run_command", "hooks": [ { "type": "command", "command": "echo mine" } ] }
    ]
  }
}
`

func antigravityTestHome(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("these tests run the POSIX hook scripts with /bin/sh")
	}
	return t.TempDir()
}

func readAntigravityConfig(t *testing.T, home string) map[string]map[string][]map[string]any {
	t.Helper()
	raw, err := os.ReadFile(antigravityHooksJSONPath(home))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]map[string][]map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("hooks.json is not valid JSON: %v\n%s", err, raw)
	}
	return out
}

func TestAntigravityInstallMergesIdempotentlyAndRemovesCleanly(t *testing.T) {
	home := antigravityTestHome(t)
	backups := newPristineBackupStore(filepath.Join(home, "state"))
	cfgPath := antigravityHooksJSONPath(home)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(antigravityUserHooksJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := InstallAntigravityHooks(home, runtime.GOOS, backups); err != nil {
		t.Fatalf("install: %v", err)
	}
	cfg := readAntigravityConfig(t, home)
	if got := cfg["orca-status"]["Stop"][0]["command"]; got != "/bin/sh -c 'orca stop'" {
		t.Fatalf("Orca bundle was not preserved: %v", cfg["orca-status"])
	}
	if got := cfg["my-bundle"]["PreToolUse"][0]["matcher"]; got != "run_command" {
		t.Fatalf("user bundle was not preserved: %v", cfg["my-bundle"])
	}
	ours := cfg[antigravityHookBundleName]
	for _, spec := range antigravityManagedEvents {
		defs := ours[spec.Name]
		if len(defs) != 1 {
			t.Fatalf("%s: want one GOrca definition, got %v", spec.Name, defs)
		}
		def := defs[0]
		if spec.Tool {
			if def["matcher"] != "*" {
				t.Fatalf("%s: tool event needs matcher *, got %v", spec.Name, def)
			}
			def = def["hooks"].([]any)[0].(map[string]any)
		}
		if def["command"] != BuildAntigravityHookCommand(spec.Name) || def["type"] != "command" || def["timeout"] != float64(10) {
			t.Fatalf("%s: unexpected definition %v", spec.Name, def)
		}
	}
	scriptPath := antigravityManagedScriptPath(home, runtime.GOOS)
	if _, err := os.Stat(scriptPath); err != nil {
		t.Fatalf("managed script missing: %v", err)
	}

	installed, _ := os.ReadFile(cfgPath)
	if err := InstallAntigravityHooks(home, runtime.GOOS, backups); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	again, _ := os.ReadFile(cfgPath)
	if !bytes.Equal(installed, again) {
		t.Fatalf("reinstall rewrote hooks.json:\n%s\n---\n%s", installed, again)
	}

	// A user handler added to GOrca's own bundle survives repair and removal.
	var top map[string]any
	_ = json.Unmarshal(again, &top)
	bundle := top[antigravityHookBundleName].(map[string]any)
	bundle["PostToolUse"] = append([]any{map[string]any{"matcher": "*", "hooks": []any{map[string]any{"type": "command", "command": "echo user-post"}}}}, bundle["PostToolUse"].([]any)...)
	edited, _ := json.MarshalIndent(top, "", "  ")
	if err := os.WriteFile(cfgPath, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := InstallAntigravityHooks(home, runtime.GOOS, backups); err != nil {
		t.Fatalf("repair: %v", err)
	}
	if defs := readAntigravityConfig(t, home)[antigravityHookBundleName]["PostToolUse"]; len(defs) != 2 {
		t.Fatalf("repair dropped or duplicated PostToolUse handlers: %v", defs)
	}

	if err := RemoveAntigravityHooks(home, runtime.GOOS, backups); err != nil {
		t.Fatalf("remove: %v", err)
	}
	cfg = readAntigravityConfig(t, home)
	left := cfg[antigravityHookBundleName]
	if len(left) != 1 || len(left["PostToolUse"]) != 1 {
		t.Fatalf("remove should keep only the user handler in GOrca's bundle: %v", left)
	}
	if cfg["orca-status"] == nil || cfg["my-bundle"] == nil {
		t.Fatalf("remove touched other bundles: %v", cfg)
	}
	raw, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(raw), "antigravity-hook.sh") {
		t.Fatalf("GOrca command left behind:\n%s", raw)
	}
	if _, err := os.Stat(scriptPath); !os.IsNotExist(err) {
		t.Fatalf("managed script not removed: %v", err)
	}
}

func TestAntigravityRemoveRestoresPristineBytes(t *testing.T) {
	home := antigravityTestHome(t)
	backups := newPristineBackupStore(filepath.Join(home, "state"))
	cfgPath := antigravityHooksJSONPath(home)
	_ = os.MkdirAll(filepath.Dir(cfgPath), 0o700)
	if err := os.WriteFile(cfgPath, []byte(antigravityUserHooksJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := InstallAntigravityHooks(home, runtime.GOOS, backups); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAntigravityHooks(home, runtime.GOOS, backups); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(cfgPath)
	if string(got) != antigravityUserHooksJSON {
		t.Fatalf("remove did not restore the original bytes:\n%s", got)
	}

	// A missing hooks.json is created on install and not resurrected by remove.
	home2 := antigravityTestHome(t)
	if err := InstallAntigravityHooks(home2, runtime.GOOS, nil); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAntigravityHooks(home2, runtime.GOOS, nil); err != nil {
		t.Fatal(err)
	}
	if cfg := readAntigravityConfig(t, home2); len(cfg) != 0 {
		t.Fatalf("remove left entries in a GOrca-created hooks.json: %v", cfg)
	}
}

func TestAntigravityInstallRefusesUnparseableConfig(t *testing.T) {
	home := antigravityTestHome(t)
	cfgPath := antigravityHooksJSONPath(home)
	_ = os.MkdirAll(filepath.Dir(cfgPath), 0o700)
	if err := os.WriteFile(cfgPath, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := InstallAntigravityHooks(home, runtime.GOOS, nil); err == nil {
		t.Fatal("install overwrote an unparseable hooks.json")
	}
	if got, _ := os.ReadFile(cfgPath); string(got) != "{ not json" {
		t.Fatalf("unparseable hooks.json was modified: %s", got)
	}
}

func runAntigravityHookCommand(t *testing.T, home, event string, env ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", BuildAntigravityHookCommand(event))
	cmd.Env = append([]string{"HOME=" + home, "PATH=/usr/bin:/bin"}, env...)
	cmd.Stdin = strings.NewReader(`{"conversationId":"c1"}`)
	out, err := cmd.Output()
	code := 0
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("%s: %v", event, err)
	}
	return string(out), code
}

func TestAntigravityHookOutputContract(t *testing.T) {
	home := antigravityTestHome(t)
	want := map[string]string{
		"PreInvocation":  "{}\n",
		"PostInvocation": "{}\n",
		"PreToolUse":     "{\"decision\":\"allow\"}\n",
		"PostToolUse":    "{}\n",
		"Stop":           AntigravityStopDecision + "\n",
	}

	// Before install, the missing PreToolUse script must still defer to agy's policy.
	for event, decision := range want {
		out, code := runAntigravityHookCommand(t, home, event)
		wantMissing := ""
		if event == "PreToolUse" {
			wantMissing = decision
		}
		if out != wantMissing || code != 0 {
			t.Errorf("missing script, %s: stdout=%q code=%d, want %q code 0", event, out, code, wantMissing)
		}
	}

	if err := InstallAntigravityHooks(home, runtime.GOOS, nil); err != nil {
		t.Fatal(err)
	}
	// Outside a GOrca pane, and with a failing helper inside one, agy gets exactly its decision.
	failingHelper := filepath.Join(home, "failing-helper")
	if err := os.WriteFile(failingHelper, []byte("#!/bin/sh\necho garbage\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for event, decision := range want {
		for _, env := range [][]string{
			nil,
			{EnvHookAuth + "=x", EnvHookDiscovery + "=/nonexistent", EnvHookHelper + "=" + failingHelper},
		} {
			out, code := runAntigravityHookCommand(t, home, event, env...)
			if out != decision || code != 0 {
				t.Errorf("%s (env %v): stdout=%q code=%d, want %q code 0", event, env, out, code, decision)
			}
		}
	}
}

func TestNormalizeAntigravityPayload(t *testing.T) {
	cases := []struct {
		event, payload string
		kind           string
		tool           string
		userInput      bool
		title          string
	}{
		{"PreInvocation", `{"conversationId":"c1","lastUserInput":"Reply with OK.","invocationNum":0}`, KindPromptStart, "", true, "Reply with OK."},
		{"PostInvocation", `{"conversationId":"c1","invocationNum":0}`, KindWorking, "", false, ""},
		{"PreToolUse", `{"conversationId":"c1","toolCall":{"name":"read_file","args":{}}}`, KindWorking, "read_file", false, ""},
		{"PreToolUse", `{"conversationId":"c1","toolCall":{"name":"ask_question","args":{}}}`, KindWaiting, "ask_question", false, ""},
		{"PreToolUse", `{"conversationId":"c1","toolCall":{"name":"ask_permission"}}`, KindWaiting, "ask_permission", false, ""},
		{"PostToolUse", `{"conversationId":"c1","toolCall":{"name":"run_command"}}`, KindWorking, "run_command", false, ""},
		{"Stop", `{"conversationId":"c1","fullyIdle":true,"terminationReason":"NO_TOOL_CALL"}`, KindTurnEnd, "", false, ""},
		{"Stop", `{"conversationId":"c1","fullyIdle":false}`, KindWorking, "", false, ""},
		{"Stop", ``, KindTurnEnd, "", false, ""},
		// The event name may also arrive in the payload.
		{"", `{"hook_event_name":"PostInvocation","conversationId":"c1"}`, KindWorking, "", false, ""},
	}
	for _, tc := range cases {
		ev := NormalizeAntigravityPayload(tc.event, []byte(tc.payload), "rt", 42)
		if ev == nil {
			t.Fatalf("%s %s: nil event", tc.event, tc.payload)
		}
		if ev.Provider != ProviderAntigravity || ev.Kind != tc.kind || ev.ToolName != tc.tool ||
			ev.HasUserInput != tc.userInput || ev.TitleSource != tc.title || ev.AgentPID != 42 {
			t.Errorf("%s %s: got %+v", tc.event, tc.payload, *ev)
		}
		if tc.payload != "" && ev.SessionID != "c1" {
			t.Errorf("%s: session = %q, want c1", tc.event, ev.SessionID)
		}
	}
	if ev := NormalizeAntigravityPayload("SessionStart", []byte(`{}`), "rt", 0); ev != nil {
		t.Fatalf("unknown agy event produced %+v", *ev)
	}
}

func TestAntigravityStatusInspection(t *testing.T) {
	home := antigravityTestHome(t)
	binDir := t.TempDir()
	t.Setenv("GORCA_ANTIGRAVITY_BIN", writeFakeCLI(t, binDir, "agy", "1.4.11"))

	if st := InspectAntigravityStatus(home, runtime.GOOS, false); st.State != "disabled" || st.Version != "1.4.11" || st.DisplayName != "Antigravity" {
		t.Fatalf("disabled status = %+v", st)
	}
	if st := InspectAntigravityStatus(home, runtime.GOOS, true); st.State != "error" {
		t.Fatalf("status before install = %+v, want error", st)
	}
	if err := InstallAntigravityHooks(home, runtime.GOOS, nil); err != nil {
		t.Fatal(err)
	}
	if st := InspectAntigravityStatus(home, runtime.GOOS, true); st.State != "ready" {
		t.Fatalf("status after install = %+v, want ready", st)
	}
	// Windows uses its own .cmd core and per-event wrappers, which this install did not write.
	if st := InspectAntigravityStatus(home, "windows", true); st.State != "error" {
		t.Fatalf("windows status before a Windows install = %+v, want error", st)
	}
	t.Setenv("GORCA_ANTIGRAVITY_BIN", filepath.Join(binDir, "missing"))
	if st := InspectAntigravityStatus(home, runtime.GOOS, true); st.State != "not_installed" {
		t.Fatalf("status without agy = %+v, want not_installed", st)
	}
}

func TestNormalizeAntigravityPayloadPromptAliasesAndTranscriptPath(t *testing.T) {
	ev := NormalizeAntigravityPayload("PreInvocation", []byte(`{"conversationId":"c1","prompt":"<USER_REQUEST>\nFix agy title\n</USER_REQUEST>","transcriptPath":"/tmp/t.jsonl"}`), "rt", 7)
	if ev == nil || ev.TitleSource != "Fix agy title" || ev.AntigravityTranscriptPath != "/tmp/t.jsonl" || !ev.HasUserInput {
		t.Fatalf("unexpected PreInvocation event: %+v", ev)
	}
	toolEv := NormalizeAntigravityPayload("PreToolUse", []byte(`{"conversationId":"c1","transcriptPath":"/tmp/t.jsonl","toolCall":{"name":"read_file","args":{}}}`), "rt", 7)
	if toolEv == nil || toolEv.AntigravityTranscriptPath != "/tmp/t.jsonl" {
		t.Fatalf("expected PreToolUse to carry transcriptPath for title backfill, got %+v", toolEv)
	}
}
