package automations

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type Callbacks struct {
	Palette            theme.Palette
	RailVisible        bool
	Machines           []MachineInfo
	OnRefresh          func()
	OnOpenCreate       func(defaultMachineID string)
	OnOpenEdit         func(row HostAutomationRow)
	OnToggleEnabled    func(row HostAutomationRow, enabled bool)
	OnRunNow           func(row HostAutomationRow)
	OnCancelRun        func(row HostAutomationRow, run orcarpc.AutomationRunItem)
	OnDelete           func(row HostAutomationRow)
	OnSelectAutomation func(row HostAutomationRow)
	OnFetchFullRun     func(machineID, automationID, runID string)
	OnOpenSession      func(machineID string, auto orcarpc.AutomationItem, run orcarpc.AutomationRunItem)
	OnLoadRepoHooks    func(machineID, repoID, baseBranch string)
	OnSubmitEditor     func(sub EditorSubmission)
	// OnImportFromOrca copies the local Orca profile's automations into this computer's profile.
	OnImportFromOrca func()
}

// Render builds GOrca's Orca-inspired full-width Automations workbench:
//   - Unified window-drag top bar with contextual drill-down breadcrumbs & single primary CTA
//   - Automations | Runs sub-navigation with consolidated Filters popover & active chips
//   - Full-width sortable Automations table (adaptive single-host vs multi-host columns)
//   - Drill-down Automation Detail (3-cell Run Health Strip + Prompt/Config + Recent Runs rail) & Run Details
func Render(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	viewMode := s.EffectivePageView()
	filtered := s.FilteredRows()
	showHost := hasMultipleHosts(s, cb.Machines)
	winW, _ := c.Size()
	if winW <= 0 {
		winW = 1200
	} else if cb.RailVisible && winW > 40 {
		winW -= 40
	}

	ui.Column(c).Grow(1).FillHeight().MinWidth(0).Background(p.BgPanel).Children(func() {
		renderTopBar(c, s, viewMode, len(filtered), len(s.Rows), p, cb)
		theme.HDivider(c, p.BorderSubtle)

		switch viewMode {
		case "detail":
			if row := s.FindRow(s.SelectedRowKey); row != nil {
				renderAutomationDetailPage(c, s, *row, showHost, winW, p, cb)
			} else {
				renderListSurface(c, s, "automations", filtered, showHost, winW, p, cb)
			}
		case "run":
			if row := s.FindRow(s.SelectedRowKey); row != nil {
				renderRunDetailsPage(c, s, *row, showHost, winW, p, cb)
			} else {
				renderListSurface(c, s, "automations", filtered, showHost, winW, p, cb)
			}
		case "runs":
			renderListSurface(c, s, "runs", filtered, showHost, winW, p, cb)
		default:
			if len(s.Rows) == 0 {
				renderEmptyState(c, s, winW, p, cb)
			} else {
				renderListSurface(c, s, "automations", filtered, showHost, winW, p, cb)
			}
		}
	})

	renderEditorModal(c, s, cb)
	renderDeleteConfirmModal(c, s, cb)
}

func hasMultipleHosts(s *State, machines []MachineInfo) bool {
	if len(machines) > 1 {
		return true
	}
	for _, r := range s.Rows {
		if r.MachineID != "" {
			return true
		}
	}
	return false
}

func renderTopBar(c *ui.Context, s *State, viewMode string, shownCount, totalCount int, p theme.Palette, cb Callbacks) {
	leftPad := float32(16)
	if runtime.GOOS == "darwin" {
		leftPad = 76
		if cb.RailVisible {
			leftPad = 36
		}
	}
	ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(leftPad).PaddingRight(16).
		Gap(8).AlignItems(ui.Center).Shrink(0).DragWindow().Background(p.BgChrome).Children(func() {
		switch viewMode {
		case "detail":
			row := s.FindRow(s.SelectedRowKey)
			if uikit.Button(c.Key("bc-root-detail"), "Automations", p, uikit.ButtonProps{
				Variant: uikit.BtnGhost,
				Size:    theme.SizeSM,
				Icon:    icons.ChevronLeft,
			}).Clicked() {
				s.ShowAutomationsList()
			}
			if row != nil {
				ui.Text(c, "/").FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine()
				ui.Text(c, row.Automation.Name).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).
					TextColor(p.TextPrimary).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
			}
			ui.Box(c).Grow(1).MinWidth(0)
			renderRefreshIcon(c, p, cb)
			if row != nil {
				renderDetailHeaderActions(c, s, *row, p, cb)
			}

		case "run":
			row := s.FindRow(s.SelectedRowKey)
			if uikit.Button(c.Key("bc-root-run"), "Automations", p, uikit.ButtonProps{
				Variant: uikit.BtnGhost,
				Size:    theme.SizeSM,
			}).Clicked() {
				s.ShowAutomationsList()
			}
			if row != nil {
				ui.Text(c, "/").FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine()
				if uikit.Button(c.Key("bc-auto-run"), row.Automation.Name, p, uikit.ButtonProps{
					Variant: uikit.BtnGhost,
					Size:    theme.SizeSM,
				}).Clicked() {
					s.OpenDetail(row.Key())
					if cb.OnSelectAutomation != nil {
						cb.OnSelectAutomation(*row)
					}
				}
				run := resolveCurrentRun(s, *row)
				if run != nil {
					ui.Text(c, "/").FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine()
					runLbl := "Run"
					if run.RunNumber > 0 {
						runLbl = fmt.Sprintf("Run #%d", run.RunNumber)
					}
					ui.Text(c, runLbl).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).
						FontFeatures("tnum").TextColor(p.TextPrimary).SingleLine()
				}
				ui.Box(c).Grow(1).MinWidth(0)
				renderRefreshIcon(c, p, cb)
				if run != nil {
					renderRunHeaderActions(c, s, *row, *run, p, cb)
				}
			} else {
				ui.Box(c).Grow(1).MinWidth(0)
				renderRefreshIcon(c, p, cb)
			}

		default:
			ui.Text(c, "Automations").FontSize(theme.FontMD).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()

			ui.Box(c).Grow(1).MinWidth(0)
			renderRefreshIcon(c, p, cb)

			if uikit.Button(c.Key("auto-new-btn"), "New Automation", p, uikit.ButtonProps{
				Variant: uikit.BtnPrimary,
				Size:    theme.SizeSM,
				Icon:    icons.Plus,
			}).Clicked() {
				openCreateForCurrentScope(s, cb)
			}
		}
	})
}

func renderRefreshIcon(c *ui.Context, p theme.Palette, cb Callbacks) {
	if uikit.ActionIcon(c.Key("auto-refresh"), icons.Refresh, p, uikit.ActionIconProps{
		BoxSize:   theme.ControlSM,
		GlyphSize: 14,
		Title:     "Refresh automations",
		Tooltip:   "Refresh automations",
	}).Clicked() && cb.OnRefresh != nil {
		cb.OnRefresh()
	}
}

func openCreateForCurrentScope(s *State, cb Callbacks) {
	defaultMachine := ""
	if s.FilterMachine != "" && s.FilterMachine != "__all__" && s.FilterMachine != "__local__" {
		defaultMachine = s.FilterMachine
	}
	s.OpenCreateModal(defaultMachine, cb.Machines)
	if cb.OnOpenCreate != nil {
		cb.OnOpenCreate(defaultMachine)
	}
}

func renderListSurface(c *ui.Context, s *State, tab string, filtered []HostAutomationRow, showHost bool, winW float32, p theme.Palette, cb Callbacks) {
	renderListToolbar(c, s, tab, showHost, winW, p, cb)
	theme.HDivider(c, p.BorderSubtle)
	renderActiveFilterChipsBar(c, s, p, cb)

	if tab == "runs" {
		renderRunsDashboard(c, s, showHost, winW, p, cb)
		return
	}
	renderAutomationsTable(c, s, filtered, showHost, winW, p, cb)
}

func renderListToolbar(c *ui.Context, s *State, activeTab string, showHost bool, winW float32, p theme.Palette, cb Callbacks) {
	padX := float32(24)
	searchW := float32(236)
	if winW < 760 {
		padX = 14
		searchW = 176
	}
	ui.Row(c).FillWidth().Height(38).PaddingX(padX).Gap(12).AlignItems(ui.Center).Shrink(0).Background(p.BgPanel).Children(func() {
		// Left: Orca Automations | Runs underline sub-tabs
		ui.Row(c).FillHeight().Gap(16).AlignItems(ui.Center).Shrink(0).Children(func() {
			renderUnderlineViewTab(c, "tab-automations", "Automations", len(s.Rows), activeTab == "automations", p, func() {
				s.ShowAutomationsList()
			})
			renderUnderlineViewTab(c, "tab-runs", "Runs", s.TotalKnownRunsCount(), activeTab == "runs", p, func() {
				s.ShowRunsList("")
			})
		})

		ui.Box(c).Grow(1).MinWidth(0)

		// Right: Consolidated Filters popover + Search input
		activeFilters := s.ActiveFilterCount()
		filterText := "Filters"
		if activeFilters > 0 {
			filterText = fmt.Sprintf("Filters · %d", activeFilters)
		}
		fBtn := uikit.Button(c.Key("auto-filters-btn"), filterText, p, uikit.ButtonProps{
			Variant:      uikit.BtnDefault,
			Size:         theme.SizeSM,
			Icon:         icons.ListFilter,
			TrailingIcon: icons.ChevronDown,
			Active:       activeFilters > 0 || s.FilterMenuOpen,
			Tabular:      activeFilters > 0,
		})
		if fBtn.Clicked() {
			s.FilterMenuOpen = !s.FilterMenuOpen
		}
		ui.PopoverBase(c, fBtn, &s.FilterMenuOpen, func(panel ui.Element) {
			uikit.StyleMenuPopup(panel, 232, p)
			panel.Children(func() {
				renderFiltersPopover(c, s, showHost, p, cb)
			})
		})

		placeholder := "Search automations…"
		if activeTab == "runs" {
			placeholder = "Search runs…"
		}
		inp := uikit.Input(c.Key("auto-search"), &s.SearchQuery, p, uikit.InputProps{
			Variant:     uikit.FieldFilled,
			Size:        theme.SizeSM,
			Placeholder: placeholder,
			Label:       "Filter automations",
			Prefix:      icons.Search,
			Clearable:   true,
			Width:       searchW,
		})
		inp.OnShortcut(0, ui.KeyDown, func() {
			if next := s.MoveSelection(1); next != nil && cb.OnSelectAutomation != nil {
				cb.OnSelectAutomation(*next)
			}
		})
		inp.OnShortcut(0, ui.KeyUp, func() {
			if prev := s.MoveSelection(-1); prev != nil && cb.OnSelectAutomation != nil {
				cb.OnSelectAutomation(*prev)
			}
		})
		inp.OnShortcut(0, ui.KeyEnter, func() {
			if activeTab == "automations" && s.SelectedRowKey != "" {
				if row := s.FindRow(s.SelectedRowKey); row != nil {
					s.OpenDetail(row.Key())
					if cb.OnSelectAutomation != nil {
						cb.OnSelectAutomation(*row)
					}
				}
			}
		})
	})
}

func renderUnderlineViewTab(c *ui.Context, key, title string, count int, active bool, p theme.Palette, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).FillHeight().PaddingX(2).
		AlignItems(ui.Center).Justify(ui.Center).Label(title).Cursor(ui.CursorPointer)
	fg := p.TextMuted
	weight := theme.WeightMedium
	if active {
		fg = p.TextPrimary
		weight = theme.WeightSemibold
	} else if btn.Hovered() || btn.Focused() {
		fg = p.TextSecondary
	}
	btn.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(theme.FontBase).FontWeight(weight).TextColor(fg).SingleLine()
			if count > 0 {
				ui.Text(c, strconv.Itoa(count)).FontSize(theme.FontXS).FontWeight(theme.WeightMedium).
					FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			}
		})
		if active {
			ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(2).Radius(1).Background(p.TextPrimary)
		}
	})
	if btn.Clicked() && onClick != nil {
		onClick()
	}
}

func renderFiltersPopover(c *ui.Context, s *State, showHost bool, p theme.Palette, cb Callbacks) {
	sectionHeading := func(lbl string) {
		ui.Text(c, lbl).FontSize(theme.FontXS-0.5).FontWeight(theme.WeightSemibold).
			TextColor(p.TextMuted).Padding(6, 8, 3, 8).SingleLine()
	}
	optionRow := func(key, label string, checked bool, onPick func()) {
		btn := ui.ButtonBase(c.Key(key)).FillWidth().Height(27).PaddingX(8).Radius(theme.RadiusXS).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).Label(label).Cursor(ui.CursorPointer)
		if btn.Hovered() || btn.Focused() {
			btn.Background(p.FillTertiary)
		}
		fg := p.TextSecondary
		w := theme.WeightRegular
		if checked {
			fg = p.TextPrimary
			w = theme.WeightMedium
		}
		btn.Children(func() {
			ui.Text(c, label).FontSize(theme.FontSM).FontWeight(w).TextColor(fg).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
			if checked {
				ui.Icon(c, icons.Check).Size(13, 13).TextColor(p.Accent).Shrink(0)
			}
		})
		if btn.Clicked() && onPick != nil {
			onPick()
		}
	}

	sectionHeading("STATUS")
	for _, opt := range []struct{ val, lbl string }{
		{"", "All statuses"},
		{"enabled", "Active"},
		{"paused", "Paused"},
	} {
		v := opt.val
		optionRow("flt-st-"+v, opt.lbl, s.FilterEnabled == v, func() { s.FilterEnabled = v })
	}

	ui.Box(c).FillWidth().PaddingY(3).Children(func() { theme.HDivider(c, p.Split) })
	sectionHeading("LAST RUN")
	for _, opt := range []struct{ val, lbl string }{
		{"", "Any result"},
		{"active", "Running"},
		{"completed", "Succeeded"},
		{"failed", "Failed"},
		{"skipped", "Skipped"},
	} {
		v := opt.val
		optionRow("flt-out-"+v, opt.lbl, s.FilterOutcome == v, func() { s.FilterOutcome = v })
	}

	if showHost {
		ui.Box(c).FillWidth().PaddingY(3).Children(func() { theme.HDivider(c, p.Split) })
		sectionHeading("HOST")
		optionRow("flt-host-all", "All hosts", s.FilterMachine == "" || s.FilterMachine == "__all__", func() {
			s.FilterMachine = ""
		})
		optionRow("flt-host-local", "This computer", s.FilterMachine == "__local__", func() {
			s.FilterMachine = "__local__"
		})
		for _, mach := range cb.Machines {
			if mach.ID == "" {
				continue
			}
			mid, mname := mach.ID, mach.Name
			optionRow("flt-host-"+mid, mname, s.FilterMachine == mid, func() {
				s.FilterMachine = mid
			})
		}
	}

	ui.Box(c).FillWidth().PaddingY(3).Children(func() { theme.HDivider(c, p.Split) })
	sectionHeading("AGENT")
	optionRow("flt-ag-all", "All agents", s.FilterAgent == "", func() { s.FilterAgent = "" })
	for _, ag := range []string{"claude", "codex", "antigravity", "gemini", "opencode", "pi", "omp", "cursor"} {
		slug := ag
		optionRow("flt-ag-"+slug, AgentDisplayName(slug), strings.EqualFold(s.FilterAgent, slug), func() {
			s.FilterAgent = slug
		})
	}

	if s.ActiveFilterCount() > 0 || s.RunsAutoFilterKey != "" {
		ui.Box(c).FillWidth().PaddingY(3).Children(func() { theme.HDivider(c, p.Split) })
		if uikit.Button(c.Key("flt-clear-pop"), "Clear all filters", p, uikit.ButtonProps{
			Variant: uikit.BtnGhost,
			Size:    theme.SizeSM,
			Block:   true,
		}).Clicked() {
			s.ClearFilters()
			s.FilterMenuOpen = false
		}
	}
}

func renderActiveFilterChipsBar(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	if s.ActiveFilterCount() == 0 && s.RunsAutoFilterKey == "" {
		return
	}
	ui.Column(c).FillWidth().Shrink(0).Background(p.FillQuaternary).Children(func() {
		ui.Row(c).FillWidth().Padding(6, 24).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			if s.RunsAutoFilterKey != "" {
				autoName := s.RunsAutoFilterKey
				if r := s.FindRow(s.RunsAutoFilterKey); r != nil {
					autoName = r.Automation.Name
				}
				uikit.Tag(c, "Automation: "+autoName, p, uikit.TagProps{
					Tone:     uikit.ToneAccent,
					Outlined: true,
					Closable: true,
					OnClose:  func() { s.RunsAutoFilterKey = "" },
				})
			}
			if s.FilterMachine != "" && s.FilterMachine != "__all__" {
				mName := "This computer"
				if s.FilterMachine != "__local__" {
					mName = lookupMachineName(cb.Machines, s.FilterMachine)
				}
				uikit.Tag(c, "Host: "+mName, p, uikit.TagProps{
					Tone:     uikit.ToneNeutral,
					Outlined: true,
					Closable: true,
					OnClose:  func() { s.FilterMachine = "" },
				})
			}
			if s.FilterEnabled != "" {
				lbl := "Active"
				if s.FilterEnabled == "paused" {
					lbl = "Paused"
				}
				uikit.Tag(c, "Status: "+lbl, p, uikit.TagProps{
					Tone:     uikit.ToneNeutral,
					Outlined: true,
					Closable: true,
					OnClose:  func() { s.FilterEnabled = "" },
				})
			}
			if s.FilterOutcome != "" {
				lbl := s.FilterOutcome
				switch s.FilterOutcome {
				case "completed":
					lbl = "Succeeded"
				case "failed":
					lbl = "Failed"
				case "active":
					lbl = "Running"
				case "skipped":
					lbl = "Skipped"
				}
				uikit.Tag(c, "Last run: "+lbl, p, uikit.TagProps{
					Tone:     uikit.ToneNeutral,
					Outlined: true,
					Closable: true,
					OnClose:  func() { s.FilterOutcome = "" },
				})
			}
			if s.FilterAgent != "" {
				uikit.Tag(c, "Agent: "+AgentDisplayName(s.FilterAgent), p, uikit.TagProps{
					Tone:     uikit.ToneNeutral,
					Outlined: true,
					Closable: true,
					OnClose:  func() { s.FilterAgent = "" },
				})
			}
			if uikit.Button(c.Key("chips-clear-all"), "Clear filters", p, uikit.ButtonProps{
				Variant: uikit.BtnGhost,
				Size:    theme.SizeSM,
			}).Clicked() {
				s.ClearFilters()
			}
		})
		theme.HDivider(c, p.BorderSubtle)
	})
}

func renderAutomationsTable(c *ui.Context, s *State, rows []HostAutomationRow, showHost bool, winW float32, p theme.Palette, cb Callbacks) {
	if len(rows) == 0 {
		ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Padding(32).Gap(10).Children(func() {
			ui.Text(c, "No automations match the current filters").FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			ui.Text(c, "Adjust your search query or clear active filters to see all scheduled automations.").
				FontSize(theme.FontSM).TextColor(p.TextMuted)
			if uikit.Button(c.Key("clear-auto-filters"), "Clear filters", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault,
				Size:    theme.SizeSM,
			}).Clicked() {
				s.SearchQuery = ""
				s.ClearFilters()
			}
		})
		return
	}

	showProjectCol := winW >= 660
	showHostCol := showHost && winW >= 780
	showNextCol := winW >= 540
	padX := float32(24)
	if winW < 760 {
		padX = 14
	}

	ui.Scroll(c).Fill().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(12, padX, 28, padX).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(1200).Children(func() {
				// Sticky-style clean table header
				ui.Row(c).FillWidth().Height(32).PaddingX(10).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Grow(1).MinWidth(180).AlignItems(ui.Center).Children(func() {
						renderSortColumnHeader(c, "sort-col-name", "Name", s.SortBy == "name", s.SortAsc, p, func() {
							if s.SortBy == "name" {
								s.SortAsc = !s.SortAsc
							} else {
								s.SortBy = "name"
								s.SortAsc = true
							}
						})
					})
					if showProjectCol {
						ui.Box(c).Width(164).Shrink(0).Children(func() {
							ui.Text(c, "Project").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
						})
					}
					if showHostCol {
						ui.Box(c).Width(132).Shrink(0).Children(func() {
							ui.Text(c, "Host").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
						})
					}
					if showNextCol {
						ui.Box(c).Width(128).Shrink(0).Children(func() {
							ui.Text(c, "Next run").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
						})
					}
					ui.Row(c).Width(148).Shrink(0).AlignItems(ui.Center).Children(func() {
						renderSortColumnHeader(c, "sort-col-last", "Last run", s.SortBy != "name", s.SortAsc, p, func() {
							if s.SortBy == "lastRun" || s.SortBy == "" {
								s.SortAsc = !s.SortAsc
							} else {
								s.SortBy = "lastRun"
								s.SortAsc = false
							}
						})
					})
					ui.Box(c).Width(32).Shrink(0)
				})
				theme.HDivider(c, p.BorderSubtle)

				for i := range rows {
					row := rows[i]
					renderAutomationTableRow(c, s, row, showProjectCol, showHostCol, showNextCol, p, cb)
					theme.HDivider(c, p.Split)
				}
			})
		})
	})
}

func renderSortColumnHeader(c *ui.Context, key, label string, active, asc bool, p theme.Palette, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Height(24).PaddingX(4).MarginLeft(-4).Radius(theme.RadiusXS).
		AlignItems(ui.Center).Gap(4).Label("Sort by " + label).Cursor(ui.CursorPointer)
	fg := p.TextMuted
	if active {
		fg = p.TextSecondary
	}
	if btn.Hovered() || btn.Focused() {
		btn.Background(p.FillTertiary)
		fg = p.TextPrimary
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(fg).SingleLine()
		if active {
			ic := icons.ArrowDown
			if asc {
				ic = icons.ArrowUp
			}
			ui.Icon(c, ic).Size(11, 11).TextColor(fg).Shrink(0)
		}
	})
	if btn.Clicked() && onClick != nil {
		onClick()
	}
}

func renderAutomationTableRow(c *ui.Context, s *State, row HostAutomationRow, showProject, showHost, showNext bool, p theme.Palette, cb Callbacks) {
	a := row.Automation
	key := row.Key()
	projName, wsName := ResolveRowProjectAndWorkspace(row, cb.Machines)

	rowWrap := ui.Row(c.Key("tbl-row-"+key)).FillWidth().MinHeight(54).Padding(8, 10).Gap(12).
		AlignItems(ui.Center).Radius(theme.RadiusSM).Transition(theme.ButtonTransition)
	if rowWrap.Hovered() {
		rowWrap.Background(p.FillTertiary)
	}
	rowWrap.PopoverMenu(func(m *ui.Menu) {
		populateRowActionMenu(m, s, row, cb)
	})

	rowWrap.Children(func() {
		// Clickable main cells open Automation Detail
		mainBtn := ui.ButtonBase(c.Key("open-detail-" + key)).Grow(1).MinWidth(0).
			AlignItems(ui.Center).Label(a.Name).Cursor(ui.CursorPointer)
		mainBtn.Children(func() {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				// 1. Name + Agent mark + compact schedule subtitle
				ui.Row(c).Grow(1).MinWidth(160).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Size(28, 28).Radius(theme.RadiusSM).Shrink(0).
						Background(p.FillTertiary).Border(1, p.BorderSubtle).
						AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						opacity := float32(1)
						if !a.Enabled {
							opacity = 0.55
						}
						icons.RenderAgentWithOpacity(c, a.AgentID, 15, p.TextSecondary, opacity)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							nameCol := p.TextPrimary
							if !a.Enabled {
								nameCol = p.TextSecondary
							}
							ui.Text(c, a.Name).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).
								TextColor(nameCol).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
							if row.Selector.Kind == "orphan" {
								uikit.Tag(c, "Orphaned", p, uikit.TagProps{Tone: uikit.ToneWarning})
							}
						})
						schedLine := FormatScheduleShort(a.RRule)
						if a.WorkspaceMode == "new_per_run" {
							schedLine += " · Worktree per run"
						}
						ui.Text(c, schedLine).FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).
							SingleLine().Ellipsis("…")
					})
				})

				// 2. Project / Workspace
				if showProject {
					ui.Column(c).Width(164).Shrink(0).Gap(1).MinWidth(0).Children(func() {
						ui.Text(c, projName).FontSize(theme.FontSM + 0.5).TextColor(p.TextSecondary).
							SingleLine().Ellipsis("…")
						if wsName != "" && wsName != projName && a.WorkspaceMode != "new_per_run" {
							ui.Text(c, wsName).FontSize(theme.FontXS).TextColor(p.TextMuted).
								SingleLine().Ellipsis("…")
						}
					})
				}

				// 3. Host (multi-host only)
				if showHost {
					ui.Row(c).Width(132).Shrink(0).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
						hostIcon := icons.Desktop
						if row.MachineID != "" {
							hostIcon = icons.Server
						}
						ui.Icon(c, hostIcon).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
						ui.Text(c, row.MachineName).FontSize(theme.FontSM + 0.5).TextColor(p.TextSecondary).
							SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
					})
				}

				// 4. Next run
				if showNext {
					ui.Column(c).Width(128).Shrink(0).Gap(2).Children(func() {
						if !a.Enabled {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Border(1.25, p.TextMuted).Shrink(0)
								ui.Text(c, "Paused").FontSize(theme.FontSM + 0.5).TextColor(p.TextMuted).SingleLine()
							})
						} else if a.NextRunAt > 0 {
							ui.Text(c, FormatRelativeTime(a.NextRunAt)).FontSize(theme.FontSM + 0.5).
								FontFeatures("tnum").TextColor(p.TextPrimary).SingleLine()
							ui.Text(c, FormatTimestampCompact(a.NextRunAt)).FontSize(theme.FontXS).
								FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
						} else {
							ui.Text(c, "Scheduled").FontSize(theme.FontSM + 0.5).TextColor(p.TextMuted).SingleLine()
						}
					})
				}

				// 5. Last run status + relative time
				ui.Column(c).Width(148).Shrink(0).Gap(2).Children(func() {
					renderRunOutcomeCell(c, row.LatestRun, p)
				})
			})
		})
		if mainBtn.Clicked() {
			s.OpenDetail(key)
			if cb.OnSelectAutomation != nil {
				cb.OnSelectAutomation(row)
			}
		}

		// 6. Trailing ⋯ action menu
		ui.Box(c).Width(32).Shrink(0).AlignItems(ui.End).Children(func() {
			uikit.ActionIcon(c.Key("row-more-"+key), icons.MoreHorizontal, p, uikit.ActionIconProps{
				BoxSize:   26,
				GlyphSize: 14,
				Title:     "Automation actions for " + a.Name,
				Tooltip:   "Actions",
			}).PopoverMenuButton(func(m *ui.Menu) {
				populateRowActionMenu(m, s, row, cb)
			})
		})
	})
}

func populateRowActionMenu(m *ui.Menu, s *State, row HostAutomationRow, cb Callbacks) {
	if m.Item("Open details").Chosen() {
		s.OpenDetail(row.Key())
		if cb.OnSelectAutomation != nil {
			cb.OnSelectAutomation(row)
		}
	}
	if row.LatestRun != nil && CanOpenRunSession(*row.LatestRun) {
		menuLbl := "Resume latest run"
		if IsActiveRunStatus(row.LatestRun.Status) {
			menuLbl = "Open live session"
		}
		if m.Item(menuLbl).Chosen() && cb.OnOpenSession != nil {
			cb.OnOpenSession(row.MachineID, row.Automation, *row.LatestRun)
		}
	}
	if m.Item("Run now").Disabled(s.BusyByKey[row.Key()]).Chosen() && cb.OnRunNow != nil {
		cb.OnRunNow(row)
	}
	if m.Item("Edit automation…").Chosen() {
		s.OpenEditModal(row)
		if cb.OnOpenEdit != nil {
			cb.OnOpenEdit(row)
		}
	}
	toggleLbl := "Pause automation"
	if !row.Automation.Enabled {
		toggleLbl = "Resume automation"
	}
	if m.Item(toggleLbl).Chosen() && cb.OnToggleEnabled != nil {
		cb.OnToggleEnabled(row, !row.Automation.Enabled)
	}
	m.Separator()
	if m.Item("Delete automation…").Chosen() {
		cp := row
		s.ConfirmDeleteTarget = &cp
		s.ConfirmDeleteOpen = true
	}
}

func renderRunOutcomeCell(c *ui.Context, run *orcarpc.AutomationRunItem, p theme.Palette) {
	if run == nil {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Background(p.BorderStrong).Shrink(0)
			ui.Text(c, "Never ran").FontSize(theme.FontSM + 0.5).TextColor(p.TextMuted).SingleLine()
		})
		return
	}
	word, dotCol, textCol := runOutcomeVisual(run.Status, run.ErrorCode, p)
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		if IsActiveRunStatus(run.Status) {
			uikit.Spinner(c, 11, dotCol)
		} else {
			ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Background(dotCol).Shrink(0)
		}
		ui.Text(c, word).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightMedium).TextColor(textCol).SingleLine()
	})
	if run.CreatedAt > 0 {
		sub := FormatRelativeTime(run.CreatedAt)
		if run.RunNumber > 0 {
			sub = fmt.Sprintf("#%d · %s", run.RunNumber, sub)
		}
		ui.Text(c, sub).FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
	}
}

func runOutcomeVisual(status, errorCode string, p theme.Palette) (label string, dotCol, textCol ui.Color) {
	switch status {
	case "completed":
		return "Succeeded", p.Success, p.TextPrimary
	case "pending":
		return "Queued", p.Info, p.TextPrimary
	case "dispatching":
		return "Starting", p.Info, p.TextPrimary
	case "dispatched":
		return "Running", p.Accent, p.TextPrimary
	case "dispatch_failed":
		switch errorCode {
		case "runCancelled":
			return "Cancelled", p.TextMuted, p.TextSecondary
		case "runTimedOut":
			return "Timed out", p.Danger, p.Danger
		default:
			return "Failed", p.Danger, p.Danger
		}
	case "skipped_precheck":
		return "Skipped", p.TextMuted, p.TextSecondary
	case "skipped_busy", "skipped_offline", "skipped_unavailable":
		return "Skipped", p.Warning, p.TextSecondary
	default:
		if status == "" {
			return "Never ran", p.BorderStrong, p.TextMuted
		}
		return status, p.TextMuted, p.TextSecondary
	}
}

func renderRunsDashboard(c *ui.Context, s *State, showHost bool, winW float32, p theme.Palette, cb Callbacks) {
	entries := s.FilteredRunEntries()
	if len(entries) == 0 {
		ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Padding(32).Gap(10).Children(func() {
			ui.Text(c, "No automation runs recorded yet").FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			ui.Text(c, "Scheduled ticks and manual Run Now executions appear here with live output and token spend.").
				FontSize(theme.FontSM).TextColor(p.TextMuted).MaxWidth(420).TextAlign(ui.Center).Wrap()
			if s.ActiveFilterCount() > 0 || s.RunsAutoFilterKey != "" || s.SearchQuery != "" {
				if uikit.Button(c.Key("clear-runs-filters"), "Clear filters", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
				}).Clicked() {
					s.SearchQuery = ""
					s.ClearFilters()
				}
			}
		})
		return
	}

	showWSCol := winW >= 700
	showHostCol := showHost && winW >= 820
	showSpendCol := winW >= 580
	padX := float32(24)
	if winW < 760 {
		padX = 14
	}

	ui.Scroll(c).Fill().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(12, padX, 28, padX).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(1200).Children(func() {
				ui.Row(c).FillWidth().Height(32).PaddingX(10).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Width(136).Shrink(0).Children(func() {
						ui.Text(c, "Run").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
					})
					ui.Box(c).Grow(1).MinWidth(160).Children(func() {
						ui.Text(c, "Automation").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
					})
					ui.Box(c).Width(132).Shrink(0).Children(func() {
						ui.Text(c, "Result").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
					})
					if showWSCol {
						ui.Box(c).Width(156).Shrink(0).Children(func() {
							ui.Text(c, "Workspace").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
						})
					}
					if showHostCol {
						ui.Box(c).Width(128).Shrink(0).Children(func() {
							ui.Text(c, "Host").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
						})
					}
					if showSpendCol {
						ui.Row(c).Width(96).Shrink(0).Justify(ui.End).Children(func() {
							ui.Text(c, "Est. spend").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
						})
					}
					ui.Box(c).Width(88).Shrink(0)
				})
				theme.HDivider(c, p.BorderSubtle)

				for i := range entries {
					e := entries[i]
					run := e.Run
					row := e.Row
					canOpen := CanOpenRunSession(run)
					rowWrap := ui.Row(c.Key("runs-wrap-"+row.Key()+"-"+run.ID)).
						FillWidth().MinHeight(48).Padding(7, 10).Gap(12).
						AlignItems(ui.Center).Radius(theme.RadiusSM).Transition(theme.ButtonTransition)
					if rowWrap.Hovered() {
						rowWrap.Background(p.FillTertiary)
					}
					rowWrap.PopoverMenu(func(m *ui.Menu) {
						populateRunRowActionMenu(m, s, row, run, cb)
					})
					rowWrap.Children(func() {
						btn := ui.ButtonBase(c.Key("runs-row-" + row.Key() + "-" + run.ID)).
							Grow(1).MinWidth(0).
							AlignItems(ui.Center).Label(fmt.Sprintf("%s Run %d", row.Automation.Name, run.RunNumber)).
							Cursor(ui.CursorPointer)
						btn.Children(func() {
							ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
								// Run # + time
								ui.Column(c).Width(136).Shrink(0).Gap(2).Children(func() {
									numStr := "Run"
									if run.RunNumber > 0 {
										numStr = fmt.Sprintf("#%d", run.RunNumber)
									}
									trig := "Scheduled"
									if run.Trigger == "manual" {
										trig = "Manual"
									}
									ui.Text(c, numStr+" · "+trig).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).
										FontFeatures("tnum").TextColor(p.TextPrimary).SingleLine()
									ui.Text(c, FormatTimestampCompact(run.CreatedAt)).FontSize(theme.FontXS).
										FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
								})

								// Automation + agent icon
								ui.Row(c).Grow(1).MinWidth(160).Gap(8).AlignItems(ui.Center).Children(func() {
									icons.RenderAgent(c, row.Automation.AgentID, 14, p.TextSecondary)
									ui.Text(c, row.Automation.Name).FontSize(theme.FontBase).TextColor(p.TextPrimary).
										SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
								})

								// Result
								ui.Row(c).Width(132).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
									word, dotCol, textCol := runOutcomeVisual(run.Status, run.ErrorCode, p)
									if IsActiveRunStatus(run.Status) {
										uikit.Spinner(c, 11, dotCol)
									} else {
										ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Background(dotCol).Shrink(0)
									}
									ui.Text(c, word).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightMedium).TextColor(textCol).SingleLine()
								})

								// Workspace
								if showWSCol {
									projName, wsName := ResolveRowProjectAndWorkspace(row, cb.Machines)
									wsLbl := wsName
									if run.WorkspaceDisplayName != nil && *run.WorkspaceDisplayName != "" {
										wsLbl = *run.WorkspaceDisplayName
									}
									if wsLbl == "" {
										wsLbl = projName
									}
									ui.Box(c).Width(156).Shrink(0).MinWidth(0).Children(func() {
										ui.Text(c, wsLbl).FontSize(theme.FontSM + 0.5).TextColor(p.TextSecondary).
											SingleLine().Ellipsis("…")
									})
								}

								// Host
								if showHostCol {
									ui.Box(c).Width(128).Shrink(0).MinWidth(0).Children(func() {
										ui.Text(c, row.MachineName).FontSize(theme.FontSM + 0.5).TextColor(p.TextSecondary).
											SingleLine().Ellipsis("…")
									})
								}

								// Est. spend (right-aligned tabular-nums)
								if showSpendCol {
									spendLbl := "—"
									if run.Usage != nil && run.Usage.EstimatedCostUSD != nil {
										spendLbl = FormatUSD(*run.Usage.EstimatedCostUSD)
									}
									ui.Row(c).Width(96).Shrink(0).Justify(ui.End).Children(func() {
										ui.Text(c, spendLbl).FontSize(theme.FontSM + 0.5).FontFeatures("tnum").
											TextColor(p.TextSecondary).SingleLine()
									})
								}
							})
						})
						if btn.Clicked() {
							s.OpenRun(row.Key(), run.ID)
						}

						ui.Row(c).Width(88).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Children(func() {
							if canOpen {
								lbl := RunSessionActionLabel(run, true)
								if uikit.Button(c.Key("runs-resume-"+row.Key()+"-"+run.ID), lbl, p, uikit.ButtonProps{
									Variant:      uikit.BtnDefault,
									Size:         theme.SizeSM,
									TrailingIcon: icons.ExternalLink,
								}).Clicked() && cb.OnOpenSession != nil {
									cb.OnOpenSession(row.MachineID, row.Automation, run)
								}
							}
						})
					})
					theme.HDivider(c, p.Split)
				}
			})
		})
	})
}

func renderEmptyState(c *ui.Context, s *State, winW float32, p theme.Palette, cb Callbacks) {
	templates := StarterTemplates()
	twoCols := winW >= 680

	ui.Scroll(c).Fill().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().MinHeight(520).AlignItems(ui.Center).Justify(ui.Center).Padding(32, 24).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(720).Gap(28).AlignItems(ui.Center).Children(func() {
				// Hero lead
				ui.Column(c).MaxWidth(480).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Size(40, 40).Radius(theme.RadiusLG).
						Background(p.FillTertiary).Border(1, p.BorderSubtle).
						AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Icon(c, icons.CalendarClock).Size(19, 19).TextColor(p.TextSecondary)
					})
					ui.Text(c, "Automate recurring repo work").FontSize(theme.FontXL).FontWeight(theme.WeightSemibold).
						TextColor(p.TextPrimary).TextAlign(ui.Center).Wrap().Balance()
					ui.Text(c, "Schedule coding agents to audit dependencies, review landed commits, or triage CI on a 24/7 daemon schedule.").
						FontSize(theme.FontBase).TextColor(p.TextMuted).TextAlign(ui.Center).Wrap().Pretty()
					ui.Box(c).Height(2)
					ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						if uikit.Button(c.Key("empty-new-auto"), "Create First Automation", p, uikit.ButtonProps{
							Variant: uikit.BtnPrimary,
							Icon:    icons.Plus,
						}).Clicked() {
							openCreateForCurrentScope(s, cb)
						}
						if cb.OnImportFromOrca != nil {
							if uikit.Button(c.Key("empty-import-orca"), "Import from Orca", p, uikit.ButtonProps{
								Variant: uikit.BtnDefault,
								Icon:    icons.Download,
								Loading: s.ImportingFromOrca,
							}).Clicked() && !s.ImportingFromOrca {
								cb.OnImportFromOrca()
							}
						}
					})
				})

				// Starter templates 2×2 grid (left-aligned editorial cards)
				ui.Column(c).FillWidth().Gap(10).Children(func() {
					ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Grow(1).Height(1).Background(p.Split)
						ui.Text(c, "START FROM A TEMPLATE").FontSize(theme.FontXS - 0.5).FontWeight(theme.WeightSemibold).
							TextColor(p.TextMuted).SingleLine()
						ui.Box(c).Grow(1).Height(1).Background(p.Split)
					})

					renderCard := func(tpl AutomationTemplate) {
						card := ui.ButtonBase(c.Key("tpl-empty-"+tpl.ID)).
							FillWidth().Grow(1).Padding(14, 16).Radius(theme.RadiusLG).
							AlignItems(ui.Start).Label(tpl.Name).Cursor(ui.CursorPointer).
							Transition(theme.ButtonTransition)
						bg := p.BgSurface
						bdr := p.BorderSubtle
						if card.Pressed() {
							bg = theme.LayerAlpha(p.BgSurface, p.FillSecondary)
							bdr = p.BorderStrong
						} else if card.Hovered() || card.Focused() {
							bg = theme.LayerAlpha(p.BgSurface, p.FillTertiary)
							bdr = p.Border
						}
						card.Background(bg).Border(1, bdr)
						card.Children(func() {
							ui.Column(c).FillWidth().Gap(5).AlignItems(ui.Start).Children(func() {
								ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(8).Children(func() {
									ui.Text(c, tpl.Category).FontSize(theme.FontXS - 0.5).FontWeight(theme.WeightSemibold).
										TextColor(p.TextMuted).SingleLine()
									ui.Text(c, tpl.ScheduleBadge).FontSize(theme.FontXS).FontFeatures("tnum").
										TextColor(p.TextSecondary).SingleLine()
								})
								ui.Text(c, tpl.Name).FontSize(theme.FontBase + 0.5).FontWeight(theme.WeightSemibold).
									TextColor(p.TextPrimary).SingleLine()
								ui.Text(c, tpl.Description).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap().Pretty()
							})
						})
						if card.Clicked() {
							defaultMachine := ""
							if s.FilterMachine != "" && s.FilterMachine != "__all__" && s.FilterMachine != "__local__" {
								defaultMachine = s.FilterMachine
							}
							s.OpenCreateModalFromTemplate(defaultMachine, cb.Machines, tpl)
							if cb.OnOpenCreate != nil {
								cb.OnOpenCreate(defaultMachine)
							}
						}
					}

					if twoCols {
						for rIdx := 0; rIdx < len(templates); rIdx += 2 {
							idx := rIdx
							ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Stretch).Children(func() {
								ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
									renderCard(templates[idx])
								})
								if idx+1 < len(templates) {
									ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
										renderCard(templates[idx+1])
									})
								}
							})
						}
					} else {
						for _, tpl := range templates {
							renderCard(tpl)
						}
					}
				})
			})
		})
	})
}

func renderDeleteConfirmModal(c *ui.Context, s *State, cb Callbacks) {
	if !s.ConfirmDeleteOpen || s.ConfirmDeleteTarget == nil {
		return
	}
	target := *s.ConfirmDeleteTarget
	if uikit.Modal(c, &s.ConfirmDeleteOpen, cb.Palette, uikit.ModalProps{
		Title:      "Delete automation?",
		Subtitle:   fmt.Sprintf("Permanently remove %q from %s. Existing git worktrees on disk are preserved.", target.Automation.Name, target.MachineName),
		Width:      420,
		OkText:     "Delete",
		DangerOk:   true,
		CancelText: "Cancel",
	}, func() {}) {
		s.ConfirmDeleteOpen = false
		s.ConfirmDeleteTarget = nil
		if s.SelectedRowKey == target.Key() {
			s.ShowAutomationsList()
		}
		if cb.OnDelete != nil {
			cb.OnDelete(target)
		}
	}
}

func CanOpenRunSession(run orcarpc.AutomationRunItem) bool {
	if run.WorkspaceID == nil || strings.TrimSpace(*run.WorkspaceID) == "" {
		return false
	}
	if run.ChatSessionID != nil && strings.TrimSpace(*run.ChatSessionID) != "" {
		return true
	}
	if run.TerminalPtyID != nil && strings.TrimSpace(*run.TerminalPtyID) != "" {
		return true
	}
	if run.TerminalPaneKey != nil && strings.TrimSpace(*run.TerminalPaneKey) != "" {
		return true
	}
	if run.DispatchedAt != nil && *run.DispatchedAt > 0 {
		return true
	}
	if run.LaunchedAt != nil && *run.LaunchedAt > 0 {
		return true
	}
	return run.Status == "completed" || run.Status == "dispatched"
}

func RunSessionActionLabel(run orcarpc.AutomationRunItem, compact bool) string {
	if IsActiveRunStatus(run.Status) {
		if compact {
			return "Open"
		}
		return "Open Session"
	}
	if compact {
		return "Resume"
	}
	return "Resume Run"
}

func populateRunRowActionMenu(m *ui.Menu, s *State, row HostAutomationRow, run orcarpc.AutomationRunItem, cb Callbacks) {
	if CanOpenRunSession(run) {
		if m.Item(RunSessionActionLabel(run, false)).Chosen() && cb.OnOpenSession != nil {
			cb.OnOpenSession(row.MachineID, row.Automation, run)
		}
	}
	if m.Item("Inspect run details").Chosen() {
		s.OpenRun(row.Key(), run.ID)
	}
	if !IsActiveRunStatus(run.Status) {
		if m.Item("Run automation now").Disabled(s.BusyByKey[row.Key()]).Chosen() && cb.OnRunNow != nil {
			cb.OnRunNow(row)
		}
	}
}

func RunStatusBadge(status, errorCode string) (string, uikit.Tone) {
	switch status {
	case "completed":
		return "Succeeded", uikit.ToneSuccess
	case "pending":
		return "Queued", uikit.ToneInfo
	case "dispatching":
		return "Starting", uikit.ToneInfo
	case "dispatched":
		return "Running", uikit.ToneAccent
	case "dispatch_failed":
		switch errorCode {
		case "runCancelled":
			return "Cancelled", uikit.ToneNeutral
		case "runTimedOut":
			return "Timed out", uikit.ToneDanger
		default:
			return "Failed", uikit.ToneDanger
		}
	case "skipped_precheck":
		return "Skipped (Precheck)", uikit.ToneNeutral
	case "skipped_busy":
		return "Skipped (Busy)", uikit.ToneWarning
	case "skipped_offline":
		return "Skipped (Offline)", uikit.ToneWarning
	case "skipped_unavailable":
		return "Skipped", uikit.ToneWarning
	default:
		if status == "" {
			return "Unknown", uikit.ToneNeutral
		}
		return status, uikit.ToneNeutral
	}
}

func FormatScheduleShort(rrule string) string {
	raw := strings.TrimSpace(rrule)
	if raw == "" {
		return "Unscheduled"
	}
	if len(raw) >= 5 && strings.EqualFold(raw[:5], "CRON:") {
		return "Cron " + strings.TrimSpace(raw[5:])
	}
	preset, hhmm, interval, weekday, custom := inferDraftScheduleFromRRule(raw)
	switch preset {
	case "daily":
		return "Daily at " + hhmm
	case "weekdays":
		return "Weekdays at " + hhmm
	case "hourly":
		if interval == "1" {
			return "Every hour"
		}
		return "Every " + interval + "h"
	case "weekly":
		return "Weekly · " + WeekdayShortLabel(weekday) + " " + hhmm
	default:
		if custom != "" && !strings.Contains(custom, "=") {
			return "Cron " + custom
		}
		return raw
	}
}

func FormatScheduleHuman(rrule, tz string) string {
	base := FormatScheduleShort(rrule)
	if base == "Unscheduled" || strings.TrimSpace(tz) == "" {
		return base
	}
	return base + " (" + tz + ")"
}

func FormatTimestampCompact(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	t := time.UnixMilli(ms).Local()
	now := time.Now()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return "Today " + t.Format("15:04")
	}
	return t.Format("Jan 02 15:04")
}

func FormatTimestampFull(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return time.UnixMilli(ms).Local().Format("2006-01-02 15:04:05")
}

func lookupMachineName(machines []MachineInfo, id string) string {
	if id == "" {
		return "This computer"
	}
	for _, m := range machines {
		if m.ID == id && m.Name != "" {
			return m.Name
		}
	}
	return id
}
