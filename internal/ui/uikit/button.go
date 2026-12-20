package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// ButtonVariant selects the visual surface of a Button.
type ButtonVariant int

const (
	BtnDefault ButtonVariant = iota // Outlined surface button (secondary action)
	BtnPrimary                      // Monochrome high-contrast solid CTA (one primary per view)
	BtnFilled                       // Secondary action
	BtnGhost                        // Transparent toolbar/inline button, tinted on hover
	BtnDanger                       // Destructive confirmation or remove action
)

// ButtonProps configures a GOrca Button primitive.
type ButtonProps struct {
	Variant ButtonVariant
	Size    theme.Size
	Icon    *ui.SVG
	// IconColored draws Icon with its own colors, as a brand mark needs.
	IconColored  bool
	TrailingIcon *ui.SVG
	// Detail follows the text in faint ink, as the option a choice runs
	// with; it keeps its width where the text gives way.
	Detail     string
	Hotkey     string
	Label      string // Accessible label override (defaults to visible text)
	Tooltip    string
	Disabled   bool
	Loading    bool
	Active     bool
	Block      bool
	AlignStart bool // Left-aligns label and pushes trailing icon/hotkey to the far edge (auto-enabled for ChevronDown dropdowns)
	Tabular    bool // Enables tabular numerals (tnum) for dynamic counts/timestamps
	Static     bool // Deprecated: buttons keep their size on press
}

type interactState int

const (
	stateRest interactState = iota
	stateHover
	stateActive
)

func elemState(e ui.Element, disabled bool) interactState {
	if disabled {
		return stateRest
	}
	switch {
	case e.Pressed():
		return stateActive
	case e.Hovered():
		return stateHover
	default:
		return stateRest
	}
}

// Button renders a standardized, accessible button with complete rest/hover/focus/active/disabled/loading states.
func Button(c *ui.Context, text string, p theme.Palette, props ButtonProps) ui.Element {
	return StyleButton(c, ui.ButtonBase(c), text, p, props)
}

// StyleButton applies GOrca button styling onto an existing trigger element (e.g. PopoverMenuButton).
func StyleButton(c *ui.Context, b ui.Element, text string, p theme.Palette, props ButtonProps) ui.Element {
	h, padX, fontSz, iconSz, rad := buttonMetrics(props.Size)
	disabled := props.Disabled || props.Loading
	alignStart := props.AlignStart || (props.Block && props.TrailingIcon == icons.ChevronDown)

	accLabel := props.Label
	if accLabel == "" {
		accLabel = text
	}
	if accLabel != "" {
		b.Label(accLabel)
	}
	if props.Tooltip != "" {
		b.Tooltip(props.Tooltip)
	}
	if props.Block {
		b.FillWidth()
	}

	if text == "" {
		b.Width(h)
		padX = 0
	} else if props.Loading || props.Icon != nil || props.TrailingIcon != nil {
		switch props.Size {
		case theme.SizeSM:
			padX = 6
		case theme.SizeForm:
			padX = 10
		case theme.SizeLG:
			padX = theme.Space4
		default:
			padX = theme.Space3
		}
	}
	justify := ui.Center
	if alignStart {
		justify = ui.SpaceBetween
	}
	b.Height(h).PaddingX(padX).Radius(rad).
		AlignItems(ui.Center).Justify(justify).
		Disabled(disabled).Transition(theme.ButtonTransition)

	if disabled {
		b.Cursor(ui.CursorNotAllowed)
	} else {
		b.Cursor(ui.CursorPointer)
	}

	st := elemState(b, disabled)
	bg, border, fg := buttonPalette(p, props.Variant, st, props.Active)
	b.Background(bg).TextColor(fg)
	if border.A > 0 {
		outline(b, p, border)
	} else if props.Variant == BtnDanger && b.FocusVisible() {
		alpha := float32(.4)
		if p.IsDark {
			alpha = .5
		}
		b.FocusRing(false).Shadow(0, 0, 0, 3, p.Danger.Alpha(alpha))
	}

	b.Children(func() {
		gap := theme.Space2
		if props.Size == theme.SizeSM {
			gap = theme.Space1
		} else if props.Size == theme.SizeForm {
			gap = 6
		}
		row := ui.Row(c).Gap(gap).AlignItems(ui.Center)
		if alignStart {
			row.Grow(1).MinWidth(0)
		} else {
			row.Justify(ui.Center)
		}
		row.Children(func() {
			if props.Loading {
				Spinner(c, iconSz, fg)
			} else if props.Icon != nil && props.IconColored {
				ui.Image(c, props.Icon).Size(iconSz, iconSz).Shrink(0)
			} else if props.Icon != nil {
				ui.Icon(c, props.Icon).Size(iconSz, iconSz).TextColor(fg).Shrink(0)
			}
			if text != "" {
				txt := ui.Text(c, text).FontSize(fontSz).FontWeight(theme.WeightMedium).TextColor(fg).SingleLine()
				if props.Tabular {
					txt.FontFeatures("tnum")
				}
				if alignStart {
					txt.Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
				}
			}
			if props.Detail != "" {
				ui.Text(c, props.Detail).FontSize(fontSz).TextColor(p.TextMuted).SingleLine().Shrink(0)
			}
			if props.Hotkey != "" {
				keys := p
				if props.Variant == BtnPrimary || props.Variant == BtnDanger {
					keys.TextSecondary, keys.TextMuted = fg, fg
					keys.FillTertiary, keys.BorderSubtle = fg.Alpha(.08), fg.Alpha(.15)
				}
				Hotkey(c, props.Hotkey, true, keys)
			}
			if props.TrailingIcon != nil {
				ui.Icon(c, props.TrailingIcon).Size(iconSz, iconSz).TextColor(fg).Shrink(0)
			}
		})
	})
	return b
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

func buttonPalette(p theme.Palette, v ButtonVariant, st interactState, active bool) (bg, border, fg ui.Color) {
	pick := func(rest, hover, pressed ui.Color) ui.Color {
		switch st {
		case stateActive:
			return pressed
		case stateHover:
			return hover
		default:
			return rest
		}
	}

	if active && v != BtnPrimary && v != BtnDanger {
		return p.BgAccent, ui.Transparent, p.SecondaryText
	}
	switch v {
	case BtnPrimary:
		return pick(p.Solid, p.SolidHover, p.SolidActive), ui.Transparent, p.SolidText
	case BtnFilled:
		return pick(p.BgSurfaceAlt, p.BgSurfaceAlt.Alpha(.8), p.BgAccent), ui.Transparent, p.SecondaryText
	case BtnGhost:
		hover := p.BgAccent
		if p.IsDark {
			hover = hover.Alpha(.5)
		}
		return pick(ui.Transparent, hover, p.BgAccent), ui.Transparent, pick(p.TextPrimary, p.SecondaryText, p.SecondaryText)
	case BtnDanger:
		fill := p.Danger
		if p.IsDark {
			fill = fill.Alpha(.6)
		}
		return pick(fill, p.Danger.Alpha(.9), p.Danger.Alpha(.9)), ui.Transparent, ui.Hex("#ffffff")
	default:
		if p.IsDark {
			return pick(p.BgInput, p.InputBorder.Alpha(.5), p.InputBorder), p.InputBorder, p.TextPrimary
		}
		return pick(p.BgPanel, p.BgAccent, p.BgSidebarActive), pick(p.Border, p.TextMuted.Alpha(.35), p.BorderFocus), pick(p.TextPrimary, p.SecondaryText, p.SecondaryText)
	}
}

// MyGo draws the keyboard ring. The one-pixel outline changes with it.
func outline(e ui.Element, p theme.Palette, border ui.Color) {
	if e.FocusVisible() {
		border = p.BorderFocus
	}
	e.Border(1, border)
	controlShadow(e)
}

func controlShadow(e ui.Element) {
	e.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .05))
}
