package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type Chat struct {
	ID, Title, Agent, Status, LastAsk string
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
	ID, Name string
	Revision int
	Members  []struct{ BotID string }
	Threads  []struct{ ID, Title string }
}
type Message struct {
	Text     string
	Sequence int
	Author   struct{ Name string }
	Turns    []struct{ BotName, Reply, Error, Outcome, State string }
}
type Room struct {
	Group    Group
	Messages []Message
	HasOlder bool
}
type Suggestion struct{ ID, Title, Why string }
type Work struct{ DispatchID, ChatID, TaskID, WorkerStatus, PR string }
type MemoryRow struct {
	ID       string
	Undoable bool
	Change   struct{ Added, Removed []struct{ Line string } }
}
type LocalState struct {
	Folded, SearchOpen                           bool
	Template                                     bool
	EditGroup                                    Group
	Schedule                                     Schedule
	ToolSource, ToolFor                          string
	DraftAvatar, PendingAsk, AskFor, OpenFailure string

	Search, Page, DraftName, DraftPurpose, ImportApp, ImportPath string
	DraftAgent                                                   int
	Members                                                      map[string]bool
	Sources                                                      []Source
	Groups                                                       []Group
	Room                                                         Room
	GroupID, ThreadID, ChatID, Confirm, ActionError              string
	Drafts                                                       map[string]string
}
type LocalActions struct {
	OnSchedule   func(Bot, string, string, string)
	OnAutomation func(Automation, string)
	OnToolAdd    func(Bot, string)
	OnItemChange func(Bot, Item, string, string)

	OnPicture     func(Bot, string)
	OnUndo        func(Bot, string)
	OnLookNow     func(Bot)
	OnCreate      func(name, agent, purpose, app, path string)
	OnImport      func()
	OnNewChat     func(Bot)
	OnDelete      func(Bot)
	OnRestore     func(Bot)
	OnGroupCreate func(string, []string)
	OnRoom        func(group, thread string, before int)
	OnGroupSend   func(Group, string, string)
	OnGroupStop   func(string, string)
	OnThread      func(Group)
	OnSuggestion  func(Bot, string, string)
}

func (s *State) openPage(name string) {
	s.ClearKeys()
	s.Template = false
	s.EditGroup = Group{}
	s.Page, s.ActionError, s.DraftName, s.DraftPurpose, s.ImportApp, s.ImportPath = name, "", "", "", "", ""
	s.DraftAvatar = "mascot:A1"
	s.DraftAgent = 0
	s.Members = map[string]bool{}
}

func action(c *ui.Context, key, label string, p theme.Palette, disabled bool) bool {
	return uikit.Button(c.Key(key), label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: disabled}).Clicked() && !disabled
}

func renderCreate(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	page(c, func() {
		busy := s.Busy["create"]
		if action(c, "cancel-create", "Cancel", p, busy) {
			s.openPage("")
			return
		}
		if s.Page == "import" {
			uikit.SectionGroup(c, "Import a bot", "Choose a local bot folder. The original stays in place.", p, func() {
				if s.Busy["sources"] {
					ui.Text(c, "Looking for bots…").TextColor(p.TextMuted)
					return
				}
				count := 0
				for _, src := range s.Sources {
					for _, b := range src.Bots {
						count++
						label := b.Name + " · " + src.App
						if b.ImportedAs != nil {
							label += " · Already imported"
						}
						if action(c, "source-"+src.App+b.AbsolutePath, label, p, b.ImportedAs != nil) {
							s.Page = "create"
							s.DraftName = b.Name
							s.ImportApp = src.App
							s.ImportPath = b.AbsolutePath
							s.DraftAgent = indexOf(agents, b.RuntimeAgent)
						}
					}
				}
				if count == 0 {
					ui.Text(c, "No local bots found in Orca, OpenClaw, Hermes or OpenBot.").TextColor(p.TextMuted).Wrap()
				}
			})
			return
		}
		group := s.Page == "group"
		title, desc, submit := "New bot", "Give your bot a name and tell it what to help with.", "Create bot"
		if group {
			title, desc, submit = "New group", "Choose two or more bots to work together.", "Create group"
		}
		if s.EditGroup.ID != "" {
			title, submit = "Edit group", "Save group"
		}
		if s.ImportApp != "" {
			title, desc, submit = "Import bot", s.ImportPath, "Import bot"
		}
		uikit.SectionGroup(c, title, desc, p, func() {
			if !group && s.ImportApp == "" {
				uikit.SettingRow(c, "Unreviewed agent work", "Local template · Find finished work waiting for review on weekdays at 9 AM.", nil, p, func() {
					if uikit.Switch(c.Key("local-template"), &s.Template, p, uikit.SwitchProps{Label: "Use local template"}) {
						if s.Template {
							if s.DraftName == "" {
								s.DraftName = "Unreviewed agent work"
							}
							s.DraftAvatar = "mascot:K2"
							if s.DraftPurpose == "" {
								s.DraftPurpose = "List finished agent work with changes that still need review."
							}
						}
					}
				})
			}
			uikit.Input(c.Key("new-bot-name"), &s.DraftName, p, uikit.InputProps{Placeholder: "Name", Label: "Name", AutoFocus: true, Disabled: busy})
			var ids []string
			if group {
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
			} else {
				if s.ImportApp == "" {
					uikit.Input(c.Key("new-bot-purpose"), &s.DraftPurpose, p, uikit.InputProps{Placeholder: "What should this bot do?", Label: "Purpose", Disabled: busy})
				}
				picturePicker(c, p, s.DraftAvatar, func(avatar string) { s.DraftAvatar = avatar })
				uikit.SettingRow(c, "Agent", "Runs on this computer.", nil, p, func() {
					uikit.Segmented(c.Key("new-bot-agent"), &s.DraftAgent, agents, p, uikit.SegmentedProps{Size: theme.SizeSM})
				})
			}
			name := strings.TrimSpace(s.DraftName)
			disabled := busy || name == "" || (group && len(ids) < 2)
			if uikit.Button(c.Key("submit-create"), submit, p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: busy, Disabled: disabled}).Clicked() && !disabled {
				if group && cb.OnGroupCreate != nil {
					cb.OnGroupCreate(name, ids)
				} else if !group && cb.OnCreate != nil {
					cb.OnCreate(name, agents[s.DraftAgent], strings.TrimSpace(s.DraftPurpose), s.ImportApp, s.ImportPath)
				}
			}
		})
	})
}

func renderChats(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	if action(c, "new-chat-"+b.ID, "+ New chat", p, s.Busy["new-chat"]) && cb.OnNewChat != nil {
		cb.OnNewChat(b)
	}
	for _, chat := range d.Chats {
		if chat.Closed {
			continue
		}
		label := chat.Title
		if chat.Home {
			label = "Home chat"
		} else if label == "" || label == b.Name {
			label = strings.Join(strings.Fields(chat.LastAsk), " ")
		}
		if label == "" {
			label = "New chat"
		}
		selected := s.Tab == TabChat && s.GroupID == "" && (s.ChatID == chat.ID || s.ChatID == "" && chat.Home)
		row := ui.ButtonBase(c.Key("chat-"+chat.ID)).FillWidth().Padding(6, 10).Radius(theme.RadiusSM).Label(label).Cursor(ui.CursorPointer)
		if selected {
			row.Background(p.BgActive)
		} else if row.Hovered() {
			row.Background(p.FillTertiary)
		}
		row.Children(func() {
			ui.Text(c, label).FontSize(theme.FontSM).TextColor(p.TextSecondary).SingleLine().MinWidth(0).Ellipsis("…")
		})
		if row.Clicked() {
			s.ClearKeys()
			s.GroupID = ""
			s.Editing = ""
			s.Tab = TabChat
			s.ChatID = chat.ID
			if chat.Home {
				s.ChatID = "" // Follow the current home session across resets.
			}
		}
	}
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
	ui.Scroll(c.Key("room-" + g.ID + s.ThreadID)).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(20).Gap(14).Children(func() {
			if s.Room.HasOlder && len(s.Room.Messages) > 0 && action(c, "older", "Load older messages", p, false) {
				cb.OnRoom(g.ID, s.ThreadID, s.Room.Messages[0].Sequence)
			}
			if len(s.Room.Messages) == 0 {
				ui.Text(c, "Mention a bot with @ or ask the group a question.").TextColor(p.TextMuted).Wrap()
			}
			for _, msg := range s.Room.Messages {
				name := msg.Author.Name
				if name == "" {
					name = "You"
				}
				roomText(c, name, msg.Text, p)
				for _, turn := range msg.Turns {
					text := turn.Reply
					if text == "" {
						text = turn.Error
					}
					if text == "" {
						text = turn.Outcome
					}
					if text == "" {
						text = turn.State
					}
					if text == "" {
						text = "Waiting for a reply…"
					}
					roomText(c, turn.BotName, text, p)
				}
			}
		})
	})
	ui.Row(c).FillWidth().Padding(12).Gap(8).AlignItems(ui.Center).Children(func() {
		key := g.ID + "/" + s.ThreadID
		draft := s.Drafts[key]
		send := uikit.Input(c.Key("message-"+key), &draft, p, uikit.InputProps{Label: "Message group", Placeholder: "Message " + g.Name, Grow: true, Disabled: s.Busy["send"]}).Submitted()
		s.Drafts[key] = draft
		if action(c, "stop-group", "Stop", p, s.Busy["stop"]) {
			cb.OnGroupStop(g.ID, s.ThreadID)
		}
		if (uikit.Button(c.Key("send-group"), "Send", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: s.Busy["send"], Disabled: strings.TrimSpace(draft) == ""}).Clicked() || send) && strings.TrimSpace(draft) != "" && !s.Busy["send"] {
			cb.OnGroupSend(g, s.ThreadID, draft)
		}
	})
}
func roomText(c *ui.Context, name, text string, p theme.Palette) {
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, name).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
		ui.Text(c, text).FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
	})
}
