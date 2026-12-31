package chatpane

import (
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func automationRunHeading(b *orcarpc.ChatBody) string {
	if b.Kind == "automation-run-not-started" && b.ChatRunNotStarted != nil && b.Run != nil {
		return "Couldn't start " + b.Run.Automation.Name
	}
	if b.AutomationRun == nil {
		return ""
	}
	lead := "Scheduled"
	switch b.AutomationRun.Trigger {
	case "manual":
		lead = "Run now"
	case "event":
		lead = "Event"
	}
	return lead + " · " + b.AutomationRun.Automation.Name
}

// Keep the host's prompt out of the owner's message bubbles. Reveal its exact
// contents as plain text (which may include untrusted event text), not markup.
func (r item) renderAutomationRun() {
	p := r.p
	open := follow(r.s, func() bool { return r.s.open(r.id, false) })
	heading := r.textMemo(func(it *orcarpc.ChatItem) string { return automationRunHeading(&it.Body) })
	failed := r.held().Body.Kind == "automation-run-not-started"
	ink := p.TextSecondary
	if failed {
		ink = p.Danger
	}
	ui.Column().Style(style.Width(style.Fill), style.PaddingY(3), style.Gap(6)).Children(func() {
		rowLine(heading.Get, true).OnClick(r.toggle).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(rowGap), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.Clock).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(ink), style.NoShrink(true))
				ui.Text(heading).Style(style.Grow(1), style.MinWidth(0), style.FontSize(theme.FontSM), style.TextColor(ink), style.SingleLine(true)).Tooltip(heading)
				chevron(open, p)
			})
		})
		ui.Show(open.Get, func() {
			ui.Column().Style(style.Width(style.Fill), style.PaddingLeft(rowIndent), style.Gap(8)).Children(func() {
				if failed {
					ui.Text(func() string { return r.body().Error }).Style(style.FontSize(theme.FontSM), style.TextColor(p.Danger)).Selectable()
				}
				ui.Text(func() string {
					if failed {
						return r.body().Text
					}
					return r.body().MessageText()
				}).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary)).Selectable()
				if r.cb.OnOpenAutomationRun != nil {
					record := func() *orcarpc.ChatAutomationRun {
						b := r.body()
						if failed {
							return b.Run
						}
						return b.AutomationRun
					}
					ui.Show(func() bool {
						run := record()
						return run != nil && run.Automation.ID != "" && run.RunID != ""
					}, func() {
						uikit.Button("View run", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, TrailingIcon: icons.ExternalLink}).OnClick(func() {
							if run := record(); run != nil {
								r.cb.OnOpenAutomationRun(run.Automation.ID, run.RunID)
							}
						})
					})
				}
			})
		})
		if failed {
			r.renderRunRetry()
		}
	})
}

func (r item) renderRunRetry() {
	card := r.held().Body.ChatRunNotStarted
	// Like Orca, only a wait needs this action. Recurring automations still have Run now.
	if r.cb.OnSendRunAgain == nil || !card.ForOwner() || card.Run.Wait == nil {
		return
	}
	runID := card.Run.RunID
	busy, sent := ui.NewSignal(false), ui.NewSignal(false)
	retried := follow(r.s, func() bool { return r.s.tl.runSentAgain[runID] })
	ui.Row().Style(style.PaddingLeft(rowIndent)).Children(func() {
		ui.DynamicOn(func() string {
			if sent.Get() || retried.Get() || r.body().SentAgain {
				return "Sent again"
			}
			if r.body().RetrySpent {
				return "Couldn't send again"
			}
			return ""
		}, func(status string) {
			if status != "" {
				ui.Text(status).Style(style.FontSize(theme.FontXS), style.TextColor(r.p.TextMuted))
				return
			}
			uikit.Button("Send again", r.p, uikit.ButtonProps{Size: theme.SizeSM, Icon: icons.RotateCcw, Disabled: busy.Get}).OnClick(func() {
				if ui.Untrack(busy.Get) {
					return
				}
				busy.Set(true)
				r.cb.OnSendRunAgain(r.s.SessionID, runID, func(err error) {
					sent.Set(err == nil)
					busy.Set(false)
				})
			})
		})
	})
}
