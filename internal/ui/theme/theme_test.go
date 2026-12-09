package theme

import (
	"image"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func renderSplitPair(pal Palette, accent bool) (idle, hover *image.RGBA) {
	percent := float32(50)
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(pal.UITheme())
		pane := func() { ui.Box(c).Fill() }
		build := pal.PaneSplit
		if accent {
			build = pal.PaneSplitAccent
		}
		build(c, ui.SplitPercent, &percent, pane, pane).Fill()
	}, 600, 400)
	idle = tt.Image()
	tt.Move(300, 200)
	hover = tt.Image()
	return idle, hover
}

func TestPaneSplitDividerHoverKeepsBorderColor(t *testing.T) {
	for _, pal := range []Palette{Light, Dark} {
		idle, hover := renderSplitPair(pal, false)
		for x := 298; x <= 302; x++ {
			if got, want := hover.RGBAAt(x, 200), idle.RGBAAt(x, 200); got != want {
				t.Errorf("dark=%v: chrome divider changed on hover at x=%d: got %v, want %v", pal.IsDark, x, got, want)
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
					t.Errorf("dark=%v: hovered accent divider has no visible blue tint: %v", pal.IsDark, pixel)
				}
			}
		}
		if changed != 1 {
			t.Errorf("dark=%v: hover changed %d pixels across the accent divider, want 1", pal.IsDark, changed)
		}
	}
}

func TestPaneSplitFlushPaintsNothingOnHover(t *testing.T) {
	for _, pal := range []Palette{Light, Dark} {
		width := float32(300)
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(pal.UITheme())
			pane := func() { ui.Box(c).Fill() }
			pal.PaneSplitFlush(c, ui.Split, &width, pane, pane).SplitGap(0).Fill()
		}, 600, 400)
		idle := tt.Image()
		tt.Move(300, 200)
		hover := tt.Image()
		for x := 295; x <= 305; x++ {
			for y := 0; y < 400; y += 40 {
				if got, want := hover.RGBAAt(x, y), idle.RGBAAt(x, y); got != want {
					t.Errorf("dark=%v: flush divider painted on hover at (%d,%d): got %v, want %v", pal.IsDark, x, y, got, want)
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
	luminance := func(c ui.Color) float64 {
		channel := func(b uint8) float64 {
			v := float64(b) / 255
			if v <= 0.04045 {
				return v / 12.92
			}
			return math.Pow((v+0.055)/1.055, 2.4)
		}
		return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
	}
	contrastRatio := func(fg, bg ui.Color) float64 {
		a, b := luminance(fg), luminance(bg)
		return (max(a, b) + 0.05) / (min(a, b) + 0.05)
	}
	for _, pal := range []Palette{Light, Dark} {
		for _, pair := range []struct {
			name string
			fg   ui.Color
			bg   ui.Color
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
				t.Errorf("dark=%v: %s contrast %.2f:1, want at least %.1f:1", pal.IsDark, pair.name, contrast, pair.min)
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
				pal.IsDark, cPrimary, cSecondary, cMuted, cPlaceholder, cDisabled)
		}
	}
}

func TestDarkUIThemeKeepsTooltipsAndMenuHoversDark(t *testing.T) {
	dt := Dark.UITheme()
	for name, col := range map[string]ui.Color{
		"Tooltip/Toast Inverse": dt.Inverse,
		"Menu/Command Accent":   dt.Accent,
		"Menu AccentHover":      dt.AccentHover,
		"List SurfaceHover":     dt.SurfaceHover,
	} {
		if col.R > 75 || col.G > 75 || col.B > 85 {
			t.Fatalf("%s is too bright for dark theme: %+v", name, col)
		}
	}
	if dt.InverseText.R < 200 || dt.AccentText.R < 200 {
		t.Fatalf("expected crisp light text on dark tooltip and menu hover, got inverseText=%+v accentText=%+v", dt.InverseText, dt.AccentText)
	}
}
