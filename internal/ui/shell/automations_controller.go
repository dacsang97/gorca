package shell

import (
	"context"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/automations"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

const (
	remoteAutomationIdlePollInterval = 15 * time.Second
	remoteAutomationFastPollInterval = 3 * time.Second
)

type pendingAutomationFocus struct {
	machineID       string
	workspaceID     string
	runID           string
	automationID    string
	chatSessionID   string
	terminalPtyID   string
	terminalPaneKey string
	agent           string
	title           string
	resumeRequested bool
}

func (a *App) currentSection() string {
	a.mu.RLock()
	sec := a.activeSection
	a.mu.RUnlock()
	if sec == "" {
		return apprail.SectionWorkspaces
	}
	return sec
}

func (a *App) currentActiveMachineID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.activeMachineID
}

// SetActiveSection changes the visible page without mutating the workspace layout.
// Remote paired-host polling runs ONLY while `Automations` is open so normal coding has zero polling overhead.
func (a *App) SetActiveSection(section string) {
	if section == "" {
		section = apprail.SectionWorkspaces
	}
	a.mu.Lock()
	prev := a.activeSection
	if prev == "" {
		prev = apprail.SectionWorkspaces
	}
	a.activeSection = section
	a.mu.Unlock()

	if prev == apprail.SectionBots && section != apprail.SectionBots {
		a.botsSectionLeft()
	}
	if section == apprail.SectionBots && prev != apprail.SectionBots {
		a.botsSectionEntered()
	}
	if prev != section {
		if prev == apprail.SectionSettings {
			a.StopSettingsWatch()
			a.settings.ResetNavigation()
			if section == apprail.SectionWorkspaces {
				a.workbenchFocus.Set(true)
			}
		}
		if section == apprail.SectionSettings {
			a.settingsReturnSection = prev
			a.startSettingsWatch()
		}
	}

	if section == apprail.SectionAutomations && a.Automations != nil {
		if prev != apprail.SectionAutomations {
			a.Automations.CatalogLoading = len(a.Automations.Rows) == 0
			go a.RefreshAllAutomations(context.Background())
		}
		a.startRemoteAutomationsPoller()
	} else {
		a.stopRemoteAutomationsPoller()
	}
	a.InvalidateViews()
}

func (a *App) startRemoteAutomationsPoller() {
	a.autoPollMu.Lock()
	if a.autoPollCancel != nil {
		a.autoPollMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.autoPollCancel = cancel
	a.autoPollMu.Unlock()

	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var lastPoll time.Time

		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if a.currentSection() != apprail.SectionAutomations {
					return
				}
				interval := remoteAutomationIdlePollInterval
				if a.hasActiveRemoteAutoRun.Load() {
					interval = remoteAutomationFastPollInterval
				}
				if !lastPoll.IsZero() && now.Sub(lastPoll) < interval {
					continue
				}
				lastPoll = now
				a.refreshNonActiveMachinesAutomations(ctx)
			}
		}
	}()
}

func (a *App) stopRemoteAutomationsPoller() {
	a.autoPollMu.Lock()
	cancel := a.autoPollCancel
	a.autoPollCancel = nil
	a.autoPollMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) automationMachineList(snap state.Snapshot) []automations.MachineInfo {
	cats := a.machineCatalogsForSidebar(snap)
	if len(cats) == 0 {
		return []automations.MachineInfo{{
			ID:       "",
			Name:     "This computer",
			Online:   snap.Runtime.Connected,
			Projects: snap.Projects,
			Spaces:   snap.Worktrees,
			Bots:     a.automationBots(""),
		}}
	}
	out := make([]automations.MachineInfo, 0, len(cats))
	for _, mc := range cats {
		out = append(out, automations.MachineInfo{
			ID:       mc.ID,
			Name:     mc.Name,
			Online:   mc.Status == "" || mc.Status == "Connected",
			Projects: mc.Projects,
			Spaces:   mc.Spaces,
			Bots:     a.automationBots(mc.ID),
		})
	}
	return out
}

func (a *App) knownMachineIDsAndNames() []struct{ id, name string } {
	a.mu.RLock()
	defer a.mu.RUnlock()
	seen := map[string]bool{"": true}
	localName := "This computer"
	if mc, ok := a.machineCatalogs[""]; ok && mc.Name != "" {
		localName = mc.Name
	}
	list := []struct{ id, name string }{{id: "", name: localName}}
	for _, id := range a.machineOrder {
		if seen[id] {
			continue
		}
		seen[id] = true
		name := id
		if mc, ok := a.machineCatalogs[id]; ok && mc.Name != "" {
			name = mc.Name
		}
		if custom := a.machineNames[id]; custom != "" {
			name = custom
		}
		list = append(list, struct{ id, name string }{id: id, name: name})
	}
	return list
}

func (a *App) RefreshAllAutomations(ctx context.Context) {
	for _, m := range a.knownMachineIDsAndNames() {
		mid, mname := m.id, m.name
		go a.refreshMachineAutomationsNamed(ctx, mid, mname)
	}
}

func (a *App) refreshNonActiveMachinesAutomations(ctx context.Context) {
	activeID := a.currentActiveMachineID()
	for _, m := range a.knownMachineIDsAndNames() {
		if m.id == activeID {
			continue
		}
		a.refreshMachineAutomationsNamed(ctx, m.id, m.name)
	}
}

func (a *App) refreshMachineAutomations(ctx context.Context, machineID string) {
	name := "This computer"
	if machineID != "" {
		name = machineID
		a.mu.RLock()
		if mc, ok := a.machineCatalogs[machineID]; ok && mc.Name != "" {
			name = mc.Name
		}
		a.mu.RUnlock()
	}
	a.refreshMachineAutomationsNamed(ctx, machineID, name)
}

func (a *App) syncRemoteAutoRunFlagUI() {
	if a.Automations != nil {
		a.hasActiveRemoteAutoRun.Store(a.Automations.HasActiveRemoteRun())
	} else {
		a.hasActiveRemoteAutoRun.Store(false)
	}
}

func (a *App) refreshMachineAutomationsNamed(ctx context.Context, machineID, machineName string) {
	epoch, seq := a.autoProfileEpoch.Load(), a.autoCatalogSeq.Add(1)
	cCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var resp orcarpc.AutomationListResponse
	err := a.withMachineClient(cCtx, machineID, func(callCtx context.Context, cl *orcarpc.Client) error {
		var lErr error
		resp, lErr = cl.AutomationList(callCtx)
		return lErr
	})
	if ctx.Err() != nil {
		return
	}
	a.postUI(func() {
		s := a.Automations
		if s == nil || machineID == "" && epoch != a.autoProfileEpoch.Load() || seq < a.autoCatalogApplied[machineID] || !a.automationHostKnown(machineID) {
			return
		}
		if a.autoCatalogApplied == nil {
			a.autoCatalogApplied = make(map[string]uint64)
		}
		a.autoCatalogApplied[machineID] = seq
		if err != nil {
			s.CatalogLoading = false
			s.CatalogErrors[machineID] = machineName
			if s.PendingRecord.AutomationID != "" && s.PendingRecord.MachineID == machineID && seq > a.autoLinkAfter {
				s.PendingRecord = automations.RunKey{}
				a.PostToast("Couldn’t open this automation. Retry the host connection.")
			}
		} else {
			var viewing automations.RunKey
			if s.EffectivePageView() == "run" && s.SelectedRunID != "" {
				if row := s.FindRow(s.SelectedRowKey); row != nil && row.MachineID == machineID {
					viewing = automations.RunKey{MachineID: machineID, AutomationID: row.Automation.ID, RunID: s.SelectedRunID}
				}
			}
			s.UpsertMachineCatalog(machineID, machineName, resp)
			if viewing.RunID != "" && s.FindRow(automations.RowKey(machineID, viewing.AutomationID)) == nil {
				s.PendingRecord = viewing
				a.resolveAutomationRecord(machineID)
			} else if seq > a.autoLinkAfter {
				a.resolveAutomationRecord(machineID)
			}
			a.syncRemoteAutoRunFlagUI()
			if a.currentSection() == apprail.SectionAutomations {
				a.refreshAutomationHistory(machineID)
			}
		}
		a.InvalidateViews()
	})
}

func (a *App) fetchAutomationRunsAsync(machineID, automationID string) {
	if automationID != "" {
		a.requestAutomationHistory(automations.HistoryScope{MachineID: machineID, AutomationID: automationID}, false)
	}
}

func (a *App) fetchFullAutomationRunAsync(machineID, automationID, runID string) {
	if runID == "" {
		return
	}
	epoch := a.autoProfileEpoch.Load()
	go func() {
		cCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var runsResp orcarpc.AutomationRunsResponse
		err := a.withMachineClient(cCtx, machineID, func(callCtx context.Context, cl *orcarpc.Client) error {
			var rErr error
			runsResp, rErr = cl.AutomationRuns(callCtx, automationID, runID, 1, false)
			return rErr
		})
		a.postUI(func() {
			s := a.Automations
			key := automations.RowKey(machineID, automationID)
			if s == nil || machineID == "" && epoch != a.autoProfileEpoch.Load() || s.FindRow(key) == nil {
				return
			}
			if err != nil || len(runsResp.Runs) == 0 || runsResp.Runs[0].ID != runID || runsResp.Runs[0].AutomationID != automationID {
				delete(s.FullRunFetched, automations.RunKey{MachineID: machineID, AutomationID: automationID, RunID: runID})
				if s.SelectedRowKey == key && s.SelectedRunID == runID {
					s.OpenDetail(key)
					a.PostToast("Couldn’t load this run. It may have expired from history.")
				}
			} else {
				s.UpsertSingleRun(machineID, runsResp.Runs[0])
				a.syncRemoteAutoRunFlagUI()
			}
			a.InvalidateViews()
		})
	}()
}

func (a *App) automationsCallbacks(pal theme.Palette) automations.Callbacks {
	return automations.Callbacks{
		Palette:     pal,
		RailVisible: a.railVisible,
		Machines: func() []automations.MachineInfo {
			a.Bots.Rev.Track()
			return a.automationMachineList(a.snapshot())
		},
		OnLoadRuns:    a.loadAutomationRuns,
		OnLoadMore:    a.loadMoreAutomationRuns,
		OnOpenTarget:  a.openAutomationTarget,
		AgentModels:   a.botAgentModels,
		OnEditInChat:  a.editAutomationInChat,
		OnBotSettings: a.automationBotSettings,
		OnLoadItems:   a.loadAutomationItems,
		OnOpenItem:    a.openAutomationItem,
		OnCheckEvents: a.checkAutomationEvents,
		OnRefresh: func() {
			go a.RefreshAllAutomations(context.Background())
		},
		OnSelectAutomation: func(row automations.HostAutomationRow) {
			a.fetchAutomationRunsAsync(row.MachineID, row.Automation.ID)
		},
		OnFetchFullRun: a.fetchFullAutomationRunAsync,
		OnToggleEnabled: func(row automations.HostAutomationRow, enabled bool) {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
				defer cancel()
				err := a.withMachineClient(ctx, row.MachineID, func(callCtx context.Context, cl *orcarpc.Client) error {
					_, uErr := cl.AutomationUpdate(callCtx, row.Automation.ID, map[string]any{"enabled": enabled}, row.ExpectedOwner())
					return uErr
				})
				if err != nil {
					a.PostToast("Update automation failed: " + err.Error())
					return
				}
				a.refreshMachineAutomations(context.Background(), row.MachineID)
			}()
		},
		OnRunNow: func(row automations.HostAutomationRow) { a.startManualAutomation(row, "") },
		OnRerun:  a.startManualAutomation,
		OnCancelRun: func(row automations.HostAutomationRow, run orcarpc.AutomationRunItem) {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
				defer cancel()
				err := a.withMachineClient(ctx, row.MachineID, func(callCtx context.Context, cl *orcarpc.Client) error {
					_, cErr := cl.AutomationCancelRun(callCtx, row.Automation.ID, run.ID, row.ExpectedOwner())
					return cErr
				})
				if err != nil {
					a.PostToast("Cancel run failed: " + err.Error())
					return
				}
				a.PostToast("Automation run cancelled")
				a.refreshMachineAutomations(context.Background(), row.MachineID)
			}()
		},
		OnDelete: func(row automations.HostAutomationRow) {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
				defer cancel()
				err := a.withMachineClient(ctx, row.MachineID, func(callCtx context.Context, cl *orcarpc.Client) error {
					return cl.AutomationDelete(callCtx, row.Automation.ID, row.ExpectedOwner())
				})
				if err != nil {
					a.PostToast("Delete automation failed: " + err.Error())
					return
				}
				a.PostToast("Deleted automation " + row.Automation.Name)
				a.refreshMachineAutomations(context.Background(), row.MachineID)
			}()
		},
		OnLoadRepoHooks: func(machineID, repoID, baseBranch string) {
			draft := a.Automations.Editor.PromptBuf.Peek()
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				var info orcarpc.RepoHooksInfo
				err := a.withMachineClient(ctx, machineID, func(callCtx context.Context, cl *orcarpc.Client) error {
					var hErr error
					ref := baseBranch
					if machineID == "" && ref == "" {
						ref = "HEAD" // Local automation provision checks out committed HEAD, not working files.
					}
					info, hErr = cl.RepoHooks(callCtx, "id:"+repoID, ref)
					return hErr
				})
				wantKey := machineID + "::" + repoID + "::" + strings.TrimSpace(baseBranch)
				a.postUI(func() {
					if a.Automations == nil {
						return
					}
					d := &a.Automations.Editor
					if d.PromptBuf.Peek() != draft || d.HooksLoadedFor.Peek() != wantKey {
						return
					}
					d.HooksLoading.Set(false)
					if err != nil {
						d.HooksErr.Set("Could not inspect orca.yaml hooks: " + err.Error())
					} else {
						cp := info
						d.HooksInfo.Set(&cp)
						d.HooksErr.Set(info.ParseError)
					}
					a.InvalidateViews()
				})
			}()
		},
		OnSubmitEditor: func(sub automations.EditorSubmission) {
			d := &a.Automations.Editor
			draft := d.PromptBuf.Peek()
			d.Submitting.Set(true)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
				defer cancel()
				var saved orcarpc.AutomationItem
				err := a.withMachineClient(ctx, sub.MachineID, func(callCtx context.Context, cl *orcarpc.Client) error {
					var saveErr error
					if sub.IsEdit {
						saved, saveErr = cl.AutomationUpdate(callCtx, sub.AutomationID, sub.Payload, sub.ExpectedOwner)
					} else {
						saved, saveErr = cl.AutomationCreate(callCtx, sub.Payload)
					}
					return saveErr
				})
				a.postUI(func() {
					if a.Automations == nil || d.PromptBuf.Peek() != draft {
						return
					}
					d.Submitting.Set(false)
					if err != nil {
						if d.Open.Peek() {
							d.ValidationErr.Set(err.Error())
						} else {
							a.PostToast("Couldn’t save automation: " + err.Error())
						}
						return
					}
					if !sub.IsEdit && d.Open.Peek() && saved.ID != "" && a.currentSection() == apprail.SectionAutomations {
						a.Automations.ShowAutomationsList()
						a.autoEditBot, a.autoLinkBot = "", ""
						a.autoLinkAfter = a.autoCatalogSeq.Load()
						a.Automations.PendingRecord = automations.RunKey{MachineID: sub.MachineID, AutomationID: saved.ID}
					}
					d.Open.Set(false)
					a.InvalidateViews()
					if sub.IsEdit {
						a.PostToast("Saved automation changes")
					} else {
						a.PostToast("Created automation")
					}
					go a.refreshMachineAutomations(context.Background(), sub.MachineID)
					if saved.Bot != nil && sub.Payload["item"] != nil {
						go a.refreshBots(false, saved.Bot.BotID)
					}
				})
			}()
		},
		OnOpenSession: a.openAutomationRunSession,
		OnOpenRunLink: a.openAutomationRunLink,
	}
}

func (a *App) startManualAutomation(row automations.HostAutomationRow, sourceID string) {
	s, key := a.Automations, row.Key()
	if s == nil || s.BusyByKey[key] {
		return
	}
	page, selected, previous := s.PageView, s.SelectedRowKey, s.SelectedRunID
	epoch := a.autoProfileEpoch.Load()
	s.BusyByKey[key] = true
	a.InvalidateViews()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		var run orcarpc.AutomationRunItem
		err := a.withMachineClient(ctx, row.MachineID, func(callCtx context.Context, cl *orcarpc.Client) error {
			var runErr error
			if sourceID != "" {
				run, runErr = cl.AutomationRerun(callCtx, row.Automation.ID, sourceID, row.ExpectedOwner())
			} else {
				run, runErr = cl.AutomationRunNow(callCtx, row.Automation.ID, row.ExpectedOwner())
			}
			return runErr
		})
		a.postUI(func() {
			if row.MachineID == "" && epoch != a.autoProfileEpoch.Load() {
				return
			}
			delete(s.BusyByKey, key)
			defer a.InvalidateViews()
			if err != nil {
				a.PostToast("Couldn’t start automation: " + err.Error())
				return
			}
			if s.FindRow(key) == nil || run.ID == "" || run.AutomationID != row.Automation.ID {
				return
			}
			s.UpsertSingleRun(row.MachineID, run)
			if a.currentSection() == apprail.SectionAutomations && s.PageView == page && s.SelectedRowKey == selected && s.SelectedRunID == previous && !s.Editor.Open.Peek() {
				s.OpenRun(key, run.ID)
			}
			a.syncRemoteAutoRunFlagUI()
		})
		if err == nil {
			a.refreshMachineAutomations(context.Background(), row.MachineID)
		}
	}()
}

func (a *App) openAutomationRunLink(machineID, workspaceID, link string) {
	link = strings.TrimSpace(link)
	if number, ok := orcarpc.ItemLinkNumber(link); ok {
		if home, found := a.itemHomeOf(machineID, workspaceID); found {
			a.openItemLink(home, number)
		} else {
			a.PostToast(itemMissing)
		}
		return
	}
	scheme, _, _ := strings.Cut(link, ":")
	switch strings.ToLower(scheme) {
	case "file", "http", "https":
	default:
		// Automation snapshots don't record the launch directory.
		return
	}
	open := func() {
		if machineID != a.currentActiveMachineID() {
			return
		}
		a.SetActiveSection(apprail.SectionWorkspaces)
		a.activateWorktree(workspaceID)
		a.openChatLink(machineID, workspaceID, link)
	}
	if machineID == a.currentActiveMachineID() {
		open()
	} else if a.OnActivateMachine != nil {
		a.OnActivateMachine(MachineActivation{MachineID: machineID, SpaceID: workspaceID, After: open})
	}
}

// openAutomationRunSession safely hands off from `Automations` to the target run's live Chat or Terminal tab
// in `Workspaces`. For non-active paired hosts, it routes exclusively through `a.OnActivateMachine`
// (never passing a borrowed `withMachineClient` connection to `SetMachineClient`) and focuses the tab
// as soon as `session.tabs.list` hydration settles.
func (a *App) openAutomationRunSession(machineID string, auto orcarpc.AutomationItem, run orcarpc.AutomationRunItem) {
	if auto.Bot != nil && run.ChatSessionID != nil {
		a.openAutomationBot(machineID, auto.Bot.BotID, *run.ChatSessionID)
		return
	}
	if run.WorkspaceID == nil || strings.TrimSpace(*run.WorkspaceID) == "" {
		return
	}
	wsID := strings.TrimSpace(*run.WorkspaceID)
	chatID := ""
	if run.ChatSessionID != nil {
		chatID = strings.TrimSpace(*run.ChatSessionID)
	}
	ptyID := ""
	if run.TerminalPtyID != nil {
		ptyID = strings.TrimSpace(*run.TerminalPtyID)
	} else if run.TerminalSessionID != nil {
		ptyID = strings.TrimSpace(*run.TerminalSessionID)
	}
	paneKey := ""
	if run.TerminalPaneKey != nil {
		paneKey = strings.TrimSpace(*run.TerminalPaneKey)
	}
	title := strings.TrimSpace(run.Title)
	if title == "" {
		title = auto.Name
	}

	focus := &pendingAutomationFocus{
		machineID:       machineID,
		workspaceID:     wsID,
		runID:           strings.TrimSpace(run.ID),
		automationID:    strings.TrimSpace(auto.ID),
		chatSessionID:   chatID,
		terminalPtyID:   ptyID,
		terminalPaneKey: paneKey,
		agent:           auto.AgentID,
		title:           title,
	}
	a.mu.Lock()
	a.pendingAutoFocus = focus
	active := machineID == a.activeMachineID
	a.mu.Unlock()

	a.SetActiveSection(apprail.SectionWorkspaces)

	if !active {
		if a.OnActivateMachine != nil {
			a.OnActivateMachine(MachineActivation{MachineID: machineID, SpaceID: wsID, After: func() {
				a.tryFulfillPendingAutomationFocus(wsID)
			}})
		}
		return
	}
	a.activateWorktree(wsID)
	a.tryFulfillPendingAutomationFocus(wsID)
}

func (a *App) tryFulfillPendingAutomationFocus(hydratedWTID string) {
	a.mu.Lock()
	f := a.pendingAutoFocus
	if f == nil || f.machineID != a.activeMachineID {
		a.mu.Unlock()
		return
	}
	if hydratedWTID != "" && !workspace.WorktreeIDsEqual(f.workspaceID, hydratedWTID) {
		a.mu.Unlock()
		return
	}
	target := *f
	a.mu.Unlock()

	if target.chatSessionID != "" {
		a.mu.Lock()
		if a.pendingAutoFocus != f {
			a.mu.Unlock()
			return
		}
		a.pendingAutoFocus = nil
		a.mu.Unlock()
		a.openAgentContent(&state.AgentItem{
			MachineID: target.machineID, WorktreeID: target.workspaceID, SessionID: target.chatSessionID,
			Provider: target.agent, Name: target.title,
		})
		return
	}

	// Match hydrated terminal tab by `TerminalHandle == terminalPtyID` or `RemoteTabID == tabID` (`<tabID>:<leafID>`).
	wantTabID := ""
	if parts := strings.SplitN(target.terminalPaneKey, ":", 2); len(parts) >= 1 {
		wantTabID = parts[0]
	}

	resolvedHandle := target.terminalPtyID
	foundInLayout := false
	if a.Layout != nil {
		a.Layout.Lock()
		for _, pane := range a.Layout.AllPanes() {
			if pane == nil {
				continue
			}
			for idx, tab := range pane.Tabs {
				if tab.Kind != splittree.TabTerminal {
					continue
				}
				if tab.WorktreeID != "" && !workspace.WorktreeIDsEqual(tab.WorktreeID, target.workspaceID) {
					continue
				}
				if (resolvedHandle != "" && tab.TerminalHandle == resolvedHandle) ||
					(wantTabID != "" && (tab.RemoteTabID == wantTabID || tab.ID == wantTabID)) {
					pane.ActiveTab = idx
					a.Layout.FocusedPaneID = pane.PaneID
					if resolvedHandle == "" {
						resolvedHandle = tab.TerminalHandle
					}
					foundInLayout = true
					break
				}
			}
			if foundInLayout {
				break
			}
		}
		a.Layout.Unlock()
	}

	if foundInLayout {
		a.mu.Lock()
		if a.pendingAutoFocus == f {
			a.pendingAutoFocus = nil
		}
		a.mu.Unlock()
		if resolvedHandle != "" {
			a.openAgentContent(&state.AgentItem{
				MachineID:      target.machineID,
				WorktreeID:     target.workspaceID,
				TerminalHandle: resolvedHandle,
				Provider:       target.agent,
				Name:           target.title,
			})
		} else {
			a.syncActiveAgentKey()
			a.persistLayoutAsync()
		}
		return
	}

	// If the run's original PTY already exited or was pruned (so it is not in the hydrated layout),
	// ask the active runtime to focus or respawn/resume the run's agent session in `target.workspaceID`.
	cl := a.Client()
	if cl == nil || target.runID == "" {
		return
	}
	a.mu.Lock()
	if a.pendingAutoFocus != f || f.resumeRequested {
		a.mu.Unlock()
		return
	}
	f.resumeRequested = true
	a.mu.Unlock()

	go a.resumeAutomationTerminalRunOnClient(cl, f, target)
}

func (a *App) resumeAutomationTerminalRunOnClient(cl *orcarpc.Client, f *pendingAutomationFocus, target pendingAutomationFocus) {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()

	tab, err := cl.SessionTabsResumeAutomationRun(ctx, target.workspaceID, target.runID, target.agent, target.title)
	if err != nil || tab == nil {
		a.mu.Lock()
		if a.pendingAutoFocus == f {
			a.pendingAutoFocus = nil
		}
		a.mu.Unlock()
		if err != nil {
			a.PostToast("Resume run failed: " + err.Error())
		}
		return
	}

	handle := strings.TrimSpace(tab.Terminal)
	if handle == "" {
		handle = strings.TrimSpace(tab.PtyID)
	}
	leafID := strings.TrimSpace(tab.LeafID)
	if leafID == "" {
		leafID = strings.TrimSpace(tab.ID)
	}
	paneKey := ""
	if tab.ID != "" && leafID != "" {
		paneKey = tab.ID + ":" + leafID
	}
	tabTitle := strings.TrimSpace(tab.Title)
	if tabTitle == "" {
		tabTitle = target.title
	}

	a.mu.Lock()
	stillPending := a.pendingAutoFocus == f
	if stillPending {
		f.terminalPtyID = handle
		f.terminalPaneKey = paneKey
		f.title = tabTitle
	}
	a.mu.Unlock()

	a.postUI(func() {
		if a.Automations != nil && handle != "" {
			runs := a.Automations.RunsByRowKey[automations.RowKey(target.machineID, target.automationID)]
			for i := range runs {
				if runs[i].ID == target.runID {
					updated := runs[i]
					hCopy := handle
					updated.TerminalPtyID = &hCopy
					updated.TerminalSessionID = &hCopy
					if paneKey != "" {
						pkCopy := paneKey
						updated.TerminalPaneKey = &pkCopy
					}
					a.Automations.UpsertSingleRun(target.machineID, updated)
					break
				}
			}
		}
	})

	if !stillPending || a.Client() != cl {
		return
	}

	// Hydrate the newly spawned/reused tab into `a.Layout` (which also invokes `tryFulfillPendingAutomationFocus`).
	a.syncWorktreeSessionTabs(ctx, cl, target.workspaceID)

	a.postUI(func() {
		a.mu.Lock()
		if a.pendingAutoFocus != f {
			a.mu.Unlock()
			return
		}
		a.pendingAutoFocus = nil
		current := a.client == cl && a.activeMachineID == target.machineID
		a.mu.Unlock()
		if current && handle != "" && a.currentSection() == apprail.SectionWorkspaces && workspace.WorktreeIDsEqual(a.snapshot().ActiveWorktreeID, target.workspaceID) {
			a.openAgentContent(&state.AgentItem{
				MachineID:      target.machineID,
				WorktreeID:     target.workspaceID,
				TerminalHandle: handle,
				Provider:       target.agent,
				Name:           tabTitle,
			})
		}
	})
}
