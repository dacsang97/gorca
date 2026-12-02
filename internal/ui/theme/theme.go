package theme

import (
	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo/ui"
)

type Mode string

const (
	ModeDark   Mode = "dark"
	ModeLight  Mode = "light"
	ModeSystem Mode = "system"
)

// Palette defines Gorca's Herdr-inspired "Sheet on Chrome" design tokens:
// an outer darker chrome frame surrounding a crisp, rounded content sheet.
type Palette struct {
	IsDark bool

	// Layered neutral surfaces (Chrome -> Sheet/Panel -> Popover/Surface -> Raised)
	BgBase       ui.Color // main backdrop
	BgChrome     ui.Color // outer window chrome, sidebar, tab bar backdrop
	BgSidebar    ui.Color // sidebar surface (matches chrome for seamless framing)
	BgPanel      ui.Color // floating content sheet (terminals, editor, chat, diff)
	BgSurface    ui.Color // cards, inputs, search pills, modals
	BgSurfaceAlt ui.Color // raised secondary controls, swatches
	BgHover      ui.Color // subtle hover fill (~5% tint)
	BgActive     ui.Color // selected row / active toggle (~9% tint)
	BgBadge      ui.Color // neutral badge pill fill

	// Hairline borders & dividers (~9% subtle, ~15% strong)
	BorderSubtle ui.Color
	Border       ui.Color
	BorderStrong ui.Color
	BorderFocus  ui.Color

	// Typography hierarchy
	TextPrimary   ui.Color
	TextSecondary ui.Color
	TextMuted     ui.Color

	// Semantic accents & soft tints
	Accent      ui.Color
	AccentMuted ui.Color
	AccentSoft  ui.Color
	Solid       ui.Color // high-contrast primary CTA fill
	SolidText   ui.Color // primary CTA foreground
	Success     ui.Color
	SuccessSoft ui.Color
	Warning     ui.Color
	WarningSoft ui.Color
	Danger      ui.Color
	DangerSoft  ui.Color

	// Agent urgency tokens (Herdr graphite/paper semantics)
	UrgencyBlocked ui.Color
	UrgencyDone    ui.Color
	UrgencyWorking ui.Color
	UrgencyIdle    ui.Color
}

// Dark mirrors Herdr's default "graphite" palette (#101114 chrome + #17191d floating sheet).
var Dark = Palette{
	IsDark: true,

	BgBase:       ui.Hex("#101114"),
	BgChrome:     ui.Hex("#101114"),
	BgSidebar:    ui.Hex("#101114"),
	BgPanel:      ui.Hex("#17191d"),
	BgSurface:    ui.Hex("#212328"),
	BgSurfaceAlt: ui.Hex("#2b2e35"),
	BgHover:      ui.RGBA(255, 255, 255, 14),
	BgActive:     ui.RGBA(255, 255, 255, 23),
	BgBadge:      ui.RGBA(255, 255, 255, 18),

	BorderSubtle: ui.RGBA(255, 255, 255, 22),
	Border:       ui.RGBA(255, 255, 255, 30),
	BorderStrong: ui.RGBA(255, 255, 255, 48),
	BorderFocus:  ui.Hex("#96b2d7"),

	TextPrimary:   ui.Hex("#eeeeef"),
	TextSecondary: ui.Hex("#9a9ba0"),
	TextMuted:     ui.Hex("#696a6f"),

	Accent:      ui.Hex("#96b2d7"),
	AccentMuted: ui.Hex("#243347"),
	AccentSoft:  ui.RGBA(150, 178, 215, 34),
	Solid:       ui.Hex("#eeeeef"),
	SolidText:   ui.Hex("#101114"),
	Success:     ui.Hex("#52c480"),
	SuccessSoft: ui.RGBA(82, 196, 128, 32),
	Warning:     ui.Hex("#e5c07b"),
	WarningSoft: ui.RGBA(229, 192, 123, 34),
	Danger:      ui.Hex("#f0705f"),
	DangerSoft:  ui.RGBA(240, 112, 95, 38),

	UrgencyBlocked: ui.Hex("#f0705f"),
	UrgencyDone:    ui.Hex("#76a8ff"),
	UrgencyWorking: ui.Hex("#e5c07b"),
	UrgencyIdle:    ui.Hex("#696a6f"),
}

// Light mirrors Herdr's "paper" palette (#f1f1ed chrome + #ffffff floating sheet).
var Light = Palette{
	IsDark: false,

	BgBase:       ui.Hex("#f1f1ed"),
	BgChrome:     ui.Hex("#f1f1ed"),
	BgSidebar:    ui.Hex("#f1f1ed"),
	BgPanel:      ui.Hex("#ffffff"),
	BgSurface:    ui.Hex("#f6f6f3"),
	BgSurfaceAlt: ui.Hex("#eaeae5"),
	BgHover:      ui.RGBA(0, 0, 0, 12),
	BgActive:     ui.RGBA(0, 0, 0, 20),
	BgBadge:      ui.RGBA(0, 0, 0, 14),

	BorderSubtle: ui.RGBA(0, 0, 0, 22),
	Border:       ui.RGBA(0, 0, 0, 32),
	BorderStrong: ui.RGBA(0, 0, 0, 56),
	BorderFocus:  ui.Hex("#1f62d0"),

	TextPrimary:   ui.Hex("#1b1b1e"),
	TextSecondary: ui.Hex("#5f6066"),
	TextMuted:     ui.Hex("#7f7f85"),

	Accent:      ui.Hex("#1f62d0"),
	AccentMuted: ui.Hex("#dbeafe"),
	AccentSoft:  ui.RGBA(31, 98, 208, 24),
	Solid:       ui.Hex("#1b1b1e"),
	SolidText:   ui.Hex("#ffffff"),
	Success:     ui.Hex("#1b8a5a"),
	SuccessSoft: ui.RGBA(27, 138, 90, 24),
	Warning:     ui.Hex("#9a6700"),
	WarningSoft: ui.RGBA(154, 103, 0, 24),
	Danger:      ui.Hex("#c93c2c"),
	DangerSoft:  ui.RGBA(201, 60, 44, 28),

	UrgencyBlocked: ui.Hex("#c93c2c"),
	UrgencyDone:    ui.Hex("#2f6fe4"),
	UrgencyWorking: ui.Hex("#9a6700"),
	UrgencyIdle:    ui.Hex("#8e8f96"),
}

var spaceDotPalette = []ui.Color{
	ui.Hex("#1b8a7e"), // teal
	ui.Hex("#3f74d9"), // blue
	ui.Hex("#c8653a"), // terracotta
	ui.Hex("#7461e0"), // violet
	ui.Hex("#2f8f55"), // emerald
	ui.Hex("#c24f84"), // rose
}

// SpaceColor returns a deterministic Herdr-style space swatch color for index i.
func SpaceColor(i int) ui.Color {
	if i < 0 {
		i = -i
	}
	return spaceDotPalette[i%len(spaceDotPalette)]
}

func ForMode(mode Mode, systemDark bool) Palette {
	switch mode {
	case ModeLight:
		return Light
	case ModeSystem:
		if !systemDark {
			return Light
		}
		return Dark
	default:
		return Dark
	}
}

func (p Palette) UrgencyColor(u state.Urgency) ui.Color {
	switch u {
	case state.UrgencyBlocked:
		return p.UrgencyBlocked
	case state.UrgencyDone:
		return p.UrgencyDone
	case state.UrgencyWorking:
		return p.UrgencyWorking
	default:
		return p.UrgencyIdle
	}
}

// HDivider draws a crisp 1px horizontal hairline divider.
func HDivider(c *ui.Context, col ui.Color) {
	ui.Box(c).FillWidth().Height(1).Background(col)
}

// VDivider draws a crisp 1px vertical hairline divider.
func VDivider(c *ui.Context, col ui.Color) {
	ui.Box(c).Width(1).FillHeight().Background(col)
}
