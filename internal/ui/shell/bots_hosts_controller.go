package shell

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

// botsCallForHost routes one bots RPC to the computer that owns the bot or request: this computer's
// local owner socket for "local"/"" (preserving the desktop owner identity), otherwise a client of
// its own to the paired machine through the existing machine clients (ConnectMachine).
func (a *App) botsCallForHost(hostID string, timeout time.Duration, method string, params any, out any) error {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || hostID == "local" {
		local, err := a.botsLocal()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return local.Call(ctx, method, params, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return a.withMachineClient(ctx, hostID, func(ctx context.Context, cl *orcarpc.Client) error {
		return cl.Call(ctx, method, params, out)
	})
}

// botHostOfID is the host id last seen for bot id ("" when unknown/local).
func (a *App) botHostOfID(id string) string {
	if id == "" {
		return ""
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if h := a.botHostByID[id]; h != "" && h != "local" {
		return h
	}
	return ""
}

// setBotHostsMap records each listed bot's host for RPC routing.
func (a *App) setBotHostsMap(list []bots.Bot) {
	next := make(map[string]string, len(list))
	for _, b := range list {
		if b.ID == "" {
			continue
		}
		host := strings.TrimSpace(b.HostID)
		if host == "" || host == "local" {
			host = "local"
		}
		next[b.ID] = host
	}
	a.mu.Lock()
	a.botHostByID = next
	a.mu.Unlock()
}

// botHostForParams picks the host for a bots.* call: the explicit bot id when the caller knows it,
// else hostId/botId in the params (so all existing callbacks route to the bot's computer without
// changing their signatures), defaulting to this computer.
func (a *App) botHostForParams(bot string, params any) string {
	if host := a.botHostOfID(bot); host != "" {
		return host
	}
	if m, ok := params.(map[string]any); ok {
		if h, _ := m["hostId"].(string); h != "" && h != "local" {
			return h
		}
		if id, _ := m["botId"].(string); id != "" {
			if host := a.botHostOfID(id); host != "" {
				return host
			}
		}
	}
	return ""
}

func (a *App) machineLabel(id string) string {
	if id == "" {
		return "This computer"
	}
	a.mu.RLock()
	custom := a.machineNames[id]
	var catName string
	if mc, ok := a.machineCatalogs[id]; ok {
		catName = mc.Name
		if mc.SavedName != "" && catName == "Unavailable" {
			catName = mc.SavedName
		}
	}
	a.mu.RUnlock()
	if custom != "" {
		return custom
	}
	if catName != "" {
		return catName
	}
	return id
}

func (a *App) machineIDsForHosts() []string {
	a.mu.RLock()
	order := append([]string(nil), a.machineOrder...)
	a.mu.RUnlock()
	seen := map[string]bool{}
	var ids []string
	for _, id := range order {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

// loadBotHostViews lists bots on every paired host and reads held asks for offline hosts,
// stamping remote bot records with their machine id (the same id the UI routes by).
func (a *App) loadBotHostViews(localList []map[string]any) (list []bots.Bot, hosts []bots.HostOption, status map[string]bots.HostStatus) {
	hosts = []bots.HostOption{{ID: "local", Label: "This computer", Local: true}}
	status = map[string]bots.HostStatus{"local": {State: "ready"}}
	for _, rec := range localList {
		rec["hostId"] = "local"
		list = append(list, bots.BotFromRecord(rec))
	}
	for _, id := range a.machineIDsForHosts() {
		hosts = append(hosts, bots.HostOption{ID: id, Label: a.machineLabel(id)})
		var remote struct {
			Bots        []map[string]any `json:"bots"`
			BotsEnabled bool             `json:"botsEnabled"`
		}
		err := a.botsCallForHost(id, botsCallTimeout, "bots.list", map[string]any{}, &remote)
		if err != nil {
			msg := err.Error()
			if errors.Is(err, errBotsNotHere) || strings.Contains(msg, "cannot be reached") || strings.Contains(msg, "no connected transport") {
				msg = "Couldn't reach " + a.machineLabel(id) + "."
			}
			state := "offline"
			if strings.Contains(strings.ToLower(msg), "forbidden") || strings.Contains(strings.ToLower(msg), "permission") || strings.Contains(strings.ToLower(msg), "bots-host-access") {
				state = "unavailable"
			}
			if strings.Contains(strings.ToLower(msg), "unknown method") || strings.Contains(strings.ToLower(msg), "method_not_found") || strings.Contains(strings.ToLower(msg), "not_supported") {
				state = "outdated"
				msg = "Update the paired computer to add its bots."
			}
			status[id] = bots.HostStatus{State: state, Message: msg}
			continue
		}
		if !remote.BotsEnabled {
			status[id] = bots.HostStatus{State: "unavailable", Message: "Bots are off on " + a.machineLabel(id) + ". Turn them on there to manage them here."}
			continue
		}
		status[id] = bots.HostStatus{State: "ready"}
		for _, rec := range remote.Bots {
			rec["hostId"] = id
			list = append(list, bots.BotFromRecord(rec))
		}
	}
	var held struct {
		Asks []bots.HeldAsk `json:"asks"`
	}
	if a.botsCallForHost("local", botsCallTimeout, "bots.heldAsks", map[string]any{}, &held) == nil {
		for _, ask := range held.Asks {
			st := status[ask.HostID]
			st.Held = append(st.Held, ask)
			status[ask.HostID] = st
		}
	}
	return list, hosts, status
}

// reconnectBotHost retries reaching a paired host and reloads the aggregated bot list.
func (a *App) reconnectBotHost(hostID string) {
	if hostID == "" || hostID == "local" {
		return
	}
	a.refreshBots(false, "")
	a.InvalidateViews()
}
