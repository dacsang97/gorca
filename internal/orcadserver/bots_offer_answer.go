package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

type botCardAnswerKey struct{}

func withBotCardAnswer(ctx context.Context) context.Context {
	return context.WithValue(withBotTurnUnattended(ctx), botCardAnswerKey{}, true)
}
func botCardAnswer(ctx context.Context) bool { return ctx.Value(botCardAnswerKey{}) == true }

func (s *runtimeServer) answerBotOffer(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID              string `json:"botId"`
		SessionID          string `json:"sessionId"`
		Text               string `json:"text"`
		DismissedConnector string `json:"dismissedConnector"`
	}
	if err := strictOfferJSON(raw, &p); err != nil {
		return nil, err
	}
	text := strings.TrimSpace(p.Text)
	if text == "" || utf8.RuneCountInString(text) > 100000 || p.BotID == "" {
		return nil, botErr("invalid_argument", "A bot and card answer are required.")
	}
	if p.DismissedConnector != "" {
		name := map[string]string{"slack": "Slack", "github": "GitHub", "linear": "Linear", "google": "Google"}[p.DismissedConnector]
		if name == "" {
			return nil, botErr("invalid_argument", "Unknown connector.")
		}
		if text == "Dismiss" {
			text = "The user dismissed the " + name + " connection offer."
		}
	}
	m := s.agentSessions
	refused := map[string]bool{"sent": false}
	if m == nil {
		return refused, nil
	}
	sid := p.SessionID
	if sid == "" {
		var err error
		sid, _, err = s.ensureBotHomeChat(ctx, p.BotID)
		if err != nil {
			return refused, nil
		}
	}
	// A card cannot steer a running turn. Serialize the busy check and admission
	// with typed owner messages, preserving the origin through queue dispatch.
	mu := m.sessionTurnMutex(sid)
	mu.Lock()
	defer mu.Unlock()
	m.mu.Lock()
	rec := m.sessions[sid]
	if rec == nil || rec.Bot == nil || rec.Bot.BotID != p.BotID || rec.Bot.GroupID != "" || rec.Bot.LookAround {
		m.mu.Unlock()
		return nil, botErr("invalid_argument", "That chat isn't one of this bot's.")
	}
	if rec.Bot.Retired || m.refuseDuringUpdateLocked() != nil {
		m.mu.Unlock()
		return refused, nil
	}
	if rec.Status == "running" || rec.AwaitingTurnEnd || rec.queuedDispatches > 0 {
		prev := rec.UpdatedAt
		rec.QueuedMessages = append(rec.QueuedMessages, queuedUserMessage{MessageID: "msg_" + newBotID(), Text: text, State: "waiting", CardAnswer: true, Unattended: true})
		rec.Sequence++
		rec.UpdatedAt = nowMillis()
		if err := m.saveSessionLocked(rec); err != nil {
			rec.QueuedMessages = rec.QueuedMessages[:len(rec.QueuedMessages)-1]
			rec.Sequence--
			rec.UpdatedAt = prev
			m.mu.Unlock()
			return refused, nil
		}
		m.markQueueDirtyLocked(sid)
		m.publishLocked(sid)
		m.mu.Unlock()
	} else {
		m.mu.Unlock()
		body, _ := json.Marshal(text)
		if _, err := m.submitTurnHeld(withBotCardAnswer(ctx), sid, body, ""); err != nil {
			return nil, botErr(err.Code, err.Message)
		}
	}
	return map[string]bool{"sent": true}, nil
}
