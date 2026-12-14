package orcadserver

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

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
