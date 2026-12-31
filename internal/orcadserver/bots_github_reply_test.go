package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestGithubAutomationReviewReplyUsesOriginalThread(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	now := time.Now()
	// The original comment is no longer in comments(last: 5). The new comment
	// links elsewhere; neither it nor the link is the destination for a reply.
	latest := comment(99, "dana", "See https://github.com/other/repo/pull/2", now.Add(-time.Minute))
	latest["url"] = "https://github.com/other/repo/pull/2#discussion_r99"
	thread := map[string]any{
		"root":     map[string]any{"nodes": []any{map[string]any{"databaseId": 7}}},
		"comments": map[string]any{"nodes": []any{latest}},
	}
	item := map[string]any{"__typename": "PullRequest", "number": 5, "state": "OPEN", "reviewThreads": map[string]any{"nodes": []any{thread}}}
	gh := installFakeGH(t, func(req ghRequest) ghReply {
		if r, ok := ghCommon(req); ok {
			return r
		}
		if req.Path == "graphql" {
			return ghOK(map[string]any{"data": map[string]any{"repository": map[string]any{"issueOrPullRequest": item}}})
		}
		if req.PostJSON != nil {
			return ghStatus(201)
		}
		return ghStatus(404)
	})
	t.Cleanup(e.settle)
	out := e.mustAuto(t, "automation.create", map[string]any{
		"name": "Review reply", "prompt": "Explain the fix.", "on": []string{"github.review_comment subject=o/r#5"},
		"bot": map[string]any{"botId": e.alpha, "runsIn": "new", "resultsTo": "thread"},
	})
	id := out["automation"].(map[string]any)["id"].(string)
	e.srv.saveGhPollState(ctx, "pr:o/r#5", ghPollRow{Since: now.Add(-time.Hour).UnixMilli()}, now)
	e.srv.pollGithubOnce(ctx, now)
	var sid string
	waitFor(t, "review turn", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, send := range e.sends {
			if strings.Contains(send.text, "Explain the fix.") {
				sid = send.sid
				return true
			}
		}
		return false
	})
	e.waitRunStatus(t, id, "dispatched")
	e.claude(sid, claudeInit, claudeResult("Fixed in the latest commit.", "u1"))
	e.waitRunStatus(t, id, "completed")
	waitFor(t, "GitHub reply", func() bool {
		gh.mu.Lock()
		defer gh.mu.Unlock()
		for _, req := range gh.calls {
			if req.PostJSON != nil {
				return true
			}
		}
		return false
	})
	e.srv.pollGithubOnce(ctx, now.Add(2*time.Minute))
	if runs := eventRuns(e, t, id); len(runs) != 1 {
		t.Fatalf("repeated poll produced %d runs", len(runs))
	}
	gh.mu.Lock()
	defer gh.mu.Unlock()
	posts := 0
	for _, req := range gh.calls {
		if req.PostJSON == nil {
			continue
		}
		posts++
		var payload struct {
			Body string `json:"body"`
		}
		if req.Path != "repos/o/r/pulls/5/comments/7/replies" || json.Unmarshal(req.PostJSON, &payload) != nil ||
			!strings.Contains(payload.Body, "Fixed in the latest commit.") || !strings.HasSuffix(payload.Body, botMarkerPrefix+e.alpha+" -->") {
			t.Fatalf("wrong GitHub reply: %s %s", req.Path, req.PostJSON)
		}
	}
	if posts != 1 {
		t.Fatalf("sent %d replies", posts)
	}
}

func githubReplyFixture(t *testing.T, spec string) (Automation, githubRunEvent) {
	t.Helper()
	rule, err := parseGithubOnSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkGithubTrigger(&rule); err != nil {
		t.Fatal(err)
	}
	on, _ := json.Marshal([]githubTrigger{rule})
	auto := Automation{Enabled: true, On: on, Bot: json.RawMessage(`{"botId":"alpha","runsIn":"new","resultsTo":"thread"}`)}
	ev := githubRunEvent{Source: "github", TriggerID: rule.ID, Event: rule.Event, Place: "o/r", Subject: "o/r#5", OwnerLogin: "owner1", OwnerID: 1}
	if !githubNoAskerEvents[rule.Event] {
		ev.Asker, ev.Actor, ev.ActorID = "collaborator", "dana", "1001"
	}
	return auto, ev
}

func TestGithubAutomationIssueAndPRReplies(t *testing.T) {
	for _, spec := range []string{"github.issue_opened in=o/r", "github.comment subject=o/r#5", "github.ci_failed subject=o/r#5", "github.review subject=o/r#5", "github.mentioned"} {
		t.Run(spec, func(t *testing.T) {
			s := &runtimeServer{root: t.TempDir()}
			auto, ev := githubReplyFixture(t, spec)
			ev.URL = "https://github.com/unrelated/repo/pull/22"
			const text = "@file\n--hostname other ${HOME} \"hello\""
			posts := 0
			installFakeGH(t, func(req ghRequest) ghReply {
				if r, ok := ghCommon(req); ok {
					return r
				}
				posts++
				var payload struct {
					Body string `json:"body"`
				}
				if req.Path != "repos/o/r/issues/5/comments" || json.Unmarshal(req.PostJSON, &payload) != nil || payload.Body != text+"\n\n<!-- orca-bot:alpha -->" {
					t.Fatalf("unexpected GitHub request: %s %s", req.Path, req.PostJSON)
				}
				return ghStatus(201)
			})
			dest, err := s.postGithubAutomationResult(context.Background(), botRecord{"id": "alpha"}, auto, ev, "run", text)
			if err != nil || !strings.Contains(dest, "o/r#5") || posts != 1 {
				t.Fatalf("%d comments to %q: %v", posts, dest, err)
			}
		})
	}
}

func TestGithubAutomationRefusesUnsafeReplies(t *testing.T) {
	for _, tt := range []struct {
		name, spec string
		change     func(*githubRunEvent)
		noThread   bool
	}{
		{"notify only", "github.comment in=o/r", func(e *githubRunEvent) { e.NotifyOnly = true }, false},
		{"outsider", "github.comment in=o/r", func(e *githubRunEvent) { e.Asker = "other" }, false},
		{"lost access", "github.comment in=o/r", func(e *githubRunEvent) { e.Actor = "stranger" }, false},
		{"removed member", "github.comment in=o/r", func(e *githubRunEvent) { e.Asker = "member" }, false},
		{"unknown account", "github.comment in=o/r", func(e *githubRunEvent) { e.OwnerID = 0 }, false},
		{"wrong rule", "github.comment in=o/r", func(e *githubRunEvent) { e.TriggerID = "old" }, false},
		{"wrong kind", "github.comment in=o/r", func(e *githubRunEvent) { e.Event = "review" }, false},
		{"wrong subject", "github.comment subject=o/r#5", func(e *githubRunEvent) { e.Subject = "o/r#6" }, false},
		{"wrong repo", "github.comment in=o/r", func(e *githubRunEvent) { e.Place, e.Subject = "o/fork", "o/fork#5" }, false},
		{"mismatched repo", "github.comment in=o/r", func(e *githubRunEvent) { e.Subject = "o/fork#5" }, false},
		{"noncanonical", "github.comment in=o/r", func(e *githubRunEvent) { e.Subject = "o/r#05" }, false},
		{"link only", "github.comment in=o/r", func(e *githubRunEvent) { e.Subject, e.URL = "", "https://github.com/o/r/issues/5" }, false},
		{"dot segment", "github.mentioned", func(e *githubRunEvent) { e.Place, e.Subject = "o/.", "o/.#5" }, false},
		{"missing root", "github.review_comment subject=o/r#5", func(e *githubRunEvent) {}, false},
		{"workflow", "github.workflow_finished in=o/r", func(e *githubRunEvent) { e.Subject = "" }, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &runtimeServer{root: t.TempDir()}
			auto, ev := githubReplyFixture(t, tt.spec)
			tt.change(&ev)
			installFakeGH(t, func(req ghRequest) ghReply {
				if r, ok := ghCommon(req); ok && req.PostJSON == nil {
					return r
				}
				t.Fatalf("unsafe request to %s", req.Path)
				return ghReply{}
			})
			dest, err := s.postGithubAutomationResult(context.Background(), botRecord{"id": "alpha"}, auto, ev, "run", "do not send")
			if dest == "" || err == nil || errors.Is(err, errNoReplyThread) != tt.noThread {
				t.Fatalf("unsafe reply to %q: %v", dest, err)
			}
		})
	}
}

func TestGithubAutomationRefreshesOwnerAndDoesNotRetry(t *testing.T) {
	for _, tt := range []struct {
		name  string
		user  ghReply
		posts int
	}{
		{"changed id", ghOK(ghAuthor{Login: "owner1", ID: 2}), 0},
		{"changed login", ghOK(ghAuthor{Login: "owner2", ID: 1}), 0},
		{"signed out", ghStatus(401), 0},
		{"rate limited", ghStatus(429, "Retry-After", "60"), 0},
		{"failed POST", ghOK(ghAuthor{Login: "owner1", ID: 1}), 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &runtimeServer{root: t.TempDir()}
			auto, ev := githubReplyFixture(t, "github.ci_failed subject=o/r#5")
			ctx := context.Background()
			users, posts := 0, 0
			installFakeGH(t, func(req ghRequest) ghReply {
				if req.Path == "user" {
					users++
					if users == 1 {
						return ghOK(ghAuthor{Login: "owner1", ID: 1})
					}
					return tt.user
				}
				posts++
				return ghReply{Status: 502, Body: []byte(`{"message":"private provider details"}`)}
			})
			s.githubLogin(ctx)
			dest, err := s.postGithubAutomationResult(ctx, botRecord{"id": "alpha"}, auto, ev, "run", "result")
			if err == nil || strings.Contains(err.Error(), "private provider details") || dest == "" || users != 2 || posts != tt.posts {
				t.Fatalf("owner lookups: %d, posts: %d, destination: %s, error: %v", users, posts, dest, err)
			}
		})
	}
}
