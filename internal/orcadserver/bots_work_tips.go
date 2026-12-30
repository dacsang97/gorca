package orcadserver

import (
	"context"
	"encoding/json"
	"slices"
)

func liveBotOwnerTurn(rec *persistedAgentSession) bool {
	return rec != nil && rec.Bot != nil && rec.AwaitingTurnEnd && !rec.Stopping && rec.ActiveTurnID != "" && rec.Bot.ownerWorkTurn == rec.ActiveTurnID
}

func (s *runtimeServer) activeBotOwnerTurn(sid, id, token string) bool {
	m := s.agentSessions
	if m == nil || sid == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sid]
	return liveBotOwnerTurn(rec) && rec.Bot.BotID == id && rec.ToolToken == token
}

func (s *runtimeServer) addBotWorkTip(ctx context.Context, sid, topic string, out map[string]any) {
	m := s.agentSessions
	if m == nil || sid == "" || out == nil {
		return
	}
	m.mu.Lock()
	rec := m.sessions[sid]
	if !liveBotOwnerTurn(rec) {
		m.mu.Unlock()
		return
	}
	id, turn := rec.Bot.BotID, rec.ActiveTurnID
	told := rec.Bot.introTurn == turn
	m.mu.Unlock()
	store := s.catalog.currentStore()
	if store == nil {
		return
	}
	profile := store.ActiveProfileID()
	w := s.readBotWorkSettings(ctx)
	topics, _ := parseBotWorkIntro(w.Intro)
	owed := !told && topics != nil && !slices.Contains(topics, topic)
	if !owed && topic == "codeWork" {
		return
	}
	records, err := s.readBots(ctx)
	if err != nil {
		return
	}
	_, b := findBot(records, id)
	if b == nil {
		return
	}
	code, q := w.choices(b)
	if topic == "questions" && q == "chat" {
		out["advice"] = map[string]any{"codes": []string{}, "tip": "Your owner wants questions in chat. Ask there, then move this item back to In progress or close it."}
		return
	}
	if !owed || topic == "codeWork" && code == "self" {
		return
	}
	m.mu.Lock()
	rec = m.sessions[sid]
	if !liveBotOwnerTurn(rec) || rec.ActiveTurnID != turn || rec.Bot.introTurn == turn {
		m.mu.Unlock()
		return
	}
	rec.Bot.introTurn = turn
	m.mu.Unlock()
	claimed := false
	_, err = store.MutateDomainsForProfile(ctx, profile, []string{"settings"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		var settings map[string]json.RawMessage
		if err := json.Unmarshal(cur["settings"], &settings); err != nil {
			return nil, err
		}
		now, _ := parseBotWorkIntro(settings["botWorkIntro"])
		if now == nil || slices.Contains(now, topic) {
			return nil, nil
		}
		settings["botWorkIntro"] = mustJSON(append(now, topic))
		claimed = true
		return map[string]json.RawMessage{"settings": mustJSON(settings)}, nil
	})
	if err != nil || !claimed {
		return
	}
	const instruction = "Say this once in your answer, in your owner's language. Translate the link label but keep its address: "
	if topic == "questions" {
		out["intro"] = instruction + "I also added this question to Needs you so it does not get lost. You can turn that off in [Bot settings](bot-settings:questions)."
	} else {
		out["intro"] = instruction + "I started a worker agent so you can keep chatting with me. If you'd prefer me to do the work myself, change that in [Bot settings](bot-settings:code-work)."
	}
}
