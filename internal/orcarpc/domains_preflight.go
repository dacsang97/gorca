package orcarpc

import (
	"context"
	"encoding/json"
)

// AgentLaunchSupport says which picks the host can start a terminal agent
// on. All false for a host that only opens the agent as it is.
type AgentLaunchSupport struct {
	Model    bool `json:"model"`
	Effort   bool `json:"effort"`
	FastMode bool `json:"fastMode"`
	Prompt   bool `json:"prompt"`
}

// InstalledAgent is a launchable terminal agent reported by the workspace host.
type InstalledAgent struct {
	ID   string
	Name string
	// Path is where Go orcad found the executable; stock Orca reports none.
	Path   string
	Launch AgentLaunchSupport
}

// InstalledAgents reads the workspace host's inventory. Stock Orca reports
// agent IDs; Go orcad reports executable records.
func (c *Client) InstalledAgents(ctx context.Context, worktreeID string) ([]InstalledAgent, error) {
	var result struct {
		Agents   []json.RawMessage `json:"agents"`
		Settings struct {
			DisabledTUIAgents []string `json:"disabledTuiAgents"`
		} `json:"settings"`
	}
	if err := c.Call(ctx, "preflight.installedAgents", map[string]string{"worktreeId": worktreeID}, &result); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(result.Settings.DisabledTUIAgents)+len(result.Agents))
	for _, id := range result.Settings.DisabledTUIAgents {
		seen[id] = true
	}
	var agents []InstalledAgent
	for _, raw := range result.Agents {
		var id, name, path string
		var launch AgentLaunchSupport
		if err := json.Unmarshal(raw, &id); err != nil {
			var record struct {
				ID          string             `json:"id"`
				Name        string             `json:"name"`
				Path        string             `json:"path"`
				Installed   bool               `json:"installed"`
				Available   *bool              `json:"available"`
				LaunchPicks AgentLaunchSupport `json:"launchPicks"`
			}
			if json.Unmarshal(raw, &record) != nil || !record.Installed || (record.Available != nil && !*record.Available) {
				continue
			}
			id, name, path, launch = record.ID, record.Name, record.Path, record.LaunchPicks
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if name == "" {
			name = AgentCLIName(id)
		}
		agents = append(agents, InstalledAgent{ID: id, Name: name, Path: path, Launch: launch})
	}
	return agents, nil
}

// AgentCLIName gives stock Orca IDs the same labels as Go orcad inventory.
func AgentCLIName(id string) string {
	switch id {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "gemini":
		return "Gemini CLI"
	case "opencode":
		return "OpenCode"
	case "copilot":
		return "GitHub Copilot"
	case "cursor", "cursor-agent":
		return "Cursor Agent"
	case "aider":
		return "Aider"
	case "amp":
		return "Amp"
	case "omp":
		return "Oh My Pi"
	case "pi":
		return "Pi"
	case "antigravity":
		return "Antigravity"
	default:
		return id
	}
}
