package bots

import "context"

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
	Collapsed, ShowOlder            map[string]bool
	Folded, SearchOpen              bool
	NewBot                          *NewBotDraft
	EditGroup                       Group
	Schedule                        Schedule
	PendingAsk, AskFor, OpenFailure string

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

	OnPicture      func(Bot, string)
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
	OnThread       func(Group)
	OnSuggestion   func(Bot, string, string)
}

func (s *State) openPage(name string) {
	s.ClearKeys()
	s.EditGroup = Group{}
	s.Page, s.ActionError, s.DraftName = name, "", ""
	s.Members = map[string]bool{}
}
