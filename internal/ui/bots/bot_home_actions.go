package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderDeleteConfirmModal asks before deleting a bot; deletion happens only on the confirm
// click. Deleting the home folder is a separate, unchecked-by-default choice.
func renderDeleteConfirmModal(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	if !s.DeleteConfirmOpen {
		return
	}
	var target *Bot
	for i := range s.Bots {
		if s.Bots[i].ID == s.DeleteTargetID {
			target = &s.Bots[i]
			break
		}
	}
	name := "this bot"
	if target != nil {
		name = target.Name
	}
	confirmed := uikit.Modal(c, &s.DeleteConfirmOpen, p, uikit.ModalProps{
		Title:      "Delete " + name + "?",
		Subtitle:   "This removes the bot from GOrca. Its chats and settings go with it.",
		Width:      480,
		OkText:     "Delete",
		CancelText: "Cancel",
		DangerOk:   true,
		OkDisabled: s.DeleteBusy || target == nil,
		OnClose: func() {
			s.DeleteTargetID = ""
			s.DeleteFolder = false
			s.DeleteBusy = false
		},
	}, func() {
		if target != nil {
			ui.Text(c, "Its home folder stays on this computer unless you check the box below.").
				FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
			if target.HomePath != "" {
				ui.Text(c, target.HomePath).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			}
		}
		uikit.Checkbox(c.Key("delete-folder"), &s.DeleteFolder, "Also delete its home folder (SOUL.md, MEMORY.md, skills)", false, p)
	})
	if confirmed && target != nil && !s.DeleteBusy {
		s.DeleteBusy = true
		s.DeleteConfirmOpen = false
		if cb.OnDeleteBot != nil {
			cb.OnDeleteBot(*target, s.DeleteFolder)
		}
	}
}

// renderBotHomeActions is the Settings → Home section: reveal/open the bot's home folder,
// restore a missing home, and delete the bot behind a confirm dialog.
func renderBotHomeActions(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Home", "Its folder holds SOUL.md, MEMORY.md, memory/ and skills/.", p, func() {
		if b.Status == "home_missing" {
			uikit.SettingRow(c, "Home folder missing", "This bot's folder workspace is gone. Restore puts its home back without changing its chats or ids.", nil, p, func() {
				if uikit.Button(c.Key("home-restore-"+b.ID), "Restore home", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnPrimary}).Clicked() && cb.OnRestoreHome != nil {
					cb.OnRestoreHome(b)
				}
			})
		}
		detail := "Open or reveal the bot's folder on this computer."
		if b.HomePath != "" {
			detail = b.HomePath
		}
		uikit.SettingRow(c, "Folder", detail, nil, p, func() {
			if uikit.Button(c.Key("home-reveal-"+b.ID), "Reveal folder", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: b.HomePath == ""}).Clicked() && cb.OnRevealHome != nil {
				cb.OnRevealHome(b)
			}
			if uikit.Button(c.Key("home-open-"+b.ID), "Open folder", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: b.HomePath == "", Variant: uikit.BtnGhost}).Clicked() && cb.OnOpenHome != nil {
				cb.OnOpenHome(b)
			}
		})
		uikit.SettingRow(c, "Delete bot", "Remove this bot from GOrca. You confirm before anything is deleted.", nil, p, func() {
			if uikit.Button(c.Key("delete-bot-"+b.ID), "Delete bot…", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnDanger}).Clicked() {
				s.DeleteTargetID = b.ID
				s.DeleteFolder = false
				s.DeleteBusy = false
				s.DeleteConfirmOpen = true
			}
		})
	})
}
