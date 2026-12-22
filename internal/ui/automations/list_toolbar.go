package automations

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (v *view) listSurface() {
	showsRuns := rx.Derive(func() bool { return v.s.EffectivePageView() == "runs" }, &v.s.Rev)
	v.listToolbar(showsRuns.Get)
	theme.HDivider(v.p.BorderSubtle)
	v.filterChips()
	ui.Show(showsRuns, v.runsDashboard, v.automationsTable)
}

func (v *view) listToolbar(showsRuns func() bool) {
	s, p := v.s, v.p
	count := func(n func() int) func() int { return func() int { s.Rev.Track(); return n() } }
	ui.Row().Style(style.Width(style.Fill), style.Height(38), style.PaddingX(v.gutter), style.Gap(12), style.Align(style.Center), style.NoShrink(true), style.Background(p.BgPanel)).Children(func() {
		// Left: Orca Automations | Runs underline sub-tabs
		ui.Row().Style(style.Height(style.Fill), style.Gap(16), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			v.viewTab("tab-automations", "Automations", count(func() int { return len(s.Rows) }), rx.Not(showsRuns), s.ShowAutomationsList)
			v.viewTab("tab-runs", "Runs", count(s.TotalKnownRunsCount), showsRuns, func() { s.ShowRunsList("") })
		})

		ui.Box().Style(style.Grow(1), style.MinWidth(0))

		// Right: Consolidated Filters popover + Search input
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
			uikit.StyleMenuPopup(panel, 232, p)
			v.filtersPopover()
		})

		ui.Row().Style(style.NoShrink(true), style.Width(func() float32 {
			if v.width.Get() < 760 {
				return 176
			}
			return 236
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
			move := func(delta int) func() {
				return func() {
					if row := s.MoveSelection(delta); row != nil {
						s.Rev.Touch()
						v.notifySelected(*row)
					}
				}
			}
			search.Key("auto-search").
				OnShortcut(0, ui.KeyDown, move(1)).
				OnShortcut(0, ui.KeyUp, move(-1)).
				OnShortcut(0, ui.KeyEnter, func() {
					if row := s.FindRow(s.SelectedRowKey); row != nil && s.EffectivePageView() == "automations" {
						v.openDetail(*row)
					}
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

func (v *view) filtersPopover() {
	s, p := v.s, v.p
	heading := func(label string) {
		ui.Text(label).Style(style.FontSize(theme.FontXS-0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextMuted), style.Padding(6, 8, 3, 8), style.SingleLine(true))
	}
	divider := func() {
		ui.Box().Style(style.Width(style.Fill), style.Padding(3, 0)).Children(func() { theme.HDivider(p.Split) })
	}
	tint := style.Background(p.FillTertiary)
	option := func(key, label string, is func() bool, pick func()) {
		checked := v.has(is)
		ui.ButtonBase().Key(key).Label(label).OnClick(func() { v.change(pick) }).
			Style(style.Width(style.Fill), style.Height(27), style.PaddingX(8), style.Radius(theme.RadiusXS), style.Align(style.Center), style.Justify(style.SpaceBetween),
				style.Cursor(style.CursorPointer), style.Hover(tint), style.Focused(tint)).
			Children(func() {
				ui.Text(label).Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightRegular)), style.TextColor(p.TextSecondary),
					style.SingleLine(true), style.Grow(1), style.MinWidth(0), ellipsis,
					style.When(checked, style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary)))
				ui.Show(checked, func() {
					ui.Icon(icons.Check).Style(style.Width(13), style.Height(13), style.TextColor(p.Accent), style.NoShrink(true))
				})
			})
	}

	heading("STATUS")
	for _, opt := range []struct{ val, label string }{{"", "All statuses"}, {"enabled", "Active"}, {"paused", "Paused"}} {
		option("flt-st-"+opt.val, opt.label, func() bool { return s.FilterEnabled == opt.val }, func() { s.FilterEnabled = opt.val })
	}

	divider()
	heading("LAST RUN")
	for _, val := range []string{"", "active", "completed", "failed", "skipped"} {
		option("flt-out-"+val, outcomeFilterLabel(val), func() bool { return s.FilterOutcome == val }, func() { s.FilterOutcome = val })
	}

	ui.Show(v.showHost, func() {
		divider()
		heading("HOST")
		option("flt-host-all", "All hosts", func() bool { return s.FilterMachine == "" || s.FilterMachine == "__all__" }, func() { s.FilterMachine = "" })
		option("flt-host-local", "This computer", func() bool { return s.FilterMachine == "__local__" }, func() { s.FilterMachine = "__local__" })
		type host struct{ id, name string }
		ui.For(func() (hosts []host) {
			for _, m := range v.machines.Get() {
				if m.ID != "" {
					hosts = append(hosts, host{m.ID, m.Name})
				}
			}
			return hosts
		}, func(h host) string { return h.id }, func(h host) {
			option("flt-host-"+h.id, h.name, func() bool { return s.FilterMachine == h.id }, func() { s.FilterMachine = h.id })
		})
	})

	divider()
	heading("AGENT")
	option("flt-ag-all", "All agents", func() bool { return s.FilterAgent == "" }, func() { s.FilterAgent = "" })
	for _, slug := range agentSlugs {
		option("flt-ag-"+slug, AgentDisplayName(slug), func() bool { return strings.EqualFold(s.FilterAgent, slug) }, func() { s.FilterAgent = slug })
	}

	ui.Show(v.filtering(), func() {
		divider()
		uikit.Button("Clear all filters", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Block: true}).
			Key("flt-clear-pop").OnClick(func() {
			v.change(s.ClearFilters)
			s.FilterMenuOpen.Set(false)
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
	}
	return outcome
}

// filtering tells whether anything but the search narrows the lists.
func (v *view) filtering() func() bool {
	return v.has(func() bool { return v.s.ActiveFilterCount() > 0 || v.s.RunsAutoFilterKey != "" })
}

func (v *view) clearSearchAndFilters() {
	v.s.SearchQuery.Set("")
	v.change(v.s.ClearFilters)
}

func (v *view) filterChips() {
	s, p := v.s, v.p
	// chip shows label while it is not "", and clears its filter when closed.
	chip := func(tone uikit.Tone, label func() string, clearFilter func()) {
		ui.DynamicOn(func() string { s.Rev.Track(); return label() }, func(label string) {
			if label == "" {
				return
			}
			uikit.Tag(label, p, uikit.TagProps{Tone: tone, Outlined: true, Closable: true, CloseLabel: label, OnClose: func() { v.change(clearFilter) }})
		})
	}
	ui.Show(v.filtering(), func() {
		ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Background(p.FillQuaternary)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Padding(6, 24), style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
				chip(uikit.ToneAccent, func() string {
					if s.RunsAutoFilterKey == "" {
						return ""
					}
					if r := s.FindRow(s.RunsAutoFilterKey); r != nil {
						return "Automation: " + r.Automation.Name
					}
					return "Automation: " + s.RunsAutoFilterKey
				}, func() { s.RunsAutoFilterKey = "" })
				chip(uikit.ToneNeutral, func() string {
					switch s.FilterMachine {
					case "", "__all__":
						return ""
					case "__local__":
						return "Host: This computer"
					}
					return "Host: " + lookupMachineName(v.machines.Get(), s.FilterMachine)
				}, func() { s.FilterMachine = "" })
				chip(uikit.ToneNeutral, func() string {
					switch s.FilterEnabled {
					case "":
						return ""
					case "paused":
						return "Status: Paused"
					}
					return "Status: Active"
				}, func() { s.FilterEnabled = "" })
				chip(uikit.ToneNeutral, func() string {
					if s.FilterOutcome == "" {
						return ""
					}
					return "Last run: " + outcomeFilterLabel(s.FilterOutcome)
				}, func() { s.FilterOutcome = "" })
				chip(uikit.ToneNeutral, func() string {
					if s.FilterAgent == "" {
						return ""
					}
					return "Agent: " + AgentDisplayName(s.FilterAgent)
				}, func() { s.FilterAgent = "" })
				uikit.Button("Clear filters", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).
					Key("chips-clear-all").OnClick(func() { v.change(s.ClearFilters) })
			})
			theme.HDivider(p.BorderSubtle)
		})
	})
}
