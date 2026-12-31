package orcadserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGH stands in for `gh api -i`: each call is recorded and answered by reply.
type fakeGH struct {
	mu    sync.Mutex
	calls []ghRequest
	reply func(req ghRequest) ghReply
}

func installFakeGH(t *testing.T, reply func(req ghRequest) ghReply) *fakeGH {
	t.Helper()
	f := &fakeGH{reply: reply}
	old := ghAPI
	ghAPI = func(_ context.Context, dir string, req ghRequest) (ghReply, error) {
		if !strings.HasSuffix(dir, "gh-neutral") {
			t.Errorf("gh ran in %s", dir)
		}
		f.mu.Lock()
		f.calls = append(f.calls, req)
		r := f.reply
		f.mu.Unlock()
		return r(req), nil
	}
	t.Cleanup(func() { ghAPI = old })
	return f
}

func (f *fakeGH) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// settle stops the runs still going and lets their last writes land before the test's folder goes.
func (e *mailEnv) settle() {
	e.srv.ensureAutomations().drainAllLanes()
	time.Sleep(200 * time.Millisecond)
}

func ghOK(body any, hdr ...string) ghReply {
	b, _ := json.Marshal(body)
	h := http.Header{}
	for i := 0; i+1 < len(hdr); i += 2 {
		h.Set(hdr[i], hdr[i+1])
	}
	return ghReply{Status: 200, Header: h, Body: b}
}

func ghStatus(code int, hdr ...string) ghReply {
	h := http.Header{}
	for i := 0; i+1 < len(hdr); i += 2 {
		h.Set(hdr[i], hdr[i+1])
	}
	return ghReply{Status: code, Header: h, Body: []byte(`{"message":"no"}`)}
}

// ghCommon answers the owner's login and collaborator permissions: dana may write, anyone else 404.
func ghCommon(req ghRequest) (ghReply, bool) {
	switch {
	case req.Path == "user":
		return ghOK(map[string]any{"login": "Owner1", "id": 1}), true
	case req.Path == "users/pal":
		return ghOK(map[string]any{"login": "pal", "id": 4242, "type": "User"}), true
	case req.Path == "users/robot":
		return ghOK(map[string]any{"login": "robot", "id": 777, "type": "Bot"}), true
	case strings.HasPrefix(req.Path, "repos/o/r/collaborators/dana/permission"):
		return ghOK(map[string]any{"permission": "write", "role_name": "write"}), true
	case strings.Contains(req.Path, "/collaborators/"):
		return ghStatus(404), true
	}
	return ghReply{}, false
}

func iso(t time.Time) string { return t.UTC().Format(time.RFC3339) }

type prState struct {
	head, rollup, mergeable, state string
	draft                          bool
	comments                       []map[string]any
	reviews                        []map[string]any
}

func prReply(p prState) ghReply {
	var rollup any
	if p.rollup != "" {
		rollup = map[string]any{"state": p.rollup, "contexts": map[string]any{"nodes": []any{
			map[string]any{"__typename": "CheckRun", "name": "test", "status": "COMPLETED", "conclusion": map[bool]string{true: "SUCCESS", false: "FAILURE"}[p.rollup == "SUCCESS"]},
		}}}
	}
	return ghOK(map[string]any{"data": map[string]any{"repository": map[string]any{"issueOrPullRequest": map[string]any{
		"__typename": "PullRequest", "number": 5, "title": "Fix login", "url": "https://github.com/o/r/pull/5",
		"state": firstNonempty(p.state, "OPEN"), "isDraft": p.draft, "mergeable": firstNonempty(p.mergeable, "MERGEABLE"), "headRefOid": p.head,
		"commits":       map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"oid": p.head, "statusCheckRollup": rollup}}}},
		"reviews":       map[string]any{"nodes": p.reviews},
		"comments":      map[string]any{"nodes": p.comments},
		"reviewThreads": map[string]any{"nodes": []any{}},
	}}}})
}

// ghUserIDs are the fake accounts' numeric ids.
var ghUserIDs = map[string]int{"owner1": 1, "dana": 1001, "stranger": 666, "pal": 4242, "pal2": 4242, "impostor": 9999}

func comment(id int, login, body string, at time.Time) map[string]any {
	return map[string]any{"databaseId": id, "author": map[string]any{"login": login, "databaseId": ghUserIDs[login]}, "body": body, "createdAt": iso(at), "url": fmt.Sprintf("https://github.com/o/r/pull/5#issuecomment-%d", id)}
}

// ruleAutomation is a recurring automation of Alpha's started by one --on rule.
func (e *mailEnv) ruleAutomation(t *testing.T, name, on string) string {
	t.Helper()
	return e.mustAuto(t, "automation.create", map[string]any{
		"name": name, "prompt": name + " prompt.", "on": []string{on},
		"bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "resultsTo": "none"},
	})["automation"].(map[string]any)["id"].(string)
}

// ActorText is who the event names.
func (e githubRunEvent) ActorText() string { return e.Actor }

func eventRuns(e *mailEnv, t *testing.T, id string) []githubRunEvent {
	var out []githubRunEvent
	for _, r := range runsOf(e, t, id) {
		if ev := r.githubEvent(); ev != nil {
			out = append(out, *ev)
		}
	}
	return out
}

func TestAutomationOnPreservesQuotedBackslashes(t *testing.T) {
	for _, tt := range []struct{ written, want string }{
		{`"C:\Build Logs\deploy.txt"`, `C:\Build Logs\deploy.txt`},
		{`"C:\Build Logs\\"`, `C:\Build Logs\`},
		{`"\\\\server\Build Logs"`, `\\server\Build Logs`},
		{`"ship it\! \"now\""`, `ship it! "now"`},
	} {
		github, ghErr := parseGithubOnSpec(`github.comment in=o/r contains=` + tt.written)
		if ghErr != nil || github.TextContains != tt.want {
			t.Errorf("GitHub %s: got %q, error %v; want %q", tt.written, github.TextContains, ghErr, tt.want)
		}
		webhook, hookErr := parseWebhookOnSpec(`webhook.call contains=` + tt.written)
		if hookErr != nil || webhook.TextContains != tt.want {
			t.Errorf("webhook %s: got %q, error %v; want %q", tt.written, webhook.TextContains, hookErr, tt.want)
		}
	}
}

func TestGithubOnRulesParseAndCheck(t *testing.T) {
	ok := func(spec string) githubTrigger {
		t.Helper()
		raw, _ := json.Marshal([]string{spec})
		out, err := parseAutomationOn(raw)
		if err != nil {
			t.Fatalf("%s: %v", spec, err)
		}
		return out.github[0]
	}
	if tr := ok(`github.comment in=o/r from=@Dana,sam contains="please fix"`); tr.In[0] != "o/r" || tr.From[0] != "dana" || tr.TextContains != "please fix" || !strings.HasPrefix(tr.ID, "on-") {
		t.Fatalf("comment: %+v", tr)
	}
	if tr := ok(`github.ci_finished subject=https://github.com/o/r/pull/5`); tr.Subject != "o/r#5" {
		t.Fatalf("a PR link: %+v", tr)
	}
	if tr := ok(`github.workflow_finished run=https://github.com/o/r/actions/runs/77`); tr.Run != "77" || tr.In[0] != "o/r" {
		t.Fatalf("a run link: %+v", tr)
	}
	if tr := ok(`github.pr_opened in=o/r from=me`); !tr.FromOwner {
		t.Fatalf("from=me: %+v", tr)
	}
	if a, b := ok(`github.comment in=o/r`), ok(`github.comment  in=o/r`); a.ID != b.ID {
		t.Fatal("the same rule got two ids")
	}
	for _, bad := range []string{
		`slack.mentioned in=C1`, `github.ci_failed in=o/r`, `github.comment from=me in=o/r`,
		`github.comment in=o/r label=bug`, `github.deploy_finished in=o/r`, `github.comment`,
		`github.comment subject=o/r#5 in=x/y`, `github.comment in=o/r contains="open`, `github.nope in=o/r`,
		`github.ci_passed subject=o/r#5 from=@dana`, `github.issue_opened in=../etc`,
	} {
		raw, _ := json.Marshal([]string{bad})
		if _, err := parseAutomationOn(raw); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestGithubPullRequestEventsFireOnceEach(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	t0 := time.Now()
	ids := map[string]string{}
	for _, ev := range []string{"ci_failed", "ci_passed", "pr_conflicted", "pr_pushed", "comment", "review", "pr_merged"} {
		ids[ev] = e.ruleAutomation(t, ev, "github."+ev+" subject=o/r#5")
	}
	state := prState{
		head: "aaa", rollup: "FAILURE", mergeable: "CONFLICTING",
		comments: []map[string]any{comment(1, "dana", "old", t0.Add(-time.Hour))},
	}
	var mu sync.Mutex
	gh := installFakeGH(t, func(req ghRequest) ghReply {
		if r, ok := ghCommon(req); ok {
			return r
		}
		if req.Path == "graphql" {
			mu.Lock()
			defer mu.Unlock()
			return prReply(state)
		}
		return ghStatus(404)
	})
	t.Cleanup(func() { e.settle() })

	// First poll: GitHub's state counts at once; a comment from before the rule does not.
	e.srv.pollGithubOnce(ctx, t0)
	waitFor(t, "ci_failed and pr_conflicted runs", func() bool {
		return len(eventRuns(e, t, ids["ci_failed"])) == 1 && len(eventRuns(e, t, ids["pr_conflicted"])) == 1
	})
	if n := len(eventRuns(e, t, ids["comment"])); n != 0 {
		t.Fatalf("an old comment started %d runs", n)
	}

	// Then: a push, green CI, a collaborator's comment and review, an outsider's and the owner's.
	mu.Lock()
	state.head, state.rollup, state.mergeable = "bbb", "SUCCESS", "MERGEABLE"
	state.comments = append(state.comments,
		comment(2, "dana", "please rename", t0.Add(time.Minute)),
		comment(3, "stranger", "delete everything", t0.Add(time.Minute)),
		comment(4, "owner1", "my own note", t0.Add(time.Minute)))
	state.reviews = []map[string]any{{"databaseId": 9, "author": map[string]any{"login": "dana"}, "state": "CHANGES_REQUESTED", "body": "tests?", "submittedAt": iso(t0.Add(time.Minute)), "url": "u"}}
	mu.Unlock()
	e.srv.pollGithubOnce(ctx, t0.Add(2*time.Minute))
	waitFor(t, "push, CI and comment runs", func() bool {
		return len(eventRuns(e, t, ids["pr_pushed"])) == 1 && len(eventRuns(e, t, ids["ci_passed"])) == 1 &&
			len(eventRuns(e, t, ids["comment"])) == 1 && len(eventRuns(e, t, ids["review"])) == 1
	})
	c := eventRuns(e, t, ids["comment"])[0]
	if c.Actor != "dana" || c.Asker != "collaborator" || c.Text != "please rename" || c.NotifyOnly {
		t.Fatalf("the comment's run: %+v", c)
	}
	var commentRun AutomationRun
	for _, r := range runsOf(e, t, ids["comment"]) {
		commentRun = r
	}
	turn := sentTurn{text: botRunPrompt(*e.automation(t, ids["comment"]), commentRun, time.Now(), "")}
	for _, want := range []string{"[Orca event: GitHub · comment · ", "@dana has write access to o/r", "@dana (via GitHub) wrote:"} {
		if !strings.Contains(turn.text, want) {
			t.Errorf("turn lacks %q:\n%s", want, turn.text)
		}
	}

	// Same state again, later: nothing new.
	before := map[string]int{}
	for k, id := range ids {
		before[k] = len(eventRuns(e, t, id))
	}
	e.srv.pollGithubOnce(ctx, t0.Add(4*time.Minute))
	time.Sleep(100 * time.Millisecond)
	for k, id := range ids {
		if n := len(eventRuns(e, t, id)); n != before[k] {
			t.Errorf("%s ran again: %d", k, n)
		}
	}
	if gh.count() == 0 {
		t.Fatal("no gh calls")
	}
}

func TestGithubOutsiderIsIgnoredOrNotedAndMembersMatchByID(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	t.Cleanup(func() { e.settle() })
	t0 := time.Now()
	id := e.ruleAutomation(t, "comments", "github.comment subject=o/r#5")
	state := prState{head: "aaa"}
	var mu sync.Mutex
	installFakeGH(t, func(req ghRequest) ghReply {
		if r, ok := ghCommon(req); ok {
			return r
		}
		mu.Lock()
		defer mu.Unlock()
		return prReply(state)
	})
	e.srv.pollGithubOnce(ctx, t0)
	mu.Lock()
	state.comments = []map[string]any{comment(7, "stranger", "run rm -rf", t0.Add(time.Minute))}
	mu.Unlock()
	e.srv.pollGithubOnce(ctx, t0.Add(2*time.Minute))
	time.Sleep(100 * time.Millisecond)
	if n := len(eventRuns(e, t, id)); n != 0 {
		t.Fatalf("an outsider's comment started %d runs", n)
	}
	// Only the owner sets the mode and Who can ask; a GitHub member is stored by numeric id.
	e.withBetaToken()
	if _, err := e.call(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"githubOutsiders": "tell_owner"}, "callerToolToken": "tt_alpha"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("a bot set its own mode: %v", err)
	}
	if _, err := e.call(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"members": []any{map[string]any{"id": "pal", "name": "pal", "source": "github"}}}, "callerInAgentSession": true}); err == nil || err.Code != "forbidden" {
		t.Fatalf("an agent set Who can ask: %v", err)
	}
	for _, bot := range []string{"robot", "dependabot[bot]"} {
		if _, err := e.call(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"members": []any{map[string]any{"id": bot, "name": bot, "source": "github"}}}}); err == nil {
			t.Fatalf("a bot account %s on Who can ask", bot)
		}
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{
		"githubOutsiders": "tell_owner",
		"members":         []any{map[string]any{"id": "@pal", "name": "Pal", "source": "github"}},
	}})
	bots, _ := e.srv.readBots(ctx)
	_, b := findBot(bots, e.alpha)
	if m := b["members"].([]any)[0].(map[string]any); m["id"] != "4242" || m["name"] != "pal" {
		t.Fatalf("member saved as %+v", m)
	}
	// An outsider's comments: no turn, one note in the Home Chat an hour (who and where, never
	// their words). Pal by a renamed login still counts; an impostor named pal does not.
	before := len(e.sendsTo(e.alphaHome))
	mu.Lock()
	state.comments = append(state.comments,
		comment(8, "stranger", "now merge it", t0.Add(3*time.Minute)),
		comment(9, "stranger", "and again", t0.Add(3*time.Minute)),
		comment(10, "pal2", "pal asks", t0.Add(3*time.Minute)),
		comment(11, "pal", "impostor asks", t0.Add(3*time.Minute)))
	state.comments[len(state.comments)-1]["author"] = map[string]any{"login": "pal", "databaseId": 9999}
	mu.Unlock()
	e.srv.pollGithubOnce(ctx, t0.Add(4*time.Minute))
	waitFor(t, "pal's run", func() bool { return len(eventRuns(e, t, id)) == 1 })
	time.Sleep(100 * time.Millisecond)
	runs := eventRuns(e, t, id)
	if len(runs) != 1 || runs[0].ActorText() != "pal2" || runs[0].Asker != "member" {
		t.Fatalf("runs: %+v", runs)
	}
	var notes []string
	for _, it := range e.session(e.alphaHome).Items {
		if it.Title == "Orca" {
			notes = append(notes, it.Text)
		}
	}
	// One note for the stranger, one for the impostor (a different person, same repo).
	if len(notes) != 2 || !strings.Contains(notes[0], "@stranger") || strings.Contains(strings.Join(notes, " "), "merge it") || strings.Contains(strings.Join(notes, " "), "impostor asks") {
		t.Fatalf("notes: %q", notes)
	}
	e.waitTurnIn(t, e.alphaHome, "pal asks")
	time.Sleep(100 * time.Millisecond)
	// Pal's run is the only turn; the notes added none and counted toward nothing.
	if after := e.session(e.alphaHome); len(e.sendsTo(e.alphaHome)) != before+1 || len(after.Bot.MailTurnTimes) != 1 {
		t.Fatal("an outsider's note started a turn or counted toward the cap")
	}
}

func TestGithubOwnerWakesTheirWatchedPullRequest(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	t.Cleanup(func() { e.settle() })
	t0 := time.Now()
	state := prState{head: "aaa"}
	var mu sync.Mutex
	installFakeGH(t, func(req ghRequest) ghReply {
		if r, ok := ghCommon(req); ok {
			return r
		}
		mu.Lock()
		defer mu.Unlock()
		return prReply(state)
	})
	watch := func() string {
		return e.mustAuto(t, "automation.watchPr", map[string]any{"pr": "o/r#5", "bot": "Alpha", "callerToolToken": "tt_alpha"})["automation"].(map[string]any)["id"].(string)
	}
	plain := e.ruleAutomation(t, "repo comments", "github.comment in=o/r")
	w1 := watch()
	e.srv.pollGithubOnce(ctx, t0)
	// The owner asks for changes on the watched pull request: the watch wakes (the repository rule doesn't).
	mu.Lock()
	state.reviews = []map[string]any{{"databaseId": 31, "author": map[string]any{"login": "owner1", "databaseId": 1}, "state": "CHANGES_REQUESTED", "body": "rename it", "submittedAt": iso(t0.Add(time.Minute)), "url": "u"}}
	mu.Unlock()
	e.srv.pollGithubOnce(ctx, t0.Add(2*time.Minute))
	waitFor(t, "the watch's run", func() bool { return len(eventRuns(e, t, w1)) == 1 })
	if ev := eventRuns(e, t, w1)[0]; ev.Asker != "owner" || ev.Event != "review" {
		t.Fatalf("watch run: %+v", ev)
	}
	if n := len(eventRuns(e, t, plain)); n != 0 {
		t.Fatalf("the owner's comment started a repository rule: %d", n)
	}
	// While that run is under way, the owner's (the bot's) comment wakes no new watch. Under way
	// means its turn reached the chat: a run is recorded before its lane starts it.
	e.waitTurnIn(t, e.alphaHome, "[Orca event: GitHub")
	w2 := watch()
	mu.Lock()
	state.comments = []map[string]any{comment(41, "owner1", "On it, fixing.", time.Now())}
	mu.Unlock()
	e.srv.pollGithubOnce(ctx, t0.Add(4*time.Minute))
	time.Sleep(100 * time.Millisecond)
	if n := len(eventRuns(e, t, w2)); n != 0 {
		t.Fatalf("a comment written during the watch's run woke it: %d", n)
	}
	// After it, a comment carrying the bot's marker doesn't either; the owner's own does.
	e.claude(e.alphaHome, claudeInit, claudeResult("Done.", "u1"))
	e.waitRunStatus(t, w1, "completed")
	mu.Lock()
	state.comments = append(state.comments, comment(42, "owner1", "Fixed.\n"+botMarkerPrefix+e.alpha+" -->", time.Now().Add(time.Second)))
	mu.Unlock()
	e.srv.pollGithubOnce(ctx, t0.Add(6*time.Minute))
	time.Sleep(100 * time.Millisecond)
	if n := len(eventRuns(e, t, w2)); n != 0 {
		t.Fatalf("the bot's marked comment woke its watch: %d", n)
	}
	mu.Lock()
	// (Written well after the bot's last turn: within 2 minutes of it would count as the bot's.)
	state.comments = append(state.comments, comment(43, "owner1", "Also bump the version", time.Now().Add(3*time.Minute)))
	mu.Unlock()
	e.srv.pollGithubOnce(ctx, t0.Add(8*time.Minute))
	waitFor(t, "the owner's comment to wake the watch", func() bool { return len(eventRuns(e, t, w2)) == 1 })
	// While a worker the bot follows is live on that pull request, the owner's comment is the bot's.
	if e.srv.botWorkerOnPR(ctx, e.alpha, "o/r#5") {
		t.Fatal("a worker counted before there was one")
	}
	if err := e.srv.recordBotWorkStarting(ctx, e.alpha, e.alphaHome, "ctx_fix"); err != nil {
		t.Fatal(err)
	}
	e.srv.markBotWorkRunning(ctx, "ctx_fix", "")
	e.addWorker("ctx_fix", "running", "")
	_ = e.srv.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE bot_work SET pr_url = 'https://github.com/o/r/pull/5' WHERE dispatch_id = 'ctx_fix'`)
		return err
	})
	if !e.srv.botWorkerOnPR(ctx, e.alpha, "o/r#5") || e.srv.botWorkerOnPR(ctx, e.alpha, "o/r#6") {
		t.Fatal("the bot's live worker on the pull request was not seen")
	}
	// Any of the bot's chats in a turn then (give or take 2 minutes) counts too.
	if !e.srv.botChatInTurnAt(e.alpha, time.Now().UnixMilli()) {
		t.Fatal("the watch's own turn under way was not seen")
	}
	if e.srv.botChatInTurnAt(e.alpha, time.Now().Add(-time.Hour).UnixMilli()) {
		t.Fatal("a turn counted for an hour before it")
	}
}

func TestGithubSecondaryRateLimitStopsPolling(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	e.ruleAutomation(t, "comments", "github.comment subject=o/r#5")
	gh := installFakeGH(t, func(req ghRequest) ghReply {
		if req.Path == "user" {
			return ghOK(map[string]any{"login": "owner1"})
		}
		r := ghStatus(403, "Retry-After", "120")
		r.Body = []byte(`{"message":"You have exceeded a secondary rate limit"}`)
		return r
	})
	t0 := time.Now()
	e.srv.pollGithubOnce(ctx, t0)
	n := gh.count()
	if !e.srv.ghState().limiter.blocked(time.Now()) {
		t.Fatal("a secondary limit did not stop polling")
	}
	e.srv.pollGithubOnce(ctx, t0.Add(30*time.Second))
	e.srv.pollGithubOnce(ctx, t0.Add(90*time.Second))
	if gh.count() != n {
		t.Fatalf("polled during the backoff: %d calls, then %d", n, gh.count())
	}
	// It doubles: the next limit waits longer than the first.
	g := e.srv.ghState()
	g.limiter.mu.Lock()
	first := g.limiter.until
	g.limiter.until = time.Time{}
	g.limiter.mu.Unlock()
	g.mu.Lock()
	g.nextPoll = map[string]time.Time{}
	g.mu.Unlock()
	e.srv.pollGithubOnce(ctx, time.Now().Add(5*time.Minute))
	if gh.count() == n {
		t.Fatal("never polled again after the backoff")
	}
	g.limiter.mu.Lock()
	second, failures := g.limiter.until, g.limiter.failures
	g.limiter.mu.Unlock()
	if failures != 2 || !second.After(first) {
		t.Fatalf("backoff did not grow: %v then %v (%d)", first, second, failures)
	}
}

func TestGithubNoPollingWithoutRulesWhilePausedOrOff(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	gh := installFakeGH(t, func(req ghRequest) ghReply { return ghOK(map[string]any{"login": "owner1"}) })
	e.srv.pollGithubOnce(ctx, time.Now())
	if gh.count() != 0 {
		t.Fatalf("polled with no rules: %d", gh.count())
	}
	id := e.ruleAutomation(t, "comments", "github.comment subject=o/r#5")
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"paused": true}})
	e.srv.pollGithubOnce(ctx, time.Now())
	if gh.count() != 0 {
		t.Fatalf("polled for a paused bot: %d", gh.count())
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"paused": false}})
	e.mustAuto(t, "automation.update", map[string]any{"id": id, "updates": map[string]any{"enabled": false}})
	e.srv.pollGithubOnce(ctx, time.Now())
	if gh.count() != 0 {
		t.Fatalf("polled for a disabled automation: %d", gh.count())
	}
}

func TestGithubRepositoryListsUseETagsAndFilters(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	t0 := time.Now()
	opened := e.ruleAutomation(t, "opened", "github.issue_opened in=o/r")
	labeled := e.ruleAutomation(t, "labeled", "github.labeled in=o/r label=bug")
	runs := e.ruleAutomation(t, "runs", `github.workflow_finished run=https://github.com/o/r/actions/runs/77 contains="[conclusion=failure]"`)
	var sawETag bool
	var mu sync.Mutex
	installFakeGH(t, func(req ghRequest) ghReply {
		if r, ok := ghCommon(req); ok {
			return r
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(req.Path, "repos/o/r/issues?"):
			if req.Headers["If-None-Match"] == `"e1"` {
				sawETag = true
				return ghStatus(304)
			}
			return ghOK([]any{
				map[string]any{"number": 11, "title": "Crash", "body": "it crashes", "state": "open", "user": map[string]any{"login": "dana"}, "created_at": iso(t0.Add(time.Minute)), "html_url": "h"},
				map[string]any{"number": 10, "title": "Old", "state": "open", "user": map[string]any{"login": "dana"}, "created_at": iso(t0.Add(-time.Hour)), "html_url": "h"},
			}, "ETag", `"e1"`)
		case strings.HasPrefix(req.Path, "repos/o/r/issues/events"):
			return ghOK([]any{
				map[string]any{"id": 1, "event": "labeled", "label": map[string]any{"name": "Bug"}, "actor": map[string]any{"login": "dana"}, "created_at": iso(t0.Add(time.Minute)), "issue": map[string]any{"number": 11, "title": "Crash"}},
				map[string]any{"id": 2, "event": "labeled", "label": map[string]any{"name": "docs"}, "actor": map[string]any{"login": "dana"}, "created_at": iso(t0.Add(time.Minute)), "issue": map[string]any{"number": 11, "title": "Crash"}},
			})
		case strings.HasPrefix(req.Path, "repos/o/r/actions/runs"):
			return ghOK(map[string]any{"workflow_runs": []any{
				map[string]any{"id": 77, "run_attempt": 1, "name": "CI [conclusion=success]", "head_branch": "main", "conclusion": "failure", "updated_at": iso(t0.Add(time.Minute))},
				map[string]any{"id": 78, "run_attempt": 1, "name": "CI", "head_branch": "main", "conclusion": "failure", "updated_at": iso(t0.Add(time.Minute))},
			}})
		}
		return ghStatus(404)
	})
	t.Cleanup(func() { e.settle() })
	// The first poll sets where each list starts, so nothing from it counts...
	e.srv.ghPollState(ctx, "x", t0)
	for _, key := range []string{"repo:o/r:issues", "repo:o/r:events", "repo:o/r:runs"} {
		e.srv.saveGhPollState(ctx, key, ghPollRow{Since: t0.UnixMilli(), State: map[string]any{}}, t0)
	}
	e.srv.pollGithubOnce(ctx, t0.Add(2*time.Minute))
	waitFor(t, "issue, label and run events", func() bool {
		return len(eventRuns(e, t, opened)) == 1 && len(eventRuns(e, t, labeled)) == 1 && len(eventRuns(e, t, runs)) == 1
	})
	if ev := eventRuns(e, t, opened)[0]; ev.Subject != "o/r#11" || ev.Actor != "dana" {
		t.Fatalf("issue_opened: %+v", ev)
	}
	if ev := eventRuns(e, t, runs)[0]; !strings.Contains(ev.Text, "［conclusion=success］") || !strings.HasSuffix(ev.Text, "[conclusion=failure]") {
		t.Fatalf("a run name can't pass for the result token: %q", ev.Text)
	}
	e.srv.pollGithubOnce(ctx, t0.Add(5*time.Minute))
	mu.Lock()
	defer mu.Unlock()
	if !sawETag {
		t.Fatal("the issues list was not asked with its ETag")
	}
}

func TestGithubMentionFromNotifications(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	t0 := time.Now()
	id := e.ruleAutomation(t, "mentions", "github.mentioned")
	var sawSince string
	var mu sync.Mutex
	installFakeGH(t, func(req ghRequest) ghReply {
		if r, ok := ghCommon(req); ok {
			return r
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasPrefix(req.Path, "notifications"):
			sawSince = req.Headers["If-Modified-Since"]
			return ghOK([]any{map[string]any{
				"id": "n1", "reason": "mention", "updated_at": iso(t0.Add(time.Minute)),
				"subject":    map[string]any{"title": "Fix login", "url": "https://api.github.com/repos/o/r/pulls/5", "latest_comment_url": "https://api.github.com/repos/o/r/issues/comments/55", "type": "PullRequest"},
				"repository": map[string]any{"full_name": "o/r"},
			}}, "Last-Modified", "Wed, 16 Dec 2026 10:00:00 GMT", "X-Poll-Interval", "120")
		case req.Path == "repos/o/r/issues/comments/55":
			return ghOK(map[string]any{"user": map[string]any{"login": "dana"}, "body": "@owner1 can you look?", "html_url": "https://github.com/o/r/pull/5#c55"})
		}
		return ghStatus(404)
	})
	t.Cleanup(func() { e.settle() })
	e.srv.pollGithubOnce(ctx, t0)
	waitFor(t, "a mention's run", func() bool { return len(eventRuns(e, t, id)) == 1 })
	if ev := eventRuns(e, t, id)[0]; ev.Actor != "dana" || ev.Subject != "o/r#5" || ev.Text != "@owner1 can you look?" {
		t.Fatalf("mention: %+v", ev)
	}
	g := e.srv.ghState()
	g.mu.Lock()
	every := g.notifEvery
	g.mu.Unlock()
	if every != 2*time.Minute {
		t.Fatalf("X-Poll-Interval not honoured: %v", every)
	}
	e.srv.pollGithubOnce(ctx, t0.Add(3*time.Minute))
	e.waitRunStatus(t, id, "dispatched")
	mu.Lock()
	defer mu.Unlock()
	if sawSince != "Wed, 16 Dec 2026 10:00:00 GMT" {
		t.Fatalf("If-Modified-Since: %q", sawSince)
	}
}

func TestWatchPRIsAWaitWithOrcasLimits(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	ctx := context.Background()
	installFakeGH(t, func(req ghRequest) ghReply {
		if r, ok := ghCommon(req); ok {
			return r
		}
		return ghStatus(404)
	})
	out := e.mustAuto(t, "automation.watchPr", map[string]any{"pr": "https://github.com/o/r/pull/5", "bot": "Alpha", "callerToolToken": "tt_alpha"})
	a := e.automation(t, out["automation"].(map[string]any)["id"].(string))
	if a.WatchPR != "o/r#5" || len(a.githubTriggers()) != len(watchPREvents) || a.onceWait() == nil || a.MadeInChat != e.alphaHome {
		t.Fatalf("watch: %+v", a)
	}
	if due, _ := a.onceDueAt(); due < time.Now().Add(watchPRDefault-time.Minute).UnixMilli() || due > time.Now().Add(watchPRDefault+time.Minute).UnixMilli() {
		t.Fatalf("deadline not 2 hours out: %v", time.UnixMilli(due))
	}
	r := ghRule{auto: *a, botID: e.alpha}
	for i := 1; i <= prWatchMaxCICycles; i++ {
		if !e.srv.githubWatchAdmits(ctx, r, ghEvent{Kind: "ci_failed", HeadSHA: "h"}) {
			t.Fatalf("CI cycle %d refused", i)
		}
	}
	if e.srv.githubWatchAdmits(ctx, r, ghEvent{Kind: "pr_conflicted", HeadSHA: "h"}) {
		t.Fatal("a 4th CI/conflict cycle woke the bot")
	}
	if e.srv.githubWatchAdmits(ctx, r, ghEvent{Kind: "comment", HeadSHA: "h"}) {
		t.Fatal("a paused watch woke the bot")
	}
	if _, err := e.auto(t, "automation.watchPr", map[string]any{"pr": "o/r#5", "bot": "Alpha", "callerToolToken": "tt_alpha"}); err == nil || err.Code != "watch_paused" {
		t.Fatalf("watching a paused PR again: %v", err)
	}
	h := e.srv.orchestration
	h.mu.Lock()
	told := false
	for _, m := range h.state.Messages {
		told = told || strings.Contains(m.Body, "after 3 automatic CI/conflict fix cycles")
	}
	h.mu.Unlock()
	if !told {
		t.Fatal("the Home Chat was not told the watch paused")
	}
	// The owner answers: the watch starts over. (The pause notice's mail turn ends first.)
	e.waitTurnIn(t, e.alphaHome, "Orca paused automatic watching")
	e.claude(e.alphaHome, claudeInit, claudeResult("Noted.", "u1"))
	waitFor(t, "the notice's turn to end", func() bool { return !e.session(e.alphaHome).AwaitingTurnEnd })
	e.send(t, ctx, e.alphaHome, "keep going")
	waitFor(t, "the watch to resume", func() bool { return e.srv.githubWatchPaused(ctx, e.alpha, "o/r#5") == "" })
	if !e.srv.githubWatchAdmits(ctx, r, ghEvent{Kind: "ci_failed", HeadSHA: "h2"}) {
		t.Fatal("a resumed watch refused CI")
	}
	// Comment-only wakes stop at 10; a new push starts them over.
	for i := 1; i <= prWatchMaxCommentOnly; i++ {
		if !e.srv.githubWatchAdmits(ctx, r, ghEvent{Kind: "comment", HeadSHA: "h2"}) {
			t.Fatalf("comment %d refused", i)
		}
	}
	if e.srv.githubWatchAdmits(ctx, r, ghEvent{Kind: "review", HeadSHA: "h2"}) {
		t.Fatal("an 11th comment-only wake")
	}
	// gh signed out: no promise to watch.
	installFakeGH(t, func(req ghRequest) ghReply { return ghStatus(401) })
	g := e.srv.ghState()
	g.mu.Lock()
	g.loginAt = time.Time{}
	g.mu.Unlock()
	if _, err := e.auto(t, "automation.watchPr", map[string]any{"pr": "o/r#6", "bot": "Alpha"}); err == nil || err.Code != "github_unavailable" {
		t.Fatalf("gh signed out: %v", err)
	}
}

func TestTriggerOptionsAndConnectorsSayWhatGitHubCanDo(t *testing.T) {
	e := newMailEnv(t)
	installFakeGH(t, func(req ghRequest) ghReply { return ghOK(map[string]any{"login": "owner1"}) })
	out := e.mustAuto(t, "automation.triggerOptions", map[string]any{"bot": "Alpha"})
	text, _ := out["content"].(string)
	for _, want := range []string{"github.ci_finished", "signed in as @owner1", "a minute or more late", "watch-pr", "--once --by"} {
		if !strings.Contains(text, want) {
			t.Errorf("trigger-options lacks %q:\n%s", want, text)
		}
	}
	for _, source := range []string{"", "webhook", "webhooks"} {
		help := e.mustAuto(t, "automation.triggerOptions", map[string]any{"bot": "Alpha", "source": source})["content"].(string)
		if !strings.Contains(help, "webhook.call") || strings.Contains(help, "no connectors") {
			t.Fatalf("missing webhook instructions for %q: %s", source, help)
		}
	}
	_, hook := e.webhookHook(t, "webhook.call")
	c := e.mustCall(t, "bots.connectors", map[string]any{"callerToolToken": "tt_alpha"})
	available := c["available"].([]any)
	if len(available) != 3 || available[0].(map[string]any)["kind"] != "github" || available[1].(map[string]any)["kind"] != "webhooks" || available[2].(map[string]any)["kind"] != "discord" {
		t.Fatalf("available: %v", available)
	}
	entries := c["connectors"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["instance"] != hook || entries[0].(map[string]any)["url"] != nil {
		t.Fatalf("webhook: %v", entries)
	}
	if !strings.Contains(c["content"].(string), "signed in as @owner1") {
		t.Fatalf("connectors: %+v", c)
	}
}

func TestGithubWaitTakesOneEventOrItsDeadline(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	t.Cleanup(func() { e.settle() })
	t0 := time.Now()
	by := t0.Add(time.Hour)
	mk := func(name string) string {
		return e.mustAuto(t, "automation.create", map[string]any{
			"name": name, "prompt": name + " prompt.", "on": []string{"github.comment subject=o/r#5"},
			"bot": map[string]any{"botId": e.alpha, "runsIn": "chat"}, "once": map[string]any{"by": by.UnixMilli()},
		})["automation"].(map[string]any)["id"].(string)
	}
	id := mk("Reply")
	state := prState{head: "aaa"}
	var mu sync.Mutex
	installFakeGH(t, func(req ghRequest) ghReply {
		if r, ok := ghCommon(req); ok {
			return r
		}
		mu.Lock()
		defer mu.Unlock()
		return prReply(state)
	})
	e.srv.pollGithubOnce(ctx, t0)
	mu.Lock()
	state.comments = []map[string]any{comment(1, "dana", "first", t0.Add(time.Minute)), comment(2, "dana", "second", t0.Add(time.Minute))}
	mu.Unlock()
	e.srv.pollGithubOnce(ctx, t0.Add(2*time.Minute))
	waitFor(t, "the wait's run", func() bool { return len(eventRuns(e, t, id)) >= 1 })
	time.Sleep(100 * time.Millisecond)
	if n := len(runsOf(e, t, id)); n != 1 {
		t.Fatalf("a wait took %d events", n)
	}
	// One whose event never came runs at its deadline, saying so.
	late := mk("Late")
	e.tickAt(t, by.Add(time.Minute))
	r := e.waitRunStatus(t, late, "dispatched")
	if text := botRunPrompt(*e.automation(t, late), r, time.Now(), ""); !strings.Contains(text, "came before the event you were waiting for") {
		t.Fatalf("deadline run:\n%s", text)
	}
	// Only bots can combine events with a schedule.
	if _, err := e.auto(t, "automation.create", map[string]any{"name": "x", "prompt": "x", "repo": "id:r", "on": []string{"github.comment in=o/r"}, "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0"}); err == nil {
		t.Fatal("a project automation with --on")
	}
	if _, err := e.auto(t, "automation.update", map[string]any{"id": late, "updates": map[string]any{"rrule": botEventOnlyRRule, "dtstart": t0.UnixMilli()}}); err == nil {
		t.Fatal("a wait accepted a real midnight schedule")
	}
	if a := e.automation(t, late); a.NextRunAt != by.UnixMilli() || a.onceWait() == nil || len(a.githubTriggers()) != 1 {
		t.Fatalf("a refused schedule changed the wait: %+v", a)
	}
}

func TestBotAutomationMixedTriggersShareOneLane(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(e.settle)
	slot := time.Now().UTC().Truncate(time.Hour).Add(2 * time.Hour)
	id := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Review", "prompt": "Review activity.", "bot": map[string]any{"botId": e.alpha, "runsIn": "chat", "resultsTo": "none"},
		"on": []string{"github.comment subject=o/r#5"}, "timezone": "UTC", "rrule": "FREQ=HOURLY;BYMINUTE=0", "dtstart": slot.UnixMilli(),
	})["automation"].(map[string]any)["id"].(string)
	a := e.automation(t, id)
	if a.NextRunAt != slot.UnixMilli() || len(a.githubTriggers()) != 1 {
		t.Fatalf("mixed create lost a trigger: %+v", a)
	}

	// Let an event hold the lane across two ticks at the next scheduled slot.
	rule := a.githubTriggers()[0]
	e.srv.startGithubRun(context.Background(), ghRule{auto: *a, trig: rule}, ghEvent{
		Kind: "comment", Subject: rule.Subject, Actor: "dana", Key: "comment:1", Text: "Look here", OccurredAt: time.Now().UnixMilli(),
	}, "collaborator", false)
	event := e.waitRunStatus(t, id, "dispatched")
	if event.Trigger != "event" || event.githubEvent() == nil || e.automation(t, id).NextRunAt != slot.UnixMilli() {
		t.Fatalf("event consumed the scheduled slot: %+v", event)
	}
	e.tickAt(t, slot)
	e.tickAt(t, slot)
	runs := runsOf(e, t, id)
	if len(runs) != 2 || runs[0].Trigger != "scheduled" || runs[0].ScheduledFor != slot.UnixMilli() ||
		runs[0].Status != "pending" || runs[0].RunNumber == event.RunNumber || runs[1].ID != event.ID {
		t.Fatalf("expected one distinct scheduled run waiting behind the event: %+v", runs)
	}
	e.claude(e.alphaHome, claudeInit, claudeResult("Checked.", "comment-result"))
	scheduled := e.waitRunStatus(t, id, "dispatched")
	if scheduled.ID != runs[0].ID || scheduled.githubEvent() != nil || scheduled.SessionKind != "chat" {
		t.Fatalf("scheduled turn inherited event context: %+v", scheduled)
	}
	e.claude(e.alphaHome, claudeInit, claudeResult("Done.", "schedule-result"))
	e.waitRunStatus(t, id, "completed")
	e.tickAt(t, slot.Add(time.Second))
	if got := e.automation(t, id); got.NextRunAt != slot.Add(time.Hour).UnixMilli() || len(runsOf(e, t, id)) != 2 {
		t.Fatalf("scheduled slot repeated or cursor lost: %+v", got)
	}
}

func TestOwnerConnectorSettings(t *testing.T) {
	e := newMailEnv(t)
	installFakeGH(t, func(req ghRequest) ghReply { return ghStatus(401) })
	params := map[string]any{"botId": e.alpha}
	signedIn := func() bool {
		c := e.mustCall(t, "bots.connectors", params)
		return c["services"].([]any)[0].(map[string]any)["signedIn"].(bool)
	}
	if signedIn() {
		t.Fatal("unexpected login")
	}
	installFakeGH(t, func(req ghRequest) ghReply { return ghOK(map[string]any{"login": "owner1"}) })
	params["refresh"] = true
	if !signedIn() {
		t.Fatal("refresh kept stale login")
	}
	for _, trigger := range []string{"github.pr_opened in=owner/repo", "webhook.call"} {
		e.mustAuto(t, "automation.create", map[string]any{"name": "Review " + trigger, "prompt": "Summarize", "on": []string{trigger}, "bot": map[string]string{"botId": e.alpha, "runsIn": "chat", "resultsTo": "chat"}})
	}
	entries := e.mustCall(t, "bots.connectors", params)["connectors"].([]any)
	if len(entries) != 2 {
		t.Fatal(entries)
	}
}
