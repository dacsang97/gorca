package automations

import (
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
)

func runOutcomeVisual(status, errorCode string, p theme.Palette) (label string, dotCol, textCol style.Color) {
	switch status {
	case "completed":
		return "Succeeded", p.Success, p.TextPrimary
	case "pending":
		return "Queued", p.Info, p.TextPrimary
	case "dispatching":
		return "Starting", p.Info, p.TextPrimary
	case "dispatched":
		return "Running", p.Accent, p.TextPrimary
	case "dispatch_failed":
		switch errorCode {
		case "runCancelled":
			return "Cancelled", p.TextMuted, p.TextSecondary
		case "runTimedOut":
			return "Timed out", p.Danger, p.Danger
		case "runInterrupted":
			return "Interrupted", p.Danger, p.Danger
		default:
			return "Failed", p.Danger, p.Danger
		}
	case "skipped_precheck":
		return "Skipped", p.TextMuted, p.TextSecondary
	case "skipped_busy", "skipped_offline", "skipped_unavailable":
		return "Skipped", p.Warning, p.TextSecondary
	default:
		if status == "" {
			return "Never ran", p.BorderStrong, p.TextMuted
		}
		return status, p.TextMuted, p.TextSecondary
	}
}

func CanOpenRunSession(run orcarpc.AutomationRunItem) bool {
	if run.WorkspaceID == nil || strings.TrimSpace(*run.WorkspaceID) == "" {
		return false
	}
	if run.ChatSessionID != nil && strings.TrimSpace(*run.ChatSessionID) != "" {
		return true
	}
	if run.TerminalPtyID != nil && strings.TrimSpace(*run.TerminalPtyID) != "" {
		return true
	}
	if run.TerminalPaneKey != nil && strings.TrimSpace(*run.TerminalPaneKey) != "" {
		return true
	}
	if run.DispatchedAt != nil && *run.DispatchedAt > 0 {
		return true
	}
	if run.LaunchedAt != nil && *run.LaunchedAt > 0 {
		return true
	}
	return run.Status == "completed" || run.Status == "dispatched"
}

func RunSessionActionLabel(run orcarpc.AutomationRunItem, compact bool) string {
	if IsActiveRunStatus(run.Status) {
		if compact {
			return "Open"
		}
		return "Open Session"
	}
	if compact {
		return "Resume"
	}
	return "Resume Run"
}

func RunStatusBadge(status, errorCode string) (string, uikit.Tone) {
	switch status {
	case "completed":
		return "Succeeded", uikit.ToneSuccess
	case "pending":
		return "Queued", uikit.ToneInfo
	case "dispatching":
		return "Starting", uikit.ToneInfo
	case "dispatched":
		return "Running", uikit.ToneAccent
	case "dispatch_failed":
		switch errorCode {
		case "runCancelled":
			return "Cancelled", uikit.ToneNeutral
		case "runTimedOut":
			return "Timed out", uikit.ToneDanger
		case "runInterrupted":
			return "Interrupted", uikit.ToneDanger
		default:
			return "Failed", uikit.ToneDanger
		}
	case "skipped_precheck":
		return "Skipped (Precheck)", uikit.ToneNeutral
	case "skipped_busy":
		return "Skipped (Busy)", uikit.ToneWarning
	case "skipped_offline":
		return "Skipped (Offline)", uikit.ToneWarning
	case "skipped_unavailable":
		return "Skipped", uikit.ToneWarning
	default:
		if status == "" {
			return "Unknown", uikit.ToneNeutral
		}
		return status, uikit.ToneNeutral
	}
}

func FormatScheduleShort(rrule string) string {
	raw := strings.TrimSpace(rrule)
	if raw == "" {
		return "Unscheduled"
	}
	if len(raw) >= 5 && strings.EqualFold(raw[:5], "CRON:") {
		return "Cron " + strings.TrimSpace(raw[5:])
	}
	preset, hhmm, interval, weekday, custom := inferDraftScheduleFromRRule(raw)
	switch preset {
	case "daily":
		return "Daily at " + hhmm
	case "weekdays":
		return "Weekdays at " + hhmm
	case "hourly":
		if interval == "1" {
			return "Every hour"
		}
		return "Every " + interval + "h"
	case "weekly":
		return "Weekly · " + WeekdayShortLabel(weekday) + " " + hhmm
	default:
		if custom != "" && !strings.Contains(custom, "=") {
			return "Cron " + custom
		}
		return raw
	}
}

func FormatScheduleHuman(rrule, tz string) string {
	base := FormatScheduleShort(rrule)
	if base == "Unscheduled" || strings.TrimSpace(tz) == "" {
		return base
	}
	return base + " (" + tz + ")"
}

func FormatTimestampCompact(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	t := time.UnixMilli(ms).Local()
	now := time.Now()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return "Today " + t.Format("15:04")
	}
	return t.Format("Jan 02 15:04")
}

func FormatTimestampFull(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return time.UnixMilli(ms).Local().Format("2006-01-02 15:04:05")
}

func lookupMachineName(machines []MachineInfo, id string) string {
	if id == "" {
		return "This computer"
	}
	for _, m := range machines {
		if m.ID == id && m.Name != "" {
			return m.Name
		}
	}
	return id
}
