package automations

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// tableRowLook is a row of either table, tinted under the pointer.
func (v *view) tableRowLook(minHeight, padY float32) style.Attr {
	return style.Of(style.Width(style.Fill), style.MinHeight(minHeight), style.Padding(padY, 10), style.Gap(12), style.Align(style.Center),
		style.Radius(theme.RadiusSM), style.Hover(style.Background(v.p.FillTertiary)), theme.ButtonTransition)
}

// table lays out a scrolling table: its header cells, then its rows.
func (v *view) table(header, rows func()) {
	ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Padding(12, 0, 28, 0), style.PaddingX(v.gutter)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(1200)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Height(32), style.PaddingX(10), style.Gap(12), style.Align(style.Center)).Children(header)
				theme.HDivider(v.p.BorderSubtle)
				rows()
			})
		})
	})
}

func (v *view) columnHead(width float32, label string) {
	ui.Box().Style(style.Width(width), style.NoShrink(true)).Children(func() { ui.Text(label).Style(v.column) })
}

func (v *view) automationsTable() {
	s, p := v.s, v.p
	rows := rx.DeriveDeep(s.FilteredRows, &s.Rev)
	ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(32), style.Gap(10)).Children(func() {
			ui.Text("No automations match the current filters").Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary))
			ui.Text("Adjust your search query or clear active filters to see all scheduled automations.").
				Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted))
			uikit.Button("Clear filters", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
				Key("clear-auto-filters").OnClick(v.clearSearchAndFilters)
		})
	}, func() {
		cols := automationColumns{
			project: v.atLeast(660),
			host:    func() bool { return v.showHost.Get() && v.width.Get() >= 780 },
			next:    v.atLeast(540),
			ago:     relativeTime(),
		}
		v.table(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(180), style.Align(style.Center)).Children(func() {
				v.sortHeader("sort-col-name", "Name", func() bool { return s.SortBy == "name" }, func() {
					if s.SortBy == "name" {
						s.SortAsc = !s.SortAsc
					} else {
						s.SortBy, s.SortAsc = "name", true
					}
				})
			})
			ui.Show(cols.project, func() { v.columnHead(164, "Project") })
			ui.Show(cols.host, func() { v.columnHead(132, "Host") })
			ui.Show(cols.next, func() { v.columnHead(128, "Next run") })
			ui.Row().Style(style.Width(148), style.NoShrink(true), style.Align(style.Center)).Children(func() {
				v.sortHeader("sort-col-last", "Last run", func() bool { return s.SortBy != "name" }, func() {
					if s.SortBy == "lastRun" || s.SortBy == "" {
						s.SortAsc = !s.SortAsc
					} else {
						s.SortBy, s.SortAsc = "lastRun", false
					}
				})
			})
			ui.Box().Style(style.Width(32), style.NoShrink(true))
		}, func() {
			ui.ForStore(rows, HostAutomationRow.Key, func(row *ui.Store[HostAutomationRow]) {
				v.automationRow(row.Get, cols)
				theme.HDivider(p.Split)
			})
		})
	})
}

func (v *view) sortHeader(key, label string, is func() bool, sort func()) {
	p := v.p
	active := v.has(is)
	lit := style.Of(style.Background(p.FillTertiary), style.TextColor(p.TextPrimary))
	ui.ButtonBase().Key(key).Label("Sort by "+label).OnClick(func() { v.change(sort) }).
		Style(style.Height(24), style.PaddingX(4), style.MarginLeft(-4), style.Radius(theme.RadiusXS), style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer),
			style.TextColor(p.TextMuted), style.When(active, style.TextColor(p.TextSecondary)), style.Hover(lit), style.Focused(lit)).
		Children(func() {
			ui.Text(label).Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightMedium)), style.SingleLine(true))
			ui.Show(active, func() {
				ui.Icon(func() *ui.SVG {
					v.s.Rev.Track()
					if v.s.SortAsc {
						return icons.ArrowUp
					}
					return icons.ArrowDown
				}).Style(style.Width(11), style.Height(11), style.NoShrink(true))
			})
		})
}

// automationColumns are the columns the table's width has room for, and the
// clock its rows share.
type automationColumns struct {
	project, host, next func() bool
	ago                 func(ms int64) string
}

// placeNames are the project and workspace a row names.
type placeNames struct{ project, workspace string }

func (v *view) placeNames(row func() HostAutomationRow) *ui.Memo[placeNames] {
	return ui.NewMemo(func() placeNames {
		project, workspace := ResolveRowProjectAndWorkspace(row(), v.machines.Get())
		return placeNames{project, workspace}
	})
}

// ownWorkspace tells whether the row names a workspace apart from its project.
func ownWorkspace(row HostAutomationRow, names placeNames) bool {
	return names.workspace != "" && names.workspace != names.project && row.Automation.WorkspaceMode != "new_per_run"
}

func (v *view) automationRow(row func() HostAutomationRow, cols automationColumns) {
	p := v.p
	auto := func(read func(row HostAutomationRow) string) func() string {
		return func() string { return read(row()) }
	}
	name := auto(func(r HostAutomationRow) string { return r.Automation.Name })
	names := v.placeNames(row)

	ui.Row().Style(v.tableRowLook(54, 8)).PopoverMenu(func(m *ui.Menu) { v.rowActionMenu(m, row()) }).Children(func() {
		// The main cells open Automation Detail.
		ui.ButtonBase().Key("open-detail").Label(name).OnClick(func() { v.openDetail(row()) }).
			Style(style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.Cursor(style.CursorPointer)).
			Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
					// 1. Name + Agent mark + compact schedule subtitle
					ui.Row().Style(style.Grow(1), style.MinWidth(160), style.Gap(10), style.Align(style.Center)).Children(func() {
						ui.Row().Style(style.Width(28), style.Height(28), style.Radius(theme.RadiusSM), style.NoShrink(true), style.Background(p.FillTertiary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
							type mark struct {
								agent   string
								enabled bool
							}
							ui.DynamicOn(func() mark { a := row().Automation; return mark{a.AgentID, a.Enabled} }, func(m mark) {
								opacity := float32(1)
								if !m.enabled {
									opacity = 0.55
								}
								icons.RenderAgentWithOpacity(m.agent, 15, p.TextSecondary, opacity)
							})
						})
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Text(name).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(func() style.Color {
									if row().Automation.Enabled {
										return p.TextPrimary
									}
									return p.TextSecondary
								}), style.SingleLine(true), style.Shrink(1), style.MinWidth(0), ellipsis)
								ui.Show(func() bool { return row().Selector.Kind == "orphan" }, func() {
									uikit.Tag("Orphaned", p, uikit.TagProps{Tone: uikit.ToneWarning})
								})
							})
							ui.Text(auto(func(r HostAutomationRow) string {
								sched := FormatAutomationTriggerShort(r.Automation)
								if r.Automation.WorkspaceMode == "new_per_run" {
									sched += " · Worktree per run"
								}
								return sched
							})).Style(v.note, style.FontSize(theme.FontXS+0.5), ellipsis)
						})
					})

					// 2. Project / Workspace
					ui.Show(cols.project, func() {
						ui.Column().Style(style.Width(164), style.NoShrink(true), style.Gap(1), style.MinWidth(0)).Children(func() {
							ui.Text(func() string { return names.Get().project }).Style(v.value, ellipsis)
							ui.Show(func() bool { return ownWorkspace(row(), names.Get()) }, func() {
								ui.Text(func() string { return names.Get().workspace }).Style(v.note, ellipsis)
							})
						})
					})

					// 3. Host (multi-host only)
					ui.Show(cols.host, func() {
						ui.Row().Style(style.Width(132), style.NoShrink(true), style.Gap(6), style.Align(style.Center), style.MinWidth(0)).Children(func() {
							// A row's key holds its machine, so its icon never changes.
							hostIcon := icons.Desktop
							if ui.Untrack(row).MachineID != "" {
								hostIcon = icons.Server
							}
							ui.Icon(hostIcon).Style(style.Width(12), style.Height(12), style.TextColor(p.TextMuted), style.NoShrink(true))
							ui.Text(auto(func(r HostAutomationRow) string { return r.MachineName })).Style(v.value, style.Grow(1), style.MinWidth(0), ellipsis)
						})
					})

					// 4. Next run
					ui.Show(cols.next, func() {
						ui.Column().Style(style.Width(128), style.NoShrink(true), style.Gap(2)).Children(func() { v.nextRunCell(row, cols.ago) })
					})

					// 5. Last run status + relative time
					ui.Column().Style(style.Width(148), style.NoShrink(true), style.Gap(2)).Children(func() { v.lastRunCell(row, cols.ago) })
				})
			})

		// 6. Trailing ⋯ action menu
		ui.Box().Style(style.Width(32), style.NoShrink(true), style.Align(style.End)).Children(func() {
			uikit.ActionIcon(icons.MoreHorizontal, p, uikit.ActionIconProps{
				BoxSize:   26,
				GlyphSize: 14,
				TitleFunc: func() string { return "Automation actions for " + name() },
				Tooltip:   "Actions",
			}).Key("row-more").PopoverMenuButton(func(m *ui.Menu) { v.rowActionMenu(m, row()) })
		})
	})
}

type nextRunKind int

const (
	nextRunPaused nextRunKind = iota
	nextRunEvent
	nextRunKnown
	nextRunUnknown
)

func nextRun(row HostAutomationRow) nextRunKind {
	switch {
	case !row.Automation.Enabled:
		return nextRunPaused
	case IsEventOnlyAutomation(row.Automation):
		return nextRunEvent
	case row.Automation.NextRunAt > 0 && row.Automation.NextRunAt < eventOnlySentinelMS:
		return nextRunKnown
	default:
		return nextRunUnknown
	}
}

func (v *view) nextRunCell(row func() HostAutomationRow, ago func(int64) string) {
	p := v.p
	at := func() int64 { return row().Automation.NextRunAt }
	ui.DynamicOn(func() nextRunKind { return nextRun(row()) }, func(kind nextRunKind) {
		switch kind {
		case nextRunPaused:
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(theme.RadiusPill), style.BorderWidth(1.25), style.BorderColor(p.TextMuted), style.NoShrink(true))
				ui.Text("Paused").Style(v.value, style.TextColor(p.TextMuted))
			})
		case nextRunEvent:
			ui.Text(func() string { return automationNextRunEventLabel(row().Automation) }).Style(v.value, style.TextColor(p.TextPrimary))
			ui.Text("Event trigger").Style(v.note)
		case nextRunKnown:
			ui.Text(func() string { return ago(at()) }).Style(v.value, tnum, style.TextColor(p.TextPrimary))
			ui.Text(func() string { return FormatTimestampCompact(at()) }).Style(v.note, tnum)
		default:
			ui.Text("Scheduled").Style(v.value, style.TextColor(p.TextMuted))
		}
	})
}

func (v *view) lastRunCell(row func() HostAutomationRow, ago func(int64) string) {
	p := v.p
	ui.Show(func() bool { return row().LatestRun == nil }, func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Box().Style(style.Width(6), style.Height(6), style.Radius(theme.RadiusPill), style.Background(p.BorderStrong), style.NoShrink(true))
			ui.Text("Never ran").Style(v.value, style.TextColor(p.TextMuted))
		})
	}, func() {
		run := latestRun(row)
		ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() { v.runOutcome(run) })
		ui.Show(func() bool { return run().CreatedAt > 0 }, func() {
			ui.Text(func() string {
				r := run()
				if r.RunNumber > 0 {
					return fmt.Sprintf("#%d · %s", r.RunNumber, ago(r.CreatedAt))
				}
				return ago(r.CreatedAt)
			}).Style(v.note, tnum)
		})
	})
}
