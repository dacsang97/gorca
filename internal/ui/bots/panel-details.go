package bots

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func findAutomation(d *Detail, id string) *Automation {
	if i := slices.IndexFunc(d.Automations, func(a Automation) bool { return id != "" && a.ID == id }); i >= 0 {
		return &d.Automations[i]
	}
	return nil
}

func findSuggestion(d *Detail, id string) *Suggestion {
	if i := slices.IndexFunc(d.Suggestions, func(x Suggestion) bool { return id != "" && x.ID == id }); i >= 0 {
		return &d.Suggestions[i]
	}
	return nil
}

// panelScroll is the body of a page opened from the bot's panel.
func (v *view) panelScroll(key string, body func()) {
	ui.ScrollView().Key(key).Style(fill, style.Height(style.Fill)).Children(func() {
		ui.Column().Style(fill, style.Padding(theme.Space3), style.Gap(theme.Space3)).Children(body)
	})
}

func (v *view) panelTitle(text func() string) {
	ui.Text(text).Style(style.FontSize(theme.FontMD), semibold, style.TextColor(v.p.TextPrimary))
}

func (v *view) automationPage(id string) {
	p := v.p
	a := v.automation(id)
	v.panelBack(choose(ui.Untrack(a).Wait, "One-time wait", "Automation"))
	v.panelScroll(id, func() {
		v.panelTitle(func() string { return a().Name })
		v.automationFacts(a, newClock())
		ui.Show(func() bool { return a().Wait }, func() {
			v.panelNote(func() string {
				if a().Deadline == 0 {
					return "Runs once on the first match or when the wait expires after seven days."
				}
				if a().Events == "" {
					return "Runs once at the deadline."
				}
				return "Runs once on the first match or at the deadline, whichever comes first."
			})
		})
		ui.Show(func() bool { return a().Prompt != "" }, func() {
			ui.Text(func() string { return a().Prompt }).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary)).Selectable()
		})
		ui.Show(func() bool { return a().Precheck != "" }, func() {
			v.inset("Precheck", func() {
				ui.Text(func() string { return a().Precheck }).Style(style.Padding(theme.Space2), style.Font("monospace"), v.small(p.TextSecondary)).Selectable()
			})
		})
		ui.Row().Style(fill, style.Wrap(true), style.Gap(theme.Space1)).Children(func() { v.automationActions(a, v.itemsByAutomation()) })
		v.action("all-tasks", "All automations", nil, func() { v.cb.OnTab(TabSchedules) })
	})
}

func (v *view) suggestionPage(id string) {
	last := Suggestion{ID: id}
	x := rx.Derive(func() Suggestion {
		if x := findSuggestion(v.detail(), id); x != nil {
			last = *x
		}
		return last
	}).Get
	v.panelBack("Up next")
	v.panelScroll(id, func() {
		v.panelTitle(func() string { return x().Title })
		ui.Text(func() string { return x().Why }).Style(style.FontSize(theme.FontBase), style.TextColor(v.p.TextSecondary)).Selectable()
		// What Start would put in the message box, shown before it does.
		ui.Show(func() bool { return x().Ask != "" }, func() {
			v.inset("Start sends this to the bot", func() {
				ui.Text(func() string { return x().Ask }).Style(style.Padding(theme.Space2), style.FontSize(theme.FontBase), style.TextColor(v.p.TextPrimary)).Selectable()
			})
		})
		ui.Row().Style(style.Gap(theme.Space2)).Children(func() {
			v.suggestionActions(id, func() bool { return v.bot().Paused })
		})
	})
}
