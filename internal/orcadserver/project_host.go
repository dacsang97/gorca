package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type projectHostFailure struct {
	code    string
	message string
}

func (e projectHostFailure) Error() string { return e.message }

func projectHostRPCError(err error) *orcarpc.RPCError {
	var failure projectHostFailure
	if errors.As(err, &failure) {
		return rpcError(failure.code, failure.message)
	}
	return rpcError("runtime_error", err.Error())
}

func projectHostInvalid(message string) error {
	return projectHostFailure{code: "invalid_argument", message: message}
}

func projectHostNotFound(message string) error {
	return projectHostFailure{code: "not_found", message: message}
}

func projectHostUnsupported(message string) error {
	return projectHostFailure{code: "unsupported", message: message}
}

func (s *runtimeServer) dispatchProjectHostMutation(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	switch req.Method {
	case "project.update":
		return s.updateProject(ctx, req.Params)
	case "projectHostSetup.create":
		return s.createProjectHostSetup(ctx, req.Params)
	case "projectHostSetup.setupExistingFolder":
		return s.setupProjectExistingFolder(ctx, req.Params)
	case "projectHostSetup.clone":
		return s.cloneProjectHostSetup(ctx, req.Params)
	case "projectHostSetup.update":
		return s.updateProjectHostSetup(ctx, req.Params)
	case "projectHostSetup.delete":
		return s.deleteProjectHostSetup(ctx, req.Params)
	default:
		return nil, rpcError("method_not_found", "Unknown project host setup method: "+req.Method)
	}
}

func (s *runtimeServer) updateProject(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var params struct {
		ProjectID string          `json:"projectId"`
		Updates   json.RawMessage `json:"updates"`
	}
	if json.Unmarshal(raw, &params) != nil || strings.TrimSpace(params.ProjectID) == "" || len(params.Updates) == 0 {
		return nil, rpcError("invalid_argument", "projectId and updates are required")
	}
	updates, rpcErr := decodeProjectUpdate(params.Updates)
	if rpcErr != nil {
		return nil, rpcErr
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before updating projects")
	}
	now := time.Now().UnixMilli()
	var project json.RawMessage
	_, err := store.MutateDomains(ctx, []string{"projects"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		rows, err := projectHostRows(cur["projects"], "projects")
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if projectHostString(row, "id") != params.ProjectID {
				continue
			}
			applyProjectUpdates(row, updates, now)
			project, err = json.Marshal(row)
			if err != nil {
				return nil, err
			}
			encoded, err := json.Marshal(rows)
			if err != nil {
				return nil, err
			}
			return map[string]json.RawMessage{"projects": encoded}, nil
		}
		return nil, projectHostNotFound("Project not found: " + params.ProjectID)
	})
	if err != nil {
		return nil, projectHostRPCError(err)
	}
	s.catalog.noteWorkspaceMutated()
	s.emitReposChanged()
	return map[string]any{"project": project}, nil
}

func decodeProjectUpdate(raw json.RawMessage) (map[string]json.RawMessage, *orcarpc.RPCError) {
	var updates map[string]json.RawMessage
	if json.Unmarshal(raw, &updates) != nil || updates == nil {
		return nil, rpcError("invalid_argument", "updates must be an object")
	}
	for _, key := range []string{"displayName", "badgeColor", "shortCode"} {
		if value, ok := updates[key]; ok {
			var text string
			if isJSONNull(value) || json.Unmarshal(value, &text) != nil {
				return nil, rpcError("invalid_argument", key+" must be a string")
			}
		}
	}
	if value, ok := updates["members"]; ok {
		var members []map[string]json.RawMessage
		if !strings.HasPrefix(strings.TrimSpace(string(value)), "[") || json.Unmarshal(value, &members) != nil || len(members) > 128 {
			return nil, rpcError("invalid_argument", "members must be an array of at most 128 projects members")
		}
		for _, member := range members {
			for _, key := range []string{"id", "displayName", "kind"} {
				if projectHostString(member, key) == "" {
					return nil, rpcError("invalid_argument", "Each project member requires id, displayName, and kind")
				}
			}
			kind := projectHostString(member, "kind")
			if kind != "git" && kind != "folder" {
				return nil, rpcError("invalid_argument", "Project member kind must be git or folder")
			}
		}
	}
	if value, ok := updates["config"]; ok {
		var config map[string]json.RawMessage
		if json.Unmarshal(value, &config) != nil || config == nil {
			return nil, rpcError("invalid_argument", "config must be an object")
		}
	}
	if value, ok := updates["localWindowsRuntimePreference"]; ok {
		var pref struct {
			Kind   string `json:"kind"`
			Distro string `json:"distro"`
			Git    string `json:"git"`
		}
		if json.Unmarshal(value, &pref) != nil {
			return nil, rpcError("invalid_argument", "Invalid localWindowsRuntimePreference")
		}
		switch pref.Kind {
		case "inherit-global", "windows-host":
		case "wsl":
			if strings.TrimSpace(pref.Distro) == "" || pref.Git != "" && pref.Git != "windows-host" {
				return nil, rpcError("invalid_argument", "Invalid WSL runtime preference")
			}
		default:
			return nil, rpcError("invalid_argument", "Invalid localWindowsRuntimePreference kind")
		}
	}
	return updates, nil
}

func applyProjectUpdates(row map[string]json.RawMessage, updates map[string]json.RawMessage, now int64) {
	portableChanged := false
	for _, key := range []string{"displayName", "badgeColor"} {
		if raw, ok := updates[key]; ok {
			var value string
			_ = json.Unmarshal(raw, &value)
			if value = strings.TrimSpace(value); value != "" {
				row[key], _ = json.Marshal(value)
				portableChanged = true
			}
		}
	}
	if raw, ok := updates["shortCode"]; ok {
		var value string
		_ = json.Unmarshal(raw, &value)
		value = strings.ToUpper(strings.TrimSpace(value))
		if value == "" {
			delete(row, "shortCode")
		} else {
			row["shortCode"], _ = json.Marshal(value)
		}
		portableChanged = true
	}
	for _, key := range []string{"members", "config", "localWindowsRuntimePreference"} {
		if raw, ok := updates[key]; ok {
			row[key] = append(json.RawMessage(nil), raw...)
			if key != "localWindowsRuntimePreference" {
				portableChanged = true
			}
		}
	}
	if portableChanged {
		var previous int64
		_ = json.Unmarshal(row["configUpdatedAt"], &previous)
		if now <= previous {
			now = previous + 1
		}
		row["configUpdatedAt"], _ = json.Marshal(now)
	}
	row["updatedAt"], _ = json.Marshal(now)
}

func (s *runtimeServer) createProjectHostSetup(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var params struct {
		ProjectID    string `json:"projectId"`
		HostID       string `json:"hostId"`
		SetupID      string `json:"setupId"`
		Path         string `json:"path"`
		Kind         string `json:"kind"`
		DisplayName  string `json:"displayName"`
		WorktreeBase string `json:"worktreeBasePath"`
		GitUsername  string `json:"gitUsername"`
		SetupState   string `json:"setupState"`
		SetupMethod  string `json:"setupMethod"`
	}
	if json.Unmarshal(raw, &params) != nil || strings.TrimSpace(params.ProjectID) == "" {
		return nil, rpcError("invalid_argument", "projectId is required")
	}
	hostID, err := normalizeProjectHostID(params.HostID)
	if err != nil {
		return nil, projectHostRPCError(err)
	}
	if params.Kind != "" && params.Kind != "git" && params.Kind != "folder" {
		return nil, rpcError("invalid_argument", "kind must be git or folder")
	}
	if params.SetupState != "" && !validProjectHostSetupState(params.SetupState) {
		return nil, rpcError("invalid_argument", "Invalid project host setup state")
	}
	if params.SetupMethod != "" && params.SetupMethod != "imported-existing-folder" && params.SetupMethod != "cloned" && params.SetupMethod != "provisioned" {
		return nil, rpcError("invalid_argument", "Invalid project host setup method")
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before creating project host setups")
	}
	now := time.Now().UnixMilli()
	var project, setup json.RawMessage
	_, err = store.MutateDomains(ctx, []string{"projects", "projectHostSetups"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		projects, err := projectHostRows(cur["projects"], "projects")
		if err != nil {
			return nil, err
		}
		setups, err := projectHostRows(cur["projectHostSetups"], "projectHostSetups")
		if err != nil {
			return nil, err
		}
		projectRow := findProjectHostRow(projects, params.ProjectID)
		if projectRow == nil {
			return nil, projectHostNotFound("Project not found: " + params.ProjectID)
		}
		for _, existing := range setups {
			if projectHostString(existing, "projectId") == params.ProjectID && projectHostRowHostID(existing) == hostID && projectHostString(existing, "memberId") == "" {
				return nil, projectHostFailure{code: "already_exists", message: "Project host setup already exists: " + projectHostString(existing, "id")}
			}
		}
		id := uniqueProjectHostSetupID(params.SetupID, params.ProjectID, hostID, setups)
		state := params.SetupState
		if state == "" {
			state = "not-set-up"
		}
		method := params.SetupMethod
		if method == "" {
			method = "provisioned"
		}
		displayName := strings.TrimSpace(params.DisplayName)
		if displayName == "" {
			displayName = projectHostString(projectRow, "displayName")
		}
		setupRow := map[string]any{
			"id": id, "projectId": params.ProjectID, "hostId": hostID, "executionHostId": hostID,
			"repoId": "", "path": strings.TrimSpace(params.Path), "displayName": displayName,
			"setupState": state, "setupMethod": method, "createdAt": now, "updatedAt": now,
		}
		if params.Kind != "" {
			setupRow["kind"] = params.Kind
		}
		if strings.TrimSpace(params.WorktreeBase) != "" {
			setupRow["worktreeBasePath"] = strings.TrimSpace(params.WorktreeBase)
		}
		if strings.TrimSpace(params.GitUsername) != "" {
			setupRow["gitUsername"] = strings.TrimSpace(params.GitUsername)
		}
		setup, err = json.Marshal(setupRow)
		if err != nil {
			return nil, err
		}
		setups = append(setups, map[string]json.RawMessage{})
		_ = json.Unmarshal(setup, &setups[len(setups)-1])
		project, err = json.Marshal(projectRow)
		if err != nil {
			return nil, err
		}
		encodedSetups, err := json.Marshal(setups)
		if err != nil {
			return nil, err
		}
		return map[string]json.RawMessage{"projectHostSetups": encodedSetups}, nil
	})
	if err != nil {
		return nil, projectHostRPCError(err)
	}
	s.catalog.noteWorkspaceMutated()
	s.emitReposChanged()
	return map[string]any{"result": map[string]json.RawMessage{"project": project, "setup": setup}}, nil
}

func (s *runtimeServer) setupProjectExistingFolder(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var params struct {
		ProjectID               string          `json:"projectId"`
		ProjectProviderIdentity json.RawMessage `json:"projectProviderIdentity"`
		HostID                  string          `json:"hostId"`
		Path                    string          `json:"path"`
		Kind                    string          `json:"kind"`
		DisplayName             string          `json:"displayName"`
		SetupMethod             string          `json:"setupMethod"`
	}
	if json.Unmarshal(raw, &params) != nil || strings.TrimSpace(params.ProjectID) == "" || strings.TrimSpace(params.Path) == "" {
		return nil, rpcError("invalid_argument", "projectId and path are required")
	}
	hostID, err := normalizeProjectHostID(params.HostID)
	if err != nil {
		return nil, projectHostRPCError(err)
	}
	if hostID != "local" {
		return nil, projectHostRPCError(projectHostUnsupported("Setting up an existing folder is available on the local host only"))
	}
	kind := params.Kind
	if kind == "" {
		kind = "git"
	}
	if kind != "git" && kind != "folder" {
		return nil, rpcError("invalid_argument", "kind must be git or folder")
	}
	method := params.SetupMethod
	if method == "" {
		method = "imported-existing-folder"
	}
	if method != "imported-existing-folder" && method != "cloned" {
		return nil, rpcError("invalid_argument", "setupMethod must be imported-existing-folder or cloned")
	}
	path, rpcErr := validateProjectFolderPath(params.Path, kind)
	if rpcErr != nil {
		return nil, rpcErr
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before setting up project folders")
	}
	return s.registerProjectFolder(ctx, store, params.ProjectID, hostID, path, kind, strings.TrimSpace(params.DisplayName), method, params.ProjectProviderIdentity)
}

func (s *runtimeServer) cloneProjectHostSetup(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var params struct {
		ProjectID               string          `json:"projectId"`
		ProjectProviderIdentity json.RawMessage `json:"projectProviderIdentity"`
		HostID                  string          `json:"hostId"`
		URL                     string          `json:"url"`
		Destination             string          `json:"destination"`
		FolderName              string          `json:"folderName"`
		DisplayName             string          `json:"displayName"`
	}
	if json.Unmarshal(raw, &params) != nil || strings.TrimSpace(params.ProjectID) == "" || strings.TrimSpace(params.URL) == "" || strings.TrimSpace(params.Destination) == "" {
		return nil, rpcError("invalid_argument", "projectId, url, and destination are required")
	}
	hostID, err := normalizeProjectHostID(params.HostID)
	if err != nil {
		return nil, projectHostRPCError(err)
	}
	if hostID != "local" {
		return nil, projectHostRPCError(projectHostUnsupported("Cloning project folders is available on the local host only"))
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before cloning project folders")
	}
	if !projectExists(ctx, store, params.ProjectID) {
		return nil, rpcError("not_found", "Project not found: "+params.ProjectID)
	}
	clonePath, rpcErr := cloneProjectToDestination(ctx, params.URL, params.Destination, params.FolderName)
	if rpcErr != nil {
		return nil, rpcErr
	}
	_, rpcErr = validateProjectFolderPath(clonePath, "git")
	if rpcErr != nil {
		return nil, rpcErr
	}
	return s.registerProjectFolder(ctx, store, params.ProjectID, hostID, clonePath, "git", strings.TrimSpace(params.DisplayName), "cloned", params.ProjectProviderIdentity)
}

func (s *runtimeServer) registerProjectFolder(ctx context.Context, store *profile.Store, projectID, hostID, path, kind, displayName, method string, providerIdentity json.RawMessage) (any, *orcarpc.RPCError) {
	now := time.Now().UnixMilli()
	var repo, project, setup json.RawMessage
	_, err := store.MutateDomains(ctx, []string{"projects", "repos", "projectHostSetups"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		projects, err := projectHostRows(cur["projects"], "projects")
		if err != nil {
			return nil, err
		}
		repos, err := projectHostRows(cur["repos"], "repos")
		if err != nil {
			return nil, err
		}
		setups, err := projectHostRows(cur["projectHostSetups"], "projectHostSetups")
		if err != nil {
			return nil, err
		}
		projectRow := findProjectHostRow(projects, projectID)
		if projectRow == nil {
			return nil, projectHostNotFound("Project not found: " + projectID)
		}
		repoRow := findLocalProjectRepoByPath(repos, path)
		if repoRow == nil {
			repoID, err := orcad.NewUUIDv4()
			if err != nil {
				return nil, err
			}
			name := filepath.Base(path)
			if displayName != "" {
				name = displayName
			}
			created := map[string]any{
				"id": repoID, "path": path, "displayName": name, "badgeColor": "#737373",
				"addedAt": now, "kind": kind, "executionHostId": hostID,
				"projectHostSetupMethod": method,
			}
			if kind == "folder" && strings.HasPrefix(projectID, "repo:") {
				created["linkedFolderProjectId"] = projectID
			}
			if hasProviderIdentity(providerIdentity) {
				var identity map[string]json.RawMessage
				_ = json.Unmarshal(providerIdentity, &identity)
				created["upstream"] = identity
			}
			data, err := json.Marshal(created)
			if err != nil {
				return nil, err
			}
			_ = json.Unmarshal(data, &repoRow)
			repos = append(repos, repoRow)
		} else {
			if linked := projectHostString(repoRow, "linkedFolderProjectId"); linked != "" && linked != projectID {
				return nil, projectHostInvalid("This folder is already linked to another project.")
			}
			if projectHostString(repoRow, "projectHostSetupMethod") != method {
				repoRow["projectHostSetupMethod"], _ = json.Marshal(method)
			}
			if displayName != "" {
				repoRow["displayName"], _ = json.Marshal(displayName)
			}
			if kind == "folder" && strings.HasPrefix(projectID, "repo:") {
				repoRow["linkedFolderProjectId"], _ = json.Marshal(projectID)
			}
		}
		actualKind := firstNonempty(projectHostString(repoRow, "kind"), kind)
		if err := validateProjectProviderForFolder(path, actualKind, projectRow, providerIdentity); err != nil {
			return nil, err
		}
		if hasProviderIdentity(providerIdentity) && (len(repoRow["upstream"]) == 0 || isJSONNull(repoRow["upstream"])) {
			var identity map[string]json.RawMessage
			_ = json.Unmarshal(providerIdentity, &identity)
			repoRow["upstream"], _ = json.Marshal(identity)
		}
		repoID := projectHostString(repoRow, "id")
		if repoID == "" {
			return nil, projectHostFailure{code: "runtime_error", message: "Registered project folder has no id"}
		}
		if displayName == "" {
			displayName = firstNonempty(projectHostString(repoRow, "displayName"), filepath.Base(path))
		}
		var setupRow map[string]json.RawMessage
		for _, existing := range setups {
			if projectHostString(existing, "repoId") == repoID && projectHostRowHostID(existing) == hostID {
				if projectHostString(existing, "projectId") != projectID {
					return nil, projectHostInvalid("This folder is already set up for another project.")
				}
				setupRow = existing
				break
			}
		}
		if setupRow == nil {
			createdAt, _ := json.Marshal(now)
			setupRow = map[string]json.RawMessage{
				"id": mustProjectHostRaw(repoID), "projectId": mustProjectHostRaw(projectID),
				"hostId": mustProjectHostRaw(hostID), "executionHostId": mustProjectHostRaw(hostID),
				"repoId": mustProjectHostRaw(repoID), "createdAt": createdAt,
			}
			setups = append(setups, setupRow)
		}
		setupRow["path"], _ = json.Marshal(path)
		setupRow["displayName"], _ = json.Marshal(displayName)
		setupRow["kind"], _ = json.Marshal(actualKind)
		setupRow["setupState"], _ = json.Marshal("ready")
		setupRow["setupMethod"], _ = json.Marshal(method)
		setupRow["updatedAt"], _ = json.Marshal(now)
		appendProjectSourceRepo(projectRow, repoID)
		project, err = json.Marshal(projectRow)
		if err != nil {
			return nil, err
		}
		setup, err = json.Marshal(setupRow)
		if err != nil {
			return nil, err
		}
		repo, err = json.Marshal(repoRow)
		if err != nil {
			return nil, err
		}
		repoData, err := json.Marshal(repos)
		if err != nil {
			return nil, err
		}
		projectData, err := json.Marshal(projects)
		if err != nil {
			return nil, err
		}
		setupsData, err := json.Marshal(setups)
		if err != nil {
			return nil, err
		}
		return map[string]json.RawMessage{"repos": repoData, "projects": projectData, "projectHostSetups": setupsData}, nil
	})
	if err != nil {
		return nil, projectHostRPCError(err)
	}
	s.catalog.noteWorkspaceMutated()
	s.emitReposChanged()
	return map[string]any{"result": map[string]json.RawMessage{"project": project, "setup": setup, "repo": repo}}, nil
}

func (s *runtimeServer) updateProjectHostSetup(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var params struct {
		SetupID string          `json:"setupId"`
		HostID  string          `json:"hostId"`
		Updates json.RawMessage `json:"updates"`
	}
	if json.Unmarshal(raw, &params) != nil || strings.TrimSpace(params.SetupID) == "" || len(params.Updates) == 0 {
		return nil, rpcError("invalid_argument", "setupId and updates are required")
	}
	var updates map[string]json.RawMessage
	if json.Unmarshal(params.Updates, &updates) != nil || updates == nil {
		return nil, rpcError("invalid_argument", "updates must be an object")
	}
	if rpcErr := validateProjectHostSetupUpdates(updates); rpcErr != nil {
		return nil, rpcErr
	}
	var requestedHost string
	if params.HostID != "" {
		var err error
		requestedHost, err = normalizeProjectHostID(params.HostID)
		if err != nil {
			return nil, projectHostRPCError(err)
		}
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before updating project host setups")
	}
	now := time.Now().UnixMilli()
	var project, setup, repo json.RawMessage
	_, err := store.MutateDomains(ctx, []string{"projects", "repos", "projectHostSetups"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		projects, err := projectHostRows(cur["projects"], "projects")
		if err != nil {
			return nil, err
		}
		repos, err := projectHostRows(cur["repos"], "repos")
		if err != nil {
			return nil, err
		}
		setups, err := projectHostRows(cur["projectHostSetups"], "projectHostSetups")
		if err != nil {
			return nil, err
		}
		setupRow, repoRow, stored := findProjectHostSetupForMutation(setups, repos, projects, params.SetupID, requestedHost)
		if setupRow == nil {
			return nil, projectHostNotFound("Project host setup not found: " + params.SetupID)
		}
		if requestedHost == "" {
			requestedHost = projectHostRowHostID(setupRow)
		}
		projectRow := findProjectHostRow(projects, projectHostString(setupRow, "projectId"))
		if projectRow == nil {
			return nil, projectHostNotFound("Project not found: " + projectHostString(setupRow, "projectId"))
		}
		if repoRow != nil {
			if err := applyRepoBackedSetupUpdates(setupRow, repoRow, updates, now, projectHostString(setupRow, "projectId")); err != nil {
				return nil, err
			}
			if !stored {
				setups = append(setups, setupRow)
			}
			if rawSetup, err := json.Marshal(setupRow); err == nil {
				setup = rawSetup
			}
			if rawRepo, err := json.Marshal(repoRow); err == nil {
				repo = rawRepo
			}
		} else {
			if _, ok := updates["pinFolderProjectId"]; ok {
				return nil, projectHostInvalid("Only a registered folder can be linked to another project.")
			}
			applyIndependentSetupUpdates(setupRow, updates, now)
			setup, err = json.Marshal(setupRow)
			if err != nil {
				return nil, err
			}
		}
		project, err = json.Marshal(projectRow)
		if err != nil {
			return nil, err
		}
		projectData, err := json.Marshal(projects)
		if err != nil {
			return nil, err
		}
		setupData, err := json.Marshal(setups)
		if err != nil {
			return nil, err
		}
		updatesOut := map[string]json.RawMessage{"projects": projectData, "projectHostSetups": setupData}
		if repoRow != nil {
			repoData, err := json.Marshal(repos)
			if err != nil {
				return nil, err
			}
			updatesOut["repos"] = repoData
		}
		return updatesOut, nil
	})
	if err != nil {
		return nil, projectHostRPCError(err)
	}
	s.catalog.noteWorkspaceMutated()
	s.emitReposChanged()
	result := map[string]json.RawMessage{"project": project, "setup": setup}
	if len(repo) > 0 {
		result["repo"] = repo
	}
	return map[string]any{"result": result}, nil
}

func (s *runtimeServer) deleteProjectHostSetup(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var params struct {
		SetupID string `json:"setupId"`
		HostID  string `json:"hostId"`
		Force   *bool  `json:"force"`
	}
	if json.Unmarshal(raw, &params) != nil || strings.TrimSpace(params.SetupID) == "" {
		return nil, rpcError("invalid_argument", "setupId is required")
	}
	var requestedHost string
	if params.HostID != "" {
		var err error
		requestedHost, err = normalizeProjectHostID(params.HostID)
		if err != nil {
			return nil, projectHostRPCError(err)
		}
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before deleting project host setups")
	}
	if params.Force != nil && !*params.Force {
		projects, err := readProjectHostRows(ctx, store, "projects")
		if err != nil {
			return nil, projectHostRPCError(err)
		}
		setups, err := readProjectHostRows(ctx, store, "projectHostSetups")
		if err != nil {
			return nil, projectHostRPCError(err)
		}
		repos, err := readProjectHostRows(ctx, store, "repos")
		if err != nil {
			return nil, projectHostRPCError(err)
		}
		_, repoRow, _ := findProjectHostSetupForMutation(setups, repos, projects, params.SetupID, requestedHost)
		if repoRow != nil {
			liveTerminals, workspaces, err := s.projectHostSetupImpact(ctx, projectHostString(repoRow, "id"), projectHostRowHostID(repoRow))
			if err != nil {
				return nil, projectHostRPCError(err)
			}
			if message := projectSetupRemovalRefusal(liveTerminals, workspaces); message != "" {
				return nil, rpcError("runtime_error", message)
			}
		}
	}
	var project, setup, repo json.RawMessage
	_, err := store.MutateDomains(ctx, []string{"projects", "repos", "projectHostSetups"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		projects, err := projectHostRows(cur["projects"], "projects")
		if err != nil {
			return nil, err
		}
		repos, err := projectHostRows(cur["repos"], "repos")
		if err != nil {
			return nil, err
		}
		setups, err := projectHostRows(cur["projectHostSetups"], "projectHostSetups")
		if err != nil {
			return nil, err
		}
		setupRow, repoRow, stored := findProjectHostSetupForMutation(setups, repos, projects, params.SetupID, requestedHost)
		if setupRow == nil {
			return nil, projectHostNotFound("Project host setup not found: " + params.SetupID)
		}
		projectRow := findProjectHostRow(projects, projectHostString(setupRow, "projectId"))
		if projectRow == nil {
			return nil, projectHostNotFound("Project not found: " + projectHostString(setupRow, "projectId"))
		}
		if repoRow != nil {
			repo, err = json.Marshal(repoRow)
			if err != nil {
				return nil, err
			}
			repoID := projectHostString(repoRow, "id")
			keptRepos := make([]map[string]json.RawMessage, 0, len(repos)-1)
			for _, row := range repos {
				if projectHostString(row, "id") == repoID && projectHostRowHostID(row) == projectHostRowHostID(setupRow) {
					continue
				}
				keptRepos = append(keptRepos, row)
			}
			repos = keptRepos
		}
		setup, err = json.Marshal(setupRow)
		if err != nil {
			return nil, err
		}
		if stored {
			keptSetups := make([]map[string]json.RawMessage, 0, len(setups)-1)
			for _, row := range setups {
				if projectHostString(row, "id") == projectHostString(setupRow, "id") && projectHostRowHostID(row) == projectHostRowHostID(setupRow) {
					continue
				}
				keptSetups = append(keptSetups, row)
			}
			setups = keptSetups
		}
		project, err = json.Marshal(projectRow)
		if err != nil {
			return nil, err
		}
		projectData, err := json.Marshal(projects)
		if err != nil {
			return nil, err
		}
		setupData, err := json.Marshal(setups)
		if err != nil {
			return nil, err
		}
		repoData, err := json.Marshal(repos)
		if err != nil {
			return nil, err
		}
		return map[string]json.RawMessage{"projects": projectData, "projectHostSetups": setupData, "repos": repoData}, nil
	})
	if err != nil {
		return nil, projectHostRPCError(err)
	}
	s.catalog.noteWorkspaceMutated()
	s.emitReposChanged()
	result := map[string]json.RawMessage{"project": project, "setup": setup}
	if len(repo) > 0 {
		result["repo"] = repo
	}
	return map[string]any{"result": result}, nil
}

func (s *runtimeServer) projectHostSetupImpact(ctx context.Context, repoID, hostID string) (int, int, error) {
	ws := s.catalog.currentWorkspace()
	workspaces := make(map[string]bool)
	for id, meta := range ws.WorktreeMeta {
		metaHostID := "local"
		if meta.HostID != nil && *meta.HostID != "" {
			metaHostID = *meta.HostID
		}
		if strings.HasPrefix(id, repoID+"::") && metaHostID == hostID {
			workspaces[id] = true
		}
	}
	for alias, keys := range ws.WorktreeIdentityAliases {
		aliasHost, worktreeID, ok := strings.Cut(alias, "|")
		if !ok || aliasHost != hostID || !strings.HasPrefix(worktreeID, repoID+"::") {
			continue
		}
		for _, key := range keys {
			if _, ok := ws.WorktreeMetaByIdentity[key]; ok {
				workspaces[worktreeID] = true
				break
			}
		}
	}
	if s.terminal == nil || !s.terminal.hasLiveHost() {
		return 0, len(workspaces), nil
	}
	sessions, err := s.terminal.listSessions(ctx)
	if err != nil {
		return 0, 0, projectHostFailure{code: "runtime_error", message: "Unable to verify whether this project setup is in use: " + err.Error()}
	}
	liveTerminals := 0
	for _, session := range sessions.Sessions {
		terminal, ok := s.terminal.liveRecord(session)
		if !ok {
			continue
		}
		if strings.HasPrefix(terminal.WorktreeID, repoID+"::") && (terminal.ExecutionHostID == "" || terminal.ExecutionHostID == hostID) {
			liveTerminals++
		}
	}
	return liveTerminals, len(workspaces), nil
}

func projectSetupRemovalRefusal(liveTerminals, workspaces int) string {
	var reasons []string
	if liveTerminals > 0 {
		reasons = append(reasons, fmt.Sprintf("%d terminal%s still open", liveTerminals, pluralSuffix(liveTerminals)))
	}
	if workspaces > 0 {
		reasons = append(reasons, fmt.Sprintf("saved details for %d workspace%s", workspaces, pluralSuffix(workspaces)))
	}
	if len(reasons) == 0 {
		return ""
	}
	return "This project has " + strings.Join(reasons, " and ") + ". Removing it detaches those terminals from Orca and deletes the saved workspace details. Re-run with --force to remove it anyway."
}

func pluralSuffix(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

func validateProjectHostSetupUpdates(updates map[string]json.RawMessage) *orcarpc.RPCError {
	for _, key := range []string{"displayName", "path", "worktreeBasePath", "gitUsername", "pinFolderProjectId"} {
		if raw, ok := updates[key]; ok {
			var value string
			if isJSONNull(raw) || json.Unmarshal(raw, &value) != nil {
				return rpcError("invalid_argument", key+" must be a string")
			}
		}
	}
	if raw, ok := updates["setupState"]; ok {
		var state string
		if json.Unmarshal(raw, &state) != nil || !validProjectHostSetupState(state) {
			return rpcError("invalid_argument", "Invalid project host setup state")
		}
	}
	if raw, ok := updates["setupMethod"]; ok {
		var method string
		if json.Unmarshal(raw, &method) != nil || method != "legacy-repo" && method != "imported-existing-folder" && method != "cloned" && method != "provisioned" {
			return rpcError("invalid_argument", "Invalid project host setup method")
		}
	}
	if raw, ok := updates["kind"]; ok {
		var kind string
		if json.Unmarshal(raw, &kind) != nil || kind != "git" && kind != "folder" {
			return rpcError("invalid_argument", "kind must be git or folder")
		}
	}
	return nil
}

func applyIndependentSetupUpdates(setup map[string]json.RawMessage, updates map[string]json.RawMessage, now int64) {
	for _, key := range []string{"displayName", "path"} {
		if raw, ok := updates[key]; ok {
			var value string
			_ = json.Unmarshal(raw, &value)
			if value = strings.TrimSpace(value); value != "" {
				setup[key], _ = json.Marshal(value)
			}
		}
	}
	if raw, ok := updates["worktreeBasePath"]; ok {
		var value string
		_ = json.Unmarshal(raw, &value)
		if value = strings.TrimSpace(value); value == "" {
			delete(setup, "worktreeBasePath")
		} else {
			setup["worktreeBasePath"], _ = json.Marshal(value)
		}
	}
	if raw, ok := updates["gitUsername"]; ok {
		var value string
		_ = json.Unmarshal(raw, &value)
		if value = strings.TrimSpace(value); value == "" {
			delete(setup, "gitUsername")
		} else {
			setup["gitUsername"], _ = json.Marshal(value)
		}
	}
	for _, key := range []string{"kind", "setupState", "setupMethod"} {
		if raw, ok := updates[key]; ok {
			setup[key] = append(json.RawMessage(nil), raw...)
		}
	}
	setup["updatedAt"], _ = json.Marshal(now)
}

func applyRepoBackedSetupUpdates(setup, repo map[string]json.RawMessage, updates map[string]json.RawMessage, now int64, projectID string) error {
	if raw, ok := updates["path"]; ok {
		var value string
		_ = json.Unmarshal(raw, &value)
		if value != projectHostString(repo, "path") {
			return projectHostInvalid("Repo-backed project host setup paths must be changed by re-importing the project.")
		}
	}
	if raw, ok := updates["setupState"]; ok {
		var state string
		_ = json.Unmarshal(raw, &state)
		if state != "ready" {
			return projectHostInvalid("Repo-backed project host setups cannot be marked unavailable.")
		}
	}
	if _, ok := updates["gitUsername"]; ok {
		return projectHostInvalid("Repo-backed project host setups take their git username from git config.")
	}
	if raw, ok := updates["pinFolderProjectId"]; ok {
		var pin string
		_ = json.Unmarshal(raw, &pin)
		if !strings.HasPrefix(pin, "repo:") || pin != projectID || projectHostString(repo, "kind") != "folder" || projectHostString(setup, "setupState") != "ready" {
			return projectHostInvalid("The source folder changed. Select the project again.")
		}
		repo["linkedFolderProjectId"], _ = json.Marshal(pin)
	}
	if raw, ok := updates["displayName"]; ok {
		repo["displayName"] = append(json.RawMessage(nil), raw...)
	}
	if raw, ok := updates["worktreeBasePath"]; ok {
		var value string
		_ = json.Unmarshal(raw, &value)
		if value = strings.TrimSpace(value); value == "" {
			delete(repo, "worktreeBasePath")
		} else {
			repo["worktreeBasePath"], _ = json.Marshal(value)
		}
	}
	if raw, ok := updates["kind"]; ok {
		var kind string
		_ = json.Unmarshal(raw, &kind)
		if kind == "git" && projectHostString(repo, "kind") == "folder" {
			if _, rpcErr := validateProjectFolderPath(projectHostString(repo, "path"), "git"); rpcErr != nil {
				return projectHostInvalid(rpcErr.Message)
			}
		}
		repo["kind"] = append(json.RawMessage(nil), raw...)
	}
	if raw, ok := updates["setupMethod"]; ok {
		var method string
		_ = json.Unmarshal(raw, &method)
		if method == "provisioned" {
			return projectHostInvalid("Repo-backed project host setups cannot be marked provisioned.")
		}
		if method != "legacy-repo" {
			repo["projectHostSetupMethod"], _ = json.Marshal(method)
		}
	}
	for key, value := range map[string]string{
		"displayName": "displayName", "kind": "kind", "worktreeBasePath": "worktreeBasePath",
		"setupState": "setupState", "setupMethod": "setupMethod",
	} {
		if raw, ok := updates[key]; ok {
			setup[value] = append(json.RawMessage(nil), raw...)
		}
	}
	if _, ok := updates["setupState"]; !ok {
		setup["setupState"], _ = json.Marshal("ready")
	}
	if _, ok := updates["setupMethod"]; !ok {
		if method := projectHostString(repo, "projectHostSetupMethod"); method != "" {
			setup["setupMethod"], _ = json.Marshal(method)
		}
	}
	setup["path"] = append(json.RawMessage(nil), repo["path"]...)
	setup["updatedAt"], _ = json.Marshal(now)
	repo["updatedAt"], _ = json.Marshal(now)
	return nil
}

func validateProjectFolderPath(rawPath, kind string) (string, *orcarpc.RPCError) {
	path, err := filepath.Abs(strings.TrimSpace(rawPath))
	if err != nil {
		return "", rpcError("invalid_argument", "Invalid project path")
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsPermission(err) {
			return "", rpcError("permission_denied", "Permission denied accessing project path")
		}
		return "", rpcError("not_found", "Project directory does not exist")
	}
	if !info.IsDir() {
		return "", rpcError("invalid_argument", "Project path is not a directory")
	}
	if kind == "git" {
		root, err := gitRepoRoot(path)
		if err != nil {
			return "", rpcError("not_git_repo", "Directory is not a Git repository")
		}
		if !workspace.PathsEqual(root, path) {
			return "", rpcError("invalid_argument", "Project path must be the Git repository root")
		}
	}
	return path, nil
}

func gitRepoRoot(path string) (string, error) {
	cmd := exec.Command("git", "-C", path, "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func cloneProjectToDestination(ctx context.Context, source, destination, folderName string) (string, *orcarpc.RPCError) {
	source = strings.TrimSpace(source)
	destination = strings.TrimSpace(destination)
	if source == "" || destination == "" {
		return "", rpcError("invalid_argument", "Clone URL and destination are required")
	}
	if !filepath.IsAbs(destination) {
		return "", rpcError("invalid_argument", "Clone destination must be an absolute path")
	}
	name := strings.TrimSpace(folderName)
	if name == "" {
		name = cloneProjectNameFromURL(source)
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\\`) || filepath.Base(name) != name {
		return "", rpcError("invalid_argument", "Invalid clone folder name")
	}
	parent, err := filepath.Abs(destination)
	if err != nil {
		return "", rpcError("invalid_argument", "Invalid clone destination")
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", rpcError("permission_denied", "Unable to create clone destination: "+err.Error())
	}
	parentInfo, err := os.Stat(parent)
	if err != nil || !parentInfo.IsDir() {
		return "", rpcError("invalid_argument", "Clone destination is not a directory")
	}
	target := filepath.Join(parent, name)
	if _, err := os.Lstat(target); err == nil {
		return "", rpcError("already_exists", "Clone destination already exists")
	} else if !os.IsNotExist(err) {
		return "", rpcError("runtime_error", err.Error())
	}
	staging, err := os.MkdirTemp(parent, ".gorca-project-clone-")
	if err != nil {
		return "", rpcError("runtime_error", err.Error())
	}
	defer os.RemoveAll(staging)
	cmd := exec.CommandContext(ctx, "git", "clone", "--", source, staging)
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return "", rpcError("cancelled", "Project clone was cancelled")
		}
		message := strings.TrimSpace(string(out))
		if message == "" {
			message = err.Error()
		}
		return "", rpcError("runtime_error", "Clone failed: "+message)
	}
	if _, err := os.Lstat(target); err == nil {
		return "", rpcError("already_exists", "Clone destination already exists")
	} else if !os.IsNotExist(err) {
		return "", rpcError("runtime_error", err.Error())
	}
	parentRoot, err := os.OpenRoot(parent)
	if err != nil {
		return "", rpcError("runtime_error", err.Error())
	}
	err = renameNoClobber(parentRoot, filepath.Base(staging), filepath.Base(target))
	_ = parentRoot.Close()
	if err != nil {
		if os.IsExist(err) {
			return "", rpcError("already_exists", "Clone destination already exists")
		}
		return "", rpcError("runtime_error", err.Error())
	}
	return target, nil
}

func cloneProjectNameFromURL(source string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(source), ".git")
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Path != "" {
		return filepath.Base(strings.TrimSuffix(parsed.Path, "/"))
	}
	if colon := strings.LastIndex(trimmed, ":"); colon >= 0 && !strings.Contains(trimmed, "://") {
		trimmed = trimmed[colon+1:]
	}
	return filepath.Base(strings.TrimSuffix(strings.TrimRight(trimmed, "/\\"), ".git"))
}

func validateProjectProviderForFolder(path, kind string, project map[string]json.RawMessage, rawIdentity json.RawMessage) error {
	var identity map[string]json.RawMessage
	if len(rawIdentity) > 0 {
		_ = json.Unmarshal(rawIdentity, &identity)
	} else if len(project["providerIdentity"]) > 0 {
		_ = json.Unmarshal(project["providerIdentity"], &identity)
	}
	owner, repo := projectHostString(identity, "owner"), projectHostString(identity, "repo")
	if projectHostString(identity, "provider") != "github" || owner == "" || repo == "" || kind != "git" {
		return nil
	}
	cmd := exec.Command("git", "-C", path, "remote", "get-url", "origin")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	remoteOwner, remoteRepo := gitHubOwnerRepo(strings.TrimSpace(string(out)))
	if remoteOwner != "" && (!strings.EqualFold(remoteOwner, owner) || !strings.EqualFold(remoteRepo, repo)) {
		return projectHostInvalid(fmt.Sprintf("Imported folder does not match the selected project: Git remote origin points at %s/%s, not %s/%s.", remoteOwner, remoteRepo, owner, repo))
	}
	return nil
}

func gitHubOwnerRepo(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	path := ""
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Path != "" {
		path = parsed.Path
	} else if colon := strings.LastIndex(trimmed, ":"); colon >= 0 && !strings.Contains(trimmed, "://") {
		path = trimmed[colon+1:]
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) != 2 {
		return "", ""
	}
	return parts[0], strings.TrimSuffix(parts[1], ".git")
}

func hasProviderIdentity(raw json.RawMessage) bool {
	var identity map[string]json.RawMessage
	if json.Unmarshal(raw, &identity) != nil {
		return false
	}
	return projectHostString(identity, "provider") == "github" && projectHostString(identity, "owner") != "" && projectHostString(identity, "repo") != ""
}

func projectExists(ctx context.Context, store *profile.Store, projectID string) bool {
	raw, err := store.ReadRawDomain(ctx, "projects")
	if err != nil {
		return false
	}
	rows, err := projectHostRows(raw, "projects")
	return err == nil && findProjectHostRow(rows, projectID) != nil
}

func readProjectHostRows(ctx context.Context, store *profile.Store, domain string) ([]map[string]json.RawMessage, error) {
	raw, err := store.ReadRawDomain(ctx, domain)
	if err != nil {
		return nil, err
	}
	return projectHostRows(raw, domain)
}

func projectHostRows(raw json.RawMessage, domain string) ([]map[string]json.RawMessage, error) {
	if len(raw) == 0 {
		return []map[string]json.RawMessage{}, nil
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("profile: invalid %s data: %w", domain, err)
	}
	if rows == nil {
		rows = []map[string]json.RawMessage{}
	}
	return rows, nil
}

func findProjectHostRow(rows []map[string]json.RawMessage, id string) map[string]json.RawMessage {
	for _, row := range rows {
		if projectHostString(row, "id") == id {
			return row
		}
	}
	return nil
}

func findLocalProjectRepoByPath(rows []map[string]json.RawMessage, path string) map[string]json.RawMessage {
	for _, row := range rows {
		if projectHostRowHostID(row) == "local" && workspace.PathsEqual(projectHostString(row, "path"), path) {
			return row
		}
	}
	return nil
}

func findProjectHostSetupForMutation(setups, repos, projects []map[string]json.RawMessage, setupID, requestedHost string) (map[string]json.RawMessage, map[string]json.RawMessage, bool) {
	for _, setup := range setups {
		if projectHostString(setup, "id") == setupID && (requestedHost == "" || projectHostRowHostID(setup) == requestedHost) {
			repoID := projectHostString(setup, "repoId")
			for _, repo := range repos {
				if projectHostString(repo, "id") == repoID && projectHostRowHostID(repo) == projectHostRowHostID(setup) {
					return setup, repo, true
				}
			}
			return setup, nil, true
		}
	}
	for _, repo := range repos {
		hostID := projectHostRowHostID(repo)
		if requestedHost != "" && requestedHost != hostID {
			continue
		}
		repoID := projectHostString(repo, "id")
		if setupID != repoID && setupID != "setup:local:"+repoID {
			continue
		}
		projectID := projectIDForRepo(projects, repoID)
		setup := map[string]json.RawMessage{
			"id": mustProjectHostRaw(setupID), "projectId": mustProjectHostRaw(projectID),
			"hostId": mustProjectHostRaw(hostID), "repoId": mustProjectHostRaw(repoID),
			"path": append(json.RawMessage(nil), repo["path"]...), "displayName": append(json.RawMessage(nil), repo["displayName"]...),
			"kind": append(json.RawMessage(nil), repo["kind"]...), "setupState": mustProjectHostRaw("ready"),
			"setupMethod": append(json.RawMessage(nil), repo["projectHostSetupMethod"]...),
		}
		if len(setup["setupMethod"]) == 0 {
			setup["setupMethod"] = mustProjectHostRaw("legacy-repo")
		}
		return setup, repo, false
	}
	return nil, nil, false
}

func projectIDForRepo(projects []map[string]json.RawMessage, repoID string) string {
	for _, project := range projects {
		var repoIDs []string
		_ = json.Unmarshal(project["sourceRepoIds"], &repoIDs)
		for _, id := range repoIDs {
			if id == repoID {
				return projectHostString(project, "id")
			}
		}
	}
	return repoID
}

func validProjectHostSetupState(value string) bool {
	switch value {
	case "ready", "not-set-up", "setting-up", "error", "unsupported":
		return true
	default:
		return false
	}
}

func normalizeProjectHostID(value string) (string, error) {
	hostID := strings.TrimSpace(value)
	if hostID == "" {
		return "", projectHostInvalid("hostId is required")
	}
	if strings.HasPrefix(hostID, "runtime:") {
		if strings.TrimSpace(strings.TrimPrefix(hostID, "runtime:")) == "" {
			return "", projectHostInvalid("Invalid host ID")
		}
		return "local", nil
	}
	if hostID == "local" || strings.HasPrefix(hostID, "ssh:") && len(hostID) > len("ssh:") || strings.HasPrefix(hostID, "wsl:") && len(hostID) > len("wsl:") {
		return hostID, nil
	}
	return "", projectHostInvalid("Invalid host ID")
}

func projectHostRowHostID(row map[string]json.RawMessage) string {
	if hostID := projectHostString(row, "hostId"); hostID != "" {
		return hostID
	}
	if hostID := projectHostString(row, "executionHostId"); hostID != "" {
		return hostID
	}
	if connectionID := projectHostString(row, "connectionId"); connectionID != "" {
		return "ssh:" + connectionID
	}
	return "local"
}

func uniqueProjectHostSetupID(requested, projectID, hostID string, rows []map[string]json.RawMessage) string {
	base := strings.TrimSpace(requested)
	if base == "" {
		base = projectID + "::" + hostID
	}
	used := make(map[string]bool, len(rows))
	for _, row := range rows {
		used[projectHostString(row, "id")] = true
	}
	if !used[base] {
		return base
	}
	for suffix := 2; ; suffix++ {
		candidate := fmt.Sprintf("%s::%d", base, suffix)
		if !used[candidate] {
			return candidate
		}
	}
}

func appendProjectSourceRepo(project map[string]json.RawMessage, repoID string) {
	var ids []string
	_ = json.Unmarshal(project["sourceRepoIds"], &ids)
	for _, id := range ids {
		if id == repoID {
			return
		}
	}
	ids = append(ids, repoID)
	project["sourceRepoIds"], _ = json.Marshal(ids)
}

func projectHostString(row map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(row[key], &value)
	return value
}

func isJSONNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

func mustProjectHostRaw(value string) json.RawMessage {
	raw, _ := json.Marshal(value)
	return raw
}
