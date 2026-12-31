package orcadserver

// The local GitHub poller (P7). It polls only while bots are on and some enabled automation of an
// unpaused bot has a GitHub rule, and one poll serves every rule on the same target:
//   - a pull request or issue (subject=): one GraphQL query each poll (state, mergeable, draft, head,
//     the head commit's check rollup, the last reviews, comments and review threads);
//   - a repository (in=): REST lists with ETag/If-None-Match, at most every 2 minutes, only the
//     ones its rules need (issues, issue events, issue comments, workflow runs);
//   - the owner's notifications (mentioned, review_requested): If-Modified-Since, as often as
//     GitHub's X-Poll-Interval allows.
// The first poll of a target records where it starts (since); comments and reviews from before
// are not events. GitHub's own state (CI, a conflict, merged, closed) is reported as it stands.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	ghPollTick       = 15 * time.Second
	ghPRPollEvery    = time.Minute
	ghRepoPollEvery  = 2 * time.Minute
	ghNotifPollEvery = time.Minute
	ghPollPassBudget = 45 * time.Second
	ghSeenKeep       = 30 * 24 * time.Hour
)

// ghEvent is one thing that happened on GitHub, as a rule matches it.
type ghEvent struct {
	Kind         string
	Key          string // the event's own id; one run per (rule, key)
	Repo         string
	Subject      string   // owner/repo#n, when it is on one
	Actor        string   // GitHub login, lower case; "" for GitHub's own reports
	ActorID      string   // GitHub's numeric user id: what Who can ask matches
	Owner        ghAuthor // gh identity used to admit this event
	ReviewRootID int64    // REST replies require the top-level review comment, not a reply
	URL          string
	Title        string
	Text         string
	Label        string
	RunID        string
	HeadSHA      string
	IsDraft      bool
	OccurredAt   int64
}

// ghRule is one rule of one automation, with its bot.
type ghRule struct {
	auto        Automation
	trig        githubTrigger
	botID       string
	threadReply bool
}

// githubRules are the rules that may start a run now: enabled automations of unpaused bots.
func (s *runtimeServer) githubRules(ctx context.Context) []ghRule {
	store := s.catalog.currentStore()
	if store == nil || !s.botsEnabled(ctx) {
		return nil
	}
	autos, _, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		return nil
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil
	}
	active := map[string]bool{}
	for _, b := range bots {
		if paused, _ := b["paused"].(bool); !paused {
			active[botString(b, "id")] = true
		}
	}
	var out []ghRule
	for _, a := range autos {
		t := a.botTarget()
		if !a.Enabled || t == nil || !active[t.BotID] {
			continue
		}
		for _, tr := range a.githubTriggers() {
			out = append(out, ghRule{auto: a, trig: tr, botID: t.BotID, threadReply: t.ResultsTo == "thread"})
		}
	}
	return out
}

// ghTarget is one thing to poll and what its rules need from it.
type ghTarget struct {
	key     string // "pr:o/r#n", "repo:o/r", "notifications"
	repo    string
	subject string
	needs   map[string]bool // repo endpoints: issues, events, comments, runs
}

func githubTargets(rules []ghRule) []ghTarget {
	byKey := map[string]*ghTarget{}
	add := func(key, repo, subject string) *ghTarget {
		if t := byKey[key]; t != nil {
			return t
		}
		t := &ghTarget{key: key, repo: repo, subject: subject, needs: map[string]bool{}}
		byKey[key] = t
		return t
	}
	for _, r := range rules {
		ev := r.trig.Event
		switch {
		case githubNotificationEvents[ev]:
			add("notifications", "", "")
		case r.trig.Subject != "" && (githubPREvents[ev] || githubEitherEvents[ev]):
			repo, _ := splitSubject(r.trig.Subject)
			add("pr:"+r.trig.Subject, repo, r.trig.Subject)
		default:
			repos := r.trig.In
			if r.trig.Subject != "" {
				repo, _ := splitSubject(r.trig.Subject)
				repos = []string{repo}
			}
			for _, repo := range repos {
				t := add("repo:"+repo, repo, "")
				switch ev {
				case "issue_opened", "pr_opened", "issue_closed", "pr_merged", "pr_closed":
					t.needs["issues"] = true
				case "labeled", "assigned":
					t.needs["events"] = true
				case "comment":
					t.needs["comments"] = true
				case "workflow_finished":
					t.needs["runs"] = true
				}
			}
		}
	}
	out := make([]ghTarget, 0, len(byKey))
	for _, t := range byKey {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

func (s *runtimeServer) startGithubPoller(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(ghPollTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			passCtx, cancel := context.WithTimeout(ctx, ghPollPassBudget)
			s.pollGithubOnce(passCtx, time.Now())
			cancel()
		}
	}()
}

// pollGithubOnce polls each target that is due, and starts the runs its events call for.
func (s *runtimeServer) pollGithubOnce(ctx context.Context, now time.Time) {
	rules := s.githubRules(ctx)
	if len(rules) == 0 {
		return // nothing listens: no GitHub calls at all
	}
	g := s.ghState()
	if g.limiter.blocked(now) {
		return
	}
	targets := githubTargets(rules)
	g.mu.Lock()
	sort.SliceStable(targets, func(i, j int) bool { return g.nextPoll[targets[i].key].Before(g.nextPoll[targets[j].key]) })
	due := len(targets) > 0 && !now.Before(g.nextPoll[targets[0].key])
	signedOut := g.owner.Login == "" && time.Since(g.loginAt) < ghLoginRetry
	g.mu.Unlock()
	if !due || signedOut {
		return
	}
	// Pin the account for this pass, not the hour-old login cache, when a
	// matching event could authorize a public reply. Check it again at send.
	refresh := false
	for _, rule := range rules {
		if rule.threadReply {
			refresh = true
			break
		}
	}
	owner, _ := s.githubAccount(ctx, refresh)
	if owner.Login == "" {
		return
	}
	for _, t := range targets {
		g.mu.Lock()
		due := !now.Before(g.nextPoll[t.key])
		g.mu.Unlock()
		if !due || ctx.Err() != nil {
			continue
		}
		every := ghRepoPollEvery
		var events []ghEvent
		var err error
		switch {
		case t.key == "notifications":
			events, err = s.pollGithubNotifications(ctx, now)
			g.mu.Lock()
			every = max(ghNotifPollEvery, g.notifEvery)
			g.mu.Unlock()
		case t.subject != "":
			events, err = s.pollGithubSubject(ctx, t, now)
			every = ghPRPollEvery
		default:
			events, err = s.pollGithubRepo(ctx, t, now)
		}
		g.mu.Lock()
		g.nextPoll[t.key] = now.Add(every)
		g.mu.Unlock()
		if err != nil {
			if errors.Is(err, errGhRateLimited) {
				return // every poll waits for the limit
			}
			s.logDiag("github_poll_failed", map[string]any{"target": t.key, "error": err.Error()})
			continue
		}
		for _, ev := range events {
			ev.Owner = owner
			s.fireGithubEvent(ctx, rules, ev)
		}
	}
	// Forget what was seen long ago.
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM bot_event_seen WHERE seen_at < ?`, now.Add(-ghSeenKeep).UnixMilli()); err != nil {
			return err
		}
		// A tell-owner note's key is its hour: kept only a little past it.
		_, err := tx.ExecContext(ctx, `DELETE FROM bot_event_seen WHERE rule_id = 'tell_owner' AND seen_at < ?`, now.Add(-2*time.Hour).UnixMilli())
		return err
	})
}

// ---------- poll state ----------

type ghPollRow struct {
	ETag, LastModified string
	Since              int64
	State              map[string]any
	fresh              bool // no row yet: this poll sets where the target starts
}

func (s *runtimeServer) ghPollState(ctx context.Context, key string, now time.Time) ghPollRow {
	row := ghPollRow{Since: now.UnixMilli(), State: map[string]any{}, fresh: true}
	db, err := s.botItemsDB()
	if err != nil {
		return row
	}
	var etag, lm, state sql.NullString
	var since int64
	if db.QueryRowContext(ctx, `SELECT etag, last_modified, since, state FROM gh_poll_state WHERE key = ?`, key).Scan(&etag, &lm, &since, &state) == nil {
		row.ETag, row.LastModified, row.Since, row.fresh = etag.String, lm.String, since, false
		_ = json.Unmarshal([]byte(state.String), &row.State)
		if row.State == nil {
			row.State = map[string]any{}
		}
	}
	return row
}

func (s *runtimeServer) saveGhPollState(ctx context.Context, key string, row ghPollRow, now time.Time) {
	state, _ := json.Marshal(row.State)
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO gh_poll_state(key, etag, last_modified, since, state, updated_at) VALUES(?, ?, ?, ?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET etag = excluded.etag, last_modified = excluded.last_modified, since = excluded.since, state = excluded.state, updated_at = excluded.updated_at`,
			key, row.ETag, row.LastModified, row.Since, string(state), now.UnixMilli())
		return err
	})
}

func ghTime(v string) int64 {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

func ghLogin(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if !ghLoginText.MatchString(strings.TrimSuffix(v, "[bot]")) {
		return ""
	}
	return v
}

// ---------- one pull request or issue ----------

const ghSubjectQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    issueOrPullRequest(number: $number) {
      __typename
      ... on PullRequest {
        number title url state isDraft mergeable headRefOid author { login ... on User { databaseId } }
        commits(last: 1) { nodes { commit { oid statusCheckRollup { state contexts(first: 50) { nodes {
          __typename
          ... on CheckRun { name status conclusion }
          ... on StatusContext { context state }
        } } } } } }
        reviews(last: 20) { nodes { databaseId author { login ... on User { databaseId } } state body submittedAt url } }
        comments(last: 20) { nodes { databaseId author { login ... on User { databaseId } } body createdAt url } }
        reviewThreads(last: 20) { nodes {
          root: comments(first: 1) { nodes { databaseId } }
          comments(last: 5) { nodes { databaseId author { login ... on User { databaseId } } body createdAt url } }
        } }
      }
      ... on Issue {
        number title url state
        comments(last: 20) { nodes { databaseId author { login ... on User { databaseId } } body createdAt url } }
      }
    }
  }
}`

type ghAuthor struct {
	Login      string `json:"login"`
	ID         int64  `json:"id"`         // REST
	DatabaseID int64  `json:"databaseId"` // GraphQL
}

func (a *ghAuthor) numericID() string {
	if a == nil {
		return ""
	}
	if a.ID > 0 {
		return strconv.FormatInt(a.ID, 10)
	}
	if a.DatabaseID > 0 {
		return strconv.FormatInt(a.DatabaseID, 10)
	}
	return ""
}

type ghCommentNode struct {
	DatabaseID  int64     `json:"databaseId"`
	Author      *ghAuthor `json:"author"`
	Body        string    `json:"body"`
	CreatedAt   string    `json:"createdAt"`
	SubmittedAt string    `json:"submittedAt"`
	State       string    `json:"state"`
	URL         string    `json:"url"`
}

type ghSubjectReply struct {
	Data struct {
		Repository *struct {
			Item *struct {
				Typename   string `json:"__typename"`
				Number     int    `json:"number"`
				Title      string `json:"title"`
				URL        string `json:"url"`
				State      string `json:"state"`
				IsDraft    bool   `json:"isDraft"`
				Mergeable  string `json:"mergeable"`
				HeadRefOid string `json:"headRefOid"`
				Commits    struct {
					Nodes []struct {
						Commit struct {
							Oid    string `json:"oid"`
							Rollup *struct {
								State    string `json:"state"`
								Contexts struct {
									Nodes []struct {
										Typename   string `json:"__typename"`
										Name       string `json:"name"`
										Status     string `json:"status"`
										Conclusion string `json:"conclusion"`
										Context    string `json:"context"`
										State      string `json:"state"`
									} `json:"nodes"`
								} `json:"contexts"`
							} `json:"statusCheckRollup"`
						} `json:"commit"`
					} `json:"nodes"`
				} `json:"commits"`
				Reviews struct {
					Nodes []ghCommentNode `json:"nodes"`
				} `json:"reviews"`
				Comments struct {
					Nodes []ghCommentNode `json:"nodes"`
				} `json:"comments"`
				ReviewThreads struct {
					Nodes []struct {
						Root struct {
							Nodes []ghCommentNode `json:"nodes"`
						} `json:"root"`
						Comments struct {
							Nodes []ghCommentNode `json:"nodes"`
						} `json:"comments"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"issueOrPullRequest"`
		} `json:"repository"`
	} `json:"data"`
	Errors []json.RawMessage `json:"errors"`
}

func (s *runtimeServer) pollGithubSubject(ctx context.Context, t ghTarget, now time.Time) ([]ghEvent, error) {
	repo, number := splitSubject(t.subject)
	owner, name, _ := strings.Cut(repo, "/")
	r, err := s.ghCall(ctx, ghRequest{Path: "graphql", Query: ghSubjectQuery, Vars: map[string]any{"owner": owner, "name": name, "number": number}})
	if err != nil {
		return nil, err
	}
	var reply ghSubjectReply
	if !ghJSON(r, &reply) || reply.Data.Repository == nil || reply.Data.Repository.Item == nil {
		return nil, fmt.Errorf("GitHub did not return %s (status %d)", t.subject, r.Status)
	}
	it := reply.Data.Repository.Item
	row := s.ghPollState(ctx, t.key, now)
	base := ghEvent{Repo: repo, Subject: t.subject, URL: it.URL, Title: it.Title, OccurredAt: now.UnixMilli()}
	var out []ghEvent
	ev := func(kind, key string, who *ghAuthor, text, url string, at int64) {
		e := base
		e.Kind, e.Key, e.Text = kind, key, text
		if who != nil {
			e.Actor, e.ActorID = ghLogin(who.Login), who.numericID()
		}
		if url != "" {
			e.URL = url
		}
		if at > 0 {
			e.OccurredAt = at
		}
		e.HeadSHA = it.HeadRefOid
		e.IsDraft = it.Typename == "PullRequest" && it.IsDraft
		out = append(out, e)
	}
	since := row.Since
	for _, c := range it.Comments.Nodes {
		if at := ghTime(c.CreatedAt); at >= since {
			ev("comment", fmt.Sprintf("c:%d", c.DatabaseID), c.Author, c.Body, c.URL, at)
		}
	}
	if it.Typename == "PullRequest" {
		prevHead, _ := row.State["head"].(string)
		prevDraft, hadDraft := row.State["draft"].(bool)
		head := it.HeadRefOid
		if prevHead != "" && head != "" && !strings.EqualFold(prevHead, head) {
			ev("pr_pushed", "push:"+head, nil, "New commits were pushed; the head is now "+head+".", "", 0)
		}
		if hadDraft && prevDraft && !it.IsDraft && it.State == "OPEN" {
			ev("pr_ready", "ready:"+head, nil, "The pull request was marked ready for review.", "", 0)
		}
		switch it.State {
		case "MERGED":
			ev("pr_merged", "merged", nil, "The pull request was merged.", "", 0)
		case "CLOSED":
			ev("pr_closed", "closed", nil, "The pull request was closed without merging.", "", 0)
		}
		if it.State == "OPEN" && it.Mergeable == "CONFLICTING" {
			ev("pr_conflicted", "conflict:"+head, nil, "The pull request has merge conflicts with its base branch.", "", 0)
		}
		if n := it.Commits.Nodes; len(n) > 0 && n[0].Commit.Rollup != nil && strings.EqualFold(n[0].Commit.Oid, head) {
			roll := n[0].Commit.Rollup
			var failing []string
			for _, c := range roll.Contexts.Nodes {
				if c.Typename == "CheckRun" && c.Status == "COMPLETED" && !oneOf(c.Conclusion, "SUCCESS", "SKIPPED", "NEUTRAL") {
					failing = append(failing, fmt.Sprintf("%s: %s", c.Name, strings.ToLower(c.Conclusion)))
				}
				if c.Typename == "StatusContext" && oneOf(c.State, "FAILURE", "ERROR") {
					failing = append(failing, fmt.Sprintf("%s: %s", c.Context, strings.ToLower(c.State)))
				}
			}
			switch roll.State {
			case "SUCCESS":
				ev("ci_passed", "ci_passed:"+head, nil, "Every check on "+head+" passed.", "", 0)
				ev("ci_finished", "ci_finished:"+head, nil, "result=passed: every check on "+head+" finished and passed.", "", 0)
			case "FAILURE", "ERROR":
				text := "result=failed on " + head + ": " + strings.Join(failing, "; ")
				ev("ci_failed", "ci_failed:"+head, nil, text, "", 0)
				ev("ci_finished", "ci_finished:"+head, nil, text, "", 0)
			}
		}
		for _, rv := range it.Reviews.Nodes {
			if at := ghTime(rv.SubmittedAt); at >= since && rv.State != "PENDING" {
				ev("review", fmt.Sprintf("review:%d", rv.DatabaseID), rv.Author, strings.TrimSpace(strings.ToLower(strings.ReplaceAll(rv.State, "_", " "))+": "+rv.Body), rv.URL, at)
			}
		}
		for _, th := range it.ReviewThreads.Nodes {
			base.ReviewRootID = 0
			if len(th.Root.Nodes) > 0 {
				base.ReviewRootID = th.Root.Nodes[0].DatabaseID
			}
			for _, c := range th.Comments.Nodes {
				if at := ghTime(c.CreatedAt); at >= since {
					ev("review_comment", fmt.Sprintf("rc:%d", c.DatabaseID), c.Author, c.Body, c.URL, at)
				}
			}
		}
		row.State["head"], row.State["draft"] = head, it.IsDraft
	} else if it.State == "CLOSED" {
		ev("issue_closed", "issue_closed", nil, "The issue was closed.", "", 0)
	}
	s.saveGhPollState(ctx, t.key, row, now)
	return out, nil
}

func oneOf(v string, set ...string) bool {
	for _, s := range set {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

// ---------- a repository ----------

// ghList is one REST list, conditional on its ETag; nil items on 304.
func (s *runtimeServer) ghList(ctx context.Context, key, path string, now time.Time, v any) (row ghPollRow, changed bool, err error) {
	row = s.ghPollState(ctx, key, now)
	req := ghRequest{Path: path}
	if row.ETag != "" {
		req.Headers = map[string]string{"If-None-Match": row.ETag}
	}
	r, err := s.ghCall(ctx, req)
	if err != nil {
		return row, false, err
	}
	if r.Status == 304 {
		return row, false, nil
	}
	if !ghJSON(r, v) {
		return row, false, fmt.Errorf("GitHub answered %s with status %d", path, r.Status)
	}
	row.ETag = r.Header.Get("ETag")
	return row, true, nil
}

var (
	ghIssueNumberInURL     = regexp.MustCompile(`^repos/([^/]+/[^/]+)/issues/([1-9][0-9]*)$`)
	ghNotificationSubject  = regexp.MustCompile(`^repos/([^/]+/[^/]+)/(?:pulls|issues)/([1-9][0-9]*)$`)
	ghWorkflowNameBrackets = strings.NewReplacer("[", "［", "]", "］")
)

func (s *runtimeServer) pollGithubRepo(ctx context.Context, t ghTarget, now time.Time) ([]ghEvent, error) {
	var out []ghEvent
	repo := t.repo
	subj := func(n int) string { return fmt.Sprintf("%s#%d", repo, n) }
	if t.needs["issues"] {
		var items []struct {
			Number      int       `json:"number"`
			Title       string    `json:"title"`
			Body        string    `json:"body"`
			HTMLURL     string    `json:"html_url"`
			State       string    `json:"state"`
			User        *ghAuthor `json:"user"`
			CreatedAt   string    `json:"created_at"`
			ClosedAt    string    `json:"closed_at"`
			PullRequest *struct {
				MergedAt string `json:"merged_at"`
			} `json:"pull_request"`
		}
		key := "repo:" + repo + ":issues"
		row, changed, err := s.ghList(ctx, key, "repos/"+repo+"/issues?state=all&sort=updated&direction=desc&per_page=50", now, &items)
		if err != nil {
			return out, err
		}
		if changed {
			for _, it := range items {
				author, authorID := "", it.User.numericID()
				if it.User != nil {
					author = ghLogin(it.User.Login)
				}
				base := ghEvent{Repo: repo, Subject: subj(it.Number), URL: it.HTMLURL, Title: it.Title}
				if at := ghTime(it.CreatedAt); at >= row.Since {
					e := base
					e.Kind, e.Key, e.Actor, e.ActorID, e.Text, e.OccurredAt = "issue_opened", fmt.Sprintf("opened:%d", it.Number), author, authorID, it.Title+"\n\n"+it.Body, at
					if it.PullRequest != nil {
						e.Kind, e.Key = "pr_opened", fmt.Sprintf("propened:%d", it.Number)
					}
					out = append(out, e)
				}
				if at := ghTime(it.ClosedAt); at >= row.Since && it.State == "closed" {
					e := base
					e.OccurredAt = at
					switch {
					case it.PullRequest != nil && it.PullRequest.MergedAt != "":
						e.Kind, e.Key, e.Text = "pr_merged", fmt.Sprintf("merged:%d", it.Number), "The pull request was merged."
					case it.PullRequest != nil:
						e.Kind, e.Key, e.Text = "pr_closed", fmt.Sprintf("closed:%d", it.Number), "The pull request was closed without merging."
					default:
						e.Kind, e.Key, e.Text = "issue_closed", fmt.Sprintf("issue_closed:%d:%d", it.Number, at), "The issue was closed."
						e.Actor, e.ActorID = s.githubIssueCloser(ctx, repo, it.Number)
					}
					out = append(out, e)
				}
			}
			s.saveGhPollState(ctx, key, row, now)
		}
	}
	if t.needs["events"] {
		var items []struct {
			ID        int64                  `json:"id"`
			Event     string                 `json:"event"`
			Actor     *ghAuthor              `json:"actor"`
			Assignee  *ghAuthor              `json:"assignee"`
			Label     *struct{ Name string } `json:"label"`
			CreatedAt string                 `json:"created_at"`
			Issue     *struct {
				Number  int    `json:"number"`
				Title   string `json:"title"`
				HTMLURL string `json:"html_url"`
			} `json:"issue"`
		}
		key := "repo:" + repo + ":events"
		row, changed, err := s.ghList(ctx, key, "repos/"+repo+"/issues/events?per_page=50", now, &items)
		if err != nil {
			return out, err
		}
		if changed {
			for _, it := range items {
				at := ghTime(it.CreatedAt)
				if at < row.Since || it.Issue == nil || (it.Event != "labeled" && it.Event != "assigned") {
					continue
				}
				e := ghEvent{Kind: it.Event, Key: fmt.Sprintf("ev:%d", it.ID), Repo: repo, Subject: subj(it.Issue.Number), URL: it.Issue.HTMLURL, Title: it.Issue.Title, OccurredAt: at}
				if it.Actor != nil {
					e.Actor, e.ActorID = ghLogin(it.Actor.Login), it.Actor.numericID()
				}
				if it.Event == "labeled" && it.Label != nil {
					e.Label, e.Text = it.Label.Name, "Labeled "+it.Label.Name+": "+it.Issue.Title
				}
				if it.Event == "assigned" && it.Assignee != nil {
					e.Text = "Assigned to @" + ghLogin(it.Assignee.Login) + ": " + it.Issue.Title
				}
				out = append(out, e)
			}
			s.saveGhPollState(ctx, key, row, now)
		}
	}
	if t.needs["comments"] {
		var items []struct {
			ID        int64     `json:"id"`
			User      *ghAuthor `json:"user"`
			Body      string    `json:"body"`
			HTMLURL   string    `json:"html_url"`
			IssueURL  string    `json:"issue_url"`
			CreatedAt string    `json:"created_at"`
		}
		key := "repo:" + repo + ":comments"
		row, changed, err := s.ghList(ctx, key, "repos/"+repo+"/issues/comments?sort=created&direction=desc&per_page=50", now, &items)
		if err != nil {
			return out, err
		}
		if changed {
			for _, it := range items {
				at := ghTime(it.CreatedAt)
				m := ghIssueNumberInURL.FindStringSubmatch(ghAPIPathOf(it.IssueURL))
				if at < row.Since || m == nil || !strings.EqualFold(m[1], repo) {
					continue
				}
				n, err := strconv.Atoi(m[2])
				if err != nil {
					continue
				}
				e := ghEvent{Kind: "comment", Key: fmt.Sprintf("c:%d", it.ID), Repo: repo, Subject: subj(n), URL: it.HTMLURL, Text: it.Body, OccurredAt: at}
				if it.User != nil {
					e.Actor, e.ActorID = ghLogin(it.User.Login), it.User.numericID()
				}
				out = append(out, e)
			}
			s.saveGhPollState(ctx, key, row, now)
		}
	}
	if t.needs["runs"] {
		var page struct {
			Runs []struct {
				ID         int64  `json:"id"`
				RunAttempt int    `json:"run_attempt"`
				Name       string `json:"name"`
				HeadBranch string `json:"head_branch"`
				HeadSHA    string `json:"head_sha"`
				Conclusion string `json:"conclusion"`
				HTMLURL    string `json:"html_url"`
				UpdatedAt  string `json:"updated_at"`
			} `json:"workflow_runs"`
		}
		key := "repo:" + repo + ":runs"
		row, changed, err := s.ghList(ctx, key, "repos/"+repo+"/actions/runs?status=completed&per_page=30", now, &page)
		if err != nil {
			return out, err
		}
		if changed {
			for _, it := range page.Runs {
				at := ghTime(it.UpdatedAt)
				if at < row.Since {
					continue
				}
				// Brackets in names can't pass for the result token (Orca renders them fullwidth).
				name := ghWorkflowNameBrackets.Replace(it.Name + " on " + it.HeadBranch)
				out = append(out, ghEvent{
					Kind: "workflow_finished", Key: fmt.Sprintf("wf:%d:%d", it.ID, it.RunAttempt), Repo: repo, RunID: strconv.FormatInt(it.ID, 10),
					URL: it.HTMLURL, HeadSHA: it.HeadSHA, OccurredAt: at,
					Text: fmt.Sprintf("%s: %s [conclusion=%s]", name, it.Conclusion, it.Conclusion),
				})
			}
			s.saveGhPollState(ctx, key, row, now)
		}
	}
	return out, nil
}

// githubIssueCloser is who closed an issue, login and id ("" when GitHub won't say).
func (s *runtimeServer) githubIssueCloser(ctx context.Context, repo string, n int) (string, string) {
	r, err := s.ghCall(ctx, ghRequest{Path: fmt.Sprintf("repos/%s/issues/%d", repo, n)})
	var it struct {
		ClosedBy *ghAuthor `json:"closed_by"`
	}
	if err != nil || !ghJSON(r, &it) || it.ClosedBy == nil {
		return "", ""
	}
	return ghLogin(it.ClosedBy.Login), it.ClosedBy.numericID()
}

// ---------- the owner's notifications ----------

func (s *runtimeServer) pollGithubNotifications(ctx context.Context, now time.Time) ([]ghEvent, error) {
	const key = "notifications"
	row := s.ghPollState(ctx, key, now)
	req := ghRequest{Path: "notifications?participating=true&per_page=50"}
	if row.LastModified != "" {
		req.Headers = map[string]string{"If-Modified-Since": row.LastModified}
	}
	r, err := s.ghCall(ctx, req)
	if err != nil {
		return nil, err
	}
	if every, perr := strconv.Atoi(r.Header.Get("X-Poll-Interval")); perr == nil && every > 0 {
		g := s.ghState()
		g.mu.Lock()
		g.notifEvery = time.Duration(every) * time.Second
		g.mu.Unlock()
	}
	if r.Status == 304 {
		return nil, nil
	}
	var threads []struct {
		ID        string `json:"id"`
		Reason    string `json:"reason"`
		UpdatedAt string `json:"updated_at"`
		Subject   struct {
			Title            string `json:"title"`
			URL              string `json:"url"`
			LatestCommentURL string `json:"latest_comment_url"`
			Type             string `json:"type"`
		} `json:"subject"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if !ghJSON(r, &threads) {
		return nil, fmt.Errorf("GitHub answered notifications with status %d", r.Status)
	}
	var out []ghEvent
	for _, th := range threads {
		at := ghTime(th.UpdatedAt)
		repo := githubRepoOf(th.Repository.FullName)
		if at < row.Since || repo == "" {
			continue
		}
		kind := ""
		switch th.Reason {
		case "mention", "team_mention":
			kind = "mentioned"
		case "review_requested":
			kind = "review_requested"
		default:
			continue
		}
		e := ghEvent{Kind: kind, Key: fmt.Sprintf("n:%s:%s", th.ID, th.UpdatedAt), Repo: repo, Title: th.Subject.Title, Text: th.Subject.Title, OccurredAt: at}
		if m := ghNotificationSubject.FindStringSubmatch(ghAPIPathOf(th.Subject.URL)); m != nil {
			n, err := strconv.Atoi(m[2])
			if err != nil || !strings.EqualFold(m[1], repo) {
				continue
			}
			e.Subject = fmt.Sprintf("%s#%d", repo, n)
			e.URL = fmt.Sprintf("https://github.com/%s/%s/%d", repo, map[bool]string{true: "pull", false: "issues"}[th.Subject.Type == "PullRequest"], n)
		}
		// Who: a mention's comment author; for a review request, the pull request's author.
		src := th.Subject.LatestCommentURL
		if kind == "review_requested" {
			src = th.Subject.URL
		}
		if p := ghAPIPathOf(src); strings.HasPrefix(strings.ToLower(p), "repos/"+strings.ToLower(repo)+"/") {
			if rr, cerr := s.ghCall(ctx, ghRequest{Path: p}); cerr == nil {
				var c struct {
					User        *ghAuthor `json:"user"`
					Body        string    `json:"body"`
					HTMLURL     string    `json:"html_url"`
					ID          int64     `json:"id"`
					ReviewID    int64     `json:"pull_request_review_id"`
					InReplyToID int64     `json:"in_reply_to_id"`
				}
				if ghJSON(rr, &c) && c.User != nil {
					e.Actor, e.ActorID = ghLogin(c.User.Login), c.User.numericID()
					if kind == "mentioned" {
						e.Text, e.URL = c.Body, firstNonempty(c.HTMLURL, e.URL)
						if c.ReviewID > 0 {
							e.ReviewRootID = c.InReplyToID
							if e.ReviewRootID == 0 {
								e.ReviewRootID = c.ID
							}
						}
					}
				}
			} else if errors.Is(cerr, errGhRateLimited) {
				return out, cerr
			}
		}
		out = append(out, e)
	}
	row.LastModified = r.Header.Get("Last-Modified")
	s.saveGhPollState(ctx, key, row, now)
	return out, nil
}

// ghAPIPathOf is an api.github.com URL's path for gh api ("" for any other host).
func ghAPIPathOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "api.github.com" || strings.Contains(u.Path, "..") {
		return ""
	}
	return strings.TrimPrefix(u.Path, "/")
}
