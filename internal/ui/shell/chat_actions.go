package shell

import (
	"context"

	"github.com/dacsang97/gorca/internal/orcarpc"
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
		a.Layout.FocusedPaneID = paneID
		a.openChatTab(wtID, res.SessionID, res.Fence, agent, res.Title)
	}()
}

func (a *App) chatFence(sessionID string) int {
	if sess, ok := a.Chats[sessionID]; ok && sess.Fence > 0 {
		return sess.Fence
	}
	return 1
}

func (a *App) openChatTab(wtID, sessionID string, fence int, agentID, title string) {
	if title == "" {
		title = "Chat (" + agentID + ")"
	}
	a.postUI(func() {
		a.mu.Lock()
		var newSess *chatpane.SessionState
		var sessCtx context.Context
		if _, exists := a.Chats[sessionID]; !exists {
			sess := chatpane.NewSessionState(sessionID, wtID, agentID)
			if fence > 0 {
				sess.Fence = fence
			}
			var cancel context.CancelFunc
			sessCtx, cancel = context.WithCancel(context.Background())
			if a.chatCancels == nil {
				a.chatCancels = make(map[string]context.CancelFunc)
			}
			a.chatCancels[sessionID] = cancel
			a.Chats[sessionID] = sess
			newSess = sess
		}
		a.mu.Unlock()
		if newSess != nil {
			go a.streamChatSession(sessCtx, newSess)
		}
		a.Layout.OpenOrFocusTab(splittree.Tab{
			Kind:       splittree.TabChat,
			Title:      title,
			WorktreeID: wtID,
			SessionID:  sessionID,
			Agent:      agentID,
		}, func(t splittree.Tab) bool {
			return t.Kind == splittree.TabChat && t.SessionID == sessionID
		})
		if a.Invalidate != nil {
			a.Invalidate()
		}
	})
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

func (a *App) streamChatSession(ctx context.Context, sess *chatpane.SessionState) {
	cl := a.Client()
	if cl == nil {
		return
	}
	if agents, err := cl.AgentSessionAgents(ctx); err == nil {
		sess.Available = agents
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
	if sess, ok := a.Chats[sessionID]; ok {
		sess.SetToolDetail(itemID, string(raw))
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}
}
