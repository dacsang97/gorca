package bots

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type Chat struct {
	Unseen, NeedsReply                bool
	LastAnswer                        string
	ID, Title, Agent, Status, LastAsk string
	UpdatedAt                         int64
	Home, Closed                      bool
}
type Source struct {
	App  string
	Bots []struct {
		Name, AbsolutePath, RuntimeAgent string
		ImportedAs                       map[string]any
	}
}
type Group struct {
	FolderWorkspaceID string `json:"folderWorkspaceId"`
	ID, Name          string
	Revision          int
	Members           []struct{ BotID string }
	Threads           []struct{ ID, Title string }
}
type Message struct {
	ID, Text   string
	Sequence   int
	Author     struct{ Kind, Name string }
	ServeState string
	Turns      []Turn
}
type (
	Turn struct{ BotName, Reply, Answer, Error, Outcome, State string }
	Room struct {
		Group    Group
		Messages []Message
		HasOlder bool
	}
)

type (
	Suggestion struct{ ID, Title, Why string }
	Work       struct{ DispatchID, ChatID, TaskID, WorkerStatus, PR, Title string }
	MemoryRow  struct {
		At       int64
		By       struct{ Kind, Of string }
		ID       string
		Undoable bool
		Change   struct{ Added, Removed []struct{ Line string } }
	}
)

type LocalState struct {
	view                            sidebarView
	order                           []string // the owner's own order of bots
	layoutRead                      bool
	Collapsed, ShowOlder            map[string]bool
	Folded, SearchOpen, NewMenu     bool
	NewBot                          *NewBotDraft
	EditGroup                       Group
	Schedule                        Schedule
	PendingAsk, AskFor, OpenFailure string

	Search, Page, DraftName string

	Members                                         map[string]bool
	Sources                                         []Source
	Groups                                          []Group
	Room                                            Room
	RoomList                                        ui.ListState // the room transcript's place
	GroupID, ThreadID, ChatID, Confirm, ActionError string
	Drafts                                          map[string]string
}
type LocalActions struct {
	OnSchedule   func(Bot, string, string, string)
	OnAutomation func(Automation, string)
	OnToolSignIn func(Bot, Tool, string)
	LoadTool     func(Bot, *ToolEditor)
	SaveTool     func(Bot, *ToolEditor)
	OnItemChange func(Bot, Item, string, string)

	OnLook         func(b Bot, avatar, color, outfit string)
	GenerateAvatar func(context.Context, string, string, func([]byte, error))
	UploadAvatar   func(Bot, []byte)
	OnUndo         func(Bot, string)
	OnLookNow      func(Bot)
	OnCreate       func(NewBotRequest)
	OnImport       func()
	OnNewChat      func(Bot)
	OnDelete       func(Bot)
	OnRestore      func(Bot)
	OnGroupCreate  func(string, []string)
	OnRoom         func(group, thread string, before int)
	OnGroupSend    func(Group, string, string)
	OnGroupStop    func(string, string)
	OnRoomLink     func(group Group, link string)
	OnThread       func(Group)
	OnSuggestion   func(Bot, string, string)
	OnStopWorker   func(Bot, Work)
}

func (s *State) openPage(name string) {
	s.ClearKeys()
	s.EditGroup = Group{}
	s.Page, s.ActionError, s.DraftName = name, "", ""
	s.Members = map[string]bool{}
}

func action(c *ui.Context, key, label string, p theme.Palette, disabled bool) bool {
	return uikit.Button(c.Key(key), label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: disabled}).Clicked() && !disabled
}

func renderGroupForm(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	page(c, func() {
		busy := s.Busy["create"]
		if action(c, "cancel-create", "Cancel", p, busy) {
			s.openPage("")
			return
		}
		title, desc, submit := "New group", "Choose two or more bots to work together.", "Create group"
		if s.EditGroup.ID != "" {
			title, submit = "Edit group", "Save group"
		}
		uikit.SectionGroup(c, title, desc, p, func() {
			uikit.Input(c.Key("new-bot-name"), &s.DraftName, p, uikit.InputProps{Placeholder: "Name", Label: "Name", AutoFocus: true, Disabled: busy})
			var ids []string
			for _, b := range s.Bots {
				on := s.Members[b.ID]
				uikit.SettingRow(c, b.Name, b.Agent, nil, p, func() {
					if uikit.Switch(c.Key("member-"+b.ID), &on, p, uikit.SwitchProps{Label: b.Name}) {
						s.Members[b.ID] = on
					}
				})
				if on {
					ids = append(ids, b.ID)
				}
			}
			name := strings.TrimSpace(s.DraftName)
			disabled := busy || name == "" || len(ids) < 2
			if uikit.Button(c.Key("submit-create"), submit, p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: busy, Disabled: disabled}).Clicked() && !disabled {
				if cb.OnGroupCreate != nil {
					cb.OnGroupCreate(name, ids)
				}
			}
		})
	})
}

func renderRoom(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	g := s.Room.Group
	if g.ID != s.GroupID && s.ActionError != "" {
		uikit.EmptyState(c, icons.Bot, "Unable to load group", s.ActionError, "Retry", p, func() { cb.OnRoom(s.GroupID, s.ThreadID, 0) })
		return
	}
	if g.ID != s.GroupID {
		uikit.EmptyState(c, icons.LoaderCircle, "Opening group…", "", "", p, nil)
		return
	}
	ui.Row(c).FillWidth().Padding(10, 16).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
		ui.Text(c, g.Name).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
		if action(c, "main-thread", "Main chat", p, s.ThreadID == "") {
			cb.OnRoom(g.ID, "", 0)
		}
		for i, t := range g.Threads {
			label := t.Title
			if label == "" {
				label = fmt.Sprintf("Chat %d", i+1)
			}
			if action(c, t.ID, label, p, t.ID == s.ThreadID) {
				cb.OnRoom(g.ID, t.ID, 0)
			}
		}
		if action(c, "edit-group", "Edit group", p, false) {
			s.openPage("group")
			s.EditGroup = g
			s.DraftName = g.Name
			for _, m := range g.Members {
				s.Members[m.BotID] = true
			}
		}
		if action(c, "add-thread", "+ New chat", p, s.Busy["thread"]) {
			cb.OnThread(g)
		}
	})
	theme.HDivider(c, p.BorderSubtle)
	renderRoomMessages(c, s, p, cb)
	ui.Row(c).FillWidth().Padding(12).Gap(8).AlignItems(ui.Center).Children(func() {
		key := g.ID + "/" + s.ThreadID
		draft := s.Drafts[key]
		send := uikit.Input(c.Key("message-"+key), &draft, p, uikit.InputProps{Label: "Message group", Placeholder: "Message " + g.Name, Grow: true, Disabled: s.Busy["send"]}).Submitted()
		s.Drafts[key] = draft
		if roomWorking(s.Room.Messages) && action(c, "stop-group", "Stop", p, s.Busy["stop"]) {
			cb.OnGroupStop(g.ID, s.ThreadID)
		}
		if (uikit.Button(c.Key("send-group"), "Send", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: s.Busy["send"], Disabled: strings.TrimSpace(draft) == ""}).Clicked() || send) && strings.TrimSpace(draft) != "" && !s.Busy["send"] {
			cb.OnGroupSend(g, s.ThreadID, draft)
		}
	})
}

// renderRoomMessages is the room's transcript. It opens at the newest message and follows the
// end while it shows it; rows are known by message, so older ones load in above the reader.
func renderRoomMessages(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	g, msgs := s.Room.Group, s.Room.Messages
	ui.Column(c.Key("room-" + g.ID + s.ThreadID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
		if len(msgs) == 0 {
			ui.Text(c, "Mention a bot with @ or ask the group a question.").Padding(20).TextColor(p.TextMuted).Wrap()
			return
		}
		list := &s.RoomList
		list.FollowEnd = true
		list.Key = func(i int) any { return msgs[i].ID }
		replies := &markdown.Options{Theme: p.MarkdownTheme(), WrapCode: true, OnLink: func(link string) { cb.OnRoomLink(g, link) }}
		top := float32(20)
		if s.Room.HasOlder {
			top = 44 // Room for the button over the first message.
		}
		ui.List(c, list, len(msgs), func(i int) {
			ui.Column(c).FillWidth().PaddingX(20).Gap(14).Children(func() {
				renderRoomMessage(c, msgs[i], replies, p)
			})
		}).Fill().Gap(14).Padding(top, 0, 20, 0)
		if first, last := list.Visible(); s.Room.HasOlder && first == 0 && last >= first {
			ui.Row(c).Absolute().Top(8).Left(0).Right(0).Justify(ui.Center).PassThrough().Children(func() {
				if action(c, "older", "Load older messages", p, false) {
					cb.OnRoom(g.ID, s.ThreadID, msgs[0].Sequence)
				}
			})
		}
	})
}

// EnterRoom points the pane at a group's chat. Another group or thread starts empty, and at
// its newest message.
func (s *State) EnterRoom(group, thread string) {
	if s.GroupID != group || s.ThreadID != thread {
		s.Room, s.RoomList = Room{}, ui.ListState{}
	}
	s.GroupID, s.ThreadID = group, thread
}

func renderRoomMessage(c *ui.Context, msg Message, replies *markdown.Options, p theme.Palette) {
	// A bot's post is a hand-off caption ("Ada asked Bo"), not something said to the room.
	if msg.Author.Kind == "bot" {
		ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
			ui.Text(c, msg.Text).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		})
	} else {
		name := msg.Author.Name
		if name == "" {
			name = "You"
		}
		roomText(c, name, p, func() {
			ui.Text(c, msg.Text).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
		})
	}
	for _, turn := range msg.Turns {
		roomText(c, turn.BotName, p, func() {
			parts := orcarpc.GroupReplyParts(turn.Reply, turn.Answer)
			if len(parts) == 0 {
				ui.Text(c, turnNote(turn)).FontSize(theme.FontBase).TextColor(p.TextMuted).Wrap()
				return
			}
			for i, part := range parts {
				markdown.View(c.Key(i), part, replies).FillWidth()
			}
		})
	}
}

func roomText(c *ui.Context, name string, p theme.Palette, body func()) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, name).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
		body()
	})
}

// turnNote is what a turn without a reply shows in its place.
func turnNote(t Turn) string {
	switch {
	case t.Error != "":
		return "Failed: " + t.Error
	case turnWorking(t) || (t.State == "" && t.Outcome == ""):
		return "Waiting for a reply…"
	case t.State == "failed" || t.Outcome == "failed" || t.Outcome == "failure":
		return "Failed before replying"
	}
	switch {
	case t.State == "stopped", t.Outcome == "cancelled", t.Outcome == "cancellation",
		t.Outcome == "superseded", t.Outcome == "interrupted", t.Outcome == "interruption":
		return "Stopped before replying"
	}
	return "Ended without a reply"
}

func turnWorking(t Turn) bool { return t.State == "queued" || t.State == "running" }

// roomWorking reports whether Stop has anything to stop: a post still being served, or a turn
// still queued or running.
func roomWorking(msgs []Message) bool {
	for _, msg := range msgs {
		if msg.ServeState == "pending" || msg.ServeState == "serving" || slices.ContainsFunc(msg.Turns, turnWorking) {
			return true
		}
	}
	return false
}
