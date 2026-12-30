package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Exercise the real wait path. The chat either closes before the deadline, or
// refuses admission during an update. Neither case submitted a user message.
func refusedWait(t *testing.T, e *mailEnv, closed bool) (string, orcarpc.ChatBody) {
	t.Helper()
	sid, err := e.srv.newBotMailChat(context.Background(), e.alpha, "Reports")
	if err != nil {
		t.Fatal(err)
	}
	by := time.Now().Add(time.Hour)
	out := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Summary", "prompt": "Summarize the report.", "once": map[string]any{"by": by.UnixMilli()},
		"bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "chat": map[string]any{"sessionId": sid}, "resultsTo": "none"},
	})
	id := out["automation"].(map[string]any)["id"].(string)
	e.m.mu.Lock()
	if closed {
		e.m.sessions[sid].Bot.Retired = true
		sid = e.alphaHome
	} else {
		e.m.updating = true
	}
	e.m.mu.Unlock()
	e.tickAt(t, by.Add(time.Second))
	run := e.waitRunStatus(t, id, "dispatch_failed")
	e.m.mu.Lock()
	e.m.updating = false
	e.m.mu.Unlock()
	e.tickAt(t, by.Add(time.Minute))
	if e.automation(t, id) != nil {
		t.Fatal("wait should have been deleted before retry")
	}
	data, err := os.ReadFile(filepath.Join(e.m.dir, sid+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec persistedAgentSession
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatal(err)
	}
	for _, it := range rec.Items {
		if it.Kind != rowRunNotStarted {
			continue
		}
		var body orcarpc.ChatBody
		if err := json.Unmarshal(mustJSON(journalWireBody(&rec, it, true)), &body); err != nil {
			t.Fatal(err)
		}
		if body.Kind != "automation-run-not-started" || !body.ChatRunNotStarted.ForOwner() || body.Run.RunID != run.ID || body.Run.Automation.ID != id || body.Run.Wait == nil || body.Run.Wait.At != by.UnixMilli() || body.Error != *run.Error || !strings.Contains(body.Text, "Summarize the report.") {
			t.Fatalf("wrong failure card: %+v", body)
		}
		return sid, body
	}
	t.Fatalf("no persisted failure card in %s for %+v", sid, run)
	return "", orcarpc.ChatBody{}
}

func TestBotSendRunAgainUsesOnlyStoredWaitInItsOwnChat(t *testing.T) {
	e := newMailEnv(t)
	sid, body := refusedWait(t, e, false)
	for _, bad := range []map[string]any{
		{"botId": e.alpha, "sessionId": sid, "runId": body.Run.RunID, "callerToolToken": "tt_alpha"},
		{"botId": e.alpha, "sessionId": sid, "runId": body.Run.RunID, "callerInAgentSession": true},
		{"botId": e.beta, "sessionId": sid, "runId": body.Run.RunID},
		{"botId": e.alpha, "sessionId": e.alphaHome, "runId": body.Run.RunID},
		{"botId": e.alpha, "sessionId": sid, "runId": "invented"},
	} {
		if _, err := e.call(t, "bots.sendRunAgain", bad); err == nil {
			t.Fatalf("accepted invalid retry %+v", bad)
		}
	}
	params := mustJSON(map[string]any{"botId": e.alpha, "sessionId": sid, "runId": body.Run.RunID, "text": "replacement", "run": map[string]any{"runId": "different"}})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := e.srv.botsSendRunAgain(context.Background(), params)
			results <- err
		}()
	}
	var sent, refused int
	for range 2 {
		if err := <-results; err == nil {
			sent++
		} else if botsRPCError(err).Message == runAlreadySent {
			refused++
		} else {
			t.Errorf("unexpected retry error: %v", err)
		}
	}
	turns := e.sendsTo(sid)
	if sent != 1 || refused != 1 || len(turns) != 1 || !strings.Contains(turns[0].text, body.Text) || len(e.sendsTo(e.alphaHome)) != 0 {
		t.Fatalf("wrong retry: sent=%d, refused=%d, turns=%+v", sent, refused, turns)
	}
	rec := e.session(sid)
	for _, it := range rec.Items {
		if it.Kind == rowUser && it.AutomationRun != nil && it.AutomationRun.RunID == body.Run.RunID && it.Text == body.Text && it.Origin == "automation-run" && rec.Bot.UnattendedTurn == it.TurnID {
			return
		}
	}
	t.Fatal("the owner's retry lost its automation identity or unattended permissions")
}

func TestBotSendRunAgainQueuesHomeFallbackOnce(t *testing.T) {
	e := newMailEnv(t)
	sid, body := refusedWait(t, e, true)
	e.send(t, context.Background(), sid, "Check the report first")
	params := map[string]any{"botId": e.alpha, "sessionId": sid, "runId": body.Run.RunID}
	if got := e.mustCall(t, "bots.sendRunAgain", params)["sessionId"]; got != e.alphaHome {
		t.Fatalf("returned wrong destination: %v", got)
	}
	if _, err := e.call(t, "bots.sendRunAgain", params); err == nil || err.Message != runAlreadySent {
		t.Fatalf("queued retry accepted again: %v", err)
	}
	q := e.session(sid).QueuedMessages
	if len(q) != 1 || q[0].AutomationRun == nil || q[0].AutomationRun.RunID != body.Run.RunID || q[0].Text != body.Text || !q[0].Unattended || !q[0].Automation {
		t.Fatalf("bad queue: %+v", q)
	}
	e.claude(sid, claudeInit, claudeResult("Checked", "first"))
	e.waitTurnIn(t, sid, body.Text)
	for _, it := range e.session(sid).Items {
		if it.Kind == rowUser && it.AutomationRun != nil && it.AutomationRun.RunID == body.Run.RunID && it.Text == body.Text {
			return
		}
	}
	t.Fatal("the queued turn lost the run")
}

func TestBotSendRunAgainRejectsQueuedAndDeliveredCopies(t *testing.T) {
	e := newMailEnv(t)
	sid, body := refusedWait(t, e, false)
	params := map[string]any{"botId": e.alpha, "sessionId": sid, "runId": body.Run.RunID}
	// An older host put this run in the chat under a different message id,
	// with neither a client acknowledgment nor a durable resend claim.
	e.m.mu.Lock()
	rec := e.m.sessions[sid]
	rec.QueuedMessages = []queuedUserMessage{{MessageID: "older", AutomationRun: body.Run, Automation: true}}
	e.m.mu.Unlock()
	if _, err := e.call(t, "bots.sendRunAgain", params); err == nil || err.Message != runAlreadySent {
		t.Fatalf("queued copy not recognized: %v", err)
	}
	e.m.mu.Lock()
	rec.QueuedMessages = nil
	rec.Items = append(rec.Items, &agentRenderItem{ID: "older", Kind: rowUser, AutomationRun: body.Run, Text: body.Text})
	e.m.mu.Unlock()
	if _, err := e.call(t, "bots.sendRunAgain", params); err == nil || err.Message != runAlreadySent || len(e.sendsTo(sid)) != 0 {
		t.Fatalf("delivered copy not recognized: %v", err)
	}
}

func TestBotSendRunAgainSpendsBeforeFailureAcrossRestart(t *testing.T) {
	e := newMailEnv(t)
	sid, body := refusedWait(t, e, false)
	params := map[string]any{"botId": e.alpha, "sessionId": sid, "runId": body.Run.RunID}
	// Simulate a crash after the database claim but before the journal's
	// spent marker reaches disk by reloading the previous unspent row.
	rec := e.session(sid)
	prior := mustJSON(rec)
	e.m.mu.Lock()
	e.m.updating = true
	e.m.mu.Unlock()
	if _, err := e.call(t, "bots.sendRunAgain", params); err == nil || err.Message != errUpdateInProgress.Message {
		t.Fatalf("wrong send failure: %v", err)
	}
	if err := e.srv.catalog.state.botItems.Close(); err != nil {
		t.Fatal(err)
	}
	var previous persistedAgentSession
	if err := json.Unmarshal(prior, &previous); err != nil {
		t.Fatal(err)
	}
	e.m.mu.Lock()
	e.m.updating = false
	e.m.sessions[sid].Items = previous.Items
	e.m.mu.Unlock()
	if _, err := e.call(t, "bots.sendRunAgain", params); err == nil || err.Message != runAlreadySent || len(e.sendsTo(sid)) != 0 {
		t.Fatalf("stale chat spent a failed retry twice: %v", err)
	}
}
