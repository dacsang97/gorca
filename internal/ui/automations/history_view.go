package automations

import (
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Follow the visible feeds, not their contents. Searching, navigating between
// sibling runs and paging must not restart the read of the newest page.
func (v *view) watchHistory() {
	if v.cb.OnLoadRuns == nil {
		return
	}
	ui.Watch(func() string {
		v.s.Rev.Track()
		var key strings.Builder
		for _, scope := range v.s.HistoryScopes() {
			key.WriteString(scope.MachineID)
			key.WriteByte(0)
			key.WriteString(scope.AutomationID)
			key.WriteByte(0)
		}
		return key.String()
	}, func(key, _ string) {
		if key != "" {
			v.cb.OnLoadRuns()
		}
	})
}

type historyStatus struct {
	loading, more bool
	failure       string
}

func (v *view) historyStatus() *ui.Memo[historyStatus] {
	return rx.Derive(func() historyStatus {
		var status historyStatus
		var failures []string
		for _, scope := range v.s.HistoryScopes() {
			p := v.s.history[scope]
			if p == nil {
				continue
			}
			// Refreshing a populated feed is silent. Keep other hosts usable
			// while an unavailable host is waiting for a retry.
			if p.pending != nil && (!p.loaded || p.pending.Cursor != "") {
				status.loading = true
			}
			if p.failure != "" {
				failures = append(failures, lookupMachineName(v.machines.Get(), scope.MachineID)+": "+p.failure)
			} else if p.next != "" {
				status.more = true
			}
		}
		status.failure = strings.Join(failures, "\n")
		return status
	}, &v.s.Rev)
}

func (v *view) requestOlderRuns(retry bool) {
	for _, scope := range v.s.HistoryScopes() {
		p := v.s.history[scope]
		if p == nil || (p.failure != "") != retry || !retry && p.next == "" {
			continue
		}
		if scope.AutomationID == "" {
			v.cb.OnLoadMore(HostAutomationRow{MachineID: scope.MachineID})
		} else if row := v.s.FindRow(RowKey(scope.MachineID, scope.AutomationID)); row != nil {
			v.cb.OnLoadMore(*row)
		}
	}
}

func (v *view) historyNotice(status *ui.Memo[historyStatus]) {
	ui.Show(func() bool { return status.Get().failure != "" }, func() {
		ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.PaddingX(v.gutter), style.PaddingY(6)).Children(func() {
			v.historyWarning(status)
		})
	})
}

func (v *view) historyWarning(status *ui.Memo[historyStatus]) {
	uikit.Alert("Couldn’t load run history", v.p, uikit.AlertProps{
		Tone:        uikit.ToneWarning,
		Description: func() string { return status.Get().failure },
		Actions: func() {
			if v.cb.OnLoadMore != nil {
				uikit.Button("Retry", v.p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
					Key("retry-history").OnClick(func() { v.requestOlderRuns(true) })
			}
		},
	})
}

func (v *view) historyControls(status *ui.Memo[historyStatus]) {
	ui.Show(func() bool { return status.Get().loading || status.Get().more && v.cb.OnLoadMore != nil }, func() {
		ui.Row().Style(style.Width(style.Fill), style.PaddingY(12), style.Gap(7), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Show(func() bool { return status.Get().loading }, func() {
				uikit.Spinner(13, v.p.TextMuted)
				ui.Text("Loading runs…").Style(v.value)
			}, func() {
				uikit.Button("Load more runs", v.p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
					Key("load-more-runs").OnClick(func() { v.requestOlderRuns(false) })
			})
		})
	})
}

// The dashboard summarizes the visible results. A partial history must not
// look like an authoritative zero while another host or page is outstanding.
func (v *view) historySummary(entries *ui.Memo[[]CrossHostRunEntry], status *ui.Memo[historyStatus]) {
	p := v.p
	now := ui.NewSignal(time.Now().UnixMilli())
	c := ui.Current()
	var cancel func()
	var tick func()
	tick = func() {
		cancel = c.After(time.Minute, func() {
			now.Set(time.Now().UnixMilli())
			tick()
		})
	}
	tick()
	ui.OnCleanup(func() { cancel() })
	counts := ui.NewMemo(func() [4]int {
		var totals [4]int
		day := (24 * time.Hour).Milliseconds()
		at, rows := now.Get(), entries.Get()
		for i := range rows {
			run := &rows[i].Run
			age := at - runListedAt(*run)
			if age < 0 || age > 7*day {
				continue
			}
			slot := 0
			if run.Status == "dispatch_failed" && run.ErrorCode != "runCancelled" {
				slot = 1
			} else if run.Status != "completed" {
				continue
			}
			totals[slot+2]++
			if age <= day {
				totals[slot]++
			}
		}
		return totals
	})
	ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Align(style.Center), style.PaddingX(v.gutter), style.PaddingTop(12)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MaxWidth(1200), style.Gap(6)).Children(func() {
			ui.Row().Style(v.card, style.Align(style.Stretch)).Children(func() {
				for i, label := range []string{"Successful · 24h", "Failed · 24h", "Successful · 7d", "Failed · 7d"} {
					if i != 0 {
						theme.VDivider(p.BorderSubtle)
					}
					ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Gap(3), style.Padding(9, 12)).Children(func() {
						ui.Text(label).Style(v.column, ellipsis).Tooltip(label)
						ui.Text(func() string { return strconv.Itoa(counts.Get()[i]) }).Style(v.figure, tnum, style.TextColor(func() style.Color {
							if i%2 == 1 && counts.Get()[i] > 0 {
								return p.Danger
							}
							return p.TextPrimary
						}))
					})
				}
			})
			ui.Show(func() bool { st := status.Get(); return st.more || st.loading || st.failure != "" }, func() {
				ui.Text("Counts reflect loaded runs only.").Style(v.note)
			})
		})
	})
}
