package settings

import (
	"maps"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func agentsFixture() *State {
	st := NewState()
	st.ActiveTab = TabAgents
	st.Agents = &AgentsStatus{
		Installed: []orcarpc.InstalledAgent{
			{ID: "omp", Name: "Oh My Pi", Path: "/Users/dev/.local/bin/omp"},
			{ID: "claude", Name: "Claude Code", Path: "/Users/dev/.local/bin/claude"},
			{ID: "opencode", Name: "OpenCode", Path: "/opt/homebrew/bin/opencode"},
		},
		Chat:     map[string]bool{"claude": true, "omp": true},
		Surfaces: orcarpc.AgentSurfaces{Default: "terminal"},
	}
	return st
}

func TestAgentsPageListsDetectedAgentsAndInstallGuides(t *testing.T) {
	installOS = "darwin"
	t.Cleanup(func() { installOS = "darwin" })
	st := agentsFixture()
	var copied, opened []string
	refreshed := 0
	cb := Callbacks{
		OnRefreshAgents: func() { refreshed++ },
		OnCopyText:      func(what, text string) { copied = append(copied, what+"|"+text) },
		OnOpenURL:       func(url string) { opened = append(opened, url) },
	}
	for _, p := range []theme.Palette{theme.Dark, theme.Light} {
		tester := ui.NewTester(func(c *ui.Context) {
			Render(c, st, state.RuntimeStatus{Connected: true, Owned: true}, p, cb)
		}, 900, 1180)
		tester.SetDark(p.IsDark)
		tester.SetScale(2)
		tester.Frame()
		name := "settings-agents-light"
		if p.IsDark {
			name = "settings-agents-dark"
		}
		saveSettingsSnapshot(t, name, tester)

		for _, want := range []string{
			"Open agents as", "Chat", "Terminal", "Installed", "3 detected", "Claude Code", "/Users/dev/.local/bin/claude",
			"Oh My Pi", "OpenCode", "Available to install", "8 agents", "Codex",
			"curl -fsSL https://chatgpt.com/codex/install.sh | sh", "Antigravity", "Gemini CLI",
		} {
			if !tester.HasText(want) {
				t.Fatalf("Agents page does not show %q: %v", want, tester.Texts())
			}
		}
		// A detected agent is not offered for install, nor an undetected one listed as installed.
		if tester.HasText("curl -fsSL https://claude.ai/install.sh | bash") || tester.HasText("9 agents") {
			t.Fatalf("a detected agent is offered for install: %v", tester.Texts())
		}
	}

	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, state.RuntimeStatus{Connected: true, Owned: true}, theme.Dark, cb)
	}, 900, 1180)
	tester.Frame()
	for _, label := range []string{"Refresh installed agents", "Copy Codex install command", "Pi install guide", "Claude Code docs"} {
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tester.Frame()
	}
	if refreshed != 1 {
		t.Fatalf("Refresh ran %d times", refreshed)
	}
	if len(copied) != 1 || copied[0] != "Codex install command|curl -fsSL https://chatgpt.com/codex/install.sh | sh" {
		t.Fatalf("copied %q", copied)
	}
	if len(opened) != 2 || opened[0] != "https://pi.dev" || opened[1] != "https://code.claude.com/docs" {
		t.Fatalf("opened %q", opened)
	}

	// A refresh under way takes no second one.
	st.AgentsBusy = true
	tester.Frame()
	_ = tester.Click("Refresh installed agents")
	if refreshed != 1 {
		t.Fatalf("a busy refresh started another: %d", refreshed)
	}
}

func TestAgentsPageShowsTheInstallerOfItsSystem(t *testing.T) {
	installOS = "windows"
	t.Cleanup(func() { installOS = "darwin" })
	st := agentsFixture()
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, state.RuntimeStatus{Connected: true, Owned: true}, theme.Dark, Callbacks{})
	}, 900, 1180)
	tester.Frame()
	texts := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(texts, `irm https://chatgpt.com/codex/install.ps1 | iex`) {
		t.Fatalf("Codex has no PowerShell installer: %v", tester.Texts())
	}
	// A POSIX-only installer does not run in PowerShell: the guide is the way in.
	if strings.Contains(texts, "curl ") || !tester.HasText("GitHub Copilot") {
		t.Fatalf("a POSIX installer is offered on Windows: %v", tester.Texts())
	}
}

func TestAgentsPageSavesTheDefaultSurfaceAndPerAgentChoices(t *testing.T) {
	st := agentsFixture()
	st.Agents.Surfaces.PerAgent = map[string]bool{"omp": true}
	var saved []orcarpc.AgentSurfaces
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, state.RuntimeStatus{Connected: true, Owned: true}, theme.Dark, Callbacks{
			OnSetAgentSurfaces: func(next orcarpc.AgentSurfaces) { saved = append(saved, next) },
		})
	}, 900, 1180)
	tester.Frame()

	// The tile already chosen saves nothing; the other one saves the default alone.
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tester.Frame()
	}
	click("Open agents as Terminal")
	if len(saved) != 0 {
		t.Fatalf("picking the chosen surface saved %+v", saved)
	}
	click("Open agents as Chat")
	if len(saved) != 1 || saved[0].Default != "chat" || !maps.Equal(saved[0].PerAgent, map[string]bool{"omp": true}) {
		t.Fatalf("picking Chat saved %+v", saved)
	}
	if st.Agents.Surfaces.Default != "terminal" || len(st.Agents.Surfaces.PerAgent) != 1 {
		t.Fatalf("the page changed its own state: %+v", st.Agents.Surfaces)
	}

	// Claude Code follows the default (terminal): its control says CLI, and Chat sets it apart.
	saved = nil
	click("Open Claude Code as Chat")
	want := map[string]bool{"omp": true, "claude": true}
	if len(saved) != 1 || saved[0].Default != "terminal" || !maps.Equal(saved[0].PerAgent, want) {
		t.Fatalf("setting Claude Code to Chat saved %+v, want per agent %v", saved, want)
	}
	if len(st.Agents.Surfaces.PerAgent) != 1 {
		t.Fatalf("the save changed the shown choice in place: %+v", st.Agents.Surfaces.PerAgent)
	}
	// Oh My Pi was set apart as a chat; back to the CLI keeps the choice explicit.
	saved = nil
	click("Open Oh My Pi as CLI")
	if len(saved) != 1 || !maps.Equal(saved[0].PerAgent, map[string]bool{"omp": false}) {
		t.Fatalf("setting Oh My Pi to CLI saved %+v", saved)
	}
	// OpenCode has no chat on this computer, so it has no surface to choose.
	if _, ok := tester.Find("Open OpenCode as Chat"); ok {
		t.Fatalf("an agent without a chat offers one: %v", tester.Texts())
	}
}

func TestAgentsPageBeforeAndWithoutDetection(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabAgents
	retried := 0
	rt := state.RuntimeStatus{Connected: true, Owned: true}
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, rt, theme.Dark, Callbacks{OnRefreshAgents: func() { retried++ }})
	}, 900, 700)
	tester.Frame()
	if !tester.HasText("Detecting installed agents…") {
		t.Fatalf("first read: %v", tester.Texts())
	}
	st.AgentsFailed = true
	tester.Frame()
	if err := tester.Click("Retry"); err != nil || retried != 1 {
		t.Fatalf("Retry: %v, ran %d times: %v", err, retried, tester.Texts())
	}
	rt.Connected = false
	tester.Frame()
	if !tester.HasText("Connect to the local runtime to detect installed agents.") {
		t.Fatalf("without a runtime: %v", tester.Texts())
	}

	st.AgentsFailed, st.Agents = false, &AgentsStatus{Surfaces: orcarpc.AgentSurfaces{Default: "terminal"}}
	rt.Connected = true
	tester.Frame()
	if !tester.HasText("No agents detected") || !tester.HasText("0 detected") || !tester.HasText("11 agents") {
		t.Fatalf("a computer without agents: %v", tester.Texts())
	}
}
