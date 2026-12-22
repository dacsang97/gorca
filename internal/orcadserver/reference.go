package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type referenceAttachment struct {
	Provider                 string          `json:"provider"`
	Type                     string          `json:"type"`
	Number                   int64           `json:"number"`
	Identifier               string          `json:"identifier,omitempty"`
	Title                    string          `json:"title,omitempty"`
	URL                      string          `json:"url,omitempty"`
	RepoID                   string          `json:"repoId,omitempty"`
	LinearIdentifier         string          `json:"linearIdentifier,omitempty"`
	JiraIdentifier           string          `json:"jiraIdentifier,omitempty"`
	LinearWorkspaceID        string          `json:"linearWorkspaceId,omitempty"`
	LinearOrganizationURLKey string          `json:"linearOrganizationUrlKey,omitempty"`
	TaskSourceContext        json.RawMessage `json:"taskSourceContext,omitempty"`
	Origins                  json.RawMessage `json:"origins,omitempty"`
}

type referenceWorkspace struct {
	row         orcarpc.WorktreeInfo
	kind        string
	name        string
	repo        string
	attachments []referenceAttachment
	legacy      []referenceAttachment
}

type referenceQuery struct {
	kind     string
	identity string
	route    string
	key      string
}

var (
	referenceLinearIssue = regexp.MustCompile(`^/([^/]+)/issue/([^/]+)(?:/.*)?$`)
	referenceJiraIssue   = regexp.MustCompile(`^(.*?)/browse/([A-Za-z][A-Za-z0-9_]*-[0-9]+)(?:/.*)?$`)
	referenceGitLab      = regexp.MustCompile(`^(/.+)/-/((?:merge_requests|issues|work_items))/([0-9]+)(?:/.*)?$`)
	referenceAzurePR     = regexp.MustCompile(`^((?:/.+)?/_git/[^/]+)/pullrequest/([0-9]+)(?:/.*)?$`)
	referenceBitbucketPR = regexp.MustCompile(`^(/.+)/pull-requests/([0-9]+)(?:/.*)?$`)
	referenceGitRoute    = regexp.MustCompile(`^(/[^/]+/[^/]+)/(pull|pulls|issues)/([0-9]+)(?:/.*)?$`)
	referenceIssueKey    = regexp.MustCompile(`(?i)^[A-Z][A-Z0-9_]*-[0-9]+$`)
	referenceIssueRoute  = regexp.MustCompile(`^(/[^/]+/[^/]+)/issues/([0-9]+)(?:/.*)?$`)
	gitLabWorkItem       = regexp.MustCompile(`/-/work_items/([0-9]+)$`)
	bitbucketRepoPath    = regexp.MustCompile(`/(?:projects|users)/[^/]+/repos/[^/]+$`)
)

func (s *runtimeServer) referenceList(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var params struct {
		Worktree string `json:"worktree"`
		CWD      string `json:"cwd"`
	}
	if json.Unmarshal(raw, &params) != nil || strings.TrimSpace(params.Worktree) == "" {
		return nil, rpcError("invalid_argument", "Missing worktree selector")
	}
	workspaces, rpcErr := s.referenceWorkspaces(ctx)
	if rpcErr != nil {
		return nil, rpcErr
	}
	selected, rpcErr := selectReferenceWorkspace(workspaces, strings.TrimSpace(params.Worktree), params.CWD, s.catalog.currentWorkspace())
	if rpcErr != nil {
		return nil, rpcErr
	}
	return map[string]any{
		"worktree":   selected.workspacePayload(),
		"references": selected.referenceEntries(),
	}, nil
}

func (s *runtimeServer) referenceFind(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var params struct {
		Query           string `json:"query"`
		Worktree        string `json:"worktree"`
		CWD             string `json:"cwd"`
		Repo            string `json:"repo"`
		IncludeArchived bool   `json:"includeArchived"`
		Limit           *int   `json:"limit"`
	}
	if json.Unmarshal(raw, &params) != nil || strings.TrimSpace(params.Query) == "" {
		return nil, rpcError("invalid_argument", "Missing reference URL or issue key")
	}
	if params.Worktree != "" && params.Repo != "" {
		return nil, rpcError("invalid_argument", "--repo and --worktree cannot be combined")
	}
	limit := 50
	if params.Limit != nil {
		if *params.Limit < 1 {
			return nil, rpcError("invalid_argument", "Reference limit must be a positive integer")
		}
		limit = *params.Limit
	}
	query, err := parseReferenceQuery(params.Query)
	if err != nil {
		return nil, rpcError("invalid_argument", err.Error())
	}

	workspaces, rpcErr := s.referenceWorkspaces(ctx)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if params.Worktree != "" {
		selected, selectErr := selectReferenceWorkspace(workspaces, params.Worktree, params.CWD, s.catalog.currentWorkspace())
		if selectErr != nil {
			return nil, selectErr
		}
		workspaces = []referenceWorkspace{selected}
	} else if params.Repo != "" {
		if _, found := s.catalog.findLocalRepo(params.Repo); !found {
			return nil, rpcError("repo_not_found", "Repository not found")
		}
		filtered := make([]referenceWorkspace, 0, len(workspaces))
		for _, row := range workspaces {
			if row.kind == "worktree" && referenceRepoMatches(s.catalog.currentRepos(), row.row.RepoID, params.Repo) {
				filtered = append(filtered, row)
			}
		}
		workspaces = filtered
	}

	matches := make([]map[string]any, 0)
	matchedWorkspaces := 0
	truncated := false
	agentsByWorktree := make(map[string][]orcarpc.WorktreeAgentRow)
	for _, candidate := range workspaces {
		if candidate.row.ArchivedFlag() && !params.IncludeArchived && params.Worktree == "" {
			continue
		}
		var references []map[string]any
		for _, item := range candidate.attachments {
			if !referenceMatches(item, query) {
				continue
			}
			reference := attachmentMap(item)
			reference["key"] = referenceIdentity(item)
			references = append(references, reference)
		}
		if len(references) == 0 {
			continue
		}
		if matchedWorkspaces == limit {
			truncated = true
			break
		}
		matchedWorkspaces++
		workspaceResult := map[string]any{
			"id":       candidate.row.ID,
			"name":     candidate.name,
			"repo":     candidate.repo,
			"kind":     candidate.kind,
			"archived": candidate.row.ArchivedFlag(),
		}
		if candidate.row.HostID != "" {
			workspaceResult["hostId"] = candidate.row.HostID
		}
		agents, known := agentsByWorktree[candidate.row.ID]
		if !known {
			agents = s.referenceAgentRows(ctx, candidate.row.ID)
			agentsByWorktree[candidate.row.ID] = agents
		}
		for _, reference := range references {
			item := referenceAttachment{}
			key, _ := reference["key"].(string)
			for _, candidateItem := range candidate.attachments {
				if referenceIdentity(candidateItem) == key {
					item = candidateItem
					break
				}
			}
			matches = append(matches, map[string]any{
				"reference": reference,
				"workspace": workspaceResult,
				"agents":    referenceAgentMatches(agents, item, candidate.row.HostID),
			})
		}
	}
	if matches == nil {
		matches = []map[string]any{}
	}
	scope := map[string]any{"source": "stored-metadata", "includeArchived": params.IncludeArchived}
	if params.Worktree != "" {
		scope["worktree"] = params.Worktree
	}
	if params.Repo != "" {
		scope["repo"] = params.Repo
	}
	return map[string]any{
		"kind":      "reference_matches",
		"query":     params.Query,
		"scope":     scope,
		"truncated": truncated,
		"matches":   matches,
	}, nil
}

func (s *runtimeServer) referenceAgentRows(ctx context.Context, worktreeID string) []orcarpc.WorktreeAgentRow {
	if s.terminal == nil {
		return []orcarpc.WorktreeAgentRow{}
	}
	ps := s.buildWorktreePS(ctx, worktreeID)
	worktrees, ok := ps["worktrees"].([]orcarpc.WorktreePSSummary)
	if !ok {
		return []orcarpc.WorktreeAgentRow{}
	}
	for _, worktree := range worktrees {
		if workspace.WorktreeIDsEqual(worktree.WorktreeID, worktreeID) {
			if worktree.Agents == nil {
				return []orcarpc.WorktreeAgentRow{}
			}
			return worktree.Agents
		}
	}
	return []orcarpc.WorktreeAgentRow{}
}

func referenceAgentMatches(rows []orcarpc.WorktreeAgentRow, item referenceAttachment, hostID string) []map[string]any {
	if hostID == "" {
		hostID = "local"
	}
	var origins []struct {
		HostID    string `json:"hostId"`
		Agent     string `json:"agent"`
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(item.Origins, &origins)
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		liveness := "unverifiable"
		if row.HasLivePty {
			liveness = "live"
		}
		linked := false
		for _, origin := range origins {
			originHost := origin.HostID
			if originHost == "" {
				originHost = "local"
			}
			if origin.SessionID != "" && origin.SessionID == row.OrcaSessionID && originHost == hostID && (origin.Agent == "" || origin.Agent == row.AgentType) {
				linked = true
				break
			}
		}
		agent := map[string]any{"linked": linked, "liveness": liveness}
		if row.Address != "" {
			agent["terminal"] = row.Address
		}
		if row.AgentType != "" {
			agent["agent"] = row.AgentType
		}
		if row.PaneKey != "" {
			agent["paneKey"] = row.PaneKey
		}
		if row.OrcaSessionID != "" {
			agent["sessionId"] = row.OrcaSessionID
		}
		result = append(result, agent)
	}
	return result
}

func (s *runtimeServer) referenceWorkspaces(ctx context.Context) ([]referenceWorkspace, *orcarpc.RPCError) {
	listed, rpcErr := s.catalog.listWorktrees(ctx, "", 0)
	if rpcErr != nil {
		return nil, rpcErr
	}
	ws := s.catalog.currentWorkspace()
	repos := s.catalog.currentRepos()
	groups := make(map[string]string, len(ws.ProjectGroups))
	for _, group := range ws.ProjectGroups {
		groups[group.ID] = group.Name
	}
	folders := make(map[string]profile.FolderWorkspace, len(ws.FolderWorkspaces))
	for _, folder := range ws.FolderWorkspaces {
		folders[folder.ID] = folder
	}
	result := make([]referenceWorkspace, 0, len(listed.Worktrees))
	for _, row := range listed.Worktrees {
		kind := "worktree"
		name := firstNonempty(row.DisplayName, row.Name, row.Branch, filepath.Base(row.Path))
		repoName := firstNonempty(row.RepoName, repoLabel(repos, row.RepoID))
		meta := worktreeReferenceMeta(ws, row)
		if id, ok := strings.CutPrefix(row.ID, "folder:"); ok {
			kind = "folder"
			if folder, found := folders[id]; found {
				name = firstNonempty(folder.Name, name)
				repoName = firstNonempty(groups[folder.ProjectGroupID], folder.ProjectGroupID)
				meta = payloadFields(folder.Payload)
			}
		}
		legacy := legacyReferenceAttachments(meta)
		items := workspaceReferenceAttachments(meta)
		for _, old := range legacy {
			if !slicesContainsMatchingAttachment(items, old) {
				items = append(items, old)
			}
		}
		result = append(result, referenceWorkspace{
			row:         row,
			kind:        kind,
			name:        name,
			repo:        repoName,
			attachments: items,
			legacy:      legacy,
		})
	}
	return result, nil
}

func (r referenceWorkspace) workspacePayload() map[string]any {
	raw, _ := json.Marshal(r.row)
	var payload map[string]any
	_ = json.Unmarshal(raw, &payload)
	payload["kind"] = r.kind
	payload["name"] = r.name
	payload["repo"] = r.repo
	payload["linkedItems"] = attachmentMaps(r.attachments)
	return payload
}

func (r referenceWorkspace) referenceEntries() []map[string]any {
	entries := make([]map[string]any, 0, len(r.attachments))
	for _, item := range r.attachments {
		entry := attachmentMap(item)
		entry["key"] = referenceIdentity(item)
		entry["selected"] = slicesContainsMatchingAttachment(r.legacy, item)
		entries = append(entries, entry)
	}
	return entries
}

func selectReferenceWorkspace(rows []referenceWorkspace, selector, cwd string, ws profile.Workspace) (referenceWorkspace, *orcarpc.RPCError) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return referenceWorkspace{}, rpcError("invalid_argument", "Missing worktree selector")
	}
	var matches []referenceWorkspace
	if selector == "current" {
		if strings.TrimSpace(cwd) == "" {
			return referenceWorkspace{}, rpcError("invalid_argument", "Current workspace requires a local working directory")
		}
		for _, row := range rows {
			if row.row.HostID == "" || row.row.HostID == "local" {
				if pathContains(row.row.Path, cwd) {
					matches = append(matches, row)
				}
			}
		}
		longest := -1
		for _, row := range matches {
			longest = max(longest, len(row.row.Path))
		}
		if longest >= 0 {
			filtered := matches[:0]
			for _, row := range matches {
				if len(row.row.Path) == longest {
					filtered = append(filtered, row)
				}
			}
			matches = filtered
		}
	} else if selector == "active" {
		for _, row := range rows {
			if row.row.Active {
				matches = append(matches, row)
			}
		}
	} else {
		kind, value, prefixed := strings.Cut(selector, ":")
		if !prefixed {
			kind, value = "", selector
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return referenceWorkspace{}, rpcError("invalid_argument", "Selector needs a value")
		}
		for _, row := range rows {
			match := false
			switch kind {
			case "id":
				match = workspace.WorktreeIDsEqual(row.row.ID, value)
			case "path":
				match = workspace.PathsEqual(row.row.Path, value)
			case "name":
				match = row.name == value
			case "branch":
				match = strings.TrimPrefix(row.row.Branch, "refs/heads/") == strings.TrimPrefix(value, "refs/heads/")
			case "identity":
				match = referenceWorktreeIdentity(ws, row.row) == value
			case "":
				match = workspace.WorktreeIDsEqual(row.row.ID, value) || workspace.PathsEqual(row.row.Path, value) || strings.TrimPrefix(row.row.Branch, "refs/heads/") == strings.TrimPrefix(value, "refs/heads/")
			}
			if match {
				matches = append(matches, row)
			}
		}
	}
	if len(matches) == 0 {
		return referenceWorkspace{}, rpcError("worktree_not_found", "No workspace matches "+selector)
	}
	if len(matches) > 1 && (selector == "current" || strings.HasPrefix(selector, "path:")) {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return referenceWorkspace{}, rpcError("selector_ambiguous", "Several workspaces match "+selector)
	}
	return matches[0], nil
}

func worktreeReferenceMeta(ws profile.Workspace, row orcarpc.WorktreeInfo) map[string]json.RawMessage {
	for id, meta := range ws.WorktreeMeta {
		if workspace.WorktreeIDsEqual(id, row.ID) {
			return payloadFields(meta.Payload)
		}
	}
	for alias, keys := range ws.WorktreeIdentityAliases {
		if !strings.HasPrefix(alias, "local|") || !workspace.WorktreeIDsEqual(strings.TrimPrefix(alias, "local|"), row.ID) || len(keys) != 1 {
			continue
		}
		if meta, ok := ws.WorktreeMetaByIdentity[keys[0]]; ok {
			return payloadFields(meta.Payload)
		}
	}
	return map[string]json.RawMessage{}
}

func referenceWorktreeIdentity(ws profile.Workspace, row orcarpc.WorktreeInfo) string {
	meta := worktreeReferenceMeta(ws, row)
	var instanceID, hostID string
	_ = json.Unmarshal(meta["instanceId"], &instanceID)
	_ = json.Unmarshal(meta["hostId"], &hostID)
	if instanceID == "" {
		return ""
	}
	if hostID == "" {
		hostID = "local"
	}
	return workspace.WorktreeIdentityKey(hostID, instanceID)
}

func pathContains(root, candidate string) bool {
	if root == "" || candidate == "" {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
		candidate = resolved
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	candidateAbs, err := filepath.Abs(candidate)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, candidateAbs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func referenceRepoMatches(repos []orcarpc.RepoInfo, repoID, selector string) bool {
	for _, repo := range repos {
		if repo.ID == repoID && repoMatchesSelector(repo, selector) {
			return true
		}
	}
	return false
}

func repoLabel(repos []orcarpc.RepoInfo, id string) string {
	for _, repo := range repos {
		if repo.ID == id {
			return repo.Label()
		}
	}
	return id
}

func payloadFields(raw json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return map[string]json.RawMessage{}
	}
	return fields
}

func workspaceReferenceAttachments(meta map[string]json.RawMessage) []referenceAttachment {
	return decodeReferenceAttachments(meta["linkedItems"], false)
}

func legacyReferenceAttachments(meta map[string]json.RawMessage) []referenceAttachment {
	items := make([]referenceAttachment, 0)
	var linkedWorkItem map[string]json.RawMessage
	_ = json.Unmarshal(meta["linkedWorkItem"], &linkedWorkItem)
	if linkedWorkItem != nil {
		if len(linkedWorkItem["taskSourceContext"]) == 0 {
			linkedWorkItem["taskSourceContext"] = meta["linkedTaskSourceContext"]
		}
		if item, ok := decodeReferenceAttachment(linkedWorkItem, false); ok {
			if item.Provider == "linear" {
				var linearIssue, workspaceID, orgKey string
				_ = json.Unmarshal(meta["linkedLinearIssue"], &linearIssue)
				_ = json.Unmarshal(meta["linkedLinearIssueWorkspaceId"], &workspaceID)
				_ = json.Unmarshal(meta["linkedLinearIssueOrganizationUrlKey"], &orgKey)
				item.LinearIdentifier = firstNonempty(linearIssue, item.LinearIdentifier)
				item.Identifier = firstNonempty(linearIssue, item.Identifier)
				item.LinearWorkspaceID = firstNonempty(workspaceID, item.LinearWorkspaceID)
				item.LinearOrganizationURLKey = firstNonempty(orgKey, item.LinearOrganizationURLKey)
			}
			items = append(items, item)
		}
	}
	for _, slot := range []struct {
		field, provider, kind string
	}{
		{"linkedIssue", "github", "issue"},
		{"linkedPR", "github", "pr"},
		{"linkedGitLabMR", "gitlab", "mr"},
		{"linkedGitLabIssue", "gitlab", "issue"},
		{"linkedBitbucketPR", "bitbucket", "pr"},
		{"linkedAzureDevOpsPR", "azure-devops", "pr"},
		{"linkedGiteaPR", "gitea", "pr"},
	} {
		var number int64
		if json.Unmarshal(meta[slot.field], &number) == nil && number > 0 {
			items = append(items, referenceAttachment{Provider: slot.provider, Type: slot.kind, Number: number})
		}
	}
	var linearIssue, workspaceID, orgKey string
	_ = json.Unmarshal(meta["linkedLinearIssue"], &linearIssue)
	_ = json.Unmarshal(meta["linkedLinearIssueWorkspaceId"], &workspaceID)
	_ = json.Unmarshal(meta["linkedLinearIssueOrganizationUrlKey"], &orgKey)
	if linearIssue = strings.TrimSpace(linearIssue); linearIssue != "" {
		items = append(items, referenceAttachment{Provider: "linear", Type: "issue", Identifier: linearIssue, LinearIdentifier: linearIssue, LinearWorkspaceID: workspaceID, LinearOrganizationURLKey: orgKey})
	}
	return normalizeReferenceAttachments(items)
}

func decodeReferenceAttachments(raw json.RawMessage, strict bool) []referenceAttachment {
	if len(raw) == 0 || string(raw) == "null" {
		if strict {
			return nil
		}
		return []referenceAttachment{}
	}
	var values []map[string]json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		if strict {
			return nil
		}
		return []referenceAttachment{}
	}
	items := make([]referenceAttachment, 0, len(values))
	for _, value := range values {
		if item, ok := decodeReferenceAttachment(value, strict); ok {
			items = append(items, item)
		} else if strict {
			return nil
		}
	}
	return normalizeReferenceAttachments(items)
}

func decodeReferenceAttachment(value map[string]json.RawMessage, strict bool) (referenceAttachment, bool) {
	var item referenceAttachment
	if value == nil || json.Unmarshal(value["provider"], &item.Provider) != nil || json.Unmarshal(value["type"], &item.Type) != nil || json.Unmarshal(value["number"], &item.Number) != nil {
		return referenceAttachment{}, false
	}
	_ = json.Unmarshal(value["identifier"], &item.Identifier)
	_ = json.Unmarshal(value["title"], &item.Title)
	_ = json.Unmarshal(value["url"], &item.URL)
	_ = json.Unmarshal(value["repoId"], &item.RepoID)
	_ = json.Unmarshal(value["linearIdentifier"], &item.LinearIdentifier)
	_ = json.Unmarshal(value["jiraIdentifier"], &item.JiraIdentifier)
	_ = json.Unmarshal(value["linearWorkspaceId"], &item.LinearWorkspaceID)
	_ = json.Unmarshal(value["linearOrganizationUrlKey"], &item.LinearOrganizationURLKey)
	item.TaskSourceContext = nonNullJSON(value["taskSourceContext"])
	item.Origins = nonNullJSON(value["origins"])
	item.Identifier = strings.TrimSpace(item.Identifier)
	item.Title = strings.TrimSpace(item.Title)
	item.URL = strings.TrimSpace(item.URL)
	item.RepoID = strings.TrimSpace(item.RepoID)
	item.LinearIdentifier = strings.TrimSpace(item.LinearIdentifier)
	item.JiraIdentifier = strings.TrimSpace(item.JiraIdentifier)
	item.LinearWorkspaceID = strings.TrimSpace(item.LinearWorkspaceID)
	item.LinearOrganizationURLKey = strings.TrimSpace(item.LinearOrganizationURLKey)
	if item.Identifier == "" {
		item.Identifier = firstNonempty(item.LinearIdentifier, item.JiraIdentifier)
	}
	if !validReferenceAttachment(item) {
		return referenceAttachment{}, false
	}
	return item, true
}

func validReferenceAttachment(item referenceAttachment) bool {
	providers := map[string]bool{"github": true, "gitlab": true, "linear": true, "jira": true, "bitbucket": true, "azure-devops": true, "gitea": true}
	if !providers[item.Provider] || item.Number < 0 || item.Number > 9007199254740991 {
		return false
	}
	if item.Type != "issue" && item.Type != "pr" && item.Type != "mr" {
		return false
	}
	if (item.Provider == "linear" || item.Provider == "jira") && item.Type != "issue" {
		return false
	}
	if item.Type == "mr" && item.Provider != "gitlab" {
		return false
	}
	if item.Number == 0 && (item.Provider != "linear" && item.Provider != "jira" || firstNonempty(item.Identifier, item.LinearIdentifier, item.JiraIdentifier) == "") {
		return false
	}
	if item.URL != "" {
		u, err := url.Parse(item.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return false
		}
	}
	return true
}

func nonNullJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}

func normalizeReferenceAttachments(items []referenceAttachment) []referenceAttachment {
	byKey := make(map[string]referenceAttachment, len(items))
	order := make([]string, 0, len(items))
	for _, item := range items {
		if !validReferenceAttachment(item) {
			continue
		}
		key := referenceDedupeKey(item)
		previous, exists := byKey[key]
		if !exists {
			order = append(order, key)
		}
		byKey[key] = mergeReferenceAttachment(previous, item)
	}
	result := make([]referenceAttachment, 0, len(order))
	for _, key := range order {
		result = append(result, byKey[key])
	}
	return result
}

func mergeReferenceAttachment(previous, item referenceAttachment) referenceAttachment {
	if item.Identifier != "" {
		previous.Identifier = item.Identifier
	}
	if item.Title != "" {
		previous.Title = item.Title
	}
	if item.URL != "" {
		previous.URL = item.URL
	}
	if item.RepoID != "" {
		previous.RepoID = item.RepoID
	}
	if item.LinearIdentifier != "" {
		previous.LinearIdentifier = item.LinearIdentifier
	}
	if item.JiraIdentifier != "" {
		previous.JiraIdentifier = item.JiraIdentifier
	}
	if item.LinearWorkspaceID != "" {
		previous.LinearWorkspaceID = item.LinearWorkspaceID
	}
	if item.LinearOrganizationURLKey != "" {
		previous.LinearOrganizationURLKey = item.LinearOrganizationURLKey
	}
	if len(item.TaskSourceContext) > 0 {
		previous.TaskSourceContext = item.TaskSourceContext
	}
	if len(item.Origins) > 0 {
		previous.Origins = item.Origins
	}
	if previous.Provider == "" {
		previous.Provider = item.Provider
	}
	if previous.Type == "" {
		previous.Type = item.Type
	}
	if previous.Number == 0 {
		previous.Number = item.Number
	}
	return previous
}

func (item referenceAttachment) identifierOrNumber() string {
	if id := firstNonempty(item.Identifier, item.LinearIdentifier, item.JiraIdentifier); id != "" {
		return id
	}
	return strconv.FormatInt(item.Number, 10)
}

func slicesContainsMatchingAttachment(items []referenceAttachment, target referenceAttachment) bool {
	if len(items) == 0 {
		return false
	}
	identity := referenceIdentity(target)
	for _, item := range items {
		if referenceIdentity(item) == identity {
			return true
		}
		if item.Provider == target.Provider && item.Type == target.Type && item.identifierOrNumber() == target.identifierOrNumber() {
			return true
		}
	}
	return false
}

func attachmentMap(item referenceAttachment) map[string]any {
	raw, _ := json.Marshal(item)
	var value map[string]any
	_ = json.Unmarshal(raw, &value)
	return value
}

func attachmentMaps(items []referenceAttachment) []map[string]any {
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		result = append(result, attachmentMap(item))
	}
	return result
}

func referenceIdentity(item referenceAttachment) string {
	if identity := provenReferenceIdentity(item); identity != "" {
		return identity
	}
	return legacyReferenceIdentity(item)
}

func referenceContext(raw json.RawMessage) string {
	var normalized any
	if len(raw) == 0 || json.Unmarshal(raw, &normalized) != nil {
		return ""
	}
	data, _ := json.Marshal(normalized)
	return string(data)
}

func legacyReferenceIdentity(item referenceAttachment) string {
	// Legacy keys distinguish a numeric issue number from a string identifier.
	identifier := any(item.Number)
	if value := firstNonempty(item.Identifier, item.LinearIdentifier, item.JiraIdentifier); value != "" {
		identifier = value
	}
	data, _ := json.Marshal([]any{"legacy", item.Provider, item.Type, identifier, referenceContext(item.TaskSourceContext), item.RepoID, item.LinearWorkspaceID, item.LinearOrganizationURLKey, item.URL})
	return string(data)
}

func referenceDedupeKey(item referenceAttachment) string {
	if proven := provenReferenceIdentity(item); proven != "" {
		data, _ := json.Marshal([]string{proven, referenceContext(item.TaskSourceContext)})
		return string(data)
	}
	return legacyReferenceIdentity(item)
}

func provenReferenceIdentity(item referenceAttachment) string {
	if item.URL == "" {
		return ""
	}
	parsed, err := parseReferenceURL(item.URL, item.Provider)
	if err != nil || parsed.Provider != item.Provider || parsed.Type != item.Type {
		return ""
	}
	if parsed.Identifier != "" {
		if !strings.EqualFold(parsed.Identifier, firstNonempty(item.Identifier, item.LinearIdentifier, item.JiraIdentifier)) {
			return ""
		}
	} else if parsed.Number != item.Number {
		return ""
	}
	u, err := url.Parse(parsed.URL)
	if err != nil {
		return ""
	}
	path := u.EscapedPath()
	if item.Provider == "github" || item.Provider == "gitlab" || item.Provider == "gitea" {
		path = strings.ToLower(path)
	}
	if item.Provider == "gitlab" {
		path = gitLabWorkItem.ReplaceAllString(path, "/-/issues/$1")
	}
	data, _ := json.Marshal([]string{item.Provider, item.Type, strings.ToLower(u.Host), path})
	return string(data)
}

func parseReferenceURL(value, providerHint string) (referenceAttachment, error) {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return referenceAttachment{}, fmt.Errorf("Reference URLs must use HTTP or HTTPS and must not contain credentials.")
	}
	u.RawQuery, u.Fragment = "", ""
	u.Path = strings.TrimRight(u.Path, "/")
	host := strings.ToLower(u.Hostname())
	if strings.HasPrefix(host, "www.") {
		candidate := strings.TrimPrefix(host, "www.")
		if knownReferenceProvider(candidate) != "" {
			u.Host = strings.TrimPrefix(u.Host, "www.")
			host = candidate
		}
	}
	u.Host = strings.ToLower(u.Host)
	path := u.EscapedPath()
	item := referenceAttachment{URL: u.String()}
	provider := knownReferenceProvider(host)
	if provider == "" {
		provider = providerHint
	}
	if host == "linear.app" {
		if match := referenceLinearIssue.FindStringSubmatch(u.Path); match != nil {
			org, identifier := strings.ToLower(match[1]), strings.ToUpper(match[2])
			u.Path = "/" + org + "/issue/" + identifier
			item.Provider, item.Type, item.Number = "linear", "issue", 0
			item.Identifier, item.LinearIdentifier, item.LinearOrganizationURLKey = identifier, identifier, org
			item.URL = u.String()
			return item, nil
		}
	}
	if (providerHint == "" || providerHint == "jira") && !strings.Contains(path, "/repos/") {
		if match := referenceJiraIssue.FindStringSubmatch(u.Path); match != nil {
			key := strings.ToUpper(match[2])
			u.Path = match[1] + "/browse/" + key
			item.Provider, item.Type, item.Number = "jira", "issue", 0
			item.Identifier, item.JiraIdentifier = key, key
			item.URL = u.String()
			return item, nil
		}
	}
	if match := referenceGitLab.FindStringSubmatch(path); match != nil && host != "github.com" && host != "linear.app" {
		number, ok := referenceNumber(match[3])
		if !ok {
			return referenceAttachment{}, fmt.Errorf("Reference numbers must be positive safe integers.")
		}
		typeName := "issue"
		if match[2] == "merge_requests" {
			typeName = "mr"
		}
		u.Path = match[1] + "/-/" + match[2] + "/" + match[3]
		item.Provider, item.Type, item.Number = "gitlab", typeName, number
		item.URL = u.String()
		return item, nil
	}
	if match := referenceAzurePR.FindStringSubmatch(path); match != nil {
		number, ok := referenceNumber(match[2])
		if !ok {
			return referenceAttachment{}, fmt.Errorf("Reference numbers must be positive safe integers.")
		}
		u.Path = match[1] + "/pullrequest/" + match[2]
		item.Provider, item.Type, item.Number = "azure-devops", "pr", number
		item.URL = u.String()
		return item, nil
	}
	if match := referenceBitbucketPR.FindStringSubmatch(path); match != nil && (host == "bitbucket.org" || bitbucketRepoPath.MatchString(match[1]) || providerHint == "bitbucket") {
		number, ok := referenceNumber(match[2])
		if !ok {
			return referenceAttachment{}, fmt.Errorf("Reference numbers must be positive safe integers.")
		}
		u.Path = match[1] + "/pull-requests/" + match[2]
		item.Provider, item.Type, item.Number = "bitbucket", "pr", number
		item.URL = u.String()
		return item, nil
	}
	if match := referenceGitRoute.FindStringSubmatch(path); match != nil && host != "linear.app" && host != "gitlab.com" {
		routeProvider := provider
		if host == "github.com" || match[2] == "pull" {
			routeProvider = "github"
		}
		if host == "codeberg.org" || match[2] == "pulls" {
			routeProvider = "gitea"
		}
		if host == "bitbucket.org" {
			routeProvider = "bitbucket"
		}
		if routeProvider == "github" || routeProvider == "gitea" || routeProvider == "bitbucket" {
			if (match[2] == "pulls" && routeProvider != "gitea") || (match[2] == "pull" && routeProvider != "github") {
				return referenceAttachment{}, fmt.Errorf("The reference URL does not match its provider.")
			}
			number, ok := referenceNumber(match[3])
			if !ok {
				return referenceAttachment{}, fmt.Errorf("Reference numbers must be positive safe integers.")
			}
			typeName := "issue"
			if match[2] != "issues" {
				typeName = "pr"
			}
			u.Path = match[1] + "/" + match[2] + "/" + match[3]
			item.Provider, item.Type, item.Number = routeProvider, typeName, number
			item.URL = u.String()
			return item, nil
		}
	}
	return referenceAttachment{}, fmt.Errorf("Unsupported reference URL. Use a PR, MR or issue URL with an identifiable provider route.")
}

func knownReferenceProvider(host string) string {
	switch host {
	case "github.com":
		return "github"
	case "gitlab.com":
		return "gitlab"
	case "codeberg.org":
		return "gitea"
	case "bitbucket.org":
		return "bitbucket"
	case "dev.azure.com":
		return "azure-devops"
	case "linear.app":
		return "linear"
	default:
		return ""
	}
}

func referenceNumber(value string) (int64, bool) {
	number, err := strconv.ParseInt(value, 10, 64)
	return number, err == nil && number > 0 && number <= 9007199254740991
}

func parseReferenceQuery(value string) (referenceQuery, error) {
	value = strings.TrimSpace(value)
	if item, err := parseReferenceURL(value, ""); err == nil {
		return referenceQuery{kind: "url", identity: referenceIdentity(item)}, nil
	}
	if referenceIssueKey.MatchString(value) {
		return referenceQuery{kind: "issue-key", key: strings.ToUpper(value)}, nil
	}
	u, err := url.Parse(value)
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		path := u.EscapedPath()
		match := referenceIssueRoute.FindStringSubmatch(path)
		if match != nil {
			if _, ok := referenceNumber(match[2]); !ok {
				return referenceQuery{}, fmt.Errorf("Reference numbers must be positive safe integers.")
			}
			route, _ := json.Marshal([]string{strings.ToLower(u.Host), strings.ToLower(match[1] + "/issues/" + match[2])})
			return referenceQuery{kind: "issue-url", route: string(route)}, nil
		}
	}
	return referenceQuery{}, fmt.Errorf("Expected a full reference URL or issue key.")
}

func referenceMatches(item referenceAttachment, query referenceQuery) bool {
	switch query.kind {
	case "url":
		return referenceIdentity(item) == query.identity
	case "issue-key":
		return item.Type == "issue" && strings.ToUpper(firstNonempty(item.Identifier, item.LinearIdentifier, item.JiraIdentifier)) == query.key
	case "issue-url":
		if item.Provider != "github" && item.Provider != "gitea" {
			return false
		}
		identity := provenReferenceIdentity(item)
		if identity == "" {
			return false
		}
		var tuple []string
		if json.Unmarshal([]byte(identity), &tuple) != nil || len(tuple) != 4 {
			return false
		}
		route, _ := json.Marshal([]string{tuple[2], tuple[3]})
		return string(route) == query.route
	default:
		return false
	}
}

func applyWorkspaceAttachmentMutation(current map[string]json.RawMessage, updates map[string]json.RawMessage) (json.RawMessage, *orcarpc.RPCError) {
	requestedRaw, hasRequested := updates["linkedItems"]
	baseRaw, hasBase := updates["linkedItemsBase"]
	_, hasSelectionChanged := updates["linkedItemsSelectionChanged"]
	if !hasRequested {
		if hasBase || hasSelectionChanged {
			return nil, rpcError("invalid_argument", "linkedItems is required with a linked-items delta")
		}
		return nil, nil
	}
	requested := decodeReferenceAttachments(requestedRaw, true)
	if requested == nil {
		return nil, rpcError("invalid_argument", "Invalid linkedItems")
	}
	if !hasBase {
		encoded, _ := json.Marshal(requested)
		return encoded, nil
	}
	base := decodeReferenceAttachments(baseRaw, true)
	if base == nil {
		return nil, rpcError("invalid_argument", "Invalid linkedItemsBase")
	}
	currentItems := workspaceReferenceAttachments(current)
	for _, item := range legacyReferenceAttachments(current) {
		if !slicesContainsMatchingAttachment(currentItems, item) {
			currentItems = append(currentItems, item)
		}
	}
	merged := mergeWorkspaceAttachmentDelta(base, currentItems, requested)
	encoded, err := json.Marshal(merged)
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	return encoded, nil
}

func mergeWorkspaceAttachmentDelta(base, current, requested []referenceAttachment) []referenceAttachment {
	baseByKey := make(map[string]referenceAttachment, len(base))
	requestedByKey := make(map[string]referenceAttachment, len(requested))
	currentKeys := make(map[string]bool, len(current))
	for _, item := range current {
		currentKeys[referenceDedupeKey(item)] = true
	}
	baseKey := func(item referenceAttachment) string {
		key := referenceDedupeKey(item)
		if currentKeys[key] {
			return key
		}
		var matches []referenceAttachment
		for _, candidate := range current {
			if slicesContainsMatchingAttachment([]referenceAttachment{candidate}, item) {
				matches = append(matches, candidate)
			}
		}
		requestedVersions := 0
		for _, candidate := range requested {
			if slicesContainsMatchingAttachment([]referenceAttachment{candidate}, item) {
				requestedVersions++
			}
		}
		if len(matches) == 1 && (requestedVersions == 0 || requestedVersions == 1) {
			return referenceDedupeKey(matches[0])
		}
		return key
	}
	mutationKey := func(item referenceAttachment) string {
		key := referenceDedupeKey(item)
		if currentKeys[key] {
			return key
		}
		var previous []referenceAttachment
		for _, candidate := range base {
			if slicesContainsMatchingAttachment([]referenceAttachment{item}, candidate) {
				previous = append(previous, candidate)
			}
		}
		if len(previous) == 1 {
			versions := 0
			for _, candidate := range requested {
				if slicesContainsMatchingAttachment([]referenceAttachment{candidate}, previous[0]) {
					versions++
				}
			}
			if versions == 1 {
				return baseKey(previous[0])
			}
		}
		return key
	}
	for _, item := range base {
		baseByKey[baseKey(item)] = item
	}
	for _, item := range requested {
		requestedByKey[mutationKey(item)] = item
	}
	result := make([]referenceAttachment, 0, len(current)+len(requested))
	for _, item := range current {
		key := referenceDedupeKey(item)
		if _, existed := baseByKey[key]; existed {
			requestedItem, retained := requestedByKey[key]
			if !retained {
				continue
			}
			result = append(result, mergeChangedAttachment(item, baseByKey[key], requestedItem))
			continue
		}
		result = append(result, item)
	}
	for _, item := range requested {
		key := mutationKey(item)
		if _, wasInBase := baseByKey[key]; !wasInBase && !currentKeys[key] {
			result = append(result, item)
		}
	}
	return normalizeReferenceAttachments(result)
}

func mergeChangedAttachment(current, previous, requested referenceAttachment) referenceAttachment {
	if requested.Title != previous.Title {
		current.Title = requested.Title
	}
	if requested.URL != previous.URL {
		current.URL = requested.URL
	}
	if requested.RepoID != previous.RepoID {
		current.RepoID = requested.RepoID
	}
	if requested.Identifier != previous.Identifier {
		current.Identifier = requested.Identifier
	}
	if requested.LinearIdentifier != previous.LinearIdentifier {
		current.LinearIdentifier = requested.LinearIdentifier
	}
	if requested.JiraIdentifier != previous.JiraIdentifier {
		current.JiraIdentifier = requested.JiraIdentifier
	}
	if requested.LinearWorkspaceID != previous.LinearWorkspaceID {
		current.LinearWorkspaceID = requested.LinearWorkspaceID
	}
	if requested.LinearOrganizationURLKey != previous.LinearOrganizationURLKey {
		current.LinearOrganizationURLKey = requested.LinearOrganizationURLKey
	}
	if !jsonEqual(requested.TaskSourceContext, previous.TaskSourceContext) {
		current.TaskSourceContext = requested.TaskSourceContext
	}
	if len(requested.Origins) > 0 {
		current.Origins = requested.Origins
	}
	return current
}

func jsonEqual(a, b json.RawMessage) bool {
	var av, bv any
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return string(a) == string(b)
	}
	da, _ := json.Marshal(av)
	db, _ := json.Marshal(bv)
	return string(da) == string(db)
}
