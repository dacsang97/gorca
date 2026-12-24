package shell

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

// chatAgentInventory is the agents the host knows how to run a chat with.
type chatAgentInventory struct {
	// agents are in the launcher's order; runnable marks, by id, those the
	// host can start now.
	agents   []orcarpc.RegisteredAgent
	runnable map[string]bool
	checked  time.Time
	loading  bool
}

// modelCatalogEntry is one agent's models: as the launcher shows them, and
// as the host sent them, which a chat's picker reads.
type modelCatalogEntry struct {
	models  tabstrip.LauncherModels
	chat    []orcarpc.ChatModel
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
		a.InvalidateViews()
	}()
	return cl, inventory
}

// chatInventory reads the agents cl's host knows how to run a chat with,
// asking again once the last answer is a few seconds old. A host without
// chats answers with an error and offers none.
func (a *App) chatInventory(cl *orcarpc.Client) chatAgentInventory {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cl == nil {
		return chatAgentInventory{}
	}
	host := &a.launcher
	isPrimary := a.client == cl
	if !isPrimary {
		if a.remoteLaunchers == nil {
			a.remoteLaunchers = make(map[*orcarpc.Client]*launcherHost)
		}
		host = a.remoteLaunchers[cl]
		if host == nil {
			host = &launcherHost{}
			a.remoteLaunchers[cl] = host
		}
	}
	inventory := host.chat
	if inventory.loading || time.Since(inventory.checked) < agentInventoryTTL {
		return inventory
	}
	host.chat.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		agents, _ := cl.AgentSessionAgents(ctx)
		slices.SortStableFunc(agents, func(x, y orcarpc.RegisteredAgent) int {
			return launcherAgentRank(x.Key()) - launcherAgentRank(y.Key())
		})
		runnable := make(map[string]bool, len(agents))
		for _, agent := range agents {
			if agent.Runnable() {
				runnable[agent.Key()] = true
			}
		}
		a.mu.Lock()
		if isPrimary && a.client != cl {
			a.mu.Unlock()
			return
		}
		host.chat = chatAgentInventory{agents: agents, runnable: runnable, checked: time.Now()}
		a.mu.Unlock()
		a.InvalidateViews()
	}()
	return inventory
}

// chatAgents reports which agents the host can run a chat with, by id.
func (a *App) chatAgents(cl *orcarpc.Client) map[string]bool {
	return a.chatInventory(cl).runnable
}

// agentCatalog reads the models the host lists for agent, asking again once
// the last answer is about a minute old.
func (a *App) agentCatalog(cl *orcarpc.Client, agentID string) modelCatalogEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cl == nil {
		return modelCatalogEntry{models: tabstrip.LauncherModels{Status: uikit.ModelsLoading}}
	}
	host := &a.launcher
	isPrimary := a.client == cl
	if !isPrimary {
		if a.remoteLaunchers == nil {
			a.remoteLaunchers = make(map[*orcarpc.Client]*launcherHost)
		}
		host = a.remoteLaunchers[cl]
		if host == nil {
			host = &launcherHost{}
			a.remoteLaunchers[cl] = host
		}
	}
	entry, known := host.catalogs[agentID]
	if !known {
		entry.models.Status = uikit.ModelsLoading
	}
	if entry.loading || time.Since(entry.checked) < modelCatalogTTL {
		return entry
	}
	if host.catalogs == nil {
		host.catalogs = make(map[string]modelCatalogEntry)
	}
	entry.loading = true
	host.catalogs[agentID] = entry
	go a.loadAgentModelsOn(host, isPrimary, cl, agentID)
	return entry
}

func (a *App) agentModels(cl *orcarpc.Client, agentID string) tabstrip.LauncherModels {
	return a.agentCatalog(cl, agentID).models
}

// chatAgentModels is agent's models for the picker of a chat on cl's host.
func (a *App) chatAgentModels(cl *orcarpc.Client, agentID string) chatpane.AgentModels {
	entry := a.agentCatalog(cl, agentID)
	return chatpane.AgentModels{Status: entry.models.Status, Models: entry.chat}
}

// loadAgentModelsOn fetches agent's models and, while the host is still asking
// the agent's CLI, waits for that listing so the panel fills in by itself.
func (a *App) loadAgentModelsOn(host *launcherHost, isPrimary bool, cl *orcarpc.Client, agentID string) {
	for attempt := 0; ; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		catalog, err := cl.AgentSessionModelCatalog(ctx, agentID, attempt > 0)
		cancel()
		listing := err == nil && catalog.ListingInProgress && attempt < modelListingWaits
		a.mu.Lock()
		if isPrimary && a.client != cl {
			a.mu.Unlock()
			return
		}
		entry := modelCatalogEntry{models: launcherModels(catalog, err), checked: time.Now(), loading: listing}
		if catalog != nil {
			entry.chat = catalog.Models
		}
		if host.catalogs == nil {
			host.catalogs = make(map[string]modelCatalogEntry)
		}
		host.catalogs[agentID] = entry
		a.mu.Unlock()
		a.InvalidateViews()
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
		return tabstrip.LauncherModels{Status: uikit.ModelsFailed}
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
		out.Status = uikit.ModelsSignedOut
	case catalog.Unavailable != nil && catalog.Unavailable.Reason == "cliMissing":
		out.Status = uikit.ModelsCLIMissing
	case catalog.ListingInProgress:
		out.Status = uikit.ModelsLoading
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
