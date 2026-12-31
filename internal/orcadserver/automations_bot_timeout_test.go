package orcadserver

import (
	"context"
	"testing"
	"time"
)

// A bot's run that is over its time leaves its chat free: its turn is stopped, or its waiting
// message is taken back, and what the owner said meanwhile still runs.
func TestBotRunOverItsTimeLeavesTheChatFree(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	svc := e.srv.ensureAutomations()
	t.Cleanup(svc.drainAllLanes)
	store := e.srv.catalog.currentStore()
	start := func(name string) (Automation, AutomationRun) {
		t.Helper()
		id := e.mustAuto(t, "automation.create", map[string]any{
			"name": name, "prompt": name + " prompt.",
			"bot":  map[string]any{"botId": e.alpha, "runsIn": "chat"},
			"once": map[string]any{"by": time.Now().Add(time.Hour).UnixMilli()},
		})["automation"].(map[string]any)["id"].(string)
		run := AutomationRun{
			ID: "run-" + name, AutomationID: id, Title: name, Status: "dispatched", Trigger: "scheduled",
			SessionKind: "chat", ChatSessionID: &e.alphaHome, CreatedAt: time.Now().UnixMilli(), RunNumber: 1,
		}
		e.saveRun(t, run)
		if err := e.m.deliverBotRunTurn(ctx, e.alphaHome, name+" prompt.", botRunMessageID(run.ID)); err != nil {
			t.Fatal(err)
		}
		return *e.automation(t, id), run
	}
	working := func(msgID string) bool { return e.m.activeTurnCarries(e.alphaHome, msgID) }

	auto, run := start("Stuck")
	if !working(botRunMessageID(run.ID)) {
		t.Fatal("the run's turn did not start")
	}
	e.m.mu.Lock()
	rec := e.m.sessions[e.alphaHome]
	rec.QueuedMessages = append(rec.QueuedMessages, queuedUserMessage{MessageID: "owner-1", Text: "owner asks meanwhile", State: "waiting", Owner: true})
	e.m.mu.Unlock()
	svc.finishBotRun(ctx, store, store.ActiveProfileID(), auto, run, 150*time.Millisecond)
	if got := e.runOf(t, auto.ID); got.Status != "dispatch_failed" || got.ErrorCode != "runTimedOut" {
		t.Fatalf("run: %+v", got)
	}
	if working(botRunMessageID(run.ID)) {
		t.Fatal("the turn outlived its run")
	}
	e.waitTurnIn(t, e.alphaHome, "owner asks meanwhile")

	// The owner's turn now runs; a run still waiting behind it is taken back, and that turn goes on.
	auto, run = start("Waiting")
	svc.finishBotRun(ctx, store, store.ActiveProfileID(), auto, run, 150*time.Millisecond)
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	if len(rec.QueuedMessages) != 0 || !rec.AwaitingTurnEnd || rec.Stopping {
		t.Fatalf("queue=%d working=%v stopping=%v", len(rec.QueuedMessages), rec.AwaitingTurnEnd, rec.Stopping)
	}
}
