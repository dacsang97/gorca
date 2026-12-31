package automations

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Validate IANA names on clients without system tzdata.

	"github.com/dacsang97/gorca/internal/orcadserver"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (d *EditorDraft) hasEvents() bool {
	return d.isBot() && len(d.events.Get()) > 0
}

// Only a saved wait has a fixed trigger: its deadline and first event race
// for the same run. Recurring events can also have a schedule.
func (d *EditorDraft) fixedTrigger() bool {
	a := d.original
	if a == nil || a.Bot == nil {
		return false
	}
	once := bytes.TrimSpace(a.Once)
	return len(once) > 0 && string(once) != "null"
}

func (d *EditorDraft) savedTriggerLabel() string { return savedTriggerLabel(d.original) }

func savedTriggerLabel(a *orcarpc.AutomationItem) string {
	labels := make([]string, 0, len(a.On)+1)
	for _, event := range a.On {
		labels = append(labels, automationEventLabel(event))
	}
	var once *struct {
		By int64 `json:"by"`
	}
	if json.Unmarshal(a.Once, &once) == nil && once != nil {
		due := once.By
		if due == 0 {
			due = a.NextRunAt
		}
		what := "Once"
		if len(labels) > 0 {
			what = "Once, on the first event"
		}
		if due > 0 && due < eventOnlySentinelMS {
			when := time.UnixMilli(due).In(orcadserver.ResolveScheduleLocation(a.Timezone))
			if len(labels) > 0 {
				what += " or"
			}
			what += " at " + when.Format("Jan 2 2006, 15:04 MST")
		}
		labels = append(labels, what)
	}
	return firstNonEmptyStr(strings.Join(labels, " · "), "No recurring schedule")
}

func (d *EditorDraft) loadSchedule(raw string) {
	if d.fixedTrigger() {
		return
	}
	eventsOnly := d.original != nil && IsEventOnlyAutomation(*d.original)
	if eventsOnly {
		raw = "" // Seed new schedule controls, not the sentinel's midnight.
	}
	preset, hhmm, interval, weekday, custom := inferDraftScheduleFromRRule(raw)
	if eventsOnly {
		preset = "events"
	} else if strings.Contains(raw, "=") {
		// Only round-trip rules the controls can actually represent. In
		// particular, keep unsupported legacy clauses intact in Custom.
		rule, err := orcadserver.ParseAutomationSchedule(raw, true)
		switch {
		case err != nil || rule.IgnoredPart != "":
			preset, custom = "custom", raw
		case rule.Freq == "HOURLY":
			preset, interval, custom = "hourly", "1", ""
			d.HourlyMinute.Set(fmt.Sprintf("%02d", rule.ByMinute))
		default:
			hhmm = fmt.Sprintf("%02d:%02d", rule.ByHour, rule.ByMinute)
		}
	} else if fields := strings.Fields(raw); len(fields) == 5 && strings.HasPrefix(fields[1], "*/") &&
		fields[2] == "*" && fields[3] == "*" && fields[4] == "*" {
		// A cron step that resets at midnight isn't a uniform interval.
		n, intervalErr := strconv.Atoi(fields[1][2:])
		m, minuteErr := strconv.Atoi(fields[0])
		if intervalErr == nil && n >= 1 && 24%n == 0 && minuteErr == nil && m >= 0 && m < 60 {
			preset, interval, custom = "hourly", strconv.Itoa(n), ""
			d.HourlyMinute.Set(fmt.Sprintf("%02d", m))
		} else {
			preset, custom = "custom", raw
		}
	}
	d.Preset.Set(preset)
	d.TimeHHMM.Set(hhmm)
	d.IntervalHours.Set(interval)
	d.Weekday.Set(weekday)
	d.CustomSchedule.Set(custom)
	d.originalRule, _ = d.recurrence(preset)
}

func (d *EditorDraft) recurrence(preset string) (string, string) {
	switch preset {
	case "custom":
		raw := strings.TrimSpace(d.CustomSchedule.Get())
		if kind, body, ok := strings.Cut(raw, ":"); ok && (strings.EqualFold(kind, "cron") || strings.EqualFold(kind, "rrule")) {
			raw = strings.TrimSpace(body)
		}
		if raw == "" {
			return "", "Enter a 5-field cron expression or RRULE."
		}
		return raw, ""
	case "hourly":
		interval, err := strconv.Atoi(strings.TrimSpace(d.IntervalHours.Get()))
		if err != nil || interval < 1 || interval > 24 || 24%interval != 0 {
			return "", "Select an hourly interval that divides evenly into a day."
		}
		minute := strings.TrimSpace(d.HourlyMinute.Get())
		m, err := strconv.Atoi(minute)
		if err != nil || len(minute) > 2 || strings.ContainsAny(minute, "+-") || m > 59 {
			return "", "Minute must be between 00 and 59."
		}
		if interval == 1 {
			return fmt.Sprintf("FREQ=HOURLY;BYMINUTE=%d", m), ""
		}
		return fmt.Sprintf("%d */%d * * *", m, interval), ""
	case "daily", "weekdays", "weekly":
		clock, err := time.Parse("15:04", strings.TrimSpace(d.TimeHHMM.Get()))
		if err != nil {
			return "", "Time must be formatted as HH:MM (00:00–23:59)."
		}
		day := 0
		if preset == "weekly" {
			day = slices.Index([]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}, strings.ToUpper(d.Weekday.Get()))
			if day < 0 {
				return "", "Select a day of the week."
			}
		}
		rule, err := orcadserver.BuildAutomationRRule(preset, clock.Hour(), clock.Minute(), day)
		if err != nil {
			return "", err.Error()
		}
		return rule, ""
	default:
		return "", "Select a schedule."
	}
}

type draftSchedule struct {
	rule, zone, problem string
	by, anchor          int64
	unchanged, custom   bool
}

func (d *EditorDraft) schedule() draftSchedule {
	s := draftSchedule{zone: strings.TrimSpace(d.Timezone.Get()), custom: d.Preset.Get() == "custom"}
	if d.original == nil && s.zone == "" {
		s.zone = defaultIANATimezone()
	}
	if d.original != nil && !IsEventOnlyAutomation(*d.original) {
		s.anchor = d.original.DTStart
	}
	if d.Preset.Get() != "once" {
		s.rule, s.problem = d.recurrence(d.Preset.Get())
		s.unchanged = d.original != nil && s.rule == d.originalRule
		if s.problem != "" {
			return s
		}
	}
	loc, err := time.LoadLocation(s.zone)
	if s.zone == "" || s.zone == "Local" || err != nil {
		if d.original == nil || s.zone != d.originalTimezone {
			s.problem = fmt.Sprintf("Unknown time zone %q; use an IANA name like America/New_York.", s.zone)
		}
		return s
	}
	if d.Preset.Get() == "once" {
		if !d.isBot() || d.IsEdit.Get() {
			s.problem = "Create a new bot automation to run once."
			return s
		}
		const layout = "2006-01-02 15:04"
		due := strings.TrimSpace(d.OnceDate.Get()) + " " + strings.TrimSpace(d.TimeHHMM.Get())
		at, err := time.ParseInLocation(layout, due, loc)
		now := time.Now()
		switch {
		case err != nil || at.Format(layout) != due:
			s.problem = "Enter a valid date and time in this time zone (YYYY-MM-DD HH:MM)."
		case !at.After(now) || at.After(now.Add(365*24*time.Hour)):
			s.problem = "Choose a future time within 365 days."
		default:
			s.by = at.UnixMilli()
		}
	}
	return s
}

func (d *EditorDraft) writeSchedule(payload map[string]any) string {
	if d.fixedTrigger() {
		return ""
	}
	wasEventsOnly := d.original != nil && IsEventOnlyAutomation(*d.original)
	if d.Preset.Get() == "events" {
		if !d.hasEvents() {
			return "Choose a schedule or add an event first."
		}
		// A new bot without a schedule is event-only by default. On edit
		// the far-future anchor explicitly retires an existing schedule.
		if d.original != nil && !wasEventsOnly {
			payload["rrule"] = "FREQ=DAILY;BYHOUR=0;BYMINUTE=0"
			payload["dtstart"] = eventOnlySentinelMS
		}
		return ""
	}
	s := d.schedule()
	if s.problem != "" {
		return s.problem
	}
	baseline := d.originalTimezone
	if d.original == nil {
		baseline = defaultIANATimezone()
	}
	if d.original == nil || wasEventsOnly || s.zone != baseline {
		payload["timezone"] = s.zone
		if s.zone != baseline {
			payload["timezoneExplicit"] = true
		}
	}
	if s.by != 0 {
		payload["once"] = map[string]any{"by": s.by}
		return ""
	}
	if !s.unchanged {
		canonical, err := orcadserver.ValidateAutomationScheduleInput(s.rule, s.anchor)
		if err != nil {
			return err.Error()
		}
		payload["rrule"] = canonical
		if d.original != nil && d.original.Bot != nil {
			payload["dtstart"] = time.Now().UnixMilli()
		}
	}
	if grace := strings.TrimSpace(d.MissedRunGraceMinutes.Get()); grace != "" {
		mins, err := strconv.Atoi(grace)
		if err != nil || mins < 1 {
			return "Missed-run grace must be at least 1 minute."
		}
		if d.original == nil || (mins != d.original.MissedRunGraceMinutes && !(mins == 720 && d.original.MissedRunGraceMinutes == 0)) {
			payload["missedRunGraceMinutes"] = mins
		}
	}
	return ""
}

// Calculate the next occurrence with the host's own recurrence and DST rules.
// Keep the calendar scans off the rendering thread, even for impossible cron.
func (s draftSchedule) next() (string, bool) {
	if s.problem != "" {
		return s.problem, false
	}
	at := s.by
	if at == 0 {
		if s.custom && !s.unchanged {
			if _, err := orcadserver.ValidateAutomationScheduleInput(s.rule, s.anchor); err != nil {
				return err.Error(), false
			}
		}
		var err error
		at, err = orcadserver.NextAutomationOccurrenceAfter(s.rule, s.anchor, time.Now().UnixMilli(), s.zone)
		if err != nil {
			return err.Error(), false
		}
	}
	return time.UnixMilli(at).In(orcadserver.ResolveScheduleLocation(s.zone)).Format("Mon, Jan 2 2006 · 15:04 MST"), true
}

func (v *view) schedulePreview() {
	d, c := &v.s.Editor, ui.Current()
	ui.DynamicOn(d.schedule, func(s draftSchedule) {
		prefix := "Next: "
		if !d.Enabled {
			prefix = "Paused · "
		}
		look := style.Of(style.Width(style.Fill), style.FontSize(theme.FontXS+0.5), tnum, style.TextColor(v.p.TextSecondary))
		// Presets only need a bounded daily or weekly lookup. Debounce free
		// form expressions, which can require scanning years of dates.
		if !s.custom || s.problem != "" {
			label, ok := s.next()
			if ok {
				ui.Text(prefix + label).Style(look)
			} else {
				ui.Text(label).Style(look, style.TextColor(v.p.Danger))
			}
			return
		}
		text := ui.NewSignal("Checking schedule…")
		valid := ui.NewSignal(true)
		ui.Text(text.Get).Style(look, style.When(func() bool { return !valid.Get() }, style.TextColor(v.p.Danger)))
		gone := false
		timer := time.AfterFunc(180*time.Millisecond, func() {
			label, ok := s.next()
			if ok {
				label = prefix + label
			}
			c.Post(func() {
				if !gone {
					text.Set(label)
					valid.Set(ok)
				}
			})
		})
		ui.OnCleanup(func() {
			gone = true
			timer.Stop()
		})
	})
}
