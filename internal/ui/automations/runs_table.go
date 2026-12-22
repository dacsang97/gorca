package automations

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (v *view) runsDashboard() {
	s, p := v.s, v.p
	entries := rx.DeriveDeep(s.FilteredRunEntries, &s.Rev)
	ui.Show(func() bool { return len(entries.Get()) == 0 }, func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(32), style.Gap(10)).Children(func() {
			ui.Text("No automation runs recorded yet").Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary))
			ui.Text("Scheduled ticks and manual Run Now executions appear here with live output and token spend.").
				Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.MaxWidth(420), style.TextAlign(style.Center))
			filtering := v.filtering()
			ui.Show(func() bool { return filtering() || s.SearchQuery.Get() != "" }, func() {
				uikit.Button("Clear filters", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
					Key("clear-runs-filters").OnClick(v.clearSearchAndFilters)
			})
		})
	}, func() {
		cols := runColumns{
			workspace: v.atLeast(700),
			host:      func() bool { return v.showHost.Get() && v.width.Get() >= 820 },
			spend:     v.atLeast(580),
		}
		v.table(func() {
			v.columnHead(136, "Run")
			ui.Box().Style(style.Grow(1), style.MinWidth(160)).Children(func() { ui.Text("Automation").Style(v.column) })
			v.columnHead(132, "Result")
			ui.Show(cols.workspace, func() { v.columnHead(156, "Workspace") })
			ui.Show(cols.host, func() { v.columnHead(128, "Host") })
			ui.Show(cols.spend, func() {
				ui.Row().Style(style.Width(96), style.NoShrink(true), style.Justify(style.End)).Children(func() { ui.Text("Est. spend").Style(v.column) })
			})
			ui.Box().Style(style.Width(88), style.NoShrink(true))
		}, func() {
			ui.ForStore(entries, func(e CrossHostRunEntry) string { return e.Row.Key() + "-" + e.Run.ID }, func(entry *ui.Store[CrossHostRunEntry]) {
				v.runRow(entry.Get, cols)
				theme.HDivider(p.Split)
			})
		})
	})
}

// runColumns are the columns the runs table's width has room for.
type runColumns struct{ workspace, host, spend func() bool }

func (v *view) runRow(entry func() CrossHostRunEntry, cols runColumns) {
	p := v.p
	row := func() HostAutomationRow { return entry().Row }
	run := func() orcarpc.AutomationRunItem { return entry().Run }

	ui.Row().Style(v.tableRowLook(48, 7)).PopoverMenu(func(m *ui.Menu) { v.runActionMenu(m, row(), run()) }).Children(func() {
		ui.ButtonBase().Key("runs-row").Label(func() string { return fmt.Sprintf("%s Run %d", row().Automation.Name, run().RunNumber) }).
			OnClick(func() { v.change(func() { v.s.OpenRun(row().Key(), run().ID) }) }).
			Style(style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.Cursor(style.CursorPointer)).
			Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
					// Run # + time
					ui.Column().Style(style.Width(136), style.NoShrink(true), style.Gap(2)).Children(func() {
						ui.Text(func() string {
							r, number, trigger := run(), "Run", "Scheduled"
							if r.RunNumber > 0 {
								number = fmt.Sprintf("#%d", r.RunNumber)
							}
							if r.Trigger == "manual" {
								trigger = "Manual"
							}
							return number + " · " + trigger
						}).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), tnum, style.TextColor(p.TextPrimary), style.SingleLine(true))
						ui.Text(func() string {
							r := run()
							stamp := FormatTimestampCompact(runListedAt(r))
							if r.OccurrenceCount > 1 {
								stamp = fmt.Sprintf("%d times · %s", r.OccurrenceCount, stamp)
							}
							return stamp
						}).Style(v.note, tnum)
					})

					// Automation + agent icon
					ui.Row().Style(style.Grow(1), style.MinWidth(160), style.Gap(8), style.Align(style.Center)).Children(func() {
						v.agentMark(row, 14, p.TextSecondary)
						ui.Text(func() string { return row().Automation.Name }).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Grow(1), style.MinWidth(0), ellipsis)
					})

					// Result
					ui.Row().Style(style.Width(132), style.NoShrink(true), style.Gap(6), style.Align(style.Center)).Children(func() { v.runOutcome(run) })

					// Workspace
					ui.Show(cols.workspace, func() {
						names := v.placeNames(row)
						ui.Box().Style(style.Width(156), style.NoShrink(true), style.MinWidth(0)).Children(func() {
							ui.Text(func() string {
								if name := run().WorkspaceDisplayName; name != nil && *name != "" {
									return *name
								}
								if n := names.Get(); n.workspace != "" {
									return n.workspace
								}
								return names.Get().project
							}).Style(v.value, ellipsis)
						})
					})

					// Host
					ui.Show(cols.host, func() {
						ui.Box().Style(style.Width(128), style.NoShrink(true), style.MinWidth(0)).Children(func() {
							ui.Text(func() string { return row().MachineName }).Style(v.value, ellipsis)
						})
					})

					// Est. spend (right-aligned tabular-nums)
					ui.Show(cols.spend, func() {
						ui.Row().Style(style.Width(96), style.NoShrink(true), style.Justify(style.End)).Children(func() {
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

		ui.Row().Style(style.Width(88), style.NoShrink(true), style.Justify(style.End), style.Align(style.Center)).Children(func() {
			ui.Show(func() bool { return CanOpenRunSession(run()) }, func() {
				uikit.Button(func() string { return RunSessionActionLabel(run(), true) }, p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					Size:         theme.SizeSM,
					TrailingIcon: icons.ExternalLink,
				}).Key("runs-resume").OnClick(func() { v.openSession(row(), run()) })
			})
		})
	})
}

func (v *view) agentMark(row func() HostAutomationRow, size float32, tint style.Color) {
	ui.DynamicOn(func() string { return row().Automation.AgentID }, func(agent string) { icons.RenderAgent(agent, size, tint) })
}
