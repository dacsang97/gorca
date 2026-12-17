package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// RenderAccessRequests lists the waiting "Request access" asks for a bot with Review / Decline.
// Review opens the confirm modal (RenderAccessRequestModal), where Give access is explicit.
func RenderAccessRequests(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	requests := s.AccessRequestsForBot(b.ID)
	if len(requests) == 0 {
		return
	}
	ui.Text(c, "Asking for access").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary)
	for _, req := range requests {
		req := req
		who := req.DisplayName()
		where := req.Source
		if req.WorkspaceName != "" {
			where += " (" + req.WorkspaceName + ")"
		}
		detail := "Asks from " + where + ". They will act as you on this computer."
		uikit.SettingRow(c, who, detail, nil, p, func() {
			if uikit.Button(c.Key("access-review-"+req.RequestID), "Review", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() {
				s.AccessConfirmID = req.RequestID
			}
			if uikit.Button(c.Key("access-decline-"+req.RequestID), "Decline", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnDecideAccessRequest != nil {
				cb.OnDecideAccessRequest(req, "declined")
			}
		})
	}
}

// RenderAccessRequestModal draws the owner's Give access confirm for the selected waiting request.
// It never decides on its own: callbacks fire only from the explicit buttons.
func RenderAccessRequestModal(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	req := s.PendingAccessRequest()
	if req == nil {
		return
	}
	botName := req.BotID
	for _, b := range s.Bots {
		if b.ID == req.BotID {
			botName = b.Name
			break
		}
	}
	open := true
	decision := ""
	uikit.Modal(c, &open, p, uikit.ModalProps{
		Title:    "Give " + req.DisplayName() + " access to " + botName + "?",
		Subtitle: "They’ll act as you on this computer.",
		Width:    520,
		NoFooter: true,
		OnClose: func() {
			s.AccessConfirmID = ""
		},
	}, func() {
		where := req.Source
		if req.WorkspaceName != "" {
			where += " (" + req.WorkspaceName + ")"
		}
		ui.Text(c, req.DisplayName()+" · "+where).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		if id := firstNonempty(req.Requester.Handle, req.Requester.Detail); id != "" && id != req.DisplayName() {
			ui.Text(c, "Their account: "+id).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		}
		ui.Text(c, "What they can do").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary)
		for _, line := range []string{
			"Run commands and change files",
			"Use your connected accounts",
			"Approve its prompts",
		} {
			ui.Text(c, "· "+line).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		}
		ui.Text(c, "Their requests use your access, not their own. You can remove them from Who can ask at any time.").
			FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
		RenderPhoneAccessNote(c, s, p)
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			if uikit.Button(c.Key("access-give"), "Give access", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() {
				decision = "granted"
				s.AccessConfirmID = ""
			}
			if uikit.Button(c.Key("access-modal-decline"), "Decline", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				decision = "declined"
				s.AccessConfirmID = ""
			}
			if uikit.Button(c.Key("access-modal-cancel"), "Cancel", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				s.AccessConfirmID = ""
			}
		})
	})
	if !open && s.AccessConfirmID == req.RequestID {
		s.AccessConfirmID = ""
	}
	if decision != "" && cb.OnDecideAccessRequest != nil {
		cb.OnDecideAccessRequest(*req, decision)
	}
}

// AccessRequestCount is the number of waiting requests, used by tests and badges.
func AccessRequestCount(s *State, botID string) int {
	if s == nil {
		return 0
	}
	n := 0
	for _, r := range s.AccessRequests {
		if botID == "" || r.BotID == botID {
			n++
		}
	}
	return n
}
