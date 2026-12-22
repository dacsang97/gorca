package theme

import (
	"time"

	"github.com/egoist/mygo/style"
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
	ButtonTransition = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: SoftEase}, Colors: true,
	})
	FieldTransition = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: EaseOut}, Colors: true, Shadow: true,
	})
	MenuItemTransition = ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: EaseOut}, Colors: true,
	})
	// PopupTransition scales a popup from its anchor as it opens and closes.
	PopupTransition = style.Of(ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: EaseOut}, Pose: true, Opacity: true,
		ExitDuration: 80 * time.Millisecond, ExitEase: ExitEase, Flip: true,
	}), style.Enter(style.Opacity(0), style.Scale(0.97), style.Y(-4)), style.Exit(style.Opacity(0), style.Scale(0.97), style.Y(-4)))
	// DialogTransition is a modal's.
	DialogTransition = style.Of(ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: DurMid, Ease: SoftEase}, Pose: true, Opacity: true,
		ExitDuration: DurFast, ExitEase: ExitEase,
	}), style.Enter(style.Opacity(0), style.Scale(0.97)), style.Exit(style.Opacity(0), style.Scale(0.98), style.Y(-4)))
)

// PressFeedback scales an element down a little while it is pressed.
var PressFeedback = style.Of(style.Pressed(style.Scale(0.96)),
	ui.Animate(&ui.Transition{Animation: PressAnim, Pose: true, Colors: true}))
