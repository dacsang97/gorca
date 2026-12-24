package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ButtonVariant selects semantic emphasis level.
type ButtonVariant int

const (
	BtnDefault ButtonVariant = iota // Outlined surface button (secondary action)
	BtnPrimary                      // Monochrome high-contrast solid CTA (one primary per view)
	BtnFilled                       // Secondary action
	BtnGhost                        // Transparent toolbar/inline button, tinted on hover
	BtnDanger                       // Destructive confirmation or remove action
)

// ButtonProps configures a GOrca Button primitive. Function fields are followed; nil is false.
type ButtonProps struct {
	Variant ButtonVariant
	Size    theme.Size
	Icon    *ui.SVG
	// IconColored draws Icon with its own colors, as a brand mark needs.
	IconColored  bool
	TrailingIcon *ui.SVG
	// Detail follows the text in faint ink, as the option a choice runs
	// with; it keeps its width where the text gives way.
	Detail     func() string
	Hotkey     string
	Label      string // Accessible label override (defaults to visible text)
	Tooltip    string
	Disabled   func() bool
	Loading    func() bool
	Active     func() bool
	Block      bool
	AlignStart bool // Left-aligns label and pushes trailing icon/hotkey to the far edge (auto-enabled for ChevronDown dropdowns)
	Tabular    bool // Enables tabular numerals (tnum) for dynamic counts/timestamps
	Wrap       bool // Breaks a label wider than the button's container onto more lines
}

// Button renders a standardized, accessible button with complete rest/hover/focus/active/disabled/loading states.
// Its text is a string, or a function, signal or memo it follows.
func Button[S ui.StringValue](text S, p theme.Palette, props ButtonProps) ui.Element {
	return StyleButton(ui.ButtonBase(), text, p, props)
}

// StyleButton applies GOrca button styling onto an existing trigger element (e.g. a menu's).
func StyleButton[S ui.StringValue](b ui.Element, text S, p theme.Palette, props ButtonProps) ui.Element {
	h, padX, fontSz, iconSz, rad := buttonMetrics(props.Size)
	hasText := !emptyText(text)
	alignStart := props.AlignStart || (props.Block && props.TrailingIcon == icons.ChevronDown)

	if props.Label != "" {
		b.Label(props.Label)
	} else if hasText {
		b.Label(text)
	}
	if props.Tooltip != "" {
		b.Tooltip(props.Tooltip)
	}
	if props.Disabled != nil || props.Loading != nil {
		b.Disabled(func() bool { return rx.On(props.Disabled) || rx.On(props.Loading) })
	}

	b.Style(controlBase, style.Radius(rad), buttonLook(p, props.Variant))
	if props.Wrap {
		b.Style(style.MinHeight(h), style.MaxWidth(style.Percent(100)), style.PaddingY(theme.Space1))
	} else {
		b.Style(style.Height(h))
	}
	if props.Block {
		b.Style(style.Width(style.Fill))
	}
	if alignStart {
		b.Style(style.Justify(style.SpaceBetween))
	}
	iconPad := theme.Space3
	switch props.Size {
	case theme.SizeSM:
		iconPad = 6
	case theme.SizeForm:
		iconPad = 10
	case theme.SizeLG:
		iconPad = theme.Space4
	}
	switch {
	case !hasText:
		b.Style(style.Width(h))
	case props.Icon != nil || props.TrailingIcon != nil:
		b.Style(style.PaddingX(iconPad))
	case props.Loading != nil:
		b.Style(style.PaddingX(func() float32 {
			if props.Loading() {
				return iconPad
			}
			return padX
		}))
	default:
		b.Style(style.PaddingX(padX))
	}
	if props.Active != nil && props.Variant != BtnPrimary && props.Variant != BtnDanger {
		b.Style(style.When(props.Active, activeLook(p)))
	}

	mark := style.Of(style.Width(iconSz), style.Height(iconSz), style.NoShrink(true))
	leading := func() {
		switch {
		case props.Icon != nil && props.IconColored:
			ui.Image(props.Icon).Style(mark)
		case props.Icon != nil:
			ui.Icon(props.Icon).Style(mark)
		}
	}
	b.Children(func() {
		gap := theme.Space2
		switch props.Size {
		case theme.SizeSM:
			gap = theme.Space1
		case theme.SizeForm:
			gap = 6
		}
		row := ui.Row().Style(style.Gap(gap), style.Align(style.Center))
		if props.Wrap {
			row.Style(style.Shrink(1), style.MinWidth(0))
		}
		if alignStart {
			row.Style(style.Grow(1), style.MinWidth(0))
		} else {
			row.Style(style.Justify(style.Center))
		}
		row.Children(func() {
			if props.Loading != nil {
				ui.Show(props.Loading, func() { Spinner(iconSz, buttonInk(p, props.Variant)) }, leading)
			} else {
				leading()
			}
			if hasText {
				txt := ui.Text(text).Style(style.FontSize(fontSz), style.FontWeight(style.Weight(theme.WeightMedium)))
				if props.Wrap {
					txt.Style(style.Shrink(1), style.MinWidth(0))
				} else {
					txt.Style(style.SingleLine(true))
				}
				if props.Tabular {
					txt.Style(style.FontFeatures("tnum"))
				}
				if alignStart {
					txt.Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Ellipsis("…"))
				}
			}
			if props.Detail != nil {
				ui.Show(func() bool { return props.Detail() != "" }, func() {
					ui.Text(props.Detail).Style(style.FontSize(fontSz), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
				})
			}
			if props.Hotkey != "" {
				keys := p
				if props.Variant == BtnPrimary || props.Variant == BtnDanger {
					fg := buttonInk(p, props.Variant)
					keys.TextSecondary, keys.TextMuted = fg, fg
					keys.FillTertiary, keys.BorderSubtle = fg.Alpha(.08), fg.Alpha(.15)
				}
				Hotkey(props.Hotkey, true, keys)
			}
			if props.TrailingIcon != nil {
				ui.Icon(props.TrailingIcon).Style(mark)
			}
		})
	})
	return b
}

// emptyText reports a text that is the constant "": an icon-only control.
func emptyText[S ui.StringValue](text S) bool {
	v, ok := any(text).(string)
	return ok && v == ""
}

func buttonMetrics(s theme.Size) (height, padX, fontSize, iconSize, radius float32) {
	switch s {
	case theme.SizeSM:
		return theme.ControlXS, theme.Space2, theme.FontSM, 12, theme.RadiusMD
	case theme.SizeForm:
		return theme.ControlForm, theme.Space3, theme.FontMD, 16, theme.RadiusMD
	case theme.SizeLG:
		return theme.ButtonLG, theme.Space6, theme.FontMD, 16, theme.RadiusMD
	default:
		return theme.ControlLG, theme.Space4, theme.FontMD, 16, theme.RadiusMD
	}
}

var white = style.Hex("#ffffff")

func buttonInk(p theme.Palette, v ButtonVariant) style.Color {
	switch v {
	case BtnPrimary:
		return p.SolidText
	case BtnDanger:
		return white
	case BtnFilled:
		return p.SecondaryText
	default:
		return p.TextPrimary
	}
}

// buttonLooks are the colors of each variant in its states, made once for
// theme.Colors, the palette views use.
var buttonLooks = func() (looks [BtnDanger + 1]style.Attr) {
	p := theme.Colors
	d, l := theme.Dark, theme.Light
	pick := func(light, dark style.Color) style.Color { return style.LightDark(light, dark) }
	fill := func(rest, hover, pressed style.Color) style.Attr {
		return style.Of(style.Background(rest), style.Hover(style.Background(hover)), style.Pressed(style.Background(pressed)))
	}
	ink := func(v ButtonVariant) style.Attr { return style.TextColor(buttonInk(p, v)) }
	ghostInk := style.Of(style.Hover(style.TextColor(p.SecondaryText)), style.Pressed(style.TextColor(p.SecondaryText)))

	looks[BtnPrimary] = style.Of(fill(p.Solid, p.SolidHover, p.SolidActive), ink(BtnPrimary))
	looks[BtnFilled] = style.Of(fill(p.BgSurfaceAlt, p.BgSurfaceAlt.Alpha(.8), p.BgAccent), ink(BtnFilled))
	looks[BtnGhost] = style.Of(fill(style.Transparent, pick(l.BgAccent, d.BgAccent.Alpha(.5)), p.BgAccent), ink(BtnGhost), ghostInk)
	looks[BtnDanger] = style.Of(fill(pick(l.Danger, d.Danger.Alpha(.6)), p.Danger.Alpha(.9), p.Danger.Alpha(.9)), ink(BtnDanger),
		style.FocusVisible(style.Shadow(style.BoxShadow{Spread: 3, Color: pick(l.Danger.Alpha(.4), d.Danger.Alpha(.5))})))
	looks[BtnDefault] = style.Of(
		fill(pick(l.BgPanel, d.BgInput), pick(l.BgAccent, d.InputBorder.Alpha(.5)), pick(l.BgSidebarActive, d.InputBorder)),
		outline(pick(l.Border, d.InputBorder)),
		style.Hover(style.BorderColor(pick(l.TextMuted.Alpha(.35), d.InputBorder)), style.TextColor(pick(l.SecondaryText, d.TextPrimary))),
		style.Pressed(style.BorderColor(pick(l.BorderFocus, d.InputBorder)), style.TextColor(pick(l.SecondaryText, d.TextPrimary))),
		ink(BtnDefault))
	return looks
}()

func buttonLook(_ theme.Palette, v ButtonVariant) style.Attr { return buttonLooks[v] }

func activeLook(p theme.Palette) style.Attr {
	return style.Of(style.Background(p.BgAccent), style.TextColor(p.SecondaryText), style.BorderColor(style.Transparent),
		style.Hover(style.Background(p.BgAccent), style.TextColor(p.SecondaryText)), style.Pressed(style.Background(p.BgAccent)))
}

var controlShadow = style.Shadow(style.BoxShadow{Y: 1, Blur: 2, Color: style.RGBA(0, 0, 0, .05)})

// MyGo draws the keyboard ring. The one-pixel outline changes with it.
func outline(border style.Color) style.Attr {
	return style.Of(style.BorderWidth(1), style.BorderColor(border), controlShadow,
		style.FocusVisible(style.BorderColor(theme.Colors.BorderFocus)))
}
