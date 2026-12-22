package uikit

import (
	"strconv"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// IconVariant selects the resting surface of an ActionIcon.
type IconVariant int

const (
	IconBorderless IconVariant = iota // Transparent at rest, alpha fill on hover
	IconFilled                        // Secondary surface at rest
	IconOutlined                      // Surface + 1px hairline border
)

// ActionIconProps configures an icon-only button with mandatory accessible label & progressive ink brightening.
// Function fields are followed; nil is false, or none.
type ActionIconProps struct {
	Variant      IconVariant
	Size         theme.Size
	BoxSize      float32        // Optional explicit square box size in DIPs (overrides Size)
	GlyphSize    float32        // Optional explicit glyph size in DIPs
	Title        string         // Accessible label & tooltip text
	TitleFunc    func() string  // Title that changes, in place of Title
	Tooltip      string         // Optional distinct tooltip text (defaults to Title)
	TooltipRight bool           // Places tooltip to the right of the anchor (ideal for narrow left rails)
	Glyph        func() *ui.SVG // Glyph that changes, in place of the svg argument
	Active       func() bool
	Danger       bool
	Disabled     func() bool
	BadgeCount   func() int         // Optional numeric count pill next to glyph
	Dot          func() style.Color // Optional 6px status dot in top-right corner
}

// ActionIcon renders a square icon button, or a pill while BadgeCount is above zero.
func ActionIcon(svg *ui.SVG, p theme.Palette, props ActionIconProps) ui.Element {
	return StyleActionIcon(ui.ButtonBase(), svg, p, props)
}

// StyleActionIcon applies ActionIcon styling onto an existing trigger element (e.g. a menu's).
func StyleActionIcon(b ui.Element, svg *ui.SVG, p theme.Palette, props ActionIconProps) ui.Element {
	box, glyph, rad := actionIconMetrics(props.Size)
	if props.BoxSize > 0 {
		box, rad = props.BoxSize, theme.RadiusSM
		if box <= 24 {
			rad = theme.RadiusXS
		}
	}
	if props.GlyphSize > 0 {
		glyph = props.GlyphSize
	}

	if props.TitleFunc != nil {
		b.Label(props.TitleFunc)
	} else if props.Title != "" {
		b.Label(props.Title)
	}
	switch {
	case props.Tooltip != "":
		b.Tooltip(props.Tooltip)
	case props.TitleFunc != nil:
		b.Tooltip(props.TitleFunc)
	case props.Title != "":
		b.Tooltip(props.Title)
	}
	if props.TooltipRight {
		b.TooltipPlacement(ui.Placement{Side: ui.SideRight, Align: style.Center, Offset: 6})
	}
	if props.Disabled != nil {
		b.Disabled(props.Disabled)
	}

	variant := BtnGhost
	switch props.Variant {
	case IconFilled:
		variant = BtnFilled
	case IconOutlined:
		variant = BtnDefault
	}
	ink, inkHover, inkPressed := p.TextMuted, p.TextSecondary, p.TextPrimary
	if props.Danger {
		ink, inkHover, inkPressed = p.Danger.Alpha(.75), p.Danger, p.Danger
	}
	b.Style(controlBase, style.Height(box), style.NoShrink(true), style.Radius(rad),
		buttonLook(p, variant),
		style.TextColor(ink), style.Hover(style.TextColor(inkHover)), style.Pressed(style.TextColor(inkPressed)),
		style.Disabled(style.TextColor(p.TextMuted)))
	if props.Active != nil {
		active := style.Of(activeLook(p), style.TextColor(p.TextPrimary), style.Hover(style.TextColor(p.TextPrimary)))
		b.Style(style.When(props.Active, active))
	}

	icon := func() {
		look := style.Of(style.Width(glyph), style.Height(glyph), style.NoShrink(true))
		if props.Glyph != nil {
			ui.Icon(props.Glyph).Style(look)
		} else {
			ui.Icon(svg).Style(look)
		}
	}
	if props.BadgeCount == nil {
		b.Style(style.Width(box))
	} else {
		b.Style(style.Dynamic(func() style.Attr {
			if props.BadgeCount() > 0 {
				return style.Of(style.MinWidth(box), style.PaddingX(6))
			}
			return style.Width(box)
		}))
	}
	b.Children(func() {
		ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
			icon()
			if props.BadgeCount != nil {
				ui.Show(func() bool { return props.BadgeCount() > 0 }, func() {
					ui.Text(func() string { return strconv.Itoa(props.BadgeCount()) }).
						Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightSemibold)), style.FontFeatures("tnum"), style.SingleLine(true))
				})
			}
		})
		if props.Dot != nil {
			ui.Show(func() bool { return props.Dot().A > 0 }, func() {
				ui.Box().Style(style.Position(style.Absolute), style.Top(4), style.Right(4), style.Width(6), style.Height(6), style.Radius(theme.RadiusPill), style.Background(props.Dot))
			})
		}
	})
	return b
}

// controlBase is the layout, transition and cursor every button shares.
var controlBase = style.Of(style.Align(style.Center), style.Justify(style.Center),
	style.Cursor(style.CursorPointer), style.Disabled(style.Cursor(style.CursorNotAllowed)), theme.ButtonTransition)

func actionIconMetrics(s theme.Size) (box, glyph, radius float32) {
	switch s {
	case theme.SizeSM:
		return theme.ControlXS, 12, theme.RadiusMD
	case theme.SizeForm:
		return theme.ControlForm, 16, theme.RadiusMD
	case theme.SizeLG:
		return theme.ControlLG, 16, theme.RadiusMD
	default:
		return theme.ControlSM, 16, theme.RadiusMD
	}
}

// Yes is a condition that always holds, for props that take one.
var Yes = rx.Const(true)
