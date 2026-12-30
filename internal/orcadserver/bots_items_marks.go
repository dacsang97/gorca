package orcadserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

const itemActivityLimit = 500

type itemMarkRequest struct {
	BotID     string          `json:"botId"`
	Marks     json.RawMessage `json:"marks"`
	Prune     json.RawMessage `json:"prune"`
	pruneUIDs []string
	Through   json.RawMessage `json:"clearedThrough"`
}

// Keep the wire order for cap eviction. A null or empty mark removes it.
func (p *itemMarkRequest) changes() ([]string, map[string]itemActivityMark, error) {
	bad := botErr("invalid_argument", "Invalid item activity marks")
	validUID := func(uid string) bool { return uid != "" && utf8.RuneCountInString(uid) <= 200 }
	if p.Prune != nil && (json.Unmarshal(p.Prune, &p.pruneUIDs) != nil || p.pruneUIDs == nil) {
		return nil, nil, bad
	}
	if len(p.pruneUIDs) > itemActivityLimit {
		return nil, nil, botErr("invalid_argument", "too_many_marks")
	}
	for _, uid := range p.pruneUIDs {
		if !validUID(uid) {
			return nil, nil, bad
		}
	}
	d := json.NewDecoder(bytes.NewReader(p.Marks))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, nil, bad
	}
	var order []string
	marks := make(map[string]itemActivityMark)
	for d.More() {
		if len(order) == itemActivityLimit {
			return nil, nil, botErr("invalid_argument", "too_many_marks")
		}
		key, err := d.Token()
		uid, ok := key.(string)
		if err != nil || !ok || !validUID(uid) {
			return nil, nil, bad
		}
		if _, duplicate := marks[uid]; duplicate {
			return nil, nil, bad
		}
		var fields map[string]int64
		if d.Decode(&fields) != nil {
			return nil, nil, bad
		}
		for name, value := range fields {
			if (name != "seen" && name != "cleared" && name != "unread") || value <= 0 || value > 1<<53-1 {
				return nil, nil, bad
			}
		}
		order = append(order, uid)
		marks[uid] = itemActivityMark{Seen: fields["seen"], Cleared: fields["cleared"], Unread: fields["unread"]}
	}
	return order, marks, nil
}

func mergeItemMark(saved, edit itemActivityMark, seen int64) itemActivityMark {
	if edit == (itemActivityMark{}) {
		return edit
	}
	// A stale device cannot lower a read or clear. An omitted read covered by
	// the bot cursor no longer matters; a phone must preserve it (seen = 0).
	merged := itemActivityMark{Cleared: max(saved.Cleared, edit.Cleared)}
	if edit.Seen > 0 || saved.Seen > seen {
		merged.Seen = max(saved.Seen, edit.Seen)
	}
	merged.Unread = edit.Unread
	if saved.Unread > max(edit.Seen, edit.Cleared, edit.Unread) {
		merged.Unread = saved.Unread
	}
	if merged.Unread <= merged.Cleared {
		merged.Unread = 0
	}
	return merged
}

type markFact struct{ othersLast, snoozedUntil int64 }

// The same immediate transaction verifies facts and writes the marks. A
// reassignment, wake, or competing device cannot slip between the two.
func readItemMarkFacts(ctx context.Context, tx *sql.Tx, botID string, uids []string) (map[string]markFact, error) {
	args := make([]any, 1, len(uids)+1)
	args[0] = botID
	for _, uid := range uids {
		args = append(args, uid)
	}
	rows, err := tx.QueryContext(ctx, `SELECT uid, `+othersLastItemEventSQL+`, COALESCE(snoozed_until, 0)
		FROM items WHERE owner_bot_id = ? AND status = 'needs_you' AND uid IN (?`+strings.Repeat(",?", len(uids)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	facts := make(map[string]markFact, len(uids))
	for rows.Next() {
		var uid string
		var f markFact
		if err := rows.Scan(&uid, &f.othersLast, &f.snoozedUntil); err != nil {
			return nil, err
		}
		facts[uid] = f
	}
	return facts, rows.Err()
}

// No prune can remove this call's own edits. A failed desktop verification
// leaves the marks alone and asks for another prune, not another write.
func (p itemMarkRequest) prune(ctx context.Context, tx *sql.Tx, saved, edits map[string]itemActivityMark, mobileUID string) (changed, unverified bool, err error) {
	var verify []string
	if mobileUID != "" {
		if _, exists := saved[mobileUID]; !exists && len(saved) >= itemActivityLimit {
			for uid := range saved {
				verify = append(verify, uid)
			}
		}
		verify = append(verify, mobileUID)
	} else {
		for _, uid := range p.pruneUIDs {
			_, marked := saved[uid]
			if _, written := edits[uid]; marked && !written {
				verify = append(verify, uid)
			}
		}
	}
	if len(verify) == 0 {
		return false, false, nil
	}
	facts, err := readItemMarkFacts(ctx, tx, p.BotID, verify)
	if mobileUID != "" {
		if err != nil || facts[mobileUID].othersLast < edits[mobileUID].Cleared {
			return false, false, botErr("mobile_item_clear_unverified", "Cannot verify this item clear")
		}
		verify = verify[:len(verify)-1]
	} else if err != nil {
		return false, true, nil
	}
	now := time.Now().UnixMilli()
	for _, uid := range verify {
		mark := saved[uid]
		fact, ok := facts[uid]
		if !ok {
			delete(saved, uid)
			changed = true
		} else if mark.Unread != 0 && (fact.othersLast > mark.Unread || fact.snoozedUntil > now) {
			mark.Unread = 0
			if mark == (itemActivityMark{}) {
				delete(saved, uid)
			} else {
				saved[uid] = mark
			}
			changed = true
		}
	}
	return changed, false, nil
}

func (a *itemActivityState) applyMarks(saved, edits map[string]itemActivityMark, order []string, pruned, mobile bool) (bool, error) {
	cursor := a.seen
	if mobile {
		cursor = 0
	}
	changed := pruned
	for uid, edit := range edits {
		merged := mergeItemMark(saved[uid], edit, cursor)
		changed = changed || merged != saved[uid]
		if merged == (itemActivityMark{}) {
			delete(saved, uid)
		} else {
			saved[uid] = merged
		}
	}
	if !changed {
		return false, nil
	}
	if mobile && len(saved) > itemActivityLimit {
		return false, botErr("mobile_item_mark_limit", "Cannot clear without displacing a saved mark")
	}
	// Retire old reads before unreads, and unreads before clears. This call's
	// changes are never evicted: at most the entire cap fits in one call.
	for pass := range 3 {
		if len(saved) <= itemActivityLimit {
			break
		}
		for _, old := range a.marks {
			if _, written := edits[old.UID]; written {
				continue
			}
			m := saved[old.UID]
			if pass < 2 && m.Cleared != 0 || pass == 0 && m.Unread != 0 {
				continue
			}
			delete(saved, old.UID)
			if len(saved) <= itemActivityLimit {
				break
			}
		}
	}
	kept := a.marks[:0]
	for _, old := range a.marks {
		if _, written := edits[old.UID]; !written {
			if mark, ok := saved[old.UID]; ok {
				kept = append(kept, savedItemMark{old.UID, mark})
			}
		}
	}
	for _, uid := range order {
		if mark, ok := saved[uid]; ok {
			kept = append(kept, savedItemMark{uid, mark})
		}
	}
	a.marks = kept
	return true, nil
}

func (s *runtimeServer) ownerItemsMark(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p itemMarkRequest
	if json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid activity request")
	}
	order, edits, err := p.changes()
	if err != nil {
		return nil, err
	}
	var mobileUID string
	if isMobileCaller(rpcPrincipalOf(ctx), "") {
		if p.Prune != nil || p.Through != nil || len(order) != 1 || edits[order[0]].Cleared == 0 || edits[order[0]].Seen != 0 || edits[order[0]].Unread != 0 {
			return nil, botErr("mobile_item_clear_required", "A phone can only clear one item")
		}
		mobileUID = order[0]
	}
	var through int64
	if p.Through != nil {
		through, err = activityCursor(p.Through, "clearedThrough")
		if err != nil {
			return nil, err
		}
	}
	var unverified bool
	var saved map[string]itemActivityMark
	a, err := s.updateItemActivity(ctx, p.BotID, func(tx *sql.Tx, a *itemActivityState) (bool, error) {
		advanced, err := advanceItemCursor(ctx, tx, p.BotID, &a.cleared, through)
		if err != nil {
			return false, err
		}
		saved = a.byUID()
		var pruned bool
		pruned, unverified, err = p.prune(ctx, tx, saved, edits, mobileUID)
		if err != nil {
			return false, err
		}
		changed, err := a.applyMarks(saved, edits, order, pruned, mobileUID != "")
		return advanced || changed, err
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"marks": saved}
	if p.Through != nil {
		out["clearedThrough"] = activityEvent(a.cleared)
	}
	if unverified {
		out["pruneUnverified"] = true
	}
	return out, nil
}
