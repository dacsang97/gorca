package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// RenderOfferCards draws a bot's open Create bot / Connect cards in its chat. Nothing is created
// or connected until the owner presses the primary button (Create bot / Connect handled by the
// callback); rendering itself never fires a callback.
func RenderOfferCards(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	offers := s.Detail(b.ID).Offers
	if len(offers) == 0 {
		return
	}
	for _, offer := range offers {
		offer := offer
		if offer.Kind == "connector" {
			source := offer.Source()
			if source == "" {
				source = "a connector"
			}
			ui.Column(c).FillWidth().Padding(12, 14).Gap(6).Radius(theme.RadiusMD).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
				ui.Text(c, "Connect "+source).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
				ui.Text(c, "Proposed by "+b.Name+" · nothing connects until you set it up in Connectors.").
					FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
				if uikit.Button(c.Key("offer-dismiss-"+offer.OfferID), "Not now", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnDismissOffer != nil {
					cb.OnDismissOffer(b, offer)
				}
			})
			continue
		}
		name := offer.Name()
		if name == "" {
			name = "New bot"
		}
		ui.Column(c).FillWidth().Padding(12, 14).Gap(6).Radius(theme.RadiusMD).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
			ui.Text(c, name).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			if purpose := offer.Purpose(); purpose != "" {
				ui.Text(c, purpose).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
			}
			line := "Proposed by " + b.Name
			if agent := offer.Agent(); agent != "" {
				line += " · runs on " + agent
			} else {
				line += " · runs on " + firstNonempty(b.Agent, "your agent")
			}
			ui.Text(c, line).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			if s.OfferErr != "" {
				ui.Text(c, s.OfferErr).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
			}
			ui.Row(c).Gap(8).Children(func() {
				if uikit.Button(c.Key("offer-create-"+offer.OfferID), "Create bot", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() && cb.OnAcceptOffer != nil {
					cb.OnAcceptOffer(b, offer)
				}
				if uikit.Button(c.Key("offer-dismiss-"+offer.OfferID), "Not now", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnDismissOffer != nil {
					cb.OnDismissOffer(b, offer)
				}
			})
		})
	}
}

// OfferSummary is a small text helper for tests and accessibility labels.
func OfferSummary(o BotOffer) string {
	if o.Kind == "connector" {
		return "Connect " + strings.TrimSpace(o.Source())
	}
	return strings.TrimSpace(o.Name())
}
