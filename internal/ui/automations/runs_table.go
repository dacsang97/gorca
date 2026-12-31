package automations

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func runCursor(e CrossHostRunEntry) RunKey {
	return RunKey{MachineID: e.Row.MachineID, AutomationID: e.Row.Automation.ID, RunID: e.Run.ID}
}

func (v *view) runsDashboard(entries *ui.Memo[[]CrossHostRunEntry], selected func(CrossHostRunEntry) bool) {
	s, p := v.s, v.p
	status := v.historyStatus()
	v.historyNotice(status)
	ui.Show(func() bool { return len(entries.Get()) > 0 }, func() {
		v.historySummary(entries, status)
		cols := runColumns{
			separateRun: v.atLeast(560),
			spend:       v.atLeast(672),
			host:        func() bool { return v.showHost.Get() && v.width.Get() >= 812 },
			workspace:   func() bool { return v.width.Get() >= 988 || !v.showHost.Get() && v.width.Get() >= 852 },
			wideActions: v.atLeast(610),
		}
		ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
			v.table(func() {
				ui.Show(cols.separateRun, func() { v.columnHead(148, "Run") })
				ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() { ui.Text("Automation").Style(v.column) })
				v.columnHead(104, "Result")
				ui.Show(cols.workspace, func() { v.columnHead(144, "Target") })
				ui.Show(cols.host, func() { v.columnHead(116, "Host") })
				ui.Show(cols.spend, func() {
					ui.Row().Style(style.Width(80), style.NoShrink(true), style.Justify(style.End)).Children(func() { ui.Text("Est. spend").Style(v.column) })
				})
				ui.Box().Style(style.Width(cols.actionWidth), style.NoShrink(true))
			}, func() {
				ui.ForStore(entries, func(e CrossHostRunEntry) string { return e.Row.Key() + "\x00" + e.Run.ID }, func(entry *ui.Store[CrossHostRunEntry]) {
					v.runRow(entry.Get, cols, func() bool { return selected(entry.Get()) })
					theme.HDivider(p.Split)
				})
				v.historyControls(status)
			})
		})
	}, func() {
		filtered := v.filtering()
		searching := func() bool { return filtered() || strings.TrimSpace(s.SearchQuery.Get()) != "" }
		ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(8)).Children(func() {
			ui.Show(func() bool { return !status.Get().loading }, func() {
				ui.Text(func() string {
					switch {
					case status.Get().failure != "":
						return "Run history is incomplete"
					case searching():
						return "No matching runs"
					case status.Get().more:
						return "No runs on this page"
					default:
						return "No runs yet"
					}
				}).Style(v.heading)
				ui.Show(searching, func() {
					uikit.Button("Clear filters", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
						Key("clear-runs-filters").OnClick(v.clearSearchAndFilters)
				}, func() {
					ui.Show(func() bool { return status.Get().failure == "" && !status.Get().more }, func() {
						ui.Text("Scheduled, manual and event runs will appear here.").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.TextAlign(style.Center))
					})
				})
			})
			v.historyControls(status)
		})
	})
}

type runColumns struct{ separateRun, workspace, host, spend, wideActions func() bool }

func (cols runColumns) actionWidth() float32 {
	if cols.wideActions() {
		return 112
	}
	return 58
}

func historyRunLabel(r orcarpc.AutomationRunItem) string {
	trigger := "Scheduled"
	switch r.Trigger {
	case "manual":
		trigger = "Manual"
		if r.Rerun != nil {
			trigger = "Rerun"
		}
	case "", "scheduled", "schedule":
	case "webhook":
		trigger = "Webhook"
	default:
		trigger = "Event"
	}
	if r.RunNumber > 0 {
		return fmt.Sprintf("#%d · %s", r.RunNumber, trigger)
	}
	return trigger
}

func historyRunTime(r orcarpc.AutomationRunItem) string {
	stamp := FormatTimestampCompact(runListedAt(r))
	if r.OccurrenceCount > 1 {
		return fmt.Sprintf("%d times · %s", r.OccurrenceCount, stamp)
	}
	return stamp
}

func (v *view) runRow(entry func() CrossHostRunEntry, cols runColumns, selected func() bool) {
	p := v.p
	row := func() HostAutomationRow { return entry().Row }
	run := func() orcarpc.AutomationRunItem { return entry().Run }
	menu := func(m *ui.Menu) { v.runActionMenu(m, row(), run()) }
	name := func() string { return row().Automation.Name }
	stamp := func() string { return historyRunTime(run()) }
	meta := func() string {
		var parts []string
		if !cols.separateRun() {
			parts = append(parts, historyRunLabel(run()), stamp())
		}
		if v.showHost.Get() && !cols.host() {
			parts = append(parts, row().MachineName)
		}
		if title := strings.TrimSpace(run().Title); title != "" && title != name() {
			parts = append(parts, title)
		}
		return strings.Join(parts, " · ")
	}
	line := ui.Row().Style(v.tableRowLook(50, 5), style.When(selected, style.Background(p.FillTertiary))).PopoverMenu(menu)
	ui.Watch(selected, func(on, _ bool) {
		if on {
			line.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
	})
	line.Children(func() {
		ui.ButtonBase().Key("runs-row").Label(func() string { return fmt.Sprintf("%s Run %d", name(), run().RunNumber) }).
			OnClick(func() { v.change(func() { v.s.OpenRun(row().Key(), run().ID) }) }).
			Style(style.Grow(1), style.MinWidth(0), style.MinHeight(40), style.Align(style.Center), style.Cursor(style.CursorPointer), style.Radius(theme.RadiusSM), style.Focused(style.Background(p.FillTertiary))).
			Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
					ui.Show(cols.separateRun, func() {
						ui.Column().Style(style.Width(148), style.NoShrink(true), style.Gap(2)).Children(func() {
							ui.Text(func() string { return historyRunLabel(run()) }).Style(v.value, tnum, style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), ellipsis)
							ui.Text(stamp).Style(v.note, tnum, ellipsis).Tooltip(func() string { return FormatTimestampFull(runListedAt(run())) })
						})
					})
					ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(8), style.Align(style.Center)).Children(func() {
						v.agentMark(row, 15, p.TextSecondary)
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Text(name).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary), style.SingleLine(true), ellipsis).Tooltip(name)
							ui.Show(func() bool { return meta() != "" }, func() { ui.Text(meta).Style(v.note, tnum, ellipsis).Tooltip(meta) })
						})
					})
					ui.Row().Style(style.Width(104), style.NoShrink(true), style.Gap(6), style.Align(style.Center)).Children(func() { v.runOutcome(run) })
					ui.Show(cols.workspace, func() {
						target := func() string {
							if label := run().WorkspaceDisplayName; label != nil && *label != "" {
								return *label
							}
							return v.targetName(row())
						}
						ui.Box().Style(style.Width(144), style.NoShrink(true), style.MinWidth(0)).Children(func() { ui.Text(target).Style(v.value, ellipsis).Tooltip(target) })
					})
					ui.Show(cols.host, func() {
						host := func() string { return row().MachineName }
						ui.Box().Style(style.Width(116), style.NoShrink(true), style.MinWidth(0)).Children(func() { ui.Text(host).Style(v.value, ellipsis).Tooltip(host) })
					})
					ui.Show(cols.spend, func() {
						ui.Row().Style(style.Width(80), style.NoShrink(true), style.Justify(style.End)).Children(func() {
							ui.Text(func() string {
								if u := run().Usage; u != nil && u.EstimatedCostUSD != nil {
									return FormatUSD(*u.EstimatedCostUSD)
								}
								return "—"
							}).Style(v.value, tnum)
						})
					})
				})
			})
		ui.Row().Style(style.Width(cols.actionWidth), style.NoShrink(true), style.Justify(style.End), style.Align(style.Center), style.Gap(4)).Children(func() {
			ui.Show(func() bool { return CanOpenRunSession(run()) }, func() {
				open := func() { v.openSession(row(), run()) }
				ui.Show(cols.wideActions, func() {
					uikit.Button(func() string { return RunSessionActionLabel(run(), true) }, p, uikit.ButtonProps{
						Variant: uikit.BtnDefault, Size: theme.SizeSM, TrailingIcon: icons.ExternalLink,
					}).Key("runs-resume").OnClick(open)
				}, func() {
					uikit.ActionIcon(icons.ExternalLink, p, uikit.ActionIconProps{BoxSize: 26, GlyphSize: 13, TitleFunc: func() string { return RunSessionActionLabel(run(), false) }}).
						Key("runs-open").OnClick(open)
				})
			})
			uikit.ActionIcon(icons.MoreHorizontal, p, uikit.ActionIconProps{BoxSize: 26, GlyphSize: 14, TitleFunc: func() string { return "Actions for " + name() + " · " + runTitle(run()) }}).
				Key("runs-menu").PopoverMenuButton(menu)
		})
	})
}

func (v *view) agentMark(row func() HostAutomationRow, size float32, tint style.Color) {
	ui.DynamicOn(func() string { return row().Automation.AgentID }, func(agent string) { icons.RenderAgent(agent, size, tint) })
}
