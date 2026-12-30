package shell

import (
	"context"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// loadChatActivity adds to a bot's chats what each is at and what those that wait ask.
func (a *App) loadChatActivity(machineID, botID string, data *bots.Detail) {
	a.loadChatTree(machineID, botID, data)
	for i := range data.Chats {
		if ch := &data.Chats[i]; ch.NeedsReply {
			ch.Ask = a.chatAsk(machineID, ch.ID)
		}
	}
}

// chatTreeWorker is a worker as bots.chatTree lists it under its chat.
type chatTreeWorker struct {
	DispatchID, Title, State string
	// Idle says the worker's Dispatch is open but its agent has finished its turn.
	Idle                bool
	SessionID, Terminal string
	WorktreeID, Agent   string
}

func (w chatTreeWorker) status() string {
	if w.State == "running" && w.Idle {
		return "idle"
	}
	return w.State
}

func (w chatTreeWorker) work(chatID string) bots.Work {
	return bots.Work{
		DispatchID:   w.DispatchID,
		ChatID:       chatID,
		Title:        w.Title,
		WorkerStatus: w.status(),
		SessionID:    w.SessionID,
		Terminal:     w.Terminal,
		WorktreeID:   w.WorktreeID,
		Agent:        w.Agent,
	}
}

// Enrich the older bots.chats response without losing its agent and last question.
func (a *App) loadChatTree(machineID, botID string, data *bots.Detail) {
	var tree struct {
		Chats []struct {
			ChatID, Live      string
			Unseen            bool
			Running, Finished []chatTreeWorker
		}
	}
	if a.botsCallFor(machineID, botsCallTimeout, "bots.chatTree", map[string]string{"botId": botID}, &tree) != nil {
		return
	}
	chats := make(map[string]*bots.Chat, len(data.Chats))
	for i := range data.Chats {
		ch := &data.Chats[i]
		chats[ch.ID] = ch
	}
	workers := map[string]*bots.Work{}
	for i := range data.Work {
		w := &data.Work[i]
		workers[w.DispatchID] = w
	}
	for _, row := range tree.Chats {
		ch := chats[row.ChatID]
		if ch == nil {
			continue
		}
		ch.Unseen = row.Unseen
		ch.NeedsReply = row.Live == "needs-you"
		if row.Live == "replying" {
			ch.Status = "running"
		}
		for _, w := range append(row.Running, row.Finished...) {
			if w.DispatchID == "" {
				continue
			}
			worker := workers[w.DispatchID]
			if worker == nil {
				data.Work = append(data.Work, w.work(ch.ID))
				workers[w.DispatchID] = &data.Work[len(data.Work)-1]
				continue
			}
			if worker.ChatID == "" || worker.ChatID == ch.ID {
				worker.ChatID = ch.ID
				if w.Title != "" && w.Title != "Worker" {
					worker.Title = w.Title
				}
				if w.State != "" {
					worker.WorkerStatus = w.status()
				}
				if w.SessionID != "" {
					worker.SessionID = w.SessionID
				}
				if w.Terminal != "" {
					worker.Terminal = w.Terminal
				}
				if w.WorktreeID != "" {
					worker.WorktreeID = w.WorktreeID
				}
				if w.Agent != "" {
					worker.Agent = w.Agent
				}
			}
		}
	}
}

func mergeBotWork(existing, incoming []bots.Work) []bots.Work {
	if len(incoming) == 0 {
		return existing
	}
	if len(existing) == 0 {
		out := make([]bots.Work, len(incoming))
		copy(out, incoming)
		return out
	}
	byDispatch := make(map[string]int, len(existing))
	out := make([]bots.Work, len(existing))
	copy(out, existing)
	for i := range out {
		if out[i].DispatchID != "" {
			byDispatch[out[i].DispatchID] = i
		}
	}
	for _, w := range incoming {
		if idx, ok := byDispatch[w.DispatchID]; ok && w.DispatchID != "" {
			cur := &out[idx]
			if w.ChatID != "" {
				cur.ChatID = w.ChatID
			}
			if w.Title != "" && (cur.Title == "" || w.Title != "Worker") {
				cur.Title = w.Title
			}
			if w.WorkerStatus != "" {
				cur.WorkerStatus = w.WorkerStatus
			}
			if w.SessionID != "" {
				cur.SessionID = w.SessionID
			}
			if w.Terminal != "" {
				cur.Terminal = w.Terminal
			}
			if w.WorktreeID != "" {
				cur.WorktreeID = w.WorktreeID
			}
			if w.Agent != "" {
				cur.Agent = w.Agent
			}
			if w.TaskID != "" {
				cur.TaskID = w.TaskID
			}
			if w.PR != "" {
				cur.PR = w.PR
			}
			continue
		}
		if w.DispatchID != "" {
			byDispatch[w.DispatchID] = len(out)
		}
		out = append(out, w)
	}
	return out
}

func (a *App) searchBotChats(b bots.Bot, q string, finish func([]string, int, error)) {
	if a.Client() == nil && a.ConnectMachine == nil {
		finish(nil, 0, errors.New("Reconnect to search chat history."))
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
		defer cancel()
		var out struct {
			Matches []struct{ ChatID string }
			More    int
		}
		err := a.callBotRPCOn(ctx, b.MachineID, "bots.chats.search", map[string]any{"botId": b.ID, "query": q, "limit": 100}, &out)
		var ids []string
		for _, hit := range out.Matches {
			ids = append(ids, hit.ChatID)
		}
		a.postUI(func() {
			finish(ids, out.More, err)
			a.InvalidateViews()
		})
	}()
}

// chatAsk reads what a chat waits on: its first open prompt, approvals before questions. It is
// empty when the host does not tell.
func (a *App) chatAsk(machineID, sessionID string) bots.ChatAsk {
	var out struct{ Page orcarpc.ChatPage }
	if a.botsCallFor(machineID, botsCallTimeout, "agentSession.history", map[string]any{"sessionId": sessionID, "direction": "tail", "limit": 75}, &out) != nil {
		return bots.ChatAsk{}
	}
	var question bots.ChatAsk
	for _, it := range out.Page.Items {
		body := &it.Body
		if body.Resolution != nil && body.Resolution.State != "" && body.Resolution.State != "pending" {
			continue
		}
		switch body.Kind {
		case "approval":
			text := body.Detail
			if text == "" {
				text = body.Title
			}
			return bots.ChatAsk{ItemID: it.ItemID, Approval: true, Tool: body.ToolName, Text: text}
		case "question":
			if question.ItemID == "" {
				question = bots.ChatAsk{ItemID: it.ItemID, Text: body.Question}
			}
		}
	}
	return question
}

// revealBotAsk has the chat being opened show the prompt it waits on.
func (a *App) revealBotAsk(b bots.Bot, ch bots.Chat) {
	if ch.Ask.ItemID == "" {
		return
	}
	agent := ch.Agent
	if agent == "" {
		agent = b.Agent
	}
	a.ensureChatSessionOn(b.MachineID, splittree.Tab{SessionID: ch.ID, WorktreeID: b.WorkspaceID, Agent: agent}, 0)
	a.chatSession(ch.ID).RevealItem(ch.Ask.ItemID)
	a.touch()
}

func (a *App) markChatSeen(b bots.Bot) {
	data := a.Bots.Detail(b.ID)
	for i := range data.Chats {
		ch := &data.Chats[i]
		if ch.ID != b.ChatSessionID || !ch.Unseen {
			continue
		}
		if a.Client() == nil && a.ConnectMachine == nil {
			return
		}
		ch.Unseen = false
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := a.callBotRPCOn(ctx, b.MachineID, "bots.chats.seen", map[string]any{"sessionIds": []string{b.ChatSessionID}}, nil); err != nil {
				a.PostToast("Could not mark chat as read: " + err.Error())
			}
		}()
		return
	}
}

func (a *App) loadClosedItems(b bots.Bot, cursor string, finish func([]bots.Item, string, error)) {
	go func() {
		var page struct {
			Items            []bots.Item
			NextClosedCursor string
		}
		params := map[string]any{"botId": b.ID, "closedOnly": true, "limit": 50, "closedCursor": cursor}
		err := a.botsCallFor(b.MachineID, botsCallTimeout, "bots.items.owner.list", params, &page)
		a.postUI(func() { finish(page.Items, page.NextClosedCursor, err) })
	}()
}

func (a *App) loadItemEvents(b bots.Bot, it bots.Item, finish func([]bots.ItemEvent, bool, error)) {
	if a.Client() == nil && a.ConnectMachine == nil {
		finish(nil, false, errors.New("Reconnect to load this item’s activity."))
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
		defer cancel()
		var out struct {
			Item struct {
				BotID           string
				Events          []bots.ItemEvent
				NextEventsAfter int64
			}
		}
		err := a.callBotRPCOn(ctx, b.MachineID, "bots.items.owner.show", map[string]any{"botId": b.ID, "item": it.Number}, &out)
		if err == nil && out.Item.BotID != b.ID {
			err = errors.New("This item has moved to another bot.")
		}
		a.postUI(func() {
			if err != nil {
				finish(nil, false, err)
			} else {
				finish(out.Item.Events, out.Item.NextEventsAfter != 0, nil)
			}
			a.InvalidateViews()
		})
	}()
}
