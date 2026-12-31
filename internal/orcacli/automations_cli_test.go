package orcacli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutomationsCreateRejectsEmptyTargets(t *testing.T) {
	for _, flag := range []string{"runs-in", "results-to"} {
		t.Run(flag, func(t *testing.T) {
			specs := effectiveCommandSpecs()
			parsed := ParseArgs([]string{"automations", "create", "--" + flag + "="}, specs)
			method, _, _, err := mapCLICommandToRPC("automations create", parsed, ".", strings.NewReader(""))
			if method != "" || err == nil || !strings.Contains(err.Error(), "--"+flag) {
				t.Fatalf("method = %q, error = %v; want rejection of --%s", method, err, flag)
			}
		})
	}
}

func TestAutomationsRejectBlankWorkspaceRepoAndTimezone(t *testing.T) {
	specs := effectiveCommandSpecs()
	for _, command := range []string{"create", "edit", "update"} {
		for _, flag := range []string{"workspace", "repo", "timezone"} {
			for _, value := range []string{"", " \t"} {
				t.Run(command+"/"+flag+"/"+value, func(t *testing.T) {
					argv := []string{"automations", command, "--" + flag + "=" + value}
					parsed := ParseArgs(argv, specs)
					method, _, _, err := mapCLICommandToRPC("automations "+command, parsed, ".", strings.NewReader(""))
					if method != "" || err == nil || !strings.Contains(err.Error(), "--"+flag) {
						t.Fatalf("method = %q, error = %v; want rejection of --%s", method, err, flag)
					}
				})
			}
		}
	}
}

func TestAutomationsCLIOverlayAndFlagTranslation(t *testing.T) {
	specs := effectiveCommandSpecs()
	expected := map[string]bool{"automations rerun": true}
	for _, catalog := range [][]CommandSpec{getCommandSpecs(), referenceSpecDelta} {
		for _, spec := range catalog {
			expected[strings.Join(spec.Path, " ")] = true
		}
	}
	for _, spec := range specs {
		key := strings.Join(spec.Path, " ")
		if !expected[key] {
			t.Fatalf("unexpected or duplicate command %q", key)
		}
		delete(expected, key)
	}
	if len(expected) > 0 {
		t.Fatalf("missing commands: %v", expected)
	}

	// 1. Boolean flags (`--reuse-session`, `--disabled`) BEFORE positional `<id>` must NOT swallow `<id>`!
	argv := []string{"automations", "edit", "--reuse-session", "--disabled", "auto_123"}
	parsed := NormalizeCommandPositionals(specs, ParseArgs(argv, specs))
	if vErr := ValidateCommandAndFlags(specs, parsed); vErr != nil {
		t.Fatalf("ValidateCommandAndFlags(edit --reuse-session auto_123): %v", vErr)
	}
	idVal, ok := parsed.StringFlag("id")
	if !ok || idVal != "auto_123" {
		t.Fatalf("positional id = %q (ok=%v), want \"auto_123\"", idVal, ok)
	}
	method, rawParams, _, mErr := mapCLICommandToRPC(strings.Join(parsed.CommandPath, " "), parsed, ".", strings.NewReader(""))
	if mErr != nil || method != "automation.update" {
		t.Fatalf("mapCLICommandToRPC = (%q, %v), want automation.update", method, mErr)
	}
	params := rawParams.(map[string]any)
	if pErr := prepareRuntimeParams(context.Background(), &cliTransport{}, "automations edit", params, "."); pErr != nil {
		t.Fatalf("prepareRuntimeParams(edit): %v", pErr)
	}
	if params["id"] != "auto_123" {
		t.Fatalf("expected id=auto_123, got %v", params["id"])
	}
	updates, _ := params["updates"].(map[string]any)
	if updates["reuseSession"] != true || updates["enabled"] != false {
		t.Fatalf("unexpected edit updates: %+v", updates)
	}

	// 2. Ambient ORCA_WORKTREE_ID must NOT pollute `automations create --repo my-repo`,
	// and `--prompt-file`, `--trigger weekdays --time 08:30`, `--surface`, `--permission-mode`,
	// `--run-timeout-minutes`, `--keep-clean-workspaces` must translate accurately.
	t.Setenv("ORCA_WORKTREE_ID", "repo-ambient::/tmp/ambient")
	promptDir := t.TempDir()
	promptFile := filepath.Join(promptDir, "prompt.md")
	if err := os.WriteFile(promptFile, []byte("Audit all packages\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	createArgv := []string{
		"automations", "create",
		"--name", "Morning Audit",
		"--trigger", "weekdays",
		"--time", "08:30",
		"--timezone", "America/New_York",
		"--prompt-file", promptFile,
		"--provider", "claude",
		"--surface", "terminal",
		"--permission-mode", "auto",
		"--repo", "my-repo",
		"--workspace-mode", "new-per-run",
		"--precheck", "git status --porcelain",
		"--precheck-timeout", "45",
		"--run-timeout-minutes", "90",
		"--keep-clean-workspaces", "4",
	}
	cParsed := NormalizeCommandPositionals(specs, ParseArgs(createArgv, specs))
	if vErr := ValidateCommandAndFlags(specs, cParsed); vErr != nil {
		t.Fatalf("ValidateCommandAndFlags(create): %v", vErr)
	}
	cMethod, cRawParams, _, cErr := mapCLICommandToRPC("automations create", cParsed, promptDir, strings.NewReader(""))
	if cErr != nil || cMethod != "automation.create" {
		t.Fatalf("mapCLICommandToRPC(create): %q %v", cMethod, cErr)
	}
	cParams := cRawParams.(map[string]any)
	if _, leaked := cParams["worktree"]; leaked {
		t.Fatalf("ambient ORCA_WORKTREE_ID leaked into automations create params: %+v", cParams)
	}
	if pErr := prepareRuntimeParams(context.Background(), &cliTransport{}, "automations create", cParams, promptDir); pErr != nil {
		t.Fatalf("prepareRuntimeParams(create): %v", pErr)
	}
	if cParams["rrule"] != "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=8;BYMINUTE=30" {
		t.Fatalf("unexpected rrule: %v", cParams["rrule"])
	}
	if cParams["prompt"] != "Audit all packages\n" || cParams["agentId"] != "claude" || cParams["workspaceMode"] != "new_per_run" {
		t.Fatalf("unexpected create params: %+v", cParams)
	}
	if cParams["runTimeoutMinutes"] != 90 || cParams["keepCleanWorkspaces"] != 4 {
		t.Fatalf("unexpected guardrail ints: %+v", cParams)
	}
	lp, _ := cParams["launchPreferences"].(map[string]any)
	if lp["permissionMode"] != "auto" {
		t.Fatalf("expected launchPreferences.permissionMode=\"auto\", got %+v", lp)
	}

	// 3. Aliases `automations update` and `automations rm` plus `automations cancel-run`
	for _, tc := range []struct {
		argv       []string
		wantMethod string
	}{
		{[]string{"automations", "update", "auto_1", "--name", "Renamed"}, "automation.update"},
		{[]string{"automations", "rm", "auto_1"}, "automation.delete"},
		{[]string{"automations", "delete", "auto_1"}, "automation.delete"},
		{[]string{"automations", "cancel-run", "auto_1", "--run", "run_9"}, "automation.cancelRun"},
		{[]string{"automations", "rerun", "auto_1", "--run", "run_9"}, "automation.rerun"},
	} {
		p := NormalizeCommandPositionals(specs, ParseArgs(tc.argv, specs))
		if vErr := ValidateCommandAndFlags(specs, p); vErr != nil {
			t.Fatalf("%v validate: %v", tc.argv, vErr)
		}
		key := strings.Join(p.CommandPath, " ")
		m, rp, _, err := mapCLICommandToRPC(key, p, ".", strings.NewReader(""))
		if err != nil || m != tc.wantMethod {
			t.Fatalf("%v mapped to (%q, %v), want %q", tc.argv, m, err, tc.wantMethod)
		}
		pm := rp.(map[string]any)
		if pErr := prepareRuntimeParams(context.Background(), &cliTransport{}, key, pm, "."); pErr != nil {
			t.Fatalf("%v prepareRuntimeParams: %v", tc.argv, pErr)
		}
		if tc.wantMethod == "automation.cancelRun" || tc.wantMethod == "automation.rerun" {
			b, _ := json.Marshal(pm)
			if pm["automationId"] != "auto_1" || pm["runId"] != "run_9" {
				t.Fatalf("%s payload mismatch: %s", key, b)
			}
		}
	}

	// 4. Client-only bot commands (`trigger-options`, `watch-pr`) return clean out-of-scope errors in prepareRuntimeParams
	if err := prepareRuntimeParams(context.Background(), &cliTransport{}, "automations watch-pr", map[string]any{}, "."); err == nil || err.Code != "invalid_argument" {
		t.Fatalf("watch-pr with no pull request: %+v", err)
	}
}
