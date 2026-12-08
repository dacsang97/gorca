package uikit

import (
	"strconv"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// IconVariant selects the resting surface of an ActionIcon.
type IconVariant int

const (
	IconBorderless IconVariant = iota // Transparent at rest, alpha fill on hover
	IconFilled                        // Subtle FillTertiary at rest
	IconOutlined                      // Surface + 1px hairline border
)

// ActionIconProps configures an icon-only button with mandatory accessible label & progressive ink brightening.
type ActionIconProps struct {
	Variant      IconVariant
	Size         theme.Size
	BoxSize      float32 // Optional explicit square box size in DIPs (overrides Size)
	GlyphSize    float32 // Optional explicit glyph size in DIPs
	Title        string  // Accessible label & tooltip text
	Tooltip      string  // Optional distinct tooltip text (defaults to Title)
	TooltipRight bool    // Places tooltip to the right of the anchor (ideal for narrow left rails)
	Active       bool
	Danger       bool
	Disabled     bool
	Static       bool     // Keep color feedback without changing scale
	BadgeCount   int      // Optional numeric count pill next to glyph
	Dot          ui.Color // Optional 6px status dot in top-right corner
}

// ActionIcon renders a square (or pill when BadgeCount > 0) icon button following Lobe's progressive ink brightening.
func ActionIcon(c *ui.Context, svg *ui.SVG, p theme.Palette, props ActionIconProps) ui.Element {
	b := ui.ButtonBase(c)
	return StyleActionIcon(c, b, svg, p, props)
}

// StyleActionIcon applies ActionIcon styling onto an existing trigger element (e.g. PopoverMenuButton).
func StyleActionIcon(c *ui.Context, b ui.Element, svg *ui.SVG, p theme.Palette, props ActionIconProps) ui.Element {
	box, glyph, rad := actionIconMetrics(props.Size)
	if props.BoxSize > 0 {
		box = props.BoxSize
		if box <= 24 {
			rad = theme.RadiusXS
		} else {
			rad = theme.RadiusSM
		}
	}
	if props.GlyphSize > 0 {
		glyph = props.GlyphSize
	}

	if props.Title != "" {
		b.Label(props.Title)
	}
	tip := props.Tooltip
	if tip == "" {
		tip = props.Title
	}
	if tip != "" {
		if props.TooltipRight {
			b.Description(tip)
			ui.TooltipBase(c, b, func(tipEl ui.Element) {
				tipEl.AttachTo(b, ui.AnchorEnd, ui.AnchorStart).MarginStart(6).
					Padding(4, 8).Radius(theme.RadiusSM).
					Background(p.BgElevated).TextColor(p.TextPrimary)
				p.Elevate(tipEl, theme.ElevationTooltip)
				tipEl.Children(func() {
					ui.Text(c, tip).FontSize(theme.FontXS + 0.5).TextColor(p.TextPrimary).SingleLine()
				})
			})
		} else {
			b.Tooltip(tip)
		}
	}

	if props.BadgeCount > 0 {
		b.Height(box).MinWidth(box).PaddingX(6)
	} else {
		b.Size(box, box)
	}
	b.Shrink(0).Radius(rad).AlignItems(ui.Center).Justify(ui.Center).
		Disabled(props.Disabled).Transition(theme.ButtonTransition)

	if props.Disabled {
		b.Opacity(0.42).Cursor(ui.CursorNotAllowed)
	} else {
		b.Cursor(ui.CursorPointer)
	}

	st := elemState(b, props.Disabled)
	bg, border := actionIconSurface(p, props.Variant, st, props.Active)
	ink := actionIconInk(p, st, props.Active, props.Danger, props.Disabled)

	b.Background(bg).TextColor(ink)
	if border.A > 0 {
		b.Border(1, border)
	}
	theme.PressFeedback(c, b, st == stateActive, props.Static || props.Disabled)

	b.Children(func() {
		if props.BadgeCount > 0 {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, svg).Size(glyph, glyph).TextColor(ink).Shrink(0)
				ui.Text(c, strconv.Itoa(props.BadgeCount)).
					FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).
					FontFeatures("tnum").TextColor(ink).SingleLine()
			})
		} else {
			ui.Icon(c, svg).Size(glyph, glyph).TextColor(ink).Shrink(0)
		}
		if props.Dot.A > 0 {
			ui.Box(c).Absolute().Top(4).Right(4).Size(6, 6).Radius(theme.RadiusPill).Background(props.Dot)
		}
	})
	return b
}

func actionIconMetrics(s theme.Size) (box, glyph, radius float32) {
	switch s {
	case theme.SizeSM:
		return 24, 13, theme.RadiusXS
	case theme.SizeLG:
		return 34, 17, theme.RadiusMD
	default:
		return 28, 15, theme.RadiusSM
	}
}

func actionIconSurface(p theme.Palette, v IconVariant, st interactState, active bool) (bg, border ui.Color) {
	if active {
		if st == stateActive {
			return p.Fill, ui.Transparent
		}
		return p.FillSecondary, ui.Transparent
	}
	switch v {
	case IconFilled:
		switch st {
		case stateActive:
			return p.Fill, ui.Transparent
		case stateHover:
			return p.FillSecondary, ui.Transparent
		default:
			return p.FillTertiary, ui.Transparent
		}
	case IconOutlined:
		switch st {
		case stateActive:
			return theme.LayerAlpha(p.BgSurface, p.FillSecondary), theme.Mix(p.Border, p.TextPrimary, 0.1)
		case stateHover:
			return theme.LayerAlpha(p.BgSurface, p.FillTertiary), theme.Mix(p.Border, p.TextPrimary, 0.08)
		default:
			return p.BgSurface, p.BorderSubtle
		}
	default: // IconBorderless
		switch st {
		case stateActive:
			return p.FillSecondary, ui.Transparent
		case stateHover:
			return p.FillTertiary, ui.Transparent
		default:
			return p.FillTertiary.Alpha(0), ui.Transparent
		}
	}
}

func actionIconInk(p theme.Palette, st interactState, active, danger, disabled bool) ui.Color {
	if disabled {
		return p.TextDisabled
	}
	if danger {
		switch st {
		case stateActive, stateHover:
			return p.Danger
		default:
			return p.Danger.Alpha(0.75)
		}
	}
	if active {
		return p.TextPrimary
	}
	switch st {
	case stateActive:
		return p.TextPrimary
	case stateHover:
		return p.TextSecondary
	default:
		return p.TextMuted
	}
}
