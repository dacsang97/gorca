package orcadserver

import (
	"context"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// updateDrainTimeout bounds how long an update waits for in-flight requests to
// finish. The desktop polls Orcad continually, so a request is often in flight
// at the instant the update arrives; refusing outright made the update fail at
// random. Leave time for terminal inventory and the restart acknowledgement.
var updateDrainTimeout = 3 * time.Second

const updateDrainPoll = 20 * time.Millisecond

func runtimeUpdateBusy(message string) *orcarpc.RPCError {
	return rpcError("update_busy", message)
}

// longPollMethods only wait for an event or a state and change no runtime state
// themselves, so a restart may cut them off: their callers poll again or
// reconnect. They must not hold update admission, because the desktop keeps
// gorca.browserHost.nextCommand pending for up to 15s and re-polls at once, so
// admission would never drain and every update restart would be refused.
var longPollMethods = map[string]bool{
	"gorca.browserHost.nextCommand": true,
	"terminal.wait":                 true,
	"agent.wait":                    true,
	"orchestration.peerMailPull":    true,
	"ssh.connect":                   true,
	"gorca.ssh.test":                true,
}

// holdsUpdateAdmission reports whether a request must finish before an update
// restart may proceed.
func holdsUpdateAdmission(method string) bool {
	return method != "gorca.update.restartIfIdle" && !longPollMethods[method]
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
	if !s.lockUpdateAdmission(ctx) {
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
	release, waitingFor := s.holdAgentWork()
	if waitingFor != "" {
		return nil, runtimeUpdateBusy(strings.ToUpper(waitingFor[:1]) + waitingFor[1:] + ".")
	}
	if ctx.Err() != nil {
		release(false)
		return nil, runtimeUpdateBusy("The update check was canceled. Orcad is still running.")
	}
	reserved = true
	return localrpc.AfterReply{Result: struct{}{}, Finish: func(delivered bool) {
		release(delivered)
		if delivered {
			s.updateCommitted = true
			close(s.updateStop)
		}
		s.updateAdmission.Unlock()
	}}, nil
}

// lockUpdateAdmission waits, within updateDrainTimeout, for in-flight requests
// to release admission. It polls TryLock rather than blocking in Lock so new
// requests keep being admitted while it waits; a pending Lock would refuse them.
func (s *runtimeServer) lockUpdateAdmission(ctx context.Context) bool {
	if s.updateAdmission.TryLock() {
		return true
	}
	deadline := time.NewTimer(updateDrainTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(updateDrainPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return false
		case <-ticker.C:
			if s.updateAdmission.TryLock() {
				return true
			}
		}
	}
}

// holdAgentWork keeps agents' work still while gorcad is replaced. A running turn does not stop an
// update: its agent runs in a detached relay the next gorcad reads on from. When some work lives
// only in this process it holds nothing and says what that is.
func (s *runtimeServer) holdAgentWork() (release func(committed bool), waitingFor string) {
	releaseTools, waitingFor := s.botToolsState().holdForUpdate()
	if waitingFor != "" {
		return nil, waitingFor
	}
	releaseChats, waitingFor := s.agentSessions.holdForUpdate()
	if waitingFor != "" {
		releaseTools(false)
		return nil, waitingFor
	}
	release = func(committed bool) {
		releaseChats(committed)
		releaseTools(committed)
	}
	// Last: neither can start another turn now.
	switch {
	case s.automations != nil && s.automations.HasActiveTransition():
		waitingFor = "an automation is running"
	case s.groupRoomsServing():
		waitingFor = "a group chat is being answered"
	default:
		return release, ""
	}
	release(false)
	return nil, waitingFor
}
