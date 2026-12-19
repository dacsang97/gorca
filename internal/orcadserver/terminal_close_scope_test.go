package orcadserver

import (
	"encoding/json"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

func TestTerminalCloseAllRequiresWorktree(t *testing.T) {
	s, _ := newTestParityServer(t)
	for _, params := range []string{`{}`, `{"worktree":" "}`, `{"worktree":"id:"}`} {
		_, err := s.dispatchLocal(t.Context(), localrpc.Request{Method: "terminal.closeAll", Params: json.RawMessage(params)})
		if err == nil || err.Code != "invalid_argument" {
			t.Fatalf("%s: %v", params, err)
		}
	}
}
