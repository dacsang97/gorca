package automations

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Mixing a pair of adaptive colors takes one of the few the process has.
var (
	templateCardHover   = theme.LayerAlpha(theme.Colors.BgSurface, theme.Colors.FillTertiary)
	templateCardPressed = theme.LayerAlpha(theme.Colors.BgSurface, theme.Colors.FillSecondary)
)

func (v *view) emptyState() {
	ui.Show(v.has(func() bool {
		return v.s.ActiveFilterCount() > 0 || strings.TrimSpace(v.s.SearchQuery.Get()) != ""
	}), func() {
		v.filterChips()
		v.noMatchingAutomations()
	}, v.automationStarters)
}

func (v *view) noMatchingAutomations() {
	s := v.s
	searching := func() bool { return strings.TrimSpace(s.SearchQuery.Get()) != "" }
	botOnly := v.has(func() bool { return s.FilterBotID != "" && s.ActiveFilterCount() == 1 && !searching() })
	uikit.EmptyState(icons.Search, func() string {
		if botOnly() {
			return "No automations for this bot"
		}
		if searching() {
			return "No matching automations"
		}
		return "No automations match these filters"
	}, func() string {
		if botOnly() {
			return "Clear the bot filter to see automations across all hosts."
		}
		if searching() {
			return "Try a different name, project, agent, or phrase from the prompt."
		}
		return "Remove a filter above or clear them all to see every automation."
	}, "Clear search and filters", v.p, v.clearSearchAndFilters)
}

func (v *view) automationStarters() {
	p := v.p
	templates := StarterTemplates()
	ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MinHeight(520), style.Align(style.Center), style.Justify(style.Center), style.Padding(32, 24)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(720), style.Gap(28), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.MaxWidth(480), style.Gap(10), style.Align(style.Center)).Children(func() {
					ui.Row().Style(style.Width(40), style.Height(40), style.Radius(theme.RadiusLG), style.Background(p.FillTertiary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
						ui.Icon(icons.CalendarClock).Style(style.Width(19), style.Height(19), style.TextColor(p.TextSecondary))
					})
					ui.Text("Schedule your first automation").Style(style.FontSize(theme.FontXL), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.TextAlign(style.Center), style.Balance(true))
					ui.Text("Have an agent review changes, check CI, or triage issues on a schedule. Choose a template to customize the prompt and timing.").
						Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.TextAlign(style.Center), style.Pretty(true))
					ui.Box().Style(style.Height(2))
					uikit.Button("Start from scratch", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Icon: icons.Plus}).
						Key("empty-new-auto").OnClick(func() { v.openCreate(nil) })
				})

				ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center)).Children(func() {
						ui.Box().Style(style.Grow(1), style.Height(1), style.Background(p.Split))
						ui.Text("START FROM A TEMPLATE").Style(style.FontSize(theme.FontXS-0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextMuted), style.SingleLine(true))
						ui.Box().Style(style.Grow(1), style.Height(1), style.Background(p.Split))
					})
					ui.Show(v.atLeast(680), func() {
						for i := 0; i < len(templates); i += 2 {
							ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Stretch)).Children(func() {
								for _, tpl := range templates[i:min(i+2, len(templates))] {
									ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0)).Children(func() { v.templateCard(tpl) })
								}
							})
						}
					}, func() {
						for _, tpl := range templates {
							v.templateCard(tpl)
						}
					})
				})
			})
		})
	})
}

func (v *view) templateCard(tpl AutomationTemplate) {
	p := v.p
	lit := style.Of(style.Background(templateCardHover), style.BorderColor(p.Border))
	ui.ButtonBase().Key("tpl-empty-"+tpl.ID).Label(tpl.Name).OnClick(func() { v.openCreate(&tpl) }).
		Style(style.Width(style.Fill), style.Grow(1), style.Padding(14, 16), style.Radius(theme.RadiusLG), style.Align(style.Start), style.Cursor(style.CursorPointer), theme.ButtonTransition,
			style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Hover(lit), style.Focused(lit),
			style.Pressed(style.Background(templateCardPressed), style.BorderColor(p.BorderStrong))).
		Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Start)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center), style.Gap(8)).Children(func() {
					ui.Text(tpl.Category).Style(v.column, style.Shrink(1), style.MinWidth(0), ellipsis)
					ui.Text(tpl.ScheduleBadge).Style(v.note, tnum, style.TextColor(p.TextSecondary), style.NoShrink(true))
				})
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
					ui.Text(tpl.Name).Style(v.heading, style.Grow(1), style.MinWidth(0), ellipsis)
					ui.Icon(icons.ArrowRight).Style(style.Width(13), style.Height(13), style.TextColor(p.TextMuted), style.NoShrink(true))
				})
				ui.Text(tpl.Description).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.Pretty(true))
			})
		})
}
