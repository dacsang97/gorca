package orcarpc

import "context"

// AgentGuide is where an agent CLI's docs are and how its vendor installs it.
type AgentGuide struct {
	ID string
	// DocsURL is the vendor's page for the CLI.
	DocsURL string
	// Install is the vendor's one-line installer for a POSIX shell, when it has one.
	Install string
	// WindowsScript is the vendor's PowerShell installer, when it has one.
	WindowsScript string
}

// AgentGuides lists the agents GOrca detects, in the order it shows them.
// The installers are the ones Orca offers.
var AgentGuides = []AgentGuide{
	{
		ID: "claude", DocsURL: "https://code.claude.com/docs",
		Install: "curl -fsSL https://claude.ai/install.sh | bash", WindowsScript: "https://claude.ai/install.ps1",
	},
	{
		ID: "codex", DocsURL: "https://github.com/openai/codex",
		Install: "curl -fsSL https://chatgpt.com/codex/install.sh | sh", WindowsScript: "https://chatgpt.com/codex/install.ps1",
	},
	{
		ID: "antigravity", DocsURL: "https://antigravity.google/docs/getting-started?tab=cli",
		Install: "curl -fsSL https://antigravity.google/cli/install.sh | bash", WindowsScript: "https://antigravity.google/cli/install.ps1",
	},
	{
		ID: "copilot", DocsURL: "https://docs.github.com/en/copilot/how-tos/set-up/install-copilot-cli",
		Install: "curl -fsSL https://gh.io/copilot-install | bash",
	},
	{ID: "opencode", DocsURL: "https://opencode.ai/docs/cli/", Install: "curl -fsSL https://opencode.ai/install | bash"},
	{ID: "pi", DocsURL: "https://pi.dev"},
	{ID: "omp", DocsURL: "https://omp.sh"},
	{ID: "gemini", DocsURL: "https://github.com/google-gemini/gemini-cli"},
	{ID: "aider", DocsURL: "https://aider.chat/docs/"},
	{ID: "amp", DocsURL: "https://ampcode.com/manual#install"},
	{ID: "cursor", DocsURL: "https://cursor.com/cli", Install: "curl https://cursor.com/install -fsS | bash"},
}

// InstallCommand is the line that installs the agent on a computer running
// goos, or "" when its vendor publishes no one-line installer for it.
func (g AgentGuide) InstallCommand(goos string) string {
	if goos != "windows" {
		return g.Install
	}
	if g.WindowsScript == "" {
		return ""
	}
	// powershell.exe runs the same line from PowerShell, cmd and Git Bash.
	return `powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "irm ` + g.WindowsScript + ` | iex"`
}

// AgentSurfaces is a computer's choice of how new agents open: as a chat or
// in the agent's own CLI in a terminal.
type AgentSurfaces struct {
	// Default is "chat" or "terminal".
	Default string `json:"agentDefaultSurface"`
	// PerAgent holds the agents set apart from Default: true opens a chat.
	PerAgent map[string]bool `json:"nativeChatProviders"`
}

// PrefersChat reports whether agent opens as a chat.
func (s AgentSurfaces) PrefersChat(agent string) bool {
	if chat, ok := s.PerAgent[agent]; ok {
		return chat
	}
	return s.Default == "chat"
}

// AgentSurfaces reads the host's choice. A host that reports none opens
// agents in the terminal.
func (c *Client) AgentSurfaces(ctx context.Context) (AgentSurfaces, error) {
	var result struct {
		Settings struct {
			Defaults AgentSurfaces `json:"nativeChatDefaults"`
		} `json:"settings"`
	}
	if err := c.Call(ctx, "settings.get", map[string]any{}, &result); err != nil {
		return AgentSurfaces{}, err
	}
	surfaces := result.Settings.Defaults
	if surfaces.Default != "chat" {
		surfaces.Default = "terminal"
	}
	return surfaces, nil
}

// SetAgentSurfaces saves the host's choice.
func (c *Client) SetAgentSurfaces(ctx context.Context, surfaces AgentSurfaces) error {
	perAgent := surfaces.PerAgent
	if perAgent == nil {
		perAgent = map[string]bool{}
	}
	return c.SettingsUpdate(ctx, map[string]any{
		"agentDefaultSurface": surfaces.Default,
		"nativeChatProviders": perAgent,
	})
}

// RefreshAgents has the host read its shell's PATH again, so a CLI installed
// since the host started is detected.
func (c *Client) RefreshAgents(ctx context.Context) error {
	return c.Call(ctx, "preflight.refreshAgents", map[string]any{}, nil)
}
