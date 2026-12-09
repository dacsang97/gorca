package orcadserver

import (
	"encoding/json"
	"os"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
)

// orchestrationSkillEnv resolves skill folders for the user running orcad,
// the same user whose agent CLIs GOrca terminals start.
func orchestrationSkillEnv() (orcaskills.Env, []string, *orcarpc.RPCError) {
	home, err := os.UserHomeDir()
	if err != nil {
		return orcaskills.Env{}, nil, rpcError("runtime_error", "Could not resolve the home folder")
	}
	var detected []string
	for _, agent := range detectAgentExecutables() {
		if id, _ := agent["id"].(string); id != "" {
			detected = append(detected, id)
		}
	}
	return orcaskills.Env{Home: home, Getenv: os.Getenv}, detected, nil
}

// dispatchOwnerOrchestrationSkill serves Settings → Integrations → Orchestrator.
func (s *runtimeServer) dispatchOwnerOrchestrationSkill(req localrpc.Request) (any, *orcarpc.RPCError) {
	env, detected, rpcErr := orchestrationSkillEnv()
	if rpcErr != nil {
		return nil, rpcErr
	}
	switch req.Method {
	case "gorca.orchestrationSkill.getStatus":
		return env.GetStatus(detected), nil
	case "gorca.orchestrationSkill.setInstalled":
		var p struct {
			Installed *bool `json:"installed"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil || p.Installed == nil {
			return nil, rpcError("invalid_argument", "installed boolean is required")
		}
		if *p.Installed {
			st, _ := env.Install(detected) // Status.Detail carries partial failures.
			return st, nil
		}
		st, _ := env.Remove(detected)
		return st, nil
	}
	return nil, rpcError("method_not_found", "Unknown owner orchestrationSkill method")
}
