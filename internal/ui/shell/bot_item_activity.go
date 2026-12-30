package shell

import (
	"strconv"
	"time"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type itemMarkTarget struct{ machine, bot string }

// Per bot, serialize edits from this window. A late list started before the
// acknowledgment must not put a cleared row back or undo a manual unread.
type itemMarkQueue struct {
	inFlight, next map[string]bots.ActivityMark
	confirmed      map[string]bots.ActivityMark
	before         map[string]bots.ActivityMark
	throughSeq     uint64
}

// A snooze can expire without any event from the host. The rail and the inbox
// share a single wake-up, canceled with this window.
func (a *App) watchBotItemWakes() {
	if a.Bots == nil {
		return
	}
	c := ui.Current()
	cancel := func() {}
	ui.Watch(func() int64 {
		a.Bots.Rev.Track()
		now, next := time.Now().UnixMilli(), int64(0)
		for _, b := range a.Bots.Bots {
			if b.Activity == nil {
				continue
			}
			for _, it := range b.Activity.Items {
				if wake := it.SnoozedUntil; wake > now && (next == 0 || wake < next) {
					next = wake
				}
			}
		}
		return next
	}, func(next, _ int64) {
		cancel()
		if next > 0 {
			cancel = c.After(time.Until(time.UnixMilli(next)), func() { a.Bots.Rev.Touch() })
		} else {
			cancel = func() {}
		}
	})
	ui.OnCleanup(func() { cancel() })
}

func (a *App) hasUnreadBotItems() bool {
	if a.Bots == nil {
		return false
	}
	a.Bots.Rev.Track()
	now := time.Now().UnixMilli()
	for _, b := range a.Bots.Bots {
		if b.Activity == nil || (a.botsMeta.answers != nil && a.botsMeta.answers[b.MachineID] != botsListed) {
			continue
		}
		for _, it := range b.Activity.Items {
			if b.Activity.Visible(it, now) && b.Activity.Unread(it.UID, it.OthersLastEventID) {
				return true
			}
		}
	}
	return false
}

func (a *App) botItemActivity(p theme.Palette) []sidebar.BotItemActivity {
	if a.Bots == nil {
		return nil
	}
	a.Bots.Rev.Track()
	var rows []sidebar.BotItemActivity
	now := time.Now().UnixMilli()
	for _, b := range a.Bots.Bots {
		if b.Activity == nil || len(b.Activity.Items) == 0 {
			continue
		}
		face := &sidebar.BotMark{Name: b.Name, Face: func(size float32) { bots.RenderFace(a.Bots, b, size, p) }}
		for _, it := range b.Activity.Items {
			if !b.Activity.Visible(it, now) {
				continue
			}
			rows = append(rows, sidebar.BotItemActivity{
				MachineID: b.MachineID, BotID: b.ID, ProjectID: b.ProjectID,
				Bot: face, UID: it.UID, Number: it.Number, At: it.LastActivityAt, Title: it.Title,
				OthersLast: it.OthersLastEventID, Unread: b.Activity.Unread(it.UID, it.OthersLastEventID),
			})
		}
	}
	return rows
}

func (a *App) openActivityItem(it sidebar.BotItemActivity) {
	if it.Unread {
		a.markBotItems([]sidebar.BotItemActivity{it}, sidebar.ReadBotItem)
	}
	home := itemHome{machineID: it.MachineID, botID: it.BotID}
	at := a.startItemOpen(it.MachineID+"\x00"+it.BotID+"\x00"+it.UID, true)
	a.openItem(at, home, it.Number, true)
}

func (a *App) readOpenedBotItem(b bots.Bot, it bots.Item) {
	if b.Activity == nil || it.Status != "needs_you" || !b.Activity.Unread(it.UID, it.OthersLast()) {
		return
	}
	a.markBotItems([]sidebar.BotItemActivity{{MachineID: b.MachineID, BotID: b.ID, UID: it.UID, OthersLast: it.OthersLast()}}, sidebar.ReadBotItem)
}

func (a *App) activityOn(key itemMarkTarget) *bots.ItemActivity {
	for _, b := range a.Bots.Bots {
		if b.MachineID == key.machine && b.ID == key.bot {
			return b.Activity
		}
	}
	return nil
}

func (a *App) markBotItems(items []sidebar.BotItemActivity, action sidebar.BotItemAction) {
	if a.botsMeta.itemMarks == nil {
		a.botsMeta.itemMarks = make(map[itemMarkTarget]*itemMarkQueue)
	}
	batches := make(map[itemMarkTarget]*itemMarkQueue)
	for _, it := range items {
		if it.OthersLast <= 0 {
			continue
		}
		key := itemMarkTarget{it.MachineID, it.BotID}
		q := a.botsMeta.itemMarks[key]
		if q == nil {
			q = &itemMarkQueue{}
			a.botsMeta.itemMarks[key] = q
		}
		if q.next == nil {
			q.next = make(map[string]bots.ActivityMark)
		}
		var mark bots.ActivityMark
		switch action {
		case sidebar.ReadBotItem:
			mark.Seen = it.OthersLast
		case sidebar.UnreadBotItem:
			mark.Unread = it.OthersLast
		case sidebar.ClearBotItem:
			mark.Cleared = it.OthersLast
		}
		q.next[it.UID] = mark
		batches[key] = q
	}
	for key, q := range batches {
		if q.inFlight == nil {
			a.sendBotItemMarks(key, q)
		} else if state := a.activityOn(key); state != nil {
			q.overlayNext(state)
		}
	}
	a.Bots.Rev.Touch()
}

// Preserve a newer event another device has already marked, even while a
// stale row is still on screen in this window.
func overlayItemMarks(state *bots.ItemActivity, edits map[string]bots.ActivityMark) {
	for uid, edit := range edits {
		m := state.Marks[uid]
		m.Seen = max(m.Seen, edit.Seen)
		m.Cleared = max(m.Cleared, edit.Cleared)
		if m.Unread <= max(edit.Seen, edit.Unread, edit.Cleared) {
			m.Unread = edit.Unread
		}
		if m.Unread <= m.Cleared {
			m.Unread = 0
		}
		state.Marks[uid] = m
	}
}

func (q *itemMarkQueue) overlay(state *bots.ItemActivity) {
	q.before = make(map[string]bots.ActivityMark, len(q.inFlight))
	for uid := range q.inFlight {
		q.before[uid] = state.Marks[uid]
	}
	overlayItemMarks(state, q.inFlight)
	q.overlayNext(state)
}

// A second action can touch a different row while the first call is in
// flight. On failure restore both before applying the next batch.
func (q *itemMarkQueue) overlayNext(state *bots.ItemActivity) {
	for uid := range q.next {
		if _, recorded := q.before[uid]; !recorded {
			q.before[uid] = state.Marks[uid]
		}
	}
	overlayItemMarks(state, q.next)
}

func (a *App) sendBotItemMarks(key itemMarkTarget, q *itemMarkQueue) {
	// A bot can exceed the normal open-item cap by reopening older work.
	// Mark all still sends no more than the wire limit per call.
	const perCall = 500
	edits := q.next
	if len(edits) > perCall {
		edits = make(map[string]bots.ActivityMark, perCall)
		for uid, mark := range q.next {
			edits[uid] = mark
			delete(q.next, uid)
			if len(edits) == perCall {
				break
			}
		}
	} else {
		q.next = nil
	}
	q.inFlight = edits
	if state := a.activityOn(key); state != nil {
		q.overlay(state)
	}
	go func() {
		var out struct{ Marks map[string]bots.ActivityMark }
		err := a.botsCallFor(key.machine, botsCallTimeout, "bots.items.owner.mark", map[string]any{"botId": key.bot, "marks": edits}, &out)
		a.postUI(func() {
			q.inFlight = nil
			if err != nil {
				a.PostToast("Could not save Activity changes: " + err.Error())
				if state := a.activityOn(key); state != nil {
					for uid, m := range q.before {
						if m == (bots.ActivityMark{}) {
							delete(state.Marks, uid)
						} else {
							state.Marks[uid] = m
						}
					}
				}
				q.confirmed = nil
				a.botsMeta.lastPoll.Store(0)
				a.pollBotsMeta(false)
			} else {
				q.confirmed, q.throughSeq = out.Marks, a.botsMeta.seq.Load()
				if state := a.activityOn(key); state != nil {
					state.Marks = out.Marks
				}
			}
			q.before = nil
			if q.next != nil {
				a.sendBotItemMarks(key, q)
			}
			a.Bots.Rev.Touch()
		})
	}()
}

// Only a freshly answered host can tell us an item left Needs you. Any
// prune is a hint: the host verifies its current items under the write lock.
func (a *App) syncItemActivity(read map[string]bool, seq uint64) {
	now := time.Now().UnixMilli()
	for _, b := range a.Bots.Bots {
		state := b.Activity
		if state == nil || !read[b.MachineID] {
			continue
		}
		key := itemMarkTarget{b.MachineID, b.ID}
		if q := a.botsMeta.itemMarks[key]; q != nil {
			if seq <= q.throughSeq && q.confirmed != nil {
				state.Marks = q.confirmed
				continue
			}
			if q.inFlight != nil {
				q.overlay(state)
				continue
			}
			if seq > q.throughSeq {
				delete(a.botsMeta.itemMarks, key)
			}
		}
		prune, through := state.Maintenance(now)
		if len(prune) == 0 && through == 0 {
			continue
		}
		go func() {
			// If the host is unreachable, the next fresh snapshot decides again.
			var out struct{}
			if len(prune) > 0 {
				_ = a.botsCallFor(key.machine, botsCallTimeout, "bots.items.owner.mark", map[string]any{"botId": key.bot, "marks": map[string]any{}, "prune": prune}, &out)
			}
			if through > 0 {
				_ = a.botsCallFor(key.machine, botsCallTimeout, "bots.items.owner.opened", map[string]any{"botId": key.bot, "seenEventId": "e" + strconv.FormatInt(through, 10)}, &out)
			}
		}()
	}
}
