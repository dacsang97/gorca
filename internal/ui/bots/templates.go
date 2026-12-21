package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/bottemplates"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type templateBrowser struct {
	query, category, selected string
	detail, reveal            bool
	link                      bool // the From a link panel is open
	linkText, linkErr         string
}

func (v *templateBrowser) matches() []*bottemplates.Template {
	var rows []*bottemplates.Template
	words := strings.Fields(strings.ToLower(v.query))
	for i := range bottemplates.Catalog {
		t := &bottemplates.Catalog[i]
		if v.category != "" && v.category != t.Category {
			continue
		}
		if t.Matches(words) {
			rows = append(rows, t)
		}
	}
	return rows
}

func (d *NewBotDraft) useTemplate(t *bottemplates.Template) {
	d.Template = t
	d.Name = t.Name
	d.picture, d.png = nil, nil
	d.Avatar = "mascot:" + t.Mascot
	d.Tint = indexOf(templateCategories, t.Category) % len(botTints)
	d.Purpose.Set(t.Line + "\n\n" + t.First)
	d.WithSkill = t.Skill != ""
	d.WithSchedules = make([]bool, len(t.Schedules))
	for i := range d.WithSchedules {
		d.WithSchedules[i] = true
	}
	d.Panel = ""
	d.Submitted = false
}

var templateCategories = []string{"Coding", "Releases", "Support", "Planning", "Ops", "Personal"}

func (d *NewBotDraft) gallery(c *ui.Context, s *State, cb Callbacks, panel ui.Element) {
	p := cb.Palette
	v := &d.browser
	w, _ := c.Size()
	compact := w < 780
	panel.Width(1040).Height(740).MaxWidthPercent(100).MaxHeightPercent(100)
	panel.Children(func() {
		ui.Row(c).FillWidth().Padding(14, 18).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			if compact && v.detail {
				if uikit.Button(c.Key("all-templates"), "All templates", p, uikit.ButtonProps{Icon: icons.ArrowLeft, Variant: uikit.BtnGhost}).Clicked() {
					v.detail = false
				}
			} else {
				ui.Text(c, "Bot templates").FontSize(theme.FontLG).TextColor(p.TextPrimary).FontWeight(theme.WeightSemibold)
			}
			ui.Box(c).Grow(1)
			if uikit.Button(c.Key("templates-from-link"), "From a link", p, uikit.ButtonProps{Icon: icons.ExternalLink, Size: theme.SizeSM, Variant: uikit.BtnGhost, Active: v.link}).Clicked() {
				v.link, v.linkErr = !v.link, ""
			}
			if uikit.Button(c.Key("blank-bot"), "Blank bot", p, uikit.ButtonProps{Icon: icons.Plus, Size: theme.SizeSM}).Clicked() {
				d.Panel = ""
			}
			if uikit.ActionIcon(c.Key("close-gallery"), icons.Close, p, uikit.ActionIconProps{Title: "Close templates"}).Clicked() {
				d.Panel = ""
			}
		})
		theme.HDivider(c, p.BorderSubtle)
		if v.link {
			d.fromLink(c, s, cb)
			return
		}
		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			rows := v.matches()
			selected := 0
			for i, t := range rows {
				if t.ID == v.selected {
					selected = i
				}
			}
			if !compact || !v.detail {
				list := ui.Column(c).FillHeight().MinWidth(0)
				if compact {
					list.FillWidth()
				} else {
					list.WidthPercent(48)
				}
				list.Children(func() {
					ui.Column(c).FillWidth().Padding(14, 16, 8, 16).Gap(10).Shrink(0).Children(func() {
						search := uikit.Input(c.Key("template-search"), &v.query, p, uikit.InputProps{Label: "Search templates", Placeholder: "Search templates", Prefix: icons.Search, Clearable: true, AutoFocus: true, Variant: uikit.FieldSidebarSearch})
						if search.Changed() {
							v.selected = ""
							v.reveal = true
						}
						search.OnShortcut(0, ui.KeyDown, func() {
							if selected+1 < len(rows) {
								v.selected = rows[selected+1].ID
								v.reveal = true
							}
						})
						search.OnShortcut(0, ui.KeyUp, func() {
							if selected > 0 {
								v.selected = rows[selected-1].ID
								v.reveal = true
							}
						})
						search.OnShortcut(0, ui.KeyEnter, func() {
							if len(rows) > 0 {
								if compact {
									v.detail = true
								} else {
									d.useTemplate(rows[selected])
								}
							}
						})
						ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
							for _, category := range append([]string{""}, templateCategories...) {
								label := category
								if label == "" {
									label = "All"
								}
								if uikit.Button(c.Key("category-"+label), label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Active: v.category == category, Size: theme.SizeSM}).Clicked() {
									v.category = category
									v.selected = ""
									v.reveal = true
								}
							}
						})
					})
					ui.Scroll(c.Key("template-list")).FillWidth().Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).FillWidth().Padding(8).Gap(3).Children(func() {
							if len(rows) == 0 {
								uikit.EmptyState(c, icons.Search, "No matching templates", "Try another name or category.", "Clear filters", p, func() { *v = templateBrowser{} })
							}
							last := ""
							for i, t := range rows {
								if last != t.Category {
									last = t.Category
									ui.Text(c, last).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).Padding(8, 10)
								}
								row := ui.ButtonBase(c.Key(t.ID)).Row().FillWidth().Padding(10).Gap(10).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(t.Name).Radius(theme.RadiusMD)
								if i == selected {
									row.Background(p.BgActive)
									if v.reveal {
										row.ScrollIntoView()
										v.reveal = false
									}
								} else if row.Hovered() {
									row.Background(p.FillTertiary)
								}
								row.Children(func() {
									ui.Image(c, Picture("mascot:"+t.Mascot)).Size(38, 38).Shrink(0)
									ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
										ui.Text(c, t.Name).FontWeight(theme.WeightSemibold).FontSize(theme.FontBase).TextColor(p.TextPrimary)
										summary, _, _ := strings.Cut(t.Line, ". ")
										ui.Text(c, summary).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
									})
									if t.Needs().Setup != "" {
										uikit.Tag(c, "Needs setup", p, uikit.TagProps{Tone: uikit.ToneNeutral, Outlined: true})
									}
									ui.Icon(c, icons.ChevronRight).Size(14, 14).TextColor(p.TextMuted)
								})
								if row.Clicked() {
									v.selected = t.ID
									v.detail = true
								}
							}
						})
					})
				})
			}
			if !compact {
				theme.VDivider(c, p.BorderSubtle)
			}
			if (!compact || v.detail) && len(rows) > 0 {
				d.templateDetail(c, p, rows[selected])
			}
		})
	})
}

func (d *NewBotDraft) templateDetail(c *ui.Context, p theme.Palette, t *bottemplates.Template) {
	ui.Column(c).FillHeight().Grow(1).MinWidth(0).Background(p.BgPanel).Children(func() {
		ui.Scroll(c.Key("preview-" + t.ID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(24).Gap(16).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(14).Children(func() {
					ui.Image(c, Picture("mascot:"+t.Mascot)).Size(64, 64)
					ui.Column(c).MinWidth(0).Grow(1).Gap(5).Children(func() {
						ui.Text(c, t.Name).FontSize(20).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
						ui.Text(c, t.Category+" · Local template").FontSize(theme.FontSM).TextColor(p.TextMuted)
					})
				})
				ui.Text(c, t.Line).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
				ui.Column(c).FillWidth().Padding(14).Gap(8).Radius(theme.RadiusMD).Background(p.FillTertiary).Children(func() {
					ui.Text(c, "Example in Home chat").FontSize(theme.FontXS).TextColor(p.TextMuted)
					for _, line := range t.Example {
						ui.Text(c, line).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
					}
				})
				ui.Text(c, "What it does first").FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
				ui.Text(c, t.First).FontSize(theme.FontBase).TextColor(p.TextSecondary).Wrap()
				needs := t.Needs()
				if t.Skill != "" || len(t.Schedules) > 0 || len(needs.Sources()) > 0 {
					theme.HDivider(c, p.BorderSubtle)
					ui.Text(c, "Comes with").FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
					if t.Skill != "" {
						ui.Text(c, "Skill · "+t.Skill).FontSize(theme.FontBase).TextColor(p.TextSecondary)
					}
					for _, a := range t.Schedules {
						ui.Text(c, a.What+" · "+a.When+" · Paused").FontSize(theme.FontBase).TextColor(p.TextSecondary).Wrap()
					}
					// A suggestion, not a status: whether the connector is set up is the bot's to find out
					// once it exists (its Connectors page).
					for _, source := range needs.Sources() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
							ui.Icon(c, templateConnectorIcon(source)).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
							ui.Text(c, templateConnectorName(source)+" · Set up after creation").FontSize(theme.FontBase).TextColor(p.TextSecondary).Wrap()
						})
					}
					for _, e := range needs.Events {
						ui.Text(c, "Can react: "+e.Name).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap().PaddingLeft(22)
					}
				}
				if needs.Setup != "" {
					ui.Column(c).FillWidth().Padding(12).Gap(4).Radius(theme.RadiusMD).Background(p.FillTertiary).Children(func() {
						ui.Text(c, "Needs setup").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted)
						ui.Text(c, needs.Setup).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
					})
				}
			})
		})
		ui.Column(c).FillWidth().Padding(16, 24).Gap(10).Shrink(0).Children(func() {
			ui.Text(c, "Uses local files and information you provide.").FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
			if uikit.Button(c.Key("template-use"), "Use template", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Block: true}).Clicked() {
				d.useTemplate(t)
			}
		})
	})
}

func (d *NewBotDraft) templateParts(c *ui.Context, p theme.Palette, busy bool) {
	t := d.Template
	toggle := func(label string, on *bool) {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).Grow(1).MinWidth(0).Wrap().FontSize(theme.FontSM).TextColor(p.TextSecondary)
			uikit.Switch(c.Key(label), on, p, uikit.SwitchProps{Label: label, Size: theme.SizeSM, Disabled: busy})
		})
	}
	if t.Skill != "" {
		toggle("Skill · "+t.Skill, &d.WithSkill)
	}
	for i, a := range t.Schedules {
		toggle(fmt.Sprintf("%s · %s · Paused", a.What, a.When), &d.WithSchedules[i])
	}
}
