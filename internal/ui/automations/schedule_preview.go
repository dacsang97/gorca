package automations

import (
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver"
	"github.com/egoist/mygo/ui"
)

type scheduleForecast struct {
	runs      [5]time.Time
	problem   string
	ruleError bool
}

// Keep still-future occurrences. In particular, advancing by an hour/day of
// elapsed time would be wrong on both sides of a daylight-saving transition.
func (s draftSchedule) forecast(now time.Time, previous scheduleForecast) scheduleForecast {
	var result scheduleForecast
	if s.by != 0 {
		if s.by <= now.UnixMilli() {
			return scheduleForecast{problem: "Choose a future time within 365 days."}
		}
		result.runs[0] = time.UnixMilli(s.by).In(orcadserver.ResolveScheduleLocation(s.zone))
		return result
	}
	// Validate new input once per expression, never when rolling the window
	// forward. Stored rules use the daemon's more tolerant runtime parser.
	if s.custom && !s.unchanged && previous.runs[0].IsZero() {
		if _, err := orcadserver.ValidateAutomationScheduleInput(s.rule, s.anchor); err != nil {
			return scheduleForecast{problem: strings.TrimPrefix(err.Error(), "Invalid automation trigger: "), ruleError: true}
		}
	}
	after := now.UnixMilli()
	n := 0
	for _, at := range previous.runs {
		if at.After(now) {
			result.runs[n] = at
			after = at.UnixMilli()
			n++
		}
	}
	loc := orcadserver.ResolveScheduleLocation(s.zone)
	for ; n < len(result.runs); n++ {
		next, err := orcadserver.NextAutomationOccurrenceAfter(s.rule, s.anchor, after, s.zone)
		if err != nil {
			return scheduleForecast{problem: err.Error(), ruleError: true}
		}
		result.runs[n] = time.UnixMilli(next).In(loc)
		after = next
	}
	return result
}

// A forecast belongs to the mounted schedule, not the expanded list or an
// individual poll. Only a changed schedule or an elapsed run starts new work.
func watchSchedule(get func() draftSchedule) func() scheduleForecast {
	c := ui.Current()
	schedule := ui.NewMemo(get)
	var out *ui.Signal[scheduleForecast]
	var timer *time.Timer
	var generation int
	stop := func() {
		generation++
		if timer != nil {
			timer.Stop()
		}
	}
	ui.OnCleanup(stop)
	start := func(s draftSchedule) scheduleForecast {
		stop()
		if s.problem != "" || (s.rule == "" && s.by == 0) {
			return scheduleForecast{problem: s.problem, ruleError: s.custom && s.rule == ""}
		}
		id := generation
		var refresh func(scheduleForecast, time.Duration)
		refresh = func(previous scheduleForecast, delay time.Duration) {
			timer = time.AfterFunc(delay, func() {
				next := s.forecast(time.Now(), previous)
				c.Post(func() {
					if id != generation {
						return
					}
					if next.problem == "" {
						until := time.Until(next.runs[0])
						refresh(next, until)
						if until <= 0 { // A suspended window missed this occurrence.
							out.Set(scheduleForecast{})
							return
						}
					}
					out.Set(next)
				})
			})
		}
		// Free-form rules and cron calendar scans run off the UI thread.
		// Preset RRULEs have a bounded lookup (at most a week per row).
		if s.custom {
			refresh(scheduleForecast{}, 180*time.Millisecond)
			return scheduleForecast{}
		}
		if s.by == 0 && !strings.Contains(s.rule, "=") {
			refresh(scheduleForecast{}, 0)
			return scheduleForecast{}
		}
		initial := s.forecast(time.Now(), scheduleForecast{})
		if initial.problem == "" {
			refresh(initial, time.Until(initial.runs[0]))
		}
		return initial
	}
	out = ui.NewSignal(start(ui.Untrack(schedule.Get)))
	ui.Watch(schedule.Get, func(s, _ draftSchedule) { out.Set(start(s)) })
	return out.Get
}
