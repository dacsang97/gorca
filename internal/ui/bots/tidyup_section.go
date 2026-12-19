package bots

import (
	"fmt"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func tidyUpSchedule(b Bot) (every, at string) {
	every, at = b.TidyUpEvery, b.TidyUpAt
	if every == "" {
		every = "night"
	}
	if at == "" {
		at = "03:00"
	}
	return every, at
}

// renderTidyUpSection draws memory upkeep: on/off, nightly/weekly/off mode, run after time,
// Tidy now, the last run's review with its skipped lines and Undo, and the turned-off note.
func renderTidyUpSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	view := d.TidyUp
	every, at := tidyUpSchedule(b)
	on := b.TidyUpOn
	uikit.SectionGroup(c, "Memory upkeep", "Moves old or detailed lines out of MEMORY.md into memory/archive.md or topic files (you can undo it).", p, func() {
		ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Background(p.BgSurface).Children(func() {
			if b.Agent != "claude" {
				ui.Text(c, "Memory upkeep requires Claude.").FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
				return
			}
			uikit.SettingRow(c, "Nightly tidy-up", tidyUpDetail(on, every, at), nil, p, func() {
				if uikit.Switch(c.Key("tidyup-"+b.ID), &on, p, uikit.SwitchProps{Label: "Toggle nightly tidy-up"}) && cb.OnSetTidyUp != nil {
					cb.OnSetTidyUp(b, on, every, at)
				}
			})
			ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				if uikit.Button(c.Key("tidyup-night-"+b.ID), "Nightly", p, uikit.ButtonProps{Variant: btnVariant(on && every == "night"), Size: theme.SizeSM}).Clicked() && cb.OnSetTidyUp != nil {
					cb.OnSetTidyUp(b, true, "night", at)
				}
				if uikit.Button(c.Key("tidyup-week-"+b.ID), "Weekly", p, uikit.ButtonProps{Variant: btnVariant(on && every == "week"), Size: theme.SizeSM}).Clicked() && cb.OnSetTidyUp != nil {
					cb.OnSetTidyUp(b, true, "week", at)
				}
				if uikit.Button(c.Key("tidyup-off-"+b.ID), "Off", p, uikit.ButtonProps{Variant: btnVariant(!on), Size: theme.SizeSM}).Clicked() && cb.OnSetTidyUp != nil {
					cb.OnSetTidyUp(b, false, every, at)
				}
				ui.Box(c).Grow(1)
				busy := view != nil && view.Running
				if uikit.Button(c.Key("tidyup-now-"+b.ID), "Tidy now", p, uikit.ButtonProps{Size: theme.SizeSM, Loading: busy, Disabled: b.Paused}).Clicked() && cb.OnTidyUpNow != nil {
					cb.OnTidyUpNow(b)
				}
			})
			if view != nil && view.TurnedOff != "" {
				ui.Text(c, "Turned off after repeated failures. Last error: "+view.TurnedOff).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
			}
			if view != nil && view.Error != "" && view.TurnedOff == "" {
				ui.Text(c, "Last tidy-up error: "+view.Error).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
			}
			if view != nil && view.Last != nil {
				last := view.Last
				ui.Column(c).FillWidth().Padding(8, 10).Gap(4).Radius(theme.RadiusSM).Background(p.BgPanel).Border(1, p.BorderSubtle).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						title := fmt.Sprintf("Last tidy-up · %d moved · %d merged · %d skipped", last.Moved, last.Merged, len(last.Skipped))
						if last.At > 0 {
							title += " · " + time.UnixMilli(last.At).Format("Jan 2 15:04")
						}
						ui.Text(c, title).FontSize(theme.FontSM).TextColor(p.TextPrimary).Grow(1).MinWidth(0).Wrap()
						if last.Undone {
							uikit.Tag(c, "Undone", p, uikit.TagProps{Tone: uikit.ToneNeutral})
						} else if last.RowID != "" {
							if uikit.Button(c.Key("tidyup-undo-"+b.ID), "Undo tidy-up", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnTidyUpUndo != nil {
								cb.OnTidyUpUndo(b, last.RowID)
							}
						}
					})
					for _, skip := range last.Skipped {
						ui.Text(c, "Skipped: "+skip).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
					}
				})
			} else if view != nil {
				ui.Text(c, "No completed runs yet.").FontSize(theme.FontXS).TextColor(p.TextMuted)
			}
		})
	})
}

func tidyUpDetail(on bool, every, at string) string {
	if !on {
		return "Off"
	}
	if every == "week" {
		return "Every 7 days after " + at
	}
	return "Every night after " + at
}
