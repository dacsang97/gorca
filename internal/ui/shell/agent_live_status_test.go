package shell

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// A reconcile pass discovers an agent without a push. A completion push then
// updates the same sidebar row without waiting for another pass or a focus change.
func TestAgentRefreshListsUnannouncedAgentAndAppliesCompletionPush(t *testing.T) {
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
	var completed atomic.Bool
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveFixtureConn(conn, func(req orcarpc.Request) (orcarpc.Response, bool) {
				result := json.RawMessage(`{"titles":{}}`)
				if req.Method == "worktree.ps" {
					hostState := "blocked"
					if completed.Load() {
						hostState = "done"
					}
					result = json.RawMessage(`{"worktrees":[{"worktreeId":"project::/fixture","path":"/fixture","agents":[
						{"paneKey":"term_A","address":"term_A","agentType":"claude","state":"` + hostState + `","displayName":"◐ Fix the bug","taskTitle":"◐ Fix the bug","stateStartedAt":1700000000000}]}]}`)
				}
				return orcarpc.Response{ID: req.ID, OK: true, Result: result}, true
			})
		}
	}()

	store := state.NewStore(nil)
	app := NewApp(store, nil, "")
	app.client = &orcarpc.Client{Local: orcarpc.NewLocalClient(socket, "fixture")}
	app.requestAgentRefresh()

	waitForUrgency := func(want state.Urgency) *state.AgentItem {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			snap := store.Drain()
			if len(snap.Agents) == 1 && snap.Agents[0].Urgency == want {
				return snap.Agents[0]
			}
			select {
			case <-ctx.Done():
				t.Fatalf("sidebar did not apply urgency %v without changing focus", want)
				return nil
			case <-ticker.C:
			}
		}
	}
	ag := waitForUrgency(state.UrgencyBlocked)
	if ag.Name != "Fix the bug" || ag.TerminalHandle != "term_A" {
		t.Fatalf("agent = %q %q", ag.Name, ag.TerminalHandle)
	}
	if !ag.StateSince.Equal(time.UnixMilli(1700000000000)) {
		t.Fatalf("StateSince = %v; want the host's status start", ag.StateSince)
	}

	completed.Store(true)
	app.HandleClientEvent(json.RawMessage(`{"type":"agentListChanged"}`))
	if done := waitForUrgency(state.UrgencyDone); done.TerminalHandle != ag.TerminalHandle {
		t.Fatalf("completion moved to a different terminal: %q", done.TerminalHandle)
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
