package orcadserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// botWorkspaceCleanupSettingKey turns on deleting finished bot workspaces. It is GOrca's own and off
// until the owner chooses it: Orca's workspaceCleanupPolicy, copied with a profile, never starts it.
const botWorkspaceCleanupSettingKey = "gorcaBotWorkspaceCleanup"

const (
	botWorkspaceIdleDays     = 7
	botWorkspaceGrace        = time.Hour
	botWorkspaceCleanupDelay = 5 * time.Minute
	botWorkspaceCleanupEvery = time.Hour
	botWorkspaceTrigger      = "schedule"
)

// Why a finished bot workspace is deleted.
const (
	botWorkspaceLanded = "bot-workspace-landed"
	botWorkspaceIdle   = "bot-workspace-idle"
)

// botWorkspaceCleanupOn is false when the setting cannot be read.
func (s *runtimeServer) botWorkspaceCleanupOn(ctx context.Context) bool {
	store := s.catalog.currentStore()
	if store == nil {
		return false
	}
	raw, err := store.ReadRawDomain(ctx, "settings")
	if err != nil {
		return false
	}
	var settings map[string]json.RawMessage
	if json.Unmarshal(raw, &settings) != nil {
		return false
	}
	var on bool
	return json.Unmarshal(settings[botWorkspaceCleanupSettingKey], &on) == nil && on
}

// startBotWorkspaceCleanup deletes finished bot workspaces every hour while the owner has it on.
func (s *runtimeServer) startBotWorkspaceCleanup(ctx context.Context) {
	go func() {
		failed := map[string]bool{}
		wait := time.NewTimer(botWorkspaceCleanupDelay)
		defer wait.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wait.C:
			}
			if s.botWorkspaceCleanupOn(ctx) {
				s.cleanBotWorkspaces(ctx, failed)
			}
			wait.Reset(botWorkspaceCleanupEvery)
		}
	}()
}

// botWorkspaceWork is what the orchestration records say of one worktree.
type botWorkspaceWork struct {
	worktreeID string
	created    bool // a local worker made it
	held       bool // a worker still runs there, or was kept
	// resting: a chat worker ended its turn without reporting its work done, so only time tells.
	resting    bool
	updatedAt  int64
	dispatches []string
	sessions   map[string]bool
}

// botWorkspaceWork lists the worktrees local workers were given, by worktree.
func (s *runtimeServer) botWorkspaceWork() []*botWorkspaceWork {
	h := s.orchestration
	if h == nil {
		return nil
	}
	type openChat struct {
		work    *botWorkspaceWork
		session string
	}
	var open []openChat
	var out []*botWorkspaceWork
	h.mu.Lock()
	mail := h.pendingMailLocked(time.Now())
	for _, w := range h.state.Workers {
		if w.Remote != nil || w.WorktreeID == "" {
			continue
		}
		var work *botWorkspaceWork
		for _, have := range out {
			if workspace.WorktreeIDsEqual(have.worktreeID, w.WorktreeID) {
				work = have
				break
			}
		}
		if work == nil {
			work = &botWorkspaceWork{worktreeID: w.WorktreeID, sessions: map[string]bool{}}
			out = append(out, work)
		}
		work.created = work.created || w.CreatedWorktree
		switch {
		case w.KeepOpen || w.Retained:
			work.held = true
		case !workerStillLive(w.Status):
		case w.Status == "running" && !w.Blocked && w.WorkerSessionID != "" && len(mail[w.TerminalHandle]) == 0:
			open = append(open, openChat{work, w.WorkerSessionID})
		default:
			work.held = true
		}
		work.updatedAt = max(work.updatedAt, w.CreatedAt, w.UpdatedAt)
		work.dispatches = append(work.dispatches, w.DispatchID)
		if w.WorkerSessionID != "" {
			work.sessions[w.WorkerSessionID] = true
		}
	}
	h.mu.Unlock()
	for _, chat := range open {
		if s.sessionKnown(chat.session) && s.chatWorkerIdle(chat.session) {
			chat.work.resting = true
		} else {
			chat.work.held = true
		}
	}
	return out
}

func (s *runtimeServer) sessionKnown(id string) bool {
	m := s.agentSessions
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id] != nil
}

func (s *runtimeServer) botWorkspaceWorkOf(worktreeID string) *botWorkspaceWork {
	for _, work := range s.botWorkspaceWork() {
		if workspace.WorktreeIDsEqual(work.worktreeID, worktreeID) {
			return work
		}
	}
	return nil
}

// botWorkspaceState is one bot workspace as just read. keep, when set, is why it stays.
type botWorkspaceState struct {
	wt       orcarpc.WorktreeInfo
	repo     orcarpc.RepoInfo
	work     *botWorkspaceWork
	git      workspaceCleanupGitEvidence
	activity int64
	keep     string
}

// readBotWorkspace reads a worktree again and looks for anything that holds it. ok is false when it
// is not a workspace a bot's own worker made, which this cleanup never touches.
func (s *runtimeServer) readBotWorkspace(ctx context.Context, worktreeID string) (st botWorkspaceState, ok bool) {
	work := s.botWorkspaceWorkOf(worktreeID)
	if work == nil || !work.created {
		return st, false
	}
	st.work = work
	listed, rpcErr := s.catalog.worktreeList(ctx, nil)
	if rpcErr != nil {
		return st, false
	}
	rows := listed.(worktreeList)
	child := false
	for _, wt := range rows.Worktrees {
		if workspace.WorktreeIDsEqual(wt.ID, worktreeID) {
			st.wt, ok = wt, true
		}
		child = child || wt.ParentWorktreeID != "" && workspace.WorktreeIDsEqual(wt.ParentWorktreeID, worktreeID)
	}
	wt := st.wt
	if !ok || wt.BotOwner == nil || wt.BotOwner.How != "created" || wt.IsMainWorktree || strings.HasPrefix(wt.ID, "folder:") {
		return st, false
	}
	if ident := s.currentIdentity(); wt.BotOwner.InstallationID != "" && (ident == nil || ident.Descriptor.InstallationID != wt.BotOwner.InstallationID) {
		return st, false
	}
	if st.repo, ok = s.catalog.findLocalRepo("id:" + wt.RepoID); !ok || !isLocalRepo(st.repo) || st.repo.Kind == "folder" || workspace.PathsEqual(wt.Path, st.repo.Path) {
		return st, false
	}
	store := s.catalog.currentStore()
	if store == nil {
		return st, false
	}
	rules, rpcErr := workspaceCleanupStoredRules(ctx, store)
	if rpcErr != nil {
		return st, false
	}
	// The owner's switch stands in for the profile-wide rule; a project's own policy still counts.
	rules.BotWorkspaces.Enabled = true
	own, base, err := botWorkspaceRepoRules(ctx, store, st.repo.ID, rules)
	if err != nil {
		log.Printf("gorcad: bot workspace %s stays: %v", wt.ID, err)
		return st, false
	}
	rules = own
	if !rules.BotWorkspaces.Enabled {
		return st, false
	}

	st.keep = s.botWorkspaceHold(ctx, wt, work, child)
	if st.keep != "" {
		return st, true
	}
	st.git = readWorkspaceCleanupGitEvidence(ctx, st.repo, wt, base)
	branch, _, err := runGitCommand(ctx, wt.Path, 5*time.Second, "symbolic-ref", "--quiet", "--short", "HEAD")
	switch {
	case !st.git.Checked || st.git.Error != "":
		st.keep = "git-unknown"
	case !st.git.Clean:
		st.keep = "uncommitted-changes"
	case err != nil || strings.TrimSpace(string(branch)) != strings.TrimPrefix(wt.Branch, "refs/heads/"):
		// Without a branch, deleting the checkout could lose its commits.
		st.keep = "git-unknown"
	case rules.KeepWhen == "any-local-files":
		ignored, _, err := runGitCommand(ctx, wt.Path, 10*time.Second, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
		if err != nil {
			st.keep = "git-unknown"
		} else if len(ignored) > 0 {
			st.keep = "ignored-files"
		}
	}
	st.activity = max(workspaceCleanupActivityAt(wt, s.catalog.currentWorkspace()), work.updatedAt, st.git.LastCommitAt, s.lastSessionActivity(wt.ID))
	return st, true
}

// botWorkspaceRepoRules is a project's own cleanup policy over global, and its base branch. A policy
// that cannot be read is an error: it may be the one that says no.
func botWorkspaceRepoRules(ctx context.Context, store *profile.Store, repoID string, global workspaceCleanupRules) (rules workspaceCleanupRules, base string, err error) {
	raw, err := store.ReadRawDomain(ctx, "repos")
	if err != nil {
		return global, "", err
	}
	var repos []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &repos); err != nil {
		return global, "", err
	}
	policies, bases := workspaceCleanupRepoSettings(ctx, store, global)
	for _, entry := range repos {
		var id string
		if json.Unmarshal(entry["id"], &id) != nil || id != repoID {
			continue
		}
		_ = json.Unmarshal(entry["worktreeBaseRef"], &base)
		base = firstNonempty(strings.TrimSpace(base), bases[id])
		if own := policies[id]; own != nil {
			return *own, base, nil
		}
		if policy := entry["workspaceCleanupPolicy"]; len(policy) != 0 && string(policy) != "null" {
			return global, "", errors.New("its project's cleanup policy is not understood")
		}
		return global, base, nil
	}
	return global, "", errors.New("its project is not in the profile")
}

// botWorkspaceHold is what still uses a bot's workspace, git aside; "" when nothing does. What
// cannot be read holds it.
func (s *runtimeServer) botWorkspaceHold(ctx context.Context, wt orcarpc.WorktreeInfo, work *botWorkspaceWork, child bool) string {
	switch {
	case wt.IsPinned:
		return "pinned"
	case wt.Active:
		return "active-workspace"
	case s.terminal != nil:
		if asleep, err := s.terminal.hasSleepingWorkspace(wt.ID); asleep || err != nil {
			return "sleeping"
		}
	}
	switch {
	case work.held:
		return "bot-work-active"
	case child:
		return "child-workspaces"
	case strings.EqualFold(wt.PRState, "open"):
		return "open-pr"
	case s.sessionHoldsWorkspace(wt.ID, work.sessions):
		return "agent-running"
	case workspaceCleanupHasOpenFiles(wt.ID, s):
		return "unsaved-editor-changes"
	}
	autos, runs, err := loadAutomationSnapshotFromStore(ctx, s.catalog.currentStore())
	if err != nil {
		return "bot-storage-unverified"
	}
	for _, a := range autos {
		if a.Enabled && a.WorkspaceID != nil && workspace.WorktreeIDsEqual(*a.WorkspaceID, wt.ID) {
			return "automation"
		}
	}
	for _, r := range runs {
		if r.WorkspaceID != nil && workspace.WorktreeIDsEqual(*r.WorkspaceID, wt.ID) && (r.Status == "pending" || r.Status == "dispatching" || r.Status == "dispatched") {
			return "agent-running"
		}
	}
	open, err := s.botWorkOpen(ctx, work)
	if err != nil {
		return "bot-storage-unverified"
	}
	if open {
		return "bot-work-active"
	}
	return workspaceCleanupTerminalBlocker(ctx, s, wt)
}

// sessionHoldsWorkspace: a chat works in the worktree, or one that is not its workers' is open there.
func (s *runtimeServer) sessionHoldsWorkspace(worktreeID string, workers map[string]bool) bool {
	m := s.agentSessions
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, rec := range m.sessions {
		if rec.WorkspaceRemoved || !workspace.WorktreeIDsEqual(rec.WorktreeID, worktreeID) {
			continue
		}
		if sessionWorking(rec) || !workers[id] && !rec.TabClosed {
			return true
		}
	}
	return false
}

func (s *runtimeServer) lastSessionActivity(worktreeID string) (at int64) {
	m := s.agentSessions
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rec := range m.sessions {
		if workspace.WorktreeIDsEqual(rec.WorktreeID, worktreeID) {
			at = max(at, rec.UpdatedAt)
		}
	}
	return at
}

// botWorkOpen: one of the dispatches is still followed for its bot, or an open item links to it or
// to the pull request it made. A resting worker's own row stays open, and does not count.
func (s *runtimeServer) botWorkOpen(ctx context.Context, work *botWorkspaceWork) (bool, error) {
	db, err := s.botItemsDB()
	if err != nil {
		return false, err
	}
	for _, id := range work.dispatches {
		var open bool
		err := db.QueryRowContext(ctx, `SELECT
			EXISTS (SELECT 1 FROM bot_work WHERE dispatch_id = ?1 AND closed_at IS NULL AND NOT (?2 AND status = 'running')) OR
			EXISTS (SELECT 1 FROM item_links l JOIN items i ON i.uid = l.item_uid
				WHERE i.status NOT IN ('done','canceled') AND (l.kind = 'dispatch' AND l.ref IN (?1, 'dispatch:' || ?1)
					OR l.kind = 'pr' AND l.ref IN (SELECT pr_url FROM bot_work WHERE dispatch_id = ?1 AND pr_url IS NOT NULL)))`, id, work.resting).Scan(&open)
		if err != nil || open {
			return open, err
		}
	}
	return false, nil
}

// botWorkspaceReviews is what the hosts of a workspace's remotes say of its pull requests. known is
// false when some could be open that were not found out about.
type botWorkspaceReviews struct{ open, landed, known bool }

func (r *botWorkspaceReviews) add(head string, prs ...botWorkspacePR) {
	for _, pr := range prs {
		if strings.EqualFold(pr.State, "open") {
			r.open = true
		} else if pr.HeadRefOid != "" && pr.HeadRefOid == head {
			r.landed = true
		}
	}
}

type botWorkspacePR struct{ State, HeadRefOid string }

// readBotWorkspaceReviews asks GitHub for the pull requests of the workspace's branch, under every
// name it was pushed as, in the repositories of its remotes and in those they were forked from; and
// for the one its worker reported.
func (s *runtimeServer) readBotWorkspaceReviews(ctx context.Context, st botWorkspaceState, dispatches []string) (out botWorkspaceReviews) {
	remotes, _, err := runGitCommand(ctx, st.repo.Path, 5*time.Second, "remote")
	if err != nil {
		return out
	}
	names, _, err := runGitCommand(ctx, st.wt.Path, 5*time.Second, "for-each-ref", "--points-at", "HEAD", "--format=%(refname:lstrip=3)", "refs/remotes")
	if err != nil {
		return out
	}
	heads := []string{strings.TrimPrefix(st.wt.Branch, "refs/heads/")}
	for _, name := range strings.Fields(string(names)) {
		if name != "HEAD" && !slices.Contains(heads, name) {
			heads = append(heads, name)
		}
	}
	dir := s.ghNeutralDir()
	out.known = true
	var repos []string
	for _, remote := range strings.Fields(string(remotes)) {
		// get-url applies insteadOf, which the config file alone does not tell.
		url, _, err := runGitCommand(ctx, st.repo.Path, 5*time.Second, "remote", "get-url", "--", remote)
		repo := githubRepoOfRemote(strings.TrimSpace(string(url)))
		if err != nil || repo == "" {
			out.known = false // another host, or an address this cannot place
			continue
		}
		if !slices.Contains(repos, repo) {
			repos = append(repos, repo)
		}
	}
	for _, repo := range slices.Clone(repos) {
		raw, err := botWorkGH(ctx, dir, "repo", "view", repo, "--json", "parent")
		var view struct {
			Parent *struct {
				Name  string
				Owner struct{ Login string }
			}
		}
		if err != nil || json.Unmarshal(raw, &view) != nil {
			out.known = false
			continue
		}
		if up := view.Parent; up != nil {
			if parent := githubRepoOfRemote("https://github.com/" + up.Owner.Login + "/" + up.Name); parent == "" {
				out.known = false
			} else if !slices.Contains(repos, parent) {
				repos = append(repos, parent)
			}
		}
	}
	for _, repo := range repos {
		for _, head := range heads {
			raw, err := botWorkGH(ctx, dir, "pr", "list", "--repo", repo, "--head="+head, "--state", "all", "--json", "state,headRefOid", "--limit", "50")
			var prs []botWorkspacePR
			if err != nil || json.Unmarshal(raw, &prs) != nil {
				out.known = false
				continue
			}
			out.add(st.git.Head, prs...)
		}
	}
	db, err := s.botItemsDB()
	if err != nil {
		out.known = false
		return out
	}
	for _, id := range dispatches {
		var url string
		err := db.QueryRowContext(ctx, `SELECT pr_url FROM bot_work WHERE dispatch_id = ? AND pr_url IS NOT NULL`, id).Scan(&url)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		var pr botWorkspacePR
		if err != nil || !botPRURLExact.MatchString(url) {
			out.known = false
			continue
		}
		raw, err := botWorkGH(ctx, dir, "pr", "view", url, "--json", "state,headRefOid")
		if err != nil || json.Unmarshal(raw, &pr) != nil {
			out.known = false
			continue
		}
		out.add(st.git.Head, pr)
	}
	return out
}

// holdsAnotherCheckout finds a repository or worktree inside dir. Git leaves out of its status one in
// an ignored folder, whose own changes would go with the workspace.
func holdsAnotherCheckout(ctx context.Context, dir string) (bool, error) {
	found := false
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if entry.Name() != ".git" {
			return nil
		}
		if filepath.Dir(path) != filepath.Clean(dir) {
			found = true
			return filepath.SkipAll
		}
		if entry.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	return found, err
}

// evaluateBotWorkspace decides on one worktree. ok is false when it is not this cleanup's to judge.
func (s *runtimeServer) evaluateBotWorkspace(ctx context.Context, worktreeID string, now time.Time) (st botWorkspaceState, eval workspaceCleanupEvaluation, ok bool) {
	keep := func(cause string) workspaceCleanupEvaluation {
		return workspaceCleanupEvaluation{Action: "keep", Reason: "bot-workspace", Cause: cause}
	}
	st, ok = s.readBotWorkspace(ctx, worktreeID)
	if !ok {
		return st, eval, false
	}
	if st.keep != "" {
		return st, keep(st.keep), true
	}
	idle := now.Sub(time.UnixMilli(st.activity))
	if st.activity <= 0 || idle < botWorkspaceGrace {
		return st, keep("recently-active"), true
	}
	reviews := s.readBotWorkspaceReviews(ctx, st, st.work.dispatches)
	reason := ""
	switch {
	case reviews.open:
		return st, keep("open-pr"), true
	case !st.work.resting && (reviews.landed || st.git.Ahead == 0):
		reason = botWorkspaceLanded
	case !reviews.known && st.git.Ahead > 0:
		// Work not yet in the base branch may be under review where this cannot look.
		return st, keep("review-unknown"), true
	case idle >= botWorkspaceIdleDays*workspaceCleanupDay:
		reason = botWorkspaceIdle
	default:
		eval = keep("waiting")
		eval.Waiting = &workspaceCleanupWaiting{ElapsedDays: int(idle / workspaceCleanupDay), AfterDays: botWorkspaceIdleDays}
		return st, eval, true
	}
	if nested, err := holdsAnotherCheckout(ctx, st.wt.Path); nested || err != nil {
		return st, keep("nested-checkout"), true
	}
	// Asking GitHub takes seconds: work may have started there meanwhile.
	again, stillOurs := s.readBotWorkspace(ctx, worktreeID)
	if !stillOurs || again.keep != "" || again.work.resting != st.work.resting || again.git.Head != st.git.Head || again.wt.Branch != st.wt.Branch || again.wt.Path != st.wt.Path || again.activity != st.activity {
		return st, keep(firstNonempty(again.keep, "recently-active")), true
	}
	return st, workspaceCleanupEvaluation{Action: "delete", Reason: reason}, true
}

// cleanBotWorkspaces deletes the finished bot workspaces and keeps their branches. failed holds the
// ones that could not be deleted, which are not tried again. A pass that deletes nothing leaves no
// report, so the history is not filled with them.
func (s *runtimeServer) cleanBotWorkspaces(ctx context.Context, failed map[string]bool) workspaceCleanupRun {
	run := workspaceCleanupRun{ID: randomCleanupID(), Trigger: botWorkspaceTrigger, StartedAt: time.Now().UnixMilli(), Rows: []workspaceCleanupRunRow{}}
	store := s.catalog.currentStore()
	if store == nil {
		return run
	}
	found := s.botWorkspaceWork()
	sort.SliceStable(found, func(i, j int) bool { return len(found[i].worktreeID) > len(found[j].worktreeID) })
	for _, work := range found {
		// The owner may turn it off, or change profile, while a pass runs.
		if ctx.Err() != nil || s.catalog.currentStore() != store || !s.botWorkspaceCleanupOn(ctx) {
			break
		}
		if !work.created || failed[work.worktreeID] {
			continue
		}
		st, eval, ok := s.evaluateBotWorkspace(ctx, work.worktreeID, time.Now())
		if !ok {
			continue
		}
		branch := strings.TrimPrefix(st.wt.Branch, "refs/heads/")
		row := workspaceCleanupRunRow{
			workspaceCleanupRef: workspaceCleanupRef{
				WorktreeID: st.wt.ID, RepoID: st.repo.ID, RepoName: st.repo.Label(),
				DisplayName: st.wt.Label(), Branch: branch, Path: st.wt.Path, ExecutionHostID: st.wt.HostID,
			},
			Outcome: "kept", Reason: eval.Reason, KeepCause: eval.Cause, Waiting: eval.Waiting,
		}
		if eval.Action == "delete" {
			// Without force git itself refuses a checkout with changes, and the branch stays.
			_, rpcErr := s.dispatchLocal(ctx, localrpc.Request{Method: "worktree.rm", Params: mustJSON(map[string]any{"worktree": "id:" + st.wt.ID})})
			_, statErr := os.Lstat(st.wt.Path)
			if rpcErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
				failed[work.worktreeID] = true
				row.Outcome, row.Error = "failed", rpcErr.Message
				log.Printf("gorcad: bot workspace %s was not deleted: %s", st.wt.ID, rpcErr.Message)
			} else {
				row.Outcome, row.BranchKept = "removed", branch
			}
		}
		run.Rows = append(run.Rows, row)
	}
	run.FinishedAt = time.Now().UnixMilli()
	run.Counts, run.Rows = summarizeWorkspaceCleanupRows(run.Rows)
	if run.Counts.Removed+run.Counts.Failed > 0 {
		if err := persistWorkspaceCleanupRun(store, run); err != nil {
			log.Printf("gorcad: saving the bot workspace cleanup report: %v", err)
		}
	}
	return run
}
