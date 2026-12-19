package bots

import (
	"sort"
	"strings"
)

// Phase 6 UI state: sidebar bots section, chats tab/tree, workers, activity, hand-to-bot and groups.
// Everything here is additive to State; existing tabs keep their own state fields. No field is
// written unless the owner clicks something (or a loader lands an answer).

const (
	GroupMembersMax = 200
	GroupNameMax    = 64
	SidebarChatPage = 4
)

// Phase6State is the state of the phase 6 surfaces.
type Phase6State struct {
	// Sidebar bots section
	SidebarSearch   string
	CollapsedBots   map[string]bool
	CollapseAllBots bool
	ChatLimits      map[string]int // bot id -> chats shown under the bot (paging older chats)
	RenameBotID     string
	RenameBotDraft  string

	// Home tab
	KickoffBusy map[string]bool
	SendAgainID string

	// Chats tab
	ChatsQuery      string
	ChatsScope      string // "own" (default) | "all"
	ChatsPerson     string // "" (you) | "everyone"
	ChatsUnseenOnly bool
	ChatsUnfolded   map[string]bool
	ChatRenamingID  string
	ChatRenameDraft string
	ChatSteerID     string
	ChatSteerDraft  string
	SearchChats     []ChatTreeChat
	SearchMatches   map[string]map[string]bool
	SearchMore      int
	SearchLoading   bool
	SearchDone      bool
	SearchErr       string

	// Workers / activity
	WorkRows  []WorkRow
	WorkErr   string
	Activity  ActivityData
	ActivityE string

	// Groups
	GroupsLoaded         bool
	GroupsErr            string
	Groups               []BotGroup
	GroupSelectedID      string
	GroupThreadID        string
	GroupCreateOpen      bool
	GroupCreate          GroupDraft
	GroupCreateErr       string
	GroupCreateBusy      bool
	GroupDeleteConfirm   bool
	GroupDeleteID        string
	GroupDeleteBusy      bool
	GroupRooms           map[string]*GroupRoomState // groupID + "\x00" + threadID
	GroupOpen            bool
	GroupShowItems       bool
	GroupShowApprovals   bool
	GroupShowMembers     bool
	GroupThreadOrder     map[string][]string
	GroupQuietWake       bool
	GroupJournal         bool
	GroupThreadsOpen     bool
	GroupReplyPickerOpen bool
	GroupMembersOpen     bool
	GroupRenameThreadID  string
	GroupRenameDraft     string
	GroupReadOnly        bool   // paired window/phone reading a group with remote members: cannot post
	GroupItemsScope      string // "group" | "all"
	GroupItems           []Item
	GroupItemsLoaded     bool
	GroupItemsErr        string

	// Hand to bot
	HandOpen    bool
	HandBotID   string
	HandGoal    string
	HandNewChat bool
	HandBusy    bool
	HandErr     string
	HandSource  string
}

// NewPhase6State returns a ready phase 6 state.
func NewPhase6State() *Phase6State {
	return &Phase6State{
		CollapsedBots:    map[string]bool{},
		ChatLimits:       map[string]int{},
		KickoffBusy:      map[string]bool{},
		ChatsUnfolded:    map[string]bool{},
		GroupRooms:       map[string]*GroupRoomState{},
		GroupThreadOrder: map[string][]string{},
		SearchMatches:    map[string]map[string]bool{},
		ChatsScope:       "own",
		GroupItemsScope:  "group",
	}
}

// Phase6 returns (creating when needed) the phase 6 UI state.
func (s *State) Phase6() *Phase6State {
	if s.P6 == nil {
		s.P6 = NewPhase6State()
	}
	p := s.P6
	if p.CollapsedBots == nil {
		p.CollapsedBots = map[string]bool{}
	}
	if p.ChatLimits == nil {
		p.ChatLimits = map[string]int{}
	}
	if p.KickoffBusy == nil {
		p.KickoffBusy = map[string]bool{}
	}
	if p.ChatsUnfolded == nil {
		p.ChatsUnfolded = map[string]bool{}
	}
	if p.GroupRooms == nil {
		p.GroupRooms = map[string]*GroupRoomState{}
	}
	if p.SearchMatches == nil {
		p.SearchMatches = map[string]map[string]bool{}
	}
	if p.ChatsScope == "" {
		p.ChatsScope = "own"
	}
	if p.GroupItemsScope == "" {
		p.GroupItemsScope = "group"
	}
	return p
}

// UsageStop is a chat or bot stopped on its agent's usage limit.
type UsageStop struct {
	Agent string
	At    int64
	Auto  bool
}

// ParseUsageStop reads an optional usageLimit field ({agent, at, auto}).
func ParseUsageStop(v any) *UsageStop {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	st := &UsageStop{}
	st.Agent, _ = m["agent"].(string)
	st.Auto, _ = m["auto"].(bool)
	switch at := m["at"].(type) {
	case float64:
		st.At = int64(at)
	case int64:
		st.At = at
	case int:
		st.At = int64(at)
	}
	if st.Agent == "" && st.At == 0 {
		return nil
	}
	return st
}

// ---------- Sidebar ----------

// BotSearchMatches reports whether b matches the sidebar search query (name, agent, specialty).
func (s *State) BotSearchMatches(b Bot, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	return strings.Contains(strings.ToLower(b.Name), q) ||
		strings.Contains(strings.ToLower(b.Agent), q) ||
		strings.Contains(strings.ToLower(b.Specialty), q)
}

// CollapseAll flips every bot's chat tree folded/unfolded.
func (s *State) CollapseAllBotsNow(collapse bool) {
	p := s.Phase6()
	p.CollapseAllBots = collapse
	for i := range s.Bots {
		p.CollapsedBots[s.Bots[i].ID] = collapse
	}
}

// BotCollapsed reports whether the bot's chats/workers tree is folded.
func (s *State) BotCollapsed(botID string) bool {
	return s.Phase6().CollapsedBots[botID] || s.Phase6().CollapseAllBots
}

// CycleBot selects the next (delta=1) or previous (delta=-1) bot in the list, wrapping around.
func (s *State) CycleBot(delta int) string {
	if len(s.Bots) == 0 {
		return ""
	}
	idx := -1
	for i := range s.Bots {
		if s.Bots[i].ID == s.SelectedID {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = 0
		if delta < 0 {
			idx = len(s.Bots) - 1
		}
	} else {
		idx = (idx + delta) % len(s.Bots)
		if idx < 0 {
			idx += len(s.Bots)
		}
	}
	s.SelectedID = s.Bots[idx].ID
	return s.SelectedID
}

// BeginBotRename starts inline renaming of one sidebar row.
func (s *State) BeginBotRename(botID string) {
	p := s.Phase6()
	p.RenameBotID = botID
	p.RenameBotDraft = ""
	for i := range s.Bots {
		if s.Bots[i].ID == botID {
			p.RenameBotDraft = s.Bots[i].Name
		}
	}
}

// ---------- Chats tab / tree ----------

// ChatTreeFor returns a bot's loaded chat tree (empty when not loaded yet).
func (s *State) ChatTreeFor(botID string) ChatTree {
	return s.Detail(botID).ChatTree
}

// ChatUnseenCount is how many chats the bot started that the owner has not opened.
func (s *State) ChatUnseenCount(botID string) int {
	if n := s.Detail(botID).Unseen[botID]; n > 0 {
		return n
	}
	n := 0
	for _, c := range s.Detail(botID).ChatTree.Chats {
		if c.Unseen {
			n++
		}
	}
	return n
}

// VisibleChats filters the bot's tree chats by the Chats tab's query/scope/unseen/person filter.
func (s *State) VisibleChats(botID string) []ChatTreeChat {
	p := s.Phase6()
	tree := s.ChatTreeFor(botID)
	if strings.TrimSpace(p.ChatsQuery) != "" && p.SearchDone {
		if p.SearchErr != "" {
			return nil
		}
		out := append([]ChatTreeChat(nil), p.SearchChats...)
		return out
	}
	out := make([]ChatTreeChat, 0, len(tree.Chats))
	q := strings.ToLower(strings.TrimSpace(p.ChatsQuery))
	for _, c := range tree.Chats {
		if p.ChatsScope == "own" && c.Person != nil && c.Person["name"] != "" {
			continue
		}
		if p.ChatsPerson == "everyone" {
			// show every person's chats
		}
		if p.ChatsUnseenOnly && !c.Unseen && !c.Unread {
			continue
		}
		if q != "" {
			hay := strings.ToLower(c.Title + " " + c.Preview + " " + c.OriginLabel)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Origin == "home" && !out[i].Closed {
			return true
		}
		if out[j].Origin == "home" && !out[j].Closed {
			return false
		}
		return out[i].LastActiveAt > out[j].LastActiveAt
	})
	return out
}

// VisibleWorkers are the workers nested under one chat (running, then finished).
func VisibleWorkers(c ChatTreeChat) []ChatTreeWorker {
	out := make([]ChatTreeWorker, 0, len(c.Running)+len(c.Finished))
	out = append(out, c.Running...)
	out = append(out, c.Finished...)
	return out
}

// ChatOriginLabel is the human place/origin of a chat row (Home Chat, connector, automation, Side chat).
func ChatOriginLabel(c ChatTreeChat) string {
	if c.OriginLabel != "" {
		return c.OriginLabel
	}
	switch c.Origin {
	case "home":
		return "Home Chat"
	case "automation":
		return "Automation run"
	case "side", "":
		return "Side chat"
	case "slack":
		return "Slack thread"
	case "github":
		return "GitHub thread"
	case "linear":
		return "Linear issue"
	default:
		return strings.ToUpper(c.Origin[:1]) + c.Origin[1:] + " chat"
	}
}

// ChatLiveLabel is the row's live state text.
func ChatLiveLabel(c ChatTreeChat) string {
	switch c.Live {
	case "replying":
		return "Replying…"
	case "needs-you":
		return "Waiting for you"
	}
	return ""
}

// ChatHasDelete reports whether a chat may be deleted (live Home stays).
func ChatHasDelete(c ChatTreeChat) bool {
	return c.Run == nil && !((c.Origin == "home") && !c.Closed)
}

// CancelledWaitsFor returns the cancelled waits on a bot or its Home chat (deduplicated).
func (s *State) CancelledWaitsFor(b Bot) []CancelledWait {
	seen := map[string]bool{}
	var out []CancelledWait
	add := func(list []CancelledWait) {
		for _, cw := range list {
			if cw.AutomationID == "" || seen[cw.AutomationID] {
				continue
			}
			seen[cw.AutomationID] = true
			out = append(out, cw)
		}
	}
	add(b.CancelledWaits)
	for _, c := range s.Detail(b.ID).ChatTree.Chats {
		if c.Origin == "home" || len(s.Detail(b.ID).ChatTree.Chats) == 1 {
			add(c.CancelledWaits)
		}
	}
	add(s.Detail(b.ID).ChatTree.CancelledWaits)
	return out
}

// ChatsWithRun returns the tree chats that carry a run record (failed automation runs offer Send again).
func (s *State) ChatsWithRun(botID string) []ChatTreeChat {
	var out []ChatTreeChat
	for _, c := range s.Detail(botID).ChatTree.Chats {
		if c.Run != nil {
			out = append(out, c)
		}
	}
	return out
}

// RunField reads a string field from a chat's Run map.
func RunField(c ChatTreeChat, key string) string {
	if c.Run == nil {
		return ""
	}
	s, _ := c.Run[key].(string)
	return s
}

// ---------- Workers / activity ----------

// WorkRow is one row of bots.work.list.
type WorkRow struct {
	DispatchID   string
	ChatID       string
	Status       string
	WorkerStatus string
	WorktreeID   string
	TaskID       string
	Branch       string
	PR           string
	CreatedAt    int64
	ChatTitle    string
}

// ParseWorkRows reads bots.work.list's answer.
func ParseWorkRows(v any) []WorkRow {
	var raw struct {
		Work []map[string]any `json:"work"`
	}
	DecodeInto(v, &raw)
	out := make([]WorkRow, 0, len(raw.Work))
	for _, m := range raw.Work {
		str := func(k string) string { s, _ := m[k].(string); return s }
		row := WorkRow{
			DispatchID: str("dispatchId"), ChatID: str("chatId"), Status: str("status"),
			WorkerStatus: str("workerStatus"), WorktreeID: str("worktreeId"), TaskID: str("taskId"), Branch: str("branch"),
		}
		switch pr := m["pr"].(type) {
		case string:
			row.PR = pr
		case map[string]any:
			row.PR, _ = pr["url"].(string)
			if row.PR == "" {
				row.PR, _ = pr["number"].(string)
			}
		}
		switch at := m["createdAt"].(type) {
		case float64:
			row.CreatedAt = int64(at)
		}
		out = append(out, row)
	}
	return out
}

// ActivityCard is one generic row from bots.activity (an agent, worker, hand-over, wait or automation).
type ActivityCard struct {
	ID         string
	Title      string
	Detail     string
	State      string
	Agent      string
	Branch     string
	WorktreeID string
	PR         string
	At         int64
	Kind       string
}

// ActivityData is bots.activity's answer, grouped by the sections the panel draws.
type ActivityData struct {
	HandedAgents    []ActivityCard
	RecordedWorkers []ActivityCard
	HandedWorktrees []ActivityCard
	Workers         []ActivityCard
	InProgress      []ActivityCard
	Completed       []ActivityCard
	Automations     []ActivityCard
	Waits           []ActivityCard
}

// ParseActivity reads bots.activity's answer. It accepts the generic list shapes GOrca returns and
// the explicit handed/recorded/worktree lists Orca names, tolerantly.
func ParseActivity(v any) ActivityData {
	var out ActivityData
	m, ok := v.(map[string]any)
	if !ok {
		return out
	}
	read := func(key string) []ActivityCard {
		list, ok := m[key].([]any)
		if !ok {
			return nil
		}
		cards := make([]ActivityCard, 0, len(list))
		for _, item := range list {
			im, _ := item.(map[string]any)
			if im == nil {
				continue
			}
			card := ActivityCard{Kind: strings.TrimSuffix(key, "s")}
			str := func(keys ...string) string {
				for _, k := range keys {
					if s, _ := im[k].(string); s != "" {
						return s
					}
				}
				return ""
			}
			card.ID = str("id", "dispatchId", "workerId", "paneKey", "worktreeId", "automationId", "name")
			card.Title = str("title", "name", "summary", "text", "automationName")
			card.Detail = str("detail", "note", "summary", "text", "status")
			card.State = str("state", "status")
			card.Agent = str("agent")
			card.Branch = str("branch")
			card.WorktreeID = str("worktreeId")
			card.PR = str("pr", "prUrl")
			if card.Title == "" {
				card.Title = card.ID
			}
			if card.Detail == "" {
				card.Detail = card.State
			}
			if at, ok := im["at"].(float64); ok {
				card.At = int64(at)
			} else if at, ok := im["createdAt"].(float64); ok {
				card.At = int64(at)
			} else if at, ok := im["startedAt"].(float64); ok {
				card.At = int64(at)
			}
			cards = append(cards, card)
		}
		return cards
	}
	out.HandedAgents = read("handedAgents")
	out.RecordedWorkers = read("recordedWorkers")
	out.HandedWorktrees = read("handedWorktrees")
	out.Workers = read("workers")
	out.InProgress = read("inProgress")
	out.Completed = read("completed")
	out.Automations = read("automations")
	out.Waits = read("waits")
	return out
}

// ---------- Groups ----------

// BotGroupMember is one member seat in a group room.
type BotGroupMember struct {
	BotID     string `json:"botId"`
	SessionID string `json:"sessionId"`
}

// BotGroupThread is a named thread room inside a group.
type BotGroupThread struct {
	ID        string           `json:"id"`
	CreatedAt int64            `json:"createdAt"`
	Members   []BotGroupMember `json:"members"`
	Title     string           `json:"title,omitempty"`
}

// BotGroupReplyMode says who answers the owner's posts in a group.
type BotGroupReplyMode struct {
	Kind  string `json:"kind"` // bot, all, mentions
	BotID string `json:"botId,omitempty"`
}

// BotGroupLatest is the newest post preview on a group row.
type BotGroupLatest struct {
	AuthorName string `json:"authorName"`
	Text       string `json:"text"`
	At         int64  `json:"at"`
}

// BotGroupRemoteMember is one member bot on a paired computer, matching Orca's BotGroupRemoteMember.
type BotGroupRemoteMember struct {
	EnvironmentID string  `json:"environmentId"`
	BotID         string  `json:"botId"`
	ChatSessionID string  `json:"chatSessionId,omitempty"`
	Computer      string  `json:"computer,omitempty"`
	JoinedAfter   int     `json:"joinedAfter,omitempty"`
	Name          string  `json:"name"`
	Avatar        *string `json:"avatar,omitempty"`
	Agent         string  `json:"agent,omitempty"`
}

// BotGroupRemoteAnswer is the answer (or notice) a remote member gave under a post.
type BotGroupRemoteAnswer struct {
	Kind      string `json:"kind"` // answer | notice
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// BotGroupRemoteAsk is one post's question to a remote member and where it stands.
type BotGroupRemoteAsk struct {
	EnvironmentID string                `json:"environmentId"`
	BotID         string                `json:"botId"`
	ChatSessionID string                `json:"chatSessionId,omitempty"`
	Computer      string                `json:"computer,omitempty"`
	Name          string                `json:"name"`
	Avatar        *string               `json:"avatar,omitempty"`
	Agent         string                `json:"agent,omitempty"`
	RequestID     string                `json:"requestId"`
	State         string                `json:"state"`
	Error         string                `json:"error,omitempty"`
	Held          bool                  `json:"held,omitempty"`
	Stopped       bool                  `json:"stopped,omitempty"`
	Reply         *BotGroupRemoteAnswer `json:"reply,omitempty"`
}

// BotGroup is one group room, matching bots.groups.list/read records.
type BotGroup struct {
	ID              string                 `json:"id"`
	Name            string                 `json:"name"`
	HostID          string                 `json:"hostId"`
	Revision        int                    `json:"revision"`
	Folder          string                 `json:"folder"`
	FolderWorkspace string                 `json:"folderWorkspaceId"`
	CreatedAt       int64                  `json:"createdAt"`
	Members         []BotGroupMember       `json:"members"`
	RemoteMembers   []BotGroupRemoteMember `json:"remoteMembers,omitempty"`
	Threads         []BotGroupThread       `json:"threads,omitempty"`
	ReplyMode       BotGroupReplyMode      `json:"replyMode"`
	SidebarOrder    *int                   `json:"sidebarOrder,omitempty"`
	Latest          *BotGroupLatest        `json:"latest,omitempty"`
}

// HostLabel is the group's host line: local until Phase 8 adds paired hosts.
func (g BotGroup) HostLabel() string {
	if g.HostID == "" || g.HostID == "local" {
		return "local"
	}
	return g.HostID
}

// BotGroupAuthor is the author of a post.
type BotGroupAuthor struct {
	Kind string `json:"kind"` // owner, bot
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// BotGroupTurn is one member's turn serving a post.
type BotGroupTurn struct {
	OperationID string   `json:"operationId"`
	BotID       string   `json:"botId"`
	BotName     string   `json:"botName"`
	Agent       string   `json:"agent"`
	SessionID   string   `json:"sessionId"`
	Error       string   `json:"error,omitempty"`
	Reply       *string  `json:"reply,omitempty"`
	Outcome     string   `json:"outcome,omitempty"`
	DurationMs  int64    `json:"durationMs,omitempty"`
	HandedOff   []string `json:"handedOff,omitempty"`
	State       string   `json:"state,omitempty"`
	HandedBy    string   `json:"handedBy,omitempty"`
}

// BotGroupMessage is one post/reply in a group room.
type BotGroupMessage struct {
	ID         string         `json:"id"`
	GroupID    string         `json:"groupId"`
	ThreadID   string         `json:"threadId,omitempty"`
	Sequence   int            `json:"sequence"`
	Author     BotGroupAuthor `json:"author"`
	Text       string         `json:"text"`
	FollowUps  string         `json:"followUps,omitempty"`
	CreatedAt  int64          `json:"createdAt"`
	Mentioned  bool           `json:"mentioned,omitempty"`
	Turns      []BotGroupTurn `json:"turns"`
	ServeState string         `json:"serveState,omitempty"`
	// Phase 8: remote questions/answers, images, automation post focus.
	RemoteAsks      []BotGroupRemoteAsk `json:"remoteAsks,omitempty"`
	Images          []string            `json:"images,omitempty"`
	ResponderBotIDs []string            `json:"responderBotIds,omitempty"`
	AutomationRunID string              `json:"automationRunId,omitempty"`
}

// GroupRoomState is the loaded transcript and local view state of one room.
type GroupRoomState struct {
	Group        BotGroup
	Messages     []BotGroupMessage
	HasOlder     bool
	Loaded       bool
	Err          string
	SeenSequence int
	Composer     string
	TurnRows     map[string][]string // operationId -> item texts (bots.groups.turnRows)
	ThreadID     string
}

// GroupRoomKey identifies one room (the main room uses an empty thread id).
func GroupRoomKey(groupID, threadID string) string { return groupID + "\x00" + threadID }

// Room returns (creating when needed) the loaded room state for a group/thread.
func (p *Phase6State) Room(groupID, threadID string) *GroupRoomState {
	key := GroupRoomKey(groupID, threadID)
	r := p.GroupRooms[key]
	if r == nil {
		r = &GroupRoomState{TurnRows: map[string][]string{}, ThreadID: threadID}
		p.GroupRooms[key] = r
	}
	if r.TurnRows == nil {
		r.TurnRows = map[string][]string{}
	}
	return r
}

// ParseGroups reads bots.groups.list's answer.
func ParseGroups(v any) []BotGroup {
	var raw struct {
		Groups []BotGroup `json:"groups"`
	}
	DecodeInto(v, &raw)
	if raw.Groups == nil {
		return []BotGroup{}
	}
	return raw.Groups
}

// ParseGroupRead reads bots.groups.read's answer: group, messages and hasOlder.
func ParseGroupRead(v any) (BotGroup, []BotGroupMessage, bool) {
	var raw struct {
		Group    BotGroup          `json:"group"`
		Messages []BotGroupMessage `json:"messages"`
		HasOlder bool              `json:"hasOlder"`
	}
	DecodeInto(v, &raw)
	if raw.Messages == nil {
		raw.Messages = []BotGroupMessage{}
	}
	return raw.Group, raw.Messages, raw.HasOlder
}

// ParseTurnRows reads bots.groups.turnRows' items as text rows (what a member did during its turn).
func ParseTurnRows(v any) []string {
	var raw struct {
		Items []map[string]any `json:"items"`
	}
	DecodeInto(v, &raw)
	out := make([]string, 0, len(raw.Items))
	for _, it := range raw.Items {
		text, _ := it["text"].(string)
		if text == "" {
			text, _ = it["title"].(string)
		}
		if text == "" {
			text, _ = it["kind"].(string)
		}
		if text != "" {
			out = append(out, text)
		}
	}
	return out
}

// GroupDraft is what the New group dialog has filled in.
type GroupDraft struct {
	Name       string                 `json:"name"`
	BotIDs     []string               `json:"botIds"` // bots on this computer
	RemoteBots []BotGroupRemoteMember `json:"remoteBots,omitempty"`
	Query      string
	Capture    bool // tests may inject text directly
}

// GroupCreateError validates the New group dialog: a name of 1..64 chars, 1..200 bot ids, no
// duplicate names among the selected members, and at least one member on this computer ("local").
// It returns "" when the group may be created.
func (s *State) GroupCreateError(d GroupDraft) string {
	name := strings.TrimSpace(d.Name)
	if name == "" {
		return "Name your group."
	}
	if len([]rune(name)) > GroupNameMax {
		return "Group names are at most 64 characters."
	}
	if len(d.BotIDs) == 0 && len(d.RemoteBots) > 0 {
		return "This group needs at least one bot on this computer."
	}
	if len(d.BotIDs) == 0 {
		return "Pick at least one bot for the group."
	}
	if len(d.BotIDs)+len(d.RemoteBots) > GroupMembersMax {
		return "A group has at most 200 bots."
	}
	seenIDs := map[string]bool{}
	seenNames := map[string]bool{}
	local := false
	for _, id := range d.BotIDs {
		if seenIDs[id] {
			continue
		}
		seenIDs[id] = true
		var b *Bot
		for i := range s.Bots {
			if s.Bots[i].ID == id {
				b = &s.Bots[i]
				break
			}
		}
		if b == nil {
			return "Pick bots from the list."
		}
		key := strings.ToLower(strings.TrimSpace(b.Name))
		if seenNames[key] {
			return "Group members need different names."
		}
		seenNames[key] = true
		if b.HostID == "" || b.HostID == "local" {
			local = true
		}
	}
	if !local {
		return "This group needs at least one bot on this computer."
	}
	// Remote members share the name space with local members so @mentions stay unambiguous.
	seenRemote := map[string]bool{}
	for _, m := range d.RemoteBots {
		key := strings.ToLower(strings.TrimSpace(m.Name))
		if key == "" {
			return "Pick bots from the list."
		}
		if seenNames[key] || seenRemote[key] {
			return "Group members need different names."
		}
		seenRemote[key] = true
		if m.EnvironmentID == "" || m.BotID == "" {
			return "Pick bots from the list."
		}
	}
	return ""
}

// GroupByID finds a loaded group.
func (s *State) GroupByID(id string) *BotGroup {
	for i := range s.Phase6().Groups {
		if s.Phase6().Groups[i].ID == id {
			return &s.Phase6().Groups[i]
		}
	}
	return nil
}

// SelectedGroup returns the currently open group, if any.
func (s *State) SelectedGroup() *BotGroup {
	p := s.Phase6()
	if p.GroupSelectedID != "" {
		if g := s.GroupByID(p.GroupSelectedID); g != nil {
			return g
		}
	}
	if len(p.Groups) > 0 {
		return &p.Groups[0]
	}
	return nil
}

// GroupMemberBots resolves a group's member bot ids to loaded bots (in member order).
func (s *State) GroupMemberBots(g BotGroup) []Bot {
	var out []Bot
	for _, mem := range g.Members {
		for i := range s.Bots {
			if s.Bots[i].ID == mem.BotID {
				out = append(out, s.Bots[i])
				break
			}
		}
	}
	return out
}

// GroupBotName is the display name for a member bot id (falling back to the id).
func (s *State) GroupBotName(botID string) string {
	for i := range s.Bots {
		if s.Bots[i].ID == botID {
			return s.Bots[i].Name
		}
	}
	return botID
}

// GroupReplyLabel is the reply picker's current label.
func (s *State) GroupReplyLabel(g BotGroup) string {
	switch g.ReplyMode.Kind {
	case "all":
		return "All bots"
	case "bot":
		if g.ReplyMode.BotID != "" {
			return s.GroupBotName(g.ReplyMode.BotID)
		}
		return "One bot"
	default:
		return "Only when mentioned"
	}
}

// GroupThreadRoom returns the members list of a thread (falls back to the group's members).
func (g BotGroup) GroupThreadMembers(threadID string) []BotGroupMember {
	if threadID == "" {
		return g.Members
	}
	for _, th := range g.Threads {
		if th.ID == threadID {
			return th.Members
		}
	}
	return g.Members
}

// GroupRoomLabel is the room's display name (group name or thread title).
func (g BotGroup) GroupRoomLabel(threadID string) string {
	if threadID == "" {
		return g.Name
	}
	for _, th := range g.Threads {
		if th.ID == threadID {
			if th.Title != "" {
				return th.Title
			}
			return "New thread"
		}
	}
	return g.Name
}

// GroupMentionNames lists the room's member names in mention order ("@Name").
func (s *State) GroupMentionNames(g BotGroup, threadID string) []string {
	var out []string
	seen := map[string]bool{}
	for _, mem := range g.GroupThreadMembers(threadID) {
		if name := s.GroupBotName(mem.BotID); name != "" && !seen[strings.ToLower(name)] {
			seen[strings.ToLower(name)] = true
			out = append(out, name)
		}
	}
	for _, m := range g.RemoteMembers {
		if name := strings.TrimSpace(m.Name); name != "" && !seen[strings.ToLower(name)] {
			seen[strings.ToLower(name)] = true
			out = append(out, name)
		}
	}
	return out
}

// GroupRoomLinks extracts http(s) links from a room's loaded messages for the room-links row.
func (s *State) GroupRoomLinks(groupID, threadID string) []string {
	r := s.Phase6().Room(groupID, threadID)
	if len(r.Messages) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range r.Messages {
		for _, field := range strings.Fields(m.Text) {
			f := strings.TrimRight(field, ").,;:\"'!?")
			if strings.HasPrefix(f, "http://") || strings.HasPrefix(f, "https://") {
				if !seen[f] {
					seen[f] = true
					out = append(out, f)
				}
			}
		}
	}
	return out
}

// ---------- Sidebar layout: bot order and folded rows ----------

// SidebarLayout is what the sidebar remembers between runs: the owner's bot order and which bots'
// chat trees are folded. The shell stores it in the profile's ui settings.
type SidebarLayout struct {
	Order     []string        `json:"order"`
	Collapsed map[string]bool `json:"collapsed"`
}

// ParseSidebarLayout reads the gorcaBotsSidebar ui setting; nil when none was saved.
func ParseSidebarLayout(v any) *SidebarLayout {
	var out SidebarLayout
	DecodeInto(v, &out)
	if len(out.Order) == 0 && len(out.Collapsed) == 0 {
		return nil
	}
	return &out
}

// LoadSidebarLayout adopts the saved layout once; later reloads never undo a change made here.
func (s *State) LoadSidebarLayout(l *SidebarLayout) {
	if s.sidebarLayoutLoaded || l == nil {
		return
	}
	s.sidebarLayoutLoaded = true
	s.BotOrder = append([]string(nil), l.Order...)
	p := s.Phase6()
	for id, on := range l.Collapsed {
		if on {
			p.CollapsedBots[id] = true
		}
	}
}

// CurrentSidebarLayout is the layout to save: the full order and the folded bots still present.
func (s *State) CurrentSidebarLayout() SidebarLayout {
	out := SidebarLayout{Collapsed: map[string]bool{}}
	for _, b := range s.OrderedBots() {
		out.Order = append(out.Order, b.ID)
		if s.Phase6().CollapsedBots[b.ID] {
			out.Collapsed[b.ID] = true
		}
	}
	return out
}

// OrderedBots lists the bots in the owner's order; bots the order does not name keep their list
// position after the named ones.
func (s *State) OrderedBots() []Bot {
	if len(s.BotOrder) == 0 {
		return s.Bots
	}
	rank := make(map[string]int, len(s.BotOrder))
	for i, id := range s.BotOrder {
		rank[id] = i
	}
	out := append([]Bot(nil), s.Bots...)
	sort.SliceStable(out, func(i, j int) bool {
		ri, iok := rank[out[i].ID]
		rj, jok := rank[out[j].ID]
		switch {
		case iok && jok:
			return ri < rj
		case iok != jok:
			return iok
		}
		return false
	})
	return out
}

// MoveBot puts dragID just before targetID (or at the end when targetID is ""). It reports
// whether the order changed.
func (s *State) MoveBot(dragID, targetID string) bool {
	if dragID == targetID {
		return false
	}
	var ids []string
	found := false
	for _, b := range s.OrderedBots() {
		if b.ID == dragID {
			found = true
			continue
		}
		ids = append(ids, b.ID)
	}
	if !found {
		return false
	}
	at := len(ids)
	for i, id := range ids {
		if id == targetID {
			at = i
			break
		}
	}
	ids = append(ids[:at], append([]string{dragID}, ids[at:]...)...)
	before := s.OrderedBots()
	s.BotOrder = ids
	for i, b := range s.OrderedBots() {
		if before[i].ID != b.ID {
			return true
		}
	}
	return false
}

// MoveBotBy shifts a bot one place up (-1) or down (+1) in the sidebar order.
func (s *State) MoveBotBy(id string, delta int) bool {
	list := s.OrderedBots()
	for i, b := range list {
		if b.ID != id {
			continue
		}
		j := i + delta
		if j < 0 || j >= len(list) {
			return false
		}
		if delta < 0 {
			return s.MoveBot(id, list[j].ID)
		}
		if j+1 < len(list) {
			return s.MoveBot(id, list[j+1].ID)
		}
		return s.MoveBot(id, "")
	}
	return false
}

// SetBotCollapsed folds or unfolds one bot's chat tree.
func (s *State) SetBotCollapsed(id string, collapsed bool) {
	p := s.Phase6()
	if p.CollapseAllBots {
		// A "collapse all" folds every bot; unfolding one means unfolding from that fold.
		for _, b := range s.Bots {
			p.CollapsedBots[b.ID] = true
		}
		p.CollapseAllBots = false
	}
	if collapsed {
		p.CollapsedBots[id] = true
	} else {
		delete(p.CollapsedBots, id)
	}
}
