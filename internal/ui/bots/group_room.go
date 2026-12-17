package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderGroupPage is the selected group's page inside the Bots area: header (face cluster, name,
// host local, members, delete/manage), threads list, the room transcript with composer/reply
// picker/mentions/quiet wake/journal/owner/seen/stop/links, approval dock and group items panel.
func renderGroupPage(c *ui.Context, s *State, g BotGroup, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		renderGroupHeader(c, s, g, p, cb)
		theme.HDivider(c, p.BorderSubtle)
		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			// Threads sidebar column.
			ui.Column(c).Width(190).FillHeight().Shrink(0).Border(0, p.BorderSubtle).Padding(8).Gap(4).Children(func() {
				renderGroupThreads(c, s, g, p, cb)
			})
			theme.VDivider(c, p.BorderSubtle)
			ui.Column(c).Grow(1).FillHeight().MinWidth(0).Children(func() {
				renderGroupRoom(c, s, g, p, cb)
			})
			if p6.GroupShowItems {
				theme.VDivider(c, p.BorderSubtle)
				ui.Scroll(c).Width(280).FillHeight().Shrink(0).Children(func() {
					ui.Column(c).FillWidth().Padding(10, 12).Children(func() {
						renderGroupItemsPanel(c, s, g, p, cb)
					})
				})
			}
		})
	})
}

func renderGroupHeader(c *ui.Context, s *State, g BotGroup, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	ui.Column(c).FillWidth().Shrink(0).Children(func() {
		ui.Row(c).FillWidth().Padding(10, 14).Gap(10).AlignItems(ui.Center).Children(func() {
			if uikit.Button(c.Key("group-back"), "Back", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				p6.GroupOpen = false
			}
			renderGroupFaces(c, s, g, 30, p)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, g.Name).FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
				names := make([]string, 0, len(g.Members)+len(g.RemoteMembers))
				for _, m := range s.GroupMemberBots(g) {
					names = append(names, m.Name)
				}
				for _, m := range g.RemoteMembers {
					names = append(names, m.Name+" ("+m.Computer+")")
				}
				line := g.HostLabel()
				if len(names) > 0 {
					line += " · Members: " + strings.Join(names, ", ")
				}
				ui.Text(c, line).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			})
			itemsLbl := "Items"
			if p6.GroupShowItems {
				itemsLbl = "Hide items"
			}
			if uikit.Button(c.Key("group-toggle-items"), itemsLbl, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				p6.GroupShowItems = !p6.GroupShowItems
				if p6.GroupShowItems && cb.OnLoadGroupItems != nil {
					cb.OnLoadGroupItems(g.ID)
				}
			}
			if uikit.Button(c.Key("group-manage"), "Manage members", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				s.OpenGroupManage(g)
			}
			if uikit.Button(c.Key("group-delete"), "Delete group…", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM}).Clicked() {
				p6.GroupDeleteID, p6.GroupDeleteConfirm, p6.GroupDeleteBusy = g.ID, true, false
			}
		})
		renderGroupMemberRows(c, s, g, p)
		RenderRemoteMemberRows(c, s, g, p)
	})
}

// renderGroupMemberRows lists the group's members with avatars, names, host "local" and status.
func renderGroupMemberRows(c *ui.Context, s *State, g BotGroup, p theme.Palette) {
	ui.Row(c).FillWidth().Padding(2, 14, 6, 14).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
		for _, m := range s.GroupMemberBots(g) {
			m := m
			row := ui.ButtonBase(c.Key("group-member-"+g.ID+"-"+m.ID)).Padding(3, 7).Radius(theme.RadiusSM).
				Label(m.Name).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row.Background(p.FillTertiary)
			}
			row.Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, m.Name).FontSize(theme.FontXS + 0.5).TextColor(p.TextPrimary)
					ui.Text(c, "local").FontSize(theme.FontXS).TextColor(p.TextMuted)
					if m.Paused {
						ui.Text(c, "paused").FontSize(theme.FontXS).TextColor(p.Warning)
					}
				})
			})
			if row.Clicked() {
				s.SelectedID = m.ID
				s.Tab = TabChat
			}
		}
	})
}

// renderGroupThreads lists the main room and the group's threads with new/rename/reorder controls.
func renderGroupThreads(c *ui.Context, s *State, g BotGroup, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	ui.Text(c, "Rooms").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted)
	threads := orderedThreads(p6, g)
	roomBtn := func(id, title string) {
		active := p6.GroupSelectedID == g.ID && p6.GroupThreadID == id
		row := ui.ButtonBase(c.Key("group-room-"+g.ID+"-"+id)).FillWidth().Padding(4, 7).Radius(theme.RadiusXS).
			Label(title).Cursor(ui.CursorPointer)
		if active {
			row.Background(p.BgActive)
		} else if row.Hovered() {
			row.Background(p.FillTertiary)
		}
		row.Children(func() {
			ui.Text(c, title).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
		})
		if row.Clicked() {
			p6.GroupThreadID = id
			if cb.OnOpenGroup != nil {
				cb.OnOpenGroup(g, id)
			} else if cb.OnReadGroup != nil {
				cb.OnReadGroup(g.ID, id)
			}
		}
	}
	roomBtn("", g.Name)
	for i, th := range threads {
		title := th.Title
		if title == "" {
			title = "New thread"
		}
		roomBtn(th.ID, title)
		ui.Row(c).FillWidth().Gap(2).Padding(0, 12).Children(func() {
			if p6.GroupRenameThreadID == th.ID {
				uikit.Input(c.Key("thread-rename-"+th.ID), &p6.GroupRenameDraft, p, uikit.InputProps{Label: "Thread name"})
				if uikit.Button(c.Key("thread-rename-save-"+th.ID), "Save thread", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnPrimary}).Clicked() {
					if title := strings.TrimSpace(p6.GroupRenameDraft); title != "" && cb.OnRenameThread != nil {
						cb.OnRenameThread(g.ID, th.ID, title)
					}
					p6.GroupRenameThreadID = ""
				}
			} else {
				if uikit.Button(c.Key("thread-rename-btn-"+th.ID), "Rename thread", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
					p6.GroupRenameThreadID, p6.GroupRenameDraft = th.ID, th.Title
				}
				if i > 0 {
					if uikit.Button(c.Key("thread-up-"+th.ID), "Move thread up", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
						swapThreads(p6, g.ID, i, i-1)
					}
				}
				if i < len(threads)-1 {
					if uikit.Button(c.Key("thread-down-"+th.ID), "Move thread down", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
						swapThreads(p6, g.ID, i, i+1)
					}
				}
			}
		})
	}
	if uikit.Button(c.Key("group-new-thread"), "New thread in "+g.Name, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnNewThread != nil {
		cb.OnNewThread(g.ID)
	}
	if uikit.Button(c.Key("group-reorder-up"), "Move group up", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnReorderGroup != nil {
		order := 0
		if g.SidebarOrder != nil && *g.SidebarOrder > 0 {
			order = *g.SidebarOrder - 1
		}
		cb.OnReorderGroup(g.ID, order)
	}
}

func orderedThreads(p *Phase6State, g BotGroup) []BotGroupThread {
	seen := map[string]bool{}
	add := func(out []BotGroupThread, th BotGroupThread) []BotGroupThread {
		if th.ID == "" || seen[th.ID] {
			return out
		}
		seen[th.ID] = true
		return append(out, th)
	}
	out := make([]BotGroupThread, 0, len(g.Threads))
	if order := p.GroupThreadOrder[g.ID]; len(order) > 0 {
		byID := map[string]BotGroupThread{}
		for _, th := range g.Threads {
			byID[th.ID] = th
		}
		for _, id := range order {
			if th, ok := byID[id]; ok {
				out = add(out, th)
				delete(byID, id)
			}
		}
	}
	for _, th := range g.Threads {
		out = add(out, th)
	}
	return out
}

func swapThreads(p *Phase6State, groupID string, i, j int) {
	var g *BotGroup
	for k := range p.Groups {
		if p.Groups[k].ID == groupID {
			g = &p.Groups[k]
			break
		}
	}
	if g == nil || i < 0 || j < 0 || i >= len(g.Threads) || j >= len(g.Threads) {
		return
	}
	g.Threads[i], g.Threads[j] = g.Threads[j], g.Threads[i]
	order := make([]string, len(g.Threads))
	for k, th := range g.Threads {
		order[k] = th.ID
	}
	if p.GroupThreadOrder == nil {
		p.GroupThreadOrder = map[string][]string{}
	}
	p.GroupThreadOrder[groupID] = order
}

// renderGroupRoom draws the transcript, approval dock, links, composer, reply picker, mention
// buttons, quiet wake and journal toggles, seen mark and Stop room.
func renderGroupRoom(c *ui.Context, s *State, g BotGroup, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	threadID := p6.GroupThreadID
	room := p6.Room(g.ID, threadID)
	roomLabel := g.GroupRoomLabel(threadID)
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		// Room header: replies picker, seen, stop.
		ui.Row(c).FillWidth().Shrink(0).Padding(6, 12).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, roomLabel).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Shrink(1)
			replyLbl := "Replies: " + s.GroupReplyLabel(g)
			if uikit.Button(c.Key("group-replies"), replyLbl, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				p6.GroupReplyPickerOpen = !p6.GroupReplyPickerOpen
			}
			if uikit.Button(c.Key("group-stop-room"), "Stop room", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnStopGroup != nil {
				cb.OnStopGroup(g.ID, threadID, "")
			}
			seen := room.SeenSequence
			if uikit.Button(c.Key("group-mark-seen"), fmt.Sprintf("Mark seen (%d)", seen), p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				maxSeq := 0
				for _, m := range room.Messages {
					if m.Sequence > maxSeq {
						maxSeq = m.Sequence
					}
				}
				room.SeenSequence = maxSeq
			}
		})
		if p6.GroupReplyPickerOpen {
			ui.Row(c).FillWidth().Shrink(0).Padding(4, 12).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, "Who answers your messages").FontSize(theme.FontXS).TextColor(p.TextMuted)
				setMode := func(mode BotGroupReplyMode) {
					p6.GroupReplyPickerOpen = false
					if cb.OnUpdateReplyMode != nil {
						cb.OnUpdateReplyMode(g.ID, g.Revision, mode)
					}
				}
				for _, m := range s.GroupMemberBots(g) {
					m := m
					active := g.ReplyMode.Kind == "bot" && g.ReplyMode.BotID == m.ID
					if uikit.Button(c.Key("reply-mode-"+m.ID), m.Name, p, uikit.ButtonProps{Variant: btnVar(active), Size: theme.SizeSM}).Clicked() {
						setMode(BotGroupReplyMode{Kind: "bot", BotID: m.ID})
					}
				}
				if uikit.Button(c.Key("reply-mode-all"), "All bots", p, uikit.ButtonProps{Variant: btnVar(g.ReplyMode.Kind == "all"), Size: theme.SizeSM}).Clicked() {
					setMode(BotGroupReplyMode{Kind: "all"})
				}
				if uikit.Button(c.Key("reply-mode-mentions"), "Only when mentioned", p, uikit.ButtonProps{Variant: btnVar(g.ReplyMode.Kind == "mentions"), Size: theme.SizeSM}).Clicked() {
					setMode(BotGroupReplyMode{Kind: "mentions"})
				}
			})
		}
		// Approval dock: members waiting on the owner.
		renderGroupApprovalDock(c, s, g, room, p, cb)
		// Transcript.
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(10, 14).Gap(8).Children(func() {
				if !room.Loaded && len(room.Messages) == 0 {
					ui.Text(c, "Loading group…").FontSize(theme.FontSM).TextColor(p.TextMuted)
					if uikit.Button(c.Key("group-load"), "Load group", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() && cb.OnReadGroup != nil {
						cb.OnReadGroup(g.ID, threadID)
					}
					return
				}
				if room.Err != "" {
					ui.Text(c, room.Err).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
				}
				if len(room.Messages) == 0 && room.Loaded {
					ui.Text(c, "Start a conversation with this group. Mention bots with @.").FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
				}
				if room.HasOlder {
					if uikit.Button(c.Key("group-load-earlier"), "Load earlier messages", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnReadGroup != nil {
						cb.OnReadGroup(g.ID, threadID)
					}
				}
				for _, m := range room.Messages {
					m := m
					renderGroupMessage(c, s, g, room, m, p, cb)
				}
			})
		})
		// Room links.
		if links := s.GroupRoomLinks(g.ID, threadID); len(links) > 0 {
			ui.Row(c).FillWidth().Shrink(0).Padding(4, 12).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, "Room links").FontSize(theme.FontXS).TextColor(p.TextMuted)
				for _, link := range links {
					link := link
					if uikit.Button(c.Key("room-link-"+link), link, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnOpenURL != nil {
						cb.OnOpenURL(link)
					}
				}
			})
		}
		theme.HDivider(c, p.BorderSubtle)
		// Toggles: quiet wake, journal.
		ui.Row(c).FillWidth().Shrink(0).Padding(4, 12).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(130).Children(func() {
				quiet := p6.GroupQuietWake
				if uikit.Checkbox(c.Key("group-quiet-wake"), &quiet, "Quiet wake", false, p) {
					p6.GroupQuietWake = quiet
				}
			})
			ui.Box(c).Width(110).Children(func() {
				journal := p6.GroupJournal
				if uikit.Checkbox(c.Key("group-journal"), &journal, "Journal", false, p) {
					p6.GroupJournal = journal
				}
			})
		})
		// Composer: mention buttons, input, Post.
		readOnly := s.GroupPostingDisabled(g)
		if readOnly {
			ui.Row(c).FillWidth().Shrink(0).Padding(4, 12).Children(func() {
				ui.Text(c, GroupComposerNote(g)).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			})
		}
		ui.Column(c).FillWidth().Shrink(0).Padding(4, 12, 10, 12).Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, "Mention").FontSize(theme.FontXS).TextColor(p.TextMuted)
				for _, name := range s.GroupMentionNames(g, threadID) {
					name := name
					if uikit.Button(c.Key("group-mention-"+name), "@"+name, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
						room.Composer = strings.TrimSpace(room.Composer + " @" + name)
					}
				}
			})
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.End).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					uikit.Input(c.Key("group-composer"), &room.Composer, p, uikit.InputProps{
						Label: "Message the group, @ to mention a bot", Placeholder: "Message the group, @ to mention a bot",
					})
				})
				if uikit.Button(c.Key("group-post"), "Post", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: readOnly}).Clicked() && !readOnly {
					if text := strings.TrimSpace(room.Composer); text != "" && cb.OnSendGroupPost != nil {
						cb.OnSendGroupPost(g.ID, threadID, text)
					}
					room.Composer = ""
				}
			})
		})
	})
}

// renderGroupApprovalDock shows the member waiting on the owner (a turn in needs-you state).
func renderGroupApprovalDock(c *ui.Context, s *State, g BotGroup, room *GroupRoomState, p theme.Palette, cb Callbacks) {
	var waiting []string
	for _, m := range room.Messages {
		for _, t := range m.Turns {
			if t.State == "needs-you" {
				name := t.BotName
				if name == "" {
					name = s.GroupBotName(t.BotID)
				}
				waiting = append(waiting, name)
			}
		}
	}
	if len(waiting) == 0 {
		return
	}
	ui.Row(c).FillWidth().Shrink(0).Padding(6, 12).Gap(8).AlignItems(ui.Center).Background(p.WarningSoft).
		Border(1, p.WarningBorder).Children(func() {
		ui.Text(c, "Approval needed").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
		for _, name := range waiting {
			uikit.Tag(c, name+" · Needs you", p, uikit.TagProps{Tone: uikit.ToneWarning})
		}
	})
}

// renderGroupMessage draws one post: owner/bot author, text, turns, turn rows, and Stop per turn.
func renderGroupMessage(c *ui.Context, s *State, g BotGroup, room *GroupRoomState, m BotGroupMessage, p theme.Palette, cb Callbacks) {
	ui.Column(c).FillWidth().Padding(8, 10).Gap(5).Radius(theme.RadiusSM).Background(p.BgSurface).
		Border(1, p.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			author := "Owner"
			if m.Author.Kind == "bot" {
				author = m.Author.Name
				if author == "" {
					author = "Bot"
				}
			}
			ui.Text(c, author).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
			if m.Author.Kind == "owner" {
				uikit.Tag(c, "Owner", p, uikit.TagProps{Tone: uikit.ToneNeutral})
			}
			if m.Sequence > room.SeenSequence {
				uikit.Tag(c, "New", p, uikit.TagProps{Tone: uikit.ToneAccent, Round: true})
			}
			ui.Box(c).Grow(1)
			ui.Text(c, fmt.Sprintf("#%d", m.Sequence)).FontSize(theme.FontXS).TextColor(p.TextMuted)
		})
		ui.Text(c, m.Text).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
		if len(m.Images) > 0 {
			ui.Text(c, fmt.Sprintf("%d image(s) — not sent to remote members", len(m.Images))).
				FontSize(theme.FontXS).TextColor(p.TextMuted)
		}
		RenderRemoteAsks(c, s, g, m, p)
		if len(m.Turns) > 0 {
			ui.Column(c).FillWidth().Padding(0, 8).Gap(4).Children(func() {
				for _, t := range m.Turns {
					t := t
					name := t.BotName
					if name == "" {
						name = s.GroupBotName(t.BotID)
					}
					ui.Column(c).FillWidth().Padding(4, 6).Gap(2).Radius(theme.RadiusXS).Background(p.FillTertiary).Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, name).FontSize(theme.FontXS + 0.5).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
							state := t.State
							if state == "" {
								if t.Reply != nil {
									state = "done"
								} else if t.Error != "" {
									state = "failed"
								} else {
									state = "running"
								}
							}
							uikit.Tag(c, state, p, uikit.TagProps{Tone: workerTone(state)})
							if t.Agent != "" {
								ui.Text(c, t.Agent).FontSize(theme.FontXS).TextColor(p.TextMuted)
							}
							if len(t.HandedOff) > 0 {
								uikit.Tag(c, "handed off", p, uikit.TagProps{Tone: uikit.ToneNeutral})
							}
							ui.Box(c).Grow(1)
							if t.State == "running" || t.State == "queued" {
								if uikit.Button(c.Key("group-stop-turn-"+t.OperationID), "Stop "+name, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnStopGroup != nil {
									cb.OnStopGroup(g.ID, room.ThreadID, t.BotID)
								}
							}
							if t.OperationID != "" {
								if uikit.Button(c.Key("group-turn-rows-"+t.OperationID), "Turn rows", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnGroupTurnRows != nil {
									cb.OnGroupTurnRows(g.ID, room.ThreadID, t.OperationID)
								}
							}
						})
						if t.Reply != nil && *t.Reply != "" {
							ui.Text(c, *t.Reply).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
						}
						if t.Error != "" {
							ui.Text(c, t.Error).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
						}
						if rows := room.TurnRows[t.OperationID]; len(rows) > 0 {
							ui.Column(c).FillWidth().Gap(1).Children(func() {
								for _, row := range rows {
									ui.Text(c, "· "+row).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
								}
							})
						}
					})
				}
			})
		}
	})
}

// OpenGroupCreate opens the New group dialog with a fresh draft.
func (s *State) OpenGroupCreate() {
	p := s.Phase6()
	p.GroupCreateOpen = true
	p.GroupCreate = GroupDraft{}
	p.GroupCreateErr = ""
	p.GroupCreateBusy = false
}

// OpenGroupManage opens the members dialog to edit the group's name and members.
func (s *State) OpenGroupManage(g BotGroup) {
	p := s.Phase6()
	p.GroupMembersOpen = true
	p.GroupCreate = GroupDraft{Name: g.Name, RemoteBots: append([]BotGroupRemoteMember(nil), g.RemoteMembers...)}
	for _, m := range g.Members {
		p.GroupCreate.BotIDs = append(p.GroupCreate.BotIDs, m.BotID)
	}
	p.GroupCreateErr = ""
	p.GroupCreateBusy = false
}
