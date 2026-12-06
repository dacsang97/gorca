package orcadserver

import (
	"context"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func runtimeUpdateBusy(message string) *orcarpc.RPCError {
	return rpcError("update_busy", message)
}

// admitRuntimeRPC holds the read side until a request finishes mutating runtime state.
func (s *runtimeServer) admitRuntimeRPC() bool {
	if !s.updateAdmission.TryRLock() {
		return false
	}
	if s.updateCommitted {
		s.updateAdmission.RUnlock()
		return false
	}
	return true
}

func (s *runtimeServer) restartIfIdle(ctx context.Context) (any, *orcarpc.RPCError) {
	if !s.updateAdmission.TryLock() {
		return nil, runtimeUpdateBusy("Orcad is processing a request. Retry the update when it is idle.")
	}
	reserved := false
	defer func() {
		if !reserved {
			s.updateAdmission.Unlock()
		}
	}()
	if s.updateCommitted || s.updateStop == nil {
		return nil, runtimeUpdateBusy("Orcad is already restarting or cannot admit updates.")
	}
	if s.hasUnsettledAgentWork() {
		return nil, runtimeUpdateBusy("An agent is running or waiting for input. Finish the turn before applying the Orcad update.")
	}
	// Live terminals do not block the restart: the PTY host is a separate,
	// detached process that the next Orcad reattaches to, and a busy host is
	// kept until its terminals close. Only an unreachable host is refused.
	if s.terminal != nil {
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if _, err := s.terminal.host.ListSessions(probeCtx); err != nil {
			return nil, runtimeUpdateBusy("Orcad could not verify its terminal sessions. The update was not applied.")
		}
	}
	if ctx.Err() != nil {
		return nil, runtimeUpdateBusy("The update check was canceled. Orcad is still running.")
	}
	reserved = true
	return localrpc.AfterReply{Result: struct{}{}, Finish: func(delivered bool) {
		if delivered {
			s.updateCommitted = true
			close(s.updateStop)
		}
		s.updateAdmission.Unlock()
	}}, nil
}

func (s *runtimeServer) hasUnsettledAgentWork() bool {
	m := s.agentSessions
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rec := range m.sessions {
		if (rec.Status != "idle" && rec.Status != "error") || sessionHasUnsettledWork(rec) {
			return true
		}
	}
	return false
}
