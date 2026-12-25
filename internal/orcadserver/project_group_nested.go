package orcadserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type nestedProjectPath struct {
	path string
	real string
	kind string
	id   string
	add  map[string]json.RawMessage
}

type nestedProjectMember struct {
	id    string
	order int64
	index int
	item  map[string]json.RawMessage
}

type nestedProjectMutationError struct {
	code    string
	message string
}

func (e *nestedProjectMutationError) Error() string { return e.message }

func (s *runtimeServer) scanNestedProjects(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p orcarpc.NestedScanParams
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.ParentPath) == "" || !filepath.IsAbs(strings.TrimSpace(p.ParentPath)) {
		return nil, rpcError("invalid_argument", "Absolute parent folder path is required")
	}
	parent, parentReal, rpcErr := s.nestedParentByPath(strings.TrimSpace(p.ParentPath))
	if rpcErr != nil {
		return nil, rpcErr
	}
	val, scanErr, ctxErr := s.rpcFlights.do(ctx, s.flightBaseContext(), "scanNested:"+canonicalPathKey(parentReal), func(flightCtx context.Context) (any, *orcarpc.RPCError) {
		return s.scanNestedProjectsUncoalesced(flightCtx, parent, parentReal)
	})
	if ctxErr != nil {
		return nil, rpcError("runtime_error", "Nested repository scan canceled")
	}
	return val, scanErr
}

func (s *runtimeServer) scanNestedProjectsUncoalesced(ctx context.Context, parent orcarpc.RepoInfo, parentReal string) (any, *orcarpc.RPCError) {
	entries, err := os.ReadDir(parent.Path)
	if err != nil {
		return nil, nestedPathRPCError(err, "Unable to read parent folder")
	}

	registeredByPath := make(map[string]orcarpc.RepoInfo)
	for _, repo := range s.catalog.currentRepos() {
		if real, err := canonicalExistingPath(repo.Path); err == nil {
			key := canonicalPathKey(real)
			if _, exists := registeredByPath[key]; !exists {
				registeredByPath[key] = repo
			}
		}
	}
	repos := make([]orcarpc.RepoInfo, 0)
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, rpcError("runtime_error", "Nested repository scan canceled")
		}
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		childPath := filepath.Join(parent.Path, entry.Name())
		childReal, isDir, err := containedDirectory(parent.Path, parentReal, childPath, true)
		if err != nil || !isDir {
			continue
		}
		key := canonicalPathKey(childReal)
		if _, found := seen[key]; found {
			continue
		}
		seen[key] = struct{}{}
		if _, err := os.Lstat(filepath.Join(childPath, ".git")); err != nil {
			continue
		}
		gitRoot, linked, isRepo := inspectNestedGit(ctx, childPath, childReal)
		if !isRepo || linked || !sameCanonicalPath(gitRoot, childReal) {
			continue
		}

		var repo orcarpc.RepoInfo
		if existing, found := registeredByPath[key]; found {
			repo = existing
		} else {
			name := filepath.Base(childPath)
			repo = orcarpc.RepoInfo{
				Name:            name,
				DisplayName:     name,
				Path:            childPath,
				Kind:            "git",
				ExecutionHostID: "local",
			}
		}
		if repo.Name == "" {
			repo.Name = repo.DisplayName
		}
		repos = append(repos, normalizeRepoInfo(repo))
	}
	return orcarpc.NestedScanResult{Repos: repos}, nil
}

func (s *runtimeServer) importNestedProjects(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := s.catalog.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before importing nested projects")
	}
	var p orcarpc.NestedImportParams
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.ParentID) == "" {
		return nil, rpcError("invalid_argument", "Parent folder ID is required")
	}
	p.ParentID = strings.TrimPrefix(strings.TrimSpace(p.ParentID), "id:")
	parent, parentReal, rpcErr := s.nestedParentByID(p.ParentID)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if p.InitGit && strings.TrimSpace(p.CloneURL) != "" {
		return nil, rpcError("invalid_argument", "Choose either Git init or clone for a new child folder")
	}
	if strings.TrimSpace(p.CloneURL) != "" && (strings.TrimSpace(p.CreateName) == "" || !isSafeGitRemoteURL(p.CloneURL)) {
		return nil, rpcError("invalid_argument", "A valid clone URL and direct child name are required")
	}
	if p.InitGit && strings.TrimSpace(p.CreateName) == "" {
		return nil, rpcError("invalid_argument", "A direct child name is required for Git init")
	}
	if strings.TrimSpace(p.CreateName) != "" {
		name := strings.TrimSpace(p.CreateName)
		if !validNestedChildName(name) {
			return nil, rpcError("invalid_argument", "Create name must be a direct child folder name")
		}
		p.CreateName = name
	}

	detach := make(map[string]bool, len(p.DetachIDs))
	for _, rawID := range p.DetachIDs {
		id := strings.TrimPrefix(strings.TrimSpace(rawID), "id:")
		if id == "" || detach[id] {
			return nil, rpcError("invalid_argument", "Detach IDs must be non-empty and unique")
		}
		detach[id] = true
	}
	order := make([]string, 0, len(p.Order))
	seenOrder := make(map[string]bool, len(p.Order))
	for _, rawID := range p.Order {
		id := strings.TrimPrefix(strings.TrimSpace(rawID), "id:")
		if id == "" || seenOrder[id] {
			return nil, rpcError("invalid_argument", "Order IDs must be non-empty and unique")
		}
		if detach[id] {
			return nil, rpcError("invalid_argument", "Detached projects cannot appear in order")
		}
		seenOrder[id] = true
		order = append(order, id)
	}
	currentMemberIDs := make(map[string]bool)
	for _, repo := range s.catalog.currentRepos() {
		if repo.ProjectGroupID == p.ParentID {
			currentMemberIDs[repo.ID] = true
		}
	}
	for id := range detach {
		if !currentMemberIDs[id] {
			return nil, rpcError("invalid_argument", "Detach ID is not a direct child of the parent")
		}
	}
	for _, id := range order {
		if !currentMemberIDs[id] {
			return nil, rpcError("invalid_argument", "Order must contain retained existing child IDs")
		}
	}

	candidates := make([]nestedProjectPath, 0, len(p.Paths)+1)
	for _, rawPath := range p.Paths {
		path := strings.TrimSpace(rawPath)
		if path == "" || !filepath.IsAbs(path) {
			return nil, rpcError("invalid_argument", "Nested project paths must be absolute")
		}
		real, isDir, err := containedDirectory(parent.Path, parentReal, path, false)
		if err != nil {
			return nil, nestedPathRPCError(err, "Nested project must be an existing folder contained by its parent")
		}
		if !isDir {
			return nil, rpcError("invalid_argument", "Nested project path is not a directory")
		}
		gitRoot, linked, isRepo := inspectNestedGit(ctx, path, real)
		if linked && isRepo && sameCanonicalPath(gitRoot, real) {
			return nil, rpcError("invalid_argument", "Linked Git worktrees cannot be imported as projects")
		}
		kind := "folder"
		if isRepo && sameCanonicalPath(gitRoot, real) {
			kind = "git"
		}
		candidates = append(candidates, nestedProjectPath{path: filepath.Clean(path), real: real, kind: kind})
	}
	for _, candidate := range candidates {
		for _, repo := range s.catalog.currentRepos() {
			if sameCanonicalPath(repo.Path, candidate.real) && detach[repo.ID] {
				return nil, rpcError("invalid_argument", "A project cannot be added and detached in the same request")
			}
		}
	}

	if p.CreateName != "" {
		destPath := filepath.Join(parent.Path, p.CreateName)
		if filepath.Dir(filepath.Clean(destPath)) != filepath.Clean(parent.Path) {
			return nil, rpcError("invalid_argument", "Create name must be a direct child folder name")
		}
		if containsCanonicalPath(projectPathReals(candidates), destPath) || pathsOverlapByAbs(candidates, destPath) {
			return nil, rpcError("invalid_argument", "Nested project path was selected more than once")
		}
		if _, err := os.Lstat(destPath); err == nil {
			return nil, rpcError("already_exists", "Create destination already exists")
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, nestedPathRPCError(err, "Unable to check create destination")
		}
		if err := os.Mkdir(destPath, 0o755); err != nil {
			return nil, nestedPathRPCError(err, "Unable to create child folder")
		}
		if cloneURL := strings.TrimSpace(p.CloneURL); cloneURL != "" {
			if _, stderr, err := runGitCommand(ctx, parent.Path, 5*time.Minute, "clone", "--", cloneURL, destPath); err != nil {
				removeEmptyCreatedNestedDir(destPath)
				return nil, rpcError("git_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error()))
			}
		} else if p.InitGit {
			if _, stderr, err := runGitCommand(ctx, destPath, 10*time.Second, "init"); err != nil {
				removeEmptyCreatedNestedDir(destPath)
				return nil, rpcError("git_error", firstNonempty(strings.TrimSpace(string(stderr)), err.Error()))
			}
		}
		real, isDir, err := containedDirectory(parent.Path, parentReal, destPath, false)
		if err != nil || !isDir {
			if err != nil {
				return nil, nestedPathRPCError(err, "Created child folder is outside its parent")
			}
			return nil, rpcError("invalid_argument", "Created child path is not a directory")
		}
		gitRoot, linked, isRepo := inspectNestedGit(ctx, destPath, real)
		if linked && isRepo && sameCanonicalPath(gitRoot, real) {
			return nil, rpcError("invalid_argument", "Linked Git worktrees cannot be imported as projects")
		}
		kind := "folder"
		if isRepo && sameCanonicalPath(gitRoot, real) {
			kind = "git"
		}
		candidates = append(candidates, nestedProjectPath{path: destPath, real: real, kind: kind})
	}

	for i := range candidates {
		for j := 0; j < i; j++ {
			if sameCanonicalPath(candidates[i].real, candidates[j].real) {
				return nil, rpcError("invalid_argument", "Nested project path was selected more than once")
			}
		}
		uid, err := orcad.NewUUIDv4()
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		candidates[i].id = uid
		payload, err := json.Marshal(map[string]any{
			"id":              uid,
			"path":            candidates[i].path,
			"displayName":     filepath.Base(candidates[i].path),
			"badgeColor":      "#737373",
			"addedAt":         time.Now().UnixMilli(),
			"kind":            candidates[i].kind,
			"executionHostId": "local",
		})
		if err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(payload, &raw); err != nil {
			return nil, rpcError("runtime_error", err.Error())
		}
		candidates[i].add = raw
	}

	// Filesystem work above happens before taking the registration lock. The
	// profile transaction below rechecks membership and path ownership atomically.
	s.catalogRegistrationMu.Lock()
	defer s.catalogRegistrationMu.Unlock()
	changed := false
	_, err := store.MutateDomains(ctx, []string{"repos"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		var list []map[string]json.RawMessage
		if len(cur["repos"]) > 0 {
			if err := json.Unmarshal(cur["repos"], &list); err != nil {
				return nil, err
			}
		}
		if list == nil {
			list = make([]map[string]json.RawMessage, 0)
		}
		parentItem, _ := findRawRepo(list, p.ParentID)
		if parentItem == nil {
			return nil, &nestedProjectMutationError{code: "not_found", message: "Parent folder project not found"}
		}
		var parentPath string
		var parentKind, parentHost, parentConnection string
		_ = json.Unmarshal(parentItem["path"], &parentPath)
		_ = json.Unmarshal(parentItem["kind"], &parentKind)
		_ = json.Unmarshal(parentItem["executionHostId"], &parentHost)
		_ = json.Unmarshal(parentItem["connectionId"], &parentConnection)
		if parentKind != "folder" || (parentHost != "" && parentHost != "local") || parentConnection != "" {
			return nil, &nestedProjectMutationError{code: "invalid_argument", message: "Parent must be a local folder project"}
		}
		if !sameCanonicalPath(parentPath, parent.Path) {
			return nil, &nestedProjectMutationError{code: "conflict", message: "Parent folder changed during nested project import"}
		}
		members := make([]nestedProjectMember, 0)
		byID := make(map[string]nestedProjectMember, len(list))
		for index, item := range list {
			id := rawRepoString(item, "id")
			if id == "" {
				continue
			}
			member := nestedProjectMember{id: id, order: rawRepoInt(item, "projectGroupOrder"), index: index, item: item}
			byID[id] = member
			if rawRepoString(item, "projectGroupId") == p.ParentID {
				members = append(members, member)
			}
		}
		sort.SliceStable(members, func(i, j int) bool {
			if members[i].order != members[j].order {
				return members[i].order < members[j].order
			}
			return members[i].index < members[j].index
		})
		memberByID := make(map[string]nestedProjectMember, len(members))
		for _, member := range members {
			memberByID[member.id] = member
		}
		for id := range detach {
			if _, ok := memberByID[id]; !ok {
				return nil, &nestedProjectMutationError{code: "invalid_argument", message: "Detach ID is not a direct child of the parent"}
			}
		}
		for _, id := range order {
			if _, ok := memberByID[id]; !ok {
				return nil, &nestedProjectMutationError{code: "invalid_argument", message: "Order must contain retained existing child IDs"}
			}
		}

		// Resolve selected paths against the transaction's current catalog to
		// preserve IDs and every unrelated field on an already registered repo.
		candidateIDs := make([]string, 0, len(candidates))
		candidateSeen := make(map[string]bool, len(candidates))
		for _, candidate := range candidates {
			matchIndex := -1
			for i, item := range list {
				path := rawRepoString(item, "path")
				if path != "" && sameCanonicalPath(path, candidate.real) {
					if matchIndex >= 0 {
						return nil, &nestedProjectMutationError{code: "conflict", message: "Multiple repositories are registered for the selected path"}
					}
					matchIndex = i
				}
			}
			var id string
			if matchIndex >= 0 {
				item := list[matchIndex]
				id = rawRepoString(item, "id")
				if id == "" {
					return nil, &nestedProjectMutationError{code: "conflict", message: "Selected repository has no ID"}
				}
			} else {
				id = candidate.id
				list = append(list, cloneRawRepo(candidate.add))
				matchIndex = len(list) - 1
				byID[id] = nestedProjectMember{id: id, order: 0, index: matchIndex, item: list[matchIndex]}
				changed = true
			}
			if id == p.ParentID {
				return nil, &nestedProjectMutationError{code: "invalid_argument", message: "A folder cannot contain itself"}
			}
			if detach[id] {
				return nil, &nestedProjectMutationError{code: "invalid_argument", message: "A project cannot be added and detached in the same request"}
			}
			if candidateSeen[id] {
				return nil, &nestedProjectMutationError{code: "invalid_argument", message: "Nested project path was selected more than once"}
			}
			candidateSeen[id] = true
			if wouldCreateNestedProjectCycle(p.ParentID, id, byID) {
				return nil, &nestedProjectMutationError{code: "invalid_argument", message: "Nested project membership would create a cycle"}
			}
			candidateIDs = append(candidateIDs, id)
		}

		for id := range detach {
			member := memberByID[id]
			delete(member.item, "projectGroupId")
			delete(member.item, "projectGroupOrder")
			changed = true
		}

		// Reparent selected existing repositories and remember their prior
		// groups so those sibling orders remain stable and compact.
		affectedGroups := make(map[string][]nestedProjectMember)
		for _, id := range candidateIDs {
			member, found := byID[id]
			if !found {
				for index, item := range list {
					if rawRepoString(item, "id") == id {
						member = nestedProjectMember{id: id, order: rawRepoInt(item, "projectGroupOrder"), index: index, item: item}
						found = true
						break
					}
				}
			}
			if !found {
				return nil, &nestedProjectMutationError{code: "conflict", message: "Selected repository disappeared during import"}
			}
			oldGroup := rawRepoString(member.item, "projectGroupId")
			if oldGroup != "" && oldGroup != p.ParentID {
				affectedGroups[oldGroup] = append(affectedGroups[oldGroup], member)
			}
			if oldGroup != p.ParentID {
				changed = true
			}
			setRawRepoString(member.item, "projectGroupId", p.ParentID)
		}

		retained := make([]string, 0, len(members)+len(candidateIDs))
		retainedSet := make(map[string]bool, len(members)+len(candidateIDs))
		for _, id := range order {
			if !detach[id] && !retainedSet[id] {
				retained = append(retained, id)
				retainedSet[id] = true
			}
		}
		for _, member := range members {
			if !detach[member.id] && !retainedSet[member.id] {
				retained = append(retained, member.id)
				retainedSet[member.id] = true
			}
		}
		for _, id := range candidateIDs {
			if !detach[id] && !retainedSet[id] {
				retained = append(retained, id)
				retainedSet[id] = true
			}
		}
		for index, id := range retained {
			var item map[string]json.RawMessage
			if member, ok := byID[id]; ok {
				item = member.item
			} else {
				for _, candidate := range list {
					if rawRepoString(candidate, "id") == id {
						item = candidate
						break
					}
				}
			}
			if item == nil {
				return nil, &nestedProjectMutationError{code: "conflict", message: "Nested project disappeared during import"}
			}
			if rawRepoString(item, "projectGroupId") != p.ParentID || rawRepoInt(item, "projectGroupOrder") != int64(index) {
				changed = true
			}
			setRawRepoString(item, "projectGroupId", p.ParentID)
			setRawRepoInt(item, "projectGroupOrder", int64(index))
		}

		for groupID, moved := range affectedGroups {
			groupMembers := make([]nestedProjectMember, 0)
			for index, item := range list {
				if rawRepoString(item, "projectGroupId") == groupID {
					member := nestedProjectMember{id: rawRepoString(item, "id"), order: rawRepoInt(item, "projectGroupOrder"), index: index, item: item}
					groupMembers = append(groupMembers, member)
				}
			}
			for _, m := range moved {
				if rawRepoString(m.item, "projectGroupId") != groupID {
					changed = true
				}
			}
			sort.SliceStable(groupMembers, func(i, j int) bool {
				if groupMembers[i].order != groupMembers[j].order {
					return groupMembers[i].order < groupMembers[j].order
				}
				return groupMembers[i].index < groupMembers[j].index
			})
			for index, member := range groupMembers {
				if rawRepoInt(member.item, "projectGroupOrder") != int64(index) {
					changed = true
				}
				setRawRepoInt(member.item, "projectGroupOrder", int64(index))
			}
		}

		if !changed {
			return map[string]json.RawMessage{}, nil
		}
		encoded, err := json.Marshal(list)
		if err != nil {
			return nil, err
		}
		return map[string]json.RawMessage{"repos": encoded}, nil
	})
	if err != nil {
		var mutationErr *nestedProjectMutationError
		if errors.As(err, &mutationErr) {
			return nil, rpcError(mutationErr.code, mutationErr.message)
		}
		return nil, rpcError("runtime_error", err.Error())
	}
	if changed {
		s.catalog.noteWorkspaceMutated()
		s.emitReposChanged()
	}

	return orcarpc.NestedImportResult{Repos: s.nestedProjectMembers(p.ParentID)}, nil
}

func (s *runtimeServer) nestedProjectMembers(parentID string) []orcarpc.RepoInfo {
	all := s.catalog.currentRepos()
	members := make([]orcarpc.RepoInfo, 0)
	for _, repo := range all {
		if repo.ProjectGroupID == parentID {
			members = append(members, normalizeRepoInfo(repo))
		}
	}
	sort.SliceStable(members, func(i, j int) bool {
		return members[i].ProjectGroupOrder < members[j].ProjectGroupOrder
	})
	return members
}

func (s *runtimeServer) nestedParentByPath(path string) (orcarpc.RepoInfo, string, *orcarpc.RPCError) {
	requestedReal, err := canonicalExistingPath(path)
	if err != nil {
		return orcarpc.RepoInfo{}, "", nestedPathRPCError(err, "Parent folder is unavailable")
	}
	for _, repo := range s.catalog.currentRepos() {
		if repo.Kind == "folder" && isLocalRepo(repo) && sameCanonicalPath(repo.Path, requestedReal) {
			real, isDir, pathErr := checkedExistingDirectory(repo.Path)
			if pathErr != nil {
				return orcarpc.RepoInfo{}, "", nestedPathRPCError(pathErr, "Parent folder is unavailable")
			}
			if !isDir {
				return orcarpc.RepoInfo{}, "", rpcError("invalid_argument", "Parent path is not a directory")
			}
			return repo, real, nil
		}
	}
	return orcarpc.RepoInfo{}, "", rpcError("not_found", "Parent path is not a registered local folder project")
}

func (s *runtimeServer) nestedParentByID(parentID string) (orcarpc.RepoInfo, string, *orcarpc.RPCError) {
	for _, repo := range s.catalog.currentRepos() {
		if repo.ID != parentID {
			continue
		}
		if repo.Kind != "folder" || !isLocalRepo(repo) {
			return orcarpc.RepoInfo{}, "", rpcError("invalid_argument", "Parent must be a local folder project")
		}
		real, isDir, err := checkedExistingDirectory(repo.Path)
		if err != nil {
			return orcarpc.RepoInfo{}, "", nestedPathRPCError(err, "Parent folder is unavailable")
		}
		if !isDir {
			return orcarpc.RepoInfo{}, "", rpcError("invalid_argument", "Parent path is not a directory")
		}
		return repo, real, nil
	}
	return orcarpc.RepoInfo{}, "", rpcError("not_found", "Parent folder project not found")
}

func validNestedChildName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!filepath.IsAbs(name) && filepath.VolumeName(name) == "" &&
		filepath.Base(name) == name && !strings.ContainsAny(name, "/\\\x00\r\n")
}

func removeEmptyCreatedNestedDir(path string) {
	entries, err := os.ReadDir(path)
	if err == nil && len(entries) == 0 {
		// This only removes the empty directory created by this request. If Git
		// left any data behind, a non-recursive Remove fails without touching it.
		_ = os.Remove(path)
	}
}

func checkedExistingDirectory(path string) (string, bool, error) {
	real, err := canonicalExistingPath(path)
	if err != nil {
		return "", false, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", false, err
	}
	return real, info.IsDir(), nil
}

func canonicalExistingPath(path string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func canonicalPathKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

func containedDirectory(parentPath, parentReal, candidate string, requireAbsolute bool) (string, bool, error) {
	if requireAbsolute && !filepath.IsAbs(candidate) {
		return "", false, fmt.Errorf("path is not absolute")
	}
	abs, err := filepath.Abs(filepath.Clean(candidate))
	if err != nil {
		return "", false, err
	}
	parentAbs, err := filepath.Abs(filepath.Clean(parentPath))
	if err != nil {
		return "", false, err
	}
	if !pathIsStrictlyWithin(parentAbs, abs) {
		return "", false, fmt.Errorf("path is not a strict child of the parent")
	}
	real, err := canonicalExistingPath(abs)
	if err != nil {
		return "", false, err
	}
	if !pathIsStrictlyWithin(parentReal, real) {
		return "", false, fmt.Errorf("resolved path escapes the parent folder")
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", false, err
	}
	return real, info.IsDir(), nil
}

func pathIsStrictlyWithin(root, candidate string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	return err == nil && rel != "." && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func sameCanonicalPath(a, b string) bool {
	ca, errA := canonicalExistingPath(a)
	cb, errB := canonicalExistingPath(b)
	if errA == nil && errB == nil {
		return workspace.PathsEqual(ca, cb)
	}
	aa, _ := filepath.Abs(filepath.Clean(a))
	bb, _ := filepath.Abs(filepath.Clean(b))
	return workspace.PathsEqual(aa, bb)
}

func containsCanonicalPath(paths []string, target string) bool {
	for _, path := range paths {
		if sameCanonicalPath(path, target) {
			return true
		}
	}
	return false
}

func projectPathReals(paths []nestedProjectPath) []string {
	reals := make([]string, 0, len(paths))
	for _, path := range paths {
		reals = append(reals, path.real)
	}
	return reals
}

func pathsOverlapByAbs(paths []nestedProjectPath, target string) bool {
	for _, path := range paths {
		if sameCanonicalPath(path.path, target) {
			return true
		}
	}
	return false
}

func inspectNestedGit(ctx context.Context, path, realPath string) (string, bool, bool) {
	if top, linked, isRepo, ok := inspectNestedGitPureGo(path, realPath); ok {
		return top, linked, isRepo
	}
	out, _, err := runGitCommand(ctx, path, 8*time.Second, "rev-parse", "--show-toplevel", "--git-dir", "--git-common-dir")
	if err != nil {
		return "", false, false
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 {
		return "", false, false
	}
	top := resolveGitReportedPath(path, lines[0])
	gitDir := resolveGitReportedPath(path, lines[1])
	commonDir := resolveGitReportedPath(path, lines[2])
	if top == "" || gitDir == "" || commonDir == "" {
		return "", false, false
	}
	linked := pathIsWithin(filepath.Join(commonDir, "worktrees"), gitDir)
	return top, linked, sameCanonicalPath(top, realPath)
}

// inspectNestedGitPureGo classifies standard Git roots, linked worktrees,
// submodules, and plain folders directly from `.git` metadata without spawning
// external `git rev-parse` subprocesses on background discovery ticks.
func inspectNestedGitPureGo(path, realPath string) (top string, linked bool, isRepo bool, ok bool) {
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_WORK_TREE") != "" {
		return "", false, false, false
	}
	dotGit := filepath.Join(path, ".git")
	st, err := os.Lstat(dotGit)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, false, true
		}
		return "", false, false, false
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", false, false, false
	}

	var gitDir string
	if st.IsDir() {
		gitDir = resolveGitReportedPath(path, dotGit)
	} else if st.Mode().IsRegular() {
		raw, rErr := os.ReadFile(dotGit)
		if rErr != nil {
			return "", false, false, false
		}
		line := strings.TrimSpace(string(raw))
		if strings.ContainsAny(line, "\r\n") || len(line) <= len("gitdir:") || !strings.EqualFold(line[:len("gitdir:")], "gitdir:") {
			return "", false, false, false
		}
		target := strings.TrimSpace(line[len("gitdir:"):])
		if target == "" {
			return "", false, false, false
		}
		gitDir = resolveGitReportedPath(path, target)
	} else {
		return "", false, false, false
	}

	if gitDir == "" {
		return "", false, false, false
	}
	headInfo, err := os.Stat(filepath.Join(gitDir, "HEAD"))
	if err != nil || headInfo.IsDir() {
		return "", false, false, false
	}

	commonDir := gitDir
	if rawCommon, cErr := os.ReadFile(filepath.Join(gitDir, "commondir")); cErr == nil {
		if rel := strings.TrimSpace(string(rawCommon)); rel != "" {
			if strings.ContainsAny(rel, "\r\n") {
				return "", false, false, false
			}
			commonDir = resolveGitReportedPath(gitDir, rel)
		}
	}
	if commonDir == "" || !isExistingDir(filepath.Join(commonDir, "objects")) || !isExistingDir(filepath.Join(commonDir, "refs")) {
		return "", false, false, false
	}

	linked = pathIsWithin(filepath.Join(commonDir, "worktrees"), gitDir)
	if linked {
		backRaw, bErr := os.ReadFile(filepath.Join(gitDir, "gitdir"))
		if bErr != nil {
			return "", false, false, false
		}
		backPath := strings.TrimSpace(string(backRaw))
		if backPath == "" || strings.ContainsAny(backPath, "\r\n") {
			return "", false, false, false
		}
		resolvedBack := resolveGitReportedPath(gitDir, backPath)
		if resolvedBack == "" {
			return "", false, false, false
		}
		top = filepath.Dir(resolvedBack)
		return top, true, sameCanonicalPath(top, realPath), true
	}

	bareSet, bareVal, worktreeVal, cfgOK := readGitConfigCoreWorktree(filepath.Join(gitDir, "config"))
	if !cfgOK {
		return "", false, false, false
	}
	if commonDir != gitDir {
		cBareSet, cBareVal, cWorktreeVal, cOK := readGitConfigCoreWorktree(filepath.Join(commonDir, "config"))
		if !cOK {
			return "", false, false, false
		}
		if !bareSet && cBareSet {
			bareSet, bareVal = true, cBareVal
		}
		if worktreeVal == "" {
			worktreeVal = cWorktreeVal
		}
	}
	if bareSet && bareVal {
		return "", false, false, true
	}
	top = realPath
	if worktreeVal != "" {
		top = resolveGitReportedPath(gitDir, worktreeVal)
		if top == "" {
			return "", false, false, false
		}
	}
	return top, false, sameCanonicalPath(top, realPath), true
}

func isExistingDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// readGitConfigCoreWorktree parses [core] bare and worktree settings from a Git
// config file, returning ok=false on escapes/includes/unreadable syntax so
// unusual configs fall back cleanly to `git rev-parse`.
func readGitConfigCoreWorktree(configPath string) (bareSet bool, bare bool, worktree string, ok bool) {
	f, err := os.Open(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, false, "", true
		}
		return false, false, "", false
	}
	defer f.Close()

	inCore := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			return false, false, "", false
		}
		if strings.HasPrefix(line, "[") {
			closeIdx := strings.IndexByte(line, ']')
			if closeIdx < 0 {
				return false, false, "", false
			}
			sec := strings.TrimSpace(line[1:closeIdx])
			lowerSec := strings.ToLower(sec)
			if strings.HasPrefix(lowerSec, "include") {
				return false, false, "", false
			}
			inCore = lowerSec == "core"
			continue
		}
		if !inCore {
			continue
		}
		key, rawVal, hasEq := strings.Cut(line, "=")
		key = strings.ToLower(strings.TrimSpace(key))
		if !hasEq {
			if key == "bare" {
				bareSet, bare = true, true
			}
			continue
		}
		if strings.ContainsAny(rawVal, "\"\\#;") {
			return false, false, "", false
		}
		val := strings.TrimSpace(rawVal)
		switch key {
		case "bare":
			switch strings.ToLower(val) {
			case "true", "yes", "on", "1":
				bareSet, bare = true, true
			case "false", "no", "off", "0", "":
				bareSet, bare = true, false
			default:
				return false, false, "", false
			}
		case "worktree":
			worktree = val
		}
	}
	if scanner.Err() != nil {
		return false, false, "", false
	}
	return bareSet, bare, worktree, true
}

func resolveGitReportedPath(cwd, reported string) string {
	reported = strings.TrimSpace(reported)
	if reported == "" {
		return ""
	}
	if !filepath.IsAbs(reported) {
		reported = filepath.Join(cwd, reported)
	}
	resolved, err := filepath.EvalSymlinks(reported)
	if err == nil {
		return filepath.Clean(resolved)
	}
	abs, _ := filepath.Abs(reported)
	return filepath.Clean(abs)
}

func pathIsWithin(root, candidate string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	return err == nil && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func nestedPathRPCError(err error, fallback string) *orcarpc.RPCError {
	switch {
	case errors.Is(err, os.ErrPermission):
		return rpcError("permission_denied", "Permission denied accessing nested project path")
	case errors.Is(err, os.ErrNotExist):
		return rpcError("not_found", fallback)
	default:
		return rpcError("invalid_argument", fallback+": "+err.Error())
	}
}

func rawRepoString(item map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(item[key], &value)
	return value
}

func rawRepoInt(item map[string]json.RawMessage, key string) int64 {
	var value int64
	_ = json.Unmarshal(item[key], &value)
	return value
}

func setRawRepoString(item map[string]json.RawMessage, key, value string) {
	encoded, _ := json.Marshal(value)
	item[key] = encoded
}

func setRawRepoInt(item map[string]json.RawMessage, key string, value int64) {
	encoded, _ := json.Marshal(value)
	item[key] = encoded
}

func cloneRawRepo(item map[string]json.RawMessage) map[string]json.RawMessage {
	cloned := make(map[string]json.RawMessage, len(item)+2)
	for key, value := range item {
		cloned[key] = append(json.RawMessage(nil), value...)
	}
	return cloned
}

func findRawRepo(list []map[string]json.RawMessage, id string) (map[string]json.RawMessage, int) {
	for index, item := range list {
		if rawRepoString(item, "id") == id {
			return item, index
		}
	}
	return nil, -1
}

func wouldCreateNestedProjectCycle(parentID, candidateID string, byID map[string]nestedProjectMember) bool {
	seen := make(map[string]bool)
	for current := parentID; current != ""; {
		if current == candidateID || seen[current] {
			return true
		}
		seen[current] = true
		member, ok := byID[current]
		if !ok {
			return false
		}
		current = rawRepoString(member.item, "projectGroupId")
	}
	return false
}
