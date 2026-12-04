package shell

import (
	"context"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui"
)

type agentInventory struct {
	agents  []orcarpc.InstalledAgent
	checked time.Time
	loading bool
	failed  bool
}

func (a *App) buildInstalledAgentMenu(m *ui.Menu, pane *splittree.Node, worktreeID string) {
	worktreeID = strings.TrimPrefix(worktreeID, "id:")
	if worktreeID == "" {
		m.Item("Select a workspace to launch an agent").Disabled(true)
		return
	}
	cl, inventory := a.installedAgentInventory(worktreeID)
	switch {
	case cl == nil:
		m.Item("Connect to the runtime to detect agents").Disabled(true)
	case inventory.loading && len(inventory.agents) == 0:
		m.Item("Checking installed agents…").Disabled(true)
	case inventory.failed:
		m.Item("Could not check installed agents").Disabled(true)
	case len(inventory.agents) == 0:
		m.Item("No installed agents found").Disabled(true)
	default:
		m.Item("Installed agents").Disabled(true)
		for _, agent := range inventory.agents {
			item := m.Item(agent.Name).ID("agent:" + worktreeID + ":" + agent.ID)
			if glyph := icons.AgentSVG(agent.ID); glyph != nil {
				item.Content(func(content ui.MenuItemContent) {
					c := content.Context
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if glyph == icons.OpenAI {
							ui.Image(c, glyph).Size(14, 14)
						} else {
							ui.Icon(c, glyph).Size(14, 14).TextColor(content.Text)
						}
						ui.Text(c, agent.Name).TextColor(content.Text).SingleLine()
					})
				})
			}
			if item.Chosen() {
				// Server-backed leaves encode the tab-group ID in the pane ID.
				groupID := ""
				if pane.ID == "leaf-"+pane.PaneID {
					groupID = strings.TrimPrefix(pane.PaneID, "pane-")
				}
				go a.launchInstalledAgent(cl, worktreeID, groupID, agent)
			}
		}
	}
}

// The popover rebuilds as the inventory arrives. Cache results briefly so
// opening it again is instant without retaining stale host data indefinitely.
func (a *App) installedAgentInventory(worktreeID string) (*orcarpc.Client, agentInventory) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cl := a.client
	inventory := a.agentInventory[worktreeID]
	if cl == nil || inventory.loading || time.Since(inventory.checked) < 15*time.Second {
		return cl, inventory
	}
	if a.agentInventory == nil {
		a.agentInventory = make(map[string]agentInventory)
	}
	inventory.loading = true
	inventory.failed = false
	a.agentInventory[worktreeID] = inventory
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		agents, err := cl.InstalledAgents(ctx, worktreeID)
		a.mu.Lock()
		if a.client != cl {
			a.mu.Unlock()
			return
		}
		a.agentInventory[worktreeID] = agentInventory{agents: agents, checked: time.Now(), failed: err != nil}
		a.mu.Unlock()
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
	return cl, inventory
}

func (a *App) launchInstalledAgent(cl *orcarpc.Client, worktreeID, groupID string, agent orcarpc.InstalledAgent) {
	if a.Client() != cl {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := cl.SessionTabsCreateAgent(ctx, worktreeID, groupID, agent.ID); err != nil {
		a.PostToast("Could not start " + agent.Name + ": " + err.Error())
		return
	}
	if a.Client() == cl && !a.syncWorktreeSessionTabs(ctx, cl, worktreeID) {
		a.PostToast(agent.Name + " started, but workspace tabs could not be refreshed")
	}
}
