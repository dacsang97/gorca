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
		if errorCode == "resultDeliveryFailed" {
			return "Reply failed", p.Warning, p.TextPrimary
		}
		if errorCode == "resultUnconfirmed" {
			return "Reply unconfirmed", p.Warning, p.TextPrimary
		}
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
	case "skipped_missed":
		return "Missed", p.Warning, p.TextSecondary
	case "skipped_needs_interactive_auth":
		return "Sign-in required", p.Warning, p.TextSecondary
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
		if errorCode == "resultDeliveryFailed" {
			return "Reply failed", uikit.ToneWarning
		}
		if errorCode == "resultUnconfirmed" {
			return "Reply unconfirmed", uikit.ToneWarning
		}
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
	case "skipped_missed":
		return "Missed", uikit.ToneWarning
	case "skipped_needs_interactive_auth":
		return "Sign-in required", uikit.ToneWarning
	default:
		if status == "" {
			return "Unknown", uikit.ToneNeutral
		}
		return status, uikit.ToneNeutral
	}
}

// eventOnlySentinelMS matches orcad's far-future dtstart/nextRunAt (year 9999)
// for automations started only by events (webhooks, GitHub, Discord).
const eventOnlySentinelMS int64 = 253370764800000

// IsEventOnlyAutomation reports whether a runs only when triggered by an event
// rather than a recurring schedule.
func IsEventOnlyAutomation(a orcarpc.AutomationItem) bool {
	if len(a.On) == 0 {
		return false
	}
	return a.DTStart >= eventOnlySentinelMS || strings.TrimSpace(a.RRule) == ""
}

func eventKindLabel(t orcarpc.AutomationEventTriggerWire) string {
	switch t.Source {
	case "webhook":
		return "When its webhook is called"
	case "github":
		switch t.Event {
		case "ci_failed":
			return "When CI fails"
		case "ci_passed":
			return "When CI passes"
		case "ci_finished":
			return "When CI finishes"
		case "pr_conflicted":
			return "When a pull request has conflicts"
		case "pr_ready":
			return "When a pull request is ready"
		case "pr_closed":
			return "When a pull request closes"
		case "issue_closed":
			return "When an issue closes"
		case "labeled":
			return "When a label is added"
		case "assigned":
			return "On assignment"
		case "review_requested":
			return "When a review is requested"
		case "issue_opened":
			return "When an issue is opened"
		case "pr_opened":
			return "When a pull request is opened"
		case "pr_pushed":
			return "On a push to a pull request"
		case "pr_merged":
			return "When a pull request merges"
		case "comment":
			return "On a GitHub comment"
		case "review_comment":
			return "On a review comment"
		case "review":
			return "On a pull request review"
		case "mentioned":
			return "When mentioned on GitHub"
		default:
			if t.Event != "" {
				return "GitHub · " + strings.ReplaceAll(t.Event, "_", " ")
			}
			return "On a GitHub event"
		}
	case "discord":
		switch t.Event {
		case "dm":
			return "On a Discord DM"
		case "mentioned":
			return "When mentioned on Discord"
		default:
			return "On a Discord event"
		}
	case "slack":
		return "On a Slack event"
	case "linear":
		return "On a Linear event"
	case "gmail":
		return "On a new email"
	case "calendar":
		return "Before a meeting starts"
	default:
		if t.Source != "" {
			return "On " + t.Source
		}
		return "On event"
	}
}

func automationNextRunEventLabel(a orcarpc.AutomationItem) string {
	if len(a.On) == 1 && a.On[0].Source == "webhook" {
		return "On webhook"
	}
	return "On event"
}

func FormatAutomationTriggerShort(a orcarpc.AutomationItem) string {
	if len(a.Once) > 0 && string(a.Once) != "null" {
		if len(a.On) > 0 {
			return "Once · " + automationNextRunEventLabel(a)
		}
		return "Once"
	}
	if IsEventOnlyAutomation(a) {
		if len(a.On) == 1 {
			return automationEventLabel(a.On[0])
		}
		labels := make([]string, 0, len(a.On))
		seen := make(map[string]bool, len(a.On))
		for _, t := range a.On {
			label := automationEventLabel(t)
			if !seen[label] {
				seen[label] = true
				labels = append(labels, label)
			}
		}
		return strings.Join(labels, " · ")
	}
	if len(a.On) != 0 {
		return FormatScheduleShort(a.RRule) + " + events"
	}
	return FormatScheduleShort(a.RRule)
}

func FormatAutomationTriggerHuman(a orcarpc.AutomationItem) string {
	if len(a.Once) > 0 && string(a.Once) != "null" {
		return savedTriggerLabel(&a)
	}
	if IsEventOnlyAutomation(a) {
		return FormatAutomationTriggerShort(a)
	}
	if len(a.On) != 0 {
		return FormatScheduleHuman(a.RRule, a.Timezone) + " · also on events"
	}
	return FormatScheduleHuman(a.RRule, a.Timezone)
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
