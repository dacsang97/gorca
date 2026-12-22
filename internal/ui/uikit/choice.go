package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SwitchProps configures a toggle switch.
type SwitchProps struct {
	Size      theme.Size
	Label     string // Accessible label
	ShowState bool   // Renders "On" / "Off" caption next to the pill track
	Disabled  func() bool
	OnChange  func(on bool) // Runs after the user flips the switch
}

// Switch renders a pill switch bound to on.
func Switch(on *ui.Signal[bool], p theme.Palette, props SwitchProps) ui.Element {
	w, h, thumb := float32(36), float32(20), float32(14)
	if props.Size == theme.SizeSM {
		w, h, thumb = 24, 14, 10
	}
	word := func() string {
		if on.Get() {
			return "On"
		}
		return "Off"
	}
	disabled := func() bool { return rx.On(props.Disabled) }
	changed := func() {
		if props.OnChange != nil {
			props.OnChange(on.Peek())
		}
	}
	pointer := s.Of(s.Cursor(s.CursorPointer), s.Disabled(s.Cursor(s.CursorNotAllowed)))

	return ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		if props.ShowState {
			ui.ButtonBase().Label(word).Disabled(disabled).
				Style(s.Padding(2, 4, 2, 4), s.Radius(theme.RadiusXS), pointer).
				OnClick(func() {
					on.Set(!on.Peek())
					changed()
				}).
				Children(func() {
					ui.Text(word).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.SingleLine(true),
						s.TextColor(func() s.Color {
							if on.Get() {
								return p.TextSecondary
							}
							return p.TextMuted
						}))
				})
		}

		track := ui.SwitchBase(on).Disabled(disabled).OnChange(changed).Style(s.Width(w), s.Height(h), s.Padding((h-thumb)/2),
			s.Radius(theme.RadiusPill), s.Background(p.TextMuted.Alpha(.30)), s.Checked(s.Background(p.TextPrimary)),
			pointer, theme.FieldTransition)
		if props.Label != "" {
			track.Label(props.Label)
		} else {
			track.Label(word)
		}
		track.Children(func() {
			ui.Box().Style(s.Width(thumb), s.Height(thumb), s.Radius(thumb/2), s.Background(p.BgPanel),
				s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(0, 0, 0, 0.20)}),
				s.X(func() float32 {
					if on.Get() {
						return w - h
					}
					return 0
				}),
				ui.Animate(&ui.Transition{Animation: theme.SwitchSpring, Pose: true}))
		})
	})
}

// Checkbox renders a crisp accessible vector checkbox + clickable label row. onChange, which may be
// nil, runs after the user toggles it.
func Checkbox[S ui.StringValue](checked *ui.Signal[bool], label S, disabled func() bool, p theme.Palette, onChange func(on bool)) ui.Element {
	b := ui.ButtonBase().Role(ui.RoleCheckBox).Label(label).Checked(checked).
		Style(s.Width(s.Fill), s.Padding(8, 10, 8, 10), s.Radius(theme.RadiusMD), theme.ButtonTransition,
			s.Cursor(s.CursorPointer), s.Hover(s.Background(p.FillTertiary)), s.Focused(s.Background(p.FillTertiary)),
			s.Disabled(s.Cursor(s.CursorNotAllowed), s.Background(s.Transparent)))
	if disabled != nil {
		b.Disabled(disabled)
	}
	b.OnClick(func() {
		checked.Set(!checked.Peek())
		if onChange != nil {
			onChange(checked.Peek())
		}
	})
	return b.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space2), s.Align(s.Center)).Children(func() {
			CheckMark(checked.Get, p)
			ui.Text(label).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary), s.Grow(1), s.MinWidth(0))
		})
	})
}

var checkBorder = s.LightDark(theme.Light.InputBorder, theme.Dark.TextMuted.Alpha(.6))

// CheckMark draws the box of a checkbox, for rows that are checkboxes themselves.
func CheckMark(checked func() bool, p theme.Palette) ui.Element {
	return ui.Row().Style(s.Width(16), s.Height(16), s.Radius(theme.RadiusXS), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		s.Background(p.BgPanel), s.BorderWidth(1), s.BorderColor(checkBorder), controlShadow, theme.ButtonTransition,
		s.When(checked, s.Background(p.Solid), s.BorderColor(p.Solid)),
	).Children(func() {
		ui.Show(checked, func() {
			ui.Icon(icons.Check).Style(s.Width(14), s.Height(14), s.TextColor(p.SolidText))
		})
	})
}

// StepperProps configures a Stepper. Nil conditions are true.
type StepperProps struct {
	DecLabel, IncLabel string
	CanDec, CanInc     func() bool
	OnDec, OnInc       func()
}

// Stepper renders a "−  value  +" control with tabular numerals.
func Stepper(displayVal func() string, p theme.Palette, props StepperProps) ui.Element {
	return ui.Row().Style(s.Height(theme.ControlSM), s.Radius(theme.RadiusMD), s.Background(p.BgElevated), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip), s.Align(s.Center)).Children(func() {
		stepperCell(icons.Minus, props.DecLabel, props.CanDec, p, props.OnDec)
		ui.Row().Style(s.Width(54), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(displayVal).Style(s.FontSize(13), s.FontFeatures("tnum"), s.TextColor(p.TextPrimary), s.SingleLine(true))
		})
		stepperCell(icons.Plus, props.IncLabel, props.CanInc, p, props.OnInc)
	})
}

func stepperCell(glyph *ui.SVG, label string, enabled func() bool, p theme.Palette, onClick func()) {
	b := ui.ButtonBase().Label(label).Tooltip(label).Style(s.Width(28), s.Height(28), controlBase, s.TextColor(p.TextSecondary),
		s.Hover(s.Background(p.FillTertiary), s.TextColor(p.TextPrimary)),
		s.Focused(s.Background(p.FillTertiary), s.TextColor(p.TextPrimary)),
		s.Pressed(s.Background(p.FillSecondary), s.TextColor(p.TextPrimary)))
	if enabled != nil {
		b.Disabled(rx.Not(enabled))
	}
	if onClick != nil {
		b.OnClick(onClick)
	}
	b.Children(func() { ui.Icon(glyph).Style(s.Width(13), s.Height(13)) })
}
