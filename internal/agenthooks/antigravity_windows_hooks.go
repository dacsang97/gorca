package agenthooks

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// On Windows agy hook commands run through whatever shell the host picks, so nested quoting is
// unreliable. Like Orca, each agy event gets its own small .cmd wrapper that names the event and
// calls the shared core script; hooks.json then stores only the wrapper path.

const antigravityWindowsCoreScriptName = ProviderAntigravity + "-hook.cmd"

var antigravityWindowsWrapperNames = map[string]string{
	"PreInvocation":  "antigravity-pre-invocation.cmd",
	"PostInvocation": "antigravity-post-invocation.cmd",
	"Stop":           "antigravity-stop.cmd",
	"PreToolUse":     "antigravity-pre-tool-use.cmd",
	"PostToolUse":    "antigravity-post-tool-use.cmd",
}

var (
	// Paths cmd.exe can start without quoting.
	windowsCmdSafePathRe = regexp.MustCompile(`^[A-Za-z0-9_.:\\~-]+$`)
	// UNC paths cannot be started consistently by every Windows hook host.
	windowsDriveLetterPathRe = regexp.MustCompile(`^[A-Za-z]:\\`)
)

// antigravityWindowsHookDir returns `<home>\.gorca\agent-hooks` with Windows separators, so
// generated commands are correct even when computed on another OS in tests.
func antigravityWindowsHookDir(homeDir string) string {
	home := strings.TrimRight(strings.ReplaceAll(homeDir, "/", `\`), `\`)
	return home + `\.gorca\agent-hooks`
}

func antigravityWindowsWrapperPath(homeDir, eventName string) string {
	return antigravityWindowsHookDir(homeDir) + `\` + antigravityWindowsWrapperNames[eventName]
}

// antigravityWindowsWrapperFilePath is the on-disk location of an event wrapper, next to the
// core script that managedScriptPath resolves.
func antigravityWindowsWrapperFilePath(homeDir, goos, eventName string) string {
	return filepath.Join(filepath.Dir(antigravityManagedScriptPath(homeDir, goos)), antigravityWindowsWrapperNames[eventName])
}

// buildAntigravityWindowsHookCommand stores a bare wrapper path when cmd.exe can start it
// unquoted (PowerShell 5.1 cannot parse a shell-level `||`, so the wrapper owns failure
// handling). Other paths use an encoded PowerShell launcher that runs the wrapper if present.
func buildAntigravityWindowsHookCommand(homeDir, eventName string) string {
	wrapper := antigravityWindowsWrapperPath(homeDir, eventName)
	if windowsCmdSafePathRe.MatchString(wrapper) && windowsDriveLetterPathRe.MatchString(wrapper) {
		return strings.ReplaceAll(wrapper, `\`, "/")
	}
	quoted := "'" + strings.ReplaceAll(wrapper, "'", "''") + "'"
	psScript := "# gorca-agent-hook:" + ProviderAntigravity + "\n" +
		"if (Test-Path -LiteralPath " + quoted + " -PathType Leaf) { & " + quoted + "; exit $LASTEXITCODE }; " +
		"if (-not $env:GORCA_AGENT_HOOK_AUTH -or -not $env:GORCA_AGENT_HOOK_DISCOVERY) { exit 0 }; " +
		"[Console]::In.ReadToEnd() | Out-Null; exit 0"
	return resolveWindowsPowerShellExe() + " -NoProfile -NonInteractive -EncodedCommand " + encodeUTF16LEBase64(psScript)
}

// antigravityHookCommand returns the hooks.json command for one agy event on the target OS.
func antigravityHookCommand(homeDir, goos, eventName string) string {
	if goos == "windows" {
		return buildAntigravityWindowsHookCommand(homeDir, eventName)
	}
	return BuildAntigravityHookCommand(eventName)
}

func antigravityWindowsDecisionBlock(eventVar string) []string {
	return []string{
		`if /I "%` + eventVar + `%"=="Stop" (`,
		`  echo ` + AntigravityStopDecision,
		`) else if /I "%` + eventVar + `%"=="PreToolUse" (`,
		`  echo ` + AntigravityPreToolUseDecision,
		`) else (`,
		`  echo {}`,
		`)`,
	}
}

// buildAntigravityWindowsCoreScript answers agy first, then forwards the payload to the GOrca
// helper only inside an enabled GOrca pane. It always exits 0 so it can never block agy.
func buildAntigravityWindowsCoreScript() string {
	lines := []string{
		"@echo off",
		// Delayed expansion corrupts literal ! characters in paths.
		"setlocal DisableDelayedExpansion",
		"REM " + managedScriptMarker,
	}
	lines = append(lines, antigravityWindowsDecisionBlock(EnvAntigravityEvent)...)
	lines = append(lines,
		`if "%GORCA_AGENT_HOOK_AUTH%"=="" exit /b 0`,
		`if "%GORCA_AGENT_HOOK_DISCOVERY%"=="" exit /b 0`,
		`if not "%GORCA_AGENT_HOOK_HELPER%"=="" if exist "%GORCA_AGENT_HOOK_HELPER%" (`,
		`  "%GORCA_AGENT_HOOK_HELPER%" --gorca-agent-hook `+ProviderAntigravity+` >nul 2>nul`,
		`  exit /b 0`,
		`)`,
		`if not "%GORCA_CLI_COMMAND%"=="" set "ORCA_CLI_COMMAND=%GORCA_CLI_COMMAND%"`,
		`if not "%ORCA_CLI_COMMAND%"=="" if exist "%ORCA_CLI_COMMAND%" (`,
		`  "%ORCA_CLI_COMMAND%" --gorca-agent-hook `+ProviderAntigravity+` >nul 2>nul`,
		`  exit /b 0`,
		`)`,
		"exit /b 0",
	)
	return StampManagedArtifact(strings.Join(lines, "\n"), "REM")
}

// buildAntigravityWindowsWrapperScript names the event and calls the core script beside it.
// Without the core it still prints the decision agy needs, so PreToolUse is never denied.
func buildAntigravityWindowsWrapperScript(eventName string) string {
	lines := []string{
		"@echo off",
		"setlocal DisableDelayedExpansion",
		"REM " + managedScriptMarker,
		`set "` + EnvAntigravityEvent + `=` + eventName + `"`,
		`set "GORCA_ANTIGRAVITY_CORE=%~dp0` + antigravityWindowsCoreScriptName + `"`,
		`if exist "%GORCA_ANTIGRAVITY_CORE%" (`,
		`  call "%GORCA_ANTIGRAVITY_CORE%"`,
		`  exit /b 0`,
		`)`,
	}
	lines = append(lines, antigravityWindowsDecisionBlock(EnvAntigravityEvent)...)
	lines = append(lines, "exit /b 0")
	return StampManagedArtifact(strings.Join(lines, "\n"), "REM")
}

// antigravityManagedArtifacts lists every script GOrca owns for agy on the target OS.
// The core script comes first so wrappers never point at a missing core after install.
func antigravityManagedArtifacts(homeDir, goos string) []managedArtifactFile {
	core := antigravityManagedScriptPath(homeDir, goos)
	if goos != "windows" {
		return []managedArtifactFile{{Path: core, Content: buildAntigravityScriptContent(), Perm: 0o700}}
	}
	out := []managedArtifactFile{{Path: core, Content: buildAntigravityWindowsCoreScript(), Perm: 0o600}}
	for _, spec := range antigravityManagedEvents {
		out = append(out, managedArtifactFile{
			Path:    antigravityWindowsWrapperFilePath(homeDir, goos, spec.Name),
			Content: buildAntigravityWindowsWrapperScript(spec.Name),
			Perm:    0o600,
		})
	}
	return out
}

type managedArtifactFile struct {
	Path    string
	Content string
	Perm    os.FileMode
}

// isGorcaAntigravityCommand recognizes every command form GOrca has written for agy.
func isGorcaAntigravityCommand(cmd string) bool {
	if strings.Contains(cmd, ".gorca/agent-hooks/"+ProviderAntigravity+"-hook.sh") {
		return true
	}
	lower := strings.ToLower(strings.ReplaceAll(cmd, `\`, "/"))
	if strings.Contains(lower, ".gorca/agent-hooks/"+ProviderAntigravity+"-") && strings.HasSuffix(strings.TrimSpace(lower), ".cmd") {
		return true
	}
	return isManagedHookCommand(cmd, ProviderAntigravity)
}
