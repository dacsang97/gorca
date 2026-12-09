package orcadserver

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
)

const antigravityParentWakeGrace = 2 * time.Second

func (b *paneHookBinding) resetAntigravityHelpers() {
	b.AntigravitySubagentParent = ""
	b.AntigravityHelpers = nil
	b.AntigravityParkedHelpers = nil
	b.AntigravitySwarmParked = false
	b.AntigravityHelperHoldMS = 0
	b.AntigravityHelpersIdleMS = 0
}

func (b *paneHookBinding) trackAntigravityHelper(id string, ev agenthooks.EventRequest) {
	if id == "" || b.CurrentTurnEnded {
		return
	}
	if ev.AntigravityEvent == "PreInvocation" || ev.ToolName == "swarm_wait" && ev.AntigravityFailed {
		b.AntigravityParkedHelpers = removeAntigravityHelper(b.AntigravityParkedHelpers, id)
	} else if ev.ToolName == "swarm_wait" && (ev.AntigravityEvent == "PreToolUse" || ev.AntigravityEvent == "PostToolUse") {
		b.AntigravityParkedHelpers = appendBoundedStrings(b.AntigravityParkedHelpers, id, maxAntigravityCommandsPerPane)
	}
	if ev.AntigravityEvent == "Stop" && !ev.StopStillBusy {
		wasOpen := slices.Contains(b.AntigravityHelpers, id)
		b.AntigravityHelpers = removeAntigravityHelper(b.AntigravityHelpers, id)
		if ev.AntigravityFailed {
			b.AntigravityParkedHelpers = removeAntigravityHelper(b.AntigravityParkedHelpers, id)
		}
		if wasOpen && !b.AntigravitySwarmParked && len(b.AntigravityHelpers)+len(b.AntigravityParkedHelpers)+len(b.AntigravityCommands) == 0 {
			b.AntigravityHelpersIdleMS = time.Now().UnixMilli()
		}
		return
	}
	b.AntigravityHelpers = appendBoundedStrings(b.AntigravityHelpers, id, maxAntigravityCommandsPerPane)
	b.AntigravityHelpersIdleMS = 0
}

func removeAntigravityHelper(ids []string, id string) []string {
	return slices.DeleteFunc(ids, func(candidate string) bool { return candidate == id })
}

func (b *paneHookBinding) updateAntigravityParent(ev *agenthooks.EventRequest, tool string, nowMS int64) {
	if ev.AntigravityEvent == "PreInvocation" {
		b.AntigravitySwarmParked = false
	}
	if tool == "swarm_wait" && !b.CurrentTurnEnded && (ev.AntigravityEvent == "PreToolUse" || ev.AntigravityEvent == "PostToolUse") {
		b.AntigravitySwarmParked = !ev.AntigravityFailed
	}
	if ev.AntigravityEvent == "Stop" {
		if b.AntigravitySwarmParked && !ev.AntigravityFailed {
			ev.Kind = agenthooks.KindWorking
			ev.StopStillBusy = true
		}
		if ev.StopStillBusy && !b.CurrentTurnEnded && (b.AntigravitySubagentParent != "" || len(b.AntigravityHelpers) != 0) {
			b.AntigravityHelperHoldMS = nowMS
			return
		}
	}
	b.AntigravityHelperHoldMS = 0
	b.AntigravityHelpersIdleMS = 0
}

// OSC is a display-only verdict. It cannot retire a hook session or trigger a hook alert.
func (b *paneHookBinding) antigravityProgramDoneAt(raw string, nowMS int64) int64 {
	if b.AgentType != agenthooks.ProviderAntigravity || b.State != "working" || b.AntigravitySwarmParked ||
		b.AntigravityHelperHoldMS == 0 || b.AntigravityHelpersIdleMS == 0 ||
		len(b.AntigravityHelpers)+len(b.AntigravityParkedHelpers)+len(b.AntigravityCommands) != 0 {
		return 0
	}
	settleAt := max(b.AntigravityHelperHoldMS, b.AntigravityHelpersIdleMS) + antigravityParentWakeGrace.Milliseconds()
	if nowMS < settleAt {
		return 0
	}
	var report struct {
		State string `json:"state"`
		At    int64  `json:"programStateAt"`
	}
	if json.Unmarshal([]byte(raw), &report) != nil || report.State != "done" || report.At < b.LastPromptHookStartMS || report.At < b.StateStartedAtMS || report.At > nowMS {
		return 0
	}
	return max(settleAt, report.At)
}
