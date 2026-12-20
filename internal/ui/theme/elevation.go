package theme

import "github.com/egoist/mygo/ui"

// Elevation defines native shadow tiers.
type Elevation int

const (
	ElevationTooltip Elevation = iota // Tooltips, active segmented pills
	ElevationCard                     // Composer card, subtle floating badges
	ElevationOverlay                  // Popovers, dropdowns, context menus, floating driver chip
	ElevationDialog                   // Centered modals, mobile handoff card
	ElevationMenu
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
	ElevationOverlay: {{10, 24, 0, .18, .18}},
}

// Elevate uses Orca's floating shadow and a stronger backdrop for dialogs.
func (p Palette) Elevate(e ui.Element, level Elevation) ui.Element {
	if level == ElevationMenu {
		if p.IsDark {
			return e.Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, .45)).Shadow(0, 0, 0, 1, ui.RGBA(255, 255, 255, .09))
		}
		return e.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .04)).Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, .08)).Shadow(0, 0, 0, 1, ui.RGBA(0, 0, 0, .07))
	}
	if level == ElevationDialog {
		if p.IsDark {
			e.Shadow(0, 24, 72, 0, ui.RGBA(0, 0, 0, .55))
		} else {
			e.Shadow(0, 20, 60, 0, ui.RGBA(0, 0, 0, .28))
		}
	}
	for _, l := range elevationLayers[level] {
		a := l.lightAlpha
		if p.IsDark {
			a = l.darkAlpha
		}
		e.Shadow(0, l.y, l.blur, l.spread, ui.RGBA(0, 0, 0, a))
	}
	if level == ElevationOverlay || level == ElevationDialog {
		return e.Shadow(0, 0, 0, 1, p.FloatingBorder)
	}
	return e
}

// Mix blends color a toward color b by t (0..1).
func Mix(a, b ui.Color, t float32) ui.Color {
	return a.Mix(b, t)
}

// LayerAlpha composites a translucent fill color (e.g. FillTertiary) onto an opaque base color.
func LayerAlpha(base, top ui.Color) ui.Color {
	return base.Mix(ui.RGB(top.R, top.G, top.B), float32(top.A)/255)
}
