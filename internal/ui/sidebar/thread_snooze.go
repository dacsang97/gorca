package sidebar

import (
	"strconv"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type threadSnoozeForm struct {
	open       *ui.Signal[bool]
	day, month *ui.Signal[time.Time]
	clock      *ui.Signal[string]
	row        Thread
}

func newThreadSnoozeForm() threadSnoozeForm {
	return threadSnoozeForm{open: ui.NewSignal(false), day: ui.NewSignal(time.Time{}), month: ui.NewSignal(time.Time{}), clock: ui.NewSignal("")}
}

func (f *threadSnoozeForm) show(row Thread) {
	now := time.Now()
	next := time.Date(now.Year(), now.Month(), now.Day(), now.Hour()+1, 0, 0, 0, now.Location())
	if !next.After(now) {
		next = next.Add(time.Hour)
	}
	f.row = row
	f.day.Set(next)
	f.month.Set(time.Date(next.Year(), next.Month(), 1, 0, 0, 0, 0, next.Location()))
	f.clock.Set(next.Format("15:04"))
	f.open.Set(true)
}

func threadMorning(at time.Time, monday bool) time.Time {
	days := 1
	if monday {
		days = 7 - (int(at.Weekday())+6)%7
	}
	return time.Date(at.Year(), at.Month(), at.Day()+days, 9, 0, 0, 0, at.Location())
}

func threadSnoozeMenu(add func(string, func()), choose func(time.Time), custom func()) {
	for _, p := range []struct {
		label string
		delay time.Duration
	}{{"15 minutes", 15 * time.Minute}, {"1 hour", time.Hour}, {"3 hours", 3 * time.Hour}} {
		add(p.label, func() { choose(time.Now().Add(p.delay)) })
	}
	add("Tomorrow", func() { choose(threadMorning(time.Now(), false)) })
	if time.Now().Weekday() != time.Sunday {
		add("Next week", func() { choose(threadMorning(time.Now(), true)) })
	}
	add("Custom…", custom)
}

// A wall time may occur twice at a fall-back, or never during a spring-forward.
func threadWakeTime(day time.Time, clock string, now time.Time) time.Time {
	t, err := time.Parse("15:04", clock)
	if err != nil || len(clock) != 5 {
		return time.Time{}
	}
	y, m, d := day.Date()
	loc := day.Location()
	wake := time.Date(y, m, d, t.Hour(), t.Minute(), 0, 0, loc)
	_, before := wake.Add(-24 * time.Hour).Zone()
	_, after := wake.Add(24 * time.Hour).Zone()
	var earliest time.Time
	for _, offset := range []int{0, after - before, before - after} {
		candidate := wake.Add(time.Duration(offset) * time.Second)
		if candidate.After(now) && candidate.Year() == y && candidate.Month() == m && candidate.Day() == d && candidate.Hour() == t.Hour() && candidate.Minute() == t.Minute() && (earliest.IsZero() || candidate.Before(earliest)) {
			earliest = candidate
		}
		if before == after {
			break
		}
	}
	return earliest
}

func (v *view) threadSnoozeDialog() {
	f, p := &v.s.threadSnooze, v.p
	wake := func() time.Time { return threadWakeTime(f.day.Get(), f.clock.Get(), time.Now()) }
	accept := func() {
		if at := ui.Untrack(wake); !at.IsZero() && f.open.Peek() {
			v.s.SnoozeThread(f.row, at)
			f.open.Set(false)
			v.s.Rev.Touch()
			saveOptions(v.cb)
		}
	}
	uikit.Modal(f.open, p, uikit.ModalProps{Title: "Snooze thread", SubtitleFunc: func() string { return f.row.Agent.Name }, Width: 340, OkText: "Snooze", OkDisabled: func() bool { return wake().IsZero() }, OnOk: accept, OnClose: func() { f.row = Thread{} }}, func() {
		now := time.Now()
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		ui.Row().Style(fillWidth, style.Align(style.Center)).Children(func() {
			uikit.ActionIcon(icons.ChevronLeft, p, uikit.ActionIconProps{Title: "Previous month", Disabled: func() bool { return !f.month.Get().After(today) }}).OnClick(func() { f.month.Set(f.month.Peek().AddDate(0, -1, 0)) })
			ui.Text(func() string { return f.month.Get().Format("January 2006") }).Style(grow, style.TextAlign(style.Center), style.TextColor(p.TextPrimary), weight(theme.WeightSemibold))
			uikit.ActionIcon(icons.ChevronRight, p, uikit.ActionIconProps{Title: "Next month"}).OnClick(func() { f.month.Set(f.month.Peek().AddDate(0, 1, 0)) })
		})
		ui.Row().Style(fillWidth).Children(func() {
			for _, s := range []string{"Su", "Mo", "Tu", "We", "Th", "Fr", "Sa"} {
				ui.Text(s).Style(grow, style.Basis(0), style.TextAlign(style.Center), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
			}
		})
		ui.DynamicOn(f.month.Get, func(month time.Time) {
			start := month.AddDate(0, 0, -int(month.Weekday()))
			for week := range 6 {
				if start.AddDate(0, 0, week*7).After(month.AddDate(0, 1, -1)) {
					break
				}
				ui.Row().Style(fillWidth).Children(func() {
					for i := range 7 {
						day := start.AddDate(0, 0, week*7+i)
						if day.Month() != month.Month() {
							ui.Box().Style(grow, style.Basis(0))
							continue
						}
						selected := func() bool {
							picked := f.day.Get()
							return day.Year() == picked.Year() && day.YearDay() == picked.YearDay()
						}
						ui.ButtonBase().Label(day.Format("2006-01-02")).Disabled(day.Before(today)).Selected(selected).Style(grow, style.Basis(0), style.Height(30), centered, style.Radius(theme.RadiusSM), pointer, hoverFill(p.BgHover), chosen(selected, p)).OnClick(func() {
							f.day.Set(day)
							if day.Equal(today) && ui.Untrack(wake).IsZero() && time.Now().Hour() < 23 {
								f.clock.Set(time.Now().Add(time.Hour).Format("15:00"))
							}
						}).Children(func() {
							ui.Text(strconv.Itoa(day.Day())).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary), style.When(func() bool { return day.Before(today) }, style.Opacity(.35)))
						})
					}
				})
			}
		})
		uikit.Input(f.clock, p, uikit.InputProps{Label: "Wake time", Placeholder: "HH:MM", Prefix: icons.Clock}).OnSubmit(accept)
		ui.Text(func() string {
			at := wake()
			if at.IsZero() {
				return "Choose a valid time in the future."
			}
			return at.Format("Mon, Jan 2 · 15:04 MST")
		}).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
	})
}
