package orcadserver

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
)

const botAsksLimit = 20

// botsAsks answers `bots.asks`: the calling bot's newest question prompts across its chats,
// with each ask's state ("waiting", "answered", or "cancelled"), chatId, timestamp, and question text.
func (s *runtimeServer) botsAsks(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Bot             string `json:"bot"`
		BotID           string `json:"botId"`
		CallerToolToken string `json:"callerToolToken"`
		BotToken        string `json:"botToken"`
	}
	_ = json.Unmarshal(raw, &p)
	token := firstNonempty(strings.TrimSpace(p.CallerToolToken), strings.TrimSpace(p.BotToken))
	botID := ""
	if token != "" {
		if sid := s.sessionOfToolToken(token); sid != "" {
			botID = s.botOfChat(sid)
		}
		if botID == "" {
			return nil, botErr("invalid_argument", "This bot session has ended.")
		}
	} else if want := firstNonempty(strings.TrimSpace(p.BotID), strings.TrimSpace(p.Bot)); want != "" {
		b, err := s.botByParams(ctx, raw)
		if err != nil {
			return nil, err
		}
		botID = botString(b, "id")
	} else {
		return nil, botErr("invalid_argument", "Run this from the bot's chat, or pass --bot <name>.")
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, err
	}
	_, b := findBot(bots, botID)
	if b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	botName := botString(b, "name")
	asks := []map[string]any{}
	if m := s.agentSessions; m != nil {
		m.mu.Lock()
		for sid, rec := range m.sessions {
			if rec == nil || rec.Bot == nil || rec.Bot.BotID != botID || rec.Bot.LookAround {
				continue
			}
			for _, it := range rec.Items {
				if it == nil || it.Kind != rowQuestion {
					continue
				}
				var state string
				switch it.Resolution {
				case "":
					state = "waiting"
				case "cancelled", "dismissed":
					state = "cancelled"
				default:
					state = "answered"
				}
				question := strings.TrimSpace(firstNonempty(it.Text, it.Title))
				if question == "" && len(it.Asks) > 0 {
					question = strings.TrimSpace(it.Asks[0].Text)
				}
				row := map[string]any{
					"id":       it.ID,
					"chatId":   sid,
					"at":       firstNonzero(it.ObservedAt, rec.UpdatedAt),
					"state":    state,
					"question": question,
				}
				if len(it.Answers) > 0 {
					row["answers"] = it.Answers
				}
				asks = append(asks, row)
			}
		}
		m.mu.Unlock()
	}
	sort.Slice(asks, func(i, j int) bool {
		ai, _ := asks[i]["at"].(int64)
		aj, _ := asks[j]["at"].(int64)
		return ai > aj
	})
	if len(asks) > botAsksLimit {
		asks = asks[:botAsksLimit]
	}
	return map[string]any{"bot": botName, "asks": asks}, nil
}

// botsSet answers `bots.set` (`gorca bot set`): resolves the target bot by --bot <name|id> or
// callerToolToken and applies setupEdit ({ agent?, model?, effort? }) plus name/paused updates.
func (s *runtimeServer) botsSet(ctx context.Context, raw json.RawMessage) (any, error) {
	var fields map[string]json.RawMessage
	if len(raw) > 0 && json.Unmarshal(raw, &fields) != nil {
		return nil, botErr("invalid_argument", "Invalid bot set parameters")
	}
	var p struct {
		Bot             string `json:"bot"`
		BotID           string `json:"botId"`
		ID              string `json:"id"`
		CallerToolToken string `json:"callerToolToken"`
		Name            string `json:"name"`
		Agent           string `json:"agent"`
		Model           string `json:"model"`
		Effort          string `json:"effort"`
		Paused          *bool  `json:"paused"`
		AllBots         bool   `json:"allBots"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid bot set parameters")
	}
	work := fields["codeWork"] != nil || fields["questions"] != nil
	if work || p.AllBots {
		if !work || fields["agent"] != nil || fields["model"] != nil || fields["effort"] != nil || fields["name"] != nil || fields["paused"] != nil || fields["permissionMode"] != nil {
			return nil, botErr("invalid_argument", "Set --code-work and --questions separately from bot setup")
		}
		if p.AllBots {
			if fields["bot"] != nil || fields["botId"] != nil || fields["id"] != nil {
				return nil, botErr("invalid_argument", "--all-bots takes no bot selector")
			}
			return s.setBotWorkDefaults(ctx, raw, fields)
		}
	}
	targetID := ""
	if want := firstNonempty(strings.TrimSpace(p.BotID), strings.TrimSpace(p.ID), strings.TrimSpace(p.Bot)); want != "" {
		b, err := s.botByParams(ctx, mustJSON(map[string]string{"bot": want}))
		if err != nil {
			return nil, err
		}
		targetID = botString(b, "id")
	} else if tok := strings.TrimSpace(p.CallerToolToken); tok != "" {
		if sid := s.sessionOfToolToken(tok); sid != "" {
			targetID = s.botOfChat(sid)
		}
	}
	if targetID == "" {
		return nil, botErr("invalid_argument", "Name a bot with --bot <name>, or run this from a bot's chat")
	}
	updates := map[string]any{}
	if work {
		for _, key := range []string{"codeWork", "questions"} {
			if fields[key] != nil {
				updates[key] = fields[key]
			}
		}
	}
	setupEdit := map[string]any{}
	if _, ok := fields["agent"]; ok {
		setupEdit["agent"] = strings.TrimSpace(p.Agent)
	}
	if _, ok := fields["model"]; ok {
		m := strings.TrimSpace(p.Model)
		if m == "" || strings.EqualFold(m, "default") {
			setupEdit["model"] = nil
		} else {
			setupEdit["model"] = m
		}
	}
	if _, ok := fields["effort"]; ok {
		eff := strings.TrimSpace(p.Effort)
		if eff == "" || strings.EqualFold(eff, "default") {
			setupEdit["effort"] = nil
		} else {
			setupEdit["effort"] = eff
		}
	}
	if len(setupEdit) > 0 {
		updates["setupEdit"] = setupEdit
	}
	if _, ok := fields["name"]; ok && strings.TrimSpace(p.Name) != "" {
		updates["name"] = strings.TrimSpace(p.Name)
	}
	if p.Paused != nil {
		updates["paused"] = *p.Paused
	}
	if _, ok := fields["permissionMode"]; ok {
		var pm any
		_ = json.Unmarshal(fields["permissionMode"], &pm)
		updates["permissionMode"] = pm
	}
	if len(updates) == 0 {
		return nil, botErr("invalid_argument", "Pass at least one of --agent, --model, --effort, --name or --paused")
	}
	updatePayload := map[string]any{
		"botId":   targetID,
		"updates": updates,
	}
	for _, callerKey := range []string{"callerToolToken", "callerInAgentSession", "callerTerminal", "callerTerminalToken", "botToken"} {
		if rawVal, ok := fields[callerKey]; ok {
			updatePayload[callerKey] = rawVal
		}
	}
	return s.botsUpdate(ctx, mustJSON(updatePayload))
}
