package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func runGitTestCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %s %v failed: %v\n%s", dir, args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestAutomationWorktreePruneSixGatesPreservesDirtyUnpushedAndRevert(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	s, repoDir := setupAutomationTestServer(t, "document")
	s.agentSessions = newAgentSessionManager(s)
	t.Cleanup(s.agentSessions.Close)

	// Attach a bare remote `origin`, push the initial branch, AND create an unpushed developer branch
	// `feat/unpushed-dev` in the same repository to prove Gate 5's `refs/heads/<wt.Branch>` check
	// never false-positives on unrelated developer branches!
	bareRemote := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bareRemote, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, bareRemote, "init", "--bare")
	origBranch := runGitTestCmd(t, repoDir, "symbolic-ref", "--short", "HEAD")
	runGitTestCmd(t, repoDir, "remote", "add", "origin", bareRemote)
	runGitTestCmd(t, repoDir, "push", "-u", "origin", origBranch)
	runGitTestCmd(t, repoDir, "checkout", "-b", "feat/unpushed-dev")
	if err := os.WriteFile(filepath.Join(repoDir, "dev-only.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, repoDir, "add", "dev-only.txt")
	runGitTestCmd(t, repoDir, "commit", "-m", "unpushed developer work")
	runGitTestCmd(t, repoDir, "checkout", origBranch)

	store := s.catalog.currentStore()
	profID := store.ActiveProfileID()
	repoID := s.catalog.currentWorkspace().Repos[0].ID

	keep5 := 5
	auto := Automation{
		ID:                  "auto_prune_6gate",
		Name:                "Nightly Sweep",
		AgentID:             "claude",
		Prompt:              "Audit codebase",
		WorkspaceMode:       "new_per_run",
		RunContext:          &WorkspaceRunContext{Kind: "repo", RepoID: repoID, Path: repoDir},
		BaseBranch:          &origBranch,
		KeepCleanWorkspaces: &keep5,
	}

	baseTime := int64(1700000000000)
	type provisioned struct {
		runNum int
		wt     orcarpc.WorktreeInfo
		run    AutomationRun
	}
	var all []provisioned
	var storedRuns []AutomationRun

	for i := 1; i <= 9; i++ {
		ts := baseTime + int64(i)*60_000 // 1 min apart; oldest is i=1, newest is i=9
		rn := i
		r := AutomationRun{
			ID:           "run_prune_" + string(rune('0'+i)),
			AutomationID: auto.ID,
			RunNumber:    rn,
			Status:       "completed",
			Trigger:      "scheduled",
			ScheduledFor: ts,
			CreatedAt:    ts,
			DispatchedAt: &ts,
		}
		runAutomation := auto
		if i == 1 {
			runAutomation.Name = "日次監査"
			r.Title = "日次監査 #1"
		}
		prov, failStatus, err := s.automations.ProvisionAutomationWorkspace(ctx, profID, runAutomation, r)
		if err != nil {
			t.Fatalf("ProvisionAutomationWorkspace(%d) failed (%s): %v", i, failStatus, err)
		}
		if i == 1 {
			if wt := prov.Worktree; wt.DisplayName != r.Title || !strings.HasPrefix(wt.Branch, "auto-task-") {
				t.Fatalf("non-Latin run workspace: displayName=%q, branch=%q", wt.DisplayName, wt.Branch)
			}
			reloaded, rpcErr := s.catalog.resolveWorktree(ctx, prov.Worktree.ID)
			if rpcErr != nil || reloaded.DisplayName != r.Title {
				t.Fatalf("reloaded workspace display name = %q, error = %v", reloaded.DisplayName, rpcErr)
			}
		} else if wt := prov.Worktree; wt.DisplayName != wt.Branch {
			t.Fatalf("ASCII run workspace: displayName=%q, branch=%q", wt.DisplayName, wt.Branch)
		}
		wtID := prov.Worktree.ID
		r.WorkspaceID = &wtID
		all = append(all, provisioned{runNum: i, wt: prov.Worktree, run: r})
		storedRuns = append([]AutomationRun{r}, storedRuns...) // newest-first
	}

	_ = mutateAutomationsInStore(ctx, store, profID, true, true, func(_ []Automation, _ []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		return []Automation{auto}, storedRuns, true, true, nil
	})

	// Run 1 (oldest, beyond keep=5): Untracked file -> Gate 3 must preserve!
	wt1 := all[0].wt
	if err := os.WriteFile(filepath.Join(wt1.Path, "untracked-note.txt"), []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Run 2 (beyond keep=5): 1 local commit past `createdBaseOid` -> Gate 5 must preserve!
	wt2 := all[1].wt
	if err := os.WriteFile(filepath.Join(wt2.Path, "fix.txt"), []byte("agent commit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTestCmd(t, wt2.Path, "add", "fix.txt")
	runGitTestCmd(t, wt2.Path, "commit", "-m", "agent fix")

	// Run 3 (beyond keep=5): Mid-`git revert` (`REVERT_HEAD` exists even though `ConflictOperation == "unknown"`) -> Gate 3 must preserve!
	wt3 := all[2].wt
	gitDir3 := resolveGitDirPureGo(wt3.Path)
	if gitDir3 == "" {
		t.Fatal("expected resolveGitDirPureGo for wt3")
	}
	headOID3 := runGitTestCmd(t, wt3.Path, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(gitDir3, "REVERT_HEAD"), []byte(headOID3+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Run 4 (beyond keep=5): Clean! Seed a saved `workspaceSession` entry and an idle `agent-sessions` record
	// to verify Gate 6 cleans up both along with `git worktree remove` and `git branch -d`!
	wt4 := all[3].wt
	_, _ = store.MutateDomains(ctx, []string{"workspaceSession"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := parseRawSessionMap(cur["workspaceSession"])
		sess["unifiedTabs"], _ = json.Marshal(map[string]any{
			wt4.ID: []map[string]any{{"id": "tab_wt4", "worktreeId": wt4.ID, "contentType": "terminal"}},
		})
		b, _ := json.Marshal(sess)
		return map[string]json.RawMessage{"workspaceSession": b}, nil
	})
	s.agentSessions.mu.Lock()
	rec4 := &persistedAgentSession{
		SessionID:  "sess_wt4_clean",
		WorktreeID: wt4.ID,
		Agent:      "claude",
		Status:     "idle",
	}
	s.agentSessions.sessions[rec4.SessionID] = rec4
	_ = s.agentSessions.saveSessionLocked(rec4)
	s.agentSessions.mu.Unlock()

	// Advance retention clock 25 minutes past Run 9 so all runs exceed the 10-minute grace window.
	futureTime := time.UnixMilli(baseTime + 40*60_000)
	s.automations.mu.Lock()
	s.automations.retentionNowFn = func() time.Time { return futureTime }
	s.automations.mu.Unlock()

	s.automations.sweepFinishedTerminalsAndWorktrees(ctx, false, "")

	// Assert Runs 1, 2, 3 (dirty / unpushed / mid-revert) AND Runs 5..9 (newest 5) still exist on disk!
	for _, idx := range []int{0, 1, 2, 4, 5, 6, 7, 8} {
		p := all[idx].wt.Path
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected worktree %d (%s) to be PRESERVED, stat err: %v", idx+1, p, err)
		}
	}

	// Assert Run 4 (clean excess worktree) WAS safely pruned along with its temporary branch, `worktreeMeta`, `workspaceSession`, and `agent-sessions`!
	if _, err := os.Stat(wt4.Path); !os.IsNotExist(err) {
		t.Fatalf("expected clean excess worktree 4 (%s) to be removed, stat err: %v", wt4.Path, err)
	}
	branchesOut := runGitTestCmd(t, repoDir, "branch", "--list", wt4.Branch)
	if strings.TrimSpace(branchesOut) != "" {
		t.Fatalf("expected temporary branch %q to be deleted via git branch -d, got %q", wt4.Branch, branchesOut)
	}
	if _, stillHasMeta := lookupWorktreeMetaByID(s.catalog.currentWorkspace(), wt4.ID); stillHasMeta {
		t.Fatalf("expected worktreeMeta for %s to be purged", wt4.ID)
	}
	rawWS, _ := store.ReadRawDomain(ctx, "workspaceSession")
	if strings.Contains(string(rawWS), wt4.ID) {
		t.Fatalf("expected workspaceSession entries for %s to be purged, got: %s", wt4.ID, string(rawWS))
	}
	s.agentSessions.mu.Lock()
	_, stillHasChat := s.agentSessions.sessions["sess_wt4_clean"]
	s.agentSessions.mu.Unlock()
	if stillHasChat {
		t.Fatal("expected idle agent-session record for pruned worktree 4 to be deleted")
	}
}

func TestAutomationGuardrailsTimeoutAndCancelRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix domain socket")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	s, repoDir := setupAutomationTestServer(t, "document")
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

	wtsOut, _ := s.catalog.worktreeList(ctx, nil)
	wt := wtsOut.(worktreeList).Worktrees[0]
	if wt.Path == "" {
		wt.Path = repoDir
	}
	store := s.catalog.currentStore()
	profID := store.ActiveProfileID()

	// Seed an automation + wire live scheduler hooks
	timeoutMin := 1
	auto := Automation{
		ID:                "auto_cancel_target",
		Name:              "Long Job",
		AgentID:           "claude",
		Prompt:            "Wait forever",
		WorkspaceMode:     "existing",
		WorkspaceID:       &wt.ID,
		RunTimeoutMinutes: &timeoutMin,
		Enabled:           false,
		RRule:             "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
		Timezone:          "UTC",
	}
	_ = mutateAutomationsInStore(ctx, store, profID, true, false, func(_ []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		return []Automation{auto}, runs, true, false, nil
	})

	// Intercept execution to simulate a long-running PTY session blocking on `execCtx.Done()`
	startedCh := make(chan string, 1)
	const liveHandle = "term_cancel_live"
	pid := uint32(os.Getpid())
	startedMS, _ := orcad.ProcessStartTimeMS(os.Getpid())
	_ = orcad.WritePrivateFileAtomic(filepath.Join(termDir, liveHandle+".json"), mustJSON(orcarpc.TerminalInfo{
		Handle:        liveHandle,
		PtyID:         liveHandle,
		IncarnationID: "inc-cancel",
		PID:           &pid,
		StartedAtMS:   startedMS,
		TabID:         "tab_cancel",
		LeafID:        "tab_cancel",
		WorktreeID:    wt.ID,
		Cwd:           wt.Path,
	}))
	ptyHarness.upsert(ptyhost.Session{
		SessionID:     liveHandle,
		IncarnationID: "inc-cancel",
		PID:           &pid,
		IsAlive:       true,
	})

	s.automations.execOverrideFn = func(execCtx context.Context, profileID string, a Automation, r AutomationRun, _ orcarpc.WorktreeInfo) (AutomationRun, error) {
		h := liveHandle
		pk := "tab_cancel:tab_cancel"
		now := time.Now().UnixMilli()
		r.SessionKind = "terminal"
		r.TerminalPtyID = &h
		r.TerminalPaneKey = &pk
		r.Status = "dispatched"
		r.DispatchedAt = &now
		_ = s.automations.saveRunMutation(execCtx, store, profileID, r)
		startedCh <- r.ID
		<-execCtx.Done()
		return r, execCtx.Err()
	}

	s.automations.StartWithClock(ctx, time.Now, time.Hour, 0)
	defer s.automations.Quiesce()

	// Trigger manual `automation.runNow`
	runNowOut, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "rn-1",
		Method: "automation.runNow",
		Params: mustJSON(map[string]any{"id": auto.ID}),
	})
	if rpcErr != nil {
		t.Fatalf("automation.runNow failed: %v", rpcErr)
	}
	_ = runNowOut

	var activeRunID string
	select {
	case activeRunID = <-startedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for run to enter dispatched state")
	}

	// An update waits while the automation run is active, and leaves chats and tools free.
	if _, waitingFor := s.holdAgentWork(); waitingFor == "" {
		t.Fatal("an update would cut off an active automation run")
	}

	// Invoke `automation.cancelRun`
	cancelOut, cErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "cr-1",
		Method: "automation.cancelRun",
		Params: mustJSON(map[string]any{"automationId": auto.ID, "runId": activeRunID}),
	})
	if cErr != nil {
		t.Fatalf("automation.cancelRun failed: %v", cErr)
	}
	b, _ := json.Marshal(cancelOut)
	if !strings.Contains(string(b), `"runCancelled"`) || !strings.Contains(string(b), `"Cancelled"`) {
		t.Fatalf("expected runCancelled response, got: %s", string(b))
	}

	// Verify PTY handle was terminated in ptyHarness and late lane exit did NOT overwrite `runCancelled`!
	time.Sleep(150 * time.Millisecond)
	remList, _ := ptyHarness.list(ctx)
	for _, sess := range remList {
		if sess.SessionID == liveHandle {
			t.Fatal("expected cancelled run's PTY session to be killed")
		}
	}
	_, runsAfter, _ := loadAutomationSnapshotFromStore(ctx, store)
	if len(runsAfter) == 0 || runsAfter[0].ErrorCode != "runCancelled" || runsAfter[0].Status != "dispatch_failed" {
		t.Fatalf("expected persisted runCancelled status preserved against late exit, got: %+v", runsAfter)
	}
}

func TestAutomationRetentionKeepsResumedTerminals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix domain socket")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, _ := setupAutomationTestServer(t, "document")
	fakeAgentBinary(t, "omp")
	host := newFakeLivePTYHarness()
	client, _ := newTerminalProtocolFixture(t, ctx, host)
	termDir := filepath.Join(s.root, "terminals")
	if err := orcad.EnsurePrivateDir(termDir); err != nil {
		t.Fatal(err)
	}
	s.terminal = &terminals{server: s, host: client, dir: termDir, listSessionsOverride: host.list, inputSessions: s.inputSessions}
	s.agentHooks = newAgentHookManager(s, s.root)
	s.agentHooks.listLiveSessions = host.list
	s.agentHooks.enabled = true
	s.agentHooks.receiverHealthy = true

	worktrees, rpcErr := s.catalog.worktreeList(ctx, nil)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	wt := worktrees.(worktreeList).Worktrees[0]
	open := func(runID string) orcarpc.SessionTabItem {
		t.Helper()
		out, rpcErr := s.catalog.mutateCreateTerminalTab(ctx, mustJSON(map[string]any{
			"worktree": "id:" + wt.ID, "resumeAutomationRunId": runID, "activate": false,
		}))
		if rpcErr != nil {
			t.Fatalf("open %q: %v", runID, rpcErr)
		}
		tab := out.(map[string]any)["tab"].(orcarpc.SessionTabItem)
		if tab.Terminal == "" {
			t.Fatalf("open %q did not return a live terminal", runID)
		}
		return tab
	}
	live, untouched, used, adopted, working := open(""), open(""), open(""), open(""), open("")
	pid := os.Getpid()
	started, _ := orcad.ProcessStartTimeMS(pid)
	s.agentHooks.mu.Lock()
	if binding := s.agentHooks.byHandle[working.Terminal]; binding != nil {
		binding.Active = true
		binding.AgentType = "omp"
		binding.AgentPID = pid
		binding.AgentPIDStartMS = started
		binding.State = "working"
	}
	s.agentHooks.mu.Unlock()
	// Adopted PTYs are live but their client-use history is unknown after restart.
	s.inputGate.forget(adopted.Terminal)
	host.onWrite = func(string, string) {}
	if _, rpcErr := s.terminal.dispatch(ctx, nil, localrpc.Request{
		Method: "terminal.send",
		Params: mustJSON(map[string]any{"terminal": used.Terminal, "text": "continue the review", "enter": true}),
	}, s.catalog); rpcErr != nil {
		t.Fatalf("send follow-up: %v", rpcErr)
	}
	now := time.Now()
	old := now.Add(-time.Hour).UnixMilli()
	automation := Automation{ID: "resume-test", Name: "Resume Test", AgentID: "omp", WorkspaceMode: "existing", WorkspaceID: &wt.ID}
	newRun := func(id string, tab orcarpc.SessionTabItem) AutomationRun {
		run := AutomationRun{ID: id, AutomationID: automation.ID, Status: "completed", WorkspaceID: &wt.ID, CreatedAt: old, DispatchedAt: &old}
		if tab.Terminal != "" {
			paneKey := tab.ID + ":" + tab.LeafID
			run.TerminalPtyID, run.TerminalPaneKey = &tab.Terminal, &paneKey
		}
		return run
	}
	store := s.catalog.currentStore()
	err := mutateAutomationsInStore(ctx, store, store.ActiveProfileID(), true, true, func(_ []Automation, _ []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		return []Automation{automation}, []AutomationRun{
			newRun("live", live), newRun("live-alias", live), newRun("pruned", orcarpc.SessionTabItem{}),
			newRun("untouched", untouched), newRun("used", used), newRun("adopted", adopted), newRun("working", working),
		}, true, true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := open("live").Terminal; got != live.Terminal {
		t.Fatalf("resume should reuse the live terminal: got %q, want %q", got, live.Terminal)
	}
	pruned := open("pruned")
	s.automations.retentionNowFn = func() time.Time { return now }
	s.automations.sweepFinishedTerminalsAndWorktrees(ctx, false, "")
	s.automations.DrainFinishedWorkspaceTerminals(ctx, wt.ID)

	sessions, err := host.list(ctx)
	if err != nil {
		t.Fatal(err)
	}
	alive := make(map[string]bool, len(sessions))
	for _, session := range sessions {
		alive[session.SessionID] = session.IsAlive
	}
	if alive[untouched.Terminal] {
		t.Fatal("retention should still close a finished unused automation terminal")
	}
	if !alive[used.Terminal] || !alive[adopted.Terminal] || !alive[working.Terminal] {
		t.Fatalf("retention closed a protected terminal: used=%v adopted=%v working=%v", alive[used.Terminal], alive[adopted.Terminal], alive[working.Terminal])
	}
	for _, resumed := range []struct{ runID, handle string }{{"live-alias", live.Terminal}, {"pruned", pruned.Terminal}} {
		if !alive[resumed.handle] {
			t.Errorf("retention stopped the interactive terminal for %s", resumed.runID)
		} else if got := open(resumed.runID).Terminal; got != resumed.handle {
			t.Errorf("resume after retention for %s opened %q; want existing interactive terminal %q", resumed.runID, got, resumed.handle)
		}
	}
}

func TestAutomationRetentionPausedLRUMultiplexAndWorktreeSleepHarmony(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PTY protocol fixture uses Unix domain socket")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	s, repoDir := setupAutomationTestServer(t, "document")
	fakeAgentBinary(t, "claude")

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
	s.mux = &multiplex{
		server:     s,
		streams:    make(map[*paired.Connection]map[uint32]*terminalStream),
		appliedSeq: make(map[string]uint64),
	}

	wtsOut, _ := s.catalog.worktreeList(ctx, nil)
	wt := wtsOut.(worktreeList).Worktrees[0]
	if wt.Path == "" {
		wt.Path = repoDir
	}
	store := s.catalog.currentStore()
	profID := store.ActiveProfileID()

	// Create two real terminal tabs via `mutateCreateTerminalTab` for completed automation runs:
	// - Tab 1 (`handlePaused`): subscribed in `s.mux` with `paused: true` (desktop 12-pane hidden LRU cache!)
	// - Tab 2 (`handleVisible`): subscribed in `s.mux` with `paused: false` (actively visible tab!)
	spawnAutoTab := func(title string) (handle, paneKey string) {
		falseVal := false
		out, rpcErr := s.catalog.mutateCreateTerminalTab(ctx, mustJSON(map[string]any{
			"worktree":    "id:" + wt.ID,
			"cwd":         wt.Path,
			"title":       title,
			"command":     `"$GORCA_AUTOMATION_AGENT_EXEC"`,
			"launchAgent": "claude",
			"env":         map[string]string{"GORCA_AUTOMATION_AGENT_EXEC": "/bin/echo"},
			"activate":    &falseVal,
		}))
		if rpcErr != nil {
			t.Fatalf("mutateCreateTerminalTab(%s): %v", title, rpcErr)
		}
		tab := out.(map[string]any)["tab"].(orcarpc.SessionTabItem)
		pid := uint32(os.Getpid())
		ptyHarness.upsert(ptyhost.Session{
			SessionID:     tab.Terminal,
			IncarnationID: tab.IncarnationID,
			PID:           &pid,
			CWD:           &wt.Path,
			IsAlive:       true,
		})
		return tab.Terminal, tab.ID + ":" + tab.LeafID
	}

	handlePaused, panePaused := spawnAutoTab("Hidden LRU Run")
	handleVisible, paneVisible := spawnAutoTab("Visible Active Run")

	// Register streams in `s.mux`: stream 1 is PAUSED (hidden 12-pane LRU), stream 2 is UNPAUSED (visible)
	s.mux.streams[nil] = map[uint32]*terminalStream{
		1: {id: 1, handle: handlePaused, paused: true},
		2: {id: 2, handle: handleVisible, paused: false},
	}

	baseMS := int64(1700000000000)
	auto := Automation{
		ID:            "auto_mux_sleep",
		Name:          "Existing Workspace Check",
		AgentID:       "claude",
		Prompt:        "Quick check",
		WorkspaceMode: "existing",
		WorkspaceID:   &wt.ID,
	}
	runs := []AutomationRun{
		{
			ID:              "run_visible",
			AutomationID:    auto.ID,
			Status:          "completed",
			Trigger:         "scheduled",
			WorkspaceID:     &wt.ID,
			SessionKind:     "terminal",
			TerminalPtyID:   &handleVisible,
			TerminalPaneKey: &paneVisible,
			ScheduledFor:    baseMS + 1000,
			CreatedAt:       baseMS + 1000,
			DispatchedAt:    &baseMS,
		},
		{
			ID:              "run_paused",
			AutomationID:    auto.ID,
			Status:          "completed",
			Trigger:         "scheduled",
			WorkspaceID:     &wt.ID,
			SessionKind:     "terminal",
			TerminalPtyID:   &handlePaused,
			TerminalPaneKey: &panePaused,
			ScheduledFor:    baseMS,
			CreatedAt:       baseMS,
			DispatchedAt:    &baseMS,
		},
	}
	_ = mutateAutomationsInStore(ctx, store, profID, true, true, func(_ []Automation, _ []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		return []Automation{auto}, runs, true, true, nil
	})

	// Advance clock 15m past grace -> `handlePaused` MUST prune, while `handleVisible` MUST stay open!
	s.automations.retentionNowFn = func() time.Time { return time.UnixMilli(baseMS + 15*60_000) }
	s.automations.sweepFinishedTerminalsAndWorktrees(ctx, false, "")

	liveAfterSweep, _ := ptyHarness.list(ctx)
	aliveMap := make(map[string]bool)
	for _, sess := range liveAfterSweep {
		aliveMap[sess.SessionID] = sess.IsAlive
	}
	if aliveMap[handlePaused] {
		t.Fatal("expected paused 12-pane LRU automation tab to be pruned after 10m grace!")
	}
	if !aliveMap[handleVisible] {
		t.Fatal("expected actively visible (!paused) automation tab to remain open!")
	}

	// Now user switches away from `handleVisible` (`paused = true`) and immediately invokes `worktree.sleep`!
	// Also verify that an actively `dispatched` run refuses `worktree.sleep` first, then once completed,
	// `worktree.sleep` auto-drains `handleVisible` so `HasCustomEnv` / `AgentIdentity` does NOT fail sleep!
	s.mux.streams[nil][2].mu.Lock()
	s.mux.streams[nil][2].paused = true
	s.mux.streams[nil][2].mu.Unlock()

	activeRun := AutomationRun{
		ID:           "run_active_block_sleep",
		AutomationID: auto.ID,
		Status:       "dispatched",
		Trigger:      "manual",
		WorkspaceID:  &wt.ID,
		ScheduledFor: baseMS + 2000,
		CreatedAt:    baseMS + 2000,
	}
	_ = s.automations.saveRunMutation(ctx, store, profID, activeRun)

	if _, sleepErr := s.sleepWorkspace(ctx, mustJSON(map[string]any{"worktree": "id:" + wt.ID})); sleepErr == nil || sleepErr.Code != "automation_run_active" {
		t.Fatalf("expected worktree.sleep to refuse while automation run is active, got: %v", sleepErr)
	}

	// Complete the active run, then run `worktree.sleep` -> auto-drains `handleVisible` and succeeds cleanly!
	activeRun.Status = "completed"
	_ = s.automations.saveRunMutation(ctx, store, profID, activeRun)

	if _, sleepErr := s.sleepWorkspace(ctx, mustJSON(map[string]any{"worktree": "id:" + wt.ID})); sleepErr != nil {
		t.Fatalf("expected worktree.sleep to auto-drain finished automation PTY and succeed, got: %v", sleepErr)
	}
	liveAfterSleep, _ := ptyHarness.list(ctx)
	if len(liveAfterSleep) != 0 {
		t.Fatalf("expected 0 live PTYs after worktree.sleep auto-drain, got: %+v", liveAfterSleep)
	}

	// Wake the workspace first, then verify `orcad.terminalCensus` with `releaseFinishedAutomationTerminals: true` drains finished PTYs!
	_ = s.wakeWorkspaceTerminals(ctx, wt.ID)
	handleCensus, paneCensus := spawnAutoTab("Census Drain Run")
	censusRun := AutomationRun{
		ID:              "run_census",
		AutomationID:    auto.ID,
		Status:          "completed",
		Trigger:         "manual",
		WorkspaceID:     &wt.ID,
		SessionKind:     "terminal",
		TerminalPtyID:   &handleCensus,
		TerminalPaneKey: &paneCensus,
		ScheduledFor:    baseMS + 3000,
		CreatedAt:       baseMS + 3000,
	}
	_ = s.automations.saveRunMutation(ctx, store, profID, censusRun)

	censusOut, cErr, handled := s.dispatchOrcadInternal(ctx, localrpc.Request{
		ID:     "tc-1",
		Method: "orcad.terminalCensus",
		Params: mustJSON(map[string]any{"releaseFinishedAutomationTerminals": true}),
	})
	if !handled || cErr != nil {
		t.Fatalf("orcad.terminalCensus failed: handled=%v err=%v", handled, cErr)
	}
	if count := censusOut.(map[string]any)["count"].(int); count != 0 {
		t.Fatalf("expected 0 remaining PTYs after terminalCensus releaseFinishedAutomationTerminals, got %d", count)
	}
}

func TestAutomationGuardrailsDeduplicatedMobilePushAlerts(t *testing.T) {
	s, repoDir := setupAutomationTestServer(t, "document")
	s.mobileNotifications = newMobileNotifications(s)

	repoID := s.catalog.currentWorkspace().Repos[0].ID
	auto := Automation{
		ID:            "auto_push_1",
		Name:          "Deploy Watcher",
		AgentID:       "claude",
		WorkspaceMode: "new_per_run",
		RunContext:    &WorkspaceRunContext{Kind: "repo", RepoID: repoID, Path: repoDir},
	}

	expireSinkCooldown := func() {
		s.mobileNotifications.mu.Lock()
		clear(s.mobileNotifications.last)
		s.mobileNotifications.mu.Unlock()
	}

	// 1. Duplicate `waiting` edge on same `(runId, turnId, toolName)` -> emits ONLY 1 alert!
	runWait := AutomationRun{
		ID:           "run_push_wait",
		AutomationID: auto.ID,
		Status:       "dispatched",
	}
	s.automations.emitAutomationWaitingAlert(auto, runWait, "", "tab1:tab1", "claude", "Bash")
	expireSinkCooldown()
	s.automations.emitAutomationWaitingAlert(auto, runWait, "", "tab1:tab1", "claude", "Bash")

	events := s.mobileNotifications.missed(0, nil)
	if len(events) != 1 || events[0].AgentState != "needs-input" {
		t.Fatalf("expected exactly 1 deduplicated needs-input mobile alert, got: %+v", events)
	}

	// 2. Pre-worktree `dispatch_failed` -> falls back to main repo worktree ID and emits ONLY 1 failure alert!
	expireSinkCooldown()
	failMsg := "orca.yaml setup script changed since approval"
	runFail := AutomationRun{
		ID:           "run_push_fail",
		AutomationID: auto.ID,
		Status:       "dispatch_failed",
		Error:        &failMsg,
	}
	s.automations.emitAutomationRunOutcomeAlert(auto, runFail)
	expireSinkCooldown()
	s.automations.emitAutomationRunOutcomeAlert(auto, runFail)

	// 3. User-cancelled run (`errorCode == "runCancelled"`) -> emits ZERO failure alerts!
	cancelMsg := "Cancelled"
	runCancelled := AutomationRun{
		ID:           "run_push_cancelled",
		AutomationID: auto.ID,
		Status:       "dispatch_failed",
		Error:        &cancelMsg,
		ErrorCode:    "runCancelled",
	}
	expireSinkCooldown()
	s.automations.emitAutomationRunOutcomeAlert(auto, runCancelled)

	eventsAfter := s.mobileNotifications.missed(0, nil)
	if len(eventsAfter) != 2 || eventsAfter[1].AgentState != "finished" || !strings.Contains(eventsAfter[1].Body, "orca.yaml") {
		t.Fatalf("expected 1 waiting + 1 failure alert (0 for cancelled), got: %+v", eventsAfter)
	}
}

func TestValidateAutomationBaseBranchMatchesGitRefRules(t *testing.T) {
	valid := []string{"", "main", "master", "feat/foo-bar_1.2", "release/v1.0.0", "foo./bar"}
	for _, b := range valid {
		got, err := ValidateAutomationBaseBranch(context.Background(), b)
		if err != nil || got != strings.TrimSpace(b) {
			t.Fatalf("expected valid branch %q, got %q err=%v", b, got, err)
		}
	}
	invalid := []string{"@", "-bad", "--upload-pack=evil", "/leading", "trailing/", "a..b", "a//b", ".bad", "bad.", "a/.bad", "a/bad.", "a.lock", "a.lock/b", "a@{b", "a b", "a~1", "a^2", "a:b", "a?b", "a*b", "a[b", "a\\b", "a\x7fb"}
	for _, b := range invalid {
		if _, err := ValidateAutomationBaseBranch(context.Background(), b); err == nil {
			t.Fatalf("expected invalid branch %q to be rejected", b)
		}
	}
}
