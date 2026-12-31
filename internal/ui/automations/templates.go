package automations

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type AutomationTemplate struct {
	ID                    string
	Category              string
	Name                  string
	Description           string
	ScheduleBadge         string
	Prompt                string
	Preset                string
	TimeHHMM              string
	IntervalHours         string
	Weekday               string
	MissedRunGraceMinutes string
}

func StarterTemplates() []AutomationTemplate {
	return []AutomationTemplate{
		{
			ID:                    "weekday-repo-audit",
			Category:              "REPO HEALTH",
			Name:                  "Weekday repo audit",
			Description:           "Scan dependencies, failing checks, and risky diffs before standup.",
			ScheduleBadge:         "Weekdays · 09:00",
			Prompt:                "Run a weekday repository health audit: check recent commits since yesterday, inspect failing tests or lint/type errors, review dependency or security risks, and write a concise actionable summary.",
			Preset:                "weekdays",
			TimeHHMM:              "09:00",
			MissedRunGraceMinutes: "720",
		},
		{
			ID:                    "release-readiness",
			Category:              "RELEASE PREP",
			Name:                  "Release readiness",
			Description:           "Verify build, migrations, changelog, and open blockers ahead of cut.",
			ScheduleBadge:         "Weekly · Fri 15:00",
			Prompt:                "Evaluate release readiness on the default branch: run the core verification suite, summarize user-facing changes since the last tag, flag any migration or breaking-change risks, and draft release notes.",
			Preset:                "weekly",
			TimeHHMM:              "15:00",
			Weekday:               "FR",
			MissedRunGraceMinutes: "1440",
		},
		{
			ID:                    "daily-change-review",
			Category:              "RECURRING REVIEW",
			Name:                  "Daily change review",
			Description:           "Summarize landed commits, regressions, and follow-up cleanup items.",
			ScheduleBadge:         "Daily · 18:00",
			Prompt:                "Review changes landed in the last 24 hours: highlight architectural shifts, potential edge cases or missing test coverage, and list concrete follow-up tasks ranked by impact.",
			Preset:                "daily",
			TimeHHMM:              "18:00",
			MissedRunGraceMinutes: "180",
		},
		{
			ID:                    "hourly-queue-check",
			Category:              "MAINTENANCE",
			Name:                  "Hourly queue check",
			Description:           "Poll CI or issue queues and run only when new work is waiting.",
			ScheduleBadge:         "Every 2h",
			Prompt:                "Check open CI failures or queued maintenance items in this workspace, diagnose any newly broken build or flaky test, and summarize findings with exact file references.",
			Preset:                "hourly",
			IntervalHours:         "2",
			MissedRunGraceMinutes: "30",
		},
	}
}

// ApplyTemplate replaces only the inputs named in the replacement dialog.
// The chosen host, workspace, session, launch settings and timezone stay put.
func ApplyTemplate(d *EditorDraft, tpl AutomationTemplate) {
	if d == nil || d.Submitting.Peek() {
		return
	}
	d.Name.Set(tpl.Name)
	d.PromptBuf.Peek().Set(tpl.Prompt)
	d.Preset.Set(tpl.Preset)
	d.CustomSchedule.Set("")
	if tpl.TimeHHMM != "" {
		d.TimeHHMM.Set(tpl.TimeHHMM)
	}
	if tpl.IntervalHours != "" {
		d.IntervalHours.Set(tpl.IntervalHours)
		d.HourlyMinute.Set("00")
	}
	if tpl.Weekday != "" {
		d.Weekday.Set(tpl.Weekday)
	}
	if tpl.MissedRunGraceMinutes != "" {
		d.MissedRunGraceMinutes.Set(tpl.MissedRunGraceMinutes)
	}
	d.TemplateMenuOpen.Set(false)
	d.ValidationErr.Set("")
}

func AgentDisplayName(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "antigravity", "agy":
		return "Antigravity"
	case "gemini":
		return "Gemini CLI"
	case "opencode":
		return "OpenCode"
	case "pi":
		return "Pi"
	case "omp":
		return "Oh My Pi"
	case "cursor":
		return "Cursor"
	default:
		if strings.TrimSpace(agentID) == "" {
			return "Claude Code"
		}
		return agentID
	}
}

func WeekdayLabel(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "MO":
		return "Monday"
	case "TU":
		return "Tuesday"
	case "WE":
		return "Wednesday"
	case "TH":
		return "Thursday"
	case "FR":
		return "Friday"
	case "SA":
		return "Saturday"
	case "SU":
		return "Sunday"
	default:
		return "Monday"
	}
}

func WeekdayShortLabel(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "MO":
		return "Mon"
	case "TU":
		return "Tue"
	case "WE":
		return "Wed"
	case "TH":
		return "Thu"
	case "FR":
		return "Fri"
	case "SA":
		return "Sat"
	case "SU":
		return "Sun"
	default:
		return code
	}
}

func MissedRunGraceLabel(minutes int) string {
	switch {
	case minutes <= 0:
		return "No grace"
	case minutes < 60:
		return fmt.Sprintf("%d min", minutes)
	case minutes == 60:
		return "1 hour"
	case minutes%60 == 0:
		return fmt.Sprintf("%d hours", minutes/60)
	default:
		return fmt.Sprintf("%d min", minutes)
	}
}

func MissedRunGraceOptionLabel(minutesStr string) string {
	v, err := strconv.Atoi(strings.TrimSpace(minutesStr))
	if err != nil || v <= 0 {
		return "12 hours"
	}
	switch v {
	case 15:
		return "15 minutes"
	case 30:
		return "30 minutes"
	case 60:
		return "1 hour"
	case 180:
		return "3 hours"
	case 720:
		return "12 hours"
	case 1440:
		return "24 hours"
	case 2880:
		return "48 hours"
	default:
		return MissedRunGraceLabel(v)
	}
}

func PrecheckTimeoutOptionLabel(secStr string) string {
	v, err := strconv.Atoi(strings.TrimSpace(secStr))
	if err != nil || v <= 0 {
		return "30 sec"
	}
	switch v {
	case 30:
		return "30 sec"
	case 60:
		return "1 min"
	case 120:
		return "2 min"
	case 300:
		return "5 min"
	case 600:
		return "10 min"
	default:
		return fmt.Sprintf("%ds", v)
	}
}

func FormatRelativeTime(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	target := time.UnixMilli(ms)
	diff := time.Until(target)
	future := diff > 0
	abs := diff
	if !future {
		abs = -diff
	}
	switch {
	case abs < 45*time.Second:
		if future {
			return "in <1m"
		}
		return "just now"
	case abs < time.Hour:
		mins := int(math.Round(abs.Minutes()))
		if mins < 1 {
			mins = 1
		}
		if future {
			return fmt.Sprintf("in %dm", mins)
		}
		return fmt.Sprintf("%dm ago", mins)
	case abs < 24*time.Hour:
		hrs := int(abs.Hours())
		mins := int(abs.Minutes()) % 60
		if future {
			if hrs < 6 && mins >= 10 {
				return fmt.Sprintf("in %dh %dm", hrs, mins)
			}
			return fmt.Sprintf("in %dh", max(1, hrs))
		}
		return fmt.Sprintf("%dh ago", max(1, hrs))
	case abs < 14*24*time.Hour:
		days := int(abs.Hours() / 24)
		if future {
			return fmt.Sprintf("in %dd", max(1, days))
		}
		return fmt.Sprintf("%dd ago", max(1, days))
	default:
		return FormatTimestampCompact(ms)
	}
}

func FormatTokenCount(n int64) string {
	switch {
	case n <= 0:
		return "0"
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	case n >= 1_000:
		return fmt.Sprintf("%.2fk", float64(n)/1_000)
	default:
		return strconv.FormatInt(n, 10)
	}
}

func FormatUSD(v float64) string {
	switch {
	case v <= 0:
		return "$0.00"
	case v < 0.01:
		return fmt.Sprintf("$%.4f", v)
	default:
		return fmt.Sprintf("$%.2f", v)
	}
}
