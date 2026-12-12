package orcadserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type terminalDiskRecord struct {
	orcarpc.TerminalInfo
	HasCustomEnv bool `json:"hasCustomEnv,omitempty"`
}

type sleepingTerminal struct {
	OldHandle   string                       `json:"oldHandle"`
	NewHandle   string                       `json:"newHandle"`
	PID         int                          `json:"pid"`
	StartedMS   int64                        `json:"startedMs"`
	Launch      orcarpc.TerminalCreateParams `json:"launch"`
	ManualTitle string                       `json:"manualTitle,omitempty"`
	History     string                       `json:"history"`
}

type terminalSleepJournal struct {
	Generation uint64             `json:"generation"`
	Waking     bool               `json:"waking,omitempty"`
	Panes      []sleepingTerminal `json:"panes"`
}

type terminalSleepResult struct {
	Stopped           int      `json:"stopped"`
	StoppedPtyIDs     []string `json:"stoppedPtyIds"`
	LivePtyIDs        []string `json:"livePtyIds"`
	PostStopVerified  bool     `json:"postStopVerified"`
	PostStopFailure   string   `json:"postStopFailure,omitempty"`
	RemainingLivePTYs []string `json:"remainingLivePtyIds,omitempty"`
}

func (t *terminals) sleepPath(worktreeID string) string {
	if repo, path, suffix, ok := workspace.SplitWorktreeID(worktreeID); ok {
		worktreeID = repo + "::" + workspace.NormalizePathForComparison(path) + suffix
	}
	digest := sha256.Sum256([]byte(worktreeID))
	return filepath.Join(t.dir, "sleep", hex.EncodeToString(digest[:])+".json")
}

func (t *terminals) hasSleepingWorkspace(worktreeID string) (bool, error) {
	_, err := os.Stat(t.sleepPath(worktreeID))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (t *terminals) readSleepJournal(worktreeID string) (*terminalSleepJournal, error) {
	raw, err := os.ReadFile(t.sleepPath(worktreeID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var journal terminalSleepJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		return nil, err
	}
	for _, pane := range journal.Panes {
		if !isValidSafeIdentifier(pane.OldHandle) || !isValidSafeIdentifier(pane.NewHandle) ||
			!workspace.WorktreeIDsEqual(strings.TrimPrefix(pane.Launch.Worktree, "id:"), worktreeID) {
			return nil, errors.New("invalid saved workspace terminal")
		}
	}
	return &journal, nil
}

func (t *terminals) writeSleepJournal(worktreeID string, journal *terminalSleepJournal) error {
	raw, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	return orcad.WritePrivateFileAtomic(t.sleepPath(worktreeID), raw)
}

func (s *runtimeServer) sleepTarget(ctx context.Context, raw json.RawMessage) (orcarpc.WorktreeInfo, *orcarpc.RPCError) {
	var p struct {
		Worktree string `json:"worktree"`
	}
	if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.Worktree) == "" {
		return orcarpc.WorktreeInfo{}, rpcError("invalid_argument", "A worktree selector is required")
	}
	if s.terminal == nil || s.terminal.host == nil {
		return orcarpc.WorktreeInfo{}, rpcError("terminal_liveness_unavailable", "Native terminal host is not available")
	}
	return s.catalog.resolveWorktree(ctx, strings.TrimPrefix(strings.TrimSpace(p.Worktree), "id:"))
}

func (s *runtimeServer) sleepWorktreeTerminals(ctx context.Context, raw json.RawMessage) (terminalSleepResult, *orcarpc.RPCError) {
	wt, rpcErr := s.sleepTarget(ctx, raw)
	if rpcErr != nil {
		return terminalSleepResult{}, rpcErr
	}
	if s.automations != nil {
		if s.automations.HasActiveRunInWorkspace(ctx, wt.ID) {
			return terminalSleepResult{}, rpcError("automation_run_active", "An automation run is actively executing in this workspace. Wait for it to finish or cancel it before sleeping.")
		}
		s.automations.DrainFinishedWorkspaceTerminals(ctx, wt.ID)
	}
	return s.sleepResolvedTerminals(ctx, wt)
}

func (s *runtimeServer) sleepWorkspace(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	wt, rpcErr := s.sleepTarget(ctx, raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if s.automations != nil {
		if s.automations.HasActiveRunInWorkspace(ctx, wt.ID) {
			return nil, rpcError("automation_run_active", "An automation run is actively executing in this workspace. Wait for it to finish or cancel it before sleeping.")
		}
		s.automations.DrainFinishedWorkspaceTerminals(ctx, wt.ID)
	}
	result, rpcErr := s.sleepResolvedTerminals(ctx, wt)
	if rpcErr != nil {
		return nil, rpcErr
	}
	out := map[string]any{"worktreeId": wt.ID, "chatFailed": false, "receipts": []any{}}
	if !result.PostStopVerified {
		out["failure"] = result.PostStopFailure
		return out, nil
	}
	if s.agentSessions != nil {
		chats, chatErr := s.agentSessions.sleepWorkspace(ctx, wt.ID)
		out["chatFailed"] = chatErr != nil || len(chats.FailedSessionIDs) != 0
		if len(chats.StoppedSessionIDs) != 0 {
			out["receipts"] = []any{map[string]any{
				"executionHostId": "local", "stoppedSessionIds": chats.StoppedSessionIDs,
			}}
		}
	}
	return out, nil
}

// Include unknown terminals rooted in this workspace as unverified, not as kill targets.
func (t *terminals) workspaceSessionRecord(sess ptyhost.Session, wt orcarpc.WorktreeInfo) (orcarpc.TerminalInfo, bool) {
	if !sess.IsAlive {
		return orcarpc.TerminalInfo{}, false
	}
	if rec, ok := t.record(sess); ok && rec.WorktreeID != "" {
		return rec, workspace.WorktreeIDsEqual(rec.WorktreeID, wt.ID)
	}
	if sess.CWD != nil && *sess.CWD != "" {
		if rel, err := filepath.Rel(wt.Path, *sess.CWD); err == nil && filepath.IsLocal(rel) {
			return orcarpc.TerminalInfo{}, true
		}
	}
	return orcarpc.TerminalInfo{}, false
}

func (s *runtimeServer) sleepResolvedTerminals(ctx context.Context, wt orcarpc.WorktreeInfo) (terminalSleepResult, *orcarpc.RPCError) {
	s.tabLifecycleMu.Lock()
	defer s.tabLifecycleMu.Unlock()
	t := s.terminal
	t.mu.Lock()
	defer t.mu.Unlock()
	result := terminalSleepResult{StoppedPtyIDs: []string{}, LivePtyIDs: []string{}}
	journal, err := t.readSleepJournal(wt.ID)
	if err != nil {
		return result, rpcError("runtime_error", "Could not read workspace sleep state")
	}
	firstSleep := journal == nil
	if journal == nil {
		journal = &terminalSleepJournal{}
	}
	if journal.Waking {
		return result, rpcError("terminal_worktree_waking", "Finish opening the workspace before sleeping it again")
	}
	live, err := t.listSessions(ctx)
	if err != nil {
		return result, ptyFailure(err)
	}
	byHandle := make(map[string]sleepingTerminal, len(journal.Panes))
	for _, pane := range journal.Panes {
		byHandle[pane.OldHandle] = pane
	}
	var stop []ptyhost.Session
	for _, sess := range live.Sessions {
		rec, belongs := t.workspaceSessionRecord(sess, wt)
		if !belongs {
			continue
		}
		if rec.Handle == "" || sess.IncarnationID == "" || sess.PID == nil || *sess.PID == 0 {
			return result, rpcError("terminal_liveness_unavailable", "A workspace terminal has no verified identity")
		}
		startedMS, ok := orcad.ProcessStartTimeMS(int(*sess.PID))
		if !ok {
			return result, rpcError("terminal_liveness_unavailable", "Could not verify a workspace terminal process")
		}
		var disk terminalDiskRecord
		if raw, err := os.ReadFile(filepath.Join(t.dir, rec.Handle+".json")); err != nil || json.Unmarshal(raw, &disk) != nil {
			return result, rpcError("terminal_liveness_unavailable", "Could not read the workspace terminal launch state")
		}
		if rec.AgentIdentity != "" || len(sess.AgentSessionOwners) != 0 || rec.Command != "" || disk.HasCustomEnv {
			return result, rpcError("terminal_sleep_not_restorable", "Close or detach the terminal agent or custom launch before sleeping this workspace")
		}
		if st, err := os.Stat(rec.Cwd); err != nil || !st.IsDir() {
			return result, rpcError("terminal_sleep_not_restorable", "A terminal's working directory cannot be reopened")
		}
		raw, err := t.host.Snapshot(ctx, rec.Handle, 2000)
		if err != nil {
			return result, ptyFailure(err)
		}
		var snapshot struct {
			Screen     *string `json:"snapshotAnsi"`
			Scrollback string  `json:"scrollbackAnsi"`
		}
		if json.Unmarshal(raw, &snapshot) != nil || snapshot.Screen == nil {
			return result, rpcError("runtime_error", "Could not capture workspace terminal history")
		}
		pane, existed := byHandle[rec.Handle]
		if !existed {
			pane = sleepingTerminal{OldHandle: rec.Handle, NewHandle: "term_" + rand.Text()}
		}
		pane.PID, pane.StartedMS = int(*sess.PID), startedMS
		pane.ManualTitle = rec.CustomTitle
		pane.Launch = orcarpc.TerminalCreateParams{
			Worktree: "id:" + wt.ID, Cwd: rec.Cwd, Shell: rec.Shell,
			Cols: int(sess.Cols), Rows: int(sess.Rows), TabID: firstNonempty(rec.TabID, rec.Handle),
			LeafID: firstNonempty(rec.LeafID, rec.TabID, rec.Handle),
		}
		pane.History = snapshot.Scrollback + *snapshot.Screen + "\r\n"
		byHandle[rec.Handle] = pane
		stop = append(stop, sess)
		result.LivePtyIDs = append(result.LivePtyIDs, rec.Handle)
	}
	if len(stop) != 0 || journal.Generation == 0 {
		journal.Generation = max(journal.Generation+1, uint64(time.Now().UnixMicro()))
		journal.Panes = journal.Panes[:0]
		for _, pane := range byHandle {
			journal.Panes = append(journal.Panes, pane)
		}
		slices.SortFunc(journal.Panes, func(a, b sleepingTerminal) int { return strings.Compare(a.OldHandle, b.OldHandle) })
		// All panes and their history must be on disk before the first process is stopped.
		if err := t.writeSleepJournal(wt.ID, journal); err != nil {
			return result, rpcError("runtime_error", "Could not save workspace terminal history; no terminals were stopped")
		}
	}
	if len(stop) != 0 {
		s.emitTerminalSleepState(wt.ID, journal.Generation, "started", result.LivePtyIDs)
		for _, sess := range stop {
			// Agent ownership was checked at the runtime, not the Go PTY worker.
			_, _ = t.host.KillFenced(ctx, sess.SessionID, sess.IncarnationID, false, false)
		}
	}

	post, err := t.listSessions(ctx)
	stillLive := make(map[string]bool)
	if err == nil {
		for _, sess := range post.Sessions {
			if _, belongs := t.workspaceSessionRecord(sess, wt); belongs {
				stillLive[sess.SessionID] = true
			}
		}
	}
	var cancelled []string
	for _, pane := range journal.Panes {
		if sleepingProcessMayBeLive(pane) {
			stillLive[pane.OldHandle] = true
		}
	}
	for _, handle := range result.LivePtyIDs {
		if err != nil || stillLive[handle] {
			cancelled = append(cancelled, handle)
			continue
		}
		result.StoppedPtyIDs = append(result.StoppedPtyIDs, handle)
		// The journal now owns restoration, and this handle was verified stopped.
		_ = os.Remove(filepath.Join(t.dir, handle+".json"))
		if s.mux != nil {
			s.mux.clearTerminalMobileState(handle)
		}
		if s.agentHooks != nil {
			s.agentHooks.RevokeHandle(handle)
		}
	}
	result.Stopped = len(result.StoppedPtyIDs)
	if len(cancelled) != 0 {
		s.emitTerminalSleepState(wt.ID, journal.Generation, "cancelled", cancelled)
	}
	if len(result.StoppedPtyIDs) != 0 {
		s.emitTerminalSleepState(wt.ID, journal.Generation, "committed", result.StoppedPtyIDs)
	}
	if err != nil {
		result.PostStopFailure = "terminal_liveness_unavailable"
	} else if len(stillLive) != 0 {
		result.PostStopFailure = "terminal_worktree_sleep_still_live"
		for handle := range stillLive {
			result.RemainingLivePTYs = append(result.RemainingLivePTYs, handle)
		}
		slices.Sort(result.RemainingLivePTYs)
	} else {
		result.PostStopVerified = true
	}
	if firstSleep || len(result.StoppedPtyIDs) != 0 {
		go s.broadcastSessionTabsUpdated(wt.ID)
	}
	return result, nil
}

func (s *runtimeServer) wakeWorkspaceTerminals(ctx context.Context, wtID string) *orcarpc.RPCError {
	s.tabLifecycleMu.Lock()
	defer s.tabLifecycleMu.Unlock()
	t := s.terminal
	t.mu.Lock()
	defer t.mu.Unlock()
	journal, err := t.readSleepJournal(wtID)
	if err != nil {
		return rpcError("runtime_error", "Could not read workspace sleep state")
	}
	if journal == nil {
		return nil
	}
	if _, rpcErr := s.catalog.resolveWorktree(ctx, wtID); rpcErr != nil {
		return rpcErr
	}
	if !journal.Waking {
		journal.Waking = true
		if err := t.writeSleepJournal(wtID, journal); err != nil {
			return rpcError("runtime_error", "Could not start workspace terminal restore")
		}
	}
	live, err := t.listSessions(ctx)
	if err != nil {
		return ptyFailure(err)
	}
	alive := make(map[string]bool, len(live.Sessions))
	for _, sess := range live.Sessions {
		alive[sess.SessionID] = sess.IsAlive
	}
	oldHandles := make([]string, 0, len(journal.Panes))
	for _, pane := range journal.Panes {
		oldHandles = append(oldHandles, pane.OldHandle)
		if alive[pane.OldHandle] || alive[pane.NewHandle] {
			continue
		}
		if sleepingProcessMayBeLive(pane) {
			return rpcError("terminal_liveness_unavailable", "A previous terminal process has not stopped")
		}
		// Older journals stored the current display title in Launch.Title,
		// which could be an OSC title rather than a user choice.
		pane.Launch.Title = pane.ManualTitle
		if _, rpcErr := t.createLocked(ctx, pane.Launch, s.catalog, pane.NewHandle, pane.History, nil); rpcErr != nil {
			return rpcErr
		}
	}
	if err := os.Remove(t.sleepPath(wtID)); err != nil {
		return rpcError("runtime_error", "Could not clear workspace sleep state")
	}
	s.emitTerminalSleepState(wtID, journal.Generation, "woken", oldHandles)
	go s.broadcastSessionTabsUpdated(wtID)
	return nil
}

func (t *terminals) discardSleepingTabs(worktreeID string, ids map[string]bool, closing []orcarpc.TerminalInfo) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	journal, err := t.readSleepJournal(worktreeID)
	if err != nil || journal == nil {
		return err
	}
	before := len(journal.Panes)
	journal.Panes = slices.DeleteFunc(journal.Panes, func(pane sleepingTerminal) bool {
		return ids[pane.Launch.TabID] || ids[pane.Launch.LeafID] || ids[pane.OldHandle] || ids[pane.NewHandle] ||
			slices.ContainsFunc(closing, func(rec orcarpc.TerminalInfo) bool {
				return rec.Handle == pane.OldHandle || rec.Handle == pane.NewHandle
			})
	})
	if len(journal.Panes) == before {
		return nil
	}
	return t.writeSleepJournal(worktreeID, journal)
}

func sleepingProcessMayBeLive(pane sleepingTerminal) bool {
	if started, ok := orcad.ProcessStartTimeMS(pane.PID); ok {
		return orcad.StartTimesWithinTolerance(started, pane.StartedMS)
	}
	alive, unverifiable := orcad.ProbeProcessAlive(pane.PID)
	return alive || unverifiable
}
