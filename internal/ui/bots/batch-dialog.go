package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// batchDialog shows one BatchDraft. A bot's own dialog opens over it.
type batchDialog struct {
	*view
	d    *BatchDraft
	open *ui.Signal[bool]
}

// exportBots opens the dialog that exports several bots, with those of ids ticked.
func (v *view) exportBots(ids []string) {
	v.s.Batch = v.s.newExportBatch(ids)
	v.cb.OnBatchGather(v.s.Batch)
}

// canExportBots tells whether there is a bot to export.
func (v *view) canExportBots() bool { return v.cb.OnBatchGather != nil && len(v.s.exportable()) > 0 }

// RenderBatch shows the dialog of State.Batch while there is one.
func RenderBatch(s *State, cb Callbacks) {
	v := newView(s, cb)
	ui.DynamicOn(v.read(func() *BatchDraft { return s.Batch }), func(d *BatchDraft) {
		if d != nil {
			(&batchDialog{view: v, d: d, open: ui.NewSignal(true)}).render()
		}
	})
}

func (n *batchDialog) render() {
	s, d, p := n.s, n.d, n.p
	ui.Watch(n.open.Get, func(open, _ bool) {
		switch {
		case open || s.Batch != d:
		case d.Working && d.Import:
			n.open.Set(true) // bots are being made: Stop ends that
		default:
			n.change(func() { s.Batch = nil })
		}
	})
	title := choose(d.Import, "Import bots", "Export bots")
	n.sheet(n.open, title, 520, func() {
		ui.Row().Style(fill, style.Padding(14, 16, 10, 20), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Text(title).Style(style.FontSize(theme.FontLG), semibold, style.TextColor(p.TextPrimary), grow, oneLine)
			ui.Text(n.read(func() string {
				return fmt.Sprintf("%d of %d", d.count(func(e *BatchEntry) bool { return e.on }), len(d.entries))
			})).Style(n.small(p.TextMuted))
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Close", BoxSize: 26, GlyphSize: 15}).Key("batch-close").OnClick(func() { n.open.Set(false) })
		})
		n.list()
		theme.HDivider(p.BorderSubtle)
		n.footer()
	})
}

const batchSearchFrom = 7 // fewer bots than this fit without a search

func (n *batchDialog) list() {
	d, p := n.d, n.p
	shown := rx.DeriveDeep(func() []int {
		var out []int
		query := strings.ToLower(strings.TrimSpace(d.search))
		for i, e := range d.entries {
			if strings.Contains(strings.ToLower(e.Draft.name()), query) || strings.Contains(strings.ToLower(e.folder.Name), query) {
				out = append(out, i)
			}
		}
		return out
	}, &n.s.Rev)
	ui.Column().Style(fill, style.Padding(0, 20, 8, 20), style.Gap(8), style.NoShrink(true)).Children(func() {
		if d.Import {
			ui.Text("On "+d.Where+" · Not reviewed").Style(n.small(p.TextMuted), oneLine)
		}
		if len(d.entries) >= batchSearchFrom {
			n.input(func() string { return d.search }, func(q string) { d.search = q },
				uikit.InputProps{Label: choose(d.Import, "Search bots to import", "Search bots to export"), Placeholder: "Search bots", Prefix: icons.Search, Clearable: true}).Key("batch-search")
		}
		pickable := func() []*BatchEntry {
			var out []*BatchEntry
			for _, i := range shown.Get() {
				if e := d.entries[i]; d.pickable(e) {
					out = append(out, e)
				}
			}
			return out
		}
		all := n.read(func() bool {
			entries := pickable()
			return len(entries) > 0 && !slices.ContainsFunc(entries, func(e *BatchEntry) bool { return !e.on })
		})
		none := n.read(func() bool { return len(pickable()) == 0 })
		label := n.read(func() string { return choose(strings.TrimSpace(d.search) == "", "All bots", "All matches") })
		ui.ButtonBase().Key("batch-all").Role(ui.RoleCheckBox).Checked(all).Label(label).Disabled(none).
			Style(fill, style.Padding(6, 12), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer), n.hoverFill(), style.When(none, style.Opacity(0.5))).
			OnClick(func() { on := !ui.Untrack(all); n.tick(on, ui.Untrack(pickable)...) }).
			Children(func() {
				ui.Row().Style(fill, style.Gap(10), style.Align(style.Center)).Children(func() {
					uikit.CheckMark(all, p)
					ui.Text(label).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary))
				})
			})
	})
	ui.ScrollView().Key("batch-list").Style(fill, style.Shrink(1), style.MinHeight(0)).Children(func() {
		ui.Column().Style(fill, style.Padding(0, 20, 18, 20), style.Gap(14)).Children(func() {
			ui.Show(func() bool { return len(shown.Get()) > 0 }, func() {
				n.inset("", func() {
					ui.For(shown, func(i int) int { return i }, func(i int) { n.row(i, func() bool { at := shown.Get(); return len(at) == 0 || at[0] == i }) })
				})
			}, func() {
				ui.Text("No bots match your search").Style(style.Padding(6, 12), n.small(p.TextMuted))
			})
			if d.Import && slices.ContainsFunc(d.entries, func(e *BatchEntry) bool { return e.folder.Name != "" }) {
				n.inset("", func() {
					ui.Row().Style(fill, style.Padding(8, 12), style.Gap(10), style.Align(style.Center)).Children(func() {
						ui.Column().Style(grow, style.Gap(2)).Children(func() {
							ui.Text("Restore folders").Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary))
							ui.Text("Puts each bot in the sidebar folder it was exported from.").Style(n.small(p.TextMuted))
						})
						n.toggle(func() bool { return d.restore }, func(on bool) { d.restore = on },
							uikit.SwitchProps{Label: "Restore folders", Size: theme.SizeSM, Disabled: n.read(func() bool { return d.Working })}).Key("batch-restore")
					})
				})
			}
		})
	})
}

// tick picks bots; an export then gathers their files, so what is worth a look shows before saving.
func (n *batchDialog) tick(on bool, entries ...*BatchEntry) {
	n.change(func() {
		n.d.tick(on, entries...)
		if on && !n.d.Import {
			n.cb.OnBatchGather(n.d)
		}
	})
}

func (n *batchDialog) row(i int, first func() bool) {
	d, p := n.d, n.p
	e := d.entries[i]
	key := fmt.Sprint(i)
	name := n.read(e.Draft.name)
	on := n.read(func() bool { return e.on })
	locked := n.read(func() bool { return !d.pickable(e) })
	made := n.read(func() bool { return e.state == batchCreated })
	type status struct {
		text string
		tone batchTone
	}
	now := n.read(func() status { text, tone := d.status(e); return status{text, tone} })
	ink := func() style.Color {
		switch now().tone {
		case toneBad:
			return p.Danger
		case toneWarn:
			return p.Warning
		}
		return p.TextMuted
	}
	ui.Column().Style(fill).Children(func() {
		ui.Show(func() bool { return !first() }, func() { theme.HDivider(p.BorderSubtle) })
		ui.Row().Style(fill, style.Align(style.Center), style.Padding(4, 8, 4, 4), style.Gap(4)).Children(func() {
			ui.ButtonBase().Key("batch-bot-"+key).Role(ui.RoleCheckBox).Checked(on).Label(name).Disabled(locked).
				Style(grow, style.MinHeight(40), style.Padding(4, 8), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer), n.hoverFill()).
				OnClick(func() { n.tick(!ui.Untrack(on), e) }).
				Children(func() {
					ui.Row().Style(fill, style.Gap(10), style.Align(style.Center)).Children(func() {
						ui.Show(made, func() {
							ui.Icon(icons.CircleCheck).Style(square(16), style.TextColor(p.Success))
						}, func() {
							uikit.CheckMark(on, p).Style(style.When(locked, style.Opacity(0.5)))
						})
						n.bundleFace(e.Draft, 26, theme.RadiusSM)
						ui.Column().Style(grow, style.Gap(1)).Children(func() {
							ui.Text(name).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), oneLine)
							ui.Show(func() bool { return now().text != "" }, func() {
								ui.Text(func() string { return now().text }).Style(n.small(p.TextMuted), style.TextColor(ink))
							})
						})
						if e.folder.Name != "" {
							ui.Text(e.folder.Name).Style(n.small(p.TextMuted), oneLine, style.MaxWidth(120))
						}
					})
				})
			ui.Show(n.read(func() bool { return e.state == batchGathering || e.state == batchCreating }), func() {
				ui.Row().Style(square(theme.ControlSM), centered).Children(func() { uikit.Spinner(14, p.TextMuted) })
			})
			ui.Show(n.read(func() bool { return !d.Import && e.on && e.state == batchFailed }), func() {
				uikit.ActionIcon(icons.Refresh, p, uikit.ActionIconProps{TitleFunc: func() string { return "Try " + name() + " again" }, Tooltip: "Try again", BoxSize: theme.ControlSM, GlyphSize: 15}).
					Key("batch-retry-" + key).OnClick(func() { n.tick(true, e) })
			})
			ui.Show(n.read(func() bool { return e.Draft.open != nil && e.state != batchCreated && !d.Working }), func() {
				uikit.ActionIcon(icons.ChevronRight, p, uikit.ActionIconProps{TitleFunc: func() string { return "Review " + name() }, Tooltip: "Review", BoxSize: theme.ControlSM, GlyphSize: 15}).
					Key("batch-review-" + key).OnClick(func() { n.change(func() { n.s.Bundle = e.Draft }) })
			})
		})
	})
}

func (n *batchDialog) footer() {
	d, p := n.d, n.p
	busy := n.read(func() bool { return d.Working })
	left := n.read(func() int { return len(d.chosen()) })
	made := n.read(d.created)
	done := func() bool { return d.Import && !busy() && left() == 0 && made() > 0 }
	hint := n.read(func() string {
		switch {
		case d.Problem != "":
			return d.Problem
		case !d.Import:
			return "Sign-ins, keys and chats are never included."
		case d.stopping && d.Working:
			return "Stopping after this bot…"
		}
		return "Automations stay off until you turn them on."
	})
	label := n.read(func() string {
		k := left()
		switch {
		case !d.Import:
			return choose(k == 0, "Export…", fmt.Sprintf("Export %d…", k))
		case d.Working:
			// Those left are the ones waiting, the one being made, and any that failed this time.
			return fmt.Sprintf("Creating… %d left", d.count(func(e *BatchEntry) bool { return e.state == batchWaiting || e.state == batchCreating }))
		case done():
			return "Done"
		case k > 0 && !slices.ContainsFunc(d.chosen(), func(e *BatchEntry) bool { return e.state != batchFailed }):
			return fmt.Sprintf("Try %s again", plural(k, "bot"))
		}
		return choose(k == 0, "Create bots", "Create "+plural(k, "bot"))
	})
	ui.Row().Style(fill, style.Padding(12, 18), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Text(hint).Style(grow, n.small(p.TextMuted), style.When(n.read(func() bool { return d.Problem != "" }), style.TextColor(p.Danger)))
		ui.Show(func() bool { return !done() }, func() {
			n.action("batch-cancel", func() string {
				switch {
				case !d.Import:
					return "Cancel"
				case busy():
					return "Stop"
				}
				return choose(made() > 0, "Close", "Not now")
			}, n.read(func() bool { return d.Import && d.Working && d.stopping }), func() {
				if d.Import && d.Working {
					d.stopping = true
				} else {
					n.open.Set(false)
				}
			})
		})
		uikit.Button(label, p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: busy, Disabled: n.read(func() bool { return !done() && (d.Working || left() == 0 || d.pending()) })}).
			Key("batch-submit").OnClick(func() {
			if ui.Untrack(done) {
				n.open.Set(false)
				return
			}
			if d.Working || d.pending() || len(d.chosen()) == 0 {
				return
			}
			n.change(func() {
				if d.Import {
					d.begin()
					n.cb.OnBatchImport(d)
				} else {
					d.Problem = ""
					n.cb.OnBatchSave(d)
				}
			})
		})
	})
}
