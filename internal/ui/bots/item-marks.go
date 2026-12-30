package bots

import (
	"strconv"
	"strings"
)

// ItemActivity is a complete Needs you snapshot, including snoozed rows.
// It is independent of the paged Items panel, which may not have been opened.
type ItemActivity struct {
	Items         []ActivityItem
	Marks         map[string]ActivityMark
	Seen, Cleared int64
}

type ActivityItem struct {
	UID, Title                                                   string
	Number                                                       int
	LastActivityAt, LastEventID, OthersLastEventID, SnoozedUntil int64
}

type ActivityMark struct {
	Seen    int64 `json:"seen,omitempty"`
	Cleared int64 `json:"cleared,omitempty"`
	Unread  int64 `json:"unread,omitempty"`
}

func readItemActivity(bot map[string]any, rows []any) *ItemActivity {
	number := func(row map[string]any, key string) int64 {
		v, _ := row[key].(float64)
		return int64(v)
	}
	marks, _ := bot["itemActivityMarks"].(map[string]any)
	a := &ItemActivity{
		Seen: number(bot, "itemsSeen"), Cleared: number(bot, "itemsCleared"),
		Items: make([]ActivityItem, 0, len(rows)), Marks: make(map[string]ActivityMark, len(marks)),
	}
	for uid, value := range marks {
		m, _ := value.(map[string]any)
		a.Marks[uid] = ActivityMark{Seen: number(m, "seen"), Cleared: number(m, "cleared"), Unread: number(m, "unread")}
	}
	for _, value := range rows {
		r, _ := value.(map[string]any)
		a.Items = append(a.Items, ActivityItem{
			UID: strOf(r, "uid"), Title: strOf(r, "title"), Number: int(number(r, "number")),
			LastActivityAt: number(r, "lastActivityAt"), LastEventID: number(r, "lastEventId"), OthersLastEventID: number(r, "othersLastEventId"), SnoozedUntil: number(r, "snoozedUntil"),
		})
	}
	return a
}

// A row clear lasts until someone else changes the item. A bot-wide clear
// lasts until anyone does (including moving it into Needs you).
func (a *ItemActivity) Visible(item ActivityItem, now int64) bool {
	clear := a.Marks[item.UID].Cleared
	return item.SnoozedUntil <= now && (clear == 0 || item.OthersLastEventID > clear) && (a.Cleared == 0 || item.LastEventID > a.Cleared)
}

func (a *ItemActivity) Unread(uid string, others int64) bool {
	mark := a.Marks[uid]
	return others > 0 && (mark.Unread == others || others > max(a.Seen, mark.Seen))
}

func (it Item) OthersLast() int64 {
	n, _ := strconv.ParseInt(strings.TrimPrefix(it.OthersLastEventID, "e"), 10, 64)
	return n
}

func (b Bot) shouldOpenItem(it Item) bool {
	return it.OpenedAt == nil || it.LastActivityAt > *it.OpenedAt || (it.Status == "needs_you" && b.Activity != nil && b.Activity.Unread(it.UID, it.OthersLast()))
}

// Ask the host to verify prunes; a saved list may already be behind a
// different device. Advance the cursor only through a fully read snapshot.
func (a *ItemActivity) Maintenance(now int64) (prune []string, through int64) {
	live := make(map[string]bool, len(a.Marks))
	allRead := true
	for _, item := range a.Items {
		if mark, ok := a.Marks[item.UID]; ok {
			live[item.UID] = mark.Unread == 0 || (mark.Unread >= item.OthersLastEventID && item.SnoozedUntil <= now)
		}
		if item.SnoozedUntil <= now {
			through = max(through, item.OthersLastEventID)
			if a.Visible(item, now) && a.Unread(item.UID, item.OthersLastEventID) {
				allRead = false
			}
		}
	}
	for uid := range a.Marks {
		if !live[uid] {
			prune = append(prune, uid)
		}
	}
	if !allRead || through <= a.Seen {
		through = 0
	}
	return prune, through
}
