package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestRemoteGroupValidationAndPostingMatrix(t *testing.T) {
	v := newRemoteVenue(t)
	t.Cleanup(func() { v.settle() })
	e := v.mailEnv
	// Unpaired host refuses remote members.
	if _, rpcErr := e.call(t, "bots.groups.create", map[string]any{
		"name": "Unpaired", "botIds": []any{e.alpha},
		"remoteBots": []any{remoteBotParam("nope", "rb1", "Remote")},
	}); rpcErr == nil || rpcErr.Code != "bots_host_unpaired" {
		t.Fatalf("unpaired remote host: %v", rpcErr)
	}
	// Old peer gets the update message.
	v.mu.Lock()
	v.infoErr = &orcarpc.RPCError{Code: "method_not_found", Message: "Unknown method"}
	v.mu.Unlock()
	if _, rpcErr := e.call(t, "bots.groups.create", map[string]any{
		"name": "Old", "botIds": []any{e.alpha},
		"remoteBots": []any{remoteBotParam("studio", "rb1", "Remote")},
	}); rpcErr == nil || rpcErr.Code != "bots_host_update_required" || !strings.Contains(rpcErr.Message, "Update the paired computer") {
		t.Fatalf("old peer remote group: %v", rpcErr)
	}
	v.mu.Lock()
	v.infoErr = nil
	v.mu.Unlock()
	// Duplicate name with a local member is refused.
	if _, rpcErr := e.call(t, "bots.groups.create", map[string]any{
		"name": "Dup", "botIds": []any{e.alpha},
		"remoteBots": []any{remoteBotParam("studio", "rb1", "ALPHA")},
	}); rpcErr == nil || rpcErr.Code != "invalid_argument" || !strings.Contains(rpcErr.Message, "different names") {
		t.Fatalf("duplicate remote name: %v", rpcErr)
	}
	g := e.createRemoteGroup(t, "Ops", []any{e.alpha}, remoteBotParam("studio", "rb1", "Remote"))
	// A paired window/phone cannot edit remote membership or post to a group with remote members.
	mobile := &paired.Principal{DeviceID: "phone", Scope: "mobile"}
	if _, rpcErr := e.callAs(t, mobile, "bots.groups.update", map[string]any{
		"groupId": g["id"], "revision": g["revision"], "botIds": []any{e.alpha},
		"remoteBots": []any{remoteBotParam("studio", "rb1", "Remote")},
	}); rpcErr == nil || rpcErr.Code != "group_remote_roster_local" {
		t.Fatalf("phone remote roster: %v", rpcErr)
	}
	if _, rpcErr := e.callAs(t, mobile, "bots.groups.send", map[string]any{
		"groupId": g["id"], "revision": g["revision"], "messageId": newMsgID(), "text": "hi",
	}); rpcErr == nil || rpcErr.Code != "group_post_from_host" {
		t.Fatalf("phone post to remote group: %v", rpcErr)
	}
	// Phones can read the group.
	if _, rpcErr := e.callAs(t, mobile, "bots.groups.list", map[string]any{}); rpcErr != nil {
		t.Fatalf("phone list: %v", rpcErr)
	}
	if _, rpcErr := e.callAs(t, mobile, "bots.groups.read", map[string]any{"groupId": g["id"]}); rpcErr != nil {
		t.Fatalf("phone read: %v", rpcErr)
	}
	// A paired desktop with host access is also read-only in a group with remote members.
	peer := &paired.Principal{DeviceID: "desk", Scope: "runtime", Grants: []string{BotHostAccessGrant}}
	if _, rpcErr := e.callAs(t, peer, "bots.groups.send", map[string]any{
		"groupId": g["id"], "revision": g["revision"], "messageId": newMsgID(), "text": "hi",
	}); rpcErr == nil || rpcErr.Code != "group_post_from_host" {
		t.Fatalf("paired desktop post to remote group: %v", rpcErr)
	}
	// The hosting window posts, and the remote bot's answer lands under the post.
	postID := e.post(t, g, "@Remote ping")
	v.setAnswer("pong")
	e.answer(t, memberSession(g, e.alpha), "ping", "ok")
	waitFor(t, "remote answer under post", func() bool {
		msgs := e.groupMessages(t, g["id"].(string), "")
		return len(msgs) == 1 && len(msgs[0].RemoteAsks) == 1 && msgs[0].RemoteAsks[0].Reply != nil
	})
	msg := e.groupMessages(t, g["id"].(string), "")[0]
	if msg.ID != postID {
		t.Fatalf("post id: %s", msg.ID)
	}
	ask := msg.RemoteAsks[0]
	if ask.State != "sent" || ask.EnvironmentID != "studio" || ask.BotID != "rb1" || ask.Reply.Kind != "answer" || ask.Reply.Text != "pong" {
		t.Fatalf("remote ask answer: %+v", ask)
	}
	reqs := v.peerRequests()
	if len(reqs) != 1 || reqs[0].BotID != "rb1" || reqs[0].ChatSessionID != "remote-home" || !strings.Contains(reqs[0].Text, "@Remote ping") {
		t.Fatalf("peer requests: %+v", reqs)
	}
	// Images are stripped from the remote member's question body and never forwarded.
	body := remoteQuestionBody("Ops", botGroupRemoteMember{Name: "Remote"}, "see ![shot](file:///tmp/secret.png) here", 2, "")
	if strings.Contains(body, "secret.png") || strings.Contains(body, "![") || !strings.Contains(body, "2 image(s)") {
		t.Fatalf("remote question body leaked images:\n%s", body)
	}
	rawAsk, _ := json.Marshal(ask)
	if strings.Contains(string(rawAsk), "image") && strings.Contains(string(rawAsk), "secret.png") {
		t.Fatalf("remote ask carries image data: %s", rawAsk)
	}
	// Editing the roster with an empty remoteBots clears remote members.
	upd := e.mustCall(t, "bots.groups.update", map[string]any{
		"groupId": g["id"], "revision": g["revision"], "botIds": []any{e.alpha}, "remoteBots": []any{},
	})["group"].(map[string]any)
	if rm, _ := upd["remoteMembers"].([]any); len(rm) != 0 {
		t.Fatalf("remote roster not cleared: %v", upd)
	}
}

func TestRemoteGroupStopMarksAsksStoppedWithoutStoppingRemoteWork(t *testing.T) {
	v := newRemoteVenue(t)
	t.Cleanup(func() { v.settle() })
	e := v.mailEnv
	g := e.createRemoteGroup(t, "Ops", []any{e.alpha}, remoteBotParam("studio", "rb1", "Remote"))
	v.setBlock(true)
	v.setAnswer("late answer")
	e.post(t, g, "@Remote slow work")
	select {
	case <-v.blockedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("remote ask never reached the fake paired host")
	}
	// The local bot's turn is running; stopping the room marks the ask stopped and stops local work.
	out := e.mustCall(t, "bots.groups.stop", map[string]any{"groupId": g["id"]})
	if out["remoteStopped"].(float64) != 1 {
		t.Fatalf("stop result: %v", out)
	}
	waitFor(t, "remote ask marked stopped", func() bool {
		msgs := e.groupMessages(t, g["id"].(string), "")
		return len(msgs) == 1 && len(msgs[0].RemoteAsks) == 1 && msgs[0].RemoteAsks[0].Stopped
	})
	// Let the remote computer finish: its late answer still attaches; no cancellation was sent.
	v.setBlock(false)
	waitFor(t, "late remote answer stored", func() bool {
		msgs := e.groupMessages(t, g["id"].(string), "")
		return len(msgs) == 1 && msgs[0].RemoteAsks[0].Reply != nil
	})
	msg := e.groupMessages(t, g["id"].(string), "")[0]
	if msg.RemoteAsks[0].Reply.Text != "late answer" || !msg.RemoteAsks[0].Stopped {
		t.Fatalf("late answer after stop: %+v", msg.RemoteAsks[0])
	}
	if reqs := v.peerRequests(); len(reqs) != 1 {
		t.Fatalf("stop sent remote work: %+v", reqs)
	}
}

func TestGroupAutomationRunsInRoomAndRefusesAfterMemberLeft(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	g := e.group(t, "Ops room", e.alpha, e.beta)
	alphaMem, betaMem := memberSession(g, e.alpha), memberSession(g, e.beta)
	mk := func(botID, sid, name string) string {
		out := e.mustAuto(t, "automation.create", map[string]any{
			"name": name, "prompt": "Post the daily summary.", "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
			"bot": map[string]any{"botId": botID, "runsIn": "chat", "chat": map[string]any{"sessionId": sid}, "resultsTo": "none"},
		})
		return out["automation"].(map[string]any)["id"].(string)
	}
	alphaAuto := mk(e.alpha, alphaMem, "Daily summary")
	betaAuto := mk(e.beta, betaMem, "Beta summary")

	e.runNow(t, alphaAuto)
	e.waitTurnIn(t, alphaMem, "Post the daily summary.")
	e.waitRunStatus(t, alphaAuto, "dispatched")
	waitFor(t, "automation post in the room", func() bool {
		msgs := e.groupMessages(t, g["id"].(string), "")
		return len(msgs) == 1 && msgs[0].AutomationRunID != ""
	})
	post := e.groupMessages(t, g["id"].(string), "")[0]
	if post.Author.Kind != "owner" || !strings.Contains(post.Text, "Post the daily summary.") || post.ResponderBotIDs[0] != e.alpha {
		t.Fatalf("automation post: %+v", post)
	}
	e.claude(alphaMem, claudeInit, claudeResult("Daily summary ready. @Beta please check.", "u1"))
	turn := e.waitTurnIn(t, betaMem, "Daily summary ready.")
	e.claude(betaMem, claudeInit, claudeResult("Checked.", "u2"))
	e.waitRunStatus(t, alphaAuto, "completed")
	waitFor(t, "both room turns done", func() bool {
		msgs := e.groupMessages(t, g["id"].(string), "")
		return len(msgs) == 1 && len(msgs[0].Turns) == 2 && msgs[0].Turns[0].State == "done" && msgs[0].Turns[1].State == "done"
	})
	if !strings.Contains(turn.text, "Daily summary ready.") {
		t.Fatalf("beta handoff did not see alpha's room reply:\n%s", turn.text)
	}
	post = e.groupMessages(t, g["id"].(string), "")[0]
	if post.Turns[0].BotID != e.alpha || *post.Turns[0].Reply == "" || post.Turns[1].BotID != e.beta || *post.Turns[1].Reply != "Checked." {
		t.Fatalf("room turns: %+v", post.Turns)
	}

	// Beta leaves the room: its group automation refuses to run and posts nothing.
	before := len(e.groupMessages(t, g["id"].(string), ""))
	up := e.mustCall(t, "bots.groups.update", map[string]any{"groupId": g["id"], "revision": g["revision"], "botIds": []any{e.alpha}})["group"].(map[string]any)
	if up["revision"].(float64) < 2 {
		t.Fatalf("update: %v", up)
	}
	e.runNow(t, betaAuto)
	var failed AutomationRun
	waitFor(t, "left-room automation fails", func() bool {
		_, runs := e.savedAutomations(t)
		for _, r := range runs {
			if r.AutomationID == betaAuto && r.Status == "dispatch_failed" {
				failed = r
				return true
			}
		}
		return false
	})
	if failed.Error == nil || !strings.Contains(*failed.Error, "no longer a member of that group room") {
		t.Fatalf("left-room error: %+v", failed)
	}
	if after := len(e.groupMessages(t, g["id"].(string), "")); after != before {
		t.Fatalf("refused automation posted to the room: %d -> %d", before, after)
	}
}

func TestBotsRemoteAskAnswersOnThisComputer(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	// A paired desktop with the host grant may ask this computer's bot (the permission boundary
	// itself is covered in TestBotsPairedScopeAndHostAccessGate).
	raw, _ := json.Marshal(map[string]any{
		"requestId": "ask_1", "botId": e.alpha, "chatSessionId": e.alphaHome, "text": "What is the status?",
	})
	type result struct {
		out map[string]any
		err *orcarpc.RPCError
	}
	done := make(chan result, 1)
	go func() {
		out, rpcErr, _ := e.srv.dispatchBotsDomain(context.Background(), localrpc.Request{Method: "bots.remote.ask", Params: raw})
		done <- result{out: asMap(out), err: rpcErr}
	}()
	e.waitTurnIn(t, e.alphaHome, "What is the status?")
	e.claude(e.alphaHome, claudeInit, claudeResult("All green.", "r1"))
	r := <-done
	if r.err != nil {
		t.Fatalf("bots.remote.ask: %+v", r.err)
	}
	if r.out["requestId"] != "ask_1" || r.out["reply"] != "All green." {
		t.Fatalf("remote ask reply: %v", r.out)
	}
	// Unknown bot is refused with bot_not_found.
	if _, rpcErr := e.call(t, "bots.remote.ask", map[string]any{"requestId": "ask_2", "botId": "nope", "text": "hi"}); rpcErr == nil || rpcErr.Code != "bot_not_found" {
		t.Fatalf("unknown bot ask: %v", rpcErr)
	}
}
