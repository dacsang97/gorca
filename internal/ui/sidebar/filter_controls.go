package sidebar

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// searchKind is the list the filter field narrows.
type searchKind uint8

const (
	searchProjects searchKind = iota
	searchActivity
	searchThreads
)

func (k searchKind) label() string {
	if k == searchActivity {
		return "Search activity"
	}
	if k == searchThreads {
		return "Search threads and tabs"
	}
	return "Search projects and workspaces"
}

func (s *State) searches() searchKind {
	if s.Activity {
		return searchActivity
	}
	if !s.LegacySidebar && s.ThreadsView {
		return searchThreads
	}
	return searchProjects
}

// searchRow draws the filter field, which narrows the list under it as the
// user types, and beside it the Command Palette button. targets counts the
// rows its arrows move through, and open opens the one they are on.
func (v *view) searchRow(kind searchKind, focused *ui.Signal[bool], targets func() int, open func()) {
	st, p, cb := v.s, v.p, v.cb
	query := st.query()
	setQuery := func(q string) {
		if *query != q {
			*query = q
			st.filterCursor.Set(0)
			st.Rev.Touch()
		}
	}
	ui.Row().Style(fillWidth, style.PaddingX(5), style.PaddingBottom(6), style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		text := rx.Mirror(track(v, func() string { return *query }))
		input := uikit.Input(text, p, uikit.InputProps{
			Size: theme.SizeSM, Grow: true, Label: kind.label(), Placeholder: "Search", Prefix: icons.Search,
			Clearable: true, ClearLabel: "Clear search", Hotkey: "mod+alt+f",
		})
		ui.Watch(text.Get, func(q, _ string) { setQuery(q) })
		input.OnSubmit(open)
		input.OnFocus(focused.Set)
		ui.OnCleanup(func() { focused.Set(false) })
		if st.focusGiven != st.focusWanted.Peek() {
			st.focusGiven = st.focusWanted.Peek()
			input.AutoFocus()
		}
		ui.Watch(st.focusWanted.Get, func(n, _ int) {
			// A field on its way out leaves the request to the one that replaces it.
			if n != st.focusGiven && st.searches() == kind {
				st.focusGiven = n
				input.Focus()
			}
		})
		input.OnShortcut(0, ui.KeyDown, func() {
			if n := targets(); n > 0 {
				st.filterCursor.Set(clampCursor(clampCursor(st.filterCursor.Peek(), n)+1, n))
			}
		})
		input.OnShortcut(0, ui.KeyUp, func() {
			if n := targets(); n > 0 {
				st.filterCursor.Set(clampCursor(clampCursor(st.filterCursor.Peek(), n)-1, n))
			}
		})
		input.OnShortcut(0, ui.KeyEscape, func() {
			if *query != "" {
				setQuery("")
				return
			}
			run(cb.OnFilterDismissed)
		})
		uikit.ActionIcon(icons.Command, p, uikit.ActionIconProps{BoxSize: theme.ControlMD, GlyphSize: 14, Title: "Command Palette", Tooltip: "Command Palette (⌘K)"}).
			OnClick(func() { run(cb.OnOpenPalette) })
	})
}

// scopeButton draws the footer's machine filter, which opens the scope
// popover, and the button that clears every filter while one is on.
func (v *view) scopeButton() {
	st, p := v.s, v.p
	label := func() string {
		if label := scopeLabel(*st.scope(), v.machines()); label != "" {
			return label
		}
		return "All machines"
	}
	btn := ui.ButtonBase().Style(style.Height(28), style.PaddingX(8), style.Radius(theme.RadiusSM), grow, style.Shrink(1), style.Align(style.Center),
		pointer, theme.ButtonTransition, hoverFill(p.BgHover), style.When(st.scopeOpen, fill(p.BgSidebarActive))).
		Label(func() string { return "Filter by machine: " + label() }).Tooltip("Filter by machine and status")
	btn.Children(func() {
		ui.Row().Style(fillWidth, style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Box().Style(dot, style.Background(p.Danger), style.When(func() bool {
				d := v.data.Get()
				return d.snap.Runtime.Connected || len(d.machines) > 0
			}, style.Background(p.Success)))
			ui.Icon(icons.ListFilter).Style(size(13, 13), style.NoShrink(true), style.TextColor(p.TextMuted),
				style.When(track(v, func() bool { return st.filterCount() > 0 }), style.TextColor(p.Accent)))
			ui.Text(label).Style(style.FontSize(theme.FontSM), weight(theme.WeightMedium), style.TextColor(p.TextSecondary), grow, style.Shrink(1), oneLine)
			ui.Icon(icons.ChevronDown).Style(size(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))
		})
	})
	btn.OnClick(func() {
		st.scopeOpen.Set(!st.scopeOpen.Peek())
		st.resources.open.Set(false)
	})
	ui.PopoverBase(btn, st.scopeOpen, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 232, p)
		v.scopePopover()
	})
	ui.Show(track(v, st.FilterActive), func() {
		uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 28, GlyphSize: 13, Title: "Clear all filters"}).
			OnClick(func() { st.resetFilters(v.cb) })
	})
}

// scopePopover lists the machine scope: pressing a machine shows only that
// machine and closes the popover; its checkbox adds or removes it and keeps
// the popover open for more.
func (v *view) scopePopover() {
	st, p, cb := v.s, v.p, v.cb
	v.machineChoices(func() { st.scopeOpen.Set(false) })
	if !st.Activity {
		popoverDivider(p)
		v.statusOptions()
	}
	if cb.OnOpenMachines != nil {
		popoverDivider(p)
		scopeRow("Add machine", "Add machine", icons.Plus, nil, false, p).OnClick(func() {
			st.scopeOpen.Set(false)
			cb.OnOpenMachines(true)
		})
		scopeRow("Manage machines", "Manage machines", icons.Gear, nil, false, p).OnClick(func() {
			st.scopeOpen.Set(false)
			cb.OnOpenMachines(false)
		})
	}
}

// scopeRow draws one pressable popover row with a trailing check when on; dim
// marks a machine that cannot be reached now; a11y is its accessible label.
func scopeRow(label, a11y string, icon *ui.SVG, on func() bool, dim bool, p theme.Palette) ui.Element {
	ink := p.TextPrimary
	if dim {
		ink = p.TextMuted
	}
	return ui.ButtonBase().Style(grow, style.Height(theme.ControlSM+2), style.PaddingX(8), style.Radius(theme.RadiusSM), pointer,
		theme.ButtonTransition, hoverFill(p.BgHover)).Label(a11y).Children(func() {
		ui.Row().Style(fillWidth, style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Icon(icon).Style(size(14, 14), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Text(label).Style(style.FontSize(theme.FontSM), style.TextColor(ink), grow, style.Shrink(1), oneLine)
			if on != nil {
				ui.Show(on, func() { ui.Icon(icons.Check).Style(size(14, 14), style.TextColor(p.TextPrimary), style.NoShrink(true)) })
			}
		})
	})
}

// scopeCheckbox draws a bare 16px checkbox.
func scopeCheckbox(label string, checked func() bool, p theme.Palette) ui.Element {
	return ui.ButtonBase().Style(size(26, 26), style.Radius(theme.RadiusSM), style.NoShrink(true), centered, pointer, theme.ButtonTransition, hoverFill(p.BgHover)).
		Role(ui.RoleCheckBox).Label(label).Checked(checked).Children(func() {
		ui.Row().Style(size(16, 16), style.Radius(theme.RadiusXS), centered, style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.BorderStrong),
			style.When(checked, style.Background(p.Solid), style.BorderColor(p.Solid))).Children(func() {
			ui.Show(checked, func() { ui.Icon(icons.Check).Style(size(11, 11), style.TextColor(p.SolidText)) })
		})
	})
}

func popoverDivider(p theme.Palette) {
	ui.Box().Style(fillWidth, style.Height(1), style.Margin(4, 0), style.Background(p.BorderSubtle))
}

// machineChoice is a machine in the scope popover.
type machineChoice struct {
	key, name     string
	local, online bool
}

func (v *view) machineChoices(dismiss func()) {
	st, p := v.s, v.p
	scope := st.scope()
	setScope := func(next []string, dismissed bool) {
		*scope = next
		st.Rev.Touch()
		if dismissed {
			dismiss()
		}
		if st.Activity {
			saveOptions(v.cb)
		} else if v.cb.OnMachineScopeChanged != nil {
			v.cb.OnMachineScopeChanged(slices.Clone(next))
		}
	}
	scopeRow("All machines", "All machines", icons.Layers, track(v, func() bool { return len(*scope) == 0 }), false, p).OnClick(func() { setScope(nil, true) })
	ui.Show(func() bool { return len(v.machines()) > 0 }, func() {
		scopeRow("Online machines", "Online machines", icons.Activity, track(v, func() bool { return len(*scope) == 1 && (*scope)[0] == scopeOnline }), false, p).
			OnClick(func() { setScope([]string{scopeOnline}, true) })
		popoverDivider(p)
	})
	ui.For(func() []machineChoice {
		var out []machineChoice
		for _, m := range v.machines() {
			out = append(out, machineChoice{m.key(), m.Name, m.ID == "", machineOnline(m)})
		}
		return out
	}, func(m machineChoice) string { return m.key }, func(m machineChoice) {
		icon := icons.Server
		if m.local {
			icon = icons.Desktop
		}
		find := func(machines []MachineCatalog) (MachineCatalog, bool) {
			at := slices.IndexFunc(machines, func(x MachineCatalog) bool { return x.key() == m.key })
			if at < 0 {
				return MachineCatalog{}, false
			}
			return machines[at], true
		}
		ui.Row().Style(fillWidth, style.Gap(2), style.Align(style.Center)).Children(func() {
			scopeRow(m.name, "Show only "+m.name, icon, nil, !m.online, p).OnClick(func() { setScope([]string{m.key}, true) })
			scopeCheckbox("Include "+m.name, func() bool {
				at, ok := find(v.machines())
				return ok && len(*scope) > 0 && inScope(*scope, at)
			}, p).OnClick(func() {
				machines := v.now().machines
				if at, ok := find(machines); ok {
					setScope(toggleScope(*scope, machines, at), false)
				}
			})
		})
	})
}
