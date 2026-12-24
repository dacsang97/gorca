package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	relayCancelGraceMax = 5 * time.Second
	maxSentAlertsCache  = 512
)

// stopRunExecutionHandles forcefully stops all active process handles (Structured Relay or Detached PTY)
// belonging to `run`, clearing `AwaitingTurnEnd` and `PendingPrompts` so `sessionHasUnsettledWork` never deadlocks.
func (svc *AutomationService) stopRunExecutionHandles(ctx context.Context, _ Automation, run AutomationRun) error {
	if svc == nil || svc.s == nil {
		return nil
	}

	// 1. Structured Relay (`surface: "chat"`)
	if run.ChatSessionID != nil && *run.ChatSessionID != "" && svc.s.agentSessions != nil {
		m := svc.s.agentSessions
		sid := *run.ChatSessionID
		cancelRaw, _ := json.Marshal(map[string]any{
			"envelope": map[string]any{
				"sessionId":         sid,
				"clientOperationId": "op_auto_cancel_" + run.ID,
			},
			"sessionId": sid,
		})
		_, _, _ = m.dispatch(context.Background(), nil, localrpc.Request{
			ID:     "auto-chat-cancel-" + run.ID,
			Method: "agentSession.cancel",
			Params: cancelRaw,
		})

		relayDir := filepath.Join(m.relayRoot, sid)
		if filepath.Dir(relayDir) == m.relayRoot {
			waitBudget := relayCancelGraceMax
			if ctx != nil && ctx.Err() != nil {
				waitBudget = 300 * time.Millisecond
			}
			deadline := time.Now().Add(waitBudget)
			exited := false
			for time.Now().Before(deadline) {
				if _, err := os.Stat(filepath.Join(relayDir, "exit.json")); err == nil {
					exited = true
					break
				}
				if _, err := os.Stat(orcad.RuntimeMetadataPath(relayDir)); os.IsNotExist(err) {
					exited = true
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if !exited {
				killRelayAndChild(context.Background(), relayDir)
			}
		}
		m.finalizeExitedRelay(sid)
	}

	// 2. Detached PTY (`surface: "terminal"`)
	handle := ""
	if run.TerminalPtyID != nil && *run.TerminalPtyID != "" {
		handle = *run.TerminalPtyID
	} else if run.TerminalSessionID != nil && *run.TerminalSessionID != "" {
		handle = *run.TerminalSessionID
	}
	if handle != "" && svc.s.terminal != nil {
		closeRaw, _ := json.Marshal(map[string]string{"terminal": handle})
		if _, rpcErr := svc.s.closeOwnedTerminal(context.Background(), nil, localrpc.Request{
			ID:     "auto-pty-close-" + run.ID,
			Method: "terminal.close",
			Params: closeRaw,
		}); rpcErr != nil && svc.s.terminal.host != nil {
			_ = svc.s.terminal.host.Kill(context.Background(), handle)
		}
	}
	return nil
}

// performCancelRun implements `automation.cancelRun`: cancels active precheck, workspace provisioning,
// Structured Relay turn, or PTY execution; captures any terminal output snapshot before closing;
// marks `status: "dispatch_failed"`, `error: "Cancelled"`, `errorCode: "runCancelled"`; and emits `automationsChanged`.
func (svc *AutomationService) performCancelRun(
	ctx context.Context,
	profileID string,
	auto Automation,
	run AutomationRun,
) (*AutomationRun, *orcarpc.RPCError) {
	store := svc.s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration first")
	}

	// Capture PTY scrollback snapshot + hook session ID BEFORE cancelling/killing the PTY handle!
	if run.TerminalPtyID != nil && *run.TerminalPtyID != "" {
		normAg, _ := NormalizeAutomationAgentID(auto.AgentID)
		if sid := svc.lookupPTYProviderSessionID(*run.TerminalPtyID, normAg); sid != "" {
			svc.attachProviderSessionID(&run, normAg, sid)
		}
		if run.OutputSnapshot == nil {
			if snap := svc.capturePTYSnapshot(ctx, *run.TerminalPtyID); snap != nil {
				run.OutputSnapshot = snap
			}
		}
	}

	// Cancel the automation lane's active run context (unblocking precheck / setup / observer immediately)
	lane := svc.getOrCreateLane(auto.ID)
	lane.mu.Lock()
	var activeCancel context.CancelFunc
	if lane.activeRunID == run.ID {
		activeCancel = lane.activeCancel
	}
	lane.mu.Unlock()
	if activeCancel != nil {
		activeCancel()
	}

	// Terminate underlying Relay or PTY execution handles
	_ = svc.stopRunExecutionHandles(ctx, auto, run)

	cancelledMsg := "Cancelled"
	run.Status = "dispatch_failed"
	run.Error = &cancelledMsg
	run.ErrorCode = "runCancelled"
	if run.TerminalPtyID != nil {
		run.TerminalPtyID = nil
		run.TerminalSessionID = nil
		run.TerminalPaneKey = nil
	}

	if err := svc.saveRunMutation(ctx, store, profileID, run); err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	if run.ChatSessionID != nil && *run.ChatSessionID != "" {
		svc.s.clearBotChatActiveAutomationRun(*run.ChatSessionID, run.ID)
		if t := auto.botTarget(); t != nil {
			svc.s.retireFinishedBotAutomationChat(ctx, t.BotID, *run.ChatSessionID)
		}
	}
	sel := svc.projectItemSelector(ctx, auto)
	svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
	return &run, nil
}

func (svc *AutomationService) claimDeduplicatedAlert(key string) bool {
	if svc == nil || key == "" {
		return false
	}
	svc.alertMu.Lock()
	defer svc.alertMu.Unlock()
	if svc.sentAlerts == nil {
		svc.sentAlerts = make(map[string]bool, 32)
	}
	if svc.sentAlerts[key] {
		return false
	}
	if len(svc.sentAlerts) >= maxSentAlertsCache {
		clear(svc.sentAlerts)
	}
	svc.sentAlerts[key] = true
	return true
}

func (svc *AutomationService) resolveAutomationNotificationContext(auto Automation, run AutomationRun) (wtID, repoLabel, wtLabel string) {
	if run.WorkspaceID != nil && strings.TrimSpace(*run.WorkspaceID) != "" {
		wtID = strings.TrimSpace(*run.WorkspaceID)
	}
	if run.WorkspaceDisplayName != nil && strings.TrimSpace(*run.WorkspaceDisplayName) != "" {
		wtLabel = strings.TrimSpace(*run.WorkspaceDisplayName)
	}
	repoID := auto.RunRepoID()
	if repoID != "" {
		if repo, ok := svc.s.catalog.findLocalRepo("id:" + repoID); ok {
			repoLabel = firstNonempty(repo.DisplayName, filepath.Base(repo.Path))
			if wtID == "" && repo.Path != "" {
				wtID = repo.ID + "::" + repo.Path
			}
			if wtLabel == "" {
				wtLabel = repoLabel
			}
		}
	}
	if wtID != "" && (wtLabel == "" || repoLabel == "") {
		if resolved, rpcErr := svc.s.catalog.resolveWorktree(context.Background(), wtID); rpcErr == nil {
			if wtLabel == "" {
				wtLabel = resolved.Label()
			}
			if repoLabel == "" && resolved.RepoID != "" {
				if repo, ok := svc.s.catalog.findLocalRepo("id:" + resolved.RepoID); ok {
					repoLabel = firstNonempty(repo.DisplayName, filepath.Base(repo.Path))
				}
			}
		}
	}
	return wtID, repoLabel, wtLabel
}

// emitAutomationWaitingAlert publishes a single deduplicated Orca Mobile Push notification
// when a background PTY + Hooks automation blocks on permission/tool input (`waiting` / `blocked`).
func (svc *AutomationService) emitAutomationWaitingAlert(
	auto Automation,
	run AutomationRun,
	wtID string,
	paneKey string,
	normAgent string,
	toolName string,
) {
	if svc == nil || svc.s == nil || svc.s.mobileNotifications == nil {
		return
	}
	dedupKey := run.ID + ":" + run.ChatTurnID + ":waiting:" + toolName
	if !svc.claimDeduplicatedAlert(dedupKey) {
		return
	}
	resolvedWT, repoLabel, wtLabel := svc.resolveAutomationNotificationContext(auto, run)
	if wtID == "" {
		wtID = resolvedWT
	}
	if wtID == "" {
		return
	}
	if paneKey == "" {
		paneKey = "automation-run-" + run.ID
	}
	svc.s.emitMobileAgentNotification(wtID, paneKey, "waiting", agentNotificationRequest{
		RepoLabel:     repoLabel,
		WorktreeLabel: wtLabel,
		TerminalTitle: firstNonempty(run.Title, auto.Name),
		AgentType:     normAgent,
		AgentState:    "waiting",
		AgentToolName: toolName,
	})
}

// emitAutomationRunOutcomeAlert publishes a single deduplicated Orca Mobile Push notification
// whenever an unattended automation run fails (`status == "dispatch_failed"` excluding user `runCancelled`).
func (svc *AutomationService) emitAutomationRunOutcomeAlert(auto Automation, run AutomationRun) {
	if svc == nil || svc.s == nil || svc.s.mobileNotifications == nil {
		return
	}
	if run.Status != "dispatch_failed" || run.ErrorCode == "runCancelled" {
		return
	}
	dedupKey := run.ID + ":" + run.ChatTurnID + ":outcome:failure"
	if !svc.claimDeduplicatedAlert(dedupKey) {
		return
	}
	wtID, repoLabel, wtLabel := svc.resolveAutomationNotificationContext(auto, run)
	if wtID == "" {
		return
	}
	paneKey := "automation-run-" + run.ID
	if run.TerminalPaneKey != nil && *run.TerminalPaneKey != "" {
		paneKey = *run.TerminalPaneKey
	} else if run.ChatSessionID != nil && *run.ChatSessionID != "" {
		paneKey = "structured-agent-session-" + *run.ChatSessionID
	}
	normAgent, err := NormalizeAutomationAgentID(auto.AgentID)
	if err != nil {
		normAgent = strings.TrimSpace(auto.AgentID)
	}
	errSummary := "Automation run failed."
	if run.Error != nil && strings.TrimSpace(*run.Error) != "" {
		errSummary = strings.TrimSpace(*run.Error)
	}
	svc.s.emitMobileAgentNotification(wtID, paneKey, "done", agentNotificationRequest{
		RepoLabel:          repoLabel,
		WorktreeLabel:      wtLabel,
		TerminalTitle:      firstNonempty(run.Title, auto.Name),
		AgentType:          normAgent,
		AgentState:         "done",
		AgentTurnOutcome:   "failure",
		AgentLastAssistant: errSummary,
	})
}
