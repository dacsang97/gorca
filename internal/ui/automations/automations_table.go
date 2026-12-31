package automations

import (
	"fmt"
	"strings"
	"time"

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

const (
	targetWidth  = 174
	hostWidth    = 122
	nextRunWidth = 118
	actionsWidth = 30
)

func (v *view) automationsTable(rows *ui.Memo[[]catalogRow], focused func() bool) {
	s, p := v.s, v.p
	ui.Show(func() bool { return len(rows.Get()) == 0 }, v.noMatchingAutomations, func() {
		cols := automationColumns{
			target:  v.atLeast(760),
			host:    func() bool { return v.showHost.Get() && v.width.Get() >= 920 },
			next:    v.atLeast(530),
			mark:    v.atLeast(420),
			focused: focused,
			ago:     relativeTime(),
			lastWidth: func() float32 {
				if v.width.Get() < 530 {
					return 112
				}
				return 136
			},
		}
		v.table(func() {
			ui.Row().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Gap(6), style.Align(style.Center)).Children(func() {
				v.sortHeader("sort-col-name", "Name", "name")
				ui.Show(v.has(func() bool { return len(rows.Get()) < len(s.Rows) }), func() {
					ui.Text(func() string {
						s.Rev.Track()
						return fmt.Sprintf("%d of %d", len(rows.Get()), len(s.Rows))
					}).Style(v.note, tnum, style.MinWidth(0), ellipsis)
				})
			})
			ui.Show(cols.target, func() { v.columnHead(targetWidth, "Target") })
			ui.Show(cols.host, func() { v.columnHead(hostWidth, "Host") })
			head := func(width func() float32, key, label, field string) {
				ui.Row().Style(style.Width(width), style.NoShrink(true), style.Align(style.Center)).Children(func() {
					v.sortHeader(key, label, field)
				})
			}
			ui.Show(cols.next, func() { head(rx.Const(float32(nextRunWidth)), "sort-col-next", "Next run", "nextRun") })
			head(cols.lastWidth, "sort-col-last", "Last run", "lastRun")
			ui.Box().Style(style.Width(actionsWidth), style.NoShrink(true))
		}, func() {
			ui.ForStore(rows, func(r catalogRow) string { return r.row.Key() }, func(entry *ui.Store[catalogRow]) {
				ui.Show(func() bool { return entry.Get().count > 0 }, func() {
					ui.Text(func() string {
						r := entry.Get()
						return fmt.Sprintf("%s · %d", r.group.title(), r.count)
					}).Style(v.column, tnum, style.Padding(12, 10, 5, 10), style.TextColor(func() style.Color {
						if entry.Get().group == needsAttention {
							return p.Warning
						}
						return p.TextSecondary
					}))
				})
				v.automationRow(func() HostAutomationRow { return *entry.Get().row }, cols, func() string { return entry.Get().notice })
				theme.HDivider(p.Split)
			})
		})
	})
}

func (v *view) sortHeader(key, label, field string) {
	s, p := v.s, v.p
	active := v.has(func() bool { return s.SortBy == field || s.SortBy == "" && field == "lastRun" })
	sort := func() {
		if active() {
			s.SortAsc = !s.SortAsc
		} else {
			s.SortAsc = field != "lastRun"
		}
		s.SortBy = field
	}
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
	target, host, next, mark, focused func() bool
	lastWidth                         func() float32
	ago                               func(ms int64) string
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

func (v *view) automationRow(row func() HostAutomationRow, cols automationColumns, notice func() string) {
	p := v.p
	name := func() string { return row().Automation.Name }
	selected := func() bool {
		if !cols.focused() {
			return false
		}
		v.s.Rev.Track()
		return row().Key() == v.s.SelectedRowKey
	}
	open := func() { v.openDetail(row()) }
	line := ui.Row().Style(v.tableRowLook(58, 9), style.Cursor(style.CursorPointer), style.When(selected, style.Background(p.FillTertiary))).
		OnClick(open).PopoverMenu(func(m *ui.Menu) { v.rowActionMenu(m, row()) })
	ui.Watch(selected, func(on, _ bool) {
		if on {
			line.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
	})
	line.Children(func() {
		ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.ButtonBase().Key("open-detail").Label(name).Tooltip(func() string {
				a := row().Automation
				return a.Name + " · " + AgentDisplayName(a.AgentID) + "\n" + FormatAutomationTriggerHuman(a)
			}).OnClick(open).
				Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(10), style.Align(style.Center), style.Cursor(style.CursorPointer)).
				Children(func() {
					ui.Show(cols.mark, func() { v.automationMark(row) })
					ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Gap(2)).Children(func() {
						ui.Text(name).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(func() style.Color {
							if row().Automation.Enabled {
								return p.TextPrimary
							}
							return p.TextSecondary
						}), style.SingleLine(true), style.MinWidth(0), ellipsis)
						ui.Text(func() string {
							a := row().Automation
							schedule := FormatAutomationTriggerShort(a)
							if a.WorkspaceMode == "new_per_run" {
								schedule += " · Worktree per run"
							}
							return schedule
						}).Style(v.note, style.FontSize(theme.FontXS+0.5), ellipsis)
						ui.Show(func() bool { return notice() != "" }, func() {
							ui.Text(notice).Style(v.note, style.TextColor(p.Warning), ellipsis).Tooltip(notice)
						})
					})
				})
			ui.Show(rx.Not(cols.target), func() {
				ui.Box().Style(style.Width(style.Fill), style.PaddingLeft(func() float32 {
					if cols.mark() {
						return 38
					}
					return 0
				})).Children(func() { v.automationTarget(row, cols, true) })
			})
		})
		ui.Show(cols.target, func() {
			ui.Box().Style(style.Width(targetWidth), style.NoShrink(true)).Children(func() { v.automationTarget(row, cols, false) })
		})
		ui.Show(cols.host, func() {
			ui.Row().Style(style.Width(hostWidth), style.NoShrink(true), style.Gap(6), style.Align(style.Center)).Children(func() {
				hostIcon := icons.Desktop
				if ui.Untrack(row).MachineID != "" {
					hostIcon = icons.Server
				}
				ui.Icon(hostIcon).Style(style.Width(12), style.Height(12), style.TextColor(p.TextMuted), style.NoShrink(true))
				host := func() string { return row().MachineName }
				ui.Text(host).Style(v.value, style.Grow(1), style.MinWidth(0), ellipsis).Tooltip(host)
			})
		})
		ui.Show(cols.next, func() {
			ui.Column().Style(style.Width(nextRunWidth), style.NoShrink(true), style.Gap(2)).
				Tooltip(func() string { return v.nextRunTooltip(row()) }).Children(func() { v.nextRunCell(row, cols.ago) })
		})
		ui.Column().Style(style.Width(cols.lastWidth), style.NoShrink(true), style.Gap(3)).Children(func() {
			v.lastRunCell(row, cols.ago)
			ui.Show(rx.Not(cols.next), func() {
				ui.Text(func() string {
					if v.nextRunState(row()) == nextRunBlocked {
						return v.automationBlocked(row())
					}
					return compactNextRun(row(), cols.ago)
				}).Style(v.note, tnum, ellipsis).Tooltip(func() string { return v.nextRunTooltip(row()) })
			})
		})
		ui.Box().Style(style.Width(actionsWidth), style.NoShrink(true), style.Align(style.End)).Children(func() {
			uikit.ActionIcon(icons.MoreHorizontal, p, uikit.ActionIconProps{
				BoxSize:   28,
				GlyphSize: 15,
				TitleFunc: func() string { return "Automation actions for " + name() },
				Tooltip:   "Actions",
			}).Key("row-more").PopoverMenuButton(func(m *ui.Menu) { v.rowActionMenu(m, row()) })
		})
	})
}

func (v *view) automationMark(row func() HostAutomationRow) {
	p := v.p
	ui.Row().Style(style.Width(28), style.Height(28), style.Radius(theme.RadiusSM), style.NoShrink(true),
		style.Background(p.FillTertiary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle),
		style.Align(style.Center), style.Justify(style.Center)).Children(func() {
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
}

// The target is a sibling of the details button, never a nested action.
func (v *view) automationTarget(row func() HostAutomationRow, cols automationColumns, compact bool) {
	p := v.p
	name := ui.NewMemo(func() string { return v.targetName(row()) })
	action := func() string { return v.targetLabel(row()) }
	context := ui.NewMemo(func() string {
		r := row()
		var parts []string
		if r.Selector.Kind == "orphan" {
			parts = append(parts, "Orphaned")
		}
		if v.showHost.Get() && !cols.host() {
			parts = append(parts, r.MachineName)
		}
		if !compact {
			if r.Automation.Bot != nil {
				parts = append(parts, "Bot")
			} else if project, _ := ResolveRowProjectAndWorkspace(r, v.machines.Get()); project != name.Get() && project != "—" {
				parts = append(parts, project)
			} else if branch := r.Automation.BaseBranch; branch != nil && *branch != "" {
				parts = append(parts, *branch)
			}
		}
		return strings.Join(parts, " · ")
	})
	title := func() string {
		label := name.Get()
		if a := action(); a != "" {
			label = a + ": " + label
		}
		if detail := context.Get(); detail != "" {
			label += " · " + detail
		}
		return label
	}
	contents := func(link bool) {
		ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
			ui.Icon(func() *ui.SVG {
				if row().Automation.Bot != nil {
					return icons.Bot
				}
				return icons.Folder
			}).Style(style.Width(13), style.Height(13), style.NoShrink(true), style.TextColor(p.TextMuted))
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center)).Children(func() {
					text := ui.Text(func() string {
						if compact && context.Get() != "" {
							return context.Get() + " · " + name.Get()
						}
						return name.Get()
					}).Style(v.value, style.Shrink(1), style.MinWidth(0), ellipsis)
					if compact {
						text.Style(v.note)
					}
					if link {
						ui.Icon(icons.ExternalLink).Style(style.Width(10), style.Height(10), style.TextColor(p.TextMuted), style.NoShrink(true))
					}
				})
				if !compact {
					ui.Show(func() bool { return context.Get() != "" }, func() {
						ui.Text(context.Get).Style(v.note, ellipsis, style.When(func() bool { return row().Selector.Kind == "orphan" }, style.TextColor(p.Warning)))
					})
				}
			})
		})
	}
	ui.Show(func() bool { return action() != "" }, func() {
		lit := style.Background(p.FillSecondary)
		ui.ButtonBase().Key("open-auto-target").Label(title).Tooltip(title).OnClick(func() { v.openTarget(row()) }).
			Style(style.Width(style.Fill), style.MinHeight(20), style.Radius(theme.RadiusXS), style.Cursor(style.CursorPointer),
				style.Hover(lit), style.Focused(lit)).Children(func() { contents(true) })
	}, func() {
		ui.Box().Style(style.Width(style.Fill)).Tooltip(title).Children(func() { contents(false) })
	})
}

type nextRunKind int

const (
	nextRunPaused nextRunKind = iota
	nextRunEvent
	nextRunKnown
	nextRunUnknown
	nextRunBlocked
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

func (v *view) nextRunTooltip(r HostAutomationRow) string {
	if v.nextRunState(r) == nextRunBlocked {
		return firstNonEmptyStr(r.Selector.Issue, v.automationBlocked(r))
	}
	return nextRunTitle(r)
}

func nextRunTitle(r HostAutomationRow) string {
	switch nextRun(r) {
	case nextRunPaused:
		return "Paused · " + FormatAutomationTriggerHuman(r.Automation)
	case nextRunEvent:
		return FormatAutomationTriggerShort(r.Automation)
	case nextRunKnown:
		return "Next run: " + FormatTimestampFull(r.Automation.NextRunAt) + " (local time)"
	default:
		return "Next run time not available"
	}
}

func nextRunWhen(at int64, ago func(int64) string) string {
	label := ago(at)
	if at <= time.Now().UnixMilli() {
		return "Due"
	}
	return label
}

func compactNextRun(r HostAutomationRow, ago func(int64) string) string {
	switch nextRun(r) {
	case nextRunPaused:
		return "Paused"
	case nextRunEvent:
		return automationNextRunEventLabel(r.Automation)
	case nextRunKnown:
		return "Next: " + nextRunWhen(r.Automation.NextRunAt, ago)
	default:
		return "Next: Unknown"
	}
}

func (v *view) nextRunCell(row func() HostAutomationRow, ago func(int64) string) {
	p := v.p
	at := func() int64 { return row().Automation.NextRunAt }
	ui.DynamicOn(func() nextRunKind { return v.nextRunState(row()) }, func(kind nextRunKind) {
		switch kind {
		case nextRunBlocked:
			ui.Text(func() string { return v.automationBlocked(row()) }).Style(v.value, style.TextColor(p.Warning), ellipsis)
		case nextRunPaused:
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(theme.RadiusPill), style.BorderWidth(1.25), style.BorderColor(p.TextMuted), style.NoShrink(true))
				ui.Text("Paused").Style(v.value, style.TextColor(p.TextMuted))
			})
		case nextRunEvent:
			ui.Text(func() string { return automationNextRunEventLabel(row().Automation) }).Style(v.value, style.TextColor(p.TextPrimary))
			ui.Text("Event trigger").Style(v.note)
		case nextRunKnown:
			when := ui.NewMemo(func() string { return nextRunWhen(at(), ago) })
			ui.Text(when.Get).Style(v.value, tnum, style.TextColor(p.TextPrimary), ellipsis)
			ui.Text(func() string {
				stamp := FormatTimestampCompact(at())
				if stamp == when.Get() {
					return "Local time"
				}
				return stamp
			}).Style(v.note, tnum)
		default:
			ui.Text("Unknown").Style(v.value, style.TextColor(p.TextMuted))
		}
	})
}

func (v *view) lastRunCell(row func() HostAutomationRow, ago func(int64) string) {
	p := v.p
	run := latestRun(row)
	at := func() int64 { r := row(); return lastRunTime(&r) }
	content := func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Show(func() bool { return run().Status != "" }, func() { v.runOutcome(run) }, func() {
					ui.Box().Style(style.Width(6), style.Height(6), style.Radius(theme.RadiusPill), style.Background(p.BorderStrong), style.NoShrink(true))
					ui.Text(func() string {
						r := row()
						if neverRan(&r) {
							return "Never ran"
						}
						return "Unknown"
					}).Style(v.value, style.TextColor(p.TextMuted))
				})
			})
			ui.Show(func() bool { return at() > 0 }, func() {
				ui.Text(func() string {
					when := ago(at())
					if number := run().RunNumber; number > 0 {
						return fmt.Sprintf("#%d · %s", number, when)
					}
					return when
				}).Style(v.note, tnum, ellipsis)
			})
		})
	}
	ui.Show(func() bool { return run().ID != "" }, func() {
		lit := style.Background(p.FillSecondary)
		ui.ButtonBase().Key("open-latest-run").Label(func() string { return "Inspect latest run of " + row().Automation.Name }).
			Tooltip(func() string { return "Inspect " + runTitle(run()) + " · " + FormatTimestampFull(at()) }).
			Style(style.Width(style.Fill), style.Radius(theme.RadiusXS), style.Cursor(style.CursorPointer), style.Hover(lit), style.Focused(lit)).
			OnClick(func() {
				r := row()
				v.change(func() { v.s.OpenRun(r.Key(), run().ID) })
				v.notifySelected(r)
			}).Children(content)
	}, content)
}
