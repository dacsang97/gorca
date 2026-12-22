package bots

import (
	"context"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type Chat struct {
	Unseen, NeedsReply                bool
	LastAnswer                        string
	ID, Title, Agent, Status, LastAsk string
	UpdatedAt                         int64
	Home, Closed                      bool
	// GroupID is the room a member chat belongs to; such a chat is not one of the bot's own.
	GroupID string
}

// listed reports whether a chat shows among the bot's own: a group's member chat only while it
// waits for the owner.
func (ch Chat) listed() bool { return !ch.Closed && (ch.GroupID == "" || ch.NeedsReply) }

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
	Members           []GroupMember
	Threads           []struct {
		ID, Title string
		Members   []GroupMember
	}
	// Folder is the group's folder on its computer.
	Folder    string
	ReplyMode struct{ Kind, BotID string }
	// Latest is the room's newest post, on the groups list.
	Latest *struct {
		AuthorName *string
		Text       string
		At         int64
	}
}
type Message struct {
	ID, Text   string
	Sequence   int
	CreatedAt  int64
	Author     struct{ Kind, Name string }
	ServeState string
	Turns      []Turn
	// PausedAfter is how many hand-offs ran when a cap refused the next one.
	PausedAfter int
	// AutomationRun is set on a post an automation made, not one the owner wrote.
	AutomationRun *struct {
		Trigger    string
		Wait       *struct{}
		Automation struct{ Name string }
	}
}
type (
	Turn struct {
		OperationID, BotID, BotName          string
		Reply, Answer, Error, Outcome, State string
		// HandedBy is the bot that handed this turn the post.
		HandedBy   string
		DurationMs int64
	}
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
	ReplyMenu                       bool // the group composer's Replies menu is open

	Search, Page, DraftName string

	Members                                         map[string]bool
	Sources                                         []Source
	Groups                                          []Group
	Room                                            Room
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

	OnLook           func(b Bot, avatar, color, outfit string)
	GenerateAvatar   func(context.Context, string, string, func([]byte, error))
	UploadAvatar     func(Bot, []byte)
	OnUndo           func(Bot, string)
	OnLookNow        func(Bot)
	OnCreate         func(NewBotRequest)
	OnImport         func()
	OnNewChat        func(Bot)
	OnDelete         func(Bot)
	OnRestore        func(Bot)
	OnGroupCreate    func(string, []string)
	OnRoom           func(group, thread string, before int)
	OnGroupReplyMode func(group Group, kind, botID string)
	OnThread         func(Group)
	OnSuggestion     func(Bot, string, string)
	OnStopWorker     func(Bot, Work)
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

// EnterRoom points the pane at a group's chat. Another group or thread starts empty.
func (s *State) EnterRoom(group, thread string) {
	if s.GroupID != group || s.ThreadID != thread {
		s.Room, s.Panel.member = Room{}, ""
	}
	s.GroupID, s.ThreadID = group, thread
}

// TurnNote is what a turn without a reply shows in its place.
func TurnNote(t Turn) string {
	switch {
	case t.Error != "":
		return "Failed: " + t.Error
	case TurnWorking(t) || (t.State == "" && t.Outcome == ""):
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

// TurnWorking reports whether a turn is still queued or running.
func TurnWorking(t Turn) bool { return t.State == "queued" || t.State == "running" }

// RoomWorking reports whether Stop has anything to stop: a post still being served, or a turn
// still queued or running.
func RoomWorking(msgs []Message) bool {
	for _, msg := range msgs {
		if msg.ServeState == "pending" || msg.ServeState == "serving" || slices.ContainsFunc(msg.Turns, TurnWorking) {
			return true
		}
	}
	return false
}
