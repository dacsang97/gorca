package shell

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui"
)

func TestNewTabMenuLoadsAgentsAndLaunchesSelection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a local Unix RPC socket")
	}
	dir, err := os.MkdirTemp("/tmp", "gorca-agent-menu-")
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

	// serve queues the answer for the next request; the fixture holds each request until then.
	requests, results := make(chan orcarpc.Request, 2), make(chan json.RawMessage, 4)
	serve := func(result json.RawMessage) { results <- result }
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveFixtureConn(conn, func(req orcarpc.Request) (orcarpc.Response, bool) {
				select {
				case result := <-results:
					requests <- req
					return orcarpc.Response{ID: req.ID, OK: true, Result: result}, true
				case <-t.Context().Done():
					return orcarpc.Response{}, false
				}
			})
		}
	}()

	for _, scenario := range []struct {
		worktree string
		result   json.RawMessage
	}{
		{"with-agents", json.RawMessage(`{"agents":["claude","codex","antigravity",{"id":"opencode","name":"OpenCode","installed":true},{"id":"gemini","installed":false}],"settings":{"disabledTuiAgents":["claude"]}}`)},
		{"empty", json.RawMessage(`{"agents":[]}`)},
	} {
		t.Run(scenario.worktree, func(t *testing.T) {
			nextRequest := func() orcarpc.Request {
				t.Helper()
				select {
				case req := <-requests:
					return req
				case <-time.After(10 * time.Second):
					t.Fatal("no runtime request")
					return orcarpc.Request{}
				}
			}
			app := NewApp(state.NewStore(nil), nil, "")
			app.client = &orcarpc.Client{Local: orcarpc.NewLocalClient(socket, "test-owner")}
			redraw := make(chan struct{}, 1)
			app.Invalidate = func() {
				select {
				case redraw <- struct{}{}:
				default:
				}
			}
			pane := &splittree.Node{ID: "leaf-pane-right-group", PaneID: "pane-right-group"}
			tester := ui.NewTester(func(c *ui.Context) {
				ui.ButtonBase(c).Size(40, 34).Label("New tab").PopoverMenuButton(func(m *ui.Menu) {
					app.buildNewTabMenu(m, pane, scenario.worktree, false, true)
				})
			}, 640, 480)
			go serve(scenario.result)
			if err := tester.Click("New tab"); err != nil {
				t.Fatal(err)
			}
			req := nextRequest()
			args, _ := req.Params.(map[string]any)
			if req.Method != "preflight.installedAgents" || args["worktreeId"] != scenario.worktree {
				t.Fatalf("inventory queried the wrong target: %s %v", req.Method, req.Params)
			}
			select {
			case <-redraw:
			case <-time.After(10 * time.Second):
				t.Fatal("agent inventory did not refresh the open menu")
			}
			tester.Frame()
			menu := tester.Menu()
			if scenario.worktree == "empty" {
				if !slices.Contains(menu, "No installed agents found") {
					t.Fatalf("empty inventory: %v", menu)
				}
				return
			}
			if !slices.Contains(menu, "Codex") || !slices.Contains(menu, "OpenCode") || !slices.Contains(menu, "Antigravity") ||
				slices.Contains(menu, "Claude Code") || slices.Contains(menu, "Gemini CLI") {
				t.Fatalf("incorrect installed agents: %v", menu)
			}
			go serve(json.RawMessage(`{"tab":{"id":"tab-antigravity"}}`))
			if err := tester.ChooseMenuItem("Antigravity"); err != nil {
				t.Fatal(err)
			}
			req = nextRequest()
			args, _ = req.Params.(map[string]any)
			if req.Method != "session.tabs.createTerminal" || args["agent"] != "antigravity" || args["worktree"] != "id:with-agents" || args["targetGroupId"] != "right-group" {
				t.Fatalf("wrong launch request: %s %v", req.Method, req.Params)
			}
			go serve(json.RawMessage(`{"removed":true}`))
			if req := nextRequest(); req.Method != "session.tabs.list" {
				t.Fatalf("after launch got %q instead of tab refresh", req.Method)
			}
			go serve(json.RawMessage(`{"terminals":[]}`))
			if req := nextRequest(); req.Method != "terminal.list" {
				t.Fatalf("after launch got %q instead of terminal refresh", req.Method)
			}
		})
	}
}
