package bots

// Chats tab state (phase 5): the bot's chat tree (Orca's bots.chatTree), its own side chats as the
// bot row's line reads them (bots.chats.own), and unseen counts per bot (bots.chats.unseen). The
// view itself lands in phase 6 (chats_tab.go); this file only holds the data types and parsers.

// CancelledWait is a wait automation that was deleted while it still waited, kept on the bot so the
// wait card in its chat can say Cancelled after a reload (Orca's bot-cancelled-waits.ts).
type CancelledWait struct {
	AutomationID string `json:"automationId"`
	At           int64  `json:"at"`
}

// ChatTreeWorker is one worker row nested under a chat.
type ChatTreeWorker struct {
	Key        string `json:"key"`
	Title      string `json:"title"`
	Branch     string `json:"branch,omitempty"`
	State      string `json:"state"`
	StartedAt  int64  `json:"startedAt"`
	SettledAt  int64  `json:"settledAt,omitempty"`
	WorktreeID string `json:"worktreeId,omitempty"`
	PaneKey    string `json:"paneKey,omitempty"`
	Note       string `json:"note,omitempty"`
	DispatchID string `json:"dispatchId,omitempty"`
	Agent      string `json:"agent,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

// ChatTreeChat is one chat row of the tree: Home or a side chat, its live state, preview, workers,
// and the cancelled waits on its bot when there are any.
type ChatTreeChat struct {
	ChatID         string            `json:"chatId"`
	Title          string            `json:"title"`
	Origin         string            `json:"origin"`
	OriginLabel    string            `json:"originLabel,omitempty"`
	Live           string            `json:"live"`
	LastActiveAt   int64             `json:"lastActiveAt"`
	Unread         bool              `json:"unread"`
	Closed         bool              `json:"closed"`
	Tab            bool              `json:"tab,omitempty"`
	Unseen         bool              `json:"unseen,omitempty"`
	Preview        string            `json:"preview,omitempty"`
	Running        []ChatTreeWorker  `json:"running"`
	RunningTotal   int               `json:"runningTotal"`
	Finished       []ChatTreeWorker  `json:"finished"`
	FinishedTotal  int               `json:"finishedTotal"`
	FailedTotal    int               `json:"failedTotal"`
	CancelledWaits []CancelledWait   `json:"cancelledWaits,omitempty"`
	Run            map[string]any    `json:"run,omitempty"`
	Person         map[string]string `json:"person,omitempty"`
}

// ChatTree is bots.chatTree's answer: chats in tree order (Home, waiting, replying, newest, closed
// last), workspaceChats by chat id, and any cancelled waits on the bot.
type ChatTree struct {
	Chats          []ChatTreeChat    `json:"chats"`
	WorkspaceChats map[string]string `json:"workspaceChats"`
	People         []any             `json:"people,omitempty"`
	CancelledWaits []CancelledWait   `json:"cancelledWaits,omitempty"`
}

// ChatRow is one of a bot's own open side chats, as bots.chats.own names it for its row's line.
type ChatRow struct {
	PaneKey string `json:"paneKey"`
	Title   string `json:"title"`
}

// ChatRows is bots.chats.own's chats map: bot id -> its own side chats.
type ChatRows map[string][]ChatRow

// Unseen is bots.chats.unseen's map: bot id -> how many chats the bot started that its owner has
// not opened yet.
type Unseen map[string]int

// ParseChatTree reads bots.chatTree's answer; an empty tree when it cannot be read.
func ParseChatTree(v any) ChatTree {
	var raw struct {
		Chats          []ChatTreeChat    `json:"chats"`
		WorkspaceChats map[string]string `json:"workspaceChats"`
		People         []any             `json:"people"`
		CancelledWaits []CancelledWait   `json:"cancelledWaits"`
	}
	DecodeInto(v, &raw)
	if raw.Chats == nil {
		raw.Chats = []ChatTreeChat{}
	}
	if raw.WorkspaceChats == nil {
		raw.WorkspaceChats = map[string]string{}
	}
	return ChatTree{
		Chats:          raw.Chats,
		WorkspaceChats: raw.WorkspaceChats,
		People:         raw.People,
		CancelledWaits: raw.CancelledWaits,
	}
}

// ParseChatRows reads bots.chats.own's answer: only its `chats` object (bot id -> rows).
func ParseChatRows(v any) ChatRows {
	var raw struct {
		Chats map[string][]ChatRow `json:"chats"`
	}
	DecodeInto(v, &raw)
	if raw.Chats == nil {
		return ChatRows{}
	}
	return ChatRows(raw.Chats)
}

// ParseUnseen reads bots.chats.unseen's answer: only its `unseen` map (bot id -> count).
func ParseUnseen(v any) Unseen {
	var raw struct {
		Unseen map[string]int `json:"unseen"`
	}
	DecodeInto(v, &raw)
	if raw.Unseen == nil {
		return Unseen{}
	}
	return Unseen(raw.Unseen)
}

// ParseCancelledWaits reads a bot record's (or chat row's) cancelledWaits list.
func ParseCancelledWaits(v any) []CancelledWait {
	if v == nil {
		return nil
	}
	var out []CancelledWait
	DecodeInto(v, &out)
	kept := out[:0]
	for _, cw := range out {
		if cw.AutomationID != "" {
			kept = append(kept, cw)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// ChatCounts sums the live workers under all chats in the tree (for compact tab/sidebar badges).
func (t ChatTree) LiveWorkers() int {
	n := 0
	for _, c := range t.Chats {
		n += len(c.Running)
	}
	return n
}

// HasGoing reports whether any chat is replying, waiting on the owner, or has workers running.
func (t ChatTree) HasGoing() bool {
	for _, c := range t.Chats {
		if c.Live == "replying" || c.Live == "needs-you" || len(c.Running) > 0 {
			return true
		}
	}
	return false
}
