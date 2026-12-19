package bots

import (
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderAutomationsTab draws the bot's automations: per-bot or every bot's, pause/resume, next
// run, results-to, run history, the precheck editor, and guidance to create one in chat. The chat
// guidance card calls OpenAutomation to deep-link straight into a highlighted automation.
func renderAutomationsTab(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	page(c, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Automations").FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
			ui.Text(c, "Chat card · "+b.Name).FontSize(theme.FontXS).TextColor(p.TextMuted)
			ui.Box(c).Grow(1)
			all := s.AutomationsAll
			if uikit.Button(c.Key("automations-this"), "This bot", p, uikit.ButtonProps{Variant: btnVariant(!all), Size: theme.SizeSM}).Clicked() {
				s.AutomationsAll = false
			}
			if uikit.Button(c.Key("automations-all"), "All automations", p, uikit.ButtonProps{Variant: btnVariant(all), Size: theme.SizeSM}).Clicked() {
				s.AutomationsAll = true
			}
		})
		uikit.SettingRow(c, "Set one up in chat", "Ask "+b.Name+" in Home Chat, for example \u201cevery weekday at 9\u201d or \u201cwhen a PR opens\u201d. It confirms the schedule and where results go here.", nil, p, nil)
		type row struct {
			bot Bot
			a   Automation
		}
		var rows []row
		if s.AutomationsAll {
			for _, other := range s.Bots {
				for _, a := range s.Detail(other.ID).Automations {
					rows = append(rows, row{other, a})
				}
			}
		} else {
			for _, a := range s.Detail(b.ID).Automations {
				rows = append(rows, row{b, a})
			}
		}
		if len(rows) == 0 {
			uikit.EmptyState(c, icons.Bot, "No automations yet", "Ask "+b.Name+" in chat to run something on a schedule or when something happens; it will show here.", "", p, nil)
			return
		}
		for _, r := range rows {
			renderAutomationCard(c, s, r.bot, r.a, p, cb)
		}
	})
}

func btnVariant(active bool) uikit.ButtonVariant {
	if active {
		return uikit.BtnPrimary
	}
	return uikit.BtnGhost
}

func renderAutomationCard(c *ui.Context, s *State, b Bot, a Automation, p theme.Palette, cb Callbacks) {
	key := "automation-" + b.ID + "-" + a.ID
	d := s.Detail(b.ID)
	focused := s.FocusAutomationID == a.ID
	ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Radius(theme.RadiusMD).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, a.Name).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Grow(1).MinWidth(0)
			if focused {
				uikit.Tag(c, "From chat", p, uikit.TagProps{Tone: uikit.ToneAccent})
			}
			if uikit.Button(c.Key(key+"-pause"), map[bool]string{true: "Pause", false: "Resume"}[a.Enabled], p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnAutomationToggle != nil {
				cb.OnAutomationToggle(b, a, !a.Enabled)
			}
			if cb.OnAutomationDelete != nil {
				if s.DeleteAutomationID != a.ID {
					if uikit.Button(c.Key(key+"-delete"), "Delete", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Label: "Delete " + a.Name}).Clicked() {
						s.DeleteAutomationID = a.ID
					}
				} else {
					if uikit.Button(c.Key(key+"-delete-confirm"), "Confirm delete", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM, Label: "Confirm delete " + a.Name}).Clicked() {
						s.DeleteAutomationID = ""
						cb.OnAutomationDelete(b, a)
					}
					if uikit.Button(c.Key(key+"-delete-cancel"), "Keep", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Label: "Keep " + a.Name}).Clicked() {
						s.DeleteAutomationID = ""
					}
				}
			}
		})
		ui.Text(c, NextRunText(a)+" · "+AutomationLabel(a)).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
		for _, line := range WhenLines(a) {
			ui.Text(c, line).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
		}
		if why := WontFireReason(d, a); why != "" {
			uikit.Tag(c, why, p, uikit.TagProps{Tone: uikit.ToneWarning})
		}
		if a.Prompt != "" {
			ui.Text(c, a.Prompt).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
		}
		// Precheck command (shell outside any permission mode; confirmed by the owner).
		draft, ok := s.PrecheckDrafts[a.ID]
		if !ok {
			draft = a.Precheck
		}
		noDesktop := !s.IsDesktop
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				uikit.Input(c.Key("precheck-"+a.ID), &draft, p, uikit.InputProps{Placeholder: "No precheck", Label: "Precheck for " + a.Name, Size: theme.SizeSM})
			})
			s.PrecheckDrafts[a.ID] = draft
			busyKey := "precheck-set-" + a.ID
			if uikit.Button(c.Key(busyKey), "Set precheck", p, uikit.ButtonProps{Size: theme.SizeSM, Loading: s.Busy[busyKey], Disabled: draft == a.Precheck || noDesktop}).Clicked() && cb.OnSetPrecheck != nil {
				s.Busy[busyKey] = true
				cb.OnSetPrecheck(b, a, draft)
			}
		})
		// Run history.
		runs, loaded := d.AutomationRuns[a.ID]
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if uikit.Button(c.Key(key+"-runs"), "Run history", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Loading: s.Busy[key+"-runs"]}).Clicked() && cb.OnAutomationRuns != nil {
				s.Busy[key+"-runs"] = true
				cb.OnAutomationRuns(b, a)
			}
			if loaded {
				ui.Text(c, "Run history").FontSize(theme.FontXS).TextColor(p.TextMuted)
			}
		})
		if loaded {
			if len(runs) == 0 {
				ui.Text(c, "No runs yet.").FontSize(theme.FontXS).TextColor(p.TextMuted)
			} else {
				for _, run := range runs {
					run := run
					detail := run.Status
					if run.Status == "" {
						detail = "ran"
					}
					if run.ScheduledFor > 0 {
						detail += " · " + time.UnixMilli(run.ScheduledFor).Format("Jan 2 15:04")
					}
					if run.Error != "" {
						detail += " · " + run.Error
					}
					ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextSecondary).Wrap()
				}
			}
		}
	})
}
