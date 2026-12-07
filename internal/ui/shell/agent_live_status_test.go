package shell

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// A reconcile pass must pick up an agent no push announced, with the spinner
// frame its title had at read time removed from its name.
func TestAgentRefreshListsUnannouncedAgentWithoutSpinnerFrame(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a local Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-agents-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				var req orcarpc.Request
				if json.NewDecoder(conn).Decode(&req) != nil {
					return
				}
				result := json.RawMessage(`{"titles":{}}`)
				if req.Method == "worktree.ps" {
					result = json.RawMessage(`{"worktrees":[{"worktreeId":"project::/fixture","path":"/fixture","agents":[
						{"paneKey":"term_A","address":"term_A","agentType":"claude","state":"working","displayName":"◐ Fix the bug","taskTitle":"◐ Fix the bug","stateStartedAt":1700000000000}]}]}`)
				}
				_ = json.NewEncoder(conn).Encode(orcarpc.Response{ID: req.ID, OK: true, Result: result})
			}()
		}
	}()

	store := state.NewStore(nil)
	app := NewApp(store, nil, "")
	app.client = &orcarpc.Client{Local: orcarpc.NewLocalClient(socket, "fixture")}
	app.requestAgentRefresh()

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		snap := store.Drain()
		if len(snap.Agents) == 1 {
			ag := snap.Agents[0]
			if ag.Name != "Fix the bug" || ag.TerminalHandle != "term_A" || ag.Urgency != state.UrgencyWorking {
				t.Fatalf("agent = %q %q %v", ag.Name, ag.TerminalHandle, ag.Urgency)
			}
			if !ag.StateSince.Equal(time.UnixMilli(1700000000000)) {
				t.Fatalf("StateSince = %v; want the host's status start", ag.StateSince)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("agent refresh never listed the host's agent")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestAgentUrgencyByHandleFollowsEachAgentIncludingChildren(t *testing.T) {
	child := &state.AgentItem{ID: "c", TerminalHandle: "term_child", Urgency: state.UrgencyBlocked}
	roots := []*state.AgentItem{
		{ID: "a", TerminalHandle: "term_a", Urgency: state.UrgencyWorking, Children: []*state.AgentItem{child}},
		{ID: "b", TerminalHandle: "term_b", Urgency: state.UrgencyDone},
	}
	got := agentUrgencyByHandle(roots)
	want := map[string]state.Urgency{"term_a": state.UrgencyWorking, "term_child": state.UrgencyBlocked, "term_b": state.UrgencyDone}
	for handle, u := range want {
		if got[handle] != u {
			t.Errorf("%s = %v; want %v", handle, got[handle], u)
		}
	}
}

func TestSessionTerminalTitleDropsSpinnerFrame(t *testing.T) {
	st := orcarpc.SessionTabItem{Type: "terminal", ID: "t1", Title: "◓ Fix the bug", Status: "ready", Terminal: "term_A"}
	tab := convertSessionTab("wt", st, nil, nil, nil, nil)
	if tab.Kind != splittree.TabTerminal || tab.Title != "Fix the bug" {
		t.Fatalf("tab = %v %q; want terminal titled without the spinner frame", tab.Kind, tab.Title)
	}
}
