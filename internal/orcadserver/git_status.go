package orcadserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const gitStatusLimit = 1000

var (
	errStatusLimit = errors.New("git status output limit")

	gitStatusSem  = make(chan struct{}, 4)
	gitGeneralSem = make(chan struct{}, 6)

	gitWatchGen atomic.Uint64

	gitStatusCacheMu sync.Mutex
	gitStatusCache   = make(map[string]cachedGitStatus)
)

type cachedGitStatus struct {
	status    workspaceGitStatus
	watchGen  uint64
	expiresAt time.Time
}

func bumpGitWatchGeneration() {
	gitWatchGen.Add(1)
}

func acquireGitSem(ctx context.Context, sem chan struct{}) bool {
	select {
	case sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

type workspaceGitStatus struct {
	orcarpc.GitStatusResult
	ConflictOperation string    `json:"conflictOperation"`
	IgnoredPaths      *[]string `json:"ignoredPaths,omitempty"`
	DidHitLimit       bool      `json:"didHitLimit,omitempty"`
	StatusLength      int       `json:"statusLength,omitempty"`
}

func (c catalog) dispatchGitStatus(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	var p struct {
		Worktree         string `json:"worktree"`
		IncludeIgnored   bool   `json:"includeIgnored"`
		IncludeLineStats *bool  `json:"includeLineStats"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Worktree == "" {
		return nil, rpcError("invalid_argument", "Invalid Git status arguments")
	}
	if p.IncludeLineStats != nil && *p.IncludeLineStats {
		return nil, rpcError("unsupported", "Git line statistics are unavailable")
	}
	w, rpcErr := c.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
	if rpcErr != nil {
		return nil, rpcErr
	}
	for _, r := range c.currentRepos() {
		if r.ID == w.RepoID && r.Kind == "folder" {
			return workspaceGitStatus{
				GitStatusResult: orcarpc.GitStatusResult{
					Entries:   []orcarpc.GitStatusEntry{},
					ReadError: "Workspace is not a Git worktree",
				},
				ConflictOperation: "unknown",
			}, nil
		}
	}
	return readWorkspaceGitStatus(ctx, w.Path, p.IncludeIgnored), nil
}

func readWorkspaceGitStatus(ctx context.Context, cwd string, includeIgnored bool) workspaceGitStatus {
	cacheKey := cwd + "\x00" + strconv.FormatBool(includeIgnored)
	curGen := gitWatchGen.Load()
	now := time.Now()
	gitStatusCacheMu.Lock()
	if entry, ok := gitStatusCache[cacheKey]; ok && entry.watchGen == curGen && now.Before(entry.expiresAt) {
		gitStatusCacheMu.Unlock()
		return entry.status
	}
	gitStatusCacheMu.Unlock()

	if !acquireGitSem(ctx, gitStatusSem) {
		status := workspaceGitStatus{ConflictOperation: "unknown"}
		status.Entries = []orcarpc.GitStatusEntry{}
		status.ReadError = "Unable to read Git status"
		return status
	}
	defer func() { <-gitStatusSem }()

	started := time.Now()
	status := workspaceGitStatus{ConflictOperation: "unknown"}
	status.Entries = []orcarpc.GitStatusEntry{}
	status.UpstreamStatus = &orcarpc.GitUpstreamStatus{}
	args := []string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "diff.autoRefreshIndex=false", "-C", cwd, "status", "--porcelain=v2", "-z", "--branch", "--untracked-files=all"}
	if includeIgnored {
		ignored := []string{}
		status.IgnoredPaths = &ignored
		args = append(args, "--ignored=matching")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status.ConflictOperation = activeGitOperation(ctx, cwd)
	cmd := exec.CommandContext(ctx, "git", args...)
	orcad.HideConsoleWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err == nil {
		err = status.readPorcelain(stdout)
		if err != nil {
			cancel()
		}
		waitErr := cmd.Wait()
		if errors.Is(err, errStatusLimit) {
			status.DidHitLimit = true
		} else if err == nil {
			err = waitErr
		}
	}
	if err != nil && !status.DidHitLimit {
		status.ReadError = "Unable to read Git status"
		status.UpstreamStatus = nil
	} else {
		dur := time.Since(started)
		ttl := 2 * time.Second
		if dur >= 500*time.Millisecond {
			ttl = min(60*time.Second, 5*dur)
		}
		gitStatusCacheMu.Lock()
		if len(gitStatusCache) > 64 {
			clear(gitStatusCache)
		}
		gitStatusCache[cacheKey] = cachedGitStatus{
			status:    status,
			watchGen:  curGen,
			expiresAt: time.Now().Add(ttl),
		}
		gitStatusCacheMu.Unlock()
	}
	return status
}

func (status *workspaceGitStatus) readPorcelain(r io.Reader) error {
	reader := bufio.NewReaderSize(r, 64<<10)
	const maxRecords = 2*gitStatusLimit + 16
	for range maxRecords {
		entry, err := reader.ReadSlice(0)
		if err != nil {
			if err == io.EOF && len(entry) == 0 {
				return nil
			}
			return err
		}
		row := string(entry[:len(entry)-1])
		if len(row) < 2 {
			return errors.New("invalid Git status record")
		}
		switch row[0] {
		case '#':
			status.readBranchHeader(row)
		case '?':
			status.Entries = append(status.Entries, orcarpc.GitStatusEntry{Path: row[2:], Area: "untracked", Status: "untracked"})
		case '!':
			if status.IgnoredPaths != nil {
				*status.IgnoredPaths = append(*status.IgnoredPaths, row[2:])
			}
		case '1', '2', 'u':
			fields := 9
			if row[0] == '2' {
				fields = 10
			} else if row[0] == 'u' {
				fields = 11
			}
			parts := strings.SplitN(row, " ", fields)
			if len(parts) != fields || len(parts[1]) != 2 {
				return errors.New("invalid tracked Git status record")
			}
			path, oldPath := parts[fields-1], ""
			if row[0] == '2' {
				old, err := reader.ReadSlice(0)
				if err != nil {
					return err
				}
				oldPath = string(old[:len(old)-1])
			}
			if row[0] == 'u' {
				if parts[3] == "160000" || parts[4] == "160000" || parts[5] == "160000" {
					continue
				}
				kind := conflicts[parts[1]]
				if kind == "" {
					return errors.New("invalid Git conflict status")
				}
				mark := "modified"
				if parts[6] == "000000" {
					mark = "deleted"
				}
				status.Entries = append(status.Entries, orcarpc.GitStatusEntry{Path: path, Area: "unstaged", Status: mark, ConflictKind: kind, ConflictStatus: "unresolved"})
			} else {
				for j, area := range []string{"staged", "unstaged"} {
					if word := gitStatusWord(parts[1][j]); word != "" {
						entry := orcarpc.GitStatusEntry{Path: path, Area: area, Status: word}
						if word == "copied" || word == "renamed" {
							entry.OldPath = oldPath
						}
						status.Entries = append(status.Entries, entry)
					}
				}
			}
		default:
			return errors.New("unknown Git status record")
		}
		if len(status.Entries) >= gitStatusLimit || (status.IgnoredPaths != nil && len(*status.IgnoredPaths) >= gitStatusLimit) {
			status.StatusLength = len(status.Entries)
			status.Entries = status.Entries[:min(len(status.Entries), gitStatusLimit)]
			return errStatusLimit
		}
	}
	return errors.New("unexpected number of Git status records")
}

func (status *workspaceGitStatus) readBranchHeader(row string) {
	key, value, ok := strings.Cut(strings.TrimPrefix(row, "# "), " ")
	if !ok {
		return
	}
	switch key {
	case "branch.oid":
		status.Head = value
	case "branch.head":
		if value != "" && value != "(detached)" {
			status.Branch = "refs/heads/" + value
		}
	case "branch.upstream":
		status.UpstreamStatus.HasUpstream = true
		status.UpstreamStatus.UpstreamName = value
	case "branch.ab":
		if ahead, behind, ok := strings.Cut(value, " "); ok {
			status.UpstreamStatus.Ahead, _ = strconv.Atoi(strings.TrimPrefix(ahead, "+"))
			status.UpstreamStatus.Behind, _ = strconv.Atoi(strings.TrimPrefix(behind, "-"))
		}
	}
}

// resolveGitDirPureGo resolves a worktree's .git directory without spawning a git subprocess.
func resolveGitDirPureGo(cwd string) string {
	dir := filepath.Clean(cwd)
	for i := 0; i < 16; i++ {
		dotGit := filepath.Join(dir, ".git")
		st, err := os.Stat(dotGit)
		if err == nil {
			if st.IsDir() {
				return dotGit
			}
			raw, rErr := os.ReadFile(dotGit)
			if rErr != nil {
				return ""
			}
			line := strings.TrimSpace(string(raw))
			if strings.HasPrefix(strings.ToLower(line), "gitdir:") {
				target := strings.TrimSpace(line[len("gitdir:"):])
				if !filepath.IsAbs(target) {
					target = filepath.Join(dir, target)
				}
				return filepath.Clean(target)
			}
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func activeGitOperation(_ context.Context, cwd string) string {
	dir := resolveGitDirPureGo(cwd)
	if dir == "" {
		return "unknown"
	}
	for _, marker := range [...]struct{ path, operation string }{
		{"MERGE_HEAD", "merge"},
		{"rebase-merge", "rebase"},
		{"rebase-apply", "rebase"},
		{"CHERRY_PICK_HEAD", "cherry-pick"},
	} {
		if _, err := os.Stat(filepath.Join(dir, marker.path)); err == nil {
			return marker.operation
		}
	}
	if gitSequencerOperation(dir) == "cherry-pick" {
		return "cherry-pick"
	}
	// Revert is projected to unknown for clients without capability negotiation.
	return "unknown"
}

func gitSequencerOperation(dir string) string {
	todo, err := os.Open(filepath.Join(dir, "sequencer", "todo"))
	if err != nil {
		return ""
	}
	defer todo.Close()
	lines := bufio.NewScanner(todo)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if line == "" {
			continue
		}
		end := strings.IndexAny(line, " \t")
		if end < 0 {
			break
		}
		switch line[:end] {
		case "pick", "p":
			return "cherry-pick"
		case "revert":
			return "revert"
		}
		break
	}
	return ""
}

func cherryPickStepUnapplied(ctx context.Context, cwd string) bool {
	dir := resolveGitDirPureGo(cwd)
	if dir == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, "CHERRY_PICK_HEAD")); !os.IsNotExist(err) {
		return false
	}
	if gitSequencerOperation(dir) != "cherry-pick" {
		return false
	}
	safety, err := os.ReadFile(filepath.Join(dir, "sequencer", "abort-safety"))
	if err != nil {
		return false
	}
	head, _, err := runGitCommand(ctx, cwd, 5*time.Second, "rev-parse", "--verify", "HEAD")
	return err == nil && strings.TrimSpace(string(safety)) == strings.TrimSpace(string(head))
}

var conflicts = map[string]string{"UU": "both_modified", "AA": "both_added", "DD": "both_deleted", "AU": "added_by_us", "UA": "added_by_them", "DU": "deleted_by_us", "UD": "deleted_by_them"}

func gitStatusWord(code byte) string {
	switch code {
	case 'A':
		return "added"
	case 'D':
		return "deleted"
	case 'M', 'T':
		return "modified"
	case 'R':
		return "renamed"
	case 'C':
		return "copied"
	default:
		return ""
	}
}
