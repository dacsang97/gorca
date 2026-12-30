package shell

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
)

func TestThreadTerminalForkConfirmation(t *testing.T) {
	a := NewApp(state.NewStore(nil), nil, "")
	posted := make(chan func(), 4)
	a.PostUI = func(fn func()) { posted <- fn }
	drain := func() {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("fork did not complete")
		}
	}
	var creates atomic.Int32
	a.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "agentSession.history":
			return map[string]any{"terminalFork": orcarpc.ChatTerminalFork{
				SessionID: "s", TabID: "tab", WorktreeID: "wt", Agent: "codex",
				ProviderSessionID: "thread", Epoch: "epoch", Queue: []string{"q"},
			}}, nil
		case "terminal.create":
			creates.Add(1)
			var p struct {
				Fork    orcarpc.ChatTerminalFork `json:"terminalFork"`
				Command string                   `json:"command"`
			}
			if json.Unmarshal(req.Params, &p) != nil || p.Command != "" || p.Fork.TabID != "tab" || len(p.Fork.Queue) != 1 || p.Fork.Queue[0] != "q" {
				t.Errorf("unguarded launch: %s", req.Params)
			}
		}
		return nil, &orcarpc.RPCError{Code: "test", Message: "stop before terminal creation"}
	})
	row := sidebar.Thread{HostTabID: "tab", Agent: state.AgentItem{WorktreeID: "wt", SessionID: "s", Provider: "codex"}}
	a.forkThreadTerminal(row)
	drain()
	if creates.Load() != 0 || len(a.pendingNotices) != 1 || a.pendingNotices[0].OnAction == nil {
		t.Fatal("queued prompt did not require confirmation")
	}
	a.forkThreadTerminal(row)
	drain()
	a.pendingNotices[0].OnAction()
	if a.threads.pending[row.Key()] {
		t.Fatal("expired confirmation started a terminal")
	}
	a.pendingNotices[1].OnAction()
	drain()
	if creates.Load() != 1 || a.threads.pending[row.Key()] {
		t.Fatal("confirmation did not submit exactly one copy and release pending state")
	}
}
