package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		t.mu.Unlock()
		var params orcarpc.ResourceSnapshotParams
		if len(req.Params) != 0 && json.Unmarshal(req.Params, &params) != nil {
			return nil, rpcError("invalid_argument", "Invalid resource snapshot parameters")
		}
		return t.resourceSnapshot(ctx, inventory.Sessions, params), nil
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

func (s *runtimeServer) resourceDiagnostics(ctx context.Context) (any, *orcarpc.RPCError, bool) {
	inventory, err := s.terminal.listSessions(ctx)
	if err != nil {
		return nil, ptyFailure(err), true
	}
	usage := s.terminal.resourceSnapshot(ctx, inventory.Sessions, orcarpc.ResourceSnapshotParams{})
	type metric struct {
		CPU    *float64 `json:"cpu"`
		Memory uint64   `json:"memory"`
	}
	type session struct {
		metric
		ID    string  `json:"sessionId"`
		Title string  `json:"title"`
		Agent string  `json:"agent,omitempty"`
		PID   *uint32 `json:"pid"`
	}
	list, _ := s.catalog.listWorktrees(ctx, "", 0)
	worktrees := make(map[string]orcarpc.WorktreeInfo, len(list.Worktrees))
	for _, wt := range list.Worktrees {
		worktrees[wt.ID] = wt
	}
	groups := make(map[string][]session)
	for _, row := range usage.PTYs {
		groups[row.WorktreeID] = append(groups[row.WorktreeID], session{
			metric{row.CPUPercent, row.RSSKiB * 1024}, row.ID, row.Title, row.Agent, row.PID,
		})
	}
	rows := make([]map[string]any, 0, len(groups))
	for id, sessions := range groups {
		wt := worktrees[id]
		var cpu float64
		var mem uint64
		for _, pty := range sessions {
			if pty.CPU != nil {
				cpu += *pty.CPU
			}
			mem += pty.Memory
		}
		rows = append(rows, map[string]any{"worktreeId": id, "repoId": wt.RepoID, "worktreeName": wt.Label(), "repoName": wt.RepoName, "sessions": sessions, "cpu": cpu, "memory": mem})
	}
	var totalCPU float64
	var totalMem uint64
	app := make(map[string]any)
	for _, p := range usage.Processes {
		part := "other"
		if strings.HasPrefix(p.Title, "Orcad · PID ") {
			part = "main"
		}
		m, _ := app[part].(metric)
		m.Memory += p.RSSKiB * 1024
		if p.CPUPercent != nil {
			if m.CPU == nil {
				m.CPU = new(float64)
			}
			*m.CPU += *p.CPUPercent
		}
		app[part] = m
		if p.CPUPercent != nil {
			totalCPU += *p.CPUPercent
		}
		totalMem += p.RSSKiB * 1024
	}
	app["cpu"], app["memory"] = totalCPU, totalMem
	return map[string]any{"app": app, "host": map[string]uint64{"totalMemory": usage.TotalMemoryKiB * 1024}, "worktrees": rows}, nil, true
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
		return s.dispatch(ctx, nil, localrpc.Request{
			Method: "worktree.rm",
			Params: mustJSON(map[string]any{"worktree": orcarpc.WorktreeSelector(wt.ID), "force": false}),
		})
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
