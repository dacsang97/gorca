package shell

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
)

// launcherAgentOrder is the order Orca lists agents in. Agents it does not
// name follow in the host's order.
var launcherAgentOrder = []string{
	"claude", "claude-agent-teams", "openclaude", "codex", "antigravity", "grok", "copilot", "opencode2", "opencode",
	"mimo-code", "minimax-code", "ante", "trae", "muse", "dsh", "reasonix", "qoder", "qoder-cn", "zcode", "pi", "omp",
	"prime-agent", "gemini", "aider", "goose", "amp", "kilo", "kiro", "crush", "aug", "autohand", "cline", "codebuff",
	"freebuff", "command-code", "continue", "cursor", "droid", "kimi", "mistral-vibe", "qwen-code", "rovo", "hermes",
	"devin", "openclaw", "codebuddy", "jcode",
}

// launcherAgentRank is an agent's place in launcherAgentOrder.
func launcherAgentRank(id string) int {
	if i := slices.Index(launcherAgentOrder, id); i >= 0 {
		return i
	}
	return len(launcherAgentOrder)
}

// launcherAgents puts the host's agents in the launcher's order and marks
// those the host can also run a chat with, and those Settings opens as one.
func launcherAgents(installed []orcarpc.InstalledAgent, chat map[string]bool, surfaces orcarpc.AgentSurfaces) []tabstrip.LauncherAgent {
	agents := make([]tabstrip.LauncherAgent, 0, len(installed))
	for _, agent := range installed {
		agents = append(agents, tabstrip.LauncherAgent{
			ID:   agent.ID,
			Name: agent.Name,
			Terminal: tabstrip.LaunchSupport{
				Model:  agent.Launch.Model,
				Effort: agent.Launch.Effort,
				Fast:   agent.Launch.FastMode,
				Prompt: agent.Launch.Prompt,
			},
			Chat:        chat[agent.ID],
			DefaultChat: chat[agent.ID] && surfaces.PrefersChat(agent.ID),
		})
	}
	slices.SortStableFunc(agents, func(x, y tabstrip.LauncherAgent) int { return launcherAgentRank(x.ID) - launcherAgentRank(y.ID) })
	return agents
}

// terminalLaunchPicks is what the host starts the agent's terminal on.
func terminalLaunchPicks(picks tabstrip.LaunchPicks) orcarpc.AgentLaunchPicks {
	return orcarpc.AgentLaunchPicks{Model: picks.Model, Effort: picks.Effort, FastMode: picks.Fast, Prompt: picks.Prompt}
}

// chatLaunchOptions holds only the picks made; the agent decides the rest.
func chatLaunchOptions(picks tabstrip.LaunchPicks) map[string]string {
	opts := map[string]string{}
	if picks.Model != "" {
		opts["model"] = picks.Model
	}
	if picks.Effort != "" {
		opts["effort"] = picks.Effort
	}
	if picks.Fast {
		opts["fastMode"] = "true"
	}
	return opts
}

// newTabLauncher is what the tab strip's + popover offers for pane.
func (a *App) newTabLauncher(pane *splittree.Node, worktreeID string, zoomed, multiPane bool) tabstrip.Launcher {
	paneID := pane.PaneID
	split := func(axis splittree.Axis) func() {
		return func() {
			a.Layout.FocusedPaneID = paneID
			a.splitFocusedPane(axis, worktreeID)
		}
	}
	paneActions := []tabstrip.LauncherAction{
		{ID: "split-right", Label: "Split Pane Right", Icon: icons.SplitRight, Hotkey: "mod+d", Run: split(splittree.AxisHorizontal)},
		{ID: "split-down", Label: "Split Pane Down", Icon: icons.SplitDown, Hotkey: "mod+shift+d", Run: split(splittree.AxisVertical)},
	}
	if multiPane || zoomed {
		zoom := tabstrip.LauncherAction{ID: "zoom", Label: "Zoom Pane", Icon: icons.Zoom, Run: func() {
			a.Layout.ToggleZoom(paneID)
			a.layoutChanged()
		}}
		if zoomed {
			zoom.Label, zoom.Icon = "Unzoom Pane", icons.Unzoom
		}
		paneActions = append(paneActions, zoom)
	}
	l := tabstrip.Launcher{
		Create: append(a.terminalShellActions(pane, worktreeID), tabstrip.LauncherAction{
			ID: "browser", Label: "Browser", Icon: icons.Globe,
			Run: func() { a.createBrowserTabAsync(paneID, worktreeID, "https://example.com") },
		}),
		More: [][]tabstrip.LauncherAction{
			paneActions,
			{{ID: "open-folder", Label: "Open Project Folder…", Icon: icons.FolderPlus, Hotkey: "mod+o", Run: a.triggerBrowseProjectFolder}},
		},
	}
	a.offerLauncherAgents(&l, pane, worktreeID)
	return l
}

// offerLauncherAgents fills in the host's agents, or says why there are none.
func (a *App) offerLauncherAgents(l *tabstrip.Launcher, pane *splittree.Node, worktreeID string) {
	hostWorktree := strings.TrimPrefix(worktreeID, "id:")
	if hostWorktree == "" {
		l.AgentsNote = "Select a workspace to launch an agent"
		return
	}
	cl, inventory := a.installedAgentInventory(hostWorktree)
	switch {
	case cl == nil:
		l.AgentsNote = "Connect to the runtime to detect agents"
		return
	case inventory.loading && len(inventory.agents) == 0:
		l.AgentsNote = "Checking installed agents…"
		return
	case inventory.failed:
		l.AgentsNote = "Could not check installed agents"
		return
	case len(inventory.agents) == 0:
		l.AgentsNote = "No installed agents found"
		return
	}
	paneID, groupID := pane.PaneID, paneGroupID(pane)
	l.Agents = launcherAgents(inventory.agents, a.chatAgents(cl), a.agentSurfaces())
	l.Models = func(agentID string) tabstrip.LauncherModels { return a.agentModels(cl, agentID) }
	// Both launches go to cl, the host these agents, models and picks were
	// read from: after a switch to another host they send nothing.
	started := func(launched func()) {
		a.postUI(func() {
			launched()
			a.InvalidateViews()
		})
	}
	l.LaunchTerminal = func(agent tabstrip.LauncherAgent, picks tabstrip.LaunchPicks, launched func()) {
		go func() {
			if a.launchInstalledAgent(cl, hostWorktree, groupID, agent, terminalLaunchPicks(picks)) {
				started(launched)
			}
		}()
	}
	l.LaunchChat = func(agent tabstrip.LauncherAgent, picks tabstrip.LaunchPicks, launched func()) {
		a.launchChatAsync(cl, paneID, worktreeID, agent.ID, chatLaunchOptions(picks), picks.Prompt, func(err error) {
			if err == nil {
				started(launched)
			}
		})
	}
}
