package orcadserver

import (
	"context"
	"encoding/json"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// A setup replaces the launch even on the same agent. Only a fresh chat can use it.
type automationBotAgentSetup struct {
	Agent  string     `json:"agent"`
	Launch *botLaunch `json:"launch,omitempty"`
}

// Mark the session before it is saved or made available to bot settings sync.
type botAutomationSession struct {
	runID string
	setup *automationBotAgentSetup
}

func (t automationBotTarget) ownSetup() *automationBotAgentSetup {
	if t.RunsIn == "new" && t.AgentSetup != nil && isBotAgent(t.AgentSetup.Agent) {
		return t.AgentSetup
	}
	return nil
}

func (t automationBotTarget) agent(inherited string) string {
	if own := t.ownSetup(); own != nil {
		return own.Agent
	}
	return inherited
}

func chatRunAgentSetupRefusal() *orcarpc.RPCError {
	return rpcError("invalid_argument", "A run in a chat continues on that chat's agent, so --agent, --model and --effort need --runs-in new.")
}

func parseAutomationBotAgentSetup(raw json.RawMessage) (*automationBotAgentSetup, *orcarpc.RPCError) {
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return nil, rpcError("invalid_argument", "agentSetup must be an object with an agent and optional launch.")
	}
	for k := range fields {
		if k != "agent" && k != "launch" {
			return nil, rpcError("invalid_argument", "Unknown agentSetup field "+k)
		}
	}
	agent, _ := fields["agent"].(string)
	if !isBotAgent(agent) {
		return nil, rpcError("invalid_argument", "Bots run on "+botAgentsText()+" in GOrca")
	}
	launch, err := parseBotLaunchValue(fields["launch"])
	if err != nil {
		return nil, botsRPCError(err)
	}
	return &automationBotAgentSetup{Agent: agent, Launch: launch}, nil
}

func (s *runtimeServer) checkBotAutomationAgent(ctx context.Context, b botRecord, t automationBotTarget, supplied json.RawMessage) *orcarpc.RPCError {
	// Default routing may have moved a new run to its caller's chat after parsing.
	if t.AgentSetup != nil && t.RunsIn != "new" {
		return chatRunAgentSetupRefusal()
	}
	inherited := botString(b, "agent")
	if rawJSONSet(supplied) && rawString(supplied) != t.agent(inherited) {
		return rpcError("invalid_argument", "Choose the agent on the bot target.")
	}
	own := t.ownSetup()
	if own == nil {
		return nil
	}
	// A bot's tool token must not turn a no-approval provider or another
	// agent's Full access into an unattended permission upgrade.
	if own.Agent != inherited && s.resolveBotRuntimePermissionModeForAgent(ctx, b, own.Agent) == botFullAccess && !s.isBotPermissionPersonCaller(ctx) {
		return rpcError("forbidden", "Only the owner can choose another agent with Full access in the app.")
	}
	launch, err := reconcileBotLaunchCatalog(s.agentSessions, own.Agent, own.Launch, true)
	if err != nil {
		return botsRPCError(err)
	}
	if !launch.equal(own.Launch) {
		return rpcError("invalid_argument", "This model doesn't offer the selected launch options. Choose another effort or use the default.")
	}
	return nil
}
