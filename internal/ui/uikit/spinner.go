package uikit

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Braille frames step at 12 Hz (20 frames = 10 frames + 10 half-lit transitions).
const (
	brailleStep   = time.Second / 12
	brailleFrames = 2 * len(brailleMasks)
	pulsePeriod   = 1200 * time.Millisecond
)

// Bit n is dot n+1: 0-2 run down the left column, 3-5 down the right.
var brailleMasks = [...]uint8{0x0b, 0x19, 0x39, 0x38, 0x3c, 0x34, 0x26, 0x27, 0x07, 0x0f}

var animationsActive = ui.NewSignal(true)

// SetAnimationsActive controls whether continuous animations (e.g. Spinner) run. While false (window
// or app unfocused), spinners stand still and ask for no frames. Call it on the UI thread.
func SetAnimationsActive(active bool) { animationsActive.Set(active) }

// AnimationsActive reports whether continuous animations run, followed when read in a binding.
func AnimationsActive() bool { return animationsActive.Get() }

// Spinner renders Orca's moving braille-dots loader (or a pulsing dot on tiny <=8px badges).
// While the window is unfocused or ReduceMotion is set, it stands still with all dots lit.
// Only its own box paints again, and spinners share the clock so they step together.
func Spinner(size float32, col s.Color) ui.Element {
	c := ui.Current()
	el := ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true))
	var turning bool
	ui.Watch(func() bool { return animationsActive.Get() && !c.Preferences().ReduceMotion }, func(active, _ bool) {
		turning = active
		el.Repaint()
	})
	return el.Draw(func(p *ui.Painter, r ui.Rect) {
		side := min(r.W, r.H)
		if side <= 8 {
			drawPulseDot(p, r, side, col, turning)
			return
		}
		if !turning {
			drawBrailleDots(p, r, side, 0b111111, col)
			return
		}
		p.AnimationFrameRate(12)
		step := int((p.Now().UnixNano() / int64(brailleStep)) % int64(brailleFrames))
		idx := step / 2
		cur := brailleMasks[idx]
		if step%2 == 0 {
			drawBrailleDots(p, r, side, cur, col)
			return
		}
		next := brailleMasks[(idx+1)%len(brailleMasks)]
		drawBrailleDots(p, r, side, cur&next, col)
		drawBrailleDots(p, r, side, cur^next, col.Alpha(.5))
	})
}

func drawPulseDot(p *ui.Painter, r ui.Rect, side float32, col s.Color, turning bool) {
	if turning {
		p.AnimationFrameRate(12)
		phase := float64(p.Now().UnixNano()%int64(pulsePeriod)) / float64(pulsePeriod)
		alpha := 0.45 + 0.55*(0.5+0.5*math.Cos(phase*2*math.Pi))
		col = col.Alpha(float32(alpha))
	}
	dot := max(side*0.72, 2)
	p.Fill(ui.Rect{X: r.X + (r.W-dot)/2, Y: r.Y + (r.H-dot)/2, W: dot, H: dot}, col, dot/2)
}

// Geometry matches Orca's AgentWorkingBraille.tsx (12x12 box, 2x2 dots with 0.4 corner radius).
func drawBrailleDots(p *ui.Painter, r ui.Rect, side float32, mask uint8, col s.Color) {
	if mask == 0 {
		return
	}
	const (
		box      = 12.0
		dot      = 2.0
		corner   = 0.4
		rowPitch = 10.0 / 3.0
		top      = (box - (2*rowPitch + dot)) / 2
	)
	scale := side / box
	ox := r.X + (r.W-side)/2
	oy := r.Y + (r.H-side)/2
	d := dot * scale
	rad := corner * scale
	cols := [2]float32{3 * scale, 7 * scale}
	for b := range 6 {
		if mask&(1<<b) == 0 {
			continue
		}
		x := ox + cols[b/3]
		y := oy + (top+float32(b%3)*rowPitch)*scale
		p.Fill(ui.Rect{X: x, Y: y, W: d, H: d}, col, rad)
	}
}
