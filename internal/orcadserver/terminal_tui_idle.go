package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/tuiidle"
)

const terminalIdleCursorRadius = 500 // Native PTYs are capped at 500 viewport rows.

func evidenceAge(now, stamp int64) int64 {
	if stamp <= 0 {
		return -1
	}
	return max(0, now-stamp)
}

func terminalIdleInput(sess ptyhost.Session, screen visibleTerminalSnapshot, agent string, now int64) tuiidle.Input {
	// Use one projected frame for its title, status, cells, cursor, and clocks.
	// Older workers do not expose clock fields and cannot prove quiet output.
	in := tuiidle.Input{
		Agent: agent, Lines: screen.VisibleProjection.Lines, Cursor: screen.VisibleProjection.Cursor,
		Title:       firstNonempty(screen.LastTitle, sess.LastTitle),
		OutputAgeMS: evidenceAge(now, screen.OutputAtMS), TitleAgeMS: evidenceAge(now, screen.TitleAtMS),
		Painted:         screen.OutputSequence > 0,
		ShellForeground: sess.AtPrompt && sess.FgPgid > 0 && uint32(sess.FgPgid) == derefUint32(sess.PID),
		AlternateScreen: screen.Modes.AlternateScreen,
		StatusRetired:   screen.CommandAtMS > 0 && screen.TitleAtMS < screen.CommandAtMS,
	}
	if screen.CommandPainted != nil {
		in.Painted = *screen.CommandPainted
	}
	if raw := firstNonempty(screen.AgentStatus, sess.AgentStatus); raw != "" {
		var osc struct {
			State           string `json:"state"`
			Kind            string `json:"kind"`
			SessionBoundary bool   `json:"sessionBoundary"`
		}
		if json.Unmarshal([]byte(raw), &osc) == nil && osc.State != "" {
			age := evidenceAge(now, screen.StatusAtMS)
			in.Osc = &tuiidle.OSC{
				State:         osc.State,
				AgeMS:         age,
				Boundary:      osc.SessionBoundary,
				ProgramAtRest: osc.State == "done" || osc.State == "idle",
			}
			if agent == "antigravity" && osc.State == "blocked" && osc.Kind == "auth" && age >= 0 {
				in.Osc.SignInAgeMS = &age
			}
		}
	}
	return in
}

func terminalIdleHook(h *detectedTerminalAgent, sentAt, now int64, lines []string) *tuiidle.Hook {
	if h == nil {
		return nil
	}
	switch h.State {
	case "blocked", "waiting":
		if h.StateStartedAtMS >= sentAt {
			return &tuiidle.Hook{State: "permission", BlockedReason: "agent-interactive-prompt"}
		}
	case "working":
		return &tuiidle.Hook{State: "working", BackgroundHold: h.WorkingMode == "monitoring" && h.TurnEndedAtMS >= sentAt && h.TurnEndedAtMS != 0}
	case "done", "idle":
		if h.TurnEndedAtMS == 0 || h.TurnEndedAtMS < sentAt {
			return nil
		}
		hook := &tuiidle.Hook{State: "done"}
		if h.AgentType == "codex" && now-h.TurnEndedAtMS < 750 {
			for _, line := range lines {
				if strings.Contains(line, "Proposed Plan") {
					hook.FinalFrameDelayMS = 750 - (now - h.TurnEndedAtMS)
					break
				}
			}
		}
		return hook
	}
	return nil
}

func (t *terminals) waitTUIIdle(ctx context.Context, handle string) (any, *orcarpc.RPCError) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	result := func(satisfied bool, status, blocked string) (any, *orcarpc.RPCError) {
		w := map[string]any{"satisfied": satisfied, "status": status}
		out := map[string]any{"wait": w, "satisfied": satisfied, "status": status}
		if blocked != "" {
			w["blockedReason"] = blocked
			out["blockedReason"] = blocked
		}
		return out, nil
	}
	for ctx.Err() == nil {
		sessions, err := t.listSessions(ctx)
		if err != nil {
			return nil, ptyFailure(err)
		}
		var sess *ptyhost.Session
		for i := range sessions.Sessions {
			if sessions.Sessions[i].SessionID == handle && sessions.Sessions[i].IsAlive {
				sess = &sessions.Sessions[i]
				break
			}
		}
		if sess == nil {
			return result(false, "exited", "")
		}
		var agent string
		if rec, ok := t.loadDiskRecord(handle); ok {
			agent = firstNonempty(rec.LaunchAgent, rec.AgentIdentity)
		}
		screen, err := t.readVisibleSnapshot(ctx, handle, terminalIdleCursorRadius)
		if err != nil && ctx.Err() == nil {
			return nil, ptyFailure(err)
		}
		now := time.Now().UnixMilli()
		in := terminalIdleInput(*sess, screen, agent, now)
		if t.server != nil {
			hook := t.server.agentHooks.LookupStatus(*sess)
			if hook != nil {
				in.Agent = firstNonempty(hook.AgentType, in.Agent)
			}
			in.Hook = terminalIdleHook(hook, 0, now, in.Lines)
		}
		verdict, err := tuiidle.Evaluate(in)
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		if verdict.Kind == "blocked" {
			return result(false, "blocked", verdict.Reason)
		}
		if verdict.Ready() {
			return result(true, "ready", "")
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	return result(false, "timeout", "")
}
