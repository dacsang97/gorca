package shell

import (
	"context"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/ui/bots"
)

// Enrich the older bots.chats response without losing its agent and last question.
func (a *App) loadChatActivity(botID string, data *bots.Detail) {
	var tree struct {
		Chats []struct {
			ChatID, Live      string
			Unseen            bool
			Running, Finished []struct{ DispatchID, Title, State string }
		}
	}
	if a.botsCall(botsCallTimeout, "bots.chatTree", map[string]string{"botId": botID}, &tree) != nil {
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
			if worker := workers[w.DispatchID]; worker != nil && worker.ChatID == ch.ID {
				if w.Title != "" && w.Title != "Worker" {
					worker.Title = w.Title
				}
				if w.State != "" {
					worker.WorkerStatus = w.State
				}
			}
		}
	}
}

func (a *App) searchBotChats(b bots.Bot, q string, finish func([]string, int, error)) {
	cl := a.Client()
	if cl == nil || cl.Local == nil {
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
		err := cl.Local.Call(ctx, "bots.chats.search", map[string]any{"botId": b.ID, "query": q, "limit": 100}, &out)
		var ids []string
		for _, hit := range out.Matches {
			ids = append(ids, hit.ChatID)
		}
		a.postUI(func() {
			if cl != a.Client() {
				finish(nil, 0, errors.New("Connection changed. Retry the search."))
				return
			}
			finish(ids, out.More, err)
			a.InvalidateViews()
		})
	}()
}

func (a *App) markChatSeen(b bots.Bot) {
	data := a.Bots.Detail(b.ID)
	for i := range data.Chats {
		ch := &data.Chats[i]
		if ch.ID != b.ChatSessionID || !ch.Unseen {
			continue
		}
		cl := a.Client()
		if cl == nil || cl.Local == nil {
			return
		}
		ch.Unseen = false
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := cl.Local.Call(ctx, "bots.chats.seen", map[string]any{"sessionIds": []string{b.ChatSessionID}}, nil); err != nil {
				a.PostToast("Could not mark chat as read: " + err.Error())
			}
		}()
		return
	}
}

func (a *App) loadItemEvents(b bots.Bot, it bots.Item, finish func([]bots.ItemEvent, bool, error)) {
	cl := a.Client()
	if cl == nil || cl.Local == nil {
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
		err := cl.Local.Call(ctx, "bots.items.owner.show", map[string]any{"botId": b.ID, "item": it.Number}, &out)
		if err == nil && out.Item.BotID != b.ID {
			err = errors.New("This item has moved to another bot.")
		}
		a.postUI(func() {
			if cl != a.Client() {
				finish(nil, false, errors.New("Connection changed. Refresh activity."))
				return
			}
			if err != nil {
				finish(nil, false, err)
			} else {
				finish(out.Item.Events, out.Item.NextEventsAfter != 0, nil)
			}
			a.InvalidateViews()
		})
	}()
}
