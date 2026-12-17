package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// RenderHandToBotModal draws "Hand to bot…": pick a bot for the current workspace/chat, optionally
// say what it should do, and whether it continues in its Home or a new chat. The shell moves the
// workspace and calls bots.takeOver.
func RenderHandToBotModal(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	if !p6.HandOpen {
		return
	}
	open := true
	okDisabled := p6.HandBusy || p6.HandBotID == ""
	confirmed := uikit.Modal(c, &open, p, uikit.ModalProps{
		Title:      "Hand to bot…",
		Subtitle:   "Give this chat's workspace to a bot. Its agents keep running as the bot's workers.",
		Width:      500,
		OkText:     "Hand over",
		CancelText: "Cancel",
		OkDisabled: okDisabled,
		OnClose: func() {
			p6.HandOpen = false
			p6.HandErr = ""
		},
	}, func() {
		if len(s.Bots) == 0 {
			ui.Text(c, "No bots yet. Create a bot first.").FontSize(theme.FontSM).TextColor(p.TextMuted)
			return
		}
		ui.Text(c, "Bot").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
		for _, b := range s.Bots {
			b := b
			selected := p6.HandBotID == b.ID
			label := "Hand to " + b.Name
			if selected {
				label = "Handed to " + b.Name + " ✓"
			}
			if uikit.Button(c.Key("hand-bot-"+b.ID), label, p, uikit.ButtonProps{Variant: btnVar(selected), Size: theme.SizeSM}).Clicked() {
				p6.HandBotID = b.ID
			}
		}
		ui.Text(c, "Goal (optional)").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
		uikit.Input(c.Key("hand-goal"), &p6.HandGoal, p, uikit.InputProps{
			Label: "What should the bot do with it?", Placeholder: "What should the bot do with it?",
		})
		for _, opt := range []struct {
			val   string
			label string
		}{{"new", "Continue in a new chat"}, {"home", "Continue in its Home Chat"}} {
			opt := opt
			selected := (p6.HandNewChat && opt.val == "new") || (!p6.HandNewChat && opt.val == "home")
			lbl := opt.label
			if selected {
				lbl += " ✓"
			}
			if uikit.Button(c.Key("hand-place-"+opt.val), lbl, p, uikit.ButtonProps{Variant: btnVar(selected), Size: theme.SizeSM}).Clicked() {
				p6.HandNewChat = opt.val == "new"
			}
		}
		if p6.HandErr != "" {
			ui.Text(c, p6.HandErr).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
		}
	})
	if !open {
		p6.HandOpen = false
		p6.HandErr = ""
		return
	}
	if confirmed && !p6.HandBusy && p6.HandBotID != "" {
		var target *Bot
		for i := range s.Bots {
			if s.Bots[i].ID == p6.HandBotID {
				target = &s.Bots[i]
				break
			}
		}
		if target != nil && cb.OnHandToBot != nil {
			cb.OnHandToBot(*target, strings.TrimSpace(p6.HandGoal), p6.HandNewChat, p6.HandSource)
		}
	}
}

// OpenHandToBot opens the Hand to bot dialog for a bot and the current workspace/chat context.
func (s *State) OpenHandToBot(b Bot, source string) {
	p := s.Phase6()
	p.HandOpen, p.HandBotID, p.HandGoal, p.HandNewChat, p.HandBusy, p.HandErr = true, b.ID, "", true, false, ""
	p.HandSource = source
}
