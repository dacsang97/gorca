package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/tuiidle"
)

const (
	automationPromptEnvVar    = "GORCA_AUTOMATION_PROMPT"
	automationExecPathEnvVar  = "GORCA_AUTOMATION_AGENT_EXEC"
	tuiPromptStartupWaitMax   = 6 * time.Second
	tuiPromptSubmitDelay      = 200 * time.Millisecond
	automationAgentStartGrace = 2 * time.Minute
	automationObserveLimit    = 6 * time.Hour
)

type ptyLaunchPlan struct {
	Command           string
	Shell             string
	ShellDialect      AgentStartupShell
	Env               map[string]string
	PostSpawnStdinTxt string
}

// ResolvePTYStartupShell determines the exact shell executable and quoting dialect (`posix`, `powershell`, or `cmd`)
// that `ptyhost/worker.go` will execute so command tokens are quoted strictly for that dialect.
func ResolvePTYStartupShell(explicitShell string) (string, AgentStartupShell) {
	sh := strings.TrimSpace(explicitShell)
	if runtime.GOOS == "windows" {
		if sh == "" {
			if p, err := exec.LookPath("powershell.exe"); err == nil {
				return p, StartupShellPowerShell
			}
			if p, err := exec.LookPath("pwsh.exe"); err == nil {
				return p, StartupShellPowerShell
			}
			if cs := strings.TrimSpace(os.Getenv("COMSPEC")); cs != "" {
				return cs, StartupShellCmd
			}
			return "cmd.exe", StartupShellCmd
		}
		base := strings.ToLower(filepath.Base(sh))
		if strings.HasPrefix(sh, "/") ||
			base == "sh" || base == "bash" || base == "bash.exe" || base == "git-bash" ||
			base == "wsl" || base == "wsl.exe" || base == "zsh" || base == "dash" || base == "ksh" {
			return sh, StartupShellPosix
		}
		if strings.Contains(base, "pwsh") || strings.Contains(base, "powershell") {
			return sh, StartupShellPowerShell
		}
		return sh, StartupShellCmd
	}
	if sh == "" {
		cand := resolveTerminalShell("")
		switch strings.ToLower(filepath.Base(cand)) {
		case "zsh", "bash", "sh", "dash", "ksh":
			return cand, StartupShellPosix
		default:
			if p, err := exec.LookPath("sh"); err == nil && filepath.IsAbs(p) {
				return p, StartupShellPosix
			}
			return "/bin/sh", StartupShellPosix
		}
	}
	return sh, StartupShellPosix
}

// BuildShellSafePTYLaunchPlan constructs a shell-dialect-quoted startup command for `agentID`
// with zero prompt interpolation in command text:
// - CLI-argv agents on POSIX/PowerShell reference `$GORCA_AUTOMATION_PROMPT` / `$env:GORCA_AUTOMATION_PROMPT` as a single argument.
// - Interactive-only TUIs (`antigravity`, `aider`, `amp`, etc.) or `cmd.exe` launch with validated flags only and deliver `prompt + "\r"` via PTY stdin after attach!
func BuildShellSafePTYLaunchPlan(
	agentID string,
	execPath string,
	shellOverride string,
	auto Automation,
	wtPath string,
	orcadRoot string,
) (ptyLaunchPlan, error) {
	normAgent, err := NormalizeAutomationAgentID(agentID)
	if err != nil {
		return ptyLaunchPlan{}, err
	}
	if strings.TrimSpace(execPath) == "" {
		return ptyLaunchPlan{}, fmt.Errorf("The %s CLI executable was not found on PATH.", normAgent)
	}

	rawArgs := auto.ExtraAgentArgs
	if auto.AgentArgs != nil && strings.TrimSpace(*auto.AgentArgs) != "" {
		rawArgs = *auto.AgentArgs
	}
	parsedExtras, err := ParseAndValidateExtraAgentArgs(normAgent, rawArgs, wtPath, orcadRoot)
	if err != nil {
		return ptyLaunchPlan{}, err
	}

	var flagTokens []string
	// Structured LaunchPreferences (`model`, `effort`, owner-approved `permissionMode`)
	if auto.LaunchPreferences != nil {
		if auto.LaunchPreferences.Model != "" && !parsedExtras.HasModel {
			flagTokens = append(flagTokens, "--model", auto.LaunchPreferences.Model)
		}
		if eff := auto.LaunchPreferences.Options["effort"]; eff != "" && !parsedExtras.HasEffort {
			switch normAgent {
			case "codex":
				flagTokens = append(flagTokens, "-c", "model_reasoning_effort="+eff)
			case "pi":
				flagTokens = append(flagTokens, "--thinking", eff)
			case "claude", "antigravity", "codebuddy", "grok":
				flagTokens = append(flagTokens, "--effort", eff)
			}
		}
		if pm := strings.TrimSpace(auto.LaunchPreferences.PermissionMode); pm != "" && pm != "default" {
			flagTokens = append(flagTokens, mapOwnerPermissionModeToProviderFlags(normAgent, pm)...)
		}
	}
	flagTokens = append(flagTokens, parsedExtras.Tokens...)

	resolvedShell, dialect := ResolvePTYStartupShell(shellOverride)
	env := map[string]string{
		automationExecPathEnvVar: execPath,
	}

	// Build quoted argv tokens and verify zero control chars + round-trip tokenization!
	quotedFlags := make([]string, len(flagTokens))
	for i, tok := range flagTokens {
		if hasExtraAgentControlChar(tok) {
			return ptyLaunchPlan{}, fmt.Errorf("Startup flag %q contains forbidden control characters.", tok)
		}
		quotedFlags[i] = QuoteStartupArg(tok, dialect)
		if dialect == StartupShellPosix {
			reparsed, spans, tErr := TokenizePosixCommandTemplate(quotedFlags[i])
			if tErr != nil || len(reparsed) != 1 || reparsed[0] != tok || (len(spans) == 1 && spans[0].divergesFromShell) {
				return ptyLaunchPlan{}, fmt.Errorf("Failed to safely quote startup flag %q.", tok)
			}
		}
	}

	var execExpr string
	switch dialect {
	case StartupShellPowerShell:
		execExpr = `& $env:` + automationExecPathEnvVar
	case StartupShellCmd:
		execExpr = `"%` + automationExecPathEnvVar + `%"`
	default:
		execExpr = `"$` + automationExecPathEnvVar + `"`
	}

	parts := []string{execExpr}
	parts = append(parts, quotedFlags...)

	promptSpec, supportsArgvPrompt := agentPromptArgs[normAgent]
	// On `cmd.exe`, `%VAR%` cannot safely carry multiline prompts; fall back to post-spawn PTY stdin delivery!
	if supportsArgvPrompt && dialect != StartupShellCmd {
		env[automationPromptEnvVar] = auto.Prompt
		if promptSpec.before != "" {
			parts = append(parts, QuoteStartupArg(promptSpec.before, dialect))
		}
		if promptSpec.after != "" {
			parts = append(parts, QuoteStartupArg(promptSpec.after, dialect))
		}
		if dialect == StartupShellPowerShell {
			parts = append(parts, "$env:"+automationPromptEnvVar)
		} else {
			parts = append(parts, `"$`+automationPromptEnvVar+`"`)
		}
		return ptyLaunchPlan{
			Command:      strings.Join(parts, " "),
			Shell:        resolvedShell,
			ShellDialect: dialect,
			Env:          env,
		}, nil
	}

	// Interactive-only TUI (`antigravity`/`agy`, `aider`, `amp`) or `cmd.exe`: deliver prompt via PTY stdin post-spawn!
	return ptyLaunchPlan{
		Command:           strings.Join(parts, " "),
		Shell:             resolvedShell,
		ShellDialect:      dialect,
		Env:               env,
		PostSpawnStdinTxt: auto.Prompt,
	}, nil
}

// BuildShellSafePTYResumePlan constructs a shell-dialect-quoted interactive CLI resume command
// for an executed automation run (`--resume <id>`, `resume <id>`, `--conversation <id>`, `--session <id>`,
// or workspace-scoped `--continue` / `resume --last` when no provider session ID was recorded).
func BuildShellSafePTYResumePlan(
	agentID string,
	execPath string,
	shellOverride string,
	auto Automation,
	wtPath string,
	orcadRoot string,
	providerSessionID string,
) (ptyLaunchPlan, error) {
	normAgent, err := NormalizeAutomationAgentID(agentID)
	if err != nil {
		return ptyLaunchPlan{}, err
	}
	if strings.TrimSpace(execPath) == "" {
		return ptyLaunchPlan{}, fmt.Errorf("The %s CLI executable was not found on PATH.", normAgent)
	}

	var flagTokens []string
	rawArgs := auto.ExtraAgentArgs
	if auto.AgentArgs != nil && strings.TrimSpace(*auto.AgentArgs) != "" {
		rawArgs = *auto.AgentArgs
	}
	if parsedExtras, pErr := ParseAndValidateExtraAgentArgs(normAgent, rawArgs, wtPath, orcadRoot); pErr == nil {
		if auto.LaunchPreferences != nil {
			if auto.LaunchPreferences.Model != "" && !parsedExtras.HasModel {
				flagTokens = append(flagTokens, "--model", auto.LaunchPreferences.Model)
			}
			if eff := auto.LaunchPreferences.Options["effort"]; eff != "" && !parsedExtras.HasEffort {
				switch normAgent {
				case "codex":
					flagTokens = append(flagTokens, "-c", "model_reasoning_effort="+eff)
				case "pi":
					flagTokens = append(flagTokens, "--thinking", eff)
				case "claude", "antigravity", "codebuddy", "grok":
					flagTokens = append(flagTokens, "--effort", eff)
				}
			}
			if pm := strings.TrimSpace(auto.LaunchPreferences.PermissionMode); pm != "" && pm != "default" {
				flagTokens = append(flagTokens, mapOwnerPermissionModeToProviderFlags(normAgent, pm)...)
			}
		}
		flagTokens = append(flagTokens, parsedExtras.Tokens...)
	}

	sid := strings.TrimSpace(providerSessionID)
	if hasExtraAgentControlChar(sid) {
		sid = ""
	}
	flagTokens = append(flagTokens, providerCLIResumeTokens(normAgent, sid)...)

	resolvedShell, dialect := ResolvePTYStartupShell(shellOverride)
	env := map[string]string{
		automationExecPathEnvVar: execPath,
	}

	quotedFlags := make([]string, len(flagTokens))
	for i, tok := range flagTokens {
		if hasExtraAgentControlChar(tok) {
			return ptyLaunchPlan{}, fmt.Errorf("Resume flag %q contains forbidden control characters.", tok)
		}
		quotedFlags[i] = QuoteStartupArg(tok, dialect)
		if dialect == StartupShellPosix {
			reparsed, spans, tErr := TokenizePosixCommandTemplate(quotedFlags[i])
			if tErr != nil || len(reparsed) != 1 || reparsed[0] != tok || (len(spans) == 1 && spans[0].divergesFromShell) {
				return ptyLaunchPlan{}, fmt.Errorf("Failed to safely quote resume flag %q.", tok)
			}
		}
	}

	var execExpr string
	switch dialect {
	case StartupShellPowerShell:
		execExpr = `& $env:` + automationExecPathEnvVar
	case StartupShellCmd:
		execExpr = `"%` + automationExecPathEnvVar + `%"`
	default:
		execExpr = `"$` + automationExecPathEnvVar + `"`
	}

	parts := make([]string, 0, 1+len(quotedFlags))
	parts = append(parts, execExpr)
	parts = append(parts, quotedFlags...)
	return ptyLaunchPlan{
		Command:      strings.Join(parts, " "),
		Shell:        resolvedShell,
		ShellDialect: dialect,
		Env:          env,
	}, nil
}

func providerCLIResumeTokens(normAgent, sid string) []string {
	if sid != "" {
		switch normAgent {
		case "codex", "muse":
			return []string{"resume", sid}
		case "antigravity":
			return []string{"--conversation", sid}
		case "opencode", "kimi":
			return []string{"--session", sid}
		case "pi":
			if strings.ContainsAny(sid, `/\`) || strings.HasSuffix(strings.ToLower(sid), ".jsonl") {
				return []string{"--session", sid}
			}
			return []string{"--continue"}
		case "copilot":
			return []string{"--resume=" + sid}
		case "kiro":
			return []string{"--resume-id", sid}
		case "cline":
			return []string{"--id", sid}
		case "rovo":
			return []string{"--restore", sid}
		case "claude", "omp", "cursor", "gemini", "droid", "grok", "devin", "qwen", "codebuddy", "hermes", "prime-agent", "jcode", "zcode":
			return []string{"--resume", sid}
		default:
			return nil
		}
	}
	// Fallback when no provider session ID was recorded on the run: resume the most recent
	// conversation in the run's workspace for providers that support directory-scoped continuation.
	switch normAgent {
	case "claude", "omp", "pi", "opencode", "antigravity", "copilot":
		return []string{"--continue"}
	case "codex":
		return []string{"resume", "--last"}
	case "gemini":
		return []string{"--resume", "latest"}
	default:
		return nil
	}
}

func mapOwnerPermissionModeToProviderFlags(normAgent, permMode string) []string {
	switch normAgent {
	case "claude":
		switch permMode {
		case "bypassPermissions", "full-access":
			return []string{"--dangerously-skip-permissions"}
		case "auto", "acceptEdits", "plan":
			return []string{"--permission-mode", permMode}
		}
	case "codex":
		switch permMode {
		case "bypassPermissions", "full-access":
			return []string{"--dangerously-bypass-approvals-and-sandbox"}
		case "auto":
			return []string{"--full-auto"}
		}
	}
	return nil
}

// CanReuseAuthenticatedAgentPTY enforces Finding #10:
// NEVER trust spoofable OSC 9999 `sess.AgentStatus` or terminal window titles!
// Reuse is permitted ONLY when:
// 1. `s.agentHooks.LookupStatus(sess) != nil` (proving an authenticated Managed Hook binding with live `AgentPID` + start time), AND
// 2. `hooked.AgentType == normAgent`, AND
// 3. `hooked.State == "idle" || hooked.State == "done"` (not currently mid-turn or blocked on permission), AND
// 4. `sess.FgPgid != shellPID` when both are reported (guaranteeing the agent was not Ctrl+Z suspended back to a login shell).
func CanReuseAuthenticatedAgentPTY(s *runtimeServer, sess ptyhost.Session, normAgent string) bool {
	if s == nil || s.agentHooks == nil || !sess.IsAlive {
		return false
	}
	if !s.agentHooks.HasVerifiedLiveAgentPID(sess, normAgent) {
		return false
	}
	hooked := s.agentHooks.LookupStatus(sess)
	if hooked == nil || hooked.AgentType != normAgent {
		return false
	}
	if hooked.State != "idle" && hooked.State != "done" {
		return false
	}
	shellPID := derefUint32(sess.PID)
	if runtime.GOOS != "windows" {
		if sess.FgPgid <= 0 || shellPID == 0 || uint32(sess.FgPgid) == shellPID {
			return false
		}
	} else if sess.FgPgid > 0 && shellPID > 0 && uint32(sess.FgPgid) == shellPID {
		return false
	}
	return true
}

func (svc *AutomationService) executeDetachedPTYRun(
	ctx context.Context,
	profileID string,
	auto Automation,
	run AutomationRun,
	wt orcarpc.WorktreeInfo,
) (AutomationRun, error) {
	t := svc.s.terminal
	if t == nil || t.host == nil {
		return run, errors.New("Native PTY terminal host is not available on this runtime.")
	}
	normAgent, err := NormalizeAutomationAgentID(auto.AgentID)
	if err != nil {
		return run, err
	}

	store := svc.s.catalog.currentStore()
	var handle, paneKey string
	reusedExisting := false

	// Check authenticated `reuseSession` eligibility on `existing` workspaces first!
	if auto.ReuseSession && auto.WorkspaceMode == "existing" && store != nil {
		svc.terminalOwnershipMu.Lock()
		if _, prevRuns, lErr := loadAutomationSnapshotFromStore(ctx, store); lErr == nil {
			for _, prev := range prevRuns {
				if prev.AutomationID == auto.ID && prev.ID != run.ID && prev.TerminalPtyID != nil && *prev.TerminalPtyID != "" {
					if prev.TerminalResumed {
						break // The user took over the last terminal; start a fresh automation terminal.
					}
					candHandle := *prev.TerminalPtyID
					if sessions, sErr := t.listSessions(ctx); sErr == nil {
						for _, sess := range sessions.Sessions {
							if sess.SessionID == candHandle && CanReuseAuthenticatedAgentPTY(svc.s, sess, normAgent) {
								handle = candHandle
								if prev.TerminalPaneKey != nil && *prev.TerminalPaneKey != "" {
									paneKey = *prev.TerminalPaneKey
								} else {
									paneKey = candHandle + ":" + candHandle
								}
								reusedExisting = true
								break
							}
						}
					}
					break
				}
			}
		}
		if !reusedExisting {
			svc.terminalOwnershipMu.Unlock()
		}
	}

	var stdinToDeliver string
	var dispatchedAt int64
	if reusedExisting {
		dispatchedAt = time.Now().UnixMilli()
		stdinToDeliver = auto.Prompt
	} else {
		execPath := terminalAgentExecutable(normAgent)
		if execPath == "" {
			return run, fmt.Errorf("The %s CLI executable was not found on this host's PATH.", normAgent)
		}
		plan, pErr := BuildShellSafePTYLaunchPlan(normAgent, execPath, "", auto, wt.Path, svc.s.root)
		if pErr != nil {
			return run, pErr
		}

		activate := false
		createRaw, _ := json.Marshal(map[string]any{
			"worktree":    "id:" + wt.ID,
			"cwd":         wt.Path,
			"command":     plan.Command,
			"shell":       plan.Shell,
			"launchAgent": normAgent,
			"env":         plan.Env,
			"activate":    &activate,
			"select":      &activate,
		})
		// An argv prompt can finish before terminal tab creation returns.
		dispatchedAt = time.Now().UnixMilli()
		createdOut, rpcErr := svc.s.catalog.createTerminalTabWithFallbackTitle(ctx, createRaw, firstNonempty(run.Title, auto.Name))
		if rpcErr != nil {
			return run, errors.New(rpcErr.Message)
		}
		tabItem := createdOut.(map[string]any)["tab"].(orcarpc.SessionTabItem)
		handle = firstNonempty(tabItem.Terminal, tabItem.PtyID)
		if handle == "" {
			return run, errors.New("Terminal tab was created without a live PTY handle.")
		}
		leafID := firstNonempty(tabItem.LeafID, tabItem.ID)
		paneKey = tabItem.ID + ":" + leafID
		stdinToDeliver = plan.PostSpawnStdinTxt
	}

	run.SessionKind = "terminal"
	run.ChatSessionID = nil
	run.ChatTurnID = ""
	run.TerminalSessionID = &handle
	run.TerminalPaneKey = &paneKey
	run.TerminalPtyID = &handle
	run.Status = "dispatched"
	run.DispatchedAt = &dispatchedAt
	run.LaunchedAt = &dispatchedAt
	if store != nil {
		saveErr := svc.saveRunMutation(ctx, store, profileID, run)
		if reusedExisting {
			svc.terminalOwnershipMu.Unlock()
			if saveErr != nil {
				return run, saveErr
			}
		}
		sel := svc.projectItemSelector(ctx, auto)
		svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
	}

	if stdinToDeliver != "" {
		if err := svc.deliverPromptToTUIStdin(ctx, handle, normAgent, stdinToDeliver, reusedExisting); err != nil {
			return run, err
		}
	}

	return svc.observePTYRunCompletion(ctx, auto, run, wt, handle, paneKey, normAgent, dispatchedAt)
}

func (svc *AutomationService) deliverPromptToTUIStdin(
	ctx context.Context,
	handle string,
	normAgent string,
	prompt string,
	reused bool,
) error {
	t := svc.s.terminal
	if t == nil || t.host == nil {
		return errors.New("PTY host unavailable")
	}
	if !reused {
		// Wait for interactive TUI binary to fork from shell / attach hooks or produce initial render output!
		waitDeadline := time.Now().Add(tuiPromptStartupWaitMax)
		for time.Now().Before(waitDeadline) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			ready := false
			if sessions, err := t.listSessions(ctx); err == nil {
				for _, sess := range sessions.Sessions {
					if sess.SessionID != handle {
						continue
					}
					if !sess.IsAlive {
						return fmt.Errorf("%s exited before accepting the automation prompt.", normAgent)
					}
					if svc.s.agentHooks != nil && svc.s.agentHooks.LookupStatus(sess) != nil {
						ready = true
						break
					}
					shellPID := derefUint32(sess.PID)
					if (sess.FgPgid > 0 && shellPID > 0 && uint32(sess.FgPgid) != shellPID) || sess.LastTitle != "" || sess.AgentStatus != "" {
						ready = true
						break
					}
				}
			}
			if ready {
				// Short settle pause so TUI input loop is mounted after initial ANSI banner.
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(250 * time.Millisecond):
				}
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}

	cleanPrompt := strings.TrimRight(prompt, "\r\n")
	if err := t.host.Write(ctx, handle, cleanPrompt); err != nil {
		return fmt.Errorf("Failed to write automation prompt to PTY stdin: %w", err)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(tuiPromptSubmitDelay):
	}
	if err := t.host.Write(ctx, handle, "\r"); err != nil {
		return fmt.Errorf("Failed to submit automation prompt Enter key to PTY stdin: %w", err)
	}
	return nil
}

func (svc *AutomationService) observePTYRunCompletion(
	ctx context.Context,
	auto Automation,
	run AutomationRun,
	wt orcarpc.WorktreeInfo,
	handle string,
	paneKey string,
	normAgent string,
	dispatchedAtMS int64,
) (outRun AutomationRun, outErr error) {
	t := svc.s.terminal
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	sawWorkingAfterDispatch := false
	sawHook := false
	watchDeadline := time.Now().Add(automationObserveLimit)
	command := terminalAgentExecutable(normAgent)
	var missingSince time.Time
	var screenAt time.Time
	var screen visibleTerminalSnapshot
	var probedTurn int64
	var reportedRuleError bool
	// Keep the latest observed open turn to distinguish a mid-turn exit from
	// a receipt that arrives between the last poll and process exit.
	var hookTurnOpenSince int64
	latestTurnInterrupted := false
	latestReply := ""
	var incarnation string
	if record, ok := t.loadDiskRecord(handle); ok {
		incarnation = record.IncarnationID
	}
	lastHookSessionID := svc.lookupPTYProviderSessionID(handle, normAgent)
	defer func() {
		svc.attachProviderSessionID(&outRun, normAgent, firstNonempty(svc.lookupPTYProviderSessionID(handle, normAgent), lastHookSessionID))
	}()

	for {
		select {
		case <-ctx.Done():
			if snap := svc.capturePTYSnapshot(context.Background(), handle); snap != nil {
				run.OutputSnapshot = snap
			}
			return run, ctx.Err()
		case <-ticker.C:
		}
		now := time.Now()
		if !now.Before(watchDeadline) {
			return svc.failObservedAutomation(ctx, run, handle, "watchTimedOut", "GOrca stopped watching this run after 6h without a completion signal.")
		}
		if sid := svc.lookupPTYProviderSessionID(handle, normAgent); sid != "" {
			lastHookSessionID = sid
		}

		sessions, err := t.listSessions(ctx)
		if err != nil {
			continue
		}
		var foundSess *ptyhost.Session
		for i := range sessions.Sessions {
			if sessions.Sessions[i].SessionID == handle {
				foundSess = &sessions.Sessions[i]
				break
			}
		}

		// Case A: PTY process exited!
		if foundSess == nil || !foundSess.IsAlive {
			exitCode, hasExit := svc.readPTYExitCode(ctx, handle)
			// The PTY inventory can change before the matching exit frame is delivered.
			if !hasExit {
				if missingSince.IsZero() {
					missingSince = now
				}
				if now.Sub(missingSince) < time.Second {
					continue
				}
			}
			if snap := svc.capturePTYSnapshot(context.Background(), handle); snap != nil {
				run.OutputSnapshot = snap
			}
			if reply, interrupted, endedAt := svc.s.agentHooks.automationTurnReceipt(handle, incarnation, dispatchedAtMS); endedAt != 0 {
				latestReply, latestTurnInterrupted = reply, interrupted
				if endedAt >= hookTurnOpenSince {
					hookTurnOpenSince = 0
				}
			}
			if hookTurnOpenSince != 0 || latestTurnInterrupted {
				return svc.markPTYRunInterrupted(run, handle)
			}
			if !hasExit {
				return svc.markPTYRunInterrupted(run, handle)
			}
			if exitCode < 0 {
				return svc.markPTYRunInterrupted(run, handle)
			}
			if exitCode != 0 {
				errMsg := fmt.Sprintf("Agent terminal exited with code %d.", exitCode)
				run.Status = "dispatch_failed"
				run.Error = &errMsg
				return run, errors.New(errMsg)
			}
			if strings.TrimSpace(latestReply) != "" {
				run.OutputSnapshot = &AutomationRunOutputSnapshot{Format: "plain_text", Content: latestReply, CapturedAt: now.UnixMilli()}
			}
			run.Status = "completed"
			run.Error = nil
			return run, nil
		}

		incarnation = foundSess.IncarnationID
		missingSince = time.Time{}
		hooked := svc.s.agentHooks.LookupStatus(*foundSess)
		freshTurn := hooked != nil && hooked.TurnEndedAtMS >= dispatchedAtMS && hooked.TurnEndedAtMS != 0
		frameChanged := (screen.LastTitle != "" && screen.LastTitle != foundSess.LastTitle) ||
			(screen.AgentStatus != "" && screen.AgentStatus != foundSess.AgentStatus)
		if now.Sub(screenAt) >= time.Second || frameChanged || (freshTurn && hooked.TurnEndedAtMS != probedTurn) {
			screenAt = now
			if freshTurn {
				probedTurn = hooked.TurnEndedAtMS
			}
			probeCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
			next, err := t.readVisibleSnapshot(probeCtx, handle, terminalIdleCursorRadius)
			cancel()
			screen = next
			if err != nil {
				screen = visibleTerminalSnapshot{}
			}
			// Hook state can advance while the viewport RPC is in flight.
			hooked = svc.s.agentHooks.LookupStatus(*foundSess)
			freshTurn = hooked != nil && hooked.TurnEndedAtMS >= dispatchedAtMS && hooked.TurnEndedAtMS != 0
			now = time.Now()
		}

		in := terminalIdleInput(*foundSess, screen, normAgent, now.UnixMilli())
		in.Hook = terminalIdleHook(hooked, dispatchedAtMS, now.UnixMilli(), in.Lines)
		if hooked != nil {
			sawHook = true
			if freshTurn {
				latestReply, latestTurnInterrupted = hooked.LastAssistantMessage, hooked.TurnInterrupted
			}
			switch hooked.State {
			case "working", "waiting", "blocked":
				if !freshTurn || hooked.TurnEndedAtMS < hooked.StateStartedAtMS {
					hookTurnOpenSince = max(dispatchedAtMS, hooked.StateStartedAtMS)
				} else {
					hookTurnOpenSince = 0
				}
			}
		}
		verdict, err := tuiidle.Evaluate(in)
		if err != nil {
			if !reportedRuleError {
				svc.s.logDiag("automation_tui_idle_error", map[string]any{"runId": run.ID, "error": err.Error()})
				reportedRuleError = true
			}
			continue
		}
		switch verdict.Kind {
		case "blocked":
			return svc.failBlockedAutomation(ctx, auto, run, wt.ID, handle, paneKey, normAgent, verdict.Reason)
		case "working":
			sawWorkingAfterDispatch = true
		}
		if hooked != nil && hooked.State == "working" {
			sawWorkingAfterDispatch = true
		}

		// As in Orca's watcher, a fresh settled hook can finish a pane whose
		// screen never settles, but only after the held-done window.
		heldDone := automationHeldDone(hooked, in.Hook, dispatchedAtMS, now.UnixMilli())
		if freshTurn && (verdict.Ready() || heldDone) {
			if latestTurnInterrupted {
				run.OutputSnapshot = svc.capturePTYSnapshot(ctx, handle)
				return svc.markPTYRunInterrupted(run, handle)
			}
			if strings.TrimSpace(latestReply) != "" {
				run.OutputSnapshot = &AutomationRunOutputSnapshot{Format: "plain_text", Content: latestReply, CapturedAt: now.UnixMilli()}
			} else {
				run.OutputSnapshot = svc.capturePTYSnapshot(ctx, handle)
			}
			run.Status, run.Error = "completed", nil
			return run, nil
		}

		if !sawHook && !sawWorkingAfterDispatch && now.Sub(screenAt) < 200*time.Millisecond && len(in.Lines) != 0 {
			in.Commands = []string{normAgent, command}
			if line, err := tuiidle.MissingCommand(in); err == nil && line != "" {
				return svc.failObservedAutomation(ctx, run, handle, "agentCommandMissing", fmt.Sprintf("Automation agent did not start; this host could not run its command (%s).", line))
			}
		}
		startGraceElapsed := now.UnixMilli()-dispatchedAtMS >= automationAgentStartGrace.Milliseconds()
		if !sawHook && verdict.Ready() && !in.ShellForeground && (sawWorkingAfterDispatch || startGraceElapsed) {
			run.OutputSnapshot = svc.capturePTYSnapshot(ctx, handle)
			run.Status, run.Error = "completed", nil
			return run, nil
		}
		if hooked == nil && sawWorkingAfterDispatch {
			rec, hasRec := t.record(*foundSess)
			if in.ShellForeground || (hasRec && sawHook && resolveLiveTerminalAgentForServer(svc.s, *foundSess, rec) == nil) {
				run.OutputSnapshot = svc.capturePTYSnapshot(ctx, handle)
				return svc.markPTYRunInterrupted(run, handle)
			}
		}
		if !sawWorkingAfterDispatch && !sawHook && startGraceElapsed {
			return svc.failObservedAutomation(ctx, run, handle, "agentNeverStarted", "Automation agent never started after the prompt was submitted.")
		}
	}
}

func automationHeldDone(agent *detectedTerminalAgent, hook *tuiidle.Hook, sentAt, now int64) bool {
	return agent != nil && agent.TurnEndedAtMS != 0 && agent.TurnEndedAtMS >= sentAt &&
		(agent.State == "done" || agent.State == "idle" || (hook != nil && hook.BackgroundHold)) &&
		now-agent.TurnEndedAtMS >= (30*time.Second).Milliseconds()
}

func (svc *AutomationService) failObservedAutomation(ctx context.Context, run AutomationRun, handle, code, message string) (AutomationRun, error) {
	run.Status = "dispatch_failed"
	run.ErrorCode = code
	run.Error = &message
	run.OutputSnapshot = svc.capturePTYSnapshot(ctx, handle)
	return run, errors.New(message)
}

func (svc *AutomationService) failBlockedAutomation(ctx context.Context, auto Automation, run AutomationRun, worktreeID, handle, paneKey, agent, reason string) (AutomationRun, error) {
	svc.emitAutomationWaitingAlert(auto, run, worktreeID, paneKey, agent, reason)
	if reason == "agent-hooks-review-prompt" {
		return svc.failObservedAutomation(ctx, run, handle, "hooksReviewBlocked", "The agent is waiting for someone to review new or changed hooks (\"Hooks need review\"). Open this run and trust them, or remove them. Scheduled runs keep going and succeed once nothing needs review.")
	}
	return svc.failObservedAutomation(ctx, run, handle, "", fmt.Sprintf("Automation agent is blocked: %s.", reason))
}

// markPTYRunInterrupted fails a run whose agent or terminal went away in the middle of a turn.
// The caller has already stored the terminal's last screen as the run's output.
func (svc *AutomationService) markPTYRunInterrupted(run AutomationRun, handle string) (AutomationRun, error) {
	errMsg := "The agent stopped before finishing its turn."
	if exitCode, hasExit := svc.lookupPTYExitCode(handle); hasExit && exitCode > 0 {
		errMsg = fmt.Sprintf("The agent stopped before finishing its turn (terminal exited with code %d).", exitCode)
	}
	run.Status = "dispatch_failed"
	run.Error = &errMsg
	run.ErrorCode = "runInterrupted"
	return run, errors.New(errMsg)
}

func (svc *AutomationService) capturePTYSnapshot(ctx context.Context, handle string) *AutomationRunOutputSnapshot {
	if handle == "" || svc.s == nil || svc.s.terminal == nil || svc.s.terminal.host == nil {
		return nil
	}
	sCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := svc.s.terminal.host.Snapshot(sCtx, handle, 500)
	var combined string
	if err == nil && len(raw) > 0 {
		var snap struct {
			ScrollbackANSI string `json:"scrollbackAnsi"`
			SnapshotANSI   string `json:"snapshotAnsi"`
		}
		if json.Unmarshal(raw, &snap) == nil {
			combined = snap.ScrollbackANSI + snap.SnapshotANSI
		}
	}
	if combined == "" && svc.s.root != "" {
		if hist, hErr := os.ReadFile(filepath.Join(svc.s.root, "terminal-history", handle+".txt")); hErr == nil {
			combined = string(hist)
		}
	}
	if strings.TrimSpace(combined) == "" {
		return nil
	}
	plain := ansiEscapePattern.ReplaceAllString(combined, "")
	plain = strings.ReplaceAll(plain, "\r\n", "\n")
	plain = strings.ReplaceAll(plain, "\r", "\n")
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return nil
	}
	return &AutomationRunOutputSnapshot{
		Format:     "plain_text",
		Content:    plain,
		CapturedAt: time.Now().UnixMilli(),
		Truncated:  false,
	}
}

// RecordPTYExitFromFrame records a PTY session's observed exit code from `ptyhost` stream exit frames.
func (svc *AutomationService) RecordPTYExitFromFrame(sessionID string, payload json.RawMessage) {
	if svc == nil || sessionID == "" || len(payload) == 0 {
		return
	}
	var cause ptyhost.ExitCause
	if json.Unmarshal(payload, &cause) == nil {
		if code, ok := automationPTYExitCode(&cause); ok {
			svc.RecordPTYExitCode(sessionID, code)
		}
	}
}

func automationPTYExitCode(cause *ptyhost.ExitCause) (int, bool) {
	switch {
	case cause == nil:
		return 0, false
	case cause.Closed:
		return -1, true
	case cause.Signal != nil && *cause.Signal > 0:
		return -*cause.Signal, true
	case cause.ExitCode != nil:
		return *cause.ExitCode, true
	default:
		return 0, false
	}
}

func (svc *AutomationService) readPTYExitCode(ctx context.Context, handle string) (int, bool) {
	if code, ok := svc.lookupPTYExitCode(handle); ok {
		return code, true
	}
	t := svc.s.terminal
	if t == nil || t.host == nil {
		return 0, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	raw, err := t.host.Snapshot(probeCtx, handle, 1)
	if err != nil {
		return 0, false
	}
	var snap struct {
		Exit *ptyhost.ExitCause `json:"exit"`
	}
	if json.Unmarshal(raw, &snap) != nil {
		return 0, false
	}
	return automationPTYExitCode(snap.Exit)
}

func (svc *AutomationService) RecordPTYExitCode(sessionID string, code int) {
	if svc == nil || sessionID == "" {
		return
	}
	svc.schedMu.Lock()
	defer svc.schedMu.Unlock()
	if svc.ptyExitCodes == nil || len(svc.ptyExitCodes) >= 256 {
		svc.ptyExitCodes = make(map[string]int, 32)
	}
	svc.ptyExitCodes[sessionID] = code
}

func (svc *AutomationService) lookupPTYExitCode(sessionID string) (int, bool) {
	if svc == nil || sessionID == "" {
		return 0, false
	}
	svc.schedMu.Lock()
	defer svc.schedMu.Unlock()
	if svc.ptyExitCodes == nil {
		return 0, false
	}
	c, ok := svc.ptyExitCodes[sessionID]
	return c, ok
}

func (svc *AutomationService) lookupPTYProviderSessionID(handle, normAgent string) string {
	if svc == nil || svc.s == nil || svc.s.agentHooks == nil || handle == "" {
		return ""
	}
	return svc.s.agentHooks.LookupLastSessionID(handle, normAgent)
}

func (svc *AutomationService) attachProviderSessionID(run *AutomationRun, normAgent, sid string) {
	sid = strings.TrimSpace(sid)
	if run == nil || sid == "" {
		return
	}
	if run.Usage == nil {
		prov := normAgent
		reason := "pty_hook_session"
		run.Usage = &AutomationRunUsage{
			Status:            "unavailable",
			Provider:          &prov,
			ProviderSessionID: &sid,
			CollectedAt:       time.Now().UnixMilli(),
			UnavailableReason: &reason,
		}
		return
	}
	if run.Usage.ProviderSessionID == nil || strings.TrimSpace(*run.Usage.ProviderSessionID) == "" {
		cp := *run.Usage
		cp.ProviderSessionID = &sid
		run.Usage = &cp
	}
}
