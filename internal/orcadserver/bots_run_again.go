package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	rowRunNotStarted = "automation-run-not-started"
	runAlreadySent   = "This run was already sent again."
)

type botRunContextKey struct{}

func withBotTurnRun(ctx context.Context, run *orcarpc.ChatAutomationRun) context.Context {
	if run == nil {
		return ctx
	}
	return context.WithValue(ctx, botRunContextKey{}, run)
}

func botTurnRun(ctx context.Context) *orcarpc.ChatAutomationRun {
	run, _ := ctx.Value(botRunContextKey{}).(*orcarpc.ChatAutomationRun)
	return run
}

// Keep only the public facts of this occurrence. The prompt in GOrca includes the
// host's framing and fences; never recompose it from a possibly edited automation.
func botRunSnapshot(auto Automation, run AutomationRun, botID string) *orcarpc.ChatAutomationRun {
	facts := orcarpc.ChatAutomationFacts{
		ID: auto.ID, Name: auto.Name, Bot: &orcarpc.AutomationBotWire{BotID: botID},
		Enabled: auto.Enabled, NextRunAt: auto.NextRunAt, UpdatedAt: auto.UpdatedAt,
		DTStart: auto.DTStart, RRule: auto.RRule, WorkspaceID: auto.WorkspaceID, Once: auto.Once,
	}
	if rawJSONEventsSet(auto.On) {
		_ = json.Unmarshal(auto.On, &facts.On)
	}
	msg := &orcarpc.ChatAutomationRun{
		RunID: run.ID, Automation: facts, Trigger: run.Trigger,
		InstructionsLength: utf16CodeUnitLen(auto.Prompt),
	}
	if run.Trigger == "scheduled" {
		msg.ScheduledFor = run.ScheduledFor
	}
	if raw := run.ExtraFields["event"]; len(raw) != 0 {
		var event orcarpc.ChatAutomationEvent
		if json.Unmarshal(raw, &event) == nil && event.Source != "" && event.Event != "" {
			event.Replayed = run.Trigger == "manual"
			event.Text, event.TextShortened = SliceUTF16CodeUnits(event.Text, 4096)
			if event.Asker == "collaborator" {
				event.Asker = "other"
			}
			msg.Event = &event
		}
	}
	if rawJSONSet(auto.Once) {
		switch {
		case run.Trigger == "event" && msg.Event != nil:
			msg.Wait = &orcarpc.ChatWaitEnding{Kind: "event", At: msg.Event.OccurredAt, Actor: msg.Event.Actor}
		case run.Trigger == "scheduled":
			msg.Wait = &orcarpc.ChatWaitEnding{Kind: "deadline", At: run.ScheduledFor}
		}
	}
	return msg
}

func runNotStartedBody(it *agentRenderItem) map[string]any {
	card := it.RunNotStarted
	body := map[string]any{
		"kind": rowRunNotStarted, "run": card.Run, "actsFor": card.ActsFor,
		"text": it.Text, "error": card.Error, "at": card.At,
	}
	if card.SentAgain {
		body["sentAgain"] = true
	}
	if card.RetrySpent {
		body["retrySpent"] = true
	}
	return body
}

// A queued message counts as admitted, as does a user row even if the agent
// subsequently failed to launch. Neither is a prompt eligible for another send.
func runMentionLocked(rec *persistedAgentSession, runID string) (card *agentRenderItem, sent bool) {
	msgID := botRunMessageID(runID)
	for _, q := range rec.QueuedMessages {
		if q.MessageID == msgID || q.AutomationRun != nil && q.AutomationRun.RunID == runID {
			return nil, true
		}
	}
	for _, it := range rec.Items {
		if it.Kind == rowUser && (it.ID == msgID || it.AutomationRun != nil && it.AutomationRun.RunID == runID) {
			return nil, true
		}
		if c := it.RunNotStarted; it.Kind == rowRunNotStarted && c != nil && c.Run != nil && c.Run.RunID == runID {
			card = it
		}
	}
	return card, false
}

// A refused send in a named chat belongs there. A new chat that never
// started is reclaimed, and a closed target cannot take a retry: use Home.
func (s *runtimeServer) showRunNotStarted(ctx context.Context, bot botRecord, target automationBotTarget, sid string, run *orcarpc.ChatAutomationRun, text, reason string) {
	m := s.agentSessions
	if ctx.Err() != nil || m == nil {
		return
	}
	m.mu.Lock()
	if rec := m.sessions[sid]; rec != nil {
		if _, sent := runMentionLocked(rec, run.RunID); sent {
			m.mu.Unlock()
			return
		}
	}
	m.mu.Unlock()
	if _, open := s.botChatOf(target.BotID, sid); !open || target.RunsIn == "new" {
		sid = botString(bot, "chatSessionId")
		if _, open = s.botChatOf(target.BotID, sid); !open {
			var err error
			sid, _, err = s.ensureBotHomeChat(ctx, target.BotID)
			if err != nil {
				s.logDiag("bot_run_card_failed", map[string]any{"runId": run.RunID, "error": err.Error()})
				return
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec := m.sessions[sid]; rec != nil {
		m.noteRunNotStartedLocked(rec, run, text, reason)
	}
}

// Also used when a queued run is refused before a turn could be recorded.
// False lets the queue fall back to its usual error notice (e.g. a failed retry).
func (m *agentSessionManager) noteRunNotStartedLocked(rec *persistedAgentSession, run *orcarpc.ChatAutomationRun, text, reason string) bool {
	if rec.Bot == nil || run.Automation.Bot == nil || rec.Bot.BotID != run.Automation.Bot.BotID || rec.Bot.Retired || rec.Bot.Retiring {
		return false
	}
	if card, sent := runMentionLocked(rec, run.RunID); sent || card != nil {
		return false
	}
	now := time.Now().UnixMilli()
	reason, _ = SliceUTF16CodeUnits(reason, 2000)
	it := &agentRenderItem{
		ID: rowRunNotStarted + ":" + run.RunID, Kind: rowRunNotStarted, Text: text, ObservedAt: now,
		RunNotStarted: &orcarpc.ChatRunNotStarted{
			Run: run, ActsFor: []orcarpc.ChatRunActor{{Kind: "owner"}}, Error: reason, At: now,
		},
	}
	rec.Items = append(rec.Items, it)
	m.publishRunCardLocked(rec, it)
	return true
}

func (m *agentSessionManager) publishRunCardLocked(rec *persistedAgentSession, it *agentRenderItem) {
	it.Revision++
	rec.Sequence++
	rec.UpdatedAt = time.Now().UnixMilli()
	m.markDirtyLocked(rec.SessionID, it.ID)
	m.publishLocked(rec.SessionID)
	if err := m.saveSessionLocked(rec); err != nil {
		m.server.logDiag("bot_run_card_failed", map[string]any{"runId": it.RunNotStarted.Run.RunID, "error": err.Error()})
	}
}

// The database, not the journal or a client-side busy flag, arbitrates one
// attempt per run. Commit before sending, even if the send itself will fail.
func (s *runtimeServer) claimRunResend(ctx context.Context, runID, sid string) error {
	db, err := s.botItemsDB()
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `INSERT INTO bot_run_resends(run_id,session_id,claimed_at) VALUES(?,?,?) ON CONFLICT(run_id) DO NOTHING`, runID, sid, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return botErr("invalid_argument", runAlreadySent)
	}
	return err
}

func (s *runtimeServer) botsSendRunAgain(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID     string `json:"botId"`
		SessionID string `json:"sessionId"`
		RunID     string `json:"runId"`
	}
	if json.Unmarshal(raw, &p) != nil || p.BotID == "" || p.SessionID == "" || strings.TrimSpace(p.RunID) == "" {
		return nil, botErr("invalid_argument", "A bot, session and run id are required")
	}
	bot, lookupErr := s.resolveAutomationBot(ctx, p.BotID)
	if lookupErr != nil || botString(bot, "id") != p.BotID {
		return nil, botErr("invalid_argument", "bot_not_found")
	}
	if _, open := s.botChatOf(p.BotID, p.SessionID); !open {
		return nil, botErr("invalid_argument", "run_not_found")
	}
	m := s.agentSessions
	turnMu := m.sessionTurnMutex(p.SessionID)
	turnMu.Lock()
	defer turnMu.Unlock()
	m.mu.Lock()
	rec := m.sessions[p.SessionID]
	if botIDOf(rec) != p.BotID || rec.Bot.Retired || rec.Bot.Retiring {
		m.mu.Unlock()
		return nil, botErr("invalid_argument", "run_not_found")
	}
	it, sent := runMentionLocked(rec, p.RunID)
	m.mu.Unlock()
	if sent || it != nil && (it.RunNotStarted.SentAgain || it.RunNotStarted.RetrySpent) {
		return nil, botErr("invalid_argument", runAlreadySent)
	}
	if it == nil || !it.RunNotStarted.ForOwner() || strings.TrimSpace(it.Text) == "" {
		return nil, botErr("invalid_argument", "run_not_found")
	}
	run := it.RunNotStarted.Run
	if run.Automation.Bot == nil || run.Automation.Bot.BotID != p.BotID || run.Automation.ID == "" || run.InstructionsLength < 0 || (run.Trigger != "manual" && run.Trigger != "scheduled" && run.Trigger != "event") {
		return nil, botErr("invalid_argument", "run_not_found")
	}
	if err := s.claimRunResend(ctx, p.RunID, p.SessionID); err != nil {
		return nil, err
	}
	err := m.deliverBotRunTurnHeld(withBotTurnRun(ctx, run), p.SessionID, it.Text, botRunMessageID(p.RunID))
	m.mu.Lock()
	if m.sessions[p.SessionID] == rec {
		it.RunNotStarted.RetrySpent = true
		it.RunNotStarted.SentAgain = err == nil
		m.publishRunCardLocked(rec, it)
	}
	m.mu.Unlock()
	if errors.Is(err, errBotChatCapped) {
		return nil, botErr("invalid_argument", "This chat ran too many unattended turns in the last hour.")
	}
	if err != nil {
		return nil, botErr("invalid_argument", botsRPCError(err).Message)
	}
	return map[string]any{"sessionId": p.SessionID}, nil
}
