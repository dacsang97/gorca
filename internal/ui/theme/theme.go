package theme

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

type Mode string

const (
	ModeDark   Mode = "dark"
	ModeLight  Mode = "light"
	ModeSystem Mode = "system"
)

// DefaultCodeFontSize is the shared terminal, editor and diff setting in DIPs.
const DefaultCodeFontSize = 14

// Palette defines GOrca's unified Herdr ("Sheet on Chrome") × Lobe ("Alpha Fill & Double-Shell")
// design tokens across Dark ("Graphite") and Light ("Paper") appearances.
type Palette struct {
	IsDark bool

	// Layered neutral surfaces (Chrome -> Panel Sheet -> Surface -> SurfaceAlt / Elevated)
	BgBase       ui.Color // base window canvas
	BgChrome     ui.Color // outer window chrome, sidebar, workspace tab bar, recessed group tray
	BgSidebar    ui.Color // left sidebar surface (matches chrome for seamless framing)
	BgPanel      ui.Color // floating workspace sheet (terminals, editor, chat, diff, settings content)
	BgSurface    ui.Color // cards, inputs, search pills, inner double-shell surfaces
	BgSurfaceAlt ui.Color // raised secondary controls, steppers, code headers
	BgElevated   ui.Color // floating modals, popovers, dropdown menus, tooltips, composer card
	BgMask       ui.Color // clean translucent dialog backdrop

	// Lobe 4-tier alpha fills (adapt seamlessly over chrome, sheet, or macOS vibrancy)
	FillQuaternary ui.Color // ~1.8% light / ~2.5% dark: code blocks, subtle recessed fills
	FillTertiary   ui.Color // ~3.8% light / ~5.5% dark: rest filled controls, list row hover, hotkeys
	FillSecondary  ui.Color // ~7.0% light / ~9.5% dark: active list/nav row, hovered filled button
	Fill           ui.Color // ~11.5% light / ~15% dark: pressed filled button, hovered off-switch

	// Interactive aliases preserved across codebase
	BgHover  ui.Color // = FillTertiary
	BgActive ui.Color // = FillSecondary
	BgBadge  ui.Color // neutral badge / kbd fill

	// Hairline borders & dividers
	Split        ui.Color // ultra-subtle internal row separator
	BorderSubtle ui.Color // ~8.5% hairline card/panel divider
	Border       ui.Color // ~12.5% default control outline
	BorderStrong ui.Color // ~20% emphasized control outline
	BorderFocus  ui.Color // keyboard focus border & ring

	// Typography & icon ink hierarchy
	TextPrimary     ui.Color // headings, primary body, active tab/nav ink
	TextSecondary   ui.Color // labels, inactive nav/tabs, hovered action icons
	TextMuted       ui.Color // descriptions, rest action icons, timestamps, breadcrumbs
	TextPlaceholder ui.Color // input placeholders
	TextDisabled    ui.Color // disabled text & icons

	// Monochrome high-contrast Primary CTA (Herdr + Lobe signature: zero "blue button fatigue")
	Solid       ui.Color // primary CTA rest fill
	SolidHover  ui.Color // primary CTA hover fill
	SolidActive ui.Color // primary CTA pressed fill
	SolidText   ui.Color // primary CTA foreground

	// Restrained brand accent (focus rings, active indicators, selection, links)
	Accent      ui.Color
	AccentHover ui.Color
	AccentMuted ui.Color
	AccentSoft  ui.Color

	// Semantic status tokens (each with soft surface tint + subtle border)
	Info          ui.Color
	InfoSoft      ui.Color
	InfoBorder    ui.Color
	Success       ui.Color
	SuccessSoft   ui.Color
	SuccessBorder ui.Color
	Warning       ui.Color
	WarningSoft   ui.Color
	WarningBorder ui.Color
	Danger        ui.Color
	DangerSoft    ui.Color
	DangerBorder  ui.Color

	// Herdr agent urgency tokens
	UrgencyBlocked ui.Color
	UrgencyDone    ui.Color
	UrgencyWorking ui.Color
	UrgencyIdle    ui.Color
}

// Dark mirrors Herdr's "Graphite" (#101114 chrome + #17191d floating sheet) enriched with Lobe alpha fills.
var Dark = Palette{
	IsDark: true,

	BgBase:       ui.Hex("#101114"),
	BgChrome:     ui.Hex("#101114"),
	BgSidebar:    ui.Hex("#101114"),
	BgPanel:      ui.Hex("#17191d"),
	BgSurface:    ui.Hex("#1e2026"),
	BgSurfaceAlt: ui.Hex("#262931"),
	BgElevated:   ui.Hex("#202329"),
	BgMask:       ui.RGBA(8, 9, 12, 0.58),

	FillQuaternary: ui.RGBA(255, 255, 255, 0.025),
	FillTertiary:   ui.RGBA(255, 255, 255, 0.055),
	FillSecondary:  ui.RGBA(255, 255, 255, 0.095),
	Fill:           ui.RGBA(255, 255, 255, 0.15),

	BgHover:  ui.RGBA(255, 255, 255, 0.055),
	BgActive: ui.RGBA(255, 255, 255, 0.095),
	BgBadge:  ui.RGBA(255, 255, 255, 0.07),

	Split:        ui.RGBA(255, 255, 255, 0.06),
	BorderSubtle: ui.RGBA(255, 255, 255, 0.085),
	Border:       ui.RGBA(255, 255, 255, 0.125),
	BorderStrong: ui.RGBA(255, 255, 255, 0.20),
	BorderFocus:  ui.Hex("#96b2d7"),

	TextPrimary:     ui.Hex("#eeeeef"),
	TextSecondary:   ui.Hex("#b2b5be"),
	TextMuted:       ui.Hex("#868993"),
	TextPlaceholder: ui.Hex("#6f727c"),
	TextDisabled:    ui.Hex("#4d4f56"),

	Solid:       ui.Hex("#eeeeef"),
	SolidHover:  ui.Hex("#dcdde2"),
	SolidActive: ui.Hex("#c8cad0"),
	SolidText:   ui.Hex("#101114"),

	Accent:      ui.Hex("#96b2d7"),
	AccentHover: ui.Hex("#aec5e3"),
	AccentMuted: ui.Hex("#243347"),
	AccentSoft:  ui.RGBA(150, 178, 215, 0.15),

	Info:          ui.Hex("#76a8ff"),
	InfoSoft:      ui.RGBA(118, 168, 255, 0.14),
	InfoBorder:    ui.RGBA(118, 168, 255, 0.28),
	Success:       ui.Hex("#52c480"),
	SuccessSoft:   ui.RGBA(82, 196, 128, 0.14),
	SuccessBorder: ui.RGBA(82, 196, 128, 0.28),
	Warning:       ui.Hex("#e5c07b"),
	WarningSoft:   ui.RGBA(229, 192, 123, 0.14),
	WarningBorder: ui.RGBA(229, 192, 123, 0.28),
	Danger:        ui.Hex("#f0705f"),
	DangerSoft:    ui.RGBA(240, 112, 95, 0.15),
	DangerBorder:  ui.RGBA(240, 112, 95, 0.30),

	UrgencyBlocked: ui.Hex("#f0705f"),
	UrgencyDone:    ui.Hex("#76a8ff"),
	UrgencyWorking: ui.Hex("#e5c07b"),
	UrgencyIdle:    ui.Hex("#6e7076"),
}

// Light mirrors Herdr's "Paper" (#f1f1ed stone chrome + #ffffff crisp sheet) enriched with Lobe alpha fills.
var Light = Palette{
	IsDark: false,

	BgBase:       ui.Hex("#f1f1ed"),
	BgChrome:     ui.Hex("#f1f1ed"),
	BgSidebar:    ui.Hex("#f1f1ed"),
	BgPanel:      ui.Hex("#ffffff"),
	BgSurface:    ui.Hex("#f7f7f4"),
	BgSurfaceAlt: ui.Hex("#ecece7"),
	BgElevated:   ui.Hex("#ffffff"),
	BgMask:       ui.RGBA(18, 19, 22, 0.34),

	FillQuaternary: ui.RGBA(0, 0, 0, 0.02),
	FillTertiary:   ui.RGBA(0, 0, 0, 0.042),
	FillSecondary:  ui.RGBA(0, 0, 0, 0.075),
	Fill:           ui.RGBA(0, 0, 0, 0.12),

	BgHover:  ui.RGBA(0, 0, 0, 0.045),
	BgActive: ui.RGBA(0, 0, 0, 0.08),
	BgBadge:  ui.RGBA(0, 0, 0, 0.055),

	Split:        ui.RGBA(0, 0, 0, 0.06),
	BorderSubtle: ui.RGBA(0, 0, 0, 0.085),
	Border:       ui.RGBA(0, 0, 0, 0.13),
	BorderStrong: ui.RGBA(0, 0, 0, 0.22),
	BorderFocus:  ui.Hex("#1f62d0"),

	TextPrimary:     ui.Hex("#1b1b1e"),
	TextSecondary:   ui.Hex("#484a50"),
	TextMuted:       ui.Hex("#696b73"),
	TextPlaceholder: ui.Hex("#7a7c84"),
	TextDisabled:    ui.Hex("#b2b3ba"),

	Solid:       ui.Hex("#1b1b1e"),
	SolidHover:  ui.Hex("#2f3036"),
	SolidActive: ui.Hex("#0e0e11"),
	SolidText:   ui.Hex("#ffffff"),

	Accent:      ui.Hex("#1f62d0"),
	AccentHover: ui.Hex("#1a53b4"),
	AccentMuted: ui.Hex("#dbeafe"),
	AccentSoft:  ui.RGBA(31, 98, 208, 0.10),

	Info:          ui.Hex("#1f62d0"),
	InfoSoft:      ui.RGBA(31, 98, 208, 0.09),
	InfoBorder:    ui.RGBA(31, 98, 208, 0.22),
	Success:       ui.Hex("#1b8a5a"),
	SuccessSoft:   ui.RGBA(27, 138, 90, 0.10),
	SuccessBorder: ui.RGBA(27, 138, 90, 0.22),
	Warning:       ui.Hex("#9a6700"),
	WarningSoft:   ui.RGBA(154, 103, 0, 0.10),
	WarningBorder: ui.RGBA(154, 103, 0, 0.24),
	Danger:        ui.Hex("#c93c2c"),
	DangerSoft:    ui.RGBA(201, 60, 44, 0.10),
	DangerBorder:  ui.RGBA(201, 60, 44, 0.24),

	UrgencyBlocked: ui.Hex("#c93c2c"),
	UrgencyDone:    ui.Hex("#2f6fe4"),
	UrgencyWorking: ui.Hex("#9a6700"),
	UrgencyIdle:    ui.Hex("#8e8f96"),
}

// SpaceColorChoice is one named project color offered in the sidebar menu.
type SpaceColorChoice struct {
	Name string
	Hex  string
}

// SpaceColorChoices are Herdr's 6 vivid space avatar colors
// (defaults/mods/spaces/main.js MARK), in auto-assignment order.
var SpaceColorChoices = []SpaceColorChoice{
	{"Teal", "#22a99a"},       // ansi6
	{"Cobalt", "#5b8def"},     // ansi4
	{"Terracotta", "#e3814f"}, // ansi3
	{"Iris", "#8b7cf6"},       // ansi5
	{"Emerald", "#3fae6a"},    // ansi2
	{"Rose", "#d9649a"},       // ansi1
}

// DefaultBadgeColor is Orca's DEFAULT_REPO_BADGE_COLOR. A repo still carrying
// it (or none) has never been colored, so it gets an automatic color.
const DefaultBadgeColor = "#737373"

// SpaceColor returns a deterministic Herdr-style space avatar color for index i.
func SpaceColor(i int) ui.Color {
	if i < 0 {
		i = -i
	}
	return ui.Hex(SpaceColorChoices[i%len(SpaceColorChoices)].Hex)
}

// NormalizeBadgeColor mirrors Orca's normalizeRepoBadgeColor: "#rgb" or
// "#rrggbb" (the "#" optional) becomes lowercase "#rrggbb"; anything else is "".
func NormalizeBadgeColor(v string) string {
	h := strings.TrimPrefix(strings.TrimSpace(v), "#")
	if len(h) != 3 && len(h) != 6 {
		return ""
	}
	for _, r := range h {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return ""
		}
	}
	h = strings.ToLower(h)
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	return "#" + h
}

// ProjectBadgeColor reports the color the user picked for a project, or ""
// when it should be automatic (unset or Orca's neutral default).
func ProjectBadgeColor(badge string) string {
	if n := NormalizeBadgeColor(badge); n != DefaultBadgeColor {
		return n
	}
	return ""
}

// ProjectColor resolves a project's avatar color: its picked badge color, or
// the automatic Herdr color for its sidebar position.
func ProjectColor(badge string, autoIdx int) ui.Color {
	if hex := ProjectBadgeColor(badge); hex != "" {
		return ui.Hex(hex)
	}
	return SpaceColor(autoIdx)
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
	darkUITheme    = buildUITheme(Dark, 0)
	lightUITheme   = buildUITheme(Light, 0)
	darkCodeTheme  = buildUITheme(Dark, DefaultCodeFontSize)
	lightCodeTheme = buildUITheme(Light, DefaultCodeFontSize)

	darkSplitBorderTheme  = cloneThemeWithAccent(darkUITheme, darkUITheme.Border)
	lightSplitBorderTheme = cloneThemeWithAccent(lightUITheme, lightUITheme.Border)
	darkSplitFlushTheme   = cloneThemeWithAccent(darkUITheme, ui.Transparent)
	lightSplitFlushTheme  = cloneThemeWithAccent(lightUITheme, ui.Transparent)
	darkSplitAccentTheme  = cloneThemeWithAccent(darkUITheme, Dark.Accent.Alpha(0.45))
	lightSplitAccentTheme = cloneThemeWithAccent(lightUITheme, Light.Accent.Alpha(0.45))

	termLightTheme = buildTerminalLightTheme()
	termDarkTheme  = buildTerminalDarkTheme()
)

func cloneThemeWithAccent(base *ui.Theme, accent ui.Color) *ui.Theme {
	cp := *base
	cp.Accent = accent
	return &cp
}

func buildUITheme(p Palette, fontSize float32) *ui.Theme {
	var t *ui.Theme
	if p.IsDark {
		t = ui.DarkTheme()
		t.InactiveAccent = ui.Hex("#252932")
		// Keep tooltips and toasts in elevated dark graphite instead of bright white in dark theme.
		t.Inverse = ui.Hex("#282c34")
		t.InverseText = p.TextPrimary
	} else {
		t = ui.LightTheme()
		t.InactiveAccent = ui.Hex("#e5e5e0")
		t.Inverse = ui.Hex("#1b1b1e")
		t.InverseText = ui.Hex("#f8f8f8")
	}
	t.Dark = p.IsDark
	t.Background = p.BgPanel
	t.Surface = p.BgSurface
	t.SurfacePressed = p.BgActive
	t.Border = p.Border
	t.Text = p.TextPrimary
	t.TextMuted = p.TextMuted
	if p.IsDark {
		// MyGo's PopoverMenu (+ New Tab, context menus, dropdowns), Command Palette, and Select
		// paint highlighted/hovered rows with t.Accent + t.AccentText and t.SurfaceHover.
		// Use calm elevated graphite highlights instead of p.Solid (#eeeeef) white bars.
		t.SurfaceHover = ui.Hex("#21242b")
		t.Accent = ui.Hex("#2a2e37")
		t.AccentHover = ui.Hex("#323742")
		t.AccentPressed = ui.Hex("#23262e")
		t.AccentText = p.TextPrimary
	} else {
		t.SurfaceHover = p.BgSurfaceAlt
		t.Accent = ui.Hex("#e6e6e1")
		t.AccentHover = ui.Hex("#ddddD7")
		t.AccentPressed = ui.Hex("#d4d4cd")
		t.AccentText = p.TextPrimary
	}
	t.Danger = p.Danger
	t.Warning = p.Warning
	t.Success = p.Success
	t.Selection = p.AccentMuted
	t.Focus = p.BorderFocus
	t.FocusRingWidth = 2
	t.FocusRingOffset = 1
	t.Radius = RadiusSM
	t.Scrollbar = p.FillSecondary
	t.ScrollbarWidth = 6
	if fontSize >= 10 && fontSize <= 28 {
		t.FontSize = fontSize
	}
	return t
}

// PaneSplit renders a MyGo split whose divider keeps its border color on hover
// and drag, matching Herdr's chrome dividers. MyGo paints both states with the
// theme Accent, which is the near-black solid control color here, so the
// divider builds against a copy of the theme with Accent pinned to Border;
// each pane keeps the real theme.
func (p Palette) PaneSplit(c *ui.Context, build func(*ui.Context, *float32, func(), func()) ui.Element, size *float32, first, second func()) ui.Element {
	var preset *ui.Theme
	if p.IsDark {
		preset = darkSplitBorderTheme
	} else {
		preset = lightSplitBorderTheme
	}
	return p.themedSplit(c, build, size, first, second, c.Theme().Border, preset)
}

// PaneSplitFlush is PaneSplit for flush splits (SplitGap(0)) that paint no
// divider line at all: the accent is transparent, so neither hover nor drag
// draws the streak MyGo would otherwise paint inside the grip.
func (p Palette) PaneSplitFlush(c *ui.Context, build func(*ui.Context, *float32, func(), func()) ui.Element, size *float32, first, second func()) ui.Element {
	var preset *ui.Theme
	if p.IsDark {
		preset = darkSplitFlushTheme
	} else {
		preset = lightSplitFlushTheme
	}
	return p.themedSplit(c, build, size, first, second, ui.Transparent, preset)
}

// PaneSplitAccent is PaneSplit with a muted accent on the hovered or dragged
// divider.
func (p Palette) PaneSplitAccent(c *ui.Context, build func(*ui.Context, *float32, func(), func()) ui.Element, size *float32, first, second func()) ui.Element {
	var preset *ui.Theme
	if p.IsDark {
		preset = darkSplitAccentTheme
	} else {
		preset = lightSplitAccentTheme
	}
	return p.themedSplit(c, build, size, first, second, p.Accent.Alpha(0.45), preset)
}

func (p Palette) themedSplit(c *ui.Context, build func(*ui.Context, *float32, func(), func()) ui.Element, size *float32, first, second func(), dividerAccent ui.Color, preset *ui.Theme) ui.Element {
	base := c.Theme()
	var divider *ui.Theme
	if preset != nil && (base == darkUITheme || base == lightUITheme) {
		divider = preset
	} else {
		cp := *base
		cp.Accent = dividerAccent
		divider = &cp
	}
	c.SetTheme(divider)
	defer c.SetTheme(base)

	pane := func(render func()) func() {
		return func() {
			c.SetTheme(base)
			defer c.SetTheme(divider)
			render()
		}
	}
	return build(c, size, pane(first), pane(second))
}

// UITheme returns the matching MyGo *ui.Theme so built-in widgets
// (Command Palette, Editor, DiffView, Toast, Menus, Scrollbars) strictly follow GOrca's tokens.
func (p Palette) UITheme() *ui.Theme {
	if p.IsDark {
		return darkUITheme
	}
	return lightUITheme
}

// UIThemeForCode returns a *ui.Theme with the user's configured Editor/Diff font size applied.
func (p Palette) UIThemeForCode(fontSize int) *ui.Theme {
	if fontSize <= 0 || fontSize == DefaultCodeFontSize {
		if p.IsDark {
			return darkCodeTheme
		}
		return lightCodeTheme
	}
	return buildUITheme(p, float32(fontSize))
}

// TerminalThemes returns Herdr's exact Paper (Light) and Graphite (Dark) 16-color ANSI terminal themes
// with Background matched seamlessly to BgPanel (#ffffff / #17191d).
func TerminalThemes() (light, dark *terminal.Theme) {
	return termLightTheme, termDarkTheme
}

func buildTerminalDarkTheme() *terminal.Theme {
	return &terminal.Theme{
		Background: ui.Hex("#17191d"),
		Foreground: ui.Hex("#d2d4d9"),
		Selection:  ui.Hex("#394454"),
		Cursor:     ui.Hex("#d2d4d9"),
		CursorText: ui.Hex("#17191d"),
		Palette: [16]ui.Color{
			ui.Hex("#45484f"), ui.Hex("#dc8c95"), ui.Hex("#a6bd91"), ui.Hex("#d8be87"),
			ui.Hex("#96b2d7"), ui.Hex("#b5a2ce"), ui.Hex("#8cbdc3"), ui.Hex("#d2d4d9"),
			ui.Hex("#818793"), ui.Hex("#f0a5ad"), ui.Hex("#bad5a2"), ui.Hex("#ead2a1"),
			ui.Hex("#b0cbef"), ui.Hex("#cbb7e6"), ui.Hex("#a4d5db"), ui.Hex("#f0f0f2"),
		},
	}
}

func buildTerminalLightTheme() *terminal.Theme {
	return &terminal.Theme{
		Background: ui.Hex("#ffffff"),
		Foreground: ui.Hex("#25272c"),
		Selection:  ui.Hex("#cfdcf5"),
		Cursor:     ui.Hex("#25272c"),
		CursorText: ui.Hex("#ffffff"),
		Palette: [16]ui.Color{
			ui.Hex("#25272c"), ui.Hex("#c62a2a"), ui.Hex("#1a7f37"), ui.Hex("#8f5d00"),
			ui.Hex("#1f62d0"), ui.Hex("#7a45c8"), ui.Hex("#0f6f74"), ui.Hex("#5f6068"),
			ui.Hex("#7b7e87"), ui.Hex("#d1242f"), ui.Hex("#1f883d"), ui.Hex("#9a6700"),
			ui.Hex("#0969da"), ui.Hex("#8250df"), ui.Hex("#1b7c83"), ui.Hex("#111214"),
		},
	}
}

// HDivider draws a crisp 1px horizontal hairline divider.
func HDivider(c *ui.Context, col ui.Color) {
	ui.Box(c).FillWidth().Height(1).Shrink(0).Background(col)
}

// VDivider draws a crisp 1px vertical hairline divider.
func VDivider(c *ui.Context, col ui.Color) {
	ui.Box(c).Width(1).FillHeight().Shrink(0).Background(col)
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

// NormalizeTerminalTitle strips animated CLI spinner glyphs and status prefixes
// so high-frequency OSC title updates do not cause spurious UI invalidations.
func NormalizeTerminalTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for {
		trimmed := s
		for _, pfx := range []string{"π ", "[ ! ] ", "[ . ] ", "[!] ", "[.] ", ". ", "* "} {
			if strings.HasPrefix(trimmed, pfx) {
				trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, pfx))
			}
		}
		r, sz := utf8.DecodeRuneInString(trimmed)
		if r != utf8.RuneError && isTitleSpinnerRune(r) {
			trimmed = strings.TrimSpace(trimmed[sz:])
		}
		if trimmed == s {
			break
		}
		s = trimmed
	}
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		if isTitleSpinnerRune(r) {
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}

func isTitleSpinnerRune(r rune) bool {
	if r >= 0x2800 && r <= 0x28FF {
		return true
	}
	if r >= 0x25D0 && r <= 0x25D3 {
		return true
	}
	switch r {
	case '\u2722', '\u2733', '\u2736', '\u273B', '\u273D', '\u00B7':
		return true
	}
	return false
}
