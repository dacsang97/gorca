package shell

import (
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
	"github.com/egoist/mygo/ui"
)

// renderBotRoom draws the open group's chat in the chat pane.
func (a *App) renderBotRoom(c *ui.Context, g bots.Group, p theme.Palette) {
	s, thread := a.Bots, a.Bots.ThreadID
	key := "group:" + g.ID + "/" + thread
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
	sess.MDOpts.OnLink = func(link string) {
		if id, ok := strings.CutPrefix(link, chatpane.MentionScheme); ok {
			s.ShowMember(id)
			return
		}
		a.openChatLink("folder:"+g.FolderWorkspaceID, link)
	}
	var names []orcarpc.MentionName
	for _, m := range g.Members {
		if i := slices.IndexFunc(s.Bots, func(b bots.Bot) bool { return b.ID == m.BotID }); i >= 0 {
			names = append(names, orcarpc.MentionName{ID: m.BotID, Name: s.Bots[i].Name})
		}
	}

	msgs := s.Room.Messages
	room := chatpane.GroupRoom{
		Name:     g.Name,
		Posts:    roomPosts(msgs),
		Names:    names,
		Working:  bots.RoomWorking(msgs),
		HasOlder: s.Room.HasOlder,
		Face:     func(c *ui.Context, botID string, size float32) { s.Face(c, botID, size, p) },
		Faces:    func(c *ui.Context) { s.GroupFaces(c, g, 20, p) },
		OnOlder:  func() { a.openBotRoom(g.ID, thread, msgs[0].Sequence) },
		OnBot:    s.ShowMember,
		OnTitle:  func() { s.ShowMember("") },
	}
	reload := func() {
		a.postUI(func() {
			if s.GroupID == g.ID && s.ThreadID == thread {
				a.openBotRoom(g.ID, thread, 0)
			}
		})
	}
	// Model and permission belong to one bot: they show while exactly one would answer.
	member, bot, one := s.Responder(g, thread, sess.Draft())
	var picker *chatpane.MemberPicker
	a.botsMeta.responder = ""
	if one {
		a.botsMeta.responder = bot.ID
		a.ensureChatSession(splittree.Tab{SessionID: member.SessionID, WorktreeID: g.FolderWorkspaceID, Agent: bot.Agent}, 0)
		picker = &chatpane.MemberPicker{Chat: a.chatSession(member.SessionID), OnSetOption: func(id, key, value string) {
			a.setChatOption(id, key, value, func(_ *chatpane.SessionState, err error) {
				if err != nil {
					sess.Fail("Could not change " + bot.Name + "'s setting: " + chatReason(err))
				}
			})
		}}
	}
	chatpane.RenderGroup(c, sess, room, chatpane.Callbacks{
		Palette:     p,
		Member:      picker,
		Offline:     a.Client() == nil,
		Placeholder: "Message the group, @ to mention a bot",
		Context:     chatpane.Context{Machine: a.localMachineName(), Folder: g.Name, FolderPath: g.Folder},
		OnSend: func(_, _, text string, _ []chatpane.PendingAttachment) {
			go func() {
				id, err := orcad.NewUUIDv4()
				if err == nil {
					err = a.botsCall(botsCallTimeout, "bots.groups.send", map[string]any{"groupId": g.ID, "threadId": thread, "revision": g.Revision, "messageId": id, "text": text}, nil)
				}
				sess.SendReplied(err)
				reload()
			}()
		},
		OnStop: func(string) {
			go func() {
				if err := a.botsCall(botsCallTimeout, "bots.groups.stop", map[string]any{"groupId": g.ID, "threadId": thread}, nil); err != nil {
					sess.Fail("Could not stop: " + err.Error())
				}
				reload()
			}()
		},
		RenderBarStart: func(c *ui.Context, p theme.Palette, enabled bool) {
			s.RenderReplyPicker(c, g, p, enabled && !s.Busy["replies"], func(kind, botID string) {
				a.localBotActions().OnGroupReplyMode(g, kind, botID)
			})
			if one {
				bots.RenderPermissionPicker(c, s, bot, s.PermPending[bot.ID], enabled, p, func(mode string) { a.setBotPermission(bot, mode) })
			}
		},
	})
}

// roomPost is a post's own row: the owner's words, or a caption in Orca's words for what a bot
// or an automation posted.
func roomPost(m bots.Message) chatpane.GroupPost {
	post := chatpane.GroupPost{ID: m.ID, Text: m.Text, At: m.CreatedAt, Caption: m.Author.Kind == "bot"}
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
