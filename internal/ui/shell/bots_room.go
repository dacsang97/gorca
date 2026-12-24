package shell

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderBotRoom is the open group's chat in the chat pane. It is made anew for another of the
// group's chats, and follows the room as it is read.
func (a *App) renderBotRoom(g bots.Group, p theme.Palette) {
	ui.DynamicOn(func() string { a.Bots.Rev.Track(); return a.Bots.ThreadID }, func(thread string) {
		a.renderBotThread(g.ID, thread, p)
	})
}

func (a *App) renderBotThread(groupID, thread string, p theme.Palette) {
	s := a.Bots
	key := "group:" + groupID + "/" + thread
	sess := a.botsMeta.rooms[key]
	if sess == nil {
		if a.botsMeta.rooms == nil {
			a.botsMeta.rooms = map[string]*chatpane.SessionState{}
		}
		sess = chatpane.NewSessionState(key, "", "")
		a.botsMeta.rooms[key] = sess
	}
	if a.botsMeta.room != key {
		a.botsMeta.room = key
		sess.ScrollToLatest()
	}
	// The group as last read, which stays what it was while another one opens.
	last := s.OpenGroup()
	group := func() bots.Group {
		s.Rev.Track()
		if s.GroupID == groupID {
			last = s.OpenGroup()
		}
		return last
	}
	sess.MDOpts.OnLink = func(link string) {
		if id, ok := strings.CutPrefix(link, chatpane.MentionScheme); ok {
			s.ShowMember(id)
			a.touchBots()
			return
		}
		a.openChatLink("folder:"+last.FolderWorkspaceID, link)
	}
	reload := func() {
		a.postUI(func() {
			if s.GroupID == groupID && s.ThreadID == thread {
				a.openBotRoom(groupID, thread, 0)
			}
		})
	}
	msgs := func() []bots.Message {
		if s.Room.Group.ID == groupID && s.ThreadID == thread {
			return s.Room.Messages
		}
		return nil
	}
	room := func() chatpane.GroupRoom {
		g := group()
		var names []orcarpc.MentionName
		for _, m := range g.RoomMembers(thread) {
			if b := a.botByID(m.BotID); b != nil {
				names = append(names, orcarpc.MentionName{ID: m.BotID, Name: b.Name})
			}
		}
		posts := msgs()
		return chatpane.GroupRoom{
			Name:     g.Name,
			Posts:    roomPosts(posts),
			Names:    names,
			Working:  bots.RoomWorking(posts),
			HasOlder: s.Room.HasOlder,
			Face:     func(botID string, size float32) { s.Face(botID, size, p) },
			Faces:    func() { s.GroupFaces(groupID, 20, p) },
			OnOlder: func() {
				if older := msgs(); len(older) > 0 {
					a.openBotRoom(groupID, thread, older[0].Sequence)
					a.touchBots()
				}
			},
			OnBot:   func(botID string) { s.ShowMember(botID); a.touchBots() },
			OnTitle: func() { s.ShowMember(""); a.touchBots() },
		}
	}

	// Model and permission belong to one bot: they show while exactly one would answer.
	type answering struct{ session, bot, agent string }
	responder, picked := ui.NewSignal(""), ui.NewSignal[*chatpane.SessionState](nil)
	ui.Watch(func() answering {
		g := group()
		member, bot, one := s.Responder(g, thread, sess.Draft())
		if !one {
			return answering{}
		}
		return answering{member.SessionID, bot.ID, bot.Agent}
	}, func(now, _ answering) {
		a.botsMeta.responder = now.bot
		responder.Set(now.bot)
		if now.bot == "" || now.session == "" {
			picked.Set(nil)
			return
		}
		a.ensureChatSessionOn(last.MachineID, splittree.Tab{SessionID: now.session, WorktreeID: last.FolderWorkspaceID, Agent: now.agent}, 0)
		picked.Set(a.chatSession(now.session))
	})

	chatpane.RenderGroup(sess, room, chatpane.Callbacks{
		Palette: p,
		OnToast: a.PostToast,
		Member:  picked.Get,
		OnSetMemberOption: func(id, key, value string) {
			name := "the bot"
			if b := a.botByID(a.botsMeta.responder); b != nil {
				name = b.Name
			}
			a.setChatOption(id, key, value, func(_ *chatpane.SessionState, err error) {
				if err != nil {
					sess.Fail("Could not change " + name + "'s setting: " + chatReason(err))
					a.redrawChat(sess)
				}
			})
		},
		Offline:     func() bool { a.rev.Track(); return a.cachedBotClient(last.MachineID) == nil },
		Placeholder: "Message the group, @ to mention a bot",
		Mentions:    func() []uikit.MentionCandidate { return a.roomMentions(group().RoomMembers(thread), p) },
		Context: func() chatpane.Context {
			a.rev.Track()
			g := group()
			return chatpane.Context{Machine: a.botMachineName(g.MachineID), Folder: g.Name, FolderPath: g.Folder}
		},
		OnPickFiles: func(string) {
			a.pickChatFiles(func() *chatpane.SessionState { return a.botsMeta.rooms[key] })
		},
		ReadPicture: func(path string) ([]byte, error) { return a.readChatPicture(last.MachineID, path) },
		OnSend: func(_, _, text string, attachments []chatpane.PendingAttachment) {
			g := last
			go func() {
				defer a.redrawChat(sess)
				images, err := a.uploadRoomImages(g.MachineID, g.RoomMembers(thread), attachments)
				if err != nil {
					sess.SendFailed("Message not sent: " + chatReason(err))
					return
				}
				id, err := orcad.NewUUIDv4()
				if err == nil {
					post := map[string]any{"groupId": g.ID, "threadId": thread, "revision": g.Revision, "messageId": id, "text": text}
					if len(images) > 0 {
						post["images"] = images
					}
					err = a.botsCallFor(g.MachineID, botsCallTimeout, "bots.groups.send", post, nil)
				}
				sess.SendReplied(err)
				reload()
			}()
		},
		OnStop: func(string) {
			go func() {
				if err := a.botsCallFor(last.MachineID, botsCallTimeout, "bots.groups.stop", map[string]any{"groupId": groupID, "threadId": thread}, nil); err != nil {
					sess.Fail("Could not stop: " + err.Error())
					a.redrawChat(sess)
				}
				reload()
			}()
		},
		RenderBarStart: func(p theme.Palette, enabled func() bool) {
			s.RenderReplyPicker(group, p, func() bool { s.Rev.Track(); return !enabled() || s.Busy["replies"] }, func(kind, botID string) {
				a.localBotActions().OnGroupReplyMode(last, kind, botID)
				a.touchBots()
			})
			ui.DynamicOn(responder.Get, func(id string) {
				if b := a.botByID(id); b != nil {
					bot := *b
					running := func() string {
						if chat := picked.Get(); chat != nil {
							return chat.TurnPermissionMode()
						}
						return ""
					}
					bots.RenderPermissionPicker(s, bot, enabled, running, p, func(mode string) { a.setBotPermission(*a.botByID(id), mode) })
				}
			})
		},
	})
}

// uploadRoomImages puts a post's images on the room's machine, as Orca does through the chat of
// the room's first member, and returns their paths there.
func (a *App) uploadRoomImages(machineID string, members []bots.GroupMember, attachments []chatpane.PendingAttachment) ([]string, error) {
	if len(attachments) == 0 {
		return nil, nil
	}
	if len(members) == 0 {
		return nil, errors.New("the group has no bots")
	}
	ctx, cancel := context.WithTimeout(context.Background(), chatRequestTimeout)
	defer cancel()
	cl, err := a.botClientFor(ctx, machineID)
	if err != nil {
		return nil, err
	}
	chat := members[0].SessionID
	return uploadChatAttachments("machine:"+machineID, chat, attachments, func(att chatpane.PendingAttachment, data []byte) (string, error) {
		return cl.AgentSessionUploadAttachment(ctx, chat, att.Name, att.MimeType, data)
	})
}

// roomMentions is who "@" offers in a group's chat: its members, then everyone. No row writes a
// message the daemon would refuse: a member named "everyone" cannot be addressed, and while
// there is one neither can the room.
func (a *App) roomMentions(members []bots.GroupMember, p theme.Palette) []uikit.MentionCandidate {
	if !a.botsMeta.enabled.Load() {
		return nil
	}
	out := make([]uikit.MentionCandidate, 0, len(members)+1)
	named := map[string]int{}
	for _, m := range members {
		if b := a.botByID(m.BotID); b != nil {
			out = append(out, a.mentionCandidate(*b, p))
			named[uikit.FoldMentionName(b.Name)]++
		}
	}
	for i := range out {
		c := &out[i]
		switch name := uikit.FoldMentionName(c.Name); {
		case name == "everyone":
			c.Disabled, c.Detail = true, "Rename this bot: @everyone means the room"
		case named[name] > 1:
			c.Detail = "Same name: @" + c.Name + " asks each of them"
		}
	}
	if len(out) > 0 && named["everyone"] == 0 {
		out = append(out, uikit.MentionCandidate{ID: "everyone", Name: "everyone", Detail: "Every member"})
	}
	return out
}

// chatMentions is who "@" offers in a chat of worktreeID: every bot on the active machine
// except the one whose own folder it is. Bots sharing a name say which is which.
func (a *App) chatMentions(worktreeID string, p theme.Palette) []uikit.MentionCandidate {
	activeID := a.currentActiveMachineID()
	return a.botMentions(p, func(b bots.Bot) bool {
		return b.MachineID != activeID || (b.WorkspaceID != "" && b.WorkspaceID == worktreeID)
	})
}

// itemMentions is who "@" offers in the comment box of one bot's item: every other bot on the
// same machine.
func (a *App) itemMentions(p theme.Palette) func(botID string) []uikit.MentionCandidate {
	return func(botID string) []uikit.MentionCandidate {
		machineID := a.botMachineID(botID)
		return a.botMentions(p, func(b bots.Bot) bool {
			return b.ID == botID || b.MachineID != machineID
		})
	}
}

// botMentions is every bot "@" offers but the ones skip names; nil while bots are off.
func (a *App) botMentions(p theme.Palette, skip func(bots.Bot) bool) []uikit.MentionCandidate {
	a.rev.Track()
	a.Bots.Rev.Track()
	if !a.botsMeta.enabled.Load() {
		return nil
	}
	named := map[string]int{}
	for _, b := range a.Bots.Bots {
		named[uikit.FoldMentionName(b.Name)]++
	}
	out := make([]uikit.MentionCandidate, 0, len(a.Bots.Bots))
	for _, b := range a.Bots.Bots {
		if skip(b) {
			continue
		}
		c := a.mentionCandidate(b, p)
		if named[uikit.FoldMentionName(b.Name)] > 1 {
			about := b.Specialty
			if about == "" {
				about = b.Agent
			}
			c.Detail = strings.Join(slices.DeleteFunc([]string{c.Detail, about, b.ID[max(0, len(b.ID)-6):]}, func(s string) bool { return s == "" }), " · ")
		}
		out = append(out, c)
	}
	return out
}

// mentionCandidate is a bot as the @ picker lists it.
func (a *App) mentionCandidate(b bots.Bot, p theme.Palette) uikit.MentionCandidate {
	c := uikit.MentionCandidate{ID: b.ID, Name: b.Name, Face: func(size float32) { a.Bots.Face(b.ID, size, p) }}
	if b.Paused {
		c.Disabled, c.Detail = true, "Paused"
	}
	return c
}

// roomPost is a post's own row: the owner's words, or a caption in Orca's words for what a bot
// or an automation posted.
func roomPost(m bots.Message) chatpane.GroupPost {
	post := chatpane.GroupPost{ID: m.ID, Text: m.Text, At: m.CreatedAt, Caption: m.Author.Kind == "bot"}
	for _, img := range m.Images {
		post.Images = append(post.Images, img.Path)
	}
	switch {
	case m.AutomationRun != nil:
		run, label := m.AutomationRun, "Scheduled"
		switch {
		case run.Wait != nil:
			label = "Wait over"
		case run.Trigger == "manual":
			label = "Run now"
		case run.Trigger == "event":
			label = "Event"
		}
		post.Caption, post.Text, post.Tip = true, label+" · "+run.Automation.Name, m.Text
	case post.Caption && strings.HasPrefix(m.Text, m.Author.Name+" read a change to its items:"):
		post.Text, post.Tip = m.Author.Name+" read an update to its items", m.Text
	}
	return post
}

// roomPosts turns a room's saved posts into the chat's rows: the owner's words or a bot's
// hand-off caption, then each turn that serves the post.
func roomPosts(msgs []bots.Message) []chatpane.GroupPost {
	var out []chatpane.GroupPost
	for _, m := range msgs {
		out = append(out, roomPost(m))
		for i, t := range m.Turns {
			if asker := slices.IndexFunc(m.Turns, func(a bots.Turn) bool { return t.HandedBy != "" && a.BotID == t.HandedBy }); asker >= 0 {
				out = append(out, chatpane.GroupPost{ID: m.ID + "/asked" + strconv.Itoa(i), Text: m.Turns[asker].BotName + " asked " + t.BotName, At: m.CreatedAt, Caption: true})
			}
			turn := chatpane.GroupPost{
				ID: m.ID + "/" + strconv.Itoa(i), BotID: t.BotID, Bot: t.BotName, At: m.CreatedAt + t.DurationMs,
				Parts: orcarpc.GroupReplyParts(t.Reply, t.Answer), Working: bots.TurnWorking(t),
				Worked: time.Duration(t.DurationMs) * time.Millisecond,
			}
			if len(turn.Parts) == 0 {
				turn.Note = bots.TurnNote(t)
			}
			out = append(out, turn)
		}
		if m.PausedAfter > 0 {
			out = append(out, chatpane.GroupPost{ID: m.ID + "/paused", Text: fmt.Sprintf("Paused after %d hand-offs. Reply to continue.", m.PausedAfter), At: m.CreatedAt, Caption: true})
		}
	}
	return out
}
