package automations

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (v *view) detailHeaderActions() {
	p := v.p
	row := v.selected.Get
	busy := v.busy(func() string { return v.s.SelectedRowKey })

	wide := v.atLeast(700)
	ui.Show(wide, func() {
		v.pauseButton()
		uikit.Button("Edit", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Rename}).
			Key("det-edit").OnClick(func() { v.openEdit(row()) })
	})
	uikit.Button("Run Now", p, uikit.ButtonProps{
		Variant:  uikit.BtnPrimary,
		Size:     theme.SizeSM,
		Icon:     icons.Play,
		Loading:  busy,
		Disabled: func() bool { return v.automationBlocked(row()) != "" },
	}).Key("det-runnow").OnClick(func() { v.runNow(row()) })
	uikit.ActionIcon(icons.MoreHorizontal, p, uikit.ActionIconProps{BoxSize: theme.ControlSM, GlyphSize: 14, Title: "More actions"}).
		Key("det-more").PopoverMenuButton(func(m *ui.Menu) {
		row := row()
		if !wide() {
			toggle := "Resume"
			if row.Automation.Enabled {
				toggle = "Pause"
			}
			m.Item(toggle).OnClick(func() { v.toggleEnabled(row) })
			m.Item("Edit automation…").OnClick(func() { v.openEdit(row) })
			m.Separator()
		}
		v.latestRunMenuItem(m, row)
		v.webhookMenu(m, row)
		m.Item("View all runs").OnClick(func() { v.showRunsOf(row.Key()) })
		v.deleteMenuItem(m, row)
	})
}

// pauseButton pauses or resumes the automation. It is one button whose icon
// changes with its text, so the keyboard stays on it.
func (v *view) pauseButton() {
	enabled := func() bool { return v.selected.Get().Automation.Enabled }
	label := func() string {
		if enabled() {
			return "Pause"
		}
		return "Resume"
	}
	uikit.StyleButton(ui.ButtonBase(), "", v.p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
		Key("det-toggle").Label(label).OnClick(func() { v.toggleEnabled(v.selected.Get()) }).
		Style(style.Width(style.Auto), style.PaddingX(6)).
		Children(func() {
			ui.Row().Style(style.Gap(theme.Space1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				ui.Icon(func() *ui.SVG {
					if enabled() {
						return icons.Pause
					}
					return icons.Play
				}).Style(style.Width(12), style.Height(12), style.NoShrink(true))
				ui.Text(label).Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), style.SingleLine(true))
			})
		})
}

func (v *view) showRunsOf(rowKey string) {
	v.change(func() {
		v.s.SearchQuery.Set("")
		v.s.ClearFilters()
		v.s.ShowRunsList(rowKey)
	})
}

// scrollingPage lays out a page of sections, one under the other.
func (v *view) scrollingPage(maxWidth, gap float32, sections func()) {
	ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Padding(22, 0, 36, 0), style.PaddingX(v.gutter)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(maxWidth), style.Gap(gap)).Children(sections)
		})
	})
}

func (v *view) automationDetailPage() {
	p := v.p
	row := v.selected.Get
	names := v.placeNames(row)
	ago := relativeTime()
	status := v.historyStatus()

	v.scrollingPage(1080, 20, func() {
		// 1. Identity block
		ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center), style.Wrap(true)).Children(func() {
				v.agentMark(row, 20, p.TextPrimary)
				ui.Text(func() string { return row().Automation.Name }).Style(style.FontSize(theme.FontXL), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.Balance(true))
				ui.DynamicOn(func() string {
					if !row().Automation.Enabled {
						return "Paused"
					}
					return v.automationBlocked(row())
				}, func(reason string) {
					switch reason {
					case "":
						uikit.Tag("Active", p, uikit.TagProps{Tone: uikit.ToneSuccess, Round: true})
					case "Paused":
						uikit.Tag(reason, p, uikit.TagProps{Tone: uikit.ToneNeutral, Round: true})
					default:
						uikit.Tag(reason, p, uikit.TagProps{Tone: uikit.ToneWarning, Round: true})
					}
				})
				target := func() string { return v.targetLabel(row()) }
				ui.Show(func() bool { return target() != "" }, func() {
					ui.Box().Style(style.Grow(1), style.MinWidth(0))
					uikit.Button(target, p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, TrailingIcon: icons.ExternalLink}).
						Key("det-target").OnClick(func() { v.openTarget(row()) })
				})
			})
			ui.Text(func() string {
				r, n := row(), names.Get()
				parts := []string{FormatAutomationTriggerHuman(r.Automation)}
				if n.project != "" && n.project != "—" {
					if ownWorkspace(r, n) {
						parts = append(parts, n.project+" / "+n.workspace)
					} else {
						parts = append(parts, n.project)
					}
				}
				if v.showHost.Get() {
					parts = append(parts, r.MachineName)
				}
				return strings.Join(parts, "  ·  ")
			}).Style(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextMuted))
		})

		ui.Show(func() bool { return row().Automation.Bot != nil }, v.botContext)

		// 2. Contextual Alerts (Orphaned selector or Latest Run Failure)
		ui.Show(func() bool { return row().Selector.Kind == "orphan" }, func() {
			uikit.Alert("Target unavailable", p, uikit.AlertProps{
				Tone: uikit.ToneWarning,
				Description: func() string {
					return firstNonEmptyStr(row().Selector.Issue, "Reconnect this host or choose a new target before running the automation.")
				},
				Actions: func() {
					uikit.Button("Edit target", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
						Key("det-edit-target").OnClick(func() { v.openEdit(row()) })
				},
			})
		})
		ui.Show(func() bool {
			r := row().LatestRun
			return r != nil && r.Status == "dispatch_failed" && r.ErrorCode != "runCancelled"
		}, func() {
			latest := latestRun(row)
			uikit.Alert("Latest run failed", p, uikit.AlertProps{
				Tone: uikit.ToneDanger,
				Description: func() string {
					if err := latest().Error; err != nil && strings.TrimSpace(*err) != "" {
						return strings.TrimSpace(*err)
					}
					return "The last run could not finish."
				},
				Actions: func() {
					ui.Show(func() bool { return latest().ID != "" }, func() {
						uikit.Button("Inspect run", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
							Key("det-inspect-err").OnClick(func() { v.openRun(latest().ID) })
					})
				},
			})
		})

		v.unavailableRunNotice(row)
		ui.Show(func() bool { return replyNeedsAttention(row().LatestRun) }, func() {
			latest := latestRun(row)
			uikit.Alert("Check reply delivery", p, uikit.AlertProps{
				Tone: uikit.ToneWarning,
				Description: func() string {
					if d := latest().Delivery; d != nil && d.Detail != "" {
						return d.Detail
					}
					return "The bot finished, but delivery was not confirmed."
				},
				Actions: func() {
					uikit.Button("Inspect run", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(func() { v.openRun(latest().ID) })
				},
			})
		})

		ui.Show(func() bool { return pendingSetupReview(row()) }, v.setupWarning)

		// 3. Signature 3-Cell Run Health Strip (Last run | Next run | Est. spend)
		v.healthStrip(ago, status)

		// 4. Main Content Grid: Left (Prompt + Schedule & Execution cards) | Right (Recent runs rail)
		ui.Show(v.atLeast(860), func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(20), style.Align(style.Start)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(18)).Children(func() {
					v.promptSection()
					v.configGrid(names)
				})
				ui.Column().Style(style.Width(304), style.NoShrink(true)).Children(func() { v.recentRunsRail(ago, status) })
			})
		}, func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(18)).Children(func() {
				v.promptSection()
				v.recentRunsRail(ago, status)
				v.configGrid(names)
			})
		})
	})
}

// openRun opens a run of the selected automation.
func (v *view) openRun(runID string) {
	v.change(func() { v.s.OpenRun(v.s.SelectedRowKey, runID) })
}

func (v *view) healthStrip(ago func(int64) string, status *ui.Memo[historyStatus]) {
	p := v.p
	cells := []func(){func() { v.lastRunHealth(ago, status) }, func() { v.nextRunHealth(ago) }, func() { v.spendHealth(status) }}
	ui.Column().Style(v.card, style.Overflow(style.Clip)).Children(func() {
		ui.Show(v.atLeast(620), func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Stretch)).Children(func() {
				for i, cell := range cells {
					if i > 0 {
						theme.VDivider(p.BorderSubtle)
					}
					ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(cell)
				}
			})
		}, func() {
			for i, cell := range cells {
				if i > 0 {
					theme.HDivider(p.BorderSubtle)
				}
				cell()
			}
		})
	})
}

func (v *view) lastRunHealth(ago func(int64) string, status *ui.Memo[historyStatus]) {
	p := v.p
	row := v.selected.Get
	run := latestRun(row)
	inspectable := func() bool { return run().ID != "" }
	cell := style.Of(style.Width(style.Fill), style.Padding(12, 16, 14, 16), style.Gap(4))

	content := func(clickable bool) {
		ui.Row().Style(style.Width(style.Fill), style.MinHeight(22), style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
			ui.Text("Last run").Style(v.column)
			ui.Show(func() bool { return row().LatestRun != nil && CanOpenRunSession(run()) }, func() {
				uikit.ActionIcon(icons.ExternalLink, p, uikit.ActionIconProps{
					BoxSize:   22,
					GlyphSize: 12,
					TitleFunc: func() string { return RunSessionActionLabel(run(), false) },
				}).Key("health-last-resume").OnClick(func() { v.openSession(row(), run()) })
			}, func() {
				if clickable {
					ui.Icon(icons.ChevronRight).Style(style.Width(12), style.Height(12), style.TextColor(p.TextMuted))
				}
			})
		})
		body := ui.Column().Style(style.Width(style.Fill))
		if clickable {
			body = ui.ButtonBase().Key("health-last").Style(style.Width(style.Fill), style.Align(style.Start), style.Cursor(style.CursorPointer)).
				Label("Inspect last run").OnClick(func() { v.openRun(run().ID) })
		}
		body.Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Start)).Children(func() {
				ui.Show(func() bool { return row().LatestRun == nil }, func() {
					ui.Text(func() string {
						switch {
						case status.Get().failure != "":
							return "Unavailable"
						case status.Get().loading:
							return "Loading…"
						}
						return "Never ran"
					}).Style(v.figure, style.TextColor(p.TextSecondary))
					ui.Text(func() string {
						if status.Get().failure != "" || status.Get().loading {
							return "Run history"
						}
						return "No runs recorded"
					}).Style(v.note)
				}, func() {
					ui.Row().Style(style.Gap(7), style.Align(style.Center)).Children(func() {
						v.outcomeMark(run, 7, 12)
						word := v.outcomeWord(run)
						ui.Text(func() string {
							if n := run().RunNumber; n > 0 {
								return fmt.Sprintf("%s · #%d", word(), n)
							}
							return word()
						}).Style(v.figure, tnum, style.TextColor(v.outcomeInk(run)))
					})
					ui.Text(func() string {
						at := runListedAt(run())
						return ago(at) + " · " + FormatTimestampCompact(at)
					}).Style(v.note, tnum)
				})
			})
		})
	}

	ui.Show(inspectable, func() {
		ui.Column().Key("health-last-wrap").Style(cell, style.Hover(style.Background(p.FillTertiary)), theme.ButtonTransition).
			PopoverMenu(func(m *ui.Menu) { v.runActionMenu(m, row(), run()) }).
			Children(func() { content(true) })
	}, func() {
		ui.Column().Style(cell).Children(func() { content(false) })
	})
}

func (v *view) healthCell(title string, body func()) {
	ui.Column().Style(style.Width(style.Fill), style.Padding(14, 16), style.Gap(5), style.Align(style.Start)).Children(func() {
		ui.Text(title).Style(v.column)
		body()
	})
}

func (v *view) nextRunHealth(ago func(int64) string) {
	p := v.p
	auto := func() orcarpc.AutomationItem { return v.selected.Get().Automation }
	v.healthCell("Next run", func() {
		ui.DynamicOn(func() nextRunKind { return v.nextRunState(v.selected.Get()) }, func(kind nextRunKind) {
			switch kind {
			case nextRunBlocked:
				ui.Text(func() string { return v.automationBlocked(v.selected.Get()) }).Style(v.figure, style.TextColor(p.Warning))
				ui.Text("No new run").Style(v.note)
			case nextRunPaused:
				ui.Text("Paused").Style(v.figure, style.TextColor(p.TextSecondary))
				ui.Text("Resume to run automatically").Style(v.note, ellipsis)
			case nextRunEvent:
				ui.Text(func() string { return automationNextRunEventLabel(auto()) }).Style(v.figure, style.TextColor(p.TextPrimary))
				ui.Text(func() string { return FormatAutomationTriggerShort(auto()) }).Style(v.note, ellipsis)
			case nextRunKnown:
				ui.Text(func() string { return ago(auto().NextRunAt) }).Style(v.figure, tnum, style.TextColor(p.TextPrimary))
				ui.Text(func() string {
					a := auto()
					return FormatTimestampCompact(a.NextRunAt) + " (" + firstNonEmptyStr(a.Timezone, "UTC") + ")"
				}).Style(v.note, tnum, ellipsis)
			default:
				ui.Text("Scheduled").Style(v.figure, style.TextColor(p.TextPrimary))
				ui.Text(func() string { return FormatAutomationTriggerShort(auto()) }).Style(v.note)
			}
		})
	})
}

func (v *view) spendHealth(status *ui.Memo[historyStatus]) {
	type spend struct{ headline, subtitle string }
	total := ui.NewMemo(func() spend {
		if len(v.runs.Get()) == 0 && v.selected.Get().UsageSummary == nil {
			if status.Get().failure != "" {
				return spend{"—", "Usage unavailable"}
			}
			if status.Get().loading {
				return spend{"—", "Loading usage…"}
			}
		}
		headline, subtitle := summarizeAutomationSpend(v.selected.Get(), v.runs.Get())
		return spend{headline, subtitle}
	})
	v.healthCell("Est. spend", func() {
		ui.Text(func() string { return total.Get().headline }).Style(v.figure, tnum, style.TextColor(v.p.TextPrimary))
		ui.Text(func() string { return total.Get().subtitle }).Style(v.note, tnum, ellipsis)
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
			tokens += usageTokens(r.Usage)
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
	return "—", "Usage not reported"
}

// shortenPrompt returns the prompt as shown before it is expanded, and
// whether that leaves some of it out.
func shortenPrompt(prompt string) (short string, long bool) {
	lines := strings.Split(prompt, "\n")
	switch {
	case len(lines) > 9:
		return strings.Join(lines[:9], "\n") + "…", true
	case len(prompt) > 640:
		// The cut may fall inside a character.
		return strings.ToValidUTF8(prompt[:640], "") + "…", true
	default:
		return prompt, false
	}
}

func (v *view) promptSection() {
	s, p := v.s, v.p
	type promptText struct {
		full, short string
		long        bool
	}
	prompt := ui.NewMemo(func() promptText {
		full := strings.TrimSpace(v.selected.Get().Automation.Prompt)
		short, long := shortenPrompt(full)
		return promptText{full, short, long}
	})

	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
			ui.Text("Prompt").Style(v.heading)
			ui.Show(func() bool { return prompt.Get().long }, func() {
				uikit.Button(func() string {
					if s.PromptExpanded.Get() {
						return "Show less"
					}
					return "Show full prompt"
				}, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).
					Key("det-prompt-toggle").OnClick(func() { s.PromptExpanded.Set(!s.PromptExpanded.Peek()) })
			})
		})
		ui.Column().Style(v.card, style.Padding(14, 16)).Children(func() {
			ui.Show(func() bool { return prompt.Get().full == "" }, func() {
				ui.Text("No prompt configured.").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted))
			}, func() {
				ui.Text(func() string {
					if s.PromptExpanded.Get() {
						return prompt.Get().full
					}
					return prompt.Get().short
				}).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary), style.Pretty(true))
			})
		})
	})
}

func (v *view) configGrid(names *ui.Memo[placeNames]) {
	schedule, execution := v.scheduleCard, func() { v.executionCard(names) }
	ui.Show(func() bool {
		w := v.width.Get()
		return w >= 620 && w < 860 || w >= 980
	}, func() {
		half := style.Of(style.Grow(1), style.Basis(0), style.MinWidth(0))
		ui.Row().Style(style.Width(style.Fill), style.Gap(16), style.Align(style.Start)).Children(func() {
			ui.Column().Style(half).Children(schedule)
			ui.Column().Style(half).Children(execution)
		})
	}, func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Children(func() {
			schedule()
			execution()
		})
	})
}

// definition is one label and value of a configuration card.
type definition struct {
	label, value func() string
	agent        bool // the value names the agent, whose mark comes before it
	tabular      bool
}

func (v *view) definitionRow(def definition) {
	p := v.p
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(36), style.Padding(8, 14), style.Gap(12), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
		ui.Text(def.label).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
		ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Grow(1), style.MinWidth(0), style.Justify(style.End)).Children(func() {
			if def.agent {
				v.agentMark(v.selected.Get, 14, p.TextSecondary)
			}
			value := ui.Text(def.value).Style(style.FontSize(theme.FontSM+0.5), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Shrink(1), style.MinWidth(0), ellipsis).Tooltip(def.value)
			if def.tabular {
				value.Style(tnum)
			}
		})
	})
}

func (v *view) configCard(title string, rows func()) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Text(title).Style(v.heading)
		ui.Column().Style(v.card, style.Overflow(style.Clip)).Children(rows)
	})
}

func (v *view) scheduleCard() {
	p := v.p
	auto := func() orcarpc.AutomationItem { return v.selected.Get().Automation }
	command := func() string {
		if pc := auto().Precheck; pc != nil {
			return strings.TrimSpace(pc.Command)
		}
		return ""
	}
	v.configCard("Schedule", func() {
		v.definitionRow(definition{
			label: func() string {
				if IsEventOnlyAutomation(auto()) {
					return "Trigger"
				}
				return "Repeats"
			},
			value:   func() string { return FormatAutomationTriggerShort(auto()) },
			tabular: true,
		})
		ui.Show(func() bool { return !IsEventOnlyAutomation(auto()) }, func() {
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: rx.Const("Timezone"), value: func() string { return firstNonEmptyStr(auto().Timezone, "Local") }})
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: rx.Const("Missed-run grace"), value: func() string { return MissedRunGraceLabel(auto().MissedRunGraceMinutes) }, tabular: true})
		})
		ui.Show(func() bool { return isWait(auto()) }, func() {
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: rx.Const("Frequency"), value: rx.Const("Once")})
			ui.Column().Style(style.Width(style.Fill), style.Padding(0, 14, 9, 14)).Children(func() {
				ui.Text(func() string {
					a := auto()
					return savedTriggerLabel(&a)
				}).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary), tnum)
			})
		})
		theme.HDivider(p.Split)
		v.definitionRow(definition{label: rx.Const("Run timeout"), value: func() string {
			if minutes := auto().RunTimeoutMinutes; minutes != nil {
				return fmt.Sprintf("%d min", *minutes)
			}
			return "60 min (default)"
		}, tabular: true})
		theme.HDivider(p.Split)
		ui.Show(func() bool { return command() != "" }, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(9, 14, 11, 14), style.Gap(6)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
					ui.Text("Precheck").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.SingleLine(true))
					ui.Text(func() string {
						seconds := 60
						if pc := auto().Precheck; pc != nil && pc.TimeoutSeconds > 0 {
							seconds = pc.TimeoutSeconds
						}
						return fmt.Sprintf("%ds timeout", seconds)
					}).Style(v.note, tnum)
				})
				ui.Column().Style(style.Width(style.Fill), style.Padding(6, 9), style.Radius(theme.RadiusXS+1), style.Background(p.FillTertiary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
					ui.Text(command).Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextSecondary))
				})
			})
		}, func() {
			v.definitionRow(definition{label: rx.Const("Precheck"), value: rx.Const("None")})
		})
		ui.Show(func() bool {
			a := auto()
			return !isWait(a) && a.DTStart < eventOnlySentinelMS && strings.TrimSpace(a.RRule) != ""
		}, func() {
			theme.HDivider(p.Split)
			preview := watchSchedule(func() draftSchedule {
				a := auto()
				return draftSchedule{rule: scheduleExpression(a.RRule), zone: a.Timezone, anchor: a.DTStart, unchanged: true}
			})
			ui.Column().Style(style.Width(style.Fill), style.Padding(5, 8, 8, 8)).Children(func() {
				v.upcomingRuns(preview, true, func() string {
					switch v.nextRunState(v.selected.Get()) {
					case nextRunPaused:
						return "Paused"
					case nextRunBlocked:
						return "Blocked"
					}
					return ""
				})
			})
		})
	})
}

func (v *view) executionCard(names *ui.Memo[placeNames]) {
	p := v.p
	auto := func() orcarpc.AutomationItem { return v.selected.Get().Automation }
	perRun := func() bool { return auto().WorkspaceMode == "new_per_run" }
	// either is one text while each run gets a worktree, and another in an existing workspace.
	either := func(worktree, existing string) func() string {
		return func() string {
			if perRun() {
				return worktree
			}
			return existing
		}
	}
	botLaunch := func() *orcarpc.ChatBotLaunch {
		if b := auto().Bot; b != nil && b.AgentSetup != nil {
			return b.AgentSetup.Launch
		}
		return nil
	}
	model := func() string {
		if launch := botLaunch(); launch != nil {
			return launch.Model
		}
		if prefs := auto().LaunchPreferences; prefs != nil {
			return strings.TrimSpace(prefs.Model)
		}
		return ""
	}
	flags := func() string { return strings.TrimSpace(auto().ExtraAgentArgs) }

	v.configCard("Execution", func() {
		v.definitionRow(definition{label: rx.Const("Agent"), value: func() string { return AgentDisplayName(auto().AgentID) }, agent: true})
		theme.HDivider(p.Split)
		ui.Show(func() bool { return auto().Bot != nil }, func() {
			v.definitionRow(definition{label: rx.Const("Bot"), value: func() string { return names.Get().project }})
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: rx.Const("Runs in"), value: func() string { return names.Get().workspace }})
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: rx.Const("Results"), value: func() string {
				bot := auto().Bot
				switch {
				case bot == nil || bot.ResultsTo == "none":
					return "Run history only"
				case bot.RunsIn == "chat":
					return "In the same chat"
				case bot.ResultsTo == "thread":
					return "Source conversation"
				case bot.LetBotReact != nil && *bot.LetBotReact:
					return "Home chat · bot can reply"
				default:
					return "Home chat"
				}
			}})
		}, func() {
			v.definitionRow(definition{label: rx.Const("Surface"), value: func() string {
				if strings.EqualFold(auto().Surface, "chat") {
					return "Chat"
				}
				return "Terminal"
			}})
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: either("Worktree", "Workspace"), value: func() string {
				if !perRun() {
					n := names.Get()
					return firstNonEmptyStr(n.workspace, n.project, "Existing workspace")
				}
				base := "HEAD"
				if b := auto().BaseBranch; b != nil && strings.TrimSpace(*b) != "" {
					base = strings.TrimSpace(*b)
				}
				return "New from " + base
			}})
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: either("Setup script", "Session"), value: func() string {
				switch a := auto(); {
				case pendingSetupReview(v.selected.Get()):
					return "Review changed setup"
				case perRun() && a.SetupDecision == "run" && a.SetupTrustHash != "":
					return "Run pinned orca.yaml"
				case perRun() && a.SetupDecision == "run":
					return "No setup pinned"
				case perRun():
					return "Skip setup"
				case a.ReuseSession:
					return "Reuse live session"
				}
				return "Fresh each run"
			}})
			ui.Show(perRun, func() {
				theme.HDivider(p.Split)
				v.definitionRow(definition{label: rx.Const("Clean worktrees"), value: func() string {
					if keep := auto().KeepCleanWorkspaces; keep != nil {
						return fmt.Sprintf("Keep %d", *keep)
					}
					return "Keep 5 (default)"
				}, tabular: true})
			})
		})
		ui.Show(v.showHost, func() {
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: rx.Const("Host"), value: func() string { return v.selected.Get().MachineName }})
		})
		ui.Show(func() bool { return model() != "" }, func() {
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: rx.Const("Model"), value: model})
		})
		effort := func() string {
			if launch := botLaunch(); launch != nil {
				return launch.Options["effort"]
			}
			return ""
		}
		ui.Show(func() bool { return effort() != "" }, func() {
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: rx.Const("Effort"), value: effort})
		})
		ui.Show(func() bool { return auto().LaunchPreferences != nil && auto().LaunchPreferences.PermissionMode != "" }, func() {
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: rx.Const("Permissions"), value: func() string {
				if prefs := auto().LaunchPreferences; prefs != nil {
					return permissionModeLabel(prefs.PermissionMode)
				}
				return ""
			}})
		})
		ui.Show(func() bool { return flags() != "" }, func() {
			theme.HDivider(p.Split)
			v.definitionRow(definition{label: rx.Const("Extra flags"), value: flags, tabular: true})
		})
	})
}

func (v *view) recentRunsRail(ago func(int64) string, status *ui.Memo[historyStatus]) {
	p := v.p
	limit := ui.NewSignal(8)
	total := ui.NewMemo(func() int {
		n := len(v.runs.Get())
		if us := v.selected.Get().UsageSummary; us != nil {
			n = max(n, us.KnownRuns+us.UnavailableRuns)
		}
		return n
	})
	recent := rx.DeriveDeep(func() []orcarpc.AutomationRunItem {
		runs := v.runs.Get()
		return runs[:min(limit.Get(), len(runs))]
	})
	first := ui.NewMemo(func() string {
		if runs := recent.Get(); len(runs) > 0 {
			return runs[0].ID
		}
		return ""
	})

	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
			ui.Text("Recent runs").Style(v.heading)
			ui.Show(func() bool { return total.Get() > 0 }, func() {
				uikit.Button(func() string {
					if status.Get().more || status.Get().failure != "" {
						return "View all runs"
					}
					if total.Get() == 1 {
						return "View run history"
					}
					return fmt.Sprintf("All %d runs", total.Get())
				}, p, uikit.ButtonProps{
					Variant:      uikit.BtnGhost,
					Size:         theme.SizeSM,
					TrailingIcon: icons.ArrowRight,
					Tabular:      true,
				}).Key("det-all-runs").OnClick(func() { v.showRunsOf(v.s.SelectedRowKey) })
			})
		})
		ui.Show(func() bool { return status.Get().failure != "" }, func() { v.historyWarning(status) })
		ui.Show(func() bool { return len(recent.Get()) > 0 || status.Get().failure == "" }, func() {
			ui.Column().Style(v.card, style.Overflow(style.Clip)).Children(func() {
				ui.Show(func() bool { return len(recent.Get()) == 0 && !status.Get().loading && !status.Get().more }, func() {
					ui.Column().Style(style.Width(style.Fill), style.Padding(20, 16), style.Gap(4), style.Align(style.Center)).Children(func() {
						ui.Text("No runs yet").Style(style.FontSize(theme.FontSM+0.5), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextSecondary))
						ui.Text("Run history will appear here after the first run.").
							Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.TextAlign(style.Center))
					})
				})
				ui.ForStore(recent, func(r orcarpc.AutomationRunItem) string { return r.ID }, func(run *ui.Store[orcarpc.AutomationRunItem]) {
					ui.Show(func() bool { return run.Get().ID != first.Get() }, func() { theme.HDivider(p.Split) })
					v.railRow(run.Get, ago)
				})
				ui.Show(func() bool { return len(recent.Get()) < len(v.runs.Get()) }, func() {
					theme.HDivider(p.Split)
					uikit.Button("Show older runs", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Block: true, TrailingIcon: icons.ChevronDown}).
						Key("det-older").OnClick(func() { limit.Set(limit.Peek() + 8) })
				}, func() { v.historyControls(status) })
			})
		})
	})
}

func (v *view) railRow(run func() orcarpc.AutomationRunItem, ago func(int64) string) {
	p := v.p
	row := v.selected.Get
	ui.Row().Key("rail-wrap").Style(style.Width(style.Fill), style.MinHeight(42), style.Padding(6, 8, 6, 12), style.Gap(6), style.Align(style.Center),
		style.Hover(style.Background(p.FillTertiary)), theme.ButtonTransition).
		PopoverMenu(func(m *ui.Menu) { v.runActionMenu(m, row(), run()) }).
		Children(func() {
			ui.ButtonBase().Key("rail-run").Label(func() string { return fmt.Sprintf("Inspect Run %d", run().RunNumber) }).
				OnClick(func() { v.openRun(run().ID) }).
				Style(style.Grow(1), style.MinWidth(0), style.MinHeight(30), style.Align(style.Center), style.Cursor(style.CursorPointer), style.Radius(theme.RadiusSM), style.Focused(style.Background(p.FillTertiary))).
				Children(func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
						ui.Row().Style(style.Width(style.Fill), style.Gap(7), style.Align(style.Center)).Children(func() {
							v.outcomeMark(run, 6, 11)
							ui.Text(func() string {
								if n := run().RunNumber; n > 0 {
									return fmt.Sprintf("#%d", n)
								}
								return "Run"
							}).Style(style.FontSize(theme.FontSM+0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), tnum, style.TextColor(p.TextPrimary), style.SingleLine(true))
							ui.Text(v.outcomeWord(run)).Style(style.FontSize(theme.FontSM), style.TextColor(v.outcomeInk(run)), style.SingleLine(true), style.Grow(1), style.MinWidth(0), ellipsis)
							ui.Text(func() string { return ago(runListedAt(run())) }).Style(v.note, tnum, style.NoShrink(true)).Tooltip(func() string { return FormatTimestampFull(runListedAt(run())) })
						})
						detail := func() string {
							r := run()
							if r.OccurrenceCount > 1 {
								if r.Error != nil && *r.Error != "" {
									return historyRunTime(r) + " · " + *r.Error
								}
								return historyRunTime(r)
							}
							if r.Error != nil && *r.Error != "" {
								return *r.Error
							}
							if strings.HasPrefix(r.Status, "skipped_") {
								text, _ := RunStatusBadge(r.Status, r.ErrorCode)
								return text
							}
							return strings.TrimSpace(r.Title)
						}
						ui.Show(func() bool { return detail() != "" }, func() {
							ui.Text(detail).Style(v.note, style.PaddingLeft(13), ellipsis).Tooltip(detail)
						})
					})
				})
			ui.Show(func() bool { return CanOpenRunSession(run()) }, func() {
				uikit.ActionIcon(icons.ExternalLink, p, uikit.ActionIconProps{
					BoxSize:   24,
					GlyphSize: 12.5,
					TitleFunc: func() string {
						r := run()
						tip := RunSessionActionLabel(r, false)
						if r.RunNumber > 0 {
							tip = fmt.Sprintf("%s #%d", tip, r.RunNumber)
						}
						return tip
					},
				}).Key("rail-resume").OnClick(func() { v.openSession(row(), run()) })
			})
		})
}
