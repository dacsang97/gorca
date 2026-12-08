package theme

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// Timing classes (100/200/300ms product UI state-conveying motion).
const (
	DurFast = 120 * time.Millisecond
	DurMid  = 180 * time.Millisecond
	DurSlow = 240 * time.Millisecond
)

// Easing curves & springs adapted from lobe-mygo.
var (
	SoftEase  = ui.CubicBezier(0.32, 0.72, 0, 1)      // Apple/Lobe sheet & button curve
	EaseOut   = ui.CubicBezier(0.215, 0.61, 0.355, 1) // Inputs, menus, segmented indicator
	ExitEase  = ui.CubicBezier(0.4, 0, 1, 1)          // Snappy dismissal (~75% of enter)
	ToastEase = ui.CubicBezier(0.22, 1, 0.36, 1)

	SwitchSpring = ui.Animation{Spring: ui.SpringOptions{Stiffness: 360, Damping: 24, Mass: 1}}
	PressAnim    = ui.Animation{Duration: DurFast, Ease: EaseOut}
)

// Shared element transitions for interactive controls and overlays.
var (
	ButtonTransition = ui.ElementTransition{
		Duration: 150 * time.Millisecond,
		Ease:     SoftEase,
		Colors:   true,
	}

	FieldTransition = ui.ElementTransition{
		Duration: 150 * time.Millisecond,
		Ease:     EaseOut,
		Colors:   true,
		Shadows:  true,
	}

	MenuItemTransition = ui.ElementTransition{
		Duration: 120 * time.Millisecond,
		Ease:     EaseOut,
		Colors:   true,
	}

	PopupTransition = ui.ElementTransition{
		Duration:     150 * time.Millisecond,
		Ease:         EaseOut,
		ExitDuration: 80 * time.Millisecond,
		ExitEase:     ExitEase,
		Enter:        &ui.Motion{Scale: 0.97, Y: -4, Flip: true},
		Exit:         &ui.Motion{Scale: 0.97, Y: -4, Flip: true},
	}

	TooltipTransition = ui.ElementTransition{
		Duration:     140 * time.Millisecond,
		Ease:         EaseOut,
		ExitDuration: 80 * time.Millisecond,
		ExitEase:     ExitEase,
		Colors:       true,
		Enter:        &ui.Motion{Scale: 0.97, Y: -3, Flip: true},
		Exit:         &ui.Motion{Scale: 0.97, Y: -3, Flip: true},
	}

	ModalEnterAnim = ui.Animation{Duration: 200 * time.Millisecond, Ease: SoftEase}
	ModalExitAnim  = ui.Animation{Duration: 120 * time.Millisecond, Ease: ExitEase}
	BackdropAnim   = ui.Animation{Duration: 160 * time.Millisecond, Ease: SoftEase}
)

// PressFeedback animates only the visual scale and follows the latest press state.
func PressFeedback(c *ui.Context, e ui.Element, pressed, static bool) {
	if static || c.Preferences().ReduceMotion {
		return
	}
	target := float32(1)
	if pressed {
		target = 0.96
	}
	scale := e.AnimateTo("press-scale", target, PressAnim)
	if scale != 1 {
		e.Scale(scale, scale)
	}
}
