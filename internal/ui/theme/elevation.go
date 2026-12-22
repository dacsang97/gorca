package theme

import (
	s "github.com/egoist/mygo/style"
)

// Elevation defines native shadow tiers.
type Elevation int

const (
	ElevationTooltip Elevation = iota // Tooltips, active segmented pills
	ElevationCard                     // Composer card, subtle floating badges
	ElevationOverlay                  // Popovers, dropdowns, context menus, floating driver chip
	ElevationDialog                   // Centered modals, mobile handoff card
	ElevationMenu
)

func shadow(y, blur, spread, light, dark float32) s.BoxShadow {
	return s.BoxShadow{Y: y, Blur: blur, Spread: spread, Color: s.LightDark(s.RGBA(0, 0, 0, light), s.RGBA(0, 0, 0, dark))}
}

func ring(col s.Color) s.BoxShadow { return s.BoxShadow{Spread: 1, Color: col} }

var elevations = map[Elevation]s.Attr{
	ElevationTooltip: s.Shadow(shadow(1, 2, 0, .05, .14), shadow(2, 6, 0, .04, .10)),
	ElevationCard:    s.Shadow(shadow(1, 2, 0, .03, .10), shadow(8, 24, -4, .05, .16)),
	ElevationOverlay: s.Shadow(shadow(10, 24, 0, .18, .18), ring(Colors.FloatingBorder)),
	ElevationDialog: s.Shadow(
		s.BoxShadow{Y: 24, Blur: 72, Color: s.LightDark(s.Transparent, s.RGBA(0, 0, 0, .55))},
		s.BoxShadow{Y: 20, Blur: 60, Color: s.LightDark(s.RGBA(0, 0, 0, .28), s.Transparent)},
		ring(Colors.FloatingBorder)),
	ElevationMenu: s.Shadow(
		s.BoxShadow{Y: 1, Blur: 2, Color: s.LightDark(s.RGBA(0, 0, 0, .04), s.Transparent)},
		s.BoxShadow{Y: 8, Blur: 24, Color: s.LightDark(s.RGBA(0, 0, 0, .08), s.Transparent)},
		s.BoxShadow{Y: 12, Blur: 32, Color: s.LightDark(s.Transparent, s.RGBA(0, 0, 0, .45))},
		ring(s.LightDark(s.RGBA(0, 0, 0, .07), s.RGBA(255, 255, 255, .09)))),
}

// Elevate returns the shadows of a level: a floating shadow, with a stronger
// backdrop for dialogs.
func (p Palette) Elevate(level Elevation) s.Attr { return elevations[level] }

// Mix blends color a toward color b by t (0..1).
func Mix(a, b s.Color, t float32) s.Color { return a.Mix(b, t) }

// LayerAlpha composites a translucent fill (such as FillTertiary) over an opaque base.
func LayerAlpha(base, top s.Color) s.Color { return top.Over(base) }
