package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type catalogState struct {
	botItems          botItemsPool
	importMu          sync.Mutex
	mu                sync.RWMutex
	store             *profile.Store
	candidateRoot     string
	defaultSource     string
	migrationRequired bool
	migrationErr      string
	// migrationReason tells the desktop why setup is waiting, so it can show the matching screen.
	migrationReason string
	// importedFromOrca is set when this runtime moved the Orca profile in at startup,
	// so the desktop can tell the user their Orca setup arrived.
	importedFromOrca  bool
	onCutoverImported func()
}

type catalog struct {
	server   *runtimeServer
	imported profile.Workspace
	repos    []orcarpc.RepoInfo
	state    *catalogState
}

func (c catalog) Close() error {
	if c.state == nil {
		return nil
	}
	c.state.mu.Lock()
	st := c.state.store
	c.state.store = nil
	c.state.mu.Unlock()
	// The profile directory may be rotated immediately after Close returns.
	err := c.state.botItems.Close()
	if st != nil {
		return errors.Join(err, st.Close())
	}
	return err
}

type runtimeListingHostScope struct {
	HostIDs        []string `json:"hostIds"`
	OmittedHostIDs []string `json:"omittedHostIds"`
}

func defaultLocalHostScope() runtimeListingHostScope {
	return runtimeListingHostScope{
		HostIDs:        []string{"local"},
		OmittedHostIDs: []string{},
	}
}

type worktreeList struct {
	Worktrees   []orcarpc.WorktreeInfo  `json:"worktrees"`
	Total       int                     `json:"total"`
	TotalCount  int                     `json:"totalCount"`
	Truncated   bool                    `json:"truncated"`
	HostScope   runtimeListingHostScope `json:"hostScope"`
	Unavailable []string                `json:"unavailableRepoIds,omitempty"`
}

func openCandidateCatalog(ctx context.Context, candidateRoot, source string, opts RunOptions) (catalog, error) {
	st := &catalogState{
		candidateRoot: candidateRoot,
		defaultSource: source,
	}
	if err := profile.ReconcilePendingCutoverJournal(ctx, candidateRoot); err != nil {
		return catalog{}, err
	}
	candState, candErr := profile.InspectCandidateMigrationState(candidateRoot)
	switch candState {
	case profile.CandidateStateAuthorityPresentBroken:
		// Never overwrite or re-import over a candidate root that already retains profile authority!
		return catalog{}, candErr
	case profile.CandidateStateCommitted:
		store, err := profile.OpenManagedStore(ctx, candidateRoot)
		if err != nil {
			return catalog{}, err
		}
		st.store = store
		return catalog{state: st}, nil
	}

	resolvedSource := strings.TrimSpace(source)
	confirmCutover := opts.ConfirmCutover && !opts.ParallelDevSnapshot
	if resolvedSource == "" && (!opts.InitEmptyDevProfile || confirmCutover) {
		roots, ambiguous, err := profile.DiscoverOrcaRoots("")
		if err != nil {
			return catalog{}, err
		}
		if ambiguous {
			if opts.AllowDeferredImport {
				st.migrationRequired = true
				st.migrationErr = profile.ErrAmbiguousSourceRoot.Error()
				st.migrationReason = orcarpc.MigrationReasonChooseSource
				return catalog{state: st}, nil
			}
			return catalog{}, profile.ErrAmbiguousSourceRoot
		}
		if len(roots) > 0 {
			resolvedSource = roots[0].Path
			st.defaultSource = resolvedSource
		}
	}

	if resolvedSource == "" {
		// Fresh dev profiles and installations without an Orca source start empty.
		if err := initFreshEmptyCandidateStore(ctx, candidateRoot); err != nil {
			return catalog{}, err
		}
		store, err := profile.OpenManagedStore(ctx, candidateRoot)
		if err != nil {
			return catalog{}, err
		}
		st.store = store
		return catalog{state: st}, nil
	}

	// GOrca replaces Orca, so the default profile moves the whole Orca profile in without asking, including
	// Mobile and Remote Server pairings, as if Orca itself were reopening. Moving pairings rotates Orca's
	// identity, so it needs Orca closed; while Orca runs, setup waits and the desktop asks the user to quit it.
	if defaultOrcaHandoff(opts, source) {
		confirmCutover = true
	}
	_, err := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            resolvedSource,
		CandidateRoot:         candidateRoot,
		RequireExclusiveFence: confirmCutover,
		ConfirmCutover:        confirmCutover,
	})
	if err != nil {
		if opts.AllowDeferredImport {
			st.migrationRequired = true
			st.migrationErr = err.Error()
			st.migrationReason = migrationReasonFor(err)
			return catalog{state: st}, nil
		}
		return catalog{}, err
	}
	store, err := profile.OpenManagedStore(ctx, candidateRoot)
	if err != nil {
		return catalog{}, err
	}
	st.store = store
	st.importedFromOrca = true
	return catalog{state: st}, nil
}

// defaultOrcaHandoff reports whether this launch opens the default packaged profile, which takes over
// the installed Orca completely. Dev profiles, dev snapshots, and explicit `-import-orca` sources keep
// their own flags.
func defaultOrcaHandoff(opts RunOptions, explicitSource string) bool {
	return opts.AllowDeferredImport && !opts.InitEmptyDevProfile && !opts.ParallelDevSnapshot &&
		strings.TrimSpace(explicitSource) == ""
}

// migrationReasonFor maps an import failure to the setup screen the desktop should show.
func migrationReasonFor(err error) string {
	var blockerErr *profile.BlockerError
	switch {
	case errors.As(err, &blockerErr):
		return orcarpc.MigrationReasonOrcaRunning
	case errors.Is(err, profile.ErrSourcePtyBusy):
		return orcarpc.MigrationReasonOrcaTerminalsBusy
	case errors.Is(err, profile.ErrAmbiguousSourceRoot):
		return orcarpc.MigrationReasonChooseSource
	default:
		return orcarpc.MigrationReasonFailed
	}
}

func initFreshEmptyCandidateStore(ctx context.Context, candidateRoot string) error {
	tmpSrc, err := os.MkdirTemp("", "gorca-empty-seed-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpSrc)
	seedJSON := []byte(`{"schemaVersion":1,"repos":[]}`)
	if err := os.WriteFile(filepath.Join(tmpSrc, "orca-data.json"), seedJSON, 0o600); err != nil {
		return err
	}
	_, err = profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            tmpSrc,
		CandidateRoot:         candidateRoot,
		RequireExclusiveFence: false,
	})
	return err
}

func (c catalog) currentStore() *profile.Store {
	if c.state == nil {
		return nil
	}
	c.state.mu.RLock()
	defer c.state.mu.RUnlock()
	return c.state.store
}

func (c catalog) noteWorkspaceMutated() {
	if c.state != nil && c.state.candidateRoot != "" {
		profile.RecordPostCutoverMutation(c.state.candidateRoot, "workspace_mutated")
	}
}

func (c catalog) currentWorkspace() profile.Workspace {
	if store := c.currentStore(); store != nil {
		return store.Workspace()
	}
	return c.imported
}

func normalizeRepoInfo(repo orcarpc.RepoInfo) orcarpc.RepoInfo {
	if repo.DisplayName == "" {
		if repo.Name != "" {
			repo.DisplayName = repo.Name
		} else if repo.Path != "" {
			repo.DisplayName = filepath.Base(repo.Path)
		}
	}
	if repo.ExecutionHostID == "" {
		if repo.ConnectionID == "" {
			repo.ExecutionHostID = "local"
		} else {
			repo.ExecutionHostID = "ssh:" + repo.ConnectionID
		}
	}
	return repo
}

func (c catalog) currentRepos() []orcarpc.RepoInfo {
	if store := c.currentStore(); store != nil {
		ws := store.Workspace()
		out := make([]orcarpc.RepoInfo, 0, len(ws.Repos))
		for _, r := range ws.Repos {
			var repo orcarpc.RepoInfo
			if json.Unmarshal(r.Payload, &repo) == nil {
				out = append(out, normalizeRepoInfo(repo))
			}
		}
		return out
	}
	if len(c.repos) > 0 {
		out := make([]orcarpc.RepoInfo, len(c.repos))
		for i, repo := range c.repos {
			out[i] = normalizeRepoInfo(repo)
		}
		return out
	}
	out := make([]orcarpc.RepoInfo, 0, len(c.imported.Repos))
	for _, r := range c.imported.Repos {
		var repo orcarpc.RepoInfo
		if json.Unmarshal(r.Payload, &repo) == nil {
			out = append(out, normalizeRepoInfo(repo))
		}
	}
	return out
}

func (c catalog) dispatch(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	switch req.Method {
	case "repo.list":
		return struct {
			Repos []orcarpc.RepoInfo `json:"repos"`
		}{c.currentRepos()}, nil
	case "repo.add":
		return c.repoAdd(ctx, req.Params)
	case "repo.rm":
		return c.repoRemove(ctx, req.Params)
	case "worktree.show":
		var p struct {
			Worktree string `json:"worktree"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Worktree == "" {
			return nil, rpcError("invalid_argument", "worktree selector is required")
		}
		wt, rpcErr := c.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
		if rpcErr != nil {
			return nil, rpcErr
		}
		return map[string]any{"worktree": wt}, nil
	case "worktree.activate":
		return c.worktreeActivate(ctx, req.Params)
	case "worktree.archive":
		return c.worktreeSetArchived(ctx, req.Params, true)
	case "worktree.restore":
		return c.worktreeSetArchived(ctx, req.Params, false)
	case "worktree.set":
		return c.worktreeSetMeta(ctx, req.Params)
	case "worktree.list":
		return c.worktreeList(ctx, req.Params)
	case "worktree.detectedList":
		return c.detectedWorktreeList(ctx, req.Params)
	default:
		return nil, rpcError("method_not_found", "Unknown method: "+req.Method)
	}
}

func (c catalog) worktreeList(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Repo  string `json:"repo"`
		Limit int    `json:"limit"`
	}
	if len(rawParams) != 0 && (json.Unmarshal(rawParams, &p) != nil || p.Limit < 0) {
		return nil, rpcError("invalid_argument", "Invalid worktree selector or limit")
	}
	listed, rpcErr := c.listWorktrees(ctx, p.Repo, p.Limit)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if c.server != nil && c.server.terminal != nil {
		for i := range listed.Worktrees {
			row := &listed.Worktrees[i]
			row.Sleeping, _ = c.server.terminal.hasSleepingWorkspace(row.ID)
		}
	}
	return listed, nil
}

func (c catalog) detectedWorktreeList(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Repo string `json:"repo"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.Repo) == "" {
		return nil, rpcError("invalid_argument", "A repository selector is required")
	}
	repo, ok := c.findLocalRepo(p.Repo)
	if !ok {
		return nil, rpcError("repo_not_found", "Repository not found")
	}
	listed, rpcErr := c.listWorktrees(ctx, "id:"+repo.ID, 0)
	if rpcErr != nil {
		return nil, rpcErr
	}
	type detectedRow struct {
		orcarpc.WorktreeInfo
		Ownership        string `json:"ownership"`
		SelectedCheckout bool   `json:"selectedCheckout"`
		Visible          bool   `json:"visible"`
	}
	rows := make([]detectedRow, 0, len(listed.Worktrees))
	for _, wt := range listed.Worktrees {
		rows = append(rows, detectedRow{WorktreeInfo: wt, Ownership: "unknown-legacy", Visible: true})
	}
	authoritative := len(listed.Unavailable) == 0
	source := "git"
	if !authoritative {
		source = "metadata-fallback"
	} else if repo.Kind == "folder" {
		source = "session-fallback"
	}
	return map[string]any{
		"repoId": repo.ID, "worktrees": rows, "source": source, "authoritative": authoritative,
	}, nil
}

func (c catalog) listWorktrees(ctx context.Context, repoSelector string, limit int) (worktreeList, *orcarpc.RPCError) {
	ws := c.currentWorkspace()
	repos := c.currentRepos()
	rows := []orcarpc.WorktreeInfo{}
	unavailable := []string{}
	selected := repoSelector == ""
	activeWT := ""
	if ws.WorkspaceSession.ActiveWorktreeID != nil {
		activeWT = *ws.WorkspaceSession.ActiveWorktreeID
	}

	for _, repo := range repos {
		if repoSelector != "" && !repoMatchesSelector(repo, repoSelector) {
			continue
		}
		selected = true
		if !isLocalRepo(repo) {
			unavailable = append(unavailable, repo.ID)
			continue
		}
		// Never auto-create missing or offline directories! If offline/unreadable, report unavailable + preserve stored rows.
		if st, statErr := os.Stat(repo.Path); statErr != nil || !st.IsDir() {
			unavailable = append(unavailable, repo.ID)
			rows = append(rows, c.offlineStoredRows(repo, ws, activeWT)...)
			continue
		}
		if repo.Kind == "folder" {
			rows = append(rows, folderWorktreeRow(repo, ws, activeWT, repo.ID+"::"+repo.Path, true))
			rows = append(rows, sharedFolderRows(repo, ws, activeWT)...)
			continue
		}
		data, gitOK, changed := runGitWorktreeListPorcelain(ctx, repo.Path)
		if !gitOK {
			if ctx.Err() != nil {
				return worktreeList{}, rpcError("runtime_error", "Worktree scan canceled")
			}
			unavailable = append(unavailable, repo.ID)
			rows = append(rows, c.offlineStoredRows(repo, ws, activeWT)...)
			continue
		}
		parsedRows, hasOfflineWorktree := parseGitWorktrees(repo, data, ws, activeWT)
		if hasOfflineWorktree && !slices.Contains(unavailable, repo.ID) {
			unavailable = append(unavailable, repo.ID)
		}
		rows = append(rows, parsedRows...)
		rows = append(rows, sharedFolderRows(repo, ws, activeWT)...)
		if changed && c.server != nil {
			c.server.emitWorktreesChanged(repo.ID)
		}
	}

	// Include top-level folderWorkspaces when listing all worktrees.
	if repoSelector == "" {
		for _, fw := range ws.FolderWorkspaces {
			if fw.ExecutionHostID != nil && *fw.ExecutionHostID != "" && *fw.ExecutionHostID != "local" {
				continue
			}
			if fw.ConnectionID != nil && *fw.ConnectionID != "" {
				continue
			}
			id := "folder:" + fw.ID
			rows = append(rows, orcarpc.WorktreeInfo{
				ID:             id,
				RepoID:         fw.ProjectGroupID,
				RepoName:       fw.Name,
				Name:           fw.Name,
				DisplayName:    fw.Name,
				Path:           fw.FolderPath,
				HostID:         "local",
				IsMainWorktree: true,
				IsArchived:     fw.IsArchived,
				Archived:       fw.IsArchived,
				IsPinned:       fw.IsPinned, Comment: fw.Comment, WorkspaceStatus: fw.WorkspaceStatus, LastActivityAt: fw.LastActivityAt,
				Active: workspace.WorktreeIDsEqual(id, activeWT),
			})
		}
	}

	if !selected {
		return worktreeList{}, rpcError("repo_not_found", "Repository not found")
	}
	total := len(rows)
	truncated := false
	if limit > 0 && limit < total {
		rows = rows[:limit]
		truncated = true
	}
	return worktreeList{
		Worktrees:   rows,
		Total:       total,
		TotalCount:  total,
		Truncated:   truncated,
		HostScope:   defaultLocalHostScope(),
		Unavailable: unavailable,
	}, nil
}

type cachedWorktreePorcelain struct {
	data      []byte
	headMtime int64
	wtMtime   int64
	watchGen  uint64
	expiresAt time.Time
}

var (
	wtPorcelainMu    sync.Mutex
	wtPorcelainCache = make(map[string]cachedWorktreePorcelain)
)

func gitWorktreeCacheStamps(repoPath string) (headMtime, wtMtime int64) {
	gitDir := resolveGitDirPureGo(repoPath)
	if gitDir == "" {
		return 0, 0
	}
	if st, err := os.Stat(filepath.Join(gitDir, "HEAD")); err == nil {
		headMtime = st.ModTime().UnixNano()
	}
	if st, err := os.Stat(filepath.Join(gitDir, "worktrees")); err == nil {
		wtMtime = st.ModTime().UnixNano()
	}
	return headMtime, wtMtime
}

func invalidateWorktreeCache(repoPath string) {
	wtPorcelainMu.Lock()
	if repoPath == "" {
		clear(wtPorcelainCache)
	} else {
		delete(wtPorcelainCache, filepath.Clean(repoPath))
	}
	wtPorcelainMu.Unlock()
}

func sameWorktreePaths(a, b []byte) bool {
	nextPath := func(data *[]byte) []byte {
		for len(*data) > 0 {
			var field []byte
			field, *data, _ = bytes.Cut(*data, []byte{0})
			if path, ok := bytes.CutPrefix(field, []byte("worktree ")); ok {
				return path
			}
		}
		return nil
	}
	for {
		left, right := nextPath(&a), nextPath(&b)
		if !bytes.Equal(left, right) {
			return false
		}
		if left == nil {
			return true
		}
	}
}

func runGitWorktreeListPorcelain(ctx context.Context, repoPath string) ([]byte, bool, bool) {
	cleanPath := filepath.Clean(repoPath)
	headMT, wtMT := gitWorktreeCacheStamps(cleanPath)
	curGen := gitWatchGen.Load()
	now := time.Now()
	wtPorcelainMu.Lock()
	entry, cached := wtPorcelainCache[cleanPath]
	if cached &&
		entry.watchGen == curGen &&
		entry.headMtime == headMT &&
		entry.wtMtime == wtMT &&
		now.Before(entry.expiresAt) {
		wtPorcelainMu.Unlock()
		return entry.data, true, false
	}
	wtPorcelainMu.Unlock()

	if !acquireGitSem(ctx, gitGeneralSem) {
		return nil, false, false
	}
	defer func() { <-gitGeneralSem }()

	gitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	gitCmd := exec.CommandContext(gitCtx, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "-C", repoPath, "worktree", "list", "--porcelain", "-z")
	orcad.HideConsoleWindow(gitCmd)
	data, err := gitCmd.Output()
	cancel()
	if err != nil {
		// Fallback for older Git (< 2.36) without `-z`: convert newline porcelain into NUL-delimited records.
		gitCtx2, cancel2 := context.WithTimeout(ctx, 3*time.Second)
		defer cancel2()
		gitCmd2 := exec.CommandContext(gitCtx2, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "-C", repoPath, "worktree", "list", "--porcelain")
		orcad.HideConsoleWindow(gitCmd2)
		plain, err2 := gitCmd2.Output()
		if err2 != nil {
			return nil, false, false
		}
		normalized := bytes.ReplaceAll(plain, []byte("\r\n"), []byte("\n"))
		data = bytes.ReplaceAll(normalized, []byte("\n"), []byte{0})
	}
	wtPorcelainMu.Lock()
	current, exists := wtPorcelainCache[cleanPath]
	// A concurrent scan or explicit invalidation owns publication if it
	// replaced the entry while Git was running.
	if exists != cached || current.expiresAt != entry.expiresAt {
		wtPorcelainMu.Unlock()
		return data, true, false
	}
	changed := cached && !bytes.Equal(entry.data, data) && !sameWorktreePaths(entry.data, data)
	if len(wtPorcelainCache) > 64 {
		clear(wtPorcelainCache)
	}
	wtPorcelainCache[cleanPath] = cachedWorktreePorcelain{
		data:      data,
		headMtime: headMT,
		wtMtime:   wtMT,
		watchGen:  curGen,
		expiresAt: time.Now().Add(15 * time.Second),
	}
	wtPorcelainMu.Unlock()
	return data, true, changed
}

func (c catalog) resolveWorktree(ctx context.Context, selector string) (orcarpc.WorktreeInfo, *orcarpc.RPCError) {
	selector = strings.TrimPrefix(strings.TrimSpace(selector), "id:")
	if isNamedWorktreeSelector(selector) {
		row, found, rpcErr := c.resolveNamedWorktree(ctx, selector)
		if rpcErr != nil {
			return orcarpc.WorktreeInfo{}, rpcErr
		}
		if !found {
			return orcarpc.WorktreeInfo{}, rpcError("worktree_not_found", "No workspace matches "+selector)
		}
		return row, nil
	}
	if strings.HasPrefix(selector, "folder:") {
		out, rpcErr := c.worktreeList(ctx, nil)
		if rpcErr != nil {
			return orcarpc.WorktreeInfo{}, rpcErr
		}
		for _, row := range out.(worktreeList).Worktrees {
			if row.ID == selector {
				return row, nil
			}
		}
		return orcarpc.WorktreeInfo{}, rpcError("worktree_not_found", "Local folder workspace not found")
	}
	repoID, path, instance, ok := workspace.SplitWorktreeID(selector)
	if !ok {
		// Accept unprefixed filesystem paths (`/path/to/repo`) and bare workspace names (`cozy-sort`)
		// when agents pass them directly to `--worktree` without `path:` or `name:`.
		if selector != "" {
			if filepath.IsAbs(selector) || strings.HasPrefix(selector, "~/") || strings.ContainsAny(selector, `/\`) {
				if row, found, rpcErr := c.resolveNamedWorktree(ctx, "path:"+selector); rpcErr == nil && found {
					return row, nil
				}
			}
			if !strings.Contains(selector, ":") {
				if row, found, rpcErr := c.resolveNamedWorktree(ctx, "name:"+selector); rpcErr == nil && found {
					return row, nil
				}
			}
		}
		return orcarpc.WorktreeInfo{}, rpcError("invalid_argument", "An explicit worktree ID is required")
	}
	if instance != "" {
		repo, found := c.findLocalRepo("id:" + repoID)
		if found && isLocalRepo(repo) && workspace.PathsEqual(path, repo.Path) {
			ws := c.currentWorkspace()
			activeWT := ""
			if ws.WorkspaceSession.ActiveWorktreeID != nil {
				activeWT = *ws.WorkspaceSession.ActiveWorktreeID
			}
			for id := range ws.WorktreeMeta {
				if workspace.WorktreeIDsEqual(id, selector) {
					return folderWorktreeRow(repo, ws, activeWT, id, false), nil
				}
			}
			return orcarpc.WorktreeInfo{}, rpcError("worktree_not_found", "Local folder space not found")
		}
	}
	params, _ := json.Marshal(map[string]string{"repo": "id:" + repoID})
	out, rpcErr := c.worktreeList(ctx, params)
	if rpcErr != nil {
		return orcarpc.WorktreeInfo{}, rpcErr
	}
	for _, row := range out.(worktreeList).Worktrees {
		if workspace.WorktreeIDsEqual(row.ID, selector) {
			return row, nil
		}
	}
	return orcarpc.WorktreeInfo{}, rpcError("worktree_not_found", "Local worktree not found")
}

func isLocalRepo(repo orcarpc.RepoInfo) bool {
	return (repo.ExecutionHostID == "" || repo.ExecutionHostID == "local") &&
		repo.ConnectionID == "" &&
		(filepath.IsAbs(repo.Path) || workspace.IsWindowsPathLike(repo.Path))
}

func sharedFolderRows(repo orcarpc.RepoInfo, ws profile.Workspace, activeWT string) []orcarpc.WorktreeInfo {
	var ids []string
	for id := range ws.WorktreeMeta {
		if rID, wtPath, suffix, ok := workspace.SplitWorktreeID(id); ok && rID == repo.ID && suffix != "" && workspace.PathsEqual(wtPath, repo.Path) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	rows := make([]orcarpc.WorktreeInfo, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, folderWorktreeRow(repo, ws, activeWT, id, false))
	}
	return rows
}

func folderWorktreeRow(repo orcarpc.RepoInfo, ws profile.Workspace, activeWT, id string, main bool) orcarpc.WorktreeInfo {
	row := orcarpc.WorktreeInfo{
		ID:             id,
		RepoID:         repo.ID,
		RepoName:       repo.Label(),
		Path:           repo.Path,
		DisplayName:    repo.Label(),
		IsMainWorktree: main,
		HostID:         "local",
		Active:         workspace.WorktreeIDsEqual(id, activeWT),
	}
	applyWorktreeMeta(&row, ws)
	return row
}

func (c catalog) offlineStoredRows(repo orcarpc.RepoInfo, ws profile.Workspace, activeWT string) []orcarpc.WorktreeInfo {
	var rows []orcarpc.WorktreeInfo
	hasMain := false
	for id := range ws.WorktreeMeta {
		rID, wtPath, instance, ok := workspace.SplitWorktreeID(id)
		if !ok || rID != repo.ID {
			continue
		}
		isMain := instance == "" && workspace.PathsEqual(wtPath, repo.Path)
		hasMain = hasMain || isMain
		if instance != "" && workspace.PathsEqual(wtPath, repo.Path) {
			rows = append(rows, folderWorktreeRow(repo, ws, activeWT, id, false))
			continue
		}
		row := orcarpc.WorktreeInfo{
			ID:             id,
			RepoID:         repo.ID,
			RepoName:       repo.Label(),
			Path:           wtPath,
			DisplayName:    repo.Label(),
			IsMainWorktree: isMain,
			HostID:         "local",
			Active:         workspace.WorktreeIDsEqual(id, activeWT),
		}
		applyWorktreeMeta(&row, ws)
		rows = append(rows, row)
	}
	if !hasMain {
		rootID := repo.ID + "::" + repo.Path
		rows = append(rows, folderWorktreeRow(repo, ws, activeWT, rootID, true))
	}
	slices.SortFunc(rows, func(a, b orcarpc.WorktreeInfo) int { return strings.Compare(a.ID, b.ID) })
	return rows
}

func parseGitWorktrees(repo orcarpc.RepoInfo, data []byte, ws profile.Workspace, activeWT string) ([]orcarpc.WorktreeInfo, bool) {
	out := []orcarpc.WorktreeInfo{}
	hasOfflineWorktree := false
	var row orcarpc.WorktreeInfo
	bare := false
	prunable := false
	first := true
	commit := func() {
		if row.Path != "" && !bare {
			candidateID := repo.ID + "::" + row.Path
			if prunable && !hasStoredWorktreeMeta(candidateID, ws) {
				row, bare, prunable = orcarpc.WorktreeInfo{}, false, false
				return
			}
			if prunable {
				hasOfflineWorktree = true
			}
			row.RepoID = repo.ID
			row.RepoName = repo.Label()
			row.HostID = "local"
			row.ID = candidateID
			row.IsMainWorktree = workspace.PathsEqual(row.Path, repo.Path)
			if row.IsMainWorktree {
				row.DisplayName = repo.Label()
			} else if row.Branch != "" {
				row.DisplayName = row.Branch
			} else {
				row.DisplayName = filepath.Base(row.Path)
			}
			row.Active = workspace.WorktreeIDsEqual(row.ID, activeWT)
			applyWorktreeMeta(&row, ws)
			out = append(out, row)
		}
		row, bare, prunable = orcarpc.WorktreeInfo{}, false, false
	}
	for field := range bytes.SplitSeq(data, []byte{0}) {
		if len(field) == 0 {
			commit()
			continue
		}
		key, value, _ := bytes.Cut(field, []byte{' '})
		switch string(key) {
		case "worktree":
			commit()
			row.Path = string(value)
			if first && !workspace.PathsEqual(row.Path, repo.Path) {
				// Git reports the metadata path for a separate gitdir and
				// strips a trailing .git, even when core.worktree points elsewhere.
				gitDir := resolveGitDirPureGo(repo.Path)
				if gitDir != "" && (workspace.PathsEqual(row.Path, gitDir) ||
					(filepath.Base(gitDir) == ".git" && workspace.PathsEqual(row.Path, filepath.Dir(gitDir)))) {
					row.Path = repo.Path
				}
			}
			first = false
		case "HEAD":
			row.Head = string(value)
		case "branch":
			if name, ok := bytes.CutPrefix(value, []byte("refs/heads/")); ok {
				row.Branch = string(name)
			}
		case "bare":
			bare = true
		case "prunable":
			if _, err := os.Stat(row.Path); err != nil {
				prunable = true
			}
		}
	}
	commit()
	return out, hasOfflineWorktree
}

func hasStoredWorktreeMeta(id string, ws profile.Workspace) bool {
	if _, ok := ws.WorktreeMeta[id]; ok {
		return true
	}
	for k := range ws.WorktreeMeta {
		if workspace.WorktreeIDsEqual(k, id) {
			return true
		}
	}
	return false
}

func applyWorktreeMeta(row *orcarpc.WorktreeInfo, ws profile.Workspace) {
	var matched *profile.WorktreeMeta
	if item, ok := ws.WorktreeMeta[row.ID]; ok {
		matched = &item
	} else {
		for k, item := range ws.WorktreeMeta {
			if workspace.WorktreeIDsEqual(k, row.ID) {
				cp := item
				matched = &cp
				break
			}
		}
	}
	if matched == nil && len(ws.WorktreeIdentityAliases) > 0 && len(ws.WorktreeMetaByIdentity) > 0 {
		aliasKey := "local|" + row.ID
		keys, ok := ws.WorktreeIdentityAliases[aliasKey]
		if !ok {
			for k, candidateKeys := range ws.WorktreeIdentityAliases {
				if rest, hasPrefix := strings.CutPrefix(k, "local|"); hasPrefix && workspace.WorktreeIDsEqual(rest, row.ID) {
					keys = candidateKeys
					ok = true
					break
				}
			}
		}
		if ok && len(keys) == 1 {
			if item, ok2 := ws.WorktreeMetaByIdentity[keys[0]]; ok2 {
				cp := item
				matched = &cp
			}
		}
	}
	if matched != nil {
		if matched.HostID == nil || *matched.HostID == "" || *matched.HostID == "local" {
			if matched.DisplayName != "" {
				row.DisplayName = matched.DisplayName
			}
			row.IsArchived = matched.IsArchived
			row.Archived = matched.IsArchived
			row.IsPinned = matched.IsPinned
			row.Comment = matched.Comment
			var origins struct {
				CLI      *orcarpc.WorkspaceProvenance `json:"cliProvenance"`
				Creator  *orcarpc.WorkspaceProvenance `json:"creatorProvenance"`
				BotOwner *orcarpc.WorktreeBotOwner    `json:"botOwner"`
			}
			if json.Unmarshal(matched.Payload, &origins) == nil {
				row.CLIProvenance, row.CreatorProvenance = origins.CLI, origins.Creator
				if origins.BotOwner != nil && !origins.BotOwner.Released && origins.BotOwner.BotID != "" {
					row.BotOwner = origins.BotOwner
				}
			}
			if matched.LastActivityAt != nil {
				row.LastActivityAt = *matched.LastActivityAt
			}
			if matched.WorkspaceStatus != nil {
				row.WorkspaceStatus = *matched.WorkspaceStatus
			}
			if matched.AutomationProvenance != nil && matched.AutomationProvenance.Kind == "created-by-automation" {
				row.CreatedByAutomation = true
				row.AutomationID = matched.AutomationProvenance.AutomationID
			}
		}
	}
	lin, ok := ws.WorktreeLineageByID[row.ID]
	if !ok {
		for k, edge := range ws.WorktreeLineageByID {
			if workspace.WorktreeIDsEqual(k, row.ID) {
				lin = edge
				break
			}
		}
	}
	if lin.ParentWorktreeID != nil {
		row.ParentWorktreeID = *lin.ParentWorktreeID
	} else if len(lin.CrossStoreParent) > 0 {
		_ = json.Unmarshal(lin.CrossStoreParent, &row.CrossStoreParent)
	}
}

func (c catalog) repoAdd(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before adding repositories")
	}
	var p struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.Path) == "" {
		return nil, rpcError("invalid_argument", "Repository path is required")
	}
	absPath, err := filepath.Abs(strings.TrimSpace(p.Path))
	if err != nil {
		return nil, rpcError("invalid_argument", "Invalid repository path")
	}
	// Never auto-create missing or forbidden directories!
	st, err := os.Stat(absPath)
	if err != nil {
		if os.IsPermission(err) {
			return nil, rpcError("permission_denied", "Permission denied accessing path")
		}
		return nil, rpcError("not_found", "Directory does not exist")
	}
	if !st.IsDir() {
		return nil, rpcError("invalid_argument", "Path is not a directory")
	}

	kind := p.Kind
	if kind == "" {
		if _, gitErr := os.Stat(filepath.Join(absPath, ".git")); gitErr == nil {
			kind = "git"
		} else {
			return nil, rpcError("not_git_repo", "Directory is not a Git repository (pass kind='folder' for folder workspace)")
		}
	}

	for _, existing := range c.currentRepos() {
		if isLocalRepo(existing) && workspace.PathsEqual(existing.Path, absPath) {
			return map[string]any{"repo": existing}, nil
		}
	}

	newID, err := orcad.NewUUIDv4()
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	displayName := filepath.Base(absPath)
	nowMS := time.Now().UnixMilli()
	newRepoMap := map[string]any{
		"id":              newID,
		"path":            absPath,
		"displayName":     displayName,
		"badgeColor":      "#737373", // Orca's DEFAULT_REPO_BADGE_COLOR (neutral = auto color)
		"addedAt":         nowMS,
		"kind":            kind,
		"executionHostId": "local",
	}

	_, err = store.MutateDomains(ctx, []string{"repos"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		var list []json.RawMessage
		if len(cur["repos"]) > 0 {
			_ = json.Unmarshal(cur["repos"], &list)
		}
		b, mErr := json.Marshal(newRepoMap)
		if mErr != nil {
			return nil, mErr
		}
		list = append(list, b)
		encoded, mErr := json.Marshal(list)
		if mErr != nil {
			return nil, mErr
		}
		return map[string]json.RawMessage{"repos": encoded}, nil
	})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	return map[string]any{
		"repo": orcarpc.RepoInfo{
			ID:              newID,
			Path:            absPath,
			DisplayName:     displayName,
			Kind:            kind,
			ExecutionHostID: "local",
		},
	}, nil
}

func (c catalog) repoRemove(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before removing repositories")
	}
	var p struct {
		Repo string `json:"repo"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.Repo) == "" {
		return nil, rpcError("invalid_argument", "repo ID is required")
	}
	wantID := strings.TrimPrefix(strings.TrimSpace(p.Repo), "id:")
	changed, removed := false, false
	_, err := store.MutateDomains(ctx, []string{"repos"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		var list []map[string]json.RawMessage
		if len(cur["repos"]) > 0 {
			if err := json.Unmarshal(cur["repos"], &list); err != nil {
				return nil, err
			}
		}
		kept := make([]map[string]json.RawMessage, 0, len(list))
		for _, item := range list {
			id := rawRepoString(item, "id")
			if id != wantID {
				if rawRepoString(item, "projectGroupId") == wantID {
					delete(item, "projectGroupId")
					delete(item, "projectGroupOrder")
					changed = true
				}
				kept = append(kept, item)
			} else {
				changed, removed = true, true
			}
		}
		if !changed {
			return map[string]json.RawMessage{}, nil
		}
		encoded, mErr := json.Marshal(kept)
		if mErr != nil {
			return nil, mErr
		}
		return map[string]json.RawMessage{"repos": encoded}, nil
	})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	if changed {
		c.noteWorkspaceMutated()
	}
	if removed {
		if err := c.invalidateThreadWorkspaces(func(id string) bool {
			repo, _, _, ok := workspace.SplitWorktreeID(id)
			return ok && repo == wantID
		}); err != nil {
			return nil, rpcError("runtime_error", "Project removed, but its chat history could not be updated: "+err.Error())
		}
	}
	return map[string]any{"removed": true}, nil
}

func (c catalog) worktreeActivate(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before activating worktrees")
	}
	var p struct {
		Worktree string `json:"worktree"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.Worktree) == "" {
		return nil, rpcError("invalid_argument", "worktree selector is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, rpcError("runtime_error", "Worktree activation was canceled")
	}
	wt, rpcErr := c.resolveWorktree(ctx, strings.TrimPrefix(strings.TrimSpace(p.Worktree), "id:"))
	if rpcErr != nil {
		return nil, rpcErr
	}
	wtID := wt.ID
	if c.server != nil && c.server.terminal != nil && c.server.terminal.host != nil {
		if rpcErr := c.server.wakeWorkspaceTerminals(ctx, wtID); rpcErr != nil {
			return nil, rpcErr
		}
	}
	repoID, _, _, _ := workspace.SplitWorktreeID(wtID)

	_, err := store.MutateDomains(ctx, []string{"workspaceSession"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		sess := make(map[string]json.RawMessage)
		if len(cur["workspaceSession"]) > 0 {
			_ = json.Unmarshal(cur["workspaceSession"], &sess)
		}
		sess["activeWorktreeId"], _ = json.Marshal(wtID)
		if repoID != "" {
			sess["activeRepoId"], _ = json.Marshal(repoID)
		}
		encoded, mErr := json.Marshal(sess)
		if mErr != nil {
			return nil, mErr
		}
		return map[string]json.RawMessage{"workspaceSession": encoded}, nil
	})
	if err != nil {
		return nil, rpcError("runtime_error", err.Error())
	}
	return map[string]any{"activeWorktreeId": wtID}, nil
}

func (c catalog) worktreeSetArchived(ctx context.Context, rawParams json.RawMessage, archived bool) (any, *orcarpc.RPCError) {
	var p struct {
		Worktree string `json:"worktree"`
	}
	if json.Unmarshal(rawParams, &p) != nil || strings.TrimSpace(p.Worktree) == "" {
		return nil, rpcError("invalid_argument", "worktree selector is required")
	}
	patch, _ := json.Marshal(map[string]any{
		"worktree":   p.Worktree,
		"isArchived": archived,
	})
	return c.worktreeSetMeta(ctx, patch)
}

func (c catalog) worktreeSetMeta(ctx context.Context, rawParams json.RawMessage) (any, *orcarpc.RPCError) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(rawParams, &fields) != nil {
		return nil, rpcError("invalid_argument", "Invalid worktree.set parameters")
	}
	var wtSelector string
	_ = json.Unmarshal(fields["worktree"], &wtSelector)
	wtID := strings.TrimPrefix(strings.TrimSpace(wtSelector), "id:")
	if wtID == "" {
		return nil, rpcError("invalid_argument", "worktree is required")
	}

	return c.patchWorkspace(ctx, wtID, fields, false)
}

func (c catalog) patchWorkspace(ctx context.Context, wtID string, fields map[string]json.RawMessage, creation bool) (any, *orcarpc.RPCError) {
	change, rpcErr := c.workspaceParentChange(ctx, wtID, fields)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return c.patchWorkspaceAndParent(ctx, wtID, fields, creation, change)
}

func (c catalog) patchWorkspaceAndParent(ctx context.Context, wtID string, fields map[string]json.RawMessage, creation bool, change *workspaceParentChange) (any, *orcarpc.RPCError) {
	store := c.currentStore()
	if store == nil {
		return nil, rpcError("migration_required", "Complete profile migration before updating worktree metadata")
	}
	domains := []string{"worktreeMeta"}
	if change != nil {
		wtID = change.child
		domains = append(domains, "worktreeLineageById")
	}
	var mutationErr *orcarpc.RPCError
	_, err := store.MutateDomains(ctx, domains, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		metaMap := make(map[string]map[string]json.RawMessage)
		if len(cur["worktreeMeta"]) > 0 {
			if err := json.Unmarshal(cur["worktreeMeta"], &metaMap); err != nil {
				return nil, err
			}
			if metaMap == nil {
				metaMap = make(map[string]map[string]json.RawMessage)
			}
		}
		targetKey := wtID
		for k := range metaMap {
			if workspace.WorktreeIDsEqual(k, wtID) {
				targetKey = k
				break
			}
		}
		entry := metaMap[targetKey]
		if entry == nil {
			entry = map[string]json.RawMessage{
				"displayName": json.RawMessage(`""`),
				"comment":     json.RawMessage(`""`),
				"isArchived":  json.RawMessage(`false`),
				"isUnread":    json.RawMessage(`false`),
				"isPinned":    json.RawMessage(`false`),
				"sortOrder":   json.RawMessage(`0`),
			}
		}
		if creation {
			entry["creatorProvenance"] = fields["creatorProvenance"]
			delete(entry, "cliProvenance")
			if cli := fields["cliProvenance"]; cli != nil {
				entry["cliProvenance"] = cli
			}
		}
		if _, hasLinkedItems := fields["linkedItems"]; hasLinkedItems || fields["linkedItemsBase"] != nil || fields["linkedItemsSelectionChanged"] != nil {
			linkedItems, rpcErr := applyWorkspaceAttachmentMutation(entry, fields)
			if rpcErr != nil {
				mutationErr = rpcErr
				return nil, errors.New(rpcErr.Message)
			}
			entry["linkedItems"] = linkedItems
		}
		for _, allowed := range []string{"displayName", "comment", "isArchived", "isPinned", "isUnread", "workspaceStatus", "diffComments"} {
			if v, ok := fields[allowed]; ok {
				entry[allowed] = v
			}
		}
		// As in Orca: a typed name pins the label, so an automatic rename (first
		// agent message) never replaces it; clearing the name unpins it.
		if v, ok := fields["displayName"]; ok {
			var name string
			_ = json.Unmarshal(v, &name)
			entry["displayNameIsPinned"] = json.RawMessage(strconv.FormatBool(strings.TrimSpace(name) != ""))
		}
		if v, ok := fields["firstAgentMessageRenameError"]; ok && string(v) == "null" {
			entry["firstAgentMessageRenameError"] = v
		}
		updates := make(map[string]json.RawMessage, len(domains))
		if change != nil {
			mutationErr = change.apply(cur, entry, updates)
			if mutationErr != nil {
				return nil, mutationErr
			}
		}
		metaMap[targetKey] = entry
		encoded, mErr := json.Marshal(metaMap)
		if mErr != nil {
			return nil, mErr
		}
		updates["worktreeMeta"] = encoded
		return updates, nil
	})
	if err != nil {
		if mutationErr != nil {
			return nil, mutationErr
		}
		return nil, rpcError("runtime_error", err.Error())
	}
	if creation {
		return nil, nil
	}
	// Orca answers with the updated worktree; "ok" stays for older GOrca clients.
	out := map[string]any{"ok": true}
	if wt, rpcErr := c.resolveWorktree(ctx, wtID); rpcErr == nil {
		out["worktree"] = wt
	}
	return out, nil
}
