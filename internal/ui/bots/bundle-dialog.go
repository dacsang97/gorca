package bots

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/botbundle"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// maxBundleText is how much of a file the dialog shows.
const maxBundleText = 64 << 10

// bundleDialog shows one BundleDraft.
type bundleDialog struct {
	*view
	d    *BundleDraft
	open *ui.Signal[bool]
}

// RenderBundle shows the dialog of State.Bundle while there is one.
func RenderBundle(s *State, cb Callbacks) {
	v := newView(s, cb)
	ui.DynamicOn(v.read(func() *BundleDraft { return s.Bundle }), func(d *BundleDraft) {
		if d != nil {
			(&bundleDialog{view: v, d: d, open: ui.NewSignal(true)}).render()
		}
	})
}

func (n *bundleDialog) render() {
	s, d, p := n.s, n.d, n.p
	ui.Watch(n.open.Get, func(open, _ bool) {
		switch {
		case open || s.Bundle != d:
		case d.Working && d.Import:
			n.open.Set(true)
		default:
			n.change(func() { s.Bundle = nil })
		}
	})
	type place struct{ page, entry string }
	n.sheet(n.open, choose(d.Import, "Import bot", "Export bot"), choose[float32](d.Import, 560, 480), func() {
		ui.DynamicOn(n.read(func() place { return place{d.page, d.entry} }), func(at place) {
			n.header(at.page, at.entry)
			ui.ScrollView().Key("bundle-"+at.page+at.entry).Style(fill, style.Shrink(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(fill, style.Padding(4, 20, 18, 20), style.Gap(14)).Children(func() {
					switch {
					case at.entry != "":
						n.reading(at.page, at.entry)
					case at.page == "":
						n.overview()
					case at.page == bundleSoul:
						n.text(d.open.Files[botbundle.SoulName])
					case at.page == bundleLeftOut:
						n.leftOut()
					case at.page == bundleSafety:
						n.safetyList()
					default:
						n.itemList(at.page)
					}
				})
			})
		})
		theme.HDivider(p.BorderSubtle)
		n.footer()
	})
}

// sheet is the panel of an export or an import, which scrolls between its header and its footer.
func (v *view) sheet(open *ui.Signal[bool], label string, width float32, body func()) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Padding(16), style.Background(v.p.BgMask))
		panel.Label(label).Style(style.Direction(style.Vertical), style.Width(width), style.MaxWidth(style.Percent(100)), style.MaxHeight(style.Percent(94)),
			style.Radius(16), style.Overflow(style.Clip), style.Background(v.p.BgElevated), style.TextColor(v.p.TextPrimary), v.p.Elevate(theme.ElevationDialog))
		panel.Children(body)
	})
}

// bundleFace is the bot's picture: the one its file holds, else its mascot.
func (v *view) bundleFace(d *BundleDraft, size, radius float32) {
	ui.Row().Style(square(size), centered, style.Radius(radius), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
		ui.DynamicOn(v.read(func() *ui.Bitmap {
			if d.open == nil {
				return nil
			}
			return d.open.picture
		}), func(pic *ui.Bitmap) {
			if pic != nil {
				ui.Image(pic).Style(square(size))
			} else {
				v.botFace(v.read(d.face), size)
			}
		})
	})
}

func (n *bundleDialog) header(page, entry string) {
	d, p := n.d, n.p
	title := choose(d.Import, "Import bot", "Export bot")
	if page != "" {
		title = page
	}
	if entry != "" {
		title = entry
		if items := d.items(page); page == bundleAutomations {
			for _, item := range items {
				if item.entry == entry {
					title = item.title
				}
			}
		}
	}
	ui.Row().Style(fill, style.Padding(14, 16, 10, 20), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		if page != "" {
			uikit.ActionIcon(icons.ArrowLeft, p, uikit.ActionIconProps{Title: "Back"}).Key("bundle-back").OnClick(func() {
				n.change(func() {
					if d.entry != "" {
						d.entry = ""
					} else {
						d.page = ""
					}
				})
			})
		}
		ui.Text(title).Style(style.FontSize(theme.FontLG), semibold, style.TextColor(p.TextPrimary), grow, oneLine)
		switch page {
		case bundleSkills, bundleAutomations, bundleTools, bundleMemory:
			if entry == "" {
				ui.Text(n.read(func() string {
					kept, all := d.kept(page)
					return fmt.Sprintf("%d of %d", kept, all)
				})).Style(n.small(p.TextMuted))
			}
		}
		uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Close", BoxSize: 26, GlyphSize: 15}).Key("bundle-close").OnClick(func() { n.open.Set(false) })
	})
}

func (n *bundleDialog) footer() {
	d, p := n.d, n.p
	busy := n.read(func() bool { return d.Working })
	ui.Row().Style(fill, style.Padding(12, 18), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Text(n.read(func() string {
			if d.Problem != "" {
				return d.Problem
			}
			return choose(d.Import, "Automations stay off until you turn them on.", "Sign-ins, keys and chats are never included.")
		})).Style(grow, n.small(p.TextMuted), style.When(n.read(func() bool { return d.Problem != "" }), style.TextColor(p.Danger)))
		if d.batch {
			uikit.Button("Done", p, uikit.ButtonProps{Variant: uikit.BtnPrimary}).Key("bundle-done").OnClick(func() { n.open.Set(false) })
			return
		}
		n.action("bundle-cancel", choose(d.Import, "Not now", "Cancel"), func() bool { return d.Import && busy() }, func() { n.open.Set(false) })
		uikit.Button(choose(d.Import, "Create bot", "Export…"), p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: busy, Disabled: n.read(func() bool { return d.Working || d.open == nil })}).
			Key("bundle-submit").OnClick(func() {
			run := choose(d.Import, n.cb.OnImportBundle, n.cb.OnExportSave)
			if d.Working || d.open == nil || run == nil {
				return
			}
			n.change(func() {
				d.Problem = ""
				run(d)
			})
		})
	})
}

func (n *bundleDialog) overview() {
	d, p := n.d, n.p
	ui.Column().Style(fill, style.Gap(8), style.Align(style.Center), style.Padding(4, 12)).Children(func() {
		n.bundleFace(d, 64, 16)
		ui.Text(n.read(d.name)).Style(style.FontSize(theme.FontLG), semibold, style.TextColor(p.TextPrimary), style.TextAlign(style.Center), style.MaxWidth(style.Percent(100)), oneLine)
		ui.Show(n.read(func() bool { return d.purpose() != "" }), func() {
			ui.Text(n.read(d.purpose)).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextSecondary), style.TextAlign(style.Center), style.MaxLines(2), style.Ellipsis("…"))
		})
		if d.Import {
			ui.Text("Runs on "+agentLabel(d.open.Bot.Agent)+" · "+d.Where+" · Not reviewed").Style(n.small(p.TextMuted), style.TextAlign(style.Center))
			ui.Text(d.FileName).Style(n.small(p.TextMuted), style.MaxWidth(style.Percent(100)), oneLine)
		}
	})
	ui.DynamicOn(n.read(func() bool { return d.open != nil }), func(ready bool) {
		if ready {
			n.parts()
			return
		}
		ui.Show(n.read(func() bool { return d.Problem == "" }), func() {
			ui.Row().Style(fill, centered, style.Gap(8), style.Padding(24)).Children(func() {
				uikit.Spinner(14, p.TextMuted)
				ui.Text("Gathering its files…").Style(n.small(p.TextMuted))
			})
		})
	})
}

func (n *bundleDialog) parts() {
	d, p := n.d, n.p
	page := func(icon *ui.SVG, title string) func() {
		return func() {
			_, all := d.kept(title)
			row := partRow{icon: icon, title: title, value: n.read(func() string { return d.summary(title) })}
			if all > 0 {
				row.open = func() { d.page = title }
			}
			n.partRow(row)
		}
	}
	n.inset("", func() {
		n.divided(
			func() {
				soul, ok := d.open.Files[botbundle.SoulName]
				row := partRow{icon: icons.Sparkles, title: bundleSoul, value: rx.Const("None")}
				if ok {
					row.value, row.open = rx.Const(plural(botbundle.Lines(soul), "line")), func() { d.page = bundleSoul }
				}
				n.partRow(row)
			},
			page(icons.File, bundleSkills),
			page(icons.CalendarClock, bundleAutomations),
			page(icons.Hammer, bundleTools),
			func() {
				memory := d.items(bundleMemory)
				row := partRow{icon: icons.Layers, title: bundleMemory, value: n.read(func() string { return d.summary(bundleMemory) })}
				if len(memory) > 0 {
					row.open = func() { d.page = bundleMemory }
					row.control = func() {
						n.toggle(func() bool { kept, _ := d.kept(bundleMemory); return kept > 0 }, func(on bool) {
							for i, item := range memory {
								d.leave(bundleMemory, i, item.key, !on)
							}
						}, uikit.SwitchProps{Label: "Include memory", Size: theme.SizeSM}).Key("bundle-memory")
					}
				}
				n.partRow(row)
			},
			func() {
				row := partRow{icon: icons.Minus, title: bundleLeftOut, value: rx.Const("None")}
				if left := len(d.open.LeftOut); left > 0 {
					row.value, row.open = rx.Const(fmt.Sprint(left)), func() { d.page = bundleLeftOut }
				}
				n.partRow(row)
			},
		)
	})
	n.inset("", func() {
		type state struct {
			text   string
			secret bool
		}
		ui.DynamicOn(n.read(func() state { text, secret := d.safety(); return state{text, secret} }), func(at state) {
			row := partRow{icon: icons.Shield, title: bundleSafety, value: rx.Const(at.text), mark: icons.TriangleAlert, ink: choose(at.secret, p.Danger, p.Warning)}
			if at.text == nothingFound {
				row.mark, row.ink = icons.Check, p.TextMuted
			} else {
				row.open = func() { d.page = bundleSafety }
			}
			n.partRow(row)
		})
	})
}

// partRow is a line of the overview. One with nothing behind it does not open.
type partRow struct {
	icon, mark *ui.SVG
	title      string
	value      func() string
	ink        style.Color // of the value with a mark
	open       func()
	control    func() // a switch, beside the part that opens
}

func (n *bundleDialog) partRow(r partRow) {
	p := n.p
	ink := p.TextMuted
	if r.mark != nil {
		ink = r.ink
	}
	body := func() {
		ui.Row().Style(fill, style.Gap(10), style.Align(style.Center)).Children(func() {
			ui.Icon(r.icon).Style(square(16), style.TextColor(p.TextMuted))
			ui.Text(r.title).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), style.NoShrink(true))
			ui.Row().Style(grow, style.Gap(5), style.Align(style.Center), style.Justify(style.End)).Children(func() {
				if r.mark != nil {
					ui.Icon(r.mark).Style(square(13), style.TextColor(ink))
				}
				ui.Text(r.value).Style(n.small(ink), oneLine, style.MinWidth(0))
			})
			if r.open != nil {
				ui.Icon(icons.ChevronRight).Style(square(13), style.TextColor(p.TextMuted))
			}
		})
	}
	ui.Row().Style(fill, style.Align(style.Center), style.PaddingRight(choose[float32](r.control != nil, 12, 0)), style.Gap(8)).Children(func() {
		box := style.Of(grow, style.MinHeight(44), style.Padding(0, 12), style.Align(style.Center))
		if r.open == nil {
			ui.Row().Style(box).Children(body)
		} else {
			ui.ButtonBase().Key("bundle-part-"+r.title).Label(r.title).Style(box, style.Cursor(style.CursorPointer), n.hoverFill()).
				OnClick(func() { n.change(r.open) }).Children(body)
		}
		if r.control != nil {
			r.control()
		}
	})
}

// itemList ticks the parts of a page that go along.
func (n *bundleDialog) itemList(page string) {
	d, p := n.d, n.p
	n.inset("", func() {
		var rows []func()
		for i, item := range d.items(page) {
			rows = append(rows, func() {
				on := n.read(func() bool { return !d.left(page, i, item.key) })
				ui.Row().Style(fill, style.Align(style.Start), style.Padding(4, 8, 4, 4), style.Gap(4)).Children(func() {
					ui.ButtonBase().Key("bundle-item-"+item.key).Role(ui.RoleCheckBox).Checked(on).Label(item.title).
						Style(grow, style.Padding(6, 8), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer), n.hoverFill()).
						OnClick(func() { n.change(func() { d.leave(page, i, item.key, ui.Untrack(on)) }) }).
						Children(func() {
							ui.Row().Style(fill, style.Gap(10), style.Align(style.Start)).Children(func() {
								uikit.CheckMark(on, p)
								ui.Column().Style(grow, style.Gap(2)).Children(func() {
									ui.Text(item.title).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), oneLine)
									// A tool's whole address or command shows, as that is what the owner allows.
									detail := ui.Text(item.detail).Style(n.small(p.TextMuted))
									if page != bundleTools {
										detail.Style(style.MaxLines(2), style.Ellipsis("…"))
									}
									n.warnings(item.notes)
								})
							})
						})
					if item.entry != "" {
						uikit.ActionIcon(icons.Eye, p, uikit.ActionIconProps{Title: "Preview " + item.title, Tooltip: "Preview", BoxSize: theme.ControlSM, GlyphSize: 15}).
							Key("bundle-preview-" + item.key).OnClick(func() { n.change(func() { d.entry = item.entry }) })
					}
				})
			})
		}
		n.divided(rows...)
	})
}

const maxBundleNotes = 5

func (n *bundleDialog) warnings(notes []string) {
	more := len(notes) - maxBundleNotes
	if more > 0 {
		notes = append(slices.Clone(notes[:maxBundleNotes]), fmt.Sprintf("%d more", more))
	}
	for _, note := range notes {
		ui.Text(note).Style(n.small(n.p.Warning))
	}
}

// reading shows a part's words: a skill's files, a memory file or an automation's prompt.
func (n *bundleDialog) reading(page, entry string) {
	b := n.d.open
	switch page {
	case bundleSkills:
		for _, skill := range b.Skills() {
			if skill.Name != entry {
				continue
			}
			for _, file := range skill.Files {
				ui.Text(strings.TrimPrefix(file, "skills/"+entry+"/")).Style(style.FontSize(theme.FontSM), semibold, style.TextColor(n.p.TextSecondary))
				n.text(b.Files[file])
			}
		}
	case bundleAutomations:
		for i, a := range b.Automations {
			if fmt.Sprint(i) == entry {
				ui.Text(a.RRule).Style(n.small(n.p.TextMuted))
				n.text([]byte(a.Prompt))
			}
		}
	default:
		n.text(b.Files[entry])
	}
}

func (n *bundleDialog) text(data []byte) {
	p := n.p
	if !utf8.Valid(data) {
		ui.Text("This file is not text.").Style(n.small(p.TextMuted))
		return
	}
	words, cut := string(data), false
	if len(words) > maxBundleText {
		words, cut = strings.ToValidUTF8(words[:maxBundleText], ""), true
	}
	if strings.TrimSpace(words) == "" {
		words = "Empty"
	}
	ui.Column().Style(fill, style.Padding(10, 12), style.Radius(theme.RadiusMD), style.Background(insetFill)).Children(func() {
		ui.Text(words).Selectable().Style(fill, n.small(p.TextSecondary))
	})
	if cut {
		ui.Text(fmt.Sprintf("Only the first %d KB show.", maxBundleText>>10)).Style(n.small(p.TextMuted))
	}
}

func (n *bundleDialog) leftOut() {
	rows := make([]bundleItem, len(n.d.open.LeftOut))
	for i, l := range n.d.open.LeftOut {
		rows[i] = bundleItem{title: l.What, detail: l.Why}
	}
	n.plainList(rows)
}

func (n *bundleDialog) safetyList() {
	p := n.p
	ui.Text("Look at these before you trust them. The check can miss things, so nothing found does not mean safe.").Style(n.small(p.TextMuted))
	var rows []bundleItem
	for _, f := range ui.Untrack(n.read(n.d.flags)) {
		rows = append(rows, bundleItem{title: f.What, detail: f.Where + choose(f.Line > 0, fmt.Sprintf(" · line %d", f.Line), "")})
	}
	n.plainList(rows)
}

func (n *bundleDialog) plainList(items []bundleItem) {
	const most = 200
	more := len(items) - most
	if more > 0 {
		items = append(slices.Clone(items[:most]), bundleItem{title: fmt.Sprintf("%d more", more)})
	}
	n.inset("", func() {
		var rows []func()
		for _, item := range items {
			rows = append(rows, func() {
				ui.Column().Style(fill, style.Padding(8, 12), style.Gap(2)).Children(func() {
					ui.Text(item.title).Style(style.FontSize(theme.FontBase), style.TextColor(n.p.TextPrimary), oneLine)
					if item.detail != "" {
						ui.Text(item.detail).Style(n.small(n.p.TextMuted), oneLine)
					}
				})
			})
		}
		n.divided(rows...)
	})
}
