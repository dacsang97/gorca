package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type projectGroupMutationError struct {
	code    string
	message string
}

func (e *projectGroupMutationError) Error() string { return e.message }

func (s *runtimeServer) dispatchProjectGroup(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError, bool) {
	switch req.Method {
	case "projectGroup.create":
		out, rpcErr := s.createProjectGroup(ctx, req.Params)
		return out, rpcErr, true
	case "projectGroup.update":
		out, rpcErr := s.updateProjectGroup(ctx, req.Params)
		return out, rpcErr, true
	case "projectGroup.delete":
		out, rpcErr := s.deleteProjectGroup(ctx, req.Params)
		return out, rpcErr, true
	case "projectGroup.updateMany":
		out, rpcErr := s.updateProjectGroups(ctx, req.Params)
		return out, rpcErr, true
	case "projectGroup.moveProject":
		out, rpcErr := s.moveProjectToGroup(ctx, req.Params)
		return out, rpcErr, true
	case "projectGroup.checkHooks":
		out, rpcErr := s.checkProjectGroupHooks(ctx, req.Params)
		return out, rpcErr, true
	case "projectGroup.scanNested":
		out, rpcErr := s.scanProjectGroupNested(ctx, req.Params)
		return out, rpcErr, true
	case "projectGroup.importNested":
		out, rpcErr := s.importProjectGroupNested(ctx, req.Params)
		return out, rpcErr, true
	}
	return nil, nil, false
}

func (s *runtimeServer) createProjectGroup(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Name         string          `json:"name"`
		ParentPath   *string         `json:"parentPath"`
		ConnectionID json.RawMessage `json:"connectionId"`
		ParentGroup  json.RawMessage `json:"parentGroupId"`
		CreatedFrom  string          `json:"createdFrom"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.Name) == "" {
		return nil, rpcError("invalid_argument", "Missing group name")
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.ParentPath != nil && strings.TrimSpace(*p.ParentPath) == "" {
		p.ParentPath = nil
	}
	if p.CreatedFrom == "" {
		p.CreatedFrom = "manual"
	}
	if p.CreatedFrom != "manual" && p.CreatedFrom != "folder-scan" && p.CreatedFrom != "migration" {
		return nil, rpcError("invalid_argument", "Invalid group creation source")
	}
	connectionID, err := nullableString(p.ConnectionID)
	if err != nil {
		return nil, rpcError("invalid_argument", "Invalid connection ID")
	}
	parentGroupID, err := nullableString(p.ParentGroup)
	if err != nil {
		return nil, rpcError("invalid_argument", "Invalid parent group ID")
	}
	uid, err := orcad.NewUUIDv4()
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	groupID := uid
	now := time.Now().UnixMilli()
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("runtime_unavailable", "Project group storage is unavailable")
	}
	s.catalogRegistrationMu.Lock()
	defer s.catalogRegistrationMu.Unlock()
	var created map[string]json.RawMessage
	changed := false
	_, err = store.MutateDomains(ctx, []string{"projectGroups", "repos"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		groups, decErr := decodeProjectGroupRows(cur["projectGroups"])
		if decErr != nil {
			return nil, decErr
		}
		maxTabOrder := -1.0
		for _, group := range groups {
			maxTabOrder = math.Max(maxTabOrder, rawGroupNumber(group, "tabOrder"))
		}
		fields := map[string]any{
			"id": groupID, "name": p.Name, "parentPath": p.ParentPath, "connectionId": connectionID,
			"parentGroupId": parentGroupID, "createdFrom": p.CreatedFrom, "tabOrder": maxTabOrder + 1,
			"isCollapsed": false, "color": nil, "createdAt": now, "updatedAt": now,
		}
		if parentGroupID == nil {
			if rootOrder, ok, rootErr := nextRootProjectOrder(groups, cur["repos"]); rootErr != nil {
				return nil, rootErr
			} else if ok {
				fields["rootProjectOrder"] = rootOrder
			}
		}
		encoded, encErr := json.Marshal(fields)
		if encErr != nil {
			return nil, encErr
		}
		if err := json.Unmarshal(encoded, &created); err != nil {
			return nil, err
		}
		groups = append(groups, created)
		b, encErr := json.Marshal(groups)
		if encErr != nil {
			return nil, encErr
		}
		changed = true
		return map[string]json.RawMessage{"projectGroups": b}, nil
	})
	if err != nil {
		return nil, projectGroupRPCError(err)
	}
	if changed {
		s.projectGroupsChanged()
	}
	return map[string]any{"group": rawMapAsAny(created)}, nil
}

func (s *runtimeServer) updateProjectGroup(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		GroupID string                     `json:"groupId"`
		Updates map[string]json.RawMessage `json:"updates"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.GroupID) == "" || p.Updates == nil {
		return nil, rpcError("invalid_argument", "Group ID and updates are required")
	}
	groupID := strings.TrimPrefix(strings.TrimSpace(p.GroupID), "id:")
	if err := validateProjectGroupUpdates(p.Updates); err != nil {
		return nil, rpcError("invalid_argument", err.Error())
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("runtime_unavailable", "Project group storage is unavailable")
	}
	s.catalogRegistrationMu.Lock()
	defer s.catalogRegistrationMu.Unlock()
	var updated map[string]json.RawMessage
	changed := false
	_, err := store.MutateDomains(ctx, []string{"projectGroups"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		groups, decErr := decodeProjectGroupRows(cur["projectGroups"])
		if decErr != nil {
			return nil, decErr
		}
		for _, group := range groups {
			if rawGroupString(group, "id") != groupID {
				continue
			}
			if err := applyProjectGroupUpdates(group, p.Updates); err != nil {
				return nil, err
			}
			if err := setRawJSON(group, "updatedAt", time.Now().UnixMilli()); err != nil {
				return nil, err
			}
			updated = group
			b, encErr := json.Marshal(groups)
			if encErr != nil {
				return nil, encErr
			}
			changed = true
			return map[string]json.RawMessage{"projectGroups": b}, nil
		}
		return map[string]json.RawMessage{}, nil
	})
	if err != nil {
		return nil, projectGroupRPCError(err)
	}
	if changed {
		s.projectGroupsChanged()
	}
	return map[string]any{"group": rawMapAsAny(updated)}, nil
}

func (s *runtimeServer) updateProjectGroups(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Mutations []struct {
			GroupID string                     `json:"groupId"`
			Updates map[string]json.RawMessage `json:"updates"`
		} `json:"mutations"`
	}
	if json.Unmarshal(rawParams, &p) != nil || p.Mutations == nil {
		return nil, rpcError("invalid_argument", "Mutations are required")
	}
	for _, mutation := range p.Mutations {
		if strings.TrimSpace(mutation.GroupID) == "" || mutation.Updates == nil {
			return nil, rpcError("invalid_argument", "Group ID and updates are required")
		}
		if err := validateProjectGroupUpdates(mutation.Updates); err != nil {
			return nil, rpcError("invalid_argument", err.Error())
		}
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("runtime_unavailable", "Project group storage is unavailable")
	}
	if len(p.Mutations) == 0 {
		return map[string]any{"groups": []any{}}, nil
	}
	s.catalogRegistrationMu.Lock()
	defer s.catalogRegistrationMu.Unlock()
	var updated []map[string]json.RawMessage
	changed := false
	_, err := store.MutateDomains(ctx, []string{"projectGroups"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		groups, decErr := decodeProjectGroupRows(cur["projectGroups"])
		if decErr != nil {
			return nil, decErr
		}
		byID := make(map[string]map[string]json.RawMessage, len(groups))
		for _, group := range groups {
			byID[rawGroupString(group, "id")] = group
		}
		for _, mutation := range p.Mutations {
			id := strings.TrimPrefix(strings.TrimSpace(mutation.GroupID), "id:")
			if byID[id] == nil {
				return map[string]json.RawMessage{}, nil
			}
		}
		updated = make([]map[string]json.RawMessage, 0, len(p.Mutations))
		for _, mutation := range p.Mutations {
			id := strings.TrimPrefix(strings.TrimSpace(mutation.GroupID), "id:")
			group := byID[id]
			if err := applyProjectGroupUpdates(group, mutation.Updates); err != nil {
				return nil, err
			}
			if err := setRawJSON(group, "updatedAt", time.Now().UnixMilli()); err != nil {
				return nil, err
			}
			updated = append(updated, group)
		}
		b, encErr := json.Marshal(groups)
		if encErr != nil {
			return nil, encErr
		}
		changed = true
		return map[string]json.RawMessage{"projectGroups": b}, nil
	})
	if err != nil {
		return nil, projectGroupRPCError(err)
	}
	if changed {
		s.projectGroupsChanged()
	}
	if updated == nil {
		return map[string]any{"groups": nil}, nil
	}
	out := make([]any, 0, len(updated))
	for _, group := range updated {
		out = append(out, rawMapAsAny(group))
	}
	return map[string]any{"groups": out}, nil
}

func (s *runtimeServer) deleteProjectGroup(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		GroupID string `json:"groupId"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.GroupID) == "" {
		return nil, rpcError("invalid_argument", "Missing group ID")
	}
	groupID := strings.TrimPrefix(strings.TrimSpace(p.GroupID), "id:")
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("runtime_unavailable", "Project group storage is unavailable")
	}
	s.catalogRegistrationMu.Lock()
	defer s.catalogRegistrationMu.Unlock()
	deleted := false
	_, err := store.MutateDomains(ctx, []string{"projectGroups", "repos", "folderWorkspaces"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		groups, decErr := decodeProjectGroupRows(cur["projectGroups"])
		if decErr != nil {
			return nil, decErr
		}
		byID := make(map[string]map[string]json.RawMessage, len(groups))
		for _, group := range groups {
			byID[rawGroupString(group, "id")] = group
		}
		if byID[groupID] == nil {
			return map[string]json.RawMessage{}, nil
		}
		deletedIDs := projectGroupSubtreeIDs(groupID, groups)
		kept := make([]map[string]json.RawMessage, 0, len(groups)-len(deletedIDs))
		for _, group := range groups {
			if !deletedIDs[rawGroupString(group, "id")] {
				kept = append(kept, group)
			}
		}
		repos, decErr := decodeProjectGroupRows(cur["repos"])
		if decErr != nil {
			return nil, decErr
		}
		for _, repo := range repos {
			if deletedIDs[rawGroupString(repo, "projectGroupId")] {
				delete(repo, "projectGroupId")
				delete(repo, "projectGroupOrder")
			}
		}
		folderWorkspaces, decErr := decodeProjectGroupRows(cur["folderWorkspaces"])
		if decErr != nil {
			return nil, decErr
		}
		for _, folder := range folderWorkspaces {
			if deletedIDs[rawGroupString(folder, "projectGroupId")] {
				if err := setRawJSON(folder, "projectGroupId", ""); err != nil {
					return nil, err
				}
			}
		}
		groupJSON, encErr := json.Marshal(kept)
		if encErr != nil {
			return nil, encErr
		}
		repoJSON, encErr := json.Marshal(repos)
		if encErr != nil {
			return nil, encErr
		}
		folderJSON, encErr := json.Marshal(folderWorkspaces)
		if encErr != nil {
			return nil, encErr
		}
		deleted = true
		return map[string]json.RawMessage{"projectGroups": groupJSON, "repos": repoJSON, "folderWorkspaces": folderJSON}, nil
	})
	if err != nil {
		return nil, projectGroupRPCError(err)
	}
	if deleted {
		s.projectGroupsChanged()
	}
	return map[string]any{"deleted": deleted}, nil
}

func (s *runtimeServer) moveProjectToGroup(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Repo         string          `json:"repo"`
		GroupID      json.RawMessage `json:"groupId"`
		Order        *float64        `json:"order"`
		ConnectionID *string         `json:"connectionId"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.Repo) == "" {
		return nil, rpcError("invalid_argument", "Missing repo selector")
	}
	groupID, err := nullableString(p.GroupID)
	if err != nil {
		return nil, rpcError("invalid_argument", "Invalid group ID")
	}
	if p.Order != nil && !finiteNumber(*p.Order) {
		return nil, rpcError("invalid_argument", "Invalid project order")
	}
	var matched orcarpc.RepoInfo
	found := false
	for _, repo := range s.catalog.currentRepos() {
		if !repoMatchesSelector(repo, p.Repo) {
			continue
		}
		if p.ConnectionID != nil && repo.ConnectionID != *p.ConnectionID {
			continue
		}
		matched = repo
		found = true
		break
	}
	if !found {
		return nil, rpcError("repo_not_found", "Repository not found")
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("runtime_unavailable", "Repository storage is unavailable")
	}
	s.catalogRegistrationMu.Lock()
	defer s.catalogRegistrationMu.Unlock()
	var updated map[string]json.RawMessage
	changed := false
	_, err = store.MutateDomains(ctx, []string{"projectGroups", "repos"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		groups, decErr := decodeProjectGroupRows(cur["projectGroups"])
		if decErr != nil {
			return nil, decErr
		}
		validGroups := make(map[string]bool, len(groups))
		for _, group := range groups {
			validGroups[rawGroupString(group, "id")] = true
		}
		targetGroup := ""
		if groupID != nil && validGroups[*groupID] {
			targetGroup = *groupID
		}
		repos, decErr := decodeProjectGroupRows(cur["repos"])
		if decErr != nil {
			return nil, decErr
		}
		targetIndex := -1
		for index, item := range repos {
			if rawGroupString(item, "id") == matched.ID {
				targetIndex = index
				break
			}
		}
		if targetIndex < 0 {
			return nil, &projectGroupMutationError{code: "repo_not_found", message: "Repository not found"}
		}
		item := repos[targetIndex]
		if targetGroup == "" {
			delete(item, "projectGroupId")
		} else if err := setRawJSON(item, "projectGroupId", targetGroup); err != nil {
			return nil, err
		}
		order := 0.0
		if p.Order != nil {
			order = *p.Order
		} else {
			maxOrder := -1.0
			for index, sibling := range repos {
				if index == targetIndex || rawGroupString(sibling, "projectGroupId") != targetGroup {
					continue
				}
				maxOrder = math.Max(maxOrder, rawGroupNumber(sibling, "projectGroupOrder"))
			}
			order = maxOrder + 1
		}
		if err := setRawJSON(item, "projectGroupOrder", order); err != nil {
			return nil, err
		}
		encoded, encErr := json.Marshal(repos)
		if encErr != nil {
			return nil, encErr
		}
		updated = item
		changed = true
		return map[string]json.RawMessage{"repos": encoded}, nil
	})
	if err != nil {
		return nil, projectGroupRPCError(err)
	}
	if changed {
		s.projectGroupsChanged()
	}
	var repo orcarpc.RepoInfo
	fields := make(map[string]json.RawMessage, len(updated))
	for key, value := range updated {
		if key != "projectGroupOrder" {
			fields[key] = value
		}
	}
	if err := json.Unmarshal(mustJSON(fields), &repo); err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	response, _ := json.Marshal(normalizeRepoInfo(repo))
	var responseFields map[string]json.RawMessage
	_ = json.Unmarshal(response, &responseFields)
	if order, ok := updated["projectGroupOrder"]; ok {
		responseFields["projectGroupOrder"] = order
	}
	return map[string]any{"repo": rawMapAsAny(responseFields)}, nil
}

func (s *runtimeServer) checkProjectGroupHooks(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		GroupID string `json:"groupId"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.GroupID) == "" {
		return nil, rpcError("invalid_argument", "Missing group ID")
	}
	groupID := strings.TrimPrefix(strings.TrimSpace(p.GroupID), "id:")
	var group map[string]json.RawMessage
	for _, entry := range s.catalog.currentWorkspace().ProjectGroups {
		if entry.ID == groupID {
			group = make(map[string]json.RawMessage)
			_ = json.Unmarshal(entry.Payload, &group)
			break
		}
	}
	if group == nil {
		return nil, rpcError("folder_workspace_project_group_not_found", "Project group not found")
	}
	var hooks any
	var hasHooks bool
	var setupConfig any
	path := rawGroupString(group, "parentPath")
	if path != "" {
		repo := orcarpc.RepoInfo{ID: groupID, Path: path, Kind: "folder", ExecutionHostID: "local"}
		payload := buildRepoHooksPayload(ctx, repo, "")
		if message, _ := payload["parseError"].(string); message != "" {
			return map[string]any{"status": "error", "error": message}, nil
		}
		hooks = payload["hooks"]
		hasHooks = hooks != nil
		setupConfig = payload["setupConfig"]
	}
	hookSettings := rawJSONValue(group["hookSettings"])
	policy := "ask"
	var settings map[string]json.RawMessage
	if json.Unmarshal(group["hookSettings"], &settings) == nil {
		candidate := rawGroupString(settings, "setupRunPolicy")
		if candidate == "ask" || candidate == "run-by-default" || candidate == "skip-by-default" {
			policy = candidate
		}
	}
	return map[string]any{
		"status": "ok", "hasHooks": hasHooks, "hooks": hooks, "mayNeedUpdate": false,
		"hookSettings": hookSettings, "setupRunPolicy": policy, "setupConfig": setupConfig,
	}, nil
}

func (s *runtimeServer) projectGroupsChanged() {
	s.catalog.noteWorkspaceMutated()
	s.emitReposChanged()
}

func projectGroupRPCError(err error) *orcarpc.RPCError {
	var mutationErr *projectGroupMutationError
	if errors.As(err, &mutationErr) {
		return rpcError(mutationErr.code, mutationErr.message)
	}
	var nestedErr *nestedProjectMutationError
	if errors.As(err, &nestedErr) {
		return rpcError(nestedErr.code, nestedErr.message)
	}
	return rpcError("runtime_error", err.Error())
}

func decodeProjectGroupRows(raw json.RawMessage) ([]map[string]json.RawMessage, error) {
	var rows []map[string]json.RawMessage
	if len(raw) == 0 || string(raw) == "null" {
		return make([]map[string]json.RawMessage, 0), nil
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		rows = make([]map[string]json.RawMessage, 0)
	}
	return rows, nil
}

func rawGroupString(item map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(item[key], &value)
	return value
}

func rawGroupNumber(item map[string]json.RawMessage, key string) float64 {
	var value float64
	if json.Unmarshal(item[key], &value) != nil || !finiteNumber(value) {
		return 0
	}
	return value
}

func nullableString(raw json.RawMessage) (*string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	return &value, nil
}

func setRawJSON(item map[string]json.RawMessage, key string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	item[key] = encoded
	return nil
}

func rawJSONValue(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}

func rawMapAsAny(item map[string]json.RawMessage) any {
	if item == nil {
		return nil
	}
	return item
}

func finiteNumber(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func projectGroupSubtreeIDs(rootID string, groups []map[string]json.RawMessage) map[string]bool {
	children := make(map[string][]string)
	for _, group := range groups {
		id := rawGroupString(group, "id")
		parent := rawGroupString(group, "parentGroupId")
		if id != "" && parent != "" {
			children[parent] = append(children[parent], id)
		}
	}
	deleted := make(map[string]bool)
	pending := []string{rootID}
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if deleted[id] {
			continue
		}
		deleted[id] = true
		pending = append(pending, children[id]...)
	}
	return deleted
}

type nestedProjectFolderScope struct {
	relativePath       string
	path               string
	name               string
	parentRelativePath string
}

func nestedProjectFolderScopes(parentPath string, repoPaths []string) []nestedProjectFolderScope {
	type counts struct{ direct, total int }
	byPath := make(map[string]counts)
	for _, repoPath := range repoPaths {
		relative, err := filepath.Rel(parentPath, filepath.Dir(repoPath))
		if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			continue
		}
		byPath[relative] = counts{direct: byPath[relative].direct + 1, total: byPath[relative].total + 1}
		for ancestor := filepath.Dir(relative); ancestor != "." && ancestor != "" && ancestor != string(filepath.Separator); ancestor = filepath.Dir(ancestor) {
			entry := byPath[ancestor]
			entry.total++
			byPath[ancestor] = entry
		}
	}
	meaningful := make(map[string]bool)
	for relative, count := range byPath {
		if count.direct >= 2 || (count.direct > 0 && count.total > count.direct) {
			meaningful[relative] = true
		}
	}
	paths := make([]string, 0, len(meaningful))
	for relative := range meaningful {
		paths = append(paths, relative)
	}
	sort.Slice(paths, func(i, j int) bool {
		leftDepth := len(strings.Split(paths[i], string(filepath.Separator)))
		rightDepth := len(strings.Split(paths[j], string(filepath.Separator)))
		if leftDepth != rightDepth {
			return leftDepth < rightDepth
		}
		return paths[i] < paths[j]
	})
	result := make([]nestedProjectFolderScope, 0, len(paths))
	for _, relative := range paths {
		parentRelative := "."
		for ancestor := filepath.Dir(relative); ancestor != "." && ancestor != "" && ancestor != string(filepath.Separator); ancestor = filepath.Dir(ancestor) {
			if meaningful[ancestor] {
				parentRelative = ancestor
				break
			}
		}
		result = append(result, nestedProjectFolderScope{
			relativePath: relative, path: filepath.Join(parentPath, relative),
			name: relative, parentRelativePath: parentRelative,
		})
	}
	return result
}

func nestedProjectNearestScope(parentPath, repoPath string, groups map[string]map[string]json.RawMessage) string {
	relative, err := filepath.Rel(parentPath, filepath.Dir(repoPath))
	if err != nil || relative == "." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "."
	}
	for candidate := relative; candidate != "." && candidate != "" && candidate != string(filepath.Separator); candidate = filepath.Dir(candidate) {
		if groups[candidate] != nil {
			return candidate
		}
	}
	return "."
}

func projectGroupParentID(parent *string) string {
	if parent == nil {
		return ""
	}
	return *parent
}

func nextRootProjectOrder(groups []map[string]json.RawMessage, rawRepos json.RawMessage) (float64, bool, error) {
	hasExplicit := false
	for _, group := range groups {
		if len(group["rootProjectOrder"]) > 0 && string(group["rootProjectOrder"]) != "null" {
			hasExplicit = true
			break
		}
	}
	if !hasExplicit {
		return 0, false, nil
	}
	groupIDs := make(map[string]bool, len(groups))
	for _, group := range groups {
		groupIDs[rawGroupString(group, "id")] = true
	}
	maximum := -1000.0
	for _, group := range groups {
		if parent := rawGroupString(group, "parentGroupId"); parent == "" || !groupIDs[parent] {
			if value, ok := rawGroupFiniteNumber(group, "rootProjectOrder"); ok {
				maximum = math.Max(maximum, value)
			}
		}
	}
	repos, err := decodeProjectGroupRows(rawRepos)
	if err != nil {
		return 0, false, err
	}
	for index, repo := range repos {
		if group := rawGroupString(repo, "projectGroupId"); group == "" || !groupIDs[group] {
			if value, ok := rawGroupFiniteNumber(repo, "projectGroupOrder"); ok {
				maximum = math.Max(maximum, value)
			} else {
				maximum = math.Max(maximum, float64(index*1000))
			}
		}
	}
	return maximum + 1000, true, nil
}

func rawGroupFiniteNumber(item map[string]json.RawMessage, key string) (float64, bool) {
	if len(item[key]) == 0 || string(item[key]) == "null" {
		return 0, false
	}
	var value float64
	if json.Unmarshal(item[key], &value) != nil || !finiteNumber(value) {
		return 0, false
	}
	return value, true
}

func validateProjectGroupUpdates(updates map[string]json.RawMessage) error {
	if raw, exists := updates["name"]; exists {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return errors.New("Invalid group name")
		}
	}
	if raw, exists := updates["isCollapsed"]; exists {
		var value bool
		if json.Unmarshal(raw, &value) != nil {
			return errors.New("Invalid collapsed state")
		}
	}
	for _, key := range []string{"tabOrder", "rootProjectOrder"} {
		if raw, exists := updates[key]; exists && string(raw) != "null" {
			var value float64
			if json.Unmarshal(raw, &value) != nil || !finiteNumber(value) {
				return errors.New("Invalid group order")
			}
		}
	}
	if raw, exists := updates["color"]; exists && string(raw) != "null" {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return errors.New("Invalid group color")
		}
	}
	if raw, exists := updates["hookSettings"]; exists {
		if string(raw) == "null" {
			return errors.New("Invalid hook settings")
		}
		var value struct {
			Mode                    string         `json:"mode"`
			SetupRunPolicy          string         `json:"setupRunPolicy"`
			SetupAgentStartupPolicy string         `json:"setupAgentStartupPolicy"`
			CommandSourcePolicy     string         `json:"commandSourcePolicy"`
			Scripts                 map[string]any `json:"scripts"`
		}
		if json.Unmarshal(raw, &value) != nil || (value.Mode != "auto" && value.Mode != "override") || value.Scripts == nil {
			return errors.New("Invalid hook settings")
		}
		if value.SetupRunPolicy != "" && value.SetupRunPolicy != "ask" && value.SetupRunPolicy != "run-by-default" && value.SetupRunPolicy != "skip-by-default" {
			return errors.New("Invalid setup run policy")
		}
		if value.SetupAgentStartupPolicy != "" && value.SetupAgentStartupPolicy != "start-immediately" && value.SetupAgentStartupPolicy != "wait-for-setup" {
			return errors.New("Invalid setup agent startup policy")
		}
		if value.CommandSourcePolicy != "" && value.CommandSourcePolicy != "shared-only" && value.CommandSourcePolicy != "local-only" && value.CommandSourcePolicy != "run-both" {
			return errors.New("Invalid hook command source policy")
		}
		for _, key := range []string{"setup", "archive"} {
			if _, ok := value.Scripts[key].(string); !ok {
				return errors.New("Invalid hook scripts")
			}
		}
	}
	return nil
}

func applyProjectGroupUpdates(group, updates map[string]json.RawMessage) error {
	if raw, exists := updates["name"]; exists {
		var name string
		_ = json.Unmarshal(raw, &name)
		name = strings.TrimSpace(name)
		if name != "" {
			if err := setRawJSON(group, "name", name); err != nil {
				return err
			}
		}
	}
	for _, key := range []string{"isCollapsed", "tabOrder"} {
		if raw, exists := updates[key]; exists {
			group[key] = append(json.RawMessage(nil), raw...)
		}
	}
	if raw, exists := updates["rootProjectOrder"]; exists {
		if string(raw) == "null" {
			delete(group, "rootProjectOrder")
		} else {
			group["rootProjectOrder"] = append(json.RawMessage(nil), raw...)
		}
	}
	if raw, exists := updates["color"]; exists {
		group["color"] = append(json.RawMessage(nil), raw...)
	}
	if raw, exists := updates["hookSettings"]; exists {
		group["hookSettings"] = append(json.RawMessage(nil), raw...)
	}
	return nil
}

func scanPathIsGitRoot(ctx context.Context, path string) bool {
	if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
		return false
	}
	root, linked, isRepo := inspectNestedGit(ctx, path, path)
	return isRepo && !linked && sameCanonicalPath(root, path)
}

func scanOrcaNestedPath(ctx context.Context, selectedPath string) (map[string]any, *orcarpc.RPCError) {
	selectedPath = strings.TrimSpace(selectedPath)
	if selectedPath == "" || !filepath.IsAbs(selectedPath) {
		return nil, rpcError("invalid_argument", "Project path must be an absolute path")
	}
	resolved, isDir, err := checkedExistingDirectory(selectedPath)
	if err != nil {
		return nil, nestedPathRPCError(err, "Project path is unavailable")
	}
	if !isDir {
		return nil, rpcError("invalid_argument", "Project path is not a directory")
	}
	const maxDepth = 3
	const maxRepos = 100
	const timeoutMs = 15000
	started := time.Now()
	result := map[string]any{
		"selectedPath": selectedPath, "selectedPathKind": "non_git_folder",
		"repos": make([]map[string]any, 0), "truncated": false, "timedOut": false,
		"stopped": false, "durationMs": int64(0), "maxDepth": maxDepth,
		"maxRepos": maxRepos, "timeoutMs": timeoutMs,
	}
	if scanPathIsGitRoot(ctx, resolved) {
		result["selectedPathKind"] = "git_repo"
		result["durationMs"] = time.Since(started).Milliseconds()
		return result, nil
	}
	type folder struct {
		path  string
		depth int
	}
	pending := []folder{{path: resolved}}
	repos := make([]map[string]any, 0)
	skippedDirs := map[string]bool{"node_modules": true, ".next": true, "dist": true, "build": true, ".cache": true, "vendor": true, "__pycache__": true, ".turbo": true, ".parcel-cache": true}
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			result["stopped"] = true
			break
		}
		if time.Since(started) > timeoutMs*time.Millisecond {
			result["timedOut"] = true
			break
		}
		current := pending[0]
		pending = pending[1:]
		if current.depth >= maxDepth {
			continue
		}
		entries, readErr := os.ReadDir(current.path)
		if readErr != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := entry.Name()
			if name == ".git" || name == ".svn" || name == ".hg" || name == ".jj" || name == ".sl" || name == ".repo" || name == "CVS" || skippedDirs[name] || (current.depth > 0 && strings.HasPrefix(name, ".")) {
				continue
			}
			child := filepath.Join(current.path, name)
			childReal, childIsDir, pathErr := containedDirectory(resolved, resolved, child, false)
			if pathErr != nil || !childIsDir {
				continue
			}
			if scanPathIsGitRoot(ctx, childReal) {
				repos = append(repos, map[string]any{"path": child, "displayName": filepath.Base(child), "depth": current.depth + 1})
				if len(repos) >= maxRepos {
					result["truncated"] = true
					break
				}
				continue
			}
			pending = append(pending, folder{path: childReal, depth: current.depth + 1})
		}
		if result["truncated"].(bool) {
			break
		}
	}
	sort.SliceStable(repos, func(i, j int) bool {
		return strings.ToLower(repos[i]["path"].(string)) < strings.ToLower(repos[j]["path"].(string))
	})
	result["repos"] = repos
	result["durationMs"] = time.Since(started).Milliseconds()
	return result, nil
}

func (s *runtimeServer) scanProjectGroupNested(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var params map[string]json.RawMessage
	if json.Unmarshal(rawParams, &params) != nil {
		return nil, rpcError("invalid_argument", "Invalid nested project scan parameters")
	}
	if rawPath, ok := params["path"]; ok {
		var path string
		if json.Unmarshal(rawPath, &path) != nil {
			return nil, rpcError("invalid_argument", "Missing folder path")
		}
		return scanOrcaNestedPath(ctx, path)
	}
	return s.scanNestedProjects(ctx, rawParams)
}

func (s *runtimeServer) importProjectGroupNested(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var params map[string]json.RawMessage
	if json.Unmarshal(rawParams, &params) != nil {
		return nil, rpcError("invalid_argument", "Invalid nested project import parameters")
	}
	if _, hasMode := params["mode"]; !hasMode {
		return s.importNestedProjects(ctx, rawParams)
	}
	var p struct {
		ParentPath   string   `json:"parentPath"`
		GroupName    string   `json:"groupName"`
		ProjectPaths []string `json:"projectPaths"`
		Mode         string   `json:"mode"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.ParentPath) == "" || !filepath.IsAbs(strings.TrimSpace(p.ParentPath)) {
		return nil, rpcError("invalid_argument", "Missing absolute parent path")
	}
	if p.Mode != "project" && p.Mode != "group" && p.Mode != "separate" {
		return nil, rpcError("invalid_argument", "Invalid nested import mode")
	}
	parentPath, isDir, err := checkedExistingDirectory(strings.TrimSpace(p.ParentPath))
	if err != nil {
		return nil, nestedPathRPCError(err, "Parent folder is unavailable")
	}
	if !isDir {
		return nil, rpcError("invalid_argument", "Parent path is not a directory")
	}
	scan, rpcErr := scanOrcaNestedPath(ctx, parentPath)
	if rpcErr != nil {
		return nil, rpcErr
	}
	var scanRepos []map[string]any
	_ = json.Unmarshal(mustJSON(scan["repos"]), &scanRepos)
	candidates := make(map[string]string, len(scanRepos))
	for _, candidate := range scanRepos {
		path, _ := candidate["path"].(string)
		if real, pathErr := canonicalExistingPath(path); pathErr == nil {
			candidates[canonicalPathKey(real)] = path
		}
	}
	selected := make([]string, 0, len(p.ProjectPaths))
	rejected := make([]string, 0)
	seen := make(map[string]bool, len(p.ProjectPaths))
	for _, rawPath := range p.ProjectPaths {
		path := strings.TrimSpace(rawPath)
		canonical, pathErr := canonicalExistingPath(path)
		if pathErr != nil {
			rejected = append(rejected, rawPath)
			continue
		}
		key := canonicalPathKey(canonical)
		if seen[key] {
			continue
		}
		seen[key] = true
		if candidate, ok := candidates[key]; ok {
			selected = append(selected, candidate)
		} else {
			rejected = append(rejected, rawPath)
		}
	}
	return s.importOrcaNestedProjects(ctx, parentPath, strings.TrimSpace(p.GroupName), p.Mode, selected, rejected)
}

func (s *runtimeServer) importOrcaNestedProjects(ctx context.Context, parentPath, groupName, mode string, selected, rejected []string) (any, *orcarpc.RPCError) {
	results := make([]map[string]any, 0, len(selected)+len(rejected)+1)
	for _, path := range rejected {
		results = append(results, map[string]any{"path": path, "status": "failed", "errorCode": "not_in_scan", "error": "Repository was not found in the nested repo scan result"})
	}
	for _, path := range selected {
		if scanPathIsGitRoot(ctx, path) {
			continue
		}
		results = append(results, map[string]any{"path": path, "status": "failed", "errorCode": "not_git_repository", "error": "Not a valid git repository"})
	}
	valid := make([]string, 0, len(selected))
	for _, path := range selected {
		if scanPathIsGitRoot(ctx, path) {
			valid = append(valid, path)
		}
	}
	if mode == "project" {
		return s.importNestedAsProject(ctx, parentPath, groupName, valid, results)
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("runtime_unavailable", "Project storage is unavailable")
	}
	var rootGroup map[string]json.RawMessage
	createdGroupIDs := make([]string, 0)
	groupByRelativePath := make(map[string]map[string]json.RawMessage)
	if mode == "group" && len(valid) > 0 {
		name := strings.TrimSpace(groupName)
		if name == "" {
			name = filepath.Base(parentPath)
		}
		created, wasCreated, rpcErr := s.createFolderScanGroup(ctx, parentPath, name, nil)
		if rpcErr != nil {
			return nil, rpcErr
		}
		rootGroup = created
		groupByRelativePath["."] = rootGroup
		if wasCreated {
			createdGroupIDs = append(createdGroupIDs, rawGroupString(rootGroup, "id"))
		}
		for _, scope := range nestedProjectFolderScopes(parentPath, valid) {
			parent := groupByRelativePath[scope.parentRelativePath]
			if parent == nil {
				parent = rootGroup
			}
			parentID := rawGroupString(parent, "id")
			group, wasCreated, groupErr := s.createFolderScanGroup(ctx, scope.path, scope.name, &parentID)
			if groupErr != nil {
				return nil, groupErr
			}
			groupByRelativePath[scope.relativePath] = group
			if wasCreated {
				createdGroupIDs = append(createdGroupIDs, rawGroupString(group, "id"))
			}
		}
	}
	importedCount, knownCount := 0, 0
	for _, path := range valid {
		_, existed := s.findRegisteredProjectRepo(path)
		out, rpcErr := s.addNestedRepo(ctx, path, "git")
		if rpcErr != nil {
			results = append(results, map[string]any{"path": path, "status": "failed", "errorCode": "import_failed", "error": "Repository could not be imported"})
			continue
		}
		repo, ok := out.(map[string]any)["repo"].(orcarpc.RepoInfo)
		if !ok {
			var decoded map[string]any
			_ = json.Unmarshal(mustJSON(out), &decoded)
			raw, _ := json.Marshal(decoded["repo"])
			_ = json.Unmarshal(raw, &repo)
		}
		if rootGroup != nil {
			targetGroup := groupByRelativePath[nestedProjectNearestScope(parentPath, path, groupByRelativePath)]
			if targetGroup == nil {
				targetGroup = rootGroup
			}
			if moveErr := s.moveProjectRepoToGroup(ctx, repo.ID, rawGroupString(targetGroup, "id"), nil); moveErr != nil {
				results = append(results, map[string]any{"path": path, "status": "failed", "errorCode": "import_failed", "error": "Repository could not be imported"})
				continue
			}
		}
		status := "imported"
		if existed {
			status = "already-known"
		}
		if status == "already-known" {
			knownCount++
		} else {
			importedCount++
		}
		results = append(results, map[string]any{"path": path, "projectId": repo.ID, "status": status})
	}
	if importedCount+knownCount == 0 {
		for index := len(createdGroupIDs) - 1; index >= 0; index-- {
			_ = s.deleteProjectGroupByID(ctx, createdGroupIDs[index])
		}
	}
	if importedCount+knownCount > 0 {
		s.projectGroupsChanged()
	}
	result := map[string]any{
		"projects": results, "importedCount": importedCount, "alreadyKnownCount": knownCount,
		"failedCount": countImportFailures(results),
	}
	if rootGroup != nil && importedCount+knownCount > 0 {
		result["group"] = rawMapAsAny(rootGroup)
	}
	return result, nil
}

func (s *runtimeServer) createFolderScanGroup(ctx context.Context, path, name string, parentGroupID *string) (map[string]json.RawMessage, bool, *orcarpc.RPCError) {
	store := s.catalog.currentStore()
	if store == nil {
		return nil, false, rpcError("runtime_unavailable", "Project group storage is unavailable")
	}
	uid, err := orcad.NewUUIDv4()
	if err != nil {
		return nil, false, rpcError("runtime_error", err.Error())
	}
	groupID := uid
	now := time.Now().UnixMilli()
	var created map[string]json.RawMessage
	wasCreated := false
	s.catalogRegistrationMu.Lock()
	defer s.catalogRegistrationMu.Unlock()
	_, err = store.MutateDomains(ctx, []string{"projectGroups", "repos"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		groups, decErr := decodeProjectGroupRows(cur["projectGroups"])
		if decErr != nil {
			return nil, decErr
		}
		for _, group := range groups {
			if rawGroupString(group, "createdFrom") == "folder-scan" &&
				rawGroupString(group, "parentGroupId") == projectGroupParentID(parentGroupID) &&
				sameCanonicalPath(rawGroupString(group, "parentPath"), path) {
				created = group
				return map[string]json.RawMessage{}, nil
			}
		}
		maxOrder := -1.0
		for _, group := range groups {
			maxOrder = math.Max(maxOrder, rawGroupNumber(group, "tabOrder"))
		}
		fields := map[string]any{
			"id": groupID, "name": name, "parentPath": path, "connectionId": nil,
			"parentGroupId": parentGroupID, "createdFrom": "folder-scan", "tabOrder": maxOrder + 1,
			"isCollapsed": false, "color": nil, "createdAt": now, "updatedAt": now,
		}
		if parentGroupID == nil {
			if rootOrder, ok, rootErr := nextRootProjectOrder(groups, cur["repos"]); rootErr != nil {
				return nil, rootErr
			} else if ok {
				fields["rootProjectOrder"] = rootOrder
			}
		}
		encoded, encErr := json.Marshal(fields)
		if encErr != nil {
			return nil, encErr
		}
		if err := json.Unmarshal(encoded, &created); err != nil {
			return nil, err
		}
		groups = append(groups, created)
		b, encErr := json.Marshal(groups)
		if encErr != nil {
			return nil, encErr
		}
		wasCreated = true
		return map[string]json.RawMessage{"projectGroups": b}, nil
	})
	if err != nil {
		return nil, false, projectGroupRPCError(err)
	}
	if wasCreated {
		s.projectGroupsChanged()
	}
	return created, wasCreated, nil
}

func (s *runtimeServer) moveProjectRepoToGroup(ctx context.Context, repoID, groupID string, order *float64) *orcarpc.RPCError {
	params := map[string]any{"repo": "id:" + repoID, "groupId": groupID}
	if order != nil {
		params["order"] = *order
	}
	_, rpcErr := s.moveProjectToGroup(ctx, mustJSON(params))
	if rpcErr != nil {
		return rpcErr
	}
	return nil
}

func (s *runtimeServer) deleteProjectGroupByID(ctx context.Context, groupID string) bool {
	out, rpcErr := s.deleteProjectGroup(ctx, mustJSON(map[string]string{"groupId": groupID}))
	if rpcErr != nil {
		return false
	}
	deleted, _ := out.(map[string]any)["deleted"].(bool)
	return deleted
}

func countImportFailures(results []map[string]any) int {
	count := 0
	for _, result := range results {
		if result["status"] == "failed" {
			count++
		}
	}
	return count
}

func (s *runtimeServer) addNestedRepo(ctx context.Context, path, kind string) (any, *orcarpc.RPCError) {
	s.catalogRegistrationMu.Lock()
	defer s.catalogRegistrationMu.Unlock()
	return s.catalog.repoAdd(ctx, mustJSON(map[string]any{"path": path, "kind": kind}))
}

func (s *runtimeServer) importNestedAsProject(ctx context.Context, parentPath, projectName string, selected []string, results []map[string]any) (any, *orcarpc.RPCError) {
	if len(selected) == 0 {
		return map[string]any{"projects": results, "importedCount": 0, "alreadyKnownCount": 0, "failedCount": countImportFailures(results)}, nil
	}
	_, anchorExisted := s.findRegisteredProjectRepo(parentPath)
	anchorOut, rpcErr := s.addNestedRepo(ctx, parentPath, "folder")
	if rpcErr != nil {
		return nil, rpcErr
	}
	var anchor orcarpc.RepoInfo
	if wrapper, ok := anchorOut.(map[string]any); ok {
		anchor, _ = wrapper["repo"].(orcarpc.RepoInfo)
	}
	if anchor.ID == "" {
		return nil, rpcError("runtime_error", "Unable to register project folder")
	}
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("runtime_unavailable", "Project storage is unavailable")
	}
	requestedName := strings.TrimSpace(projectName)
	groupName := requestedName
	projectID := ""
	var existingProject map[string]json.RawMessage
	ws := s.catalog.currentWorkspace()
	for _, setup := range ws.ProjectHostSetups {
		if setup.RepoID != anchor.ID {
			continue
		}
		for _, row := range ws.Projects {
			if row.ID == setup.ProjectID {
				projectID = row.ID
				_ = json.Unmarshal(row.Payload, &existingProject)
				break
			}
		}
		if projectID != "" {
			break
		}
	}
	if projectID == "" {
		uid, err := orcad.NewUUIDv4()
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		projectID = uid
	}
	if groupName == "" && existingProject != nil {
		groupName = rawGroupString(existingProject, "displayName")
	}
	if groupName == "" {
		groupName = filepath.Base(parentPath)
	}
	members := make([]map[string]any, 0, len(selected)+1)
	members = append(members, map[string]any{"id": "member_" + anchor.ID, "displayName": anchor.DisplayName, "kind": "folder", "repoId": anchor.ID, "sourcePath": anchor.Path})
	for _, path := range selected {
		existing, found := s.findRegisteredProjectRepo(path)
		member := map[string]any{
			"id": "member_" + projectID + "_" + fmt.Sprint(len(members)), "displayName": filepath.Base(path),
			"kind": "git", "sourcePath": path, "sourceHostId": "local",
		}
		if found {
			member["id"] = "member_" + existing.ID
			member["repoId"] = existing.ID
		}
		members = append(members, member)
	}
	if existingProject != nil {
		var priorMembers []map[string]json.RawMessage
		_ = json.Unmarshal(existingProject["members"], &priorMembers)
		seenMembers := make(map[string]bool, len(members)+len(priorMembers))
		merged := make([]map[string]any, 0, len(members)+len(priorMembers))
		for _, member := range priorMembers {
			key := rawGroupString(member, "repoId")
			if key == "" {
				key = rawGroupString(member, "sourcePath")
			}
			if key == "" || seenMembers[key] {
				continue
			}
			seenMembers[key] = true
			var decoded map[string]any
			if json.Unmarshal(mustJSON(member), &decoded) == nil {
				merged = append(merged, decoded)
			}
		}
		for _, member := range members {
			key := rawMapValueString(member, "repoId")
			if key == "" {
				key = rawMapValueString(member, "sourcePath")
			}
			if key == "" || seenMembers[key] {
				continue
			}
			seenMembers[key] = true
			merged = append(merged, member)
		}
		members = merged
	}
	now := time.Now().UnixMilli()
	project := map[string]any{"id": projectID, "members": members, "updatedAt": now}
	if requestedName != "" || existingProject == nil {
		project["displayName"] = groupName
	}
	if existingProject == nil {
		project["badgeColor"] = "#737373"
		project["kind"] = "folder"
		project["sourceRepoIds"] = []string{anchor.ID}
		project["createdAt"] = now
	}
	if err := s.upsertNestedProject(ctx, project); err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	setupParams := mustJSON(map[string]any{
		"projectId": projectID, "hostId": "local", "path": parentPath, "kind": "folder",
		"displayName": groupName, "setupMethod": "imported-existing-folder",
	})
	if _, setupErr, handled := s.dispatchProjectRemaining(ctx, localrpc.Request{Method: "projectHostSetup.setupExistingFolder", Params: setupParams}); handled && setupErr != nil {
		return nil, setupErr
	}
	imported, known := 0, 0
	status := "imported"
	if anchorExisted {
		status = "already-known"
	}
	if status == "already-known" {
		known++
	} else {
		imported++
	}
	results = append(results, map[string]any{"path": anchor.Path, "projectId": projectID, "status": status})
	return map[string]any{
		"projects": results, "importedCount": imported, "alreadyKnownCount": known,
		"failedCount": countImportFailures(results),
	}, nil
}

func (s *runtimeServer) findRegisteredProjectRepo(path string) (orcarpc.RepoInfo, bool) {
	for _, repo := range s.catalog.currentRepos() {
		if isLocalRepo(repo) && sameCanonicalPath(repo.Path, path) {
			return repo, true
		}
	}
	return orcarpc.RepoInfo{}, false
}

func (s *runtimeServer) upsertNestedProject(ctx context.Context, project map[string]any) error {
	store := s.catalog.currentStore()
	if store == nil {
		return errors.New("project storage is unavailable")
	}
	projectID, _ := project["id"].(string)
	s.catalogRegistrationMu.Lock()
	defer s.catalogRegistrationMu.Unlock()
	_, err := store.MutateDomains(ctx, []string{"projects"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		rows, decErr := decodeProjectGroupRows(cur["projects"])
		if decErr != nil {
			return nil, decErr
		}
		for index, row := range rows {
			if rawGroupString(row, "id") == projectID {
				encoded, encErr := json.Marshal(project)
				if encErr != nil {
					return nil, encErr
				}
				var updates map[string]json.RawMessage
				if err := json.Unmarshal(encoded, &updates); err != nil {
					return nil, err
				}
				for key, value := range updates {
					rows[index][key] = value
				}
				b, encErr := json.Marshal(rows)
				return map[string]json.RawMessage{"projects": b}, encErr
			}
		}
		encoded, encErr := json.Marshal(project)
		if encErr != nil {
			return nil, encErr
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &raw); err != nil {
			return nil, err
		}
		rows = append(rows, raw)
		b, encErr := json.Marshal(rows)
		return map[string]json.RawMessage{"projects": b}, encErr
	})
	if err != nil {
		return err
	}
	s.projectGroupsChanged()
	return nil
}

func rawMapValueString(value map[string]any, key string) string {
	text, _ := value[key].(string)
	return text
}
