package orcadserver

// Who may change or run an automation. Every automation.* call that changes or runs one comes
// through authorizeAutomationCall before its handler:
//   - a bot's automation: its owner (Orca's app, or this computer's shell with no agent markers)
//     or one of that bot's own chats, by its session tool token;
//   - a project automation: never a bot's chat or a worker's terminal (a run there is an agent
//     in the owner's workspace with the owner's permissions);
//   - a precheck (a shell command orcad runs, outside any permission mode): on a bot's automation
//     only from Orca's app; on a project automation never from a bot, a worker or another agent.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type automationCaller struct {
	app    bool   // a paired device (Orca's app or Orca Mobile)
	botID  string // a bot's chat, by its tool token
	sid    string
	worker bool // a worker's terminal, verified by its terminal token
	agent  bool // an agent session that is not a bot chat
}

// localOwner: this computer's shell, with no agent or worker behind the call.
func (c automationCaller) localOwner() bool {
	return !c.app && c.botID == "" && !c.worker && !c.agent
}

var automationCallerMethods = map[string]bool{
	"automation.create": true, "automation.update": true, "automation.delete": true,
	"automation.runNow": true, "automation.rerun": true, "automation.cancelRun": true, "automation.watchPr": true,
}

func rawString(raw json.RawMessage) string {
	var v string
	_ = json.Unmarshal(raw, &v)
	return strings.TrimSpace(v)
}

func (s *runtimeServer) automationCallerOf(ctx context.Context, principal *paired.Principal, f map[string]json.RawMessage) (automationCaller, *orcarpc.RPCError) {
	if appGrade(principal) || fromDesktopApp(ctx) {
		return automationCaller{app: true}, nil
	}
	var c automationCaller
	if token := rawString(f["callerToolToken"]); token != "" {
		c.botID, c.sid = s.botOfCallerToken(token)
		if c.botID == "" {
			// Another agent session's token is an agent, not the owner; a forged one is refused.
			if s.agentSessionOfToolToken(token) == "" {
				return c, rpcError("forbidden", "This call's tool token is not a live session's")
			}
			c.agent = true
		}
	}
	var inAgent bool
	_ = json.Unmarshal(f["callerInAgentSession"], &inAgent)
	if inAgent && c.botID == "" {
		c.agent = true
	}
	if term := s.verifiedTerminal(ctx, rawString(f["callerTerminal"]), rawString(f["callerTerminalToken"])); term != "" && s.orchestration != nil {
		h := s.orchestration
		h.mu.Lock()
		w := h.workerLocked(term)
		c.worker = w != nil && w.TerminalHandle == term
		h.mu.Unlock()
	}
	return c, nil
}

// agentSessionOfToolToken is the live session a tool token belongs to, bot chat or not.
func (s *runtimeServer) agentSessionOfToolToken(token string) string {
	m := s.agentSessions
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sid := m.toolTokens[token]["ORCA_AGENT_SESSION_ID"]
	if rec := m.sessions[sid]; rec != nil && rec.ToolToken == token {
		return sid
	}
	return ""
}

func (svc *AutomationService) authorizeAutomationCall(ctx context.Context, principal *paired.Principal, method string, raw json.RawMessage) *orcarpc.RPCError {
	var f map[string]json.RawMessage
	_ = json.Unmarshal(raw, &f)
	c, err := svc.s.automationCallerOf(ctx, principal, f)
	if err != nil {
		return err
	}
	patch := f
	if method == "automation.update" && rawJSONSet(f["updates"]) {
		patch = nil
		_ = json.Unmarshal(f["updates"], &patch)
	}
	isBot, botID := false, ""
	if method == "automation.watchPr" {
		isBot, botID = true, rawString(f["bot"])
		if b, _ := svc.s.resolveAutomationBot(ctx, botID); b != nil {
			botID = botString(b, "id")
		}
	} else if method == "automation.create" {
		if rawJSONSet(f["bot"]) {
			isBot = true
			if t, tErr := parseBotTarget(f["bot"]); tErr == nil {
				botID = t.BotID
				if b, _ := svc.s.resolveAutomationBot(ctx, t.BotID); b != nil {
					botID = botString(b, "id")
				}
			}
		}
	} else {
		id := firstNonempty(rawString(f["id"]), rawString(f["automation"]), rawString(f["automationId"]))
		if method == "automation.rerun" {
			id = rawString(f["automationId"])
		}
		store := svc.s.catalog.currentStore()
		if store != nil {
			autos, runs, lErr := loadAutomationSnapshotFromStore(ctx, store)
			if lErr != nil {
				return rpcError("runtime_error", lErr.Error())
			}
			if method == "automation.cancelRun" || method == "automation.rerun" {
				// The run says whose it is; an automation id that isn't the run's is refused.
				runID := firstNonempty(rawString(f["runId"]), rawString(f["run"]))
				for _, r := range runs {
					if r.ID == runID {
						if id != "" && id != r.AutomationID {
							return rpcError("not_found", "That run is not this automation's")
						}
						id = r.AutomationID
					}
				}
			}
			if id != "" {
				for _, a := range autos {
					if a.ID == id && a.isBotAutomation() {
						isBot = true
						if t := a.botTarget(); t != nil {
							botID = t.BotID
						}
					}
				}
			}
		}
	}
	if isBot {
		if !c.app && !c.localOwner() && (c.botID == "" || c.botID != botID) {
			return rpcError("forbidden", "Only the owner or the bot's own chats change or run a bot's automations")
		}
	} else if c.botID != "" || c.worker {
		return rpcError("forbidden", "A bot's chat or a worker can't make, change or run your project automations")
	}
	if method == "automation.create" || method == "automation.update" {
		if pc, ok := patch["precheck"]; ok && rawJSONSet(pc) {
			if isBot && !c.app {
				return errBotPrecheck()
			}
			if !isBot && (c.botID != "" || c.worker || c.agent) {
				return rpcError("forbidden", "Only the owner sets a precheck; a precheck runs a shell command outside any agent's permission mode.")
			}
			if c.app {
				// Whoever the owner's app is, a precheck is a shell command that runs as them: on a
				// paired phone that is the confirmation, on the desktop orcad's own dialog asks.
				var pre struct {
					Command        string `json:"command"`
					TimeoutSeconds int    `json:"timeoutSeconds"`
				}
				_ = json.Unmarshal(pc, &pre)
				what := "an automation"
				if isBot {
					what = "a bot's automation"
				}
				detail := "Set this precheck on " + what + ". It runs as you, outside any agent's permission mode:\n\n" + pre.Command
				if err := svc.s.confirmOwnerAction(ctx, appPrincipal(ctx, principal), "GOrca: set a precheck", "set a precheck: "+pre.Command, detail); err != nil {
					return botsRPCError(err)
				}
			}
		}
	}
	return nil
}
