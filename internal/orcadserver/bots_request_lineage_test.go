package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestBotOwnerDecisionsFollowTheChat(t *testing.T) {
	e := newMailEnv(t)
	owner := withOwnerMessage(context.Background())
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Choose a region", "callerToolToken": "tt_alpha"})
	ask := func(text string) {
		t.Helper()
		e.mustCall(t, "bots.items.set", map[string]any{"id": "1", "ask": text, "comment": "Deployment decision", "callerToolToken": "tt_alpha"})
	}
	ask("Paris or Singapore?")
	const review = "check for unanswered questions"
	const list = "Needs you in this chat"
	other := e.mustCall(t, "bots.session.start", map[string]any{"botId": e.alpha})["sessionId"].(string)
	for _, tc := range []struct {
		ctx context.Context
		sid string
	}{
		{owner, other}, {withBotTurnAutomation(owner), e.alphaHome}, {withBotTurnMail(owner, []string{"unrelated"}), e.alphaHome}, {withBotTurnKickoff(owner), e.alphaHome}, {withBotTurnUnattended(owner), e.alphaHome},
	} {
		if p := e.srv.botPrefaceForSession(tc.ctx, e.m, tc.sid); strings.Contains(p.text, "Paris or Singapore?") || strings.Contains(p.text, list) {
			t.Fatalf("wrong audience got the decision: %s", p.text)
		}
	}
	for i := 1; i <= 6; i++ {
		if i == 3 {
			ask("Paris or London?")
		}
		if i == 4 {
			e.mustCall(t, "bots.items.set", map[string]any{"id": "1", "status": "in-progress", "comment": "You said in chat: London", "callerToolToken": "tt_alpha"})
		}
		if i == 5 {
			// An intervening mail turn and a restart must not move the review cadence.
			if _, err := e.sendMail(t, map[string]any{"to": "bot:Alpha", "type": "status", "body": "FYI"}); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(e.lastSend(t).text, review) {
				t.Fatal("mail counted as an owner turn")
			}
			e.claude(e.alphaHome, claudeResult("NO_REPLY", "mail"))
			e.srv.botWork.Wait()
			send := e.m.relaySendForTest
			e.m = replaceSessionManager(t, e.srv)
			e.m.relaySendForTest = send
		}
		turn := e.send(t, owner, e.alphaHome, "What about the deployment?")
		prompt := e.lastSend(t).text
		if strings.Contains(prompt, review) != (i == 5) || strings.Contains(prompt, list) != (i == 1 || i == 3) {
			t.Fatalf("wrong reminder on owner turn %d: %s", i, prompt)
		}
		if i == 1 && (!strings.Contains(prompt, "Paris or Singapore?") || !strings.Contains(prompt, "--expected-version") || !strings.Contains(prompt, "--status in-progress")) {
			t.Fatalf("no safe decision update instruction: %s", prompt)
		}
		if i == 3 && (!strings.Contains(prompt, "Paris or London?") || strings.Contains(prompt, "Paris or Singapore?")) {
			t.Fatalf("title unchanged but question changed: %s", prompt)
		}
		e.claude(e.alphaHome, claudeInit, claudeResult("Checking.", fmt.Sprintf("answer-%d", i)))
		e.waitOutcome(t, e.alphaHome, turn)
	}
}

func TestBotOwnerQuestionsRetryAdmission(t *testing.T) {
	e := newMailEnv(t)
	e.m.mu.Lock()
	e.m.sessions[e.alphaHome].Bot.Questions.PersonTurns = 4
	e.m.mu.Unlock()
	send := e.m.relaySendForTest
	e.m.relaySendForTest = func(context.Context, string, string, string, string, string, string, string, string, []string, string, string, string, []string) error {
		return errors.New("provider could not start")
	}
	ctx := withOwnerMessage(context.Background())
	if _, err := e.m.submitTurn(ctx, e.alphaHome, json.RawMessage(`"retry me"`), "failed"); err == nil {
		t.Fatal("provider start accepted")
	}
	e.m.relaySendForTest = send
	e.send(t, ctx, e.alphaHome, "retry me")
	if !strings.Contains(e.lastSend(t).text, "check for unanswered questions") {
		t.Fatal("failed relay write consumed the reminder")
	}
}

func TestBotMailRecoverDequeuedAndCompleted(t *testing.T) {
	e := newMailEnv(t)
	e.send(t, context.Background(), e.betaHome, "hold")
	out, err := e.sendMail(t, map[string]any{"to": "bot:Beta", "type": "question", "body": "Which build?", "callerToolToken": "tt_alpha"})
	if err != nil {
		t.Fatal(err)
	}
	id := out["messageId"].(string)
	// Persist the two restart boundaries independently: dequeued but not
	// admitted; then receipt saved while the answer hasn't reached the hub.
	e.m.mu.Lock()
	rec := e.m.sessions[e.betaHome]
	rec.Status, rec.AwaitingTurnEnd = "idle", false
	takeQueuedTurnLocked(rec)
	saveErr := e.m.saveSessionLocked(rec)
	e.m.mu.Unlock()
	if saveErr != nil {
		t.Fatal(saveErr)
	}
	send := e.m.relaySendForTest
	e.m = replaceSessionManager(t, e.srv)
	e.m.relaySendForTest = send
	e.srv.recoverBotMail()
	waitFor(t, "recovered question", func() bool { return len(e.sendsTo(e.betaHome)) == 2 && e.session(e.betaHome).queuedDispatches == 0 })
	if got := e.lastSend(t).text; !strings.Contains(got, "Which build?") || strings.Contains(got, botPersonLabel) {
		t.Fatalf("wrong recovered source: %s", got)
	}
	e.m.mu.Lock()
	rec = e.m.sessions[e.betaHome]
	rec.Status, rec.AwaitingTurnEnd = "idle", false
	turn := rec.ActiveTurnID
	rec.TurnReceipts[turn] = agentTurnCompletionReceipt{TurnID: turn, Status: "completed", ReplyText: "Build 17.\nNO_REPLY"}
	saveErr = e.m.saveSessionLocked(rec)
	e.m.mu.Unlock()
	if saveErr != nil {
		t.Fatal(saveErr)
	}
	e.m = replaceSessionManager(t, e.srv)
	e.m.relaySendForTest = send
	e.srv.recoverBotMail()
	e.srv.recoverBotMail()
	res := e.mustCall(t, "bots.request.outcome", map[string]any{"messageId": id})
	if res["answer"] != "Build 17." || len(res["mailIds"].([]any)) != 1 || len(e.sendsTo(e.betaHome)) != 2 {
		t.Fatalf("receipt not delivered exactly once: %v", res)
	}
}

func TestBotMailIsolatesRequestsAndOutOfOrderWorkers(t *testing.T) {
	e := newMailEnv(t)
	h := e.srv.orchestration
	h.mu.Lock()
	for _, id := range []string{"one", "two"} {
		h.state.Messages = append(h.state.Messages, &orchMessage{ID: id, Type: "question", Body: "Request " + id, From: sessionMailbox(e.alphaHome), To: sessionMailbox(e.betaHome), SenderVerified: true, SenderTrusted: true, BotID: e.beta})
	}
	h.mu.Unlock()
	for _, id := range []string{"one", "two"} {
		e.srv.orchestrationPass(context.Background())
		if got := e.lastSend(t).text; !strings.Contains(got, "Request "+id) || strings.Count(got, "### Message ") != 1 {
			t.Fatalf("mixed mail: %s", got)
		}
		h.mu.Lock()
		h.state.Workers = append(h.state.Workers, &orchWorker{DispatchID: "d_" + id, TerminalHandle: "term_" + id, CoordinatorTerminal: sessionMailbox(e.betaHome), Status: "running"})
		h.mu.Unlock()
		e.srv.bindWorkerRequest(e.betaHome, "d_"+id)
		e.claude(e.betaHome, claudeInit, claudeResult("NO_REPLY", "defer-"+id))
		e.srv.botWork.Wait()
	}
	for _, id := range []string{"two", "one"} {
		if _, err := e.sendMail(t, map[string]any{"type": "worker_done", "body": "Complete", "dispatchId": "d_" + id, "callerTerminal": "term_" + id, "callerTerminalToken": e.srv.terminalToken("term_" + id)}); err != nil {
			t.Fatal(err)
		}
		e.claude(e.betaHome, claudeResult("Result "+id, "report-"+id))
		e.srv.botWork.Wait()
		res := e.mustCall(t, "bots.request.outcome", map[string]any{"messageId": id})
		if res["answer"] != "Result "+id || (id == "two" && e.msg("one").BotOutcome != "") {
			t.Fatalf("crossed requests: %v", res)
		}
	}
}
