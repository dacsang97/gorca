package chatpane

import (
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// renderAutomationResult renders Orca's collapsible NativeChatAutomationResultRow in a bot chat:
// "<Scheduled|Event> · <AutomationName> · <finished|couldn't finish>", expanding to the run's
// Markdown result and whether the bot has read it in a subsequent turn.
func (r item) renderAutomationResult() {
	s, p := r.s, r.p
	open := follow(s, func() bool { return s.open(r.id, false) })

	noteOf := func(it *orcarpc.ChatItem) orcarpc.ChatAutomationResult {
		if it != nil && it.Body.AutomationResult != nil {
			return *it.Body.AutomationResult
		}
		return orcarpc.ChatAutomationResult{}
	}
	lead := r.textMemo(func(it *orcarpc.ChatItem) string {
		switch noteOf(it).Trigger {
		case "event":
			return "Event"
		case "manual":
			return "Manual"
		}
		return "Scheduled"
	})
	name := r.textMemo(func(it *orcarpc.ChatItem) string {
		n := strings.TrimSpace(noteOf(it).AutomationName)
		if n == "" {
			return "Automation"
		}
		return n
	})
	failed := ui.NewMemo(func() bool {
		return noteOf(r.it.Get()).Outcome != "finished"
	})
	status := r.textMemo(func(it *orcarpc.ChatItem) string {
		if noteOf(it).Outcome == "finished" {
			return "finished"
		}
		return "couldn't finish"
	})
	when := r.textMemo(func(it *orcarpc.ChatItem) string {
		at := noteOf(it).At
		if at <= 0 && it != nil {
			at = it.ObservedAt
		}
		if at <= 0 {
			return ""
		}
		return time.UnixMilli(at).Local().Format("15:04")
	})
	result := r.textMemo(func(it *orcarpc.ChatItem) string {
		res := strings.TrimSpace(noteOf(it).Result)
		if res == "" {
			return "(No output)"
		}
		return res
	})
	readNote := r.textMemo(func(it *orcarpc.ChatItem) string {
		note := noteOf(it)
		botName := strings.TrimSpace(note.BotName)
		if botName == "" {
			botName = "The bot"
		}
		if strings.TrimSpace(note.ReadWith) != "" {
			return botName + " read this"
		}
		return botName + " hasn't seen this yet"
	})
	ariaLabel := func() string {
		return lead.Get() + " · " + name.Get() + " · " + status.Get()
	}

	ui.Column().Style(style.Width(style.Fill), style.PaddingY(3), style.Gap(6)).Children(func() {
		line := rowLine(ariaLabel, true).OnClick(r.toggle)
		line.Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(rowGap), style.Align(style.Center)).Children(func() {
				ui.DynamicOn(func() string {
					if failed.Get() {
						return "failed:" + lead.Get()
					}
					return lead.Get()
				}, func(kind string) {
					glyph := icons.Clock
					if strings.HasSuffix(kind, "Event") {
						glyph = icons.Zap
					}
					ink := p.TextMuted
					if strings.HasPrefix(kind, "failed:") {
						ink = p.Danger
					}
					ui.Icon(glyph).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(ink), style.NoShrink(true))
				})
				ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(5), style.Align(style.Center)).Children(func() {
					ui.Text(func() string { return lead.Get() + " ·" }).
						Style(style.FontSize(theme.FontSM), rowInk(p.TextMuted, p.TextSecondary), style.SingleLine(true), style.NoShrink(true))
					ui.Text(name).
						Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), rowInk(p.TextPrimary, p.TextPrimary), style.SingleLine(true), style.Shrink(1), style.MinWidth(0)).
						Tooltip(name)
					ui.Text(func() string { return "· " + status.Get() }).
						Style(style.FontSize(theme.FontSM), style.TextColor(func() style.Color {
							if failed.Get() {
								return p.Danger
							}
							return p.TextMuted
						}), style.SingleLine(true), style.NoShrink(true))
				})
				ui.Show(func() bool { return when.Get() != "" }, func() {
					ui.Text(when).Style(style.FontSize(theme.FontXS), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
				})
				chevron(open, p)
			})
		})
		ui.Show(open.Get, func() {
			ui.Column().Style(style.Width(style.Fill), style.PaddingLeft(rowIndent)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(8), style.Radius(theme.RadiusMD), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
					ui.DynamicOn(result.Get, func(md string) {
						markdown.View(s.itemLinks(func() string { return md }), &s.MDOpts).Style(style.Width(style.Fill))
					})
					ui.Row().Style(style.Width(style.Fill), style.Gap(theme.Space2), style.Align(style.Center)).Children(func() {
						ui.Text(readNote).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.MinWidth(0), style.Grow(1))
						if r.cb.OnOpenAutomationRun != nil {
							ui.Show(func() bool {
								n := noteOf(r.it.Get())
								return n.AutomationID != "" && n.RunID != ""
							}, func() {
								uikit.Button("View run", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, TrailingIcon: icons.ExternalLink}).OnClick(func() {
									n := noteOf(r.it.Get())
									r.cb.OnOpenAutomationRun(n.AutomationID, n.RunID)
								})
							})
						}
					})
				})
			})
		})
	})
}
