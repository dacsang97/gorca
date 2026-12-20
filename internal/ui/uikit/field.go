package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// FieldVariant selects the visual frame of an Input or TextArea.
type FieldVariant int

const (
	FieldOutlined      FieldVariant = iota // Surface + 1px hairline border + focus ring
	FieldFilled                            // FillTertiary surface, borderless until focused
	FieldBorderless                        // Transparent surface (for embedded composer/commit cards)
	FieldSidebarSearch                     // Settings navigation search
)

// InputProps configures a single-line text input.
type InputProps struct {
	Variant     FieldVariant
	Size        theme.Size
	Placeholder string
	Label       string // Accessible label (important for keyboard & headless ui.Tester)
	Prefix      *ui.SVG
	ClearLabel  string
	Suffix      *ui.SVG
	Hotkey      string
	Clearable   bool
	AutoFocus   bool
	Invalid     bool
	Disabled    bool
	Width       float32
	Grow        bool
}

// Input renders a styled text input and returns the inner TextInputBase element
// so callers can check .Changed(), .Submitted(), .Focused(), or call .Focus().
func Input(c *ui.Context, value *string, p theme.Palette, props InputProps) ui.Element {
	h, fontSz, padX, rad := inputMetrics(props.Size)
	gap := theme.Space2
	if props.Variant == FieldSidebarSearch {
		h, fontSz, gap = theme.ControlForm, theme.FontBase, 7
	}
	root := ui.Row(c).Height(h).PaddingX(padX).Gap(gap).Radius(rad).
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
		root.Opacity(.5).Cursor(ui.CursorNotAllowed)
	}

	var input ui.Element
	var cleared bool
	root.Children(func() {
		if props.Prefix != nil {
			ui.Icon(c, props.Prefix).Size(16, 16).TextColor(p.TextMuted).Shrink(0)
		}
		input = ui.TextInputBase(c, value).
			Grow(1).MinWidth(0).FillHeight().FocusRing(false).
			FontSize(fontSz).TextColor(p.TextPrimary).
			Placeholder(props.Placeholder).PlaceholderColor(p.TextMuted).
			Disabled(props.Disabled).DimDisabled(false)
		if props.Label != "" {
			input.Label(props.Label)
		} else if props.Placeholder != "" {
			input.Label(props.Placeholder)
		}
		if props.Clearable && value != nil && *value != "" && !props.Disabled {
			title := props.ClearLabel
			if title == "" {
				title = "Clear"
			}
			root.PaddingRight(6)
			clr := ActionIcon(c, icons.Close, p, ActionIconProps{Size: theme.SizeSM, Title: title})
			if clr.Clicked() {
				*value = ""
				cleared = true
			}
		} else if props.Hotkey != "" && !input.Focused() && (value == nil || *value == "") {
			Hotkey(c, props.Hotkey, true, p)
		}
		if props.Suffix != nil {
			ui.Icon(c, props.Suffix).Size(16, 16).TextColor(p.TextMuted).Shrink(0)
		}
	})
	if props.AutoFocus && !props.Disabled {
		input.AutoFocus()
	}
	if cleared {
		input.SetChanged()
	}
	if !props.Disabled && (cleared || (root.PressedInside() && !input.PressedInside())) {
		input.Focus()
	}
	styleFieldContainer(root, p, props.Variant, props.Size, props.Invalid, props.Disabled, input.Focused(), inputRing(root, input, props))
	return input
}

// Settings initially takes focus for typing. Only subsequent keyboard
// navigation should draw the full ring around the sidebar search field.
func inputRing(root, input ui.Element, props InputProps) bool {
	if props.Variant != FieldSidebarSearch {
		return input.Focused()
	}
	quiet := ui.Local(input, "quiet-focus", func() bool { return props.AutoFocus })
	if !input.Focused() {
		*quiet = false
	} else if root.PressedInside() {
		*quiet = true
	}
	return input.FocusVisible() && !*quiet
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
		h = 64
	}
	ta := ui.TextAreaBufferBase(c, buf).Placeholder(props.Placeholder).PlaceholderColor(p.TextMuted).
		FillWidth().Height(h).FocusRing(false).TextColor(p.TextPrimary).Disabled(props.Disabled)
	if props.Label != "" {
		ta.Label(props.Label)
	}
	if props.Variant == FieldBorderless {
		return ta.FontSize(theme.FontBase)
	}
	ta.Padding(8, 12).Radius(theme.RadiusMD).FontSize(theme.FontMD).Transition(theme.FieldTransition)
	styleFieldContainer(ta, p, props.Variant, theme.SizeMD, props.Invalid, props.Disabled, ta.Focused(), ta.Focused())
	return ta
}

func inputMetrics(s theme.Size) (height, fontSize, padX, radius float32) {
	if s == theme.SizeSM {
		return theme.ControlSM, theme.FontSM, theme.Space2, theme.RadiusMD
	}
	return theme.ControlLG, theme.FontMD, theme.Space3, theme.RadiusMD
}

func styleFieldContainer(root ui.Element, p theme.Palette, v FieldVariant, size theme.Size, invalid, disabled, focused, ring bool) {
	bg, border := p.BgInput, p.InputBorder
	switch v {
	case FieldBorderless:
		return
	case FieldFilled:
		bg, border = p.FillTertiary, ui.Transparent
		if focused {
			bg = p.BgSurface
		} else if root.Hovered() && !disabled {
			bg = p.FillSecondary
		}
	case FieldSidebarSearch:
		bg = p.BgPanel.Alpha(.6)
		controlShadow(root)
	default:
		if size == theme.SizeSM {
			border = p.Border
			bg = p.InputBorder.Alpha(.5)
		} else {
			controlShadow(root)
		}
	}
	if focused {
		border = p.BorderFocus
		if !ring {
			border = border.Alpha(.7)
		}
	}
	if invalid {
		border = p.Danger
	}
	root.Background(bg).Border(1, border)
	if ring {
		col := p.BorderFocus.Alpha(.5)
		if invalid {
			col = p.Danger.Alpha(.2)
			if p.IsDark {
				col = p.Danger.Alpha(.4)
			}
		}
		root.Shadow(0, 0, 0, 3, col)
	}
}

// Field wraps a form control with a visible top label and optional helper or error caption.
func Field(c *ui.Context, label, hint, errText string, p theme.Palette, control func()) {
	ui.Column(c).FillWidth().Gap(theme.Space2).Children(func() {
		if label != "" {
			ui.Text(c, label).FontSize(theme.FontMD).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
		}
		control()
		if errText != "" {
			ui.Text(c, errText).FontSize(theme.FontSM).TextColor(p.Danger).Wrap().Pretty()
		} else if hint != "" {
			ui.Text(c, hint).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap().Pretty()
		}
	})
}

// SearchTrigger renders the "Search or run…  ⌘K" command palette trigger pill.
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
