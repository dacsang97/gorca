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
		if run.ID == s.SelectedRunID && run.AutomationID == row.Automation.ID {
			return &run
		}
	}
	if s.SelectedRunID == "" && len(runs) > 0 {
		return &runs[0]
	}
	return nil
}

func (v *view) hasRun() bool {
	if v.run.Get() == nil {
		return false
	}
	want := v.fullRunRead()
	// A usage summary has neither the session nor the cause of failure.
	// Don't offer actions or guess at the failure before the record arrives.
	return want.RunID == "" || want.preview || v.s.fullRunPhase(want) == fullRunLoaded
}

func (v *view) currentRun() orcarpc.AutomationRunItem { return orZero(v.run.Get)() }

func (v *view) fullRunRead() fullRunVersion {
	v.s.Rev.Track()
	if v.cb.OnFetchFullRun == nil || v.s.EffectivePageView() != "run" {
		return fullRunVersion{}
	}
	return fullRunTarget(v.selected.Get(), v.s.SelectedRunID, v.run.Get())
}

func (v *view) fetchFullRuns() {
	if v.cb.OnFetchFullRun == nil {
		return
	}
	ui.Watch(func() fullRunVersion {
		want := v.fullRunRead()
		if v.s.fullRunPhase(want) != fullRunIdle {
			return fullRunVersion{}
		}
		return want
	}, func(want, _ fullRunVersion) {
		if want.RunID != "" {
			v.cb.OnFetchFullRun(want.MachineID, want.AutomationID, want.RunID)
		}
	})
}

func (v *view) fullRunNotice(missing bool) {
	p := v.p
	ui.DynamicOn(func() fullRunPhase {
		want := v.fullRunRead()
		if want.RunID == "" {
			return fullRunIdle
		}
		if phase := v.s.fullRunPhase(want); phase != fullRunIdle {
			return phase
		}
		return fullRunLoading
	}, func(phase fullRunPhase) {
		switch phase {
		case fullRunLoading:
			label := "Loading full output…"
			if missing {
				label = "Loading run…"
			}
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				uikit.Spinner(14, p.Accent)
				ui.Text(label).Style(v.value)
			})
		case fullRunFailed:
			label := "Couldn’t load the full output."
			if missing {
				label = "Couldn’t load this run. It may have expired from history."
			}
			ui.Row().Style(style.Gap(10), style.Align(style.Center), style.Wrap(true)).Children(func() {
				ui.Text(label).Style(style.FontSize(theme.FontSM), style.TextColor(p.Warning))
				uikit.Button("Retry", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Refresh}).
					Key("retry-full-run").OnClick(func() {
					want := v.fullRunRead()
					if want.RunID != "" && v.s.fullRunPhase(want) == fullRunFailed {
						v.cb.OnFetchFullRun(want.MachineID, want.AutomationID, want.RunID)
					}
				})
			})
		default:
			if missing {
				ui.Text("This run is unavailable.").Style(v.value)
			}
		}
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
	step := func(key, title, hint string, shortcut ui.Key, icon *ui.SVG, by int) {
		selectRun := func() {
			if id := neighbor(by); id != "" {
				v.openRun(id)
			}
		}
		ctx := ui.Current()
		ui.Shortcut(0, shortcut, func() {
			if !ctx.FocusInOverlay() && !ctx.PopoverMenuOpen() && !v.s.Editor.Open.Peek() && !v.s.ConfirmDeleteOpen.Peek() {
				selectRun()
			}
		})
		uikit.ActionIcon(icon, p, uikit.ActionIconProps{
			Variant:   uikit.IconOutlined,
			BoxSize:   theme.ControlXS,
			GlyphSize: 13,
			Title:     title,
			Tooltip:   title + " (" + hint + ")",
			Disabled:  func() bool { return neighbor(by) == "" },
		}).Key(key).OnClick(selectRun)
	}
	ui.Show(func() bool { return len(v.runs.Get()) > 1 }, func() {
		step("run-older", "Older run", "J", ui.KeyJ, icons.ChevronLeft, 1)
		step("run-newer", "Newer run", "K", ui.KeyK, icons.ChevronRight, -1)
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
				Disabled: func() bool { return busy() || v.automationBlocked(row()) != "" },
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
	// Reset scroll and disclosures on a step, never on a poll of the same run.
	ui.DynamicOn(func() string {
		if !v.hasRun() {
			return ""
		}
		return v.currentRun().ID
	}, func(id string) {
		if id != "" {
			v.runDetails()
			return
		}
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(32), style.Gap(8)).Children(func() {
			v.fullRunNotice(true)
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
	ago := relativeTime()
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
				ui.Text(func() string {
					if r := run(); r.RunNumber <= 0 && r.ScheduledFor > 0 {
						return FormatTimestampFull(r.ScheduledFor)
					}
					return runTitle(run())
				}).Style(style.FontSize(theme.FontXL), style.FontWeight(style.Weight(theme.WeightSemibold)), tnum, style.TextColor(p.TextPrimary), style.SingleLine(true))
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
			ui.Text(func() string { return runMeta(row(), run(), names(), ago) }).
				Style(style.FontSize(theme.FontSM+0.5), tnum, style.TextColor(p.TextMuted))
		})

		if v.s.ArchivedRun != nil {
			ui.Text("This automation is no longer in the catalog. Its saved run is read-only.").Style(v.note)
		}
		ui.Show(func() bool { return run().Event != nil }, v.runEvent)
		delivery := ui.NewMemo(func() orcarpc.AutomationResultDelivery {
			r := run()
			if r.Status == "completed" {
				if r.Delivery != nil {
					return *r.Delivery
				}
				if replyNeedsAttention(&r) {
					state := "failed"
					if r.ErrorCode == "resultUnconfirmed" {
						state = "unconfirmed"
					}
					return orcarpc.AutomationResultDelivery{State: state, Detail: runErrorText(r)}
				}
			}
			return orcarpc.AutomationResultDelivery{}
		})
		ui.DynamicOn(delivery.Get, func(d orcarpc.AutomationResultDelivery) {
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
			uikit.Alert(title, p, uikit.AlertProps{Tone: tone, Description: func() string { return delivery.Get().Detail }})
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
		v.runSetupNotice(run)
		v.runFailureNotice()
		ui.Show(func() bool { return run().PrecheckResult != nil }, v.precheckSection)

		// 3. Output section
		ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
				ui.Text("Output").Style(v.heading)
				usage := func() string { return runUsageParts(run()) }
				ui.Show(func() bool { return usage() != "" }, func() { ui.Text(usage).Style(v.note, tnum) })
			})
			ui.Column().Style(v.card, style.MinHeight(180), style.Padding(16, 18), style.Gap(10)).Children(func() {
				v.fullRunNotice(false)
				ui.Show(func() bool { return run().OutputSnapshot != nil && run().OutputSnapshot.Truncated }, func() {
					ui.Text("Latest saved output · Truncated").Style(v.note)
				})
				v.runOutput()
			})
		})
	})
}

func runMeta(row HostAutomationRow, run orcarpc.AutomationRunItem, names placeNames, ago func(int64) string) string {
	trigger := "Scheduled"
	switch {
	case run.Rerun != nil:
		trigger = "Rerun"
	case run.Trigger == "webhook":
		trigger = "Webhook"
	case run.Trigger == "event":
		trigger = "Event"
		if event := run.Event; event != nil {
			switch event.Source {
			case "github":
				trigger = "GitHub"
			case "discord":
				trigger = "Discord"
			case "webhook":
				trigger = "Webhook"
			}
		}
	case run.Trigger == "manual":
		trigger = "Run now"
	}
	meta := []string{runTimeRange(run, ago)}
	if row.Automation.AgentID != "" {
		meta = append(meta, AgentDisplayName(row.Automation.AgentID))
	}
	meta = append(meta, trigger)
	if names.workspace != "" {
		meta = append(meta, names.workspace)
	} else if names.project != "" && names.project != "—" {
		meta = append(meta, names.project)
	}
	if row.MachineName != "" {
		meta = append(meta, row.MachineName)
	}
	if u := run.Usage; u != nil && u.Status == "known" {
		if u.EstimatedCostUSD != nil {
			meta = append(meta, FormatUSD(*u.EstimatedCostUSD)+" spent")
		}
		if tokens := usageTokens(u); tokens > 0 || u.TotalTokens != nil {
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
		if pc.StdoutTruncated || pc.StderrTruncated {
			code += " · Truncated"
		}
		output := ""
		if r := v.currentRun(); hasSavedOutput(r) || IsActiveRunStatus(r.Status) {
			output = pc.CombinedOutputTail()
		}
		return precheck{fmt.Sprintf("%s · %d ms", code, pc.DurationMS), pc.Command, output}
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
				ui.Text(func() string { return result.Get().output }).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary)).Selectable()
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
		r := run()
		if !hasSavedOutput(r) {
			return runFallbackOutput(r)
		}
		if v.selected.Get().Automation.Bot != nil && v.cb.OnOpenRunLink != nil && runWorkspace(r) != "" {
			return r.OutputSnapshot.Content
		}
		return orcarpc.PlainItemLinks(r.OutputSnapshot.Content)
	})
	ui.DynamicOn(func() outputKind {
		if strings.TrimSpace(content.Get()) != "" {
			if hasSavedOutput(run()) {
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
				Theme:              theme.MarkdownTheme,
				WrapCode:           true,
				PreserveLineBreaks: true,
				OnLink: func(link string) bool {
					workspace := runWorkspace(run())
					if v.cb.OnOpenRunLink == nil || workspace == "" || strings.HasPrefix(link, "#") {
						return false
					}
					v.cb.OnOpenRunLink(v.selected.Get().MachineID, workspace, link)
					return true
				},
			}).Style(style.Width(style.Fill))
		case outputText:
			ui.Text(content.Get).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary)).Selectable()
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
			ui.Show(func() bool {
				want := v.fullRunRead()
				return want.RunID == "" || v.s.fullRunPhase(want) == fullRunLoaded
			}, func() { ui.Text("No output.").Style(muted) })
		}
	})
}
