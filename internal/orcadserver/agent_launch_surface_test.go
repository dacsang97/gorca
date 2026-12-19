package orcadserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

// A paired phone reads the host's Chat or CLI choice from settings.get and leaves an unpicked
// launch's surface to agent.launch, which must follow the same setting.
func TestAgentLaunchFollowsHostChatDefault(t *testing.T) {
	ctx := context.Background()
	s, _, _, wt := newTestAgentHookEnv(t)
	call := func(method string, params any) map[string]any {
		t.Helper()
		out, rpcErr := s.dispatch(ctx, &paired.Principal{Scope: "mobile", DeviceID: "test-mobile"}, localrpc.Request{
			ID: method, Method: method, Params: mustJSON(params),
		})
		if rpcErr != nil {
			t.Fatalf("%s: %v", method, rpcErr)
		}
		var decoded map[string]any
		if err := json.Unmarshal(mustJSON(out), &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	defaultsOf := func() map[string]any {
		t.Helper()
		settings, _ := call("settings.get", map[string]any{})["settings"].(map[string]any)
		defaults, ok := settings["nativeChatDefaults"].(map[string]any)
		if !ok {
			t.Fatalf("settings.get lacks nativeChatDefaults: %v", settings)
		}
		return defaults
	}

	if got := defaultsOf()["agentDefaultSurface"]; got != "terminal" {
		t.Fatalf("unset host surface published as %v, want terminal", got)
	}

	call("settings.update", map[string]any{
		"agentDefaultSurface": "chat",
		"nativeChatProviders": map[string]any{"codex": false},
	})
	defaults := defaultsOf()
	if defaults["agentDefaultSurface"] != "chat" || defaults["nativeChatProviders"].(map[string]any)["codex"] != false {
		t.Fatalf("unexpected published defaults: %v", defaults)
	}

	launched := call("agent.launchReplay", map[string]any{
		"operationId": "mobile-claude-chat",
		"agent":       "claude",
		"target":      map[string]string{"kind": "existing", "worktree": "id:" + wt},
	})
	if kind := launched["outcome"].(map[string]any)["kind"]; kind != "structured" {
		t.Fatalf("chat-default host launched %v, want structured: %v", kind, launched)
	}
}

// Phones spread every model row's `efforts`; a row without it crashes the chat model menu.
// The list itself may be empty: some models take no effort level.
func TestAgentSessionModelRowsCarryEfforts(t *testing.T) {
	m, rec := newAgentSessionHistoryWireTestManager(t)
	for _, req := range []localrpc.Request{
		{Method: "agentSession.modelCatalog", Params: json.RawMessage(`{"agent":"claude"}`)},
		{Method: "agentSession.modelCatalog", Params: json.RawMessage(`{"agent":"codex"}`)},
		{Method: "agentSession.options", Params: mustJSON(map[string]string{"sessionId": rec.SessionID})},
	} {
		out, rpcErr, _ := m.dispatch(context.Background(), nil, req)
		if rpcErr != nil {
			t.Fatalf("%s: %v", req.Method, rpcErr)
		}
		var reply struct {
			Models []map[string]any `json:"models"`
		}
		if err := json.Unmarshal(mustJSON(out), &reply); err != nil || len(reply.Models) == 0 {
			t.Fatalf("%s: no models (%v): %s", req.Method, err, mustJSON(out))
		}
		defaults := 0
		for _, row := range reply.Models {
			if _, ok := row["efforts"].([]any); !ok {
				t.Fatalf("%s row %v lacks efforts", req.Method, row["id"])
			}
			isDefault, ok := row["isDefault"].(bool)
			if !ok {
				t.Fatalf("%s row %v lacks isDefault", req.Method, row["id"])
			}
			if isDefault {
				defaults++
			}
		}
		// A list the CLI has not confirmed yet may name no default.
		if defaults > 1 {
			t.Fatalf("%s: %d default models, want at most 1", req.Method, defaults)
		}
	}
}
