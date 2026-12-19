package shell

import (
	"context"
	"sync"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// chatHandOffs holds the terminals whose chat the host is still creating, so
// a second click starts no second chat on the same conversation.
var chatHandOffs sync.Map

// canContinueInChat reports whether tab is a terminal running an agent the
// host can also run as a chat. agent reads a tab's detected agent.
func (a *App) canContinueInChat(tab splittree.Tab, agent func(splittree.Tab) string) bool {
	if tab.Kind != splittree.TabTerminal || tab.TerminalHandle == "" {
		return false
	}
	id := tab.Agent
	if agent != nil {
		if detected := agent(tab); detected != "" {
			id = detected
		}
	}
	cl := a.Client()
	return id != "" && cl != nil && a.chatAgents(cl)[id]
}

// continueInChatOffer is what a tab menu asks for its hand-off row: nil when
// the tab has none.
func (a *App) continueInChatOffer(agent func(splittree.Tab) string) func(splittree.Tab) func() {
	return func(tab splittree.Tab) func() {
		if !a.canContinueInChat(tab, agent) {
			return nil
		}
		return func() { a.continueInChat(tab) }
	}
}

// terminalTabLocked finds the open tab showing a terminal.
func (a *App) terminalTabLocked(handle string) (*splittree.Node, int) {
	for _, pane := range a.Layout.AllPanes() {
		for i, tab := range pane.Tabs {
			if tab.Kind == splittree.TabTerminal && tab.TerminalHandle == handle {
				return pane, i
			}
		}
	}
	return nil, -1
}

// continueInChat moves the agent conversation of a terminal tab into a chat:
// the host creates a chat resuming it, the chat takes the terminal's place and
// the terminal closes, so its agent cannot write to the same conversation.
// Earlier turns stay in the agent's own history. A refusal leaves the terminal.
func (a *App) continueInChat(term splittree.Tab) {
	cl := a.Client()
	if cl == nil {
		a.PostToast("orcad is not connected yet")
		return
	}
	handle := term.TerminalHandle
	if _, pending := chatHandOffs.LoadOrStore(handle, struct{}{}); pending {
		return
	}
	wtID := term.WorktreeID
	if wtID == "" {
		wtID = a.Layout.ActiveWorkspaceID
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), chatRequestTimeout)
		res, err := cl.AgentSessionCreate(ctx, orcarpc.AgentSessionCreateParams{
			WorktreeID:         wtID,
			ResumeFromTerminal: handle,
		})
		cancel()
		a.postUI(func() {
			chatHandOffs.Delete(handle)
			if err != nil {
				a.PostToast(chatReason(err))
				return
			}
			if a.Client() != cl {
				return
			}
			a.Layout.Lock()
			if a.Layout.ActiveWorkspaceID != "" && !workspace.WorktreeIDsEqual(a.Layout.ActiveWorkspaceID, wtID) {
				a.Layout.Unlock()
				// The chat holds the conversation now, wherever the user went.
				a.closeRemoteTabsAsync(term)
				return
			}
			pane, at := a.terminalTabLocked(handle)
			if pane != nil {
				a.focusPaneLocked(pane.PaneID)
			}
			chat := a.selectAgentTabLocked(&state.AgentItem{
				WorktreeID: wtID, SessionID: res.SessionID, Provider: res.Agent, Name: res.Title,
			})
			if pane != nil {
				for i, tab := range pane.Tabs {
					if tab.Kind == splittree.TabChat && tab.SessionID == res.SessionID {
						a.Layout.MoveTab(pane.PaneID, i, pane.PaneID, at+1)
						break
					}
				}
			}
			a.Layout.Unlock()
			a.ensureChatSession(chat, res.Fence)
			if pane != nil {
				a.closePaneTab(pane.PaneID, at)
			}
			a.syncActiveAgentKey()
			a.persistLayoutAsync()
			a.InvalidateViews()
		})
	}()
}
