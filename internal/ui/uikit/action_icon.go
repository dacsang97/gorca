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
	IconFilled                        // Secondary surface at rest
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
	Static       bool     // Deprecated: icon buttons keep their size on press
	BadgeCount   int      // Optional numeric count pill next to glyph
	Dot          ui.Color // Optional 6px status dot in top-right corner
}

// ActionIcon renders a square icon button, or a pill when BadgeCount is set.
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
					Padding(6, theme.Space3).Radius(theme.RadiusMD).
					Background(p.TextPrimary).TextColor(p.BgPanel)
				p.Elevate(tipEl, theme.ElevationTooltip)
				tipEl.Children(func() {
					ui.Text(c, tip).FontSize(theme.FontSM).TextColor(p.BgPanel).SingleLine()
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
		b.Cursor(ui.CursorNotAllowed)
	} else {
		b.Cursor(ui.CursorPointer)
	}

	st := elemState(b, props.Disabled)
	bg, border := actionIconSurface(p, props.Variant, st, props.Active)
	ink := actionIconInk(p, st, props.Active, props.Danger, props.Disabled)

	b.Background(bg).TextColor(ink)
	if border.A > 0 {
		outline(b, p, border)
	}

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
		return theme.ControlXS, 12, theme.RadiusMD
	case theme.SizeForm:
		return theme.ControlForm, 16, theme.RadiusMD
	case theme.SizeLG:
		return theme.ControlLG, 16, theme.RadiusMD
	default:
		return theme.ControlSM, 16, theme.RadiusMD
	}
}

func actionIconSurface(p theme.Palette, v IconVariant, st interactState, active bool) (bg, border ui.Color) {
	variant := BtnGhost
	switch v {
	case IconFilled:
		variant = BtnFilled
	case IconOutlined:
		variant = BtnDefault
	}
	bg, border, _ = buttonPalette(p, variant, st, active)
	return bg, border
}

func actionIconInk(p theme.Palette, st interactState, active, danger, disabled bool) ui.Color {
	if disabled {
		return p.TextMuted
	}
	if danger {
		switch st {
		case stateActive, stateHover:
			return p.Danger
		default:
			return p.Danger.Alpha(0.75)
		}
	}
	if active || st == stateActive {
		return p.TextPrimary
	}
	switch st {
	case stateHover:
		return p.TextSecondary
	default:
		return p.TextMuted
	}
}
