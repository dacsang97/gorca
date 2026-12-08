package sidebar

import (
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// projectColorMenu gives target (a project header or rail button) a
// right-click menu to pick the project's color. The pick is written to Orca's
// repo badgeColor, so it follows the profile to every machine. Only projects
// on the active connection can be changed: mutable operations stay there.
func projectColorMenu(c *ui.Context, s *State, target ui.Element, menuKey string, project state.Project, autoIdx int, cb Callbacks) {
	if project.ID == "" || cb.OnSetProjectColor == nil {
		return
	}
	if s.projectMenus == nil {
		s.projectMenus = make(map[string]*bool)
	}
	open := s.projectMenus[menuKey]
	if open == nil {
		open = new(bool)
		s.projectMenus[menuKey] = open
	}
	p := cb.Palette
	menu := ui.ContextMenuBase(c, target, open)
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 176, p)
		ui.Text(c, "Color").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).
			TextColor(p.TextMuted).SingleLine().Padding(4, 9)
		current := theme.ProjectBadgeColor(project.BadgeColor)
		colorRow(c, menu, "Auto", theme.SpaceColor(autoIdx), current == "", p, func() {
			cb.OnSetProjectColor(project.ID, theme.DefaultBadgeColor)
		})
		for _, choice := range theme.SpaceColorChoices {
			colorRow(c, menu, choice.Name, ui.Hex(choice.Hex), current == choice.Hex, p, func() {
				cb.OnSetProjectColor(project.ID, choice.Hex)
			})
		}
	})
}

// colorRow is one radio item of the color menu: swatch, name, check when chosen.
func colorRow(c *ui.Context, m ui.MenuParts, label string, fill ui.Color, selected bool, p theme.Palette, pick func()) {
	item := m.RadioItem(selected).Label(label).
		Height(28).PaddingX(9).Radius(theme.RadiusSM - 1).Gap(8).
		AlignItems(ui.Center).AlignSelf(ui.Stretch).Transition(theme.MenuItemTransition)
	if item.Pressed() {
		item.Background(p.FillSecondary)
	} else if item.Hovered() || item.Focused() || item.Highlighted() {
		item.Background(p.FillTertiary)
	}
	item.Children(func() {
		uikit.SpaceAvatar(c, fill, 16)
		ui.Text(c, label).FontSize(theme.FontSM + 0.5).TextColor(p.TextPrimary).SingleLine().Grow(1)
		if selected {
			ui.Icon(c, icons.Check).Size(12, 12).TextColor(p.TextSecondary).Shrink(0)
		}
	})
	if item.Clicked() && !selected {
		pick()
	}
}
