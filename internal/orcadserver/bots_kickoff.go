package orcadserver

// A new bot speaks first: right after it is created Orca sends its Home Chat one turn of its own
// (the kickoff), which the first-run rules turn into a greeting. When that turn ends before the bot
// says anything (stopped, a crash, a restart), Orca sends it once more the next time the bot's
// chat opens, and whenever the owner asks (bots.kickoff.retry).

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/bottemplates"
)

const (
	// botCreatedKickoff is Orca's turn to a bot it just created; clients show a notice in its place.
	botCreatedKickoff = "Orca: you were just created. Start your first-run setup."
	// botCreatedOrigin marks the kickoff's user row.
	botCreatedOrigin = "bot-created"
	// botCreatedStatusLabel is what lists show as the kickoff turn's ask, since the owner never typed it.
	botCreatedStatusLabel = "Getting set up"
)

type botKickoffTurnKey struct{}

// withBotTurnKickoff marks Orca's first turn to a new bot: its text goes to the agent as Orca's
// own, its row is a notice, and its end leaves the bot in first run.
func withBotTurnKickoff(ctx context.Context) context.Context {
	return context.WithValue(ctx, botKickoffTurnKey{}, true)
}

func botTurnKickoff(ctx context.Context) bool {
	v, _ := ctx.Value(botKickoffTurnKey{}).(bool)
	return v
}

// botFirstKickoff is Orca's first turn to b. A bot made from a template is told which; a bot made
// from another app's bot gets its import notes with the first-run rules (botImportKickoff).
func botFirstKickoff(b botRecord) string {
	if tmpl := bottemplates.Find(botString(b, "templateId")); tmpl != nil {
		return botCreatedKickoff + " You were made from the " + tmpl.Name + " template."
	}
	return botCreatedKickoff
}

// botLastAsk is the last thing asked in a bot chat, with Orca's kickoff relabeled; "" when the
// last user row is a note Orca wrote (a group turn, mail), which previews nothing.
func botLastAsk(rec *persistedAgentSession) string {
	for i := len(rec.Items) - 1; i >= 0; i-- {
		if it := rec.Items[i]; it != nil && it.Kind == rowUser && strings.TrimSpace(it.Text) != "" {
			if it.Origin == botCreatedOrigin {
				return botCreatedStatusLabel
			}
			if it.Origin == "card-answer" {
				return ""
			}
			break
		}
	}
	ask := lastItemText(rec, rowUser)
	for _, envelope := range []string{"[Orca", "Orca:", "──── From:"} {
		if strings.HasPrefix(ask, envelope) {
			return ""
		}
	}
	return ask
}

// botKickoffOnCreate is off only in tests that script a bot's first turn themselves.
var botKickoffOnCreate = true

// kickoffNewBot sends a just-created bot its kickoff off the request path, so creating stays quick.
func (s *runtimeServer) kickoffNewBot(out any) {
	made, _ := out.(map[string]any)
	b, _ := made["bot"].(map[string]any)
	id, _ := b["id"].(string)
	if first, _ := b["firstRun"].(bool); !first || id == "" || s.runCtx == nil || !botKickoffOnCreate {
		return
	}
	s.botWork.Add(1)
	go func() {
		defer s.botWork.Done()
		if err := s.sendBotKickoff(s.runCtx, id); err != nil {
			s.logDiag("bot_kickoff_failed", map[string]any{"botId": id, "error": err.Error()})
		}
	}()
}

// sendBotKickoff sends the bot's Home Chat Orca's kickoff turn; a bot past first run gets none.
func (s *runtimeServer) sendBotKickoff(ctx context.Context, botID string) error {
	m := s.agentSessions
	if m == nil {
		return botErr("runtime_unavailable", "Agent sessions are not running")
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return err
	}
	_, b := findBot(bots, botID)
	if first, _ := b["firstRun"].(bool); b == nil || !first {
		return nil
	}
	sid, _, err := s.ensureBotHomeChat(ctx, botID)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(botFirstKickoff(b))
	if _, rpcErr := m.submitTurn(withBotTurnKickoff(ctx), sid, body, ""); rpcErr != nil {
		return botErr(rpcErr.Code, rpcErr.Message)
	}
	return nil
}

// kickoffNeedsRetry: the chat holds Orca's kickoff and nothing from its owner, no turn is running
// or waiting, and the bot said nothing. Unasked, only a chat holding the one kickoff qualifies, so
// Orca resends it once by itself; the owner's Try again (asked) resends whenever that holds.
func (m *agentSessionManager) kickoffNeedsRetry(sid string, asked bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sid]
	if rec == nil || rec.Bot == nil || rec.Bot.Retired || !rec.Bot.Home ||
		rec.Status == "running" || rec.AwaitingTurnEnd || len(rec.QueuedMessages) > 0 {
		return false
	}
	kickoffs := 0
	for _, it := range rec.Items {
		if it == nil {
			continue
		}
		switch it.Kind {
		case rowUser:
			if it.Origin != botCreatedOrigin {
				return false
			}
			kickoffs++
		case rowAssistant:
			if strings.TrimSpace(visibleChatText(rec, it)) != "" {
				return false
			}
		}
	}
	return kickoffs == 1 || (asked && kickoffs > 1)
}

// botKickoffRetrying keeps two opens at once from both resending.
var botKickoffRetrying sync.Map

// retryBotKickoff sends the kickoff again when kickoffNeedsRetry; true when it did.
func (s *runtimeServer) retryBotKickoff(ctx context.Context, b botRecord, asked bool) (bool, error) {
	id, sid := botString(b, "id"), botString(b, "chatSessionId")
	first, _ := b["firstRun"].(bool)
	if !first || sid == "" || s.agentSessions == nil {
		return false, nil
	}
	if _, busy := botKickoffRetrying.LoadOrStore(id, true); busy {
		return false, nil
	}
	defer botKickoffRetrying.Delete(id)
	if !s.agentSessions.kickoffNeedsRetry(sid, asked) {
		return false, nil
	}
	if err := s.sendBotKickoff(ctx, id); err != nil {
		return false, err
	}
	return true, nil
}

// botsKickoffRetry is a new bot's Try again: its first turn ended without a word.
func (s *runtimeServer) botsKickoffRetry(ctx context.Context, raw json.RawMessage) (any, error) {
	b, err := s.botByParams(ctx, raw)
	if err != nil {
		return nil, err
	}
	retried, err := s.retryBotKickoff(ctx, b, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"retried": retried}, nil
}

// retryKickoffOnOpen gives a kickoff that ended silent its one retry when the bot's chat opens.
func (s *runtimeServer) retryKickoffOnOpen(botID string) {
	if s.runCtx == nil {
		return
	}
	s.botWork.Add(1)
	go func() {
		defer s.botWork.Done()
		bots, err := s.readBots(s.runCtx)
		if err != nil {
			return
		}
		if _, b := findBot(bots, botID); b != nil {
			if _, err := s.retryBotKickoff(s.runCtx, b, false); err != nil {
				s.logDiag("bot_kickoff_retry_failed", map[string]any{"botId": botID, "error": err.Error()})
			}
		}
	}()
}
