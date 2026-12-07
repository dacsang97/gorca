package shell

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestRapidTabSelectionKeepsLatestThroughHostEcho(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-tab-order-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}
	client := orcarpc.NewLocalClient(socket, "fixture")
	defer client.Close()
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{Local: client}
	const wt = "project::/fixture"
	app.Layout.SwitchWorkspace(wt)
	snapshot := func(version int, id string) {
		app.applySessionTabsSnapshot(wt, &orcarpc.SessionTabsSnapshot{
			Worktree: wt, PublicationEpoch: "host", SnapshotVersion: version, ActiveTabID: id,
			Tabs: []orcarpc.SessionTabItem{
				{ID: "one", Type: "terminal", Terminal: "pty-one", Status: "ready", Title: "Shell One"},
				{ID: "two", Type: "terminal", Terminal: "pty-two", Status: "ready", Title: "Shell Two"},
				{ID: "three", Type: "terminal", Terminal: "pty-three", Status: "ready", Title: "Shell Three"},
			},
		}, nil)
	}
	snapshot(1, "one")
	tester := ui.NewTester(func(c *ui.Context) { app.renderWorkspaceTabs(c, state.Snapshot{}, theme.Dark) }, 800, 50)
	type call struct {
		req orcarpc.Request
		ack chan struct{}
	}
	calls := make(chan call, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
				c := call{ack: make(chan struct{})}
				if json.NewDecoder(conn).Decode(&c.req) != nil {
					return
				}
				calls <- c
				select {
				case <-c.ack:
					_ = json.NewEncoder(conn).Encode(orcarpc.Response{ID: c.req.ID, OK: true, Result: json.RawMessage(`{"focus":{"navigated":true}}`)})
				case <-t.Context().Done():
				}
			}()
		}
	}()
	click := func(title string) {
		t.Helper()
		if err := tester.Click(title); err != nil {
			t.Fatal(err)
		}
	}
	next := func(want string) call {
		t.Helper()
		select {
		case c := <-calls:
			params, _ := c.req.Params.(map[string]any)
			if c.req.Method != "terminal.focus" || params["terminal"] != want {
				t.Fatalf("host should focus %s next, got %+v", want, c.req)
			}
			return c
		case <-time.After(10 * time.Second): // generous: only bounds a hang on a loaded runner
			t.Fatalf("no host focus for %s", want)
			return call{}
		}
	}
	selected := func(want string) {
		t.Helper()
		pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
		if got := pane.Tabs[pane.ActiveTab].RemoteTabID; got != want {
			t.Fatalf("GOrca selected %s; want %s", got, want)
		}
	}

	click("Shell Two")
	first := next("pty-two")
	click("Shell One")
	click("Shell Three")
	snapshot(2, "two") // the first click echoes while the latest selection is still local
	selected("three")
	close(first.ack)
	last := next("pty-three") // the intermediate click must not reach the host
	close(last.ack)
	snapshot(3, "three")
	snapshot(2, "two") // a delayed older read must not undo confirmation
	selected("three")
	snapshot(4, "one") // a new selection originating at the host still wins
	selected("one")
}

func TestJumpToAgentKeepsItsTabThroughStaleHostSnapshot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-agent-jump-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}
	focused := make(chan string, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
				var req orcarpc.Request
				if json.NewDecoder(conn).Decode(&req) != nil {
					return
				}
				if params, _ := req.Params.(map[string]any); req.Method == "terminal.focus" {
					focused <- fmt.Sprint(params["terminal"])
				}
				_ = json.NewEncoder(conn).Encode(orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"focus":{"navigated":true}}`)})
			}()
		}
	}()
	client := orcarpc.NewLocalClient(socket, "fixture")
	defer client.Close()
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{Local: client}

	snapshot := func(wt string, version int, active string) {
		app.applySessionTabsSnapshot(wt, &orcarpc.SessionTabsSnapshot{
			Worktree: wt, PublicationEpoch: "host", SnapshotVersion: version, ActiveTabID: active,
			Tabs: []orcarpc.SessionTabItem{
				{ID: "one", Type: "terminal", Terminal: "pty-one", Status: "ready", Title: "Shell One"},
				{ID: "two", Type: "terminal", Terminal: "pty-two", Status: "ready", Title: "Agent Two"},
			},
		}, nil)
	}
	selected := func(want string) {
		t.Helper()
		pane := app.Layout.FindPane(app.Layout.FocusedPaneID)
		if pane == nil || pane.ActiveTab < 0 || pane.ActiveTab >= len(pane.Tabs) {
			t.Fatalf("no selected tab; want %s", want)
		}
		if got := pane.Tabs[pane.ActiveTab].TerminalHandle; got != want {
			t.Fatalf("GOrca selected %s; want %s", got, want)
		}
	}
	hostFocus := func(want string) {
		t.Helper()
		select {
		case got := <-focused:
			if got != want {
				t.Fatalf("host focused %s; want %s", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("host was not asked to focus %s", want)
		}
	}

	// The space's tabs are known: the jump selects the agent's tab on both sides.
	const known = "project::/known"
	app.Layout.SwitchWorkspace(known)
	snapshot(known, 1, "one")
	app.openAgentContent(&state.AgentItem{ID: "two", WorktreeID: known, TerminalHandle: "pty-two"})
	selected("pty-two")
	hostFocus("pty-two")
	snapshot(known, 1, "one") // the space-switch sync can still carry the old host tab
	selected("pty-two")

	// A space whose tab inventory has not arrived yet: the agent is selected by handle.
	const fresh = "project::/fresh"
	app.Layout.SwitchWorkspace(fresh)
	app.openAgentContent(&state.AgentItem{ID: "two", WorktreeID: fresh, TerminalHandle: "pty-two"})
	hostFocus("pty-two")
	snapshot(fresh, 1, "one")
	selected("pty-two")
}

func TestSelectionByHandleMatchesTerminalOrPtyRow(t *testing.T) {
	byHandle := splittree.Tab{Kind: splittree.TabTerminal, TerminalHandle: "pty-7"}
	for _, tc := range []struct {
		name string
		row  orcarpc.SessionTabItem
		want bool
	}{
		{"terminal handle", orcarpc.SessionTabItem{Type: "terminal", ID: "t1", Terminal: "pty-7"}, true},
		{"pty id when the row has no handle", orcarpc.SessionTabItem{Type: "terminal", ID: "t1", PtyID: "pty-7"}, true},
		{"other terminal", orcarpc.SessionTabItem{Type: "terminal", ID: "t2", Terminal: "pty-8"}, false},
		{"not a terminal", orcarpc.SessionTabItem{Type: "file", ID: "f", PtyID: "pty-7"}, false},
	} {
		if got := selectionMatchesRow(byHandle, tc.row); got != tc.want {
			t.Errorf("%s: match = %v; want %v", tc.name, got, tc.want)
		}
	}
	byID := splittree.Tab{RemoteTabID: "t1", LeafID: "l1"}
	if !selectionMatchesRow(byID, orcarpc.SessionTabItem{ID: "t1", LeafID: "l1"}) || selectionMatchesRow(byID, orcarpc.SessionTabItem{ID: "t1", LeafID: "l2"}) {
		t.Error("tab ID selection must still match on tab and leaf")
	}
}
