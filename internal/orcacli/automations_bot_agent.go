package orcacli

import (
	"context"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func hasBotAgentEdit(params map[string]any) bool {
	return params["agent"] != nil || params["model"] != nil || params["effort"] != nil
}

// Start a partial edit with the saved pin or the bot's current launch. Resolve
// the id too so that a name change cannot send this setup to another bot.
func automationBotSetupBase(ctx context.Context, tr *cliTransport, target map[string]any) (map[string]any, *CLIError) {
	if setup, ok := target["agentSetup"].(map[string]any); ok {
		return setup, nil
	}
	var listed struct {
		Bots []map[string]any `json:"bots"`
	}
	if err := connectorCall(ctx, tr, "bots.list", nil, &listed); err != nil {
		return nil, err
	}
	sel := strings.TrimSpace(stringValue(target["botId"]))
	var match map[string]any
	for _, bot := range listed.Bots {
		if bot["id"] == sel {
			match = bot
			break
		}
		if match == nil && strings.EqualFold(stringValue(bot["name"]), sel) {
			match = bot
		}
	}
	if match == nil {
		return nil, newCLIError("invalid_argument", "No bot named "+sel, nil)
	}
	target["botId"] = match["id"]
	return match, nil
}

func prepareBotAgentSetup(ctx context.Context, tr *cliTransport, params, target map[string]any) *CLIError {
	agent := strings.TrimSpace(stringValue(params["agent"]))
	model := strings.TrimSpace(stringValue(params["model"]))
	effort := strings.TrimSpace(stringValue(params["effort"]))
	edit := hasBotAgentEdit(params)
	for _, key := range []string{"agent", "model", "effort"} {
		if v, ok := params[key]; ok && strings.TrimSpace(stringValue(v)) == "" {
			return newCLIError("invalid_argument", "--"+key+" must not be empty", nil)
		}
		delete(params, key)
	}
	if agent == "bot" {
		if model != "" || effort != "" {
			return newCLIError("invalid_argument", "--agent bot uses the bot's own model; drop --model and --effort.", nil)
		}
		delete(target, "agentSetup")
		return nil
	}
	if target["runsIn"] != "new" && (edit || target["agentSetup"] != nil) {
		return newCLIError("invalid_argument", "A run in a chat continues on that chat's agent. Use --runs-in new for a custom agent or --agent bot to clear it.", nil)
	}
	if !edit {
		return nil
	}
	if agent != "" && !slices.Contains(orcarpc.BotAgents, agent) {
		return newCLIError("invalid_argument", "Bots run on "+strings.Join(orcarpc.BotAgents, ", ")+".", nil)
	}
	base, err := automationBotSetupBase(ctx, tr, target)
	if err != nil {
		return err
	}
	if agent == "" {
		agent = stringValue(base["agent"])
	}
	launch := mapValue(base["launch"])
	if agent != base["agent"] || model == "default" {
		launch = map[string]any{}
	}
	if model != "" && model != "default" {
		launch["model"] = model
	}
	if effort != "" {
		opts := mapValue(launch["options"])
		if effort == "default" {
			delete(opts, "effort")
		} else {
			opts["effort"] = effort
		}
		if len(opts) > 0 {
			launch["options"] = opts
		} else {
			delete(launch, "options")
		}
	}
	setup := map[string]any{"agent": agent}
	if len(launch) > 0 {
		setup["launch"] = launch
	}
	target["agentSetup"] = setup
	return nil
}
