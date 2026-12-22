package uikit

import (
	"math"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A spinner turns once a spinTurn in spinSteps steps, as system spinners do.
const (
	spinTurn  = 900 * time.Millisecond
	spinSteps = 12
)

var animationsActive = ui.NewSignal(true)

// SetAnimationsActive controls whether continuous animations (e.g. Spinner) run. While false (window
// or app unfocused), spinners stand still and ask for no frames. Call it on the UI thread.
func SetAnimationsActive(active bool) { animationsActive.Set(active) }

// AnimationsActive reports whether continuous animations run, followed when read in a binding.
func AnimationsActive() bool { return animationsActive.Get() }

// Spinner renders a turning LoaderCircle, or a still one while the window is unfocused or the desktop
// asks for less motion. Only its own box paints again: no binding, layout or view code runs as it
// turns, and spinners share the clock, so they turn together and share frames.
func Spinner(size float32, col s.Color) ui.Element {
	c := ui.Current()
	turning := ui.NewMemo(func() bool { return animationsActive.Get() && !c.Preferences().ReduceMotion })
	el := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		if !turning.Peek() {
			p.Icon(icons.LoaderCircle, r, col)
			return
		}
		step := spinTurn / spinSteps
		into := time.Duration(p.Now().UnixNano()) % spinTurn
		p.RepaintAfter(step - into%step)
		angle := float32(math.Floor(float64(into)/float64(step))) * 360 / spinSteps
		p.Transform(ui.Rotation(angle).Around(r.X+r.W/2, r.Y+r.H/2), func() { p.Icon(icons.LoaderCircle, r, col) })
	})
	ui.Effect(func() {
		turning.Get()
		el.Repaint()
	})
	return el
}
