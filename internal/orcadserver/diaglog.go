package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

var diagLogMu sync.Mutex

// shouldLogMethodSuccess returns true for mutating or high-signal lifecycle RPC calls
// so `orcad-go.log` records terminal/tab/pairing/launch activity without spamming read polls.
func shouldLogMethodSuccess(method string) bool {
	if strings.HasPrefix(method, "session.tabs.create") ||
		strings.HasPrefix(method, "session.tabs.close") ||
		strings.HasPrefix(method, "session.tabs.activate") ||
		strings.HasPrefix(method, "session.tabs.subscribe") ||
		strings.HasPrefix(method, "agent.launch") ||
		strings.HasPrefix(method, "pairing.") {
		return true
	}
	switch method {
	case "terminal.create", "terminal.close", "terminal.subscribe", "terminal.unsubscribe",
		"agentSession.create", "agentSession.delete",
		// A bot chat is a persisted agent session: when one more shows up in the Agents list, the
		// log says which caller (scope, device, params) asked for it.
		"bots.session.start", "bots.chat.open", "bots.chat.reset", "bots.chats.open",
		"repo.add", "repo.rm", "repo.clone", "repo.cloneCancellable", "repo.cloneCancel",
		"worktree.create", "worktree.rm",
		"folderWorkspace.create", "folderWorkspace.delete":
		return true
	}
	return false
}

// watchProcessStalls logs `process_stall` when Orcad's own timer fires late: the computer was
// too busy to run Orcad (CPU starvation, paging), so every client lagged, not one network path.
func (s *runtimeServer) watchProcessStalls(ctx context.Context) {
	const every = 250 * time.Millisecond
	stalls := orcarpc.NewStallLog(func(kind string, sum orcarpc.StallSummary) {
		s.logDiag("process_stall", map[string]any{
			"kind":     kind,
			"count":    sum.Count,
			"maxMs":    sum.Max.Milliseconds(),
			"totalMs":  sum.Total.Milliseconds(),
			"windowMs": sum.Window.Milliseconds(),
		})
	})
	defer stalls.Flush(true)
	timer := time.NewTimer(every)
	defer timer.Stop()
	for {
		armed := time.Now()
		timer.Reset(every)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if late := time.Since(armed) - every; late >= 200*time.Millisecond {
			stalls.Observe("timer_late", late, "")
		} else {
			stalls.Flush(false)
		}
	}
}

// rpcWaitsByDesign reports methods that hold their reply on purpose (streams and waits), so
// their duration says nothing about lag.
func rpcWaitsByDesign(method string) bool {
	if baselineRPCCatalog[method].Stream {
		return true
	}
	return strings.HasSuffix(strings.ToLower(method), "wait")
}

func truncateRedactedJSON(raw []byte, limit int) string {
	if len(raw) == 0 {
		return ""
	}
	clean := orcarpc.RedactSecrets(strings.TrimSpace(string(raw)))
	if len(clean) > limit {
		return clean[:limit] + "...(truncated)"
	}
	return clean
}

func isSensitiveDiagPathKey(key string) bool {
	low := strings.ToLower(key)
	return low == "cwd" || low == "workdir" || low == "worktree_root" || low == "worktreeroot" ||
		strings.HasSuffix(low, "_path") || strings.HasSuffix(low, "path")
}

func (s *runtimeServer) logDiag(category string, fields map[string]any) {
	if s == nil {
		return
	}
	entry := make(map[string]any, len(fields)+4)
	entry["ts"] = time.Now().Format(time.RFC3339Nano)
	entry["type"] = "orcad_diag"
	entry["category"] = category
	entry["runtimeId"] = s.id
	for k, v := range fields {
		if str, ok := v.(string); ok {
			if isSensitiveDiagPathKey(k) && str != "" {
				entry[k] = "[redacted:path]"
			} else {
				entry[k] = orcarpc.RedactSecrets(str)
			}
		} else {
			entry[k] = v
		}
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	diagLogMu.Lock()
	_, _ = os.Stderr.Write(append(line, '\n'))
	diagLogMu.Unlock()
}

func (s *runtimeServer) logTerminalInputBlocked(handle, reason string, seq uint64) {
	s.logDiag("terminal_input_blocked", map[string]any{
		"handle": handle,
		"reason": reason,
		"seq":    seq,
	})
}

func logRPCParams(method string) bool {
	switch method {
	case "notifications.registerPush", "google.client.import", "google.finishSignIn", "bots.telegram.connectToken":
		// JSON credentials and complete authorization replies can carry secrets
		// that a generic token-shape redactor cannot recognize.
		return false
	default:
		return !strings.HasPrefix(method, "gorca.agentHooks.")
	}
}

func (s *runtimeServer) logRPCOutcome(transport string, principal *paired.Principal, method string, rawParams json.RawMessage, rpcErr *orcarpc.RPCError, dur time.Duration) {
	if rpcErr == nil && !shouldLogMethodSuccess(method) {
		return
	}
	scope := "local-owner"
	deviceID := ""
	if principal != nil {
		scope = principal.Scope
		deviceID = principal.DeviceID
	}
	fields := map[string]any{
		"transport":  transport,
		"scope":      scope,
		"method":     method,
		"ok":         rpcErr == nil,
		"durationMs": dur.Milliseconds(),
	}
	if deviceID != "" {
		fields["deviceId"] = deviceID
	}
	if logRPCParams(method) {
		if pSnip := truncateRedactedJSON(rawParams, 240); pSnip != "" && pSnip != "{}" {
			fields["params"] = pSnip
		}
	}
	if rpcErr != nil {
		fields["errorCode"] = rpcErr.Code
		fields["errorMessage"] = rpcErr.Message
		s.logDiag("rpc_error", fields)
		return
	}
	s.logDiag("rpc_call", fields)
}
