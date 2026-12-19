package shell

import (
	"context"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
)

// launcherHost is what the workspace host last said about its agents, kept
// briefly so the New Tab popover opens at once. A new host starts it over.
type launcherHost struct {
	inventory map[string]agentInventory // by worktree
	chat      chatAgentInventory
	catalogs  map[string]modelCatalogEntry // by agent
	surfaces  agentSurfaceCache
}

type agentInventory struct {
	agents  []orcarpc.InstalledAgent
	checked time.Time
	loading bool
	failed  bool
}

// chatAgentInventory is the agents the host can run a chat with.
type chatAgentInventory struct {
	runnable map[string]bool
	checked  time.Time
	loading  bool
}

// modelCatalogEntry is one agent's models as the launcher shows them.
type modelCatalogEntry struct {
	models  tabstrip.LauncherModels
	checked time.Time
	loading bool
}

const (
	agentInventoryTTL = 15 * time.Second
	modelCatalogTTL   = time.Minute
	// modelListingWaits bounds how often a slow CLI listing is waited on.
	modelListingWaits = 4
)

// The popover rebuilds as the inventory arrives. Cache results briefly so
// opening it again is instant without retaining stale host data indefinitely.
func (a *App) installedAgentInventory(worktreeID string) (*orcarpc.Client, agentInventory) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cl := a.client
	inventory := a.launcher.inventory[worktreeID]
	if cl == nil || inventory.loading || time.Since(inventory.checked) < agentInventoryTTL {
		return cl, inventory
	}
	if a.launcher.inventory == nil {
		a.launcher.inventory = make(map[string]agentInventory)
	}
	inventory.loading = true
	inventory.failed = false
	a.launcher.inventory[worktreeID] = inventory
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		agents, err := cl.InstalledAgents(ctx, worktreeID)
		a.mu.Lock()
		if a.client != cl {
			a.mu.Unlock()
			return
		}
		a.launcher.inventory[worktreeID] = agentInventory{agents: agents, checked: time.Now(), failed: err != nil}
		a.mu.Unlock()
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
	return cl, inventory
}

// chatAgents reports which agents the host can run a chat with, by id. A
// host without chats answers with an error and offers none.
func (a *App) chatAgents(cl *orcarpc.Client) map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	inventory := a.launcher.chat
	if a.client != cl || inventory.loading || time.Since(inventory.checked) < agentInventoryTTL {
		return inventory.runnable
	}
	a.launcher.chat.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		agents, _ := cl.AgentSessionAgents(ctx)
		runnable := make(map[string]bool, len(agents))
		for _, agent := range agents {
			if agent.Runnable() {
				runnable[agent.Key()] = true
			}
		}
		a.mu.Lock()
		if a.client != cl {
			a.mu.Unlock()
			return
		}
		a.launcher.chat = chatAgentInventory{runnable: runnable, checked: time.Now()}
		a.mu.Unlock()
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
	return inventory.runnable
}

// agentModels reads the models the host lists for agent, asking again once
// the last answer is about a minute old.
func (a *App) agentModels(cl *orcarpc.Client, agentID string) tabstrip.LauncherModels {
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, known := a.launcher.catalogs[agentID]
	if !known {
		entry.models.Status = tabstrip.ModelsLoading
	}
	if a.client != cl || entry.loading || time.Since(entry.checked) < modelCatalogTTL {
		return entry.models
	}
	if a.launcher.catalogs == nil {
		a.launcher.catalogs = make(map[string]modelCatalogEntry)
	}
	entry.loading = true
	a.launcher.catalogs[agentID] = entry
	go a.loadAgentModels(cl, agentID)
	return entry.models
}

// loadAgentModels fetches agent's models and, while the host is still asking
// the agent's CLI, waits for that listing so the panel fills in by itself.
func (a *App) loadAgentModels(cl *orcarpc.Client, agentID string) {
	for attempt := 0; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		catalog, err := cl.AgentSessionModelCatalog(ctx, agentID, attempt > 0)
		cancel()
		listing := err == nil && catalog.ListingInProgress && attempt < modelListingWaits
		a.mu.Lock()
		if a.client != cl {
			a.mu.Unlock()
			return
		}
		a.launcher.catalogs[agentID] = modelCatalogEntry{
			models:  launcherModels(catalog, err),
			checked: time.Now(),
			loading: listing,
		}
		a.mu.Unlock()
		if a.Invalidate != nil {
			a.Invalidate()
		}
		if !listing {
			return
		}
	}
}

// launcherModels puts the host's answer in the launcher's terms.
func launcherModels(catalog *orcarpc.ChatModelCatalog, err error) tabstrip.LauncherModels {
	if err != nil {
		// A host that has no model lists is not a failure to show.
		var rpcErr *orcarpc.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Code == "method_not_found" {
			return tabstrip.LauncherModels{}
		}
		return tabstrip.LauncherModels{Status: tabstrip.ModelsFailed}
	}
	out := tabstrip.LauncherModels{Models: make([]tabstrip.LauncherModel, 0, len(catalog.Models))}
	for _, model := range catalog.Models {
		efforts := make([]tabstrip.LauncherEffort, 0, len(model.Efforts))
		for _, effort := range model.Efforts {
			efforts = append(efforts, tabstrip.LauncherEffort{Value: effort.Value, Label: effort.Label})
		}
		out.Models = append(out.Models, tabstrip.LauncherModel{
			ID:           model.ID,
			Label:        model.Label,
			Description:  model.Description,
			IsDefault:    model.IsDefault,
			Efforts:      efforts,
			SupportsFast: model.SupportsFastMode,
		})
	}
	switch {
	case catalog.Unavailable != nil && catalog.Unavailable.Reason == "notSignedIn":
		out.Status = tabstrip.ModelsSignedOut
	case catalog.Unavailable != nil && catalog.Unavailable.Reason == "cliMissing":
		out.Status = tabstrip.ModelsCLIMissing
	case catalog.ListingInProgress:
		out.Status = tabstrip.ModelsLoading
	}
	return out
}

// launchInstalledAgent opens a terminal tab running agent on picks, on cl's
// host, and reports whether the host started it. A host the app has since
// switched away from gets nothing.
func (a *App) launchInstalledAgent(cl *orcarpc.Client, worktreeID, groupID string, agent tabstrip.LauncherAgent, picks orcarpc.AgentLaunchPicks) (started bool) {
	if a.Client() != cl {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := cl.SessionTabsCreateAgent(ctx, worktreeID, groupID, agent.ID, picks); err != nil {
		a.PostToast("Could not start " + agent.Name + ": " + err.Error())
		return false
	}
	if a.Client() == cl && !a.syncWorktreeSessionTabs(ctx, cl, worktreeID) {
		a.PostToast(agent.Name + " started, but workspace tabs could not be refreshed")
	}
	return true
}
