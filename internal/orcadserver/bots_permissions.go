package orcadserver

// A bot's permission mode lives on the bot (bots.update), or when unset ("") inherits the host's
// Settings -> Agents permission configuration (agentPermissionDefault / agentPermissionOverrides),
// clamped safely to what the bot's agent offers (never widening access).
// Canonical Orca modes:
//   - "" / null: Default — follows Settings -> Agents for the bot's agent;
//   - ask / default ("Ask for approval"): every tool call the agent's policy asks about asks the owner;
//   - accept-edits / acceptEdits ("Accept edits"): workspace file edits run without asking;
//   - auto ("Approve for me"): routine workspace actions are reviewed/approved automatically;
//   - plan: legacy GOrca Claude read-only planning mode;
//   - full-access: the agent runs its tools without asking (always active on no-approval agents like Pi).
// permissionRevision counts every change of agent or mode; only orcad writes it.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const botFullAccess = "full-access"

// botStoredPermissionModes are the explicit modes a bot record may carry and run with.
// Note: "bypassPermissions" and "yolo" are intentionally excluded so raw CLI flags cannot bypass owner picks.
var botStoredPermissionModes = map[string]bool{
	"default":      true,
	"ask":          true,
	"acceptEdits":  true,
	"accept-edits": true,
	"auto":         true,
	"plan":         true,
	"own":          true,
	botFullAccess:  true,
}

func validStoredBotPermissionMode(mode string) bool { return botStoredPermissionModes[mode] }

// canonicalBotMode normalizes a stored or incoming bot permission mode for comparison.
func canonicalBotMode(mode string) string {
	switch strings.TrimSpace(mode) {
	case "":
		return ""
	case "default", "ask":
		return orcarpc.PermAsk
	case "acceptEdits", "accept-edits":
		return orcarpc.PermAcceptEdits
	case "auto":
		return orcarpc.PermAuto
	case "plan":
		return orcarpc.PermPlan
	case "own":
		return orcarpc.PermOwn
	case botFullAccess:
		return orcarpc.PermFullAccess
	default:
		return "__invalid__:" + mode
	}
}

// botRuntimeWireMode converts a canonical or stored mode into the low-level runtime BotMode string
// expected by agentwire drivers and turnPermissionMode ("default", "acceptEdits", "auto", "plan", "full-access", "own").
func botRuntimeWireMode(agent, mode string) string {
	if orcarpc.ChatAsksNoApprovals(agent) {
		return botFullAccess
	}
	switch canonicalBotMode(mode) {
	case orcarpc.PermFullAccess:
		return botFullAccess
	case orcarpc.PermAuto:
		if slices.Contains(botAgentCanonicalModes(agent), orcarpc.PermAuto) {
			return "auto"
		}
		return "default"
	case orcarpc.PermAcceptEdits:
		if slices.Contains(botAgentCanonicalModes(agent), orcarpc.PermAcceptEdits) {
			return "acceptEdits"
		}
		return "default"
	case orcarpc.PermPlan:
		if agent == "claude" {
			return "plan"
		}
		return "default"
	case orcarpc.PermOwn:
		return "own"
	default:
		return "default"
	}
}

// botAgentCanonicalModes returns the canonical modes an owner may explicitly pick for a bot on agent.
func botAgentCanonicalModes(agent string) []string {
	if orcarpc.ChatAsksNoApprovals(agent) {
		return []string{orcarpc.PermFullAccess}
	}
	modes := orcarpc.AgentChatPermissionModes(agent)
	if agent == "claude" {
		// Keep legacy "plan" accepted on Claude for existing GOrca workflows and tests.
		out := make([]string, 0, len(modes)+1)
		out = append(out, modes...)
		out = append(out, orcarpc.PermPlan)
		return out
	}
	return modes
}

func agentOffersBotMode(agent, mode string) bool {
	c := canonicalBotMode(mode)
	if c == "" || strings.HasPrefix(c, "__invalid__") {
		return false
	}
	return slices.Contains(botAgentCanonicalModes(agent), c)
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

// botPinnedPermissionMode returns the explicit pinned mode on b, or "" when inheriting Default.
func botPinnedPermissionMode(b botRecord) string {
	pm := strings.TrimSpace(botString(b, "permissionMode"))
	if pm != "" && validStoredBotPermissionMode(pm) {
		return pm
	}
	return ""
}

// hostAgentPermissions reads agentPermissionDefault, agentPermissionOverrides, and defaultTuiAgent
// from the active profile's settings domain.
func (s *runtimeServer) hostAgentPermissions(ctx context.Context) orcarpc.AgentPermissions {
	if s == nil {
		return orcarpc.AgentPermissions{Default: orcarpc.PermAsk, PerAgent: map[string]string{}}
	}
	store := s.catalog.currentStore()
	if store == nil {
		return orcarpc.AgentPermissions{Default: orcarpc.PermAsk, PerAgent: map[string]string{}}
	}
	raw, err := store.ReadRawDomain(ctx, "settings")
	if err != nil || len(raw) == 0 {
		return orcarpc.AgentPermissions{Default: orcarpc.PermAsk, PerAgent: map[string]string{}}
	}
	var settings map[string]any
	if json.Unmarshal(raw, &settings) != nil {
		return orcarpc.AgentPermissions{Default: orcarpc.PermAsk, PerAgent: map[string]string{}}
	}
	return orcarpc.ParseAgentPermissions(settings)
}

// resolveBotRuntimePermissionMode resolves the effective runtime BotMode for b on its configured agent.
func (s *runtimeServer) resolveBotRuntimePermissionMode(ctx context.Context, b botRecord) string {
	return s.resolveBotRuntimePermissionModeForAgent(ctx, b, botString(b, "agent"))
}

// resolveBotRuntimePermissionModeForAgent resolves the effective runtime BotMode for b when a chat
// runs on runAgent, inheriting from Settings -> Agents whenever b has no explicit pinned permissionMode.
func (s *runtimeServer) resolveBotRuntimePermissionModeForAgent(ctx context.Context, b botRecord, runAgent string) string {
	if s == nil {
		return resolveBotRuntimePermissionModeWithPerms(b, runAgent, orcarpc.AgentPermissions{Default: orcarpc.PermAsk})
	}
	return resolveBotRuntimePermissionModeWithPerms(b, runAgent, s.hostAgentPermissions(ctx))
}

func resolveBotRuntimePermissionModeWithPerms(b botRecord, runAgent string, hostPerms orcarpc.AgentPermissions) string {
	agent := firstNonempty(strings.TrimSpace(runAgent), botString(b, "agent"))
	if orcarpc.ChatAsksNoApprovals(agent) {
		return botFullAccess
	}
	if pm := botPinnedPermissionMode(b); pm != "" {
		return botRuntimeWireMode(agent, pm)
	}
	resolved := orcarpc.ResolveNewChatPermission(agent, hostPerms)
	return botRuntimeWireMode(agent, resolved.Choice)
}

// botPermissionChange is what an update does to a bot's agent and mode, worked out on the record
// as it stands.
type botPermissionChange struct {
	agentFrom, agentTo string
	modeFrom, modeTo   string // "" means Default (inherit from Settings -> Agents)
	modeGiven          bool
}

func (c botPermissionChange) changed() bool {
	return c.agentFrom != c.agentTo || canonicalBotMode(c.modeFrom) != canonicalBotMode(c.modeTo)
}

// raises: the update ends in Full access (or on a no-approval agent like Pi) on an agent the owner has not picked it for.
func (c botPermissionChange) raises() bool {
	toFull := canonicalBotMode(c.modeTo) == orcarpc.PermFullAccess || orcarpc.ChatAsksNoApprovals(c.agentTo)
	fromFull := canonicalBotMode(c.modeFrom) == orcarpc.PermFullAccess || orcarpc.ChatAsksNoApprovals(c.agentFrom)
	return toFull && (!fromFull || c.agentFrom != c.agentTo)
}

// needsOwner: the update picks another mode or raises to Full access, so only the owner may make
// it. The agent alone (Full access dropped to Ask, or no Full access in play) keeps its old rules.
func (c botPermissionChange) needsOwner() bool {
	return (c.modeGiven && canonicalBotMode(c.modeFrom) != canonicalBotMode(c.modeTo)) || c.raises()
}

// planBotPermissionChange checks the agent and mode an update leaves the bot with.
// modeRaw == nil (JSON null) clears any pinned override so the bot inherits Settings -> Agents.
func planBotPermissionChange(cur botRecord, agentRaw, modeRaw any, agentGiven, modeGiven bool) (botPermissionChange, error) {
	c := botPermissionChange{agentFrom: botString(cur, "agent"), modeFrom: botPinnedPermissionMode(cur)}
	c.agentTo, c.modeTo = c.agentFrom, c.modeFrom
	if agentGiven {
		if a, _ := agentRaw.(string); a != "" {
			c.agentTo = a
		}
	}
	if modeGiven {
		c.modeGiven = true
		if modeRaw == nil {
			// Reset to Default (inherit from Settings -> Agents).
			c.modeTo = ""
			return c, nil
		}
		s, ok := modeRaw.(string)
		if !ok {
			return c, botErr("invalid_argument", "Invalid permission mode")
		}
		pm := strings.TrimSpace(s)
		if pm == "" {
			c.modeTo = ""
			return c, nil
		}
		if !validStoredBotPermissionMode(pm) {
			return c, botErr("invalid_argument", fmt.Sprintf("A %s bot runs in %s", botAgentLabel(c.agentTo), botPermissionModesText(c.agentTo)))
		}
		keep := canonicalBotMode(pm) == canonicalBotMode(botString(cur, "permissionMode")) && c.agentTo == c.agentFrom && botString(cur, "permissionMode") != ""
		if !keep && !agentOffersBotMode(c.agentTo, pm) {
			return c, botErr("invalid_argument", fmt.Sprintf("A %s bot runs in %s", botAgentLabel(c.agentTo), botPermissionModesText(c.agentTo)))
		}
		c.modeTo = pm
	} else if c.agentTo != c.agentFrom && c.modeFrom != "" {
		// Another agent never inherits Full access, nor a pinned mode it does not offer.
		// If cur had an explicit pinned mode that cannot carry over, drop to "default" (Ask).
		if canonicalBotMode(c.modeFrom) == orcarpc.PermFullAccess || !agentOffersBotMode(c.agentTo, c.modeFrom) {
			c.modeTo = "default"
		}
	}
	return c, nil
}

func botPermissionModesText(agent string) string {
	modes := botAgentCanonicalModes(agent)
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
	return orcarpc.PermissionModeLabel(mode)
}

func botAgentLabel(agent string) string {
	return orcarpc.BotAgentShortLabel(agent)
}

// isBotPermissionPersonCaller mirrors Orca's isPersonRpcCaller (rpc-caller-identity.ts):
// the local recognized GOrca desktop, a paired phone, or a paired remote desktop (including
// Orca-migrated pairings without the GOrca-only "owner-app" grant), excluding CLI callers
// declaring caller.orca-cli.v1 and this computer's own loopback WebSocket runtime credential.
func (s *runtimeServer) isBotPermissionPersonCaller(ctx context.Context) bool {
	p, _ := ctx.Value(rpcPrincipalKey{}).(*paired.Principal)
	if p != nil {
		if p.HasCapability(orcarpc.CLIAgentCallerClientCapability) || p.HasGrant(paired.GrantTerminalOffer) {
			return false
		}
		if appGrade(p) {
			return true
		}
		if p.Scope == "runtime" {
			if p.PairingReach == "network" {
				return true
			}
			if p.PairingReach == "" && p.DeviceID != "" && p.SourceClass != "loopback" {
				return true
			}
		}
		return false
	}
	return fromDesktopApp(ctx) || s.isDesktopPeer(ctx)
}

// botPermissionOwnerCall checks a permission change comes from a person's app (the local GOrca
// desktop, a paired phone, or a paired remote desktop), not an agent, a worker, a CLI connection
// (local socket or paired caller.orca-cli.v1), or this computer's loopback runtime credential.
func (s *runtimeServer) botPermissionOwnerCall(ctx context.Context, raw []byte) error {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return err
	}
	if s.isBotPermissionPersonCaller(ctx) {
		return nil
	}
	guidance := strings.TrimPrefix(appOnlyGuidance, "Only the owner does this: ")
	if !s.hasDesktop() {
		guidance = strings.TrimPrefix(appOnlyNoDesktop, "Only the owner does this, and ")
	}
	return botErr("forbidden", "Only the owner changes a bot's permissions: "+guidance)
}
