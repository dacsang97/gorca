package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (s *runtimeServer) dispatchResourceManager(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	t := s.terminal
	if !t.hasLiveHost() {
		return nil, rpcError("runtime_error", "Local PTY host is not available")
	}
	t.mu.Lock()
	inventory, err := t.listSessions(ctx)
	if err != nil {
		t.mu.Unlock()
		return nil, ptyFailure(err)
	}
	if req.Method == "gorca.resources.snapshot" {
		rows := make([]orcarpc.ResourcePTY, 0, len(inventory.Sessions))
		for _, sess := range inventory.Sessions {
			if !sess.IsAlive {
				continue
			}
			row := orcarpc.ResourcePTY{ID: sess.SessionID, Incarnation: sess.IncarnationID, PID: sess.PID,
				Title: sess.LastTitle, Process: sess.ForegroundProcess, Cwd: sess.CWD}
			if rec, ok := t.liveRecord(sess); ok {
				row.Title, row.WorktreeID = rec.Title, rec.WorktreeID
				row.Orphan = resourceOrphan(sess, rec)
			}
			rows = append(rows, row)
		}
		t.mu.Unlock()
		mem := resourceMemory(ctx)
		for i := range rows {
			if rows[i].PID != nil {
				rows[i].RSSKiB = mem.tree(*rows[i].PID)
			}
		}
		return orcarpc.ResourceUsage{DaemonRSSKiB: mem.rss[uint32(os.Getpid())], PTYs: rows}, nil
	}

	var p orcarpc.EndResourcePTYs
	if json.Unmarshal(req.Params, &p) != nil || (!p.All && len(p.PTYs) == 0) {
		t.mu.Unlock()
		return nil, rpcError("invalid_argument", "Select terminal sessions to end")
	}
	selected := make(map[string]string, len(p.PTYs))
	for _, row := range p.PTYs {
		selected[row.ID] = row.Incarnation
	}
	var owned []orcarpc.TerminalInfo
	var failures error
	for _, sess := range inventory.Sessions {
		if !sess.IsAlive {
			continue
		}
		rec, known := t.liveRecord(sess)
		if !p.All {
			incarnation, selected := selected[sess.SessionID]
			if !selected || incarnation == "" || incarnation != sess.IncarnationID ||
				(p.OrphansOnly && (!known || !resourceOrphan(sess, rec))) {
				continue
			}
		}
		if known && rec.WorktreeID != "" && s.catalog.currentStore() != nil {
			owned = append(owned, rec)
			continue
		}
		if t.host == nil {
			failures = errors.Join(failures, errors.New("PTY host is not available"))
			break
		}
		if err := t.host.Kill(ctx, sess.SessionID); err != nil {
			failures = errors.Join(failures, fmt.Errorf("%s: %w", sess.SessionID, err))
		}
	}
	t.mu.Unlock()
	for _, rec := range owned {
		params, _ := json.Marshal(map[string]string{"terminal": rec.Handle})
		_, rpcErr := s.closeOwnedTerminal(ctx, nil, localrpc.Request{Params: params, Method: "terminal.close"})
		if rpcErr != nil && rpcErr.Code != "terminal_not_found" {
			failures = errors.Join(failures, errors.New(rpcErr.Message))
		}
	}
	if failures != nil {
		return nil, rpcError("runtime_error", failures.Error())
	}
	return struct{}{}, nil
}

// Standalone terminals have no workspace tab. Agent-owned PTYs may be
// intentionally detached; never offer them for bulk orphan cleanup.
func resourceOrphan(sess ptyhost.Session, rec orcarpc.TerminalInfo) bool {
	return rec.WorktreeID == "" && len(sess.AgentSessionOwners) == 0 && rec.LaunchAgent == "" && sess.IncarnationID != ""
}

// Only explicit archive state or reachability from the locally known default
// remote branch qualifies a checkout. Never infer that a branch is safe to
// remove from its age or from an unknown/failed Git check.
func (s *runtimeServer) dispatchResourceWorktrees(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	c := s.catalog
	if req.Method == "gorca.resources.removeWorktree" {
		var p struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.ID == "" {
			return nil, rpcError("invalid_argument", "Choose a worktree to remove")
		}
		wt, rpcErr := c.resolveWorktree(ctx, p.ID)
		if rpcErr != nil {
			return nil, rpcErr
		}
		repo, ok := c.findLocalRepo("id:" + wt.RepoID)
		if !ok || resourceWorktreeReason(ctx, repo, wt, nil) == "" {
			return nil, rpcError("invalid_argument", "This worktree is no longer eligible for cleanup")
		}
		if !s.terminal.hasLiveHost() {
			return nil, rpcError("runtime_error", "Cannot check for running terminals")
		}
		inventory, err := s.terminal.listSessions(ctx)
		if err != nil {
			return nil, ptyFailure(err)
		}
		for _, sess := range inventory.Sessions {
			if rec, ok := s.terminal.liveRecord(sess); ok && workspace.WorktreeIDsEqual(rec.WorktreeID, wt.ID) {
				return nil, rpcError("invalid_argument", "End this worktree's running terminals before removing it")
			}
		}
		return s.dispatch(ctx, nil, localrpc.Request{Method: "worktree.rm",
			Params: mustJSON(map[string]any{"worktree": orcarpc.WorktreeSelector(wt.ID), "force": false})})
	}

	list, rpcErr := c.listWorktrees(ctx, "", 0)
	if rpcErr != nil {
		return nil, rpcErr
	}
	repos := make(map[string]orcarpc.RepoInfo)
	for _, repo := range c.currentRepos() {
		if isLocalRepo(repo) && repo.Kind != "folder" {
			repos[repo.ID] = repo
		}
	}
	merged := make(map[string]map[string]bool)
	rows := make([]orcarpc.ResourceWorktree, 0)
	for _, wt := range list.Worktrees {
		if repo, ok := repos[wt.RepoID]; ok {
			if reason := resourceWorktreeReason(ctx, repo, wt, merged); reason != "" {
				rows = append(rows, orcarpc.ResourceWorktree{WorktreeInfo: wt, Reason: reason})
			}
		}
	}
	return rows, nil
}

func resourceWorktreeReason(ctx context.Context, repo orcarpc.RepoInfo, wt orcarpc.WorktreeInfo, merged map[string]map[string]bool) string {
	if repo.Kind == "folder" || wt.IsMainWorktree || wt.Active || strings.HasPrefix(wt.ID, "folder:") {
		return ""
	}
	if _, _, instance, ok := workspace.SplitWorktreeID(wt.ID); !ok || instance != "" {
		return ""
	}
	if wt.ArchivedFlag() {
		return "Archived"
	}
	if wt.Branch == "" {
		return ""
	}
	branches, ok := merged[repo.ID]
	if !ok {
		branches = make(map[string]bool)
		out, _, err := runGitCommand(ctx, repo.Path, 3*time.Second, "for-each-ref", "--merged=refs/remotes/origin/HEAD", "--format=%(refname)", "refs/heads")
		if err == nil {
			for ref := range strings.Lines(string(out)) {
				branches[strings.TrimSpace(ref)] = true
			}
		}
		if merged != nil {
			merged[repo.ID] = branches
		}
	}
	if branches["refs/heads/"+wt.Branch] {
		return "Merged"
	}
	return ""
}

type resourceProcessTable struct {
	rss      map[uint32]uint64
	children map[uint32][]uint32
}

func resourceMemory(ctx context.Context) resourceProcessTable {
	if runtime.GOOS == "windows" {
		return resourceProcessTable{}
	}
	data, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,ppid=,rss=").Output()
	if err != nil {
		return resourceProcessTable{}
	}
	return parseResourceMemory(string(data))
}

func parseResourceMemory(data string) resourceProcessTable {
	table := resourceProcessTable{rss: map[uint32]uint64{}, children: map[uint32][]uint32{}}
	for line := range strings.Lines(data) {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		pid, e1 := strconv.ParseUint(f[0], 10, 32)
		parent, e2 := strconv.ParseUint(f[1], 10, 32)
		rss, e3 := strconv.ParseUint(f[2], 10, 64)
		if e1 == nil && e2 == nil && e3 == nil && pid != 0 {
			table.rss[uint32(pid)] = rss
			if pid != parent {
				table.children[uint32(parent)] = append(table.children[uint32(parent)], uint32(pid))
			}
		}
	}
	return table
}

func (t resourceProcessTable) tree(pid uint32) uint64 {
	rss := t.rss[pid]
	for _, child := range t.children[pid] {
		rss += t.tree(child)
	}
	return rss
}
