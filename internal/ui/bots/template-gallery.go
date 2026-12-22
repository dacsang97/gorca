package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/bottemplates"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// gallery lists the templates beside the selected one's page. A compact window shows one of
// the two at a time.
func (n *newBotDialog) gallery() {
	d, p, b := n.d, n.p, &n.d.browser
	window := ui.Current().Size()
	compact := ui.NewMemo(func() bool { return window.Get().Width < 780 }).Get
	detail := n.read(func() bool { return b.detail })
	rows := rx.DeriveDeep(b.matches, &n.s.Rev).Get
	current := n.read(func() *bottemplates.Template {
		if rows := rows(); len(rows) > 0 {
			return rows[b.current(rows)]
		}
		return nil
	})
	back := func() { n.change(func() { d.Panel = "" }) }
	ui.Row().Style(fill, style.Padding(14, 18), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Show(func() bool { return compact() && detail() }, func() {
			uikit.Button("All templates", p, uikit.ButtonProps{Icon: icons.ArrowLeft, Variant: uikit.BtnGhost}).
				Key("all-templates").OnClick(func() { n.change(func() { b.detail = false }) })
		}, func() {
			ui.Text("Bot templates").Style(style.FontSize(theme.FontLG), style.TextColor(p.TextPrimary), semibold)
		})
		ui.Box().Style(style.Grow(1))
		linking := n.read(func() bool { return b.link })
		uikit.Button("From a link", p, uikit.ButtonProps{Icon: icons.ExternalLink, Size: theme.SizeSM, Variant: uikit.BtnGhost, Active: linking}).
			Key("templates-from-link").OnClick(func() { n.change(func() { b.link, b.linkErr = !b.link, "" }) })
		uikit.Button("Blank bot", p, uikit.ButtonProps{Icon: icons.Plus, Size: theme.SizeSM}).Key("blank-bot").OnClick(back)
		uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Close templates"}).Key("close-gallery").OnClick(back)
	})
	theme.HDivider(p.BorderSubtle)
	ui.DynamicOn(n.read(func() bool { return b.link }), func(linking bool) {
		if linking {
			n.fromLink()
			return
		}
		n.galleryBody(rows, current, compact, detail)
	})
}

// galleryBody is the list of templates beside the selected one's page.
func (n *newBotDialog) galleryBody(rows func() []*bottemplates.Template, current func() *bottemplates.Template, compact, detail func() bool) {
	p := n.p
	ui.Row().Style(fill, style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Show(func() bool { return !compact() || !detail() }, func() {
			ui.Column().Style(style.Height(style.Fill), style.MinWidth(0), style.Width(style.Percent(48)), style.When(compact, fill)).Children(func() {
				n.templateFilters(rows, current, compact)
				n.templateList(rows, current)
			})
		})
		ui.Show(rx.Not(compact), func() { theme.VDivider(p.BorderSubtle) })
		ui.DynamicOn(func() *bottemplates.Template {
			if compact() && !detail() {
				return nil
			}
			return current()
		}, func(t *bottemplates.Template) {
			if t != nil {
				n.templateDetail(t)
			}
		})
	})
}

func (n *newBotDialog) templateFilters(rows func() []*bottemplates.Template, current func() *bottemplates.Template, compact func() bool) {
	p, b := n.p, &n.d.browser
	ui.Column().Style(fill, style.Padding(14, 16, 8, 16), style.Gap(10), style.NoShrink(true)).Children(func() {
		step := func(by int) func() {
			return func() {
				rows := rows()
				if i := b.current(rows) + by; i >= 0 && i < len(rows) {
					n.change(func() { b.choose(rows[i].ID) })
				}
			}
		}
		n.input(func() string { return b.query }, func(query string) {
			b.query = query
			b.choose("")
		}, uikit.InputProps{Label: "Search templates", Placeholder: "Search templates", Prefix: icons.Search, Clearable: true, AutoFocus: true, Variant: uikit.FieldSidebarSearch}).
			Key("template-search").
			OnShortcut(0, ui.KeyDown, step(1)).
			OnShortcut(0, ui.KeyUp, step(-1)).
			OnShortcut(0, ui.KeyEnter, func() {
				if t := current(); t != nil {
					n.change(func() {
						if compact() {
							b.detail = true
						} else {
							n.d.useTemplate(t)
						}
					})
				}
			})
		ui.Row().Style(fill, style.Wrap(true), style.Gap(4)).Children(func() {
			for _, category := range append([]string{""}, templateCategories...) {
				label := choose(category == "", "All", category)
				uikit.Button(label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Active: n.read(func() bool { return b.category == category }), Size: theme.SizeSM}).
					Key("category-" + label).OnClick(func() {
					n.change(func() {
						b.category = category
						b.choose("")
					})
				})
			}
		})
	})
}

func (n *newBotDialog) templateList(rows func() []*bottemplates.Template, current func() *bottemplates.Template) {
	p, b := n.p, &n.d.browser
	type row struct {
		id, category string // category heads the first row of each
	}
	shown := rx.DeriveDeep(func() []row {
		var out []row
		last := ""
		for _, t := range rows() {
			out = append(out, row{t.ID, choose(t.Category != last, t.Category, "")})
			last = t.Category
		}
		return out
	})
	ui.ScrollView().Key("template-list").Style(fill, style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Style(fill, style.Padding(8), style.Gap(3)).Children(func() {
			ui.Show(func() bool { return len(shown.Get()) == 0 }, func() {
				uikit.EmptyState(icons.Search, "No matching templates", "Try another name or category.", "Clear filters", p, func() { n.change(func() { *b = templateBrowser{} }) })
			})
			ui.ForStore(shown, func(r row) string { return r.id }, func(r *ui.Store[row]) {
				category := func() string { return r.Get().category }
				ui.Show(func() bool { return category() != "" }, func() {
					ui.Text(category).Style(style.FontSize(theme.FontXS), semibold, style.TextColor(p.TextMuted), style.Padding(8, 10))
				})
				n.templateRow(bottemplates.Find(r.Peek().id), current)
			})
		})
	})
}

func (n *newBotDialog) templateRow(t *bottemplates.Template, current func() *bottemplates.Template) {
	p, b := n.p, &n.d.browser
	selected := func() bool { return current() == t }
	lit := style.Background(p.BgActive)
	row := ui.ButtonBase().Key(t.ID).Label(t.Name).
		Style(fill, style.Direction(style.Horizontal), style.Padding(10), style.Gap(10), style.Align(style.Center), style.Cursor(style.CursorPointer), style.Radius(theme.RadiusMD), n.hoverFill(),
			style.When(selected, lit, style.Hover(lit))).
		OnClick(func() { n.change(func() { b.selected, b.detail = t.ID, true }) }).
		Children(func() {
			ui.Image(Picture("mascot:" + t.Mascot)).Style(square(38))
			ui.Column().Style(grow, style.Gap(4)).Children(func() {
				ui.Text(t.Name).Style(semibold, style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
				summary, _, _ := strings.Cut(t.Line, ". ")
				ui.Text(summary).Style(n.small(p.TextSecondary))
			})
			if t.Needs().Setup != "" {
				uikit.Tag("Needs setup", p, uikit.TagProps{Tone: uikit.ToneNeutral, Outlined: true})
			}
			ui.Icon(icons.ChevronRight).Style(style.Width(14), style.Height(14), style.TextColor(p.TextMuted))
		})
	ui.Watch(n.read(func() int { return choose(selected(), b.reveal, 0) }), func(reveal, _ int) {
		if reveal > 0 {
			row.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
	})
}

func (n *newBotDialog) templateDetail(t *bottemplates.Template) {
	p := n.p
	body := style.Of(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
	second := style.Of(style.FontSize(theme.FontBase), style.TextColor(p.TextSecondary))
	head := style.Of(semibold, style.TextColor(p.TextPrimary))
	ui.Column().Style(style.Height(style.Fill), grow, style.Background(p.BgPanel)).Children(func() {
		ui.ScrollView().Key("preview-"+t.ID).Style(fill, style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Column().Style(fill, style.Padding(24), style.Gap(16)).Children(func() {
				ui.Row().Style(fill, style.Align(style.Center), style.Gap(14)).Children(func() {
					ui.Image(Picture("mascot:"+t.Mascot)).Style(style.Width(64), style.Height(64))
					ui.Column().Style(grow, style.Gap(5)).Children(func() {
						ui.Text(t.Name).Style(style.FontSize(20), head)
						n.note(t.Category + " · Local template")
					})
				})
				ui.Text(t.Line).Style(body)
				ui.Column().Style(fill, style.Padding(14), style.Gap(8), style.Radius(theme.RadiusMD), style.Background(p.FillTertiary)).Children(func() {
					ui.Text("Example in Home chat").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
					for _, line := range t.Example {
						ui.Text(line).Style(body)
					}
				})
				ui.Text("What it does first").Style(head)
				ui.Text(t.First).Style(second)
				needs := t.Needs()
				if needs.Setup != "" {
					defer func() {
						ui.Column().Style(fill, style.Padding(12), style.Gap(4), style.Radius(theme.RadiusMD), style.Background(p.FillTertiary)).Children(func() {
							ui.Text("Needs setup").Style(style.FontSize(theme.FontXS), medium, style.TextColor(p.TextMuted))
							ui.Text(needs.Setup).Style(n.small(p.TextPrimary))
						})
					}()
				}
				if t.Skill == "" && len(t.Schedules) == 0 && len(needs.Sources()) == 0 {
					return
				}
				theme.HDivider(p.BorderSubtle)
				ui.Text("Comes with").Style(head)
				if t.Skill != "" {
					ui.Text("Skill · " + t.Skill).Style(second)
				}
				for _, a := range t.Schedules {
					ui.Text(a.What + " · " + a.When + " · Paused").Style(second)
				}
				// A suggestion, not a status: whether the connector is set up is the bot's to find out
				// once it exists (its Connectors page).
				for _, source := range needs.Sources() {
					ui.Row().Style(fill, style.Gap(8), style.Align(style.Start)).Children(func() {
						ui.Icon(templateConnectorIcon(source)).Style(square(14), style.TextColor(p.TextMuted))
						ui.Text(templateConnectorName(source) + " · Set up after creation").Style(second)
					})
				}
				for _, e := range needs.Events {
					ui.Text("Can react: "+e.Name).Style(n.small(p.TextMuted), style.PaddingLeft(22))
				}
			})
		})
		ui.Column().Style(fill, style.Padding(16, 24), style.Gap(10), style.NoShrink(true)).Children(func() {
			n.note("Uses local files and information you provide.")
			uikit.Button("Use template", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Block: true}).
				Key("template-use").OnClick(func() { n.change(func() { n.d.useTemplate(t) }) })
		})
	})
}

// templateParts are what the template adds, which the owner may leave out.
func (n *newBotDialog) templateParts() {
	d, t := n.d, n.d.Template
	part := func(label string, on *bool) {
		ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Text(label).Style(grow, n.small(n.p.TextSecondary))
			n.toggle(func() bool { return *on }, func(keep bool) { *on = keep }, uikit.SwitchProps{Label: label, Size: theme.SizeSM, Disabled: n.busy}).Key(label)
		})
	}
	if t.Skill != "" {
		part("Skill · "+t.Skill, &d.WithSkill)
	}
	for i, a := range t.Schedules {
		part(fmt.Sprintf("%s · %s · Paused", a.What, a.When), &d.WithSchedules[i])
	}
}
