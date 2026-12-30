package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

const markRPC = "bots.items.owner.mark"

func askActivityItem(t *testing.T, e *mailEnv) (string, int64) {
	t.Helper()
	it := itemOf(e.mustCall(t, "bots.items.add", map[string]any{"title": "Ship today?", "callerToolToken": "tt_alpha"}))
	uid := it["uid"].(string)
	asked := itemOf(e.mustCall(t, "bots.items.set", map[string]any{"id": uid, "ask": "Ready?", "callerToolToken": "tt_alpha"}))
	event, err := strconv.ParseInt(asked["othersLastEventId"].(string), 10, 64)
	if err != nil || event <= 0 {
		t.Fatalf("asked: %v", asked)
	}
	return uid, event
}

func TestBotItemActivityDeviceMergeAndPersistence(t *testing.T) {
	e := newMailEnv(t)
	uid, first := askActivityItem(t, e)
	_, latest := askActivityItem(t, e)
	mark := func(fields any) map[string]any {
		return e.mustCall(t, markRPC, map[string]any{"botId": e.alpha, "marks": map[string]any{uid: fields}})["marks"].(map[string]any)
	}
	mark(map[string]any{"seen": first, "cleared": first - 1, "unread": first})
	old := mark(map[string]any{"seen": first - 1})[uid].(map[string]any)
	if old["seen"] != float64(first) || old["cleared"] != float64(first-1) || old["unread"] != float64(first) {
		t.Fatalf("stale read overwrote a newer edit: %v", old)
	}
	if read := mark(map[string]any{"seen": first})[uid].(map[string]any); read["unread"] != nil || read["cleared"] != float64(first-1) {
		t.Fatalf("read: %v", read)
	}
	mark(map[string]any{"unread": first})
	if err := e.srv.catalog.state.botItems.Close(); err != nil {
		t.Fatal(err)
	}
	// Another paired device reads the same host-owned state after a reopen.
	ctx := withRPCPrincipal(context.Background(), &paired.Principal{DeviceID: "second", Scope: "desktop"})
	out, rpcErr, _ := e.srv.dispatchBotsDomain(ctx, localrpc.Request{Method: "bots.list", Params: json.RawMessage(`{"includeItemActivity":true}`)})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var list struct {
		Bots []struct {
			ID                string
			ItemActivityMarks map[string]itemActivityMark
			ItemActivity      []struct {
				UID               string
				OthersLastEventID int64
			}
		}
	}
	raw, _ := json.Marshal(out)
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, b := range list.Bots {
		if b.ID != e.alpha {
			if len(b.ItemActivityMarks) != 0 || len(b.ItemActivity) != 0 {
				t.Fatalf("marks leaked to %s", b.ID)
			}
			continue
		}
		if b.ItemActivityMarks[uid].Unread != first {
			t.Fatalf("list lost the manual unread: %s", raw)
		}
		for _, it := range b.ItemActivity {
			if it.UID == uid && it.OthersLastEventID == first {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("missing Needs you activity: %s", raw)
	}
	if got := mark(map[string]any{"cleared": first})[uid].(map[string]any); got["unread"] != nil || got["seen"] != float64(first) {
		t.Fatalf("clear: %v", got)
	}
	if _, ok := mark(nil)[uid]; ok {
		t.Fatal("deletion left a mark")
	}
	for _, cursor := range []string{activityEvent(first), "0"} {
		opened := e.mustCall(t, "bots.items.owner.opened", map[string]any{"botId": e.alpha, "seenEventId": cursor})
		if opened["seenEventId"] != activityEvent(first) {
			t.Fatalf("opened advanced past the visit or fell behind it: %v", opened)
		}
	}
	for _, cursor := range []string{"e9999999", "1"} {
		cleared := e.mustCall(t, markRPC, map[string]any{"botId": e.alpha, "marks": map[string]any{}, "clearedThrough": cursor})
		if cleared["clearedThrough"] != activityEvent(latest) {
			t.Fatalf("clear not bounded and monotonic: %v", cleared)
		}
	}
	owner := e.mustCall(t, "bots.items.owner.list", map[string]any{"botId": e.alpha, "chatIds": []string{}})
	if owner["seenEventId"] != activityEvent(first) || owner["clearedThrough"] != activityEvent(latest) || owner["marks"] == nil {
		t.Fatalf("empty page lost state: %v", owner)
	}
	if n := e.owedCount(t); n != 0 {
		t.Fatalf("marks generated %d mails", n)
	}
}

func TestBotItemActivityPruneUsesCurrentFacts(t *testing.T) {
	e := newMailEnv(t)
	uid, event := askActivityItem(t, e)
	moved, movedEvent := askActivityItem(t, e)
	asleep, sleepEvent := askActivityItem(t, e)
	gone, _ := askActivityItem(t, e)
	all := map[string]any{uid: map[string]any{"seen": event, "unread": event}, moved: map[string]any{"seen": movedEvent, "unread": movedEvent}, asleep: map[string]any{"cleared": sleepEvent - 1, "unread": sleepEvent}, gone: map[string]any{"seen": 1}, "missing": map[string]any{"seen": 1}}
	e.mustCall(t, markRPC, map[string]any{"botId": e.alpha, "marks": all})
	e.mustCall(t, "bots.items.set", map[string]any{"id": moved, "comment": "A newer update", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.owner.snooze", map[string]any{"item": asleep, "until": time.Now().Add(time.Hour).UnixMilli()})
	e.mustCall(t, "bots.items.set", map[string]any{"id": gone, "status": "working", "callerToolToken": "tt_alpha"})
	e.mustCall(t, "bots.items.owner.opened", map[string]any{"botId": e.alpha})
	prune := []string{uid, moved, asleep, gone, "missing", "writing"}
	out := e.mustCall(t, markRPC, map[string]any{"botId": e.alpha, "marks": map[string]any{"writing": map[string]any{"seen": 1}}, "prune": prune})
	marks := out["marks"].(map[string]any)
	if marks[uid].(map[string]any)["unread"] != float64(event) || marks[gone] != nil || marks["missing"] != nil || marks["writing"] == nil {
		t.Fatalf("prune removed a live or written mark, or retained a dead one: %v", marks)
	}
	if m := marks[moved].(map[string]any); m["unread"] != nil || m["seen"] != float64(movedEvent) {
		t.Fatalf("old open visit lost a read: %v", m)
	}
	if m := marks[asleep].(map[string]any); m["unread"] != nil || m["cleared"] != float64(sleepEvent-1) {
		t.Fatalf("snooze: %v", m)
	}
}

func TestBotItemActivityMobileClearOnly(t *testing.T) {
	e := newMailEnv(t)
	uid, event := askActivityItem(t, e)
	e.mustCall(t, markRPC, map[string]any{"botId": e.alpha, "marks": map[string]any{uid: map[string]any{"seen": event, "unread": event}}})
	e.mustCall(t, "bots.items.owner.opened", map[string]any{"botId": e.alpha})
	ctx := withRPCPrincipal(context.Background(), &paired.Principal{DeviceID: "phone", Scope: "mobile"})
	call := func(params map[string]any, want string) map[string]itemActivityMark {
		t.Helper()
		raw, _ := json.Marshal(params)
		out, rpcErr, handled := e.srv.dispatchBotsDomain(ctx, localrpc.Request{Method: markRPC, Params: raw})
		if !handled || (want == "" && rpcErr != nil) || (want != "" && (rpcErr == nil || rpcErr.Code != want)) {
			t.Fatalf("phone %v: %v, want %s", params, rpcErr, want)
		}
		if rpcErr != nil {
			return nil
		}
		return out.(map[string]any)["marks"].(map[string]itemActivityMark)
	}
	clear := map[string]any{"cleared": event}
	for _, edits := range []map[string]any{{}, {uid: nil}, {uid: map[string]any{"unread": event}}, {uid: map[string]any{"seen": event, "cleared": event}}, {uid: clear, "other": clear}} {
		call(map[string]any{"botId": e.alpha, "marks": edits}, "mobile_item_clear_required")
	}
	for k, v := range map[string]any{"prune": []string{}, "clearedThrough": "e0"} {
		call(map[string]any{"botId": e.alpha, "marks": map[string]any{uid: clear}, k: v}, "mobile_item_clear_required")
	}
	call(map[string]any{"botId": e.beta, "marks": map[string]any{uid: clear}}, "mobile_item_clear_unverified")
	call(map[string]any{"botId": e.alpha, "marks": map[string]any{uid: map[string]any{"cleared": event + 1}}}, "mobile_item_clear_unverified")
	got := call(map[string]any{"botId": e.alpha, "marks": map[string]any{uid: clear}}, "")
	if got[uid] != (itemActivityMark{Seen: event, Cleared: event}) {
		t.Fatalf("phone clear should preserve reads, drop unread: %v", got)
	}
	e.mustCall(t, "bots.items.set", map[string]any{"id": uid, "status": "working", "callerToolToken": "tt_alpha"})
	call(map[string]any{"botId": e.alpha, "marks": map[string]any{uid: clear}}, "mobile_item_clear_unverified")
}

func TestBotItemActivityMobileAtCapacityPreservesDesktopClears(t *testing.T) {
	e := newMailEnv(t)
	uid, event := askActivityItem(t, e)
	// A bot can be at the open item cap when an older task is reopened. Fill
	// the other slots without 500 bot requests or desktop notifications.
	db, err := e.srv.botItemsDB()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`WITH RECURSIVE ids(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM ids WHERE n < ?)
		INSERT INTO items(uid, number, owner_bot_id, chat_id, source, title, status, version,
			last_event_id, last_activity_at, created_at, updated_at)
		SELECT 'held-'||n, n+1, owner_bot_id, chat_id, source, title, status, version,
			last_event_id, last_activity_at, created_at, updated_at FROM ids, items WHERE uid = ?`, itemActivityLimit, uid); err != nil {
		t.Fatal(err)
	}
	edits := make(map[string]itemActivityMark, itemActivityLimit)
	for i := range itemActivityLimit {
		edits[fmt.Sprintf("held-%d", i+1)] = itemActivityMark{Cleared: event}
	}
	e.mustCall(t, markRPC, map[string]any{"botId": e.alpha, "marks": edits})
	ctx := withRPCPrincipal(context.Background(), &paired.Principal{DeviceID: "phone", Scope: "mobile"})
	raw, _ := json.Marshal(map[string]any{"botId": e.alpha, "marks": map[string]any{uid: itemActivityMark{Cleared: event}}})
	if _, err, _ := e.srv.dispatchBotItems(ctx, markRPC, raw); err == nil || err.Code != "mobile_item_mark_limit" {
		t.Fatalf("phone displaced a live mark: %v", err)
	}
	if _, err = db.Exec(`UPDATE items SET status='working' WHERE uid='held-1'`); err != nil {
		t.Fatal(err)
	}
	out, rpcErr, _ := e.srv.dispatchBotItems(ctx, markRPC, raw)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	got := out.(map[string]any)["marks"].(map[string]itemActivityMark)
	if got[uid].Cleared != event || got["held-1"].Cleared != 0 || got["held-2"].Cleared != event || len(got) != itemActivityLimit {
		t.Fatalf("phone did not reclaim just the stale mark: %#v", got)
	}
}

func TestBotItemActivityPrivateToOwner(t *testing.T) {
	e := newMailEnv(t)
	uid, event := askActivityItem(t, e)
	e.mustCall(t, markRPC, map[string]any{"botId": e.alpha, "marks": map[string]any{uid: map[string]any{"seen": event}}})
	for _, method := range []string{"bots.list", "bots.items.list"} {
		out := e.mustCall(t, method, map[string]any{"callerToolToken": "tt_alpha", "includeItemActivity": true})
		raw, _ := json.Marshal(out)
		if strings.Contains(string(raw), `"itemActivity`) || out["marks"] != nil {
			t.Fatalf("agent could read owner marks via %s", method)
		}
	}
}

func TestBotItemActivityValidationAndCap(t *testing.T) {
	e := newMailEnv(t)
	e.wantErr(t, markRPC, map[string]any{"botId": e.alpha, "marks": map[string]any{}, "callerToolToken": "tt_alpha"}, "forbidden")
	e.wantErr(t, markRPC, map[string]any{"botId": e.alpha, "marks": map[string]any{}, "callerInAgentSession": true}, "forbidden")
	e.wantErr(t, markRPC, map[string]any{"botId": "absent", "marks": map[string]any{}}, "not_found")
	for _, marks := range []any{nil, []string{}, map[string]any{"": nil}, map[string]any{strings.Repeat("x", 201): nil}, map[string]any{"uid": map[string]any{"seen": 0}}, map[string]any{"uid": map[string]any{"unread": 1.5}}, map[string]any{"uid": map[string]any{"cleared": nil}}, map[string]any{"uid": map[string]any{"other": 1}}} {
		e.wantErr(t, markRPC, map[string]any{"botId": e.alpha, "marks": marks}, "invalid_argument")
	}
	e.wantErr(t, markRPC, map[string]any{"botId": e.alpha, "marks": map[string]any{}, "clearedThrough": "e-1"}, "invalid_argument")
	entries := map[string]any{"a": map[string]any{"cleared": 1}, "b": map[string]any{"unread": 2}}
	for i := range itemActivityLimit - 2 {
		entries[fmt.Sprintf("r%03d", i)] = map[string]any{"seen": i + 1}
	}
	e.mustCall(t, markRPC, map[string]any{"botId": e.alpha, "marks": entries})
	entries["tooMany"] = nil
	e.wantErr(t, markRPC, map[string]any{"botId": e.alpha, "marks": entries}, "invalid_argument")
	marks := e.mustCall(t, markRPC, map[string]any{"botId": e.alpha, "marks": map[string]any{"new": map[string]any{"seen": 2}}})["marks"].(map[string]any)
	if len(marks) != itemActivityLimit || marks["r000"] != nil || marks["a"] == nil || marks["b"] == nil || marks["new"] == nil {
		t.Fatal("oldest read must yield to an incoming mark before a clear or manual unread")
	}
}
