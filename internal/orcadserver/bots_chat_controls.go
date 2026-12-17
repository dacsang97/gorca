package orcadserver

// Bot chat run controls: send a failed run again, retry a new bot's first kickoff, hand a workspace
// to a bot (takeOver), and the owner's item activity marks (bots.items.owner.mark). Also the
// follow-up steering primitives shared with agent_sessions.go and bots_groups.go: a person's
// message to a busy bot joins its running turn unless "Queue follow-ups while a bot works" is on.
//
// Shapes follow Orca's RPC params/results (src/shared/rpc-contract/bots-params.ts,
// bots-items-params.ts) so Orca Mobile's existing bots screens work unchanged.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// ---------- launch options ----------

// botLaunchOptionsFromParams validates the new-chat launch options a client names (model, effort,
// or Orca's launch object {model?, options:{effort?}}) for agent. It returns the effective model
// and effort plus the cleaned launch object to store (nil when none was given); nothing outside the
// plain values a bot chat may carry is accepted.
func botLaunchOptionsFromParams(agent, model, effort string, raw json.RawMessage) (string, string, any, error) {
	model, effort = strings.TrimSpace(model), strings.TrimSpace(effort)
	var cleaned map[string]any
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			return "", "", nil, botErr("invalid_argument", "Invalid launch options")
		}
		cleaned = map[string]any{}
		for k := range fields {
			if k != "model" && k != "options" {
				return "", "", nil, botErr("invalid_argument", "Unknown launch option: "+k)
			}
		}
		if mraw, ok := fields["model"]; ok {
			var m string
			if json.Unmarshal(mraw, &m) != nil {
				return "", "", nil, botErr("invalid_argument", "launch.model must be text")
			}
			m = strings.TrimSpace(m)
			if model == "" {
				model = m
			}
			cleaned["model"] = m
		}
		if oraw, ok := fields["options"]; ok && string(bytes.TrimSpace(oraw)) != "null" {
			var opts map[string]string
			if json.Unmarshal(oraw, &opts) != nil {
				return "", "", nil, botErr("invalid_argument", "launch.options must be a string map")
			}
			out := map[string]string{}
			for k, v := range opts {
				if k != "effort" {
					return "", "", nil, botErr("invalid_argument", "Unknown launch option: "+k)
				}
				v = strings.TrimSpace(v)
				if effort == "" {
					effort = v
				}
				out[k] = v
			}
			cleaned["options"] = out
		}
	}
	if model != "" && !validBotOption(agent, "model", model) {
		return "", "", nil, botErr("invalid_argument", "Invalid model for bot agent "+agent)
	}
	if effort != "" && !validBotOption(agent, "effort", effort) {
		return "", "", nil, botErr("invalid_argument", "Invalid effort "+effort+" for bot agent "+agent)
	}
	if cleaned == nil {
		return model, effort, nil, nil
	}
	return model, effort, cleaned, nil
}

// ---------- send a run again ----------

type botRunSendAgainParams struct {
	BotID     string `json:"botId"`
	SessionID string `json:"sessionId"`
	RunID     string `json:"runId"`
}

// botsSendRunAgain answers bots.sendRunAgain: the owner's Send again on an automation run that
// could not start. The run's text goes to the chat it names, once ever: the claim is kept on the
// session record before the send, so a second click, another client, or a restart is refused.
// An unknown run, a run of another bot, or a run that already ran is invalid_argument (run_not_found
// / RUN_ALREADY_SENT), as Orca's handler refuses them.
func (s *runtimeServer) botsSendRunAgain(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p botRunSendAgainParams
	if json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid sendRunAgain parameters")
	}
	p.BotID, p.SessionID, p.RunID = strings.TrimSpace(p.BotID), strings.TrimSpace(p.SessionID), strings.TrimSpace(p.RunID)
	if p.BotID == "" || p.SessionID == "" || p.RunID == "" {
		return nil, botErr("invalid_argument", "botId, sessionId and runId are required")
	}
	b, err := s.botByParams(ctx, json.RawMessage(mustJSON(map[string]any{"botId": p.BotID})))
	if err != nil {
		return nil, botErr("invalid_argument", "bot_not_found")
	}
	botID := botString(b, "id")
	m := s.agentSessions
	if m == nil {
		return nil, botErr("runtime_unavailable", "Agent sessions are not running")
	}
	m.mu.Lock()
	rec := m.sessions[p.SessionID]
	belongs := rec != nil && rec.Bot != nil && rec.Bot.BotID == botID
	already := belongs && rec.Bot.ResentRuns != nil && rec.Bot.ResentRuns[p.RunID] != 0
	m.mu.Unlock()
	if !belongs || already {
		if already {
			return nil, botErr("invalid_argument", "This run was already sent again.")
		}
		return nil, botErr("invalid_argument", "run_not_found")
	}
	store := s.catalog.currentStore()
	autos, runs, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		return nil, botErr("runtime_error", err.Error())
	}
	var run *AutomationRun
	for i := range runs {
		if runs[i].ID == p.RunID {
			cp := runs[i]
			run = &cp
			break
		}
	}
	if run == nil {
		return nil, botErr("invalid_argument", "run_not_found")
	}
	// A run that ran, is running, or was already dispatched is not a failed start to send again.
	switch run.Status {
	case "completed", "running", "dispatched", "pending", "queued":
		return nil, botErr("invalid_argument", "run_not_found")
	}
	var auto *Automation
	for i := range autos {
		if autos[i].ID == run.AutomationID {
			cp := autos[i]
			auto = &cp
			break
		}
	}
	if auto == nil {
		return nil, botErr("invalid_argument", "run_not_found")
	}
	if run.ChatSessionID != nil && *run.ChatSessionID != "" && *run.ChatSessionID != p.SessionID {
		return nil, botErr("invalid_argument", "run_not_found")
	}
	target := auto.botTarget()
	if target == nil || target.BotID != botID {
		return nil, botErr("invalid_argument", "run_not_found")
	}
	// Spend the run's one Send again before sending, so a racing click or a crash cannot repeat it.
	m.mu.Lock()
	rec = m.sessions[p.SessionID]
	if rec == nil || rec.Bot == nil || rec.Bot.BotID != botID {
		m.mu.Unlock()
		return nil, botErr("invalid_argument", "run_not_found")
	}
	if rec.Bot.ResentRuns != nil && rec.Bot.ResentRuns[p.RunID] != 0 {
		m.mu.Unlock()
		return nil, botErr("invalid_argument", "This run was already sent again.")
	}
	if rec.Bot.ResentRuns == nil {
		rec.Bot.ResentRuns = map[string]int64{}
	}
	rec.Bot.ResentRuns[p.RunID] = time.Now().UnixMilli()
	rec.Sequence++
	m.saveSessionLocked(rec)
	m.mu.Unlock()

	text := botRunPrompt(*auto, *run, time.Now())
	if err := m.deliverBotRunTurn(ctx, p.SessionID, text, botRunMessageID(p.RunID)); err != nil {
		if be, ok := err.(*botRPCErr); ok {
			return nil, be
		}
		return nil, botErr("invalid_argument", err.Error())
	}
	return map[string]any{"sessionId": p.SessionID}, nil
}

// ---------- kickoff retry ----------

const botKickoffRetryText = "[Orca: you were just created. Greet your owner in one short sentence ending with your first question, per the first-run rules.]"

type botKickoffTurnKey struct{}

// withBotTurnKickoff marks a turn Orca's own kickoff started (not a person's words): its text goes
// as it is, unfenced, while it still ends the bot's first run like an attended turn.
func withBotTurnKickoff(ctx context.Context) context.Context {
	return context.WithValue(ctx, botKickoffTurnKey{}, true)
}

func botTurnKickoff(ctx context.Context) bool {
	v, _ := ctx.Value(botKickoffTurnKey{}).(bool)
	return v
}

// botsKickoffRetry answers bots.kickoff.retry: a new bot whose first chat never spoke gets its
// kickoff sent once more (Orca's Try again). It returns {retried: false} when the bot is no longer
// new, has no open Home Chat, is already busy, or already holds messages; true when it sent one.
func (s *runtimeServer) botsKickoffRetry(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID string `json:"botId"`
		Bot   string `json:"bot"`
		ID    string `json:"id"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid kickoff.retry parameters")
	}
	b, _, err := s.botTarget(ctx, json.RawMessage(mustJSON(map[string]any{"botId": firstNonempty(p.BotID, p.ID, p.Bot)})))
	if err != nil {
		if be, ok := err.(*botRPCErr); ok && be.code == "not_found" {
			return nil, botErr("invalid_argument", "bot_not_found")
		}
		return nil, err
	}
	first, _ := b["firstRun"].(bool)
	if !first {
		return map[string]any{"retried": false}, nil
	}
	sid := botString(b, "chatSessionId")
	if sid == "" {
		return map[string]any{"retried": false}, nil
	}
	m := s.agentSessions
	if m == nil {
		return map[string]any{"retried": false}, nil
	}
	m.mu.Lock()
	rec := m.sessions[sid]
	ok := rec != nil && rec.Bot != nil && !rec.Bot.Retired && !rec.AwaitingTurnEnd &&
		rec.Status != "running" && len(rec.Items) == 0
	m.mu.Unlock()
	if !ok {
		return map[string]any{"retried": false}, nil
	}
	body, _ := json.Marshal(botKickoffRetryText)
	if _, rpcErr := m.submitTurn(withBotTurnKickoff(ctx), sid, body, ""); rpcErr != nil {
		return nil, botErr(rpcErr.Code, rpcErr.Message)
	}
	return map[string]any{"retried": true}, nil
}

// ---------- take over a workspace ----------

type botTakeOverParams struct {
	BotID    string `json:"botId"`
	Chat     string `json:"chat"`
	TakeOver struct {
		Workspace struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Project     string `json:"project"`
			Computer    string `json:"computer"`
			Environment string `json:"environment"`
		} `json:"workspace"`
		Agents []string `json:"agents"`
		Goal   string   `json:"goal"`
	} `json:"takeOver"`
}

const botTakeOverGoalMax = 4000

// botTakeOverKickoff is what Orca tells the bot when its owner hands it a workspace: the workspace
// as context, and the owner's goal when one was given (bot-take-over.ts).
func botTakeOverKickoff(p botTakeOverParams) string {
	q := func(v string) string { b, _ := json.Marshal(v); return string(b) }
	ws := p.TakeOver.Workspace
	where := "id:" + ws.ID
	if ws.Project != "" {
		where += ", project " + q(ws.Project)
	}
	if ws.Environment != "" {
		where += ", on the paired computer " + q(firstNonempty(ws.Computer, ws.Environment)) + " (environment " + ws.Environment + ")"
	}
	team := "It has no agents open."
	if len(p.TakeOver.Agents) > 0 {
		team = "Its agents keep running and now work for you: " + strings.Join(p.TakeOver.Agents, ", ") + "."
	}
	lines := []string{
		"[Orca: your owner handed you " + q(ws.Name) + " (" + where + "). Orca already moved it under your home, so don't move it. Use full paths when pointing at its files. " + team + "]",
	}
	if strings.TrimSpace(p.TakeOver.Goal) == "" {
		lines = append(lines, "Your owner gave no goal for it yet. Run no commands and don't contact its agents. Reply with one line asking what you should do with it, then wait.")
		return strings.Join(lines, "\n\n")
	}
	lines = append(lines, "[Orca: your owner's goal for this workspace, fenced]\n"+quotePersonText(p.TakeOver.Goal))
	return strings.Join(lines, "\n\n")
}

// botsTakeOver answers bots.takeOver: the owner handed the bot a workspace (Orca's "Hand to
// bot…"), which the client already moved under the bot's home. Orca tells the bot in its Home
// (chat "home") or in a new chat (chat "new"); a turn the chat refuses is an error so the client
// can put the workspace back. Returns {sessionId}.
func (s *runtimeServer) botsTakeOver(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p botTakeOverParams
	if json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid takeOver parameters")
	}
	p.BotID = strings.TrimSpace(p.BotID)
	if p.BotID == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	if p.Chat == "" {
		p.Chat = "home"
	}
	if p.Chat != "home" && p.Chat != "new" {
		return nil, botErr("invalid_argument", "chat must be home or new")
	}
	ws := p.TakeOver.Workspace
	if strings.TrimSpace(ws.ID) == "" || strings.TrimSpace(ws.Name) == "" {
		return nil, botErr("invalid_argument", "takeOver.workspace needs an id and a name")
	}
	if len(ws.ID) > 512 || len([]rune(ws.Name)) > 200 {
		return nil, botErr("invalid_argument", "takeOver.workspace id or name is too long")
	}
	if len(p.TakeOver.Agents) > 50 {
		return nil, botErr("invalid_argument", "At most 50 agents can be named")
	}
	for i, a := range p.TakeOver.Agents {
		a = strings.TrimSpace(a)
		if a == "" || len([]rune(a)) > 200 {
			return nil, botErr("invalid_argument", "takeOver.agents must be names")
		}
		p.TakeOver.Agents[i] = a
	}
	if len([]rune(p.TakeOver.Goal)) > botTakeOverGoalMax {
		return nil, botErr("invalid_argument", "takeOver.goal is at most 4000 characters")
	}
	b, err := s.botByParams(ctx, json.RawMessage(mustJSON(map[string]any{"botId": p.BotID})))
	if err != nil {
		return nil, botErr("invalid_argument", "bot_not_found")
	}
	botID := botString(b, "id")
	m := s.agentSessions
	if m == nil {
		return nil, botErr("runtime_unavailable", "Agent sessions are not running")
	}
	text := botTakeOverKickoff(p)
	refused := func(sessionErr error) error {
		msg := sessionErr.Error()
		if be, ok := sessionErr.(*botRPCErr); ok {
			msg = be.msg
		}
		return botErr("invalid_argument", fmt.Sprintf("%s couldn't take %s: %s", botString(b, "name"), ws.Name, msg))
	}
	send := func(sid string) error {
		body, _ := json.Marshal(text)
		_, rpcErr := m.submitTurn(ctx, sid, body, "")
		if rpcErr != nil {
			return botErr(rpcErr.Code, rpcErr.Message)
		}
		return nil
	}
	if p.Chat == "home" {
		sid, _, err := s.ensureBotHomeChat(ctx, botID)
		if err != nil {
			return nil, refused(err)
		}
		if err := send(sid); err != nil {
			return nil, refused(err)
		}
		return map[string]any{"sessionId": sid}, nil
	}
	// A new chat for the hand-over; a refused hand-over removes it so no empty chat stays behind.
	s.botsMu.Lock()
	cur, err := s.botForChatLocked(ctx, botID)
	if err != nil {
		s.botsMu.Unlock()
		return nil, refused(err)
	}
	sid, err := s.createBotChatLocked(ctx, cur, false, "", "Handed over: "+ws.Name)
	s.botsMu.Unlock()
	if err != nil {
		return nil, refused(err)
	}
	if err := send(sid); err != nil {
		m.mu.Lock()
		if r := m.sessions[sid]; r != nil && r.Bot != nil {
			r.Bot.Retired = true
			m.saveSessionLocked(r)
		}
		m.mu.Unlock()
		return nil, refused(err)
	}
	return map[string]any{"sessionId": sid}, nil
}

// ---------- the owner's item activity marks ----------

// botItemActivityMark is Orca's BotItemActivityMark ({seen?, cleared?, unread?}, event ids as
// positive numbers) stored on the bot as itemActivityMarks, so Activity's read/clear/unread marks
// agree across the desktop and a paired phone.
type botItemActivityMark struct {
	Seen    int64 `json:"seen,omitempty"`
	Cleared int64 `json:"cleared,omitempty"`
	Unread  int64 `json:"unread,omitempty"`
}

const (
	botItemActivityMarksMax     = 2000
	botItemActivityMarksPerCall = 500
)

var botItemEventRef = regexp.MustCompile(`^e?([0-9]+)$`)

// parseBotItemEventRef reads Orca's `e41` or `41`; ok false for anything else.
func parseBotItemEventRef(s string) (int64, bool) {
	m := botItemEventRef.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	var n int64
	if _, err := fmt.Sscan(m[1], &n); err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func normalizedBotItemMark(m botItemActivityMark) (botItemActivityMark, bool) {
	out := botItemActivityMark{}
	if m.Seen > 0 {
		out.Seen = m.Seen
	}
	if m.Cleared > 0 {
		out.Cleared = m.Cleared
	}
	if m.Unread > 0 {
		out.Unread = m.Unread
	}
	return out, out != (botItemActivityMark{})
}

type botItemMarkFact struct {
	othersLast int64
	listed     bool
	owned      bool
}

// ownerItemsMark answers bots.items.owner.mark: the owner's per-item read/clear/unread marks, kept
// on the bot record. Marks are forward-only (a stale seen never lowers a newer one), `prune` drops
// marks whose item is gone from Needs you when the items host can verify it, and clearedThrough
// raises the bot's clear cursor (Orca's bot-item-activity-marks.ts).
func (s *runtimeServer) ownerItemsMark(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID          string                     `json:"botId"`
		Marks          map[string]json.RawMessage `json:"marks"`
		Prune          []string                   `json:"prune"`
		ClearedThrough *string                    `json:"clearedThrough"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, botErr("invalid_argument", "Invalid item mark parameters")
	}
	p.BotID = strings.TrimSpace(p.BotID)
	if p.BotID == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	if len(p.Marks) > botItemActivityMarksPerCall || len(p.Prune) > botItemActivityMarksPerCall {
		return nil, botErr("invalid_argument", "too_many_marks")
	}
	for uid := range p.Marks {
		if strings.TrimSpace(uid) == "" || len(uid) > 200 {
			return nil, botErr("invalid_argument", "Item marks name items of 1 to 200 characters")
		}
	}
	for _, uid := range p.Prune {
		if strings.TrimSpace(uid) == "" || len(uid) > 200 {
			return nil, botErr("invalid_argument", "prune names items of 1 to 200 characters")
		}
	}
	// Parse the incoming writes before touching anything: a bad mark refuses the whole call.
	type markChange struct {
		mark    botItemActivityMark
		deleted bool
	}
	changes := make(map[string]markChange, len(p.Marks))
	for uid, rawMark := range p.Marks {
		t := bytes.TrimSpace(rawMark)
		if len(t) == 0 || string(t) == "null" {
			changes[uid] = markChange{deleted: true}
			continue
		}
		var m botItemActivityMark
		if json.Unmarshal(t, &m) != nil {
			return nil, botErr("invalid_argument", "Invalid item mark for "+uid)
		}
		norm, ok := normalizedBotItemMark(m)
		if !ok {
			changes[uid] = markChange{deleted: true}
			continue
		}
		changes[uid] = markChange{mark: norm}
	}
	var clearCursor int64
	hasClearCursor := p.ClearedThrough != nil
	if hasClearCursor {
		n, ok := parseBotItemEventRef(*p.ClearedThrough)
		if !ok {
			return nil, botErr("invalid_argument", "clearedThrough takes an event id such as e41")
		}
		clearCursor = n
	}

	// Facts for the prune: read the items host without holding botsMu (itemsMu is taken alone).
	pruneUIDs := make([]string, 0, len(p.Prune))
	prunedSet := map[string]bool{}
	for _, uid := range p.Prune {
		if _, written := p.Marks[uid]; written {
			continue // never prune a mark this call writes
		}
		if !prunedSet[uid] {
			prunedSet[uid] = true
			pruneUIDs = append(pruneUIDs, uid)
		}
	}
	facts := map[string]*botItemMarkFact{}
	unverified := false
	if len(pruneUIDs) > 0 {
		if _, dbErr := s.botItemsDB(); dbErr != nil {
			unverified = true
		} else {
			now := time.Now().UnixMilli()
			readErr := s.itemTx(ctx, func(tx *sql.Tx) error {
				for _, uid := range pruneUIDs {
					row := tx.QueryRowContext(ctx, `SELECT `+itemColumns+` FROM items WHERE uid = ?`, uid)
					it, err := scanItem(row)
					if err != nil {
						if err == sql.ErrNoRows {
							facts[uid] = nil
							continue
						}
						return err
					}
					listed := it.Status == "needs_you" && !(it.SnoozedUntil.Valid && it.SnoozedUntil.Int64 > now)
					facts[uid] = &botItemMarkFact{othersLast: it.LastEventID, listed: listed}
				}
				return nil
			})
			if readErr != nil {
				unverified = true
				facts = map[string]*botItemMarkFact{}
			}
		}
	}

	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		return nil, err
	}
	_, cur := findBot(bots, p.BotID)
	if cur == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	stored := map[string]botItemActivityMark{}
	if rawMarks, ok := cur["itemActivityMarks"]; ok {
		b, _ := json.Marshal(rawMarks)
		var parsed map[string]botItemActivityMark
		if json.Unmarshal(b, &parsed) == nil {
			for k, m := range parsed {
				if norm, ok := normalizedBotItemMark(m); ok && strings.Count(k, "\x00") == 0 && k != "" {
					stored[k] = norm
				}
			}
		}
	}
	var seenCursor int64
	if v, ok := cur["itemsSeen"].(float64); ok && v > 0 {
		seenCursor = int64(v)
	}
	cursor := seenCursor
	if hasClearCursor && clearCursor > cursor {
		cursor = clearCursor
	}
	// Prune verified marks before merging the call's writes (Orca's prunedBotItemActivityMark).
	if !unverified {
		for _, uid := range pruneUIDs {
			old, ok := stored[uid]
			if !ok {
				continue
			}
			fact := facts[uid]
			if fact == nil {
				delete(stored, uid)
				continue
			}
			next := old
			if next.Unread > 0 && (fact.othersLast > next.Unread || !fact.listed) {
				next.Unread = 0
			}
			if next.Cleared == 0 && next.Unread == 0 && cursor > 0 && next.Seen > 0 && next.Seen <= cursor {
				delete(stored, uid)
				continue
			}
			if next == (botItemActivityMark{}) {
				delete(stored, uid)
			} else {
				stored[uid] = next
			}
		}
	}
	// Merge the call's marks: read and clear are forward-only; an unseen stored unread newer than
	// anything this write observed stays (Orca's mergeBotItemActivityMarks).
	incoming := map[string]bool{}
	for uid, change := range changes {
		prev := stored[uid]
		delete(stored, uid)
		if change.deleted {
			continue
		}
		incoming[uid] = true
		norm := change.mark
		merged := botItemActivityMark{}
		seen := prev.Seen
		if norm.Seen > seen {
			seen = norm.Seen
		}
		if seen > 0 && (norm.Seen > 0 || seen > cursor) {
			merged.Seen = seen
		}
		cleared := prev.Cleared
		if norm.Cleared > cleared {
			cleared = norm.Cleared
		}
		if cleared > 0 {
			merged.Cleared = cleared
		}
		observed := norm.Seen
		if norm.Cleared > observed {
			observed = norm.Cleared
		}
		if norm.Unread > observed {
			observed = norm.Unread
		}
		storedUnread := int64(0)
		if prev.Unread > observed {
			storedUnread = prev.Unread
		}
		unread := norm.Unread
		if storedUnread > unread {
			unread = storedUnread
		}
		if unread > cleared {
			merged.Unread = unread
		}
		if merged != (botItemActivityMark{}) {
			stored[uid] = merged
		}
	}
	if len(stored) > botItemActivityMarksMax {
		keys := make([]string, 0, len(stored))
		for k := range stored {
			if !incoming[k] {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			if len(stored) <= botItemActivityMarksMax {
				break
			}
			delete(stored, k)
		}
	}
	next := cloneBot(cur)
	if len(stored) > 0 {
		next["itemActivityMarks"] = stored
	} else {
		delete(next, "itemActivityMarks")
	}
	if hasClearCursor {
		prevCleared := int64(0)
		if v, ok := cur["itemsCleared"].(float64); ok && v > 0 {
			prevCleared = int64(v)
		}
		if clearCursor > prevCleared {
			prevCleared = clearCursor
		}
		next["itemsCleared"] = prevCleared
	}
	next["updatedAt"] = nowMillis()
	if err := s.mutateBotDomains(ctx, func(d *botDomains) error {
		i, _ := findBot(d.Bots, p.BotID)
		if i < 0 {
			return botErr("not_found", "Bot not found")
		}
		d.Bots[i] = next
		return nil
	}); err != nil {
		return nil, err
	}
	out := map[string]any{"marks": stored}
	if hasClearCursor {
		got := int64(0)
		if v, ok := next["itemsCleared"].(float64); ok {
			got = int64(v)
		} else if v, ok := next["itemsCleared"].(int64); ok {
			got = v
		}
		out["clearedThrough"] = fmt.Sprintf("e%d", got)
	}
	if unverified && len(pruneUIDs) > 0 {
		out["pruneUnverified"] = true
	}
	return out, nil
}

// recordBotWaitCancelled remembers on the bot that a wait was deleted while it still waited, so its
// chat card says Cancelled after a reload (Orca's bot-cancelled-waits.ts / bot-wait-cancel.ts).
func (s *runtimeServer) recordBotWaitCancelled(ctx context.Context, auto Automation) {
	if auto.onceWait() == nil {
		return
	}
	t := auto.botTarget()
	if t == nil || t.BotID == "" {
		return
	}
	at := time.Now().UnixMilli()
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	_ = s.mutateBotDomains(ctx, func(d *botDomains) error {
		_, b := findBot(d.Bots, t.BotID)
		if b == nil {
			return nil
		}
		var kept []any
		if prev, ok := b["cancelledWaits"].([]any); ok {
			for _, old := range prev {
				if em, ok := old.(map[string]any); ok && em["automationId"] == auto.ID {
					continue
				}
				kept = append(kept, old)
			}
		}
		kept = append(kept, map[string]any{"automationId": auto.ID, "at": at})
		b["cancelledWaits"] = kept
		b["updatedAt"] = at
		return nil
	})
}

// ---------- follow-up steering primitives ----------

// canSteerBotTurn reports whether a running bot turn can take a follow-up now. A real turn needs its
// relay alive; tests that stand in a fake relay can steer without one. When a turn cannot steer
// (a relay is gone or still stopping) the follow-up queues, as Orca queues when the agent cannot
// take input mid-turn.
func (m *agentSessionManager) canSteerBotTurn(sessionID string) bool {
	if m.relaySteerForTest != nil || m.relaySendForTest != nil {
		return true
	}
	return m.relayMayBeAlive(sessionID)
}

// writeSteerToRelay sends a follow-up into the running provider turn: claude's stream-json takes a
// user frame with priority "now"; omp's rpc prompt frame takes streamingBehavior "steer"; codex's
// app-server takes turn/steer against the open turn id.
func (m *agentSessionManager) writeSteerToRelay(ctx context.Context, sessionID, agent, msgID, text string) error {
	if m.relaySteerForTest != nil {
		return m.relaySteerForTest(ctx, sessionID, agent, msgID, text)
	}
	if m.relaySendForTest != nil {
		return nil // in tests the fake relay records the turn already
	}
	relayDir := filepath.Join(m.relayRoot, sessionID)
	switch agent {
	case "claude":
		frame, _ := json.Marshal(map[string]any{
			"type": "user",
			"message": map[string]any{
				"role":    "user",
				"content": []map[string]any{{"type": "text", "text": text}},
			},
			"parent_tool_use_id": nil,
			"uuid":               msgID,
			"priority":           "now",
		})
		return sendRelayStdinOrKill(ctx, relayDir, string(frame), false)
	case "omp":
		frame, _ := json.Marshal(map[string]any{"type": "prompt", "id": msgID, "message": text, "streamingBehavior": "steer"})
		return sendRelayStdinOrKill(ctx, relayDir, string(frame), false)
	default:
		var threadID, turnID string
		m.mu.Lock()
		if rec := m.sessions[sessionID]; rec != nil {
			threadID = rec.CodexThreadID
			turnID = rec.CodexTurnID
			if turnID == "" {
				turnID = rec.ActiveTurnID
			}
		}
		m.mu.Unlock()
		frame, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": "steer_" + msgID, "method": "turn/steer",
			"params": map[string]any{
				"threadId": threadID, "expectedTurnId": turnID, "clientUserMessageId": msgID,
				"input": []map[string]any{{"type": "text", "text": text}},
			},
		})
		return sendRelayStdinOrKill(ctx, relayDir, string(frame), false)
	}
}

// newMessageID makes a plain msg_ id when a caller has none.
func newBotMessageID() string {
	u, _ := orcad.NewUUIDv4()
	return "msg_" + strings.ReplaceAll(u, "-", "")[:12]
}
