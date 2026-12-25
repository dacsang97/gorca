// Package claude drives Claude Code over its stream-json stdio protocol.
//
// The CLI needs no handshake: it takes user frames as soon as it runs and
// queues those that arrive while a turn is running. Tool approvals come as
// can_use_tool control requests (--permission-prompt-tool stdio) and are
// answered with control responses.
package claude

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

const agentName = "Claude"

// New returns a driver for one Claude Code process.
func New() agentwire.Driver {
	return &driver{s: newState()}
}

type driver struct {
	s state
}

// state is everything the driver knows, as State and Restore carry it.
type state struct {
	BotMode string
	Bot     bool
	// PickedMode is the last mode SwitchMode asked for, and ModeSwitches the
	// ones the CLI has yet to answer, by control request id.
	PickedMode   string                `json:"pickedMode,omitempty"`
	ModeSwitches map[string]modeSwitch `json:"modeSwitches,omitempty"`
	// FullAccess and AddDirs are fixed by the command line of the process,
	// but for a bot's FullAccess, which SwitchMode changes too.
	FullAccess bool     `json:"fullAccess,omitempty"`
	AddDirs    []string `json:"addDirs,omitempty"`

	// Model, Effort, Fast and Permission are the choices in force: the launch
	// values, then whatever later turns set.
	Model      string               `json:"model,omitempty"`
	Effort     string               `json:"effort,omitempty"`
	Fast       *bool                `json:"fast,omitempty"`
	Permission agentwire.Permission `json:"permission,omitempty"`
	// ReportedModel is the model id the CLI last named, which may be the
	// resolved form of the alias in Model.
	ReportedModel string `json:"reportedModel,omitempty"`

	SessionID string `json:"sessionId,omitempty"`

	// Turns are the user turns not yet settled, oldest first. The CLI runs
	// them in the order written, one result each.
	Turns []*turn `json:"turns,omitempty"`
	// Messages are the assistant messages of the running turn by message id,
	// kept so a final frame lands on the row its stream opened.
	Messages map[string]*message `json:"messages,omitempty"`
	// Streams name the message being streamed per scope: "" for the root
	// conversation, the parent tool id for a sub-agent.
	Streams map[string]string `json:"streams,omitempty"`
	// Tools are the tool rows still running, by tool use id.
	Tools   map[string]*agentwire.Item `json:"tools,omitempty"`
	Prompts []*prompt                  `json:"prompts,omitempty"`
	// Controls name the option each unanswered control request of ours sets.
	Controls map[string]string `json:"controls,omitempty"`
	// Seq numbers the rows that have no provider id.
	Seq int `json:"seq,omitempty"`
}

// modeSwitch is a permission mode a bot's running process was asked to take.
type modeSwitch struct {
	BotMode    string               `json:"botMode"`
	Permission agentwire.Permission `json:"permission"`
}

type turn struct {
	MessageID string `json:"messageId"`
	UUID      string `json:"uuid"`
	// Started says the CLI showed it took this turn up. An idle state may
	// only end a started turn: the idle frame of the turn before can arrive
	// after the next turn was written.
	Started     bool `json:"started,omitempty"`
	Interrupted bool `json:"interrupted,omitempty"`
	// SignedOut says the CLI reported an authentication failure in this turn.
	SignedOut bool `json:"signedOut,omitempty"`
}

type message struct {
	Blocks []*block `json:"blocks,omitempty"`
}

// block is one text or thinking block of an assistant message.
type block struct {
	Index   int               `json:"index"`
	Channel agentwire.Channel `json:"channel"`
	Parent  string            `json:"parent,omitempty"`
	// Text is what streamed so far; dropped once the block is complete.
	Text string `json:"text,omitempty"`
	// Shown says the row exists: visible text has streamed.
	Shown bool `json:"shown,omitempty"`
	// Closed says the stream of the block ended.
	Closed bool `json:"closed,omitempty"`
	// Done says the final assistant frame of the block was stored.
	Done bool `json:"done,omitempty"`
}

func newState() state {
	return state{
		Messages: map[string]*message{},
		Streams:  map[string]string{},
		Tools:    map[string]*agentwire.Item{},
		Controls: map[string]string{},
	}
}

// ForkArgs start a new conversation as Claude's copy of o.Fork through its
// entry: the saved conversation is read, never continued. None without a
// fork to make.
func ForkArgs(o agentwire.Options) []string {
	f := o.Fork
	if f == nil || o.ResumeID != "" || f.SessionID == "" || f.ThroughMessageID == "" {
		return nil
	}
	return []string{"--resume", f.SessionID, "--fork-session", "--resume-session-at", f.ThroughMessageID}
}

func (d *driver) Launch(o agentwire.Options) agentwire.Launch {
	d.launched(o)
	args := []string{"--output-format", "stream-json", "--verbose", "--input-format", "stream-json"}
	if o.Effort != "" {
		args = append(args, "--effort", o.Effort)
	}
	if o.Model != "" {
		args = append(args, "--model", o.Model)
	}
	args = append(args, "--permission-prompt-tool", "stdio")
	if o.ResumeID != "" {
		args = append(args, "--resume", o.ResumeID)
	}
	args = append(args, ForkArgs(o)...)
	args = append(args, "--setting-sources", "user,project,local")
	if mode := permissionMode(o.Permission); mode != "" {
		args = append(args, "--permission-mode", mode)
	}
	args = append(args, "--include-partial-messages")
	for _, dir := range o.AddDirs {
		args = append(args, "--add-dir", dir)
	}
	args = append(args, "--replay-user-messages")
	if o.Permission == agentwire.PermissionFullAccess {
		// Not --permission-mode bypassPermissions: older binaries reject it.
		args = append(args, "--dangerously-skip-permissions")
	}
	if o.Fast != nil {
		args = append(args, "--settings", agentwire.Frame(map[string]bool{"fastMode": *o.Fast}))
	}
	return agentwire.Launch{
		Args: args,
		Env: map[string]string{
			"CLAUDE_CODE_ENTRYPOINT": "gorca",
			// The idle state frame ends a turn the CLI closes without a result.
			"CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS": "1",
		},
	}
}

// Start writes nothing: the CLI accepts user frames without a handshake.
func (d *driver) Start(o agentwire.Options) []string {
	d.launched(o)
	return nil
}

// launched records the options the process runs with.
func (d *driver) launched(o agentwire.Options) {
	d.s.BotMode = o.BotMode
	d.s.PickedMode, d.s.ModeSwitches = "", nil
	d.s.Bot = o.BotMode != ""
	d.s.FullAccess = o.Permission == agentwire.PermissionFullAccess
	d.s.AddDirs = slices.Clone(o.AddDirs)
	d.s.Model = o.Model
	d.s.Effort = o.Effort
	d.s.Fast = cloneBool(o.Fast)
	d.s.Permission = o.Permission
}

func (d *driver) Turn(t agentwire.Turn, o agentwire.Options) []string {
	out := d.optionFrames(o)
	content := make([]any, 0, len(t.Images)+1)
	// Images first, one text block last: Claude reads only the last text
	// block, and a message ending in an image is not expanded as a slash
	// command.
	for _, img := range t.Images {
		mime := img.MimeType
		if mime == "" {
			mime = "image/png"
		}
		content = append(content, imageBlock{
			Type:   "image",
			Source: imageSource{Type: "base64", MediaType: mime, Data: base64.StdEncoding.EncodeToString(img.Data)},
		})
	}
	// The API refuses an empty text block.
	if t.Text != "" || len(t.Images) == 0 {
		content = append(content, textBlock{Type: "text", Text: t.Text})
	}
	tn := &turn{MessageID: t.MessageID, UUID: turnUUID(t.MessageID)}
	d.s.Turns = append(d.s.Turns, tn)
	return append(out, agentwire.Frame(userFrame{
		Type:      "user",
		UUID:      tn.UUID,
		Message:   userMessage{Role: "user", Content: content},
		SessionID: d.s.SessionID,
	}))
}

// optionFrames are the control requests that bring the choices in force to
// those of o: model, effort, fast mode, then permission mode.
func (d *driver) optionFrames(o agentwire.Options) []string {
	var out []string
	modelSet := false
	if o.Model != "" && o.Model != d.s.Model {
		// The CLI reports the resolved id of an alias; picking that id is
		// not a change.
		if o.Model != d.s.ReportedModel {
			out = append(out, d.control("model", controlBody{Subtype: "set_model", Model: o.Model}))
			d.s.ReportedModel = ""
			modelSet = true
		}
		d.s.Model = o.Model
	}
	// A model write resets the effort and fast mode the CLI applies.
	if o.Effort != "" && (modelSet || o.Effort != d.s.Effort) {
		out = append(out, d.control("effort", controlBody{
			Subtype:  "apply_flag_settings",
			Settings: &flagSettings{EffortLevel: o.Effort},
		}))
		d.s.Effort = o.Effort
	}
	if o.Fast != nil && (modelSet || d.s.Fast == nil || *d.s.Fast != *o.Fast) {
		out = append(out, d.control("fast mode", controlBody{
			Subtype:  "apply_flag_settings",
			Settings: &flagSettings{FastMode: cloneBool(o.Fast)},
		}))
		d.s.Fast = cloneBool(o.Fast)
	}
	// Full access is argv-only; Stale sends such a change to a new process.
	// Preserve "plan" mode on subsequent turns when launched as a plan bot.
	if mode := permissionMode(o.Permission); mode != "" && !d.s.FullAccess && o.Permission != d.s.Permission && !(o.BotMode == "plan" && string(d.s.Permission) == "plan") {
		out = append(out, d.control("permission mode", controlBody{Subtype: "set_permission_mode", Mode: mode}))
		d.s.Permission = o.Permission
	}
	return out
}

// control builds a control request and remembers what it sets, so a refusal
// can be reported.
func (d *driver) control(what string, body controlBody) string {
	id := requestID()
	if what != "" {
		d.s.Controls[id] = what
	}
	return agentwire.Frame(controlRequest{Type: "control_request", RequestID: id, Request: body})
}

// SwitchMode asks the CLI to change mode now. It takes bypassPermissions only
// when launched with a flag that allows it; after a refusal the chat changes
// mode with its next turn, in a new process.
func (d *driver) SwitchMode(o agentwire.Options) []string {
	wanted := d.s.BotMode
	if len(d.s.ModeSwitches) > 0 {
		wanted = d.s.PickedMode
	}
	if o.BotMode == wanted {
		return nil
	}
	mode := permissionMode(o.Permission)
	switch {
	case o.Permission == agentwire.PermissionFullAccess:
		mode = "bypassPermissions"
	case o.BotMode == "plan":
		mode = "plan"
	}
	if o.Permission != agentwire.PermissionFullAccess {
		d.s.FullAccess = false // nothing more is allowed unasked, before the CLI answers
	}
	id := requestID()
	d.s.PickedMode = o.BotMode
	if d.s.ModeSwitches == nil {
		d.s.ModeSwitches = map[string]modeSwitch{}
	}
	d.s.ModeSwitches[id] = modeSwitch{BotMode: o.BotMode, Permission: o.Permission}
	return []string{agentwire.Frame(controlRequest{
		Type: "control_request", RequestID: id, Request: controlBody{Subtype: "set_permission_mode", Mode: mode},
	})}
}

func (d *driver) RunningMode() string { return d.s.BotMode }

func (d *driver) Covered() []agentwire.Answer {
	if !d.s.FullAccess {
		return nil
	}
	var out []agentwire.Answer
	for _, p := range d.s.Prompts {
		if p.Covered {
			out = append(out, agentwire.Answer{RequestID: p.RequestID, OptionID: optionAllow})
		}
	}
	return out
}

// modeSwitched settles a SwitchMode the CLI answered. The CLI answers in the
// order asked, so a request after it was made in the mode it names.
func (d *driver) modeSwitched(sw modeSwitch, r controlResponse) []agentwire.Event {
	latest := d.s.PickedMode == sw.BotMode
	if r.Subtype != "error" {
		d.s.BotMode, d.s.Permission = sw.BotMode, sw.Permission
		// An answer a newer pick overtook never allows anything unasked.
		d.s.FullAccess = latest && sw.Permission == agentwire.PermissionFullAccess
		return nil
	}
	if !latest {
		return nil
	}
	text := agentName + " could not change its permission mode while running"
	if reason := strings.TrimSpace(rawString(r.Error)); reason != "" {
		text += ": " + reason
	}
	return []agentwire.Event{notice("notice:"+r.RequestID, "", agentwire.ToneWarning, text+". The new mode applies to your next message.")}
}

func (d *driver) Interrupt() []string {
	if len(d.s.Turns) == 0 {
		return nil
	}
	d.s.Turns[0].Interrupted = true
	return []string{d.control("", controlBody{Subtype: "interrupt"})}
}

func (d *driver) Stale(o agentwire.Options) bool {
	if d.s.BotMode != o.BotMode {
		return true
	}
	return (o.Permission == agentwire.PermissionFullAccess) != d.s.FullAccess ||
		!slices.Equal(o.AddDirs, d.s.AddDirs)
}

func (d *driver) Exited(stderrTail string) []agentwire.Event {
	var events []agentwire.Event
	lost := strings.Contains(stderrTail, "No conversation found with session ID")
	if lost {
		events = append(events, agentwire.Event{Kind: agentwire.SessionLost})
	}
	if len(d.s.Turns) == 0 {
		return events
	}
	var text string
	switch tail := stderrSummary(stderrTail); {
	case lost:
		text = agentName + " could not find the saved conversation, so it cannot be continued. Send the message again to start a new one."
	case strings.Contains(stderrTail, "--dangerously-skip-permissions cannot be used with root"):
		text = agentName + " refuses full access when run as root (--dangerously-skip-permissions cannot be used with root). Choose another permission mode."
	case signedOut(stderrTail):
		text = signInSentence(tail)
	case tail != "":
		text = agentName + " exited before the turn finished: " + tail
	default:
		text = agentName + " exited before the turn finished."
	}
	events = append(events, d.flushBlocks()...)
	events = append(events, d.failTools()...)
	for _, p := range d.s.Prompts {
		events = append(events, agentwire.Event{Kind: agentwire.PromptClosed, RequestID: p.RequestID})
	}
	d.s.Prompts = nil
	for range d.s.Turns {
		events = append(events, agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Failed, Error: text})
	}
	d.s.Turns = nil
	return events
}

func (d *driver) State() ([]byte, error) {
	return json.Marshal(d.s)
}

func (d *driver) Restore(b []byte) error {
	s := newState()
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	// A stored null replaces the maps newState made.
	if s.Messages == nil {
		s.Messages = map[string]*message{}
	}
	if s.Streams == nil {
		s.Streams = map[string]string{}
	}
	if s.Tools == nil {
		s.Tools = map[string]*agentwire.Item{}
	}
	if s.Controls == nil {
		s.Controls = map[string]string{}
	}
	s.Turns = slices.DeleteFunc(s.Turns, func(t *turn) bool { return t == nil })
	s.Prompts = slices.DeleteFunc(s.Prompts, func(p *prompt) bool { return p == nil })
	d.s = s
	return nil
}

// permissionMode is the CLI's name of p; empty when p has none that can be
// set by flag or control request.
func permissionMode(p agentwire.Permission) string {
	switch p {
	case agentwire.PermissionAsk:
		return "default"
	case agentwire.PermissionAcceptEdits:
		return "acceptEdits"
	case agentwire.PermissionAuto:
		return "auto"
	}
	return ""
}

// reportedPermission maps a permissionMode the CLI reports. A mode with no
// Permission (plan) is kept under its own name, so the next turn's choice
// differs from it and is written again.
func reportedPermission(mode string) agentwire.Permission {
	switch mode {
	case "default":
		return agentwire.PermissionAsk
	case "acceptEdits":
		return agentwire.PermissionAcceptEdits
	case "auto":
		return agentwire.PermissionAuto
	case "bypassPermissions":
		return agentwire.PermissionFullAccess
	}
	return agentwire.Permission(mode)
}

// turnUUID is the uuid of the user frame of a message. It is derived from the
// message id so the CLI's echo and lifecycle frames can be matched after a
// restore.
func turnUUID(messageID string) string {
	sum := sha256.Sum256([]byte("gorca-claude-turn:" + messageID))
	b := sum[:16]
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func requestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func cloneBool(b *bool) *bool {
	if b == nil {
		return nil
	}
	v := *b
	return &v
}

// stderrSummary is the end of a stderr tail: its last non-empty lines, as
// many as fit in about 400 characters.
func stderrSummary(tail string) string {
	const limit = 400
	lines := strings.Split(tail, "\n")
	var kept []string
	size := 0
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if len(kept) == 0 && len(line) > limit {
			r := []rune(line)
			if len(r) > limit {
				line = "…" + string(r[len(r)-limit:])
			}
			return line
		}
		if size+len(line) > limit {
			break
		}
		kept = append(kept, line)
		size += len(line) + 1
	}
	slices.Reverse(kept)
	return strings.Join(kept, "\n")
}

func signedOut(text string) bool {
	return strings.Contains(text, "Not logged in") ||
		strings.Contains(text, "/login") ||
		strings.Contains(text, "authentication_failed") ||
		strings.Contains(text, "Invalid API key")
}

func signInSentence(detail string) string {
	text := agentName + " is not signed in. Run `claude` in a terminal and sign in with /login."
	if detail != "" {
		text += " (" + detail + ")"
	}
	return text
}

type userFrame struct {
	Type    string      `json:"type"`
	UUID    string      `json:"uuid"`
	Message userMessage `json:"message"`
	// ParentToolUseID is always null: a user turn belongs to no sub-agent.
	ParentToolUseID *string `json:"parent_tool_use_id"`
	SessionID       string  `json:"session_id"`
}

type userMessage struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type imageBlock struct {
	Type   string      `json:"type"`
	Source imageSource `json:"source"`
}

type imageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type controlRequest struct {
	Type      string      `json:"type"`
	RequestID string      `json:"request_id"`
	Request   controlBody `json:"request"`
}

type controlBody struct {
	Subtype  string        `json:"subtype"`
	Model    string        `json:"model,omitempty"`
	Mode     string        `json:"mode,omitempty"`
	Settings *flagSettings `json:"settings,omitempty"`
}

type flagSettings struct {
	EffortLevel string `json:"effortLevel,omitempty"`
	FastMode    *bool  `json:"fastMode,omitempty"`
}
