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
	"github.com/egoist/mygo/ui"
)

func newTestLocalClient(t *testing.T, handler func(context.Context, localrpc.Request) (any, *orcarpc.RPCError)) *orcarpc.Client {
	t.Helper()
	ln, kind, err := localrpc.Listen(t.TempDir())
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
	redraw := make(chan struct{}, 8)
	app.Invalidate = func() {
		select {
		case redraw <- struct{}{}:
		default:
		}
	}
	pane := &splittree.Node{ID: "leaf-pane-g1", PaneID: "pane-g1"}
	tester := ui.NewTester(func(c *ui.Context) {
		ui.ButtonBase(c).Size(40, 34).Label("New tab").PopoverMenuButton(func(m *ui.Menu) {
			app.buildNewTabMenu(m, pane, "wt-win", false, true)
		})
	}, 640, 480)

	if err := tester.Click("New tab"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		tester.Frame()
		menu := tester.Menu()
		if slices.Contains(menu, "Terminal: Git Bash") {
			for _, want := range []string{"Terminal: PowerShell 7", "Terminal: CMD Prompt", "Terminal: Git Bash", "Terminal: WSL"} {
				if !slices.Contains(menu, want) {
					t.Fatalf("menu missing %q: %v", want, menu)
				}
			}
			if slices.Contains(menu, "Terminal") {
				t.Fatalf("plain Terminal item should be replaced by shell choices: %v", menu)
			}
			break
		}
		select {
		case <-redraw:
		case <-deadline:
			t.Fatalf("timed out waiting for Windows shell choices in +New Tab menu; last menu=%v", menu)
		}
	}

	if err := tester.ChooseMenuItem("Terminal: Git Bash"); err != nil {
		t.Fatal(err)
	}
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
	redraw := make(chan struct{}, 8)
	app.Invalidate = func() {
		select {
		case redraw <- struct{}{}:
		default:
		}
	}
	pane := &splittree.Node{ID: "leaf-pane-g1", PaneID: "pane-g1"}
	tester := ui.NewTester(func(c *ui.Context) {
		ui.ButtonBase(c).Size(40, 34).Label("New tab").PopoverMenuButton(func(m *ui.Menu) {
			app.buildNewTabMenu(m, pane, "wt-remote", false, true)
		})
	}, 640, 480)

	if err := tester.Click("New tab"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		tester.Frame()
		menu := tester.Menu()
		if slices.Contains(menu, "Terminal: CMD Prompt") && slices.Contains(menu, "Terminal: PowerShell") {
			// Verify default-first ordering from host response.
			cmdIdx := slices.Index(menu, "Terminal: CMD Prompt")
			psIdx := slices.Index(menu, "Terminal: PowerShell")
			if cmdIdx > psIdx {
				t.Fatalf("expected CMD Prompt before PowerShell, got %v", menu)
			}
			return
		}
		select {
		case <-redraw:
		case <-deadline:
			t.Fatalf("timed out waiting for upstream Orca shells menu; got %v", menu)
		}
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
	tester := ui.NewTester(func(c *ui.Context) {
		ui.ButtonBase(c).Size(40, 34).Label("New tab").PopoverMenuButton(func(m *ui.Menu) {
			app.buildNewTabMenu(m, pane, "wt-posix", false, true)
		})
	}, 640, 480)
	if err := tester.Click("New tab"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !slices.Contains(tester.Menu(), "Terminal") {
		t.Fatalf("expected single Terminal item when no Windows shell choices are returned, got %v", tester.Menu())
	}
}
