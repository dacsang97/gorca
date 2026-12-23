package theme

import (
	"image"
	"math"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderSplitPair(pal Palette, accent bool) (idle, hover *image.RGBA) {
	percent := ui.NewSignal[float32](50)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(pal.UITheme())
		pane := func() { ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)) }
		build := pal.PaneSplit
		if accent {
			build = pal.PaneSplitAccent
		}
		build(ui.SplitPercent, percent, pane, pane)
	}, 600, 400)
	idle = tt.Image()
	tt.MoveTo(ui.Point{X: 300, Y: 200})
	hover = tt.Image()
	return idle, hover
}

func TestPaneSplitDividerHoverKeepsBorderColor(t *testing.T) {
	for _, pal := range []Palette{Light, Dark} {
		idle, hover := renderSplitPair(pal, false)
		for x := 298; x <= 302; x++ {
			if got, want := hover.RGBAAt(x, 200), idle.RGBAAt(x, 200); got != want {
				t.Errorf("dark=%v: chrome divider changed on hover at x=%d: got %v, want %v", pal.dark, x, got, want)
			}
		}
	}
}

func TestPaneSplitAccentDividerHoverShowsMutedAccent(t *testing.T) {
	for _, pal := range []Palette{Light, Dark} {
		idle, hover := renderSplitPair(pal, true)
		changed := 0
		for x := 298; x <= 302; x++ {
			pixel := hover.RGBAAt(x, 200)
			if pixel != idle.RGBAAt(x, 200) {
				changed++
				if int(pixel.B)-int(pixel.R) < 8 {
					t.Errorf("dark=%v: hovered accent divider has no visible blue tint: %v", pal.dark, pixel)
				}
			}
		}
		if changed != 1 {
			t.Errorf("dark=%v: hover changed %d pixels across the accent divider, want 1", pal.dark, changed)
		}
	}
}

func TestPaneSplitFlushPaintsNothingOnHover(t *testing.T) {
	for _, pal := range []Palette{Light, Dark} {
		width := ui.NewSignal[float32](300)
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(pal.UITheme())
			pane := func() { ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)) }
			pal.PaneSplitFlush(ui.Split, width, pane, pane).Gap(0)
		}, 600, 400)
		idle := tt.Image()
		tt.MoveTo(ui.Point{X: 300, Y: 200})
		hover := tt.Image()
		for x := 295; x <= 305; x++ {
			for y := 0; y < 400; y += 40 {
				if got, want := hover.RGBAAt(x, y), idle.RGBAAt(x, y); got != want {
					t.Errorf("dark=%v: flush divider painted on hover at (%d,%d): got %v, want %v", pal.dark, x, y, got, want)
				}
			}
		}
	}
}

func TestProjectBadgeColorTreatsOrcaDefaultAsAuto(t *testing.T) {
	cases := map[string]string{
		"":         "",
		"#737373":  "",
		"737373":   "",
		"blue":     "",
		"#5B8DEF":  "#5b8def",
		"#abc":     "#aabbcc",
		" 22a99a ": "#22a99a",
	}
	for in, want := range cases {
		if got := ProjectBadgeColor(in); got != want {
			t.Errorf("ProjectBadgeColor(%q) = %q, want %q", in, got, want)
		}
	}
	if ProjectColor("", 1) != SpaceColor(1) || ProjectColor("#5b8def", 0) != SpaceColor(1) {
		t.Fatal("ProjectColor must fall back to the auto color and honor a picked color")
	}
}

func TestSmallChromeTextContrast(t *testing.T) {
	luminance := func(c s.Color) float64 {
		channel := func(b uint8) float64 {
			v := float64(b) / 255
			if v <= 0.04045 {
				return v / 12.92
			}
			return math.Pow((v+0.055)/1.055, 2.4)
		}
		return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
	}
	contrastRatio := func(fg, bg s.Color) float64 {
		a, b := luminance(fg), luminance(bg)
		return (max(a, b) + 0.05) / (min(a, b) + 0.05)
	}
	for _, pal := range []Palette{Light, Dark} {
		for _, pair := range []struct {
			name string
			fg   s.Color
			bg   s.Color
			min  float64
		}{
			{"primary on panel", pal.TextPrimary, pal.BgPanel, 12.0},
			{"secondary on sidebar", pal.TextSecondary, pal.BgSidebar, 7.0},
			{"sidebar label", pal.TextMuted, pal.BgSidebar, 4.5},
			{"settings detail", pal.TextMuted, pal.BgSurface, 4.5},
			{"search placeholder", pal.TextPlaceholder, LayerAlpha(pal.BgSidebar, pal.FillTertiary), 3.0},
			{"hovered search placeholder", pal.TextPlaceholder, LayerAlpha(pal.BgSidebar, pal.FillSecondary), 2.9},
		} {
			if contrast := contrastRatio(pair.fg, pair.bg); contrast < pair.min {
				t.Errorf("dark=%v: %s contrast %.2f:1, want at least %.1f:1", pal.dark, pair.name, contrast, pair.min)
			}
		}

		// Guard against collapsing tiers into identical colors (e.g. TextSecondary == TextMuted == TextPlaceholder).
		cPrimary := contrastRatio(pal.TextPrimary, pal.BgSidebar)
		cSecondary := contrastRatio(pal.TextSecondary, pal.BgSidebar)
		cMuted := contrastRatio(pal.TextMuted, pal.BgSidebar)
		cPlaceholder := contrastRatio(pal.TextPlaceholder, pal.BgSidebar)
		cDisabled := contrastRatio(pal.TextDisabled, pal.BgSidebar)
		if !(cPrimary > cSecondary+3.0 && cSecondary > cMuted+1.8 && cMuted > cPlaceholder+0.7 && cPlaceholder > cDisabled+0.5) {
			t.Errorf("dark=%v: collapsed ink hierarchy (%.2f > %.2f > %.2f > %.2f > %.2f)",
				pal.dark, cPrimary, cSecondary, cMuted, cPlaceholder, cDisabled)
		}
	}
}

// Colors is the adaptive palette views use; native widgets it themes must
// follow the window's theme, not the zero dark flag of an adaptive copy.
func TestAdaptivePaletteNativeThemesFollowWindow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		window   *ui.Theme
		wantDark bool
		wantBg   s.Color
	}{
		{"dark", Dark.UITheme(), true, Dark.BgEditor},
		{"light", Light.UITheme(), false, Light.BgEditor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, size := range []int{0, DefaultCodeFontSize, 17} {
				tt := ui.NewTester(func() {
					c := ui.Current()
					c.SetTheme(tc.window)
					if got := Colors.UITheme(); got.Dark != tc.wantDark {
						t.Errorf("UITheme dark = %v, want %v", got.Dark, tc.wantDark)
					}
					code := Colors.UIThemeForCode(size)
					if code.Dark != tc.wantDark {
						t.Errorf("UIThemeForCode(%d) dark = %v, want %v", size, code.Dark, tc.wantDark)
					}
					if code.Background != tc.wantBg {
						t.Errorf("UIThemeForCode(%d) background = %v, want %v", size, code.Background, tc.wantBg)
					}
				}, 10, 10)
				tt.Frame()
			}
		})
	}
}

func TestOrcaInverseTooltipsAndDarkMenuHovers(t *testing.T) {
	dt := Dark.UITheme()
	for name, col := range map[string]s.Color{
		"Menu/Command Accent": dt.Accent,
		"Menu AccentHover":    dt.AccentHover,
		"List SurfaceHover":   dt.SurfaceHover,
	} {
		if col.R > 75 || col.G > 75 || col.B > 85 {
			t.Fatalf("%s is too bright for dark theme: %+v", name, col)
		}
	}
	if dt.Inverse != Dark.TextPrimary || dt.InverseText != Dark.BgPanel || dt.AccentText != Dark.SecondaryText {
		t.Fatalf("expected inverse tooltip and light menu text, got inverseText=%+v accentText=%+v", dt.InverseText, dt.AccentText)
	}
}

func TestOrcaSurfaceRolesFollowSystemAppearance(t *testing.T) {
	for _, tc := range []struct {
		dark                                                           bool
		panel, card, sidebar, tab, editor, primary, ink, muted, accent string
	}{
		{true, "#0a0a0a", "#171717", "#2a2a2a", "#383838", "#1e1e1e", "#e5e5e5", "#f0f0f0", "#acacac", "#404040"},
		{false, "#ffffff", "#ffffff", "#f5f5f5", "#dddddd", "#ffffff", "#171717", "#0a0a0a", "#696969", "#f5f5f5"},
	} {
		p := ForMode(ModeSystem, tc.dark)
		native := p.UITheme()
		for _, row := range []struct {
			name string
			got  s.Color
			want string
		}{
			{"background", native.Background, tc.panel},
			{"card", native.Surface, tc.card},
			{"sidebar", p.BgSidebar, tc.sidebar},
			{"active tab", p.BgTabActive, tc.tab},
			{"editor default", p.UIThemeForCode(0).Background, tc.editor},
			{"editor custom size", p.UIThemeForCode(17).Background, tc.editor},
			{"primary", p.Solid, tc.primary},
			{"foreground", native.Text, tc.ink},
			{"muted", native.TextMuted, tc.muted},
			{"selection", native.Accent, tc.accent},
			{"tooltip", native.Inverse, tc.ink},
			{"tooltip text", native.InverseText, tc.panel},
		} {
			if row.got != s.Hex(row.want) {
				t.Errorf("dark=%v %s = %v, want %s", tc.dark, row.name, row.got, row.want)
			}
		}
	}
}

func TestOrcaTerminalDefaults(t *testing.T) {
	light, dark := TerminalThemes()
	if dark.Background != s.Hex("#282c34") || dark.Selection != s.Hex("#5a7898") || dark.Palette[4] != s.Hex("#81a2be") || dark.CursorText != dark.Background {
		t.Error("dark terminal should use Ghostty Default Style Dark")
	}
	if light.Background != s.Hex("#ffffff") || light.Selection != s.Hex("#accef7") || light.Palette[3] != s.Hex("#8e7700") || light.CursorText != light.Background {
		t.Error("light terminal should use Orca's contrast-adjusted Tango Light")
	}
}

func relLuminance(c s.Color) float64 {
	lin := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

func contrastRatio(a, b s.Color) float64 {
	la, lb := relLuminance(a), relLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// A link was drawn in the window theme's Accent, a selected-row fill: 1.76:1 on the dark chat and
// 1.09:1 on the light one. It must read on the canvas and on the user's bubble in both themes.
func TestMarkdownLinksReadOnTheChatInBothThemes(t *testing.T) {
	for name, pal := range map[string]Palette{"dark": Dark, "light": Light} {
		link := pal.Accent
		for surface, bg := range map[string]s.Color{"canvas": pal.ChatCanvas, "user bubble": pal.ChatUser, "panel": pal.BgPanel} {
			if r := contrastRatio(link, bg); r < 4.5 {
				t.Errorf("%s link on %s: %.2f:1, want at least 4.5:1", name, surface, r)
			}
		}
	}
}
