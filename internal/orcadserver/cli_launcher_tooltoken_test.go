package orcadserver

import (
	"strings"
	"testing"
)

// A structured agent session's child gets its own tool token (its orca CLI calls carry it so
// orcad knows the chat); a token handed in ExtraEnv, or inherited, never passes.
func TestAgentSessionChildGetsItsToolToken(t *testing.T) {
	t.Setenv("ORCA_AGENT_SESSION_TOOL_TOKEN", "tt_inherited")
	env, del := BuildChildProcessEnv(ChildEnvParams{
		StructuredSession: true, AgentSessionID: "sess_1", SpawnToken: "sp_1", ToolToken: "tt_own",
		ExtraEnv: map[string]string{"ORCA_AGENT_SESSION_TOOL_TOKEN": "tt_extra"},
	})
	if env["ORCA_AGENT_SESSION_TOOL_TOKEN"] != "tt_own" {
		t.Fatalf("tool token: %q", env["ORCA_AGENT_SESSION_TOOL_TOKEN"])
	}
	got := ""
	for _, kv := range buildMergedExecEnv(env, del) {
		if v, ok := strings.CutPrefix(kv, "ORCA_AGENT_SESSION_TOOL_TOKEN="); ok {
			got = v
		}
	}
	if got != "tt_own" {
		t.Fatalf("the child's token after the merge: %q", got)
	}
	plain, _ := BuildChildProcessEnv(ChildEnvParams{StructuredSession: true, AgentSessionID: "sess_2"})
	if v, ok := plain["ORCA_AGENT_SESSION_TOOL_TOKEN"]; ok {
		t.Fatalf("a session with no token got %q", v)
	}
}
