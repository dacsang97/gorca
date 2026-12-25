// Package acp drives agents that speak the Agent Client Protocol: JSON-RPC
// 2.0 over stdio, one message a line. OMP (`omp acp`) and Antigravity
// (`agy acp`) differ in their launch flags, in how a conversation is
// reopened and in the shapes of their tool calls and notices; a Dialect
// holds those differences.
package acp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

type dialectKind string

const (
	kindOMP         dialectKind = "omp"
	kindAntigravity dialectKind = "antigravity"
)

// Dialect is one agent's variant of ACP.
type Dialect struct {
	kind dialectKind
	// label names the agent in sentences for the user.
	label string
	// signIn tells the user how to sign in.
	signIn string
}

var (
	// OMP is `omp acp`.
	OMP = Dialect{
		kind:   kindOMP,
		label:  "OMP",
		signIn: "OMP isn't signed in. Run `omp` in a terminal and use /login.",
	}
	// Antigravity is `agy acp`.
	Antigravity = Dialect{
		kind:   kindAntigravity,
		label:  "Antigravity",
		signIn: "Antigravity isn't signed in. Run `agy login` in a terminal.",
	}
)

func (d Dialect) name() string {
	if d.label == "" {
		return "The agent"
	}
	return d.label
}

func (d Dialect) signInText() string {
	if d.signIn == "" {
		return d.name() + " isn't signed in."
	}
	return d.signIn
}

// phase is where the handshake stands.
type phase string

const (
	// phaseInit awaits the answer to initialize.
	phaseInit phase = "initialize"
	// phaseSession awaits the conversation: session/new, load, resume, or the
	// authenticate that precedes a second try.
	phaseSession phase = "session"
	// phaseConfig awaits a choice being written; the turn is held meanwhile.
	phaseConfig phase = "config"
	phaseReady  phase = "ready"
	// phaseFailed is a handshake that ended without a conversation. The next
	// turn tries it again, so that the agent's answer settles that turn.
	phaseFailed phase = "failed"
)

// Purposes of the requests the driver sends.
const (
	callInitialize   = "initialize"
	callNew          = "session/new"
	callLoad         = "session/load"
	callResume       = "session/resume"
	callFork         = "session/fork"
	callAuthenticate = "authenticate"
	callConfig       = "session/set_config_option"
	callSetModel     = "session/set_model"
	callPrompt       = "session/prompt"
)

// call is a request awaiting its response.
type call struct {
	Kind string
	// Step and Value are the choice a config call writes.
	Step  int
	Value string
}

// launch is what the process was started with.
type launch struct {
	BotMode  string
	BotModel string
	Cwd      string
	ResumeID string
	// Fork is the conversation a new one copies, while ResumeID is empty.
	Fork          *agentwire.Fork
	ClientVersion string
	FullAccess    bool
	AddDirs       []string
	McpServers    []any
	// ArgvModel is the model OMP took on its command line, until another one
	// is written: the session reports the model it resolved, which need not
	// spell the same.
	ArgvModel string
}

// choices are the options a turn can change on a live conversation.
type choices struct {
	Model      string
	Effort     string
	Permission agentwire.Permission
}

// attempt is the last value written for a choice and what the agent reported
// in force afterwards. A write the agent refused or clamped is not repeated
// while both still hold.
type attempt struct {
	Value  string
	Result string
}

// capabilities are the parts of the initialize result the driver acts on.
type capabilities struct {
	LoadSession bool
	Resume      bool
	// Fork says the agent copies a conversation (session/fork).
	Fork  bool
	Image bool
	// AuthMethod is the first method the agent offers.
	AuthMethod string
}

type state struct {
	Dialect dialectKind
	Phase   phase
	// NextID is the id of the last request sent.
	NextID  int64
	Pending map[int64]call
	Launch  launch
	Want    choices
	Caps    capabilities
	// Initialized says the agent answered initialize with a usable version.
	Initialized bool
	AuthTried   bool
	// Lost says the conversation of Launch.ResumeID could not be reopened.
	Lost bool
	// ForkFailed says Launch.Fork could not be copied, so a new one started.
	ForkFailed bool
	SessionID  string
	Title      string
	Options    []option
	Models     *modelList
	Tried      map[string]attempt
	// CfgStep is the choice being written, an index into choiceSteps.
	CfgStep int
	// CfgRestart says a turn changed the wanted choices under a pending write.
	CfgRestart bool
	Turn       *turn
	// Queued are events of Turn and Interrupt, which return frames only; the
	// next Apply or Exited delivers them.
	Queued []agentwire.Event
}

// turn is the open user turn: held until the handshake and its choices are
// done, then running under one session/prompt.
type turn struct {
	MessageID string
	// Text and Images are kept until the prompt is written.
	Text   string
	Images []agentwire.Image
	// ForkFallback opens Text if the conversation cannot be copied.
	ForkFallback string
	Sent         bool
	Interrupted  bool
	// Failure is an Antigravity failure notice no model output followed.
	Failure string
	// Segment numbers the prose rows; a tool call or plan starts the next.
	Segment int
	Rows    []*textRow
	// Tools are the running tool calls; Settled the ids of the ended ones.
	Tools   []*toolRow
	Settled map[string]bool
	Plan    bool
	Notices int
	// Asked counts the prompts opened, which numbers them.
	Asked   int
	Prompts []*prompt
}

type textRow struct {
	ID      string
	Channel agentwire.Channel
	Text    string
	// Shown says the row exists downstream: leading blank chunks are held
	// back so that no empty row is ever created.
	Shown bool
	// Closed says the full text went out since the last chunk.
	Closed bool
}

type toolRow struct {
	ID   string
	Tool agentwire.Tool
	// Named is the tool name the agent's updates gave the call, "?" once they differ; Tool.Name
	// may instead come from a kind or a title.
	Named string `json:",omitempty"`
}

type driver struct {
	dialect Dialect
	st      state
}

// New returns a driver for one process of the dialect's agent.
func New(d Dialect) agentwire.Driver {
	return &driver{dialect: d, st: newState(d)}
}

func newState(d Dialect) state {
	return state{Dialect: d.kind, Pending: map[int64]call{}, Tried: map[string]attempt{}}
}

// out collects what one call produces.
type out struct {
	events []agentwire.Event
	frames []string
}

func (o *out) event(e agentwire.Event) { o.events = append(o.events, e) }
func (o *out) frame(f string)          { o.frames = append(o.frames, f) }

func (d *driver) Launch(o agentwire.Options) agentwire.Launch {
	args := []string{"acp"}
	env := map[string]string{}
	switch d.dialect.kind {
	case kindOMP:
		if m := argvModel(o); m != "" {
			args = append(args, "--model", m)
		}
		// Answering forms marks the session as having a UI; without this OMP
		// would run bash in a terminal overlay ACP cannot draw.
		env["PI_NO_PTY"] = "1"
	case kindAntigravity:
		if o.Permission == agentwire.PermissionFullAccess {
			args = append(args, "--dangerously-skip-permissions")
		}
		for _, dir := range o.AddDirs {
			args = append(args, "--add-dir", dir)
		}
		env["AGY_CLI_DISABLE_AUTO_UPDATE"] = "true"
	}
	return agentwire.Launch{Args: args, Env: env}
}

// argvModel is the model OMP takes on its command line: only a new
// conversation does, a reopened one keeps its own until the session is told.
func argvModel(o agentwire.Options) string {
	if o.ResumeID != "" {
		return ""
	}
	return o.Model
}

func choicesOf(o agentwire.Options) choices {
	return choices{Model: o.Model, Effort: o.Effort, Permission: o.Permission}
}

func (d *driver) Start(o agentwire.Options) []string {
	st := &d.st
	st.Launch = launch{
		BotMode: o.BotMode, BotModel: o.Model,
		Cwd:           o.Cwd,
		ResumeID:      o.ResumeID,
		Fork:          o.Fork,
		ClientVersion: o.ClientVersion,
		FullAccess:    o.Permission == agentwire.PermissionFullAccess,
		AddDirs:       slices.Clone(o.AddDirs),
		McpServers:    slices.Clone(o.McpServers),
	}
	if d.dialect.kind == kindOMP {
		st.Launch.ArgvModel = argvModel(o)
	}
	if st.Turn == nil {
		st.Want = choicesOf(o)
	}
	return []string{d.initialize()}
}

// Turn takes one turn at a time: a turn submitted while another is open is
// dropped.
func (d *driver) Turn(t agentwire.Turn, o agentwire.Options) []string {
	st := &d.st
	if st.Turn != nil {
		return nil
	}
	st.Want = choicesOf(o)
	st.Turn = &turn{MessageID: t.MessageID, Text: t.Text, Images: t.Images, ForkFallback: t.ForkFallback}
	var res out
	switch st.Phase {
	case phaseReady:
		st.CfgStep = 0
		d.advance(&res)
	case phaseConfig:
		st.CfgRestart = true
	case phaseFailed:
		// A copy is asked for by the first turn only: this one carries the excerpt.
		st.ForkFailed = st.Launch.Fork != nil
		st.AuthTried = false
		if st.Initialized {
			d.openSession(&res)
		} else {
			res.frame(d.initialize())
		}
	}
	st.Queued = append(st.Queued, res.events...)
	return res.frames
}

func (d *driver) Apply(line []byte) ([]agentwire.Event, []string) {
	var res out
	res.events, d.st.Queued = d.st.Queued, nil
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return res.events, nil
	}
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		// A member of the wrong type still leaves the rest readable.
		var mistyped *json.UnmarshalTypeError
		if !errors.As(err, &mistyped) {
			return res.events, nil
		}
	}
	switch {
	case m.Method != "" && present(m.ID):
		d.request(&res, m)
	case m.Method != "":
		d.notification(&res, m)
	case present(m.ID):
		d.response(&res, m)
	}
	return res.events, res.frames
}

func (d *driver) Interrupt() []string {
	st := &d.st
	t := st.Turn
	if t == nil {
		return nil
	}
	t.Interrupted = true
	if !t.Sent {
		// The pending handshake or config call settles the turn when it returns.
		return nil
	}
	var res out
	d.closePrompts(&res, t)
	st.Queued = append(st.Queued, res.events...)
	return append(res.frames, agentwire.Frame(rpcNotification{
		JSONRPC: "2.0",
		Method:  "session/cancel",
		Params:  sessionRef{SessionID: st.SessionID},
	}))
}

func (d *driver) Answer(a agentwire.Answer) []string {
	t := d.st.Turn
	if t == nil {
		return nil
	}
	for i, p := range t.Prompts {
		if p.RequestID == a.RequestID {
			t.Prompts = slices.Delete(t.Prompts, i, i+1)
			return []string{p.reply(a)}
		}
	}
	return nil
}

func (d *driver) Stale(o agentwire.Options) bool {
	st := &d.st
	if d.dialect.kind == kindOMP && o.BotMode != "" {
		// Modes change the allowed tools. Apple on-device also needs a different system prompt.
		return st.Launch.BotMode != o.BotMode || (st.Launch.BotModel == "apple/on-device") != (o.Model == "apple/on-device") || !slices.Equal(st.Launch.AddDirs, o.AddDirs)
	}
	if d.dialect.kind != kindAntigravity || st.Phase == "" {
		return false
	}
	// Both are flags on agy's command line.
	return st.Launch.FullAccess != (o.Permission == agentwire.PermissionFullAccess) ||
		!slices.Equal(st.Launch.AddDirs, o.AddDirs)
}

// SwitchMode moves a bot's OMP process at once: it asks about every tool call
// whatever the mode, and the driver answers. Plan is the exception, being
// launched with fewer tools.
func (d *driver) SwitchMode(o agentwire.Options) []string {
	st := &d.st
	if d.dialect.kind == kindOMP && st.Launch.BotMode != "plan" && o.BotMode != "plan" {
		st.Launch.BotMode, st.Want.Permission = o.BotMode, o.Permission
	}
	return nil
}

func (d *driver) RunningMode() string { return d.st.Launch.BotMode }

func (d *driver) Covered() []agentwire.Answer {
	t := d.st.Turn
	if t == nil || t.Interrupted || d.st.Want.Permission != agentwire.PermissionFullAccess {
		return nil
	}
	var out []agentwire.Answer
	for _, p := range t.Prompts {
		if p.Allow != "" {
			out = append(out, agentwire.Answer{RequestID: p.RequestID, OptionID: p.Allow})
		}
	}
	return out
}

func (d *driver) Exited(stderrTail string) []agentwire.Event {
	st := &d.st
	var res out
	res.events, st.Queued = st.Queued, nil
	// No answer is coming for what was asked.
	st.Pending = map[int64]call{}
	if st.Turn == nil {
		return res.events
	}
	text := d.dialect.name() + " exited before the turn finished."
	if tail := lastLines(stderrTail, 400); tail != "" {
		text = d.dialect.name() + " exited: " + tail
	}
	d.endTurn(&res, agentwire.Failed, text, nil, agentwire.ToolFailed)
	return res.events
}

func (d *driver) State() ([]byte, error) {
	return json.Marshal(d.st)
}

func (d *driver) Restore(b []byte) error {
	var st state
	if err := json.Unmarshal(b, &st); err != nil {
		return fmt.Errorf("acp: restore state: %w", err)
	}
	if st.Dialect != d.dialect.kind {
		return fmt.Errorf("acp: state of dialect %q restored into %q", st.Dialect, d.dialect.kind)
	}
	if st.Pending == nil {
		st.Pending = map[int64]call{}
	}
	if st.Tried == nil {
		st.Tried = map[string]attempt{}
	}
	d.st = st
	return nil
}

// JSON-RPC envelopes.

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type sessionRef struct {
	SessionID string `json:"sessionId"`
}

// call writes a request and remembers what its response is for.
func (d *driver) call(c call, method string, params any) string {
	st := &d.st
	st.NextID++
	st.Pending[st.NextID] = c
	return agentwire.Frame(rpcRequest{JSONRPC: "2.0", ID: st.NextID, Method: method, Params: params})
}

func resultReply(id json.RawMessage, result any) string {
	return agentwire.Frame(rpcReply{JSONRPC: "2.0", ID: id, Result: result})
}

func errorReply(id json.RawMessage, code int, text string) string {
	return agentwire.Frame(rpcReply{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: text}})
}

func (d *driver) response(o *out, m message) {
	id, err := strconv.ParseInt(string(m.ID), 10, 64)
	if err != nil {
		return
	}
	c, ok := d.st.Pending[id]
	if !ok {
		return
	}
	delete(d.st.Pending, id)
	switch c.Kind {
	case callInitialize:
		d.initialized(o, m)
	case callNew, callLoad, callResume, callFork:
		d.sessionOpened(o, c.Kind, m)
	case callAuthenticate:
		d.authenticated(o, m)
	case callConfig, callSetModel:
		d.choiceWritten(o, c, m)
	case callPrompt:
		d.promptReturned(o, m)
	}
}

func (d *driver) notification(o *out, m message) {
	switch m.Method {
	case "session/update":
		d.sessionUpdate(o, m.Params)
	case "$/cancel_request":
		d.withdraw(o, m.Params)
	}
}

// present reports whether a JSON member was given a value.
func present(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// decode reads what it can of raw into v: a member of the wrong type keeps
// its zero value.
func decode(raw json.RawMessage, v any) {
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, v)
	}
}

// text is raw when it is a JSON string.
func text(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// errorText is the agent's own words for an error: data when it is text, its
// details, else the message.
func errorText(e *rpcError) string {
	if s, ok := text(e.Data); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	if s := strings.TrimSpace(dataText(e.Data, "details")); s != "" {
		return s
	}
	return strings.TrimSpace(e.Message)
}

// dataText is the text member key of an error's data object.
func dataText(data json.RawMessage, key string) string {
	var obj map[string]json.RawMessage
	decode(data, &obj)
	s, _ := text(obj[key])
	return s
}

// sentence ends s with a full stop when it has no closing punctuation.
func sentence(s string) string {
	if s == "" || strings.ContainsRune(".!?", rune(s[len(s)-1])) {
		return s
	}
	return s + "."
}

// lastLines is the last non-empty lines of s that fit in limit bytes.
func lastLines(s string, limit int) string {
	lines := strings.Split(s, "\n")
	var kept []string
	size := 0
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if len(kept) == 0 && len(line) > limit {
			// Cut on a rune boundary.
			line = strings.ToValidUTF8(line[len(line)-limit:], "")
		}
		if size+len(line) > limit {
			break
		}
		size += len(line) + 1
		kept = append(kept, line)
	}
	slices.Reverse(kept)
	return strings.Join(kept, "\n")
}
