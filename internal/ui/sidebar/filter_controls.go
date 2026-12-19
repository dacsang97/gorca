package sidebar

import (
	"runtime"
	"slices"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderSearchRow draws the sidebar's search field, which filters projects,
// spaces and agents as the user types, and beside it the Command Palette
// button.
func renderSearchRow(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	ui.Row(c).FillWidth().PaddingX(5).PaddingBottom(6).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		rightPad := float32(6)
		if s.FilterQuery != "" {
			rightPad = 5
		}
		field := ui.Row(c).Height(theme.ControlMD).PaddingLeft(8).PaddingRight(rightPad).Gap(7).Radius(theme.RadiusMD).
			Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Cursor(ui.CursorText).Transition(theme.FieldTransition)
		var input ui.Element
		field.Children(func() {
			// macOS keeps the brand mark here: its title bar holds no wordmark.
			if logo := icons.BrandLogo(); runtime.GOOS == "darwin" && logo != nil {
				ui.Image(c, logo).Size(16, 16).Shrink(0)
			} else {
				ui.Icon(c, icons.Search).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
			}
			input = ui.TextInputBase(c, &s.FilterQuery).Grow(1).MinWidth(0).FocusRing(false).
				FontSize(theme.FontSM).TextColor(p.TextPrimary).
				Placeholder("Search").PlaceholderColor(p.TextPlaceholder).
				Label("Search projects, spaces and agents").Bind(&s.filterField)
			if s.FilterQuery != "" {
				if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{
					BoxSize:   20,
					GlyphSize: 11,
					Title:     "Clear search",
				}).Clicked() {
					s.FilterQuery = ""
				}
			} else if !input.Focused() {
				uikit.Hotkey(c, "mod+alt+f", true, p)
			}
		})
		s.filterFocused = input.Focused()
		bg, border := p.FillTertiary, p.BorderSubtle
		switch {
		case s.filterFocused:
			bg, border = p.BgSurface, p.BorderFocus
		case field.Hovered():
			bg, border = p.FillSecondary, p.Border
		}
		field.Background(bg).Border(1, border)

		if s.FilterQuery != s.lastQuery {
			s.lastQuery = s.FilterQuery
			s.filterCursor = 0
		}
		input.OnShortcut(0, ui.KeyDown, func() {
			if s.filterCursor < len(s.filterTargets)-1 {
				s.filterCursor++
			}
		})
		input.OnShortcut(0, ui.KeyUp, func() {
			if s.filterCursor > 0 {
				s.filterCursor--
			}
		})
		input.OnShortcut(0, ui.KeyEscape, func() {
			if s.FilterQuery != "" {
				s.FilterQuery = ""
				return
			}
			if cb.OnFilterDismissed != nil {
				cb.OnFilterDismissed()
			}
		})
		if input.Submitted() && len(s.filterTargets) > 0 {
			selectProjectRow(cb, s.filterTargets[min(s.filterCursor, len(s.filterTargets)-1)])
		}

		if uikit.ActionIcon(c, icons.Command, p, uikit.ActionIconProps{
			BoxSize:   theme.ControlMD,
			GlyphSize: 14,
			Title:     "Command Palette",
			Tooltip:   "Command Palette (⌘K)",
		}).Clicked() && cb.OnOpenPalette != nil {
			cb.OnOpenPalette()
		}
	})
}

// renderScopeButton draws the footer's machine filter, which opens the scope
// popover, and the button that clears every filter while one is on.
func renderScopeButton(c *ui.Context, s *State, snap state.Snapshot, p theme.Palette, cb Callbacks) {
	label := scopeLabel(s.MachineScope, cb.Machines)
	if label == "" {
		label = "All machines"
	}
	narrowed := len(s.MachineScope) > 0 || s.FilterAttention || s.FilterRunning || s.HideAutomationWorkspaces

	btn := ui.ButtonBase(c).Height(28).PaddingX(8).Radius(theme.RadiusSM).
		Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).
		Label("Filter by machine: " + label).Tooltip("Filter by machine and status").
		Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
	if s.scopeOpen {
		btn.Background(p.BgActive)
	} else if btn.Hovered() || btn.Focused() {
		btn.Background(p.BgHover)
	}
	btn.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			dot := p.Danger
			if snap.Runtime.Connected || len(cb.Machines) > 0 {
				dot = p.Success
			}
			ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Shrink(0).Background(dot)
			iconCol := p.TextMuted
			if narrowed {
				iconCol = p.Accent
			}
			ui.Icon(c, icons.ListFilter).Size(13, 13).TextColor(iconCol).Shrink(0)
			ui.Text(c, label).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).
				TextColor(p.TextSecondary).SingleLine().Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
			ui.Icon(c, icons.ChevronDown).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
		})
	})
	if btn.Clicked() {
		s.scopeOpen = !s.scopeOpen
		s.resources.open = false
	}
	ui.PopoverBase(c, btn, &s.scopeOpen, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 232, p)
		panel.Children(func() { renderScopePopover(c, s, p, cb) })
	})

	if s.FilterActive() && uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{
		BoxSize:   28,
		GlyphSize: 13,
		Title:     "Clear all filters",
	}).Clicked() {
		s.ClearFilter()
		if cb.OnMachineScopeChanged != nil {
			cb.OnMachineScopeChanged(nil)
		}
	}
}

// renderScopePopover lists the machine scope: pressing a machine shows only
// that machine and closes the popover; its checkbox adds or removes it and
// keeps the popover open for more.
func renderScopePopover(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	setScope := func(scope []string, close bool) {
		s.MachineScope = scope
		if close {
			s.scopeOpen = false
		}
		if cb.OnMachineScopeChanged != nil {
			cb.OnMachineScopeChanged(slices.Clone(scope))
		}
	}
	onlineOnly := len(s.MachineScope) == 1 && s.MachineScope[0] == scopeOnline

	if scopeRow(c, "All machines", "All machines", icons.Layers, len(s.MachineScope) == 0, false, p) {
		setScope(nil, true)
	}
	if len(cb.Machines) > 0 && scopeRow(c, "Online machines", "Online machines", icons.Activity, onlineOnly, false, p) {
		setScope([]string{scopeOnline}, true)
	}
	if len(cb.Machines) > 0 {
		popoverDivider(c, p)
	}
	for _, m := range cb.Machines {
		icon := icons.Desktop
		if m.ID != "" {
			icon = icons.Server
		}
		c.Key("scope:" + m.key())
		ui.Row(c).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
			if scopeRow(c, m.Name, "Show only "+m.Name, icon, false, !machineOnline(m), p) {
				setScope([]string{m.key()}, true)
			}
			checked := len(s.MachineScope) > 0 && inScope(s.MachineScope, m)
			if scopeCheckbox(c, "Include "+m.Name, checked, p) {
				setScope(toggleScope(s.MachineScope, cb.Machines, m), false)
			}
		})
	}

	popoverDivider(c, p)
	ui.Text(c, "Show").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).
		TextColor(p.TextMuted).Padding(6, 8, 2, 8)
	ui.Row(c).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
		scopeRowStatic(c, "Needs attention", icons.BellFilled, p)
		if scopeCheckbox(c, "Needs attention", s.FilterAttention, p) {
			s.FilterAttention = !s.FilterAttention
		}
	})
	ui.Row(c).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
		scopeRowStatic(c, "Agents running", icons.Activity, p)
		if scopeCheckbox(c, "Agents running", s.FilterRunning, p) {
			s.FilterRunning = !s.FilterRunning
		}
	})
	ui.Row(c).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
		scopeRowStatic(c, "Hide automation spaces", icons.CalendarClock, p)
		if scopeCheckbox(c, "Hide automation spaces", s.HideAutomationWorkspaces, p) {
			s.HideAutomationWorkspaces = !s.HideAutomationWorkspaces
			if cb.OnHideAutomationsChanged != nil {
				cb.OnHideAutomationsChanged(s.HideAutomationWorkspaces)
			}
		}
	})

	if cb.OnOpenMachines != nil {
		popoverDivider(c, p)
		if scopeRow(c, "Add machine", "Add machine", icons.Plus, false, false, p) {
			s.scopeOpen = false
			cb.OnOpenMachines(true)
		}
		if scopeRow(c, "Manage machines", "Manage machines", icons.Gear, false, false, p) {
			s.scopeOpen = false
			cb.OnOpenMachines(false)
		}
	}
}

// scopeRow draws one pressable popover row with a trailing check when on;
// dim marks a machine that cannot be reached now; a11y is its accessible
// label.
func scopeRow(c *ui.Context, label, a11y string, icon *ui.SVG, on, dim bool, p theme.Palette) bool {
	btn := ui.ButtonBase(c).Grow(1).MinWidth(0).Height(theme.ControlSM + 2).PaddingX(8).
		Radius(theme.RadiusSM).Label(a11y).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
	if btn.Hovered() || btn.Focused() {
		btn.Background(p.BgHover)
	}
	btn.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			col := p.TextPrimary
			if dim {
				col = p.TextMuted
			}
			ui.Icon(c, icon).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
			ui.Text(c, label).FontSize(theme.FontSM).TextColor(col).SingleLine().
				Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
			if on {
				ui.Icon(c, icons.Check).Size(14, 14).TextColor(p.TextPrimary).Shrink(0)
			}
		})
	})
	return btn.Clicked()
}

// scopeRowStatic is a row's look without its press, for rows whose only
// control is their checkbox.
func scopeRowStatic(c *ui.Context, label string, icon *ui.SVG, p theme.Palette) {
	ui.Row(c).Grow(1).MinWidth(0).Height(theme.ControlSM + 2).PaddingX(8).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
		ui.Text(c, label).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().
			Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
	})
}

// scopeCheckbox draws a bare 16px checkbox and reports a press.
func scopeCheckbox(c *ui.Context, label string, checked bool, p theme.Palette) bool {
	b := ui.ButtonBase(c).Size(26, 26).Radius(theme.RadiusSM).Shrink(0).
		Role(ui.RoleCheckBox).Label(label).Checked(checked).
		AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
	if b.Hovered() || b.Focused() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		box := ui.Row(c).Size(16, 16).Radius(theme.RadiusXS).AlignItems(ui.Center).Justify(ui.Center)
		if checked {
			box.Background(p.Solid).Border(1, p.Solid).Children(func() {
				ui.Icon(c, icons.Check).Size(11, 11).TextColor(p.SolidText)
			})
		} else {
			box.Background(p.BgSurface).Border(1, p.BorderStrong)
		}
	})
	return b.Clicked()
}

func popoverDivider(c *ui.Context, p theme.Palette) {
	ui.Box(c).FillWidth().Height(1).Margin(4, 0).Background(p.BorderSubtle)
}
