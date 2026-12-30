// Package chatpane draws an agent chat: the timeline of its journal rows,
// the prompts the agent waits on, and the composer with its options.
package chatpane

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// PendingAttachment is a file waiting in the composer for the next send.
type PendingAttachment struct {
	Name     string
	MimeType string
	// Data is the file's content. A dropped file names its Path instead and
	// is read as it is sent.
	Data []byte
	Path string
	// Picked says the file was chosen in the file picker. Size and ModTime
	// are what it was then, when known: a send refuses a file replaced or
	// changed since, to be chosen again.
	Picked  bool
	Size    int64
	ModTime time.Time
	Info    os.FileInfo
	// State is shared by the chip's copies; attach sets it.
	State *AttachmentState
}

// linkState is where the pane stands with its chat's stream.
type linkState int

const (
	// linkOpening is before the first rows came.
	linkOpening linkState = iota
	linkLive
	// linkLost is after the stream broke: the rows shown may be behind the
	// host until it is read again.
	linkLost
)

// draft is a message taken from the composer.
type draft struct {
	reply *replyTarget
	// id is the id the host knows the message by, once it took it.
	id   string
	text string
	// picks are the bots picked in text, which the send writes as links.
	picks       []uikit.MentionPick
	attachments []PendingAttachment
	// unconfirmed says the send got no answer: the host may hold the message.
	unconfirmed bool
}

// unconfirmedDraft is a message put back in the composer without knowing
// whether the host took it, and what the composer held right after.
type unconfirmedDraft struct {
	reply *replyTarget
	id    string
	// full is the composer's text with the message put back; rest is what
	// it held besides the message.
	full, rest string
	restPicks  []uikit.MentionPick
	// files of the total attachments, at the front, are the message's.
	files, total int
}

// sendUnconfirmed is the notice over a message put back unconfirmed.
const sendUnconfirmed = "Couldn't confirm this message was sent. Check the chat before sending it again."

// rowWork is what is under way for one row: reading it whole, or answering
// the prompt it holds.
type rowWork struct {
	loading bool
	// loadedRev is the revision the whole row was last asked for at.
	loadedRev int
	loadErr   string
	// answering is the option on its way to the host: an approval option's
	// id, answerSubmit or answerDismiss.
	answering string
	answerErr string
}

const (
	answerSubmit  = "\x00submit"
	answerDismiss = "\x00dismiss"
)

// SessionState is one chat as its pane shows it. The UI thread draws it;
// the goroutines that talk to the host report through its methods, and
// have Rev touched on the UI thread for the pane to show it.
type SessionState struct {
	// Rev is touched after every change; the panes showing the chat follow it.
	Rev        rx.Rev
	SessionID  string
	WorktreeID string
	// AgentID is the agent the chat was opened with. Agent tells the one
	// it runs now.
	AgentID string
	// Fence is the host's token for writes to the chat. The stream keeps it
	// current; goroutines read it with CurrentFence.
	Fence int
	// mentions are the members a group's messages may name; linked keeps each reply with
	// those names made links.
	mentions []orcarpc.MentionName
	linked   map[string]string
	// room is the group the pane shows, when it shows one (RenderGroup).
	room GroupRoom
	// MDOpts shows the Markdown of replies.
	MDOpts markdown.Options
	// ItemLinks reports whether an agent's links to its items open from this chat: a bot's or a
	// group's. In any other, as without it, they are plain words.
	ItemLinks func() bool

	// Only the UI thread touches the fields down to mu.

	// shown counts the copies sync made into tl and f, which is what the
	// views read.
	shown rx.Rev
	// list is the timeline while a pane shows it, nil otherwise.
	list *ui.ListElement[string, string]
	// place is where the timeline of the last pane was scrolled, for the
	// next one. topRow was its first row in view, at topIndex.
	place    *ui.ScrollState
	atEnd    bool
	topRow   string
	topIndex int
	// reveal is the row to bring into view once it is there (RevealItem).
	reveal string

	outline  promptOutline
	reply    *replyTarget
	composer *ui.TextBuffer
	// picks are the bots picked in the composer's text; caret is its field's selection.
	picks       uikit.MentionPicks
	caret       func() (start, end int)
	attachments []PendingAttachment
	// picturesOnly is a group's: its posts carry images and no other files.
	picturesOnly bool
	pictures     pictureCache
	// expanded, drafts and derived keep what rows show by ItemID: the
	// journal replaces a row's object every time the row changes.
	expanded map[string]bool
	drafts   map[string]*questionDraft
	derived  map[string]*rowDerived
	picker   pickerState
	modeMenu *ui.Signal[bool]
	// caretToEnd asks the composer to put its caret after a message that
	// was put back.
	caretToEnd bool
	// primaryPresses is which press in a row the composer's round button
	// last took: 2 for the second of a double click.
	primaryPresses int
	// copied is the message, or the part of the composer's context line,
	// last copied, which says so until copiedUntil.
	copied      *ui.Signal[string]
	copiedUntil time.Time
	// promptFocus is the open approval that holds the keyboard focus. Once
	// it is answered, focusComposer hands the focus on to the composer
	// rather than leave it nowhere.
	promptFocus   string
	focusComposer bool
	// pending is the message waiting for the journal to say whether the
	// host took it.
	pending *unconfirmedDraft
	tl      timeline
	tlDirty bool
	botChat bool
	f       frame

	// orderMu guards the requests InOrder runs one after the other.
	orderMu  sync.Mutex
	ordered  []func()
	ordering bool

	mu      sync.Mutex
	journal orcarpc.ChatJournal
	// follower names the Follow call that owns the journal and the link;
	// a call started later takes them from it.
	follower uint64
	link     linkState
	// agents are the host's chat agents. The slice is replaced, never
	// changed, so a frame keeps reading the one it took.
	agents  []orcarpc.RegisteredAgent
	options *orcarpc.ChatSessionOptions
	// staged is the agent the chat switches to with its next message, as
	// the journal, the options or a pick last said.
	staged *orcarpc.ChatTarget
	// targetErr is why the host refused the last pick of another agent.
	targetErr    string
	sending      *draft
	restore      *draft
	notice       string
	loadingOlder bool
	// olderErr is why the last read of older rows failed; it holds further
	// reads until the user asks again.
	olderErr    string
	work        map[string]rowWork
	workVersion uint64
}

// frame is the shared state one build of the pane draws, copied out under
// the lock.
type frame struct {
	version uint64
	built   bool
	offline bool
	link    linkState
	working bool
	// turnMode is the bot mode the running turn started with; empty between turns.
	turnMode  string
	hasOlder  bool
	ended     bool
	endReason string
	queued    []orcarpc.ChatQueuedMessage
	agents    []orcarpc.RegisteredAgent
	// agentID is the agent the chat runs, and agent what the host says of
	// it. next is the agent the next message goes to: the staged one when
	// a switch is staged.
	agentID string
	agent   *orcarpc.RegisteredAgent
	next    *orcarpc.RegisteredAgent
	// options are nil until the host told them for the agent the chat runs.
	options      *orcarpc.ChatSessionOptions
	staged       *orcarpc.ChatTarget
	targetErr    string
	sending      *draft
	notice       string
	loadingOlder bool
	olderErr     string
	work         map[string]rowWork
	workVersion  uint64
	// reachable says the host can take a change to the chat now, and
	// canSend that it can take a message.
	reachable bool
	canSend   bool
	// takesFiles says files dropped on the pane ride the next message.
	takesFiles bool
	// contextUsage is the newest context reading of the chat's conversation.
	contextUsage *orcarpc.ChatContextUsage
	// providerSessionID is the provider's own conversation id, when reported.
	providerSessionID string
}

func NewSessionState(sessionID, worktreeID, agentID string) *SessionState {
	return &SessionState{
		SessionID:  sessionID,
		WorktreeID: worktreeID,
		AgentID:    agentID,
		place:      ui.NewScrollState(),
		atEnd:      true,
		outline:    newPromptOutline(),
		picker:     newPickerState(),
		modeMenu:   ui.NewSignal(false),
		MDOpts:     markdown.Options{Theme: theme.MarkdownTheme},
		copied:     ui.NewSignal(""),
		composer:   ui.NewTextBuffer(""),
		expanded:   make(map[string]bool),
		drafts:     make(map[string]*questionDraft),
		derived:    make(map[string]*rowDerived),
		work:       make(map[string]rowWork),
	}
}

// itemLinks is a reply's Markdown with its item links made words where none opens.
func (s *SessionState) itemLinks(text func() string) func() string {
	return func() string {
		md := text()
		plain := orcarpc.PlainItemLinks(md)
		if plain != md && s.ItemLinks != nil && s.ItemLinks() {
			return md
		}
		return plain
	}
}

// CurrentFence is the write token to send with the next mutation.
func (s *SessionState) CurrentFence() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Fence
}

// Stream is how Follow reaches the chat on its host.
type Stream struct {
	// Subscribe opens the chat's journal stream. The channel closes when
	// the stream ends, when the reader fell behind, and with ctx. stop
	// ends the host's side of that one stream; Follow calls it for every
	// stream it leaves, under a deadline of its own.
	Subscribe func(ctx context.Context) (frames <-chan json.RawMessage, stop func(ctx context.Context), err error)
	// Changed is called after every change there is to draw.
	Changed func()
	// Settled is called when the chat first shows and each time the agent
	// stops working: the choices the chat runs with may have changed.
	Settled func()

	// retry is the first wait before subscribing again; zero is retryFirst.
	retry time.Duration
}

const (
	retryFirst = 300 * time.Millisecond
	retryCap   = 5 * time.Second
	// stopTimeout is how long the host gets to hear that a stream was left.
	stopTimeout = 3 * time.Second
)

// Follow keeps the journal current until ctx ends, the host ends the chat,
// or a later Follow takes the chat over. A frame that does not fit, or a
// stream that closes early, makes it subscribe again for a new snapshot,
// waiting longer each time it fails.
func (s *SessionState) Follow(ctx context.Context, st Stream) {
	s.mu.Lock()
	s.follower++
	me := s.follower
	s.mu.Unlock()

	first := st.retry
	if first <= 0 {
		first = retryFirst
	}
	wait := first
	for ctx.Err() == nil {
		subCtx, cancel := context.WithCancel(ctx)
		frames, stop, err := st.Subscribe(subCtx)
		read := false
		if err == nil {
			read = s.read(me, frames, st)
		}
		cancel()
		if err == nil && stop != nil {
			// Off this goroutine and off ctx, which may be done: a slow
			// host holds up neither the next stream nor the caller.
			go func() {
				stopCtx, done := context.WithTimeout(context.Background(), stopTimeout)
				defer done()
				stop(stopCtx)
			}()
		}
		if !s.lose(me) || ctx.Err() != nil {
			return
		}
		st.Changed()
		if read {
			wait = first
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, retryCap)
	}
}

// lose marks the stream of follower me as broken: whoever follows the chat
// next starts from a new snapshot. It reports false when there is nothing
// to resume: the chat ended, or another follower has it.
func (s *SessionState) lose(me uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.follower != me || s.journal.Ended {
		return false
	}
	s.link = linkLost
	return true
}

// read applies the frames of one subscription and reports whether any fit.
func (s *SessionState) read(me uint64, frames <-chan json.RawMessage, st Stream) (read bool) {
	for raw := range frames {
		res := s.applyFrame(me, raw)
		if !res.fits {
			return read
		}
		read = true
		st.Changed()
		if res.settled && st.Settled != nil {
			st.Settled()
		}
		if res.ended {
			return read
		}
	}
	return read
}

type applied struct {
	fits    bool
	settled bool
	ended   bool
}

// applyFrame reads a frame for follower me. A follower another one took
// the chat from reads nothing more: its frames are behind the new stream.
func (s *SessionState) applyFrame(me uint64, raw json.RawMessage) applied {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.follower != me {
		return applied{}
	}
	j := &s.journal
	wasWorking, wasLive, version := j.Working, s.link == linkLive, j.Version
	wasAgent, wasStaged := j.Agent, j.StagedTarget
	if !j.Apply(raw) {
		return applied{}
	}
	if j.Fence > 0 {
		s.Fence = j.Fence
	}
	// Only a frame that told the staged switch replaces the one held: a
	// pick's own answer may be ahead of the stream.
	if j.Agent != "" && (j.Agent != wasAgent || j.StagedTarget != wasStaged) {
		s.staged = j.StagedTarget
	}
	if j.Version != version {
		s.link = linkLive
	}
	if !wasLive {
		s.olderErr = ""
	}
	live := s.link == linkLive
	// A chat that changed agents or had its options synced out-of-band reloads its choices.
	switched := wasAgent != "" && j.Agent != wasAgent
	return applied{
		fits:    true,
		settled: !j.Ended && ((live && !wasLive) || (wasWorking && !j.Working) || switched || j.OptionsChanged),
		ended:   j.Ended,
	}
}

// InOrder runs work off the caller's goroutine, after the work given
// before it has returned: the requests that change the chat reach the host
// in the order the user made them.
func (s *SessionState) InOrder(work func()) {
	s.orderMu.Lock()
	s.ordered = append(s.ordered, work)
	if s.ordering {
		s.orderMu.Unlock()
		return
	}
	s.ordering = true
	s.orderMu.Unlock()
	go func() {
		for {
			s.orderMu.Lock()
			if len(s.ordered) == 0 {
				s.ordering = false
				s.orderMu.Unlock()
				return
			}
			next := s.ordered[0]
			s.ordered = s.ordered[1:]
			s.orderMu.Unlock()
			next()
		}
	}()
}

// SetAgents takes the agents the host can run a chat with.
func (s *SessionState) SetAgents(agents []orcarpc.RegisteredAgent) {
	agents = slices.Clone(agents)
	s.mu.Lock()
	s.agents = agents
	s.mu.Unlock()
}

// ApplyAvailabilityEvent reads a frame of `agentSession.subscribeAvailability`.
// An entry that does not say whether its agent can run changes nothing: it
// would hide what `agentSession.agents` told of the agent.
func (s *SessionState) ApplyAvailabilityEvent(raw json.RawMessage) {
	var frame struct {
		Agents []orcarpc.RegisteredAgent `json:"agents"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var agents []orcarpc.RegisteredAgent
	for i := range frame.Agents {
		told := &frame.Agents[i]
		if told.Available == nil {
			continue
		}
		if agents == nil {
			agents = slices.Clone(s.agents)
		}
		at := slices.IndexFunc(agents, func(a orcarpc.RegisteredAgent) bool { return a.Key() == told.Key() })
		if at < 0 {
			agents = append(agents, *told)
		} else {
			agents[at] = *told
		}
	}
	if agents != nil {
		s.agents = agents
	}
}

// TurnPermissionMode is the bot mode the running turn runs in now, empty between turns. Views
// follow it; it reads the chat as last synced.
func (s *SessionState) TurnPermissionMode() string {
	s.shown.Track()
	return s.f.turnMode
}

// Agent is the agent the chat runs now: the one it was opened with, until
// the host tells of a switch.
func (s *SessionState) Agent() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agentInForce()
}

// agentInForce reads the running agent off the stream, which tells of a
// switch as it happens, before the options, which are read afterwards.
// The caller holds mu.
func (s *SessionState) agentInForce() string {
	switch {
	case s.journal.Agent != "":
		return s.journal.Agent
	case s.options != nil && s.options.Agent != "":
		return s.options.Agent
	}
	return s.AgentID
}

// SetOptions takes the models and picks the host reports for the chat.
func (s *SessionState) SetOptions(o *orcarpc.ChatSessionOptions) {
	if o == nil {
		return
	}
	s.mu.Lock()
	s.options = o
	// Options read before a switch the stream already told of are behind it.
	if j := s.journal.Agent; o.Agent == "" || j == "" || o.Agent == j {
		s.staged = o.Current.StagedTarget
	}
	s.mu.Unlock()
}

// TargetPicked ends a pick of the agent the chat switches to (OnPickTarget).
// staged is the pick as the host keeps it, nil once it holds none. reason
// says why the host refused, which leaves what was staged as it was.
func (s *SessionState) TargetPicked(staged *orcarpc.ChatTarget, reason string) {
	s.mu.Lock()
	s.targetErr = reason
	if reason == "" {
		s.staged = staged
	}
	s.mu.Unlock()
}

// Fail shows why the host refused a change, above the composer.
func (s *SessionState) Fail(reason string) {
	s.mu.Lock()
	s.notice = reason
	s.mu.Unlock()
}

// SendFailed says the message never reached the host: the next build puts
// it back in the composer under reason.
func (s *SessionState) SendFailed(reason string) {
	s.mu.Lock()
	s.restore, s.sending = s.sending, nil
	s.notice = reason
	s.mu.Unlock()
}

// SendReplied takes the outcome of the send request. The host's refusal
// puts the message back as not sent. Any other failure, as a reply that
// never came, puts it back unconfirmed: the journal tells whether the host
// took it.
func (s *SessionState) SendReplied(err error) {
	var refused *orcarpc.RPCError
	switch {
	case err == nil:
		s.mu.Lock()
		s.sending = nil
		s.mu.Unlock()
	case errors.As(err, &refused):
		reason := refused.Message
		if reason == "" {
			reason = "the host refused it"
		}
		s.SendFailed("Message not sent: " + reason)
	default:
		s.mu.Lock()
		if s.sending != nil {
			s.sending.unconfirmed = true
		}
		s.restore, s.sending = s.sending, nil
		s.notice = sendUnconfirmed
		s.mu.Unlock()
	}
}

// OldestCursor is where rows older than those held are read before; it
// reports false when there are none to read.
func (s *SessionState) OldestCursor() (orcarpc.ChatCursor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.journal.HasOlder {
		return orcarpc.ChatCursor{}, false
	}
	return s.journal.Oldest()
}

// OlderLoaded ends the read OnLoadOlder asked for; page is nil when there
// was nothing to read or the read failed with reason.
func (s *SessionState) OlderLoaded(page *orcarpc.ChatPage, reason string) {
	s.mu.Lock()
	s.loadingOlder, s.olderErr = false, reason
	if page != nil {
		s.journal.MergeOlder(page)
	}
	s.mu.Unlock()
}

// RowLoaded ends a read of a whole row; item is nil when it failed with reason.
func (s *SessionState) RowLoaded(itemID string, item *orcarpc.ChatItem, reason string) {
	s.mu.Lock()
	w := s.work[itemID]
	w.loading, w.loadErr = false, reason
	s.work[itemID] = w
	s.workVersion++
	if item != nil {
		s.journal.ReplaceRow(item)
	}
	s.mu.Unlock()
}

// PromptAnswered ends an answer to an approval or a question; reason says
// why the host refused it, empty when it took it.
func (s *SessionState) PromptAnswered(itemID, reason string) {
	s.mu.Lock()
	w := s.work[itemID]
	w.answering, w.answerErr = "", reason
	s.work[itemID] = w
	s.workVersion++
	s.mu.Unlock()
}

func (s *SessionState) setWork(itemID string, change func(w *rowWork)) {
	s.mu.Lock()
	w := s.work[itemID]
	change(&w)
	s.work[itemID] = w
	s.workVersion++
	s.mu.Unlock()
}

// sync copies what the frame draws out of the shared state, rebuilds the
// timeline when the journal changed, and puts back a message the host did
// not take.
func (s *SessionState) sync(offline bool) {
	s.mu.Lock()
	j := &s.journal
	f := &s.f
	rebuilt := !f.built || f.version != j.Version || s.tlDirty
	if rebuilt {
		s.tl = buildTimeline(j.Rows(), s.expanded, s.botChat)
		s.tlDirty = false
		f.version, f.built = j.Version, true
		s.forget()
	}
	restore := s.restore
	s.restore = nil
	// The journal answers what the send request did not: a row or a
	// waiting entry under the message's id means the host took it.
	took := func(id string) bool {
		return s.tl.byID[id] != nil || slices.ContainsFunc(j.Queued, func(q orcarpc.ChatQueuedMessage) bool { return q.MessageID == id })
	}
	landed := s.pending != nil && rebuilt && took(s.pending.id)
	if restore != nil && restore.unconfirmed && took(restore.id) {
		restore, landed = nil, true
	}
	if landed && s.notice == sendUnconfirmed {
		s.notice = ""
	}
	f.offline = offline
	f.link = s.link
	// A stream that broke may have missed the end of the turn.
	f.working = j.Working && s.link == linkLive && !offline
	f.turnMode = ""
	if f.working {
		f.turnMode = j.TurnPermissionMode
	}
	f.hasOlder = j.HasOlder
	f.ended = j.Ended
	f.endReason = j.EndReason
	f.queued = j.Queued
	f.contextUsage = j.ContextUsage
	f.providerSessionID = j.ProviderSessionID
	if s.link != linkLive {
		// Until the stream is back the reading may be stale; the snapshot brings the current one.
		f.contextUsage = nil
	}
	f.agents = s.agents
	f.agentID = s.agentInForce()
	f.options = s.options
	if o := f.options; o != nil && o.Agent != "" && o.Agent != f.agentID {
		// Read for the agent the chat ran before: the new one's are on their way.
		f.options = nil
	}
	f.staged = s.staged
	f.targetErr = s.targetErr
	f.sending = s.sending
	f.notice = s.notice
	f.loadingOlder = s.loadingOlder
	f.olderErr = s.olderErr
	if f.work == nil || f.workVersion != s.workVersion {
		f.work = make(map[string]rowWork, len(s.work))
		for id, w := range s.work {
			f.work[id] = w
		}
		f.workVersion = s.workVersion
	}
	s.mu.Unlock()

	f.agent = findAgent(f.agents, f.agentID)
	f.next = f.agent
	if f.staged != nil {
		f.next = findAgent(f.agents, f.staged.Agent)
	}
	if f.options == nil {
		// The choices went with the agent the chat left: so does the picker.
		s.picker.open.Set(false)
	}
	f.reachable = !offline && f.link == linkLive && !f.ended
	f.canSend = f.reachable && (f.next == nil || f.next.Runnable())
	f.takesFiles = f.canSend && f.next != nil && f.next.Capabilities.Attachments
	if id := s.promptFocus; id != "" && rebuilt {
		if it := s.tl.byID[id]; it == nil || promptState(&it.Body) != "pending" {
			s.promptFocus, s.focusComposer = "", true
		}
	}
	if p := s.pending; p != nil && landed {
		// Only the composer the message was put back into is taken back:
		// one edited since belongs to the user.
		if s.composer.String() == p.full && len(s.attachments) == p.total {
			if p.reply != nil && s.reply == p.reply {
				s.reply = nil
			}
			s.composer.Set(p.rest)
			s.picks.Set(p.rest, p.restPicks)
			s.caretToEnd = true
			s.attachments = s.attachments[p.files:]
		}
		s.pending = nil
	}
	if restore != nil {
		s.putBack(restore)
	}
}

// putBack returns a message the host did not take to the composer, ahead of what was typed
// since. s.mu is held.
func (s *SessionState) putBack(restore *draft) {
	text, rest := restore.text, ""
	picks := restore.picks
	var restPicks []uikit.MentionPick
	if restore.reply != nil {
		if s.reply == nil {
			s.reply = restore.reply
		} else {
			quoted := restore.reply.message(text)
			picks = uikit.ShiftMentions(picks, utf8.RuneCountInString(quoted)-utf8.RuneCountInString(text))
			text = quoted
		}
	}
	if typed := s.composer.String(); strings.TrimSpace(typed) != "" {
		s.syncPicks()
		restPicks = slices.Clone(s.picks.List())
		picks = append(slices.Clone(picks), uikit.ShiftMentions(restPicks, utf8.RuneCountInString(text)+1)...)
		text, rest = text+"\n"+typed, typed
	}
	s.composer.Set(text)
	s.picks.Set(text, picks)
	s.caretToEnd = true
	s.attachments = append(restore.attachments, s.attachments...)
	s.pending = nil
	if restore.unconfirmed {
		s.pending = &unconfirmedDraft{
			reply: restore.reply, id: restore.id, full: text, rest: rest, restPicks: restPicks,
			files: len(restore.attachments), total: len(s.attachments),
		}
	}
}

// forget drops what was kept for rows the journal no longer holds.
func (s *SessionState) forget() {
	for key := range s.expanded {
		if s.tl.byID[foldRow(key)] == nil {
			delete(s.expanded, key)
		}
	}
	for id := range s.drafts {
		if s.tl.byID[id] == nil {
			delete(s.drafts, id)
		}
	}
	for id := range s.derived {
		if s.tl.byID[id] == nil {
			delete(s.derived, id)
		}
	}
}

// open reports whether the fold of row id shows its content.
func (s *SessionState) open(id string, byDefault bool) bool {
	if v, ok := s.expanded[id]; ok {
		return v
	}
	return byDefault
}

// toggle flips a fold. The list keeps its place, so that the line clicked
// stays under the pointer in a chat that follows its end.
func (s *SessionState) toggle(id string, byDefault bool) {
	s.expanded[id] = !s.open(id, byDefault)
	if s.tl.foldable[id] {
		s.tlDirty = true
	}
	if s.list != nil {
		s.list.HoldPlace()
	}
	s.Rev.Touch()
}

// drafting reports whether the composer holds a message.
func (s *SessionState) drafting() bool {
	s.composer.Edits()
	return len(s.attachments) > 0 || strings.TrimSpace(s.composer.String()) != ""
}

// submit hands the composer's message to OnSend and reports whether it
// did; the caller then clears the composer.
func (s *SessionState) submit(text string, cb Callbacks) bool {
	typed := text
	text = strings.TrimSpace(text)
	if (text == "" && len(s.attachments) == 0) || !s.f.canSend || s.f.sending != nil || cb.OnSend == nil {
		return false
	}
	d := &draft{id: orcarpc.NewChatMessageID(), text: text, attachments: s.attachments}
	if !slashCommand.MatchString(text) || len(s.attachments) > 0 {
		d.reply, s.reply = s.reply, nil
	}
	s.syncPicks()
	if len(s.picks.List()) > 0 && !slashCommand.MatchString(text) {
		lead := utf8.RuneCountInString(typed) - utf8.RuneCountInString(strings.TrimLeftFunc(typed, unicode.IsSpace))
		for _, p := range uikit.ReadingMentions(typed, s.picks.List()) {
			d.picks = append(d.picks, p.MentionPick)
		}
		d.picks = uikit.ShiftMentions(d.picks, -lead)
	}
	s.picks.Reset()
	s.attachments, s.pending = nil, nil
	s.mu.Lock()
	s.sending, s.notice = d, ""
	s.mu.Unlock()
	s.f.sending, s.f.notice = d, ""
	cb.OnSend(s.SessionID, d.id, d.reply.message(uikit.LinkMentions(d.text, d.picks)), d.attachments)
	s.Rev.Touch()
	return true
}

// loadOlder asks for the rows before those held; OlderLoaded ends the read.
func (s *SessionState) loadOlder(cb Callbacks) {
	s.mu.Lock()
	s.loadingOlder, s.olderErr = true, ""
	s.mu.Unlock()
	s.f.loadingOlder, s.f.olderErr = true, ""
	cb.OnLoadOlder(s.SessionID)
	s.Rev.Touch()
}

func (s *SessionState) clearNotice() {
	s.mu.Lock()
	s.notice = ""
	s.mu.Unlock()
	s.f.notice = ""
	s.Rev.Touch()
}

func (s *SessionState) clearTargetErr() {
	s.mu.Lock()
	s.targetErr = ""
	s.mu.Unlock()
	s.f.targetErr = ""
	s.Rev.Touch()
}

// findAgent is what the host says of the agent id, nil when it does not
// list it.
func findAgent(agents []orcarpc.RegisteredAgent, id string) *orcarpc.RegisteredAgent {
	for i := range agents {
		if agents[i].Key() == id {
			return &agents[i]
		}
	}
	return nil
}

// agentLabel names the agent id for reading.
func (s *SessionState) agentLabel(id string) string {
	if a := findAgent(s.f.agents, id); a != nil {
		return a.Label()
	}
	if id == "" {
		return "the agent"
	}
	return strings.ToUpper(id[:1]) + id[1:]
}

// pickTarget asks the host to stage the agent the chat switches to with
// its next message, or with nil to drop the staged pick. The host's answer
// comes with TargetPicked.
func (s *SessionState) pickTarget(target *orcarpc.ChatTarget, cb Callbacks) {
	s.clearTargetErr()
	if cb.OnPickTarget != nil {
		cb.OnPickTarget(s.SessionID, target)
	}
	s.Rev.Touch()
}

// pick stores a choice of the options bar at once and sends it to the host,
// which answers with the choices in force.
func (s *SessionState) pick(key, value string, cb Callbacks) {
	s.mu.Lock()
	if s.options != nil {
		next := *s.options
		switch key {
		case "model":
			next.Current.Model = value
		case "effort":
			next.Current.Effort = value
		case "fastMode":
			next.Current.FastMode = value == "true"
		case "permissionMode":
			next.Current.PermissionMode = value
		}
		s.options = &next
		s.f.options = &next
	}
	s.notice = ""
	s.mu.Unlock()
	s.f.notice = ""
	if cb.OnSetOption != nil {
		cb.OnSetOption(s.SessionID, key, value)
	}
	s.Rev.Touch()
}

// OpenPrompts returns unresolved approval and question items from the live journal, reactive on Rev.
func (s *SessionState) OpenPrompts() []orcarpc.ChatItem {
	s.Rev.Track()
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := s.journal.Rows()
	var out []orcarpc.ChatItem
	for _, row := range rows {
		if row == nil {
			continue
		}
		if (row.Body.Kind == "approval" || row.Body.Kind == "question") && promptState(&row.Body) == "pending" {
			out = append(out, *row)
		}
	}
	return out
}

// SidebarActivity reads the latest user prompt and turn state from the live stream.
func (s *SessionState) SidebarActivity() (ask string, at int64, working, live bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.link != linkLive || s.journal.Ended {
		return "", 0, false, false
	}
	rows := s.journal.Rows()
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		at = max(at, row.ObservedAt)
		if row.Body.Role == "user" && row.ParentItemID == "" {
			if row.Body.Origin == "card-answer" {
				break
			}
			ask = messageLine(&row.Body)
			if botCreated(&row.Body) {
				ask = botCreatedNotice
			}
			break
		}
	}
	return ask, at, s.journal.Working, true
}
