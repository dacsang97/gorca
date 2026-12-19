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
	BtnFilled                       // Borderless alpha-fill pill/chip button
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
	Static     bool // Keep color feedback without changing scale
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
	case e.Hovered() || e.Focused():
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
	isSelect := props.AlignStart || props.TrailingIcon == icons.ChevronDown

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

	padL, padR := padX, padX
	if text != "" {
		if (props.Loading || props.Icon != nil) && padL >= 4 {
			padL -= 2
		}
		if (props.Hotkey != "" || props.TrailingIcon != nil) && padR >= 4 {
			padR -= 2
		}
	}

	justify := ui.Center
	if isSelect {
		justify = ui.SpaceBetween
	}
	b.Height(h).PaddingLeft(padL).PaddingRight(padR).Radius(rad).
		AlignItems(ui.Center).Justify(justify).
		Disabled(disabled).Transition(theme.ButtonTransition)

	if disabled {
		b.Opacity(0.5).Cursor(ui.CursorNotAllowed)
	} else {
		b.Cursor(ui.CursorPointer)
	}

	st := elemState(b, disabled)
	bg, border, fg := buttonPalette(p, props.Variant, st, props.Active)
	b.Background(bg).TextColor(fg)
	if border.A > 0 {
		b.Border(1, border)
	}
	theme.PressFeedback(c, b, st == stateActive, props.Static || disabled || (isSelect && props.Block))

	b.Children(func() {
		row := ui.Row(c).Gap(6).AlignItems(ui.Center)
		if isSelect {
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
				if isSelect {
					txt.Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
				}
			}
			if props.Detail != "" {
				ui.Text(c, props.Detail).FontSize(fontSz).TextColor(p.TextMuted).SingleLine().Shrink(0)
			}
			if props.Hotkey != "" {
				Hotkey(c, props.Hotkey, true, p)
			}
			if props.TrailingIcon != nil {
				trailCol := fg
				if props.TrailingIcon == icons.ChevronDown {
					trailCol = p.TextMuted
					if st != stateRest {
						trailCol = p.TextSecondary
					}
				}
				ui.Icon(c, props.TrailingIcon).Size(iconSz-1, iconSz-1).TextColor(trailCol).Shrink(0)
			}
		})
	})
	return b
}

func buttonMetrics(s theme.Size) (height, padX, fontSize, iconSize, radius float32) {
	switch s {
	case theme.SizeSM:
		return theme.ControlXS, 8, theme.FontSM, 13, theme.RadiusSM
	case theme.SizeLG:
		return theme.ControlLG, 16, theme.FontBase, 15, theme.RadiusMD
	default:
		return theme.ControlMD, 12, theme.FontBase, 14, theme.RadiusSM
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

	switch v {
	case BtnPrimary:
		fill := pick(p.Solid, p.SolidHover, p.SolidActive)
		return fill, fill, p.SolidText

	case BtnFilled:
		if active {
			return pick(p.AccentSoft, p.AccentSoft, p.Fill), p.Accent, p.TextPrimary
		}
		return pick(p.FillTertiary, p.FillSecondary, p.Fill), ui.Transparent, p.TextPrimary

	case BtnGhost:
		if active {
			return pick(p.FillSecondary, p.FillSecondary, p.Fill), ui.Transparent, p.TextPrimary
		}
		fgCol := p.TextSecondary
		if st != stateRest {
			fgCol = p.TextPrimary
		}
		return pick(p.FillTertiary.Alpha(0), p.FillTertiary, p.FillSecondary), ui.Transparent, fgCol

	case BtnDanger:
		return pick(
			p.DangerSoft,
			theme.Mix(p.DangerSoft, p.Danger, 0.16),
			theme.Mix(p.DangerSoft, p.Danger, 0.26),
		), p.DangerBorder, p.Danger

	default: // BtnDefault
		if active {
			return p.AccentSoft, p.Accent, p.TextPrimary
		}
		baseBg := pick(
			p.BgSurface,
			theme.LayerAlpha(p.BgSurface, p.FillTertiary),
			theme.LayerAlpha(p.BgSurface, p.FillSecondary),
		)
		bdr := p.Border
		if st != stateRest {
			bdr = theme.Mix(p.Border, p.TextPrimary, 0.10)
		}
		return baseBg, bdr, p.TextPrimary
	}
}
