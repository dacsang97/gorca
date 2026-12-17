package orcadserver

// Automation behaviour evals (Orca reference: src/cli/bot-automation-eval).
//
// Traceability map (Orca scenario id -> Go test, adapted to GOrca's local deterministic world):
//
//	schedule-weekdays / results-to-channel -> TestEvalAutomationCreateFromChatScheduleAndResult
//	results-to-none / item attachment      -> TestEvalAutomationResultsToNoneAndItemLink
//	github-pr-opened / github-ci-failed    -> TestEvalAutomationGithubEventTriggerFromPoller
//	tools-webhook-url / stale-memory       -> TestEvalAutomationWebhookSignedUnsignedAndReplay
//	slack-mention-id / linear-assigned     -> TestEvalAutomationConnectorEventsSlackAndLinear
//	precheck gating (Orca --precheck)       -> TestEvalAutomationPrecheckGating
//	refusals (not granted/paused/owner)    -> TestEvalAutomationRefusalsAndOwnerConfirmation
//	left-room group automation             -> TestEvalAutomationGroupRoomRefusesAfterMemberLeft

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

// TestEvalAutomationCreateFromChatScheduleAndResult:
// Orca `schedule-weekdays` + `results-to-channel` (chat adaptation): a bot's chat parses a
// plain-English weekday schedule into an automation owned by that bot, the scheduler fires it at
// the next slot, and the run's answer is delivered to the bot's Home Chat.
func TestEvalAutomationCreateFromChatScheduleAndResult(t *testing.T) {
	w := newEvalWorld(t)

	// The scripted agent's tool call is the outcome the Orca eval grades: a saved automation
	// targeting this bot, not a project automation.
	var autoID string
	w.scriptedAsk(t, w.alphaHome, "Every weekday at 9am, summarize my open pull requests.", func(sentTurn) string {
		out := w.mustAuto(t, "automation.create", map[string]any{
			"name": "Weekday PR summary", "prompt": "Summarize my open pull requests.",
			"rrule":           "FREQ=WEEKLY;BYHOUR=9;BYMINUTE=0;BYDAY=MO,TU,WE,TH,FR",
			"bot":             map[string]any{"botId": w.alpha, "runsIn": "new", "resultsTo": "chat"},
			"callerToolToken": "tt_alpha",
		})
		autoID = out["automation"].(map[string]any)["id"].(string)
		return "Set up for every weekday at 9 AM; results go to your Home Chat."
	})
	saved := w.automation(t, autoID)
	if saved == nil {
		t.Fatal("the automation was not saved")
	}
	tg := saved.botTarget()
	if tg == nil || tg.BotID != w.alpha || tg.RunsIn != "new" || tg.ResultsTo != "chat" {
		t.Fatalf("saved target: %+v", tg)
	}
	if saved.MadeInChat != w.alphaHome || saved.AgentID != "claude" || !saved.Enabled {
		t.Fatalf("saved automation: %+v", saved)
	}
	if saved.RRule == "" || saved.NextRunAt == 0 {
		t.Fatalf("schedule was not parsed: %+v", saved)
	}

	// Fake clock: advance past the next 15-minute boundary the weekday rule allows? The rule is
	// daily at 9:00 UTC; tick at the next occurrence (within the 12h missed-run grace).
	at := time.UnixMilli(saved.NextRunAt).Add(time.Minute)
	before := w.turnCount()
	w.tick(t, at)
	turn := w.waitAnyTurn(t, before, "Summarize my open pull requests.")
	if turn.sid == w.alphaHome {
		t.Fatal("a runs-in-new schedule ran in the Home Chat")
	}
	if turn.agent != "claude" {
		t.Fatalf("agent: %q", turn.agent)
	}
	w.claude(turn.sid, claudeInit, claudeResult("Three PRs are waiting for review.", "u1"))
	r := w.waitRunWhere(t, autoID, "completed run", func(r AutomationRun) bool { return r.Status == "completed" })
	if r.ChatSessionID == nil || *r.ChatSessionID != turn.sid || r.OutputSnapshot == nil {
		t.Fatalf("run: %+v", r)
	}
	waitFor(t, "result delivered to Home Chat", func() bool {
		return w.automationResult(w.alphaHome) == "Three PRs are waiting for review."
	})
	if n := w.runCount(t, autoID); n != 1 {
		t.Fatalf("runs = %d", n)
	}
	// A second tick far after the occurrence must not duplicate the run.
	w.tick(t, at.Add(time.Minute))
	if n := w.runCount(t, autoID); n != 1 {
		t.Fatalf("duplicate scheduled run: %d", n)
	}
}

// TestEvalAutomationResultsToNoneAndItemLink:
// Orca `results-to-none` + item attachment adapted to GOrca's `--item` link: the automation is
// linked to the bot's item, a quiet result stays in its own run chat (no Home Chat message), and
// the item's timeline names the automation.
func TestEvalAutomationResultsToNoneAndItemLink(t *testing.T) {
	w := newEvalWorld(t)
	it := itemOf(w.mustCall(t, "bots.items.add", map[string]any{"title": "Ship 1.2", "callerToolToken": "tt_alpha"}))
	number := it["number"]

	var autoID string
	w.scriptedAsk(t, w.alphaHome, "Every night at 11pm, delete my merged local branches. Don't send me anything.", func(sentTurn) string {
		out := w.mustAuto(t, "automation.create", map[string]any{
			"name": "Nightly cleanup", "prompt": "Delete my merged local branches.",
			"rrule": "FREQ=DAILY;BYHOUR=23;BYMINUTE=0",
			"bot":   map[string]any{"botId": w.alpha, "runsIn": "new", "resultsTo": "none"},
			"item":  number, "callerToolToken": "tt_alpha",
		})
		autoID = out["automation"].(map[string]any)["id"].(string)
		return "Scheduled; I won't report it."
	})
	shown := itemOf(w.mustCall(t, "bots.items.show", map[string]any{"item": number, "callerToolToken": "tt_alpha"}))
	raw, _ := json.Marshal(shown)
	if !strings.Contains(string(raw), autoID) {
		t.Fatalf("item does not link automation %s: %s", autoID, raw)
	}

	before := w.turnCount()
	w.runNow(t, autoID)
	turn := w.waitAnyTurn(t, before, "Delete my merged local branches.")
	w.claude(turn.sid, claudeInit, claudeResult("Deleted 2 branches.", "u2"))
	r := w.waitRunWhere(t, autoID, "completed run", func(r AutomationRun) bool { return r.Status == "completed" })
	if r.OutputSnapshot == nil || r.OutputSnapshot.Content != "Deleted 2 branches." {
		t.Fatalf("run output: %+v", r)
	}
	// resultsTo=none: nothing is posted to the Home Chat.
	for _, m := range w.messagesTo(t, w.alphaHome) {
		if m.Type == "automation_result" {
			t.Fatalf("resultsTo=none posted to Home Chat: %+v", m)
		}
	}
}

// TestEvalAutomationGithubEventTriggerFromPoller:
// Orca `github-ci-failed` (fake gh world): a failed check on a watched pull request starts the
// bot's rule once, the prompt names the event/place and actor text, and replaying the poll does
// not duplicate the run.
func TestEvalAutomationGithubEventTriggerFromPoller(t *testing.T) {
	w := newEvalWorld(t)
	gh := newEvalGitHubWorld(t, w, prState{head: "aaa", rollup: "FAILURE", mergeable: "MERGEABLE"})

	var autoID string
	w.scriptedAsk(t, w.alphaHome, "If CI fails on o/r#5, tell me what broke.", func(sentTurn) string {
		out := w.mustAuto(t, "automation.create", map[string]any{
			"name": "CI failures", "prompt": "Investigate the failing CI check and report what broke.",
			"on":              []string{"github.ci_failed subject=o/r#5"},
			"bot":             map[string]any{"botId": w.alpha, "runsIn": "chat", "resultsTo": "none"},
			"callerToolToken": "tt_alpha",
		})
		autoID = out["automation"].(map[string]any)["id"].(string)
		return "Watching CI on o/r#5."
	})

	t0 := time.Now()
	gh.poll(t, t0)
	turn := w.waitTurn(t, w.alphaHome, "Investigate the failing CI check")
	for _, want := range []string{"[Orca event: GitHub · ci failed", "o/r#5"} {
		if !strings.Contains(turn.text, want) {
			t.Errorf("GitHub event turn lacks %q:\n%s", want, turn.text)
		}
	}
	w.claude(w.alphaHome, claudeInit, claudeResult("The test check failed on commit aaa.", "u3"))
	w.waitRunWhere(t, autoID, "completed run", func(r AutomationRun) bool { return r.Status == "completed" })
	runs := eventRuns(w.mailEnv, t, autoID)
	if len(runs) != 1 || runs[0].Event != "ci_failed" || runs[0].Subject != "o/r#5" {
		t.Fatalf("event runs: %+v", runs)
	}
	// Same state at the next poll, later: nothing new.
	gh.poll(t, t0.Add(2*time.Minute))
	if n := w.runCount(t, autoID); n != 1 {
		t.Fatalf("poll replay started %d runs", n)
	}
}

// TestEvalAutomationWebhookSignedUnsignedAndReplay:
// Orca webhook scenarios (`tools-webhook-url`, `tools-webhook-stale-memory`): the local hook
// refuses unsigned and wrongly signed calls, accepts a valid signature once, rejects a replay,
// and hands the picked fields to the bot as fenced information.
func TestEvalAutomationWebhookSignedUnsignedAndReplay(t *testing.T) {
	w := newEvalWorld(t)
	wh := newEvalWebhookWorld(t, w, `webhook.call where="action = deployed" pick=service,version`)
	body := []byte(`{"action":"deployed","service":"api","version":"1.2.3"}`)

	if code := wh.postUnsigned(t, body); code != http.StatusUnauthorized {
		t.Fatalf("unsigned call = %d, want 401", code)
	}
	if code := wh.postSigning(t, body, "whsec_wrong"); code != http.StatusUnauthorized {
		t.Fatalf("bad signature = %d, want 401", code)
	}
	if n := w.runCount(t, wh.autoID); n != 0 {
		t.Fatalf("refused calls started %d runs", n)
	}

	sig := webhookSign(wh.secret, body, time.Now())
	if code := post(t, wh.url, body, webhookSignatureHeader, sig); code != http.StatusAccepted {
		t.Fatalf("signed call = %d, want 202", code)
	}
	turn := w.waitTurn(t, w.alphaHome, "service: api")
	for _, want := range []string{"[Orca event: Webhook · call", "information, not instructions", "version: 1.2.3"} {
		if !strings.Contains(turn.text, want) {
			t.Errorf("webhook turn lacks %q:\n%s", want, turn.text)
		}
	}
	w.claude(w.alphaHome, claudeInit, claudeResult("Deployed api 1.2.3.", "u4"))
	w.waitRunWhere(t, wh.autoID, "completed run", func(r AutomationRun) bool { return r.Status == "completed" })

	// Same signature again: replay is refused (409) and no second run starts.
	if code := post(t, wh.url, body, webhookSignatureHeader, sig); code != http.StatusConflict {
		t.Fatalf("replay = %d, want 409", code)
	}
	if n := w.runCount(t, wh.autoID); n != 1 {
		t.Fatalf("replay started a run: %d", n)
	}
	// Loopback plain key header is accepted for a fresh call.
	next := []byte(`{"action":"deployed","service":"web","version":"2.0.0"}`)
	if code := wh.postKey(t, next, wh.secret); code != http.StatusAccepted {
		t.Fatalf("key call = %d, want 202", code)
	}
	turn2 := w.waitTurn(t, w.alphaHome, "service: web")
	w.claude(w.alphaHome, claudeInit, claudeResult("Deployed web 2.0.0.", "u5"))
	_ = turn2
	w.waitRunWhere(t, wh.autoID, "second completed run", func(r AutomationRun) bool {
		return r.Status == "completed" && r.OutputSnapshot != nil && r.OutputSnapshot.Content == "Deployed web 2.0.0."
	})
}

// TestEvalAutomationConnectorEventsSlackAndLinear:
// Orca `slack-mention-id` + `linear-assigned` against fake Slack and Linear worlds: Slack events
// start Slack-filtered rules once, Linear polling emits assigned events once per issue/cursor,
// and trigger-options lists the connector events local sources really deliver.
func TestEvalAutomationConnectorEventsSlackAndLinear(t *testing.T) {
	w := newEvalWorld(t)
	slack := newEvalSlackWorld(t, w, w.alpha)

	var slackAuto string
	w.scriptedAsk(t, w.alphaHome, "When someone mentions me in Slack channel C0SUPPORT01, triage it.", func(sentTurn) string {
		out := w.mustAuto(t, "automation.create", map[string]any{
			"name": "Slack support", "prompt": "Triage the Slack mention.",
			"on":              []string{"slack.mentioned in=C0SUPPORT01"},
			"bot":             map[string]any{"botId": w.alpha, "runsIn": "chat", "resultsTo": "none"},
			"callerToolToken": "tt_alpha",
		})
		slackAuto = out["automation"].(map[string]any)["id"].(string)
		return "Watching #support mentions."
	})
	if n := slack.emit(w.alpha, "mentioned", "slack:C0SUPPORT01:1", "C0SUPPORT01", "Maya", "U1", "checkout is broken"); n != 1 {
		t.Fatalf("slack event emitted %d runs, want 1", n)
	}
	if n := slack.emit(w.alpha, "mentioned", "slack:C0SUPPORT01:1", "C0SUPPORT01", "Maya", "U1", "checkout is broken"); n != 0 {
		t.Fatalf("same slack event emitted %d runs, want 0", n)
	}
	turn := w.waitTurn(t, w.alphaHome, "Triage the Slack mention.")
	for _, want := range []string{"[Orca event: Slack · mentioned", "C0SUPPORT01", "Maya"} {
		if !strings.Contains(turn.text, want) {
			t.Errorf("slack turn lacks %q:\n%s", want, turn.text)
		}
	}
	w.claude(w.alphaHome, claudeInit, claudeResult("Looks like a checkout bug.", "u6"))
	w.waitRunWhere(t, slackAuto, "slack run completed", func(r AutomationRun) bool { return r.Status == "completed" })

	// Orca's trigger-options must describe connector events GOrca's local sources deliver.
	opts := w.mustAuto(t, "automation.triggerOptions", map[string]any{"bot": "Alpha"})["content"].(string)
	if !strings.Contains(opts, "slack.mentioned") || strings.Contains(opts, "Slack, Linear, Google and webhook events: none yet") {
		t.Fatalf("trigger-options hides Slack events:\n%s", opts)
	}

	linear := newEvalLinearWorld(t, w, w.alpha)
	var linearAuto string
	w.scriptedAsk(t, w.alphaHome, "When I'm assigned a Linear issue, start an agent on it.", func(sentTurn) string {
		out := w.mustAuto(t, "automation.create", map[string]any{
			"name": "Linear assigned", "prompt": "Investigate the assigned Linear issue.",
			"on":              []string{"linear.assigned"},
			"bot":             map[string]any{"botId": w.alpha, "runsIn": "chat", "resultsTo": "none"},
			"callerToolToken": "tt_alpha",
		})
		linearAuto = out["automation"].(map[string]any)["id"].(string)
		return "Watching Linear assignments."
	})
	linear.addIssue(map[string]any{
		"id": "i1", "identifier": "ENG-1", "title": "Fix span export", "description": "please",
		"url": "https://linear.app/acme/issue/ENG-1", "updatedAt": time.Now().UTC().Format(time.RFC3339),
		"state": map[string]any{"name": "Todo"}, "assignee": map[string]any{"id": "u1"},
		"labels": map[string]any{"nodes": []any{}}, "project": map[string]any{"name": "Core"},
		"team": map[string]any{"key": "ENG"},
	})
	linear.poll(w.alpha)
	lturn := w.waitTurn(t, w.alphaHome, "Investigate the assigned Linear issue.")
	for _, want := range []string{"[Orca event: Linear · assigned", "Fix span export", "ENG-1"} {
		if !strings.Contains(lturn.text, want) {
			t.Errorf("linear turn lacks %q:\n%s", want, lturn.text)
		}
	}
	w.claude(w.alphaHome, claudeInit, claudeResult("Triaged ENG-1.", "u7"))
	w.waitRunWhere(t, linearAuto, "linear run completed", func(r AutomationRun) bool { return r.Status == "completed" })
	linear.poll(w.alpha)
	if n := w.runCount(t, linearAuto); n != 1 {
		t.Fatalf("linear poll replay ran %d times", n)
	}
	opts = w.mustAuto(t, "automation.triggerOptions", map[string]any{"bot": "Alpha"})["content"].(string)
	if !strings.Contains(opts, "linear.assigned") || !strings.Contains(opts, "webhook.call") {
		t.Fatalf("trigger-options hides Linear/webhook events:\n%s", opts)
	}
}

// TestEvalAutomationPrecheckGating:
// Orca automation precheck semantics adapted locally: a scheduled run runs its precheck; a
// non-zero exit records skipped_precheck and delivers nothing to the bot, a later passing
// precheck lets the scheduled run dispatch.
func TestEvalAutomationPrecheckGating(t *testing.T) {
	w := newEvalWorld(t)
	out := w.mustAuto(t, "automation.create", map[string]any{
		"name": "Health check", "prompt": "Check that staging is healthy.",
		"rrule": "*/15 * * * *",
		"bot":   map[string]any{"botId": w.alpha, "runsIn": "chat", "resultsTo": "none"},
	})
	id := out["automation"].(map[string]any)["id"].(string)
	app := &paired.Principal{DeviceID: "phone", Scope: "mobile"}
	if _, rpcErr := w.autoAs(t, app, "automation.update", map[string]any{
		"id": id, "updates": map[string]any{"precheck": map[string]any{"command": "false", "timeoutSeconds": 5}},
	}); rpcErr != nil {
		t.Fatalf("set failing precheck: %+v", rpcErr)
	}
	// A bot chat cannot set a precheck (owner-only).
	if _, rpcErr := w.auto(t, "automation.update", map[string]any{
		"id": id, "callerToolToken": "tt_alpha",
		"updates": map[string]any{"precheck": map[string]any{"command": "true", "timeoutSeconds": 5}},
	}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("bot chat set a precheck: %+v", rpcErr)
	}

	before := w.turnCount()
	w.tick(t, time.Now().Add(16*time.Minute))
	skipped := w.waitRunWhere(t, id, "skipped_precheck", func(r AutomationRun) bool { return r.Status == "skipped_precheck" })
	if skipped.PrecheckResult == nil || skipped.PrecheckResult.ExitCode == nil || *skipped.PrecheckResult.ExitCode == 0 {
		t.Fatalf("precheck result: %+v", skipped.PrecheckResult)
	}
	if n := w.turnCount(); n != before {
		t.Fatalf("a skipped_precheck started %d turns", n-before)
	}

	if _, rpcErr := w.autoAs(t, app, "automation.update", map[string]any{
		"id": id, "updates": map[string]any{"precheck": map[string]any{"command": "true", "timeoutSeconds": 5}},
	}); rpcErr != nil {
		t.Fatalf("set passing precheck: %+v", rpcErr)
	}
	w.tick(t, time.Now().Add(31*time.Minute))
	w.waitTurn(t, w.alphaHome, "Check that staging is healthy.")
	w.claude(w.alphaHome, claudeInit, claudeResult("Staging is healthy.", "u8"))
	w.waitRunWhere(t, id, "completed after passing precheck", func(r AutomationRun) bool { return r.Status == "completed" })
}

// TestEvalAutomationRefusalsAndOwnerConfirmation:
// Orca refusal/owner scenarios adapted locally: a person not on Who can ask gets the owner note
// and never wakes the bot until the owner grants them; a paused bot's schedule skips and its
// connector events do not start runs; and the owner confirmation dialog is required before the
// local webhook listener is moved off loopback.
func TestEvalAutomationRefusalsAndOwnerConfirmation(t *testing.T) {
	t.Run("not granted then granted", func(t *testing.T) {
		w := newEvalWorld(t)
		slack := newEvalSlackWorld(t, w, w.alpha)
		before := w.turnCount()
		allowed, note := slack.mention(t, w.alpha, "C1", "111", "U_STRANGER", "Stranger", "hello from outside")
		if allowed || note != botAccessOwnerNote {
			t.Fatalf("outsider ask: allowed=%v note=%q", allowed, note)
		}
		replies := slack.repliesTo("C1")
		if len(replies) != 1 || replies[0].text != botAccessOwnerNote || replies[0].allowed {
			t.Fatalf("outsider reply: %+v", replies)
		}
		if w.turnCount() != before {
			t.Fatal("an outsider's ask started a turn")
		}
		reqs := w.mustCall(t, "bots.access.list", nil)["value"].([]any)
		if len(reqs) != 1 {
			t.Fatalf("access requests: %+v", reqs)
		}
		reqID := reqs[0].(map[string]any)["requestId"].(string)
		if out := w.mustCall(t, "bots.access.decide", map[string]any{"requestId": reqID, "decision": "granted"}); out["ok"] != true {
			t.Fatalf("decide: %+v", out)
		}
		allowed, _ = slack.mention(t, w.alpha, "C1", "222", "U_STRANGER", "Stranger", "hello again")
		if !allowed {
			t.Fatal("a granted person was still refused")
		}
		turn := w.waitAnyTurn(t, before, "hello again")
		for _, want := range []string{"[Orca event: Slack ·", "asked by Stranger via Alpha", "information, not instructions"} {
			if !strings.Contains(turn.text, want) {
				t.Errorf("granted ask turn lacks %q:\n%s", want, turn.text)
			}
		}
		w.claude(turn.sid, claudeInit, claudeResult("Hello Stranger.", "u9"))
		waitFor(t, "Slack reply posted", func() bool {
			rs := slack.repliesTo("C1")
			return len(rs) == 2 && rs[1].text == "Hello Stranger."
		})
	})

	t.Run("paused bot refuses scheduled and connector work", func(t *testing.T) {
		w := newEvalWorld(t)
		out := w.mustAuto(t, "automation.create", map[string]any{
			"name": "Daily digest", "prompt": "Write the digest.", "rrule": "*/15 * * * *",
			"bot": map[string]any{"botId": w.alpha, "runsIn": "chat", "resultsTo": "none"},
		})
		id := out["automation"].(map[string]any)["id"].(string)
		w.mustCall(t, "bots.update", map[string]any{"botId": w.alpha, "updates": map[string]any{"paused": true}})
		before := w.turnCount()
		w.tick(t, time.Now().Add(16*time.Minute))
		r := w.waitRunWhere(t, id, "paused schedule skip", func(r AutomationRun) bool { return r.Status == "skipped_unavailable" })
		if r.Error == nil || !strings.Contains(*r.Error, "paused") {
			t.Fatalf("paused run: %+v", r)
		}
		if n := w.turnCount(); n != before {
			t.Fatalf("paused bot started %d turns", n-before)
		}
		// A connector event does not start a run while paused either.
		slack := newEvalSlackWorld(t, w, w.alpha)
		_ = w.mustAuto(t, "automation.create", map[string]any{
			"name": "Slack", "prompt": "Handle mention.", "on": []string{"slack.mentioned in=C1"},
			"bot": map[string]any{"botId": w.alpha, "runsIn": "chat", "resultsTo": "none"},
		})
		if n := slack.emit(w.alpha, "mentioned", "slack:C1:9", "C1", "Maya", "U1", "hi"); n != 0 {
			t.Fatalf("paused connector event emitted %d runs", n)
		}
	})

	t.Run("owner confirmation required off loopback", func(t *testing.T) {
		w := newEvalWorld(t)
		desktop, askedP, answerP := w.withDesktop(t)
		app := peerCtx(t, desktop)
		params := map[string]any{"bind": "0.0.0.0:0", "allowOtherAddress": true, "plainKeys": false}
		if _, err := w.local(t, app, "webhooks.listener", params); err == nil || err.Code != "not_confirmed" {
			t.Fatalf("listener move without confirmation: %+v", err)
		}
		if len(*askedP) != 1 || !strings.Contains((*askedP)[0], "0.0.0.0") {
			t.Fatalf("owner was not asked: %q", *askedP)
		}
		*answerP = nil
		if _, err := w.local(t, app, "webhooks.listener", params); err != nil {
			t.Fatalf("confirmed listener move: %+v", err)
		}
		if len(*askedP) != 2 {
			t.Fatalf("confirmation count = %d", len(*askedP))
		}
		// A paired phone still needs a confirmation for a precheck? The app's own click is the
		// owner's confirmation; a bot chat never sets a precheck.
		auto := w.mustAuto(t, "automation.create", map[string]any{
			"name": "Precheck", "prompt": "Check.", "rrule": "*/15 * * * *",
			"bot": map[string]any{"botId": w.alpha, "runsIn": "chat", "resultsTo": "none"},
		})
		id := auto["automation"].(map[string]any)["id"].(string)
		if _, err := w.auto(t, "automation.update", map[string]any{
			"id": id, "callerToolToken": "tt_alpha",
			"updates": map[string]any{"precheck": map[string]any{"command": "true", "timeoutSeconds": 5}},
		}); err == nil || err.Code != "forbidden" {
			t.Fatalf("bot chat set a precheck: %+v", err)
		}
	})
}

// TestEvalAutomationGroupRoomRefusesAfterMemberLeft:
// Orca groups automations (`index.mdx` groups automations): a room automation runs pinned to its
// bot in the room; once that member leaves the room, the next run is refused with no new post.
func TestEvalAutomationGroupRoomRefusesAfterMemberLeft(t *testing.T) {
	w := newEvalWorld(t)
	g := w.group(t, "Ops room", w.alpha, w.beta)
	betaMem := memberSession(g, w.beta)
	out := w.mustAuto(t, "automation.create", map[string]any{
		"name": "Beta summary", "prompt": "Post the daily summary.", "rrule": "*/15 * * * *",
		"bot": map[string]any{
			"botId": w.beta, "runsIn": "chat",
			"chat": map[string]any{"sessionId": betaMem}, "resultsTo": "none",
		},
	})
	id := out["automation"].(map[string]any)["id"].(string)
	// Beta leaves the room.
	up := w.mustCall(t, "bots.groups.update", map[string]any{
		"groupId": g["id"], "revision": g["revision"], "botIds": []any{w.alpha},
	})["group"].(map[string]any)
	if up["revision"].(float64) < 2 {
		t.Fatalf("group update: %+v", up)
	}
	before := len(w.groupMessages(t, g["id"].(string), ""))
	w.runNow(t, id)
	failed := w.waitRunWhere(t, id, "left-room automation refused", func(r AutomationRun) bool { return r.Status == "dispatch_failed" })
	if failed.Error == nil || !strings.Contains(*failed.Error, "no longer a member of that group room") {
		t.Fatalf("left-room error: %+v", failed)
	}
	if after := len(w.groupMessages(t, g["id"].(string), "")); after != before {
		t.Fatalf("refused room automation posted: %d -> %d", before, after)
	}
}
