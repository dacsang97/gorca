package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// SwitchProps configures a spring-animated Switch toggle.
type SwitchProps struct {
	Size      theme.Size
	Label     string // Accessible label
	ShowState bool   // Renders "On" / "Off" caption next to the pill track
	Disabled  bool
}

// Switch renders a pill switch.
// Returns true in the frame the switch changes value.
func Switch(c *ui.Context, on *bool, p theme.Palette, props SwitchProps) bool {
	w, h, thumb := float32(36), float32(20), float32(14)
	if props.Size == theme.SizeSM {
		w, h, thumb = 24, 14, 10
	}
	stateWord := "Off"
	if *on {
		stateWord = "On"
	}

	changed := false
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if props.ShowState {
			lblBtn := ui.ButtonBase(c).PaddingX(4).PaddingY(2).Radius(theme.RadiusXS).
				Label(stateWord).Disabled(props.Disabled).Cursor(ui.CursorPointer)
			if props.Disabled {
				lblBtn.Cursor(ui.CursorNotAllowed)
			}
			lblCol := p.TextMuted
			if *on {
				lblCol = p.TextSecondary
			}
			lblBtn.Children(func() {
				ui.Text(c, stateWord).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(lblCol).SingleLine()
			})
			if lblBtn.Clicked() && !props.Disabled {
				*on = !*on
				changed = true
			}
		}

		track := ui.SwitchBase(c, on).
			Size(w, h).Padding((h - thumb) / 2).Radius(theme.RadiusPill).
			Disabled(props.Disabled).Transition(theme.FieldTransition)
		if props.Label != "" {
			track.Label(props.Label)
		} else {
			track.Label(stateWord)
		}
		if props.Disabled {
			track.Cursor(ui.CursorNotAllowed)
		} else {
			track.Cursor(ui.CursorPointer)
		}

		bg := p.TextMuted.Alpha(.30)
		targetX := float32(0)
		if *on {
			bg = p.TextPrimary
			targetX = w - h
		}
		track.Background(bg)
		track.Children(func() {
			knob := ui.Box(c).Height(thumb).Radius(thumb/2).Background(p.BgPanel).
				Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.20))
			knob.Width(thumb)
			knob.Translate(knob.AnimateTo("x", targetX, theme.SwitchSpring), 0)
		})
		if track.Changed() {
			changed = true
		}
	})
	return changed
}

// Checkbox renders a crisp accessible vector checkbox + clickable label row.
func Checkbox(c *ui.Context, checked *bool, label string, disabled bool, p theme.Palette) bool {
	b := ui.ButtonBase(c).FillWidth().PaddingX(10).PaddingY(8).Radius(theme.RadiusMD).
		Role(ui.RoleCheckBox).Label(label).Checked(*checked).Disabled(disabled).Transition(theme.ButtonTransition)
	if disabled {
		b.Cursor(ui.CursorNotAllowed)
	} else {
		b.Cursor(ui.CursorPointer)
		if b.Hovered() || b.Focused() {
			b.Background(p.FillTertiary)
		}
	}

	b.Children(func() {
		ui.Row(c).FillWidth().Gap(theme.Space2).AlignItems(ui.Center).Children(func() {
			box := ui.Row(c).Size(16, 16).Radius(theme.RadiusXS).Shrink(0).
				AlignItems(ui.Center).Justify(ui.Center).Transition(theme.ButtonTransition)
			controlShadow(box)
			if *checked {
				box.Background(p.Solid).Border(1, p.Solid)
				box.Children(func() {
					ui.Icon(c, icons.Check).Size(14, 14).TextColor(p.SolidText)
				})
			} else {
				border := p.InputBorder
				if p.IsDark {
					border = p.TextMuted.Alpha(.6)
				}
				box.Background(p.BgPanel).Border(1, border)
			}
			ui.Text(c, label).FontSize(theme.FontSM).TextColor(p.TextPrimary).Grow(1).MinWidth(0).Wrap()
		})
	})

	if b.Clicked() && !disabled {
		*checked = !*checked
		return true
	}
	return false
}

// Stepper renders a "−  value  +" control with tabular numerals.
func Stepper(c *ui.Context, displayVal, decLabel, incLabel string, canDec, canInc bool, p theme.Palette) (decClicked, incClicked bool) {
	ui.Row(c).Height(theme.ControlSM).Radius(theme.RadiusMD).
		Background(p.BgElevated).Border(1, p.Border).Clip().AlignItems(ui.Center).Children(func() {
		decBtn := stepperCell(c, icons.Minus, decLabel, canDec, p)
		ui.Row(c).Width(54).FillHeight().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, displayVal).FontSize(13).
				FontFeatures("tnum").TextColor(p.TextPrimary).SingleLine()
		})
		incBtn := stepperCell(c, icons.Plus, incLabel, canInc, p)
		decClicked = decBtn.Clicked() && canDec
		incClicked = incBtn.Clicked() && canInc
	})
	return decClicked, incClicked
}

func stepperCell(c *ui.Context, glyph *ui.SVG, label string, enabled bool, p theme.Palette) ui.Element {
	b := ui.ButtonBase(c.Key(label)).Size(28, 28).
		AlignItems(ui.Center).Justify(ui.Center).
		Label(label).Tooltip(label).Disabled(!enabled).Transition(theme.ButtonTransition)
	ink := p.TextSecondary
	if !enabled {
		ink = p.TextSecondary
		b.Cursor(ui.CursorNotAllowed)
	} else {
		b.Cursor(ui.CursorPointer)
		if b.Pressed() {
			b.Background(p.FillSecondary)
			ink = p.TextPrimary
		} else if b.Hovered() || b.Focused() {
			b.Background(p.FillTertiary)
			ink = p.TextPrimary
		}
	}
	b.Children(func() {
		ui.Icon(c, glyph).Size(13, 13).TextColor(ink)
	})
	return b
}
