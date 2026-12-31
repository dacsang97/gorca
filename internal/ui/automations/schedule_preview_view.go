package automations

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (v *view) customScheduleFields(preview func() scheduleForecast) {
	d, p := &v.s.Editor, v.p
	expression := ui.NewMemo(func() string { return scheduleExpression(d.CustomSchedule.Get()) })
	cron := func() bool { return !strings.Contains(expression.Get(), "=") }
	v.field("Cron or RRULE", func() {
		uikit.Input(d.CustomSchedule, p, uikit.InputProps{
			Size: theme.SizeSM, Label: "Cron or RRULE", Placeholder: "0 9 * * 1-5", Disabled: d.Submitting.Get,
			Invalid: func() bool { return preview().ruleError },
		}).Key("ed-custom-sched").Style(tnum)
	})
	ui.Show(cron, func() {
		fields := ui.NewMemo(func() [5]string {
			var values [5]string
			if raw := expression.Get(); len(raw) <= orcadserver.AutomationCronExpressionMaxBytes {
				copy(values[:], strings.Fields(orcadserver.CanonicalAutomationSchedule(raw)))
			}
			return values
		})
		ui.Row().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
			for i, field := range [...]struct{ label, hint string }{
				{"Minute", "0–59"},
				{"Hour", "0–23"},
				{"Day", "1–31"},
				{"Month", "1–12 or JAN–DEC"},
				{"Weekday", "0–7 or SUN–SAT"},
			} {
				value := func() string { return firstNonEmptyStr(fields.Get()[i], "…") }
				ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Padding(4, 2), style.Gap(2),
					style.Radius(theme.RadiusXS), style.Background(p.FillTertiary), style.Align(style.Center)).
					Tooltip(func() string { return field.label + " (" + field.hint + "): " + value() }).Children(func() {
					ui.Text(field.label).Style(v.column, style.FontSize(theme.FontXS-1), style.MaxWidth(style.Percent(100)), ellipsis)
					ui.Text(value).Style(v.value, tnum, style.TextColor(p.TextPrimary), style.MaxWidth(style.Percent(100)), ellipsis)
				})
			}
		})
	}, func() {
		v.editorHint("RRULE supports hourly, daily and weekly schedules.")
	})
	ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Wrap(true), style.Align(style.Center)).Children(func() {
		ui.Text("Try").Style(v.column)
		for _, example := range []struct{ label, rule string }{
			{"Every 15m", "*/15 * * * *"}, {"Mon–Fri 9am", "0 9 * * 1-5"}, {"1st at noon", "0 12 1 * *"},
		} {
			uikit.Button(example.label, p, uikit.ButtonProps{
				Size: theme.SizeSM, Variant: uikit.BtnFilled, Tooltip: example.rule, Disabled: d.Submitting.Get,
			}).Style(style.PaddingX(6)).OnClick(func() { d.CustomSchedule.Set(example.rule) })
		}
	})
	ui.DynamicOn(func() scheduleNotice {
		result := preview()
		switch {
		case result.ruleError:
			return scheduleNotice{problem: result.problem}
		case result.problem != "": // Show timezone errors next to the timezone.
			return scheduleNotice{hidden: true}
		case result.runs[0].IsZero():
			return scheduleNotice{}
		case d.original != nil && d.originalRule == expression.Get():
			return scheduleNotice{valid: "Saved schedule · unchanged"}
		case cron():
			return scheduleNotice{valid: "Valid custom cron"}
		default:
			return scheduleNotice{valid: "Valid RRULE"}
		}
	}, v.scheduleStatus)
}

type scheduleNotice struct {
	valid, problem string
	hidden         bool
}

func (v *view) scheduleStatus(status scheduleNotice) {
	if status.hidden {
		return
	}
	p := v.p
	text, icon, ink, bg := "Checking schedule…", icons.Clock, p.TextMuted, p.FillTertiary
	if status.problem != "" {
		text, icon, ink, bg = status.problem, icons.TriangleAlert, p.Danger, p.DangerSoft
	} else if status.valid != "" {
		text, icon, ink = status.valid, icons.CircleCheck, p.Success
	}
	ui.Row().Style(style.Width(style.Fill), style.Padding(5, 7), style.Gap(6), style.Radius(theme.RadiusSM),
		style.Align(style.Center), style.Background(bg)).Children(func() {
		ui.Icon(icon).Style(style.Width(13), style.Height(13), style.NoShrink(true), style.TextColor(ink))
		if status.problem == "" {
			ink = p.TextSecondary
		}
		ui.Text(text).Style(style.Grow(1), style.MinWidth(0), style.FontSize(theme.FontXS+0.5), style.TextColor(ink))
	})
}

func (v *view) schedulePreview(preview func() scheduleForecast) {
	d := &v.s.Editor
	ui.Show(func() bool { return d.Preset.Get() == "once" }, func() {
		ui.DynamicOn(preview, func(result scheduleForecast) {
			if result.problem != "" {
				v.scheduleStatus(scheduleNotice{problem: result.problem})
			} else if at := result.runs[0]; !at.IsZero() {
				ui.Text("Once: "+at.Format("Mon, Jan 2 2006 · 15:04 MST")).Style(v.value, tnum)
			}
		})
	}, func() {
		v.upcomingRuns(preview, false, func() string {
			if !d.Enabled {
				return "Paused"
			}
			return ""
		})
	})
}

func (v *view) upcomingRuns(preview func() scheduleForecast, detail bool, inactive func() string) {
	p := v.p
	open := ui.NewSignal(detail)
	heading := func() string {
		if state := inactive(); state != "" {
			return state + " · Schedule preview"
		}
		return "Upcoming runs"
	}
	ui.Show(func() bool { return !preview().runs[0].IsZero() }, func() {
		label := func() string {
			if open.Get() {
				return heading()
			}
			prefix := "Next: "
			if state := inactive(); state != "" {
				prefix = state + " · "
			}
			return prefix + preview().runs[0].Format("Mon, Jan 2 2006 · 15:04 MST")
		}
		tint := style.Background(p.FillTertiary)
		ui.ButtonBase().Label(heading).Expanded(open).OnClick(func() { open.Set(!open.Peek()) }).
			Style(style.Width(style.Fill), style.Height(28), style.PaddingX(6), style.Radius(theme.RadiusXS), style.Cursor(style.CursorPointer),
				style.Hover(tint), style.Focused(tint), theme.ButtonTransition).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5)).Children(func() {
				uikit.Chevron(open.Get, 13, p.TextMuted)
				ui.Text(label).Style(v.value, style.FontSize(theme.FontSM), tnum, style.Grow(1), style.MinWidth(0), ellipsis).Tooltip(label)
			})
		})
		ui.Show(open, func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(5), style.Padding(6, 8), style.Radius(theme.RadiusSM), style.Background(p.FillQuaternary)).Children(func() {
				for i := range (scheduleForecast{}).runs {
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Text(func() string { return preview().runs[i].Format("Mon, Jan 2 2006") }).Style(v.value, tnum, style.Grow(1), style.MinWidth(0), ellipsis)
						ui.Text(func() string { return preview().runs[i].Format("15:04 MST") }).Style(v.value, tnum, style.NoShrink(true), style.TextColor(p.TextPrimary))
						ui.Text(func() string { return preview().runs[i].Format("-07:00") }).Style(v.note, tnum, style.NoShrink(true))
					})
				}
			})
		})
	}, func() {
		ui.DynamicOn(func() scheduleNotice {
			result := preview()
			if !detail && v.s.Editor.Preset.Get() == "custom" && (result.ruleError || result.problem == "") {
				return scheduleNotice{hidden: true} // Already beside the custom field.
			}
			return scheduleNotice{problem: result.problem}
		}, v.scheduleStatus)
	})
}
