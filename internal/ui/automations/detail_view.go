package automations

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func renderDetailHeaderActions(c *ui.Context, s *State, row HostAutomationRow, p theme.Palette, cb Callbacks) {
	a := row.Automation
	key := row.Key()
	busy := s.BusyByKey[key]

	pauseLbl := "Pause"
	pauseIcon := icons.Pause
	if !a.Enabled {
		pauseLbl = "Resume"
		pauseIcon = icons.Play
	}
	if uikit.Button(c.Key("det-toggle-"+key), pauseLbl, p, uikit.ButtonProps{
		Variant: uikit.BtnDefault,
		Size:    theme.SizeSM,
		Icon:    pauseIcon,
	}).Clicked() && cb.OnToggleEnabled != nil {
		cb.OnToggleEnabled(row, !a.Enabled)
	}

	if uikit.Button(c.Key("det-edit-"+key), "Edit", p, uikit.ButtonProps{
		Variant: uikit.BtnDefault,
		Size:    theme.SizeSM,
		Icon:    icons.Rename,
	}).Clicked() {
		s.OpenEditModal(row)
		if cb.OnOpenEdit != nil {
			cb.OnOpenEdit(row)
		}
	}

	if uikit.Button(c.Key("det-runnow-"+key), "Run Now", p, uikit.ButtonProps{
		Variant:  uikit.BtnPrimary,
		Size:     theme.SizeSM,
		Icon:     icons.Play,
		Loading:  busy,
		Disabled: busy,
	}).Clicked() && cb.OnRunNow != nil {
		cb.OnRunNow(row)
	}

	uikit.ActionIcon(c.Key("det-more-"+key), icons.MoreHorizontal, p, uikit.ActionIconProps{
		BoxSize:   theme.ControlSM,
		GlyphSize: 14,
		Title:     "More actions",
		Tooltip:   "More actions",
	}).PopoverMenuButton(func(m *ui.Menu) {
		if row.LatestRun != nil && CanOpenRunSession(*row.LatestRun) {
			menuLbl := "Resume latest run"
			if IsActiveRunStatus(row.LatestRun.Status) {
				menuLbl = "Open live session"
			}
			if m.Item(menuLbl).Chosen() && cb.OnOpenSession != nil {
				cb.OnOpenSession(row.MachineID, row.Automation, *row.LatestRun)
			}
		}
		if m.Item("View all runs").Chosen() {
			s.ShowRunsList(key)
		}
		m.Separator()
		if m.Item("Delete automation…").Chosen() {
			cp := row
			s.ConfirmDeleteTarget = &cp
			s.ConfirmDeleteOpen = true
		}
	})
}

func renderAutomationDetailPage(c *ui.Context, s *State, row HostAutomationRow, showHost bool, winW float32, p theme.Palette, cb Callbacks) {
	a := row.Automation
	key := row.Key()
	runs := s.RowRuns(row)
	projName, wsName := ResolveRowProjectAndWorkspace(row, cb.Machines)
	wide := winW >= 860
	padX := float32(24)
	if winW < 760 {
		padX = 14
	}

	ui.Scroll(c).Fill().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(22, padX, 36, padX).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(1080).Gap(20).Children(func() {
				// 1. Identity block
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
						icons.RenderAgent(c, a.AgentID, 20, p.TextPrimary)
						ui.Text(c, a.Name).FontSize(theme.FontXL).FontWeight(theme.WeightSemibold).
							TextColor(p.TextPrimary).Wrap().Balance()
						if a.Enabled {
							uikit.Tag(c, "Active", p, uikit.TagProps{Tone: uikit.ToneSuccess, Round: true})
						} else {
							uikit.Tag(c, "Paused", p, uikit.TagProps{Tone: uikit.ToneNeutral, Round: true})
						}
					})
					metaParts := []string{FormatScheduleHuman(a.RRule, a.Timezone)}
					if projName != "" && projName != "—" {
						if wsName != "" && wsName != projName && a.WorkspaceMode != "new_per_run" {
							metaParts = append(metaParts, projName+" / "+wsName)
						} else {
							metaParts = append(metaParts, projName)
						}
					}
					if showHost {
						metaParts = append(metaParts, row.MachineName)
					}
					ui.Text(c, strings.Join(metaParts, "  ·  ")).FontSize(theme.FontSM + 0.5).TextColor(p.TextMuted).Wrap()
				})

				// 2. Contextual Alerts (Orphaned selector or Latest Run Failure)
				if row.Selector.Kind == "orphan" {
					uikit.Alert(c, "Orphaned SSH target", p, uikit.AlertProps{
						Tone:        uikit.ToneWarning,
						Description: "The paired SSH target behind this automation is no longer connected. Re-pair or edit target host settings.",
					})
				}
				if row.LatestRun != nil && row.LatestRun.Status == "dispatch_failed" && row.LatestRun.ErrorCode != "runCancelled" {
					latest := *row.LatestRun
					errDesc := "The most recent scheduled execution failed."
					if latest.Error != nil && strings.TrimSpace(*latest.Error) != "" {
						errDesc = strings.TrimSpace(*latest.Error)
					}
					uikit.Alert(c, "Latest run failed", p, uikit.AlertProps{
						Tone:        uikit.ToneDanger,
						Description: errDesc,
						Actions: func() {
							if uikit.Button(c.Key("det-inspect-err-"+latest.ID), "Inspect run", p, uikit.ButtonProps{
								Variant: uikit.BtnDefault,
								Size:    theme.SizeSM,
							}).Clicked() {
								s.OpenRun(key, latest.ID)
							}
						},
					})
				}

				// 3. Signature 3-Cell Run Health Strip (Last run | Next run | Est. spend)
				renderDetailHealthStrip(c, s, row, runs, winW, p, cb)

				// 4. Main Content Grid: Left (Prompt + Schedule & Execution cards) | Right (Recent runs rail)
				if wide {
					ui.Row(c).FillWidth().Gap(20).AlignItems(ui.Start).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(18).Children(func() {
							renderDetailPromptSection(c, s, a.Prompt, p)
							renderDetailConfigGrid(c, row, projName, wsName, showHost, true, p)
						})
						ui.Column(c).Width(296).Shrink(0).Children(func() {
							renderRecentRunsRail(c, s, row, runs, p, cb)
						})
					})
				} else {
					ui.Column(c).FillWidth().Gap(18).Children(func() {
						renderDetailPromptSection(c, s, a.Prompt, p)
						renderRecentRunsRail(c, s, row, runs, p, cb)
						renderDetailConfigGrid(c, row, projName, wsName, showHost, winW >= 620, p)
					})
				}
			})
		})
	})
}

func renderDetailHealthStrip(c *ui.Context, s *State, row HostAutomationRow, runs []orcarpc.AutomationRunItem, winW float32, p theme.Palette, cb Callbacks) {
	a := row.Automation
	spendVal, spendSub := summarizeAutomationSpend(row, runs)

	renderLastCell := func() {
		clickable := row.LatestRun != nil && row.LatestRun.ID != ""
		canResume := row.LatestRun != nil && CanOpenRunSession(*row.LatestRun)
		wrap := ui.Column(c.Key("health-last-wrap-"+row.Key())).FillWidth().Padding(12, 16, 14, 16).Gap(4).Transition(theme.ButtonTransition)
		if clickable {
			if wrap.Hovered() {
				wrap.Background(p.FillTertiary)
			}
			lr := *row.LatestRun
			wrap.PopoverMenu(func(m *ui.Menu) {
				populateRunRowActionMenu(m, s, row, lr, cb)
			})
		}
		wrap.Children(func() {
			ui.Row(c).FillWidth().MinHeight(22).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Last run").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
				if canResume {
					lr := *row.LatestRun
					tip := RunSessionActionLabel(lr, false)
					if uikit.ActionIcon(c.Key("health-last-resume-"+row.Key()), icons.ExternalLink, p, uikit.ActionIconProps{
						BoxSize:   22,
						GlyphSize: 12,
						Title:     tip,
						Tooltip:   tip,
					}).Clicked() && cb.OnOpenSession != nil {
						cb.OnOpenSession(row.MachineID, row.Automation, lr)
					}
				} else if clickable {
					ui.Icon(c, icons.ChevronRight).Size(12, 12).TextColor(p.TextMuted)
				}
			})

			var body ui.Element
			if clickable {
				body = ui.ButtonBase(c.Key("health-last-" + row.Key())).FillWidth().
					AlignItems(ui.Start).Label("Inspect last run").Cursor(ui.CursorPointer)
			} else {
				body = ui.Column(c).FillWidth()
			}
			body.Children(func() {
				ui.Column(c).FillWidth().Gap(5).AlignItems(ui.Start).Children(func() {
					if row.LatestRun == nil {
						ui.Text(c, "Never ran").FontSize(theme.FontLG - 1).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary).SingleLine()
						ui.Text(c, "Waiting for first tick").FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
					} else {
						lr := row.LatestRun
						word, dotCol, txtCol := runOutcomeVisual(lr.Status, lr.ErrorCode, p)
						ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
							if IsActiveRunStatus(lr.Status) {
								uikit.Spinner(c, 12, dotCol)
							} else {
								ui.Box(c).Size(7, 7).Radius(theme.RadiusPill).Background(dotCol).Shrink(0)
							}
							headline := word
							if lr.RunNumber > 0 {
								headline = fmt.Sprintf("%s · #%d", word, lr.RunNumber)
							}
							ui.Text(c, headline).FontSize(theme.FontLG - 1).FontWeight(theme.WeightSemibold).
								FontFeatures("tnum").TextColor(txtCol).SingleLine()
						})
						ui.Text(c, FormatRelativeTime(lr.CreatedAt)+" · "+FormatTimestampCompact(lr.CreatedAt)).
							FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
					}
				})
			})
			if clickable && body.Clicked() {
				s.OpenRun(row.Key(), row.LatestRun.ID)
			}
		})
	}

	renderNextCell := func() {
		ui.Column(c).FillWidth().Padding(14, 16).Gap(5).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "Next run").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
			if !a.Enabled {
				ui.Text(c, "Paused").FontSize(theme.FontLG - 1).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary).SingleLine()
				ui.Text(c, "Resume to re-arm schedule").FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
			} else if a.NextRunAt > 0 {
				ui.Text(c, FormatRelativeTime(a.NextRunAt)).FontSize(theme.FontLG - 1).FontWeight(theme.WeightSemibold).
					FontFeatures("tnum").TextColor(p.TextPrimary).SingleLine()
				ui.Text(c, FormatTimestampCompact(a.NextRunAt)+" ("+firstNonEmptyStr(a.Timezone, "UTC")+")").
					FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			} else {
				ui.Text(c, "Scheduled").FontSize(theme.FontLG - 1).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
				ui.Text(c, FormatScheduleShort(a.RRule)).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
			}
		})
	}

	renderSpendCell := func() {
		ui.Column(c).FillWidth().Padding(14, 16).Gap(5).AlignItems(ui.Start).Children(func() {
			ui.Text(c, "Est. spend").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
			ui.Text(c, spendVal).FontSize(theme.FontLG - 1).FontWeight(theme.WeightSemibold).
				FontFeatures("tnum").TextColor(p.TextPrimary).SingleLine()
			ui.Text(c, spendSub).FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine().Ellipsis("…")
		})
	}

	ui.Column(c).FillWidth().Radius(theme.RadiusLG).Background(p.BgSurface).Border(1, p.BorderSubtle).Clip().Children(func() {
		if winW >= 620 {
			ui.Row(c).FillWidth().AlignItems(ui.Stretch).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(renderLastCell)
				theme.VDivider(c, p.BorderSubtle)
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(renderNextCell)
				theme.VDivider(c, p.BorderSubtle)
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(renderSpendCell)
			})
		} else {
			renderLastCell()
			theme.HDivider(c, p.BorderSubtle)
			renderNextCell()
			theme.HDivider(c, p.BorderSubtle)
			renderSpendCell()
		}
	})
}

func summarizeAutomationSpend(row HostAutomationRow, runs []orcarpc.AutomationRunItem) (headline, subtitle string) {
	if row.UsageSummary != nil {
		us := row.UsageSummary
		totalRuns := us.KnownRuns + us.UnavailableRuns
		if totalRuns < len(runs) {
			totalRuns = len(runs)
		}
		if us.EstimatedCostUSD != nil && *us.EstimatedCostUSD > 0 {
			return FormatUSD(*us.EstimatedCostUSD), fmt.Sprintf("%s tokens · %d runs", FormatTokenCount(us.TotalTokens), max(1, totalRuns))
		}
		if us.TotalTokens > 0 {
			return FormatTokenCount(us.TotalTokens) + " tok", fmt.Sprintf("Across %d recorded runs", max(1, totalRuns))
		}
	}
	var cost float64
	var tokens int64
	known := 0
	for _, r := range runs {
		if r.Usage != nil && r.Usage.Status == "known" {
			known++
			if r.Usage.EstimatedCostUSD != nil {
				cost += *r.Usage.EstimatedCostUSD
			}
			if r.Usage.TotalTokens != nil {
				tokens += *r.Usage.TotalTokens
			} else {
				if r.Usage.InputTokens != nil {
					tokens += *r.Usage.InputTokens
				}
				if r.Usage.OutputTokens != nil {
					tokens += *r.Usage.OutputTokens
				}
			}
		}
	}
	if known > 0 {
		if cost > 0 {
			return FormatUSD(cost), fmt.Sprintf("%s tokens · %d runs", FormatTokenCount(tokens), len(runs))
		}
		return FormatTokenCount(tokens) + " tok", fmt.Sprintf("Across %d runs", len(runs))
	}
	if len(runs) == 0 {
		return "—", "No runs recorded yet"
	}
	return "—", fmt.Sprintf("%d run(s) · usage not reported", len(runs))
}

func renderDetailPromptSection(c *ui.Context, s *State, prompt string, p theme.Palette) {
	trimmed := strings.TrimSpace(prompt)
	lines := strings.Split(trimmed, "\n")
	longPrompt := len(lines) > 9 || len(trimmed) > 640
	displayPrompt := trimmed
	if longPrompt && !s.PromptExpanded {
		if len(lines) > 9 {
			displayPrompt = strings.Join(lines[:9], "\n") + "…"
		} else if len(displayPrompt) > 640 {
			displayPrompt = displayPrompt[:640] + "…"
		}
	}

	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Prompt").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
			if longPrompt {
				lbl := "Show full prompt"
				if s.PromptExpanded {
					lbl = "Show less"
				}
				if uikit.Button(c.Key("det-prompt-toggle"), lbl, p, uikit.ButtonProps{
					Variant: uikit.BtnGhost,
					Size:    theme.SizeSM,
				}).Clicked() {
					s.PromptExpanded = !s.PromptExpanded
				}
			}
		})
		ui.Column(c).FillWidth().Padding(14, 16).Radius(theme.RadiusLG).
			Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
			if displayPrompt == "" {
				ui.Text(c, "No prompt configured.").FontSize(theme.FontBase).TextColor(p.TextMuted)
			} else {
				ui.Text(c, displayPrompt).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap().Pretty()
			}
		})
	})
}

func renderDetailConfigGrid(c *ui.Context, row HostAutomationRow, projName, wsName string, showHost, twoCols bool, p theme.Palette) {
	a := row.Automation

	defRow := func(label, value string, leadingAgent string, mono bool) {
		ui.Row(c).FillWidth().MinHeight(36).Padding(8, 14).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(c, label).FontSize(theme.FontSM).TextColor(p.TextMuted).Shrink(0).SingleLine()
			ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Justify(ui.End).Children(func() {
				if leadingAgent != "" {
					icons.RenderAgent(c, leadingAgent, 14, p.TextSecondary)
				}
				txt := ui.Text(c, value).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightMedium).
					TextColor(p.TextPrimary).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
				if mono {
					txt.FontFeatures("tnum")
				}
			})
		})
	}

	renderScheduleCard := func() {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Text(c, "Schedule").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
			ui.Column(c).FillWidth().Radius(theme.RadiusLG).Background(p.BgSurface).Border(1, p.BorderSubtle).Clip().Children(func() {
				defRow("Repeats", FormatScheduleShort(a.RRule), "", true)
				theme.HDivider(c, p.Split)
				defRow("Timezone", firstNonEmptyStr(a.Timezone, "UTC"), "", false)
				theme.HDivider(c, p.Split)
				defRow("Missed-run grace", MissedRunGraceLabel(a.MissedRunGraceMinutes), "", true)
				theme.HDivider(c, p.Split)
				if a.Precheck != nil && strings.TrimSpace(a.Precheck.Command) != "" {
					toSec := a.Precheck.TimeoutSeconds
					if toSec <= 0 {
						toSec = 60
					}
					ui.Column(c).FillWidth().Padding(9, 14, 11, 14).Gap(6).Children(func() {
						ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "Precheck").FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine()
							ui.Text(c, fmt.Sprintf("%ds timeout", toSec)).FontSize(theme.FontXS).
								FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
						})
						ui.Column(c).FillWidth().Padding(6, 9).Radius(theme.RadiusXS+1).
							Background(p.FillTertiary).Border(1, p.BorderSubtle).Children(func() {
							ui.Text(c, strings.TrimSpace(a.Precheck.Command)).FontSize(theme.FontXS + 0.5).
								TextColor(p.TextSecondary).Wrap()
						})
					})
				} else {
					defRow("Precheck", "None", "", false)
				}
			})
		})
	}

	renderExecutionCard := func() {
		surfLbl := "Terminal (PTY)"
		if strings.EqualFold(a.Surface, "chat") {
			surfLbl = "Chat"
		}
		locLabel := "Workspace"
		locVal := firstNonEmptyStr(wsName, projName, "Existing workspace")
		sessLabel := "Session"
		sessVal := "Fresh each run"
		if a.ReuseSession {
			sessVal = "Reuse live session"
		}
		if a.WorkspaceMode == "new_per_run" {
			locLabel = "Worktree"
			base := "HEAD"
			if a.BaseBranch != nil && strings.TrimSpace(*a.BaseBranch) != "" {
				base = strings.TrimSpace(*a.BaseBranch)
			}
			locVal = fmt.Sprintf("New per run (from %s)", base)
			sessLabel = "Setup script"
			if a.SetupDecision == "run" {
				sessVal = "Run pinned orca.yaml"
			} else {
				sessVal = "Skip setup"
			}
		}

		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Text(c, "Execution").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
			ui.Column(c).FillWidth().Radius(theme.RadiusLG).Background(p.BgSurface).Border(1, p.BorderSubtle).Clip().Children(func() {
				defRow("Agent", AgentDisplayName(a.AgentID), a.AgentID, false)
				theme.HDivider(c, p.Split)
				defRow("Surface", surfLbl, "", false)
				if showHost {
					theme.HDivider(c, p.Split)
					defRow("Host", row.MachineName, "", false)
				}
				theme.HDivider(c, p.Split)
				defRow(locLabel, locVal, "", false)
				theme.HDivider(c, p.Split)
				defRow(sessLabel, sessVal, "", false)
				if a.LaunchPreferences != nil && strings.TrimSpace(a.LaunchPreferences.Model) != "" {
					theme.HDivider(c, p.Split)
					defRow("Model", strings.TrimSpace(a.LaunchPreferences.Model), "", false)
				}
				if strings.TrimSpace(a.ExtraAgentArgs) != "" {
					theme.HDivider(c, p.Split)
					defRow("Extra flags", strings.TrimSpace(a.ExtraAgentArgs), "", true)
				}
			})
		})
	}

	if twoCols {
		ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Start).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(renderScheduleCard)
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(renderExecutionCard)
		})
	} else {
		ui.Column(c).FillWidth().Gap(16).Children(func() {
			renderScheduleCard()
			renderExecutionCard()
		})
	}
}

func renderRecentRunsRail(c *ui.Context, s *State, row HostAutomationRow, runs []orcarpc.AutomationRunItem, p theme.Palette, cb Callbacks) {
	totalRuns := len(runs)
	if row.UsageSummary != nil {
		if sum := row.UsageSummary.KnownRuns + row.UsageSummary.UnavailableRuns; sum > totalRuns {
			totalRuns = sum
		}
	}

	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Recent runs").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
			if totalRuns > 0 {
				allLbl := fmt.Sprintf("All %d runs", totalRuns)
				if uikit.Button(c.Key("det-all-runs-"+row.Key()), allLbl, p, uikit.ButtonProps{
					Variant:      uikit.BtnGhost,
					Size:         theme.SizeSM,
					TrailingIcon: icons.ArrowRight,
					Tabular:      true,
				}).Clicked() {
					s.ShowRunsList(row.Key())
				}
			}
		})

		ui.Column(c).FillWidth().Radius(theme.RadiusLG).Background(p.BgSurface).Border(1, p.BorderSubtle).Clip().Children(func() {
			if len(runs) == 0 {
				ui.Column(c).FillWidth().Padding(20, 16).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "No runs yet").FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary)
					ui.Text(c, "Click Run Now to test this automation immediately.").
						FontSize(theme.FontXS).TextColor(p.TextMuted).TextAlign(ui.Center).Wrap()
				})
				return
			}
			limit := min(8, len(runs))
			for i := 0; i < limit; i++ {
				if i > 0 {
					theme.HDivider(c, p.Split)
				}
				r := runs[i]
				rID := r.ID
				canResume := CanOpenRunSession(r)
				rowWrap := ui.Row(c.Key("rail-wrap-"+rID)).FillWidth().MinHeight(42).Padding(6, 8, 6, 12).Gap(6).
					AlignItems(ui.Center).Transition(theme.ButtonTransition)
				if rowWrap.Hovered() {
					rowWrap.Background(p.FillTertiary)
				}
				rowWrap.PopoverMenu(func(m *ui.Menu) {
					populateRunRowActionMenu(m, s, row, r, cb)
				})
				rowWrap.Children(func() {
					btn := ui.ButtonBase(c.Key("rail-run-" + rID)).Grow(1).MinWidth(0).
						AlignItems(ui.Center).Label(fmt.Sprintf("Inspect Run %d", r.RunNumber)).
						Cursor(ui.CursorPointer)
					btn.Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							word, dotCol, txtCol := runOutcomeVisual(r.Status, r.ErrorCode, p)
							if IsActiveRunStatus(r.Status) {
								uikit.Spinner(c, 11, dotCol)
							} else {
								ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Background(dotCol).Shrink(0)
							}
							runNum := "Run"
							if r.RunNumber > 0 {
								runNum = fmt.Sprintf("#%d", r.RunNumber)
							}
							ui.Text(c, runNum).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).
								FontFeatures("tnum").TextColor(p.TextPrimary).SingleLine()
							ui.Text(c, word).FontSize(theme.FontSM).TextColor(txtCol).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
							ui.Text(c, FormatRelativeTime(r.CreatedAt)).FontSize(theme.FontXS).
								FontFeatures("tnum").TextColor(p.TextMuted).SingleLine().Shrink(0)
						})
					})
					if btn.Clicked() {
						s.OpenRun(row.Key(), rID)
					}

					if canResume {
						tip := RunSessionActionLabel(r, false)
						if r.RunNumber > 0 {
							tip = fmt.Sprintf("%s #%d", tip, r.RunNumber)
						}
						if uikit.ActionIcon(c.Key("rail-resume-"+rID), icons.ExternalLink, p, uikit.ActionIconProps{
							BoxSize:   24,
							GlyphSize: 12.5,
							Title:     tip,
							Tooltip:   tip,
						}).Clicked() && cb.OnOpenSession != nil {
							cb.OnOpenSession(row.MachineID, row.Automation, r)
						}
					}
				})
			}
		})
	})
}

func resolveCurrentRun(s *State, row HostAutomationRow) *orcarpc.AutomationRunItem {
	runs := s.RowRuns(row)
	for i := range runs {
		if runs[i].ID == s.SelectedRunID {
			cp := runs[i]
			return &cp
		}
	}
	if len(runs) > 0 {
		cp := runs[0]
		return &cp
	}
	return nil
}

func renderRunHeaderActions(c *ui.Context, s *State, row HostAutomationRow, run orcarpc.AutomationRunItem, p theme.Palette, cb Callbacks) {
	runs := s.RowRuns(row)
	curIdx := -1
	for i := range runs {
		if runs[i].ID == run.ID {
			curIdx = i
			break
		}
	}
	if len(runs) > 1 && curIdx >= 0 {
		// runs are sorted newest-first (index 0 = newest, index len-1 = oldest)
		hasOlder := curIdx+1 < len(runs)
		hasNewer := curIdx > 0
		if uikit.ActionIcon(c.Key("run-older"), icons.ChevronLeft, p, uikit.ActionIconProps{
			Variant:   uikit.IconOutlined,
			BoxSize:   theme.ControlXS,
			GlyphSize: 13,
			Title:     "Older run",
			Disabled:  !hasOlder,
		}).Clicked() && hasOlder {
			s.OpenRun(row.Key(), runs[curIdx+1].ID)
		}
		if uikit.ActionIcon(c.Key("run-newer"), icons.ChevronRight, p, uikit.ActionIconProps{
			Variant:   uikit.IconOutlined,
			BoxSize:   theme.ControlXS,
			GlyphSize: 13,
			Title:     "Newer run",
			Disabled:  !hasNewer,
		}).Clicked() && hasNewer {
			s.OpenRun(row.Key(), runs[curIdx-1].ID)
		}
	}

	canOpen := CanOpenRunSession(run)
	if IsActiveRunStatus(run.Status) {
		if uikit.Button(c.Key("cancel-run-"+run.ID), "Cancel Run", p, uikit.ButtonProps{
			Variant: uikit.BtnDanger,
			Size:    theme.SizeSM,
			Icon:    icons.StopSquare,
		}).Clicked() && cb.OnCancelRun != nil {
			cb.OnCancelRun(row, run)
		}
	} else {
		runNowVar := uikit.BtnDefault
		if !canOpen {
			runNowVar = uikit.BtnPrimary
		}
		busy := s.BusyByKey[row.Key()]
		if uikit.Button(c.Key("run-again-"+row.Key()), "Run Now", p, uikit.ButtonProps{
			Variant:  runNowVar,
			Size:     theme.SizeSM,
			Icon:     icons.Play,
			Loading:  busy,
			Disabled: busy,
		}).Clicked() && cb.OnRunNow != nil {
			cb.OnRunNow(row)
		}
	}

	if canOpen {
		if uikit.Button(c.Key("open-sess-"+run.ID), RunSessionActionLabel(run, false), p, uikit.ButtonProps{
			Variant:      uikit.BtnPrimary,
			Size:         theme.SizeSM,
			TrailingIcon: icons.ExternalLink,
		}).Clicked() && cb.OnOpenSession != nil {
			cb.OnOpenSession(row.MachineID, row.Automation, run)
		}
	}
}

func renderRunDetailsPage(c *ui.Context, s *State, row HostAutomationRow, showHost bool, winW float32, p theme.Palette, cb Callbacks) {
	runPtr := resolveCurrentRun(s, row)
	if runPtr == nil {
		ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Padding(32).Gap(8).Children(func() {
			ui.Text(c, "Run not found").FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			if uikit.Button(c.Key("back-to-detail"), "Back to automation", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault,
				Size:    theme.SizeSM,
			}).Clicked() {
				s.OpenDetail(row.Key())
			}
		})
		return
	}
	run := *runPtr

	// Auto-fetch full untruncated run snapshot on demand!
	if run.OutputSnapshot != nil && run.OutputSnapshot.Truncated && !s.FullRunFetched[run.ID] {
		if s.FullRunFetched == nil {
			s.FullRunFetched = make(map[string]bool)
		}
		s.FullRunFetched[run.ID] = true
		if cb.OnFetchFullRun != nil {
			cb.OnFetchFullRun(row.MachineID, row.Automation.ID, run.ID)
		}
	}

	padX := float32(24)
	if winW < 760 {
		padX = 14
	}
	projName, wsName := ResolveRowProjectAndWorkspace(row, cb.Machines)
	if run.WorkspaceDisplayName != nil && *run.WorkspaceDisplayName != "" {
		wsName = *run.WorkspaceDisplayName
	}

	ui.Scroll(c).Fill().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Padding(22, padX, 36, padX).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(980).Gap(18).Children(func() {
				// 1. Run Identity & Metadata Strip
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
						title := "Run"
						if run.RunNumber > 0 {
							title = fmt.Sprintf("Run #%d", run.RunNumber)
						}
						ui.Text(c, title).FontSize(theme.FontXL).FontWeight(theme.WeightSemibold).
							FontFeatures("tnum").TextColor(p.TextPrimary).SingleLine()
						badgeText, badgeTone := RunStatusBadge(run.Status, run.ErrorCode)
						uikit.Tag(c, badgeText, p, uikit.TagProps{Tone: badgeTone, Round: true})
						if CanOpenRunSession(run) {
							ui.Box(c).Grow(1).MinWidth(0)
							wsTarget := firstNonEmptyStr(wsName, projName)
							inlineLbl := "Resume in Workspace"
							if IsActiveRunStatus(run.Status) {
								inlineLbl = "Open in Workspace"
							} else if wsTarget != "" && wsTarget != "—" {
								inlineLbl = "Resume in " + wsTarget
							}
							if uikit.Button(c.Key("inline-resume-ws-"+run.ID), inlineLbl, p, uikit.ButtonProps{
								Variant:      uikit.BtnDefault,
								Size:         theme.SizeSM,
								TrailingIcon: icons.ExternalLink,
							}).Clicked() && cb.OnOpenSession != nil {
								cb.OnOpenSession(row.MachineID, row.Automation, run)
							}
						}
					})

					trig := "Scheduled"
					if run.Trigger == "manual" {
						trig = "Manual trigger"
					}
					meta := []string{
						FormatTimestampFull(run.CreatedAt),
						AgentDisplayName(row.Automation.AgentID),
						trig,
					}
					if wsName != "" {
						meta = append(meta, wsName)
					} else if projName != "" && projName != "—" {
						meta = append(meta, projName)
					}
					if showHost {
						meta = append(meta, row.MachineName)
					}
					if run.Usage != nil && run.Usage.Status == "known" {
						u := run.Usage
						var tok int64
						if u.TotalTokens != nil {
							tok = *u.TotalTokens
						} else {
							if u.InputTokens != nil {
								tok += *u.InputTokens
							}
							if u.OutputTokens != nil {
								tok += *u.OutputTokens
							}
						}
						if u.EstimatedCostUSD != nil && *u.EstimatedCostUSD > 0 {
							meta = append(meta, FormatUSD(*u.EstimatedCostUSD))
						}
						if tok > 0 {
							meta = append(meta, FormatTokenCount(tok)+" tokens")
						}
					}
					ui.Text(c, strings.Join(meta, "  ·  ")).FontSize(theme.FontSM + 0.5).
						FontFeatures("tnum").TextColor(p.TextMuted).Wrap()
				})

				// 2. Error / Setup-skipped / Precheck cards
				if run.Error != nil && strings.TrimSpace(*run.Error) != "" {
					uikit.Alert(c, "Execution error", p, uikit.AlertProps{
						Tone:        uikit.ToneDanger,
						Description: strings.TrimSpace(*run.Error),
					})
				}

				if run.SetupSkippedReason != "" {
					uikit.Alert(c, "Setup script skipped", p, uikit.AlertProps{
						Tone:        uikit.ToneNeutral,
						Description: "orca.yaml setup did not run (" + run.SetupSkippedReason + ").",
					})
				}

				if run.PrecheckResult != nil {
					pc := run.PrecheckResult
					codeStr := "exit ?"
					if pc.TimedOut {
						codeStr = "timed out"
					} else if pc.ExitCode != nil {
						codeStr = fmt.Sprintf("exit %d", *pc.ExitCode)
					}
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "Precheck").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
							ui.Text(c, fmt.Sprintf("%s · %d ms", codeStr, pc.DurationMS)).
								FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.TextMuted)
						})
						ui.Column(c).FillWidth().Padding(12, 14).Radius(theme.RadiusLG).
							Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(6).Children(func() {
							if pc.Command != "" {
								ui.Text(c, "$ "+pc.Command).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
							}
							if tail := pc.CombinedOutputTail(); tail != "" {
								ui.Text(c, tail).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
							}
						})
					})
				}

				// 3. Output section
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "Output").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
						if run.Usage != nil && run.Usage.Status == "known" {
							u := run.Usage
							var parts []string
							if u.InputTokens != nil {
								parts = append(parts, fmt.Sprintf("In %s", FormatTokenCount(*u.InputTokens)))
							}
							if u.OutputTokens != nil {
								parts = append(parts, fmt.Sprintf("Out %s", FormatTokenCount(*u.OutputTokens)))
							}
							if u.CacheReadTokens != nil && *u.CacheReadTokens > 0 {
								parts = append(parts, fmt.Sprintf("Cache %s", FormatTokenCount(*u.CacheReadTokens)))
							}
							if len(parts) > 0 {
								ui.Text(c, strings.Join(parts, " · ")).FontSize(theme.FontXS).
									FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
							}
						}
					})

					ui.Column(c).FillWidth().MinHeight(180).Padding(16, 18).Radius(theme.RadiusLG).
						Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
						if run.OutputSnapshot != nil && strings.TrimSpace(run.OutputSnapshot.Content) != "" {
							if run.WorkspaceID == nil || strings.TrimSpace(*run.WorkspaceID) == "" || cb.OnOpenRunLink == nil {
								ui.Text(c, run.OutputSnapshot.Content).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
							} else {
								markdown.View(c, run.OutputSnapshot.Content, &markdown.Options{
									WrapCode: true,
									OnLink: func(link string) {
										cb.OnOpenRunLink(row.MachineID, *run.WorkspaceID, link)
									},
								}).FillWidth()
							}
						} else if IsActiveRunStatus(run.Status) {
							ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
								uikit.Spinner(c, 14, p.Accent)
								ui.Text(c, "Agent is currently running. Click Open Session to stream live terminal or chat output.").
									FontSize(theme.FontBase).TextColor(p.TextMuted).Wrap()
							})
						} else {
							ui.Text(c, "No output snapshot was captured for this run.").
								FontSize(theme.FontBase).TextColor(p.TextMuted)
						}
					})
				})
			})
		})
	})
}
