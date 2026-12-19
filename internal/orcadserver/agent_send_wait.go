package orcadserver

import (
	"context"
	"time"
)

type agentChatAdmission struct {
	SessionID   string `json:"sessionId"`
	OperationID string `json:"operationId"`
	Fingerprint string `json:"fingerprint"`
	Epoch       string `json:"epoch"`
	Fence       int    `json:"fence"`
}

// Resolve once from the durable message, then follow that exact turn. An idle
// session or a subsequent successful turn cannot prove this request succeeded.
func (m *agentSessionManager) waitForAgentSend(ctx context.Context, id string, timeout time.Duration) map[string]any {
	result := map[string]any{"requestId": id}
	var admission *agentChatAdmission
	var turnID string
	m.mu.Lock()
	for sid, rec := range m.sessions {
		for _, item := range rec.Items {
			if item != nil && item.ID == id && item.SendReceipt != nil && item.SendReceipt.SessionID == sid && item.SendReceipt.OperationID == id {
				admission = item.SendReceipt
				turnID = item.TurnID
				break
			}
		}
		if admission != nil {
			break
		}
	}
	m.mu.Unlock()
	if admission == nil {
		result["status"], result["reason"] = "unproven", "No admission record for this request."
		return result
	}
	result["orcaSessionId"] = admission.SessionID
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		m.mu.Lock()
		rec := m.sessions[admission.SessionID]
		if rec == nil || rec.Epoch != admission.Epoch || rec.Fence != admission.Fence {
			m.mu.Unlock()
			result["status"], result["reason"] = "fenced", "The conversation changed after submission."
			return result
		}
		receipt, found := rec.TurnReceipts[turnID]
		running := rec.ActiveTurnID == turnID && rec.AwaitingTurnEnd
		m.mu.Unlock()
		if found {
			outcome := map[string]string{"completed": "success", "failed": "failure", "cancelled": "cancellation"}[receipt.Status]
			if outcome != "" {
				result["status"], result["turn"], result["outcome"] = "done", "own", outcome
				return result
			}
		}
		if !running {
			result["status"], result["reason"] = "unproven", "No completion record for this turn."
			return result
		}
		select {
		case <-wait.Done():
			result["status"], result["stage"] = "timed_out", "turn_running"
			return result
		case <-tick.C:
		}
	}
}
