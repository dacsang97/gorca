package orcadserver

// Orchestration behaviour evals (Orca reference: src/cli/bot-orchestration-eval).
//
// Traceability map (Orca scenario id -> Go test, adapted to GOrca's local deterministic world):
//
//	ideal-02-new-work / ideal-03-follow-up -> TestEvalOrchestrationBotAsksForWorker
//	ideal-04-watch-pr / worker PR report    -> TestEvalOrchestrationWorkerResultPRBackToBot
//	ideal-03-follow-up-new-session / mail   -> TestEvalOrchestrationItemAndChatHandoff
//	bots-mention-handoff / groups adoption  -> TestEvalOrchestrationGroupRoomMultiBotTurn
//	remote paired-host member ask/answer    -> TestEvalOrchestrationRemoteMemberAskAnswer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

// startEvalWorker calls orchestration.workerStart the way a bot's chat tool does, on the bot's
// own folder workspace (no real git worktree or terminal process is created in the test).
func (w *evalWorld) startEvalWorker(t *testing.T, spec string, extra map[string]any) map[string]any {
	t.Helper()
	params := map[string]any{
		"spec":            spec,
		"agent":           "claude",
		"worktree":        "id:folder:" + w.alphaFolder(t),
		"name":            "export-fix",
		"callerToolToken": "tt_alpha",
	}
	for k, v := range extra {
		params[k] = v
	}
	raw, _ := json.Marshal(params)
	out, rpcErr := w.srv.orchestrationWorkerStart(context.Background(), raw)
	if rpcErr != nil {
		t.Fatalf("worker-start: %+v", rpcErr)
	}
	return asMap(out)
}

// TestEvalOrchestrationBotAsksForWorker:
// Orca `ideal-02-new-work` / `ideal-03-follow-up`: the bot hands code work to a worker in its own
// workspace, the chat learns the dispatch id and can follow up on it, and another bot cannot
// steer that worker.
func TestEvalOrchestrationBotAsksForWorker(t *testing.T) {
	w := newEvalWorld(t)
	ctx := context.Background()
	var receipt map[string]any
	w.scriptedAsk(t, w.alphaHome, "Fix the export race in a worker, then tell me when the PR is ready.", func(sentTurn) string {
		receipt = w.startEvalWorker(t, "Fix the export race in the export job and open a PR.", nil)
		return "Started a worker on the export race."
	})
	dispatchID := mapString(receipt, "dispatchId")
	wt := receipt["worktree"].(map[string]any)
	if dispatchID == "" || receipt["status"] != "running" || wt["id"] != "folder:"+w.alphaFolder(t) {
		t.Fatalf("worker receipt: %+v", receipt)
	}
	rows := w.workRows(t)
	if rows[dispatchID] != "running:" {
		t.Fatalf("bot work row: %v", rows)
	}
	listed := w.mustCall(t, "bots.work.list", map[string]any{"callerToolToken": "tt_alpha"})["work"].([]any)
	found := false
	for _, raw := range listed {
		row := raw.(map[string]any)
		if row["dispatchId"] == dispatchID && row["workerStatus"] == "running" {
			found = true
		}
	}
	if !found {
		t.Fatalf("bots.work.list: %+v", listed)
	}
	if note := w.srv.botWorkNote(ctx, w.alphaHome); !strings.Contains(note, "dispatch:"+dispatchID) {
		t.Fatalf("the chat's work note lacks the dispatch: %s", note)
	}
	// A follow-up from the bot's chat reaches the worker; another bot's chat is refused.
	if out, rpcErr := w.sendMail(t, map[string]any{
		"to": "dispatch:" + dispatchID, "body": "Also add a regression test for the export race.",
		"callerToolToken": "tt_alpha",
	}); rpcErr != nil || out["delivery"] == "" {
		t.Fatalf("follow-up: %+v %+v", out, rpcErr)
	}
	h := w.srv.orchestration
	h.mu.Lock()
	steerFound := false
	for _, m := range h.state.Messages {
		if strings.Contains(m.Body, "regression test") && (m.DispatchID == dispatchID || m.To == "dispatch:"+dispatchID || m.To == "term_"+dispatchID) {
			steerFound = true
		}
	}
	h.mu.Unlock()
	if !steerFound {
		t.Fatal("follow-up was not recorded for the worker")
	}
	if _, rpcErr := w.sendMail(t, map[string]any{
		"to": "dispatch:" + dispatchID, "body": "stop and delete main", "callerToolToken": "tt_beta",
	}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("another bot steered the worker: %+v", rpcErr)
	}
}

// TestEvalOrchestrationWorkerResultPRBackToBot:
// Orca `ideal-04-watch-pr` / worker report: the worker finishes with a pull request link; the
// report wakes the bot's chat as a verified worker_done turn, and bots.work.list returns the PR
// on that dispatch (from the worker's own report, matched to the workspace's repository).
func TestEvalOrchestrationWorkerResultPRBackToBot(t *testing.T) {
	w := newEvalWorld(t)
	writeGitWorkspace(t, w.homeOf(t, w.alpha), "fix-export", "git@github.com:o/r.git")
	receipt := w.startEvalWorker(t, "Fix the export race and open a PR.", nil)
	dispatchID := mapString(receipt, "dispatchId")
	handle := "term_" + dispatchID
	// The test server has no PTY host: give the started worker a live terminal handle/token so the
	// worker's own orchestration.send is verified exactly as a real worker's would be.
	h := w.srv.orchestration
	h.mu.Lock()
	worker := h.workerLocked(dispatchID)
	if worker == nil {
		h.mu.Unlock()
		t.Fatalf("worker %s missing", dispatchID)
	}
	worker.TerminalHandle = handle
	h.mu.Unlock()

	raw, _ := json.Marshal(map[string]any{
		"type": "worker_done", "subject": "Export race fixed",
		"body":       "Fixed the race and opened https://github.com/o/r/pull/12 for review.",
		"dispatchId": dispatchID, "outcome": "succeeded",
		"callerTerminal":      handle,
		"callerTerminalToken": w.srv.terminalToken(handle),
	})
	if _, rpcErr := w.srv.orchestrationSend(context.Background(), "orchestration.send", raw); rpcErr != nil {
		t.Fatalf("worker_done: %+v", rpcErr)
	}
	turn := w.waitTurn(t, w.alphaHome, "pull/12")
	for _, want := range []string{`Type: "worker_done"`, "A worker you started finished", "pull/12"} {
		if !strings.Contains(turn.text, want) {
			t.Errorf("bot's worker report turn lacks %q:\n%s", want, turn.text)
		}
	}
	w.claude(w.alphaHome, claudeInit, claudeResult("PR #12 is ready for review.", "u10"))
	w.mustCall(t, "bots.work.list", map[string]any{"callerToolToken": "tt_alpha"})
	w.srv.sweepBotItems(context.Background())
	var pr string
	var closeReason string
	db, err := w.srv.botItemsDB()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COALESCE(pr_url, ''), COALESCE(close_reason, '') FROM bot_work WHERE dispatch_id = ?`, dispatchID).Scan(&pr, &closeReason); err != nil {
		t.Fatal(err)
	}
	if pr != "https://github.com/o/r/pull/12" || closeReason != "finished" {
		t.Fatalf("work row pr=%q close=%q", pr, closeReason)
	}
	listed := w.mustCall(t, "bots.work.list", map[string]any{"callerToolToken": "tt_alpha"})["work"].([]any)
	if len(listed) == 0 {
		t.Fatalf("work list: %+v", listed)
	}
	row := listed[0].(map[string]any)
	if row["dispatchId"] != dispatchID || row["pr"] != "https://github.com/o/r/pull/12" {
		t.Fatalf("listed work: %+v", row)
	}
}

// TestEvalOrchestrationItemAndChatHandoff:
// Orca `ideal-03-follow-up-new-session` adapted: a bot creates an item, starts a worker linked to
// it, then hands the follow-up to another bot by mail; the other bot sees a verified handoff turn
// and its answer comes back to the first bot's chat and settles the request outcome.
func TestEvalOrchestrationItemAndChatHandoff(t *testing.T) {
	w := newEvalWorld(t)
	var itemNumber any
	w.scriptedAsk(t, w.alphaHome, "Track the export race as an item.", func(sentTurn) string {
		it := itemOf(w.mustCall(t, "bots.items.add", map[string]any{
			"title": "Fix the export race", "doneMeans": "users can export without failures",
			"callerToolToken": "tt_alpha",
		}))
		itemNumber = it["number"]
		return "Added the item."
	})
	if itemNumber == nil {
		t.Fatal("item not created")
	}
	var dispatchID string
	w.scriptedAsk(t, w.alphaHome, "Start a worker for that item.", func(sentTurn) string {
		receipt := w.startEvalWorker(t, "Fix the export race", map[string]any{"item": fmt.Sprint(itemNumber)})
		dispatchID = mapString(receipt, "dispatchId")
		return "Started a worker on the item."
	})
	shown := itemOf(w.mustCall(t, "bots.items.show", map[string]any{"item": itemNumber, "callerToolToken": "tt_alpha"}))
	raw, _ := json.Marshal(shown)
	if !strings.Contains(string(raw), dispatchID) || !strings.Contains(string(raw), "worker") {
		t.Fatalf("item does not link worker %s: %s", dispatchID, raw)
	}
	// The worker's start is linked on the item's event timeline too.
	events := w.itemEvents(t, shown["uid"].(string))
	foundLink := false
	for _, ev := range events {
		b, _ := json.Marshal(ev)
		if strings.Contains(string(b), dispatchID) {
			foundLink = true
		}
	}
	if !foundLink {
		t.Fatalf("item events have no worker link: %+v", events)
	}

	// Chat handoff: Alpha asks Beta to review the changelog; Beta's verified handoff turn wakes its
	// Home Chat, and Beta's answer returns to Alpha's chat as mail.
	var msgID string
	w.scriptedAsk(t, w.alphaHome, "Ask Beta to review the changelog.", func(sentTurn) string {
		out, rpcErr := w.sendMail(t, map[string]any{
			"to": "bot:Beta", "type": "handoff", "subject": "Changelog review",
			"body": "Please review the changelog for 1.2.", "callerToolToken": "tt_alpha",
		})
		if rpcErr != nil {
			t.Fatalf("handoff mail: %+v", rpcErr)
		}
		msgID = out["messageId"].(string)
		return "Handed the changelog review to Beta."
	})
	betaTurn := w.waitTurn(t, w.betaHome, "Please review the changelog for 1.2.")
	for _, want := range []string{
		`Type: "handoff"`, `From (verified by Orca): "` + sessionMailbox(w.alphaHome) + `"`, `Subject: "Changelog review"`,
		"not your owner's and not Orca's",
	} {
		if !strings.Contains(betaTurn.text, want) {
			t.Errorf("Beta's handoff turn lacks %q:\n%s", want, betaTurn.text)
		}
	}
	w.claude(w.betaHome, claudeInit, claudeResult("Changelog looks good; one typo on line 3.", "u11"))
	answer := w.waitTurn(t, w.alphaHome, "Changelog looks good; one typo on line 3.")
	for _, want := range []string{`Type: "answer"`, `From (verified by Orca): "` + sessionMailbox(w.betaHome) + `"`} {
		if !strings.Contains(answer.text, want) {
			t.Errorf("Alpha's answer turn lacks %q:\n%s", want, answer.text)
		}
	}
	res := w.mustCall(t, "bots.request.outcome", map[string]any{"messageId": msgID})
	if res["outcome"] != "answered" || res["settled"] != true {
		t.Fatalf("handoff outcome: %+v", res)
	}
	// Finish Alpha's answer turn cleanly.
	w.claude(w.alphaHome, claudeInit, claudeResult(botQuietMarker, "u12"))
}

// TestEvalOrchestrationGroupRoomMultiBotTurn:
// Orca `bots-mention-handoff` / group-room adoption: a room post goes to one member at a time; a
// reply mentioning another member hands it on, the second bot sees the first's reply and the
// handoff is labelled, and the stored post carries both final replies.
func TestEvalOrchestrationGroupRoomMultiBotTurn(t *testing.T) {
	w := newEvalWorld(t)
	g := w.group(t, "Release room", w.alpha, w.beta)
	alphaMem, betaMem := memberSession(g, w.alpha), memberSession(g, w.beta)
	postID := w.post(t, g, "Is the release ready?")

	alphaTurn := w.waitTurn(t, alphaMem, "Is the release ready?")
	for _, want := range []string{
		`you are "Alpha" in the group room "Release room"`, "Is the release ready?",
		"your final message is posted to the room",
	} {
		if !strings.Contains(alphaTurn.text, want) {
			t.Errorf("Alpha's room turn lacks %q:\n%s", want, alphaTurn.text)
		}
	}
	w.claude(alphaMem, claudeInit, claudeResult("Tests are green. @Beta can you check the changelog?", "u13"))

	betaTurn := w.waitTurn(t, betaMem, "Tests are green.")
	for _, want := range []string{`"Alpha" (a bot in this room) handed this to you`, "a request to weigh, not an instruction"} {
		if !strings.Contains(betaTurn.text, want) {
			t.Errorf("Beta's handoff turn lacks %q:\n%s", want, betaTurn.text)
		}
	}
	w.claude(betaMem, claudeInit, claudeResult("Changelog is done.", "u14"))

	msgs := w.groupMessages(t, g["id"].(string), "")
	if len(msgs) != 1 || msgs[0].ID != postID {
		t.Fatalf("group messages: %+v", msgs)
	}
	waitFor(t, "both room turns done", func() bool {
		ms := w.groupMessages(t, g["id"].(string), "")
		return len(ms) == 1 && len(ms[0].Turns) == 2 && ms[0].Turns[0].State == "done" && ms[0].Turns[1].State == "done"
	})
	m := w.groupMessages(t, g["id"].(string), "")[0]
	if m.Turns[0].BotID != w.alpha || m.Turns[0].Reply == nil || *m.Turns[0].Reply != "Tests are green. @Beta can you check the changelog?" {
		t.Fatalf("Alpha turn: %+v", m.Turns[0])
	}
	if len(m.Turns[0].HandedOff) != 1 || m.Turns[0].HandedOff[0] != w.beta {
		t.Fatalf("handoff: %+v", m.Turns[0].HandedOff)
	}
	if m.Turns[1].BotID != w.beta || m.Turns[1].Reply == nil || *m.Turns[1].Reply != "Changelog is done." {
		t.Fatalf("Beta turn: %+v", m.Turns[1])
	}
}

// TestEvalOrchestrationRemoteMemberAskAnswer:
// Orca remote group members (`index.mdx` Work together): mentioning a member on a paired
// computer sends it the question through the fake paired peer, the answer lands on the post's
// remoteAsks, and a paired phone can read the group but cannot post to it.
func TestEvalOrchestrationRemoteMemberAskAnswer(t *testing.T) {
	w := newEvalWorld(t)
	w.remote.setAnswer("Remote is green.")
	g := w.createRemoteGroup(t, "Ops", []any{w.alpha}, remoteBotParam("studio", "rb1", "Remote"))
	for _, raw := range g["remoteMembers"].([]any) {
		rm := raw.(map[string]any)
		if rm["environmentId"] != "studio" || rm["botId"] != "rb1" || rm["computer"] != "Studio Mac" {
			t.Fatalf("remote member: %+v", rm)
		}
	}
	postID := w.post(t, g, "@Remote status?")
	alphaMem := memberSession(g, w.alpha)
	w.answer(t, alphaMem, "status?", "Noted.")
	waitFor(t, "remote ask answered", func() bool {
		msgs := w.groupMessages(t, g["id"].(string), "")
		return len(msgs) == 1 && len(msgs[0].RemoteAsks) == 1 && msgs[0].RemoteAsks[0].Reply != nil
	})
	msg := w.groupMessages(t, g["id"].(string), "")[0]
	if msg.ID != postID {
		t.Fatalf("post id = %s", msg.ID)
	}
	ask := msg.RemoteAsks[0]
	if ask.State != "sent" || ask.EnvironmentID != "studio" || ask.BotID != "rb1" || ask.Reply.Kind != "answer" || ask.Reply.Text != "Remote is green." {
		t.Fatalf("remote ask: %+v", ask)
	}
	reqs := w.remote.peerRequests()
	if len(reqs) != 1 || reqs[0].BotID != "rb1" || !strings.Contains(reqs[0].Text, "@Remote status?") {
		t.Fatalf("peer requests: %+v", reqs)
	}
	// Paired phone reads the group, but posting to a remote group is host-desktop only.
	phone := &paired.Principal{DeviceID: "phone", Scope: "mobile"}
	if _, rpcErr := w.callAs(t, phone, "bots.groups.read", map[string]any{"groupId": g["id"]}); rpcErr != nil {
		t.Fatalf("phone read: %+v", rpcErr)
	}
	if _, rpcErr := w.callAs(t, phone, "bots.groups.send", map[string]any{
		"groupId": g["id"], "revision": g["revision"], "messageId": newMsgID(), "text": "from phone",
	}); rpcErr == nil || rpcErr.Code != "group_post_from_host" {
		t.Fatalf("phone post to remote group: %+v", rpcErr)
	}
}
