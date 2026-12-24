package shell

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

func newTestLocalClient(t *testing.T, handler func(context.Context, localrpc.Request) (any, *orcarpc.RPCError)) *orcarpc.Client {
	t.Helper()
	ln, kind, err := localrpc.Listen(privateTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	const runtimeID, token = "shell-menu-fixture", "fixture-owner"
	go func() {
		_ = localrpc.Serve(t.Context(), ln, runtimeID, token, handler)
	}()
	t.Cleanup(func() { _ = ln.Close() })
	startedAt, _ := orcad.ProcessStartTimeMS(os.Getpid())
	local, err := orcarpc.NewLocalClientFromMetadata(&orcad.RuntimeMetadata{
		RuntimeID:  runtimeID,
		AuthToken:  token,
		PID:        os.Getpid(),
		StartedAt:  startedAt,
		Transports: []orcad.RuntimeTransport{{Kind: kind, Endpoint: ln.Addr().String()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &orcarpc.Client{
		Local:        local,
		Capabilities: []string{orcarpc.SessionTabsTerminalShellChoicesCapability, orcarpc.SessionTabsCreateTerminalShellCapability},
	}
}

func TestNewTabMenuOffersDetectedWindowsShellsAndLaunchesSelectedShell(t *testing.T) {
	var (
		mu             sync.Mutex
		createdShell   string
		createdWT      string
		createdGroupID string
		createDone     = make(chan struct{}, 1)
	)
	cl := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "session.tabs.terminalShellChoices":
			return map[string]any{
				"shells": []string{"powershell.exe", "cmd.exe", "git-bash", "wsl.exe"},
				"choices": []map[string]any{
					{"id": "powershell.exe", "shell": "pwsh.exe", "label": "PowerShell 7", "path": `C:\Program Files\PowerShell\7\pwsh.exe`, "isDefault": true},
					{"id": "cmd.exe", "shell": "cmd.exe", "label": "CMD Prompt", "path": `C:\Windows\System32\cmd.exe`},
					{"id": "git-bash", "shell": "git-bash", "label": "Git Bash", "path": `C:\Program Files\Git\bin\bash.exe`},
					{"id": "wsl.exe", "shell": "wsl.exe", "label": "WSL", "path": `C:\Windows\System32\wsl.exe`},
				},
				"defaultShell": "powershell.exe",
				"hostPlatform": "win32",
			}, nil
		case "preflight.installedAgents":
			return map[string]any{"agents": []any{}}, nil
		case "session.tabs.createTerminal":
			var p struct {
				Worktree      string `json:"worktree"`
				TargetGroupID string `json:"targetGroupId"`
				Shell         string `json:"shell"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			createdWT = p.Worktree
			createdGroupID = p.TargetGroupID
			createdShell = p.Shell
			mu.Unlock()
			select {
			case createDone <- struct{}{}:
			default:
			}
			return map[string]any{"tab": map[string]any{"id": "tab-git-bash", "type": "terminal", "title": "Terminal"}}, nil
		case "session.tabs.list":
			return map[string]any{"tabs": []any{}}, nil
		case "terminal.list":
			return map[string]any{"terminals": []any{}}, nil
		default:
			return map[string]any{}, nil
		}
	})

	app := NewApp(state.NewStore(nil), nil, "")
	app.client = cl
	pane := &splittree.Node{ID: "leaf-pane-g1", PaneID: "pane-g1"}
	tester, redraw := newTabTester(app, pane, "wt-win")

	if err := tester.Click("New tab"); err != nil {
		t.Fatal(err)
	}
	awaitLauncher(t, tester, redraw, "the Windows shell choices", func() bool { return tester.HasText("Terminal: Git Bash") })
	rows := tester.Texts()
	for _, want := range []string{"Terminal: PowerShell 7", "Terminal: CMD Prompt", "Terminal: Git Bash", "Terminal: WSL"} {
		if !slices.Contains(rows, want) {
			t.Fatalf("launcher missing %q: %v", want, rows)
		}
	}
	if slices.Contains(rows, "Terminal") {
		t.Fatalf("plain Terminal row should be replaced by shell choices: %v", rows)
	}

	if err := tester.Click("Terminal: Git Bash"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	select {
	case <-createDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for session.tabs.createTerminal")
	}
	mu.Lock()
	defer mu.Unlock()
	if createdShell != "git-bash" || createdWT != "id:wt-win" || createdGroupID != "g1" {
		t.Fatalf("createTerminal got shell=%q worktree=%q group=%q, want git-bash / id:wt-win / g1", createdShell, createdWT, createdGroupID)
	}
}

func TestNewTabMenuSynthesizesUpstreamOrcaShellsOnlyResponse(t *testing.T) {
	cl := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "session.tabs.terminalShellChoices":
			// Upstream Orca returns only `shells: [...]` without `choices`.
			return map[string]any{
				"shells": []string{"cmd.exe", "powershell.exe"},
			}, nil
		case "preflight.installedAgents":
			return map[string]any{"agents": []any{}}, nil
		default:
			return map[string]any{}, nil
		}
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = cl
	pane := &splittree.Node{ID: "leaf-pane-g1", PaneID: "pane-g1"}
	tester, redraw := newTabTester(app, pane, "wt-remote")

	if err := tester.Click("New tab"); err != nil {
		t.Fatal(err)
	}
	awaitLauncher(t, tester, redraw, "the upstream Orca shells", func() bool {
		return tester.HasText("Terminal: CMD Prompt") && tester.HasText("Terminal: PowerShell")
	})
	// Verify default-first ordering from host response.
	rows := tester.Texts()
	if slices.Index(rows, "Terminal: CMD Prompt") > slices.Index(rows, "Terminal: PowerShell") {
		t.Fatalf("expected CMD Prompt before PowerShell, got %v", rows)
	}
}

func TestNewTabMenuFallsBackToSingleTerminalWithoutChoices(t *testing.T) {
	cl := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "session.tabs.terminalShellChoices":
			return map[string]any{"shells": []string{}}, nil
		case "preflight.installedAgents":
			return map[string]any{"agents": []any{}}, nil
		default:
			return map[string]any{}, nil
		}
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = cl
	pane := &splittree.Node{ID: "leaf-pane-g1", PaneID: "pane-g1"}
	tester, _ := newTabTester(app, pane, "wt-posix")
	if err := tester.Click("New tab"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !slices.Contains(tester.Texts(), "Terminal") {
		t.Fatalf("expected single Terminal row when no Windows shell choices are returned, got %v", tester.Texts())
	}
}

// privateTempDir is a temporary folder only its owner can enter, as the folder of a runtime's
// socket is: a socket in a shared-mode folder is refused. (Where the system's temporary folder is
// long, Listen puts the socket in a private folder of its own and the mode would not matter.)
func privateTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}
