package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// RenderGroupModals draws the New group / manage members dialog and the delete group confirm.
func RenderGroupModals(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	renderGroupMembersModal(c, s, p, cb)
	renderGroupDeleteModal(c, s, p, cb)
}

// renderGroupMembersModal is the New group dialog (or manage members for an existing group):
// name, member picker from the bot roster (each with host label "local"), validation rules
// (distinct member names, at least one local member, max 200) and Create/Save.
func renderGroupMembersModal(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	editing := p6.GroupMembersOpen
	open := p6.GroupCreateOpen || editing
	if !open {
		return
	}
	var existing *BotGroup
	if editing && p6.GroupSelectedID != "" {
		existing = s.GroupByID(p6.GroupSelectedID)
	}
	title := "New group"
	okText := "Create"
	if editing {
		title = "Manage members"
		okText = "Save"
	}
	closeFn := func() {
		p6.GroupCreateOpen = false
		p6.GroupMembersOpen = false
		p6.GroupCreateBusy = false
	}
	confirmed := uikit.Modal(c, &open, p, uikit.ModalProps{
		Title:      title,
		Subtitle:   "Bots in a group share one room.",
		Width:      560,
		Height:     560,
		OkText:     okText,
		CancelText: "Cancel",
		OkDisabled: p6.GroupCreateBusy || s.GroupCreateError(p6.GroupCreate) != "",
		OnClose: func() {
			if !open {
				closeFn()
			}
		},
	}, func() {
		uikit.Input(c.Key("group-name"), &p6.GroupCreate.Name, p, uikit.InputProps{
			Label: "Name", Placeholder: "Name your group",
		})
		ui.Text(c, fmt.Sprintf("Members · %d picked", len(p6.GroupCreate.BotIDs)+len(p6.GroupCreate.RemoteBots))).FontSize(theme.FontSM).
			FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
		if len(s.Bots) == 0 {
			ui.Text(c, "No bots to add yet. Create a bot first.").FontSize(theme.FontSM).TextColor(p.TextMuted)
		}
		for _, b := range s.Bots {
			b := b
			hostID := b.HostID
			if hostID == "" {
				hostID = "local"
			}
			isRemote := hostID != "local"
			selected := false
			if isRemote {
				for _, m := range p6.GroupCreate.RemoteBots {
					if m.EnvironmentID == hostID && m.BotID == b.ID {
						selected = true
						break
					}
				}
			} else {
				for _, id := range p6.GroupCreate.BotIDs {
					if id == b.ID {
						selected = true
						break
					}
				}
			}
			label := "Select " + b.Name
			if selected {
				label = "Selected " + b.Name
			}
			rowBtn := uikit.Button(c.Key("group-pick-"+b.ID), label, p, uikit.ButtonProps{
				Variant: btnVar(selected), Size: theme.SizeSM,
			})
			if rowBtn.Clicked() {
				if isRemote {
					if selected {
						kept := p6.GroupCreate.RemoteBots[:0]
						for _, m := range p6.GroupCreate.RemoteBots {
							if !(m.EnvironmentID == hostID && m.BotID == b.ID) {
								kept = append(kept, m)
							}
						}
						p6.GroupCreate.RemoteBots = kept
					} else {
						computer := s.HostLabel(hostID)
						if computer == "this computer" || computer == "" {
							computer = hostID
						}
						p6.GroupCreate.RemoteBots = append(p6.GroupCreate.RemoteBots, BotGroupRemoteMember{
							EnvironmentID: hostID, BotID: b.ID, ChatSessionID: b.ChatSessionID,
							Name: b.Name, Agent: b.Agent, Computer: computer,
						})
					}
				} else if selected {
					kept := p6.GroupCreate.BotIDs[:0]
					for _, id := range p6.GroupCreate.BotIDs {
						if id != b.ID {
							kept = append(kept, id)
						}
					}
					p6.GroupCreate.BotIDs = kept
				} else {
					p6.GroupCreate.BotIDs = append(p6.GroupCreate.BotIDs, b.ID)
				}
				p6.GroupCreateErr = ""
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				renderBotAvatar(c, s, b, 22, p)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, b.Name).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine()
					host := b.HostID
					if host == "" {
						host = "local"
					}
					if host != "local" {
						host = s.HostLabel(host)
					}
					detail := host
					if b.Specialty != "" {
						detail += " · " + b.Specialty
					}
					ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
				})
			})
		}
		if errMsg := s.GroupCreateError(p6.GroupCreate); errMsg != "" {
			ui.Text(c, errMsg).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
		}
		if p6.GroupCreateErr != "" {
			ui.Text(c, p6.GroupCreateErr).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
		}
	})
	if !open && !p6.GroupCreateOpen && !p6.GroupMembersOpen {
		closeFn()
		return
	}
	if confirmed && !p6.GroupCreateBusy && s.GroupCreateError(p6.GroupCreate) == "" {
		draft := p6.GroupCreate
		p6.GroupCreateBusy = true
		if editing && existing != nil {
			if cb.OnSaveGroupMembersRemote != nil {
				cb.OnSaveGroupMembersRemote(*existing, strings.TrimSpace(draft.Name), draft.BotIDs, draft.RemoteBots)
			} else if cb.OnSaveGroupMembers != nil {
				cb.OnSaveGroupMembers(*existing, strings.TrimSpace(draft.Name), draft.BotIDs)
			}
			p6.GroupMembersOpen = false
		} else {
			if cb.OnCreateGroup != nil {
				cb.OnCreateGroup(draft)
			}
			p6.GroupCreateOpen = false
		}
	}
}

// renderGroupDeleteModal confirms deleting a group: its bots are not deleted.
func renderGroupDeleteModal(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	if !p6.GroupDeleteConfirm {
		return
	}
	var target *BotGroup
	for i := range p6.Groups {
		if p6.Groups[i].ID == p6.GroupDeleteID {
			target = &p6.Groups[i]
			break
		}
	}
	name := "this group"
	if target != nil {
		name = target.Name
	}
	open := true
	confirmed := uikit.Modal(c, &open, p, uikit.ModalProps{
		Title:      "Delete " + name + "?",
		Subtitle:   "Delete group. Its bots are not deleted.",
		Width:      460,
		OkText:     "Delete group",
		CancelText: "Cancel",
		DangerOk:   true,
		OkDisabled: p6.GroupDeleteBusy || target == nil,
		OnClose: func() {
			p6.GroupDeleteConfirm = false
			p6.GroupDeleteID = ""
		},
	}, func() {
		ui.Text(c, "Its chats stay as history on each bot. This cannot be undone.").
			FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
	})
	if !open {
		p6.GroupDeleteConfirm = false
		p6.GroupDeleteID = ""
	}
	if confirmed && target != nil && !p6.GroupDeleteBusy {
		p6.GroupDeleteBusy = true
		p6.GroupDeleteConfirm = false
		if cb.OnDeleteGroup != nil {
			cb.OnDeleteGroup(*target)
		}
	}
}
