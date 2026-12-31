package bots

import (
	"context"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/uikit"
)

type Chat struct {
	Unseen, NeedsReply                bool
	LastAnswer                        string
	ID, Title, Agent, Status, LastAsk string
	CreatedAt, UpdatedAt              int64
	Home, Closed                      bool
	// GroupID is the room a member chat belongs to; such a chat is not one of the bot's own.
	GroupID string
	// Ask is what a chat that needs a reply waits on, where the host told.
	Ask ChatAsk `json:"-"`
}

// ChatAsk is the first open prompt of a chat: an approval of a tool, or a question.
type ChatAsk struct {
	ItemID   string
	Approval bool
	Tool     string // the tool an approval is for
	Text     string // the command or path to approve, or the question
}

func (k ChatAsk) line() string {
	var parts []string
	switch {
	case k.Approval && k.Tool != "":
		parts = append(parts, "Permission", k.Tool)
	case k.Approval:
		parts = append(parts, "Permission needed")
	case k.Text == "":
		return "Waiting for you"
	}
	if text := strings.Join(strings.Fields(k.Text), " "); text != "" {
		parts = append(parts, text)
	}
	return strings.Join(parts, " · ")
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
	MachineID         string
	MachineName       string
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
	Images     []struct{ Path string }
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
	Suggestion struct{ ID, Title, Why, Ask string }
	Work       struct {
		DispatchID, ChatID, TaskID, WorkerStatus, PR, Title string
		SessionID, Terminal, WorktreeID, Agent              string
		// Server is the paired server the worker runs on; "" is this computer.
		Server string
	}
	MemoryRow struct {
		At       int64
		By       struct{ Kind, Of string }
		ID       string
		Undoable bool
		Change   struct{ Added, Removed []struct{ Line string } }
	}
)

type LocalState struct {
	view                 sidebarView
	order                []string // the owner's own order of rows, by key
	pins                 []string // pinned bot IDs in pin order
	folders              []BotFolder
	FolderEdit           *FolderDraft // the folder dialog that shows
	Bundle               *BundleDraft // the export or import dialog that shows
	Batch                *BatchDraft  // the same for several bots; Bundle opens over it
	layoutRead           bool
	Collapsed, ShowOlder map[string]bool
	Folded, SearchOpen   bool
	NewBot               *NewBotDraft
	EditGroup            Group
	Schedule             Schedule
	OpenFailure          string
	// Asks are the words a suggestion's Start (or a template's first message) leaves in a bot's message
	// box, by bot: they wait for the bot's chat to open, whichever bot is open when they are made.
	Asks map[string]string

	Search, Page, DraftName string

	Members                                         map[string]bool
	Sources                                         []Source
	Groups                                          []Group
	Room                                            Room
	GroupID, ThreadID, ChatID, Confirm, ActionError string
	// closedTabs are the chats whose tab the owner closed on a bot's page, by chat ID. They
	// outlive a visit to another bot; opening a chat again brings its tab back.
	closedTabs map[string]bool
	Drafts     map[string]string
	itemFiles  map[itemFileScope]*itemFileDraft
	decisions  map[decisionScope]map[int]heldDecision
	// picks are the bots picked in a draft, by its key.
	picks map[string]*uikit.MentionPicks
}
type LocalActions struct {
	OnBotWork           func(b Bot, topic, choice string)
	OnSchedule          func(Bot, string, string, string)
	OnAutomation        func(Bot, Automation, string)
	OnEditAutomation    func(Bot, Automation)
	OnOpenRun           func(Bot, Automation, string)
	OnManageAutomations func(Bot, string)
	OnNewAutomation     func(Bot)
	OnNewItemAutomation func(Bot, Item)
	OnToolSignIn        func(Bot, Tool, string)
	LoadTool            func(Bot, *ToolEditor)
	SaveTool            func(Bot, *ToolEditor)
	OnItemChange        func(Bot, Item, string, string)
	ReadItemPicture     func(machineID, path string) ([]byte, error)
	PickItemFiles       func(Bot, func([]ItemAttachment))
	OnItemFiles         func(Bot, Item, string, string, []ItemAttachment)
	OnDecisionReply     func(Bot, Item, string, ItemReply, func())
	OnItemStatus        func(Bot, Item, string, string)
	OnItemSnooze        func(Bot, Item, int64)
	OnItemReassign      func(Bot, Item, string)
	OnItemOpened        func(Bot, Item)

	OnLook         func(b Bot, avatar, color, outfit string)
	GenerateAvatar func(context.Context, string, string, func([]byte, error))
	UploadAvatar   func(Bot, []byte)
	OnUndo         func(Bot, string)
	OnLookNow      func(Bot)
	OnCreate       func(NewBotRequest)
	OnImport       func()
	// OnExport opens the export dialog of a bot, and OnExportSave saves what it shows.
	OnExport     func(Bot)
	OnExportSave func(*BundleDraft)
	// OnImportFile asks for files of exported bots and shows them; OnImportBundle makes the bot.
	OnImportFile   func()
	OnImportBundle func(*BundleDraft)
	// OnBatchGather reads the files of the bots ticked for an export, OnBatchSave saves them as one
	// file, and OnBatchImport makes the bots the dialog has queued.
	OnBatchGather    func(*BatchDraft)
	OnBatchSave      func(*BatchDraft)
	OnBatchImport    func(*BatchDraft)
	OnNewChat        func(Bot)
	OnDelete         func(Bot)
	OnRestore        func(Bot)
	OnGroupCreate    func(string, []string)
	OnRoom           func(group, thread string, before int)
	OnGroupReplyMode func(group Group, kind, botID string)
	OnThread         func(Group)
	OnSuggestion     func(Bot, string, string)
	OnStopWorker     func(Bot, Work)
	// OnDeleteChat deletes one of the bot's chats for good; never its Home Chat.
	OnDeleteChat func(b Bot, chatID string)
}

func (s *State) openPage(name string) {
	s.ClearKeys()
	s.EditGroup = Group{}
	s.Page, s.ActionError, s.DraftName = name, "", ""
	s.Members = map[string]bool{}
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
