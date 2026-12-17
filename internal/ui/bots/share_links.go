package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// RenderSharedLinksSection is the Shared links manager for a bot, exported so Phase 7's Settings
// page can embed it. GOrca's share transport is a local sanitized snapshot file under the profile:
// anyone who can read that local artifact file can copy the bot, just as anyone with an Orca link
// can copy a shared bot. A blocked candidate (a detected secret/token) can never be published.
func RenderSharedLinksSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Shared links", "Anyone with the link can make a copy of "+b.Name+". GOrca shares a sanitized local snapshot file on this computer.", p, func() {
		if s.ShareErr != "" {
			ui.Text(c, s.ShareErr).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
		}
		d := s.Detail(b.ID)
		cand := d.ShareCandidate
		if cand != nil {
			ui.Text(c, "Prepared share").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary)
			if cand.Bot.Purpose != "" {
				ui.Text(c, cand.Bot.Purpose).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
			}
			if len(cand.Flags) > 0 {
				for _, f := range cand.Flags {
					label := shareFlagLabel(f)
					if f.Kind == "secret" {
						ui.Text(c, "Secret found: "+label).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
					} else {
						ui.Text(c, "Check: "+label).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
					}
				}
			}
			if cand.Blocked {
				ui.Text(c, "Remove the secret to publish.").FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
				uikit.Button(c.Key("share-blocked-"+b.ID), "Publish link", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: true})
			} else {
				if uikit.Button(c.Key("share-publish-"+b.ID), "Publish link", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() && cb.OnPublishShare != nil {
					cb.OnPublishShare(b, cand.CandidateID, cand.Bot.SetupNote)
				}
			}
		}
		if len(d.Shares) == 0 {
			if cand == nil {
				ui.Text(c, "Not shared").FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
				if uikit.Button(c.Key("share-prepare-"+b.ID), "Share bot…", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Clicked() && cb.OnPrepareShare != nil {
					cb.OnPrepareShare(b)
				}
			}
			return
		}
		for _, sh := range d.Shares {
			sh := sh
			title := b.Name + " is shared"
			if sh.DisplayName != "" && sh.DisplayName != b.Name {
				title = sh.DisplayName + " is shared"
			}
			detail := sh.URL
			if detail == "" {
				detail = "Local share artifact"
			}
			uikit.SettingRow(c, title, detail, nil, p, func() {
				if uikit.Button(c.Key("share-update-"+sh.ID), "Update link", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: sh.PinnedVersionID == ""}).Clicked() && cb.OnUpdateShare != nil {
					cb.OnUpdateShare(b, sh)
				}
				if uikit.Button(c.Key("share-stop-"+sh.ID), "Stop sharing", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnStopShare != nil {
					cb.OnStopShare(b, sh.ID)
				}
			})
		}
	})
}

func shareFlagLabel(f ShareFlag) string {
	where := strings.TrimSpace(f.Where)
	if where == "" {
		where = "the shared files"
	}
	if f.Line > 0 {
		return fmt.Sprintf("%s in %s, line %d", f.Kind, where, f.Line)
	}
	return fmt.Sprintf("%s in %s", f.Kind, where)
}
