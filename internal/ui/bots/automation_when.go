package bots

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// AutomationTrigger is one event rule of an automation (`on`): where the event comes from, what
// it is, and the place it is limited to.
type AutomationTrigger struct {
	Source string
	Event  string
	Place  string
}

func parseAutomationTriggers(v any) []AutomationTrigger {
	list, _ := v.([]any)
	var out []AutomationTrigger
	for _, item := range list {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		t := AutomationTrigger{}
		t.Source, _ = m["source"].(string)
		t.Event, _ = m["event"].(string)
		for _, key := range []string{"in", "place", "repo"} {
			if s, _ := m[key].(string); s != "" {
				t.Place = s
				break
			}
		}
		if t.Source != "" {
			out = append(out, t)
		}
	}
	return out
}

var triggerEventText = map[string]map[string]string{
	"github": {
		"issue_opened": "When an issue is opened", "pr_opened": "When a pull request is opened",
		"pr_pushed": "On a push to a pull request", "pr_merged": "When a pull request merges",
		"comment": "On a GitHub comment", "review_comment": "On a review comment", "review": "On a pull request review",
		"mentioned": "When mentioned on GitHub", "review_requested": "When a review is requested",
		"assigned": "When assigned on GitHub", "ci_failed": "When a check fails", "issue_closed": "When an issue is closed",
		"labeled": "When a label is added",
	},
	"discord": {"mentioned": "When mentioned in Discord", "dm": "On a Discord direct message"},
	"webhook": {"call": "When the webhook is called"},
}

// TriggerText names an event rule in the owner's words, with its place.
func TriggerText(t AutomationTrigger) string {
	text := triggerEventText[t.Source][t.Event]
	if text == "" {
		text = "On " + t.Source + " " + strings.ReplaceAll(t.Event, "_", " ")
	}
	if t.Place != "" {
		text += " in " + t.Place
	}
	return text
}

// WhenLines is every way an automation starts: its schedule or one-time moment, then its events.
func WhenLines(a Automation) []string {
	var out []string
	switch {
	case a.OnceBy > 0:
		out = append(out, "Once, by "+time.UnixMilli(a.OnceBy).Format("Jan 2 15:04"))
	case a.DTStart >= eventOnlyDTStart:
		// An event-only automation carries a placeholder schedule that never fires.
	case a.RRule != "":
		out = append(out, DescribeRRule(a.RRule))
	}
	for _, t := range a.Triggers {
		out = append(out, TriggerText(t))
	}
	return out
}

// eventOnlyDTStart is the start (year 9999) of the placeholder schedule an event-only or wait
// automation carries; a rule starting that late never fires, so it is not shown as a schedule.
const eventOnlyDTStart = int64(253370764800000)

var weekdayNames = map[string]string{"MO": "Mon", "TU": "Tue", "WE": "Wed", "TH": "Thu", "FR": "Fri", "SA": "Sat", "SU": "Sun"}

// DescribeRRule reads the common recurrences (daily, weekly on days, hourly, monthly) in words and
// returns the rule itself when it is anything else, so a schedule is never hidden.
func DescribeRRule(rrule string) string {
	parts := map[string]string{}
	for _, kv := range strings.Split(strings.TrimPrefix(strings.TrimSpace(rrule), "RRULE:"), ";") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			parts[strings.ToUpper(k)] = v
		}
	}
	at := ""
	if h, err := strconv.Atoi(parts["BYHOUR"]); err == nil {
		m, _ := strconv.Atoi(parts["BYMINUTE"])
		at = fmt.Sprintf(" at %d:%02d", h, m)
	}
	interval := 1
	if n, err := strconv.Atoi(parts["INTERVAL"]); err == nil && n > 1 {
		interval = n
	}
	switch parts["FREQ"] {
	case "DAILY":
		if interval == 1 {
			return "Every day" + at
		}
		return fmt.Sprintf("Every %d days%s", interval, at)
	case "WEEKLY":
		if days := parts["BYDAY"]; days != "" {
			list := strings.Split(days, ",")
			if days == "MO,TU,WE,TH,FR" {
				return "Weekdays" + at
			}
			names := make([]string, 0, len(list))
			for _, d := range list {
				names = append(names, firstNonempty(weekdayNames[d], d))
			}
			return "Every " + strings.Join(names, ", ") + at
		}
		if interval == 1 {
			return "Every week" + at
		}
		return fmt.Sprintf("Every %d weeks%s", interval, at)
	case "HOURLY":
		if interval == 1 {
			return "Every hour"
		}
		return fmt.Sprintf("Every %d hours", interval)
	case "MONTHLY":
		return "Every month" + at
	}
	return rrule
}

// WontFireReason says why an automation's event rules cannot start it right now, or "". An event
// from a connector the bot does not have waits for the connector; nothing else is guessed.
func WontFireReason(d *Detail, a Automation) string {
	if d == nil || !a.Enabled {
		return ""
	}
	have := map[string]bool{}
	for _, c := range d.Connectors {
		if c.On {
			have[c.Kind] = true
		}
	}
	for _, h := range d.Hooks {
		if h.State != "" && h.State != "deleted" {
			have["webhook"], have["webhooks"] = true, true
		}
	}
	for _, t := range a.Triggers {
		kind := t.Source
		if kind == "webhook" {
			kind = "webhooks"
		}
		if d.TabLoaded(TabConnectors) && !have[kind] && !(kind == "webhooks" && have["webhook"]) {
			return "Won’t run: needs the " + connectorTitle(kind) + " connector"
		}
	}
	return ""
}
