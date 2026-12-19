package shell

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func TestNewTabLauncherLoadsAgentsAndLaunchesSelection(t *testing.T) {
	for _, scenario := range []struct {
		worktree string
		agents   string
	}{
		{"with-agents", `{"agents":["claude","codex","antigravity",{"id":"opencode","name":"OpenCode","installed":true},{"id":"gemini","installed":false}],"settings":{"disabledTuiAgents":["claude"]}}`},
		{"empty", `{"agents":[]}`},
	} {
		t.Run(scenario.worktree, func(t *testing.T) {
			requests := make(chan localrpc.Request, 16)
			app := NewApp(state.NewStore(nil), nil, "")
			app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
				switch req.Method {
				case "preflight.installedAgents":
					requests <- req
					return json.RawMessage(scenario.agents), nil
				case "session.tabs.createTerminal":
					requests <- req
					return map[string]any{"tab": map[string]any{"id": "tab-antigravity"}}, nil
				case "session.tabs.list":
					requests <- req
					return map[string]any{"tabs": []any{}}, nil
				case "terminal.list":
					requests <- req
					return map[string]any{"terminals": []any{}}, nil
				case "agentSession.agents":
					// A host without chats: agents launch in terminals only.
					return nil, &orcarpc.RPCError{Code: "method_not_found", Message: "Unknown method: " + req.Method}
				default:
					return map[string]any{}, nil
				}
			})
			nextRequest := func() (string, map[string]any) {
				t.Helper()
				select {
				case req := <-requests:
					var params map[string]any
					_ = json.Unmarshal(req.Params, &params)
					return req.Method, params
				case <-time.After(10 * time.Second):
					t.Fatal("no runtime request")
					return "", nil
				}
			}
			pane := &splittree.Node{ID: "leaf-pane-right-group", PaneID: "pane-right-group"}
			tester, redraw := newTabTester(app, pane, scenario.worktree)
			if err := tester.Click("New tab"); err != nil {
				t.Fatal(err)
			}
			if method, params := nextRequest(); method != "preflight.installedAgents" || params["worktreeId"] != scenario.worktree {
				t.Fatalf("inventory queried the wrong target: %s %v", method, params)
			}
			if scenario.worktree == "empty" {
				awaitLauncher(t, tester, redraw, "the empty inventory", func() bool { return tester.HasText("No installed agents found") })
				return
			}
			awaitLauncher(t, tester, redraw, "the installed agents", func() bool { return tester.HasText("Antigravity") })
			if !tester.HasText("Codex") || !tester.HasText("OpenCode") || tester.HasText("Claude Code") || tester.HasText("Gemini CLI") {
				t.Fatalf("incorrect installed agents: %v", tester.Texts())
			}
			if err := tester.Click("Antigravity"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			method, params := nextRequest()
			if method != "session.tabs.createTerminal" || params["agent"] != "antigravity" || params["worktree"] != "id:with-agents" ||
				params["targetGroupId"] != "right-group" || params["launch"] != nil {
				t.Fatalf("wrong launch request: %s %v", method, params)
			}
			if method, _ := nextRequest(); method != "session.tabs.list" {
				t.Fatalf("after launch got %q instead of tab refresh", method)
			}
			if method, _ := nextRequest(); method != "terminal.list" {
				t.Fatalf("after launch got %q instead of terminal refresh", method)
			}
		})
	}
}
