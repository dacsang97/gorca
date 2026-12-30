package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// GitHub's issues endpoints include pull requests, distinguished by pull_request.
type githubIssueRow struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	URL       string `json:"html_url"`
	State     string `json:"state"`
	UpdatedAt string `json:"updated_at"`
	Draft     bool   `json:"draft"`
	Pull      *struct {
		MergedAt string `json:"merged_at"`
	} `json:"pull_request"`
}

func (row githubIssueRow) source(repo string) (orcarpc.GitHubThreadSource, bool) {
	kind, path, state := "issue", "issues", row.State
	if row.Pull != nil {
		kind, path = "pr", "pull"
		if row.Pull.MergedAt != "" {
			state = "merged"
		} else if row.Draft && state == "open" {
			state = "draft"
		}
	}
	// Never surface a search hit or redirected issue outside the selected origin.
	want := fmt.Sprintf("https://github.com/%s/%s/%d", repo, path, row.Number)
	if row.Number <= 0 || !strings.EqualFold(row.URL, want) {
		return orcarpc.GitHubThreadSource{}, false
	}
	return orcarpc.GitHubThreadSource{
		Number: row.Number, Title: row.Title, URL: want, Kind: kind, State: state, UpdatedAt: row.UpdatedAt,
	}, true
}

type githubPickerQuery struct {
	kind, state string
	number      int
	search      string
}

func parseGithubPickerQuery(repo, text string) (githubPickerQuery, *orcarpc.RPCError) {
	var q githubPickerQuery
	words := strings.Fields(text)
	terms := words[:0]
	for _, word := range words {
		switch word {
		case "is:pr", "is:issue":
			q.kind = word[3:]
		case "is:open", "is:closed":
			q.state = word[3:]
		default:
			terms = append(terms, word)
		}
	}
	if len(terms) == 1 {
		value := strings.TrimPrefix(terms[0], "#")
		if strings.Contains(value, "://") {
			m := ghPRLink.FindStringSubmatch(value)
			if m == nil || !strings.EqualFold(m[1], repo) {
				return q, rpcError("invalid_argument", "Enter a GitHub issue or pull request URL for this repository")
			}
			value = m[2]
		}
		if n, err := strconv.Atoi(value); err == nil && n > 0 {
			q.number = n
			return q, nil
		}
	}
	// Only picker qualifiers have syntax. Keep repo:, OR and other input literal.
	var search strings.Builder
	search.WriteString("repo:" + repo)
	if q.kind != "" {
		search.WriteString(" is:" + q.kind)
	}
	if q.state != "" {
		search.WriteString(" is:" + q.state)
	}
	for _, term := range terms {
		search.WriteString(` "`)
		search.WriteString(term)
		search.WriteByte('"')
	}
	q.search = search.String()
	return q, nil
}

func (s *runtimeServer) githubWorkItems(ctx context.Context, params json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Repo  string `json:"repo"`
		Query string `json:"query"`
		Limit int    `json:"limit"`
		Page  int    `json:"page"`
	}
	if json.Unmarshal(params, &p) != nil || strings.TrimSpace(p.Repo) == "" || p.Limit < 0 || p.Page < 0 {
		return nil, rpcError("invalid_argument", "Expected a repository and valid GitHub search options")
	}
	if p.Limit == 0 {
		p.Limit = 20
	}
	p.Query = strings.TrimSpace(p.Query)
	if len(p.Query) > 256 || strings.ContainsAny(p.Query, "\"\\\r\n\x00") {
		return nil, rpcError("invalid_argument", "Enter plain search text or an issue or pull request number")
	}
	var dir, root string
	if r, ok := s.catalog.findLocalRepo(p.Repo); ok && isLocalRepo(r) && r.Kind != "folder" {
		dir, root = r.Path, r.Path
	} else {
		wt, err := s.catalog.resolveGitWorktreePath(ctx, p.Repo)
		if err != nil {
			return nil, err
		}
		r, ok := s.catalog.findLocalRepo("id:" + wt.RepoID)
		if !ok || !isLocalRepo(r) {
			return nil, rpcError("invalid_argument", "Expected a local Git worktree")
		}
		dir, root = wt.Path, r.Path
	}
	repo := readWorkspaceGit(dir, root).repo
	owner, name, _ := strings.Cut(repo, "/")
	if !ghLoginText.MatchString(owner) || name == "." || name == ".." || name == "" {
		return nil, rpcError("invalid_argument", "This workspace needs a github.com origin")
	}
	identity := map[string]string{"owner": owner, "repo": name}
	items := []orcarpc.GitHubThreadSource{}
	result := map[string]any{"items": items, "sources": map[string]any{"issues": identity, "prs": identity}}
	paging := fmt.Sprintf("sort=updated&per_page=%d&page=%d", min(p.Limit, 100), max(p.Page, 1))
	path := "repos/" + repo + "/issues"
	query, queryErr := parseGithubPickerQuery(repo, p.Query)
	if queryErr != nil {
		return nil, queryErr
	}
	single := query.number > 0
	switch {
	case single:
		path += "/" + strconv.Itoa(query.number)
	case p.Query == "":
		path += "?state=open&direction=desc&" + paging
	default:
		path = "search/issues?q=" + url.QueryEscape(query.search) + "&order=desc&" + paging
	}
	if login, why := s.githubLogin(ctx); login == "" {
		if why == "" {
			why = errGhRateLimited.Error()
		}
		return nil, rpcError("integration_not_connected", why)
	}
	reply, err := s.ghCall(ctx, ghRequest{Path: path})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	if reply.Status == 404 && single {
		return result, nil
	}
	if reply.Status == 401 {
		return nil, rpcError("integration_not_connected", "Sign in with gh auth login on this computer")
	}
	if reply.Status != 200 {
		return nil, rpcError("runtime_error", fmt.Sprintf("GitHub could not read %s (HTTP %d)", repo, reply.Status))
	}
	var rows []githubIssueRow
	switch {
	case single:
		rows = make([]githubIssueRow, 1)
		err = json.Unmarshal(reply.Body, &rows[0])
	case p.Query == "":
		err = json.Unmarshal(reply.Body, &rows)
	default:
		var hits struct {
			Items []githubIssueRow `json:"items"`
		}
		err = json.Unmarshal(reply.Body, &hits)
		rows = hits.Items
	}
	if err != nil || rows == nil {
		return nil, rpcError("runtime_error", "Could not decode GitHub work items")
	}
	for _, row := range rows {
		if (single && row.Number != query.number) || (query.state != "" && row.State != query.state) {
			continue
		}
		if source, ok := row.source(repo); ok && (query.kind == "" || source.Kind == query.kind) {
			items = append(items, source)
		}
	}
	result["items"] = items
	return result, nil
}
