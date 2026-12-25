package orcadserver

// Memory upkeep (P11). Orca keeps, per bot and outside its home (so the bot's own tools can't
// rewrite it), MEMORY.md as it last recorded it, and a history of every change. A line leaves
// MEMORY.md one way only: `orca bot memory forget --fact`, the owner's edit or undo, or the bot's
// Tidy-up. At each turn end the record is compared with the file under the bot's own lock (one at a
// time per home, so two chats ending together can't both restore or both drop a line): lines a
// chat added are recorded as its own; lines a chat dropped any other way are put back. When an item
// closes, a line goes to memory/journal/YYYY-MM.md.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	botMemoryHistoryMax  = 1000
	botMemoryHistoryDays = 90
	botMemoryFileMax     = 1 << 20
)

type botMemoryLine struct {
	Line  string  `json:"line"`
	After *string `json:"after"` // the line before it, as it stood; nil at the top
}

type botMemoryAuthor struct {
	Kind      string  `json:"kind"` // chat, kept, owner, bot, undo, tidy-up
	SessionID string  `json:"sessionId,omitempty"`
	Source    *string `json:"source,omitempty"`
	Of        string  `json:"of,omitempty"`
}

type botMemoryChange struct {
	Added   []botMemoryLine `json:"added"`
	Removed []botMemoryLine `json:"removed"`
}

type botMemoryRow struct {
	ID       string          `json:"id"`
	At       int64           `json:"at"`
	By       botMemoryAuthor `json:"by"`
	Change   botMemoryChange `json:"change"`
	Undoable bool            `json:"undoable"`
}

// botMemoryState is the per-bot lock: every read-compare-write of a bot's MEMORY.md and its
// record holds it.
type botMemoryState struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func (s *runtimeServer) botMemoryLock(botID string) *sync.Mutex {
	s.metaMu.Lock()
	if s.memoryState == nil {
		s.memoryState = &botMemoryState{locks: map[string]*sync.Mutex{}}
	}
	st := s.memoryState
	s.metaMu.Unlock()
	st.mu.Lock()
	defer st.mu.Unlock()
	l := st.locks[botID]
	if l == nil {
		l = &sync.Mutex{}
		st.locks[botID] = l
	}
	return l
}

// botMemoryDir is the active profile's folder for bots' memory records and histories.
func (s *runtimeServer) botMemoryDir() string {
	store := s.catalog.currentStore()
	if s.root == "" || store == nil || store.ActiveProfileID() == "" {
		return ""
	}
	return filepath.Join(s.root, "bot-memory", safeFileID(store.ActiveProfileID()))
}

var invalidBotFileIDChar = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func safeFileID(id string) string {
	return invalidBotFileIDChar.ReplaceAllString(id, "_")
}

// ---------- lines ----------

func memoryKey(line string) string { return strings.Join(strings.Fields(line), " ") }

func memoryLines(text string) []string {
	var out []string
	for l := range strings.SplitSeq(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, strings.TrimRight(l, " \t"))
		}
	}
	return out
}

func withAfter(lines []string, i int) botMemoryLine {
	l := botMemoryLine{Line: lines[i]}
	if i > 0 {
		prev := lines[i-1]
		l.After = &prev
	}
	return l
}

// memoryDiff is what changed from before to after, by line (spacing aside), counting repeats.
func memoryDiff(before, after []string) botMemoryChange {
	ch := botMemoryChange{Added: []botMemoryLine{}, Removed: []botMemoryLine{}}
	have := map[string]int{}
	for _, l := range after {
		have[memoryKey(l)]++
	}
	for i, l := range before {
		k := memoryKey(l)
		if have[k] > 0 {
			have[k]--
			continue
		}
		ch.Removed = append(ch.Removed, withAfter(before, i))
	}
	had := map[string]int{}
	for _, l := range before {
		had[memoryKey(l)]++
	}
	for i, l := range after {
		k := memoryKey(l)
		if had[k] > 0 {
			had[k]--
			continue
		}
		ch.Added = append(ch.Added, withAfter(after, i))
	}
	return ch
}

// putBack inserts lines into text, each after the line it followed where that line is still there,
// else at the end.
func putBack(lines []string, back []botMemoryLine) []string {
	out := append([]string(nil), lines...)
	for _, b := range back {
		at := len(out)
		if b.After == nil {
			at = 0
			if len(out) > 0 && strings.HasPrefix(out[0], "#") {
				at = 1 // under the file's title
			}
		} else {
			for i := len(out) - 1; i >= 0; i-- {
				if memoryKey(out[i]) == memoryKey(*b.After) {
					at = i + 1
					break
				}
			}
		}
		out = append(out[:at], append([]string{b.Line}, out[at:]...)...)
	}
	return out
}

// memorySecretLooking: a line that looks like it holds a secret (the bot import's patterns, plus
// webhook secrets): never kept in history, never moved by a tidy-up.
func memorySecretLooking(line string) bool {
	return botImportSecretText.MatchString(line) || strings.Contains(line, "whsec_")
}

// redacted is a change as history keeps it: a secret-looking line is never written there.
func redacted(ch botMemoryChange) (botMemoryChange, bool) {
	ok := true
	fix := func(ls []botMemoryLine) []botMemoryLine {
		out := make([]botMemoryLine, len(ls))
		for i, l := range ls {
			out[i] = l
			if memorySecretLooking(l.Line) {
				out[i].Line, ok = "[redacted: it looked like a secret]", false
			}
			if l.After != nil && memorySecretLooking(*l.After) {
				r := "[redacted]"
				out[i].After = &r
			}
		}
		return out
	}
	return botMemoryChange{Added: fix(ch.Added), Removed: fix(ch.Removed)}, ok
}

// ---------- the record and its history ----------

func (s *runtimeServer) memoryRecordPath(botID string) string {
	d := s.botMemoryDir()
	if d == "" {
		return ""
	}
	return filepath.Join(d, safeFileID(botID)+".memory.md")
}

// memoryRecord is MEMORY.md as Orca last recorded it; ok false when none is yet.
func (s *runtimeServer) memoryRecord(botID string) (string, bool) {
	p := s.memoryRecordPath(botID)
	if p == "" {
		return "", false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	return string(data), true
}

func (s *runtimeServer) saveMemoryRecord(botID, text string) error {
	p := s.memoryRecordPath(botID)
	if p == "" {
		return errors.New("no profile folder for bot memory")
	}
	return orcad.WritePrivateFileAtomic(p, []byte(text))
}

func (s *runtimeServer) memoryHistoryPath(botID string) string {
	d := s.botMemoryDir()
	if d == "" {
		return ""
	}
	return filepath.Join(d, safeFileID(botID)+".history.json")
}

func (s *runtimeServer) memoryHistory(botID string) []botMemoryRow {
	var rows []botMemoryRow
	if p := s.memoryHistoryPath(botID); p != "" {
		if data, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(data, &rows)
		}
	}
	return rows
}

// appendMemoryHistory records one change (none for an empty one); its row id, or "".
func (s *runtimeServer) appendMemoryHistory(botID string, by botMemoryAuthor, ch botMemoryChange) string {
	if len(ch.Added) == 0 && len(ch.Removed) == 0 {
		return ""
	}
	p := s.memoryHistoryPath(botID)
	if p == "" {
		return ""
	}
	kept, undoable := redacted(ch)
	u, _ := orcad.NewUUIDv4()
	row := botMemoryRow{ID: "mem_" + strings.ReplaceAll(u, "-", "")[:16], At: time.Now().UnixMilli(), By: by, Change: kept, Undoable: undoable}
	rows := append([]botMemoryRow{row}, s.memoryHistory(botID)...)
	cutoff := time.Now().Add(-botMemoryHistoryDays * 24 * time.Hour).UnixMilli()
	out := rows[:0]
	for _, r := range rows {
		if r.At >= cutoff && len(out) < botMemoryHistoryMax {
			out = append(out, r)
		}
	}
	data, _ := json.Marshal(out)
	if err := orcad.WritePrivateFileAtomic(p, data); err != nil {
		s.logDiag("bot_memory_history_failed", map[string]any{"botId": botID, "error": err.Error()})
		return ""
	}
	return row.ID
}

// botHomeOf is a bot's home folder.
func (s *runtimeServer) botHomeOf(ctx context.Context, botID string) (string, string, botRecord, error) {
	root, err := s.botsRoot()
	if err != nil {
		return "", "", nil, err
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return "", "", nil, err
	}
	_, b := findBot(bots, botID)
	if b == nil {
		return "", "", nil, botErr("not_found", "Bot not found")
	}
	store := s.catalog.currentStore()
	if store == nil {
		return "", "", nil, errBotsStoreUnavailable
	}
	home, ok := botHomeFromWorkspace(store.Workspace(), b, root)
	if !ok {
		return "", "", nil, botErr("bot_home_missing", "This bot's home folder is gone")
	}
	return root, home, b, nil
}

// editBotMemory runs one change to a bot's MEMORY.md under its lock: edit gets the file's lines
// and returns the new ones (nil: no change). The record follows the file; history gets the row.
func (s *runtimeServer) editBotMemory(ctx context.Context, botID string, by botMemoryAuthor, edit func(lines []string) ([]string, error)) (botMemoryChange, string, error) {
	root, home, _, err := s.botHomeOf(ctx, botID)
	if err != nil {
		return botMemoryChange{}, "", err
	}
	l := s.botMemoryLock(botID)
	l.Lock()
	defer l.Unlock()
	data, err := readHomeFile(root, home, "MEMORY.md", botMemoryFileMax)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return botMemoryChange{}, "", err
	}
	before := memoryLines(string(data))
	after, err := edit(before)
	if err != nil || after == nil {
		return botMemoryChange{}, "", err
	}
	text := strings.Join(after, "\n") + "\n"
	if err := writeHomeFile(root, home, "MEMORY.md", []byte(text), false); err != nil {
		return botMemoryChange{}, "", err
	}
	if err := s.saveMemoryRecord(botID, text); err != nil {
		return botMemoryChange{}, "", err
	}
	ch := memoryDiff(before, after)
	return ch, s.appendMemoryHistory(botID, by, ch), nil
}

// reconcileBotMemory runs at a bot chat's turn end: lines the chat added are recorded as its
// own; lines it dropped (any way but forget) are put back.
func (s *runtimeServer) reconcileBotMemory(ctx context.Context, botID, sessionID string) {
	root, home, _, err := s.botHomeOf(ctx, botID)
	if err != nil {
		return
	}
	l := s.botMemoryLock(botID)
	l.Lock()
	defer l.Unlock()
	data, err := readHomeFile(root, home, "MEMORY.md", botMemoryFileMax)
	if err != nil {
		return
	}
	cur := memoryLines(string(data))
	recorded, known := s.memoryRecord(botID)
	if !known {
		_ = s.saveMemoryRecord(botID, string(data)) // first sight: the file as it is
		return
	}
	ch := memoryDiff(memoryLines(recorded), cur)
	if len(ch.Added) == 0 && len(ch.Removed) == 0 {
		return
	}
	final := cur
	if len(ch.Removed) > 0 {
		final = putBack(cur, ch.Removed)
		if err := writeHomeFile(root, home, "MEMORY.md", []byte(strings.Join(final, "\n")+"\n"), false); err != nil {
			s.logDiag("bot_memory_restore_failed", map[string]any{"botId": botID, "error": err.Error()})
			return
		}
		s.appendMemoryHistory(botID, botMemoryAuthor{Kind: "kept", SessionID: sessionID}, botMemoryChange{Added: ch.Removed, Removed: []botMemoryLine{}})
	}
	if len(ch.Added) > 0 {
		s.appendMemoryHistory(botID, botMemoryAuthor{Kind: "chat", SessionID: sessionID}, botMemoryChange{Added: ch.Added, Removed: []botMemoryLine{}})
	}
	_ = s.saveMemoryRecord(botID, strings.Join(final, "\n")+"\n")
}

// ---------- RPC ----------

type botMemoryParams struct {
	BotID           string `json:"botId"`
	Bot             string `json:"bot"`
	Fact            string `json:"fact"`
	Text            string `json:"text"`
	Content         string `json:"content"`
	ID              string `json:"id"`
	RowID           string `json:"rowId"`
	CallerToolToken string `json:"callerToolToken"`
}

// memoryMatches are the lines a fact names: those containing its words (spacing and case aside).
func memoryMatches(lines []string, fact string) []int {
	want := strings.ToLower(memoryKey(fact))
	var out []int
	for i, l := range lines {
		if want != "" && strings.Contains(strings.ToLower(memoryKey(l)), want) {
			out = append(out, i)
		}
	}
	return out
}

// memoryCaller is who changes a bot's memory: its own chat (by token), or the owner.
func (s *runtimeServer) memoryCaller(ctx context.Context, raw json.RawMessage, p botMemoryParams, ownerOnly bool) (string, botMemoryAuthor, error) {
	if strings.TrimSpace(p.CallerToolToken) != "" && !ownerOnly {
		botID, sid := s.botOfCallerToken(p.CallerToolToken)
		if botID == "" {
			return "", botMemoryAuthor{}, botErr("forbidden", "This chat's tool token is not a bot chat's")
		}
		if want := firstNonempty(p.BotID, p.Bot); want != "" && want != botID {
			if b, _ := s.resolveAutomationBot(ctx, want); b == nil || botString(b, "id") != botID {
				return "", botMemoryAuthor{}, botErr("forbidden", "A bot changes only its own memory")
			}
		}
		return botID, botMemoryAuthor{Kind: "bot", SessionID: sid}, nil
	}
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return "", botMemoryAuthor{}, err
	}
	b, bErr := s.resolveAutomationBot(ctx, firstNonempty(p.BotID, p.Bot))
	if bErr != nil {
		return "", botMemoryAuthor{}, botErr(bErr.Code, bErr.Message)
	}
	return botString(b, "id"), botMemoryAuthor{Kind: "owner"}, nil
}

func (s *runtimeServer) botsMemoryForget(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botMemoryParams
	_ = json.Unmarshal(raw, &p)
	botID, by, err := s.memoryCaller(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Fact) == "" {
		return nil, botErr("invalid_argument", "Missing fact")
	}
	var gone string
	_, rowID, err := s.editBotMemory(ctx, botID, by, func(lines []string) ([]string, error) {
		m := memoryMatches(lines, p.Fact)
		switch {
		case len(m) == 0:
			return nil, botErr("not_found", "No line of MEMORY.md holds those words")
		case len(m) > 1:
			return nil, botErr("ambiguous", fmt.Sprintf("%d lines of MEMORY.md hold those words; give more of the one to forget", len(m)))
		}
		gone = lines[m[0]]
		if by.Kind == "bot" && tidyUpKeep(gone) {
			// The owner's line (their standing words, undated, a heading): theirs to take out.
			return nil, botErr("owners_line", "This is your owner's line; ask them to change it")
		}
		return append(append([]string(nil), lines[:m[0]]...), lines[m[0]+1:]...), nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"forgot": gone, "rowId": rowID}, nil
}

// botsMemoryEdit is the owner's: a new fact, or one reworded.
func (s *runtimeServer) botsMemoryEdit(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botMemoryParams
	_ = json.Unmarshal(raw, &p)
	botID, by, err := s.memoryCaller(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	text := memoryKey(p.Text)
	if text == "" || len(text) > 2000 {
		return nil, botErr("invalid_argument", "A memory line is one line of at most 2,000 characters")
	}
	if !strings.HasPrefix(text, "- ") {
		text = "- " + time.Now().Format("2006-01-02") + ": " + text
	}
	ch, rowID, err := s.editBotMemory(ctx, botID, by, func(lines []string) ([]string, error) {
		if strings.TrimSpace(p.Fact) == "" {
			return append(lines, text), nil
		}
		m := memoryMatches(lines, p.Fact)
		if len(m) != 1 {
			return nil, botErr("not_found", "Name exactly one line of MEMORY.md to reword")
		}
		out := append([]string(nil), lines...)
		out[m[0]] = text
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"change": ch, "rowId": rowID}, nil
}

func (s *runtimeServer) botsMemoryHistory(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botMemoryParams
	_ = json.Unmarshal(raw, &p)
	botID, _, err := s.memoryCaller(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	rows := s.memoryHistory(botID)
	if rows == nil {
		rows = []botMemoryRow{}
	}
	return map[string]any{"rows": rows}, nil
}

// saveOwnerBotMemoryText atomically writes a bot's full MEMORY.md content as saved by the owner,
// preserving headings, blank lines, and existing dates verbatim while updating the shadow record
// and appending a single owner history row.
func (s *runtimeServer) saveOwnerBotMemoryText(ctx context.Context, botID, content string, writeToHome bool) (botMemoryChange, string, error) {
	if len(content) > botMemoryFileMax {
		return botMemoryChange{}, "", botErr("invalid_argument", "MEMORY.md exceeds the 1 MiB limit")
	}
	root, home, _, err := s.botHomeOf(ctx, botID)
	if err != nil {
		return botMemoryChange{}, "", err
	}
	l := s.botMemoryLock(botID)
	l.Lock()
	defer l.Unlock()

	var before []string
	if recorded, known := s.memoryRecord(botID); known {
		before = memoryLines(recorded)
	} else if data, rErr := readHomeFile(root, home, "MEMORY.md", botMemoryFileMax); rErr == nil {
		before = memoryLines(string(data))
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if strings.TrimSpace(normalized) != "" && !strings.HasSuffix(normalized, "\n") {
		normalized += "\n"
	}
	if writeToHome {
		if err := writeHomeFile(root, home, "MEMORY.md", []byte(normalized), false); err != nil {
			return botMemoryChange{}, "", err
		}
	}
	if err := s.saveMemoryRecord(botID, normalized); err != nil {
		return botMemoryChange{}, "", err
	}
	ch := memoryDiff(before, memoryLines(normalized))
	return ch, s.appendMemoryHistory(botID, botMemoryAuthor{Kind: "owner"}, ch), nil
}

// botsMemorySave is the owner's atomic full-file save for MEMORY.md.
func (s *runtimeServer) botsMemorySave(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botMemoryParams
	_ = json.Unmarshal(raw, &p)
	botID, _, err := s.memoryCaller(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	ch, rowID, err := s.saveOwnerBotMemoryText(ctx, botID, p.Content, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "change": ch, "rowId": rowID}, nil
}

// resolveBotMemoryFileWrite checks whether a files.write / files.writeIfUnchanged request targets
// <botHome>/MEMORY.md (case-insensitively, covering macOS APFS / Windows NTFS) and returns the
// matching bot ID plus parsed content when it does.
func (s *runtimeServer) resolveBotMemoryFileWrite(ctx context.Context, method string, params json.RawMessage) (string, string, bool) {
	if method != "files.write" && method != "files.writeIfUnchanged" {
		return "", "", false
	}
	var p struct {
		Worktree     string `json:"worktree"`
		RelativePath string `json:"relativePath"`
		Content      string `json:"content"`
	}
	if json.Unmarshal(params, &p) != nil || !strings.EqualFold(filepath.ToSlash(p.RelativePath), "MEMORY.md") || p.Worktree == "" {
		return "", "", false
	}
	tree, rpcErr := s.catalog.resolveWorktree(ctx, strings.TrimPrefix(p.Worktree, "id:"))
	if rpcErr != nil {
		return "", "", false
	}
	root, err := s.botsRoot()
	if err != nil {
		return "", "", false
	}
	store := s.catalog.currentStore()
	if store == nil {
		return "", "", false
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return "", "", false
	}
	cleanTree := filepath.Clean(tree.Path)
	for _, b := range bots {
		if home, ok := botHomeFromWorkspace(store.Workspace(), b, root); ok && filepath.Clean(home) == cleanTree {
			return botString(b, "id"), p.Content, true
		}
	}
	return "", "", false
}

// authorizeBotFileWrite enforces owner-only access and the 1 MiB MEMORY.md size bound before
// files.write or files.writeIfUnchanged touches a registered bot's MEMORY.md on disk.
func (s *runtimeServer) authorizeBotFileWrite(ctx context.Context, method string, params json.RawMessage) *orcarpc.RPCError {
	_, content, hit := s.resolveBotMemoryFileWrite(ctx, method, params)
	if !hit {
		return nil
	}
	if _, err := s.itemOwnerCall(ctx, params); err != nil {
		return botsRPCError(err)
	}
	if len(content) > botMemoryFileMax {
		return botsRPCError(botErr("invalid_argument", "MEMORY.md exceeds the 1 MiB limit"))
	}
	return nil
}

// syncOwnerMemoryFileWrite keeps a bot's shadow memory record in sync when the owner saves
// <botHome>/MEMORY.md directly via files.write or files.writeIfUnchanged in the Explorer editor.
func (s *runtimeServer) syncOwnerMemoryFileWrite(ctx context.Context, method string, params json.RawMessage, out any) *orcarpc.RPCError {
	res, ok := out.(map[string]any)
	if !ok {
		return nil
	}
	if written, _ := res["written"].(bool); !written {
		return nil
	}
	botID, content, hit := s.resolveBotMemoryFileWrite(ctx, method, params)
	if !hit {
		return nil
	}
	if _, _, err := s.saveOwnerBotMemoryText(ctx, botID, content, false); err != nil {
		return botsRPCError(err)
	}
	return nil
}

// undoMemoryRow puts back what a history row removed and takes out what it added.
func (s *runtimeServer) undoMemoryRow(ctx context.Context, botID, rowID string) (string, error) {
	var row *botMemoryRow
	undone := false
	for _, r := range s.memoryHistory(botID) {
		if r.ID == rowID {
			rr := r
			row = &rr
		}
		if r.By.Kind == "undo" && r.By.Of == rowID {
			undone = true
		}
	}
	switch {
	case row == nil:
		return "", botErr("not_found", "No such memory change")
	case undone:
		return "", botErr("already_undone", "That change was already undone")
	case !row.Undoable:
		return "", botErr("not_undoable", "That change held something secret-looking, so its words were not kept and it can't be undone")
	}
	_, id, err := s.editBotMemory(ctx, botID, botMemoryAuthor{Kind: "undo", Of: rowID}, func(lines []string) ([]string, error) {
		out := append([]string(nil), lines...)
		for _, a := range row.Change.Added {
			for i := len(out) - 1; i >= 0; i-- {
				if memoryKey(out[i]) == memoryKey(a.Line) {
					out = append(out[:i], out[i+1:]...)
					break
				}
			}
		}
		return putBack(out, row.Change.Removed), nil
	})
	return id, err
}

func (s *runtimeServer) botsMemoryUndo(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botMemoryParams
	_ = json.Unmarshal(raw, &p)
	botID, _, err := s.memoryCaller(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	rowID := firstNonempty(p.ID, p.RowID)
	id, err := s.undoMemoryRow(ctx, botID, rowID)
	if err != nil {
		return nil, err
	}
	s.takeOutFiled(ctx, botID, rowID) // a tidy-up's: the blocks it filed go too
	return map[string]any{"rowId": id}, nil
}

// ---------- the journal ----------

// journalItemClosed adds the closed item's line to the bot's memory/journal/YYYY-MM.md.
func (s *runtimeServer) journalItemClosed(ctx context.Context, uid string) {
	db, err := s.botItemsDB()
	if err != nil {
		return
	}
	var botID, title, status string
	var number int
	var note *string
	if db.QueryRowContext(ctx, `SELECT owner_bot_id, number, title, status, close_note FROM items WHERE uid = ?`, uid).Scan(&botID, &number, &title, &status, &note) != nil {
		return
	}
	if status != "done" && status != "canceled" {
		return
	}
	root, home, _, err := s.botHomeOf(ctx, botID)
	if err != nil {
		return
	}
	now := time.Now()
	line := fmt.Sprintf("- %s: item %d %q %s", now.Format("2006-01-02"), number, strings.Join(strings.Fields(title), " "), status)
	if note != nil && strings.TrimSpace(*note) != "" {
		line += ": " + strings.Join(strings.Fields(*note), " ")
	}
	if len(line) > 1000 {
		line = truncateUTF8(line, 1000)
	}
	rel := filepath.Join("memory", "journal", now.Format("2006-01")+".md")
	l := s.botMemoryLock(botID)
	l.Lock()
	defer l.Unlock()
	cur, err := readHomeFile(root, home, rel, 4<<20)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return
	}
	text := string(cur)
	if text == "" {
		text = "# Journal " + now.Format("2006-01") + "\n\n"
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if err := writeHomeFile(root, home, rel, []byte(text+line+"\n"), false); err != nil {
		s.logDiag("bot_journal_failed", map[string]any{"botId": botID, "error": err.Error()})
	}
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(memoryKey(s)))
	return hex.EncodeToString(sum[:])[:4]
}
