package shell

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/ui/bots"
)

// botStatusSettle gathers the status events a turn sends together into one read.
const botStatusSettle = 250 * time.Millisecond

// HandleSessionStatus takes in the active machine's agentSession.subscribeStatus events, so the
// bots' lists tell who works and who waits for the owner without waiting for the next poll, which
// bots on other machines still do. An event does not say that a chat waits for an approval; the
// bot's chats are read again for it.
func (a *App) HandleSessionStatus(raw json.RawMessage) {
	type session struct{ SessionID, WorktreeID, Status string }
	var ev struct {
		Type     string
		Session  session
		Sessions []session
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	machine := a.currentActiveMachineID()
	a.postUI(func() {
		botOf := func(s session) string {
			i := slices.IndexFunc(a.Bots.Bots, func(b bots.Bot) bool {
				return b.MachineID == machine && b.WorkspaceID != "" && b.WorkspaceID == s.WorktreeID
			})
			if i < 0 {
				return ""
			}
			return a.Bots.Bots[i].ID
		}
		switch ev.Type {
		case "status":
			a.rereadBotChats(machine, botOf(ev.Session))
		case "snapshot": // on connecting, again after a lost connection
			for _, s := range ev.Sessions {
				id := botOf(s)
				if slices.ContainsFunc(a.Bots.Detail(id).Chats, func(ch bots.Chat) bool { return ch.ID == s.SessionID && ch.Status != s.Status }) {
					a.rereadBotChats(machine, id)
				}
			}
		}
	})
}

// rereadBotChats reads one bot's chats again soon. It runs on the UI thread.
func (a *App) rereadBotChats(machineID, id string) {
	m := &a.botsMeta
	if id == "" || m.rereads[id] {
		return
	}
	if m.rereads == nil {
		m.rereads = map[string]bool{}
	}
	m.rereads[id] = true
	time.AfterFunc(botStatusSettle, func() {
		a.postUI(func() {
			delete(m.rereads, id) // an event from here on needs another read
			go a.loadBotChats(machineID, id)
		})
	})
}

// loadBotChats reads a bot's chats with what each is at, and shows them.
func (a *App) loadBotChats(machineID, id string) {
	began := time.Now()
	chats, err := a.botChatsOn(machineID, id)
	if err != nil {
		return // the next event or poll reads them
	}
	data := &bots.Detail{Chats: chats}
	a.loadChatActivity(machineID, id, data)
	a.postUI(func() {
		d, b := a.Bots.Details[id], a.botByID(id)
		if d == nil || b == nil || b.MachineID != machineID || a.botsMeta.chatsRead[id].After(began) {
			return
		}
		if a.botsMeta.chatsRead == nil {
			a.botsMeta.chatsRead = map[string]time.Time{}
		}
		a.botsMeta.chatsRead[id] = began
		d.Chats = data.Chats
		a.InvalidateViews()
	})
}
