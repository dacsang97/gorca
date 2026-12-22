package automations

import (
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
	p := v.p
	templates := StarterTemplates()
	ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MinHeight(520), style.Align(style.Center), style.Justify(style.Center), style.Padding(32, 24)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(720), style.Gap(28), style.Align(style.Center)).Children(func() {
				// Hero lead
				ui.Column().Style(style.MaxWidth(480), style.Gap(10), style.Align(style.Center)).Children(func() {
					ui.Row().Style(style.Width(40), style.Height(40), style.Radius(theme.RadiusLG), style.Background(p.FillTertiary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
						ui.Icon(icons.CalendarClock).Style(style.Width(19), style.Height(19), style.TextColor(p.TextSecondary))
					})
					ui.Text("Automate recurring repo work").Style(style.FontSize(theme.FontXL), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.TextAlign(style.Center), style.Balance(true))
					ui.Text("Schedule coding agents to audit dependencies, review landed commits, or triage CI on a 24/7 daemon schedule.").
						Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.TextAlign(style.Center), style.Pretty(true))
					ui.Box().Style(style.Height(2))
					uikit.Button("Create First Automation", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Icon: icons.Plus}).
						Key("empty-new-auto").OnClick(func() { v.openCreate(nil) })
				})

				// Starter templates 2×2 grid (left-aligned editorial cards)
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
					ui.Text(tpl.Category).Style(style.FontSize(theme.FontXS-0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextMuted), style.SingleLine(true))
					ui.Text(tpl.ScheduleBadge).Style(style.FontSize(theme.FontXS), tnum, style.TextColor(p.TextSecondary), style.SingleLine(true))
				})
				ui.Text(tpl.Name).Style(style.FontSize(theme.FontBase+0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.SingleLine(true))
				ui.Text(tpl.Description).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.Pretty(true))
			})
		})
}
