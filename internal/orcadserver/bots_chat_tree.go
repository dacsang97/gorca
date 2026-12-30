package orcadserver

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// ---------- Chats tree, own chats, search, unseen/seen ----------

// botChatTreeRow is one chat of a bot in Orca's BotChatTreeChat shape (mobile/src/bots/MobileBotChatTree.tsx
// and src/shared/bots/bot-chat-tree-schema.ts). GOrca has no per-person sharing or terminal-only
// automation runs: a chat is Home (origin home) or side, closed chats keep their history, and the
// cancelled waits recorded on the bot ride along on every row so a wait card can say so after a reload.
func (s *runtimeServer) botChatTreeRows(ctx context.Context, b botRecord, includeAll bool) ([]map[string]any, map[string]string) {
	botID := botString(b, "id")
	cancelled := botCancelledWaitsField(b)
	// Workers under their chat, from bot_work (the same rows bots.work.list reads).
	type workerAgg struct {
		running  []map[string]any
		finished []map[string]any
		failed   int
	}
	workers := map[string]*workerAgg{}
	workspaces := map[string]string{}
	if rows, err := s.listBotWork(ctx, botID); err == nil {
		for _, r := range rows {
			agg := workers[r.ChatID]
			if agg == nil {
				agg = &workerAgg{}
				workers[r.ChatID] = agg
			}
			title, worktreeID, agent, workerStatus, workerSessionID, terminalHandle := "", "", "", "", "", ""
			blocked := false
			if h := s.orchestration; h != nil {
				h.mu.Lock()
				if w := h.workerLocked(r.DispatchID); w != nil {
					title, worktreeID, agent, workerStatus = workerTitleOf(w), w.WorktreeID, w.Agent, w.Status
					workerSessionID, terminalHandle, blocked = w.WorkerSessionID, w.TerminalHandle, w.Blocked
				}
				h.mu.Unlock()
			}
			if title == "" {
				title = "Worker"
			}
			row := map[string]any{
				"key": "worker:" + r.DispatchID, "title": title, "state": "running",
				"startedAt": r.CreatedAt, "dispatchId": r.DispatchID,
			}
			if worktreeID != "" {
				row["worktreeId"] = worktreeID
				workspaces[worktreeID] = r.ChatID
			}
			if agent != "" {
				row["agent"] = agent
			}
			if workerSessionID != "" {
				row["sessionId"] = workerSessionID
				row["paneKey"] = "chat:" + workerSessionID
			}
			if terminalHandle != "" {
				row["terminal"] = terminalHandle
			}
			live := r.ClosedAt.Valid == false
			if live && workerStatus != "" && !workerStillLive(workerStatus) {
				live = false
			}
			if live {
				row["state"] = "running"
				if blocked || workerStatus == "blocked" || workerStatus == "waiting" {
					row["state"] = "needs-you"
				} else if s.chatWorkerIdle(workerSessionID) {
					row["idle"] = true
				}
				agg.running = append(agg.running, row)
			} else {
				failed := workerStatus == "failed" || workerStatus == "error" || (r.ClosedAt.Valid && r.CloseReason.String == "start_failed")
				if failed {
					row["state"] = "failed"
					agg.failed++
				} else {
					row["state"] = "done"
				}
				at := r.CreatedAt
				if r.ClosedAt.Valid {
					at = r.ClosedAt.Int64
				}
				row["settledAt"] = at
				agg.finished = append(agg.finished, row)
			}
		}
	}
	for _, agg := range workers {
		sort.SliceStable(agg.finished, func(i, j int) bool {
			return anyInt64(agg.finished[i]["settledAt"]) > anyInt64(agg.finished[j]["settledAt"])
		})
	}

	chats := []map[string]any{}
	if m := s.agentSessions; m != nil {
		m.mu.Lock()
		for sid, rec := range m.sessions {
			if rec.Bot == nil || rec.Bot.BotID != botID || rec.Bot.GroupID != "" || (rec.Bot.Retired && !includeAll) {
				continue
			}
			live := "idle"
			if !rec.Bot.Retired && (rec.Status == "running" || rec.AwaitingTurnEnd) {
				live = "replying"
			}
			if !rec.Bot.Retired && rec.asksOwner() {
				live = "needs-you"
			}
			preview := botLastAnswer(rec)
			if preview == "" {
				preview = botLastAsk(rec)
			}
			origin := "side"
			if rec.Bot.Home {
				origin = "home"
			}
			row := map[string]any{
				"chatId": sid, "title": rec.Title, "origin": origin, "live": live,
				"lastActiveAt": rec.UpdatedAt, "unread": false, "closed": rec.Bot.Retired,
				"unseen": rec.Bot.Unseen, "preview": preview,
				"running": []any{}, "runningTotal": 0,
				"finished": []any{}, "finishedTotal": 0, "failedTotal": 0,
			}
			if len(cancelled) > 0 {
				row["cancelledWaits"] = cancelled
			}
			if agg := workers[sid]; agg != nil {
				running := make([]any, 0, len(agg.running))
				for _, w := range agg.running {
					running = append(running, w)
				}
				finished := make([]any, 0, len(agg.finished))
				for _, w := range agg.finished {
					finished = append(finished, w)
				}
				row["running"], row["runningTotal"] = running, len(running)
				row["finished"], row["finishedTotal"], row["failedTotal"] = finished, len(finished), agg.failed
			}
			chats = append(chats, row)
		}
		m.mu.Unlock()
	}
	chatRank := func(c map[string]any) int {
		if c["origin"] == "home" && c["closed"] != true {
			return 0
		}
		if c["closed"] == true {
			return 4
		}
		if c["live"] == "needs-you" {
			return 1
		}
		if c["live"] == "replying" {
			return 2
		}
		return 3
	}
	sort.SliceStable(chats, func(i, j int) bool {
		ri, rj := chatRank(chats[i]), chatRank(chats[j])
		if ri != rj {
			return ri < rj
		}
		return anyInt64(chats[i]["lastActiveAt"]) > anyInt64(chats[j]["lastActiveAt"])
	})
	return chats, workspaces
}

func workerTitleOf(w *orchWorker) string {
	if w == nil {
		return ""
	}
	for line := range strings.SplitSeq(w.Prompt, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			if r := []rune(t); len(r) > 80 {
				return string(r[:80]) + "…"
			}
			return t
		}
	}
	return ""
}

func anyInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	}
	return 0
}

// botsChatTree answers bots.chatTree: the bot's chats (Home first, then waiting/replying/newest,
// closed last) with the workers each started, plus workspaceChats and the cancelled waits on the bot.
// Params: {botId}; chatId/finishedAfter paging is accepted but GOrca returns its full tree (small).
func (s *runtimeServer) botsChatTree(ctx context.Context, raw json.RawMessage) (any, error) {
	b, err := s.botByParams(ctx, raw)
	if err != nil {
		return nil, err
	}
	chats, workspaces := s.botChatTreeRows(ctx, b, true)
	if chats == nil {
		chats = []map[string]any{}
	}
	out := map[string]any{
		"chats": chats, "workspaceChats": workspaces, "workspaceChatsByHost": map[string]any{},
		"people": []any{},
	}
	if cw := botCancelledWaitsField(b); len(cw) > 0 {
		out["cancelledWaits"] = cw
	}
	return out, nil
}

// botsChatsOwn answers bots.chats.own: each bot's own open side chats as {paneKey, title} rows for
// the bot row's line, keyed by bot id. GOrca has no shared-bot "other people's work" yet, so
// othersWork is empty. Params: {botIds?}; absent reads every bot.
func (s *runtimeServer) botsChatsOwn(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotIDs []string `json:"botIds"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid bots.chats.own parameters")
	}
	if len(p.BotIDs) > 500 {
		return nil, botErr("invalid_argument", "At most 500 bot ids")
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range p.BotIDs {
		want[id] = true
	}
	byID := map[string]map[string]any{}
	for _, b := range bots {
		id := botString(b, "id")
		if len(want) > 0 && !want[id] {
			continue
		}
		byID[id] = b
	}
	chats := map[string][]map[string]any{}
	if m := s.agentSessions; m != nil && len(byID) > 0 {
		m.mu.Lock()
		for sid, rec := range m.sessions {
			if rec.Bot == nil || rec.Bot.Home || rec.Bot.Retired || rec.Bot.GroupID != "" {
				continue
			}
			if byID[rec.Bot.BotID] == nil {
				continue
			}
			title := rec.Title
			if title == "" {
				title = "New chat"
			}
			chats[rec.Bot.BotID] = append(chats[rec.Bot.BotID], map[string]any{"paneKey": "chat:" + sid, "title": title, "_updatedAt": rec.UpdatedAt})
		}
		m.mu.Unlock()
	}
	for id, rows := range chats {
		sort.SliceStable(rows, func(i, j int) bool { return anyInt64(rows[i]["_updatedAt"]) > anyInt64(rows[j]["_updatedAt"]) })
		for _, r := range rows {
			delete(r, "_updatedAt")
		}
		chats[id] = rows
	}
	return map[string]any{"chats": chats, "othersWork": map[string]any{}}, nil
}

// botsChatsSearch answers bots.chats.search ({botId, query, limit?, person?}): chats whose title,
// preview or conversation text matches, plus workers whose title matches. Chats come in tree order,
// capped by limit (default 30, max 100), with the count past the cap in `more`; matches lists each
// returned chat and the worker keys that hit when only workers did (matching Orca's BotChatSearchResult).
func (s *runtimeServer) botsChatsSearch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID  string          `json:"botId"`
		Query  string          `json:"query"`
		Limit  int             `json:"limit"`
		Person json.RawMessage `json:"person"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, botErr("invalid_argument", "Invalid chat search parameters")
	}
	if strings.TrimSpace(p.BotID) == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	query := strings.TrimSpace(p.Query)
	if query == "" || len([]rune(query)) > 200 {
		return nil, botErr("invalid_argument", "query must be 1 to 200 characters")
	}
	limit := p.Limit
	if limit == 0 {
		limit = 30
	}
	if limit < 1 || limit > 100 {
		return nil, botErr("invalid_argument", "limit must be between 1 and 100")
	}
	// GOrca bots are not shared with teammates yet: a named person has no chats here.
	if len(p.Person) > 0 && strings.TrimSpace(string(p.Person)) != "null" {
		var person string
		if json.Unmarshal(p.Person, &person) == nil && person != "" {
			return map[string]any{"chats": []any{}, "matches": []any{}, "more": 0}, nil
		}
	}
	b, err := s.botByParams(ctx, mustJSON(map[string]any{"botId": p.BotID}))
	if err != nil {
		return nil, err
	}
	chats, _ := s.botChatTreeRows(ctx, b, true)
	needle := strings.ToLower(query)
	hit := func(text string) bool { return text != "" && strings.Contains(strings.ToLower(text), needle) }
	contentHit := map[string]bool{}
	if m := s.agentSessions; m != nil {
		m.mu.Lock()
		for sid, rec := range m.sessions {
			if rec.Bot == nil || rec.Bot.BotID != p.BotID {
				continue
			}
			for _, it := range rec.Items {
				if it != nil && (it.Kind == rowUser || it.Kind == rowAssistant) && hit(orcarpc.PlainBotMentions(visibleChatText(rec, it))) {
					contentHit[sid] = true
					break
				}
			}
		}
		m.mu.Unlock()
	}
	outChats := make([]any, 0, limit)
	outMatches := make([]any, 0, limit)
	more := 0
	for _, c := range chats {
		chatID, _ := c["chatId"].(string)
		title, _ := c["title"].(string)
		preview, _ := c["preview"].(string)
		originLabel, _ := c["originLabel"].(string)
		own := hit(title) || hit(preview) || hit(originLabel) || contentHit[chatID]
		var workerKeys []string
		for _, key := range []string{"running", "finished"} {
			list, _ := c[key].([]any)
			for _, w := range list {
				wm, _ := w.(map[string]any)
				wt, _ := wm["title"].(string)
				if hit(wt) {
					if wk, _ := wm["key"].(string); wk != "" {
						workerKeys = append(workerKeys, wk)
					}
				}
			}
		}
		if !own && len(workerKeys) == 0 {
			continue
		}
		if len(outChats) >= limit {
			more++
			continue
		}
		outChats = append(outChats, c)
		var matchKeys any
		if len(workerKeys) > 0 {
			matchKeys = workerKeys
		}
		outMatches = append(outMatches, map[string]any{"chatId": chatID, "workerKeys": matchKeys})
	}
	return map[string]any{"chats": outChats, "matches": outMatches, "more": more}, nil
}

// botsChatsUnseen answers bots.chats.unseen: how many new chats the bot started on its own per bot
// (the same unseen flag bots.chatTree rows carry).
func (s *runtimeServer) botsChatsUnseen(ctx context.Context) (any, error) {
	out := map[string]any{}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, b := range bots {
		known[botString(b, "id")] = true
	}
	counts := map[string]int{}
	if m := s.agentSessions; m != nil {
		m.mu.Lock()
		for _, rec := range m.sessions {
			if rec.Bot == nil || !rec.Bot.Unseen || rec.Bot.Retired || rec.Bot.GroupID != "" {
				continue
			}
			if known[rec.Bot.BotID] {
				counts[rec.Bot.BotID]++
			}
		}
		m.mu.Unlock()
	}
	for id, n := range counts {
		out[id] = n
	}
	return map[string]any{"unseen": out}, nil
}

// botsChatsSeen marks the named chat threads seen (Orca's bots.chats.seen): opening a bot chat
// clears its unseen flag. Ids that are not bot chats are ignored, as Orca's mark does.
func (s *runtimeServer) botsChatsSeen(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		SessionIDs []string `json:"sessionIds"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, botErr("invalid_argument", "Invalid bots.chats.seen parameters")
	}
	if len(p.SessionIDs) > 100 {
		return nil, botErr("invalid_argument", "At most 100 session ids")
	}
	for _, id := range p.SessionIDs {
		if strings.TrimSpace(id) == "" || len(id) > 200 {
			return nil, botErr("invalid_argument", "Session ids must be 1 to 200 characters")
		}
	}
	m := s.agentSessions
	if m == nil {
		return map[string]any{"ok": true}, nil
	}
	m.mu.Lock()
	for _, id := range p.SessionIDs {
		if rec := m.sessions[id]; rec != nil && rec.Bot != nil && rec.Bot.Unseen {
			rec.Bot.Unseen = false
			m.saveSessionLocked(rec)
		}
	}
	m.mu.Unlock()
	return map[string]any{"ok": true}, nil
}

// botCancelledWaitsField copies the bot record's cancelledWaits array (Orca's BotCancelledWait:
// {automationId, at}); omitted when absent or malformed.
func botCancelledWaitsField(b botRecord) []map[string]any {
	raw, ok := b["cancelledWaits"].([]any)
	if !ok {
		if already, ok := b["cancelledWaits"].([]map[string]any); ok {
			return already
		}
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		entry, ok := v.(map[string]any)
		if !ok {
			continue
		}
		id, _ := entry["automationId"].(string)
		at, _ := entry["at"].(float64)
		if id == "" {
			continue
		}
		out = append(out, map[string]any{"automationId": id, "at": int64(at)})
	}
	return out
}
