package sidebar

import (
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
	query := s.query()
	label := "Search projects and workspaces"
	if s.ThreadsSelected {
		label = "Search threads"
	} else if s.Activity {
		label = "Search activity"
	}
	c.Key(label)
	ui.Row(c).FillWidth().PaddingX(5).PaddingBottom(6).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		rightPad := float32(6)
		if *query != "" {
			rightPad = 5
		}
		field := ui.Row(c).Height(theme.ControlMD).PaddingLeft(8).PaddingRight(rightPad).Gap(7).Radius(theme.RadiusMD).
			Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Cursor(ui.CursorText).Transition(theme.FieldTransition)
		var input ui.Element
		field.Children(func() {
			ui.Icon(c, icons.Search).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
			input = ui.TextInputBase(c, query).Grow(1).MinWidth(0).FocusRing(false).
				FontSize(theme.FontSM).TextColor(p.TextPrimary).
				Placeholder("Search").PlaceholderColor(p.TextPlaceholder).
				Label(label).Bind(&s.filterField)
			if *query != "" {
				if uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{
					BoxSize:   20,
					GlyphSize: 11,
					Title:     "Clear search",
				}).Clicked() {
					*query = ""
				}
			} else if !input.Focused() {
				uikit.Hotkey(c, "mod+alt+f", true, p)
			}
		})
		if s.focusPending {
			input.Focus()
			s.focusPending = false
		}
		s.filterFocused = input.Focused()
		bg, border := p.FillTertiary, p.BorderSubtle
		switch {
		case s.filterFocused:
			bg, border = p.BgSurface, p.BorderFocus
		case field.Hovered():
			bg, border = p.FillSecondary, p.Border
		}
		field.Background(bg).Border(1, border)

		if *query != s.lastQuery {
			s.lastQuery = *query
			s.filterCursor = 0
		}
		input.OnShortcut(0, ui.KeyDown, func() {
			n := len(s.filterTargets)
			if s.ThreadsSelected {
				n = len(s.threadTargets)
			} else if s.Activity {
				n = len(s.activityTargets)
			}
			if s.filterCursor < n-1 {
				s.filterCursor++
			}
		})
		input.OnShortcut(0, ui.KeyUp, func() {
			if s.filterCursor > 0 {
				s.filterCursor--
			}
		})
		input.OnShortcut(0, ui.KeyEscape, func() {
			if *query != "" {
				*query = ""
				return
			}
			if cb.OnFilterDismissed != nil {
				cb.OnFilterDismissed()
			}
		})
		if input.Submitted() {
			switch {
			case s.ThreadsSelected:
				if len(s.threadTargets) > 0 && cb.OnOpenThread != nil {
					cb.OnOpenThread(s.threadTargets[min(s.filterCursor, len(s.threadTargets)-1)])
				}
			case s.Activity:
				if len(s.activityTargets) > 0 && cb.OnJumpToAgent != nil {
					cb.OnJumpToAgent(s.activityTargets[min(s.filterCursor, len(s.activityTargets)-1)])
				}
			case len(s.filterTargets) > 0:
				selectProjectRow(cb, s.filterTargets[min(s.filterCursor, len(s.filterTargets)-1)])
			}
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
	scope := s.scope()
	label := scopeLabel(*scope, cb.Machines)
	if label == "" {
		label = "All machines"
	}
	narrowed := s.filterCount() > 0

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
		s.resetFilters(cb)
	}
}

// renderScopePopover lists the machine scope: pressing a machine shows only
// that machine and closes the popover; its checkbox adds or removes it and
// keeps the popover open for more.
func renderScopePopover(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	renderMachineChoices(c, s, p, cb, func() { s.scopeOpen = false })
	if !s.Activity {
		popoverDivider(c, p)
		renderStatusOptions(c, s, cb)
	}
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

func renderMachineChoices(c *ui.Context, s *State, p theme.Palette, cb Callbacks, dismiss func()) {
	scope := s.scope()
	setScope := func(next []string, close bool) {
		*scope = next
		if close {
			dismiss()
		}
		if s.Activity {
			saveOptions(cb)
		} else if cb.OnMachineScopeChanged != nil {
			cb.OnMachineScopeChanged(slices.Clone(next))
		}
	}
	onlineOnly := len(*scope) == 1 && (*scope)[0] == scopeOnline

	if scopeRow(c, "All machines", "All machines", icons.Layers, len(*scope) == 0, false, p) {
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
			checked := len(*scope) > 0 && inScope(*scope, m)
			if scopeCheckbox(c, "Include "+m.Name, checked, p) {
				setScope(toggleScope(*scope, cb.Machines, m), false)
			}
		})
	}
}
