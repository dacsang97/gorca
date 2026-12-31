package shell

import (
	"context"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/automations"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

func (a *App) automationHostKnown(machineID string) bool {
	if machineID == "" {
		return true
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	_, known := a.machineCatalogs[machineID]
	return known || machineID == a.activeMachineID || len(a.machineOrder) == 0
}

func (a *App) automationBots(machineID string) []automations.BotOption {
	var options []automations.BotOption
	if a.Bots == nil {
		return nil
	}
	for _, b := range a.Bots.Bots {
		if b.MachineID != machineID || b.Status == "imported" || b.Status == "home_missing" {
			continue
		}
		opt := automations.BotOption{ID: b.ID, Name: b.Name, Paused: b.Paused}
		for _, ch := range a.Bots.Detail(b.ID).Chats {
			if ch.Closed || ch.Home || ch.GroupID != "" || ch.ID == "" {
				continue
			}
			title := ch.Title
			if title == "" {
				title = ch.ID
			}
			opt.Chats = append(opt.Chats, automations.BotChatOption{ID: ch.ID, Name: title})
		}
		options = append(options, opt)
	}
	return options
}

func (a *App) newWorkspaceAutomation(machineID string, wt state.Worktree) {
	a.SetActiveSection(apprail.SectionAutomations)
	s := a.Automations
	s.OpenCreateModal(machineID, a.automationMachineList(a.snapshot()))
	if wt.ID != "" && !wt.Archived {
		s.Editor.WorkspaceIndex.Set(0)
		s.Editor.RepoID.Set(wt.RepoID)
		s.Editor.WorkspaceID.Set(wt.ID)
	}
}

func (a *App) newBotAutomation(b bots.Bot) {
	a.manageBotAutomations(b, "")
	a.Automations.OpenCreateForBot(b.MachineID, b.ID, a.automationMachineList(a.snapshot()))
}

func (a *App) manageBotAutomations(b bots.Bot, id string) {
	a.Automations.FilterToBot(b.MachineID, b.ID)
	if id != "" {
		a.openAutomationRecord(b.MachineID, id, "")
	} else {
		a.SetActiveSection(apprail.SectionAutomations)
	}
}

func (a *App) openAutomationRecord(machineID, automationID, runID string) {
	if automationID == "" {
		return
	}
	s := a.Automations
	s.ShowAutomationsList()
	a.autoLinkAfter = a.autoCatalogSeq.Load()
	s.PendingRecord = automations.RunKey{MachineID: machineID, AutomationID: automationID, RunID: runID}
	if a.currentSection() == apprail.SectionAutomations {
		go a.refreshMachineAutomations(context.Background(), machineID)
	}
	a.SetActiveSection(apprail.SectionAutomations)
}

// A link may arrive before this machine's first catalog, or name a run older than the first page.
func (a *App) resolveAutomationRecord(machineID string) {
	s := a.Automations
	link := s.PendingRecord
	if link.AutomationID == "" || link.MachineID != machineID {
		return
	}
	s.PendingRecord = automations.RunKey{}
	key := automations.RowKey(machineID, link.AutomationID)
	if s.FindRow(key) == nil {
		a.PostToast("This automation is no longer available on its host.")
		return
	}
	if link.RunID == "" {
		s.OpenDetail(key)
	} else {
		s.OpenRun(key, link.RunID)
	}
}

func (a *App) openAutomationBot(machineID, botID, sessionID string) {
	b := a.botByID(botID)
	if b == nil || b.MachineID != machineID {
		a.PostToast("This bot is not available on the automation’s host.")
		return
	}
	a.selectBot(botID)
	a.Bots.Page = ""
	if sessionID != "" && sessionID != b.ChatSessionID {
		a.Bots.ChatID = sessionID
	}
	a.SetActiveSection(apprail.SectionBots)
	a.touchBots()
}

func (a *App) openAutomationTarget(row automations.HostAutomationRow) {
	if b := row.Automation.Bot; b != nil {
		a.openAutomationBot(row.MachineID, b.BotID, "")
		return
	}
	id := row.Automation.WorkspaceID
	if (id == nil || *id == "") && row.LatestRun != nil {
		id = row.LatestRun.WorkspaceID
	}
	if id == nil || *id == "" {
		return
	}
	for _, machine := range a.automationMachineList(a.snapshot()) {
		if machine.ID != row.MachineID {
			continue
		}
		for _, space := range machine.Spaces {
			if space.ID == *id && !space.Archived {
				a.SetActiveSection(apprail.SectionWorkspaces)
				a.selectMachineSpace(machine.ID, space)
				return
			}
		}
	}
	a.PostToast("This workspace is no longer available on its host.")
}
