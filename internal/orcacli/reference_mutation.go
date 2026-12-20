package orcacli

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type cliReferenceAttachment struct {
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

type cliReferenceEntry struct {
	cliReferenceAttachment
	Key      string `json:"key"`
	Selected bool   `json:"selected"`
}

type cliReferenceList struct {
	Worktree   json.RawMessage     `json:"worktree"`
	References []cliReferenceEntry `json:"references"`
}

var (
	cliLinearIssueURL = regexp.MustCompile(`^/([^/]+)/issue/([^/]+)(?:/.*)?$`)
	cliJiraIssueURL   = regexp.MustCompile(`^(.*?)/browse/([A-Za-z][A-Za-z0-9_]*-[0-9]+)(?:/.*)?$`)
	cliGitLabIssueURL = regexp.MustCompile(`^(/.+)/-/((?:merge_requests|issues|work_items))/([0-9]+)(?:/.*)?$`)
	cliAzurePRURL     = regexp.MustCompile(`^((?:/.+)?/_git/[^/]+)/pullrequest/([0-9]+)(?:/.*)?$`)
	cliBitbucketPRURL = regexp.MustCompile(`^(/.+)/pull-requests/([0-9]+)(?:/.*)?$`)
	cliGitReference   = regexp.MustCompile(`^(/[^/]+/[^/]+)/(pull|pulls|issues)/([0-9]+)(?:/.*)?$`)
	cliIssueKey       = regexp.MustCompile(`(?i)^[A-Z][A-Z0-9_]*-[0-9]+$`)
)

// runReferenceMutation applies the same linkedItems delta as Orca's reference CLI.
func runReferenceMutation(ctx context.Context, tr *cliTransport, key string, p map[string]any) (json.RawMessage, string, *CLIError) {
	operation := strings.TrimPrefix(key, "reference ")
	if operation != "add" && operation != "remove" {
		return nil, tr.runtimeID, newCLIError("invalid_argument", "Expected reference add or reference remove.", nil)
	}
	worktree, _ := p["worktree"].(string)
	if strings.TrimSpace(worktree) == "" {
		return nil, tr.runtimeID, newCLIError("invalid_argument", "Missing required --worktree.", nil)
	}
	urls := cliStringValues(p["url"])
	keys := cliStringValues(p["key"])
	inputs := make([]cliReferenceAttachment, 0, len(urls))
	inputByIdentity := make(map[string]cliReferenceAttachment)
	for _, value := range urls {
		var item cliReferenceAttachment
		var cliErr *CLIError
		if operation == "add" {
			item, cliErr = resolveCLIReferenceInput(ctx, tr, value, cliParamString(p, "referenceSite", "reference-site"))
		} else {
			item, cliErr = parseCLIReferenceURL(value, "")
			if cliErr != nil {
				cliErr.Message = "Remove URLs must be full issue, pull request or merge request links: " + cliErr.Message
			}
		}
		if cliErr != nil {
			return nil, tr.runtimeID, cliErr
		}
		identity := cliReferenceIdentity(item)
		inputByIdentity[identity] = mergeCLIReferenceAttachment(inputByIdentity[identity], item)
	}
	for _, item := range inputByIdentity {
		inputs = append(inputs, item)
	}
	if len(inputs) == 0 && len(keys) == 0 {
		message := "Pass at least one full URL or --key."
		if operation == "add" {
			message = "Pass at least one full URL or Jira issue key."
		}
		return nil, tr.runtimeID, newCLIError("invalid_argument", message, nil)
	}
	if operation == "add" && len(keys) > 0 {
		return nil, tr.runtimeID, newCLIError("invalid_argument", "--key is only supported by reference remove.", nil)
	}

	if err := assertReferenceWriteSupport(ctx, tr); err != nil {
		return nil, tr.runtimeID, err
	}
	readParams := map[string]any{"worktree": worktree}
	if cwd := cliParamString(p, "cwd"); cwd != "" {
		readParams["cwd"] = cwd
	}
	beforeRaw, runtimeID, callErr := callReferenceRPC(ctx, tr, "reference.list", readParams)
	if callErr != nil {
		return nil, runtimeID, callErr
	}
	var before cliReferenceList
	if json.Unmarshal(beforeRaw, &before) != nil || len(before.Worktree) == 0 {
		return nil, runtimeID, newCLIError("invalid_runtime_response", "The runtime returned an invalid reference list.", nil)
	}
	var workspace struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		Identity struct {
			Key string `json:"key"`
		} `json:"identity"`
	}
	if json.Unmarshal(before.Worktree, &workspace) != nil || workspace.ID == "" {
		return nil, runtimeID, newCLIError("invalid_runtime_response", "The runtime returned no reference workspace ID.", nil)
	}
	stored := make([]cliReferenceAttachment, 0, len(before.References))
	storedKeys := make([]map[string]bool, 0, len(before.References))
	for _, entry := range before.References {
		stored = append(stored, entry.cliReferenceAttachment)
		storedKeys = append(storedKeys, map[string]bool{entry.Key: true, cliReferenceIdentity(entry.cliReferenceAttachment): true})
	}
	requestedKeys := make(map[string]bool, len(inputs)+len(keys))
	for _, item := range inputs {
		requestedKeys[cliReferenceIdentity(item)] = true
	}
	for _, itemKey := range keys {
		if value := strings.TrimSpace(itemKey); value != "" {
			requestedKeys[value] = true
		}
	}
	changes := make([]map[string]any, 0, len(requestedKeys))
	for requestedKey := range requestedKeys {
		linked := false
		for _, storedKeySet := range storedKeys {
			if storedKeySet[requestedKey] {
				linked = true
				break
			}
		}
		changed := operation == "add" && !linked || operation == "remove" && linked
		change := map[string]any{"key": requestedKey, "operation": operation, "changed": changed}
		if !changed {
			if operation == "add" {
				change["reason"] = "already_linked"
			} else {
				change["reason"] = "not_linked"
			}
		}
		changes = append(changes, change)
	}
	changed := false
	for _, change := range changes {
		changed = changed || change["changed"] == true
	}
	if changed {
		linkedItems := make([]cliReferenceAttachment, 0, len(stored)+len(inputs))
		if operation == "add" {
			linkedItems = append(linkedItems, stored...)
			for _, input := range inputs {
				if !requestedKeys[cliReferenceIdentity(input)] || !containsCLIReferenceKey(storedKeys, cliReferenceIdentity(input)) {
					linkedItems = append(linkedItems, input)
				}
			}
		} else {
			for i, item := range stored {
				remove := false
				for requestedKey := range requestedKeys {
					if storedKeys[i][requestedKey] {
						remove = true
						break
					}
				}
				if !remove {
					linkedItems = append(linkedItems, item)
				}
			}
		}
		updates := map[string]any{
			"linkedItemsBase":             stored,
			"linkedItems":                 linkedItems,
			"linkedItemsSelectionChanged": false,
		}
		var method string
		var params map[string]any
		if workspace.Kind == "folder" {
			id := strings.TrimPrefix(workspace.ID, "folder:")
			params = map[string]any{"folderWorkspaceId": id, "updates": updates}
			method = "folderWorkspace.update"
		} else {
			selector := "id:" + workspace.ID
			if workspace.Identity.Key != "" {
				selector = "identity:" + workspace.Identity.Key
			}
			params = map[string]any{"worktree": selector}
			for name, value := range updates {
				params[name] = value
			}
			method = "worktree.set"
		}
		if _, updateID, updateErr := tr.callFn(ctx, method, params); updateErr != nil {
			return nil, updateID, updateErr
		}
	}

	selector := "id:" + workspace.ID
	if workspace.Identity.Key != "" {
		selector = "identity:" + workspace.Identity.Key
	}
	finalRaw, finalID, finalErr := callReferenceRPC(ctx, tr, "reference.list", map[string]any{"worktree": selector})
	if finalErr != nil {
		return nil, finalID, finalErr
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(finalRaw, &result) != nil {
		return nil, finalID, newCLIError("invalid_runtime_response", "The runtime returned an invalid reference list.", nil)
	}
	changesRaw, _ := json.Marshal(changes)
	result["changes"] = changesRaw
	output, err := json.Marshal(result)
	if err != nil {
		return nil, finalID, newCLIError("runtime_error", err.Error(), nil)
	}
	return output, finalID, nil
}

func callReferenceRPC(ctx context.Context, tr *cliTransport, method string, params any) (json.RawMessage, string, *CLIError) {
	raw, runtimeID, err := tr.callFn(ctx, method, params)
	if err != nil && err.Code == "method_not_found" {
		return nil, runtimeID, newCLIError("incompatible_runtime", "This Orca host does not support reference commands yet. Update Orca on the execution host.", nil)
	}
	return raw, runtimeID, err
}

func assertReferenceWriteSupport(ctx context.Context, tr *cliTransport) *CLIError {
	raw, runtimeID, err := tr.callFn(ctx, "status.get", map[string]any{})
	if err != nil {
		return err
	}
	var status struct {
		Capabilities []string `json:"capabilities"`
	}
	if json.Unmarshal(raw, &status) != nil {
		return newCLIError("invalid_runtime_response", "The runtime returned invalid status capabilities.", nil)
	}
	for _, capability := range status.Capabilities {
		if capability == "worktree.linked-items-delta.v1" {
			return nil
		}
	}
	return newCLIError("incompatible_runtime", "This Orca host cannot merge reference changes safely. Update Orca on the execution host.", map[string]any{"runtimeId": runtimeID})
}

func resolveCLIReferenceInput(ctx context.Context, tr *cliTransport, value, siteSelector string) (cliReferenceAttachment, *CLIError) {
	value = strings.TrimSpace(value)
	if !cliIssueKey.MatchString(value) {
		return parseCLIReferenceURL(value, "")
	}
	if strings.TrimSpace(siteSelector) == "all" {
		return cliReferenceAttachment{}, newCLIError("invalid_argument", "Choose one Jira site ID; --reference-site all is unsupported.", nil)
	}
	statusRaw, _, err := tr.callFn(ctx, "status.get", map[string]any{})
	if err != nil {
		return cliReferenceAttachment{}, err
	}
	var runtimeStatus struct {
		Capabilities []string `json:"capabilities"`
	}
	_ = json.Unmarshal(statusRaw, &runtimeStatus)
	hasJiraAccess := false
	for _, capability := range runtimeStatus.Capabilities {
		if capability == "jira.agent-access.v1" {
			hasJiraAccess = true
			break
		}
	}
	if !hasJiraAccess {
		return cliReferenceAttachment{}, newCLIError("incompatible_runtime", "Update Orca on the execution host to resolve Jira issue keys.", nil)
	}
	jiraStatusRaw, _, err := tr.callFn(ctx, "jira.status", map[string]any{})
	if err != nil {
		return cliReferenceAttachment{}, err
	}
	var jiraStatus struct {
		CredentialError string `json:"credentialError"`
		SelectedSiteID  string `json:"selectedSiteId"`
		Sites           []struct {
			ID string `json:"id"`
		} `json:"sites"`
	}
	if json.Unmarshal(jiraStatusRaw, &jiraStatus) != nil {
		return cliReferenceAttachment{}, newCLIError("invalid_runtime_response", "Jira returned an invalid connection status.", nil)
	}
	if jiraStatus.CredentialError != "" {
		return cliReferenceAttachment{}, newCLIError("jira_credentials_unavailable", jiraStatus.CredentialError, nil)
	}
	selected := siteSelector
	if selected == "" && jiraStatus.SelectedSiteID != "" && jiraStatus.SelectedSiteID != "all" {
		selected = jiraStatus.SelectedSiteID
	}
	var candidates []string
	for _, site := range jiraStatus.Sites {
		if selected == "" || site.ID == selected {
			candidates = append(candidates, site.ID)
		}
	}
	if len(candidates) != 1 {
		message := "No matching connected Jira site. Check the Jira connection on the execution host."
		if len(candidates) > 1 {
			message = "Multiple Jira sites match. Select one with --reference-site."
		}
		return cliReferenceAttachment{}, newCLIError("invalid_argument", message, nil)
	}
	issueRaw, _, err := tr.callFn(ctx, "jira.lookupIssueSummary", map[string]any{"key": strings.ToUpper(value), "siteId": candidates[0]})
	if err != nil {
		return cliReferenceAttachment{}, err
	}
	var issue struct {
		Key   string `json:"key"`
		Title string `json:"title"`
		URL   string `json:"url"`
	}
	if string(issueRaw) == "null" || json.Unmarshal(issueRaw, &issue) != nil || strings.TrimSpace(issue.URL) == "" || strings.TrimSpace(issue.Title) == "" {
		return cliReferenceAttachment{}, newCLIError("jira_issue_unavailable", "Jira did not return issue "+strings.ToUpper(value)+" with a title on the selected site.", nil)
	}
	item, err := parseCLIReferenceURL(issue.URL, "jira")
	if err != nil || item.Provider != "jira" {
		return cliReferenceAttachment{}, newCLIError("jira_issue_unavailable", "Jira returned an invalid issue URL for "+strings.ToUpper(value)+".", nil)
	}
	item.Identifier = firstNonEmptyStr(issue.Key, strings.ToUpper(value))
	item.JiraIdentifier = item.Identifier
	item.Title = strings.TrimSpace(issue.Title)
	return item, nil
}

func parseCLIReferenceURL(value, providerHint string) (cliReferenceAttachment, *CLIError) {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return cliReferenceAttachment{}, newCLIError("invalid_argument", "Reference URLs must use HTTP or HTTPS and must not contain credentials.", nil)
	}
	u.RawQuery, u.Fragment = "", ""
	u.Path = strings.TrimRight(u.Path, "/")
	host := strings.ToLower(u.Hostname())
	if strings.HasPrefix(host, "www.") {
		candidate := strings.TrimPrefix(host, "www.")
		if cliKnownReferenceProvider(candidate) != "" {
			u.Host = strings.TrimPrefix(u.Host, "www.")
			host = candidate
		}
	}
	u.Host = strings.ToLower(u.Host)
	path := u.EscapedPath()
	item := cliReferenceAttachment{URL: u.String()}
	provider := cliKnownReferenceProvider(host)
	if provider == "" {
		provider = providerHint
	}
	if host == "linear.app" {
		if match := cliLinearIssueURL.FindStringSubmatch(u.Path); match != nil {
			org, identifier := strings.ToLower(match[1]), strings.ToUpper(match[2])
			u.Path = "/" + org + "/issue/" + identifier
			item.Provider, item.Type, item.Number = "linear", "issue", 0
			item.Identifier, item.LinearIdentifier, item.LinearOrganizationURLKey = identifier, identifier, org
			item.URL = u.String()
			return item, nil
		}
	}
	if (providerHint == "" || providerHint == "jira") && !strings.Contains(path, "/repos/") {
		if match := cliJiraIssueURL.FindStringSubmatch(u.Path); match != nil {
			identifier := strings.ToUpper(match[2])
			u.Path = match[1] + "/browse/" + identifier
			item.Provider, item.Type, item.Number = "jira", "issue", 0
			item.Identifier, item.JiraIdentifier = identifier, identifier
			item.URL = u.String()
			return item, nil
		}
	}
	if match := cliGitLabIssueURL.FindStringSubmatch(path); match != nil && host != "github.com" && host != "linear.app" {
		number, ok := cliReferenceNumber(match[3])
		if !ok {
			return cliReferenceAttachment{}, newCLIError("invalid_argument", "Reference numbers must be positive safe integers.", nil)
		}
		kind := "issue"
		if match[2] == "merge_requests" {
			kind = "mr"
		}
		u.Path = match[1] + "/-/" + match[2] + "/" + match[3]
		item.Provider, item.Type, item.Number = "gitlab", kind, number
		item.URL = u.String()
		return item, nil
	}
	if match := cliAzurePRURL.FindStringSubmatch(path); match != nil {
		number, ok := cliReferenceNumber(match[2])
		if !ok {
			return cliReferenceAttachment{}, newCLIError("invalid_argument", "Reference numbers must be positive safe integers.", nil)
		}
		u.Path = match[1] + "/pullrequest/" + match[2]
		item.Provider, item.Type, item.Number = "azure-devops", "pr", number
		item.URL = u.String()
		return item, nil
	}
	if match := cliBitbucketPRURL.FindStringSubmatch(path); match != nil && (host == "bitbucket.org" || regexp.MustCompile(`/projects/[^/]+/repos/[^/]+$`).MatchString(match[1]) || regexp.MustCompile(`/users/[^/]+/repos/[^/]+$`).MatchString(match[1]) || providerHint == "bitbucket") {
		number, ok := cliReferenceNumber(match[2])
		if !ok {
			return cliReferenceAttachment{}, newCLIError("invalid_argument", "Reference numbers must be positive safe integers.", nil)
		}
		u.Path = match[1] + "/pull-requests/" + match[2]
		item.Provider, item.Type, item.Number = "bitbucket", "pr", number
		item.URL = u.String()
		return item, nil
	}
	if match := cliGitReference.FindStringSubmatch(path); match != nil && host != "linear.app" && host != "gitlab.com" {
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
				return cliReferenceAttachment{}, newCLIError("invalid_argument", "The reference URL does not match its provider.", nil)
			}
			number, ok := cliReferenceNumber(match[3])
			if !ok {
				return cliReferenceAttachment{}, newCLIError("invalid_argument", "Reference numbers must be positive safe integers.", nil)
			}
			kind := "issue"
			if match[2] != "issues" {
				kind = "pr"
			}
			u.Path = match[1] + "/" + match[2] + "/" + match[3]
			item.Provider, item.Type, item.Number = routeProvider, kind, number
			item.URL = u.String()
			return item, nil
		}
	}
	return cliReferenceAttachment{}, newCLIError("invalid_argument", "Unsupported reference URL. Use a PR, MR or issue URL with an identifiable provider route.", nil)
}

func cliKnownReferenceProvider(host string) string {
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

func cliReferenceNumber(value string) (int64, bool) {
	number, err := strconv.ParseInt(value, 10, 64)
	return number, err == nil && number > 0 && number <= 9007199254740991
}

func cliReferenceIdentity(item cliReferenceAttachment) string {
	if item.URL != "" {
		if normalized, err := parseCLIReferenceURL(item.URL, item.Provider); err == nil && normalized.Provider == item.Provider && normalized.Type == item.Type {
			identifier := firstNonEmptyStr(item.Identifier, item.LinearIdentifier, item.JiraIdentifier)
			if normalized.Identifier != "" && strings.EqualFold(normalized.Identifier, identifier) || normalized.Identifier == "" && normalized.Number == item.Number {
				u, _ := url.Parse(normalized.URL)
				path := u.EscapedPath()
				if item.Provider == "github" || item.Provider == "gitlab" || item.Provider == "gitea" {
					path = strings.ToLower(path)
				}
				if item.Provider == "gitlab" {
					path = regexp.MustCompile(`/\-/work_items/([0-9]+)$`).ReplaceAllString(path, "/-/issues/$1")
				}
				key, _ := json.Marshal([]string{item.Provider, item.Type, strings.ToLower(u.Host), path})
				return string(key)
			}
		}
	}
	identifier := any(item.Number)
	if value := firstNonEmptyStr(item.Identifier, item.LinearIdentifier, item.JiraIdentifier); value != "" {
		identifier = value
	}
	taskScope := ""
	if len(item.TaskSourceContext) > 0 {
		var normalized any
		if json.Unmarshal(item.TaskSourceContext, &normalized) == nil {
			encoded, _ := json.Marshal(normalized)
			taskScope = string(encoded)
		}
	}
	key, _ := json.Marshal([]any{"legacy", item.Provider, item.Type, identifier, taskScope, item.RepoID, item.LinearWorkspaceID, item.LinearOrganizationURLKey, item.URL})
	return string(key)
}

func mergeCLIReferenceAttachment(previous, item cliReferenceAttachment) cliReferenceAttachment {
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

func containsCLIReferenceKey(stored []map[string]bool, key string) bool {
	for _, set := range stored {
		if set[key] {
			return true
		}
	}
	return false
}

func cliStringValues(value any) []string {
	var values []string
	switch typed := value.(type) {
	case string:
		values = []string{typed}
	case []string:
		values = append(values, typed...)
	case []any:
		for _, item := range typed {
			if str, ok := item.(string); ok {
				values = append(values, str)
			}
		}
	}
	filtered := values[:0]
	for _, item := range values {
		if strings.TrimSpace(item) != "" {
			filtered = append(filtered, strings.TrimSpace(item))
		}
	}
	return filtered
}

func cliParamString(p map[string]any, names ...string) string {
	for _, name := range names {
		if value, ok := p[name].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
