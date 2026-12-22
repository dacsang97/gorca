package automations

import (
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (v *view) outcomeWord(run func() orcarpc.AutomationRunItem) func() string {
	return func() string {
		r := run()
		word, _, _ := runOutcomeVisual(r.Status, r.ErrorCode, v.p)
		return word
	}
}

func (v *view) outcomeInk(run func() orcarpc.AutomationRunItem) func() style.Color {
	return func() style.Color {
		r := run()
		_, _, ink := runOutcomeVisual(r.Status, r.ErrorCode, v.p)
		return ink
	}
}

// outcomeMark draws a run's state: a spinner while it is active, else a dot.
func (v *view) outcomeMark(run func() orcarpc.AutomationRunItem, dot, spinner float32) {
	type mark struct {
		active bool
		color  style.Color
	}
	ui.DynamicOn(func() mark {
		r := run()
		_, color, _ := runOutcomeVisual(r.Status, r.ErrorCode, v.p)
		return mark{IsActiveRunStatus(r.Status), color}
	}, func(m mark) {
		if m.active {
			uikit.Spinner(spinner, m.color)
			return
		}
		ui.Box().Style(style.Width(dot), style.Height(dot), style.Radius(theme.RadiusPill), style.Background(m.color), style.NoShrink(true))
	})
}

func (v *view) runOutcome(run func() orcarpc.AutomationRunItem) {
	v.outcomeMark(run, 6, 11)
	ui.Text(v.outcomeWord(run)).Style(style.FontSize(theme.FontSM+0.5), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(v.outcomeInk(run)), style.SingleLine(true))
}

// orZero returns what get points to, or the zero value: a binding may read a
// run once more as the part showing it goes.
func orZero[T any](get func() *T) func() T {
	return func() T {
		if p := get(); p != nil {
			return *p
		}
		var zero T
		return zero
	}
}

func latestRun(row func() HostAutomationRow) func() orcarpc.AutomationRunItem {
	return orZero(func() *orcarpc.AutomationRunItem { return row().LatestRun })
}
