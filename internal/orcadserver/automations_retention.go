package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
)

const (
	RunTerminalsKeptPerAutomation = 3
	RunTerminalGraceMS            = int64(10 * 60_000)
	RunWorktreePruneGraceMS       = int64(10 * 60_000)
)

var gitHexOIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}([0-9a-fA-F]{24})?$`)

func (svc *AutomationService) retentionNowMS() int64 {
	svc.mu.Lock()
	fn := svc.retentionNowFn
	svc.mu.Unlock()
	if fn != nil {
		return fn().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// DrainFinishedWorkspaceTerminals immediately releases finished non-reused automation PTYs
// in `worktreeID` before `worktree.sleep` so `HasCustomEnv` / `AgentIdentity` on completed
// automation tabs never blocks sleeping an `existing` workspace with `terminal_sleep_not_restorable`.
func (svc *AutomationService) DrainFinishedWorkspaceTerminals(ctx context.Context, worktreeID string) {
	if svc == nil || strings.TrimSpace(worktreeID) == "" {
		return
	}
	svc.sweepFinishedTerminalsAndWorktrees(ctx, true, strings.TrimSpace(worktreeID))
}

// DrainAllFinishedTerminals releases all finished unused automation PTYs across workspaces
// (invoked by `orcad.terminalCensus` with `releaseFinishedAutomationTerminals: true`).
func (svc *AutomationService) DrainAllFinishedTerminals(ctx context.Context) {
	if svc == nil {
		return
	}
	svc.sweepFinishedTerminalsAndWorktrees(ctx, true, "")
}

func (svc *AutomationService) sweepFinishedTerminalsAndWorktrees(
	ctx context.Context,
	drainImmediate bool,
	onlyWorktreeID string,
) {
	if svc == nil || svc.s == nil {
		return
	}
	store := svc.s.catalog.currentStore()
	if store == nil {
		return
	}
	profID := store.ActiveProfileID()
	nowMS := svc.retentionNowMS()
	svc.terminalOwnershipMu.Lock()
	autos, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err == nil {
		svc.sweepFinishedAutomationTerminals(ctx, store, profID, autos, runs, nowMS, drainImmediate, onlyWorktreeID)
	}
	svc.terminalOwnershipMu.Unlock()
	if err == nil && !drainImmediate && onlyWorktreeID == "" {
		// Re-load snapshot in case terminal sweep closed and cleared PTY handles on older runs.
		if autos2, runs2, rErr := loadAutomationSnapshotFromStore(ctx, store); rErr == nil {
			svc.pruneCleanAutomationWorktrees(ctx, store, profID, autos2, runs2, nowMS)
		}
	}
}

func (svc *AutomationService) sweepFinishedAutomationTerminals(
	ctx context.Context,
	store *profile.Store,
	profileID string,
	autos []Automation,
	runs []AutomationRun,
	nowMS int64,
	drainImmediate bool,
	onlyWorktreeID string,
) {
	autoByID := make(map[string]Automation, len(autos))
	for _, a := range autos {
		autoByID[a.ID] = a
	}

	var liveSessions map[string]ptyhost.Session
	if svc.s.terminal != nil && svc.s.terminal.hasLiveHost() {
		if list, err := svc.s.terminal.listSessions(ctx); err == nil {
			liveSessions = make(map[string]ptyhost.Session, len(list.Sessions))
			for _, s := range list.Sessions {
				if s.IsAlive {
					liveSessions[s.SessionID] = s
				}
			}
		}
	}

	keepTarget := RunTerminalsKeptPerAutomation
	graceMS := RunTerminalGraceMS
	if drainImmediate {
		keepTarget = 0
		graceMS = 0
	}

	// Group runs by `AutomationID` preserving newest-first order (`runs` is sorted `createdAt DESC`).
	runsByAuto := make(map[string][]AutomationRun)
	for _, r := range runs {
		runsByAuto[r.AutomationID] = append(runsByAuto[r.AutomationID], r)
	}

	clearedRunIDs := make(map[string]bool)

	for autoID, autoRuns := range runsByAuto {
		auto := autoByID[autoID]
		// Serialize inside the automation's lane if idle (never disrupt an in-flight lane dispatch!)
		lane := svc.getOrCreateLane(autoID)
		lane.mu.Lock()
		laneBusy := lane.activeRunID != ""
		lane.mu.Unlock()
		if laneBusy && !drainImmediate {
			continue
		}

		keptPanes := 0
		ownedPanes := make(map[string]bool)
		latestRunID := ""
		if len(autoRuns) > 0 {
			latestRunID = autoRuns[0].ID
		}

		for _, r := range autoRuns {
			if r.TerminalPtyID == nil || *r.TerminalPtyID == "" {
				continue
			}
			handle := *r.TerminalPtyID
			paneKey := handle + ":" + handle
			if r.TerminalPaneKey != nil && *r.TerminalPaneKey != "" {
				paneKey = *r.TerminalPaneKey
			}

			if onlyWorktreeID != "" {
				if r.WorkspaceID == nil || !workspace.WorktreeIDsEqual(*r.WorkspaceID, onlyWorktreeID) {
					continue
				}
			}

			if !IsFinalAutomationRunStatus(r.Status) {
				ownedPanes[paneKey] = true
				keptPanes++
				continue
			}

			// If PTY already exited/vanished from ptyhost, clear dead terminal link cleanly.
			if liveSessions != nil {
				if _, alive := liveSessions[handle]; !alive {
					clearedRunIDs[r.ID] = true
					continue
				}
			}

			// Resume hands finished terminals over to the user, even when no viewer is attached.
			if r.TerminalResumed {
				continue
			}

			// Newer run already claimed this reused pane; older run's link will clear when the reused pane eventually closes.
			if ownedPanes[paneKey] {
				continue
			}
			ownedPanes[paneKey] = true

			// Protect reusable session terminal on `existing` workspace unless explicitly draining all terminals for census/update.
			if auto.ReuseSession && auto.WorkspaceMode == "existing" && r.ID == latestRunID && onlyWorktreeID == "" && !drainImmediate {
				keptPanes++
				continue
			}

			// Never close a terminal currently visible to an unpaused desktop or mobile viewer!
			// Note: Paused desktop 12-pane LRU multiplex streams (`st.paused == true`) return false here so hidden tabs prune!
			if svc.s.mux != nil && svc.s.mux.HasActiveUnpausedViewer(handle) {
				keptPanes++
				continue
			}

			anchorMS := r.CreatedAt
			if r.DispatchedAt != nil && *r.DispatchedAt > 0 {
				anchorMS = *r.DispatchedAt
			}
			ageMS := nowMS - anchorMS

			// Close if either beyond `keepTarget` AND past `graceMS`, OR if past `graceMS` while hidden in an `existing` workspace
			// (or immediately when `drainImmediate == true`).
			shouldClose := drainImmediate
			if !shouldClose {
				if keptPanes < keepTarget {
					// Even within top 3, if past 10m grace on an `existing` workspace (not `ReuseSession`), release hidden finished tab
					// so `existing` workspaces don't accumulate idle agent tabs forever; for `new_per_run`, keep newest 3 within grace.
					if auto.WorkspaceMode == "existing" && !auto.ReuseSession && ageMS >= graceMS {
						shouldClose = true
					} else {
						keptPanes++
						continue
					}
				} else if ageMS >= graceMS {
					shouldClose = true
				}
			}

			if !shouldClose {
				keptPanes++
				continue
			}

			sess, alive := liveSessions[handle]
			if !alive || r.Status != "completed" || svc.runPaneHoldsLiveWork(sess) {
				keptPanes++
				continue
			}
			// Claim before closing so a new client input cannot start work
			// between the unused check and the PTY kill.
			if !svc.s.inputGate.claimUnused(handle) {
				keptPanes++
				continue
			}
			runMutated := false
			normAg, _ := NormalizeAutomationAgentID(auto.AgentID)
			if sid := svc.lookupPTYProviderSessionID(handle, normAg); sid != "" && (r.Usage == nil || r.Usage.ProviderSessionID == nil || *r.Usage.ProviderSessionID == "") {
				svc.attachProviderSessionID(&r, normAg, sid)
				runMutated = true
			}
			if r.OutputSnapshot == nil {
				if snap := svc.capturePTYSnapshot(ctx, handle); snap != nil {
					r.OutputSnapshot = snap
					runMutated = true
				}
			}
			if runMutated {
				_ = svc.saveRunMutation(ctx, store, profileID, r)
			}

			if (svc.s.mux != nil && svc.s.mux.HasActiveUnpausedViewer(handle)) || svc.runPaneHoldsLiveWork(sess) {
				svc.s.inputGate.releaseRetirement(handle)
				keptPanes++
				continue
			}
			if svc.closeRunTerminalTab(ctx, r, handle, paneKey) {
				clearedRunIDs[r.ID] = true
				svc.s.logDiag("automation_terminal_retired", map[string]any{"runId": r.ID, "terminal": handle})
			} else {
				svc.s.inputGate.releaseRetirement(handle)
			}
		}
	}

	if len(clearedRunIDs) > 0 {
		_ = mutateAutomationsInStore(ctx, store, profileID, false, true, func(curAutos []Automation, curRuns []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
			changed := false
			for i := range curRuns {
				if clearedRunIDs[curRuns[i].ID] {
					curRuns[i].TerminalPtyID = nil
					curRuns[i].TerminalSessionID = nil
					curRuns[i].TerminalPaneKey = nil
					curRuns[i].TerminalResumed = false
					changed = true
				}
			}
			return curAutos, curRuns, false, changed, nil
		})
	}
}

func (svc *AutomationService) runPaneHoldsLiveWork(sess ptyhost.Session) bool {
	agent := svc.s.agentHooks.LookupStatus(sess)
	if agent == nil {
		if rec, ok := svc.s.terminal.record(sess); ok {
			agent = resolveLiveTerminalAgentForServer(svc.s, sess, rec)
		}
	}
	return agent != nil && agent.State != "done" && agent.State != "idle"
}

func (svc *AutomationService) closeRunTerminalTab(ctx context.Context, run AutomationRun, handle, paneKey string) bool {
	tabID := ""
	leafID := ""
	if parts := strings.SplitN(paneKey, ":", 2); len(parts) == 2 {
		tabID, leafID = parts[0], parts[1]
	}
	if run.WorkspaceID != nil && *run.WorkspaceID != "" && tabID != "" {
		closeTabRaw, _ := json.Marshal(map[string]any{
			"worktree": "id:" + *run.WorkspaceID,
			"tabId":    tabID,
			"leafId":   leafID,
			"terminal": handle,
		})
		if _, rpcErr := svc.s.catalog.dispatchTabsCtx(ctx, localrpc.Request{
			ID:     "auto-retire-tab-" + run.ID,
			Method: "session.tabs.close",
			Params: closeTabRaw,
		}); rpcErr == nil {
			return true
		}
		return false
	}
	closeRaw, _ := json.Marshal(map[string]string{"terminal": handle})
	_, rpcErr := svc.s.closeOwnedTerminal(ctx, nil, localrpc.Request{
		ID:     "auto-retire-pty-" + run.ID,
		Method: "terminal.close",
		Params: closeRaw,
	})
	return rpcErr == nil
}

// pruneCleanAutomationWorktrees enforces the Hardened 6-Gate Clean `new_per_run` Worktree Auto-Pruner.
// Any gate failure or unexpected error fails closed (preserving the worktree untouched).
func (svc *AutomationService) pruneCleanAutomationWorktrees(
	ctx context.Context,
	store *profile.Store,
	profileID string,
	autos []Automation,
	runs []AutomationRun,
	nowMS int64,
) {
	ws := svc.s.catalog.currentWorkspace()
	activeWTs := extractActiveSelectedWorktrees(ctx, store)

	// Map worktreeID -> whether any run in it is still non-final
	nonFinalWTs := make(map[string]bool)
	for _, r := range runs {
		if r.WorkspaceID != nil && *r.WorkspaceID != "" && !IsFinalAutomationRunStatus(r.Status) {
			nonFinalWTs[*r.WorkspaceID] = true
		}
	}

	// Snapshot live PTY sessions (fail-closed if terminal host is live and listSessions errors!)
	var livePTYSessions []ptyhost.Session
	if svc.s.terminal != nil && svc.s.terminal.hasLiveHost() {
		res, err := svc.s.terminal.listSessions(ctx)
		if err != nil {
			return
		}
		for _, sess := range res.Sessions {
			if sess.IsAlive {
				livePTYSessions = append(livePTYSessions, sess)
			}
		}
	}

	for _, auto := range autos {
		if auto.WorkspaceMode != "new_per_run" {
			continue
		}
		keepN := auto.EffectiveKeepCleanWorkspaces()
		if keepN <= 0 {
			continue
		}

		// Collect distinct automation-created worktrees for `auto.ID` in newest-first order.
		type candidateWT struct {
			wtID      string
			latestRun AutomationRun
		}
		seenWT := make(map[string]bool)
		var ordered []candidateWT
		for _, r := range runs {
			if r.AutomationID != auto.ID || r.WorkspaceID == nil || *r.WorkspaceID == "" {
				continue
			}
			wtID := *r.WorkspaceID
			if seenWT[wtID] {
				continue
			}
			seenWT[wtID] = true
			ordered = append(ordered, candidateWT{wtID: wtID, latestRun: r})
		}

		if len(ordered) <= keepN {
			continue
		}

		for _, cand := range ordered[keepN:] {
			wtID := cand.wtID
			if nonFinalWTs[wtID] || !IsFinalAutomationRunStatus(cand.latestRun.Status) {
				continue
			}
			anchorMS := cand.latestRun.CreatedAt
			if cand.latestRun.DispatchedAt != nil && *cand.latestRun.DispatchedAt > 0 {
				anchorMS = *cand.latestRun.DispatchedAt
			}
			if (nowMS - anchorMS) < RunWorktreePruneGraceMS {
				continue
			}

			// Gate 1: `worktreeMeta` provenance (`created-by-automation` matching `auto.ID`), 40/64-hex `createdBaseOid`, `!isPinned`, not actively selected!
			meta, hasMeta := lookupWorktreeMetaByID(ws, wtID)
			if !hasMeta || meta.IsPinned || meta.AutomationProvenance == nil {
				continue
			}
			prov := meta.AutomationProvenance
			if prov.Kind != "created-by-automation" || prov.AutomationID != auto.ID {
				continue
			}
			baseOID := strings.TrimSpace(prov.CreatedBaseOID)
			if !gitHexOIDPattern.MatchString(baseOID) {
				continue
			}
			if isWorktreeActivelySelected(activeWTs, wtID) {
				continue
			}
			wtInfo, rpcErr := svc.s.catalog.resolveWorktree(ctx, wtID)
			if rpcErr != nil || wtInfo.IsMainWorktree || wtInfo.Path == "" {
				continue
			}
			repo, ok := svc.s.catalog.findLocalRepo("id:" + wtInfo.RepoID)
			if !ok || !isLocalRepo(repo) || repo.Path == "" || workspace.PathsEqual(wtInfo.Path, repo.Path) {
				continue
			}

			// Gate 2: Zero live PTYs and zero active/unsettled Structured Agent Sessions in `wtID`!
			hasLivePTY := false
			if svc.s.terminal != nil {
				for _, sess := range livePTYSessions {
					rec, belongs := svc.s.terminal.workspaceSessionRecord(sess, wtInfo)
					if belongs || (rec.WorktreeID != "" && workspace.WorktreeIDsEqual(rec.WorktreeID, wtID)) {
						hasLivePTY = true
						break
					}
				}
			}
			if hasLivePTY || svc.hasActiveStructuredSessionInWorktree(wtID) {
				continue
			}

			// Gate 3: `readWorkspaceGitStatus` clean (`ReadError == ""`, `!DidHitLimit`, `len(Entries) == 0`, `ConflictOperation == "unknown"`)
			// PLUS direct `.git` worktree dir stat confirming neither `REVERT_HEAD` nor `BISECT_LOG` exists!
			gitWatchGen.Add(1) // Bypass short status cache so immediate working-tree edits are never missed!
			st := readWorkspaceGitStatus(ctx, wtInfo.Path, false)
			if st.ReadError != "" || st.DidHitLimit || len(st.Entries) != 0 || st.ConflictOperation != "unknown" {
				continue
			}
			gitDir := resolveGitDirPureGo(wtInfo.Path)
			if gitDir == "" {
				continue
			}
			if _, revErr := os.Stat(filepath.Join(gitDir, "REVERT_HEAD")); !os.IsNotExist(revErr) {
				continue
			}
			if gitSequencerOperation(gitDir) == "revert" {
				continue
			}
			if _, bisErr := os.Stat(filepath.Join(gitDir, "BISECT_LOG")); !os.IsNotExist(bisErr) {
				continue
			}

			// Gate 4: Upstream tracking ahead check (`Ahead == 0`)
			if st.UpstreamStatus != nil && st.UpstreamStatus.HasUpstream && st.UpstreamStatus.Ahead != 0 {
				continue
			}

			// Gate 5: Exact commit-ancestry check against `createdBaseOid` with `--end-of-options` (`createdBaseOid..HEAD == 0`)
			// + strictly branch-scoped `refs/heads/<wt.Branch>` unpushed check when remotes exist (NEVER `--branches`!).
			aheadOut, _, aheadErr := runGitCommand(ctx, wtInfo.Path, 5*time.Second, "rev-list", "--count", "--end-of-options", baseOID+"..HEAD")
			if aheadErr != nil || strings.TrimSpace(string(aheadOut)) != "0" {
				continue
			}
			remOut, _, remErr := runGitCommand(ctx, wtInfo.Path, 5*time.Second, "remote")
			if remErr != nil {
				continue
			}
			if strings.TrimSpace(string(remOut)) != "" {
				if wtInfo.Branch == "" || strings.HasPrefix(wtInfo.Branch, "-") {
					continue
				}
				unpushedOut, _, uErr := runGitCommand(
					ctx,
					wtInfo.Path,
					5*time.Second,
					"log",
					"--oneline",
					"--not",
					"--remotes",
					"--not",
					"--end-of-options",
					"refs/heads/"+wtInfo.Branch,
				)
				if uErr != nil || strings.TrimSpace(string(unpushedOut)) != "" {
					continue
				}
			}

			// Gate 6: Safe non-forced removal (`git worktree remove <wtPath>`, NO `--force`), safe `git branch -d --end-of-options <wt.Branch>` (NEVER `-D`),
			// plus purging `worktreeMeta`, `workspaceSession` tabs, and `agent-sessions/*.json` for `wtID`!
			rmCtx := context.WithoutCancel(ctx)
			if _, _, rmErr := runGitCommand(rmCtx, repo.Path, worktreeRemoveTimeout, "worktree", "remove", wtInfo.Path); rmErr != nil {
				continue
			}
			invalidateWorktreeCache(repo.Path)
			if wtInfo.Branch != "" && !strings.HasPrefix(wtInfo.Branch, "-") {
				_, _, _ = runGitCommand(rmCtx, repo.Path, 10*time.Second, "branch", "-d", "--end-of-options", wtInfo.Branch)
			}
			_ = removeWorktreeMetaForProfile(rmCtx, store, profileID, wtInfo.ID)
			svc.purgeWorktreeSessionAndAgentRecords(rmCtx, store, profileID, wtInfo.ID)
			svc.s.emitWorktreesChanged(repo.ID)
		}
	}
}

func lookupWorktreeMetaByID(ws profile.Workspace, wtID string) (profile.WorktreeMeta, bool) {
	if meta, ok := ws.WorktreeMeta[wtID]; ok {
		return meta, true
	}
	if meta, ok := ws.WorktreeMetaByIdentity[wtID]; ok {
		return meta, true
	}
	for k, v := range ws.WorktreeMeta {
		if workspace.WorktreeIDsEqual(k, wtID) {
			return v, true
		}
	}
	for k, v := range ws.WorktreeMetaByIdentity {
		if workspace.WorktreeIDsEqual(k, wtID) {
			return v, true
		}
	}
	return profile.WorktreeMeta{}, false
}

func extractActiveSelectedWorktrees(ctx context.Context, store *profile.Store) map[string]bool {
	out := make(map[string]bool)
	raw, err := store.ReadRawDomain(ctx, "workspaceSession")
	if err != nil || len(raw) == 0 {
		return out
	}
	var doc struct {
		ActiveWorktreeID       string            `json:"activeWorktreeId"`
		ActiveWorktreeIDByRepo map[string]string `json:"activeWorktreeIdByRepo"`
	}
	if json.Unmarshal(raw, &doc) == nil {
		if doc.ActiveWorktreeID != "" {
			out[doc.ActiveWorktreeID] = true
		}
		for _, id := range doc.ActiveWorktreeIDByRepo {
			if id != "" {
				out[id] = true
			}
		}
	}
	return out
}

func isWorktreeActivelySelected(active map[string]bool, wtID string) bool {
	if active[wtID] {
		return true
	}
	for k := range active {
		if workspace.WorktreeIDsEqual(k, wtID) {
			return true
		}
	}
	return false
}

func (svc *AutomationService) hasActiveStructuredSessionInWorktree(wtID string) bool {
	m := svc.s.agentSessions
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rec := range m.sessions {
		if rec != nil && workspace.WorktreeIDsEqual(rec.WorktreeID, wtID) {
			if (rec.Status != "idle" && rec.Status != "error") || sessionHasUnsettledWork(rec) {
				return true
			}
		}
	}
	return false
}

func removeWorktreeMetaForProfile(ctx context.Context, store *profile.Store, profileID, id string) error {
	_, err := store.MutateDomainsForProfile(ctx, profileID, []string{"worktreeMeta"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		metaMap := make(map[string]json.RawMessage)
		if len(cur["worktreeMeta"]) > 0 {
			_ = json.Unmarshal(cur["worktreeMeta"], &metaMap)
		}
		for k := range metaMap {
			if workspace.WorktreeIDsEqual(k, id) {
				delete(metaMap, k)
			}
		}
		b, mErr := json.Marshal(metaMap)
		return map[string]json.RawMessage{"worktreeMeta": b}, mErr
	})
	return err
}

func (svc *AutomationService) purgeWorktreeSessionAndAgentRecords(ctx context.Context, store *profile.Store, profileID, wtID string) {
	canonKey := svc.s.catalog.canonicalSavedWorktreeKey(wtID)
	_, _ = store.MutateDomainsForProfile(ctx, profileID, []string{"workspaceSession", "workspaceSessionsByHostId"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		cleanRaw := func(raw json.RawMessage) (json.RawMessage, error) {
			if len(raw) == 0 {
				return raw, nil
			}
			sess := parseRawSessionMap(raw)
			for _, mapKey := range []string{
				"tabsByWorktree",
				"unifiedTabs",
				"tabGroups",
				"tabGroupLayouts",
				"openFilesByWorktree",
				"browserTabsByWorktree",
				"activeTabIdByWorktree",
				"activeGroupIdByWorktree",
				"activeTabTypeByWorktree",
			} {
				rawField, exists := sess[mapKey]
				if !exists || len(rawField) == 0 {
					continue
				}
				var byWT map[string]json.RawMessage
				if json.Unmarshal(rawField, &byWT) == nil && byWT != nil {
					delete(byWT, wtID)
					delete(byWT, canonKey)
					for k := range byWT {
						if workspace.WorktreeIDsEqual(k, wtID) {
							delete(byWT, k)
						}
					}
					sess[mapKey], _ = json.Marshal(byWT)
				}
			}
			return json.Marshal(sess)
		}
		nextSess, err := cleanRaw(cur["workspaceSession"])
		if err != nil {
			return nil, err
		}
		updates := map[string]json.RawMessage{"workspaceSession": nextSess}
		var byHost map[string]json.RawMessage
		if json.Unmarshal(cur["workspaceSessionsByHostId"], &byHost) == nil && len(byHost["local"]) > 0 {
			if cleanedLocal, lErr := cleanRaw(byHost["local"]); lErr == nil {
				byHost["local"] = cleanedLocal
				updates["workspaceSessionsByHostId"], _ = json.Marshal(byHost)
			}
		}
		return updates, nil
	})

	if m := svc.s.agentSessions; m != nil {
		var sids []string
		m.mu.Lock()
		for sid, rec := range m.sessions {
			if rec != nil && workspace.WorktreeIDsEqual(rec.WorktreeID, wtID) {
				sids = append(sids, sid)
			}
		}
		m.mu.Unlock()
		for _, sid := range sids {
			m.closeOrDeleteSession(ctx, sid, true)
		}
	}
}
