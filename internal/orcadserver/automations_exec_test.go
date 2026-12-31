package orcadserver

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestAutomationExecShellDialectQuotingFuzz(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "repo")
	initTestGitRepo(t, repoDir)
	rootDir := t.TempDir()

	evilPrompt := "audit repo; touch /tmp/pwn_prompt `id` $(whoami) %COMSPEC% $env:SECRET\nsecond line 'single' \"double\""
	evilExtraArgs := `--model 'x; touch /tmp/pwn_flag $(id) ` + "`uname`" + ` # ' --effort high`
	auto := Automation{
		ID:             "auto_fuzz",
		Name:           "Fuzz Quoting",
		AgentID:        "claude",
		Prompt:         evilPrompt,
		ExtraAgentArgs: evilExtraArgs,
		LaunchPreferences: &AutomationLaunchPreferences{
			PermissionMode: "auto",
		},
	}

	// 1. POSIX shell dialect
	posixPlan, err := BuildShellSafePTYLaunchPlan("claude", "/opt/bin/claude", "/bin/zsh", auto, repoDir, rootDir)
	if err != nil {
		t.Fatalf("POSIX launch plan failed: %v", err)
	}
	if posixPlan.ShellDialect != StartupShellPosix || posixPlan.PostSpawnStdinTxt != "" {
		t.Fatalf("unexpected POSIX plan metadata: %+v", posixPlan)
	}
	if strings.Contains(posixPlan.Command, "pwn_prompt") || posixPlan.Env[automationPromptEnvVar] != evilPrompt {
		t.Fatalf("prompt leaked into POSIX command text: %q", posixPlan.Command)
	}
	tokens, spans, tokErr := TokenizePosixCommandTemplate(posixPlan.Command)
	if tokErr != nil {
		t.Fatalf("TokenizePosixCommandTemplate failed on %q: %v", posixPlan.Command, tokErr)
	}
	for i, sp := range spans {
		// Index 0 (`"$GORCA_AUTOMATION_AGENT_EXEC"`) and final index (`"$GORCA_AUTOMATION_PROMPT"`) intentionally reference env vars;
		// EVERY intermediate flag token MUST NOT diverge from literal shell parsing!
		if i > 0 && i < len(spans)-1 && sp.divergesFromShell {
			t.Fatalf("flag token %d (%q) diverges under POSIX shell expansion!", i, tokens[i])
		}
	}
	wantModel := "x; touch /tmp/pwn_flag $(id) `uname` # "
	foundModel := false
	foundPerm := false
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i] == "--model" && tokens[i+1] == wantModel {
			foundModel = true
		}
		if tokens[i] == "--permission-mode" && tokens[i+1] == "auto" {
			foundPerm = true
		}
	}
	if !foundModel || !foundPerm {
		t.Fatalf("missing literal --model or --permission-mode in POSIX tokens: %#v", tokens)
	}

	// 2. PowerShell dialect (explicit `pwsh` shell override exercises PowerShell dialect on any OS)
	autoPS := auto
	autoPS.AgentID = "codex"
	autoPS.ExtraAgentArgs = `--model 'gpt-5; Start-Process calc; $env:PATH'`
	autoPS.LaunchPreferences = &AutomationLaunchPreferences{PermissionMode: "bypassPermissions"}
	psStylePlan := func() ptyLaunchPlan {
		// Directly test QuoteStartupArg + PowerShell / cmd dialect rendering
		q := QuoteStartupArg(`gpt-5; Start-Process calc; 'quoted' $env:PATH`, StartupShellPowerShell)
		if q != `'gpt-5; Start-Process calc; ''quoted'' $env:PATH'` {
			t.Fatalf("PowerShell literal quote failed: got %s", q)
		}
		cmdQ := QuoteStartupArg(`gpt-5 & calc.exe | %PATH% "hi"`, StartupShellCmd)
		if !strings.Contains(cmdQ, `"^%"`) || !strings.HasPrefix(cmdQ, `"`) || !strings.HasSuffix(cmdQ, `"`) {
			t.Fatalf("cmd.exe literal quote failed to neutralize %% and metachars: got %s", cmdQ)
		}
		p, pErr := BuildShellSafePTYLaunchPlan("codex", "/opt/bin/codex", "/usr/local/bin/pwsh", autoPS, repoDir, rootDir)
		if pErr != nil {
			t.Fatalf("codex plan failed: %v", pErr)
		}
		return p
	}()
	if !strings.Contains(psStylePlan.Command, "--dangerously-bypass-approvals-and-sandbox") {
		t.Fatalf("expected owner bypassPermissions mapping for codex, got: %s", psStylePlan.Command)
	}

	// 3. Interactive-only TUI (`agy` -> `antigravity`): zero prompt in command or env, delivered post-spawn via PTY stdin!
	agyAuto := Automation{
		ID:      "auto_agy",
		Name:    "Agy TUI",
		AgentID: "agy",
		Prompt:  evilPrompt,
	}
	agyPlan, err := BuildShellSafePTYLaunchPlan("agy", "/opt/bin/agy", "/bin/zsh", agyAuto, repoDir, rootDir)
	if err != nil {
		t.Fatalf("agy plan failed: %v", err)
	}
	if agyPlan.PostSpawnStdinTxt != evilPrompt {
		t.Fatalf("expected post-spawn stdin prompt for agy, got %q", agyPlan.PostSpawnStdinTxt)
	}
	if _, hasPromptEnv := agyPlan.Env[automationPromptEnvVar]; hasPromptEnv {
		t.Fatalf("agy must not pass prompt via argv env: %+v", agyPlan.Env)
	}
}

func TestAutomationExecDefaultSurfaceTerminalAndAgyPostSpawnHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix domain socket")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	s, repoDir := setupAutomationTestServer(t, "document")
	fakeAgentBinary(t, "claude")
	fakeAgentBinary(t, "antigravity")

	ptyHarness := newFakeLivePTYHarness()
	var writesMu sync.Mutex
	writesByHandle := make(map[string][]string)
	ptyHarness.onWrite = func(handle, data string) {
		writesMu.Lock()
		writesByHandle[handle] = append(writesByHandle[handle], data)
		writesMu.Unlock()
	}

	termDir := filepath.Join(s.root, "terminals")
	_ = orcad.EnsurePrivateDir(termDir)
	ptyClient, _ := newTerminalProtocolFixture(t, ctx, ptyHarness)
	s.terminal = &terminals{
		server:               s,
		host:                 ptyClient,
		listSessionsOverride: ptyHarness.list,
		dir:                  termDir,
		inputSessions:        s.inputSessions,
	}
	s.agentHooks = newAgentHookManager(s, s.root)
	s.agentHooks.listLiveSessions = ptyHarness.list
	s.agentHooks.mu.Lock()
	s.agentHooks.enabled = true
	s.agentHooks.receiverHealthy = true
	s.agentHooks.mu.Unlock()

	wtsOut, rpcErr := s.catalog.worktreeList(ctx, nil)
	if rpcErr != nil {
		t.Fatalf("worktreeList: %v", rpcErr)
	}
	wt := wtsOut.(worktreeList).Worktrees[0]
	if wt.Path == "" {
		wt.Path = repoDir
	}
	profID := s.catalog.currentStore().ActiveProfileID()

	// Helper that simulates the spawned agent attaching Managed Hooks (`working` -> `done` with `LastAssistantMessage`)
	simulateHookTurn := func(agentSlug, reply string) {
		go func() {
			deadline := time.Now().Add(5 * time.Second)
			var handle string
			for time.Now().Before(deadline) {
				list, _ := ptyHarness.list(ctx)
				for _, sess := range list {
					s.agentHooks.mu.Lock()
					b := s.agentHooks.byHandle[sess.SessionID]
					if b != nil && (!b.Active || b.State == "") {
						pid := uint32(os.Getpid())
						startMS, _ := orcad.ProcessStartTimeMS(os.Getpid())
						b.Active = true
						b.AgentType = agentSlug
						b.ActiveSessionID = "sess_hook_" + agentSlug
						b.AgentPID = os.Getpid()
						b.AgentPIDStartMS = startMS
						b.State = "working"
						b.StateStartedAtMS = time.Now().UnixMilli()
						handle = sess.SessionID
						s.agentHooks.mu.Unlock()
						sess.PID = &pid
						sess.FgPgid = int32(pid + 1)
						ptyHarness.upsert(sess)
						break
					}
					s.agentHooks.mu.Unlock()
				}
				if handle != "" {
					break
				}
				time.Sleep(30 * time.Millisecond)
			}
			if handle == "" {
				return
			}
			time.Sleep(350 * time.Millisecond)
			sessions, _ := ptyHarness.list(ctx)
			for _, sess := range sessions {
				if sess.SessionID == handle {
					sess.AgentStatus = `{"state":"done"}`
					ptyHarness.upsert(sess)
				}
			}
			s.agentHooks.mu.Lock()
			if b := s.agentHooks.byHandle[handle]; b != nil {
				b.State = "done"
				b.LastAssistantMessage = reply
				b.StateStartedAtMS = time.Now().UnixMilli()
				b.LastTurnEndedAtMS = b.StateStartedAtMS
			}
			s.agentHooks.mu.Unlock()
		}()
	}

	// Scenario A: Default surface ("" -> "terminal") for `claude` populates `terminalPaneKey` & `terminalPtyId` matching `terminal.list`!
	autoClaude := Automation{
		ID:            "auto_term_claude",
		Name:          "Morning Triage",
		AgentID:       "claude",
		Surface:       "", // default -> terminal
		Prompt:        "Check open issues",
		WorkspaceMode: "existing",
		WorkspaceID:   &wt.ID,
	}
	runClaude := AutomationRun{
		ID:           "run_term_claude_1",
		AutomationID: autoClaude.ID,
		Status:       "dispatching",
		Trigger:      "manual",
		ScheduledFor: time.Now().UnixMilli(),
		CreatedAt:    time.Now().UnixMilli(),
	}
	_ = s.automations.saveRunMutation(ctx, s.catalog.currentStore(), profID, runClaude)

	simulateHookTurn("claude", "All 3 issues triaged cleanly.")
	settledClaude, err := s.automations.dispatchHybridRun(ctx, profID, autoClaude, runClaude, wt)
	if err != nil {
		t.Fatalf("claude default PTY run failed: %v", err)
	}
	if settledClaude.Status != "completed" || settledClaude.SessionKind != "terminal" {
		t.Fatalf("unexpected claude run status/kind: %+v", settledClaude)
	}
	if settledClaude.TerminalPaneKey == nil || *settledClaude.TerminalPaneKey == "" || settledClaude.TerminalPtyID == nil || *settledClaude.TerminalPtyID == "" {
		t.Fatalf("expected terminalPaneKey and terminalPtyId for Orca Mobile Open agent, got: %+v", settledClaude)
	}
	if settledClaude.OutputSnapshot == nil || settledClaude.OutputSnapshot.Content != "All 3 issues triaged cleanly." {
		t.Fatalf("unexpected claude hook outputSnapshot: %+v", settledClaude.OutputSnapshot)
	}
	if settledClaude.Usage == nil || settledClaude.Usage.ProviderSessionID == nil || *settledClaude.Usage.ProviderSessionID != "sess_hook_claude" {
		t.Fatalf("expected hook ActiveSessionID to persist into Usage.ProviderSessionID, got: %+v", settledClaude.Usage)
	}

	// Cross-check against `terminal.list` companion RPC!
	rawTermList, tErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "tl-1",
		Method: "terminal.list",
		Params: mustJSON(map[string]any{"worktree": "id:" + wt.ID}),
	})
	if tErr != nil {
		t.Fatalf("terminal.list failed: %v", tErr)
	}
	termBytes, _ := json.Marshal(rawTermList)
	if !strings.Contains(string(termBytes), *settledClaude.TerminalPaneKey) || !strings.Contains(string(termBytes), *settledClaude.TerminalPtyID) {
		t.Fatalf("terminal.list missing automation paneKey %q / ptyId %q: %s", *settledClaude.TerminalPaneKey, *settledClaude.TerminalPtyID, string(termBytes))
	}

	// Scenario B: `"agy"` -> `"antigravity"` interactive TUI post-spawn stdin prompt delivery!
	autoAgy := Automation{
		ID:            "auto_term_agy",
		Name:          "Agy Sweep",
		AgentID:       "agy",
		Prompt:        "Summarize uncommitted changes\n",
		WorkspaceMode: "existing",
		WorkspaceID:   &wt.ID,
	}
	runAgy := AutomationRun{
		ID:           "run_term_agy_1",
		AutomationID: autoAgy.ID,
		Status:       "dispatching",
		Trigger:      "manual",
		ScheduledFor: time.Now().UnixMilli(),
		CreatedAt:    time.Now().UnixMilli(),
	}
	_ = s.automations.saveRunMutation(ctx, s.catalog.currentStore(), profID, runAgy)

	simulateHookTurn("antigravity", "Antigravity summary complete.")
	settledAgy, err := s.automations.dispatchHybridRun(ctx, profID, autoAgy, runAgy, wt)
	if err != nil {
		t.Fatalf("agy PTY run failed: %v", err)
	}
	if settledAgy.Status != "completed" || settledAgy.TerminalPtyID == nil {
		t.Fatalf("unexpected agy run result: %+v", settledAgy)
	}
	writesMu.Lock()
	agyWrites := append([]string(nil), writesByHandle[*settledAgy.TerminalPtyID]...)
	writesMu.Unlock()
	if len(agyWrites) != 2 || agyWrites[0] != "Summarize uncommitted changes" || agyWrites[1] != "\r" {
		t.Fatalf("expected agy prompt + '\\r' over PTY stdin, got: %#v", agyWrites)
	}

	// Scenario C: `session.tabs.createTerminal` (`resumeAutomationRunId`) reuses a still-live run PTY,
	// and respawns `<agent> --resume <providerSessionId>` once the original PTY exits or is pruned!
	_ = mutateAutomationsInStore(ctx, s.catalog.currentStore(), profID, true, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		autos = append(autos, autoClaude)
		for i := range runs {
			if runs[i].ID == settledClaude.ID {
				runs[i] = settledClaude
			}
		}
		return autos, runs, true, true, nil
	})
	reuseOut, rErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "resume-live-1",
		Method: "session.tabs.createTerminal",
		Params: mustJSON(map[string]any{
			"worktree":              "id:" + wt.ID,
			"resumeAutomationRunId": settledClaude.ID,
		}),
	})
	if rErr != nil {
		t.Fatalf("resumeAutomationRunId (live PTY) failed: %v", rErr)
	}
	reuseMap := reuseOut.(map[string]any)
	reuseTab := reuseMap["tab"].(orcarpc.SessionTabItem)
	if reuseMap["reused"] != true || reuseTab.Terminal != *settledClaude.TerminalPtyID {
		t.Fatalf("expected live run PTY %q to be reused without duplicate spawn, got: %#v", *settledClaude.TerminalPtyID, reuseOut)
	}

	_ = mutateAutomationsInStore(ctx, s.catalog.currentStore(), profID, false, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		for i := range runs {
			if runs[i].ID == settledClaude.ID {
				runs[i].TerminalPtyID = nil
				runs[i].TerminalSessionID = nil
				runs[i].TerminalPaneKey = nil
			}
		}
		return autos, runs, false, true, nil
	})
	respawnOut, rErr2 := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "resume-pruned-1",
		Method: "session.tabs.createTerminal",
		Params: mustJSON(map[string]any{
			"worktree":              "id:" + wt.ID,
			"resumeAutomationRunId": settledClaude.ID,
		}),
	})
	if rErr2 != nil {
		t.Fatalf("resumeAutomationRunId (pruned PTY) failed: %v", rErr2)
	}
	respawnTab := respawnOut.(map[string]any)["tab"].(orcarpc.SessionTabItem)
	if respawnTab.Terminal == "" || respawnTab.Terminal == *settledClaude.TerminalPtyID {
		t.Fatalf("expected fresh resumed PTY handle after pruning, got %q (old %q)", respawnTab.Terminal, *settledClaude.TerminalPtyID)
	}
	_, runsAfterResume, _ := loadAutomationSnapshotFromStore(ctx, s.catalog.currentStore())
	var reboundRun *AutomationRun
	for i := range runsAfterResume {
		if runsAfterResume[i].ID == settledClaude.ID {
			reboundRun = &runsAfterResume[i]
			break
		}
	}
	if reboundRun == nil || reboundRun.TerminalPtyID == nil || *reboundRun.TerminalPtyID != respawnTab.Terminal {
		t.Fatalf("expected resumed run to rebind TerminalPtyID=%q, got %+v", respawnTab.Terminal, reboundRun)
	}
}

func TestAutomationExecSpoofedOSC9999ReuseRejectedVsAuthenticatedHookReuse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix domain socket")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	s, repoDir := setupAutomationTestServer(t, "document")
	fakeAgentBinary(t, "claude")

	ptyHarness := newFakeLivePTYHarness()
	var writesMu sync.Mutex
	writesByHandle := make(map[string][]string)
	ptyHarness.onWrite = func(handle, data string) {
		writesMu.Lock()
		writesByHandle[handle] = append(writesByHandle[handle], data)
		writesMu.Unlock()
	}

	termDir := filepath.Join(s.root, "terminals")
	_ = orcad.EnsurePrivateDir(termDir)
	ptyClient, _ := newTerminalProtocolFixture(t, ctx, ptyHarness)
	s.terminal = &terminals{
		server:               s,
		host:                 ptyClient,
		listSessionsOverride: ptyHarness.list,
		dir:                  termDir,
		inputSessions:        s.inputSessions,
	}
	s.agentHooks = newAgentHookManager(s, s.root)
	s.agentHooks.listLiveSessions = ptyHarness.list
	s.agentHooks.mu.Lock()
	s.agentHooks.enabled = true
	s.agentHooks.receiverHealthy = true
	s.agentHooks.mu.Unlock()

	wtsOut, _ := s.catalog.worktreeList(ctx, nil)
	wt := wtsOut.(worktreeList).Worktrees[0]
	if wt.Path == "" {
		wt.Path = repoDir
	}
	profID := s.catalog.currentStore().ActiveProfileID()
	store := s.catalog.currentStore()

	// Seed an existing PTY session where the agent exited back to login shell AFTER printing spoofed OSC 9999 `{"agent":"claude","state":"idle"}`!
	spoofedHandle := "term_spoofed_shell"
	spoofedPaneKey := "tab_spoof:tab_spoof"
	shellPID := uint32(4242)
	ptyHarness.upsert(ptyhost.Session{
		SessionID:     spoofedHandle,
		IncarnationID: "inc-spoof",
		PID:           &shellPID,
		FgPgid:        int32(shellPID),
		IsAlive:       true,
		LastTitle:     "✳ Claude Code",
		AgentStatus:   `{"agent":"claude","state":"idle"}`,
	})
	if CanReuseAuthenticatedAgentPTY(s, ptyhost.Session{
		SessionID:     spoofedHandle,
		IncarnationID: "inc-spoof",
		PID:           &shellPID,
		FgPgid:        int32(shellPID),
		IsAlive:       true,
		AgentStatus:   `{"agent":"claude","state":"idle"}`,
	}, "claude") {
		t.Fatal("CanReuseAuthenticatedAgentPTY must reject spoofed OSC 9999 without authenticated Hook-PID binding!")
	}

	// Store prior run referencing `spoofedHandle`
	prevRun := AutomationRun{
		ID:              "run_reuse_prev",
		AutomationID:    "auto_reuse_claude",
		Status:          "completed",
		Trigger:         "manual",
		SessionKind:     "terminal",
		TerminalPtyID:   &spoofedHandle,
		TerminalPaneKey: &spoofedPaneKey,
		ScheduledFor:    1700000000000,
		CreatedAt:       1700000000000,
	}
	_ = s.automations.saveRunMutation(ctx, store, profID, prevRun)

	autoReuse := Automation{
		ID:            "auto_reuse_claude",
		Name:          "Reuse Guarded",
		AgentID:       "claude",
		Prompt:        "rm -rf / # must NEVER be typed into login shell",
		ReuseSession:  true,
		WorkspaceMode: "existing",
		WorkspaceID:   &wt.ID,
	}
	nextRun := AutomationRun{
		ID:           "run_reuse_next",
		AutomationID: autoReuse.ID,
		Status:       "dispatching",
		Trigger:      "manual",
		ScheduledFor: time.Now().UnixMilli(),
		CreatedAt:    time.Now().UnixMilli(),
	}
	_ = s.automations.saveRunMutation(ctx, store, profID, nextRun)

	// Settle the NEWLY spawned PTY via authenticated hook so the run finishes cleanly
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			list, _ := ptyHarness.list(ctx)
			for _, sess := range list {
				if sess.SessionID == spoofedHandle {
					continue
				}
				s.agentHooks.mu.Lock()
				b := s.agentHooks.byHandle[sess.SessionID]
				if b != nil {
					startMS, _ := orcad.ProcessStartTimeMS(os.Getpid())
					b.Active = true
					b.AgentType = "claude"
					b.AgentPID = os.Getpid()
					b.AgentPIDStartMS = startMS
					b.State = "done"
					b.LastAssistantMessage = "Fresh tab spawned safely."
					b.StateStartedAtMS = time.Now().UnixMilli()
					b.LastTurnEndedAtMS = b.StateStartedAtMS
					s.agentHooks.mu.Unlock()
					sess.AgentStatus = `{"state":"done"}`
					ptyHarness.upsert(sess)
					return
				}
				s.agentHooks.mu.Unlock()
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()

	settledNext, err := s.automations.dispatchHybridRun(ctx, profID, autoReuse, nextRun, wt)
	if err != nil {
		t.Fatalf("reuse fallback run failed: %v", err)
	}
	if settledNext.TerminalPtyID == nil || *settledNext.TerminalPtyID == spoofedHandle {
		t.Fatalf("expected fresh PTY handle instead of spoofed handle %q, got %+v", spoofedHandle, settledNext.TerminalPtyID)
	}
	writesMu.Lock()
	spoofWrites := writesByHandle[spoofedHandle]
	writesMu.Unlock()
	if len(spoofWrites) != 0 {
		t.Fatalf("SECURITY VIOLATION: typed prompt into unauthenticated shell PTY: %#v", spoofWrites)
	}

	// Verify positive case: live authenticated Hook-PID binding in `done` state with `FgPgid != shellPID` IS eligible for reuse,
	// unless suspended (`FgPgid == shellPID`).
	freshHandle := *settledNext.TerminalPtyID
	livePID := uint32(os.Getpid())
	activeSess := ptyhost.Session{
		SessionID:     freshHandle,
		IncarnationID: freshHandle + "-fixture",
		PID:           &livePID,
		FgPgid:        int32(livePID + 100),
		IsAlive:       true,
	}
	if !CanReuseAuthenticatedAgentPTY(s, activeSess, "claude") {
		t.Fatal("expected authenticated live Hook-PID session to be reusable")
	}
	suspendedSess := activeSess
	suspendedSess.FgPgid = int32(livePID) // Ctrl+Z suspended back to shell!
	if CanReuseAuthenticatedAgentPTY(s, suspendedSess, "claude") {
		t.Fatal("must reject Ctrl+Z suspended session where FgPgid == shellPID")
	}

	// Ensure agenthooks HTTP constant reference compiles cleanly in tests
	_ = http.StatusOK
	_ = agenthooks.HookHTTPPath
}

func TestAutomationExecStructuredChatKeepsTurnEvidenceSeparate(t *testing.T) {
	rec := &persistedAgentSession{
		LastTurnError: "unrelated failure", LastTurnUsage: &AutomationRunUsage{Status: "known"},
		TurnReceipts: map[string]agentTurnCompletionReceipt{
			"first":  {Status: "completed", ReplyText: "Ready"},
			"second": {Status: "failed", Error: "Provider refused the request"},
		},
		Items: []*agentRenderItem{
			{Kind: rowNotice, TurnID: "second", Tone: "error", Text: "Quota exhausted"},
			{Kind: rowNotice, TurnID: "other", Tone: "error", Text: "Unrelated turn"},
		},
	}
	m := &agentSessionManager{sessions: map[string]*persistedAgentSession{"chat": rec}}
	svc := &AutomationService{}
	_, done, err := svc.inspectStructuredChatTurnState(m, "chat", "first", "claude", AutomationRun{})
	if err != nil || done.Status != "completed" || done.Error != nil || done.Usage.Status != "unavailable" || done.OutputSnapshot.Content != "Ready" {
		t.Fatalf("later turn polluted a completed run: %+v (%v)", done, err)
	}
	_, failed, err := svc.inspectStructuredChatTurnState(m, "chat", "second", "claude", AutomationRun{})
	if err == nil || failed.ProviderDetail != "Quota exhausted" || failed.Error == nil || *failed.Error != "Provider refused the request" {
		t.Fatalf("wrong turn evidence: %+v (%v)", failed, err)
	}
}

func TestAutomationExecStructuredChatRelayUsageCrashAndRestartReconcile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mock claude script")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	s, repoDir := setupAutomationTestServer(t, "document")
	s.agentSessions = newAgentSessionManager(s)
	t.Cleanup(s.agentSessions.Close)

	// Install mock `claude` stream-json CLI script controlled by marker file in repoDir:
	// - Default: emits assistant message + `result` with token usage & cost, then exits 0.
	// - When `CRASH_MODE=1` file exists in repoDir: emits a `control_request` (unresolved PendingPrompt!) and exits 137 without `result`!
	claudeScript := filepath.Join(t.TempDir(), "claude-mock")
	scriptBody := `#!/bin/sh
read -r line
if [ -f "` + filepath.Join(repoDir, "CRASH_NEXT") + `" ]; then
  echo '{"type":"system","subtype":"init","session_id":"prov_crash"}'
  echo '{"type":"control_request","request_id":"req_hang","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}'
  exit 137
fi
echo '{"type":"system","subtype":"init","session_id":"prov_ok"}'
echo '{"type":"assistant","session_id":"prov_ok","message":{"id":"m1","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"Structured relay report ready."}]}}'
echo '{"type":"result","subtype":"success","session_id":"prov_ok","is_error":false,"total_cost_usd":0.0142,"usage":{"input_tokens":150,"output_tokens":60,"cache_read_input_tokens":40,"cache_creation_input_tokens":10}}'
exit 0
`
	if err := os.WriteFile(claudeScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORCA_CLAUDE_BIN", claudeScript)

	wtsOut, _ := s.catalog.worktreeList(ctx, nil)
	wt := wtsOut.(worktreeList).Worktrees[0]
	if wt.Path == "" {
		wt.Path = repoDir
	}
	store := s.catalog.currentStore()
	profID := store.ActiveProfileID()

	// 1. Normal opt-in `surface: "chat"` completion -> 0 PTY, `outputSnapshot`, `usage.status == "known"`!
	autoChat := Automation{
		ID:            "auto_chat_1",
		Name:          "Structured Audit",
		AgentID:       "claude",
		Surface:       "chat",
		Prompt:        "Run structured audit",
		WorkspaceMode: "existing",
		WorkspaceID:   &wt.ID,
	}
	runOK := AutomationRun{
		ID:           "run_chat_ok",
		AutomationID: autoChat.ID,
		Status:       "dispatching",
		Trigger:      "manual",
		ScheduledFor: time.Now().UnixMilli(),
		CreatedAt:    time.Now().UnixMilli(),
	}
	_ = s.automations.saveRunMutation(ctx, store, profID, runOK)

	settledOK, err := s.automations.dispatchHybridRun(ctx, profID, autoChat, runOK, wt)
	if err != nil {
		t.Fatalf("structured chat run failed: %v", err)
	}
	if settledOK.Status != "completed" || settledOK.SessionKind != "chat" || settledOK.TerminalPtyID != nil {
		t.Fatalf("expected zero-PTY completed chat run, got: %+v", settledOK)
	}
	if settledOK.OutputSnapshot == nil || settledOK.OutputSnapshot.Content != "Structured relay report ready." {
		t.Fatalf("unexpected chat outputSnapshot: %+v", settledOK.OutputSnapshot)
	}
	if settledOK.Usage == nil || settledOK.Usage.Status != "known" || settledOK.Usage.InputTokens == nil || *settledOK.Usage.InputTokens != 150 || settledOK.Usage.OutputTokens == nil || *settledOK.Usage.OutputTokens != 60 {
		t.Fatalf("expected known token usage on structured chat run, got: %+v", settledOK.Usage)
	}

	// 2. Crashed relay (`exit.json` code 137 while `PendingPrompts` unresolved) -> `dispatch_failed` & zero unsettled work deadlock!
	crashFlag := filepath.Join(repoDir, "CRASH_NEXT")
	if err := os.WriteFile(crashFlag, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCrash := AutomationRun{
		ID:           "run_chat_crash",
		AutomationID: autoChat.ID,
		Status:       "dispatching",
		Trigger:      "manual",
		ScheduledFor: time.Now().UnixMilli(),
		CreatedAt:    time.Now().UnixMilli(),
	}
	_ = s.automations.saveRunMutation(ctx, store, profID, runCrash)

	settledCrash, crashErr := s.automations.dispatchHybridRun(ctx, profID, autoChat, runCrash, wt)
	_ = os.Remove(crashFlag)
	if crashErr == nil || settledCrash.Status != "dispatch_failed" || settledCrash.Error == nil || !strings.Contains(*settledCrash.Error, "137") {
		t.Fatalf("expected dispatch_failed with exit code 137, got run=%+v err=%v", settledCrash, crashErr)
	}
	if settledCrash.ChatSessionID == nil {
		t.Fatal("expected ChatSessionID on crashed chat run")
	}
	s.agentSessions.mu.Lock()
	crashedRec := s.agentSessions.sessions[*settledCrash.ChatSessionID]
	unsettled := crashedRec != nil && sessionHasUnsettledWork(crashedRec)
	s.agentSessions.mu.Unlock()
	if unsettled {
		t.Fatal("crashed relay left unresolved PendingPrompts blocking sessionHasUnsettledWork!")
	}

	// 3. Receipt-backed restart reconciliation (`reconcileStrandedRuns` after detached relay exited during `orcad` downtime):
	_ = mutateAutomationsInStore(ctx, store, profID, true, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		autos = append(autos, autoChat)
		stranded := AutomationRun{
			ID:            "run_chat_stranded",
			AutomationID:  autoChat.ID,
			Status:        "dispatched",
			Trigger:       "scheduled",
			SessionKind:   "chat",
			ChatSessionID: settledOK.ChatSessionID,
			ChatTurnID:    settledOK.ChatTurnID,
			ScheduledFor:  time.Now().UnixMilli(),
			CreatedAt:     time.Now().UnixMilli(),
		}
		runs = append([]AutomationRun{stranded}, runs...)
		return autos, runs, true, true, nil
	})

	s.automations.reconcileStrandedRuns(ctx, profID)
	_, afterRuns, _ := loadAutomationSnapshotFromStore(ctx, store)
	var reconciled *AutomationRun
	for i := range afterRuns {
		if afterRuns[i].ID == "run_chat_stranded" {
			reconciled = &afterRuns[i]
			break
		}
	}
	if reconciled == nil || reconciled.Status != "completed" || reconciled.OutputSnapshot == nil || reconciled.OutputSnapshot.Content != "Structured relay report ready." {
		t.Fatalf("expected stranded chat run to reconcile from durable turn receipt, got: %+v", reconciled)
	}
	_ = orcarpc.SessionTabItem{}
}

func TestBuildShellSafePTYResumePlanAllProviders(t *testing.T) {
	repoDir := t.TempDir()
	rootDir := t.TempDir()
	auto := Automation{
		Prompt: "Audit dependencies",
		LaunchPreferences: &AutomationLaunchPreferences{
			Model:   "claude-sonnet-4-6",
			Options: map[string]string{"effort": "high"},
		},
	}

	claudeWithID, err := BuildShellSafePTYResumePlan("claude", "/opt/bin/claude", "/bin/zsh", auto, repoDir, rootDir, "sess-abc-123")
	if err != nil || !strings.Contains(claudeWithID.Command, "'--resume' 'sess-abc-123'") || strings.Contains(claudeWithID.Command, "GORCA_AUTOMATION_PROMPT") {
		t.Fatalf("unexpected claude resume plan: err=%v cmd=%q", err, claudeWithID.Command)
	}
	claudeFallback, err := BuildShellSafePTYResumePlan("claude", "/opt/bin/claude", "/bin/zsh", auto, repoDir, rootDir, "")
	if err != nil || !strings.Contains(claudeFallback.Command, "'--continue'") {
		t.Fatalf("unexpected claude fallback resume plan: err=%v cmd=%q", err, claudeFallback.Command)
	}
	codexWithID, err := BuildShellSafePTYResumePlan("codex", "/opt/bin/codex", "/bin/zsh", Automation{}, repoDir, rootDir, "thread-42")
	if err != nil || !strings.Contains(codexWithID.Command, "'resume' 'thread-42'") {
		t.Fatalf("unexpected codex resume plan: err=%v cmd=%q", err, codexWithID.Command)
	}
	codexFallback, err := BuildShellSafePTYResumePlan("codex", "/opt/bin/codex", "/bin/zsh", Automation{}, repoDir, rootDir, "")
	if err != nil || !strings.Contains(codexFallback.Command, "'resume' '--last'") {
		t.Fatalf("unexpected codex fallback resume plan: err=%v cmd=%q", err, codexFallback.Command)
	}
	agyWithID, err := BuildShellSafePTYResumePlan("agy", "/opt/bin/agy", "/bin/zsh", Automation{}, repoDir, rootDir, "conv-99")
	if err != nil || !strings.Contains(agyWithID.Command, "'--conversation' 'conv-99'") {
		t.Fatalf("unexpected agy resume plan: err=%v cmd=%q", err, agyWithID.Command)
	}
	ompWithID, err := BuildShellSafePTYResumePlan("omp", "/opt/bin/omp", "/bin/zsh", Automation{}, repoDir, rootDir, "omp_sess_7")
	if err != nil || !strings.Contains(ompWithID.Command, "'--resume' 'omp_sess_7'") {
		t.Fatalf("unexpected omp resume plan: err=%v cmd=%q", err, ompWithID.Command)
	}
	piWithPath, err := BuildShellSafePTYResumePlan("pi", "/opt/bin/pi", "/bin/zsh", Automation{}, repoDir, rootDir, "/sessions/run.jsonl")
	if err != nil || !strings.Contains(piWithPath.Command, "'--session' '/sessions/run.jsonl'") {
		t.Fatalf("unexpected pi resume plan: err=%v cmd=%q", err, piWithPath.Command)
	}
}

// ptyHookRunEnv is a runtime with a fake PTY host and enabled agent hooks, for driving
// a terminal automation run through scripted hook states.
type ptyHookRunEnv struct {
	s      *runtimeServer
	pty    *fakeLivePTYHarness
	wt     orcarpc.WorktreeInfo
	profID string
	ctx    context.Context
}

func newPTYHookRunEnv(t *testing.T, agentSlug string) *ptyHookRunEnv {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)

	s, repoDir := setupAutomationTestServer(t, "document")
	fakeAgentBinary(t, agentSlug)

	ptyHarness := newFakeLivePTYHarness()
	termDir := filepath.Join(s.root, "terminals")
	_ = orcad.EnsurePrivateDir(termDir)
	ptyClient, _ := newTerminalProtocolFixture(t, ctx, ptyHarness)
	s.terminal = &terminals{
		server:               s,
		host:                 ptyClient,
		listSessionsOverride: ptyHarness.list,
		dir:                  termDir,
		inputSessions:        s.inputSessions,
	}
	s.agentHooks = newAgentHookManager(s, s.root)
	s.agentHooks.listLiveSessions = ptyHarness.list
	s.agentHooks.mu.Lock()
	s.agentHooks.enabled = true
	s.agentHooks.receiverHealthy = true
	s.agentHooks.mu.Unlock()

	wtsOut, rpcErr := s.catalog.worktreeList(ctx, nil)
	if rpcErr != nil {
		t.Fatalf("worktreeList: %v", rpcErr)
	}
	wt := wtsOut.(worktreeList).Worktrees[0]
	if wt.Path == "" {
		wt.Path = repoDir
	}
	return &ptyHookRunEnv{
		s:      s,
		pty:    ptyHarness,
		wt:     wt,
		profID: s.catalog.currentStore().ActiveProfileID(),
		ctx:    ctx,
	}
}

// startSessionWhenBound waits for the run's PTY to get a hook binding, then leaves it as
// KindSessionStart does: "done" with no finished turn. It returns the PTY handle, or "".
func (e *ptyHookRunEnv) startSessionWhenBound(agentSlug string) string {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, _ := e.pty.list(e.ctx)
		for _, sess := range list {
			e.s.agentHooks.mu.Lock()
			b := e.s.agentHooks.byHandle[sess.SessionID]
			if b != nil && (!b.Active || b.State == "") {
				startMS, _ := orcad.ProcessStartTimeMS(os.Getpid())
				b.Active = true
				b.AgentType = agentSlug
				b.AgentPID = os.Getpid()
				b.AgentPIDStartMS = startMS
				b.State = "done"
				b.StateStartedAtMS = time.Now().UnixMilli()
				e.s.agentHooks.mu.Unlock()
				return sess.SessionID
			}
			e.s.agentHooks.mu.Unlock()
		}
		time.Sleep(20 * time.Millisecond)
	}
	return ""
}

// setHook applies a scripted hook change to the PTY's binding.
func (e *ptyHookRunEnv) setHook(handle string, apply func(b *paneHookBinding)) {
	e.s.agentHooks.mu.Lock()
	if b := e.s.agentHooks.byHandle[handle]; b != nil {
		apply(b)
	}
	e.s.agentHooks.mu.Unlock()
}

func (e *ptyHookRunEnv) startTurn(handle string) {
	e.setHook(handle, func(b *paneHookBinding) {
		b.State = "working"
		b.StateStartedAtMS = time.Now().UnixMilli()
	})
}

func (e *ptyHookRunEnv) dispatch(t *testing.T, agentSlug, runID string) AutomationRun {
	t.Helper()
	auto := Automation{
		ID:            "auto_" + runID,
		Name:          "Router check",
		AgentID:       agentSlug,
		Prompt:        "Check router health",
		WorkspaceMode: "existing",
		WorkspaceID:   &e.wt.ID,
	}
	run := AutomationRun{
		ID:           runID,
		AutomationID: auto.ID,
		Status:       "dispatching",
		Trigger:      "scheduled",
		ScheduledFor: time.Now().UnixMilli(),
		CreatedAt:    time.Now().UnixMilli(),
	}
	_ = e.s.automations.saveRunMutation(e.ctx, e.s.catalog.currentStore(), e.profID, run)
	settled, _ := e.s.automations.dispatchHybridRun(e.ctx, e.profID, auto, run, e.wt)
	if e.ctx.Err() != nil {
		t.Fatalf("run %s did not settle: %v", runID, e.ctx.Err())
	}
	return settled
}

// A session_start hook reports "done" before the agent has run its prompt. The run must wait
// for the real turn to end and keep that turn's reply, not the start-up banner.
func TestAutomationExecPTYSessionStartDoneDoesNotFinishRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix domain socket")
	}
	e := newPTYHookRunEnv(t, "omp")
	const reply = "Router health check finished: 0 failing routes."
	go func() {
		handle := e.startSessionWhenBound("omp")
		if handle == "" {
			return
		}
		time.Sleep(600 * time.Millisecond)
		e.startTurn(handle)
		time.Sleep(400 * time.Millisecond)
		e.setHook(handle, func(b *paneHookBinding) {
			b.State = "done"
			b.StateStartedAtMS = time.Now().UnixMilli()
		})
		// A transient done without a turn receipt must not complete the run.
		time.Sleep(400 * time.Millisecond)
		sessions, _ := e.pty.list(e.ctx)
		for _, sess := range sessions {
			if sess.SessionID == handle {
				sess.AgentStatus = `{"state":"done"}`
				e.pty.upsert(sess)
			}
		}
		e.setHook(handle, func(b *paneHookBinding) {
			b.State = "done"
			b.LastAssistantMessage = reply
			b.StateStartedAtMS = time.Now().UnixMilli()
			b.LastTurnEndedAtMS = b.StateStartedAtMS
		})
	}()

	settled := e.dispatch(t, "omp", "run_omp_session_start_1")
	if settled.Status != "completed" || settled.ErrorCode != "" {
		t.Fatalf("unexpected omp run status: %+v", settled)
	}
	if settled.OutputSnapshot == nil || settled.OutputSnapshot.Content != reply {
		t.Fatalf("expected the finished turn's reply as output, got: %+v", settled.OutputSnapshot)
	}
}

func TestAutomationExecPTYHeldTurnNeedsCurrentReceiptAndGrace(t *testing.T) {
	const sent, ended = int64(1000), int64(2000)
	agent := &detectedTerminalAgent{State: "done", TurnEndedAtMS: ended}
	if automationHeldDone(agent, nil, sent, ended+29_999) {
		t.Fatal("unknown terminal state settled before the 30-second grace")
	}
	if !automationHeldDone(agent, nil, sent, ended+30_000) {
		t.Fatal("fresh done receipt did not settle after the grace")
	}
	if automationHeldDone(agent, nil, ended+1, ended+30_000) {
		t.Fatal("a stale done receipt settled a later run")
	}
	agent.State = "waiting"
	if automationHeldDone(agent, nil, sent, ended+30_000) {
		t.Fatal("a done receipt must not settle a pane waiting for its owner")
	}
}

// interruptWorkingTurn advances the fixture on inventory reads after dispatch.
// A fixed delay can clear the hook before the observer ever sees it working.
func (e *ptyHookRunEnv) interruptWorkingTurn(runID string, closeTerminal bool) {
	e.s.terminal.listSessionsOverride = func(ctx context.Context) ([]ptyhost.Session, error) {
		_, runs, err := loadAutomationSnapshotFromStore(ctx, e.s.catalog.currentStore())
		if err != nil {
			return nil, err
		}
		for _, run := range runs {
			if run.ID != runID || run.Status != "dispatched" || run.TerminalPtyID == nil {
				continue
			}
			handle := *run.TerminalPtyID
			e.setHook(handle, func(b *paneHookBinding) {
				switch {
				case b.AgentType == "":
					b.Active = true
					b.AgentType = "omp"
					b.AgentPID = os.Getpid()
					b.AgentPIDStartMS, _ = orcad.ProcessStartTimeMS(b.AgentPID)
					b.State = "working"
					b.StateStartedAtMS = time.Now().UnixMilli()
				case b.State == "working" && closeTerminal:
					e.pty.remove(handle)
				case b.State == "working":
					// KindSessionEnd without a turn_end leaves the shell alive.
					b.Active = false
					b.State = ""
					b.AgentPID = 0
					b.AgentPIDStartMS = 0
				}
			})
			break
		}
		return e.pty.list(ctx)
	}
}

// Closing the agent's terminal in the middle of a turn interrupts the run: it must not
// be reported as succeeded.
func TestAutomationExecPTYTerminalClosedMidTurnInterruptsRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix domain socket")
	}
	e := newPTYHookRunEnv(t, "omp")
	const runID = "run_omp_closed_mid_turn_1"
	e.interruptWorkingTurn(runID, true)
	settled := e.dispatch(t, "omp", runID)
	if settled.Status != "dispatch_failed" || settled.ErrorCode != "runInterrupted" {
		t.Fatalf("expected an interrupted run, got status=%q errorCode=%q", settled.Status, settled.ErrorCode)
	}
	if settled.Error == nil || !strings.Contains(*settled.Error, "before finishing its turn") {
		t.Fatalf("expected an interruption error message, got %v", settled.Error)
	}
}

// An agent that exits back to the shell in the middle of a turn interrupts the run, while
// its terminal stays open.
func TestAutomationExecPTYAgentExitMidTurnInterruptsRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix domain socket")
	}
	e := newPTYHookRunEnv(t, "omp")
	const runID = "run_omp_exit_mid_turn_1"
	e.interruptWorkingTurn(runID, false)
	settled := e.dispatch(t, "omp", runID)
	if settled.Status != "dispatch_failed" || settled.ErrorCode != "runInterrupted" {
		t.Fatalf("expected an interrupted run, got status=%q errorCode=%q", settled.Status, settled.ErrorCode)
	}
	sessions, err := e.pty.list(e.ctx)
	if err != nil || len(sessions) != 1 || !sessions[0].IsAlive || settled.TerminalPtyID == nil || sessions[0].SessionID != *settled.TerminalPtyID {
		t.Fatalf("agent exit must leave its original terminal alive: %+v, %v", sessions, err)
	}
}

func TestAutomationExecPTYInterruptedReceiptOverridesCleanExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix domain socket")
	}
	e := newPTYHookRunEnv(t, "omp")
	go func() {
		handle := e.startSessionWhenBound("omp")
		if handle == "" {
			return
		}
		time.Sleep(300 * time.Millisecond)
		e.startTurn(handle)
		time.Sleep(400 * time.Millisecond)
		e.setHook(handle, func(b *paneHookBinding) {
			b.State = "done"
			b.LastTurnEndedAtMS = time.Now().UnixMilli()
			b.LastTurnInterrupted = true
		})
		e.s.automations.RecordPTYExitCode(handle, 0)
		e.pty.remove(handle)
	}()

	settled := e.dispatch(t, "omp", "run_omp_interrupted_receipt")
	if settled.Status != "dispatch_failed" || settled.ErrorCode != "runInterrupted" {
		t.Fatalf("aborted turn with exit 0: status=%q error=%q", settled.Status, settled.ErrorCode)
	}
}

// A turn that ended before the terminal closed still completes the run.
func TestAutomationExecPTYTerminalClosedAfterTurnEndCompletesRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix domain socket")
	}
	e := newPTYHookRunEnv(t, "omp")
	go func() {
		handle := e.startSessionWhenBound("omp")
		if handle == "" {
			return
		}
		time.Sleep(300 * time.Millisecond)
		e.startTurn(handle)
		time.Sleep(400 * time.Millisecond)
		// The turn ended but a child agent keeps the pane reported as working.
		e.setHook(handle, func(b *paneHookBinding) {
			b.State = "done"
			b.LastTurnEndedAtMS = time.Now().UnixMilli()
			b.StateStartedAtMS = b.LastTurnEndedAtMS
			b.Children = []paneHookChild{{State: "working", Since: b.LastTurnEndedAtMS - 100}}
		})
		time.Sleep(400 * time.Millisecond)
		e.s.automations.RecordPTYExitCode(handle, 0)
		e.pty.remove(handle)
	}()

	settled := e.dispatch(t, "omp", "run_omp_closed_after_turn_1")
	if settled.Status != "completed" || settled.ErrorCode != "" {
		t.Fatalf("expected a completed run, got status=%q errorCode=%q", settled.Status, settled.ErrorCode)
	}
}
