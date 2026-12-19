// Package pirpc drives Pi's `--mode rpc` protocol: one JSON object per line,
// commands on stdin, responses and events on stdout. It also takes the
// Pi-family CLIs that speak the same protocol (omp), which settle a run with
// agent_end and session_settled where Pi sends agent_settled.
package pirpc

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

const (
	signInHint = "Pi has no signed-in model provider. Run `pi` in a terminal and use /login."

	// An idle check that fails is asked again this many times before the
	// turn is given up.
	idleRetries = 2
)

// Handshake phases. A turn is held while the phase is phaseStarting.
const (
	phaseStarting = ""
	phaseReady    = "ready"
	// phaseFailed means get_state was refused: prompts still go, option
	// requests do not, as the choices in force are unknown.
	phaseFailed = "failed"
)

// Stages of a turn, in order. The option requests go one at a time, each
// after the reply to the one before, because Pi does not serialize commands
// and a prompt written with them could start on the old model.
const (
	stageHeld = iota
	stageModel
	stageEffort
	stageRunning
)

// Kinds of request awaiting a response.
const (
	reqState    = "state"
	reqModels   = "models"
	reqSetModel = "set_model"
	reqSetLevel = "set_thinking_level"
	reqIdle     = "idle"
	reqAbort    = "abort"
)

// New returns a driver for one `pi --mode rpc` process.
func New() agentwire.Driver {
	return &driver{}
}

type driver struct {
	s state
}

// state is everything the driver knows; State and Restore carry it whole.
type state struct {
	Seq      int
	AddDirs  []string
	ResumeID string
	Phase    string
	Pending  map[string]request
	// Model and Effort are the choices in force, as Pi last reported them.
	Model       string
	Effort      string
	Models      []agentwire.Model
	ModelsKnown bool
	Turn        *turn
	Dialogs     []dialog
	// Withdrawn are the prompts Interrupt cancelled; Interrupt returns no
	// events, so their PromptClosed leave with the next Apply or Exited.
	Withdrawn []string
}

type request struct {
	Kind string
	// Arg is the model or level a set request asked for.
	Arg string
}

type turn struct {
	MessageID string
	Stage     int
	// Prompt is the prompt frame until it is written.
	Prompt       string
	WantModel    string
	WantEffort   string
	ModelChanged bool
	Acked        bool
	Interrupted  bool
	Failure      string
	Usage        *agentwire.Usage
	// Ordinal counts the assistant messages of the turn.
	Ordinal int
	Blocks  []block
	Tools   []agentwire.Item
	// IdleID is the idle check whose response may end the turn.
	IdleID      string
	IdleRetries int
	// Settling says Pi announced the end of the run since the last activity.
	Settling bool
	Notices  int
}

// block is one prose row of the assistant message being received.
type block struct {
	ID     string
	Text   []byte
	Closed bool
}

type dialog struct {
	RequestID string
	// ID is Pi's id as it came, string or number, to reply in kind.
	ID      json.RawMessage
	Method  string
	Options []string
}

type command struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	Provider string `json:"provider,omitempty"`
	ModelID  string `json:"modelId,omitempty"`
	Level    string `json:"level,omitempty"`
}

type promptCommand struct {
	Type              string        `json:"type"`
	Message           string        `json:"message"`
	Images            []promptImage `json:"images"`
	StreamingBehavior string        `json:"streamingBehavior"`
}

type promptImage struct {
	Type     string `json:"type"`
	Data     []byte `json:"data"`
	MimeType string `json:"mimeType"`
}

type dialogReply struct {
	Type      string          `json:"type"`
	ID        json.RawMessage `json:"id"`
	Confirmed *bool           `json:"confirmed,omitempty"`
	Value     *string         `json:"value,omitempty"`
	Cancelled bool            `json:"cancelled,omitempty"`
}

func (d *driver) Launch(o agentwire.Options) agentwire.Launch {
	d.s.AddDirs = slices.Clone(o.AddDirs)
	args := []string{"--mode", "rpc"}
	if o.ResumeID != "" {
		args = append(args, "--session", o.ResumeID)
	}
	return agentwire.Launch{Args: args, Env: map[string]string{"PI_NO_PTY": "1"}}
}

func (d *driver) Start(o agentwire.Options) []string {
	d.s.AddDirs = slices.Clone(o.AddDirs)
	d.s.ResumeID = o.ResumeID
	return []string{
		d.request(reqState, "", command{Type: "get_state"}),
		d.request(reqModels, "", command{Type: "get_available_models"}),
	}
}

func (d *driver) Turn(t agentwire.Turn, o agentwire.Options) []string {
	images := make([]promptImage, 0, len(t.Images))
	for _, img := range t.Images {
		if len(img.Data) > 0 {
			images = append(images, promptImage{Type: "image", Data: img.Data, MimeType: img.MimeType})
		}
	}
	d.s.Turn = &turn{
		MessageID: t.MessageID,
		Prompt: agentwire.Frame(promptCommand{
			Type: "prompt", Message: t.Text, Images: images, StreamingBehavior: "followUp",
		}),
		WantModel:  o.Model,
		WantEffort: o.Effort,
	}
	if d.s.Phase == phaseStarting {
		return nil
	}
	_, out := d.advance()
	return out
}

func (d *driver) Interrupt() []string {
	t := d.s.Turn
	if t == nil {
		return nil
	}
	t.Interrupted = true
	out := d.cancelDialogs(func(id string) { d.s.Withdrawn = append(d.s.Withdrawn, id) })
	// A prompt not yet written has nothing to abort: the turn ends as
	// cancelled at the stage it waits in.
	if t.Stage == stageRunning {
		out = append(out, d.request(reqAbort, "", command{Type: "abort"}))
	}
	return out
}

func (d *driver) Answer(a agentwire.Answer) []string {
	i := slices.IndexFunc(d.s.Dialogs, func(dl dialog) bool { return dl.RequestID == a.RequestID })
	if i < 0 {
		return nil
	}
	dl := d.s.Dialogs[i]
	d.s.Dialogs = slices.Delete(d.s.Dialogs, i, i+1)
	reply := dialogReply{Type: "extension_ui_response", ID: dl.ID}
	switch {
	case a.Cancelled:
		reply.Cancelled = true
	case dl.Method == "confirm":
		switch a.OptionID {
		case "yes", "no":
			confirmed := a.OptionID == "yes"
			reply.Confirmed = &confirmed
		default:
			reply.Cancelled = true
		}
	case dl.Method == "select":
		reply.Cancelled = true
		if len(a.Answers) > 0 && len(a.Answers[0].OptionIDs) > 0 {
			n, err := strconv.Atoi(strings.TrimPrefix(a.Answers[0].OptionIDs[0], "option-"))
			if err == nil && n >= 0 && n < len(dl.Options) {
				reply.Cancelled = false
				reply.Value = &dl.Options[n]
			}
		}
	default:
		// Pi takes an empty value as an answer.
		value := ""
		if len(a.Answers) > 0 {
			value = a.Answers[0].Text
		}
		reply.Value = &value
	}
	return []string{agentwire.Frame(reply)}
}

func (d *driver) Stale(o agentwire.Options) bool {
	return !slices.Equal(o.AddDirs, d.s.AddDirs)
}

func (d *driver) Exited(stderrTail string) []agentwire.Event {
	ev := d.flushWithdrawn()
	if d.s.Turn == nil {
		d.cancelDialogs(func(id string) {
			ev = append(ev, agentwire.Event{Kind: agentwire.PromptClosed, RequestID: id})
		})
		return ev
	}
	// A stop the user asked for stays a cancellation even when Pi dies of it.
	outcome, words := agentwire.Failed, "Pi exited before the turn finished."
	if d.s.Turn.Interrupted {
		outcome, words = agentwire.Cancelled, ""
	} else if tail := stderrSentence(stderrTail); tail != "" {
		words = "Pi exited: " + tail
	}
	ended, _ := d.endTurn(outcome, words)
	return append(ev, ended...)
}

func (d *driver) State() ([]byte, error) {
	return json.Marshal(&d.s)
}

func (d *driver) Restore(b []byte) error {
	var s state
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	d.s = s
	return nil
}

// request frames c under a fresh id and remembers what the response is for.
func (d *driver) request(kind, arg string, c command) string {
	d.s.Seq++
	c.ID = "gorca-" + strconv.Itoa(d.s.Seq)
	if d.s.Pending == nil {
		d.s.Pending = map[string]request{}
	}
	d.s.Pending[c.ID] = request{Kind: kind, Arg: arg}
	return agentwire.Frame(c)
}

// advance writes the next frame of a turn that waits on nothing: the option
// requests whose choice differs from the one in force, then the prompt.
func (d *driver) advance() ([]agentwire.Event, []string) {
	t := d.s.Turn
	if t.Interrupted {
		return d.endTurn(agentwire.Cancelled, "")
	}
	ready := d.s.Phase == phaseReady
	if t.Stage < stageModel {
		t.Stage = stageModel
		provider, id, ok := strings.Cut(t.WantModel, "/")
		if ready && ok && provider != "" && id != "" && t.WantModel != d.s.Model {
			return nil, []string{d.request(reqSetModel, t.WantModel, command{Type: "set_model", Provider: provider, ModelID: id})}
		}
	}
	if t.Stage < stageEffort {
		t.Stage = stageEffort
		// A model change may clamp the level, so the level is sent again.
		if ready && t.WantEffort != "" && (t.WantEffort != d.s.Effort || t.ModelChanged) {
			return nil, []string{d.request(reqSetLevel, t.WantEffort, command{Type: "set_thinking_level", Level: t.WantEffort})}
		}
	}
	t.Stage = stageRunning
	out := []string{t.Prompt}
	t.Prompt = ""
	return nil, out
}

// finish ends the turn the way it went.
func (d *driver) finish() ([]agentwire.Event, []string) {
	t := d.s.Turn
	switch {
	case t.Interrupted:
		return d.endTurn(agentwire.Cancelled, "")
	case t.Failure != "":
		return d.endTurn(agentwire.Failed, failureWords(t.Failure, ""))
	}
	return d.endTurn(agentwire.Completed, "")
}

// endTurn settles the turn: rows still open are closed, open dialogs are
// cancelled, then the one TurnEnded.
func (d *driver) endTurn(outcome agentwire.Outcome, words string) ([]agentwire.Event, []string) {
	t := d.s.Turn
	d.s.Turn = nil
	if t.IdleID != "" {
		delete(d.s.Pending, t.IdleID)
	}
	var ev []agentwire.Event
	for i := range t.Blocks {
		if b := &t.Blocks[i]; !b.Closed && len(b.Text) > 0 {
			ev = append(ev, proseRow(b.ID, string(b.Text)))
		}
	}
	// Pi closes its tools before a run ends; one left open lost its end.
	for i := range t.Tools {
		t.Tools[i].Tool.Status = agentwire.ToolFailed
		ev = append(ev, itemEvent(t.Tools[i]))
	}
	out := d.cancelDialogs(func(id string) {
		ev = append(ev, agentwire.Event{Kind: agentwire.PromptClosed, RequestID: id})
	})
	ev = append(ev, agentwire.Event{Kind: agentwire.TurnEnded, Outcome: outcome, Error: words, Usage: t.Usage})
	return ev, out
}

// cancelDialogs forgets every open dialog, reports each to closed and
// returns the cancellation replies Pi waits for.
func (d *driver) cancelDialogs(closed func(requestID string)) []string {
	var out []string
	for _, dl := range d.s.Dialogs {
		out = append(out, agentwire.Frame(dialogReply{Type: "extension_ui_response", ID: dl.ID, Cancelled: true}))
		closed(dl.RequestID)
	}
	d.s.Dialogs = nil
	return out
}

func (d *driver) flushWithdrawn() []agentwire.Event {
	var ev []agentwire.Event
	for _, id := range d.s.Withdrawn {
		ev = append(ev, agentwire.Event{Kind: agentwire.PromptClosed, RequestID: id})
	}
	d.s.Withdrawn = nil
	return ev
}

// idleCheck asks Pi whether it is at rest. Only the latest check counts.
func (d *driver) idleCheck() string {
	t := d.s.Turn
	if t.IdleID != "" {
		delete(d.s.Pending, t.IdleID)
	}
	frame := d.request(reqIdle, "", command{Type: "get_state"})
	t.IdleID = "gorca-" + strconv.Itoa(d.s.Seq)
	return frame
}

// touch records activity in the run, which voids an idle check in flight:
// its answer would describe a moment that has passed.
func (d *driver) touch() {
	t := d.s.Turn
	if t.IdleID != "" {
		delete(d.s.Pending, t.IdleID)
		t.IdleID = ""
	}
	t.Settling = false
	t.IdleRetries = 0
}

func (d *driver) notice(tone agentwire.Tone, words string) agentwire.Event {
	t := d.s.Turn
	t.Notices++
	return itemEvent(agentwire.Item{
		ID:   t.MessageID + ":n" + strconv.Itoa(t.Notices),
		Kind: agentwire.ItemNotice,
		Text: words,
		Tone: tone,
	})
}

func (d *driver) catalogEvent() agentwire.Event {
	return agentwire.Event{Kind: agentwire.CatalogChanged, Catalog: &agentwire.Catalog{
		Models: d.s.Models, Model: d.s.Model, Effort: d.s.Effort,
	}}
}

// itemEvent copies the row, so later updates of driver state leave the event
// as it was sent.
func itemEvent(it agentwire.Item) agentwire.Event {
	if it.Tool != nil {
		tool := *it.Tool
		it.Tool = &tool
	}
	return agentwire.Event{Kind: agentwire.ItemUpsert, Item: &it}
}

func proseRow(id, text string) agentwire.Event {
	kind := agentwire.ItemAssistant
	if strings.HasSuffix(id, ":"+string(agentwire.ChannelReasoning)) {
		kind = agentwire.ItemReasoning
	}
	return itemEvent(agentwire.Item{ID: id, Kind: kind, Text: text})
}

// failureWords is the sentence for a failure Pi described as text. prefix
// introduces a failure that is not about signing in.
func failureWords(text, prefix string) string {
	text = strings.TrimSpace(text)
	if signInError(text) {
		// Pi follows the cause with pointers into its docs; the first
		// paragraph is the cause.
		cause, _, _ := strings.Cut(text, "\n\n")
		return signInHint + " (" + strings.TrimSpace(cause) + ")"
	}
	return prefix + text
}

func signInError(text string) bool {
	return strings.HasPrefix(text, "No API key found for") ||
		strings.HasPrefix(text, "Authentication failed for ") && strings.Contains(text, "/login") ||
		strings.HasPrefix(text, "401 ") || strings.HasPrefix(text, "401:")
}

// stderrSentence is the last lines of a stderr tail on one line, short enough
// to show.
func stderrSentence(tail string) string {
	const maxLines, maxRunes = 3, 400
	var lines []string
	for line := range strings.SplitSeq(tail, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	r := []rune(strings.Join(lines, " "))
	if len(r) > maxRunes {
		return "…" + string(r[len(r)-maxRunes:])
	}
	return string(r)
}
