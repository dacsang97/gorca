package automations

import (
	"fmt"
	"strconv"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (v *view) listSurface() {
	s := v.s
	showsRuns := rx.Derive(func() bool { return s.EffectivePageView() == "runs" }, &s.Rev)
	rows := rx.DeriveDeep(func() []catalogRow {
		if showsRuns.Get() {
			return nil
		}
		machines := v.machines.Get()
		return catalogRows(s.filteredRows(machines), machines)
	}, &s.Rev)
	entries := rx.DeriveDeep(func() []CrossHostRunEntry {
		if !showsRuns.Get() {
			return nil
		}
		return v.filteredRunEntries()
	}, &s.Rev)
	focused := ui.NewSignal(false)
	cursor := ui.NewSignal(RunKey{})
	v.listToolbar(showsRuns.Get, rows.Get, focused, func(delta int) {
		list := entries.Get()
		if len(list) == 0 {
			return
		}
		at := 0
		for i, e := range list {
			if runCursor(e) == cursor.Peek() {
				at = max(0, min(len(list)-1, i+delta))
				break
			}
		}
		e := list[at]
		cursor.Set(runCursor(e))
		if delta == 0 {
			v.change(func() { s.OpenRun(e.Row.Key(), e.Run.ID) })
		}
	})
	theme.HDivider(v.p.BorderSubtle)
	v.filterChips()
	ui.Show(showsRuns, func() {
		v.runsDashboard(entries, func(e CrossHostRunEntry) bool { return focused.Get() && cursor.Get() == runCursor(e) })
	}, func() { v.automationsTable(rows, focused.Get) })
}

func (v *view) listToolbar(showsRuns func() bool, rows func() []catalogRow, focused *ui.Signal[bool], chooseRun func(int)) {
	s, p := v.s, v.p
	count := func(n func() int) func() int { return func() int { s.Rev.Track(); return n() } }
	ui.Row().Style(style.Width(style.Fill), style.PaddingX(v.gutter), style.Wrap(true), style.Align(style.Center),
		style.NoShrink(true), style.Background(p.BgPanel)).Children(func() {
		ui.Row().Style(style.Height(40), style.Gap(16), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			v.viewTab("tab-automations", "Automations", count(func() int { return len(s.Rows) }), rx.Not(showsRuns), s.ShowAutomationsList)
			v.viewTab("tab-runs", "Runs", count(s.TotalKnownRunsCount), showsRuns, func() { s.ShowRunsList("") })
		})
		// Wrap the controls as a unit instead of squeezing the search field
		// between fixed-width tabs and the filter count on narrow windows.
		ui.Row().Style(style.Grow(1), style.Basis(328), style.MinWidth(0), style.Height(40), style.Gap(8),
			style.Align(style.Center), style.Justify(style.End)).Children(func() {
			filters := count(s.ActiveFilterCount)
			button := uikit.Button(func() string {
				if n := filters(); n > 0 {
					return fmt.Sprintf("Filters · %d", n)
				}
				return "Filters"
			}, p, uikit.ButtonProps{
				Variant:      uikit.BtnDefault,
				Size:         theme.SizeSM,
				Icon:         icons.ListFilter,
				TrailingIcon: icons.ChevronDown,
				Active:       func() bool { return filters() > 0 || s.FilterMenuOpen.Get() },
				Tabular:      true,
			}).Key("auto-filters-btn").OnClick(func() { s.FilterMenuOpen.Set(!s.FilterMenuOpen.Peek()) })
			ui.PopoverBase(button, s.FilterMenuOpen, func(panel ui.Element) {
				uikit.StyleMenuPopup(panel, 252, p)
				v.filtersPopover(showsRuns)
			})
			ui.Row().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.MaxWidth(func() float32 {
				if v.width.Get() < 600 {
					return v.width.Get()
				}
				return 248
			})).Children(func() {
				search := uikit.Input(s.SearchQuery, p, uikit.InputProps{
					Variant:   uikit.FieldFilled,
					Size:      theme.SizeSM,
					Label:     "Filter automations",
					Prefix:    icons.Search,
					Clearable: true,
				}).Placeholder(func() string {
					if showsRuns() {
						return "Search runs…"
					}
					return "Search automations…"
				})
				// Keyboard navigation and the table must use the same resolved
				// targets, including after a search hid the previous selection.
				choose := func(delta int) func() {
					return func() {
						if showsRuns() {
							chooseRun(delta)
							return
						}
						visible := rows()
						if len(visible) == 0 {
							return
						}
						at := 0
						for i := range visible {
							if visible[i].row.Key() == s.SelectedRowKey {
								at = max(0, min(len(visible)-1, i+delta))
								break
							}
						}
						row := *visible[at].row
						if delta == 0 {
							v.openDetail(row)
						} else {
							v.change(func() { s.SelectedRowKey = row.Key() })
							v.notifySelected(row)
						}
					}
				}
				search.OnFocus(focused.Set)
				search.Key("auto-search").
					OnShortcut(0, ui.KeyDown, choose(1)).
					OnShortcut(0, ui.KeyUp, choose(-1)).
					OnShortcut(0, ui.KeyEnter, choose(0)).
					OnShortcut(0, ui.KeyEscape, func() { s.SearchQuery.Set("") })
			})
		})
	})
}

func (v *view) viewTab(key, title string, count func() int, active func() bool, show func()) {
	p := v.p
	primary, secondary := style.TextColor(p.TextPrimary), style.TextColor(p.TextSecondary)
	ui.ButtonBase().Key(key).Label(title).OnClick(func() { v.change(show) }).
		Style(style.Height(style.Fill), style.PaddingX(2), style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
			style.TextColor(p.TextMuted), style.Hover(secondary), style.Focused(secondary),
			style.When(active, primary, style.Hover(primary), style.Focused(primary))).
		Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(title).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.SingleLine(true),
					style.When(active, style.FontWeight(style.Weight(theme.WeightSemibold))))
				ui.Show(func() bool { return count() > 0 }, func() {
					ui.Text(func() string { return strconv.Itoa(count()) }).Style(v.column, tnum)
				})
			})
			ui.Show(active, func() {
				ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Bottom(0), style.Height(2), style.Radius(1), style.Background(p.TextPrimary))
			})
		})
}

var agentSlugs = []string{"claude", "codex", "antigravity", "gemini", "opencode", "pi", "omp", "cursor"}

func outcomeFilterLabel(outcome string) string {
	switch outcome {
	case "":
		return "Any result"
	case "active":
		return "Running"
	case "completed":
		return "Succeeded"
	case "failed":
		return "Failed"
	case "skipped":
		return "Skipped"
	case "cancelled":
		return "Cancelled"
	case "never":
		return "Never ran"
	}
	return outcome
}

// filtering tells whether anything but the search narrows the lists.
func (v *view) filtering() func() bool {
	return v.has(func() bool { return v.s.ActiveFilterCount() > 0 })
}

func (v *view) clearSearchAndFilters() {
	v.s.SearchQuery.Set("")
	v.change(v.s.ClearFilters)
}

func (v *view) filterChips() {
	s, p := v.s, v.p
	ui.Show(v.filtering(), func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(6, 0), style.PaddingX(v.gutter), style.Gap(8),
			style.NoShrink(true), style.Align(style.Center), style.Background(p.FillQuaternary)).Children(func() {
			ui.ScrollView().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.MaxHeight(84)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(v.activeChips)
			})
			uikit.Button("Clear filters", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).
				Key("chips-clear-all").OnClick(func() { v.change(s.ClearFilters) })
		})
		theme.HDivider(p.BorderSubtle)
	})
}

// Each chip removes only its own value. The whole chip is a hit target;
// long host and bot names truncate before the close icon.
func (v *view) activeChips() {
	s, p := v.s, v.p
	chip := func(label func() string, clear func()) {
		lit := style.Background(p.FillSecondary)
		ui.ButtonBase().Label(func() string { return "Remove " + label() }).Tooltip(label).
			OnClick(func() { v.change(clear) }).
			Style(style.Height(24), style.MaxWidth(func() float32 { return min(240, max(100, v.width.Get()-148)) }),
				style.PaddingX(8), style.Gap(6), style.Radius(theme.RadiusSM), style.Align(style.Center),
				style.Background(p.FillTertiary), style.Hover(lit), style.Focused(lit), style.Cursor(style.CursorPointer)).
			Children(func() {
				ui.Text(label).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary), style.SingleLine(true), style.Shrink(1), style.MinWidth(0), ellipsis)
				ui.Icon(icons.Close).Style(style.Width(11), style.Height(11), style.NoShrink(true), style.TextColor(p.TextMuted))
			})
	}
	ui.Show(v.has(func() bool { return s.RunsAutoFilterKey != "" }), func() {
		chip(func() string {
			s.Rev.Track()
			if r := s.FindRow(s.RunsAutoFilterKey); r != nil {
				return "Automation: " + r.Automation.Name
			}
			return "Automation: " + s.RunsAutoFilterKey
		}, func() { s.RunsAutoFilterKey = "" })
	})
	ui.Show(v.has(func() bool { return s.FilterBotID != "" }), func() {
		chip(func() string {
			s.Rev.Track()
			return "Bot: " + v.botFilterLabel(s.FilterBotMachineID, s.FilterBotID)
		}, func() { s.FilterBotID, s.FilterBotMachineID = "", "" })
	})
	ui.For(func() []string { s.Rev.Track(); return s.machineFilters() }, func(id string) string { return id }, func(id string) {
		chip(func() string {
			if id == "__local__" {
				return "Host: This computer"
			}
			return "Host: " + v.hostFilterLabel(id)
		}, func() { s.toggleMachine(id) })
	})
	ui.Show(v.has(func() bool { return s.FilterEnabled != "" }), func() {
		chip(func() string {
			s.Rev.Track()
			switch s.FilterEnabled {
			case "paused":
				return "Status: Paused"
			case "attention":
				return "Status: Needs attention"
			}
			return "Status: Enabled"
		}, func() { s.FilterEnabled = "" })
	})
	ui.Show(v.has(func() bool { return s.FilterOutcome != "" && !(s.PageView == "runs" && s.FilterOutcome == "never") }), func() {
		chip(func() string {
			s.Rev.Track()
			if s.PageView == "runs" {
				return "Result: " + outcomeFilterLabel(s.FilterOutcome)
			}
			return "Last run: " + outcomeFilterLabel(s.FilterOutcome)
		}, func() { s.FilterOutcome = "" })
	})
	ui.For(func() []string { s.Rev.Track(); return s.agentFilters() }, func(id string) string { return id }, func(id string) {
		chip(rx.Const("Agent: "+AgentDisplayName(id)), func() { s.toggleAgent(id) })
	})
}
