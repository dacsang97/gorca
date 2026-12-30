package orcadserver

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

type botWorkSettings struct {
	Code      string
	Questions string
	Intro     json.RawMessage
}

func validBotWorkChoice(key string, value any) bool {
	switch key {
	case "codeWork":
		return value == "workers" || value == "self"
	case "questions":
		return value == "needs-you" || value == "chat"
	}
	return false
}

func (s *runtimeServer) readBotWorkSettings(ctx context.Context) (work botWorkSettings) {
	if store := s.catalog.currentStore(); store != nil {
		if raw, err := store.ReadRawDomain(ctx, "settings"); err == nil {
			var fields map[string]json.RawMessage
			if json.Unmarshal(raw, &fields) == nil {
				_ = json.Unmarshal(fields["botCodeWork"], &work.Code)
				_ = json.Unmarshal(fields["botQuestions"], &work.Questions)
				work.Intro = fields["botWorkIntro"]
			}
		}
	}
	return work
}

func (w botWorkSettings) choices(b botRecord) (codeWork, questions string) {
	codeWork, questions = w.Code, w.Questions
	if validBotWorkChoice("codeWork", b["codeWork"]) {
		codeWork = botString(b, "codeWork")
	} else if !validBotWorkChoice("codeWork", codeWork) {
		codeWork = "workers"
	}
	if validBotWorkChoice("questions", b["questions"]) {
		questions = botString(b, "questions")
	} else if !validBotWorkChoice("questions", questions) {
		questions = "needs-you"
	}
	return
}

func (s *runtimeServer) botWorkChoices(b map[string]any) (codeWork, questions string) {
	if validBotWorkChoice("codeWork", b["codeWork"]) && validBotWorkChoice("questions", b["questions"]) {
		return botString(b, "codeWork"), botString(b, "questions")
	}
	return s.readBotWorkSettings(context.Background()).choices(b)
}

func parseBotWorkIntro(raw json.RawMessage) (topics []string, card bool) {
	if string(raw) == `"card"` {
		return nil, true
	}
	if json.Unmarshal(raw, &topics) != nil {
		return nil, false
	}
	for _, topic := range topics {
		if topic != "codeWork" && topic != "questions" {
			return nil, false
		}
	}
	return topics, false
}

func (s *runtimeServer) botWorkOwnerCall(ctx context.Context, raw json.RawMessage) error {
	var caller struct {
		BotToken string `json:"botToken"`
		Terminal string `json:"callerTerminal"`
	}
	if json.Unmarshal(raw, &caller) != nil {
		return botErr("invalid_argument", "Invalid caller")
	}
	if caller.BotToken != "" || caller.Terminal != "" {
		return botErr("forbidden", "Only the owner may change how bots work")
	}
	_, err := s.itemOwnerCall(ctx, raw)
	return err
}

func (s *runtimeServer) validateBotWorkPatch(ctx context.Context, raw json.RawMessage, patch map[string]json.RawMessage) error {
	if err := s.botWorkOwnerCall(ctx, raw); err != nil {
		return err
	}
	for key, topic := range map[string]string{"botCodeWork": "codeWork", "botQuestions": "questions"} {
		if v := patch[key]; v != nil && string(v) != "null" {
			var choice string
			if json.Unmarshal(v, &choice) != nil || !validBotWorkChoice(topic, choice) {
				return botErr("invalid_argument", "Invalid value for "+key)
			}
		}
	}
	if v := patch["botWorkIntro"]; v != nil && string(v) != "null" {
		if topics, card := parseBotWorkIntro(v); !card && topics == nil {
			return botErr("invalid_argument", "Invalid botWorkIntro")
		}
	}
	return nil
}

func (s *runtimeServer) setBotWorkDefaults(ctx context.Context, raw json.RawMessage, fields map[string]json.RawMessage) (any, error) {
	patch := map[string]json.RawMessage{}
	for key, topic := range map[string]string{"botCodeWork": "codeWork", "botQuestions": "questions"} {
		if v := fields[topic]; v != nil {
			if string(v) == "null" {
				return nil, botErr("invalid_argument", "--all-bots requires an explicit choice")
			}
			patch[key] = v
		}
	}
	if err := s.validateBotWorkPatch(ctx, raw, patch); err != nil {
		return nil, err
	}
	out, rpcErr := s.catalog.dispatchSettings(ctx, localrpc.Request{Method: "settings.update", Params: mustJSON(patch)})
	if rpcErr != nil {
		return nil, botErr(rpcErr.Code, rpcErr.Message)
	}
	return out, nil
}

// Decide once, before a new user's first item or worker can make them look like a returning user.
func (s *runtimeServer) botWorkIntro(ctx context.Context, w botWorkSettings, bots []botRecord) any {
	topics, card := parseBotWorkIntro(w.Intro)
	chosenCode, chosenQuestions := validBotWorkChoice("codeWork", w.Code), validBotWorkChoice("questions", w.Questions)
	for _, b := range bots {
		if chosenCode && chosenQuestions {
			break
		}
		if shares, _ := b["shares"].([]any); len(shares) > 0 {
			continue
		}
		chosenCode = chosenCode || validBotWorkChoice("codeWork", b["codeWork"])
		chosenQuestions = chosenQuestions || validBotWorkChoice("questions", b["questions"])
	}
	if card && !chosenCode && !chosenQuestions {
		return "card"
	}
	before := len(topics)
	if chosenCode && !slices.Contains(topics, "codeWork") {
		topics = append(topics, "codeWork")
	}
	if chosenQuestions && !slices.Contains(topics, "questions") {
		topics = append(topics, "questions")
	}
	if topics != nil && len(topics) == before {
		return topics
	}
	var next any = topics
	store := s.catalog.currentStore()
	if store == nil || len(bots) == 0 && topics == nil {
		return []string{}
	}
	profileID := store.ActiveProfileID()
	if topics == nil {
		next = []string{}
		db, present, err := s.botItemsDBIfPresent()
		if err != nil {
			return next
		}
		if present {
			var used bool
			if db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM items) OR EXISTS(SELECT 1 FROM bot_work)`).Scan(&used) != nil {
				return next
			}
			if used {
				next = "card"
			}
		}
	}
	// Never overwrite a concurrent dismissal. A failed write leaves the decision for the next list.
	_, _ = store.MutateDomainsForProfile(ctx, profileID, []string{"settings"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		settings := map[string]json.RawMessage{}
		if len(cur["settings"]) > 0 {
			if err := json.Unmarshal(cur["settings"], &settings); err != nil {
				return nil, err
			}
		}
		if string(settings["botWorkIntro"]) != string(w.Intro) {
			return nil, nil
		}
		if settings == nil {
			settings = map[string]json.RawMessage{}
		}
		settings["botWorkIntro"] = mustJSON(next)
		return map[string]json.RawMessage{"settings": mustJSON(settings)}, nil
	})
	return next
}
