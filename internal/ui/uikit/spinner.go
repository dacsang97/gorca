package uikit

import (
	"math"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A spinner turns once a spinTurn.
const spinTurn = 900 * time.Millisecond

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
	var path ui.Path
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		if !turning.Peek() {
			p.Icon(icons.LoaderCircle, r, col)
			return
		}
		p.AnimationFrame()
		turn := float64(p.Now().UnixNano()%int64(spinTurn)) / float64(spinTurn)
		loaderArc(&path, r, float32(turn*2*math.Pi))
		p.StrokePath(&path, min(r.W, r.H)*2/24, col)
	})
	ui.Effect(func() {
		turning.Get()
		el.Repaint()
	})
	return el
}

// loaderArc lays LoaderCircle's 288° round-capped arc in r, turned by start
// radians clockwise around r's center. It is drawn as geometry rather than
// turning the icon's cached bitmap, which drifts off-center on a box that
// does not sit on whole pixels and blurs the strokes between angles.
func loaderArc(path *ui.Path, r ui.Rect, start float32) {
	const segments = 6
	const sweep = 288 * math.Pi / 180
	step := float32(sweep / segments)
	k := float32(4.0 / 3.0 * math.Tan(sweep/(4*segments)))
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	rad := min(r.W, r.H) * 9 / 24
	path.Reset()
	a := start
	x0, y0 := cx+rad*float32(math.Cos(float64(a))), cy+rad*float32(math.Sin(float64(a)))
	path.MoveTo(x0, y0)
	for range segments {
		a1 := a + step
		x1, y1 := cx+rad*float32(math.Cos(float64(a1))), cy+rad*float32(math.Sin(float64(a1)))
		c1x, c1y := x0-k*rad*float32(math.Sin(float64(a))), y0+k*rad*float32(math.Cos(float64(a)))
		c2x, c2y := x1+k*rad*float32(math.Sin(float64(a1))), y1-k*rad*float32(math.Cos(float64(a1)))
		path.CubeTo(c1x, c1y, c2x, c2y, x1, y1)
		x0, y0, a = x1, y1, a1
	}
}
