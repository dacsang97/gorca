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
}

// Render builds GOrca's full-width native GPU Multi-Host Automations screen:
//   - Unified 46px window-drag header (`76px` macOS traffic-light clearance when no rail, `36px` when 40px rail is mounted)
//   - Search + Machine / Status / Outcome / Agent filter pills + Name/Last-run sort
//   - Resizable horizontal split: Multi-Host Automations list (left) & Run Inspector + Output Snapshot + Token Usage (right)
func Render(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	filtered := s.FilteredRows()

	ui.Column(c).Grow(1).FillHeight().MinWidth(0).Background(p.BgPanel).Children(func() {
		renderTopBar(c, s, len(filtered), len(s.Rows), p, cb)
		theme.HDivider(c, p.BorderSubtle)
		renderFilterBar(c, s, p, cb)
		theme.HDivider(c, p.BorderSubtle)

		if len(s.Rows) == 0 {
			renderEmptyState(c, s, p, cb)
		} else {
			c.Key("gorca-automations-split")
			p.PaneSplit(c, ui.Split, &s.SplitX,
				func() { renderAutomationsList(c, s, filtered, p, cb) },
				func() { renderRunInspector(c, s, filtered, p, cb) },
			).SplitLimits(ui.SplitLimits{FirstMin: 340, SecondMin: 360}).Fill().MinWidth(0).MinHeight(0)
		}
	})

	renderEditorModal(c, s, cb)
	renderDeleteConfirmModal(c, s, cb)
}

func renderTopBar(c *ui.Context, s *State, shownCount, totalCount int, p theme.Palette, cb Callbacks) {
	leftPad := float32(16)
	if runtime.GOOS == "darwin" {
		leftPad = 76
		if cb.RailVisible {
			leftPad = 36
		}
	}
	ui.Row(c).FillWidth().Height(theme.HeaderH).PaddingLeft(leftPad).PaddingRight(16).
		Gap(10).AlignItems(ui.Center).Shrink(0).DragWindow().Background(p.BgChrome).Children(func() {
		ui.Icon(c, icons.CalendarClock).Size(16, 16).TextColor(p.TextSecondary).Shrink(0)
		ui.Text(c, "Automations").FontSize(theme.FontMD).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()

		countLabel := strconv.Itoa(totalCount)
		if shownCount != totalCount {
			countLabel = fmt.Sprintf("%d / %d", shownCount, totalCount)
		}
		uikit.Tag(c, countLabel, p, uikit.TagProps{Tone: uikit.ToneNeutral, Tabular: true})

		ui.Box(c).Grow(1).MinWidth(0)

		if uikit.ActionIcon(c.Key("auto-refresh"), icons.Refresh, p, uikit.ActionIconProps{
			BoxSize:   theme.ControlMD,
			GlyphSize: 14,
			Title:     "Refresh automations",
			Tooltip:   "Refresh automations across machines",
		}).Clicked() && cb.OnRefresh != nil {
			cb.OnRefresh()
		}

		if uikit.Button(c.Key("auto-new-btn"), "New Automation", p, uikit.ButtonProps{
			Variant: uikit.BtnPrimary,
			Size:    theme.SizeSM,
			Icon:    icons.Plus,
		}).Clicked() {
			defaultMachine := ""
			if s.FilterMachine != "" && s.FilterMachine != "__all__" && s.FilterMachine != "__local__" {
				defaultMachine = s.FilterMachine
			}
			s.OpenCreateModal(defaultMachine, cb.Machines)
			if cb.OnOpenCreate != nil {
				cb.OnOpenCreate(defaultMachine)
			}
		}
	})
}

func renderFilterBar(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	ui.Row(c).FillWidth().Padding(8, 16).Gap(8).AlignItems(ui.Center).Shrink(0).Background(p.BgPanel).Children(func() {
		inp := uikit.Input(c.Key("auto-search"), &s.SearchQuery, p, uikit.InputProps{
			Variant:     uikit.FieldFilled,
			Size:        theme.SizeSM,
			Placeholder: "Filter automations by name, host, agent, or schedule…",
			Label:       "Filter automations",
			Prefix:      icons.Search,
			Clearable:   true,
			Width:       280,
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

		// Machine filter pill
		machineLabel := "Machine: All"
		if s.FilterMachine == "__local__" {
			machineLabel = "Machine: This computer"
		} else if s.FilterMachine != "" && s.FilterMachine != "__all__" {
			machineLabel = "Machine: " + lookupMachineName(cb.Machines, s.FilterMachine)
		}
		uikit.Button(c.Key("auto-filter-machine"), machineLabel, p, uikit.ButtonProps{
			Variant:      uikit.BtnDefault,
			Size:         theme.SizeSM,
			TrailingIcon: icons.ChevronDown,
		}).PopoverMenuButton(func(m *ui.Menu) {
			if m.Item("All machines").Checked(s.FilterMachine == "" || s.FilterMachine == "__all__").Chosen() {
				s.FilterMachine = ""
			}
			if m.Item("This computer").Checked(s.FilterMachine == "__local__").Chosen() {
				s.FilterMachine = "__local__"
			}
			for _, mach := range cb.Machines {
				if mach.ID == "" {
					continue
				}
				id := mach.ID
				if m.Item(mach.Name).Checked(s.FilterMachine == id).Chosen() {
					s.FilterMachine = id
				}
			}
		})

		// Enabled / Paused pill
		statusLabel := "State: All"
		switch s.FilterEnabled {
		case "enabled":
			statusLabel = "State: Enabled"
		case "paused":
			statusLabel = "State: Paused"
		}
		uikit.Button(c.Key("auto-filter-state"), statusLabel, p, uikit.ButtonProps{
			Variant:      uikit.BtnDefault,
			Size:         theme.SizeSM,
			TrailingIcon: icons.ChevronDown,
		}).PopoverMenuButton(func(m *ui.Menu) {
			for _, opt := range []struct{ val, lbl string }{
				{"", "All states"},
				{"enabled", "Enabled"},
				{"paused", "Paused"},
			} {
				v := opt.val
				if m.Item(opt.lbl).Checked(s.FilterEnabled == v).Chosen() {
					s.FilterEnabled = v
				}
			}
		})

		// Outcome filter pill
		outcomeLabel := "Outcome: All"
		switch s.FilterOutcome {
		case "completed":
			outcomeLabel = "Outcome: Completed"
		case "failed":
			outcomeLabel = "Outcome: Failed"
		case "active":
			outcomeLabel = "Outcome: Running"
		case "skipped":
			outcomeLabel = "Outcome: Skipped"
		}
		uikit.Button(c.Key("auto-filter-outcome"), outcomeLabel, p, uikit.ButtonProps{
			Variant:      uikit.BtnDefault,
			Size:         theme.SizeSM,
			TrailingIcon: icons.ChevronDown,
		}).PopoverMenuButton(func(m *ui.Menu) {
			for _, opt := range []struct{ val, lbl string }{
				{"", "All outcomes"},
				{"active", "Running"},
				{"completed", "Completed"},
				{"failed", "Failed"},
				{"skipped", "Skipped"},
			} {
				v := opt.val
				if m.Item(opt.lbl).Checked(s.FilterOutcome == v).Chosen() {
					s.FilterOutcome = v
				}
			}
		})

		// Agent filter pill
		agentLabel := "Agent: All"
		if s.FilterAgent != "" {
			agentLabel = "Agent: " + s.FilterAgent
		}
		uikit.Button(c.Key("auto-filter-agent"), agentLabel, p, uikit.ButtonProps{
			Variant:      uikit.BtnDefault,
			Size:         theme.SizeSM,
			TrailingIcon: icons.ChevronDown,
		}).PopoverMenuButton(func(m *ui.Menu) {
			if m.Item("All agents").Checked(s.FilterAgent == "").Chosen() {
				s.FilterAgent = ""
			}
			for _, ag := range []string{"claude", "codex", "antigravity", "gemini", "opencode", "pi", "omp", "cursor"} {
				slug := ag
				if m.Item(slug).Checked(strings.EqualFold(s.FilterAgent, slug)).Chosen() {
					s.FilterAgent = slug
				}
			}
		})

		ui.Box(c).Grow(1).MinWidth(0)

		// Sort toggle button
		sortText := "Sort: Last run"
		if s.SortBy == "name" {
			sortText = "Sort: Name"
		}
		if uikit.Button(c.Key("auto-sort-btn"), sortText, p, uikit.ButtonProps{
			Variant: uikit.BtnGhost,
			Size:    theme.SizeSM,
		}).Clicked() {
			if s.SortBy == "lastRun" {
				s.SortBy = "name"
				s.SortAsc = true
			} else {
				s.SortBy = "lastRun"
				s.SortAsc = false
			}
		}
	})
}

func renderEmptyState(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Padding(32).Gap(12).Children(func() {
		ui.Icon(c, icons.CalendarClock).Size(32, 32).TextColor(p.TextMuted)
		ui.Text(c, "No scheduled automations yet").FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
		ui.Text(c, "Schedule recurring coding agents in existing workspaces or isolated git worktrees on this computer and paired 24/7 orcad hosts.").
			FontSize(theme.FontSM).TextColor(p.TextMuted).MaxWidth(440).Wrap().Balance()
		if uikit.Button(c.Key("empty-new-auto"), "Create First Automation", p, uikit.ButtonProps{
			Variant: uikit.BtnPrimary,
			Icon:    icons.Plus,
		}).Clicked() {
			s.OpenCreateModal("", cb.Machines)
			if cb.OnOpenCreate != nil {
				cb.OnOpenCreate("")
			}
		}
	})
}

func renderAutomationsList(c *ui.Context, s *State, rows []HostAutomationRow, p theme.Palette, cb Callbacks) {
	if len(rows) == 0 {
		ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Padding(24).Gap(8).Children(func() {
			ui.Text(c, "No automations match the active filters").FontSize(theme.FontBase).TextColor(p.TextSecondary)
			if uikit.Button(c.Key("clear-auto-filters"), "Clear filters", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
				s.SearchQuery = ""
				s.FilterMachine = ""
				s.FilterEnabled = ""
				s.FilterOutcome = ""
				s.FilterAgent = ""
			}
		})
		return
	}

	ui.Scroll(c).Fill().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(8).Gap(4).Children(func() {
			for i := range rows {
				row := rows[i]
				key := row.Key()
				selected := key == s.SelectedRowKey
				renderAutomationRowCard(c, s, row, selected, p, cb)
			}
		})
	})
}

func renderAutomationRowCard(c *ui.Context, s *State, row HostAutomationRow, selected bool, p theme.Palette, cb Callbacks) {
	a := row.Automation
	key := row.Key()

	card := ui.Row(c.Key("auto-row-" + key)).FillWidth().Padding(10, 12).Gap(10).Radius(theme.RadiusMD).
		AlignItems(ui.Center).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
	if selected {
		card.Background(p.BgActive).Border(1, p.BorderFocus)
	} else if card.Hovered() {
		card.Background(p.BgHover).Border(1, p.BorderSubtle)
	} else {
		card.Background(p.BgSurface).Border(1, p.BorderSubtle)
	}

	// Keyboard Up/Down navigation directly on focused row
	card.OnShortcut(0, ui.KeyDown, func() {
		if next := s.MoveSelection(1); next != nil && cb.OnSelectAutomation != nil {
			cb.OnSelectAutomation(*next)
		}
	})
	card.OnShortcut(0, ui.KeyUp, func() {
		if prev := s.MoveSelection(-1); prev != nil && cb.OnSelectAutomation != nil {
			cb.OnSelectAutomation(*prev)
		}
	})

	var toggledSwitch bool
	var runNowClicked bool

	card.Children(func() {
		enabled := a.Enabled
		if uikit.Switch(c.Key("sw-"+key), &enabled, p, uikit.SwitchProps{
			Size:  theme.SizeSM,
			Label: "Enable " + a.Name,
		}) {
			toggledSwitch = true
			if cb.OnToggleEnabled != nil {
				cb.OnToggleEnabled(row, enabled)
			}
		}

		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, a.Name).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).
					TextColor(p.TextPrimary).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
				hostTone := uikit.ToneNeutral
				if row.MachineID != "" {
					hostTone = uikit.ToneInfo
				}
				uikit.Tag(c, row.MachineName, p, uikit.TagProps{Tone: hostTone})
				surfLbl := strings.ToUpper(firstNonEmptyStr(a.AgentID, "claude"))
				if strings.EqualFold(a.Surface, "chat") {
					surfLbl += " · CHAT"
				}
				uikit.Tag(c, surfLbl, p, uikit.TagProps{Tone: uikit.ToneNeutral})
			})

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				schedSummary := FormatScheduleHuman(a.RRule, a.Timezone)
				ui.Text(c, schedSummary).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
				if a.Enabled && a.NextRunAt > 0 {
					ui.Text(c, "Next "+FormatTimestampCompact(a.NextRunAt)).FontSize(theme.FontXS).
						FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine().Shrink(0)
				} else if !a.Enabled {
					ui.Text(c, "Paused").FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Shrink(0)
				}
			})
		})

		if row.LatestRun != nil {
			lbl, tone := RunStatusBadge(row.LatestRun.Status, row.LatestRun.ErrorCode)
			uikit.Tag(c, lbl, p, uikit.TagProps{Tone: tone, Tabular: true})
		}

		if uikit.ActionIcon(c.Key("play-"+key), icons.Play, p, uikit.ActionIconProps{
			BoxSize:   26,
			GlyphSize: 12,
			Title:     "Run now: " + a.Name,
			Tooltip:   "Run now",
			Disabled:  s.BusyByKey[key],
		}).Clicked() {
			runNowClicked = true
			if cb.OnRunNow != nil {
				cb.OnRunNow(row)
			}
		}
	})

	if card.Clicked() && !toggledSwitch && !runNowClicked {
		s.SelectedRowKey = key
		s.SelectedRunID = ""
		s.ensureValidRunSelection(row)
		if cb.OnSelectAutomation != nil {
			cb.OnSelectAutomation(row)
		}
	}
}

func renderRunInspector(c *ui.Context, s *State, rows []HostAutomationRow, p theme.Palette, cb Callbacks) {
	var selectedRow *HostAutomationRow
	for i := range s.Rows {
		if s.Rows[i].Key() == s.SelectedRowKey {
			selectedRow = &s.Rows[i]
			break
		}
	}
	if selectedRow == nil && len(rows) > 0 {
		selectedRow = &rows[0]
		s.SelectedRowKey = selectedRow.Key()
		s.ensureValidRunSelection(*selectedRow)
	}
	if selectedRow == nil {
		ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Padding(24).Children(func() {
			ui.Text(c, "Select an automation to inspect its runs").FontSize(theme.FontSM).TextColor(p.TextMuted)
		})
		return
	}

	row := *selectedRow
	a := row.Automation
	key := row.Key()
	runs := s.RunsByRowKey[key]
	if len(runs) == 0 && row.LatestRun != nil {
		runs = []orcarpc.AutomationRunItem{*row.LatestRun}
	}

	var activeRun *orcarpc.AutomationRunItem
	for i := range runs {
		if runs[i].ID == s.SelectedRunID {
			activeRun = &runs[i]
			break
		}
	}
	if activeRun == nil && len(runs) > 0 {
		activeRun = &runs[0]
		s.SelectedRunID = activeRun.ID
	}

	// Auto-fetch full untruncated `runId` once when `outputSnapshot.truncated == true`!
	if activeRun != nil && activeRun.OutputSnapshot != nil && activeRun.OutputSnapshot.Truncated && !s.FullRunFetched[activeRun.ID] {
		if s.FullRunFetched == nil {
			s.FullRunFetched = make(map[string]bool)
		}
		s.FullRunFetched[activeRun.ID] = true
		if cb.OnFetchFullRun != nil {
			cb.OnFetchFullRun(row.MachineID, a.ID, activeRun.ID)
		}
	}

	ui.Column(c).Fill().MinWidth(0).MinHeight(0).Background(p.BgPanel).Children(func() {
		// Inspector Header
		ui.Row(c).FillWidth().Padding(12, 16).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, a.Name).FontSize(theme.FontLG - 1).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
				modeDesc := "Existing workspace"
				if a.WorkspaceMode == "new_per_run" {
					modeDesc = "New worktree per run"
				}
				surfDesc := "Terminal (PTY + Hooks)"
				if strings.EqualFold(a.Surface, "chat") {
					surfDesc = "Chat (Zero-PTY Relay)"
				}
				ui.Text(c, fmt.Sprintf("%s · %s · %s", row.MachineName, modeDesc, surfDesc)).
					FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			})

			if uikit.Button(c.Key("insp-run-now"), "Run Now", p, uikit.ButtonProps{
				Variant:  uikit.BtnPrimary,
				Size:     theme.SizeSM,
				Icon:     icons.Play,
				Disabled: s.BusyByKey[key],
			}).Clicked() && cb.OnRunNow != nil {
				cb.OnRunNow(row)
			}
			if uikit.Button(c.Key("insp-edit"), "Edit", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault,
				Size:    theme.SizeSM,
				Icon:    icons.Rename,
			}).Clicked() {
				s.OpenEditModal(row)
				if cb.OnOpenEdit != nil {
					cb.OnOpenEdit(row)
				}
			}
			if uikit.ActionIcon(c.Key("insp-del"), icons.Trash, p, uikit.ActionIconProps{
				BoxSize:   theme.ControlXS,
				GlyphSize: 13,
				Title:     "Delete automation",
				Danger:    true,
			}).Clicked() {
				cp := row
				s.ConfirmDeleteTarget = &cp
				s.ConfirmDeleteOpen = true
			}
		})
		theme.HDivider(c, p.BorderSubtle)

		if len(runs) == 0 {
			ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Padding(24).Gap(6).Children(func() {
				ui.Text(c, "No runs recorded yet").FontSize(theme.FontBase).TextColor(p.TextSecondary)
				ui.Text(c, "Click Run Now to test this automation immediately or wait for its next scheduled tick.").
					FontSize(theme.FontXS).TextColor(p.TextMuted)
			})
			return
		}

		// Horizontal Run Selector Pills
		ui.Row(c).FillWidth().Padding(8, 16).Gap(6).AlignItems(ui.Center).Shrink(0).Wrap().Children(func() {
			limit := min(8, len(runs))
			for i := 0; i < limit; i++ {
				r := runs[i]
				isSel := activeRun != nil && r.ID == activeRun.ID
				pillLbl := FormatTimestampCompact(r.CreatedAt)
				if r.RunNumber > 0 {
					pillLbl = fmt.Sprintf("#%d · %s", r.RunNumber, pillLbl)
				}
				if r.OccurrenceCount > 1 {
					pillLbl += fmt.Sprintf(" (+%d)", r.OccurrenceCount-1)
				}
				variant := uikit.BtnGhost
				if isSel {
					variant = uikit.BtnDefault
				}
				if uikit.Button(c.Key("run-pill-"+r.ID), pillLbl, p, uikit.ButtonProps{
					Variant: variant,
					Size:    theme.SizeSM,
					Active:  isSel,
					Tabular: true,
				}).Clicked() {
					s.SelectedRunID = r.ID
				}
			}
		})
		theme.HDivider(c, p.BorderSubtle)

		if activeRun != nil {
			renderRunDetailBody(c, row, *activeRun, p, cb)
		}
	})
}

func renderRunDetailBody(c *ui.Context, row HostAutomationRow, run orcarpc.AutomationRunItem, p theme.Palette, cb Callbacks) {
	ui.Scroll(c).Fill().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(14, 16).Gap(12).Children(func() {
			// Run Status + Session Handoff Row
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				lbl, tone := RunStatusBadge(run.Status, run.ErrorCode)
				uikit.Tag(c, lbl, p, uikit.TagProps{Tone: tone, Tabular: true})

				trigLbl := "Scheduled"
				if run.Trigger == "manual" {
					trigLbl = "Manual"
				}
				uikit.Tag(c, trigLbl, p, uikit.TagProps{Tone: uikit.ToneNeutral})

				if run.OccurrenceCount > 1 {
					uikit.Tag(c, fmt.Sprintf("%d consecutive skips", run.OccurrenceCount), p, uikit.TagProps{
						Tone:    uikit.ToneWarning,
						Tabular: true,
					})
				}

				ui.Text(c, FormatTimestampFull(run.CreatedAt)).FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextMuted)
				ui.Box(c).Grow(1)

				if IsActiveRunStatus(run.Status) {
					if uikit.Button(c.Key("cancel-run-"+run.ID), "Cancel Run", p, uikit.ButtonProps{
						Variant: uikit.BtnDanger,
						Size:    theme.SizeSM,
						Icon:    icons.StopSquare,
					}).Clicked() && cb.OnCancelRun != nil {
						cb.OnCancelRun(row, run)
					}
				}

				if CanOpenRunSession(run) {
					if uikit.Button(c.Key("open-sess-"+run.ID), "Open Session", p, uikit.ButtonProps{
						Variant:      uikit.BtnDefault,
						Size:         theme.SizeSM,
						TrailingIcon: icons.ExternalLink,
					}).Clicked() && cb.OnOpenSession != nil {
						cb.OnOpenSession(row.MachineID, row.Automation, run)
					}
				}
			})

			if run.WorkspaceDisplayName != nil && *run.WorkspaceDisplayName != "" {
				ui.Text(c, "Workspace: "+*run.WorkspaceDisplayName).FontSize(theme.FontXS).TextColor(p.TextSecondary)
			}

			if run.Error != nil && strings.TrimSpace(*run.Error) != "" {
				ui.Column(c).FillWidth().Padding(10, 12).Radius(theme.RadiusMD).
					Background(p.DangerSoft).Border(1, p.DangerBorder).Gap(4).Children(func() {
					ui.Text(c, "Run Error").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.Danger)
					ui.Text(c, *run.Error).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
				})
			}

			if run.SetupSkippedReason != "" {
				ui.Column(c).FillWidth().Padding(8, 12).Radius(theme.RadiusMD).
					Background(p.FillTertiary).Border(1, p.BorderSubtle).Children(func() {
					ui.Text(c, "Setup script skipped ("+run.SetupSkippedReason+")").FontSize(theme.FontXS).TextColor(p.TextMuted)
				})
			}

			if run.PrecheckResult != nil {
				pc := run.PrecheckResult
				ui.Column(c).FillWidth().Padding(10, 12).Radius(theme.RadiusMD).
					Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(6).Children(func() {
					codeStr := "exit ?"
					if pc.TimedOut {
						codeStr = "timed out"
					} else if pc.ExitCode != nil {
						codeStr = fmt.Sprintf("exit %d", *pc.ExitCode)
					}
					ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "Precheck Result").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
						ui.Text(c, fmt.Sprintf("%s · %d ms", codeStr, pc.DurationMS)).FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextMuted)
					})
					if tail := pc.CombinedOutputTail(); tail != "" {
						ui.Text(c, tail).FontSize(theme.FontXS).TextColor(p.TextPrimary).Wrap()
					}
				})
			}

			if run.Usage != nil && run.Usage.Status == "known" {
				u := run.Usage
				ui.Row(c).FillWidth().Padding(8, 12).Radius(theme.RadiusMD).
					Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(14).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, "Token Usage").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
					if u.InputTokens != nil {
						ui.Text(c, fmt.Sprintf("In: %d", *u.InputTokens)).FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextPrimary)
					}
					if u.OutputTokens != nil {
						ui.Text(c, fmt.Sprintf("Out: %d", *u.OutputTokens)).FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextPrimary)
					}
					if u.CacheReadTokens != nil && *u.CacheReadTokens > 0 {
						ui.Text(c, fmt.Sprintf("Cache: %d", *u.CacheReadTokens)).FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextMuted)
					}
					if u.EstimatedCostUSD != nil {
						ui.Text(c, fmt.Sprintf("$%.4f", *u.EstimatedCostUSD)).FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextSecondary)
					}
				})
			}

			// Output Snapshot Card
			ui.Column(c).FillWidth().Padding(10, 12).Radius(theme.RadiusMD).
				Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(6).Children(func() {
				ui.Text(c, "Output Snapshot").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
				if run.OutputSnapshot != nil && strings.TrimSpace(run.OutputSnapshot.Content) != "" {
					ui.Text(c, run.OutputSnapshot.Content).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
				} else if IsActiveRunStatus(run.Status) {
					ui.Text(c, "Run is currently executing. Click Open Session to watch live output.").
						FontSize(theme.FontXS).TextColor(p.TextMuted)
				} else {
					ui.Text(c, "No output snapshot captured for this run.").FontSize(theme.FontXS).TextColor(p.TextMuted)
				}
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
		if cb.OnDelete != nil {
			cb.OnDelete(target)
		}
	}
}

func CanOpenRunSession(run orcarpc.AutomationRunItem) bool {
	if run.WorkspaceID == nil || strings.TrimSpace(*run.WorkspaceID) == "" {
		return false
	}
	if run.ChatSessionID != nil && *run.ChatSessionID != "" {
		return true
	}
	if run.TerminalPtyID != nil && *run.TerminalPtyID != "" {
		return true
	}
	if run.TerminalPaneKey != nil && *run.TerminalPaneKey != "" {
		return true
	}
	return false
}

func RunStatusBadge(status, errorCode string) (string, uikit.Tone) {
	switch status {
	case "completed":
		return "Completed", uikit.ToneSuccess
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

func FormatScheduleHuman(rrule, tz string) string {
	raw := strings.TrimSpace(rrule)
	if raw == "" {
		return "Unscheduled"
	}
	tzSuffix := ""
	if tz != "" {
		tzSuffix = " (" + tz + ")"
	}
	if len(raw) >= 5 && strings.EqualFold(raw[:5], "CRON:") {
		return "Cron " + strings.TrimSpace(raw[5:]) + tzSuffix
	}
	preset, hhmm, interval, weekday, custom := inferDraftScheduleFromRRule(raw)
	switch preset {
	case "daily":
		return "Daily at " + hhmm + tzSuffix
	case "weekdays":
		return "Weekdays at " + hhmm + tzSuffix
	case "hourly":
		if interval == "1" {
			return "Every hour" + tzSuffix
		}
		return "Every " + interval + "h" + tzSuffix
	case "weekly":
		return "Weekly " + weekday + " at " + hhmm + tzSuffix
	default:
		if custom != "" && !strings.Contains(custom, "=") {
			return "Cron " + custom + tzSuffix
		}
		return raw + tzSuffix
	}
}

func FormatTimestampCompact(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	t := time.UnixMilli(ms).Local()
	now := time.Now()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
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
