package uikit

import (
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SettingsTarget reveals the linked row after layout, including rows loaded asynchronously.
func SettingsTarget(row ui.Element, p theme.Palette, target func() bool) {
	c := ui.Current()
	lit := ui.NewSignal(ui.Untrack(target))
	row.Style(style.Background(func() style.Color {
		if lit.Get() {
			return p.Accent.Alpha(.16)
		}
		return style.Transparent
	}))
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stop)
	reveal := func() {
		cancel = c.After(0, func() {
			row.ScrollIntoView(ui.ScrollIntoViewOptions{})
			cancel = c.After(2*time.Second, func() { lit.Set(false) })
		})
	}
	if lit.Peek() {
		reveal()
	}
	ui.Watch(target, func(on, _ bool) {
		stop()
		lit.Set(on)
		if on {
			reveal()
		}
	})
}
