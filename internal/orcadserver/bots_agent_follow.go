package orcadserver

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// A bot's chats run on the bot's agent. A chat that still has another one (the bot's agent changed
// in Settings, or the chat was brought over that way) moves through the chat's own agent switch: a
// new conversation that keeps the history and is owed an excerpt of it.

// botChatMayFollow reports whether a chat can be moved now: an open bot chat between turns, with
// no pick of its owner's waiting and no question of its agent's unanswered. A look-around chat
// keeps the agent it was made with.
func botChatMayFollow(rec *persistedAgentSession) bool {
	if rec == nil || rec.Bot == nil || rec.Bot.Retired || rec.Bot.LookAround || rec.Bot.Stopping || rec.Bot.ActiveAutomationRunID != "" ||
		rec.StagedTarget != nil || rec.Status == "running" || rec.AwaitingTurnEnd {
		return false
	}
	for _, prompt := range rec.PendingPrompts {
		if !prompt.Resolved {
			return false
		}
	}
	return true
}

// followBotAgentHeld moves a bot chat onto its bot's agent. A group member chat always runs it; a
// Home or side chat keeps an agent its owner picked there until the bot's agent changes. Callers
// hold the chat's turn mutex.
func (m *agentSessionManager) followBotAgentHeld(ctx context.Context, sid string) *orcarpc.RPCError {
	if m.server == nil {
		return nil
	}
	m.mu.Lock()
	rec := m.sessions[sid]
	if !botChatMayFollow(rec) {
		m.mu.Unlock()
		return nil
	}
	botID, path, wtID, addDirs := rec.Bot.BotID, rec.WorktreePath, rec.WorktreeID, slices.Clone(rec.AddDirs)
	m.mu.Unlock()
	bots, err := m.server.readBots(ctx)
	if err != nil {
		return nil // the turn itself refuses a bot that cannot be read
	}
	_, b := findBot(bots, botID)
	want := botString(b, "agent")
	if !isBotAgent(want) || m.server.sessionFolderIsOrcas(path, wtID, addDirs) {
		return nil
	}
	// settle records an agent already right, or one the owner picked, and reports whether there is
	// nothing to move. Callers hold m.mu.
	settle := func() bool {
		if !botChatMayFollow(rec) {
			return true
		}
		if rec.Agent == want {
			if rec.Bot.AgentFollowed != want {
				rec.Bot.AgentFollowed = want
				_ = m.saveSessionLocked(rec)
			}
			return true
		}
		return rec.Bot.GroupID == "" && rec.Bot.AgentFollowed == want
	}
	m.mu.Lock()
	rec = m.sessions[sid]
	done := settle()
	m.mu.Unlock()
	if done {
		return nil
	}
	spec := chatAgentFor(want)
	if _, found := m.resolveAgentBinary(want); spec == nil || !found {
		return rpcError("provider_unavailable", chatAgentLabel(want)+", this bot's agent, wasn't found on this computer. Install it, or change the bot's agent in its Settings.")
	}
	// The agent the chat leaves owes no work: its process ends before the chat changes hands.
	m.retireRelay(ctx, sid, filepath.Join(m.relayRoot, sid))
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec = m.sessions[sid]; settle() {
		return nil
	}
	options := map[string]string{}
	listed, known := m.catalogs.listed(want)
	if l := readBotLaunch(b); !l.empty() {
		if l.Model != "" && (!known || catalogModelLabel(listed, l.Model) != "") {
			options["model"] = l.Model
		}
		if eff := l.Options["effort"]; eff != "" {
			options["effort"] = eff
		}
		if fm := l.Options["fastMode"]; fm != "" {
			options["fastMode"] = fm
		}
	} else if model, effort := m.botModelLocked(botID, want); model != "" && (!known || catalogModelLabel(listed, model) != "") {
		options["model"] = model
		if effort != "" {
			options["effort"] = effort
		}
	}
	now := time.Now().UnixMilli()
	m.commitSwitchLocked(rec, &stagedChatTarget{Agent: want, Options: options}, spec, now)
	// The bot's permission, never whatever the old chat carried.
	mode := m.server.resolveBotRuntimePermissionMode(ctx, b)
	if spec.permissions != nil && !slices.Contains(spec.permissions, chatPermission(mode)) {
		mode = "default"
	}
	rec.Options["permissionMode"] = mode
	rec.Bot.AgentFollowed = want
	rec.Sequence++
	rec.UpdatedAt = now
	m.publishLocked(sid)
	_ = m.saveSessionLocked(rec)
	return nil
}

// botModelLocked is the model and effort the bot's chats on agent run on. GOrca keeps a bot's
// choice in its chats: the last one picked, else its Home Chat's, else its newest other chat's. A
// room's member chat is its room's own choice. Callers hold m.mu.
func (m *agentSessionManager) botModelLocked(botID, agent string) (model, effort string) {
	var best *persistedAgentSession
	rank := func(r *persistedAgentSession) [3]int64 {
		home := int64(0)
		if r.Bot.Home && !r.Bot.Retired {
			home = 1
		}
		return [3]int64{r.Bot.ModelPickedAt, home, r.UpdatedAt}
	}
	for _, r := range m.sessions {
		if r.Bot == nil || r.Bot.BotID != botID || r.Bot.GroupID != "" || r.Bot.LookAround || r.Bot.AutomationRun || r.Agent != agent {
			continue
		}
		if id := strings.TrimSpace(r.Options["model"]); id == "" || !validBotOption("model", id) {
			continue
		}
		if best != nil {
			a, b := rank(r), rank(best)
			if slices.Compare(a[:], b[:]) <= 0 {
				continue
			}
		}
		best = r
	}
	if best == nil {
		return "", ""
	}
	return best.Options["model"], best.Options["effort"]
}

// followBotChats moves a bot's idle chats ("" for every bot's) onto the bot's agent, Home Chats
// first so that member chats take the model the Home runs. A chat in a turn moves before its next.
func (s *runtimeServer) followBotChats(ctx context.Context, botID string) {
	m := s.agentSessions
	if m == nil {
		return
	}
	var homes, others []string
	m.mu.Lock()
	for sid, rec := range m.sessions {
		switch {
		case rec.Bot == nil || rec.Bot.Retired || botID != "" && rec.Bot.BotID != botID:
		case rec.Bot.Home:
			homes = append(homes, sid)
		default:
			others = append(others, sid)
		}
	}
	m.mu.Unlock()
	for _, sid := range append(homes, others...) {
		mu := m.sessionTurnMutex(sid)
		mu.Lock()
		if err := m.followBotAgentHeld(ctx, sid); err != nil {
			s.logDiag("bot_agent_follow_failed", map[string]any{"sessionId": sid, "error": err.Message})
		}
		mu.Unlock()
	}
}
