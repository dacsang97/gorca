package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	sidebarHeaderRow = 32
	sidebarHeaderTop = 8
	// quietOverhang puts the quiet buttons as far from the lasting ones as those are from each other.
	quietOverhang = 4
	// SidebarHeaderH is the height of an open section's header, with the space above it.
	SidebarHeaderH float32 = sidebarHeaderRow + sidebarHeaderTop
	// SidebarInset is how far a row's hover fill keeps from the sidebar's edges, and SidebarTextInset
	// how far the header titles and the rows' pictures do.
	SidebarInset     float32 = 5
	SidebarTextInset float32 = 13
)

// SectionFold makes a section header's title a button that folds the whole section.
type SectionFold struct {
	// Enabled reports whether the section folds now; nil is always.
	Enabled   func() bool
	Collapsed func() bool
	// Label is the spoken action and the tooltip, e.g. "Collapse Projects".
	Label    func() string
	OnToggle func()
}

// SidebarHeader is the header every top-level sidebar section shares, so their titles, arrows and
// buttons line up: the title, its arrow and Accessory on the left, and Actions at the right edge.
type SidebarHeader struct {
	Title func() string
	// Count follows the title, such as "4 / 63" while a filter narrows the section; nil or "" shows none.
	Count func() string
	Fold  *SectionFold // nil for a section that never folds
	// Accessory draws right after the title, outside the fold button.
	Accessory func()
	// Quiet draws the buttons before Actions that wait for the header's hover. They take no room, so
	// a narrow sidebar keeps its whole title; each brings its own HeaderReveal.
	Quiet   func()
	Actions func()
}

// SidebarSectionHeader draws h. The fold arrow shows while the section is folded or the header is
// hovered; the free space beside the title folds the section too.
func SidebarSectionHeader(p theme.Palette, h SidebarHeader) {
	foldable := func() bool { return h.Fold != nil && (h.Fold.Enabled == nil || h.Fold.Enabled()) }
	folded := func() bool { return foldable() && h.Fold.Collapsed() }
	// A folded header has no list below it, which would end with this space.
	ui.Row().Group().Style(s.Width(s.Fill), s.Height(SidebarHeaderH), s.Padding(sidebarHeaderTop, SidebarInset, 0, SidebarInset),
		s.When(folded, s.Height(SidebarHeaderH+sidebarHeaderTop), s.PaddingBottom(sidebarHeaderTop)),
		s.Gap(6), s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar)).Children(func() {
		ui.Row().Style(s.Height(sidebarHeaderRow), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
			heading := func() {
				ui.Text(h.Title).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
				if h.Count != nil {
					ui.Show(func() bool { return h.Count() != "" }, func() {
						ui.Text(h.Count).Style(s.PaddingLeft(5), s.FontSize(theme.FontXS), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true), s.NoShrink(true))
					})
				}
			}
			titleInset := s.PaddingLeft(SidebarTextInset - SidebarInset)
			ui.Show(foldable, func() {
				b := ui.ButtonBase().Label(h.Fold.Label).Tooltip(h.Fold.Label).OnClick(h.Fold.OnToggle)
				b.Style(s.Height(theme.ControlXS), titleInset, s.Radius(theme.RadiusSM), s.MinWidth(0), s.Cursor(s.CursorPointer)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.MinWidth(0)).Children(func() {
						heading()
						ui.Row().Style(s.Width(20), s.Height(20), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
							HeaderReveal(func() bool { return h.Fold.Collapsed() || b.FocusVisible() })).Children(func() {
							Chevron(func() bool { return !h.Fold.Collapsed() }, 12, p.TextMuted)
						})
					})
				})
			}, func() {
				ui.Row().Style(titleInset, s.Align(s.Center), s.MinWidth(0)).Children(heading)
			})
			accessory := ui.Row().Style(s.Align(s.Center), s.MinWidth(0))
			if h.Accessory != nil {
				accessory.Children(h.Accessory)
			}
			space := ui.Box().Style(s.Grow(1), s.Height(sidebarHeaderRow), s.When(foldable, s.Cursor(s.CursorPointer))).OnClick(func() {
				if ui.Untrack(foldable) {
					h.Fold.OnToggle()
				}
			})
			if h.Quiet != nil {
				quiet := ui.Row().Style(s.Position(s.Absolute), s.Right(-quietOverhang), s.Top(4), s.Height(theme.ControlXS), s.Gap(2), s.Align(s.Center),
					s.GroupHover(s.Background(p.BgSidebar)))
				quiet.Children(h.Quiet)
				// A sidebar too narrow for both gives the room to the quiet buttons, which would
				// otherwise cover half of the accessory.
				free, need := space.Size(), quiet.Size()
				accessory.Style(s.When(func() bool { return need.Get().Width-quietOverhang > free.Get().Width }, s.Opacity(0)))
			}
		})
		if h.Actions != nil {
			ui.Row().Style(s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(h.Actions)
		}
	})
}

// HeaderReveal keeps a control of a hover group's row out of sight, in its place, until the row is
// hovered, the keyboard reaches the control or pinned holds, as while its menu is open. pinned may
// be nil.
func HeaderReveal(pinned func() bool) s.Attr {
	shown := s.Opacity(1)
	hidden := s.Of(s.Opacity(0), s.GroupHover(shown), s.FocusVisible(shown))
	if pinned == nil {
		return hidden
	}
	return s.Of(hidden, s.When(pinned, shown))
}

// HeaderIcon is an ActionIcon in the one size every sidebar section header uses.
func HeaderIcon(svg *ui.SVG, p theme.Palette, props ActionIconProps) ui.Element {
	return StyleHeaderIcon(ui.ButtonBase(), svg, p, props)
}

// StyleHeaderIcon gives HeaderIcon's look to an existing trigger element, as a menu's.
func StyleHeaderIcon(b ui.Element, svg *ui.SVG, p theme.Palette, props ActionIconProps) ui.Element {
	props.BoxSize, props.GlyphSize = theme.ControlXS, 14
	return StyleActionIcon(b, svg, p, props)
}

// CollapseAllIcon folds every row of a section, or unfolds them once all are folded. It shows with
// the header's own arrow.
func CollapseAllIcon(p theme.Palette, allFolded func() bool, title func() string) ui.Element {
	return ActionIcon(nil, p, ActionIconProps{BoxSize: theme.ControlXS, GlyphSize: 12, TitleFunc: title, Glyph: func() *ui.SVG {
		if allFolded() {
			return icons.ChevronsUpDown
		}
		return icons.ChevronsDownUp
	}}).Style(HeaderReveal(nil))
}
