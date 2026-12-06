package shell

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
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
				_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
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
		case <-time.After(2 * time.Second):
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
