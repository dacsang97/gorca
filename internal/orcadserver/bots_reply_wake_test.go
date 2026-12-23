package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// askBeta sends a question from the plain chat and returns its message id once Beta's turn runs.
func (e *mailEnv) askBeta(t *testing.T) string {
	t.Helper()
	out, rpcErr := e.sendMail(t, map[string]any{"to": "bot:Beta", "type": "question", "subject": "Build?", "body": "Is it green?", "callerToolToken": "tt_plain"})
	if rpcErr != nil {
		t.Fatalf("send: %+v", rpcErr)
	}
	return out["messageId"].(string)
}

func (e *mailEnv) idle(t *testing.T, sid string) {
	t.Helper()
	waitFor(t, "an idle chat", func() bool { r := e.rec(sid); return !sessionWorking(&r) })
}

// pending is how many messages the delivery loop would still try for a chat.
func (e *mailEnv) pending(sid string) int {
	h := e.srv.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.pendingMailLocked(time.Now())[sessionMailbox(sid)])
}

func TestABotsReplyWakesTheChatThatAskedOnce(t *testing.T) {
	e := newMailEnv(t)
	sid := e.plainChat(t)
	e.ownerSends(t, sid, "ask Beta")
	id := e.askBeta(t)

	// Beta answers while the asking chat still works: the answer waits.
	e.claude(e.betaHome, claudeInit, claudeResult("Green since 10:02.", "b1"))
	waitFor(t, "the answer", func() bool { return e.pending(sid) == 1 })
	e.srv.orchestrationPass(context.Background())
	if n := len(e.sendsTo(sid)); n != 1 {
		t.Fatalf("a running chat got %d turns", n)
	}
	e.claude(sid, claudeInit, claudeResult("asked", "p1"))
	e.idle(t, sid)
	e.srv.orchestrationPass(context.Background())
	turns := e.sendsTo(sid)
	if len(turns) != 2 {
		t.Fatalf("turns: %d", len(turns))
	}
	wake := turns[1]
	for _, want := range []string{"[Orca: replies from bots you asked.", "In reply to: \"" + id + "\"", "Green since 10:02.", "Type: \"answer\""} {
		if !strings.Contains(wake.text, want) {
			t.Fatalf("wake turn lacks %q:\n%s", want, wake.text)
		}
	}
	if strings.Contains(wake.text, botQuietMarker) {
		t.Fatalf("a person's chat was told to stay silent:\n%s", wake.text)
	}
	if len(e.rec(sid).MailTurnTimes) != 1 {
		t.Fatalf("wake times %v", e.rec(sid).MailTurnTimes)
	}

	// Settling the woken turn starts nothing further.
	e.claude(sid, claudeInit, claudeResult("Beta says green.", "p2"))
	e.idle(t, sid)
	e.srv.orchestrationPass(context.Background())
	if len(e.sendsTo(sid)) != 2 || len(e.sendsTo(e.betaHome)) != 1 || e.pending(sid) != 0 {
		t.Fatalf("loop: plain %d, beta %d, pending %d", len(e.sendsTo(sid)), len(e.sendsTo(e.betaHome)), e.pending(sid))
	}
}

func TestOnlyABotsReplyToTheChatsOwnRequestWakesIt(t *testing.T) {
	e := newMailEnv(t)
	sid := e.plainChat(t)
	id := e.askBeta(t)

	// Not verified as Beta, not a reply, and a status of its own: none wake.
	reply := func(p map[string]any) {
		raw, _ := json.Marshal(p)
		if _, rpcErr := e.srv.orchestrationSend(context.Background(), "orchestration.reply", raw); rpcErr != nil {
			t.Fatalf("reply: %+v", rpcErr)
		}
	}
	reply(map[string]any{"id": id, "body": "forged", "from": sessionMailbox(e.betaHome)})
	if _, rpcErr := e.sendMail(t, map[string]any{"to": sessionMailbox(sid), "body": "just so you know", "callerToolToken": "tt_alpha"}); rpcErr != nil {
		t.Fatalf("send: %+v", rpcErr)
	}
	// Alpha was not asked: its reply to Beta's request is not Beta's answer.
	reply(map[string]any{"id": id, "body": "me instead", "callerToolToken": "tt_alpha"})
	e.srv.orchestrationPass(context.Background())
	if len(e.sendsTo(sid)) != 0 || e.pending(sid) != 0 {
		t.Fatalf("woken by %d turns, %d pending", len(e.sendsTo(sid)), e.pending(sid))
	}
}

func TestBotRepliesNeverWakeAClosedChatAndStopAtTheCap(t *testing.T) {
	e := newMailEnv(t)
	sid := e.plainChat(t)
	e.askBeta(t)
	full := make([]int64, botMailTurnsPerHour)
	for i := range full {
		full[i] = time.Now().UnixMilli()
	}
	e.m.mu.Lock()
	e.m.sessions[sid].MailTurnTimes = full
	e.m.mu.Unlock()
	e.claude(e.betaHome, claudeInit, claudeResult("Green.", "b1"))
	waitFor(t, "the held answer", func() bool { return e.pending(sid) == 1 })
	e.srv.orchestrationPass(context.Background())
	if len(e.sendsTo(sid)) != 0 {
		t.Fatal("a chat over its cap was woken")
	}

	// The user's own message starts the count over.
	e.ownerSends(t, sid, "still here")
	if times := e.rec(sid).MailTurnTimes; len(times) != 0 {
		t.Fatalf("cap not reset: %d", len(times))
	}
	e.claude(sid, claudeInit, claudeResult("ok", "p1"))
	e.idle(t, sid)
	e.m.mu.Lock()
	e.m.sessions[sid].TabClosed = true
	e.m.mu.Unlock()
	e.srv.orchestrationPass(context.Background())
	if len(e.sendsTo(sid)) != 1 || e.pending(sid) != 0 {
		t.Fatalf("closed chat: %d turns, %d pending", len(e.sendsTo(sid)), e.pending(sid))
	}
	// The reply stays unread for the chat to check.
	out, rpcErr := e.srv.orchestrationCheck("orchestration.check", mustJSON(map[string]string{"callerToolToken": "tt_plain"}))
	if rpcErr != nil || out.(map[string]any)["count"].(int) != 1 {
		t.Fatalf("check: %v %+v", out, rpcErr)
	}
}

// A woken turn runs under the chat's stored permission mode, as its user's turns do.
func TestAWakeTurnKeepsTheChatsPermissionMode(t *testing.T) {
	for _, mode := range []string{"", string(agentwire.PermissionAsk), string(agentwire.PermissionAcceptEdits), string(agentwire.PermissionFullAccess)} {
		t.Run("mode="+mode, func(t *testing.T) {
			e := newMailEnv(t)
			sid := e.plainChat(t)
			e.m.mu.Lock()
			setSessionOption(e.m.sessions[sid], "permissionMode", mode)
			e.m.mu.Unlock()
			var mu sync.Mutex
			var ran []agentwire.Permission
			record := e.m.relaySendForTest
			e.m.relayTurnForTest = func(id string, opts agentwire.Options, turn agentwire.Turn) error {
				if id == sid {
					mu.Lock()
					ran = append(ran, opts.Permission)
					mu.Unlock()
				}
				agent := "claude"
				return record(context.Background(), id, agent, "", opts.Cwd, "", opts.Model, opts.Effort, opts.BotMode, opts.AddDirs, opts.ResumeID, turn.MessageID, turn.Text, nil)
			}
			e.ownerSends(t, sid, "ask Beta")
			e.askBeta(t)
			e.claude(sid, claudeInit, claudeResult("asked", "p1"))
			e.idle(t, sid)
			e.claude(e.betaHome, claudeInit, claudeResult("Green.", "b1"))
			waitFor(t, "the wake", func() bool { return len(e.sendsTo(sid)) == 2 })
			mu.Lock()
			defer mu.Unlock()
			if want := chatPermission(mode); len(ran) != 2 || ran[0] != want || ran[1] != want {
				t.Fatalf("turns ran with %v, stored %q", ran, mode)
			}
			if got := e.rec(sid).Options["permissionMode"]; got != mode {
				t.Fatalf("stored mode became %q", got)
			}
		})
	}
}
