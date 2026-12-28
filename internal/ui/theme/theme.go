package theme

import (
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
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
//
// Dark and Light hold concrete colors. Colors, which views use, holds each
// pair as one color that follows the window's theme as it paints, so a style
// made once needs no binding to change with the theme.
type Palette struct {
	dark                                                        bool
	adaptive                                                    bool // Colors: dark follows the window theme
	GitAdded, GitModified, GitDeleted, GitRenamed, GitUntracked style.Color

	// Orca uses separate app canvas, shell frame and pane backgrounds.
	BgBase          style.Color
	BgChrome        style.Color
	BgSidebar       style.Color
	BgPanel         style.Color
	BgSurface       style.Color
	BgSurfaceAlt    style.Color
	BgElevated      style.Color
	BgMask          style.Color
	BgEditor        style.Color
	BgTabActive     style.Color
	BgSidebarActive style.Color
	BgInput         style.Color
	BgAccent        style.Color
	BgMenuHover     style.Color
	InputBorder     style.Color
	FloatingBorder  style.Color
	SecondaryText   style.Color
	DangerText      style.Color

	ChatCanvas         style.Color
	ChatUser           style.Color
	ChatUserBorder     style.Color
	ChatText           style.Color
	ChatComposer       style.Color
	ChatComposerBorder style.Color

	FillQuaternary style.Color
	FillTertiary   style.Color
	FillSecondary  style.Color
	Fill           style.Color
	BgHover        style.Color
	BgActive       style.Color
	BgBadge        style.Color

	// Hairline borders & dividers
	Split        style.Color // ultra-subtle internal row separator
	BorderSubtle style.Color // hairline card/panel divider
	Border       style.Color // default control outline
	BorderStrong style.Color // emphasized control outline
	BorderFocus  style.Color // keyboard focus border & ring

	// Typography & icon ink hierarchy
	TextPrimary     style.Color // headings, primary body, active tab/nav ink
	TextSecondary   style.Color // labels, inactive nav/tabs, hovered action icons
	TextMuted       style.Color // descriptions, rest action icons, timestamps, breadcrumbs
	TextPlaceholder style.Color // input placeholders
	TextDisabled    style.Color // disabled text & icons

	// Primary actions
	Solid       style.Color // primary CTA rest fill
	SolidHover  style.Color // primary CTA hover fill
	SolidActive style.Color // primary CTA pressed fill
	SolidText   style.Color // primary CTA foreground

	// Restrained brand accent (focus rings, active indicators, selection, links)
	Accent      style.Color
	AccentHover style.Color
	AccentMuted style.Color
	AccentSoft  style.Color

	// Semantic status tokens (each with soft surface tint + subtle border)
	Info          style.Color
	InfoSoft      style.Color
	InfoBorder    style.Color
	Success       style.Color
	SuccessSoft   style.Color
	SuccessBorder style.Color
	Warning       style.Color
	WarningSoft   style.Color
	WarningBorder style.Color
	Danger        style.Color
	DangerSoft    style.Color
	DangerBorder  style.Color

	// Agent urgency tokens
	UrgencyBlocked style.Color
	UrgencyDone    style.Color
	UrgencyWorking style.Color
	UrgencyIdle    style.Color

	// Status glyph fills, brighter than the inks above: they are never text.
	AgentQuestion style.Color
	AgentWorking  style.Color
}

var Dark = orcaPalette(Palette{
	dark:            true,
	BgBase:          style.Hex("#171717"),
	BgChrome:        style.Hex("#2a2a2a"),
	BgPanel:         style.Hex("#0a0a0a"),
	BgSurface:       style.Hex("#171717"),
	BgSurfaceAlt:    style.Hex("#262626"),
	BgEditor:        style.Hex("#1e1e1e"),
	BgSidebarActive: style.Hex("#353535"),
	BgAccent:        style.Hex("#404040"),
	BgMenuHover:     style.RGBA(255, 255, 255, .14),
	Border:          style.RGBA(255, 255, 255, .07),
	InputBorder:     style.RGBA(255, 255, 255, .15),
	BorderFocus:     style.Hex("#737373"),
	TextPrimary:     style.Hex("#f0f0f0"),
	TextSecondary:   style.Hex("#cecece"),
	TextMuted:       style.Hex("#acacac"),
	TextPlaceholder: style.Hex("#929292"),
	TextDisabled:    style.Hex("#696969"),
	Solid:           style.Hex("#e5e5e5"),
	SolidText:       style.Hex("#171717"),
	SecondaryText:   style.Hex("#f0f0f0"),
	Accent:          style.Hex("#4493f8"),
	Success:         style.Hex("#86efac"),
	Warning:         style.Hex("#eab308"),
	Danger:          style.Hex("#ff6568"),
	DangerText:      style.Hex("#450a0a"),
	UrgencyBlocked:  style.Hex("#ffb86a"),
	UrgencyDone:     style.Hex("#51a2ff"),
	UrgencyWorking:  style.Hex("#fdc700"),
	AgentQuestion:   style.Hex("#ff6900"),
	AgentWorking:    style.Hex("#f0b100"),
})

var Light = orcaPalette(Palette{
	BgBase:          style.Hex("#fafafa"),
	BgChrome:        style.Hex("#f5f5f5"),
	BgPanel:         style.Hex("#ffffff"),
	BgSurface:       style.Hex("#ffffff"),
	BgSurfaceAlt:    style.Hex("#f5f5f5"),
	BgEditor:        style.Hex("#ffffff"),
	BgSidebarActive: style.Hex("#eaeaea"),
	BgAccent:        style.Hex("#f5f5f5"),
	BgMenuHover:     style.RGBA(0, 0, 0, .08),
	Border:          style.Hex("#e5e5e5"),
	InputBorder:     style.Hex("#e5e5e5"),
	BorderFocus:     style.Hex("#a1a1a1"),
	TextPrimary:     style.Hex("#0a0a0a"),
	TextSecondary:   style.Hex("#414141"),
	TextMuted:       style.Hex("#696969"),
	TextPlaceholder: style.Hex("#7c7c7c"),
	TextDisabled:    style.Hex("#ababab"),
	Solid:           style.Hex("#171717"),
	SolidText:       style.Hex("#fafafa"),
	SecondaryText:   style.Hex("#171717"),
	Accent:          style.Hex("#0969da"),
	Success:         style.Hex("#147638"),
	Warning:         style.Hex("#ca8a04"),
	Danger:          style.Hex("#e40014"),
	DangerText:      style.Hex("#ffffff"),
	UrgencyBlocked:  style.Hex("#ca3500"),
	UrgencyDone:     style.Hex("#2b7fff"),
	UrgencyWorking:  style.Hex("#a65f00"),
	AgentQuestion:   style.Hex("#f54900"),
	AgentWorking:    style.Hex("#f0b100"),
})

// Keep translucent CSS mixes relative to their actual parent surface.
func orcaPalette(p Palette) Palette {
	ink := style.Hex("#000000")
	p.GitAdded, p.GitModified, p.GitDeleted = style.Hex("#587c0c"), style.Hex("#895503"), style.Hex("#ad0707")
	p.GitRenamed, p.GitUntracked = style.Hex("#007acc"), style.Hex("#007100")
	p.BgTabActive = p.BgPanel.Mix(p.TextPrimary, .14)
	p.ChatCanvas = p.BgPanel
	p.ChatUser = p.ChatCanvas.Mix(p.TextPrimary, .04)
	p.ChatUserBorder = p.TextPrimary.Alpha(.07)
	p.ChatComposer = p.ChatCanvas
	p.ChatComposerBorder = p.TextPrimary.Alpha(.11)
	if p.dark {
		ink = style.Hex("#ffffff")
		p.GitAdded, p.GitModified, p.GitDeleted = style.Hex("#81b88b"), style.Hex("#e2c08d"), style.Hex("#c74e39")
		p.GitRenamed, p.GitUntracked = style.Hex("#73c991"), style.Hex("#73c991")
		p.BgInput = p.InputBorder.Alpha(.30)
		p.BgTabActive = p.BgPanel.Mix(p.TextPrimary, .20)
		p.ChatCanvas = style.Hex("#151515") // 5% foreground, CSS rounds half channels down.
		p.ChatUser = p.ChatCanvas.Mix(p.TextPrimary, .07)
		p.ChatUserBorder = p.TextPrimary.Alpha(.06)
		p.ChatComposer = p.TextPrimary.Alpha(.04)
		p.ChatComposerBorder = p.TextPrimary.Alpha(.09)
	}
	p.ChatText = p.ChatCanvas.Mix(p.TextPrimary, .88)
	p.BgSidebar, p.BgElevated = p.BgChrome, p.BgSurface
	p.BgMask = style.RGBA(0, 0, 0, .55)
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
	if !p.dark {
		p.Warning = p.Warning.Mix(p.TextPrimary, .30) // --status-warning-text
	}
	p.DangerSoft, p.DangerBorder = p.Danger.Alpha(.10), p.Danger.Alpha(.25)
	p.UrgencyIdle = p.TextMuted
	return p
}

// Colors is the palette of views: it shows Light or Dark, whichever theme
// the window has.
var Colors = adaptivePalette(Light, Dark)

func adaptivePalette(light, dark Palette) Palette {
	var out Palette
	out.adaptive = true
	l, d, o := reflect.ValueOf(light), reflect.ValueOf(dark), reflect.ValueOf(&out).Elem()
	for i := range o.NumField() {
		if o.Field(i).Type() == reflect.TypeFor[style.Color]() {
			o.Field(i).Set(reflect.ValueOf(style.LightDark(l.Field(i).Interface().(style.Color), d.Field(i).Interface().(style.Color))))
		}
	}
	return out
}

// IsDark reports whether the window shows the dark theme. Call it in a
// binding, which then follows the theme; colors follow it by themselves.
func IsDark() bool { return ui.Current().Theme().Dark }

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
func SpaceColor(i int) style.Color {
	if i < 0 {
		i = -i
	}
	return style.Hex(SpaceColorChoices[i%len(SpaceColorChoices)].Hex)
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
func ProjectColor(badge string, autoIdx int) style.Color {
	if hex := ProjectBadgeColor(badge); hex != "" {
		return style.Hex(hex)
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
func (p Palette) GitDecoration(mark string) style.Color {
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

func (p Palette) UrgencyColor(u state.Urgency) style.Color {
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
	darkSplitFlushTheme   = cloneThemeWithAccent(darkUITheme, style.Transparent)
	lightSplitFlushTheme  = cloneThemeWithAccent(lightUITheme, style.Transparent)
	darkSplitAccentTheme  = cloneThemeWithAccent(darkUITheme, Dark.Accent.Alpha(0.45))
	lightSplitAccentTheme = cloneThemeWithAccent(lightUITheme, Light.Accent.Alpha(0.45))

	termLightTheme = buildTerminalLightTheme()
	termDarkTheme  = buildTerminalDarkTheme()
)

func cloneThemeWithAccent(base *ui.Theme, accent style.Color) *ui.Theme {
	cp := *base
	cp.Accent = accent
	return &cp
}

func buildUITheme(p Palette, fontSize float32) *ui.Theme {
	var t *ui.Theme
	if p.dark {
		t = ui.DarkTheme()
	} else {
		t = ui.LightTheme()
	}
	t.InactiveAccent = p.BgSurfaceAlt
	t.Inverse, t.InverseText = p.TextPrimary, p.BgPanel
	t.Dark = p.dark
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

// SplitBuilder is one of MyGo's splits: ui.Split, ui.SplitVertical and their
// percent forms.
type SplitBuilder func(size *ui.Signal[float32], first, second func()) *ui.SplitElement

// PaneSplit makes a split whose divider keeps its border color on hover and
// drag. MyGo paints both states with the theme's accent, so the split shows in
// a copy of the theme with that accent, and its panes in the window's theme.
func (p Palette) PaneSplit(build SplitBuilder, size *ui.Signal[float32], first, second func()) *ui.SplitElement {
	return themedSplit(build, size, first, second, darkSplitBorderTheme, lightSplitBorderTheme)
}

// PaneSplitFlush is PaneSplit for flush splits (Gap(0)) that paint no divider
// line at all, not even while hovered or dragged.
func (p Palette) PaneSplitFlush(build SplitBuilder, size *ui.Signal[float32], first, second func()) *ui.SplitElement {
	return themedSplit(build, size, first, second, darkSplitFlushTheme, lightSplitFlushTheme)
}

// PaneSplitAccent is PaneSplit with a muted accent on the hovered or dragged
// divider.
func (p Palette) PaneSplitAccent(build SplitBuilder, size *ui.Signal[float32], first, second func()) *ui.SplitElement {
	return themedSplit(build, size, first, second, darkSplitAccentTheme, lightSplitAccentTheme)
}

func themedSplit(build SplitBuilder, size *ui.Signal[float32], first, second func(), dark, light *ui.Theme) *ui.SplitElement {
	c := ui.Current()
	pick := func(dark, light *ui.Theme) func() *ui.Theme {
		return func() *ui.Theme {
			if c.Theme().Dark {
				return dark
			}
			return light
		}
	}
	fill := style.Of(style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0), style.Background(style.Transparent))
	pane := func(render func()) func() {
		return func() { ui.Themed(pick(darkUITheme, lightUITheme)).Style(fill).Children(render) }
	}
	var split *ui.SplitElement
	ui.Themed(pick(dark, light)).Style(fill, style.Grow(1)).Children(func() {
		split = build(size, pane(first), pane(second))
		split.Style(style.Width(style.Fill), style.Height(style.Fill))
	})
	return split
}

// UITheme returns the matching MyGo *ui.Theme so built-in widgets
// (Command Palette, Editor, DiffView, Toast, Menus, Scrollbars) strictly follow GOrca's tokens.
func (p Palette) UITheme() *ui.Theme {
	if p.isDark() {
		return darkUITheme
	}
	return lightUITheme
}

// UIThemeForCode returns a *ui.Theme with the user's configured Editor/Diff font size applied.
func (p Palette) UIThemeForCode(fontSize int) *ui.Theme {
	dark := p.isDark()
	if fontSize <= 0 || fontSize == DefaultCodeFontSize {
		if dark {
			return darkCodeTheme
		}
		return lightCodeTheme
	}
	if dark {
		return buildUITheme(Dark, float32(fontSize))
	}
	return buildUITheme(Light, float32(fontSize))
}

// isDark reports whether the palette is dark now: an adaptive palette
// follows the window theme, a concrete one keeps its own.
func (p Palette) isDark() bool {
	if p.adaptive {
		return IsDark()
	}
	return p.dark
}

// TerminalThemes follows Orca shared/terminal-themes/defaults.ts.
func TerminalThemes() (light, dark *terminal.Theme) {
	return termLightTheme, termDarkTheme
}

func buildTerminalDarkTheme() *terminal.Theme {
	return &terminal.Theme{
		Background: style.Hex("#282c34"), Foreground: style.Hex("#ffffff"),
		Cursor: style.Hex("#ffffff"), CursorText: style.Hex("#282c34"), Selection: style.Hex("#5a7898"),
		Palette: [16]style.Color{
			style.Hex("#1d1f21"), style.Hex("#cc6666"), style.Hex("#b5bd68"), style.Hex("#f0c674"),
			style.Hex("#81a2be"), style.Hex("#b294bb"), style.Hex("#8abeb7"), style.Hex("#c5c8c6"),
			style.Hex("#666666"), style.Hex("#d54e53"), style.Hex("#b9ca4a"), style.Hex("#e7c547"),
			style.Hex("#7aa6da"), style.Hex("#c397d8"), style.Hex("#70c0b1"), style.Hex("#eaeaea"),
		},
	}
}

func buildTerminalLightTheme() *terminal.Theme {
	return &terminal.Theme{
		Background: style.Hex("#ffffff"), Foreground: style.Hex("#2e3434"),
		Cursor: style.Hex("#2e3434"), CursorText: style.Hex("#ffffff"), Selection: style.Hex("#accef7"),
		Palette: [16]style.Color{
			style.Hex("#2e3436"), style.Hex("#cc0000"), style.Hex("#4e9a06"), style.Hex("#8e7700"),
			style.Hex("#3465a4"), style.Hex("#75507b"), style.Hex("#05727e"), style.Hex("#6a6a6a"),
			style.Hex("#555753"), style.Hex("#ef2929"), style.Hex("#1b7a1b"), style.Hex("#6d5a00"),
			style.Hex("#204a87"), style.Hex("#ad7fa8"), style.Hex("#034b50"), style.Hex("#3d3d3d"),
		},
	}
}

// HDivider draws a crisp 1px horizontal hairline divider.
func HDivider(col style.Color) {
	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.NoShrink(true), style.Background(col))
}

// VDivider draws a crisp 1px vertical hairline divider.
func VDivider(col style.Color) {
	ui.Box().Style(style.Width(1), style.Height(style.Fill), style.NoShrink(true), style.Background(col))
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
