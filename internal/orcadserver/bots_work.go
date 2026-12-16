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
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	botWorkStartingGrace = time.Minute
	botWorkGHPerList     = 5
)

var botPRURLText = regexp.MustCompile(`https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[0-9]+`)

func (s *runtimeServer) recordBotWorkStarting(ctx context.Context, botID, chatID, dispatchID string) error {
	return s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO bot_work(dispatch_id, bot_id, chat_id, status, created_at) VALUES(?,?,?,'starting',?)`,
			dispatchID, botID, chatID, time.Now().UnixMilli())
		return err
	})
}

func (s *runtimeServer) markBotWorkRunning(ctx context.Context, dispatchID, taskID string) {
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE bot_work SET status = 'running', task_id = ? WHERE dispatch_id = ? AND status = 'starting'`, taskID, dispatchID)
		return err
	})
}

func (s *runtimeServer) closeBotWork(ctx context.Context, dispatchID, reason string) {
	if _, err := s.botItemsDB(); err != nil {
		return
	}
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE bot_work SET status = 'closed', closed_at = ?, close_reason = ? WHERE dispatch_id = ? AND closed_at IS NULL`,
			time.Now().UnixMilli(), reason, dispatchID)
		return err
	})
}

// reconcileBotWork settles rows a crash left starting: running when the dispatch exists, else closed.
func (s *runtimeServer) reconcileBotWork(ctx context.Context) {
	db, err := s.botItemsDB()
	if err != nil || s.orchestration == nil {
		return
	}
	cutoff := time.Now().Add(-botWorkStartingGrace).UnixMilli()
	rows, err := db.QueryContext(ctx, `SELECT dispatch_id FROM bot_work WHERE status = 'starting' AND created_at < ?`, cutoff)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()
	for _, id := range ids {
		h := s.orchestration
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
}

type botWorkRow struct {
	DispatchID, BotID, ChatID, Status string
	TaskID, PRURL                     sql.NullString
	CreatedAt                         int64
}

func (s *runtimeServer) openBotWork(ctx context.Context, botID, chatID string) ([]botWorkRow, error) {
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	q := `SELECT dispatch_id, bot_id, chat_id, status, task_id, pr_url, created_at FROM bot_work WHERE closed_at IS NULL`
	var args []any
	if botID != "" {
		q += ` AND bot_id = ?`
		args = append(args, botID)
	}
	if chatID != "" {
		q += ` AND chat_id = ?`
		args = append(args, chatID)
	}
	rows, err := db.QueryContext(ctx, q+` ORDER BY created_at DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []botWorkRow
	for rows.Next() {
		var r botWorkRow
		if rows.Scan(&r.DispatchID, &r.BotID, &r.ChatID, &r.Status, &r.TaskID, &r.PRURL, &r.CreatedAt) == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// botWorkPR finds the pull request a worker opened: the first PR link in its own reports, else
// the PR of its workspace's branch (gh), remembered on the row once found.
func (s *runtimeServer) botWorkPR(ctx context.Context, r botWorkRow, ghBudget *int) string {
	if r.PRURL.Valid && r.PRURL.String != "" {
		return r.PRURL.String
	}
	h := s.orchestration
	var found, branchDir string
	h.mu.Lock()
	for i := len(h.state.Messages) - 1; i >= 0 && found == ""; i-- {
		if m := h.state.Messages[i]; m.DispatchID == r.DispatchID {
			found = botPRURLText.FindString(m.Body)
		}
	}
	if w := h.workerLocked(r.DispatchID); w != nil && found == "" {
		branchDir = w.WorktreeID
	}
	h.mu.Unlock()
	if found == "" && branchDir != "" && *ghBudget > 0 {
		*ghBudget--
		if wt, rpcErr := s.catalog.resolveWorktree(ctx, branchDir); rpcErr == nil && wt.Path != "" {
			found = botWorkBranchPR(ctx, wt.Path)
		}
	}
	if found != "" {
		_ = s.itemTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE bot_work SET pr_url = ? WHERE dispatch_id = ?`, found, r.DispatchID)
			return err
		})
	}
	return found
}

// botWorkBranchPR is the PR of the branch checked out in dir; tests replace it.
var botWorkBranchPR = func(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := ghCommand(ctx, "pr", "view", "--json", "url", "--jq", ".url")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (s *runtimeServer) botWorkView(ctx context.Context, r botWorkRow, ghBudget *int) map[string]any {
	workerStatus := "gone"
	var worktreeID string
	if h := s.orchestration; h != nil {
		h.mu.Lock()
		if w := h.workerLocked(r.DispatchID); w != nil {
			workerStatus, worktreeID = w.Status, w.WorktreeID
		}
		h.mu.Unlock()
	}
	v := map[string]any{
		"dispatchId": r.DispatchID, "chatId": r.ChatID, "status": r.Status, "workerStatus": workerStatus,
		"taskId": r.TaskID.String, "worktreeId": worktreeID, "createdAt": r.CreatedAt,
		"ageMs": time.Now().UnixMilli() - r.CreatedAt, "pr": nil,
	}
	if pr := s.botWorkPR(ctx, r, ghBudget); pr != "" {
		v["pr"] = pr
	}
	return v
}

// botsWorkList answers bots.work.list: the calling bot's live work, or a named bot's for its owner.
func (s *runtimeServer) botsWorkList(ctx context.Context, raw json.RawMessage) (any, error) {
	b, _, err := s.botTarget(ctx, raw)
	if err != nil {
		return nil, err
	}
	rows, err := s.openBotWork(ctx, botString(b, "id"), "")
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

// botWorkNote tells a chat with live work where it is, at the start of its turn.
func (s *runtimeServer) botWorkNote(ctx context.Context, chatID string) string {
	rows, err := s.openBotWork(ctx, "", chatID)
	if err != nil || len(rows) == 0 {
		return ""
	}
	var parts []string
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
		// A finished or vanished worker takes no follow-ups; bot work list still shows it.
		if status == "" || !workerStillLive(status) {
			continue
		}
		parts = append(parts, fmt.Sprintf("dispatch:%s (%s)", r.DispatchID, status))
	}
	if len(parts) == 0 {
		return ""
	}
	return "[Orca: this chat's code work is with worker " + strings.Join(parts, ", ") + ". Send follow-ups on that work to it with `orca orchestration send --to dispatch:<id>`; don't start a second worker for the same work. When the person says to forget it, run `orca bot work forget`.]"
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
	text := strings.TrimSpace(p.Text)
	if text == "" && len(files) == 0 {
		return nil, botErr("invalid_argument", "--text or --file is required")
	}
	if len(text) > itemTextMax {
		return nil, botErr("invalid_argument", "--text is too long")
	}
	for _, f := range files {
		text = strings.TrimSpace(text + "\n\nAttached: " + f)
	}
	m := s.agentSessions
	u, _ := orcad.NewUUIDv4()
	m.mu.Lock()
	rec := m.sessions[sid]
	if rec == nil {
		m.mu.Unlock()
		return nil, botErr("not_found", "Chat not found")
	}
	item := &agentRenderItem{ID: "reply_" + u[:12], TurnID: rec.ActiveTurnID, Kind: "assistant", Role: "assistant", Text: text}
	rec.Items = append(rec.Items, item)
	rec.Sequence++
	rec.UpdatedAt = time.Now().UnixMilli()
	fence := rec.Fence
	cp := *item
	m.saveSessionLocked(rec)
	m.mu.Unlock()
	m.broadcastSessionEvent(sid, map[string]any{"type": "item", "sessionId": sid, "fence": fence, "item": &cp})
	return map[string]any{"posted": true, "chatId": sid, "itemId": cp.ID, "files": files}, nil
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
