// Package codex drives `codex app-server`: JSON-RPC-shaped NDJSON without a
// "jsonrpc" field, one thread per process, one turn at a time.
package codex

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// phase is where the handshake stands.
type phase string

const (
	// phaseInit waits for the initialize response. The zero phase is a
	// driver not started yet.
	phaseInit phase = "init"
	// phaseThread waits for thread/start, thread/resume or thread/unarchive.
	phaseThread phase = "thread"
	phaseReady  phase = "ready"
	// phaseFailed keeps the process without a thread; the next turn retries
	// the step that failed.
	phaseFailed phase = "failed"
)

// The requests we send, as recorded against their ids.
const (
	reqInitialize = "initialize"
	reqStart      = "thread/start"
	reqResume     = "thread/resume"
	reqFork       = "thread/fork"
	reqUnarchive  = "thread/unarchive"
	reqTurn       = "turn/start"
	reqInterrupt  = "turn/interrupt"
)

const signInHelp = "Codex isn't signed in. Run `codex login` in a terminal."

type state struct {
	Phase phase
	// Initialized says the initialize response arrived, so a retry opens the
	// thread without a second initialize.
	Initialized bool
	NextID      int64
	// Pending maps the ids of our unanswered requests to their method.
	Pending map[int64]string
	// Opts are the options of Start; they open the thread.
	Opts     agentwire.Options
	ThreadID string
	// Unarchived says thread/unarchive was already tried for this resume.
	Unarchived bool
	// ForkFailed says thread/fork of Opts.Fork was refused, so the thread
	// started new.
	ForkFailed bool
	Held       *heldTurn
	Turn       *turn
	Prompts    []*prompt
}

// heldTurn is a turn submitted before the thread was open.
type heldTurn struct {
	MessageID string
	Text      string
	Images    []string
	Opts      agentwire.Options
	// ForkFallback opens Text if the thread cannot be forked.
	ForkFallback string
	// Stop says the turn was interrupted before it was written.
	Stop bool
}

// turn is the running turn.
type turn struct {
	MessageID string
	// ProviderID is Codex's id of the turn, known from the turn/start
	// response on.
	ProviderID string
	// StopWanted is an interrupt waiting for ProviderID.
	StopWanted bool
	Usage      *agentwire.Usage
	// Streams and Tools hold the unfinished rows by Codex item id.
	Streams map[string]*stream
	Tools   map[string]*agentwire.Item
	// Notices counts the error notices of the turn, for their ids.
	Notices int
}

// stream is an assistant or reasoning row still receiving deltas.
type stream struct {
	Kind agentwire.ItemKind
	Text string
}

type driver struct{ s state }

// New returns a driver for one `codex app-server` process.
func New() agentwire.Driver {
	return &driver{s: state{Pending: map[int64]string{}}}
}

func (d *driver) Launch(agentwire.Options) agentwire.Launch {
	return agentwire.Launch{Args: []string{"app-server"}}
}

func (d *driver) Start(o agentwire.Options) []string {
	d.s.Opts = o
	d.s.Phase = phaseInit
	return []string{d.request(reqInitialize, initialize(o.ClientVersion)), initialized}
}

func (d *driver) Turn(t agentwire.Turn, o agentwire.Options) []string {
	h := &heldTurn{MessageID: t.MessageID, Text: t.Text, Opts: o, ForkFallback: t.ForkFallback}
	for _, img := range t.Images {
		if img.Path != "" {
			h.Images = append(h.Images, img.Path)
		}
	}
	if d.s.Phase == phaseReady {
		return []string{d.startTurn(h)}
	}
	d.s.Held = h
	if d.s.Phase != phaseFailed {
		return nil
	}
	// Turn cannot report a failure, so a turn after a failed handshake tries
	// the failed step again and fails from Apply if that fails too. A copy
	// is asked for by the first turn only: this one carries the excerpt.
	d.s.ForkFailed = d.s.Opts.Fork != nil
	if !d.s.Initialized {
		d.s.Phase = phaseInit
		return []string{d.request(reqInitialize, initialize(d.s.Opts.ClientVersion)), initialized}
	}
	return []string{d.openThread()}
}

func (d *driver) Interrupt() []string {
	if h := d.s.Held; h != nil {
		h.Stop = true
		return nil
	}
	t := d.s.Turn
	if t == nil {
		return nil
	}
	if t.ProviderID == "" {
		t.StopWanted = true
		return nil
	}
	return []string{d.interrupt(t)}
}

// Stale is true only for another bot mode: model, effort, tier and permission
// ride turn/start. Codex has no request that changes the policy of a turn
// already running, so the driver is no agentwire.ModeSwitcher.
func (d *driver) Stale(o agentwire.Options) bool { return d.s.Opts.BotMode != o.BotMode }

func (d *driver) Exited(stderrTail string) []agentwire.Event {
	d.s.Pending = map[int64]string{}
	if d.s.Turn == nil && d.s.Held == nil {
		return d.closePrompts(nil)
	}
	msg := "Codex exited before the turn finished."
	if tail := tailOf(stderrTail); tail != "" {
		msg = "codex app-server ended: " + tail
		if signInError(tail) {
			msg = signInHelp
		}
	}
	d.s.Held = nil
	return d.endTurn(agentwire.Failed, msg)
}

func (d *driver) State() ([]byte, error) { return json.Marshal(d.s) }

func (d *driver) Restore(b []byte) error {
	var s state
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if s.Pending == nil {
		s.Pending = map[int64]string{}
	}
	d.s = s
	return nil
}

func (d *driver) Apply(line []byte) ([]agentwire.Event, []string) {
	m := parse(line)
	if m == nil {
		return nil, nil
	}
	method, id := m.str("method"), m.raw("id")
	switch {
	case method != "" && id != nil:
		return d.serverRequest(method, id, m.obj("params"))
	case method != "":
		return d.notification(method, m.obj("params"))
	case id != nil:
		n, err := strconv.ParseInt(string(id), 10, 64)
		if err != nil {
			return nil, nil
		}
		purpose, ok := d.s.Pending[n]
		if !ok {
			return nil, nil
		}
		delete(d.s.Pending, n)
		return d.response(purpose, m.obj("result"), m.obj("error"))
	}
	return nil, nil
}

func (d *driver) request(method string, params any) string {
	d.s.NextID++
	d.s.Pending[d.s.NextID] = method
	return agentwire.Frame(request{Method: method, ID: d.s.NextID, Params: params})
}

// openThread writes thread/resume for a conversation to continue, thread/fork
// for one to copy, else thread/start. Resume leaves the model out so the
// thread keeps its own.
func (d *driver) openThread() string {
	o := d.s.Opts
	d.s.Phase = phaseThread
	p := threadParams{Cwd: o.Cwd}
	p.ApprovalPolicy, p.Sandbox, p.ApprovalsReviewer, _ = permission(o)
	if o.ResumeID != "" {
		p.ThreadID = o.ResumeID
		p.ExcludeTurns = true
		return d.request(reqResume, p)
	}
	if f := o.Fork; f != nil && f.SessionID != "" && f.ThroughTurnID != "" && !d.s.ForkFailed {
		// The copy ends with the chosen turn; the source thread is left as it is.
		p.ThreadID, p.LastTurnID = f.SessionID, f.ThroughTurnID
		p.ExcludeTurns = true
		p.ThreadSource = "user"
		p.Model = o.Model
		return d.request(reqFork, p)
	}
	p.ThreadSource = "user"
	p.Model = o.Model
	return d.request(reqStart, p)
}

func (d *driver) startTurn(h *heldTurn) string {
	d.s.Turn = &turn{
		MessageID: h.MessageID,
		Streams:   map[string]*stream{},
		Tools:     map[string]*agentwire.Item{},
	}
	o := h.Opts
	p := turnParams{
		ThreadID:            d.s.ThreadID,
		ClientUserMessageID: h.MessageID,
		Input:               make([]inputItem, 0, 1+len(h.Images)),
		Model:               o.Model,
		Effort:              o.Effort,
	}
	if h.Text != "" || len(h.Images) == 0 {
		p.Input = append(p.Input, inputItem{Type: "text", Text: h.Text})
	}
	for _, path := range h.Images {
		p.Input = append(p.Input, inputItem{Type: "localImage", Path: path})
	}
	p.ApprovalPolicy, _, p.ApprovalsReviewer, p.SandboxPolicy = permission(o)
	if o.Fast != nil {
		p.ServiceTier = "default"
		if *o.Fast {
			p.ServiceTier = "fast"
		}
	}
	return d.request(reqTurn, p)
}

func (d *driver) interrupt(t *turn) string {
	t.StopWanted = false
	return d.request(reqInterrupt, interruptParams{ThreadID: d.s.ThreadID, TurnID: t.ProviderID})
}

// bindTurn learns Codex's id of the running turn, reports it, and sends a
// stop that was waiting for it.
func (d *driver) bindTurn(id string) ([]agentwire.Event, []string) {
	t := d.s.Turn
	if t == nil || id == "" || t.ProviderID != "" {
		return nil, nil
	}
	t.ProviderID = id
	events := []agentwire.Event{{Kind: agentwire.TurnBound, ProviderTurnID: id}}
	if t.StopWanted {
		return events, []string{d.interrupt(t)}
	}
	return events, nil
}

// forkFailed starts a new thread in place of a copy Codex refused; the held
// turn then tells the earlier conversation in words.
func (d *driver) forkFailed(msg string) ([]agentwire.Event, []string) {
	d.s.ForkFailed = true
	why := "Codex could not copy the earlier conversation"
	if msg != "" {
		why += ": " + msg
	}
	if h := d.s.Held; h != nil && h.ForkFallback != "" {
		h.Text = strings.TrimSpace(h.ForkFallback + "\n\n" + h.Text)
	}
	return []agentwire.Event{
		{Kind: agentwire.ForkFailed, Text: why},
		{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
			ID:   d.s.Opts.Fork.SessionID + ":fork-failed",
			Kind: agentwire.ItemNotice,
			Tone: agentwire.ToneWarning,
			Text: why + ", so its messages were sent with yours instead.",
		}},
	}, []string{d.openThread()}
}

func (d *driver) response(purpose string, res, rpcErr obj) ([]agentwire.Event, []string) {
	failed := rpcErr != nil
	msg := rpcErr.str("message")
	switch purpose {
	case reqInitialize:
		if failed {
			return d.failHandshake(msg), nil
		}
		d.s.Initialized = true
		return nil, []string{d.openThread()}
	case reqStart:
		if failed {
			return d.failHandshake(msg), nil
		}
		return d.bound(res)
	case reqResume:
		if !failed {
			return d.bound(res)
		}
		code, _ := rpcErr.num("code")
		lower := strings.ToLower(msg)
		switch {
		case strings.Contains(lower, "no rollout found"), code == -32600 && strings.Contains(lower, "not found"):
			lost := d.s.Opts.ResumeID
			d.s.Opts.ResumeID = ""
			return []agentwire.Event{
				{Kind: agentwire.SessionLost},
				{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
					// One resume id is lost at most once in a chat.
					ID:   lost + ":lost",
					Kind: agentwire.ItemNotice,
					Tone: agentwire.ToneWarning,
					Text: "The previous Codex conversation could not be restored; started a new one.",
				}},
			}, []string{d.openThread()}
		case strings.Contains(lower, "is archived") && !d.s.Unarchived:
			d.s.Unarchived = true
			return nil, []string{d.request(reqUnarchive, struct {
				ThreadID string `json:"threadId"`
			}{d.s.Opts.ResumeID})}
		}
		return d.failHandshake(msg), nil
	case reqFork:
		if id := res.obj("thread").str("id"); !failed && id != "" && id != d.s.Opts.Fork.SessionID {
			return d.bound(res)
		}
		return d.forkFailed(msg)
	case reqUnarchive:
		if failed {
			return d.failHandshake(msg), nil
		}
		return nil, []string{d.openThread()}
	case reqTurn:
		if d.s.Turn == nil {
			return nil, nil
		}
		if failed {
			if msg == "" {
				msg = "Codex refused the message."
			}
			return d.endTurn(agentwire.Failed, failure(msg, rpcErr)), nil
		}
		id := res.obj("turn").str("id")
		if id == "" {
			id = res.str("turnId")
		}
		return d.bindTurn(id)
	}
	// turn/interrupt: -32600 only says the turn already ended.
	return nil, nil
}

// bound records the open thread and writes the held turn.
func (d *driver) bound(res obj) ([]agentwire.Event, []string) {
	id := res.obj("thread").str("id")
	if id == "" {
		id = res.str("threadId")
	}
	if id == "" {
		return d.failHandshake("the conversation has no id"), nil
	}
	d.s.ThreadID = id
	d.s.Phase = phaseReady
	events := []agentwire.Event{{Kind: agentwire.SessionBound, ProviderSessionID: id}}
	h := d.s.Held
	d.s.Held = nil
	switch {
	case h == nil:
		return events, nil
	case h.Stop:
		return append(events, agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Cancelled}), nil
	}
	return events, []string{d.startTurn(h)}
}

func (d *driver) failHandshake(msg string) []agentwire.Event {
	d.s.Phase = phaseFailed
	if d.s.Held == nil {
		return nil
	}
	d.s.Held = nil
	text := "Codex could not open the conversation."
	if msg != "" {
		text = failure("Codex could not open the conversation: "+msg, nil)
	}
	return d.endTurn(agentwire.Failed, text)
}

// endTurn settles the running (or held) turn: unfinished rows stop
// streaming, running tools end, open prompts close.
func (d *driver) endTurn(outcome agentwire.Outcome, msg string) []agentwire.Event {
	var events []agentwire.Event
	end := agentwire.Event{Kind: agentwire.TurnEnded, Outcome: outcome, Error: msg}
	if t := d.s.Turn; t != nil {
		for _, id := range slices.Sorted(maps.Keys(t.Streams)) {
			if s := t.Streams[id]; s.Text != "" {
				events = append(events, upsert(&agentwire.Item{ID: t.rowID(id), Kind: s.Kind, Text: s.Text}))
			}
		}
		status := agentwire.ToolFailed
		if outcome == agentwire.Completed {
			status = agentwire.ToolCompleted
		}
		for _, id := range slices.Sorted(maps.Keys(t.Tools)) {
			it := t.Tools[id]
			it.Tool.Status = status
			events = append(events, upsert(it))
		}
		end.Usage = t.Usage
		d.s.Turn = nil
	}
	events = d.closePrompts(events)
	return append(events, end)
}

func (t *turn) rowID(itemID string) string { return t.MessageID + ":" + itemID }

// upsert copies the row so later merges into driver state cannot reach an
// event already returned.
func upsert(it *agentwire.Item) agentwire.Event {
	c := *it
	if it.Tool != nil {
		tool := *it.Tool
		c.Tool = &tool
	}
	return agentwire.Event{Kind: agentwire.ItemUpsert, Item: &c}
}

// failure words a provider error for the user; a sign-out gets the way back
// in instead. info is the frame's error object, when it has one.
func failure(msg string, info obj) string {
	if signInError(msg) || unauthorized(info) {
		return signInHelp
	}
	return msg
}

func signInError(msg string) bool {
	m := strings.ToLower(msg)
	for _, s := range []string{"401", "unauthorized", "authenticat", "login", "log in", "logged in", "sign in", "signed in"} {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

// unauthorized reads codexErrorInfo: the string "unauthorized", or a
// single-key object carrying httpStatusCode 401.
func unauthorized(e obj) bool {
	if e.str("codexErrorInfo") == "unauthorized" {
		return true
	}
	for _, raw := range e.obj("codexErrorInfo") {
		if code, _ := parse(raw).num("httpStatusCode"); code == 401 {
			return true
		}
	}
	return false
}

// tailOf is the non-empty lines of stderr, cut to the last ~400 characters.
func tailOf(stderr string) string {
	var lines []string
	for line := range strings.SplitSeq(stderr, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	r := []rune(strings.Join(lines, "\n"))
	if len(r) > 400 {
		r = r[len(r)-400:]
	}
	return strings.TrimSpace(string(r))
}
