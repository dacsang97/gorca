package shell

import (
	"context"
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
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
	var epoch uint64
	if machineID == "" {
		epoch = a.autoProfileEpoch.Load()
	}
	for _, b := range a.Bots.Bots {
		if b.MachineID != machineID || b.Status == "imported" || b.Status == "home_missing" {
			continue
		}
		chats := a.Bots.Detail(b.ID).Chats
		opt := automations.BotOption{ID: b.ID, Name: b.Name, Agent: b.Agent, Model: b.Launch.Model, Paused: b.Paused, ChatsKnown: chats != nil, ProfileEpoch: epoch}
		for _, ch := range chats {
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
	if a.resumeAutomationDraft() {
		return
	}
	a.SetActiveSection(apprail.SectionAutomations)
	a.Automations.OpenCreateForWorkspace(machineID, wt, a.automationMachineList(a.snapshot()))
}

func (a *App) newBotAutomation(b bots.Bot) {
	if a.resumeAutomationDraft() {
		return
	}
	a.manageBotAutomations(b, "")
	a.Automations.OpenCreateForBot(b.MachineID, b.ID, a.automationMachineList(a.snapshot()))
}

func (a *App) newBotItemAutomation(b bots.Bot, it bots.Item) {
	if a.resumeAutomationDraft() {
		return
	}
	if !a.botOn(b.MachineID, b.ID) || it.BotID != "" && it.BotID != b.ID {
		a.PostToast("Open this item from its bot to create an automation.")
		return
	}
	a.manageBotAutomations(b, "")
	a.Automations.OpenCreateForItem(b.MachineID, b.ID, a.automationMachineList(a.snapshot()), automationItemOption(it))
}

func automationItemOption(it bots.Item) automations.BotItemOption {
	return automations.BotItemOption{UID: it.UID, Number: it.Number, Title: orcarpc.PlainBotMentions(it.Title), Status: it.Status}
}

func (a *App) loadAutomationItems(machineID, botID, id string, done func([]automations.BotItemOption, error)) {
	epoch := a.autoProfileEpoch.Load()
	go func() {
		var out struct{ Items []bots.Item }
		err := a.botsCallFor(machineID, botsCallTimeout, "bots.items.owner.list", map[string]any{"botId": botID, "automationId": id, "all": true}, &out)
		var items []automations.BotItemOption
		for _, it := range out.Items {
			// Older hosts ignore automationId and return the bot's unfiltered page.
			for _, l := range it.Links {
				if l.Kind == "automation" && l.Ref == id {
					items = append(items, automationItemOption(it))
					break
				}
			}
		}
		a.postUI(func() {
			if epoch == a.autoProfileEpoch.Load() {
				done(items, err)
			}
		})
	}()
}

func (a *App) openAutomationItem(machineID, botID string, number int) {
	key := fmt.Sprintf("automation:%s:%s:%d", machineID, botID, number)
	if at := a.startItemOpen(key, false); at != nil {
		a.openItem(at, itemHome{machineID: machineID, botID: botID}, number, true)
	}
}

func (a *App) resumeAutomationDraft() bool {
	if !a.Automations.Editor.Open.Peek() {
		return false
	}
	a.SetActiveSection(apprail.SectionAutomations)
	a.PostToast("Save or cancel the open automation draft first.")
	return true
}

func (a *App) manageBotAutomations(b bots.Bot, id string) {
	if a.resumeAutomationDraft() {
		return
	}
	a.Automations.FilterToBot(b.MachineID, b.ID)
	if id != "" {
		a.openAutomationRecord(b.MachineID, id, "")
		a.autoLinkBot = b.ID
	} else {
		a.SetActiveSection(apprail.SectionAutomations)
	}
}

func (a *App) editBotAutomation(b bots.Bot, id string) {
	a.manageBotAutomations(b, id)
	if link := a.Automations.PendingRecord; link.AutomationID == id && link.MachineID == b.MachineID {
		a.autoEditBot = b.ID
	}
}

func (a *App) openAutomationRecord(machineID, automationID, runID string) {
	if automationID == "" || a.resumeAutomationDraft() {
		return
	}
	if !a.automationHostKnown(machineID) {
		a.PostToast("The automation’s host is no longer connected.")
		return
	}
	s := a.Automations
	s.ShowAutomationsList()
	a.autoEditBot, a.autoLinkBot, a.autoArchiveRequest = "", "", nil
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
	key := automations.RowKey(machineID, link.AutomationID)
	row := s.FindRow(key)
	if row == nil && a.autoEditBot == "" && (link.RunID != "" || a.autoLinkBot != "") {
		if a.autoArchiveRequest == nil {
			a.autoArchiveRequest = &link
			go a.fetchArchivedRun(&link, a.autoProfileEpoch.Load())
		}
		return
	}
	s.PendingRecord = automations.RunKey{}
	editBot, owner := a.autoEditBot, a.autoLinkBot
	a.autoEditBot, a.autoLinkBot, a.autoArchiveRequest = "", "", nil
	if row == nil || owner != "" && (row.Automation.Bot == nil || row.Automation.Bot.BotID != owner) {
		a.PostToast("This automation is no longer available on its host.")
		return
	}
	if link.RunID != "" {
		s.OpenRun(key, link.RunID)
		return
	}
	s.OpenDetail(key)
	if editBot != "" {
		s.OpenEditModal(*row)
	}
}

// A one-shot wait deletes its definition, not the run referenced by its message.
func (a *App) fetchArchivedRun(link *automations.RunKey, epoch uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	var page orcarpc.AutomationRunsResponse
	err := a.withMachineClient(ctx, link.MachineID, func(callCtx context.Context, cl *orcarpc.Client) error {
		var readErr error
		page, readErr = cl.AutomationRuns(callCtx, link.AutomationID, link.RunID, 1, false)
		return readErr
	})
	a.postUI(func() {
		if a.autoArchiveRequest != link {
			return
		}
		a.autoArchiveRequest = nil
		s := a.Automations
		if s == nil || s.PendingRecord != *link || link.MachineID == "" && epoch != a.autoProfileEpoch.Load() || !a.automationHostKnown(link.MachineID) {
			return
		}
		defer a.InvalidateViews()
		a.autoLinkBot = ""
		s.PendingRecord = automations.RunKey{}
		if err != nil || len(page.Runs) != 1 || link.RunID != "" && page.Runs[0].ID != link.RunID || page.Runs[0].AutomationID != link.AutomationID {
			a.PostToast("This run is no longer available in the host’s history.")
			return
		}
		run := &page.Runs[0]
		name := strings.TrimSpace(run.Title)
		if name == "" {
			name = "Archived run"
		}
		s.OpenRun(automations.RowKey(link.MachineID, link.AutomationID), run.ID)
		s.ArchivedRun = &automations.HostAutomationRow{
			MachineID: link.MachineID, MachineName: a.botMachineName(link.MachineID),
			Automation: orcarpc.AutomationItem{ID: link.AutomationID, Name: name}, LatestRun: run,
		}
	})
}

func (a *App) editAutomationInChat(row automations.HostAutomationRow) {
	target := row.Automation.Bot
	if target == nil || !a.botOn(row.MachineID, target.BotID) {
		a.PostToast("This bot isn’t available on its host.")
		return
	}
	text := fmt.Sprintf("Help me edit automation %q. Show me its current triggers and ask what I want to change before saving.", row.Automation.ID)
	if target.ResultsTo == "thread" {
		text = fmt.Sprintf("Review automation %q with me. Show what triggers it and where replies are posted. Suggest changes only; I'll apply them in the automation editor.", row.Automation.ID)
	}
	if prev := a.Bots.Asks[target.BotID]; prev != "" {
		text = prev + "\n" + text
	}
	a.Bots.Asks[target.BotID] = text
	a.botsMeta.focusNewBot = target.BotID
	a.openAutomationBot(row.MachineID, target.BotID, "")
}

func (a *App) automationBotSettings(row automations.HostAutomationRow, page string) {
	target := row.Automation.Bot
	if target == nil || !a.botOn(row.MachineID, target.BotID) {
		a.PostToast("This bot isn’t available on its host.")
		return
	}
	a.selectBot(target.BotID)
	a.Bots.ShowSettings(*a.botByID(target.BotID), page)
	a.SetActiveSection(apprail.SectionBots)
}

func (a *App) openAutomationBot(machineID, botID, sessionID string) {
	b := a.botByID(botID)
	if b == nil || b.MachineID != machineID {
		a.PostToast("This bot is not available on the automation’s host.")
		return
	}
	a.selectBot(botID)
	a.Bots.Page, a.Bots.ChatID = "", ""
	if sessionID != "" && sessionID != b.ChatSessionID {
		a.Bots.ChatID = sessionID
	}
	a.SetActiveSection(apprail.SectionBots)
	a.touchBots()
}

func (a *App) openAutomationTarget(row automations.HostAutomationRow) {
	if b := row.Automation.Bot; b != nil {
		session := ""
		if b.Chat != nil {
			session = b.Chat.SessionID
			for _, chat := range a.Bots.Detail(b.BotID).Chats {
				if chat.ID == session && chat.Closed {
					if !b.Chat.HomeIfGone {
						a.PostToast("This bot chat is closed. Edit the automation to choose another chat.")
						return
					}
					session = ""
					break
				}
			}
		}
		a.openAutomationBot(row.MachineID, b.BotID, session)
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
