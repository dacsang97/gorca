package bots

import (
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

var lookAroundFrequencies = []struct{ Key, Label string }{
	{"every-4h", "Every 4 hours (weekdays 8–20)"},
	{"every-2h", "Every 2 hours (weekdays 8–20)"},
	{"twice-daily", "Twice a day (8 and 13)"},
	{"mornings", "Mornings (8)"},
}

// renderLookAroundSection draws the bot's Look around settings: on/off, how often, weekdays only,
// what to look for, Look now, last/next look state, usage-limit stop note, Up next suggestions
// with Start/Dismiss and its seen/unseen marker. Writes happen only from clicks or Save.
func renderLookAroundSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	up := d.UpNext
	every := b.LookAroundEvery
	if every == "" {
		every = "every-4h"
	}
	on := b.LookAroundOn
	weekdays := b.LookAroundWeekdaysOnly
	uikit.SectionGroup(c, "Look around", "Read connected apps and projects to suggest next steps. No posts or file changes.", p, func() {
		ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Background(p.BgSurface).Children(func() {
			uikit.SettingRow(c, "Look around", map[bool]string{true: "On", false: "Off"}[on], nil, p, func() {
				if uikit.Switch(c.Key("lookaround-"+b.ID), &on, p, uikit.SwitchProps{Label: "Toggle look around"}) && cb.OnLookAroundUpdate != nil {
					cb.OnLookAroundUpdate(b, map[string]any{"on": on})
				}
			})
			if on {
				ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					for _, f := range lookAroundFrequencies {
						f := f
						if uikit.Button(c.Key("lookaround-every-"+b.ID+"-"+f.Key), f.Label, p, uikit.ButtonProps{Variant: btnVariant(every == f.Key), Size: theme.SizeSM}).Clicked() && cb.OnLookAroundUpdate != nil {
							cb.OnLookAroundUpdate(b, map[string]any{"every": f.Key})
						}
					}
				})
				uikit.SettingRow(c, "Weekdays only", "Skip weekends.", nil, p, func() {
					if uikit.Switch(c.Key("lookaround-weekdays-"+b.ID), &weekdays, p, uikit.SwitchProps{Label: "Toggle weekdays only"}) && cb.OnLookAroundUpdate != nil {
						cb.OnLookAroundUpdate(b, map[string]any{"weekdaysOnly": weekdays})
					}
				})
				// Focus text: Save sends it explicitly (never on render).
				key := "focus:" + b.ID
				if s.FocusDraftFor != b.ID {
					s.FocusDraft, s.FocusDraftFor = b.LookAroundFocus, b.ID
				}
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					draft := s.FocusDraft
					ui.Box(c).Grow(1).MinWidth(0).Children(func() {
						uikit.Input(c.Key(key), &draft, p, uikit.InputProps{Label: "Look for", Placeholder: "PRs waiting on me, questions in #eng, issues due this week", Size: theme.SizeSM})
					})
					s.FocusDraft = draft
					if uikit.Button(c.Key("lookaround-focus-save-"+b.ID), "Save focus", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: strings.TrimSpace(draft) == b.LookAroundFocus}).Clicked() && cb.OnLookAroundUpdate != nil {
						cb.OnLookAroundUpdate(b, map[string]any{"focus": strings.TrimSpace(draft)})
					}
				})
			}
			// State: last look, next look, current running, error.
			state := "Not looked yet."
			unseen := d.UpNextUnseen
			if up != nil {
				if up.State.Running {
					state = "Looking around…"
				} else if up.State.LastLookedAt > 0 {
					state = "Last looked " + time.UnixMilli(up.State.LastLookedAt).Format("Jan 2 15:04")
					if up.State.TookMs > 0 {
						mins := up.State.TookMs / 60000
						if mins < 1 {
							mins = 1
						}
						state += fmt.Sprintf(" · took %d min", mins)
					}
				}
				if up.State.NextAt > 0 {
					state += " · next " + time.UnixMilli(up.State.NextAt).Format("Jan 2 15:04")
				}
				if up.State.Error != "" {
					state += " · " + up.State.Error
				}
				have := 0
				for _, it := range up.Items {
					if it.CreatedAt > up.State.SeenAt {
						have++
					}
				}
				if have > unseen {
					unseen = have
				}
			}
			if b.UsageStop != nil {
				state += " · stops while " + b.UsageStop.Agent + " is at its usage limit"
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, state).FontSize(theme.FontXS).TextColor(p.TextMuted).Grow(1).MinWidth(0).Wrap()
				if unseen > 0 {
					uikit.Tag(c, fmt.Sprintf("%d new", unseen), p, uikit.TagProps{Tone: uikit.ToneAccent})
					if uikit.Button(c.Key("lookaround-seen-"+b.ID), "Mark seen", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnUpNextSeen != nil {
						cb.OnUpNextSeen(b)
					}
				}
				if uikit.Button(c.Key("lookaround-now-"+b.ID), "Look now", p, uikit.ButtonProps{Size: theme.SizeSM, Loading: up != nil && up.State.Running, Disabled: b.Paused}).Clicked() && cb.OnLookNow != nil {
					cb.OnLookNow(b)
				}
			})
			if up == nil || len(up.Items) == 0 {
				ui.Text(c, "No suggestions yet.").FontSize(theme.FontXS).TextColor(p.TextMuted)
				return
			}
			for _, it := range up.Items {
				it := it
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(6, 8).Radius(theme.RadiusSM).Background(p.BgPanel).Border(1, p.BorderSubtle).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, it.Title).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
						if it.Why != "" {
							ui.Text(c, it.Why).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
						}
					})
					if uikit.Button(c.Key("lookaround-start-"+b.ID+"-"+it.ID), "Start", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: b.Paused}).Clicked() && cb.OnSuggestionStart != nil {
						cb.OnSuggestionStart(b, it)
					}
					if uikit.Button(c.Key("lookaround-dismiss-"+b.ID+"-"+it.ID), "Dismiss", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnSuggestionDismiss != nil {
						cb.OnSuggestionDismiss(b, it)
					}
				})
			}
		})
	})
}
