package bots

import (
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderBotHome is the Home Chat tab: its identity/origin header, paused banner, bot-turned-off
// line, usage-limit/stop marks, cancelled waits, failed-run Send again cards, the new-bot first
// screen when there are no chats yet, and finally the chat pane itself.
func renderBotHome(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		renderHomeHeader(c, s, b, p, cb)
		if b.Paused {
			renderPausedBanner(c, s, b, p, cb)
		}
		if b.TurnedOff != "" {
			ui.Row(c).FillWidth().Shrink(0).Padding(4, 16).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Info).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, b.TurnedOff).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			})
		}
		if b.UsageStop != nil {
			renderUsageLimitMark(c, s, b, p)
		}
		if waits := s.CancelledWaitsFor(b); len(waits) > 0 {
			renderCancelledWaits(c, waits, p)
		}
		renderRunCards(c, s, b, p, cb)
		tree := s.Detail(b.ID).ChatTree
		if b.FirstRun && len(tree.Chats) == 0 {
			renderFirstScreen(c, s, b, p, cb)
			return
		}
		if cb.RenderChat != nil {
			cb.RenderChat(c, b)
			return
		}
		if len(tree.Chats) == 0 {
			uikit.EmptyState(c, icons.Bot, "Say hi to "+b.Name, "This is "+b.Name+"'s Home Chat. Messages you send here reach it directly.", "", p, nil)
			return
		}
	})
}

// renderHomeHeader is Home Chat's identity strip: picture, name, origin, and Resume.
func renderHomeHeader(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	ui.Row(c).FillWidth().Shrink(0).Padding(8, 16).Gap(8).AlignItems(ui.Center).Background(p.BgChrome).Children(func() {
		renderBotAvatar(c, s, b, 24, p)
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, b.Name).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
			uikit.Tag(c, "Home Chat", p, uikit.TagProps{Tone: uikit.ToneNeutral, Round: true})
		})
		ui.Box(c).Grow(1)
		if b.Paused {
			uikit.StatusBadge(c, "Paused", uikit.ToneWarning, p)
		} else {
			uikit.StatusBadge(c, "Running", uikit.ToneSuccess, p)
		}
		if uikit.Button(c.Key("home-reset-"+b.ID), "Reset chat", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnResetChat != nil {
			cb.OnResetChat(b)
		}
	})
	theme.HDivider(c, p.BorderSubtle)
}

// renderPausedBanner is the warning bar across a paused bot's page with Resume.
func renderPausedBanner(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	uikit.Alert(c, "Paused. Nothing runs for you until you turn it back on.", p, uikit.AlertProps{
		Tone: uikit.ToneWarning, Flush: true,
		Actions: func() {
			if uikit.Button(c.Key("paused-resume-"+b.ID), "Resume", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnPrimary}).Clicked() && cb.OnPause != nil {
				cb.OnPause(b, false)
			}
		},
	})
}

// renderUsageLimitMark shows the usage-limit/stop mark and when it resumes or resets.
func renderUsageLimitMark(c *ui.Context, s *State, b Bot, p theme.Palette) {
	stop := b.UsageStop
	if stop == nil {
		return
	}
	label := "Usage limit: " + stop.Agent + " hit its usage limit"
	if stop.Auto {
		label += " · continues automatically"
	} else {
		label += " · resets"
	}
	if stop.At > 0 {
		label += " " + time.UnixMilli(stop.At).Format("Jan 2 15:04")
	}
	ui.Row(c).FillWidth().Shrink(0).Padding(4, 16).Gap(6).AlignItems(ui.Center).Children(func() {
		uikit.Tag(c, label, p, uikit.TagProps{Tone: uikit.ToneWarning})
	})
}

// renderCancelledWaits lists waits that were cancelled while still waiting.
func renderCancelledWaits(c *ui.Context, waits []CancelledWait, p theme.Palette) {
	ui.Row(c).FillWidth().Shrink(0).Padding(4, 16).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
		for _, cw := range waits {
			uikit.Tag(c, "Cancelled wait · "+cw.AutomationID, p, uikit.TagProps{Tone: uikit.ToneNeutral})
		}
	})
}

// renderRunCards shows a chat's automation run that failed to start with Send again, and marks
// runs stopped on a limit.
func renderRunCards(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	chats := s.ChatsWithRun(b.ID)
	if len(chats) == 0 {
		return
	}
	ui.Column(c).FillWidth().Shrink(0).Padding(6, 16).Gap(6).Children(func() {
		for _, ch := range chats {
			ch := ch
			status := RunField(ch, "status")
			runID := RunField(ch, "runId")
			if runID == "" {
				runID = RunField(ch, "id")
			}
			// A failed start (status failed/error, or a runId present with no status) can be sent again.
			failed := status == "failed" || status == "error" || (status == "" && runID != "")
			if !failed && status != "stopped" && status != "usage-limit" {
				continue
			}
			title := ch.Title
			if title == "" {
				title = "Automation run"
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(8, 10).Radius(theme.RadiusSM).
				Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, title).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
					detail := "Run stopped"
					if failed {
						detail = "This run could not start."
					}
					ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextMuted)
				})
				if autoID := RunField(ch, "automationId"); autoID != "" {
					if uikit.Button(c.Key("run-open-auto-"+b.ID+"-"+ch.ChatID), "Open automation", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnOpenAutomation != nil {
						cb.OnOpenAutomation(b, autoID)
					}
				}
				if failed {
					key := "send-again-" + b.ID + "-" + ch.ChatID
					busy := s.Phase6().SendAgainID == ch.ChatID
					if uikit.Button(c.Key(key), "Send again", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Loading: busy, Disabled: busy || runID == ""}).Clicked() && cb.OnSendRunAgain != nil {
						s.Phase6().SendAgainID = ch.ChatID
						cb.OnSendRunAgain(b, ch, runID)
					}
				} else {
					uikit.Tag(c, "Stopped", p, uikit.TagProps{Tone: uikit.ToneWarning})
				}
			})
		}
	})
}
