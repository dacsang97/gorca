package shell

import (
	"context"
	"errors"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// botForkIntent is one Fork the owner asked for: the new chat and the operation are named once and
// sent again unchanged on a retry, so a lost answer never makes a second chat.
type botForkIntent struct {
	params  orcarpc.AgentSessionForkParams // as first sent, epoch included: a retry sends it again
	running bool
}

// botForkKey names the fork of one reply in one chat.
func botForkKey(sessionID, itemID string) string {
	return sessionID + "|" + itemID
}

// renderBotFork draws Fork under a bot's finished reply when its host offers it: hidden where the
// host can't fork the chat's agent, disabled until the host has said, and while a fork runs.
func (a *App) renderBotFork(b bots.Bot) func(sessionID string, it func() *orcarpc.ChatItem, p theme.Palette) {
	type offer struct {
		support chatpane.ForkSupport
		running bool
	}
	return func(sessionID string, it func() *orcarpc.ChatItem, p theme.Palette) {
		offered := rx.Derive(func() offer {
			a.rev.Track()
			sess, item := a.chatSession(sessionID), it()
			if sess == nil || !chatpane.ForkableReply(item) {
				return offer{support: chatpane.ForkNone}
			}
			sess.Rev.Track()
			intent := a.botsMeta.forks[botForkKey(sessionID, item.ItemID)]
			return offer{sess.ForkSupport(), intent != nil && intent.running}
		})
		ui.Show(func() bool { return offered.Get().support != chatpane.ForkNone }, func() {
			uikit.ActionIcon(icons.GitFork, p, uikit.ActionIconProps{
				Size: theme.SizeSM,
				TitleFunc: func() string {
					if offered.Get().running {
						return "Forking…"
					}
					return "Fork from this response"
				},
				Tooltip:  "Fork",
				Disabled: func() bool { o := offered.Get(); return o.support != chatpane.ForkKnown || o.running },
			}).Key("fork").OnClick(func() {
				if sess := a.chatSession(sessionID); sess != nil {
					a.forkBotReply(b, sess, it())
				}
			})
		})
	}
}

// forkBotReply opens a new chat of the bot through the reply's turn, then shows it. A refusal is
// reported at the source and ends the intent; an unknown outcome (no answer) keeps it, so trying
// again asks for the same fork.
func (a *App) forkBotReply(b bots.Bot, sess *chatpane.SessionState, it *orcarpc.ChatItem) {
	if a.Client() == nil && a.ConnectMachine == nil {
		a.PostToast("Fork failed: not connected")
		return
	}
	if a.botsMeta.forks == nil {
		a.botsMeta.forks = map[string]*botForkIntent{}
	}
	key := botForkKey(sess.SessionID, it.ItemID)
	intent := a.botsMeta.forks[key]
	if intent == nil {
		sid, op := orcarpc.NewAgentSessionForkIDs()
		intent = &botForkIntent{params: orcarpc.AgentSessionForkParams{SourceSessionID: sess.SessionID, ThroughItemID: it.ItemID, Epoch: sess.Epoch(), SessionID: sid, OperationID: op}}
		a.botsMeta.forks[key] = intent
	}
	if intent.running {
		return
	}
	intent.running = true
	params := intent.params
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
		defer cancel()
		cl, err := a.botClientFor(ctx, b.MachineID)
		var res *orcarpc.AgentSessionCreateResult
		if err == nil {
			res, err = cl.AgentSessionFork(ctx, params)
		}
		var refusal *orcarpc.AgentSessionRefusal
		refused := errors.As(err, &refusal)
		if err == nil {
			a.refreshBots(false, b.ID)
		}
		a.postUI(func() {
			intent.running = false
			switch {
			case err == nil:
				delete(a.botsMeta.forks, key)
				if a.Bots.SelectedID == b.ID {
					a.Bots.Tab, a.Bots.ChatID, a.Bots.Editing = bots.TabChat, res.SessionID, ""
				}
			case refused:
				delete(a.botsMeta.forks, key)
				a.PostToast("Fork failed: " + refusal.Message)
			default:
				a.PostToast("Fork failed: " + err.Error() + ". Try again to finish it.")
			}
			a.InvalidateViews()
		})
	}()
}
