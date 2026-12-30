package orcarpc

import (
	"encoding/json"
	"sort"
	"strings"
)

// ChatCursor is a position in a chat's journal.
type ChatCursor struct {
	Epoch    string `json:"epoch"`
	Sequence int    `json:"sequence"`
}

// ChatBlock is one part of a message row: text, or a picture named by path.
type ChatBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	Path string `json:"path,omitempty"`
	URL  string `json:"url,omitempty"`
}

// ChatBounded is text a row carries the head of; `agentSession.item` reads
// the rest when Truncated.
type ChatBounded struct {
	Head       string `json:"head"`
	ByteLength int    `json:"byteLength"`
	Truncated  bool   `json:"truncated"`
}

// ChatOption is one choice of an approval or a question.
type ChatOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	// Intent is what choosing an approval option does: allow_once,
	// allow_always, reject_once or reject_always.
	Intent string `json:"intent,omitempty"`
}

// ChatFreeTextInput describes the typed answer a question takes.
type ChatFreeTextInput struct {
	Multiline    bool   `json:"multiline,omitempty"`
	InitialValue string `json:"initialValue,omitempty"`
}

// ChatQuestion is one question of a question row.
type ChatQuestion struct {
	ID          string       `json:"id"`
	Question    string       `json:"question"`
	Header      string       `json:"header,omitempty"`
	MultiSelect bool         `json:"multiSelect"`
	Options     []ChatOption `json:"options"`
	// FreeTextQuestionID is set when the answer may be typed.
	FreeTextQuestionID string             `json:"freeTextQuestionId,omitempty"`
	FreeTextInput      *ChatFreeTextInput `json:"freeTextInput,omitempty"`
}

// ChatResolution is where an approval or a question stands.
type ChatResolution struct {
	// State is "pending", "resolved" or "cancelled".
	State            string           `json:"state"`
	SelectedOptionID string           `json:"selectedOptionId"`
	Answers          []QuestionAnswer `json:"answers,omitempty"`
}

// ChatBody is the content of a journal row. Kind says which fields are set:
//
//	message    Role (user|assistant|reasoning|system), Blocks, State, CompletedAt
//	tool-call  Name, Input, CallID, State (running|completed|failed), Output, ExitCode
//	diff       Path, Patch (a unified diff)
//	approval   Title, ToolName, Detail, Options, Resolution
//	question   Question, Questions, Resolution
//	status     Text, Tone (warning|error), Presentation ("plan-document" for a task list,
//	           "harness-switched" for the divider where the chat changed agents, with HarnessSwitch)
//	turn       TurnID, State (running|completed|interrupted), Outcome, StartedAt, CompletedAt, DurationMs
type ChatBody struct {
	Kind string `json:"kind"`

	Role   string      `json:"role,omitempty"`
	Blocks []ChatBlock `json:"blocks,omitempty"`
	// Origin names a user message the runtime sent itself: "bot-created" is its first turn to a
	// new bot, shown as a notice instead of the owner's words.
	Origin string `json:"origin,omitempty"`
	// From carries non-human sender provenance for incoming orchestration / bot mail turns.
	From *ChatMessageSource `json:"from,omitempty"`
	// BotReply marks words a bot posted with its reply tool, not its own turn's answer.
	BotReply    bool   `json:"botReply,omitempty"`
	State       string `json:"state,omitempty"`
	CompletedAt int64  `json:"completedAt,omitempty"`

	Name     string          `json:"name,omitempty"`
	Input    json.RawMessage `json:"input,omitempty"`
	CallID   string          `json:"callId,omitempty"`
	Output   *ChatBounded    `json:"output,omitempty"`
	ExitCode *int            `json:"exitCode,omitempty"`

	Path  string       `json:"path,omitempty"`
	Patch *ChatBounded `json:"patch,omitempty"`

	Title      string          `json:"title,omitempty"`
	ToolName   string          `json:"toolName,omitempty"`
	Detail     string          `json:"detail,omitempty"`
	Options    []ChatOption    `json:"options,omitempty"`
	Question   string          `json:"question,omitempty"`
	Questions  []ChatQuestion  `json:"questions,omitempty"`
	Resolution *ChatResolution `json:"resolution,omitempty"`

	Text                    string                `json:"text,omitempty"`
	Tone                    string                `json:"tone,omitempty"`
	Presentation            string                `json:"presentation,omitempty"`
	HarnessSwitch           *ChatHarnessSwitch    `json:"harnessSwitch,omitempty"`
	BotRequest              *ChatBotRequest       `json:"botRequest,omitempty"`
	BotReplyCard            *ChatBotReply         `json:"botReplyCard,omitempty"`
	BotCreateOffer          *ChatBotCreateOffer   `json:"botCreateOffer,omitempty"`
	BotCreateOfferWithAgent *ChatBotCreateOffer   `json:"botCreateOfferWithAgent,omitempty"`
	ProviderFrame           *BotOfferFrame        `json:"providerFrame,omitempty"`
	AutomationResult        *ChatAutomationResult `json:"automationResult,omitempty"`
	AutomationRun           *ChatAutomationRun    `json:"automationRun,omitempty"`
	*ChatRunNotStarted

	TurnID     string `json:"turnId,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
	StartedAt  int64  `json:"startedAt,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

// ChatAutomationResult is the structured payload of an "automation-result" status card in a bot's Home Chat.
type ChatAutomationResult struct {
	AutomationID   string `json:"automationId"`
	AutomationName string `json:"automationName"`
	BotName        string `json:"botName"`
	RunID          string `json:"runId"`
	SessionID      string `json:"sessionId,omitempty"`
	Trigger        string `json:"trigger"`
	Outcome        string `json:"outcome"`
	Result         string `json:"result"`
	At             int64  `json:"at"`
	ReadWith       string `json:"readWith,omitempty"`
}

// ChatHarnessSwitch is what a "harness-switched" divider says changed: the
// agents by id, their models by display label when the host knew them.
type ChatHarnessSwitch struct {
	FromAgent string `json:"fromAgent"`
	ToAgent   string `json:"toAgent"`
	FromModel string `json:"fromModel,omitempty"`
	ToModel   string `json:"toModel,omitempty"`
}

// MessageText is the prose of a message row.
func (b *ChatBody) MessageText() string {
	if len(b.Blocks) == 1 {
		return b.Blocks[0].Text
	}
	var out strings.Builder
	for _, block := range b.Blocks {
		if block.Type == "text" {
			out.WriteString(block.Text)
		}
	}
	return out.String()
}

// ChatTextAppend is the new text of a growing reply: Text goes at From,
// counted in UTF-16 units, which is the length the reader already holds.
type ChatTextAppend struct {
	From int    `json:"from"`
	Text string `json:"text"`
}

// ChatTurnScope names the turn row a row belongs to.
type ChatTurnScope struct {
	Kind       string `json:"kind"`
	TurnItemID string `json:"turnItemId,omitempty"`
}

// ChatItem is one row of a chat's journal.
type ChatItem struct {
	ItemID     string         `json:"itemId"`
	Revision   int            `json:"revision"`
	Sequence   int            `json:"sequence"`
	ObservedAt int64          `json:"observedAt"`
	Body       ChatBody       `json:"body"`
	TurnScope  *ChatTurnScope `json:"turnScope,omitempty"`
	// ParentItemID is the tool row this row came out of: a sub-agent's row,
	// or the diff of a file the tool changed.
	ParentItemID string `json:"parentItemId,omitempty"`
	// Shortened says the row's output or patch carries only its head.
	Shortened  bool            `json:"shortened,omitempty"`
	TextAppend *ChatTextAppend `json:"textAppend,omitempty"`
}

// TurnItemID is the turn row the row belongs to, if any.
func (it *ChatItem) TurnItemID() string {
	if it.TurnScope == nil {
		return ""
	}
	return it.TurnScope.TurnItemID
}

// ChatQueuedMessage is a message waiting for the running turn to end.
type ChatQueuedMessage struct {
	MessageID string   `json:"messageId"`
	Position  int      `json:"position"`
	Body      ChatBody `json:"body"`
}

// ChatContextUsage is how full a chat's context window is, as its provider last measured it:
// UsedTokens of WindowTokens, for the journal Epoch and Model it was read on. Sequence orders
// readings; a reader keeps only the newest.
type ChatContextUsage struct {
	UsedTokens   int64  `json:"usedTokens"`
	WindowTokens int64  `json:"windowTokens"`
	Epoch        string `json:"epoch"`
	Model        string `json:"model,omitempty"`
	Sequence     int64  `json:"sequence"`
}

// valid says the reading is one to show for a journal on epoch.
func (u *ChatContextUsage) valid(epoch string) bool {
	return u != nil && u.WindowTokens > 0 && u.UsedTokens >= 0 && (u.Epoch == "" || epoch == "" || u.Epoch == epoch)
}

// ChatPage is a window of a chat's journal.
type ChatPage struct {
	SessionID string `json:"sessionId"`
	Epoch     string `json:"epoch"`
	Fence     int    `json:"fence"`
	// Agent is the agent the chat runs, and StagedTarget the one it
	// switches to with its next message, when the host says.
	Agent             string              `json:"agent,omitempty"`
	ProviderSessionID string              `json:"providerSessionId,omitempty"`
	StagedTarget      *ChatTarget         `json:"stagedTarget,omitempty"`
	Items             []ChatItem          `json:"items"`
	HasOlder          bool                `json:"hasOlder"`
	Working           *bool               `json:"working"`
	QueuedMessages    []ChatQueuedMessage `json:"queuedMessages"`
	// TurnPermissionMode is the bot mode the running turn runs in now; absent between turns,
	// for other chats and from an older host.
	TurnPermissionMode string `json:"turnPermissionMode,omitempty"`
	// ContextUsage is absent from a host that does not measure it.
	ContextUsage *ChatContextUsage `json:"contextUsage,omitempty"`
}

// chatFrame is one frame of an `agentSession.subscribe` stream.
type chatFrame struct {
	Type  string    `json:"type"`
	Fence int       `json:"fence"`
	Page  *ChatPage `json:"page"`
	Batch *struct {
		Cursor         ChatCursor `json:"cursor"`
		Items          []ChatItem `json:"items"`
		RemovedItemIDs []string   `json:"removedItemIds"`
	} `json:"batch"`
	Working           *bool                `json:"working"`
	QueuedMessages    *[]ChatQueuedMessage `json:"queuedMessages"`
	Agent             string               `json:"agent"`
	ProviderSessionID string               `json:"providerSessionId"`
	StagedTarget      *ChatTarget          `json:"stagedTarget"`
	// TurnPermissionMode is as ChatPage's, in every batch of a running bot turn.
	TurnPermissionMode string `json:"turnPermissionMode"`
	// OptionsChanged signals that the session's model/effort/fast/permission options changed out-of-band.
	OptionsChanged bool `json:"optionsChanged,omitempty"`
	// ContextUsage is absent (an older host), null (no reading for now) or a reading.
	ContextUsage json.RawMessage `json:"contextUsage"`
	// Error is set on an `end` frame of a stream the host refused or failed.
	Error *RPCError `json:"error"`
}

// ChatJournal is a reader's copy of a chat: the rows its subscribe stream
// has carried, in journal order. It is not safe for concurrent use.
type ChatJournal struct {
	Epoch string
	Fence int
	// Working says the agent is busy with a turn.
	Working bool
	// TurnPermissionMode is the bot mode that turn runs in now, when the host says.
	TurnPermissionMode string
	// OptionsChanged is true when the latest applied batch reported an out-of-band options change.
	OptionsChanged bool
	// HasOlder says rows older than the ones held can be paged in.
	HasOlder bool
	Queued   []ChatQueuedMessage
	// Agent is the agent the chat runs; empty when the host does not say.
	Agent string
	// ProviderSessionID is the provider's own conversation id, when the host reports it.
	ProviderSessionID string
	// StagedTarget is the agent the chat switches to with its next message.
	StagedTarget *ChatTarget
	// ContextUsage is the newest context reading for the current epoch and
	// model; nil when the host has none or does not measure it.
	ContextUsage *ChatContextUsage
	// Ended says the host closed the stream for good: the chat is gone.
	// EndReason is the host's reason when it gave one, such as the chat
	// not existing any more.
	Ended     bool
	EndReason string
	// Version counts the frames applied, for views that cache what they drew.
	Version uint64

	rows    []*ChatItem
	appends TextAppendBases
}

// Rows are the rows held, oldest first. The slice and its rows belong to
// the journal; they change with the next Apply.
func (j *ChatJournal) Rows() []*ChatItem { return j.rows }

// Row finds a row by id.
func (j *ChatJournal) Row(itemID string) *ChatItem {
	for i := len(j.rows) - 1; i >= 0; i-- {
		if j.rows[i].ItemID == itemID {
			return j.rows[i]
		}
	}
	return nil
}

// Oldest is the cursor rows older than the ones held are read before.
func (j *ChatJournal) Oldest() (ChatCursor, bool) {
	if len(j.rows) == 0 {
		return ChatCursor{}, false
	}
	return ChatCursor{Epoch: j.Epoch, Sequence: j.rows[0].Sequence}, true
}

// Apply reads one frame of an `agentSession.subscribe` stream opened with
// text appends. It reports false when the frame does not fit what the
// reader holds; the reader must then subscribe again for a new snapshot.
func (j *ChatJournal) Apply(raw json.RawMessage) bool {
	var frame chatFrame
	if json.Unmarshal(raw, &frame) != nil {
		return true
	}
	if frame.Fence > 0 {
		j.Fence = frame.Fence
	}
	switch frame.Type {
	case "snapshot", "reset":
		page := frame.Page
		if page == nil {
			return true
		}
		j.rows = j.rows[:0]
		j.appends.Clear()
		j.Epoch = page.Epoch
		j.HasOlder = page.HasOlder
		j.Agent, j.StagedTarget = page.Agent, page.StagedTarget
		j.ProviderSessionID = page.ProviderSessionID
		j.TurnPermissionMode = page.TurnPermissionMode
		j.OptionsChanged = false
		j.Ended, j.EndReason = false, ""
		for i := range page.Items {
			j.put(&page.Items[i])
		}
		j.Queued = page.QueuedMessages
		if frame.QueuedMessages != nil {
			j.Queued = *frame.QueuedMessages
		}
		// A snapshot is the host's state now: its reading, or none.
		j.ContextUsage = nil
		if page.ContextUsage.valid(j.Epoch) {
			cp := *page.ContextUsage
			j.ContextUsage = &cp
		}
		switch {
		case frame.Working != nil:
			j.Working = *frame.Working
		case page.Working != nil:
			j.Working = *page.Working
		default:
			j.Working = j.turnRunning()
		}
	case "batch":
		batch := frame.Batch
		if batch == nil {
			return true
		}
		if batch.Cursor.Epoch != "" && j.Epoch != "" && batch.Cursor.Epoch != j.Epoch {
			return false
		}
		// A host that reports them does so in every batch.
		if frame.Agent != "" {
			j.Agent, j.StagedTarget = frame.Agent, frame.StagedTarget
		}
		if frame.ProviderSessionID != "" {
			j.ProviderSessionID = frame.ProviderSessionID
		}
		j.TurnPermissionMode = frame.TurnPermissionMode
		j.OptionsChanged = frame.OptionsChanged
		for _, id := range batch.RemovedItemIDs {
			j.remove(id)
			j.appends.Remove(id)
		}
		for i := range batch.Items {
			it := &batch.Items[i]
			if add := it.TextAppend; add != nil {
				base, held := j.appends.Base(it.ItemID)
				if !held || UTF16Len(base) != add.From {
					return false
				}
				it.Body.Blocks = []ChatBlock{{Type: "text", Text: base + add.Text}}
				it.TextAppend = nil
			}
			j.put(it)
		}
		if frame.QueuedMessages != nil {
			j.Queued = *frame.QueuedMessages
		}
		j.applyContextUsage(frame.ContextUsage)
		if frame.Working != nil {
			j.Working = *frame.Working
		} else {
			j.Working = j.turnRunning()
		}
	case "end":
		j.Ended = true
		j.Working = false
		if frame.Error != nil {
			j.EndReason = frame.Error.Message
		}
	default:
		return true
	}
	j.Version++
	return true
}

// applyContextUsage takes a batch's reading: null clears it (a reset, another model), a reading
// replaces it only when newer, and a frame without the field leaves it as it is.
func (j *ChatJournal) applyContextUsage(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var u *ChatContextUsage
	if json.Unmarshal(raw, &u) != nil {
		return
	}
	if u == nil || !u.valid(j.Epoch) {
		j.ContextUsage = nil
		return
	}
	if cur := j.ContextUsage; cur != nil && cur.Model == u.Model && u.Sequence <= cur.Sequence {
		return // a late frame: keep the newer reading held
	}
	j.ContextUsage = u
}

// MergeOlder adds the rows of an `agentSession.history` page read before Oldest.
func (j *ChatJournal) MergeOlder(page *ChatPage) {
	if page == nil || (page.Epoch != "" && page.Epoch != j.Epoch) {
		return
	}
	for i := range page.Items {
		it := &page.Items[i]
		if j.Row(it.ItemID) == nil {
			j.insert(it)
		}
	}
	j.HasOlder = page.HasOlder
	j.Version++
}

// ReplaceRow stores the whole form of a row read with `agentSession.item`,
// unless the stream has since carried a newer state of it.
func (j *ChatJournal) ReplaceRow(it *ChatItem) {
	if it == nil {
		return
	}
	for i, row := range j.rows {
		if row.ItemID == it.ItemID {
			if it.Revision >= row.Revision && it.ObservedAt >= row.ObservedAt {
				j.rows[i] = it
				j.Version++
			}
			return
		}
	}
}

// put stores a row a frame carried whole and notes it for later appends.
func (j *ChatJournal) put(it *ChatItem) {
	j.remove(it.ItemID)
	j.insert(it)
	body := &it.Body
	growing := body.Kind == "message" && (body.Role == "assistant" || body.Role == "reasoning") &&
		len(body.Blocks) == 1 && body.CompletedAt == 0
	text := ""
	if growing {
		text = body.Blocks[0].Text
	}
	j.appends.Note(it.ItemID, text, growing, it.TurnItemID())
}

func (j *ChatJournal) insert(it *ChatItem) {
	at := sort.Search(len(j.rows), func(i int) bool { return j.rows[i].Sequence > it.Sequence })
	j.rows = append(j.rows, nil)
	copy(j.rows[at+1:], j.rows[at:])
	j.rows[at] = it
}

func (j *ChatJournal) remove(itemID string) {
	for i := len(j.rows) - 1; i >= 0; i-- {
		if j.rows[i].ItemID == itemID {
			j.rows = append(j.rows[:i], j.rows[i+1:]...)
			return
		}
	}
}

// turnRunning reads the newest turn row, for hosts that do not say whether
// the agent works.
func (j *ChatJournal) turnRunning() bool {
	for i := len(j.rows) - 1; i >= 0; i-- {
		if body := &j.rows[i].Body; body.Kind == "turn" {
			return body.State == "running"
		}
	}
	return false
}
