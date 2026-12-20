package shell

import (
	"context"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/egoist/mygo"
)

// agentRescanTimeout covers a slow login shell on top of the detection.
const agentRescanTimeout = 20 * time.Second

// agentSurfaceCache is how this computer opens new agents, as last read.
type agentSurfaceCache struct {
	surfaces orcarpc.AgentSurfaces
	checked  time.Time
	loading  bool
}

// agentSurfaces is how agents opened from this computer start: its own
// setting, whichever machine's workspace is open.
func (a *App) agentSurfaces() orcarpc.AgentSurfaces {
	a.mu.Lock()
	defer a.mu.Unlock()
	cache := a.launcher.surfaces
	if cache.loading || time.Since(cache.checked) < agentInventoryTTL {
		return cache.surfaces
	}
	a.launcher.surfaces.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		var surfaces orcarpc.AgentSurfaces
		err := a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) error {
			var err error
			surfaces, err = cl.AgentSurfaces(ctx)
			return err
		})
		a.mu.Lock()
		// A failed read keeps the last answer.
		if err == nil {
			a.launcher.surfaces.surfaces = surfaces
		}
		a.launcher.surfaces.checked, a.launcher.surfaces.loading = time.Now(), false
		a.mu.Unlock()
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
	return cache.surfaces
}

// noteAgentSurfaces gives the launcher a choice Settings just read or made.
func (a *App) noteAgentSurfaces(surfaces orcarpc.AgentSurfaces) {
	a.mu.Lock()
	a.launcher.surfaces.surfaces, a.launcher.surfaces.checked = surfaces, time.Now()
	a.mu.Unlock()
	if a.Invalidate != nil {
		a.Invalidate()
	}
}

// refreshAgentsStatus reads this computer's agent CLIs for Settings. With
// rescan the runtime reads the shell's PATH again first, so a CLI installed
// since it started is found.
func (a *App) refreshAgentsStatus(rescan bool) {
	mygo.RunOnMain(func() {
		a.settings.AgentsBusy = true
		a.invalidateSettings()
	})
	var st settings.AgentsStatus
	saves := a.agentSurfaceSaves.Load()
	ctx, cancel := context.WithTimeout(context.Background(), agentRescanTimeout)
	defer cancel()
	err := a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) error {
		if rescan {
			if err := cl.RefreshAgents(ctx); err != nil {
				return err
			}
		}
		var err error
		if st.Installed, err = cl.InstalledAgents(ctx, ""); err != nil {
			return err
		}
		if st.Surfaces, err = cl.AgentSurfaces(ctx); err != nil {
			return err
		}
		// A runtime without chats answers with an error: its agents still open in a terminal.
		agents, _ := cl.AgentSessionAgents(ctx)
		st.Chat = make(map[string]bool, len(agents))
		for _, agent := range agents {
			if agent.Runnable() {
				st.Chat[agent.Key()] = true
			}
		}
		return nil
	})
	if err == nil && rescan {
		// The + menu lists the agents found now, not the ones it cached.
		a.mu.Lock()
		a.launcher.inventory, a.launcher.chat = nil, chatAgentInventory{}
		a.mu.Unlock()
	}
	mygo.RunOnMain(func() {
		a.settings.AgentsBusy = false
		a.settings.AgentsFailed = err != nil
		if err == nil {
			// A choice made while this read was under way is the newer one.
			if shown := a.settings.Agents; shown != nil && a.agentSurfaceSaves.Load() != saves {
				st.Surfaces = shown.Surfaces
			}
			a.settings.Agents = &st
			a.noteAgentSurfaces(st.Surfaces)
		} else if rescan {
			a.PostToast("Couldn’t detect installed agents: " + err.Error())
		}
		a.invalidateSettings()
	})
}

// setAgentSurfaces saves how new agents open on this computer. Settings and
// the launcher show the choice at once; a save that fails puts back what the
// runtime has.
func (a *App) setAgentSurfaces(next orcarpc.AgentSurfaces) {
	st := a.settings.Agents
	if st == nil {
		return
	}
	notice := keptSurfaceNotice(st, next)
	st.Surfaces = next
	a.noteAgentSurfaces(next)
	a.invalidateSettings()
	turn := a.agentSurfaceSaves.Add(1)
	go func() {
		// Each save carries the whole choice, so only the latest needs to land.
		a.agentSurfaceSaving.Lock()
		defer a.agentSurfaceSaving.Unlock()
		if a.agentSurfaceSaves.Load() != turn {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		err := a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) error {
			return cl.SetAgentSurfaces(ctx, next)
		})
		if err != nil {
			a.PostToast("Agent settings could not be saved. Try again.")
			a.refreshAgentsStatus(false)
			return
		}
		if notice != "" {
			a.PostToast(notice)
		}
	}()
}

// keptSurfaceNotice says what a new default surface changes, naming the
// agents that keep the surface the user set for them. It is "" when the
// default stays.
func keptSurfaceNotice(st *settings.AgentsStatus, next orcarpc.AgentSurfaces) string {
	if next.Default == st.Surfaces.Default {
		return ""
	}
	chat := next.Default == "chat"
	var kept []string
	for _, agent := range st.Installed {
		if own, set := next.PerAgent[agent.ID]; set && own != chat && st.Chat[agent.ID] {
			kept = append(kept, agent.Name)
		}
	}
	notice, stay, stays := "Agents now open in the terminal.", " stay as chats, as you set.", " stays as a chat, as you set."
	if chat {
		notice, stay, stays = "Agents now open as chats.", " stay in the terminal, as you set.", " stays in the terminal, as you set."
	}
	switch len(kept) {
	case 0:
		return notice
	case 1:
		return notice + " " + kept[0] + stays
	}
	last := len(kept) - 1
	return notice + " " + strings.Join(kept[:last], ", ") + " and " + kept[last] + stay
}
