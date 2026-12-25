// Package agentwire is the contract between the chat session manager and the
// stdio protocols of chat-capable agent CLIs: Claude stream-json, Codex
// app-server, Pi RPC and ACP.
//
// A Driver holds the protocol state of one provider process. It does no IO:
// the manager spawns the process, feeds its stdout to Apply one line at a
// time and writes back the frames a driver returns. Every method may be
// called from a different goroutine, never concurrently.
package agentwire

import (
	"bytes"
	"encoding/json"
)

// Permission is how much a chat may do without asking.
type Permission string

const (
	// PermissionOwn leaves the decision to the agent's own settings.
	PermissionOwn         Permission = ""
	PermissionAsk         Permission = "ask"
	PermissionAcceptEdits Permission = "accept-edits"
	PermissionAuto        Permission = "auto"
	PermissionFullAccess  Permission = "full-access"
)

// Options are the choices a chat runs with. An empty value keeps the agent's
// own default.
type Options struct {
	BotMode string
	// Cwd is the workspace folder, absolute.
	Cwd    string
	Model  string
	Effort string
	// Fast is the fast mode pick; nil when the user never chose.
	Fast       *bool
	Permission Permission
	AddDirs    []string
	// ResumeID is the provider conversation to continue (the ProviderSessionID
	// of an earlier SessionBound); empty starts a new conversation.
	ResumeID string
	// ClientVersion names this build in protocol handshakes.
	ClientVersion string
	// Fork, with no ResumeID, starts the conversation as the provider's own
	// copy of another one, through a point in it. A driver that cannot make
	// the copy starts a new conversation, reports ForkFailed, and opens its
	// held turn with Turn.ForkFallback instead.
	Fork *Fork
	// McpServers are the ACP session/new (and load/resume/fork) mcpServers
	// entries delivered over stdin for ACP agents (e.g. Antigravity bot tools).
	McpServers []any
}

// Fork names the provider conversation a new one copies, and how far.
type Fork struct {
	// SessionID is the provider conversation to copy; it is never resumed.
	SessionID string
	// ThroughTurnID is the provider's id of the last turn to copy (Codex).
	ThroughTurnID string
	// ThroughMessageID is the transcript entry the copy ends at (Claude).
	ThroughMessageID string
}

// Launch describes the provider process.
type Launch struct {
	// Args follow the program on its command line.
	Args []string
	// Env is added to the user's environment.
	Env map[string]string
}

// Turn is one user message.
type Turn struct {
	// MessageID is the client's id of the message, unique in the chat.
	MessageID string
	Text      string
	Images    []Image
	// ForkFallback opens Text when Options.Fork could not be copied: the
	// earlier conversation, told in words.
	ForkFallback string
}

// Image is a picture attached to a turn.
type Image struct {
	// Path is the file on the provider's host, absolute.
	Path     string
	MimeType string
	// Data is the file's content.
	Data []byte
}

// Driver speaks one provider protocol for the life of one process.
type Driver interface {
	// Launch describes the process to start for o.
	Launch(o Options) Launch
	// Start returns the frames to write once the process runs, before any turn.
	Start(o Options) []string
	// Turn submits a user turn under o. A driver still in its handshake keeps
	// the turn and writes it from Apply once the provider is ready; it applies
	// the choices of o that differ from those in force first.
	Turn(t Turn, o Options) []string
	// Apply reads one line of the provider's stdout. It returns what the line
	// means and the frames to answer it with.
	Apply(line []byte) (events []Event, out []string)
	// Interrupt asks the provider to stop the running turn. The turn ends with
	// a TurnEnded from Apply.
	Interrupt() []string
	// Answer replies to an open prompt. An answer to a prompt the driver no
	// longer holds returns nil.
	Answer(a Answer) []string
	// Stale reports whether the running process cannot take o, so a turn under
	// o needs a new process (which resumes the conversation).
	Stale(o Options) bool
	// Exited is told that the process ended, with the tail of its stderr. It
	// returns what that means for an unfinished turn; nothing when the turn
	// had already ended.
	Exited(stderrTail string) []Event
	// State and Restore carry the protocol state across a manager restart
	// while the process lives on.
	State() ([]byte, error)
	Restore(state []byte) error
}

// ModeSwitcher is a Driver whose running process can move a bot's chat to
// another permission mode, a turn in progress included. Codex has none: its
// app-server takes a new policy for later turns only (turn/start and
// thread/settings/update).
type ModeSwitcher interface {
	// SwitchMode returns the frames that move the process to the BotMode and
	// Permission of o; none when it is there or on its way, or cannot go there.
	// Requests the provider already made stay open; Covered answers them.
	SwitchMode(o Options) []string
	// Covered are the answers Full access gives to the approvals still open,
	// while the process runs in it. Questions and plans are never among them.
	Covered() []Answer
	// RunningMode is the BotMode the process runs in now, which follows
	// SwitchMode once the provider took the change.
	RunningMode() string
}

// EventKind names what an Event reports.
type EventKind string

const (
	ContextCompacted  EventKind = "context-compacted"
	BackgroundStarted EventKind = "background-started"
)

const (
	// SessionBound names the provider conversation in ProviderSessionID.
	SessionBound EventKind = "session-bound"
	// SessionLost says the conversation of Options.ResumeID cannot be
	// continued. The driver has started, or will start, a new one.
	SessionLost EventKind = "session-lost"
	// TextDelta appends Text to the row ItemID on Channel, which it creates
	// when the row is new.
	TextDelta EventKind = "text-delta"
	// ItemUpsert stores Item, in place of the row with the same ID if any.
	ItemUpsert EventKind = "item"
	// PromptOpened asks the user Prompt.
	PromptOpened EventKind = "prompt-opened"
	// PromptClosed withdraws the prompt RequestID unanswered.
	PromptClosed EventKind = "prompt-closed"
	// TurnEnded settles the running turn with Outcome, Error and Usage.
	TurnEnded EventKind = "turn-ended"
	// CatalogChanged carries, in Catalog, the models and the choices in force
	// that the live conversation reports.
	CatalogChanged EventKind = "catalog"
	// TitleChanged carries the provider's name for the conversation in Text.
	TitleChanged EventKind = "title"
	// ContextUsageChanged carries, in Context, how full the live
	// conversation's context window is now, as the provider measured it.
	ContextUsageChanged EventKind = "context-usage"
	// TurnBound names, in ProviderTurnID, the provider's id of the running
	// turn.
	TurnBound EventKind = "turn-bound"
	// ForkFailed says Options.Fork could not be copied; Text says why. The
	// conversation started new, and the held turn carries its ForkFallback.
	ForkFailed EventKind = "fork-failed"
)

// Outcome is how a turn ended.
type Outcome string

const (
	Completed Outcome = "completed"
	Failed    Outcome = "failed"
	Cancelled Outcome = "cancelled"
)

// Channel is the kind of prose a TextDelta streams.
type Channel string

const (
	ChannelAssistant Channel = "assistant"
	ChannelReasoning Channel = "reasoning"
)

// Event is one thing a provider line means. Kind says which fields are set.
type Event struct {
	Kind EventKind

	ProviderSessionID string
	ProviderTurnID    string

	ItemID  string
	Channel Channel
	Text    string

	Item *Item

	Prompt    *Prompt
	RequestID string

	Outcome Outcome
	// Error says why a turn failed, in words for the user.
	Error string
	Usage *Usage

	Catalog *Catalog

	Context *ContextUsage
}

// ContextUsage is how much of the model's context window the conversation
// fills: Used of Window tokens. A reading has Window > 0 and 0 <= Used.
type ContextUsage struct {
	Used   int64
	Window int64
}

// NewContextUsage is a reading, or nil when the numbers are no measurement.
func NewContextUsage(used, window int64) *ContextUsage {
	if window <= 0 || used < 0 {
		return nil
	}
	return &ContextUsage{Used: used, Window: window}
}

// ItemKind is the kind of a timeline row.
type ItemKind string

const (
	ItemAssistant ItemKind = "assistant"
	ItemReasoning ItemKind = "reasoning"
	ItemTool      ItemKind = "tool"
	// ItemPlan is the agent's task list; Plan holds its entries.
	ItemPlan ItemKind = "plan"
	// ItemNotice is a line from the agent or the driver about the turn; Tone
	// says how grave.
	ItemNotice ItemKind = "notice"
)

// Tone is the weight of a notice.
type Tone string

const (
	ToneInfo    Tone = "info"
	ToneWarning Tone = "warning"
	ToneError   Tone = "error"
)

// Item is one timeline row. Its ID is unique in the chat and stable across
// the updates of the row.
type Item struct {
	ID   string
	Kind ItemKind
	// ParentID is the tool row whose sub-agent produced this row.
	ParentID string
	// Text is the prose of an assistant or reasoning row, or a notice's words.
	Text string
	// Streaming says more text is to come.
	Streaming bool
	Tone      Tone
	Tool      *Tool
	Plan      []PlanEntry
}

// ToolStatus is where a tool call stands.
type ToolStatus string

const (
	ToolRunning   ToolStatus = "running"
	ToolCompleted ToolStatus = "completed"
	ToolFailed    ToolStatus = "failed"
)

// Tool is a tool call and, once it ended, its result.
type Tool struct {
	// Name is the provider's name of the tool ("Bash", "apply_patch",
	// "mcp__server__tool").
	Name string
	// Input is the call's arguments as the provider gave them, a JSON value.
	Input  json.RawMessage
	Status ToolStatus
	// Started is set once the provider reports the call under way (or ended), whatever its status
	// says: a call announced and waiting is not started.
	Started bool
	// Output is the result as text.
	Output   string
	ExitCode *int
	// Diffs are the file changes the call made, when the provider reports
	// them apart from Input.
	Diffs []Diff
}

// Diff is one file a tool changed: either a unified Patch, or the text
// before and after.
type Diff struct {
	Path  string
	Patch string
	Old   string
	New   string
}

// PlanStatus is where a plan entry stands.
type PlanStatus string

const (
	PlanPending    PlanStatus = "pending"
	PlanInProgress PlanStatus = "in_progress"
	PlanCompleted  PlanStatus = "completed"
)

// PlanEntry is one task of the agent's plan.
type PlanEntry struct {
	Text   string
	Status PlanStatus
}

// PromptKind is what a prompt wants from the user.
type PromptKind string

const (
	// PromptApproval offers Options to allow or refuse something.
	PromptApproval PromptKind = "approval"
	// PromptQuestion asks Questions.
	PromptQuestion PromptKind = "question"
)

// Prompt is a request the provider waits on. RequestID is unique in the chat.
type Prompt struct {
	Input json.RawMessage
	// ToolCallID names the tool call an approval is about, when the provider says.
	ToolCallID string
	RequestID  string
	Kind       PromptKind
	Title      string
	// Detail explains what is asked: the command, the path, the reason.
	Detail string
	// ToolName is the tool an approval is about.
	ToolName  string
	Options   []PromptOption
	Questions []Question
}

// Intent is what choosing an approval option does.
type Intent string

const (
	AllowOnce    Intent = "allow_once"
	AllowAlways  Intent = "allow_always"
	RejectOnce   Intent = "reject_once"
	RejectAlways Intent = "reject_always"
)

// PromptOption is one choice of an approval.
type PromptOption struct {
	ID     string
	Label  string
	Intent Intent
}

// Question is one question of a question prompt.
type Question struct {
	ID     string
	Header string
	Text   string
	// Options are the offered answers; none means the answer is typed.
	Options []QuestionOption
	// Multi lets the user pick several options.
	Multi bool
	// FreeText lets the user type an answer in place of an option.
	FreeText bool
	// Multiline asks for a typed answer of several lines, starting as Initial.
	Multiline bool
	Initial   string
}

// QuestionOption is one offered answer.
type QuestionOption struct {
	ID          string
	Label       string
	Description string
}

// Answer is the user's reply to a prompt.
type Answer struct {
	UpdatedInput json.RawMessage
	RequestID    string
	// OptionID is the chosen PromptOption of an approval.
	OptionID string
	// Answers reply to the Questions of a question prompt.
	Answers []QuestionAnswer
	// Cancelled dismisses the prompt without a choice.
	Cancelled bool
}

// QuestionAnswer answers one Question: the ids of the options picked, or
// the Text typed.
type QuestionAnswer struct {
	QuestionID string
	OptionIDs  []string
	Text       string
}

// Usage is what a turn consumed.
type Usage struct {
	InputTokens      *int64
	OutputTokens     *int64
	CacheReadTokens  *int64
	CacheWriteTokens *int64
	ReasoningTokens  *int64
	TotalTokens      *int64
	CostUSD          *float64
}

// Catalog is the models an agent offers and, when known, the choices in
// force.
type Catalog struct {
	Models []Model
	Model  string
	Effort string
}

// Model is one model of a Catalog.
type Model struct {
	ID          string
	Label       string
	Description string
	// Default marks the model the agent starts on when none is picked.
	Default bool
	// Efforts are the reasoning levels the model takes, weakest first.
	Efforts       []Choice
	DefaultEffort string
	// Fast says the model offers a fast mode.
	Fast bool
}

// Choice is one value of a pick list.
type Choice struct {
	ID    string
	Label string
}

// Probe is a one-shot run of an agent CLI that lists its models: the process
// gets Stdin, then end of input, and its stdout is parsed once it exits.
type Probe struct {
	Args  []string
	Env   map[string]string
	Stdin string
}

// Frame encodes v as one line of JSON for a provider's stdin.
func Frame(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return ""
	}
	return string(bytes.TrimRight(buf.Bytes(), "\n"))
}

// EffortLabel is the display name of a reasoning level id.
func EffortLabel(id string) string {
	switch id {
	case "none":
		return "None"
	case "off":
		return "Off"
	case "auto":
		return "Auto"
	case "minimal":
		return "Minimal"
	case "low":
		return "Low"
	case "medium":
		return "Medium"
	case "high":
		return "High"
	case "xhigh":
		return "Extra high"
	case "max":
		return "Max"
	case "ultra":
		return "Ultra"
	case "persistent":
		return "Persistent"
	}
	return id
}

// Efforts builds the choices of the level ids, in the order given.
func Efforts(ids ...string) []Choice {
	out := make([]Choice, len(ids))
	for i, id := range ids {
		out[i] = Choice{ID: id, Label: EffortLabel(id)}
	}
	return out
}
