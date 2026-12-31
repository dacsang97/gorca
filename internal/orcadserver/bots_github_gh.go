package orcadserver

// GitHub through the host's gh (P7): every call is `gh api -i`, run from orcad's own gh-neutral
// folder (never a workspace, whose git config a worker controls), with a timeout. GOrca keeps no
// token. Rate limits: a 403/429 with Retry-After, X-RateLimit-Remaining: 0 or a "rate limit"
// message (the secondary limit) stops every GitHub call until the backoff ends, doubling each
// time up to an hour, or until X-RateLimit-Reset.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ghRequest struct {
	Path     string            // a REST path ("repos/o/r/issues?..."), or "graphql"
	Headers  map[string]string // If-None-Match, If-Modified-Since
	Query    string            // GraphQL query
	Vars     map[string]any    // GraphQL variables
	PostJSON []byte            // REST POST body, passed on stdin rather than in argv
}

type ghReply struct {
	Status int
	Header http.Header
	Body   []byte
}

var errGhRateLimited = errors.New("GitHub rate limit: waiting before polling again")

// ghAPI runs one gh call; tests replace it with recorded replies.
var ghAPI = func(ctx context.Context, dir string, req ghRequest) (ghReply, error) {
	if dir == "" {
		return ghReply{}, errors.New("no neutral folder for gh")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	args := []string{"api", "-i", "--hostname", "github.com"}
	for k, v := range req.Headers {
		args = append(args, "-H", k+": "+v)
	}
	if req.Path == "graphql" {
		args = append(args, "graphql", "-f", "query="+req.Query)
		for k, v := range req.Vars {
			switch v := v.(type) {
			case int:
				args = append(args, "-F", fmt.Sprintf("%s=%d", k, v))
			default:
				args = append(args, "-f", fmt.Sprintf("%s=%v", k, v))
			}
		}
	} else {
		if req.PostJSON != nil {
			args = append(args, "--method", "POST", "--input", "-")
		}
		args = append(args, req.Path)
	}
	cmd := ghCommand(ctx, args...)
	if req.PostJSON != nil {
		cmd.Stdin = bytes.NewReader(req.PostJSON)
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GIT_CONFIG_NOSYSTEM=1", "GH_NO_UPDATE_NOTIFIER=1")
	out, runErr := cmd.Output()
	reply, ok := parseGhInclude(out)
	if !ok {
		if runErr == nil {
			runErr = errors.New("gh printed no HTTP status")
		}
		return ghReply{}, runErr
	}
	return reply, nil
}

// parseGhInclude reads `gh api -i` output: a status line, headers, a blank line, the body.
func parseGhInclude(out []byte) (ghReply, bool) {
	r := bufio.NewReader(bytes.NewReader(out))
	line, err := r.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "HTTP/") {
		return ghReply{}, false
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return ghReply{}, false
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		return ghReply{}, false
	}
	hdr, err := textproto.NewReader(r).ReadMIMEHeader()
	if err != nil && len(hdr) == 0 {
		hdr = textproto.MIMEHeader{}
	}
	var body bytes.Buffer
	_, _ = body.ReadFrom(r)
	return ghReply{Status: status, Header: http.Header(hdr), Body: body.Bytes()}, true
}

// ghLimiter is the one backoff for every GitHub call orcad makes.
type ghLimiter struct {
	mu       sync.Mutex
	until    time.Time
	failures int
}

func (l *ghLimiter) blocked(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return now.Before(l.until)
}

// observe reads a reply's rate-limit signals; true when it was a rate limit.
func (l *ghLimiter) observe(r ghReply, now time.Time) bool {
	limited := (r.Status == 403 || r.Status == 429) &&
		(r.Header.Get("Retry-After") != "" || r.Header.Get("X-RateLimit-Remaining") == "0" ||
			bytes.Contains(bytes.ToLower(r.Body), []byte("rate limit")))
	l.mu.Lock()
	defer l.mu.Unlock()
	if !limited {
		if r.Status < 400 {
			l.failures = 0
		}
		return false
	}
	wait := time.Minute << min(l.failures, 6)
	wait = min(wait, time.Hour)
	if s, err := strconv.Atoi(r.Header.Get("Retry-After")); err == nil && s > 0 {
		wait = max(wait, time.Duration(s)*time.Second)
	}
	if r.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(r.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			if until := time.Unix(reset, 0); until.After(now.Add(wait)) {
				wait = until.Sub(now)
			}
		}
	}
	l.failures++
	l.until = now.Add(wait)
	return true
}

// ghCall is one GitHub call through the limiter.
func (s *runtimeServer) ghCall(ctx context.Context, req ghRequest) (ghReply, error) {
	g := s.ghState()
	now := time.Now()
	if g.limiter.blocked(now) {
		return ghReply{}, errGhRateLimited
	}
	r, err := ghAPI(ctx, s.ghNeutralDir(), req)
	if err != nil {
		return r, err
	}
	if g.limiter.observe(r, time.Now()) {
		path, _, _ := strings.Cut(req.Path, "?")
		s.logDiag("github_rate_limited", map[string]any{"path": path, "status": r.Status})
		return r, errGhRateLimited
	}
	return r, nil
}

// ghJSON is a 200 reply's body decoded into v; ok false for anything else.
func ghJSON(r ghReply, v any) bool {
	return r.Status == 200 && json.Unmarshal(r.Body, v) == nil
}

// githubState is what orcad remembers about GitHub between polls (not on disk).
type githubState struct {
	limiter ghLimiter

	mu         sync.Mutex
	owner      ghAuthor // the account gh acts as: the owner
	loginAt    time.Time
	loginErr   string
	perms      map[string]ghPermEntry // "owner/repo\x00login" -> may it ask
	nextPoll   map[string]time.Time   // poll target -> when next
	notifEvery time.Duration
}

type ghPermEntry struct {
	allowed bool
	at      time.Time
}

func (s *runtimeServer) ghState() *githubState {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	if s.github == nil {
		s.github = &githubState{perms: map[string]ghPermEntry{}, nextPoll: map[string]time.Time{}}
	}
	return s.github
}

const (
	ghLoginTTL      = time.Hour
	ghLoginRetry    = 5 * time.Minute
	ghPermissionTTL = 10 * time.Minute
)

// githubLogin is the account gh is signed in as (the owner's), cached; "" when gh is signed out,
// missing or unreadable (why in the second value).
func (s *runtimeServer) githubLogin(ctx context.Context) (string, string) {
	return s.lookupGithubLogin(ctx, false)
}

func (s *runtimeServer) lookupGithubLogin(ctx context.Context, refresh bool) (string, string) {
	owner, why := s.githubAccount(ctx, refresh)
	return owner.Login, why
}

// A delivery needs the account's immutable ID as well as its login. A fresh lookup
// must never treat a cached identity as proof that gh still acts as that owner.
func (s *runtimeServer) githubAccount(ctx context.Context, refresh bool) (ghAuthor, string) {
	g := s.ghState()
	g.mu.Lock()
	owner, why := g.owner, g.loginErr
	fresh := (owner.Login != "" && time.Since(g.loginAt) < ghLoginTTL) || (owner.Login == "" && !g.loginAt.IsZero() && time.Since(g.loginAt) < ghLoginRetry)
	g.mu.Unlock()
	if fresh && !refresh {
		return owner, why
	}
	r, err := s.ghCall(ctx, ghRequest{Path: "user"})
	var u ghAuthor
	switch {
	case errors.Is(err, errGhRateLimited):
		if refresh {
			return ghAuthor{}, errGhRateLimited.Error()
		}
		return owner, why
	case err != nil:
		owner, why = ghAuthor{}, "gh is missing or signed out on this computer: run `gh auth login`"
	case !ghJSON(r, &u) || !ghLoginText.MatchString(u.Login):
		owner, why = ghAuthor{}, "gh is signed out on this computer: run `gh auth login`"
	default:
		u.Login = strings.ToLower(u.Login)
		owner, why = u, ""
	}
	g.mu.Lock()
	g.owner, g.loginErr, g.loginAt = owner, why, time.Now()
	g.mu.Unlock()
	return owner, why
}

// githubMayAsk: login has write access or more to repo, by its collaborator permission, cached
// 10 minutes either way. Any failure (403, 404, an error) is "no", cached too.
func (s *runtimeServer) githubMayAsk(ctx context.Context, repo, login string) bool {
	g := s.ghState()
	key := strings.ToLower(repo) + "\x00" + strings.ToLower(login)
	g.mu.Lock()
	e, ok := g.perms[key]
	g.mu.Unlock()
	if ok && time.Since(e.at) < ghPermissionTTL {
		return e.allowed
	}
	allowed, err := s.githubWritePermission(ctx, repo, login)
	if errors.Is(err, errGhRateLimited) {
		return false // not cached: ask again once the limit passes
	}
	g.mu.Lock()
	if len(g.perms) > 4096 {
		g.perms = map[string]ghPermEntry{}
	}
	g.perms[key] = ghPermEntry{allowed: allowed, at: time.Now()}
	g.mu.Unlock()
	return allowed
}

func (s *runtimeServer) githubWritePermission(ctx context.Context, repo, login string) (bool, error) {
	r, err := s.ghCall(ctx, ghRequest{Path: "repos/" + repo + "/collaborators/" + login + "/permission"})
	var p struct {
		Permission string `json:"permission"`
		RoleName   string `json:"role_name"`
	}
	if err != nil || !ghJSON(r, &p) {
		return false, err
	}
	return oneOf(strings.ToLower(firstNonempty(p.RoleName, p.Permission)), "admin", "maintain", "write"), nil
}
