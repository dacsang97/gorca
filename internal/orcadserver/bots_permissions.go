package orcadserver

// A bot's permission mode lives on the bot (bots.update), never on one chat: every chat and
// automation run of the bot starts its next turn with the mode on the record. Modes:
//   - default ("Ask for approval"): every tool call the agent's own policy asks about asks the owner;
//   - acceptEdits, plan: earlier GOrca modes. A record keeps them until the owner picks again; new
//     choices offer them only where the agent really has them (Claude);
//   - full-access: the agent runs its tools without asking. Only the owner sets it, from the GOrca
//     app or a paired phone, and orcad itself asks the owner on this computer (askOwner) before
//     every raise, whoever sent the request. A look-around run never gets it.
// permissionRevision counts every change of agent or mode; only orcad writes it. A raise is saved
// only if the bot still has the revision, agent and mode it had when the owner was asked.

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
)

const botFullAccess = "full-access"

// botStoredPermissionModes are the modes a bot record may carry and run with.
var botStoredPermissionModes = map[string]bool{"default": true, "acceptEdits": true, "plan": true, botFullAccess: true}

func validStoredBotPermissionMode(mode string) bool { return botStoredPermissionModes[mode] }

// botAgentPermissionModes are the modes the owner may choose for a bot on agent: what the agent
// really does for a bot (Oh My Pi and Codex bots have no edit-only or plan mode of their own here).
func botAgentPermissionModes(agent string) []string {
	switch agent {
	case "claude":
		return []string{"default", "acceptEdits", "plan", botFullAccess}
	case "codex", "omp":
		return []string{"default", botFullAccess}
	}
	return []string{"default"}
}

// botPermissionRevision is the record's permission revision; 0 for a record from before it.
func botPermissionRevision(b botRecord) int64 {
	switch v := b["permissionRevision"].(type) {
	case float64:
		if v > 0 {
			return int64(v)
		}
	case int64:
		if v > 0 {
			return v
		}
	case int:
		if v > 0 {
			return int64(v)
		}
	}
	return 0
}

// botPermissionModeOf is the mode a record runs in: its saved mode when orcad knows it, else Ask.
func botPermissionModeOf(b botRecord) string {
	if pm := botString(b, "permissionMode"); validStoredBotPermissionMode(pm) {
		return pm
	}
	return "default"
}

// botPermissionChange is what an update does to a bot's agent and mode, worked out on the record
// as it stands.
type botPermissionChange struct {
	agentFrom, agentTo string
	modeFrom, modeTo   string
	modeGiven          bool
}

func (c botPermissionChange) changed() bool {
	return c.agentFrom != c.agentTo || c.modeFrom != c.modeTo
}

// raises: the update ends in Full access on an agent the owner has not confirmed it for.
func (c botPermissionChange) raises() bool {
	return c.modeTo == botFullAccess && (c.modeFrom != botFullAccess || c.agentFrom != c.agentTo)
}

// needsOwner: the update picks another mode or raises to Full access, so only the owner may make
// it. The agent alone (Full access dropped to Ask, or no Full access in play) keeps its old rules.
func (c botPermissionChange) needsOwner() bool {
	return (c.modeGiven && c.modeFrom != c.modeTo) || c.raises()
}

// planBotPermissionChange checks the agent and mode an update leaves the bot with. A mode the
// update names must be one its final agent offers (or the mode the bot already has, unchanged). An
// agent change away from Full access drops to Ask unless the same update asks for Full access again,
// which is then confirmed for the new agent.
func planBotPermissionChange(cur botRecord, agentRaw, modeRaw any, agentGiven, modeGiven bool) (botPermissionChange, error) {
	c := botPermissionChange{agentFrom: botString(cur, "agent"), modeFrom: botPermissionModeOf(cur)}
	c.agentTo, c.modeTo = c.agentFrom, c.modeFrom
	if agentGiven {
		if a, _ := agentRaw.(string); a != "" {
			c.agentTo = a
		}
	}
	if modeGiven {
		c.modeGiven = true
		pm := "default"
		if modeRaw != nil {
			s, ok := modeRaw.(string)
			if !ok {
				return c, botErr("invalid_argument", "Invalid permission mode")
			}
			pm = strings.TrimSpace(s)
		}
		keep := pm == botString(cur, "permissionMode") && c.agentTo == c.agentFrom
		if !keep && !slices.Contains(botAgentPermissionModes(c.agentTo), pm) {
			return c, botErr("invalid_argument", fmt.Sprintf("A %s bot runs in %s", botAgentLabel(c.agentTo), botPermissionModesText(c.agentTo)))
		}
		c.modeTo = pm
	} else if c.agentTo != c.agentFrom && (c.modeFrom == botFullAccess || !slices.Contains(botAgentPermissionModes(c.agentTo), c.modeFrom)) {
		// Another agent never inherits Full access, nor a mode it would run as something else
		// (a Claude bot's Plan would run as Codex's workspace-write default).
		c.modeTo = "default"
	}
	return c, nil
}

func botPermissionModesText(agent string) string {
	modes := botAgentPermissionModes(agent)
	names := make([]string, len(modes))
	for i, m := range modes {
		names[i] = botPermissionModeLabel(m)
	}
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

func botPermissionModeLabel(mode string) string {
	switch mode {
	case "acceptEdits":
		return "Accept edits"
	case "plan":
		return "Plan"
	case botFullAccess:
		return "Full access"
	}
	return "Ask for approval"
}

func botAgentLabel(agent string) string {
	switch agent {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "omp":
		return "Oh My Pi"
	}
	return agent
}

// botPermissionSnapshot is what the owner was asked about.
type botPermissionSnapshot struct {
	revision int64
	agent    string
	mode     string
}

func botPermissionSnapshotOf(b botRecord) botPermissionSnapshot {
	return botPermissionSnapshot{revision: botPermissionRevision(b), agent: botString(b, "agent"), mode: botPermissionModeOf(b)}
}

// botPermissionOwnerCall checks a permission change comes from the owner's app (the GOrca desktop
// or a paired phone), not an agent, a worker, a runtime or workspace credential or a bare socket.
func (s *runtimeServer) botPermissionOwnerCall(ctx context.Context, raw []byte) error {
	kind, err := s.itemOwnerCall(ctx, raw)
	if err != nil {
		return err
	}
	if kind == "app" {
		return nil
	}
	guidance := appOnlyGuidance
	if !s.hasDesktop() {
		guidance = appOnlyNoDesktop
	}
	return botErr("forbidden", "Only the owner changes a bot's permissions: "+guidance)
}

// confirmBotFullAccess asks the owner on this computer, in orcad's own dialog, to give the bot
// Full access; nil only when they allowed it.
func (s *runtimeServer) confirmBotFullAccess(ctx context.Context, b botRecord, agent string) error {
	name := botString(b, "name")
	detail := fmt.Sprintf("Give the bot %q Full access?\n\nAgent: %s\nComputer: %s\n\n"+
		"Every chat of this bot, and every automation and scheduled run it starts, will run tools without asking you first, from its next turn on: "+
		"it can run commands, edit and delete files outside the bot's folder, read URLs and reach services and files on this computer and your network.\n\n"+
		"Look around runs still only read. Choose Ask for approval again at any time to make it ask.",
		name, botAgentLabel(agent), s.botMachineLabel())
	return ownerAskError(askOwner(ctx, "Full access for "+name, "give "+name+" Full access", detail))
}

// botMachineLabel names this computer for the owner's dialog.
func (s *runtimeServer) botMachineLabel() string {
	if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
		return "this computer (" + strings.TrimSpace(host) + ")"
	}
	return "this computer"
}

// prepareBotPermissionChange runs before bots.update takes its lock: it checks who asks, and for a
// raise to Full access asks the owner with no lock held. The snapshot it returns must still match
// the record when the update is saved.
func (s *runtimeServer) prepareBotPermissionChange(ctx context.Context, raw []byte, id string, agentRaw, modeRaw any, agentGiven, modeGiven bool) (*botPermissionSnapshot, error) {
	s.botsMu.Lock()
	bots, err := s.normalizedBotsLocked(ctx)
	if err != nil {
		s.botsMu.Unlock()
		return nil, err
	}
	_, cur := findBot(bots, id)
	if cur == nil {
		s.botsMu.Unlock()
		return nil, botErr("not_found", "Bot not found")
	}
	cur = cloneBot(cur)
	s.botsMu.Unlock()
	change, err := planBotPermissionChange(cur, agentRaw, modeRaw, agentGiven, modeGiven)
	if err != nil {
		return nil, err
	}
	if !change.changed() {
		return nil, nil
	}
	if change.needsOwner() {
		if err := s.botPermissionOwnerCall(ctx, raw); err != nil {
			return nil, err
		}
	}
	snap := botPermissionSnapshotOf(cur)
	if change.raises() {
		if err := s.confirmBotFullAccess(ctx, cur, change.agentTo); err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, botErr("not_confirmed", "The request ended while you were asked")
		}
	}
	return &snap, nil
}
