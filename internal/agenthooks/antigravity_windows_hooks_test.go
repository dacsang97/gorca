package agenthooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAntigravityWindowsHookCommandForms(t *testing.T) {
	// A cmd-safe drive path is stored bare with forward slashes, like Orca's direct cmd form.
	got := buildAntigravityWindowsHookCommand(`C:\Users\dev`, "PreToolUse")
	if want := "C:/Users/dev/.gorca/agent-hooks/antigravity-pre-tool-use.cmd"; got != want {
		t.Fatalf("direct command = %q, want %q", got, want)
	}
	if !isGorcaAntigravityCommand(got) {
		t.Fatalf("direct command not recognized as GOrca's: %q", got)
	}

	// Spaces and UNC roots cannot be started bare, so they use the encoded PowerShell launcher.
	for _, home := range []string{`C:\Users\Dev User`, `\\server\share\dev`} {
		cmd := buildAntigravityWindowsHookCommand(home, "Stop")
		if !strings.Contains(cmd, "powershell.exe -NoProfile -NonInteractive -EncodedCommand ") {
			t.Fatalf("%s: want PowerShell launcher, got %q", home, cmd)
		}
		b64 := strings.Fields(cmd[strings.Index(cmd, "-EncodedCommand ")+len("-EncodedCommand "):])[0]
		script, ok := decodeUTF16LEBase64(b64)
		if !ok {
			t.Fatalf("%s: launcher payload is not UTF-16LE base64", home)
		}
		wrapper := antigravityWindowsWrapperPath(home, "Stop")
		if !strings.Contains(script, "Test-Path -LiteralPath '"+wrapper+"' -PathType Leaf") || !strings.Contains(script, "exit $LASTEXITCODE") {
			t.Fatalf("%s: launcher does not run the wrapper:\n%s", home, script)
		}
		if !isGorcaAntigravityCommand(cmd) {
			t.Fatalf("%s: launcher not recognized as GOrca's", home)
		}
	}
	if isGorcaAntigravityCommand("C:/Users/dev/.orca/agent-hooks/antigravity-stop.cmd") {
		t.Fatal("Orca's wrapper must not be treated as GOrca's")
	}
}

func TestAntigravityWindowsScriptsAnswerAgyBeforeAnythingElse(t *testing.T) {
	core := buildAntigravityWindowsCoreScript()
	for _, want := range []string{
		"setlocal DisableDelayedExpansion",
		`if /I "%GORCA_ANTIGRAVITY_EVENT%"=="Stop" (` + "\n  echo " + AntigravityStopDecision,
		`) else if /I "%GORCA_ANTIGRAVITY_EVENT%"=="PreToolUse" (` + "\n  echo " + AntigravityPreToolUseDecision,
		`if "%GORCA_AGENT_HOOK_AUTH%"=="" exit /b 0`,
		`"%GORCA_AGENT_HOOK_HELPER%" --gorca-agent-hook antigravity >nul 2>nul`,
	} {
		if !strings.Contains(core, want) {
			t.Fatalf("core script missing %q:\n%s", want, core)
		}
	}
	if strings.Index(core, "echo "+AntigravityStopDecision) > strings.Index(core, "GORCA_AGENT_HOOK_AUTH") {
		t.Fatal("core script must print the decision before the GOrca context guard")
	}
	if strings.Contains(core, "exit /b 1") || strings.Contains(core, "%ERRORLEVEL%") {
		t.Fatal("core script must never return a failing exit code to agy")
	}

	for _, spec := range antigravityManagedEvents {
		w := buildAntigravityWindowsWrapperScript(spec.Name)
		for _, want := range []string{
			`set "GORCA_ANTIGRAVITY_EVENT=` + spec.Name + `"`,
			`set "GORCA_ANTIGRAVITY_CORE=%~dp0antigravity-hook.cmd"`,
			`  call "%GORCA_ANTIGRAVITY_CORE%"`,
			"echo " + AntigravityPreToolUseDecision,
		} {
			if !strings.Contains(w, want) {
				t.Fatalf("%s wrapper missing %q:\n%s", spec.Name, want, w)
			}
		}
		if owned, unmodified := VerifyManagedArtifact([]byte(w), managedScriptMarker); !owned || !unmodified {
			t.Fatalf("%s wrapper is not a stamped GOrca artifact", spec.Name)
		}
	}
}

func TestAntigravityWindowsInstallStatusAndRemove(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	t.Setenv("GORCA_ANTIGRAVITY_BIN", writeFakeCLI(t, binDir, "agy", "1.4.11"))
	backups := newPristineBackupStore(filepath.Join(home, "state"))
	cfgPath := antigravityHooksJSONPath(home)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(antigravityUserHooksJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := InstallAntigravityHooks(home, "windows", backups); err != nil {
		t.Fatalf("install: %v", err)
	}
	cfg := readAntigravityConfig(t, home)
	if cfg["orca-status"] == nil || cfg["my-bundle"] == nil {
		t.Fatalf("install touched other bundles: %v", cfg)
	}
	for _, spec := range antigravityManagedEvents {
		def := cfg[antigravityHookBundleName][spec.Name][0]
		if spec.Tool {
			def = def["hooks"].([]any)[0].(map[string]any)
		}
		if def["command"] != antigravityHookCommand(home, "windows", spec.Name) {
			t.Fatalf("%s: command = %v", spec.Name, def["command"])
		}
		if _, err := os.Stat(antigravityWindowsWrapperFilePath(home, "windows", spec.Name)); err != nil {
			t.Fatalf("%s wrapper missing: %v", spec.Name, err)
		}
	}
	corePath := antigravityManagedScriptPath(home, "windows")
	if !strings.HasSuffix(corePath, "antigravity-hook.cmd") {
		t.Fatalf("core path = %s", corePath)
	}
	if st := InspectAntigravityStatus(home, "windows", true); st.State != "ready" {
		t.Fatalf("status after Windows install = %+v, want ready", st)
	}

	installed, _ := os.ReadFile(cfgPath)
	if err := InstallAntigravityHooks(home, "windows", backups); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	if again, _ := os.ReadFile(cfgPath); string(again) != string(installed) {
		t.Fatal("reinstall rewrote hooks.json")
	}

	// A customized wrapper is reported, and removal refuses to delete it.
	wrapper := antigravityWindowsWrapperFilePath(home, "windows", "Stop")
	if err := os.WriteFile(wrapper, []byte("@echo off\r\nREM mine\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := InspectAntigravityStatus(home, "windows", true); st.State != "error" {
		t.Fatalf("status with a foreign wrapper = %+v, want error", st)
	}
	if err := os.WriteFile(wrapper, []byte(buildAntigravityWindowsWrapperScript("Stop")), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := RemoveAntigravityHooks(home, "windows", backups); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if raw, _ := os.ReadFile(cfgPath); string(raw) != antigravityUserHooksJSON {
		t.Fatalf("remove did not restore the pristine config:\n%s", raw)
	}
	for _, art := range antigravityManagedArtifacts(home, "windows") {
		if _, err := os.Stat(art.Path); !os.IsNotExist(err) {
			t.Fatalf("%s not removed: %v", art.Path, err)
		}
	}
}
