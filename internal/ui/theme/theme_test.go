package theme

import (
	"image"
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
