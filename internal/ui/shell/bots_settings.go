package shell

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

// refreshBotsSettings reads the bots of every reachable machine for Settings, then what each is
// reached through, which may take gh seconds to answer.
func (a *App) refreshBotsSettings() {
	seq := a.botsSettingsSeq.Add(1)
	targets := a.botMachineTargets()
	machines := make([]settings.BotsMachine, len(targets))
	records := make([][]bots.Bot, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Go(func() { machines[i], records[i] = a.readBotsMachine(target) })
	}
	wg.Wait()
	a.postUI(func() {
		if a.botsSettingsSeq.Load() != seq {
			return
		}
		st := &settings.BotsStatus{Machines: slices.Clone(machines)}
		if len(machines) == 0 || len(machines) == 1 && machines[0].Failed {
			// Nothing answered: what was read before stays.
			a.settings.BotsFailed = true
		} else {
			if old := a.settings.Bots; old != nil {
				for i := range st.Machines {
					st.Machines[i].Connectors = connectorsOf(old, st.Machines[i].ID)
				}
			}
			a.settings.Bots, a.settings.BotsFailed = st, false
			a.botsSettingsFaces = map[string]bots.Bot{}
			for i, list := range records {
				for _, b := range list {
					a.botsSettingsFaces[machines[i].ID+"/"+b.ID] = b
				}
			}
		}
		a.invalidateSettings()
	})
	for _, m := range machines {
		if m.Failed || len(m.Bots) == 0 {
			continue
		}
		wg.Go(func() {
			found := a.readBotConnectors(m)
			a.postUI(func() {
				if a.botsSettingsSeq.Load() != seq || a.settings.Bots == nil {
					return
				}
				a.changeBotsMachine(m.ID, func(at *settings.BotsMachine) { at.Connectors = found })
				a.invalidateSettings()
			})
		})
	}
	wg.Wait()
}

// changeBotsMachine shows an edited copy: the page compares the new status with the one it drew, so
// that one must not change under it.
func (a *App) changeBotsMachine(machineID string, edit func(*settings.BotsMachine)) {
	if a.settings.Bots == nil {
		return
	}
	next := &settings.BotsStatus{Machines: slices.Clone(a.settings.Bots.Machines)}
	for i := range next.Machines {
		if next.Machines[i].ID == machineID {
			edit(&next.Machines[i])
		}
	}
	a.settings.Bots = next
}

func connectorsOf(st *settings.BotsStatus, machineID string) []settings.BotConnector {
	for _, m := range st.Machines {
		if m.ID == machineID {
			return m.Connectors
		}
	}
	return nil
}

func (a *App) readBotsMachine(target botMachineTarget) (out settings.BotsMachine, records []bots.Bot) {
	out = settings.BotsMachine{ID: target.id, Name: target.name}
	var list struct {
		Bots                      []map[string]any
		BotsEnabled               bool
		WorkspaceCleanup          *bool
		BotCodeWork, BotQuestions string
		IsOwnerApp                *bool
	}
	if a.botsCallFor(target.id, botsCallTimeout, "bots.list", map[string]any{}, &list) != nil {
		out.Failed = true
		return out, nil
	}
	out.Enabled, out.Cleanup = list.BotsEnabled, list.WorkspaceCleanup
	if list.IsOwnerApp == nil || *list.IsOwnerApp {
		out.CodeWork, out.Questions = list.BotCodeWork, list.BotQuestions
	}
	for _, rec := range list.Bots {
		b := bots.BotFromRecord(rec)
		b.MachineID = target.id
		if out.CodeWork == "" && (list.IsOwnerApp == nil || *list.IsOwnerApp) {
			if defaults, ok := rec["workChoiceDefaults"].(map[string]any); ok {
				out.CodeWork, _ = defaults["codeWork"].(string)
				out.Questions, _ = defaults["questions"].(string)
			}
		}
		records = append(records, b)
		state := "Active"
		switch {
		case b.Status == "imported":
			state = "Imported, not set up"
		case b.Status == "home_missing":
			state = "Folder missing"
		case b.Paused:
			state = "Paused"
		}
		out.Bots = append(out.Bots, settings.BotSummary{ID: b.ID, Name: b.Name, Detail: orcarpc.BotAgentLabel(b.Agent) + " · " + state})
	}
	return out, records
}

// readBotConnectors sums up the connectors of a machine's bots, each kind once.
func (a *App) readBotConnectors(m settings.BotsMachine) []settings.BotConnector {
	statuses := make([]*bots.ConnectorStatus, len(m.Bots))
	var wg sync.WaitGroup
	for i, b := range m.Bots {
		wg.Go(func() {
			var st bots.ConnectorStatus
			if a.botsCallFor(m.ID, botsCallTimeout, "bots.connectors", map[string]any{"botId": b.ID}, &st) == nil {
				statuses[i] = &st
			}
		})
	}
	wg.Wait()
	return summarizeBotConnectors(m.Bots, statuses)
}

// summarizeBotConnectors is each kind of connector with the bots that use it. statuses are the
// bots', in order; nil where one could not be read.
func summarizeBotConnectors(list []settings.BotSummary, statuses []*bots.ConnectorStatus) []settings.BotConnector {
	kinds := []settings.BotConnector{
		{Kind: "discord", Name: "Discord", State: "Not connected"},
		{Kind: "github", Name: "GitHub", State: "Not signed in"},
		{Kind: "webhooks", Name: "Webhooks", State: "None yet"},
	}
	read := false
	for _, st := range statuses {
		read = read || st != nil
	}
	for i := range kinds {
		c := &kinds[i]
		if len(list) > 0 {
			c.BotID = list[0].ID
		}
		if !read {
			c.State = "Unavailable"
			continue
		}
		var users []string
		signedIn, hooks := false, 0
		for at, st := range statuses {
			if st == nil {
				continue
			}
			uses := false
			for _, service := range st.Services {
				if service.Source == c.Kind && service.SignedIn {
					signedIn = true
					// GitHub is this computer's login: only the bots woken by it use it.
					uses = c.Kind == "discord" || service.Wakes
					c.Live = c.Live || service.Wakes
				}
			}
			if c.Kind == "webhooks" {
				for _, hook := range st.Connectors {
					if hook.Kind == c.Kind {
						uses, hooks = true, hooks+1
						c.Live = c.Live || hook.State == "live"
					}
				}
			}
			if uses {
				if len(users) == 0 {
					c.BotID = list[at].ID
				}
				users = append(users, list[at].Name)
			}
		}
		c.Detail = strings.Join(users, ", ")
		switch {
		case hooks == 1:
			c.State = "1 webhook"
		case hooks > 1:
			c.State = fmt.Sprintf("%d webhooks", hooks)
		case c.Live && c.Kind == "discord":
			c.State = "Listening"
		case c.Live:
			c.State = "Watching"
		case signedIn && c.Kind == "discord":
			c.State = "Connected"
		case signedIn:
			c.State = "Signed in"
		}
	}
	return kinds
}

// setBotsOption saves one of a machine's bot settings and shows what it then has.
func (a *App) setBotsOption(machineID, name, key string, on bool, what string) {
	st, busy := a.settings.Bots, settings.BotsBusyKey(machineID, name)
	if st == nil || a.settings.BotsBusy[busy] {
		return
	}
	if a.settings.BotsBusy == nil {
		a.settings.BotsBusy = map[string]bool{}
	}
	a.settings.BotsBusy[busy] = true
	a.invalidateSettings()
	go func() {
		var value any = on
		switch name {
		case settings.BotsCodeWorkSwitch:
			value = "self"
			if on {
				value = "workers"
			}
		case settings.BotsQuestionsSwitch:
			value = "chat"
			if on {
				value = "needs-you"
			}
		}
		err := a.botsCallFor(machineID, botsCallTimeout, "settings.update", map[string]any{key: value}, nil)
		if err == nil {
			a.refreshBotsList()
		}
		a.postUI(func() {
			delete(a.settings.BotsBusy, busy)
			if err != nil {
				a.PostToast(what + " could not be saved: " + err.Error())
			} else {
				a.changeBotsMachine(machineID, func(m *settings.BotsMachine) {
					switch name {
					case settings.BotsCleanupSwitch:
						m.Cleanup = &on
					case settings.BotsCodeWorkSwitch:
						m.CodeWork = value.(string)
					case settings.BotsQuestionsSwitch:
						m.Questions = value.(string)
					case settings.BotsEnabledSwitch:
						m.Enabled = on
					}
				})
			}
			a.InvalidateViews()
		})
		if err == nil {
			a.refreshBotsSettings()
		}
	}()
}

// openBotSettings shows a bot's settings in the Bots area.
func (a *App) openBotSettings(machineID, botID string, connectors bool) {
	page := ""
	if connectors {
		page = "Connectors"
	}
	show := func() bool {
		b := a.botByID(botID)
		if b == nil || b.MachineID != machineID {
			return false
		}
		a.selectBot(botID)
		a.Bots.ShowSettings(*b, page)
		a.SetActiveSection(apprail.SectionBots)
		return true
	}
	if show() {
		return
	}
	// The Bots area may not have listed it yet.
	go func() {
		a.refreshBotsList()
		a.postUI(func() {
			if !show() {
				a.PostToast("This bot is not available right now")
			}
		})
	}()
}

func (a *App) botsSettingsCallbacks(cb *settings.Callbacks, p theme.Palette) {
	cb.OnRefreshBots = func() { go a.refreshBotsSettings() }
	cb.OnSetBots = func(machineID string, on bool) {
		a.setBotsOption(machineID, settings.BotsEnabledSwitch, "gorcaBotsEnabled", on, "Enable bots")
	}
	cb.OnSetBotCleanup = func(machineID string, on bool) {
		a.setBotsOption(machineID, settings.BotsCleanupSwitch, "gorcaBotWorkspaceCleanup", on, "Automatic cleanup")
	}
	cb.OnSetBotWorkers = func(id string, on bool) {
		a.setBotsOption(id, settings.BotsCodeWorkSwitch, settings.BotsCodeWorkSwitch, on, "Use worker agents")
	}
	cb.OnSetBotQuestions = func(id string, on bool) {
		a.setBotsOption(id, settings.BotsQuestionsSwitch, settings.BotsQuestionsSwitch, on, "Track tasks and questions")
	}
	cb.WorkspaceShortcut = workspaceShortcut
	cb.OnBotItemKeys = func(keys bots.ItemKeys) {
		a.settings.BotItemKeys = keys
		a.saveAppPreferences()
	}
	cb.OnAskBotAgentSwitch = func(ask bool) {
		a.settings.AskBotAgentSwitch = ask
		a.saveAppPreferences()
		a.InvalidateViews()
	}
	cb.OnOpenBot = a.openBotSettings
	cb.RenderBotFace = func(machineID, botID string, size float32) {
		bots.RenderFace(a.Bots, a.botsSettingsFaces[machineID+"/"+botID], size, p)
	}
}
