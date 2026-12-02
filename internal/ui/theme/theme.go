package theme

import (
	"strings"
	"unicode"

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
	BgHover:      ui.RGBA(255, 255, 255, 0.055),
	BgActive:     ui.RGBA(255, 255, 255, 0.095),
	BgBadge:      ui.RGBA(255, 255, 255, 0.075),

	BorderSubtle: ui.RGBA(255, 255, 255, 0.085),
	Border:       ui.RGBA(255, 255, 255, 0.12),
	BorderStrong: ui.RGBA(255, 255, 255, 0.20),
	BorderFocus:  ui.Hex("#96b2d7"),

	TextPrimary:   ui.Hex("#eeeeef"),
	TextSecondary: ui.Hex("#9a9ba0"),
	TextMuted:     ui.Hex("#696a6f"),

	Accent:      ui.Hex("#96b2d7"),
	AccentMuted: ui.Hex("#243347"),
	AccentSoft:  ui.RGBA(150, 178, 215, 0.15),
	Solid:       ui.Hex("#96b2d7"),
	SolidText:   ui.Hex("#101114"),
	Success:     ui.Hex("#52c480"),
	SuccessSoft: ui.RGBA(82, 196, 128, 0.14),
	Warning:     ui.Hex("#e5c07b"),
	WarningSoft: ui.RGBA(229, 192, 123, 0.15),
	Danger:      ui.Hex("#f0705f"),
	DangerSoft:  ui.RGBA(240, 112, 95, 0.16),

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
	BgHover:      ui.RGBA(0, 0, 0, 0.047),
	BgActive:     ui.RGBA(0, 0, 0, 0.08),
	BgBadge:      ui.RGBA(0, 0, 0, 0.06),

	BorderSubtle: ui.RGBA(0, 0, 0, 0.09),
	Border:       ui.RGBA(0, 0, 0, 0.13),
	BorderStrong: ui.RGBA(0, 0, 0, 0.22),
	BorderFocus:  ui.Hex("#1f62d0"),

	TextPrimary:   ui.Hex("#1b1b1e"),
	TextSecondary: ui.Hex("#5f6066"),
	TextMuted:     ui.Hex("#7f7f85"),

	Accent:      ui.Hex("#1f62d0"),
	AccentMuted: ui.Hex("#dbeafe"),
	AccentSoft:  ui.RGBA(31, 98, 208, 0.10),
	Solid:       ui.Hex("#1b1b1e"),
	SolidText:   ui.Hex("#ffffff"),
	Success:     ui.Hex("#1b8a5a"),
	SuccessSoft: ui.RGBA(27, 138, 90, 0.10),
	Warning:     ui.Hex("#9a6700"),
	WarningSoft: ui.RGBA(154, 103, 0, 0.10),
	Danger:      ui.Hex("#c93c2c"),
	DangerSoft:  ui.RGBA(201, 60, 44, 0.12),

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

var (
	darkUITheme  = buildUITheme(Dark)
	lightUITheme = buildUITheme(Light)
)

func buildUITheme(p Palette) *ui.Theme {
	var t *ui.Theme
	if p.IsDark {
		t = ui.DarkTheme()
		t.AccentHover = ui.Hex("#a9c2e3")
		t.AccentPressed = ui.Hex("#7d9cc7")
		t.AccentText = ui.Hex("#101114")
	} else {
		t = ui.LightTheme()
		t.AccentHover = ui.Hex("#1a55b8")
		t.AccentPressed = ui.Hex("#154699")
		t.AccentText = ui.Hex("#ffffff")
	}
	t.Dark = p.IsDark
	t.Background = p.BgPanel
	t.Surface = p.BgSurface
	t.SurfaceHover = p.BgSurfaceAlt
	t.SurfacePressed = p.BgActive
	t.Border = p.Border
	t.Text = p.TextPrimary
	t.TextMuted = p.TextMuted
	t.Accent = p.Accent
	t.InactiveAccent = p.BgSurfaceAlt
	t.Danger = p.Danger
	t.Warning = p.Warning
	t.Success = p.Success
	t.Selection = p.AccentMuted
	t.Focus = p.Accent
	t.Inverse = p.BgSurfaceAlt
	t.InverseText = p.TextPrimary
	t.Radius = 7
	return t
}

// UITheme returns the matching MyGo *ui.Theme so every built-in widget
// (Button, PrimaryButton, TextInput, TextAreaBuffer, Modal, Command Palette, Editor, DiffView, Scrollbar)
// strictly follows Gorca's Dark / Light appearance instead of defaulting to LightTheme.
func (p Palette) UITheme() *ui.Theme {
	if p.IsDark {
		return darkUITheme
	}
	return lightUITheme
}

// HDivider draws a crisp 1px horizontal hairline divider.
func HDivider(c *ui.Context, col ui.Color) {
	ui.Box(c).FillWidth().Height(1).Background(col)
}

// VDivider draws a crisp 1px vertical hairline divider.
func VDivider(c *ui.Context, col ui.Color) {
	ui.Box(c).Width(1).FillHeight().Background(col)
}

// CleanDisplayText strips Nerd Font Private Use Area glyphs, pictographs, variation selectors,
// and braille spinners that render as tofu "[?]" boxes in system UI fonts.
func CleanDisplayText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range s {
		switch {
		case r == '\uFE0E' || r == '\uFE0F' || r == '\u200D':
			continue
		case r >= 0xE000 && r <= 0xF8FF: // BMP Private Use Area (Nerd Fonts)
			continue
		case r >= 0xF0000 && r <= 0x10FFFF: // Supplementary Private Use Area (Nerd Fonts)
			continue
		case r >= 0x2800 && r <= 0x28FF: // Braille spinner
			continue
		case r >= 0x1F000 && r <= 0x1FAFF: // Emoji & pictographs
			continue
		case r >= 0x2600 && r <= 0x27BF: // Misc symbols & dingbats
			continue
		case unicode.IsSpace(r):
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
		default:
			b.WriteRune(r)
			prevSpace = false
		}
	}
	return strings.TrimSpace(b.String())
}
