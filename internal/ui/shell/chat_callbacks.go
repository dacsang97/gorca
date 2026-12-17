package shell

import (
	"context"
	"fmt"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

// chatCallbacks are a chat pane's actions, shared by workbench tabs and the Bots area.
func (a *App) chatCallbacks(p theme.Palette) chatpane.Callbacks {
	var onHandToBot func(sessionID, worktreeID string)
	if a.botsMeta.enabled.Load() && a.Bots != nil {
		onHandToBot = func(sessionID, worktreeID string) {
			source := worktreeID
			if source == "" {
				if s := a.chatSession(sessionID); s != nil {
					source = s.WorktreeID
				}
			}
			if source == "" {
				source = a.Store.Snapshot().ActiveWorktreeID
			}
			bot := a.Bots.Selected()
			if bot == nil && len(a.Bots.Bots) > 0 {
				bot = &a.Bots.Bots[0]
			}
			if bot == nil {
				a.PostToast("Create a bot first, then hand this chat to it.")
				return
			}
			a.postUI(func() {
				a.Bots.OpenHandToBot(*bot, source)
				a.InvalidateViews()
			})
		}
	}
	return chatpane.Callbacks{
		Palette:      p,
		OnSend:       a.sendChatMessageAsync,
		BotMentions:  a.botMentionTargets,
		OnMentionBot: func(_ string, botID, text string) { a.mentionBot(botID, text) },
		OnHandToBot:  onHandToBot,
		OnCancel: func(sessionID string) {
			fence := a.chatFence(sessionID)
			go func() {
				if cl := a.Client(); cl != nil {
					_ = cl.AgentSessionCancel(context.Background(), sessionID, fence)
				}
			}()
		},
		OnSetOption: func(sessionID, key string, val any) {
			fence := a.chatFence(sessionID)
			valStr := fmt.Sprint(val)
			go func() {
				if cl := a.Client(); cl != nil {
					_ = cl.AgentSessionSetOption(context.Background(), sessionID, fence, key, valStr)
				}
			}()
		},
		OnFetchItem: func(sessionID, itemID string) {
			go a.fetchChatItemDetail(sessionID, itemID)
		},
		OnRespondApprove: func(sessionID, reqID, decision string) {
			fence := a.chatFence(sessionID)
			go func() {
				if cl := a.Client(); cl != nil {
					_ = cl.AgentSessionRespondToApproval(context.Background(), sessionID, fence, reqID, 1, decision)
				}
			}()
		},
		OnRespondAnswer: func(sessionID, reqID, ans string) {
			fence := a.chatFence(sessionID)
			go func() {
				if cl := a.Client(); cl != nil {
					_ = cl.AgentSessionRespondToQuestion(context.Background(), sessionID, fence, reqID, 1, []orcarpc.QuestionAnswer{
						{QuestionID: reqID, OptionIDs: []string{}, Other: ans},
					})
				}
			}()
		},
		OnRewind: func(sessionID, turnID string) {
			fence := a.chatFence(sessionID)
			go func() {
				if cl := a.Client(); cl != nil {
					_ = cl.AgentSessionRewind(context.Background(), sessionID, fence, turnID, "")
				}
			}()
		},
	}
}
