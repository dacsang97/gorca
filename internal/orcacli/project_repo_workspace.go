package orcacli

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	projectSetupHostTargetCapability = "project-host-setup.host-target.v1"
	cleanupEvaluationTimeout         = 10 * time.Minute
)

func isRepoProjectWorkspaceCommand(path []string) bool {
	if len(path) == 0 {
		return false
	}
	switch path[0] {
	case "repo", "project", "worktree", "workspace":
		return true
	default:
		return false
	}
}

func missingRequiredCLIFlag(name string) *CLIError {
	return newCLIError("invalid_argument", "Missing required --"+name, nil)
}

func requiredCLIFlag(parsed ParsedArgs, name string) (string, *CLIError) {
	value, ok := parsed.StringFlag(name)
	if !ok || strings.TrimSpace(value) == "" {
		return "", missingRequiredCLIFlag(name)
	}
	return value, nil
}

func worktreeListParams(parsed ParsedArgs) (string, any, any, *CLIError) {
	params := map[string]any{}
	if repo, ok := parsed.StringFlag("repo"); ok {
		if strings.TrimSpace(repo) == "" {
			return "", nil, nil, newCLIError("invalid_argument", "--repo must not be empty", nil)
		}
		params["repo"] = repo
	}
	if limit, ok := parsed.StringFlag("limit"); ok {
		parsedLimit, err := strconv.Atoi(limit)
		if err != nil || parsedLimit <= 0 {
			return "", nil, nil, newCLIError("invalid_argument", "Invalid positive integer for --limit", nil)
		}
		params["limit"] = parsedLimit
	}
	return "worktree.list", params, nil, nil
}

func mapRepoSetParams(parsed ParsedArgs) (string, any, any, *CLIError) {
	repo := firstFlagOr(parsed, "repo", "")
	updates := map[string]any{}
	if visibility, ok := parsed.StringFlag("external-worktree-visibility"); ok {
		switch visibility {
		case "show", "hide":
			updates["externalWorktreeVisibility"] = visibility
		case "inherit":
			updates["externalWorktreeVisibility"] = nil
		default:
			return "", nil, nil, newCLIError("invalid_argument", "--external-worktree-visibility must be show, hide, or inherit.", nil)
		}
	}
	if browserProfile, ok := parsed.StringFlag("browser-profile"); ok {
		if strings.TrimSpace(browserProfile) == "" {
			return "", nil, nil, newCLIError("invalid_argument", "Missing value for --browser-profile", nil)
		}
		if browserProfile == "inherit" {
			updates["browserProfileId"] = nil
		} else {
			updates["browserProfileId"] = browserProfile
		}
	}
	return "repo.update", map[string]any{"repo": repo, "updates": updates}, nil, nil
}

func addOptionalRepoKind(params map[string]any, parsed ParsedArgs) *CLIError {
	if kind, ok := parsed.StringFlag("kind"); ok {
		if kind != "git" && kind != "folder" {
			return newCLIError("invalid_argument", "--kind must be git or folder", nil)
		}
		params["kind"] = kind
	}
	return nil
}

func mapProjectSetupExistingFolder(parsed ParsedArgs, cwd string) (string, any, any, *CLIError) {
	hostID := firstFlagOr(parsed, "host", "")
	path := firstFlagOr(parsed, "path", "")
	projectID := firstFlagOr(parsed, "project", "")
	params := map[string]any{"hostId": hostID, "path": resolveCLIPath(path, cwd)}
	if err := addOptionalRepoKind(params, parsed); err != nil {
		return "", nil, nil, err
	}
	addOptionalCLIString(params, parsed, "display-name", "displayName")
	params["projectId"] = projectID
	return "projectHostSetup.setupExistingFolder", params, nil, nil
}

func mapProjectSetupClone(parsed ParsedArgs, cwd string) (string, any, any, *CLIError) {
	hostID := firstFlagOr(parsed, "host", "")
	url := firstFlagOr(parsed, "url", "")
	destination := firstFlagOr(parsed, "destination", "")
	projectID := firstFlagOr(parsed, "project", "")
	params := map[string]any{
		"hostId": hostID, "url": url, "destination": resolveCLIPath(destination, cwd), "projectId": projectID,
	}
	addOptionalCLIString(params, parsed, "folder-name", "folderName")
	addOptionalCLIString(params, parsed, "display-name", "displayName")
	return "projectHostSetup.clone", params, nil, nil
}

func mapProjectSetupCreate(parsed ParsedArgs, cwd string) (string, any, any, *CLIError) {
	hostID := firstFlagOr(parsed, "host", "")
	projectID := firstFlagOr(parsed, "project", "")
	params := map[string]any{"hostId": hostID, "projectId": projectID}
	addOptionalCLIString(params, parsed, "setup-id", "setupId")
	if path, ok := parsed.StringFlag("path"); ok && path != "" {
		params["path"] = resolveCLIPath(path, cwd)
	}
	if err := addOptionalRepoKind(params, parsed); err != nil {
		return "", nil, nil, err
	}
	addOptionalCLIString(params, parsed, "display-name", "displayName")
	addOptionalCLIStringAllowingEmpty(params, parsed, "worktree-base-path", "worktreeBasePath")
	addOptionalCLIStringAllowingEmpty(params, parsed, "git-username", "gitUsername")
	if state, ok := parsed.StringFlag("state"); ok {
		if !validProjectSetupState(state) {
			return "", nil, nil, newCLIError("invalid_argument", "--state must be ready, not-set-up, setting-up, error, or unsupported", nil)
		}
		params["setupState"] = state
	}
	if method, ok := parsed.StringFlag("method"); ok {
		if !validProjectSetupCreateMethod(method) {
			return "", nil, nil, newCLIError("invalid_argument", "--method must be imported-existing-folder, cloned, or provisioned", nil)
		}
		params["setupMethod"] = method
	}
	return "projectHostSetup.create", params, nil, nil
}

func mapProjectSetupUpdate(parsed ParsedArgs, cwd string) (string, any, any, *CLIError) {
	setupID := firstFlagOr(parsed, "setup", "")
	params := map[string]any{"setupId": setupID}
	if hostID, ok := parsed.StringFlag("host"); ok {
		params["hostId"] = hostID
	}
	updates := map[string]any{}
	addOptionalCLIString(updates, parsed, "display-name", "displayName")
	if path, ok := parsed.StringFlag("path"); ok {
		if strings.TrimSpace(path) == "" {
			return "", nil, nil, newCLIError("invalid_argument", "Missing value for --path", nil)
		}
		updates["path"] = resolveCLIPath(path, cwd)
	}
	addOptionalCLIStringAllowingEmpty(updates, parsed, "worktree-base-path", "worktreeBasePath")
	addOptionalCLIStringAllowingEmpty(updates, parsed, "git-username", "gitUsername")
	if err := addOptionalRepoKind(updates, parsed); err != nil {
		return "", nil, nil, err
	}
	if state, ok := parsed.StringFlag("state"); ok {
		if !validProjectSetupState(state) {
			return "", nil, nil, newCLIError("invalid_argument", "--state must be ready, not-set-up, setting-up, error, or unsupported", nil)
		}
		updates["setupState"] = state
	}
	if method, ok := parsed.StringFlag("method"); ok {
		if !validProjectSetupUpdateMethod(method) {
			return "", nil, nil, newCLIError("invalid_argument", "--method must be legacy-repo, imported-existing-folder, cloned, or provisioned", nil)
		}
		updates["setupMethod"] = method
	}
	params["updates"] = updates
	return "projectHostSetup.update", params, nil, nil
}

func mapProjectSetupDelete(parsed ParsedArgs) (string, any, any, *CLIError) {
	setupID := firstFlagOr(parsed, "setup", "")
	params := map[string]any{"setupId": setupID}
	if parsed.BoolFlag("force") {
		params["force"] = true
	}
	if hostID, ok := parsed.StringFlag("host"); ok {
		params["hostId"] = hostID
	}
	return "projectHostSetup.delete", params, nil, nil
}

func mapWorktreeSetParams(parsed ParsedArgs) (string, any, any, *CLIError) {
	worktree := firstFlagOr(parsed, "worktree", "")
	params := map[string]any{"worktree": worktree}
	addOptionalCLIStringAllowingEmpty(params, parsed, "display-name", "displayName")
	addOptionalCLIStringAllowingEmpty(params, parsed, "comment", "comment")
	addOptionalCLIString(params, parsed, "workspace-status", "workspaceStatus")
	if parsed.HasFlag("read") && parsed.HasFlag("unread") {
		return "", nil, nil, newCLIError("invalid_argument", "Choose either --unread or --read, not both.", nil)
	}
	if parsed.BoolFlag("unread") {
		params["isUnread"] = true
	}
	if parsed.BoolFlag("read") {
		params["isUnread"] = false
		params["acknowledgeAttention"] = true
	}
	for _, field := range []struct{ flag, key string }{{"parent-worktree", "parentWorktree"}, {"parent-environment", "parentEnvironment"}} {
		addOptionalCLIString(params, parsed, field.flag, field.key)
	}
	if parsed.BoolFlag("no-parent") {
		if _, hasParent := params["parentWorktree"]; hasParent {
			return "", nil, nil, newCLIError("invalid_argument", "Choose either --parent-worktree or --no-parent, not both.", nil)
		}
		params["noParent"] = true
	}
	return "worktree.set", params, nil, nil
}

func addOptionalCLIString(params map[string]any, parsed ParsedArgs, flag, key string) {
	if value, ok := parsed.StringFlag(flag); ok && strings.TrimSpace(value) != "" {
		params[key] = value
	}
}

func addOptionalCLIStringAllowingEmpty(params map[string]any, parsed ParsedArgs, flag, key string) {
	if value, ok := parsed.StringFlag(flag); ok {
		params[key] = value
	}
}

func validProjectSetupState(state string) bool {
	switch state {
	case "ready", "not-set-up", "setting-up", "error", "unsupported":
		return true
	default:
		return false
	}
}

func validProjectSetupCreateMethod(method string) bool {
	switch method {
	case "imported-existing-folder", "cloned", "provisioned":
		return true
	default:
		return false
	}
}

func validProjectSetupUpdateMethod(method string) bool {
	return method == "legacy-repo" || validProjectSetupCreateMethod(method)
}

func resolveCLIPath(path, cwd string) string {
	if pathIsAbsolute(path) {
		return path
	}
	return filepath.Clean(filepath.Join(effectiveCWD(cwd), path))
}

// dispatchRepoProjectWorkspaceCommand runs commands whose request needs runtime lookups or more than one RPC.
func dispatchRepoProjectWorkspaceCommand(ctx context.Context, tr *cliTransport, key string, parsed ParsedArgs, cwd string) (bool, string, json.RawMessage, string, *CLIError) {
	switch key {
	case "repo add":
		path, err := requiredCLIFlag(parsed, "path")
		if err != nil {
			return true, "repo.add", nil, tr.runtimeID, err
		}
		if tr.isRemote && !pathIsAbsolute(path) {
			return true, "repo.add", nil, tr.runtimeID, newCLIError("invalid_argument", "Remote repo add requires --path to be an absolute path on the remote server.", nil)
		}
		params := map[string]any{"path": resolveCLIPath(path, cwd)}
		if err := addOptionalRepoKind(params, parsed); err != nil {
			return true, "repo.add", nil, tr.runtimeID, err
		}
		result, runtimeID, callErr := tr.callFn(ctx, "repo.add", params)
		if callErr != nil && params["kind"] != "folder" && strings.HasPrefix(callErr.Message, "Not a valid git repository:") {
			callErr = withCLIErrorData(callErr, map[string]any{"nextSteps": []string{"This directory is not itself a Git repository. To open it as a folder workspace without Git worktrees or source control, rerun with --kind folder."}})
		}
		return true, "repo.add", result, runtimeID, callErr
	case "repo hide", "repo unhide":
		repo, err := requiredCLIFlag(parsed, "repo")
		if err != nil {
			return true, "repo.setHidden", nil, tr.runtimeID, err
		}
		params := map[string]any{"repo": repo, "hidden": key == "repo hide"}
		if _, hasHost := parsed.Flags["host"]; hasHost {
			hostID, hostErr := resolveCLIHost(ctx, tr, parsed, true)
			if hostErr != nil {
				return true, "repo.setHidden", nil, tr.runtimeID, hostErr
			}
			params["repoHostId"] = hostID
		}
		result, runtimeID, callErr := tr.callFn(ctx, "repo.setHidden", params)
		return true, "repo.setHidden", result, runtimeID, callErr
	case "repo set":
		if _, err := requiredCLIFlag(parsed, "repo"); err != nil {
			return true, "repo.update", nil, tr.runtimeID, err
		}
		if !parsed.HasFlag("external-worktree-visibility") && !parsed.HasFlag("browser-profile") {
			return true, "repo.update", nil, tr.runtimeID, newCLIError("invalid_argument", "Pass --external-worktree-visibility or --browser-profile.", nil)
		}
		method, mapped, _, mapErr := mapRepoSetParams(parsed)
		if mapErr != nil {
			return true, "repo.update", nil, tr.runtimeID, mapErr
		}
		params := mapped.(map[string]any)
		updates := params["updates"].(map[string]any)
		if browserProfile, ok := parsed.StringFlag("browser-profile"); ok && browserProfile != "inherit" {
			profilesRaw, _, profileErr := tr.callFn(ctx, "browser.profileList", nil)
			if profileErr != nil {
				return true, "repo.update", nil, tr.runtimeID, profileErr
			}
			var profiles struct {
				Profiles []struct {
					ID string `json:"id"`
				} `json:"profiles"`
			}
			if json.Unmarshal(profilesRaw, &profiles) != nil {
				return true, "repo.update", nil, tr.runtimeID, newCLIError("invalid_runtime_response", "The host returned an invalid browser profile list.", nil)
			}
			found := false
			for _, profile := range profiles.Profiles {
				if profile.ID == browserProfile {
					found = true
					break
				}
			}
			if !found {
				return true, "repo.update", nil, tr.runtimeID, newCLIError("invalid_argument", "Browser profile "+browserProfile+" was not found. Run `"+InvokedCLICommandName()+" tab profile list` to see profile ids.", nil)
			}
			updates["browserProfileId"] = browserProfile
		}
		result, runtimeID, callErr := tr.callFn(ctx, method, params)
		if callErr == nil && updates["browserProfileId"] != nil {
			var reply struct {
				Repo map[string]any `json:"repo"`
			}
			if json.Unmarshal(result, &reply) != nil || reply.Repo["browserProfileId"] != updates["browserProfileId"] {
				callErr = newCLIError("incompatible_runtime", "This Orca host does not support per-repo browser profiles. Update Orca on that host.", nil)
			}
		}
		return true, method, result, runtimeID, callErr
	case "project setups":
		return dispatchProjectSetupList(ctx, tr, parsed)
	case "project setup-existing-folder", "project setup-clone", "project setup-create", "project setup-update", "project setup-delete":
		return dispatchProjectSetupMutation(ctx, tr, key, parsed, cwd)
	case "repo rm", "repo show", "repo set-base-ref", "repo search-refs":
		return dispatchRepoLookupOrMutation(ctx, tr, key, parsed)
	case "worktree show", "worktree activate", "worktree set", "worktree rm":
		return dispatchWorktreeLookupOrMutation(ctx, tr, key, parsed)
	case "worktree current":
		selector, err := resolveCurrentOrActiveSelector(ctx, tr, cwd)
		if err != nil {
			return true, "worktree.show", nil, tr.runtimeID, err
		}
		result, runtimeID, callErr := tr.callFn(ctx, "worktree.show", map[string]any{"worktree": selector, "matchFolderWorkspaces": true})
		return true, "worktree.show", result, runtimeID, callErr
	case "workspace cleanup preview", "workspace cleanup run", "workspace cleanup report":
		return dispatchWorkspaceCleanup(ctx, tr, key)
	}
	return false, "", nil, "", nil
}

func pathIsAbsolute(path string) bool {
	return filepath.IsAbs(path) || isWindowsAbsolutePathLike(path)
}

func resolveCLIHost(ctx context.Context, tr *cliTransport, parsed ParsedArgs, required bool) (string, *CLIError) {
	raw, ok := parsed.StringFlag("host")
	if !ok || strings.TrimSpace(raw) == "" {
		if required {
			return "", missingRequiredCLIFlag("host")
		}
		return "", nil
	}
	value := strings.TrimSpace(raw)
	if value == "local" || strings.EqualFold(value, "this machine") {
		return "local", nil
	}
	if strings.HasPrefix(value, "ssh:") || strings.HasPrefix(value, "runtime:") {
		if strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(value, "ssh:"), "runtime:")) == "" || strings.Contains(value, "|") {
			return "", newCLIError("invalid_argument", "Invalid --host value: "+raw, nil)
		}
		return value, nil
	}
	rawTargets, _, cErr := tr.callFn(ctx, "ssh.listTargetSummaries", nil)
	if cErr != nil {
		return "", cErr
	}
	var catalog struct {
		Targets []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"targets"`
	}
	if json.Unmarshal(rawTargets, &catalog) != nil {
		return "", newCLIError("invalid_runtime_response", "The host returned an invalid SSH target list.", nil)
	}
	var matches []string
	for _, target := range catalog.Targets {
		if target.ID == value || strings.EqualFold(strings.TrimSpace(target.Label), value) {
			matches = append(matches, target.ID)
		}
	}
	if len(matches) > 1 {
		return "", newCLIError("invalid_argument", "Ambiguous --host "+value+": multiple SSH targets share that name. Use ssh:<target-id>.", map[string]any{"knownSshTargets": matches})
	}
	if len(matches) == 1 {
		return "ssh:" + matches[0], nil
	}
	return "", newCLIError("invalid_argument", "Unknown --host "+value+". Use local, ssh:<target-id>, runtime:<environment-id>, or a host name from `"+InvokedCLICommandName()+" host list`.", nil)
}

func dispatchProjectSetupList(ctx context.Context, tr *cliTransport, parsed ParsedArgs) (bool, string, json.RawMessage, string, *CLIError) {
	result, runtimeID, callErr := callProjectSetupRPC(ctx, tr, "projectHostSetup.list", nil)
	if callErr != nil {
		return true, "projectHostSetup.list", nil, runtimeID, callErr
	}
	var listed struct {
		Setups []map[string]any `json:"setups"`
	}
	if json.Unmarshal(result, &listed) != nil {
		return true, "projectHostSetup.list", nil, runtimeID, newCLIError("invalid_runtime_response", "The host returned an invalid project setup list.", nil)
	}
	setups := listed.Setups
	if project, ok := parsed.StringFlag("project"); ok && strings.TrimSpace(project) != "" {
		projectsRaw, _, projectErr := tr.callFn(ctx, "project.list", nil)
		if projectErr == nil {
			var projects struct {
				Projects []struct {
					ID          string `json:"id"`
					DisplayName string `json:"displayName"`
				} `json:"projects"`
			}
			if json.Unmarshal(projectsRaw, &projects) == nil {
				matchedID := ""
				for _, candidate := range projects.Projects {
					if candidate.ID == project {
						matchedID = candidate.ID
						break
					}
				}
				if matchedID == "" {
					for _, candidate := range projects.Projects {
						if strings.EqualFold(strings.TrimSpace(candidate.DisplayName), strings.TrimSpace(project)) {
							if matchedID != "" {
								return true, "projectHostSetup.list", nil, runtimeID, newCLIError("invalid_argument", "Ambiguous --project "+project+": multiple projects are named that. Use the project id.", nil)
							}
							matchedID = candidate.ID
						}
					}
				}
				if matchedID != "" {
					project = matchedID
				}
			}
		}
		filtered := setups[:0]
		for _, setup := range setups {
			if setup["projectId"] == project || setup["displayName"] == project {
				filtered = append(filtered, setup)
			}
		}
		setups = filtered
	}
	if _, hasHost := parsed.Flags["host"]; hasHost {
		hostID, hostErr := resolveCLIHost(ctx, tr, parsed, true)
		if hostErr != nil {
			return true, "projectHostSetup.list", nil, runtimeID, hostErr
		}
		filtered := setups[:0]
		for _, setup := range setups {
			if cliHostMatches(hostID, firstNonEmptyStr(toString(setup["hostId"]), toString(setup["executionHostId"]), "local")) {
				filtered = append(filtered, setup)
			}
		}
		setups = filtered
	}
	encoded, _ := json.Marshal(map[string]any{"setups": setups})
	return true, "projectHostSetup.list", encoded, runtimeID, nil
}

func dispatchProjectSetupMutation(ctx context.Context, tr *cliTransport, key string, parsed ParsedArgs, cwd string) (bool, string, json.RawMessage, string, *CLIError) {
	required := []string{}
	switch key {
	case "project setup-existing-folder":
		required = []string{"host", "path", "project"}
	case "project setup-clone":
		required = []string{"host", "url", "destination", "project"}
	case "project setup-create":
		required = []string{"host", "project"}
	case "project setup-update", "project setup-delete":
		required = []string{"setup"}
	}
	for _, name := range required {
		if _, err := requiredCLIFlag(parsed, name); err != nil {
			return true, "", nil, tr.runtimeID, err
		}
	}
	var method string
	var mapped any
	var mapErr *CLIError
	switch key {
	case "project setup-existing-folder":
		method, mapped, _, mapErr = mapProjectSetupExistingFolder(parsed, cwd)
	case "project setup-clone":
		method, mapped, _, mapErr = mapProjectSetupClone(parsed, cwd)
	case "project setup-create":
		method, mapped, _, mapErr = mapProjectSetupCreate(parsed, cwd)
	case "project setup-update":
		method, mapped, _, mapErr = mapProjectSetupUpdate(parsed, cwd)
	case "project setup-delete":
		method, mapped, _, mapErr = mapProjectSetupDelete(parsed)
	}
	if mapErr != nil {
		return true, method, nil, tr.runtimeID, mapErr
	}
	params, _ := mapped.(map[string]any)
	if parsed.HasFlag("host") || strings.HasSuffix(key, "existing-folder") || strings.HasSuffix(key, "clone") || strings.HasSuffix(key, "create") {
		hostID, hostErr := resolveCLIHost(ctx, tr, parsed, true)
		if hostErr != nil {
			return true, method, nil, tr.runtimeID, hostErr
		}
		params["hostId"] = hostID
	}
	if (key == "project setup-update" || key == "project setup-delete") && parsed.HasFlag("host") && !supportsSetupHostTarget(ctx, tr) {
		return true, method, nil, tr.runtimeID, newCLIError("incompatible_runtime", "This Orca server cannot pick a project setup by host yet. Update Orca on the server and try again.", nil)
	}
	if project, hasProject := params["projectId"].(string); hasProject {
		if resolved, resolveErr := resolveCLIProjectID(ctx, tr, project); resolveErr != nil {
			return true, method, nil, tr.runtimeID, resolveErr
		} else {
			params["projectId"] = resolved
		}
	}
	pathHost := toString(params["hostId"])
	if key == "project setup-update" {
		setupID := toString(params["setupId"])
		if pathHost == "" {
			var lookupErr *CLIError
			pathHost, lookupErr = lookupProjectSetupHost(ctx, tr, setupID)
			if lookupErr != nil {
				return true, method, nil, tr.runtimeID, lookupErr
			}
		}
		updates := params["updates"].(map[string]any)
		if path, ok := parsed.StringFlag("path"); ok {
			resolvedPath, pathErr := resolveSetupCLIPath(path, cwd, tr.isRemote, pathHost, "Project setup update")
			if pathErr != nil {
				return true, method, nil, tr.runtimeID, pathErr
			}
			updates["path"] = resolvedPath
		}
	} else if path, ok := parsed.StringFlag("path"); ok && path != "" {
		subject := "Remote project setup"
		if key == "project setup-create" {
			subject = "Project setup create"
		}
		resolvedPath, pathErr := resolveSetupCLIPath(path, cwd, tr.isRemote, pathHost, subject)
		if pathErr != nil {
			return true, method, nil, tr.runtimeID, pathErr
		}
		params["path"] = resolvedPath
	} else if destination, ok := parsed.StringFlag("destination"); ok && destination != "" {
		resolvedPath, pathErr := resolveSetupCLIPath(destination, cwd, tr.isRemote, pathHost, "Project setup clone")
		if pathErr != nil {
			return true, method, nil, tr.runtimeID, pathErr
		}
		params["destination"] = resolvedPath
	}
	if method == "projectHostSetup.update" {
		if params["hostId"] == nil {
			delete(params, "hostId")
		}
	}
	result, runtimeID, callErr := callProjectSetupRPC(ctx, tr, method, params)
	return true, method, result, runtimeID, callErr
}

func dispatchRepoLookupOrMutation(ctx context.Context, tr *cliTransport, key string, parsed ParsedArgs) (bool, string, json.RawMessage, string, *CLIError) {
	params := map[string]any{}
	method := ""
	for _, name := range []string{"repo"} {
		value, err := requiredCLIFlag(parsed, name)
		if err != nil {
			return true, "", nil, tr.runtimeID, err
		}
		params[name] = value
	}
	switch key {
	case "repo rm":
		method = "repo.rm"
	case "repo show":
		method = "repo.show"
	case "repo set-base-ref":
		value, err := requiredCLIFlag(parsed, "ref")
		if err != nil {
			return true, "", nil, tr.runtimeID, err
		}
		params["ref"] = value
		method = "repo.setBaseRef"
	case "repo search-refs":
		value, err := requiredCLIFlag(parsed, "query")
		if err != nil {
			return true, "", nil, tr.runtimeID, err
		}
		params["query"] = value
		if limit, ok := parsed.StringFlag("limit"); ok {
			parsedLimit, convErr := strconv.Atoi(limit)
			if convErr != nil || parsedLimit <= 0 {
				return true, "", nil, tr.runtimeID, newCLIError("invalid_argument", "Invalid positive integer for --limit", nil)
			}
			params["limit"] = parsedLimit
		}
		method = "repo.searchRefs"
	}
	result, runtimeID, callErr := tr.callFn(ctx, method, params)
	return true, method, result, runtimeID, callErr
}

func dispatchWorktreeLookupOrMutation(ctx context.Context, tr *cliTransport, key string, parsed ParsedArgs) (bool, string, json.RawMessage, string, *CLIError) {
	selector, err := requiredCLIFlag(parsed, "worktree")
	if err != nil {
		return true, "", nil, tr.runtimeID, err
	}
	method := ""
	params := map[string]any{"worktree": selector}
	switch key {
	case "worktree show":
		method = "worktree.show"
		params["matchFolderWorkspaces"] = true
	case "worktree activate":
		if strings.HasPrefix(selector, "folder:") {
			folderID := strings.TrimPrefix(selector, "folder:")
			return true, "", nil, tr.runtimeID, newCLIError("invalid_argument", "Activating a folder workspace from the CLI is not supported yet. Open it from the Orca sidebar, or inspect it with "+InvokedCLICommandName()+" worktree show --worktree folder:"+folderID+" --json.", nil)
		}
		method = "worktree.activate"
		params["navigation"] = "host"
	case "worktree set":
		mappedMethod, rawParams, _, mapErr := mapWorktreeSetParams(parsed)
		if mapErr != nil {
			return true, "", nil, tr.runtimeID, mapErr
		}
		method = mappedMethod
		params = rawParams.(map[string]any)
	case "worktree rm":
		if selector == "current" || selector == "active" {
			return true, "", nil, tr.runtimeID, newCLIError("invalid_argument", "worktree rm needs an explicit selector; `current` and `active` are refused.", nil)
		}
		method = "worktree.rm"
		for _, flag := range []string{"force", "delete-branch", "run-hooks", "allow-failed-archive-hook"} {
			if parsed.BoolFlag(flag) {
				params[kebabToCamel(flag)] = true
			}
		}
	}
	result, runtimeID, callErr := tr.callFn(ctx, method, params)
	return true, method, result, runtimeID, callErr
}

func resolveSetupCLIPath(path, cwd string, clientRemote bool, hostID, subject string) (string, *CLIError) {
	if strings.TrimSpace(path) == "" {
		return "", newCLIError("invalid_argument", "Missing value for --path", nil)
	}
	remotePath := clientRemote || strings.HasPrefix(hostID, "ssh:")
	if remotePath && !pathIsAbsolute(path) {
		return "", newCLIError("invalid_argument", subject+" requires --path to be an absolute path on the remote server.", nil)
	}
	return resolveCLIPath(path, cwd), nil
}

func callProjectSetupRPC(ctx context.Context, tr *cliTransport, method string, params any) (json.RawMessage, string, *CLIError) {
	result, runtimeID, callErr := tr.callFn(ctx, method, params)
	if callErr != nil && callErr.Code == "method_not_found" {
		return nil, runtimeID, newCLIError("incompatible_runtime", "This Orca server does not support project host setup yet. Update Orca on the server and try again.", nil)
	}
	return result, runtimeID, callErr
}

func resolveCLIProjectID(ctx context.Context, tr *cliTransport, selector string) (string, *CLIError) {
	raw, _, callErr := tr.callFn(ctx, "project.list", nil)
	if callErr != nil {
		return selector, nil
	}
	var result struct {
		Projects []struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
		} `json:"projects"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return selector, nil
	}
	for _, project := range result.Projects {
		if project.ID == selector {
			return selector, nil
		}
	}
	match := ""
	for _, project := range result.Projects {
		if strings.EqualFold(strings.TrimSpace(project.DisplayName), strings.TrimSpace(selector)) {
			if match != "" {
				return "", newCLIError("invalid_argument", "Ambiguous --project "+selector+": multiple projects are named that. Use the project id.", nil)
			}
			match = project.ID
		}
	}
	if match != "" {
		return match, nil
	}
	return selector, nil
}

func lookupProjectSetupHost(ctx context.Context, tr *cliTransport, setupID string) (string, *CLIError) {
	raw, _, err := callProjectSetupRPC(ctx, tr, "projectHostSetup.list", nil)
	if err != nil {
		return "", err
	}
	var result struct {
		Setups []struct {
			ID              string `json:"id"`
			HostID          string `json:"hostId"`
			ExecutionHostID string `json:"executionHostId"`
		} `json:"setups"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return "", nil
	}
	for _, setup := range result.Setups {
		if setup.ID == setupID {
			return firstNonEmptyStr(setup.HostID, setup.ExecutionHostID, "local"), nil
		}
	}
	return "", nil
}

func supportsSetupHostTarget(ctx context.Context, tr *cliTransport) bool {
	if tr.cachedStatus != nil {
		return contains(tr.cachedStatus.Capabilities, projectSetupHostTargetCapability)
	}
	raw, _, err := tr.callFn(ctx, "status.get", nil)
	if err != nil {
		return false
	}
	var status struct {
		Capabilities []string `json:"capabilities"`
	}
	return json.Unmarshal(raw, &status) == nil && contains(status.Capabilities, projectSetupHostTargetCapability)
}

func cliHostMatches(filter, candidate string) bool {
	if filter == candidate {
		return true
	}
	return strings.HasPrefix(filter, "runtime:") && (candidate == "local" || candidate == "")
}

func dispatchWorkspaceCleanup(ctx context.Context, tr *cliTransport, key string) (bool, string, json.RawMessage, string, *CLIError) {
	method := "workspaceCleanup.preview"
	var params any
	if key == "workspace cleanup report" {
		method = "workspaceCleanup.report"
	} else if key == "workspace cleanup run" {
		method = "workspaceCleanup.runNow"
		params = map[string]any{"trigger": "cli"}
	}
	callCtx := ctx
	var cancel context.CancelFunc
	if method != "workspaceCleanup.report" {
		callCtx, cancel = context.WithTimeout(ctx, cleanupEvaluationTimeout)
		defer cancel()
	}
	result, runtimeID, callErr := tr.callFn(callCtx, method, params)
	if callErr != nil && callErr.Code == "method_not_found" {
		return true, method, nil, runtimeID, newCLIError("incompatible_runtime", "This Orca host does not support workspace cleanup commands yet. Update Orca on that host.", nil)
	}
	if callErr != nil {
		if method == "workspaceCleanup.runNow" && callErr.Code == "runtime_timeout" {
			command := InvokedCLICommandName() + " workspace cleanup report"
			message := "Timed out waiting for the cleanup run. It may still be running on the host. "
			switch {
			case tr.environmentID != "":
				selector := "--environment=" + tr.environmentID
				escapeQuote := `'"'"'`
				if runtime.GOOS == "windows" {
					escapeQuote = "''" // PowerShell single-quoted argument.
				}
				command += " '" + strings.ReplaceAll(selector, "'", escapeQuote) + "'"
			case tr.isRemote:
				callErr.Message = message + "Check `" + command + "` using the same pairing, or select the same host from your saved environments."
				return true, method, nil, runtimeID, callErr
			default:
				command += " --environment=local"
			}
			callErr.Message = message + "Check `" + command + "`."
		}
		return true, method, nil, runtimeID, callErr
	}
	if method == "workspaceCleanup.runNow" {
		var run struct {
			Rows  []json.RawMessage `json:"rows"`
			Error string            `json:"error"`
		}
		if json.Unmarshal(result, &run) == nil && len(run.Rows) == 0 && run.Error == "" {
			reportRaw, reportRuntimeID, reportErr := tr.callFn(ctx, "workspaceCleanup.report", nil)
			if reportErr == nil {
				var report struct {
					NextRunAt any `json:"nextRunAt"`
				}
				if json.Unmarshal(reportRaw, &report) == nil && report.NextRunAt == nil {
					method = "workspaceCleanup.runNow.noRules"
				}
				if reportRuntimeID != "" {
					runtimeID = reportRuntimeID
				}
			}
		}
	}
	return true, method, result, runtimeID, nil
}

func withCLIErrorData(err *CLIError, extra map[string]any) *CLIError {
	if err == nil {
		return nil
	}
	if err.Response != nil && err.Response.Error != nil {
		var old map[string]any
		_ = json.Unmarshal(err.Response.Error.Data, &old)
		for key, value := range extra {
			old[key] = value
		}
		data, _ := json.Marshal(old)
		response := *err.Response
		rpcErr := *response.Error
		rpcErr.Data = data
		response.Error = &rpcErr
		copyErr := *err
		copyErr.Response = &response
		copyErr.Data = old
		return &copyErr
	}
	old, _ := err.Data.(map[string]any)
	if old == nil {
		old = map[string]any{}
	}
	for key, value := range extra {
		old[key] = value
	}
	copyErr := *err
	copyErr.Data = old
	return &copyErr
}

func formatRepoProjectWorkspaceResult(method string, raw json.RawMessage) (string, bool) {
	var result map[string]any
	if json.Unmarshal(raw, &result) != nil {
		return "", false
	}
	switch method {
	case "project.list":
		return formatProjectListResult(result), true
	case "projectHostSetup.list":
		return formatProjectSetupListResult(result), true
	case "projectHostSetup.setupExistingFolder", "projectHostSetup.clone", "projectHostSetup.update", "projectHostSetup.create":
		return formatProjectSetupResult(result, false), true
	case "projectHostSetup.delete":
		return formatProjectSetupResult(result, true), true
	case "repo.list":
		return formatRepoListResult(result), true
	case "repo.add", "repo.show", "repo.update", "repo.setHidden", "repo.setBaseRef":
		return formatObjectResult(result["repo"]), true
	case "worktree.list":
		return formatRowsResult(result["worktrees"], "No worktrees found.", func(row map[string]any) string {
			return fmt.Sprintf("%s  %s  %s\ndisplayName: %s\nparentWorktreeId: %s\nlinkedIssue: %s\ncomment: %s", toString(row["id"]), toString(row["branch"]), toString(row["path"]), toString(row["displayName"]), valueOr(row["parentWorktreeId"], "null"), valueOr(row["linkedIssue"], "null"), toString(row["comment"]))
		}), true
	case "worktree.show":
		return formatObjectResult(result["worktree"]), true
	case "worktree.activate":
		var data map[string]any
		_ = json.Unmarshal(raw, &data)
		return formatWorktreeActivateResult(data), true
	case "workspaceCleanup.preview":
		return formatWorkspaceCleanupPreviewResult(result), true
	case "workspaceCleanup.runNow", "workspaceCleanup.runNow.noRules":
		if method == "workspaceCleanup.runNow.noRules" {
			return "No cleanup rule is on for any project here, so nothing was removed.", true
		}
		return formatWorkspaceCleanupRunResult(result), true
	case "workspaceCleanup.report":
		return formatWorkspaceCleanupReportResult(result), true
	}
	return "", false
}

func formatProjectListResult(result map[string]any) string {
	rows, _ := result["projects"].([]any)
	if len(rows) == 0 {
		return "No projects found."
	}
	lines := make([]string, 0, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		identity := "no-provider"
		if provider, ok := row["providerIdentity"].(map[string]any); ok {
			if name := toString(provider["provider"]); name != "" {
				identity = name + ":" + toString(provider["owner"]) + "/" + toString(provider["repo"])
			}
		}
		lines = append(lines, fmt.Sprintf("%s  %s  %s", toString(row["id"]), toString(row["displayName"]), identity))
	}
	return strings.Join(lines, "\n")
}

func formatProjectSetupListResult(result map[string]any) string {
	rows, _ := result["setups"].([]any)
	if len(rows) == 0 {
		return "No project host setups found."
	}
	lines := make([]string, 0, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		lines = append(lines, fmt.Sprintf("%s  project:%s  host:%s  %s  %s", toString(row["id"]), toString(row["projectId"]), firstNonEmptyStr(toString(row["hostId"]), toString(row["executionHostId"])), toString(row["setupState"]), toString(row["path"])))
	}
	return strings.Join(lines, "\n")
}

func formatProjectSetupResult(result map[string]any, deleted bool) string {
	nested, _ := result["result"].(map[string]any)
	setup, _ := nested["setup"].(map[string]any)
	project, _ := nested["project"].(map[string]any)
	repo, _ := nested["repo"].(map[string]any)
	lines := []string{}
	if deleted {
		lines = append(lines, "deleted: "+toString(setup["id"]))
	}
	lines = append(lines,
		"projectId: "+toString(project["id"]),
		"project: "+toString(project["displayName"]),
		"setupId: "+toString(setup["id"]),
		"hostId: "+firstNonEmptyStr(toString(setup["hostId"]), toString(setup["executionHostId"])),
		"path: "+toString(setup["path"]),
		"state: "+toString(setup["setupState"]),
		"method: "+toString(setup["setupMethod"]),
		"repoId: "+valueOr(repo["id"], "none"),
	)
	return strings.Join(lines, "\n")
}

func formatRepoListResult(result map[string]any) string {
	rows, _ := result["repos"].([]any)
	if len(rows) == 0 {
		return "No repos found."
	}
	lines := make([]string, 0, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		line := fmt.Sprintf("%s  %s  %s", toString(row["id"]), toString(row["displayName"]), toString(row["path"]))
		if boolValue(row["isHidden"]) || boolValue(row["hidden"]) || row["hiddenAt"] != nil {
			line += "  (hidden)"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func formatObjectResult(value any) string {
	object, _ := value.(map[string]any)
	if len(object) == 0 {
		return ""
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, fmt.Sprintf("%s: %s", key, formatCLIValue(object[key])))
	}
	return strings.Join(lines, "\n")
}

func formatRowsResult(value any, empty string, format func(map[string]any) string) string {
	rows, _ := value.([]any)
	if len(rows) == 0 {
		return empty
	}
	lines := make([]string, 0, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		lines = append(lines, format(row))
	}
	return strings.Join(lines, "\n\n")
}

func formatWorktreeActivateResult(result map[string]any) string {
	worktreeID := toString(result["worktreeId"])
	switch result["hostWindow"] {
	case "none":
		return "No Orca window is open on this computer; nothing was opened."
	case "unavailable":
		return "Could not reach the Orca window on this computer; nothing was opened."
	case "requested":
		return "Asked the Orca window on this computer to open " + worktreeID + "."
	default:
		return "Asked this computer to open " + worktreeID + "."
	}
}

func formatWorkspaceCleanupPreviewResult(result map[string]any) string {
	rows, _ := result["rows"].([]any)
	if len(rows) == 0 {
		return "No workspace is watched by a cleanup rule."
	}
	var removeCount, keepCount int
	lines := []string{"WORKSPACE  PROJECT  ACTION  WHY"}
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		evaluation, _ := row["evaluation"].(map[string]any)
		action := toString(evaluation["action"])
		if action == "keep" {
			keepCount++
		} else {
			removeCount++
		}
		lines = append(lines, fmt.Sprintf("%s  %s  %s  %s", workspaceCleanupName(row), toString(row["repoName"]), action, formatCleanupReason(evaluation)))
	}
	return fmt.Sprintf("Would remove %d, keep %d.\n\n%s", removeCount, keepCount, strings.Join(lines, "\n"))
}

func formatWorkspaceCleanupRunResult(result map[string]any) string {
	counts, _ := result["counts"].(map[string]any)
	removed, archived, kept, failed := intValue(counts["removed"]), intValue(counts["archived"]), intValue(counts["kept"]), intValue(counts["failed"])
	archivedText := ""
	if archived > 0 {
		archivedText = fmt.Sprintf(", archived %d", archived)
	}
	lines := []string{fmt.Sprintf("Removed %d%s, kept %d, failed %d.", removed, archivedText, kept, failed)}
	if errText := toString(result["error"]); errText != "" {
		lines = append(lines, "The run stopped early: "+errText)
	}
	rows, _ := result["rows"].([]any)
	if len(rows) > 0 {
		table := []string{"WORKSPACE  PROJECT  OUTCOME  WHY"}
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			table = append(table, fmt.Sprintf("%s  %s  %s  %s", workspaceCleanupName(row), toString(row["repoName"]), toString(row["outcome"]), formatCleanupReason(row)))
		}
		lines = append(lines, "", strings.Join(table, "\n"))
	}
	return strings.Join(lines, "\n")
}

func formatWorkspaceCleanupReportResult(result map[string]any) string {
	nextRun := result["nextRunAt"]
	status := "No cleanup rule is on for any project here, so no run is scheduled."
	if nextRun != nil {
		status = "Next run: " + toString(nextRun)
	}
	if boolValue(result["running"]) {
		status += " A run is going now."
	}
	runs, _ := result["runs"].([]any)
	if len(runs) == 0 {
		return status + "\n\nNo cleanup runs yet."
	}
	return status + "\n\n" + formatWorkspaceCleanupRunResult(asMap(runs[0]))
}

func workspaceCleanupName(row map[string]any) string {
	return firstNonEmptyStr(toString(row["displayName"]), toString(row["branch"]), toString(row["path"]))
}

func formatCleanupReason(value map[string]any) string {
	evaluation, _ := value["evaluation"].(map[string]any)
	if evaluation == nil {
		evaluation = value
	}
	if cause := toString(evaluation["cause"]); cause != "" {
		return strings.ReplaceAll(cause, "-", " ")
	}
	if reason := toString(evaluation["reason"]); reason != "" {
		return strings.ReplaceAll(reason, "-", " ")
	}
	return toString(value["error"])
}

func formatCLIValue(value any) string {
	if value == nil {
		return "null"
	}
	if _, ok := value.(map[string]any); ok {
		encoded, _ := json.Marshal(value)
		return string(encoded)
	}
	if _, ok := value.([]any); ok {
		encoded, _ := json.Marshal(value)
		return string(encoded)
	}
	return fmt.Sprint(value)
}

func toString(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func valueOr(value any, fallback string) string {
	if value == nil || toString(value) == "" {
		return fallback
	}
	return formatCLIValue(value)
}

func boolValue(value any) bool {
	b, _ := value.(bool)
	return b
}

func intValue(value any) int {
	switch number := value.(type) {
	case float64:
		return int(number)
	case int:
		return number
	case json.Number:
		parsed, _ := number.Int64()
		return int(parsed)
	default:
		return 0
	}
}

func asMap(value any) map[string]any {
	result, _ := value.(map[string]any)
	return result
}
