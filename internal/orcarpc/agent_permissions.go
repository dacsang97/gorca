package orcarpc

import (
	"context"
	"maps"
	"slices"
	"strings"
)

// Canonical chat & bot permission modes matching Orca's AgentChatPermissionMode
// and AgentPermissionChoice ('own' | AgentChatPermissionMode).
const (
	PermOwn         = "own"
	PermAsk         = "ask"
	PermAcceptEdits = "accept-edits"
	PermAuto        = "auto"
	PermFullAccess  = "full-access"
	PermPlan        = "plan" // legacy GOrca Claude mode preserved on old records until changed
)

// AgentChatPermissionModesList is Orca's ordered set of chat permission modes.
var AgentChatPermissionModesList = []string{PermAsk, PermAcceptEdits, PermAuto, PermFullAccess}

// AgentPermissionChoicesList is Orca's ordered set of host permission choices.
var AgentPermissionChoicesList = []string{PermOwn, PermAsk, PermAcceptEdits, PermAuto, PermFullAccess}

// BotAgents lists the structured chat agents a GOrca bot can run on, in Orca's priority order.
var BotAgents = []string{"claude", "codex", "antigravity", "pi", "omp"}

// BotAgentLabel returns the display name of a bot agent.
func BotAgentLabel(agent string) string {
	switch agent {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "antigravity":
		return "Antigravity"
	case "pi":
		return "Pi"
	case "omp":
		return "Oh My Pi"
	}
	return AgentCLIName(agent)
}

// BotAgentShortLabel returns the short display name of a bot agent.
func BotAgentShortLabel(agent string) string {
	switch agent {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "antigravity":
		return "Antigravity"
	case "pi":
		return "Pi"
	case "omp":
		return "Oh My Pi"
	}
	return AgentCLIName(agent)
}

// ChatAsksNoApprovals reports whether an agent runs without approval prompts
// and therefore always operates in Full access (e.g. Pi, Augment).
func ChatAsksNoApprovals(agent string) bool {
	switch strings.TrimSpace(agent) {
	case "pi", "aug":
		return true
	}
	return false
}

// AgentChatPermissionModes returns the permission modes supported by agent's
// structured chat driver, matching Orca's AGENT_CHAT_PERMISSION_MODES_BY_AGENT.
// Returns nil when ChatAsksNoApprovals(agent) is true.
func AgentChatPermissionModes(agent string) []string {
	switch strings.TrimSpace(agent) {
	case "pi", "aug":
		return nil
	case "claude", "antigravity", "qwen-code", "devin", "codebuddy":
		return []string{PermAsk, PermAcceptEdits, PermAuto, PermFullAccess}
	case "codex", "copilot", "kimi", "goose", "droid":
		return []string{PermAsk, PermAuto, PermFullAccess}
	case "hermes":
		return []string{PermAsk, PermAcceptEdits, PermFullAccess}
	case "omp", "opencode", "opencode2", "grok", "cursor", "kiro", "kilo", "mimo-code", "gemini", "cline", "dsh", "qoder-cn":
		return []string{PermAsk, PermFullAccess}
	default:
		return []string{PermAsk, PermFullAccess}
	}
}

// NormalizeBotPermissionMode maps both Orca canonical spellings and older GOrca
// wire spellings onto canonical mode identifiers. Empty string means unset (Default).
func NormalizeBotPermissionMode(raw string) string {
	switch strings.TrimSpace(raw) {
	case "":
		return ""
	case "own":
		return PermOwn
	case "ask", "default":
		return PermAsk
	case "accept-edits", "acceptEdits":
		return PermAcceptEdits
	case "auto":
		return PermAuto
	case "full-access", "yolo", "bypassPermissions":
		return PermFullAccess
	case "plan":
		return PermPlan
	default:
		return strings.TrimSpace(raw)
	}
}

// IsAgentChatPermissionMode reports whether mode is one of Orca's 4 chat permission modes.
func IsAgentChatPermissionMode(mode string) bool {
	return slices.Contains(AgentChatPermissionModesList, NormalizeBotPermissionMode(mode))
}

// IsAgentPermissionChoice reports whether choice is 'own' or one of the 4 chat permission modes.
func IsAgentPermissionChoice(choice string) bool {
	n := NormalizeBotPermissionMode(choice)
	return n == PermOwn || slices.Contains(AgentChatPermissionModesList, n)
}

// SavedChatPermissionMode clamps a stored or configured mode to what agent supports,
// falling back safely to PermAsk (never widening access), matching Orca's savedChatPermissionMode.
func SavedChatPermissionMode(agent, mode string) string {
	if ChatAsksNoApprovals(agent) {
		return PermFullAccess
	}
	n := NormalizeBotPermissionMode(mode)
	if n == PermOwn {
		return PermOwn
	}
	supported := AgentChatPermissionModes(agent)
	if slices.Contains(supported, n) {
		return n
	}
	return PermAsk
}

// AgentPermissions holds a host's global and per-agent permission settings
// from Settings -> Agents (agentPermissionDefault, agentPermissionOverrides, defaultTuiAgent).
type AgentPermissions struct {
	// Default is "own", "ask", "accept-edits", "auto", or "full-access".
	Default string
	// PerAgent maps agent ID -> explicit override choice.
	PerAgent map[string]string
	// DefaultAgent is the host's preferred default agent (defaultTuiAgent), if set.
	DefaultAgent string
}

// Clone returns a deep copy of p.
func (p AgentPermissions) Clone() AgentPermissions {
	p.PerAgent = maps.Clone(p.PerAgent)
	return p
}

// ResolvedChatPermission is the effective permission mode for an agent under host settings.
type ResolvedChatPermission struct {
	// Choice is "own", "ask", "accept-edits", "auto", or "full-access".
	Choice string
	// FellBackFrom names the configured mode when agent does not offer it and clamped to "ask".
	FellBackFrom string
	// NoApprovals reports that agent never asks approvals and always runs in Full access.
	NoApprovals bool
	// FromAgent reports whether Choice came from a per-agent override rather than Default.
	FromAgent bool
}

// ResolveNewChatPermission computes the default starting permission for agent from host settings,
// matching Orca's resolveNewChatPermissionForSettings.
func ResolveNewChatPermission(agent string, perms AgentPermissions) ResolvedChatPermission {
	if ChatAsksNoApprovals(agent) {
		return ResolvedChatPermission{Choice: PermFullAccess, NoApprovals: true}
	}
	configured := NormalizeBotPermissionMode(perms.Default)
	fromAgent := false
	if over, ok := perms.PerAgent[agent]; ok && IsAgentPermissionChoice(over) {
		configured = NormalizeBotPermissionMode(over)
		fromAgent = true
	}
	if !IsAgentPermissionChoice(configured) {
		configured = PermAsk
	}
	choice := SavedChatPermissionMode(agent, configured)
	fellBack := ""
	if configured != PermOwn && IsAgentChatPermissionMode(configured) && choice != configured {
		fellBack = configured
	}
	return ResolvedChatPermission{
		Choice:       choice,
		FellBackFrom: fellBack,
		FromAgent:    fromAgent,
	}
}

// PermissionModeLabel returns Orca's human-readable label for a permission mode.
func PermissionModeLabel(mode string) string {
	switch NormalizeBotPermissionMode(mode) {
	case PermOwn:
		return "Own settings"
	case PermAcceptEdits:
		return "Accept edits"
	case PermAuto:
		return "Approve for me"
	case PermFullAccess:
		return "Full access"
	case PermPlan:
		return "Plan"
	default:
		return "Ask for approval"
	}
}

// PermissionModeDescription returns Orca's agent-aware description for a permission mode.
func PermissionModeDescription(agent, mode string) string {
	switch NormalizeBotPermissionMode(mode) {
	case PermOwn:
		return "Uses " + BotAgentShortLabel(agent) + "’s own permission settings."
	case PermAcceptEdits:
		if agent == "antigravity" {
			return "Allow workspace file edits without asking. Commands still ask."
		}
		return "Allow file edits in the workspace. Commands and outside actions still ask."
	case PermAuto:
		if agent == "codex" {
			return "Write inside the workspace and review low-risk commands automatically."
		}
		return "Approve routine workspace edits and safe commands automatically; risky actions still ask."
	case PermFullAccess:
		return "Run commands, edit files anywhere and read URLs without asking."
	case PermPlan:
		return "Read and plan without making changes."
	default:
		if agent == "omp" {
			return "Oh My Pi asks before each tool call, including reads and file edits."
		}
		if agent == "codex" {
			return "Read-only sandbox; asks before editing files or running commands."
		}
		return "Ask before running tools or making changes."
	}
}

// ParseAgentPermissions extracts AgentPermissions from a raw settings map.
func ParseAgentPermissions(settings map[string]any) AgentPermissions {
	out := AgentPermissions{
		Default:  PermAsk,
		PerAgent: map[string]string{},
	}
	if def, ok := settings["agentPermissionDefault"].(string); ok && IsAgentPermissionChoice(def) {
		out.Default = NormalizeBotPermissionMode(def)
	} else if legacy, ok := settings["nativeChatPermissionMode"].(string); ok && IsAgentChatPermissionMode(legacy) {
		out.Default = NormalizeBotPermissionMode(legacy)
	}
	if rawOver, ok := settings["agentPermissionOverrides"].(map[string]any); ok {
		for k, v := range rawOver {
			if s, ok := v.(string); ok && IsAgentPermissionChoice(s) {
				out.PerAgent[k] = NormalizeBotPermissionMode(s)
			}
		}
	}
	if da, ok := settings["defaultTuiAgent"].(string); ok {
		out.DefaultAgent = strings.TrimSpace(da)
	}
	return out
}

// AgentPermissions reads the host's permission settings from settings.get.
func (c *Client) AgentPermissions(ctx context.Context) (AgentPermissions, error) {
	var result struct {
		Settings map[string]any `json:"settings"`
	}
	if err := c.Call(ctx, "settings.get", map[string]any{}, &result); err != nil {
		return AgentPermissions{Default: PermAsk, PerAgent: map[string]string{}}, err
	}
	return ParseAgentPermissions(result.Settings), nil
}

// SetAgentPermissions saves global and per-agent permission defaults via settings.update.
func (c *Client) SetAgentPermissions(ctx context.Context, perms AgentPermissions) error {
	def := NormalizeBotPermissionMode(perms.Default)
	if !IsAgentPermissionChoice(def) {
		def = PermAsk
	}
	overrides := make(map[string]string, len(perms.PerAgent))
	for agent, choice := range perms.PerAgent {
		if IsAgentPermissionChoice(choice) {
			overrides[agent] = NormalizeBotPermissionMode(choice)
		}
	}
	patch := map[string]any{
		"agentPermissionDefault":   def,
		"agentPermissionOverrides": overrides,
	}
	if perms.DefaultAgent != "" {
		patch["defaultTuiAgent"] = perms.DefaultAgent
	}
	return c.SettingsUpdate(ctx, patch)
}
