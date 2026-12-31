package chatpane

import (
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Callbacks are what the pane asks of its host. Each one returns at once:
// the work runs elsewhere and reports through the SessionState. The pane is
// made once with them: which are nil is settled then, and the functions that
// return a value are followed as bindings are.
type Callbacks struct {
	// BotName is empty, or nil, in a chat that is not a bot's.
	BotName, BotPurpose func() string
	BotPicture          func() *ui.Bitmap
	Palette             theme.Palette
	// Offline says the desktop has no connection to the chat's host.
	Offline func() bool
	// LegacySidebar selects the shorter resting height of the classic chat dock.
	LegacySidebar func() bool
	// Context is what the line under the composer's options shows.
	Context func() Context

	// OnSend sends the message under messageID and ends with SendFailed,
	// when it never asked the host, or SendReplied.
	OnSend         func(sessionID, messageID, text string, attachments []PendingAttachment)
	OnStop         func(sessionID string)
	OnDeleteQueued func(sessionID, messageID string)
	OnSetOption    func(sessionID, key, value string)
	// Agents are the agents the chat's host knows how to run a chat with,
	// in the order the picker lists them. It is read while the picker shows.
	Agents func() []orcarpc.RegisteredAgent
	// AgentModels is what the host lists for an agent the chat does not
	// run. The picker first asks when it browses the agent. It runs in a
	// memo: it may start a read, but not write a signal.
	AgentModels func(agent string) AgentModels
	// OnPickTarget stages the agent the chat switches to with its next
	// message, with its picks, and ends with TargetPicked. A nil target
	// drops the staged pick.
	OnPickTarget func(sessionID string, target *orcarpc.ChatTarget)
	// OnLoadOlder reads the rows before OldestCursor and ends with OlderLoaded.
	OnLoadOlder func(sessionID string)
	// OnLoadRow reads a row whose output came shortened (RowLoaded).
	OnLoadRow func(sessionID, itemID string)
	// OnApprove, OnAnswer and OnDismissPrompt answer an open prompt (PromptAnswered).
	OnApprove       func(sessionID, itemID string, revision int, optionID string)
	OnAnswer        func(sessionID, itemID string, revision int, answers []orcarpc.QuestionAnswer)
	OnDismissPrompt func(sessionID, itemID string, revision int)
	// OnRetryKickoff sends a bot's kickoff again after its first turn ended without a word.
	OnRetryKickoff      func(sessionID string)
	OnOpenAutomationRun func(automationID, runID string)
	// OnSendRunAgain retries the host's saved run, never the composer's current text.
	OnSendRunAgain func(sessionID, runID string, done func(error))
	// OnPickFiles opens the system's file picker for the chat; what is chosen comes back
	// through AttachPicked. Nil hides the composer's Attach file.
	OnPickFiles func(sessionID string)
	// ReadPicture reads a picture a message carries from the chat's host, by its path there. It is
	// called off the UI thread. Nil shows pictures by name.
	ReadPicture func(path string) ([]byte, error)
	// RenderFork makes the Fork action under a bot's finished reply, when the host offers it.
	// it is followed: it returns the reply as the journal holds it now.
	RenderFork func(sessionID string, it func() *orcarpc.ChatItem, p theme.Palette)
	// RenderBarStart makes the host's own control after Attach, in place of the agent's modes:
	// a bot chat's permission, a group's reply mode.
	RenderBarStart func(p theme.Palette, enabled func() bool)
	// OnHandOff starts another agent chat seeded with this chat's context.
	// Nil hides Hand off to agent in the context menu.
	OnHandOff func(sessionID, context string)
	// OnContinueInTerminal opens a terminal tab resuming the provider conversation.
	// Nil hides Continue in terminal; it is also hidden until the host reports a provider session id.
	OnContinueInTerminal func(sessionID, agent, providerSessionID string)
	// OnSplitRight and OnSplitDown split the pane holding the chat.
	// Nil hides the corresponding context menu item.
	OnSplitRight func()
	OnSplitDown  func()
	// OnToast, when set, briefly confirms context menu actions such as copying IDs or context.
	OnToast func(text string)
	// Placeholder, when set, is what the empty composer says.
	Placeholder string
	// Mentions lists who "@" in the composer offers; nil, or a nil list, offers no one.
	Mentions func() []uikit.MentionCandidate
	// Member, when set, gives whose model the composer shows and changes in place of the
	// pane's own: a group's, for the one member that would answer, nil while none does.
	// It is followed with the draft. OnSetMemberOption changes that member's chat.
	Member            func() *SessionState
	OnSetMemberOption func(sessionID, key, value string)

	// ResolveSender resolves live display metadata & avatar rendering for an orchestration sender
	// or target bot ("orca_session_id:<sid>", "bot:<id|name>", "term_<handle>").
	ResolveSender func(address string) SenderInfo
	// OpenSender jumps to the chat or terminal tab of a clicked bot or worker sender.
	OpenSender func(address, botID, chatID string)
	// LoadBotRequestOutcome queries bots.request.outcome for an outgoing BotRequestCard.
	LoadBotRequestOutcome func(botID, messageID string, done func(orcarpc.BotRequestOutcomeResult, error))
	// OnAcceptBotOffer creates a proposed bot from a `bot-create-offer` status card.
	OnAcceptBotOffer func(offer orcarpc.ChatBotCreateOffer, done func())
	// OnStopBot stops one bot's running turn in a group room without stopping the whole room.
	OnStopBot func(botID string)

	// bareModel makes the picker for one agent: no agent mark and no rail of agents.
	bareModel bool
}

// view is one pane showing a chat: what its parts share. Its memos follow
// the copies SessionState.sync makes.
type view struct {
	s    *SessionState
	cb   Callbacks
	p    theme.Palette
	c    *ui.Context
	root ui.Element

	bot                                      *ui.Memo[string]
	working, canSend, takesFiles, compactBar *ui.Memo[bool]
	// ids are the rows of the timeline, and prompts those of the user's messages.
	ids, prompts *ui.Memo[[]string]
	// day changes at midnight, when the times of messages read otherwise.
	day *ui.Signal[int]

	// post, when set, makes a row in place of a journal's item: a group's post.
	post func(id string)
	// older, when set, makes the host's offer of earlier rows over the list.
	older func(list *ui.ListElement[string, string], atTop func() bool)
	// actionsShown keeps every reply's actions shown, rather than on hover.
	actionsShown bool

	viewer *pictureViewer
}

// follow copies the chat into what the views read, now and after every change of it.
func (v *view) follow() {
	s := v.s
	type cause struct {
		n       int
		offline bool
		bot     bool
	}
	n := 0
	ui.Watch(func() cause {
		s.Rev.Track()
		n++
		return cause{n, rx.On(v.cb.Offline), textOf(v.cb.BotName) != ""}
	}, func(now, _ cause) {
		if s.botChat != now.bot {
			s.botChat, s.tlDirty = now.bot, true
		}
		s.sync(now.offline)
		s.shown.Touch()
	})
}

// follow is a memo of what fn reads from the chat as last synced.
func follow[T comparable](s *SessionState, fn func() T) *ui.Memo[T] {
	return rx.Derive(fn, &s.shown)
}

// afterSync runs fn now and after every sync.
func (v *view) afterSync(fn func()) {
	n := 0
	ui.Watch(func() int {
		v.s.shown.Track()
		n++
		return n
	}, func(_, _ int) { fn() })
}

// now is the time for a text that tells the day; it follows midnight.
func (v *view) now() time.Time {
	v.day.Get()
	return v.c.Now()
}

// localTime is a host's time in milliseconds, where the window is.
func (v *view) localTime(ms int64) time.Time { return time.UnixMilli(ms).In(v.c.Now().Location()) }

// tickAtMidnight moves day on as long as the pane shows.
func (v *view) tickAtMidnight() {
	var cancel func()
	var wait func()
	wait = func() {
		now := v.c.Now()
		y, m, d := now.Date()
		cancel = v.c.After(time.Date(y, m, d+1, 0, 0, 0, 0, now.Location()).Sub(now), func() {
			v.day.Set(v.day.Peek() + 1)
			wait()
		})
	}
	wait()
	ui.OnCleanup(func() { cancel() })
}

// textOf calls an optional text: nil is empty.
func textOf(fn func() string) string {
	if fn == nil {
		return ""
	}
	return fn()
}

// Keep transcript wrapping independent of the composer's comfortable width.
const contentWidth = 820

// Render makes the chat pane of s: the timeline over the composer. It runs
// once for as long as the pane shows s.
func Render(s *SessionState, cb Callbacks) {
	p := cb.Palette
	fill := style.Of(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.ChatCanvas))
	if s == nil {
		ui.Column().Style(fill).Children(func() {
			uikit.EmptyState(icons.MessageSquare, "No chat open", "Start a chat from the New Tab menu.", "", p, nil)
		})
		return
	}
	v := &view{s: s, cb: cb, p: p, c: ui.Current(), day: ui.NewSignal(0), viewer: &pictureViewer{}}
	// Everything below reads the copies made here, so this comes first.
	v.follow()
	v.tickAtMidnight()
	v.expireCopied()

	v.memos()

	v.root = ui.Column().Style(fill)
	v.root.OnKey(v.paneKey)
	dropTarget := v.takeFileDrops()
	v.root.Children(func() {
		v.renderTimeline()
		v.renderComposer()
		dropTarget()
		v.renderPictureViewer()
		v.attachContextMenu()
	})
}

// takeFileDrops attaches files dropped on the pane; target makes the cover that says so while
// they are over it.
func (v *view) takeFileDrops() (target func()) {
	dropping := ui.NewSignal(false)
	v.root.OnFileDragOver(dropping.Set)
	// Without a drop handler the pane does not offer to take files.
	ui.Watch(v.takesFiles.Get, func(takes, _ bool) {
		if takes {
			v.root.OnFileDrop(v.s.attachPaths)
		} else {
			v.root.OnFileDrop(nil)
		}
	})
	return func() {
		ui.Show(func() bool { return dropping.Get() && v.takesFiles.Get() }, func() { renderDropTarget(v.p) })
	}
}

// memos makes what the parts of the pane share.
func (v *view) memos() {
	s := v.s
	v.bot = ui.NewMemo(func() string { return textOf(v.cb.BotName) })
	v.working = follow(s, func() bool { return s.f.working })
	v.canSend = follow(s, func() bool { return s.f.canSend })
	v.takesFiles = follow(s, func() bool { return s.f.takesFiles })
	v.ids = v.rowIDs(func() []string { return s.tl.ids })
	v.prompts = v.rowIDs(func() []string { return s.tl.prompts })
}

// rowIDs is a memo of ids that the timeline replaces whole.
func (v *view) rowIDs(ids func() []string) *ui.Memo[[]string] {
	return ui.NewMemoFunc(func() []string {
		v.s.shown.Track()
		return ids()
	}, slices.Equal)
}

// paneKey takes the pane's own keys: Cmd+F finds a prompt, and Escape
// closes that list, else stops the agent.
func (v *view) paneKey(ev ui.KeyEvent) bool {
	s := v.s
	switch {
	case ev.Mods == ui.Cmd && ev.Key == ui.KeyF:
		if len(s.tl.rows) == 0 {
			return false
		}
		s.outline.show()
	case ev.Mods == 0 && ev.Key == ui.KeyEscape && s.outline.open.Peek():
		s.closeOutline()
	case ev.Mods == 0 && ev.Key == ui.KeyEscape && s.f.working && v.cb.OnStop != nil:
		v.cb.OnStop(s.SessionID)
	default:
		return false
	}
	return true
}

// stage is what the room over the composer shows.
type stage int

const (
	stageRows stage = iota
	stageGone
	stageOpening
	stageEmpty
	stageKickoff
)

func (v *view) renderTimeline() {
	s, p := v.s, v.p
	type opening struct {
		shows  bool
		screen firstScreen
	}
	kickoff := ui.NewMemo(func() opening {
		if v.bot.Get() == "" {
			return opening{}
		}
		s.shown.Track()
		fs, ok := kickoffScreen(s.tl.rows, s.f.working)
		return opening{ok, fs}
	})
	viewport := ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0))
	viewport.Children(func() {
		ui.DynamicOn(func() stage {
			s.shown.Track()
			switch {
			case len(s.tl.rows) == 0 && s.f.ended:
				return stageGone
			case len(s.tl.rows) == 0 && s.f.link == linkOpening && !s.f.offline:
				return stageOpening
			case len(s.tl.rows) == 0:
				return stageEmpty
			case kickoff.Get().shows:
				return stageKickoff
			}
			return stageRows
		}, func(st stage) {
			switch st {
			case stageGone:
				uikit.EmptyState(icons.MessageSquare, "This chat is no longer on the host", follow(s, func() string { return endedReason(&s.f) }), "", p, nil)
			case stageOpening:
				uikit.EmptyState(icons.LoaderCircle, "Loading conversation…", "", "", p, nil)
			case stageEmpty:
				v.renderEmptyChat()
			case stageKickoff:
				v.renderFirstScreen(ui.NewMemo(func() firstScreen { return kickoff.Get().screen }))
			default:
				v.renderRows(viewport)
			}
		})
	})
}

func (v *view) renderEmptyChat() {
	s, p := v.s, v.p
	// The chat's first message goes to the agent it is about to switch to.
	name := follow(s, func() string { return s.agentLabel(s.nextAgent()) })
	unavailable := follow(s, func() string {
		if a := s.f.next; a != nil && !a.Runnable() {
			return unavailableReason(a)
		}
		return ""
	})
	ui.Show(func() bool { return unavailable.Get() != "" }, func() {
		uikit.EmptyState(icons.TriangleAlert, func() string { return name.Get() + " can't run on this host" }, unavailable, "", p, nil)
	}, func() {
		called := func() string {
			if bot := v.bot.Get(); bot != "" {
				return bot
			}
			return name.Get()
		}
		picture := v.picture()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(24), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Column().Style(style.MaxWidth(360), style.Gap(10), style.Align(style.Center)).Children(func() {
				ui.DynamicOn(picture.Get, func(pic *ui.Bitmap) {
					if pic != nil {
						ui.Image(pic).Style(style.Width(80), style.Height(80))
						return
					}
					ui.Row().Style(style.Width(44), style.Height(44), style.Radius(theme.RadiusLG), style.Background(p.FillTertiary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
						ui.DynamicOn(func() string { s.shown.Track(); return s.nextAgent() }, func(agent string) { icons.RenderAgent(agent, 22, p.TextSecondary) })
					})
				})
				ui.Text(func() string { return "Start a chat with " + called() }).Style(style.FontSize(theme.FontLG), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.TextAlign(style.Center), style.Balance(true))
				ui.Text(func() string {
					bot := v.bot.Get()
					if bot == "" {
						return "Ask " + name.Get() + " to inspect code, explain output, or make a change."
					}
					if purpose := textOf(v.cb.BotPurpose); purpose != "" {
						return purpose
					}
					return "Tell " + bot + " what to work on. You can change its instructions and memory in Settings."
				}).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.TextAlign(style.Center), style.Pretty(true))
			})
		})
	})
}

// picture follows the bot's picture, nil without one.
func (v *view) picture() *ui.Memo[*ui.Bitmap] {
	return ui.NewMemo(func() *ui.Bitmap {
		if v.cb.BotPicture == nil {
			return nil
		}
		return v.cb.BotPicture()
	})
}

// endedReason is what to do about a chat the host ended, after the host's
// own reason when it gave one.
func endedReason(f *frame) string {
	const advice = "Start a new chat to continue."
	if reason := strings.TrimRight(strings.TrimSpace(f.endReason), "."); reason != "" {
		return reason + ". " + advice
	}
	return advice
}

// nextAgent is the agent the chat's next message goes to.
func (s *SessionState) nextAgent() string {
	if t := s.f.staged; t != nil {
		return t.Agent
	}
	return s.f.agentID
}

func unavailableReason(a *orcarpc.RegisteredAgent) string {
	if a.Unavailable != nil && a.Unavailable.Message != "" {
		return a.Unavailable.Message
	}
	return a.Label() + " is not available on this host."
}
