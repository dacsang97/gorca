package automations

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func resolveCurrentRun(s *State, row HostAutomationRow) *orcarpc.AutomationRunItem {
	runs := s.RowRuns(row)
	for _, run := range runs {
		if run.ID == s.SelectedRunID {
			return &run
		}
	}
	if s.SelectedRunID == "" && len(runs) > 0 {
		return &runs[0]
	}
	return nil
}

func (v *view) hasRun() bool { return v.run.Get() != nil }

func (v *view) currentRun() orcarpc.AutomationRunItem { return orZero(v.run.Get)() }

// fetchFullRuns asks once for the whole output of each run whose details
// show while the list brought only its start.
func (v *view) fetchFullRuns() {
	s := v.s
	if v.cb.OnFetchFullRun == nil {
		return
	}
	ui.Watch(func() RunKey {
		s.Rev.Track()
		if s.EffectivePageView() != "run" {
			return RunKey{}
		}
		run := v.currentRun()
		if run.ID != "" && (run.OutputSnapshot != nil && !run.OutputSnapshot.Truncated || run.OutputSnapshot == nil && run.Trigger != "") {
			return RunKey{}
		}
		row := v.selected.Get()
		return RunKey{row.MachineID, row.Automation.ID, s.SelectedRunID}
	}, func(want, _ RunKey) {
		if want.RunID == "" || s.FullRunFetched[want] {
			return
		}
		s.FullRunFetched[want] = true
		v.cb.OnFetchFullRun(want.MachineID, want.AutomationID, want.RunID)
	})
}

func (v *view) canRerun(run orcarpc.AutomationRunItem) bool {
	if v.cb.OnRerun == nil || run.ID == "" || run.ErrorCode == "mailSenderNotConfirmed" {
		return false
	}
	return run.Status == "dispatch_failed" || run.Status == "skipped_unavailable" || run.Status == "skipped_needs_interactive_auth"
}

func (v *view) runHeaderActions() {
	p := v.p
	row, run := v.selected.Get, v.currentRun

	// neighbor returns the run by places older than the current one, or "".
	neighbor := func(by int) string {
		runs, current := v.runs.Get(), run().ID
		i := slices.IndexFunc(runs, func(r orcarpc.AutomationRunItem) bool { return r.ID == current })
		if i < 0 || i+by < 0 || i+by >= len(runs) {
			return ""
		}
		return runs[i+by].ID
	}
	step := func(key, title string, icon *ui.SVG, by int) {
		uikit.ActionIcon(icon, p, uikit.ActionIconProps{
			Variant:   uikit.IconOutlined,
			BoxSize:   theme.ControlXS,
			GlyphSize: 13,
			Title:     title,
			Disabled:  func() bool { return neighbor(by) == "" },
		}).Key(key).OnClick(func() {
			if id := neighbor(by); id != "" {
				v.openRun(id)
			}
		})
	}
	ui.Show(func() bool { return len(v.runs.Get()) > 1 }, func() {
		step("run-older", "Older run", icons.ChevronLeft, 1)
		step("run-newer", "Newer run", icons.ChevronRight, -1)
	})

	canOpen := func() bool { return CanOpenRunSession(run()) }
	ui.Show(func() bool { return IsActiveRunStatus(run().Status) }, func() {
		uikit.Button("Cancel Run", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM, Icon: icons.StopSquare}).
			Key("cancel-run").OnClick(func() {
			if v.cb.OnCancelRun != nil {
				v.cb.OnCancelRun(row(), run())
			}
		})
	}, func() {
		busy := v.busy(func() string { return v.s.SelectedRowKey })
		// Run Now is the page's main action where there is no session to open.
		ui.DynamicOn(canOpen, func(canOpen bool) {
			variant := uikit.BtnPrimary
			if canOpen {
				variant = uikit.BtnDefault
			}
			label := func() string {
				if v.canRerun(run()) {
					return "Rerun"
				}
				return "Run Now"
			}
			uikit.Button(label, p, uikit.ButtonProps{
				Variant:  variant,
				Size:     theme.SizeSM,
				Icon:     icons.Play,
				Loading:  busy,
				Disabled: func() bool { return busy() || v.botBlocked(row()) != "" },
			}).Key("run-again").OnClick(func() {
				if v.canRerun(run()) {
					v.cb.OnRerun(row(), run().ID)
				} else {
					v.runNow(row())
				}
			})
		})
	})
	ui.Show(canOpen, func() {
		uikit.Button(func() string { return RunSessionActionLabel(run(), false) }, p, uikit.ButtonProps{
			Variant:      uikit.BtnPrimary,
			Size:         theme.SizeSM,
			TrailingIcon: icons.ExternalLink,
		}).Key("open-sess").OnClick(func() { v.openSession(row(), run()) })
	})
}

func (v *view) runDetailsPage() {
	p := v.p
	ui.Show(v.hasRun, v.runDetails, func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(32), style.Gap(8)).Children(func() {
			ui.Text("Loading run…").Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary))
			uikit.Button("Back to automation", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
				Key("back-to-detail").OnClick(func() { v.change(func() { v.s.OpenDetail(v.s.SelectedRowKey) }) })
		})
	})
}

// usageTokens is a run's token count, from its parts where it has no total.
func usageTokens(u *orcarpc.AutomationUsageInfo) (tokens int64) {
	if u.TotalTokens != nil {
		return *u.TotalTokens
	}
	if u.InputTokens != nil {
		tokens += *u.InputTokens
	}
	if u.OutputTokens != nil {
		tokens += *u.OutputTokens
	}
	return tokens
}

func (v *view) runDetails() {
	p := v.p
	row, run := v.selected.Get, v.currentRun
	rowNames := v.placeNames(row)
	names := func() placeNames {
		n := rowNames.Get()
		if name := run().WorkspaceDisplayName; name != nil && *name != "" {
			n.workspace = *name
		}
		return n
	}

	v.scrollingPage(980, 18, func() {
		v.linkedItems()
		// 1. Run Identity & Metadata Strip
		ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center), style.Wrap(true)).Children(func() {
				ui.Text(func() string { return runTitle(run()) }).Style(style.FontSize(theme.FontXL), style.FontWeight(style.Weight(theme.WeightSemibold)), tnum, style.TextColor(p.TextPrimary), style.SingleLine(true))
				type badge struct {
					text string
					tone uikit.Tone
				}
				ui.DynamicOn(func() badge {
					text, tone := RunStatusBadge(run().Status, run().ErrorCode)
					return badge{text, tone}
				}, func(b badge) { uikit.Tag(b.text, p, uikit.TagProps{Tone: b.tone, Round: true}) })
				ui.Show(func() bool { return v.s.ArchivedRun == nil && CanOpenRunSession(run()) }, func() {
					ui.Box().Style(style.Grow(1), style.MinWidth(0))
					uikit.Button(func() string {
						if row().Automation.Bot != nil {
							return "Open bot chat"
						}
						if IsActiveRunStatus(run().Status) {
							return "Open in Workspace"
						}
						if n := names(); firstNonEmptyStr(n.workspace, n.project, "—") != "—" {
							return "Resume in " + firstNonEmptyStr(n.workspace, n.project)
						}
						return "Resume in Workspace"
					}, p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, TrailingIcon: icons.ExternalLink}).
						Key("inline-resume-ws").OnClick(func() { v.openSession(row(), run()) })
				})
			})
			ui.Text(func() string { return runMeta(row(), run(), names(), v.showHost.Get()) }).
				Style(style.FontSize(theme.FontSM+0.5), tnum, style.TextColor(p.TextMuted))
		})

		if v.s.ArchivedRun != nil {
			ui.Text("This automation is no longer in the catalog. Its saved run is read-only.").Style(v.note)
		}
		ui.Show(func() bool { return run().Event != nil }, v.runEvent)
		ui.DynamicOn(func() orcarpc.AutomationResultDelivery {
			r := run()
			if r.Delivery != nil && r.Status == "completed" {
				return *r.Delivery
			}
			return orcarpc.AutomationResultDelivery{}
		}, func(d orcarpc.AutomationResultDelivery) {
			title, tone := "", uikit.ToneNeutral
			switch d.State {
			case "sent":
				title, tone = "Reply sent", uikit.ToneSuccess
			case "failed":
				title, tone = "Couldn’t send reply", uikit.ToneWarning
			case "skipped":
				title = "Reply not sent"
			case "unconfirmed":
				title, tone = "Delivery not confirmed", uikit.ToneWarning
			default:
				return
			}
			if d.Destination != "" {
				title += " · " + d.Destination
			}
			uikit.Alert(title, p, uikit.AlertProps{Tone: tone, Description: func() string { return d.Detail }})
		})
		ui.Show(func() bool { return v.s.ArchivedRun == nil && run().Rerun != nil }, func() {
			uikit.Button("View source run", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost, Icon: icons.Clock}).OnClick(func() {
				if ref := run().Rerun; ref != nil {
					v.openRun(ref.SourceRunID)
				}
			})
		})
		ui.Show(func() bool { return run().RetryableStartFailure }, func() {
			ui.Text("The agent didn’t start. Scheduled runs can retry automatically while this schedule is enabled.").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
		})
		// 2. Error / Setup-skipped / Precheck cards
		failure := func() string {
			if err := run().Error; err != nil {
				return strings.TrimSpace(*err)
			}
			return ""
		}
		ui.Show(func() bool { return failure() != "" }, func() {
			uikit.Alert("Execution error", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: failure})
		})
		ui.Show(func() bool { return run().SetupSkippedReason != "" }, func() {
			uikit.Alert("Setup script skipped", p, uikit.AlertProps{
				Tone:        uikit.ToneNeutral,
				Description: func() string { return "orca.yaml setup did not run (" + run().SetupSkippedReason + ")." },
			})
		})
		ui.Show(func() bool { return run().PrecheckResult != nil }, v.precheckSection)

		// 3. Output section
		ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
				ui.Text("Output").Style(v.heading)
				usage := func() string { return runUsageParts(run()) }
				ui.Show(func() bool { return usage() != "" }, func() { ui.Text(usage).Style(v.note, tnum) })
			})
			ui.Column().Style(v.card, style.MinHeight(180), style.Padding(16, 18)).Children(v.runOutput)
		})
	})
}

func runMeta(row HostAutomationRow, run orcarpc.AutomationRunItem, names placeNames, showHost bool) string {
	trigger := "Scheduled"
	switch {
	case run.Rerun != nil:
		trigger = "Rerun for " + FormatTimestampFull(run.ScheduledFor)
	case run.Trigger == "event":
		trigger = "Event"
	case run.Trigger == "manual":
		trigger = "Manual trigger"
	}
	meta := []string{FormatTimestampFull(run.CreatedAt)}
	if row.Automation.AgentID != "" {
		meta = append(meta, AgentDisplayName(row.Automation.AgentID))
	}
	meta = append(meta, trigger)
	if names.workspace != "" {
		meta = append(meta, names.workspace)
	} else if names.project != "" && names.project != "—" {
		meta = append(meta, names.project)
	}
	if showHost {
		meta = append(meta, row.MachineName)
	}
	if u := run.Usage; u != nil && u.Status == "known" {
		if u.EstimatedCostUSD != nil && *u.EstimatedCostUSD > 0 {
			meta = append(meta, FormatUSD(*u.EstimatedCostUSD))
		}
		if tokens := usageTokens(u); tokens > 0 {
			meta = append(meta, FormatTokenCount(tokens)+" tokens")
		}
	}
	return strings.Join(meta, "  ·  ")
}

func runUsageParts(run orcarpc.AutomationRunItem) string {
	u := run.Usage
	if u == nil || u.Status != "known" {
		return ""
	}
	var parts []string
	if u.InputTokens != nil {
		parts = append(parts, "In "+FormatTokenCount(*u.InputTokens))
	}
	if u.OutputTokens != nil {
		parts = append(parts, "Out "+FormatTokenCount(*u.OutputTokens))
	}
	if u.CacheReadTokens != nil && *u.CacheReadTokens > 0 {
		parts = append(parts, "Cache "+FormatTokenCount(*u.CacheReadTokens))
	}
	return strings.Join(parts, " · ")
}

func (v *view) precheckSection() {
	p := v.p
	type precheck struct{ status, command, output string }
	result := ui.NewMemo(func() precheck {
		pc := v.currentRun().PrecheckResult
		if pc == nil {
			return precheck{}
		}
		code := "exit ?"
		if pc.TimedOut {
			code = "timed out"
		} else if pc.ExitCode != nil {
			code = fmt.Sprintf("exit %d", *pc.ExitCode)
		}
		return precheck{fmt.Sprintf("%s · %d ms", code, pc.DurationMS), pc.Command, pc.CombinedOutputTail()}
	})
	ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
			ui.Text("Precheck").Style(v.heading)
			ui.Text(func() string { return result.Get().status }).Style(v.note, tnum)
		})
		ui.Column().Style(v.card, style.Padding(12, 14), style.Gap(6)).Children(func() {
			ui.Show(func() bool { return result.Get().command != "" }, func() {
				ui.Text(func() string { return "$ " + result.Get().command }).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
			})
			ui.Show(func() bool { return result.Get().output != "" }, func() {
				ui.Text(func() string { return result.Get().output }).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary))
			})
		})
	})
}

type outputKind int

const (
	outputNone outputKind = iota
	outputRunning
	outputText
	outputMarkdown // its links open in the run's workspace
)

func runWorkspace(run orcarpc.AutomationRunItem) string {
	if run.WorkspaceID == nil || strings.TrimSpace(*run.WorkspaceID) == "" {
		return ""
	}
	return *run.WorkspaceID
}

func (v *view) runOutput() {
	p, run := v.p, v.currentRun
	content := ui.NewMemo(func() string {
		if out := run().OutputSnapshot; out != nil {
			if v.selected.Get().Automation.Bot != nil && v.cb.OnOpenRunLink != nil && runWorkspace(run()) != "" {
				return out.Content
			}
			return orcarpc.PlainItemLinks(out.Content)
		}
		return ""
	})
	ui.DynamicOn(func() outputKind {
		if strings.TrimSpace(content.Get()) != "" {
			if v.cb.OnOpenRunLink != nil && runWorkspace(run()) != "" {
				return outputMarkdown
			}
			return outputText
		}
		if IsActiveRunStatus(run().Status) {
			return outputRunning
		}
		return outputNone
	}, func(kind outputKind) {
		muted := style.Of(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted))
		switch kind {
		case outputMarkdown:
			markdown.View(content.Get, &markdown.Options{
				Theme:    theme.MarkdownTheme,
				WrapCode: true,
				OnLink: func(link string) bool {
					v.cb.OnOpenRunLink(v.selected.Get().MachineID, runWorkspace(run()), link)
					return true
				},
			}).Style(style.Width(style.Fill))
		case outputText:
			ui.Text(content.Get).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
		case outputRunning:
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				uikit.Spinner(14, p.Accent)
				ui.Text(func() string {
					if CanOpenRunSession(run()) {
						return "Open the session to follow the agent’s live output."
					}
					return "Waiting for the agent to start…"
				}).Style(muted)
			})
		default:
			ui.Text("No output snapshot was captured for this run.").Style(muted)
		}
	})
}
