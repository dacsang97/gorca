package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// FieldVariant selects the visual frame of an Input or TextArea.
type FieldVariant int

const (
	FieldOutlined   FieldVariant = iota // Surface + 1px hairline border + focus ring
	FieldFilled                         // FillTertiary surface, borderless until focused
	FieldBorderless                     // Transparent surface (for embedded composer/commit cards)
)

// InputProps configures a single-line text input.
type InputProps struct {
	Variant     FieldVariant
	Size        theme.Size
	Placeholder string
	Label       string // Accessible label (important for keyboard & headless ui.Tester)
	Prefix      *ui.SVG
	Suffix      *ui.SVG
	Hotkey      string
	Clearable   bool
	Invalid     bool
	Disabled    bool
	Width       float32
	Grow        bool
}

// Input renders a styled text input and returns the inner TextInputBase element
// so callers can check .Changed(), .Submitted(), .Focused(), or call .Focus().
func Input(c *ui.Context, value *string, p theme.Palette, props InputProps) ui.Element {
	h, fontSz, padX, rad := inputMetrics(props.Size)
	root := ui.Row(c).MinHeight(h).PaddingX(padX).Gap(7).Radius(rad).
		AlignItems(ui.Center).Cursor(ui.CursorText).Transition(theme.FieldTransition)
	if props.Width > 0 {
		root.Width(props.Width)
	}
	if props.Grow {
		root.Grow(1).MinWidth(0)
	} else if props.Width == 0 {
		root.FillWidth()
	}
	if props.Disabled {
		root.Opacity(0.55).Cursor(ui.CursorNotAllowed)
	}

	var input ui.Element
	var cleared bool
	root.Children(func() {
		if props.Prefix != nil {
			ui.Icon(c, props.Prefix).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
		}
		input = ui.TextInputBase(c, value).
			Grow(1).MinWidth(0).FocusRing(false).
			FontSize(fontSz).TextColor(p.TextPrimary).
			Placeholder(props.Placeholder).PlaceholderColor(p.TextPlaceholder).
			Disabled(props.Disabled)
		if props.Label != "" {
			input.Label(props.Label)
		} else if props.Placeholder != "" {
			input.Label(props.Placeholder)
		}
		if props.Clearable && value != nil && *value != "" && !props.Disabled {
			clr := ActionIcon(c, icons.Close, p, ActionIconProps{
				BoxSize:   18,
				GlyphSize: 11,
				Title:     "Clear",
			})
			if clr.Clicked() {
				*value = ""
				cleared = true
			}
		} else if props.Hotkey != "" && (value == nil || *value == "") {
			Hotkey(c, props.Hotkey, true, p)
		}
		if props.Suffix != nil {
			ui.Icon(c, props.Suffix).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
		}
	})
	if cleared {
		input.SetChanged()
	}
	styleFieldContainer(root, p, props.Variant, props.Invalid, props.Disabled, input.Focused())
	return input
}

// TextAreaProps configures a multi-line rope-backed text area.
type TextAreaProps struct {
	Variant     FieldVariant
	Placeholder string
	Label       string
	Height      float32
	Invalid     bool
	Disabled    bool
}

// TextAreaBuffer renders a styled multi-line editor backed by a *ui.TextBuffer.
func TextAreaBuffer(c *ui.Context, buf *ui.TextBuffer, p theme.Palette, props TextAreaProps) ui.Element {
	h := props.Height
	if h <= 0 {
		h = 68
	}
	if props.Variant == FieldBorderless {
		ta := ui.TextAreaBuffer(c, buf).
			Placeholder(props.Placeholder).
			FillWidth().Height(h).
			Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).
			FontSize(theme.FontBase).TextColor(p.TextPrimary).
			Disabled(props.Disabled)
		if props.Label != "" {
			ta.Label(props.Label)
		}
		return ta
	}

	root := ui.Column(c).FillWidth().Radius(theme.RadiusMD).
		Transition(theme.FieldTransition)
	var ta ui.Element
	root.Children(func() {
		ta = ui.TextAreaBuffer(c, buf).
			Placeholder(props.Placeholder).
			FillWidth().Height(h).
			Background(ui.Transparent).Border(0, ui.Transparent).FocusRing(false).
			FontSize(theme.FontBase).TextColor(p.TextPrimary).
			Disabled(props.Disabled)
		if props.Label != "" {
			ta.Label(props.Label)
		}
	})
	styleFieldContainer(root, p, props.Variant, props.Invalid, props.Disabled, ta.Focused())
	return ta
}

func inputMetrics(s theme.Size) (height, fontSize, padX, radius float32) {
	switch s {
	case theme.SizeSM:
		return theme.ControlXS + 2, theme.FontSM, 8, theme.RadiusSM
	case theme.SizeLG:
		return theme.ControlLG, theme.FontMD, 12, theme.RadiusMD
	default:
		return theme.ControlMD + 2, theme.FontBase, 10, theme.RadiusMD
	}
}

func styleFieldContainer(root ui.Element, p theme.Palette, v FieldVariant, invalid, disabled, focused bool) {
	hovered := root.Hovered() && !focused && !disabled
	switch v {
	case FieldFilled:
		bg := p.FillTertiary
		if hovered {
			bg = p.FillSecondary
		}
		if focused {
			bg = p.BgSurface
		}
		root.Background(bg)
	case FieldBorderless:
		root.Background(ui.Transparent)
		return
	default:
		root.Background(p.BgSurface)
	}

	border := ui.Transparent
	if v == FieldOutlined || focused {
		border = p.Border
		if hovered {
			border = p.BorderStrong
		}
		if focused {
			border = p.BorderFocus
		}
	}
	if invalid {
		border = p.Danger
	}
	if border.A > 0 {
		root.Border(1, border)
	}
	if focused {
		ring := p.AccentSoft
		if invalid {
			ring = p.DangerSoft
		}
		root.Shadow(0, 0, 0, 2, ring)
	}
}

// Field wraps a form control with a visible top label and optional helper or error caption.
func Field(c *ui.Context, label, hint, errText string, p theme.Palette, control func()) {
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		if label != "" {
			ui.Text(c, label).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary)
		}
		control()
		if errText != "" {
			ui.Text(c, errText).FontSize(theme.FontXS).TextColor(p.Danger).Wrap().Pretty()
		} else if hint != "" {
			ui.Text(c, hint).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap().Pretty()
		}
	})
}

// SearchTrigger renders Herdr × Lobe's "Search or run…  ⌘K" command palette trigger pill.
func SearchTrigger(c *ui.Context, placeholder, hotkey string, leading ui.ImageSource, p theme.Palette) ui.Element {
	b := ui.ButtonBase(c).
		FillWidth().Height(30).PaddingX(9).Radius(theme.RadiusMD).
		Label(placeholder).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)

	bg := p.FillTertiary
	bdr := p.BorderSubtle
	txtCol := p.TextMuted
	if b.Pressed() {
		bg = p.Fill
		txtCol = p.TextPrimary
	} else if b.Hovered() || b.Focused() {
		bg = p.FillSecondary
		bdr = p.Border
		txtCol = p.TextSecondary
	}
	b.Background(bg).Border(1, bdr)

	b.Children(func() {
		ui.Row(c).Fill().Gap(7).AlignItems(ui.Center).Children(func() {
			if leading != nil {
				ui.Image(c, leading).Size(16, 16).Shrink(0)
			} else {
				ui.Icon(c, icons.Search).Size(13, 13).TextColor(txtCol).Shrink(0)
			}
			ui.Text(c, placeholder).FontSize(theme.FontSM).TextColor(txtCol).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
			if hotkey != "" {
				Hotkey(c, hotkey, true, p)
			}
		})
	})
	return b
}
