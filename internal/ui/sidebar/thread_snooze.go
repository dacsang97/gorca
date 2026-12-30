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
	clock      *ui.Signal[time.Time]
	row        Thread
}

func newThreadSnoozeForm() threadSnoozeForm {
	return threadSnoozeForm{open: ui.NewSignal(false), day: ui.NewSignal(time.Time{}), month: ui.NewSignal(time.Time{}), clock: ui.NewSignal(time.Time{})}
}

func (f *threadSnoozeForm) show(row Thread) {
	next := threadMorning(time.Now(), false)
	f.row = row
	f.day.Set(next)
	f.month.Set(time.Date(next.Year(), next.Month(), 1, 0, 0, 0, 0, next.Location()))
	f.clock.Set(time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC))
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
	wake := func() time.Time { return threadWakeTime(f.day.Get(), f.clock.Get().Format("15:04"), time.Now()) }
	accept := func() {
		if at := ui.Untrack(wake); !at.IsZero() && f.open.Peek() {
			v.s.SnoozeThread(f.row, at)
			f.open.Set(false)
			v.s.Rev.Touch()
			saveOptions(v.cb)
		}
	}
	uikit.Modal(f.open, p, uikit.ModalProps{Width: 320, NoFooter: true, OnClose: func() { f.row = Thread{} }}, func() {
		ctx := ui.Current()
		window := ctx.Size()
		compact := func() bool { return window.Get().Height <= 460 }
		now := ui.NewSignal(time.Now())
		var cancel func()
		var tick func()
		tick = func() {
			now.Set(time.Now())
			cancel = ctx.After(30*time.Second, tick)
		}
		cancel = ctx.After(30*time.Second, tick)
		ui.OnCleanup(func() { cancel() })
		today := ui.NewMemo(func() time.Time {
			n := now.Get()
			return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, n.Location())
		})
		until := ui.NewMemo(func() time.Time { now.Get(); return wake() })
		ui.Column().Style(fillWidth, style.Gap(6), style.MarginTop(6), style.PaddingX(3)).Children(func() {
			ui.Text("Snooze until").Style(style.FontSize(theme.FontMD), weight(theme.WeightSemibold), style.TextColor(p.TextPrimary))
			ui.Text(theme.CleanDisplayText(f.row.Agent.Name)).Style(fillWidth, oneLine, style.FontSize(theme.FontBase), style.TextColor(p.TextMuted))
		})
		ui.Column().Style(fillWidth, style.Gap(4), style.When(compact, style.Gap(2))).Children(func() {
			ui.Row().Style(fillWidth, style.Align(style.Center), style.Height(32), style.MarginTop(4), style.MarginBottom(4), style.PaddingX(3), style.Gap(4)).Children(func() {
				ui.Text(func() string { return f.month.Get().Format("January 2006") }).Style(grow, style.FontSize(theme.FontMD), style.TextColor(p.TextPrimary))
				uikit.ActionIcon(icons.ChevronLeft, p, uikit.ActionIconProps{Title: "Previous month", Disabled: func() bool { return !f.month.Get().After(today.Get()) }}).OnClick(func() { f.month.Set(f.month.Peek().AddDate(0, -1, 0)) })
				uikit.ActionIcon(icons.ChevronRight, p, uikit.ActionIconProps{Title: "Next month"}).OnClick(func() { f.month.Set(f.month.Peek().AddDate(0, 1, 0)) })
			})
			ui.Row().Style(fillWidth, style.Height(32), style.When(compact, style.Height(20)), style.Align(style.Center)).Children(func() {
				for _, s := range []string{"S", "M", "T", "W", "T", "F", "S"} {
					ui.Text(s).Style(grow, style.Basis(0), style.TextAlign(style.Center), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
				}
			})
			focusDay := f.day.Peek().Day()
			ui.DynamicOn(f.month.Get, func(month time.Time) {
				start := month.AddDate(0, 0, -int(month.Weekday()))
				var cells [32]ui.Element
				initial := focusDay
				focusDay = 0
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
							past := func() bool { return day.Before(today.Get()) }
							ui.Row().Style(grow, style.Basis(0), centered).Children(func() {
								btn := ui.ButtonBase().Label(day.Format("2006-01-02")).Disabled(past).Selected(selected).Style(
									size(32, 32), style.When(compact, style.Height(24)), centered, style.Radius(theme.RadiusMD), pointer, hoverFill(p.BgHover),
									style.When(func() bool { return day.Equal(today.Get()) }, style.BorderColor(p.TextMuted.Alpha(.6)), style.BorderWidth(1)),
									style.When(selected, fill(p.Solid)), style.Checked(style.Background(p.Solid), style.TextColor(p.SolidText)))
								cells[day.Day()] = btn
								if initial == day.Day() {
									btn.AutoFocus()
								}
								btn.OnKey(func(ev ui.KeyEvent) bool {
									if ev.Mods != 0 {
										return false
									}
									var target time.Time
									switch ev.Key {
									case ui.KeyLeft:
										target = day.AddDate(0, 0, -1)
									case ui.KeyRight:
										target = day.AddDate(0, 0, 1)
									case ui.KeyUp:
										target = day.AddDate(0, 0, -7)
									case ui.KeyDown:
										target = day.AddDate(0, 0, 7)
									case ui.KeyHome:
										target = day.AddDate(0, 0, -int(day.Weekday()))
									case ui.KeyEnd:
										target = day.AddDate(0, 0, 6-int(day.Weekday()))
									case ui.KeyPageUp, ui.KeyPageDown:
										delta := 1
										if ev.Key == ui.KeyPageUp {
											delta = -1
										}
										first := month.AddDate(0, delta, 0)
										target = first.AddDate(0, 0, min(day.Day(), first.AddDate(0, 1, -1).Day())-1)
									default:
										return false
									}
									if target.Before(today.Peek()) {
										target = today.Peek()
									}
									if target.Month() != month.Month() {
										focusDay = target.Day()
										f.month.Set(target.AddDate(0, 0, 1-target.Day()))
									} else {
										cells[target.Day()].Focus()
									}
									return true
								}).OnClick(func() {
									f.day.Set(day)
									next := time.Now().Add(time.Hour)
									if day.Equal(today.Peek()) && ui.Untrack(wake).IsZero() && next.YearDay() == day.YearDay() {
										f.clock.Set(time.Date(2000, 1, 1, next.Hour(), 0, 0, 0, time.UTC))
									}
								}).Children(func() {
									ui.Text(strconv.Itoa(day.Day())).Style(style.FontSize(theme.FontMD), style.TextColor(p.TextPrimary), style.When(past, style.Opacity(.65)), style.When(selected, style.TextColor(p.SolidText)))
								})
							})
						}
					})
				}
			})
		})
		ui.Row().Style(fillWidth, style.Align(style.Center), style.PaddingX(3)).Children(func() {
			ui.Text("Time").Style(grow, style.TextColor(p.TextPrimary), style.FontSize(theme.FontBase), weight(theme.WeightMedium))
			ui.Row().Style(size(128, 32), style.Align(style.Center)).Children(func() {
				ui.TimeInput(f.clock).Label("Wake time").Style(fillWidth, style.Height(32)).OnShortcut(0, ui.KeyEnter, accept)
				ui.Icon(icons.Clock).Style(style.Position(style.Absolute), style.Top(9), style.Right(12), size(13, 13), style.TextColor(p.TextSecondary))
			})
		})
		uikit.Button(func() string {
			at := until.Get()
			if at.IsZero() {
				return "Pick a later time"
			}
			layout := "Mon, Jan 2, 3:04 PM"
			if at.YearDay() == today.Get().YearDay() && at.Year() == today.Get().Year() {
				layout = "3:04 PM"
			}
			return "Snooze until " + at.Format(layout)
		}, p, uikit.ButtonProps{Label: "Snooze", Block: true, Variant: uikit.BtnPrimary, Disabled: func() bool { return until.Get().IsZero() }}).Style(style.Height(32), style.Margin(4, 3, 4, 3)).OnClick(accept)
	})
}
