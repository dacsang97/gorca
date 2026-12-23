package agenthooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func escapeWindowsCmdEcho(s string) string {
	return strings.NewReplacer(
		"^", "^^",
		"&", "^&",
		"|", "^|",
		"<", "^<",
		">", "^>",
		"%", "%%",
	).Replace(s)
}

func formatWindowsFakeCLIScript(versionOutput string) string {
	return fmt.Sprintf(
		"@echo off\r\nif not \"%%~1\"==\"--version\" exit /b 0\r\necho %s\r\nexit /b 0\r\n",
		escapeWindowsCmdEcho(versionOutput),
	)
}

func writeFakeCLI(t *testing.T, dir, name, versionOutput string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, name+".cmd")
		body := formatWindowsFakeCLIScript(versionOutput)
		if err := os.WriteFile(p, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := filepath.Join(dir, name)
	body := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then\n  printf '%%s\\n' %q\n  exit 0\nfi\nexit 0\n", versionOutput)
	if err := os.WriteFile(p, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestVersionProbeDisablesLazyInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shim")
	}
	t.Setenv("MISE_OFFLINE", "0")
	t.Setenv("AQUA_DISABLE_LAZY_INSTALL", "false")
	shim := filepath.Join(t.TempDir(), "claude")
	const script = `#!/bin/sh
[ "$MISE_OFFLINE:$MISE_AUTO_INSTALL:$MISE_EXEC_AUTO_INSTALL:$MISE_NOT_FOUND_AUTO_INSTALL:$AQUA_DISABLE_LAZY_INSTALL" = "1:0:0:0:true" ] || exit 1
echo '2.1.0 (Claude Code)'
`
	if err := os.WriteFile(shim, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := probeCLIVersion(t.Context(), ProviderClaude, shim); got != "2.1.0" {
		t.Fatalf("probe through lazy shim = %q, want 2.1.0", got)
	}
}

func TestCodexAndClaudeFixtureNormalization(t *testing.T) {
	// Codex UserPromptSubmit, PreToolUse, PermissionRequest, Stop, Interrupt, and subagent isolation.
	codexPrompt := NormalizeCodexPayload([]byte(`{
		"hook_event_name": "UserPromptSubmit",
		"session_id": "01965a00-1111-7000-8000-000000000001",
		"turn_id": "turn_abc",
		"prompt": "Implement local hook ingress.\nKeep paired snapshots clean."
	}`), "rt_live", 4242)
	if codexPrompt == nil || codexPrompt.Kind != KindPromptStart || codexPrompt.SessionID != "01965a00-1111-7000-8000-000000000001" || codexPrompt.TurnID != "turn_abc" {
		t.Fatalf("unexpected codex prompt normalization: %+v", codexPrompt)
	}
	if DeriveConversationTitle(codexPrompt.TitleSource) != "Implement local hook ingress" {
		t.Fatalf("unexpected title from codex prompt: %q", DeriveConversationTitle(codexPrompt.TitleSource))
	}

	// Subagent events in Codex carry `agent_id` and must never mutate foreground pane state.
	if child := NormalizeCodexPayload([]byte(`{
		"hook_event_name": "Stop",
		"session_id": "01965a00-1111-7000-8000-000000000001",
		"agent_id": "subagent_99"
	}`), "rt_live", 4242); child == nil || child.Kind != KindChildUpdate || child.ChildState != "done" {
		t.Fatalf("expected Codex child-only completion, got %+v", child)
	}

	codexInterrupt := NormalizeCodexPayload([]byte(`{
		"hook_event_name": "Interrupt",
		"session_id": "01965a00-1111-7000-8000-000000000001",
		"turn_id": "turn_abc"
	}`), "rt_live", 4242)
	if codexInterrupt == nil || codexInterrupt.Kind != KindTurnEnd || !codexInterrupt.Interrupted {
		t.Fatalf("expected Codex Interrupt -> turn_end, got %+v", codexInterrupt)
	}

	// Claude Code fixtures: UserPromptSubmit, AskUserQuestion PreToolUse, PermissionRequest, Stop, SessionEnd, and subagent isolation.
	claudePrompt := NormalizeClaudePayload([]byte(`{
		"hook_event_name": "UserPromptSubmit",
		"session_id": "claude_sess_1",
		"prompt_id": "p_001",
		"prompt": "Fix split focus tab title"
	}`), "rt_live", 5151)
	if claudePrompt == nil || claudePrompt.Kind != KindPromptStart || claudePrompt.TurnID != "p_001" {
		t.Fatalf("unexpected claude prompt normalization: %+v", claudePrompt)
	}

	claudeAsk := NormalizeClaudePayload([]byte(`{
		"hook_event_name": "PreToolUse",
		"session_id": "claude_sess_1",
		"prompt_id": "p_001",
		"tool_name": "AskUserQuestion",
		"tool_input": {"question": "Sensitive tool input must not be copied"}
	}`), "rt_live", 5151)
	if claudeAsk == nil || claudeAsk.Kind != KindBlocked || claudeAsk.ToolName != "AskUserQuestion" || claudeAsk.TitleSource != "" {
		t.Fatalf("unexpected claude AskUserQuestion normalization: %+v", claudeAsk)
	}

	if claudeChild := NormalizeClaudePayload([]byte(`{
		"hook_event_name": "PreToolUse",
		"session_id": "claude_sess_1",
		"prompt_id": "p_001",
		"agent_id": "agent_sub_1",
		"tool_name": "Bash"
	}`), "rt_live", 5151); claudeChild == nil || claudeChild.Kind != KindChildUpdate || claudeChild.ChildState != "working" {
		t.Fatalf("expected Claude child-only tool activity, got %+v", claudeChild)
	}

	if claudeCompactAuto := NormalizeClaudePayload([]byte(`{
		"hook_event_name": "PostCompact",
		"session_id": "claude_sess_1",
		"trigger": "auto"
	}`), "rt_live", 5151); claudeCompactAuto != nil {
		t.Fatalf("auto PostCompact must not end turn, got %+v", claudeCompactAuto)
	}

	if claudeEnd := NormalizeClaudePayload([]byte(`{
		"hook_event_name": "SessionEnd",
		"session_id": "claude_sess_1"
	}`), "rt_live", 5151); claudeEnd == nil || claudeEnd.Kind != KindSessionEnd {
		t.Fatalf("expected Claude SessionEnd -> session_end, got %+v", claudeEnd)
	}
}

func TestCodexTrustedHashAndSlotPreservationLifecycle(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(t.TempDir(), "bin")
	_ = os.MkdirAll(binDir, 0o700)
	codexBin := writeFakeCLI(t, binDir, "codex", "codex-cli 0.163.0")
	t.Setenv("GORCA_CODEX_BIN", codexBin)
	t.Setenv("CODEX_HOME", "")

	codexDir := filepath.Join(home, ".codex")
	_ = os.MkdirAll(codexDir, 0o700)
	hooksPath := filepath.Join(codexDir, "hooks.json")
	tomlPath := filepath.Join(codexDir, "config.toml")

	// Verify SetEscapeHTML(false) parity on commands containing `>` and `&`.
	posixCmd := BuildCodexHookCommand("darwin")
	if !strings.Contains(posixCmd, ">/dev/null 2>&1") {
		t.Fatalf("expected POSIX command to contain redirection: %s", posixCmd)
	}
	gotHash := ComputeCodexTrustedHash("user_prompt_submit", posixCmd, codexStatusMessage, 5, false, "")
	if !strings.HasPrefix(gotHash, "sha256:") || len(gotHash) != 7+64 {
		t.Fatalf("malformed trusted hash: %s", gotHash)
	}

	// Seed an existing user hook at slot 0 and an Orca hook at slot 1 across events, with Codex approvals in config.toml!
	userCmd := "/usr/local/bin/my-audit-hook"
	orcaCmd := `if [ -f "$HOME/.orca/agent-hooks/codex-hook.sh" ]; then /bin/sh "$HOME/.orca/agent-hooks/codex-hook.sh"; fi`
	initialHooks := `{
  "hooks": {
    "UserPromptSubmit": [
      {"hooks": [{"type": "command", "command": "` + userCmd + `", "timeout": 10}]},
      {"hooks": [{"type": "command", "command": ` + mustJSONQuote(orcaCmd) + `, "timeout": 5, "statusMessage": "Reporting status to Orca"}]}
    ]
  }
}
`
	if err := os.WriteFile(hooksPath, []byte(initialHooks), 0o600); err != nil {
		t.Fatal(err)
	}

	resolvedHooksPath := codexCandidateSourcePaths(hooksPath)[0]
	userSlot0Hash := ComputeCodexTrustedHash("user_prompt_submit", userCmd, "", 10, false, "")
	orcaSlot1Hash := ComputeCodexTrustedHash("user_prompt_submit", orcaCmd, "Reporting status to Orca", 5, false, "")

	initialToml := fmt.Sprintf(
		"[features]\ncodex_hooks = true\n\n[hooks.state.%q]\nenabled = true\ntrusted_hash = %q\n\n[hooks.state.%q]\nenabled = true\ntrusted_hash = %q\n",
		resolvedHooksPath+":user_prompt_submit:0:0", userSlot0Hash,
		resolvedHooksPath+":user_prompt_submit:1:0", orcaSlot1Hash,
	)
	if err := os.WriteFile(tomlPath, []byte(initialToml), 0o600); err != nil {
		t.Fatal(err)
	}

	backups := newPristineBackupStore(filepath.Join(t.TempDir(), "state"))
	if err := InstallCodexHooks(home, "darwin", backups); err != nil {
		t.Fatalf("InstallCodexHooks: %v", err)
	}

	// Must report `approval_required` because Gorca NEVER writes self-approvals into config.toml!
	st := InspectCodexStatus(home, "darwin", true)
	if st.State != "approval_required" {
		t.Fatalf("expected unapproved Gorca Codex hook to report approval_required, got %+v", st)
	}

	// Verify user slot 0 and Orca slot 1 were NOT reordered (Gorca is at slot 2 for UserPromptSubmit).
	afterInstallBytes, _ := os.ReadFile(hooksPath)
	var parsed map[string]map[string][]map[string][]map[string]any
	if err := json.Unmarshal(afterInstallBytes, &parsed); err != nil {
		t.Fatal(err)
	}
	upsGroups := parsed["hooks"]["UserPromptSubmit"]
	if len(upsGroups) != 3 ||
		upsGroups[0]["hooks"][0]["command"] != userCmd ||
		upsGroups[1]["hooks"][0]["command"] != orcaCmd ||
		upsGroups[2]["hooks"][0]["command"] != posixCmd {
		t.Fatalf("Codex slot ordering corrupted: %+v", upsGroups)
	}

	// Simulate user adding another hook AFTER Gorca (at slot 3) AND Codex approving all Gorca hooks + user slot 3!
	userAfterCmd := "/usr/local/bin/post-gorca-user-hook"
	upsGroups = append(upsGroups, map[string][]map[string]any{
		"hooks": {{"type": "command", "command": userAfterCmd, "timeout": 7}},
	})
	parsed["hooks"]["UserPromptSubmit"] = upsGroups
	withUserAfter, _ := marshalJSONNoEscapeIndent(parsed)
	if err := os.WriteFile(hooksPath, withUserAfter, 0o600); err != nil {
		t.Fatal(err)
	}

	var tomlBuilder strings.Builder
	tomlBuilder.WriteString(initialToml)
	for _, spec := range codexManagedEvents {
		slotIdx := 0
		if spec.Name == "UserPromptSubmit" {
			slotIdx = 2
		}
		h := ComputeCodexTrustedHash(spec.Label, posixCmd, codexStatusMessage, spec.Timeout, false, "")
		fmt.Fprintf(&tomlBuilder, "\n[hooks.state.%q]\nenabled = true\ntrusted_hash = %q\n",
			fmt.Sprintf("%s:%s:%d:0", resolvedHooksPath, spec.Label, slotIdx), h)
	}
	userSlot3Hash := ComputeCodexTrustedHash("user_prompt_submit", userAfterCmd, "", 7, false, "")
	fmt.Fprintf(&tomlBuilder, "\n[hooks.state.%q]\nenabled = true\ntrusted_hash = %q\n",
		resolvedHooksPath+":user_prompt_submit:3:0", userSlot3Hash)
	if err := os.WriteFile(tomlPath, []byte(tomlBuilder.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	// Status must now be `ready`!
	if stReady := InspectCodexStatus(home, "darwin", true); stReady.State != "ready" {
		t.Fatalf("expected Codex status ready after Codex approval, got %+v", stReady)
	}

	// Idempotent repair must keep Gorca at slot 2 and userAfter at slot 3 so BOTH stay approved!
	if err := InstallCodexHooks(home, "darwin", backups); err != nil {
		t.Fatalf("repair InstallCodexHooks: %v", err)
	}
	if stRepair := InspectCodexStatus(home, "darwin", true); stRepair.State != "ready" {
		t.Fatalf("repair invalidated Codex approval: %+v", stRepair)
	}

	// Removal must preserve user slot 0, Orca slot 1, AND shift userAfter's approval in config.toml from slot 3 -> slot 2!
	if err := RemoveCodexHooks(home, "darwin", backups); err != nil {
		t.Fatalf("RemoveCodexHooks: %v", err)
	}
	approvalsAfterRemove := ReadCodexHookApprovals(tomlPath)
	if approvalsAfterRemove[normalizeCodexTrustKey(resolvedHooksPath+":user_prompt_submit:0:0")].TrustedHash != userSlot0Hash {
		t.Fatal("user slot 0 approval lost on remove")
	}
	if approvalsAfterRemove[normalizeCodexTrustKey(resolvedHooksPath+":user_prompt_submit:1:0")].TrustedHash != orcaSlot1Hash {
		t.Fatal("Orca slot 1 approval lost on remove")
	}
	if approvalsAfterRemove[normalizeCodexTrustKey(resolvedHooksPath+":user_prompt_submit:2:0")].TrustedHash != userSlot3Hash {
		t.Fatalf("shifted user hook approval was not moved from slot 3 -> slot 2: %+v", approvalsAfterRemove)
	}
	// Verify zero duplicate `[hooks.state.*]` table headers remain in config.toml!
	rawTomlAfter, err := os.ReadFile(tomlPath)
	if err != nil {
		t.Fatal(err)
	}
	seenTomlHeaders := make(map[string]int)
	for _, line := range strings.Split(string(rawTomlAfter), "\n") {
		if m := tomlHooksStateHeaderRe.FindStringSubmatch(line); len(m) == 5 {
			hdr := strings.TrimSpace(line)
			seenTomlHeaders[hdr]++
			if seenTomlHeaders[hdr] > 1 {
				t.Fatalf("duplicate TOML [hooks.state] header %s written to config.toml:\n%s", hdr, string(rawTomlAfter))
			}
		}
	}
}

func TestClaudeByteExactRoundTripSymlinkAndCustomizationRefusal(t *testing.T) {
	home := t.TempDir()
	dotfiles := filepath.Join(t.TempDir(), "dotfiles")
	_ = os.MkdirAll(dotfiles, 0o700)
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o700)

	binDir := filepath.Join(t.TempDir(), "bin")
	_ = os.MkdirAll(binDir, 0o700)
	claudeBin := writeFakeCLI(t, binDir, "claude", "2.1.302 (Claude Code)")
	t.Setenv("GORCA_CLAUDE_BIN", claudeBin)
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	// Custom-formatted user settings.json with Orca hook + statusLine + mode 0640 behind a symlink!
	realSettings := filepath.Join(dotfiles, "settings.json")
	pristineContent := []byte("{\n    \"theme\": \"dark\",\n    \"statusLine\": {\"type\": \"command\", \"command\": \"~/.orca/agent-hooks/claude-statusline.sh\"},\n    \"hooks\": {\n        \"UserPromptSubmit\": [\n            {\"hooks\": [{\"type\": \"command\", \"command\": \"~/.orca/agent-hooks/claude-hook.sh\"}]}\n        ]\n    }\n}\n")
	if err := os.WriteFile(realSettings, pristineContent, 0o640); err != nil {
		t.Fatal(err)
	}
	symlinkSettings := filepath.Join(home, ".claude", "settings.json")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(realSettings, symlinkSettings); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.WriteFile(symlinkSettings, pristineContent, 0o640); err != nil {
			t.Fatal(err)
		}
		realSettings = symlinkSettings
	}

	backups := newPristineBackupStore(filepath.Join(t.TempDir(), "state"))
	if err := InstallClaudeHooks(home, "darwin", "2.1.302", backups); err != nil {
		t.Fatalf("InstallClaudeHooks: %v", err)
	}
	if st := InspectClaudeStatus(home, "darwin", true); st.State != "ready" || st.Version != "2.1.302" {
		t.Fatalf("expected Claude status ready with version 2.1.302, got %+v", st)
	}

	// Symlink and 0640 mode on target must remain intact!
	if runtime.GOOS != "windows" {
		if lfi, err := os.Lstat(symlinkSettings); err != nil || lfi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("atomic write broke user symlink: %v", err)
		}
		if tfi, err := os.Stat(realSettings); err != nil || tfi.Mode().Perm() != 0o640 {
			t.Fatalf("atomic write altered file mode: %04o", tfi.Mode().Perm())
		}
	}

	// Remove restores pre-existing settings.json byte-for-byte!
	if err := RemoveClaudeHooks(home, "darwin", backups); err != nil {
		t.Fatalf("RemoveClaudeHooks: %v", err)
	}
	afterRemove, err := os.ReadFile(realSettings)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterRemove, pristineContent) {
		t.Fatalf("Claude settings.json was not preserved byte-for-byte!\nwant:\n%s\ngot:\n%s", pristineContent, afterRemove)
	}

	// User-customized managed file refusal test: install, hand-edit script, verify refusal on repair & remove!
	if err := InstallClaudeHooks(home, "darwin", "2.1.302", backups); err != nil {
		t.Fatal(err)
	}
	scriptPath := claudeManagedScriptPath(home, "darwin")
	origScript, _ := os.ReadFile(scriptPath)
	customized := strings.Replace(string(origScript), "exit 0", "echo custom\nexit 0", 1)
	if err := os.WriteFile(scriptPath, []byte(customized), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := InstallClaudeHooks(home, "darwin", "2.1.302", backups); !errors.Is(err, ErrRefusedAmbiguousOwnership) {
		t.Fatalf("expected ErrRefusedAmbiguousOwnership on customized script repair, got %v", err)
	}
	if st := InspectClaudeStatus(home, "darwin", true); st.State != "error" {
		t.Fatalf("expected error status on customized script, got %+v", st)
	}
	if err := RemoveClaudeHooks(home, "darwin", backups); !errors.Is(err, ErrRefusedAmbiguousOwnership) {
		t.Fatalf("expected ErrRefusedAmbiguousOwnership on customized script removal, got %v", err)
	}
	stillCustom, _ := os.ReadFile(scriptPath)
	if string(stillCustom) != customized {
		t.Fatal("RemoveClaudeHooks clobbered user-customized script")
	}
}

func TestOmpHooksUseConfiguredDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GORCA_OMP_BIN", writeFakeCLI(t, t.TempDir(), "omp", "omp/19.4.3"))
	t.Setenv("OMP_CODING_AGENT_DIR", "")
	t.Setenv("PI_CONFIG_DIR", ".omp-work")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	for _, tc := range []struct {
		name, override, dir string
	}{
		{"config home", "", filepath.Join(home, ".omp-work", "agent")},
		{"agent directory", filepath.Join(home, "custom-agent"), filepath.Join(home, "custom-agent")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PI_CODING_AGENT_DIR", tc.override)
			if err := InstallPiFamilyExtension(ProviderOmp, home); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(tc.dir, "extensions", gorcaExtensionFileName)
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
			if status := InspectPiFamilyStatus(ProviderOmp, home, true); status.State != "ready" {
				t.Fatalf("status = %+v, want ready", status)
			}
			if err := RemovePiFamilyExtension(ProviderOmp, home); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("extension must be removed, stat error = %v", err)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(home, ".omp")); !os.IsNotExist(err) {
		t.Fatalf("default OMP directory must remain untouched, stat error = %v", err)
	}
}

func TestVersionGatesWindowsCommandsAndPiOmpCoexistence(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(t.TempDir(), "bin")
	_ = os.MkdirAll(binDir, 0o700)

	// Unsupported versions are detected and never written.
	t.Setenv("GORCA_CODEX_BIN", writeFakeCLI(t, binDir, "codex", "codex-cli 0.110.0"))
	t.Setenv("GORCA_CLAUDE_BIN", writeFakeCLI(t, binDir, "claude", "1.0.20 (Claude Code)"))
	t.Setenv("GORCA_PI_BIN", "")
	t.Setenv("GORCA_OMP_BIN", writeFakeCLI(t, binDir, "omp", "omp/19.4.3"))
	t.Setenv("PATH", binDir)
	t.Setenv("OMP_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CONFIG_DIR", "")

	// Pre-seed Orca's `orca-agent-status.ts` in `~/.omp/agent/extensions/` to prove coexistence!
	ompExtDir := filepath.Join(home, ".omp", "agent", "extensions")
	_ = os.MkdirAll(ompExtDir, 0o700)
	orcaExtPath := filepath.Join(ompExtDir, "orca-agent-status.ts")
	orcaExtContent := []byte("// @orca-managed-pi-extension\nexport default function() {}\n")
	if err := os.WriteFile(orcaExtPath, orcaExtContent, 0o600); err != nil {
		t.Fatal(err)
	}

	suite := NewSuite(filepath.Join(t.TempDir(), "state"))
	suite.SetHomeAndOS(home, "windows")

	statuses, err := suite.InstallAll()
	if err != nil {
		t.Fatalf("InstallAll: %v", err)
	}
	byProv := map[string]ProviderStatus{}
	for _, s := range statuses {
		byProv[s.Provider] = s
	}
	if byProv[ProviderCodex].State != "unsupported" || byProv[ProviderCodex].Version != "0.110.0" {
		t.Fatalf("expected codex unsupported 0.110.0, got %+v", byProv[ProviderCodex])
	}
	if byProv[ProviderClaude].State != "unsupported" || byProv[ProviderClaude].Version != "1.0.20" {
		t.Fatalf("expected claude unsupported 1.0.20, got %+v", byProv[ProviderClaude])
	}
	winFakeClaudeCmd := formatWindowsFakeCLIScript("1.0.20 (Claude Code)")
	if strings.Contains(winFakeClaudeCmd, "(\r\n") || !strings.Contains(winFakeClaudeCmd, "\r\necho 1.0.20 (Claude Code)\r\n") {
		t.Fatalf("Windows fake CLI script must not wrap parenthesized version strings inside an if (...) block:\n%s", winFakeClaudeCmd)
	}
	if byProv[ProviderPi].State != "not_installed" {
		t.Fatalf("expected pi not_installed, got %+v", byProv[ProviderPi])
	}
	if byProv[ProviderOmp].State != "ready" {
		t.Fatalf("expected omp ready, got %+v", byProv[ProviderOmp])
	}
	// Uninstalled Pi must NOT have `~/.pi` created!
	if _, err := os.Stat(filepath.Join(home, ".pi")); !os.IsNotExist(err) {
		t.Fatal("InstallAll polluted ~/.pi for uninstalled Pi CLI")
	}

	// Windows command forms for Codex and Claude must use unquoted forward-slash System32 PowerShell
	// -EncodedCommand (zero quotes, backslashes, or % env syntax so PowerShell, cmd.exe, and Git Bash all parse identically)!
	winClaudeCmd := BuildClaudeHookCommand("windows")
	winCodexCmd := BuildCodexHookCommand("windows")
	for _, cmd := range []string{winClaudeCmd, winCodexCmd} {
		if strings.ContainsAny(cmd, `\"%$`) || !strings.Contains(cmd, "/System32/WindowsPowerShell/v1.0/powershell.exe -NoProfile -NonInteractive -EncodedCommand ") {
			t.Fatalf("Windows hook command contains shell-fragile characters or wrong launcher: %s", cmd)
		}
	}
	if !isGorcaClaudeCommand(winClaudeCmd) || isGorcaClaudeCommand(winCodexCmd) {
		t.Fatalf("isGorcaClaudeCommand failed to distinguish Windows encoded commands")
	}
	if !isGorcaCodexCommand(winCodexCmd) || isGorcaCodexCommand(winClaudeCmd) {
		t.Fatalf("isGorcaCodexCommand failed to distinguish Windows encoded commands")
	}

	// Symlinked managed extension must be reported as `error` by InspectPiFamilyStatus (never `ready`)!
	ompManagedPath := filepath.Join(ompExtDir, gorcaExtensionFileName)
	savedManagedBytes, _ := os.ReadFile(ompManagedPath)
	_ = os.Remove(ompManagedPath)
	evilTarget := filepath.Join(t.TempDir(), "symlink-target.ts")
	_ = os.WriteFile(evilTarget, savedManagedBytes, 0o600)
	if err := os.Symlink(evilTarget, ompManagedPath); err == nil {
		if stSym := InspectPiFamilyStatus(ProviderOmp, home, true); stSym.State != "error" {
			t.Fatalf("expected symlinked managed extension to report error, got %+v", stSym)
		}
	}
	_ = os.Remove(ompManagedPath)
	_ = os.WriteFile(ompManagedPath, savedManagedBytes, 0o600)

	// RemoveAll removes `gorca-agent-status.ts` while leaving `orca-agent-status.ts` byte-identical!
	if _, err := suite.RemoveAll(); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	gotOrca, err := os.ReadFile(orcaExtPath)
	if err != nil || !bytes.Equal(gotOrca, orcaExtContent) {
		t.Fatal("RemoveAll altered or deleted Orca's extension")
	}
	if _, err := os.Stat(filepath.Join(ompExtDir, gorcaExtensionFileName)); !os.IsNotExist(err) {
		t.Fatal("RemoveAll left gorca-agent-status.ts behind")
	}
}

func mustJSONQuote(s string) string {
	b, _ := marshalJSONNoEscapeCompact(s)
	return string(b)
}
