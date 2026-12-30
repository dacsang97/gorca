package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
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

// InputProps configures a single-line text input. Function fields are followed; nil is false.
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
	Invalid     func() bool
	Disabled    func() bool
	Width       float32
	Grow        bool
}

// Input renders a styled text input and returns its field, for OnSubmit, OnChange (the user's edits,
// clearing included), OnTextKey, Focused and Focus. Call the field's own methods before Element's.
func Input(value *ui.Signal[string], p theme.Palette, props InputProps) *ui.TextInputElement {
	h, fontSz, padX, rad := inputMetrics(props.Size)
	gap := theme.Space2
	if props.Variant == FieldSidebarSearch {
		h, fontSz, gap = theme.ControlForm, theme.FontBase, 7
	}
	disabled := func() bool { return rx.On(props.Disabled) }
	clearing := func() bool { return props.Clearable && value.Get() != "" && !disabled() }
	root := ui.Row().Style(style.Height(h), style.Padding(0, padX, 0, padX), style.Gap(gap), style.Radius(rad), style.Align(style.Center),
		style.Cursor(style.CursorText), theme.FieldTransition)
	if props.Disabled != nil {
		root.Style(style.When(disabled, style.Opacity(.5), style.Cursor(style.CursorNotAllowed)))
	}
	switch {
	case props.Width > 0:
		root.Style(style.Width(props.Width))
	case !props.Grow:
		root.Style(style.Width(style.Fill))
	}
	if props.Grow {
		root.Style(style.Grow(1), style.MinWidth(0))
	}
	if props.Clearable {
		root.Style(style.When(clearing, style.PaddingRight(6)))
	}

	adornment := style.Of(style.Width(16), style.Height(16), style.TextColor(p.TextMuted), style.NoShrink(true))
	var input *ui.TextInputElement
	root.Children(func() {
		if props.Prefix != nil {
			ui.Icon(props.Prefix).Style(adornment)
		}
		input = ui.TextInputBase(value).Placeholder(props.Placeholder)
		input.Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.FontSize(fontSz), style.TextColor(p.TextPrimary), style.PlaceholderColor(p.TextMuted)).
			FocusRing(false).Disabled(disabled).DimDisabled(false)
		if props.Label != "" {
			input.Label(props.Label)
		} else if props.Placeholder != "" {
			input.Label(props.Placeholder)
		}
		if props.Clearable {
			title := props.ClearLabel
			if title == "" {
				title = "Clear"
			}
			ui.Show(clearing, func() {
				ActionIcon(icons.Close, p, ActionIconProps{Size: theme.SizeSM, Title: title}).OnClick(func() {
					value.Set("")
					input.SetChanged()
					input.Focus()
				})
			})
		}
		if props.Hotkey != "" {
			ui.Show(func() bool { return !clearing() && !input.Focused() && value.Get() == "" }, func() { Hotkey(props.Hotkey, true, p) })
		}
		if props.Suffix != nil {
			ui.Icon(props.Suffix).Style(adornment)
		}
	})
	if props.AutoFocus && !ui.Untrack(disabled) {
		input.AutoFocus()
	}
	// A press beside the field, on its icon or padding, edits it too.
	root.OnPressInside(func() {
		if !ui.Untrack(disabled) && !ui.Untrack(input.Focused) {
			input.Focus()
		}
	})
	fieldContainer(root, p, props.Variant, props.Size, props.Invalid, input.Focused, inputRing(root, input.Element, props))
	return input
}

// Settings initially takes focus for typing. Only subsequent keyboard
// navigation should draw the full ring around the sidebar search field.
func inputRing(root, input ui.Element, props InputProps) func() bool {
	if props.Variant != FieldSidebarSearch {
		return input.Focused
	}
	quiet := ui.NewSignal(props.AutoFocus)
	focused := false
	input.OnFocus(func(on bool) {
		if focused && !on {
			quiet.Set(false)
		}
		focused = on
	})
	root.OnPressInside(func() { quiet.Set(true) })
	return func() bool { return input.FocusVisible() && !quiet.Get() }
}

// TextAreaProps configures a multi-line rope-backed text area.
type TextAreaProps struct {
	Variant     FieldVariant
	Placeholder string
	Label       string
	Height      float32
	Invalid     func() bool
	Disabled    func() bool
}

// TextAreaBuffer renders a styled multi-line editor backed by a *ui.TextBuffer.
func TextAreaBuffer(buf *ui.TextBuffer, p theme.Palette, props TextAreaProps) *ui.TextAreaElement {
	h := props.Height
	if h <= 0 {
		h = 64
	}
	ta := ui.TextAreaBufferBase(buf).Placeholder(props.Placeholder)
	ta.Style(style.PlaceholderColor(p.TextMuted), style.Width(style.Fill), style.Height(h), style.TextColor(p.TextPrimary)).FocusRing(false)
	if props.Disabled != nil {
		ta.Disabled(props.Disabled)
	}
	if props.Label != "" {
		ta.Label(props.Label)
	}
	if props.Variant == FieldBorderless {
		ta.Style(style.FontSize(theme.FontBase))
		return ta
	}
	ta.Style(style.Padding(8, 12), style.Radius(theme.RadiusMD), style.FontSize(theme.FontMD), theme.FieldTransition)
	fieldContainer(ta.Element, p, props.Variant, theme.SizeMD, props.Invalid, ta.Focused, ta.Focused)
	return ta
}

// InsertAltNewline complements the text area's native Shift+Enter in message fields.
func InsertAltNewline(field *ui.TextAreaElement, k ui.TextKey) bool {
	if k.Key != ui.KeyEnter || k.Mods&^ui.Shift != ui.Alt {
		return false
	}
	start, end := field.TextSelection()
	field.ReplaceText(start, end, "\n")
	return true
}

func inputMetrics(s theme.Size) (height, fontSize, padX, radius float32) {
	if s == theme.SizeSM {
		return theme.ControlSM, theme.FontSM, theme.Space2, theme.RadiusMD
	}
	return theme.ControlLG, theme.FontMD, theme.Space3, theme.RadiusMD
}

var invalidRing = style.LightDark(theme.Light.Danger.Alpha(.2), theme.Dark.Danger.Alpha(.4))

// fieldContainer draws a field's surface, border and focus ring.
func fieldContainer(root ui.Element, p theme.Palette, v FieldVariant, size theme.Size, invalid, focused, ring func() bool) {
	border := p.InputBorder
	switch v {
	case FieldBorderless:
		return
	case FieldFilled:
		border = style.Transparent
		root.Style(style.Background(p.FillTertiary), style.Hover(style.Background(p.FillSecondary)), style.When(focused, style.Background(p.BgSurface)))
	case FieldSidebarSearch:
		root.Style(style.Background(p.BgPanel.Alpha(.6)), controlShadow)
	default:
		if size == theme.SizeSM {
			border = p.Border
			root.Style(style.Background(p.InputBorder.Alpha(.5)))
		} else {
			root.Style(style.Background(p.BgInput), controlShadow)
		}
	}
	root.Style(style.BorderWidth(1), style.BorderColor(func() style.Color {
		switch {
		case rx.On(invalid):
			return p.Danger
		case focused() && ring():
			return p.BorderFocus
		case focused():
			return p.BorderFocus.Alpha(.7)
		default:
			return border
		}
	}), style.Dynamic(func() style.Attr {
		if !ring() {
			return style.Attr{}
		}
		col := p.BorderFocus.Alpha(.5)
		if rx.On(invalid) {
			col = invalidRing
		}
		return style.Shadow(style.BoxShadow{Spread: 3, Color: col})
	}))
}

// Field wraps a form control with a visible top label and optional helper or error caption.
// hint is fixed; errText, which may be nil, takes its place while it is not "".
func Field(label, hint string, errText func() string, p theme.Palette, control func()) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(theme.Space2)).Children(func() {
		if label != "" {
			ui.Text(label).Style(style.FontSize(theme.FontMD), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary))
		}
		control()
		showHint := func() {
			if hint != "" {
				ui.Text(hint).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.Pretty(true))
			}
		}
		if errText == nil {
			showHint()
			return
		}
		ui.Show(func() bool { return errText() != "" }, func() {
			ui.Text(errText).Style(style.FontSize(theme.FontSM), style.TextColor(p.Danger), style.Pretty(true))
		}, showHint)
	})
}

// SearchTrigger renders the "Search or run…  ⌘K" command palette trigger pill. leading, which may be
// nil, draws a 16 DIP mark in place of the search glyph.
func SearchTrigger(placeholder, hotkey string, leading func(), p theme.Palette) ui.Element {
	hover := style.Of(style.Background(p.FillSecondary), style.BorderColor(p.Border), style.TextColor(p.TextSecondary))
	b := ui.ButtonBase().Label(placeholder).
		Style(style.Width(style.Fill), style.Height(30), style.Padding(0, 9, 0, 9), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer),
			style.Background(p.FillTertiary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.TextColor(p.TextMuted), theme.ButtonTransition,
			style.Hover(hover), style.Focused(hover), style.Pressed(style.Background(p.Fill), style.BorderColor(p.BorderSubtle), style.TextColor(p.TextPrimary)))
	return b.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(7), style.Align(style.Center)).Children(func() {
			if leading != nil {
				leading()
			} else {
				ui.Icon(icons.Search).Style(style.Width(13), style.Height(13), style.NoShrink(true))
			}
			ui.Text(placeholder).Style(style.FontSize(theme.FontSM), style.SingleLine(true), style.Grow(1), style.MinWidth(0), style.Ellipsis("…"))
			if hotkey != "" {
				Hotkey(hotkey, true, p)
			}
		})
	})
}
