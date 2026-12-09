package orcarpc

import (
	"context"
	"encoding/json"
)

// InstalledAgent is a launchable terminal agent reported by the workspace host.
type InstalledAgent struct {
	ID   string
	Name string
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
		var id, name string
		if err := json.Unmarshal(raw, &id); err != nil {
			var record struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				Installed bool   `json:"installed"`
				Available *bool  `json:"available"`
			}
			if json.Unmarshal(raw, &record) != nil || !record.Installed || (record.Available != nil && !*record.Available) {
				continue
			}
			id, name = record.ID, record.Name
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if name == "" {
			name = AgentCLIName(id)
		}
		agents = append(agents, InstalledAgent{ID: id, Name: name})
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
