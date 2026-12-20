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

// Palette maps Orca main.css roles to native workbench surfaces and controls.
type Palette struct {
	IsDark                                                      bool
	GitAdded, GitModified, GitDeleted, GitRenamed, GitUntracked ui.Color

	// Orca uses separate app canvas, shell frame and pane backgrounds.
	BgBase          ui.Color
	BgChrome        ui.Color
	BgSidebar       ui.Color
	BgPanel         ui.Color
	BgSurface       ui.Color
	BgSurfaceAlt    ui.Color
	BgElevated      ui.Color
	BgMask          ui.Color
	BgEditor        ui.Color
	BgTabActive     ui.Color
	BgSidebarActive ui.Color
	BgInput         ui.Color
	BgAccent        ui.Color
	BgMenuHover     ui.Color
	InputBorder     ui.Color
	FloatingBorder  ui.Color
	SecondaryText   ui.Color
	DangerText      ui.Color

	ChatCanvas         ui.Color
	ChatUser           ui.Color
	ChatUserBorder     ui.Color
	ChatText           ui.Color
	ChatComposer       ui.Color
	ChatComposerBorder ui.Color

	FillQuaternary ui.Color
	FillTertiary   ui.Color
	FillSecondary  ui.Color
	Fill           ui.Color
	BgHover        ui.Color
	BgActive       ui.Color
	BgBadge        ui.Color

	// Hairline borders & dividers
	Split        ui.Color // ultra-subtle internal row separator
	BorderSubtle ui.Color // hairline card/panel divider
	Border       ui.Color // default control outline
	BorderStrong ui.Color // emphasized control outline
	BorderFocus  ui.Color // keyboard focus border & ring

	// Typography & icon ink hierarchy
	TextPrimary     ui.Color // headings, primary body, active tab/nav ink
	TextSecondary   ui.Color // labels, inactive nav/tabs, hovered action icons
	TextMuted       ui.Color // descriptions, rest action icons, timestamps, breadcrumbs
	TextPlaceholder ui.Color // input placeholders
	TextDisabled    ui.Color // disabled text & icons

	// Primary actions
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

	// Agent urgency tokens
	UrgencyBlocked ui.Color
	UrgencyDone    ui.Color
	UrgencyWorking ui.Color
	UrgencyIdle    ui.Color
}

var Dark = orcaPalette(Palette{
	IsDark:          true,
	BgBase:          ui.Hex("#171717"),
	BgChrome:        ui.Hex("#2a2a2a"),
	BgPanel:         ui.Hex("#0a0a0a"),
	BgSurface:       ui.Hex("#171717"),
	BgSurfaceAlt:    ui.Hex("#262626"),
	BgEditor:        ui.Hex("#1e1e1e"),
	BgSidebarActive: ui.Hex("#353535"),
	BgAccent:        ui.Hex("#404040"),
	BgMenuHover:     ui.RGBA(255, 255, 255, .14),
	Border:          ui.RGBA(255, 255, 255, .07),
	InputBorder:     ui.RGBA(255, 255, 255, .15),
	BorderFocus:     ui.Hex("#737373"),
	TextPrimary:     ui.Hex("#f0f0f0"),
	TextSecondary:   ui.Hex("#cecece"),
	TextMuted:       ui.Hex("#acacac"),
	TextPlaceholder: ui.Hex("#929292"),
	TextDisabled:    ui.Hex("#696969"),
	Solid:           ui.Hex("#e5e5e5"),
	SolidText:       ui.Hex("#171717"),
	SecondaryText:   ui.Hex("#f0f0f0"),
	Accent:          ui.Hex("#4493f8"),
	Success:         ui.Hex("#86efac"),
	Warning:         ui.Hex("#eab308"),
	Danger:          ui.Hex("#ff6568"),
	DangerText:      ui.Hex("#450a0a"),
	UrgencyBlocked:  ui.Hex("#ffb86a"),
	UrgencyDone:     ui.Hex("#51a2ff"),
	UrgencyWorking:  ui.Hex("#fdc700"),
})

var Light = orcaPalette(Palette{
	BgBase:          ui.Hex("#fafafa"),
	BgChrome:        ui.Hex("#f5f5f5"),
	BgPanel:         ui.Hex("#ffffff"),
	BgSurface:       ui.Hex("#ffffff"),
	BgSurfaceAlt:    ui.Hex("#f5f5f5"),
	BgEditor:        ui.Hex("#ffffff"),
	BgSidebarActive: ui.Hex("#eaeaea"),
	BgAccent:        ui.Hex("#f5f5f5"),
	BgMenuHover:     ui.RGBA(0, 0, 0, .08),
	Border:          ui.Hex("#e5e5e5"),
	InputBorder:     ui.Hex("#e5e5e5"),
	BorderFocus:     ui.Hex("#a1a1a1"),
	TextPrimary:     ui.Hex("#0a0a0a"),
	TextSecondary:   ui.Hex("#414141"),
	TextMuted:       ui.Hex("#696969"),
	TextPlaceholder: ui.Hex("#7c7c7c"),
	TextDisabled:    ui.Hex("#ababab"),
	Solid:           ui.Hex("#171717"),
	SolidText:       ui.Hex("#fafafa"),
	SecondaryText:   ui.Hex("#171717"),
	Accent:          ui.Hex("#0969da"),
	Success:         ui.Hex("#147638"),
	Warning:         ui.Hex("#ca8a04"),
	Danger:          ui.Hex("#e40014"),
	DangerText:      ui.Hex("#ffffff"),
	UrgencyBlocked:  ui.Hex("#ca3500"),
	UrgencyDone:     ui.Hex("#2b7fff"),
	UrgencyWorking:  ui.Hex("#a65f00"),
})

// Keep translucent CSS mixes relative to their actual parent surface.
func orcaPalette(p Palette) Palette {
	ink := ui.Hex("#000000")
	p.GitAdded, p.GitModified, p.GitDeleted = ui.Hex("#587c0c"), ui.Hex("#895503"), ui.Hex("#ad0707")
	p.GitRenamed, p.GitUntracked = ui.Hex("#007acc"), ui.Hex("#007100")
	p.BgTabActive = p.BgPanel.Mix(p.TextPrimary, .14)
	p.ChatCanvas = p.BgPanel
	p.ChatUser = p.ChatCanvas.Mix(p.TextPrimary, .04)
	p.ChatUserBorder = p.TextPrimary.Alpha(.07)
	p.ChatComposer = p.ChatCanvas
	p.ChatComposerBorder = p.TextPrimary.Alpha(.11)
	if p.IsDark {
		ink = ui.Hex("#ffffff")
		p.GitAdded, p.GitModified, p.GitDeleted = ui.Hex("#81b88b"), ui.Hex("#e2c08d"), ui.Hex("#c74e39")
		p.GitRenamed, p.GitUntracked = ui.Hex("#73c991"), ui.Hex("#73c991")
		p.BgInput = p.InputBorder.Alpha(.30)
		p.BgTabActive = p.BgPanel.Mix(p.TextPrimary, .20)
		p.ChatCanvas = ui.Hex("#151515") // 5% foreground, CSS rounds half channels down.
		p.ChatUser = p.ChatCanvas.Mix(p.TextPrimary, .07)
		p.ChatUserBorder = p.TextPrimary.Alpha(.06)
		p.ChatComposer = p.TextPrimary.Alpha(.04)
		p.ChatComposerBorder = p.TextPrimary.Alpha(.09)
	}
	p.ChatText = p.ChatCanvas.Mix(p.TextPrimary, .88)
	p.BgSidebar, p.BgElevated = p.BgChrome, p.BgSurface
	p.BgMask = ui.RGBA(0, 0, 0, .55)
	p.FillQuaternary, p.FillTertiary = ink.Alpha(.025), ink.Alpha(.05)
	p.FillSecondary, p.Fill = ink.Alpha(.10), ink.Alpha(.15)
	p.BgHover, p.BgActive, p.BgBadge = p.FillTertiary, p.FillSecondary, p.BgSurfaceAlt
	p.Split, p.BorderSubtle, p.BorderStrong = p.Border, p.Border, ink.Alpha(.22)
	p.FloatingBorder = ink.Alpha(.14)
	p.SolidHover, p.SolidActive = p.Solid.Alpha(.90), p.Solid.Alpha(.80)
	p.AccentHover, p.AccentSoft = p.Accent.Mix(p.TextPrimary, .12), p.Accent.Alpha(.12)
	p.AccentMuted = p.BgPanel.Mix(p.Accent, .30)
	p.Info = p.Accent
	p.InfoSoft, p.InfoBorder = p.Info.Alpha(.10), p.Info.Alpha(.25)
	p.SuccessSoft, p.SuccessBorder = p.Success.Alpha(.10), p.Success.Alpha(.25)
	p.WarningSoft, p.WarningBorder = p.Warning.Alpha(.10), p.Warning.Alpha(.25)
	if !p.IsDark {
		p.Warning = p.Warning.Mix(p.TextPrimary, .30) // --status-warning-text
	}
	p.DangerSoft, p.DangerBorder = p.Danger.Alpha(.10), p.Danger.Alpha(.25)
	p.UrgencyIdle = p.TextMuted
	return p
}

// SpaceColorChoice is one named project color offered in the sidebar menu.
type SpaceColorChoice struct {
	Name string
	Hex  string
}

// SpaceColorChoices are the six project badge colors in auto-assignment order.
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

// SpaceColor returns a deterministic project badge color for index i.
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
// the automatic color for its sidebar position.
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

// GitDecoration resolves Orca's file decoration colors for Git short marks.
func (p Palette) GitDecoration(mark string) ui.Color {
	switch mark {
	case "A":
		return p.GitAdded
	case "M":
		return p.GitModified
	case "D":
		return p.GitDeleted
	case "U":
		return p.Danger
	case "C", "R":
		return p.GitRenamed
	case "?":
		return p.GitUntracked
	default:
		return p.TextMuted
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
	} else {
		t = ui.LightTheme()
	}
	t.InactiveAccent = p.BgSurfaceAlt
	t.Inverse, t.InverseText = p.TextPrimary, p.BgPanel
	t.Dark = p.IsDark
	t.Background = p.BgPanel
	t.Surface = p.BgSurface
	t.SurfacePressed = p.BgActive
	t.Border = p.Border
	t.Text = p.TextPrimary
	t.TextMuted = p.TextMuted
	// MyGo uses Accent as a selected row fill, distinct from link ink.
	t.SurfaceHover = p.BgAccent
	t.Accent = p.BgAccent
	t.AccentHover = p.BgAccent.Mix(p.TextPrimary, .06)
	t.AccentPressed = p.BgAccent.Mix(p.TextPrimary, .10)
	t.AccentText = p.SecondaryText
	t.Danger = p.Danger
	t.Warning = p.Warning
	t.Success = p.Success
	t.Selection = p.AccentMuted
	t.Focus = p.BorderFocus.Alpha(.5)
	t.FocusRingWidth = 3
	t.FocusRingOffset = 0
	t.Radius = RadiusMD
	t.Scrollbar = p.FillSecondary
	t.ScrollbarWidth = 6
	if fontSize != 0 {
		t.Background = p.BgEditor
	}
	if fontSize >= 10 && fontSize <= 28 {
		t.FontSize = fontSize
	}
	return t
}

// PaneSplit renders a MyGo split whose divider keeps its border color on hover
// and drag. MyGo paints both states with the theme accent, so the divider uses
// a theme copy with its accent pinned to the border; each pane keeps the real
// theme.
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

// TerminalThemes follows Orca shared/terminal-themes/defaults.ts.
func TerminalThemes() (light, dark *terminal.Theme) {
	return termLightTheme, termDarkTheme
}

func buildTerminalDarkTheme() *terminal.Theme {
	return &terminal.Theme{
		Background: ui.Hex("#282c34"), Foreground: ui.Hex("#ffffff"),
		Cursor: ui.Hex("#ffffff"), CursorText: ui.Hex("#282c34"), Selection: ui.Hex("#5a7898"),
		Palette: [16]ui.Color{
			ui.Hex("#1d1f21"), ui.Hex("#cc6666"), ui.Hex("#b5bd68"), ui.Hex("#f0c674"),
			ui.Hex("#81a2be"), ui.Hex("#b294bb"), ui.Hex("#8abeb7"), ui.Hex("#c5c8c6"),
			ui.Hex("#666666"), ui.Hex("#d54e53"), ui.Hex("#b9ca4a"), ui.Hex("#e7c547"),
			ui.Hex("#7aa6da"), ui.Hex("#c397d8"), ui.Hex("#70c0b1"), ui.Hex("#eaeaea"),
		},
	}
}

func buildTerminalLightTheme() *terminal.Theme {
	return &terminal.Theme{
		Background: ui.Hex("#ffffff"), Foreground: ui.Hex("#2e3434"),
		Cursor: ui.Hex("#2e3434"), CursorText: ui.Hex("#ffffff"), Selection: ui.Hex("#accef7"),
		Palette: [16]ui.Color{
			ui.Hex("#2e3436"), ui.Hex("#cc0000"), ui.Hex("#4e9a06"), ui.Hex("#8e7700"),
			ui.Hex("#3465a4"), ui.Hex("#75507b"), ui.Hex("#05727e"), ui.Hex("#6a6a6a"),
			ui.Hex("#555753"), ui.Hex("#ef2929"), ui.Hex("#1b7a1b"), ui.Hex("#6d5a00"),
			ui.Hex("#204a87"), ui.Hex("#ad7fa8"), ui.Hex("#034b50"), ui.Hex("#3d3d3d"),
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
