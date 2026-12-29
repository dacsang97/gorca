package orcadserver

// A bot's work: which worker serves which of its chats (bot_work in bots.db), and the pull request
// each one opened. worker-start from a bot's chat writes the row as starting before the dispatch
// exists, marks it running once the worker is saved, and closes it if the start fails; a row left
// starting by a crash is settled against orchestration state by the sweep. `orca bot work list`
// shows the live ones, `orca bot work forget` closes a chat's. A chat with live work hears about it
// at the start of each turn, so it sends follow-ups there instead of starting a second worker.
// Like items, bot_work writes are short transactions under itemsMu, taken alone.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	botWorkStartingGrace = time.Minute
	botWorkGHPerList     = 5
	// botWorkPRRecheck: a lookup that found no pull request is not asked again for this long.
	botWorkPRRecheck = 10 * time.Minute
	// Closed rows stay listed for botWorkShowClosed and are deleted after botWorkKeepClosed.
	botWorkShowClosed = 7 * 24 * time.Hour
	botWorkKeepClosed = 30 * 24 * time.Hour
)

var (
	// botPRURLText finds a PR link in a worker's report; botPRURLExact is what may be saved.
	botPRURLText  = regexp.MustCompile(`https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[0-9]+`)
	botPRURLExact = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull/[0-9]+$`)
	botBranchName = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
)

// setBotWorkStarting marks a worker start as in progress here, so the sweep never settles it.
func (s *runtimeServer) setBotWorkStarting(dispatchID string, on bool) {
	s.botWorkMu.Lock()
	defer s.botWorkMu.Unlock()
	if s.botWorkStarts == nil {
		s.botWorkStarts = map[string]bool{}
	}
	if on {
		s.botWorkStarts[dispatchID] = true
	} else {
		delete(s.botWorkStarts, dispatchID)
	}
}

func (s *runtimeServer) botWorkStartInProgress(dispatchID string) bool {
	s.botWorkMu.Lock()
	defer s.botWorkMu.Unlock()
	return s.botWorkStarts[dispatchID]
}

func (s *runtimeServer) recordBotWorkStarting(ctx context.Context, botID, chatID, dispatchID string) error {
	s.setBotWorkStarting(dispatchID, true)
	err := s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO bot_work(dispatch_id, bot_id, chat_id, status, created_at) VALUES(?,?,?,'starting',?)`,
			dispatchID, botID, chatID, time.Now().UnixMilli())
		return err
	})
	if err != nil {
		s.setBotWorkStarting(dispatchID, false)
	}
	return err
}

func (s *runtimeServer) markBotWorkRunning(ctx context.Context, dispatchID, taskID string) {
	defer s.setBotWorkStarting(dispatchID, false)
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE bot_work SET status = 'running', task_id = ? WHERE dispatch_id = ? AND status = 'starting'`, taskID, dispatchID)
		return err
	})
}

func (s *runtimeServer) closeBotWork(ctx context.Context, dispatchID, reason string) {
	defer s.setBotWorkStarting(dispatchID, false)
	if _, err := s.botItemsDB(); err != nil {
		return
	}
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE bot_work SET status = 'closed', closed_at = ?, close_reason = ? WHERE dispatch_id = ? AND closed_at IS NULL`,
			time.Now().UnixMilli(), reason, dispatchID)
		return err
	})
}

// reconcileBotWork, from the items sweep: a row a crash left starting becomes running when its
// dispatch exists, else closed (start_failed); a start still in progress here is left alone. A
// row whose worker finished is closed (finished, its PR kept), one whose worker left Orca's
// state too (gone). Rows closed long ago are deleted.
func (s *runtimeServer) reconcileBotWork(ctx context.Context) {
	db, err := s.botItemsDB()
	if err != nil || s.orchestration == nil {
		return
	}
	cutoff := time.Now().Add(-botWorkStartingGrace).UnixMilli()
	var starting []string
	if rows, err := db.QueryContext(ctx, `SELECT dispatch_id FROM bot_work WHERE status = 'starting' AND created_at < ?`, cutoff); err == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				starting = append(starting, id)
			}
		}
		_ = rows.Close()
	}
	h := s.orchestration
	for _, id := range starting {
		if s.botWorkStartInProgress(id) {
			continue
		}
		h.mu.Lock()
		w := h.workerLocked(id)
		taskID := ""
		if w != nil {
			taskID = w.TaskID
		}
		h.mu.Unlock()
		if w != nil {
			s.markBotWorkRunning(ctx, id, taskID)
		} else {
			s.closeBotWork(ctx, id, "start_failed")
		}
	}
	running, _ := s.queryBotWork(ctx, `status = 'running' AND closed_at IS NULL`)
	for _, r := range running {
		h.mu.Lock()
		w := h.workerLocked(r.DispatchID)
		status := ""
		if w != nil {
			status = w.Status
		}
		h.mu.Unlock()
		switch {
		case w == nil:
			s.closeBotWork(ctx, r.DispatchID, "gone")
		case !workerStillLive(status):
			// Its own report may name the PR; no gh here.
			none := 0
			s.botWorkPR(ctx, r, &none)
			s.closeBotWork(ctx, r.DispatchID, "finished")
		}
	}
	old := time.Now().Add(-botWorkKeepClosed).UnixMilli()
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM bot_work WHERE closed_at IS NOT NULL AND closed_at < ?`, old)
		return err
	})
}

type botWorkRow struct {
	DispatchID, BotID, ChatID, Status string
	TaskID, PRURL, CloseReason        sql.NullString
	PRCheckedAt, ClosedAt             sql.NullInt64
	CreatedAt                         int64
}

const botWorkColumns = `dispatch_id, bot_id, chat_id, status, task_id, pr_url, close_reason, pr_checked_at, closed_at, created_at`

func (s *runtimeServer) queryBotWork(ctx context.Context, where string, args ...any) ([]botWorkRow, error) {
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	return scanBotWorkRows(db.QueryContext(ctx, `SELECT `+botWorkColumns+` FROM bot_work WHERE `+where, args...))
}

func scanBotWorkRows(rows *sql.Rows, err error) ([]botWorkRow, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []botWorkRow
	for rows.Next() {
		var r botWorkRow
		if rows.Scan(&r.DispatchID, &r.BotID, &r.ChatID, &r.Status, &r.TaskID, &r.PRURL, &r.CloseReason, &r.PRCheckedAt, &r.ClosedAt, &r.CreatedAt) == nil {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// openBotWork is the live work of a bot or a chat (either may be empty).
func (s *runtimeServer) openBotWork(ctx context.Context, botID, chatID string) ([]botWorkRow, error) {
	where := `closed_at IS NULL`
	var args []any
	if botID != "" {
		where += ` AND bot_id = ?`
		args = append(args, botID)
	}
	if chatID != "" {
		where += ` AND chat_id = ?`
		args = append(args, chatID)
	}
	return s.queryBotWork(ctx, where+` ORDER BY created_at DESC LIMIT 200`, args...)
}

// botWorkListQuery: a bot's live work, then what closed in the last week; each half has its index.
const botWorkListQuery = `SELECT ` + botWorkColumns + ` FROM (
	SELECT * FROM (SELECT * FROM bot_work WHERE bot_id = ?1 AND closed_at IS NULL ORDER BY created_at DESC LIMIT 200)
	UNION ALL
	SELECT * FROM (SELECT * FROM bot_work WHERE bot_id = ?1 AND closed_at IS NOT NULL AND closed_at >= ?2 ORDER BY closed_at DESC LIMIT 50))
	ORDER BY closed_at IS NOT NULL, created_at DESC`

func (s *runtimeServer) listBotWork(ctx context.Context, botID string) ([]botWorkRow, error) {
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	return scanBotWorkRows(db.QueryContext(ctx, botWorkListQuery, botID, time.Now().Add(-botWorkShowClosed).UnixMilli()))
}

// botWorkPR finds the pull request a worker opened, and remembers it on the row: a link in the
// worker's own report (from its terminal, worker_done or status) on its workspace's repository,
// else the open (or since-closed) PR of its workspace's branch. No git runs: the branch and the
// repository are read from the workspace's git files, and gh runs from a neutral folder.
func (s *runtimeServer) botWorkPR(ctx context.Context, r botWorkRow, ghBudget *int) string {
	if r.PRURL.Valid && botPRURLExact.MatchString(r.PRURL.String) {
		return r.PRURL.String
	}
	h := s.orchestration
	if h == nil {
		return ""
	}
	var reported, worktreeID string
	var workerCreated int64
	h.mu.Lock()
	if w := h.workerLocked(r.DispatchID); w != nil {
		worktreeID, workerCreated = w.WorktreeID, w.CreatedAt
		from := map[string]bool{"dispatch:" + w.DispatchID: true}
		if w.TerminalHandle != "" {
			from[w.TerminalHandle] = true
		}
		for i := len(h.state.Messages) - 1; i >= 0; i-- {
			m := h.state.Messages[i]
			if m.DispatchID != r.DispatchID || !from[m.From] || (m.Type != "worker_done" && m.Type != "status") {
				continue
			}
			if link := botPRURLText.FindString(m.Body); link != "" {
				reported = link
				break
			}
		}
	}
	h.mu.Unlock()
	if worktreeID == "" {
		return ""
	}
	wt, rpcErr := s.catalog.resolveWorktree(ctx, worktreeID)
	if rpcErr != nil || wt.Path == "" {
		return ""
	}
	repoDir := ""
	for _, rp := range s.catalog.currentRepos() {
		if rp.ID == wt.RepoID {
			repoDir = rp.Path
		}
	}
	g := readWorkspaceGit(wt.Path, repoDir)
	repo, branch := g.repo, g.branch
	if repo == "" {
		return ""
	}
	// The default branch's PRs are anyone's, not this worker's.
	if branch == g.defaultBranch || branch == "main" || branch == "master" {
		branch = ""
	}
	found := ""
	if m := botPRURLExact.FindStringSubmatch(reported); m != nil && strings.EqualFold(m[1]+"/"+m[2], repo) {
		found = reported
	}
	now := time.Now().UnixMilli()
	asked := false
	if found == "" && branch != "" && *ghBudget > 0 &&
		(!r.PRCheckedAt.Valid || now-r.PRCheckedAt.Int64 >= botWorkPRRecheck.Milliseconds()) {
		*ghBudget--
		asked = true
		if url := botWorkBranchPR(ctx, s.ghNeutralDir(), repo, branch, workerCreated); botPRURLExact.MatchString(url) {
			found = url
		}
	}
	if found != "" || asked {
		_ = s.itemTx(ctx, func(tx *sql.Tx) error {
			if found != "" {
				_, err := tx.ExecContext(ctx, `UPDATE bot_work SET pr_url = ?, pr_checked_at = ? WHERE dispatch_id = ?`, found, now, r.DispatchID)
				return err
			}
			_, err := tx.ExecContext(ctx, `UPDATE bot_work SET pr_checked_at = ? WHERE dispatch_id = ?`, now, r.DispatchID)
			return err
		})
	}
	return found
}

// botWorkBranchPR is the PR of repo's branch made for this worker: opened after it started, still
// open or closed since. Tests replace it, or botWorkGH under it.
var botWorkBranchPR = func(ctx context.Context, neutralDir, repo, branch string, since int64) string {
	out, err := botWorkGH(ctx, neutralDir, "pr", "list", "--repo", repo, "--head", branch, "--state", "all",
		"--json", "url,state,createdAt,closedAt", "--limit", "5")
	if err != nil {
		return ""
	}
	var prs []struct {
		URL       string `json:"url"`
		State     string `json:"state"`
		CreatedAt string `json:"createdAt"`
		ClosedAt  string `json:"closedAt"`
	}
	if json.Unmarshal(out, &prs) != nil {
		return ""
	}
	for _, pr := range prs {
		if ghTime(pr.CreatedAt) < since {
			continue // older than the worker: someone else's
		}
		if strings.EqualFold(pr.State, "open") || ghTime(pr.ClosedAt) >= since {
			return pr.URL
		}
	}
	return ""
}

// botWorkGH runs gh, with a timeout, from dir: a folder of Orca's own, never a worker's workspace
// (whose git config a worker controls).
var botWorkGH = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if dir == "" {
		return nil, errors.New("no neutral folder for gh")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := ghCommand(ctx, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GIT_CONFIG_NOSYSTEM=1")
	return cmd.Output()
}

// ghNeutralDir is an empty folder of orcad's own (0700) that gh runs in.
func (s *runtimeServer) ghNeutralDir() string {
	if s.root == "" {
		return ""
	}
	dir := filepath.Join(s.root, "gh-neutral")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	return dir
}

// workspaceGit is what a workspace's git files say, read without running git: the checked-out
// branch, the default branch (origin/HEAD), and origin's GitHub owner/repo. Any of them is ""
// when it can't be read or is not safe to pass on.
type workspaceGit struct{ branch, defaultBranch, repo string }

// readWorkspaceGit reads dir's git files. A linked worktree's .git file must name a git dir inside
// dir or under repoDir/.git/worktrees, and its commondir must be dir/.git or repoDir/.git; every
// file read must be a regular file (never a link, FIFO or device), so a worker can't point Orca
// at something else or make it wait.
func readWorkspaceGit(dir, repoDir string) workspaceGit {
	var out workspaceGit
	dotGit := filepath.Join(dir, ".git")
	st, err := os.Lstat(dotGit)
	if err != nil {
		return out
	}
	gitDir := dotGit
	allowedCommon := []string{dotGit}
	if repoDir != "" {
		allowedCommon = append(allowedCommon, filepath.Join(repoDir, ".git"))
	}
	switch {
	case st.Mode().IsRegular():
		data, err := readSmallFile(dotGit)
		line := strings.TrimSpace(string(data))
		if err != nil || !strings.HasPrefix(line, "gitdir:") {
			return out
		}
		gitDir = strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(dir, gitDir)
		}
		gitDir = filepath.Clean(gitDir)
		okDir := pathWithin(dir, gitDir)
		if repoDir != "" && pathWithin(filepath.Join(repoDir, ".git", "worktrees"), gitDir) {
			okDir = true
		}
		if !okDir {
			return out
		}
	case !st.IsDir():
		return out
	}
	if data, err := readSmallFile(filepath.Join(gitDir, "HEAD")); err == nil {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "ref: refs/heads/"); ok && safeBranchName(ref) {
			out.branch = ref
		}
	}
	common := gitDir
	if data, err := readSmallFile(filepath.Join(gitDir, "commondir")); err == nil {
		c := strings.TrimSpace(string(data))
		if !filepath.IsAbs(c) {
			c = filepath.Join(gitDir, c)
		}
		common = filepath.Clean(c)
	}
	inAllowed := false
	for _, a := range allowedCommon {
		if filepath.Clean(a) == common || common == gitDir {
			inAllowed = true
		}
	}
	if !inAllowed {
		return out
	}
	if data, err := readSmallFile(filepath.Join(common, "refs", "remotes", "origin", "HEAD")); err == nil {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "ref: refs/remotes/origin/"); ok && safeBranchName(ref) {
			out.defaultBranch = ref
		}
	}
	if data, err := readSmallFile(filepath.Join(common, "config")); err == nil {
		out.repo = githubRepoOfRemote(gitConfigOriginURL(string(data)))
	}
	return out
}

// pathWithin: p is root or inside it (both cleaned, no links resolved).
func pathWithin(root, p string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func safeBranchName(b string) bool {
	return botBranchName.MatchString(b) && !strings.HasPrefix(b, "-") && !strings.Contains(b, "..")
}

// readSmallFile reads at most 64 KB of a regular file; anything else (a link, a FIFO) is refused
// without blocking.
func readSmallFile(path string) ([]byte, error) {
	f, err := openRegularNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 64<<10))
}

// gitConfigOriginURL is remote "origin"'s url in a git config file.
func gitConfigOriginURL(config string) string {
	in := false
	for _, line := range strings.Split(config, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			in = strings.EqualFold(strings.Join(strings.Fields(t), " "), `[remote "origin"]`)
			continue
		}
		if !in {
			continue
		}
		if k, v, ok := strings.Cut(t, "="); ok && strings.EqualFold(strings.TrimSpace(k), "url") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

var githubRemote = regexp.MustCompile(`^(?:https://github\.com/|ssh://git@github\.com/|git@github\.com:)([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

func githubRepoOfRemote(url string) string {
	m := githubRemote.FindStringSubmatch(url)
	if m == nil || strings.HasPrefix(m[1], "-") || strings.HasPrefix(m[2], "-") {
		return ""
	}
	return m[1] + "/" + m[2]
}

func (s *runtimeServer) botWorkView(ctx context.Context, r botWorkRow, ghBudget *int) map[string]any {
	workerStatus := "gone"
	var worktreeID, sessionID, terminalHandle, agent, title, server string
	var blocked bool
	if h := s.orchestration; h != nil {
		h.mu.Lock()
		if w := h.workerLocked(r.DispatchID); w != nil {
			workerStatus, worktreeID = w.Status, w.WorktreeID
			sessionID, terminalHandle, agent = w.WorkerSessionID, w.TerminalHandle, w.Agent
			title, blocked = workerTitleOf(w), w.Blocked
			if w.Remote != nil {
				server = w.Remote.ServerName
			}
		}
		h.mu.Unlock()
	}
	if workerStatus == "running" {
		if blocked {
			workerStatus = "needs-you"
		} else if s.chatWorkerIdle(sessionID) {
			workerStatus = "idle"
		}
	}
	v := map[string]any{
		"dispatchId": r.DispatchID, "chatId": r.ChatID, "status": r.Status, "workerStatus": workerStatus,
		"taskId": r.TaskID.String, "worktreeId": worktreeID, "createdAt": r.CreatedAt,
		"ageMs": time.Now().UnixMilli() - r.CreatedAt, "pr": nil,
	}
	if title != "" {
		v["title"] = title
	}
	if sessionID != "" {
		v["sessionId"] = sessionID
	}
	if terminalHandle != "" {
		v["terminal"] = terminalHandle
	}
	if agent != "" {
		v["agent"] = agent
	}
	if server != "" {
		v["server"] = server
	}
	if r.ClosedAt.Valid {
		v["closedAt"], v["closeReason"] = r.ClosedAt.Int64, r.CloseReason.String
	}
	if pr := s.botWorkPR(ctx, r, ghBudget); pr != "" {
		v["pr"] = pr
	}
	return v
}

// botsWorkList answers bots.work.list: from a bot's chat, that bot's own work only; the owner
// (no tool token) names any bot. Work closed in the last week is listed after the live.
func (s *runtimeServer) botsWorkList(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		CallerToolToken string `json:"callerToolToken"`
	}
	_ = json.Unmarshal(raw, &p)
	callerBot, _ := s.botOfCallerToken(p.CallerToolToken)
	if p.CallerToolToken != "" && callerBot == "" {
		return nil, botErr("forbidden", "This chat's token is not a bot's")
	}
	b, _, err := s.botTarget(ctx, raw)
	if err != nil {
		return nil, err
	}
	if callerBot != "" && botString(b, "id") != callerBot {
		return nil, botErr("forbidden", "A bot lists only its own work")
	}
	rows, err := s.listBotWork(ctx, botString(b, "id"))
	if err != nil {
		return nil, err
	}
	work := make([]any, 0, len(rows))
	// gh runs at most botWorkGHPerList times per call; the rest are found on a later list.
	budget := botWorkGHPerList
	for _, r := range rows {
		work = append(work, s.botWorkView(ctx, r, &budget))
	}
	return map[string]any{"bot": b["name"], "work": work}, nil
}

// botsWorkForget answers bots.work.forget from a bot's chat: that chat's live work is closed (its
// workers keep running; the chat just stops following them).
func (s *runtimeServer) botsWorkForget(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		CallerToolToken string `json:"callerToolToken"`
	}
	_ = json.Unmarshal(raw, &p)
	botID, sid := s.botOfCallerToken(p.CallerToolToken)
	if botID == "" {
		return nil, botErr("forbidden", "Run bot work forget from the bot's chat whose work it is")
	}
	var n int64
	err := s.itemTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE bot_work SET status = 'closed', closed_at = ?, close_reason = 'forgotten' WHERE chat_id = ? AND closed_at IS NULL`,
			time.Now().UnixMilli(), sid)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"forgotten": n}, nil
}

// chatHasLiveWorker reports whether chatID currently follows any starting or running worker.
func (s *runtimeServer) chatHasLiveWorker(ctx context.Context, chatID string) bool {
	rows, err := s.openBotWork(ctx, "", chatID)
	if err != nil || len(rows) == 0 {
		return false
	}
	for _, r := range rows {
		status := ""
		if h := s.orchestration; h != nil {
			h.mu.Lock()
			if w := h.workerLocked(r.DispatchID); w != nil {
				status = w.Status
			}
			h.mu.Unlock()
		}
		if status == "" && r.Status == "starting" {
			status = "starting"
		}
		if status != "" && workerStillLive(status) {
			return true
		}
	}
	return false
}

// botWorkNote tells a chat with live work where it is, at the start of its turn.
func (s *runtimeServer) botWorkNote(ctx context.Context, chatID string) string {
	rows, err := s.openBotWork(ctx, "", chatID)
	if err != nil || len(rows) == 0 {
		return ""
	}
	var parts []string
	for _, r := range rows {
		status, title, agent, wtID, server := "", "", "", "", ""
		if h := s.orchestration; h != nil {
			h.mu.Lock()
			if w := h.workerLocked(r.DispatchID); w != nil {
				status, title, agent, wtID = w.Status, firstNonempty(w.TaskID, w.DispatchID), w.Agent, w.WorktreeID
				if w.Remote != nil {
					server = w.Remote.ServerName
				}
			}
			h.mu.Unlock()
		}
		if status == "" && r.Status == "starting" {
			status = "starting"
		}
		// A finished or vanished worker takes no follow-ups; bot work list still shows it.
		if status == "" || !workerStillLive(status) {
			continue
		}
		wsLabel := ""
		if wtID != "" {
			if wt, rpcErr := s.catalog.resolveWorktree(ctx, wtID); rpcErr == nil && wt.Path != "" {
				wsLabel = filepath.Base(wt.Path)
			}
		}
		desc := fmt.Sprintf("dispatch:%s", sanitizeSingleLineNote(r.DispatchID, 48))
		meta := []string{sanitizeSingleLineNote(status, 24)}
		if title != "" && title != r.DispatchID && title != "task_"+r.DispatchID {
			meta = append(meta, fmt.Sprintf("task %q", sanitizeSingleLineNote(title, 48)))
		}
		if agent != "" {
			meta = append(meta, sanitizeSingleLineNote(agent, 24))
		}
		if wsLabel != "" {
			meta = append(meta, fmt.Sprintf("in %q", sanitizeSingleLineNote(wsLabel, 48)))
		}
		if server != "" {
			meta = append(meta, fmt.Sprintf("on server %q", sanitizeSingleLineNote(server, 48)))
		}
		desc += " (" + strings.Join(meta, ", ") + ")"
		parts = append(parts, desc)
	}
	if len(parts) == 0 {
		return ""
	}
	return s.botCLIText("[Orca: this chat's code work is with worker " + strings.Join(parts, ", ") + ". Send follow-ups on that work to it with `orca orchestration send --to dispatch:<id>`; don't start a second worker for the same work, and answer quick questions or small local notes yourself without messaging the worker. When the person says to forget it, run `orca bot work forget`.]")
}

// ---------- bot reply ----------

// botsReply answers bots.reply from a bot's chat: a message posted into that chat now, before the
// turn's final message. Places outside Orca (Slack, GitHub) come with their connectors.
func (s *runtimeServer) botsReply(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		CallerToolToken string `json:"callerToolToken"`
		Text            string `json:"text"`
		File            any    `json:"file"`
		Note            any    `json:"note"`
		React           string `json:"react"`
		CardFile        string `json:"cardFile"`
		Choice          any    `json:"choice"`
		LeaveThread     bool   `json:"leaveThread"`
	}
	_ = json.Unmarshal(raw, &p)
	botID, sid := s.botOfCallerToken(p.CallerToolToken)
	if botID == "" {
		return nil, botErr("forbidden", "bot reply runs from a bot's chat")
	}
	if len(stringList(p.Note)) > 0 || p.React != "" || p.CardFile != "" || len(stringList(p.Choice)) > 0 || p.LeaveThread {
		return nil, botErr("unsupported_here", "Line notes, reactions, cards, choices and leaving a thread need a connector (Slack, GitHub); in Orca, reply with --text and --file")
	}
	files, err := itemFiles(p.File)
	if err != nil {
		return nil, err
	}
	if len(files) > 0 {
		roots := s.botReplyRoots(ctx, botID)
		for _, f := range files {
			if !pathUnderAny(f, roots) {
				return nil, botErr("forbidden", "--file must be in your home or in a workspace of a worker you follow: "+f)
			}
		}
	}
	text := strings.TrimSpace(p.Text)
	if text == "" && len(files) == 0 {
		return nil, botErr("invalid_argument", "--text or --file is required")
	}
	if len(text) > itemTextMax {
		return nil, botErr("invalid_argument", "--text is too long")
	}
	var images []string
	for _, f := range files {
		text = strings.TrimSpace(text + "\n\nAttached: " + f)
		switch strings.ToLower(filepath.Ext(f)) {
		case ".png", ".jpg", ".jpeg", ".gif", ".webp":
			images = append(images, f)
		}
	}
	m := s.agentSessions
	u, _ := orcad.NewUUIDv4()
	m.mu.Lock()
	rec := m.sessions[sid]
	if rec == nil {
		m.mu.Unlock()
		return nil, botErr("not_found", "Chat not found")
	}
	item := &agentRenderItem{ID: "reply_" + u[:12], TurnID: rec.ActiveTurnID, Kind: "assistant", Text: text, Images: images, BotReply: true}
	rec.Items = append(rec.Items, item)
	rec.Sequence++
	rec.UpdatedAt = time.Now().UnixMilli()
	m.markDirtyLocked(sid, item.ID)
	m.publishLocked(sid)
	m.saveSessionLocked(rec)
	m.mu.Unlock()

	return map[string]any{"posted": true, "chatId": sid, "itemId": item.ID, "files": files}, nil
}

// botReplyRoots are the folders a bot may attach files from: its home, and the workspaces of
// workers its chats started (live, or closed within the week).
func (s *runtimeServer) botReplyRoots(ctx context.Context, botID string) []string {
	var roots []string
	if bots, err := s.readBots(ctx); err == nil {
		if _, b := findBot(bots, botID); b != nil {
			if root, err := s.botsRoot(); err == nil {
				if home, ok := botHomeFromWorkspace(s.catalog.currentStore().Workspace(), b, root); ok {
					roots = append(roots, home)
				}
			}
		}
	}
	rows, _ := s.listBotWork(ctx, botID)
	for _, r := range rows {
		wtID := ""
		if h := s.orchestration; h != nil {
			h.mu.Lock()
			if w := h.workerLocked(r.DispatchID); w != nil {
				wtID = w.WorktreeID
			}
			h.mu.Unlock()
		}
		if wtID == "" {
			continue
		}
		if wt, rpcErr := s.catalog.resolveWorktree(ctx, wtID); rpcErr == nil && wt.Path != "" {
			roots = append(roots, wt.Path)
		}
	}
	return roots
}

// pathUnderAny: p, with links resolved, is inside one of roots (also resolved).
func pathUnderAny(p string, roots []string) bool {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	for _, root := range roots {
		r, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		if rel, err := filepath.Rel(r, real); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}

// ---------- dispatch ----------

// botWorkMethods are built here. connector.reply is `bot reply`, as in Orca; the other connector
// actions need a connector and say so rather than pretending to work.
var botWorkMethods = map[string]bool{
	"bots.work.list": true, "bots.work.forget": true,
	"connector.reply": true, "connector.react": true, "connector.act": true, "connector.leaveThread": true,
}

func (s *runtimeServer) dispatchBotWork(ctx context.Context, method string, raw json.RawMessage) (any, *orcarpc.RPCError, bool) {
	var out any
	var err error
	switch method {
	case "bots.work.list":
		out, err = s.botsWorkList(ctx, raw)
	case "bots.work.forget":
		out, err = s.botsWorkForget(ctx, raw)
	case "connector.reply":
		out, err = s.botsReply(ctx, raw)
	case "connector.react", "connector.act", "connector.leaveThread":
		err = botErr("unsupported_here", "Reactions, card actions and leaving a thread need a connector (Slack, GitHub); none is connected here")
	default:
		return nil, nil, false
	}
	if err != nil {
		return nil, botsRPCError(err), true
	}
	return out, nil, true
}

// ---------- worktree ps ----------

// worktreeBots maps workspaces to the bot they are under: a bot's home, a workspace nested in it,
// or the workspace of a worker one of its chats started and still follows.
func (s *runtimeServer) worktreeBots(ctx context.Context) map[string]*orcarpc.WorktreeBot {
	out := map[string]*orcarpc.WorktreeBot{}
	if !s.botsEnabled(ctx) {
		return out
	}
	bots, err := s.readBots(ctx)
	if err != nil || len(bots) == 0 {
		return out
	}
	names := map[string]string{}
	for _, b := range bots {
		id := botString(b, "id")
		names[id] = botString(b, "name")
		if fw := botString(b, "folderWorkspaceId"); fw != "" {
			out["folder:"+fw] = &orcarpc.WorktreeBot{ID: id, Name: names[id]}
			out[fw] = out["folder:"+fw]
		}
	}
	if rows, err := s.openBotWork(ctx, "", ""); err == nil && s.orchestration != nil {
		for _, r := range rows {
			h := s.orchestration
			h.mu.Lock()
			w := h.workerLocked(r.DispatchID)
			wt := ""
			if w != nil {
				wt = w.WorktreeID
			}
			h.mu.Unlock()
			if wt != "" && names[r.BotID] != "" {
				out[wt] = &orcarpc.WorktreeBot{ID: r.BotID, Name: names[r.BotID]}
			}
		}
	}
	ws := s.catalog.currentWorkspace()
	for id, meta := range ws.WorktreeMeta {
		var payload struct {
			BotOwner *orcarpc.WorktreeBotOwner `json:"botOwner"`
		}
		if len(meta.Payload) > 0 && json.Unmarshal(meta.Payload, &payload) == nil && payload.BotOwner != nil && !payload.BotOwner.Released {
			if name := names[payload.BotOwner.BotID]; name != "" {
				out[id] = &orcarpc.WorktreeBot{ID: payload.BotOwner.BotID, Name: name}
			}
		}
	}
	return out
}

// worktreeBotOf is the bot of a workspace or, failing that, of the nearest workspace it is nested in.
func worktreeBotOf(bots map[string]*orcarpc.WorktreeBot, parentOf map[string]string, id string) *orcarpc.WorktreeBot {
	for depth := 0; id != "" && depth < 16; depth++ {
		if b := bots[id]; b != nil {
			cp := *b
			return &cp
		}
		id = parentOf[id]
	}
	return nil
}
