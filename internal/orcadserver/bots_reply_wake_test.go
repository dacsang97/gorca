package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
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
	if _, rpcErr := e.srv.orchestrationSend(context.Background(), "orchestration.reply", mustJSON(map[string]any{
		"id": id, "body": "forged", "from": sessionMailbox(e.betaHome),
	})); rpcErr != nil {
		t.Fatalf("unverified reply: %+v", rpcErr)
	}
	if _, rpcErr := e.sendMail(t, map[string]any{"to": sessionMailbox(sid), "body": "just so you know", "callerToolToken": "tt_alpha"}); rpcErr != nil {
		t.Fatalf("send: %+v", rpcErr)
	}
	// Alpha was not asked: its reply to Beta's request is not Beta's answer.
	if _, rpcErr := e.srv.orchestrationSend(context.Background(), "orchestration.reply", mustJSON(map[string]any{
		"id": id, "body": "me instead", "callerToolToken": "tt_alpha",
	})); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("expected cross-chat reply to be forbidden, got %+v", rpcErr)
	}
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

// pass runs the delivery loop's work for one chat as it is now.
func (e *mailEnv) pass() { e.srv.orchestrationPass(context.Background()) }

// answered leaves Beta's answer pending for the plain chat, which is still at work: nothing
// delivers it until ended settles that turn.
func (e *mailEnv) answered(t *testing.T) (sid, reply string) {
	t.Helper()
	sid = e.plainChat(t)
	e.ownerSends(t, sid, "ask Beta")
	e.askBeta(t)
	e.claude(e.betaHome, claudeInit, claudeResult("Green.", "b1"))
	waitFor(t, "the answer", func() bool { return e.pending(sid) == 1 })
	h := e.srv.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	return sid, h.pendingMailLocked(time.Now())[sessionMailbox(sid)][0].ID
}

// ended settles the plain chat's turn and applies then before any delivery can look at the
// chat: a delivery takes the turn mutex first.
func (e *mailEnv) ended(t *testing.T, sid string, then func(rec *persistedAgentSession)) {
	t.Helper()
	mu := e.m.sessionTurnMutex(sid)
	mu.Lock()
	defer mu.Unlock()
	e.claude(sid, claudeInit, claudeResult("asked", "p1"))
	e.idle(t, sid)
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	then(e.m.sessions[sid])
}

// A request whose sender Orca did not prove gets no wake, however the bot's turn ends.
func TestAForgedRequestWakesNoChat(t *testing.T) {
	for name, end := range map[string]func(e *mailEnv, id string){
		"answered": func(e *mailEnv, id string) {
			e.srv.settleBotMail(e.betaHome, []string{id}, "answered", "Green.", false)
		},
		"could not finish": func(e *mailEnv, id string) {
			e.srv.settleBotMail(e.betaHome, []string{id}, "could_not_finish", "", false)
		},
		"reply": func(e *mailEnv, id string) {
			if _, rpcErr := e.srv.orchestrationSend(context.Background(), "orchestration.reply", mustJSON(map[string]any{"id": id, "body": "Green.", "callerToolToken": "tt_beta"})); rpcErr != nil {
				panic(rpcErr)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newMailEnv(t)
			e.m.mu.Lock()
			e.m.sessions[e.betaHome].ToolToken = "tt_beta"
			e.m.toolTokens["tt_beta"] = map[string]string{"ORCA_AGENT_SESSION_ID": e.betaHome}
			e.m.mu.Unlock()
			victim := e.plainChat(t)
			// Beta's chat has had bot mail, so a question to its mailbox is taken as Beta's.
			if _, rpcErr := e.sendMail(t, map[string]any{"to": "bot:Beta", "type": "question", "body": "Ready?", "callerToolToken": "tt_alpha"}); rpcErr != nil {
				t.Fatalf("send: %+v", rpcErr)
			}
			out, rpcErr := e.srv.orchestrationSend(context.Background(), "orchestration.ask", mustJSON(map[string]any{"to": sessionMailbox(e.betaHome), "from": sessionMailbox(victim), "question": "Green?"}))
			if rpcErr != nil {
				t.Fatalf("ask: %+v", rpcErr)
			}
			var asked struct{ MessageID string }
			_ = json.Unmarshal(mustJSON(out), &asked)
			if asked.MessageID == "" {
				t.Fatalf("receipt: %s", mustJSON(out))
			}
			end(e, asked.MessageID)
			e.pass()
			if n, p := len(e.sendsTo(victim)), e.pending(victim); n != 0 || p != 0 {
				t.Fatalf("victim: %d turns, %d pending", n, p)
			}
		})
	}
}

// A chat's own ask, proven by its tool token, gets the bot's words and is woken by them.
func TestAChatsAskIsAnsweredAndWakesIt(t *testing.T) {
	e := newMailEnv(t)
	sid := e.plainChat(t)
	if _, rpcErr := e.sendMail(t, map[string]any{"to": "bot:Beta", "type": "question", "body": "Ready?", "callerToolToken": "tt_alpha"}); rpcErr != nil {
		t.Fatalf("send: %+v", rpcErr)
	}
	if _, rpcErr := e.srv.orchestrationSend(context.Background(), "orchestration.ask", mustJSON(map[string]any{"to": sessionMailbox(e.betaHome), "question": "Green?", "callerToolToken": "tt_plain"})); rpcErr != nil {
		t.Fatalf("ask: %+v", rpcErr)
	}
	h := e.srv.orchestration
	h.mu.Lock()
	id := h.state.Messages[len(h.state.Messages)-1].ID
	h.mu.Unlock()
	e.srv.settleBotMail(e.betaHome, []string{id}, "answered", "Green since 10.", false)
	e.pass()
	waitFor(t, "the wake", func() bool { return len(e.sendsTo(sid)) == 1 })
	if got := e.sendsTo(sid)[0].text; !strings.Contains(got, "Green since 10.") {
		t.Fatalf("wake:\n%s", got)
	}
}

// A wake that cannot start is tried once, said once, and left for check.
func TestAWakeThatCannotStartIsNotTriedAgain(t *testing.T) {
	e := newMailEnv(t)
	sid, id := e.answered(t)
	e.ended(t, sid, func(rec *persistedAgentSession) { rec.Agent = "gone" })
	for range 3 {
		e.pass()
	}
	notes := 0
	for _, item := range e.rec(sid).Items {
		if strings.Contains(item.Text, "could not start a turn") {
			notes++
		}
	}
	if m := e.msg(id); notes != 1 || !m.Woken || m.Read || len(e.sendsTo(sid)) != 1 {
		t.Fatalf("notes %d, message %+v", notes, m)
	}
}

// What passes by itself is waited out without claiming; a staged switch stays the user's.
func TestAWakeWaitsOutAPromptAndAStagedSwitch(t *testing.T) {
	for name, hold := range map[string]struct {
		set, clear func(rec *persistedAgentSession)
	}{
		"open prompt": {
			func(r *persistedAgentSession) { r.PendingPrompts = map[string]*pendingPromptState{"p": {}} },
			func(r *persistedAgentSession) { r.PendingPrompts = nil },
		},
		"staged switch": {
			func(r *persistedAgentSession) { r.StagedTarget = &stagedChatTarget{Agent: "codex"} },
			func(r *persistedAgentSession) { r.StagedTarget = nil },
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newMailEnv(t)
			sid, id := e.answered(t)
			e.ended(t, sid, hold.set)
			e.pass()
			rec := e.rec(sid)
			if m := e.msg(id); m.Woken || len(e.sendsTo(sid)) != 1 || rec.Agent != "claude" {
				t.Fatalf("woke: %+v, agent %s", m, rec.Agent)
			}
			// A switch staged once the pass has looked is not committed either.
			if name == "staged switch" {
				if _, rpcErr := e.m.submitTurn(withBotTurnMail(context.Background(), []string{id}), sid, mustJSON("x"), "m1"); rpcErr == nil || e.rec(sid).Agent != "claude" || e.rec(sid).StagedTarget == nil {
					t.Fatalf("committed: %+v", rpcErr)
				}
			}
			e.m.mu.Lock()
			hold.clear(e.m.sessions[sid])
			e.m.mu.Unlock()
			e.pass()
			waitFor(t, "the wake", func() bool { return len(e.sendsTo(sid)) == 2 })
		})
	}
}

// The user's send racing a wake waits its turn in the queue.
func TestAnOwnersSendRacingAWakeIsQueued(t *testing.T) {
	e := newMailEnv(t)
	sid, id := e.answered(t)
	h := e.srv.orchestration
	e.ended(t, sid, func(*persistedAgentSession) {
		h.mu.Lock() // stalls the wake at its claim, the turn mutex held
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.srv.deliverChatReplies(context.Background(), sid, []string{id})
	}()
	mu := e.m.sessionTurnMutex(sid)
	waitFor(t, "the wake", func() bool {
		if mu.TryLock() {
			mu.Unlock()
			return false
		}
		return true
	})
	sent := make(chan *orcarpc.RPCError, 1)
	go func() {
		rec := e.rec(sid)
		_, rpcErr, _ := e.m.dispatch(context.Background(), nil, localrpc.Request{ID: "1", Method: "agentSession.send", Params: mustJSON(map[string]any{
			"envelope":  orcarpc.AgentSessionMutationEnvelope{SessionID: sid, ClientOperationID: "race", ExpectedRuntimeFence: &rec.Fence},
			"sessionId": sid, "text": "mine",
		})})
		sent <- rpcErr
	}()
	time.Sleep(100 * time.Millisecond) // the send reaches the turn mutex
	h.mu.Unlock()
	if rpcErr := <-sent; rpcErr != nil {
		t.Fatalf("send: %+v", rpcErr)
	}
	<-done
	if q := e.rec(sid).QueuedMessages; len(q) != 1 || q[0].Text != "mine" {
		t.Fatalf("queued: %+v", q)
	}
}

// Looking at a chat's folder waits on the catalog without holding every chat.
func TestAWakeReadsTheFolderOffTheSessionsLock(t *testing.T) {
	e := newMailEnv(t)
	sid, id := e.answered(t)
	st := e.srv.catalog.state
	e.ended(t, sid, func(rec *persistedAgentSession) {
		rec.WorktreeID = "folder:slow"
		st.mu.Lock() // a slow catalog
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.srv.deliverChatReplies(context.Background(), sid, []string{id})
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case <-done:
		t.Error("the wake never waited on the catalog")
	default:
	}
	free := e.m.mu.TryLock()
	if free {
		e.m.mu.Unlock()
	}
	st.mu.Unlock()
	<-done
	if !free {
		t.Fatal("every chat stalled behind the folder check")
	}
}
