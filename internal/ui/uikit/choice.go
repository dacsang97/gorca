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

// Switch renders a Lobe-inspired spring pill switch with pressed thumb squish.
// Returns true in the frame the switch changes value.
func Switch(c *ui.Context, on *bool, p theme.Palette, props SwitchProps) bool {
	w, h, thumb, checkedX, pressCheckedX, pressW := float32(34), float32(20), float32(16), float32(14), float32(11), float32(19)
	if props.Size == theme.SizeSM {
		w, h, thumb, checkedX, pressCheckedX, pressW = 28, 16, 12, 12, 9, 15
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
				lblBtn.Opacity(0.5).Cursor(ui.CursorNotAllowed)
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
			Size(w, h).Padding(2).Radius(theme.RadiusPill).
			Disabled(props.Disabled).Transition(theme.FieldTransition)
		if props.Label != "" {
			track.Label(props.Label)
		} else {
			track.Label(stateWord)
		}
		if props.Disabled {
			track.Opacity(0.5).Cursor(ui.CursorNotAllowed)
		} else {
			track.Cursor(ui.CursorPointer)
		}

		hovered := track.Hovered() && !props.Disabled
		pressed := track.Pressed() && !props.Disabled

		bg := p.FillSecondary
		thumbBg := p.TextPrimary
		if !p.IsDark {
			thumbBg = ui.Hex("#ffffff")
		}
		switch {
		case *on && hovered:
			bg = p.SolidHover
			thumbBg = p.SolidText
		case *on:
			bg = p.Solid
			thumbBg = p.SolidText
		case hovered:
			bg = p.Fill
		}
		track.Background(bg)

		targetX, targetW := float32(0), thumb
		if pressed {
			targetW = pressW
		}
		if *on {
			targetX = checkedX
			if pressed {
				targetX = pressCheckedX
			}
		}

		track.Children(func() {
			knob := ui.Box(c).Height(thumb).Radius(thumb/2).Background(thumbBg).
				Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.20))
			knob.Width(knob.AnimateTo("w", targetW, theme.SwitchSpring))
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
		b.Opacity(0.5).Cursor(ui.CursorNotAllowed)
	} else {
		b.Cursor(ui.CursorPointer)
		if b.Hovered() || b.Focused() {
			b.Background(p.FillTertiary)
		}
	}

	b.Children(func() {
		ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
			box := ui.Row(c).Size(16, 16).Radius(theme.RadiusXS).Shrink(0).
				AlignItems(ui.Center).Justify(ui.Center).Transition(theme.ButtonTransition)
			if *checked {
				box.Background(p.Solid).Border(1, p.Solid)
				box.Children(func() {
					ui.Icon(c, icons.Check).Size(11, 11).TextColor(p.SolidText)
				})
			} else {
				box.Background(p.BgSurface).Border(1, p.BorderStrong)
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

// Stepper renders Herdr's unified "−  value  +" control with tabular numerals.
func Stepper(c *ui.Context, displayVal, decLabel, incLabel string, canDec, canInc bool, p theme.Palette) (decClicked, incClicked bool) {
	ui.Row(c).Height(28).Radius(7).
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
		ink = p.TextDisabled
		b.Opacity(0.45).Cursor(ui.CursorNotAllowed)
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
