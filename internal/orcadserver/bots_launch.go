package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// botLaunch is Orca's BotLaunch ({ model?, options? }) persisted on a bot record.
// When unset (nil or empty), the bot inherits the owner's chat defaults / Settings -> Agents.
type botLaunch struct {
	Model   string            `json:"model,omitempty"`
	Options map[string]string `json:"options,omitempty"`
}

func (l *botLaunch) empty() bool {
	return l == nil || (strings.TrimSpace(l.Model) == "" && len(l.Options) == 0)
}

func (l *botLaunch) equal(other *botLaunch) bool {
	if l.empty() && other.empty() {
		return true
	}
	if l.empty() != other.empty() {
		return false
	}
	return l.Model == other.Model && maps.Equal(l.Options, other.Options)
}

func (l *botLaunch) toRecordMap() map[string]any {
	if l.empty() {
		return nil
	}
	out := map[string]any{}
	if m := strings.TrimSpace(l.Model); m != "" {
		out["model"] = m
	}
	if len(l.Options) > 0 {
		opts := make(map[string]any, len(l.Options))
		for k, v := range l.Options {
			if v != "" {
				opts[k] = v
			}
		}
		if len(opts) > 0 {
			out["options"] = opts
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// readBotLaunch decodes b["launch"] if present.
func readBotLaunch(b botRecord) *botLaunch {
	if b == nil {
		return nil
	}
	raw, ok := b["launch"].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := &botLaunch{}
	if m, ok := raw["model"].(string); ok {
		out.Model = strings.TrimSpace(m)
	}
	if optsRaw, ok := raw["options"].(map[string]any); ok {
		for k, v := range optsRaw {
			s, ok := v.(string)
			if !ok {
				continue
			}
			s = strings.TrimSpace(s)
			if s == "" || !validBotLaunchOptionKey(k) || !validBotOption(k, s) {
				continue
			}
			if out.Options == nil {
				out.Options = map[string]string{}
			}
			out.Options[k] = s
		}
	}
	if out.empty() {
		return nil
	}
	return out
}

func writeBotLaunch(b botRecord, l *botLaunch) {
	if m := l.toRecordMap(); m != nil {
		b["launch"] = m
	} else {
		delete(b, "launch")
	}
}

func validBotLaunchOptionKey(k string) bool {
	switch k {
	case "effort", "fastMode", "serviceTier":
		return true
	}
	return false
}

// parseBotLaunchValue validates a JSON-decoded `launch` payload from bots.create or bots.update.
// A nil value clears the bot's launch override (returning to chat defaults).
func parseBotLaunchValue(raw any) (*botLaunch, error) {
	if raw == nil {
		return nil, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, botErr("invalid_argument", "launch must be an object with model and/or options, or null")
	}
	for k := range obj {
		if k != "model" && k != "options" {
			return nil, botErr("invalid_argument", "Unknown launch field "+k)
		}
	}
	out := &botLaunch{}
	if mRaw, hasModel := obj["model"]; hasModel && mRaw != nil {
		m, ok := mRaw.(string)
		if !ok {
			return nil, botErr("invalid_argument", "launch.model must be a string")
		}
		m = strings.TrimSpace(m)
		if strings.EqualFold(m, "default") {
			return nil, botErr("invalid_argument", `Use null (or --model default in CLI) to reset a bot's model to chat defaults`)
		}
		if m != "" && !validBotOption("model", m) {
			return nil, botErr("invalid_argument", "Invalid model identifier")
		}
		out.Model = m
	}
	if oRaw, hasOpts := obj["options"]; hasOpts && oRaw != nil {
		optsMap, ok := oRaw.(map[string]any)
		if !ok {
			return nil, botErr("invalid_argument", "launch.options must be an object")
		}
		for k, v := range optsMap {
			if !validBotLaunchOptionKey(k) {
				return nil, botErr("invalid_argument", "Unsupported launch option "+k)
			}
			if v == nil {
				continue
			}
			s, ok := v.(string)
			if !ok {
				return nil, botErr("invalid_argument", fmt.Sprintf("launch.options.%s must be a string", k))
			}
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			if !validBotOption(k, s) {
				return nil, botErr("invalid_argument", fmt.Sprintf("Unsupported %s value %q", k, s))
			}
			if out.Options == nil {
				out.Options = map[string]string{}
			}
			out.Options[k] = s
		}
	}
	if out.empty() {
		return nil, nil
	}
	return out, nil
}

// reconcileBotLaunchCatalog validates and reconciles a botLaunch against the host's known model
// catalog for agent, pruning carried options (such as effort or fastMode) that the selected model
// does not offer, matching Orca's validateBotLaunch / reconcileCarriedOptions.
func reconcileBotLaunchCatalog(m *agentSessionManager, agent string, l *botLaunch, strictModel bool) (*botLaunch, error) {
	if l.empty() || m == nil {
		return l, nil
	}
	spec := chatAgentFor(agent)
	var cat agentwire.Catalog
	known := false
	if list, ok := m.catalogs.listed(agent); ok && len(list.Models) > 0 {
		cat, known = list, true
	} else if spec != nil && spec.seed != nil {
		seed := spec.seed()
		if len(seed.Models) > 0 {
			cat = seed
		}
	}
	if len(cat.Models) == 0 {
		return l, nil
	}
	var target *agentwire.Model
	if l.Model != "" {
		for i := range cat.Models {
			if cat.Models[i].ID == l.Model {
				target = &cat.Models[i]
				break
			}
		}
		if target == nil && known && strictModel {
			return nil, botErr("invalid_argument", fmt.Sprintf("Model %q is not offered by %s on this computer", l.Model, botAgentLabel(agent)))
		}
	} else {
		for i := range cat.Models {
			if cat.Models[i].Default {
				target = &cat.Models[i]
				break
			}
		}
	}
	if target == nil || len(l.Options) == 0 {
		return l, nil
	}
	nextOpts := maps.Clone(l.Options)
	if eff := nextOpts["effort"]; eff != "" && len(target.Efforts) > 0 {
		found := slices.ContainsFunc(target.Efforts, func(e agentwire.Choice) bool { return e.ID == eff })
		if !found {
			delete(nextOpts, "effort")
		}
	} else if eff != "" && known && len(target.Efforts) == 0 {
		delete(nextOpts, "effort")
	}
	if nextOpts["fastMode"] == "true" && (spec == nil || !spec.fast || !target.Fast) {
		delete(nextOpts, "fastMode")
	}
	out := &botLaunch{Model: l.Model}
	if len(nextOpts) > 0 {
		out.Options = nextOpts
	}
	if out.empty() {
		return nil, nil
	}
	return out, nil
}

// applyBotSetupEdit merges Orca's transient `setupEdit` ({ agent?, model?: string|null, effort?: string|null })
// onto cur's agent and launch, returning the resulting agent and launch.
func applyBotSetupEdit(m *agentSessionManager, cur botRecord, raw json.RawMessage) (agent string, launch *botLaunch, agentGiven bool, err error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return "", nil, false, botErr("invalid_argument", "setupEdit must be an object")
	}
	for k := range fields {
		if k != "agent" && k != "model" && k != "effort" {
			return "", nil, false, botErr("invalid_argument", "Unknown setupEdit field "+k)
		}
	}
	curAgent := botString(cur, "agent")
	agent = curAgent
	if aRaw, ok := fields["agent"]; ok {
		var a string
		if json.Unmarshal(aRaw, &a) != nil {
			return "", nil, false, botErr("invalid_argument", "setupEdit.agent must be a string")
		}
		a = strings.TrimSpace(a)
		if !isBotAgent(a) {
			return "", nil, false, botErr("invalid_argument", "Bots run on "+botAgentsText()+" in GOrca")
		}
		agent = a
		agentGiven = true
	}
	if agent == curAgent {
		launch = readBotLaunch(cur)
	}
	if launch == nil {
		launch = &botLaunch{}
	} else {
		launch = &botLaunch{Model: launch.Model, Options: maps.Clone(launch.Options)}
	}
	if mRaw, ok := fields["model"]; ok {
		if string(mRaw) == "null" {
			launch.Model = ""
		} else {
			var model string
			if json.Unmarshal(mRaw, &model) != nil {
				return "", nil, false, botErr("invalid_argument", "setupEdit.model must be a string or null")
			}
			model = strings.TrimSpace(model)
			if model == "" || strings.EqualFold(model, "default") {
				launch.Model = ""
			} else {
				if !validBotOption("model", model) {
					return "", nil, false, botErr("invalid_argument", "Invalid model identifier")
				}
				launch.Model = model
			}
		}
	}
	if eRaw, ok := fields["effort"]; ok {
		if string(eRaw) == "null" {
			delete(launch.Options, "effort")
		} else {
			var effort string
			if json.Unmarshal(eRaw, &effort) != nil {
				return "", nil, false, botErr("invalid_argument", "setupEdit.effort must be a string or null")
			}
			effort = strings.TrimSpace(effort)
			if effort == "" || strings.EqualFold(effort, "default") {
				delete(launch.Options, "effort")
			} else {
				if !validBotOption("effort", effort) {
					return "", nil, false, botErr("invalid_argument", fmt.Sprintf("Unsupported effort %q", effort))
				}
				if launch.Options == nil {
					launch.Options = map[string]string{}
				}
				launch.Options["effort"] = effort
			}
		}
	}
	launch, err = reconcileBotLaunchCatalog(m, agent, launch, false)
	if err != nil {
		return "", nil, false, err
	}
	return agent, launch, agentGiven, nil
}

// seedBotSessionLaunchOptions applies b's launch (model, effort, fastMode, serviceTier) onto rec.
func seedBotSessionLaunchOptions(rec *persistedAgentSession, b botRecord) bool {
	l := readBotLaunch(b)
	if l.empty() {
		return false
	}
	if l.Model != "" && validBotOption("model", l.Model) {
		setSessionOption(rec, "model", l.Model)
	}
	for _, k := range []string{"effort", "fastMode", "serviceTier"} {
		if v := l.Options[k]; v != "" && validBotOption(k, v) {
			setSessionOption(rec, k, v)
		}
	}
	return true
}

// syncBotLaunchOptions propagates a bot's updated launch (model, effort, fastMode) to its open
// Home Chat and non-retired chats so their next turn runs on the new setup, matching Orca's syncBotLaunchOptions.
func (s *runtimeServer) syncBotLaunchOptions(ctx context.Context, botID string) {
	if s == nil || botID == "" {
		return
	}
	s.botLaunchSyncMu.Lock()
	defer s.botLaunchSyncMu.Unlock()
	m := s.agentSessions
	if m == nil {
		return
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return
	}
	_, b := findBot(bots, botID)
	if b == nil {
		return
	}
	agent := botString(b, "agent")
	l := readBotLaunch(b)

	m.mu.Lock()
	defer m.mu.Unlock()
	for sid, rec := range m.sessions {
		if rec == nil || rec.Bot == nil || rec.Bot.BotID != botID || rec.Bot.Retired || rec.Bot.LookAround || rec.Bot.AutomationRun || rec.Bot.GroupID != "" {
			continue
		}
		if rec.Agent != agent {
			continue
		}
		if l == nil {
			setSessionOption(rec, "model", "")
			setSessionOption(rec, "effort", "")
			setSessionOption(rec, "fastMode", "")
			setSessionOption(rec, "serviceTier", "")
		} else {
			setSessionOption(rec, "model", l.Model)
			setSessionOption(rec, "effort", l.Options["effort"])
			if st := l.Options["serviceTier"]; st != "" {
				setSessionOption(rec, "serviceTier", st)
				setSessionOption(rec, "fastMode", "")
			} else {
				setSessionOption(rec, "serviceTier", "")
				setSessionOption(rec, "fastMode", l.Options["fastMode"])
			}
		}
		rec.Sequence++
		m.markOptionsDirtyLocked(sid)
		m.publishLocked(sid)
		_ = m.saveSessionLocked(rec)
	}
}

// keepSessionPicksOnBotAsync runs keepSessionPicksOnBot off the request path. It counts as bot
// work, so a stopping server waits for the save before it closes the profile.
func (s *runtimeServer) keepSessionPicksOnBotAsync(ctx context.Context, botID, sessionAgent string, picks map[string]string) {
	s.botWork.Add(1)
	go func() {
		defer s.botWork.Done()
		s.keepSessionPicksOnBot(context.WithoutCancel(ctx), botID, sessionAgent, picks)
	}()
}

// keepSessionPicksOnBot saves model / effort / fastMode picks made inside a bot chat's composer
// back onto the bot record's `launch`, matching Orca's keepSessionPicksOnBot.
func (s *runtimeServer) keepSessionPicksOnBot(ctx context.Context, botID, sessionAgent string, picks map[string]string) {
	if s == nil || botID == "" || len(picks) == 0 {
		return
	}
	hasRelevant := false
	for k := range picks {
		if k == "model" || validBotLaunchOptionKey(k) {
			hasRelevant = true
			break
		}
	}
	if !hasRelevant {
		return
	}
	s.botLaunchSyncMu.Lock()
	defer s.botLaunchSyncMu.Unlock()
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		return
	}
	_, cur := findBot(bots, botID)
	if cur == nil || botString(cur, "agent") != sessionAgent {
		return
	}
	prev := readBotLaunch(cur)
	next := &botLaunch{}
	if prev != nil {
		next.Model = prev.Model
		next.Options = maps.Clone(prev.Options)
	}
	for k, v := range picks {
		v = strings.TrimSpace(v)
		switch k {
		case "model":
			next.Model = v
		case "effort", "fastMode", "serviceTier":
			if v == "" || (k == "fastMode" && v == "false") || (k == "serviceTier" && v == "default") {
				delete(next.Options, k)
			} else {
				if next.Options == nil {
					next.Options = map[string]string{}
				}
				next.Options[k] = v
			}
		}
	}
	next, _ = reconcileBotLaunchCatalog(s.agentSessions, sessionAgent, next, false)
	if prev.equal(next) {
		return
	}
	updated := cloneBot(cur)
	writeBotLaunch(updated, next)
	updated["updatedAt"] = nowMillis()
	_ = s.mutateBotDomains(ctx, func(d *botDomains) error {
		return d.replaceBot(botID, updated)
	})
	s.emitClientEvent(struct {
		Type string `json:"type"`
	}{Type: "botsChanged"})
}
