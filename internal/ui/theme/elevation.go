package theme

import "github.com/egoist/mygo/ui"

// Elevation defines Lobe-inspired multi-layer shadow tiers + 1px crisp outer ring.
type Elevation int

const (
	ElevationTooltip Elevation = iota // Tooltips, active segmented pills
	ElevationCard                     // Composer card, subtle floating badges
	ElevationOverlay                  // Popovers, dropdowns, context menus, floating driver chip
	ElevationDialog                   // Centered modals, mobile handoff card
)

type shadowLayer struct {
	y, blur, spread, lightAlpha, darkAlpha float32
}

var elevationLayers = map[Elevation][]shadowLayer{
	ElevationTooltip: {
		{1, 2, 0, 0.05, 0.14},
		{2, 6, 0, 0.04, 0.10},
	},
	ElevationCard: {
		{1, 2, 0, 0.03, 0.10},
		{8, 24, -4, 0.05, 0.16},
	},
	ElevationOverlay: {
		{16, 24, -2, 0.06, 0.22},
		{8, 12, -2, 0.04, 0.14},
		{3, 6, -1, 0.03, 0.10},
		{1, 2, 0, 0.02, 0.06},
	},
	ElevationDialog: {
		{32, 64, -4, 0.10, 0.32},
		{16, 32, -2, 0.07, 0.20},
		{8, 16, 0, 0.05, 0.14},
		{3, 6, 0, 0.03, 0.08},
	},
}

// Elevate applies multi-layer downward ambient shadow plus Lobe UI's 1px crisp outer ring
// so dark-mode overlays (#202227) separate cleanly from #17191d / #101114 surfaces without heavy borders.
func (p Palette) Elevate(e ui.Element, level Elevation) ui.Element {
	for _, l := range elevationLayers[level] {
		a := l.lightAlpha
		if p.IsDark {
			a = l.darkAlpha
		}
		e.Shadow(0, l.y, l.blur, l.spread, ui.RGBA(0, 0, 0, a))
	}
	if p.IsDark {
		return e.Shadow(0, 0, 0, 1, ui.RGBA(255, 255, 255, 0.14))
	}
	return e.Shadow(0, 0, 0, 1, ui.RGBA(0, 0, 0, 0.06))
}

// Mix blends color a toward color b by t (0..1).
func Mix(a, b ui.Color, t float32) ui.Color {
	return a.Mix(b, t)
}

// LayerAlpha composites a translucent fill color (e.g. FillTertiary) onto an opaque base color.
func LayerAlpha(base, top ui.Color) ui.Color {
	return base.Mix(ui.RGB(top.R, top.G, top.B), float32(top.A)/255)
}
