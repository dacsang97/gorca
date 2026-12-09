package settings

import (
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestDeveloperSettingsTogglesModeAndCopiesAgentCommand(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabDeveloper
	st.Developer = &orcarpc.DeveloperStatus{Build: "development", MCPPort: 6821, MCPDefaultPort: 6821}
	var patches []orcarpc.DeveloperPatch
	copied := map[string]string{}
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, state.RuntimeStatus{Connected: true, Owned: true}, theme.Dark, Callbacks{
			OnConfigureDeveloper: func(p orcarpc.DeveloperPatch) { patches = append(patches, p) },
			OnCopyText:           func(what, text string) { copied[what] = text },
		})
	}, 860, 900)

	if !tester.HasText("Expose settings for development and debugging.") || tester.HasText("Local MCP Server") {
		t.Fatalf("Developer Mode off should show only its switch: %v", tester.Texts())
	}
	if err := tester.Click("Toggle Developer Mode"); err != nil {
		t.Fatal(err)
	}
	if len(patches) != 1 || patches[0].DeveloperMode == nil || !*patches[0].DeveloperMode {
		t.Fatalf("Developer Mode switch patches = %+v", patches)
	}

	st.Developer = &orcarpc.DeveloperStatus{
		DeveloperMode: true, Build: "development", MCPEnabled: true, MCPListening: true,
		MCPPort: 6821, MCPDefaultPort: 6821, MCPToken: "gorca_mcp_abc",
		MCPLocalURL: "http://127.0.0.1:6821/mcp", MCPTailnet: true,
		MCPTailnetError: "Enable Embedded Tailscale under Runtime to serve over Tailscale.",
		Logs:            []orcarpc.DeveloperLogFile{{Name: "orcad", Path: "/p/orcad-go.log", Size: 2048}},
	}
	tester.Frame()
	tester.Advance(time.Second)
	tester.Frame()
	saveSettingsSnapshot(t, "developer-mcp", tester)
	for _, want := range []string{"Local MCP Server", "Running", "http://127.0.0.1:6821/mcp", "Port 6821", "Remote Debugging", "Not serving over Tailscale", "orcad · 2 KB"} {
		if !tester.HasText(want) {
			t.Fatalf("Developer page missing %q: %v", want, tester.Texts())
		}
	}
	if err := tester.Click("Copy Claude Code command"); err != nil {
		t.Fatal(err)
	}
	cmd := copied["Claude Code command"]
	if !strings.Contains(cmd, "claude mcp add --transport http gorca-dev http://127.0.0.1:6821/mcp") || !strings.Contains(cmd, "Bearer gorca_mcp_abc") {
		t.Fatalf("Claude Code command = %q", cmd)
	}
	if err := tester.Click("Copy MCP JSON config"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(copied["MCP JSON config"], `"gorca-dev"`) {
		t.Fatalf("JSON config = %q", copied["MCP JSON config"])
	}
	if err := tester.Click("Serve MCP over Tailscale"); err != nil {
		t.Fatal(err)
	}
	last := patches[len(patches)-1]
	if last.MCPTailnet == nil || *last.MCPTailnet {
		t.Fatalf("tailnet switch patch = %+v", last)
	}
}

func TestDeveloperSettingsSearchFindsMCP(t *testing.T) {
	if !matchesPage(pages[TabDeveloper], []string{"mcp"}) || !matchesPage(pages[TabDeveloper], []string{"logs"}) {
		t.Fatal("Developer page should match mcp and logs searches")
	}
}
