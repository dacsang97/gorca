package orcadserver

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

func TestVaultSessionsSortByRecencyWithStableTies(t *testing.T) {
	m := &agentSessionManager{sessions: map[string]*persistedAgentSession{
		"a-old":    {SessionID: "a-old", Title: "Task", UpdatedAt: 10},
		"b-recent": {SessionID: "b-recent", Title: "Task", UpdatedAt: 20},
		"c-recent": {SessionID: "c-recent", Title: "Task", UpdatedAt: 20},
	}}
	want := []string{"b-recent", "c-recent", "a-old"}
	for _, method := range []string{"aiVault.listSessions", "aiVault.searchSessions"} {
		t.Run(method, func(t *testing.T) {
			out, rpcErr, handled := m.dispatchAgentCLIAndVault(t.Context(), nil, localrpc.Request{
				Method: method,
				Params: mustJSON(map[string]string{"query": "task"}),
			})
			if !handled || rpcErr != nil {
				t.Fatalf("handled=%v, RPC error=%v", handled, rpcErr)
			}
			var got []string
			for _, row := range out.(map[string]any)["sessions"].([]map[string]any) {
				got = append(got, row["sessionId"].(string))
			}
			if !slices.Equal(got, want) {
				t.Fatalf("sessions=%v, want %v", got, want)
			}
		})
	}
}

func TestVaultSearchMatchesCanonicalSessionTitles(t *testing.T) {
	m := &agentSessionManager{sessions: map[string]*persistedAgentSession{
		"accented": {SessionID: "accented", Title: "Cafe\u0301 · 한글", Agent: "codex"},
		"plain":    {SessionID: "plain", Title: "Cafe", Agent: "claude"},
	}}
	for _, tc := range []struct{ method, query, want string }{
		{"aiVault.searchSessions", " CAFÉ ", "accented"},
		{"aiVault.listSessions", "한글", "accented"},
		{"aiVault.searchSessions", "CLAUDE", "plain"},
	} {
		t.Run(tc.method+"/"+tc.query, func(t *testing.T) {
			out, rpcErr, handled := m.dispatchAgentCLIAndVault(t.Context(), nil, localrpc.Request{
				Method: tc.method,
				Params: mustJSON(map[string]string{"query": tc.query}),
			})
			if !handled || rpcErr != nil {
				t.Fatalf("handled=%v, RPC error=%v", handled, rpcErr)
			}
			rows := out.(map[string]any)["sessions"].([]map[string]any)
			if len(rows) != 1 || rows[0]["sessionId"] != tc.want {
				t.Fatalf("sessions=%v, want only %q", rows, tc.want)
			}
		})
	}
}
