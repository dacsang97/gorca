package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (svc *AutomationService) executeStructuredChatRun(
	ctx context.Context,
	profileID string,
	auto Automation,
	run AutomationRun,
	wt orcarpc.WorktreeInfo,
) (AutomationRun, error) {
	m := svc.s.agentSessions
	if m == nil {
		return run, errors.New("Structured agent session manager is not configured on this runtime.")
	}
	normAgent, err := NormalizeAutomationAgentID(auto.AgentID)
	if err != nil {
		return run, err
	}
	if !SupportsStructuredAutomationSurface(normAgent) {
		return run, fmt.Errorf("Agent %q does not support structured chat surface automations.", normAgent)
	}

	parsedExtras, err := auto.parseLaunchArgs(normAgent, wt.Path, svc.s.root)
	if err != nil {
		return run, err
	}

	opts := make(map[string]string)
	if auto.LaunchPreferences != nil {
		if auto.LaunchPreferences.Model != "" {
			opts["model"] = auto.LaunchPreferences.Model
		}
		if auto.LaunchPreferences.PermissionMode != "" {
			opts["permissionMode"] = auto.LaunchPreferences.PermissionMode
		}
		if eff := auto.LaunchPreferences.Options["effort"]; eff != "" {
			opts["effort"] = eff
		}
	}
	if parsedExtras.HasModel {
		opts["model"] = parsedExtras.Model
	}
	if parsedExtras.HasEffort {
		opts["effort"] = parsedExtras.Effort
	}

	store := svc.s.catalog.currentStore()
	sessionID := ""
	if auto.ReuseSession && auto.WorkspaceMode == "existing" && store != nil {
		if _, runs, lErr := loadAutomationSnapshotFromStore(ctx, store); lErr == nil {
			for _, prev := range runs {
				if prev.AutomationID == auto.ID && prev.ID != run.ID && prev.ChatSessionID != nil && *prev.ChatSessionID != "" {
					candID := *prev.ChatSessionID
					m.mu.Lock()
					rec := m.sessions[candID]
					canReuse := rec != nil && rec.Agent == normAgent && workspace.WorktreeIDsEqual(rec.WorktreeID, wt.ID) && !rec.AwaitingTurnEnd
					m.mu.Unlock()
					if canReuse {
						sessionID = candID
					}
					break
				}
			}
		}
	}

	createdSession := sessionID == ""
	if createdSession {
		u, _ := orcad.NewUUIDv4()
		sessionID = "sess_" + strings.ReplaceAll(u, "-", "")
		createParams, _ := json.Marshal(map[string]any{
			"envelope": map[string]any{
				"sessionId":         sessionID,
				"clientOperationId": "op_auto_" + run.ID,
			},
			"sessionId": sessionID,
			"worktree":  "id:" + wt.ID,
			"agent":     normAgent,
			"title":     firstNonempty(run.Title, auto.Name),
			"options":   opts,
		})
		if _, rpcErr, _ := m.dispatch(ctx, nil, localrpc.Request{
			ID:     "auto-chat-create-" + run.ID,
			Method: "agentSession.create",
			Params: createParams,
		}); rpcErr != nil {
			return run, errors.New(rpcErr.Message)
		}
		if len(parsedExtras.AddDirs) > 0 {
			m.mu.Lock()
			if rec := m.sessions[sessionID]; rec != nil {
				rec.AddDirs = append([]string(nil), parsedExtras.AddDirs...)
				_ = m.saveSessionLocked(rec)
			}
			m.mu.Unlock()
		}
		go svc.s.broadcastSessionTabsUpdated(wt.ID)
	}

	// Submit turn to detached Structured Relay
	bodyBytes, _ := json.Marshal(map[string]any{
		"text": auto.Prompt,
	})
	msgID := "msg_auto_" + strings.ReplaceAll(run.ID, "-", "")
	if len(msgID) > 40 {
		msgID = msgID[:40]
	}
	subOut, subErr := m.submitTurn(ctx, sessionID, bodyBytes, msgID)
	if subErr != nil {
		// admitTurnHeld refuses this before recording or queueing the message.
		// Do not open another chat if this attempt already created one.
		if !createdSession && subErr == errUpdateInProgress {
			markTransientAutomationStartFailure(&run, &auto)
		}
		return run, errors.New(subErr.Message)
	}
	turnID := ""
	if subMap, ok := subOut["submission"].(map[string]any); ok {
		turnID, _ = subMap["turnId"].(string)
	}

	nowMS := time.Now().UnixMilli()
	run.SessionKind = "chat"
	run.ChatSessionID = &sessionID
	run.ChatTurnID = turnID
	run.TerminalSessionID = nil
	run.TerminalPaneKey = nil
	run.TerminalPtyID = nil
	run.Status = "dispatched"
	run.DispatchedAt = &nowMS
	run.LaunchedAt = &nowMS
	if store != nil {
		_ = svc.saveRunMutation(ctx, store, profileID, run)
		sel := svc.projectItemSelector(ctx, auto)
		svc.s.emitAutomationsChanged(toChangeSelector(sel), "run")
	}

	return svc.awaitStructuredChatTurn(ctx, sessionID, turnID, normAgent, run)
}

func (svc *AutomationService) awaitStructuredChatTurn(
	ctx context.Context,
	sessionID string,
	turnID string,
	normAgent string,
	run AutomationRun,
) (AutomationRun, error) {
	m := svc.s.agentSessions
	if m == nil {
		return run, errors.New("Structured agent session manager is unavailable")
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		settled, updatedRun, err := svc.inspectStructuredChatTurnState(m, sessionID, turnID, normAgent, run)
		if settled {
			return updatedRun, err
		}
		select {
		case <-ctx.Done():
			return run, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (svc *AutomationService) inspectStructuredChatTurnState(
	m *agentSessionManager,
	sessionID string,
	turnID string,
	normAgent string,
	run AutomationRun,
) (bool, AutomationRun, error) {
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil {
		m.mu.Unlock()
		errMsg := "Structured agent session was deleted while the automation run was active."
		run.Status = "dispatch_failed"
		run.Error = &errMsg
		return true, run, errors.New(errMsg)
	}

	var receipt *agentTurnCompletionReceipt
	if turnID != "" && rec.TurnReceipts != nil {
		if r, ok := rec.TurnReceipts[turnID]; ok {
			cp := r
			receipt = &cp
		}
	}

	stillActive := rec.AwaitingTurnEnd && (turnID == "" || rec.ActiveTurnID == turnID)
	if receipt == nil && stillActive {
		m.mu.Unlock()
		return false, run, nil
	}
	lastErr, lastUsage := rec.LastTurnError, rec.LastTurnUsage
	replyText := ""
	if receipt != nil {
		// A later queued turn may already own every session-level field.
		lastErr, lastUsage, replyText = receipt.Error, receipt.Usage, receipt.ReplyText
		if receipt.Status == "failed" && strings.TrimSpace(lastErr) == "" {
			lastErr = "The turn failed."
		}
	}
	if replyText == "" {
		replyText = latestAssistantTurnTextLocked(rec, turnID)
	}
	var providerDetail string
	if lastErr != "" && turnID != "" {
		for i := len(rec.Items) - 1; i >= 0; i-- {
			it := rec.Items[i]
			if it != nil && it.TurnID == turnID && it.ParentID == "" && it.Kind == rowNotice && it.Tone == "error" && it.Text != "" && it.Text != lastErr {
				providerDetail = it.Text
				break
			}
		}
	}
	m.mu.Unlock()

	capturedAt := time.Now().UnixMilli()
	if receipt != nil {
		if receipt.FinishedAt > 0 {
			capturedAt = receipt.FinishedAt
		}
		if receipt.Status == "cancelled" {
			errMsg := "Cancelled"
			run.Status = "dispatch_failed"
			run.Error = &errMsg
			run.ErrorCode = "runCancelled"
			return true, run, nil
		}
	}

	if strings.TrimSpace(replyText) != "" {
		run.OutputSnapshot = &AutomationRunOutputSnapshot{
			Format:     "plain_text",
			Content:    replyText,
			CapturedAt: capturedAt,
			Truncated:  false,
		}
	}
	if lastUsage != nil {
		cp := *lastUsage
		run.Usage = &cp
	} else {
		reason := "no_matching_session"
		prov := normAgent
		run.Usage = &AutomationRunUsage{
			Status:            "unavailable",
			Provider:          &prov,
			CollectedAt:       capturedAt,
			UnavailableReason: &reason,
		}
	}

	if lastErr != "" {
		lastErr = cleanProviderError(lastErr)
		if lastErr == "" {
			lastErr = "The turn failed."
		}
		if detail := cleanProviderError(providerDetail); detail != "" && !strings.Contains(lastErr, detail) && !strings.Contains(replyText, detail) {
			run.ProviderDetail, _ = SliceUTF16CodeUnits(detail, 2048)
		}
		run.Status = "dispatch_failed"
		run.Error = &lastErr
		return true, run, errors.New(lastErr)
	}
	run.Status = "completed"
	run.Error = nil
	return true, run, nil
}
