package shell

import (
	"context"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func (a *App) createChatTabAsync(paneID, wtID string) {
	go func() {
		cl := a.Client()
		if cl == nil {
			a.PostToast("orcad is not connected yet")
			return
		}
		if wtID == "" {
			wtID = a.Store.Snapshot().ActiveWorktreeID
		}
		if wtID == "" {
			a.PostToast("Open or select a project space first")
			return
		}
		agent := "claude"
		if agents, err := cl.AgentSessionAgents(context.Background()); err == nil && len(agents) > 0 {
			agent = agents[0].Key()
		}
		res, err := cl.AgentSessionCreate(context.Background(), orcarpc.AgentSessionCreateParams{
			WorktreeID: wtID,
			Agent:      agent,
		})
		if err != nil {
			a.PostToast("New chat failed: " + err.Error())
			return
		}
		a.postUI(func() {
			if a.Client() != cl {
				return
			}
			a.Layout.Lock()
			if a.Layout.ActiveWorkspaceID != "" && !workspace.WorktreeIDsEqual(a.Layout.ActiveWorkspaceID, wtID) {
				a.Layout.Unlock()
				return
			}
			if a.Layout.FindPane(paneID) != nil {
				a.focusPaneLocked(paneID)
			}
			tab := a.selectAgentTabLocked(&state.AgentItem{
				WorktreeID: wtID, SessionID: res.SessionID, Provider: agent, Name: res.Title,
			})
			a.Layout.Unlock()
			a.ensureChatSession(tab, res.Fence)
			a.syncActiveAgentKey()
			a.persistLayoutAsync()
			a.InvalidateViews()
		})
	}()
}

func (a *App) chatSession(sessionID string) *chatpane.SessionState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.Chats[sessionID]
}

func (a *App) chatFence(sessionID string) int {
	if sess := a.chatSession(sessionID); sess != nil && sess.Fence > 0 {
		return sess.Fence
	}
	return 1
}

// Hydrating a visible chat is not navigation. In particular, a host refresh
// can hydrate several panes long after the user selected a different tab.
func (a *App) ensureChatSession(tab splittree.Tab, fence int) {
	a.mu.Lock()
	sess := a.Chats[tab.SessionID]
	if sess == nil {
		sess = chatpane.NewSessionState(tab.SessionID, tab.WorktreeID, tab.Agent)
		wtID := tab.WorktreeID
		sess.MDOpts.OnLink = func(link string) { a.openChatLink(wtID, link) }
		if fence > 0 {
			sess.Fence = fence
		}
		a.Chats[tab.SessionID] = sess
	}
	cl := a.client
	if cl == nil || cl.WS == nil || a.chatCancels[tab.SessionID] != nil {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.chatCancels[tab.SessionID] = cancel
	a.mu.Unlock()
	go a.streamChatSession(ctx, cl, sess)
}

func (a *App) ensureAvailabilityStream(cl *orcarpc.Client) {
	if cl == nil {
		return
	}
	a.availStreamMu.Lock()
	if a.availStreamFor == cl {
		a.availStreamMu.Unlock()
		return
	}
	if a.availStreamStop != nil {
		a.availStreamStop()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.availStreamFor = cl
	a.availStreamStop = cancel
	a.availStreamMu.Unlock()

	go func() {
		avail, err := cl.AgentSessionSubscribeAvailability(ctx)
		if err != nil {
			return
		}
		for ev := range avail {
			a.mu.RLock()
			chats := make([]*chatpane.SessionState, 0, len(a.Chats))
			for _, s := range a.Chats {
				chats = append(chats, s)
			}
			a.mu.RUnlock()
			for _, s := range chats {
				s.ApplyAvailabilityEvent(ev)
			}
			if a.Invalidate != nil {
				a.Invalidate()
			}
		}
	}()
}

func (a *App) streamChatSession(ctx context.Context, cl *orcarpc.Client, sess *chatpane.SessionState) {
	if agents, err := cl.AgentSessionAgents(ctx); err == nil {
		sess.Available = agents
	}
	if ctx.Err() != nil {
		return
	}
	a.ensureAvailabilityStream(cl)
	events, err := cl.AgentSessionSubscribe(ctx, sess.SessionID)
	if err != nil {
		return
	}
	for ev := range events {
		sess.ApplyStreamEvent(ev)
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}
}

func (a *App) sendChatMessageAsync(sessionID, text string, atts []chatpane.PendingAttachment) {
	go func() {
		cl := a.Client()
		if cl == nil {
			return
		}
		var attPaths []string
		for _, att := range atts {
			if p, err := cl.AgentSessionUploadAttachment(context.Background(), sessionID, att.Name, att.MimeType, att.Data); err == nil && p != "" {
				attPaths = append(attPaths, p)
			}
		}
		if err := cl.AgentSessionSend(context.Background(), sessionID, a.chatFence(sessionID), text, attPaths); err != nil {
			a.PostToast("Chat send failed: " + err.Error())
		}
	}()
}

func (a *App) fetchChatItemDetail(sessionID, itemID string) {
	cl := a.Client()
	if cl == nil {
		return
	}
	raw, err := cl.AgentSessionItem(context.Background(), sessionID, itemID)
	if err != nil {
		return
	}
	if sess := a.chatSession(sessionID); sess != nil {
		sess.SetToolDetail(itemID, string(raw))
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}
}
