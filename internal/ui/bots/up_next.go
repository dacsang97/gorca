package bots

import (
	"fmt"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderUpNext draws Up next from Look around: state, unseen mark, Look now, and each suggestion
// with Start and Dismiss. It draws nothing when Look around is off and there is no loaded Up next.
func renderUpNext(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	up := d.UpNext
	if !b.LookAroundOn && up == nil {
		return
	}
	unseen := d.UpNextUnseen
	if up != nil {
		n := 0
		for _, it := range up.Items {
			if it.CreatedAt > up.State.SeenAt {
				n++
			}
		}
		if n > unseen {
			unseen = n
		}
	}
	uikit.SectionGroup(c, "Up next", "What "+b.Name+" found waiting on you when it looked around (read-only).", p, func() {
		ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Background(p.BgSurface).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				stateText := "Look around is off"
				if b.LookAroundOn {
					stateText = "Look around on"
				}
				if up != nil && up.State.Running {
					stateText = "Looking around…"
				} else if up != nil && up.State.LastLookedAt > 0 {
					stateText = "Last looked " + time.UnixMilli(up.State.LastLookedAt).Format("Jan 2 15:04")
				}
				ui.Text(c, stateText).FontSize(theme.FontSM).TextColor(p.TextSecondary).Grow(1).MinWidth(0)
				if unseen > 0 {
					uikit.Tag(c, fmt.Sprintf("%d new", unseen), p, uikit.TagProps{Tone: uikit.ToneAccent})
				}
				if uikit.Button(c.Key("upnext-look-"+b.ID), "Look now", p, uikit.ButtonProps{Size: theme.SizeSM, Loading: up != nil && up.State.Running, Disabled: b.Paused}).Clicked() && cb.OnLookNow != nil {
					cb.OnLookNow(b)
				}
				if unseen > 0 {
					if uikit.Button(c.Key("upnext-seen-"+b.ID), "Mark seen", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnUpNextSeen != nil {
						cb.OnUpNextSeen(b)
					}
				}
			})
			if up != nil && up.State.Error != "" {
				ui.Text(c, "Look around: "+up.State.Error).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
			}
			if b.UsageStop != nil {
				ui.Text(c, "Look around stops while "+b.UsageStop.Agent+" is at its usage limit.").FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			}
			if up == nil || len(up.Items) == 0 {
				ui.Text(c, "No suggestions yet.").FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
				return
			}
			for _, it := range up.Items {
				it := it
				ui.Column(c).FillWidth().Padding(8, 10).Gap(4).Radius(theme.RadiusSM).Background(p.BgPanel).Border(1, p.BorderSubtle).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, it.Title).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Grow(1).MinWidth(0).Wrap()
						if it.Source != "" {
							uikit.Tag(c, it.Source, p, uikit.TagProps{Tone: uikit.ToneNeutral})
						}
						if uikit.Button(c.Key("suggestion-start-"+b.ID+"-"+it.ID), "Start", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: b.Paused}).Clicked() && cb.OnSuggestionStart != nil {
							cb.OnSuggestionStart(b, it)
						}
						if uikit.Button(c.Key("suggestion-dismiss-"+b.ID+"-"+it.ID), "Dismiss", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnSuggestionDismiss != nil {
							cb.OnSuggestionDismiss(b, it)
						}
					})
					if it.Why != "" {
						ui.Text(c, it.Why).FontSize(theme.FontXS).TextColor(p.TextSecondary).Wrap()
					}
				})
			}
		})
	})
}
