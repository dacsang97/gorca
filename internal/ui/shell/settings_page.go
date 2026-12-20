package shell

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/macosperm"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

// InstallMacMenu adds Settings and app updates to the standard macOS application menu.
func (a *App) InstallMacMenu() {
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			updater.MenuItem(),
			mygo.Separator(),
			{Label: "Settings…", Accelerator: "Cmd+,", Click: func(*mygo.MenuItem, *mygo.Window) {
				a.openSettings()
			}},
			mygo.Separator(),
			{Role: mygo.RoleServices},
			mygo.Separator(),
			{Role: mygo.RoleHide},
			{Role: mygo.RoleHideOthers},
			{Role: mygo.RoleUnhide},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleFileMenu},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleViewMenu},
		{Role: mygo.RoleWindowMenu},
	}))
}

func (a *App) openSettings() {
	a.SetActiveSection(apprail.SectionSettings)
}

func (a *App) openMachinesSettings(add bool) {
	a.settings.ActiveTab = settings.TabHosts
	if add {
		a.settings.BeginAddMachine()
	}
	a.openSettings()
}

func (a *App) backFromSettings() {
	if a.currentSection() != apprail.SectionSettings {
		return
	}
	section := a.settingsReturnSection
	if (!a.settings.ShowAppRail && section == apprail.SectionAutomations) || (section == apprail.SectionBots && (!a.settings.ShowAppRail || !a.botsMeta.enabled.Load())) {
		section = apprail.SectionWorkspaces
	}
	a.SetActiveSection(section)
}

func (a *App) startSettingsWatch() {
	ctx, cancel := context.WithCancel(context.Background())
	a.settingsWatchCancel = cancel
	if mygo.App.IsReady() || a.Client() != nil || a.ConnectMachine != nil {
		go a.watchTailnetSettings(ctx)
		go a.refreshSettingsHosts()
	}
	if a.ListRemoteServers != nil {
		go a.refreshRemoteServers()
	}
	if mygo.App.IsReady() {
		go a.refreshMacPermissionsAsync()
	}
	a.updateInboundMachineAccess("")
}

// StopSettingsWatch ends page-scoped polling on navigation or main window close.
func (a *App) StopSettingsWatch() {
	if a.settingsWatchCancel != nil {
		a.settingsWatchCancel()
		a.settingsWatchCancel = nil
	}
}

func (a *App) renderSettings(c *ui.Context, snap state.Snapshot, p theme.Palette) {
	c.OnWindowShortcut(ui.Cmd, ui.KeyW, a.backFromSettings)
	a.mu.RLock()
	profiles, activeProfileID := a.Migration.Profiles, a.Migration.ActiveProfileID
	a.mu.RUnlock()
	// Settings manages this computer: it is given this computer's runtime
	// whichever machine's workspace is open.
	a.settings.ActiveConnected = snap.Runtime.Connected
	a.settings.DesktopRelease = a.updates.appVersion
	a.settings.DesktopReady = a.updates.appVersion != "" && a.updates.appVersion == a.updates.appInstalled
	settings.Render(c, a.settings, a.localRuntimeStatus(snap), p, settings.Callbacks{
		OnBack: a.backFromSettings,
		OnChangeTheme: func(mode theme.Mode) {
			a.setThemeMode(mode)
			a.saveAppPreferences()
		},
		OnChangeFontSize: func(size int) {
			a.setFontSize(size)
			a.saveAppPreferences()
		},
		OnChangeShowAppRail: func(show bool) {
			a.settings.ShowAppRail = show
			a.saveAppPreferences()
			a.InvalidateViews()
		},
		BotsEnabled: a.botsMeta.enabled.Load(), BotsSaving: a.Bots.Busy["enable"],
		OnChangeBots: func(enabled bool) {
			a.Bots.Busy["enable"] = true
			a.botsDo("Changing Bots", "", "enable", botsCallTimeout, "settings.update", map[string]any{"gorcaBotsEnabled": enabled}, func(_ map[string]any) {
				a.botsMeta.enabled.Store(enabled)
				if enabled {
					a.settings.ShowAppRail = true
					a.saveAppPreferences()
				}
			})
		},
		OnChangeExperimentalThreads: func(enabled bool) {
			if !enabled {
				a.Sidebar.ThreadsSelected = false
			}
			a.saveAppPreferences()
			a.InvalidateViews()
		},
		OnAddSSH:                  func(target orcarpc.SSHTarget) { go a.addSSHTarget(target) },
		OnRemoveSSH:               func(id string) { go a.removeSSHTarget(id) },
		OnRetryMachine:            a.retryMachineConnection,
		MachineProbeStatus:        a.machineProbeStatus,
		OnInboundAccess:           a.updateInboundMachineAccess,
		OnAddRemoteLink:           a.addRemoteServer,
		OnRemoveRemote:            a.removeSavedMachine,
		OnRenameMachine:           a.renameMachine,
		SharedRemoteCatalog:       a.SharedRemoteCatalog,
		OnCopyRemoteLink:          a.copyRemoteServerLink,
		OnOpenMobilePairing:       a.openPairing,
		OnChangeBindMode:          func(mode orcad.BindMode) { go a.restartOrcadBindMode(mode) },
		OnSetTailnet:              a.setTailnetEnabled,
		OnTailnetLogin:            a.OpenSafeURL,
		OnTailnetSignOut:          a.signOutTailnet,
		OnConfigureTailnet:        a.configureTailnet,
		OnHelperAction:            a.settings.RunHelperAction,
		OnCheckAppUpdates:         updater.CheckForUpdates,
		OnRestartApp:              a.relaunchApp,
		OnOpenMacPermissionsGuide: a.openMacPermissionsGuide,
		OnRefreshMacPermissions:   func() { go a.refreshMacPermissionsAsync() },
		OnCopyMacPermPath: func(path string) {
			if a.CopyText != nil && path != "" {
				a.CopyText(path)
				a.PostToast("Copied runtime binary path")
			}
		},
		OnRevealMacPermPath: func(path string) {
			if err := macosperm.RevealInFinder(path); err != nil {
				a.PostToast("Could not reveal in Finder: " + err.Error())
			}
		},
		OnConfigureDeveloper: a.configureDeveloper,
		OnCopyText:           a.copyDeveloperText,
		OnDismissSafeStg: func() {
			a.Store.Enqueue(state.Event{Kind: state.EventSafeStorageWarning, Warn: false})
		},
		Profiles:           profiles,
		ActiveProfileID:    activeProfileID,
		OnSwitchProfile:    a.switchActiveProfileAsync,
		OnToggleHooks:      func(enabled bool) { go a.toggleAgentHooksAsync(enabled) },
		OnRefreshHooks:     func() { go a.refreshAgentHooksStatus() },
		OnRefreshAgents:    func() { go a.refreshAgentsStatus(true) },
		OnSetAgentSurfaces: a.setAgentSurfaces,
		OnOpenURL:          a.openSystemURL,
		OnSetOrchestrationSkill: func(installed bool) {
			go a.setOrchestrationSkillAsync(installed)
		},
		OnRefreshOrchestrationSkill: func() { go a.refreshOrchestrationSkillStatus() },
		OnImportProfile: func() {
			a.mu.Lock()
			a.Migration.Open = true
			a.mu.Unlock()
			a.backFromSettings()
			a.loadMigrationPreview("")
		},
	})
}

func (a *App) macPermissionTargetPath() string {
	// The binary is this computer's runtime's, whichever machine is open.
	rt := a.localRuntimeStatus(a.Store.Snapshot())
	if rt.UserDataDir != "" {
		stable := filepath.Join(rt.UserDataDir, "runtime-images", "current", "orcad")
		if info, err := os.Stat(stable); err == nil && !info.IsDir() {
			return stable
		}
	}
	if a.Supervisor != nil {
		if bin := a.Supervisor.OrcadBinary(); bin != "" {
			return bin
		}
	}
	exe, _ := os.Executable()
	return exe
}

func (a *App) refreshMacPermissionsAsync() {
	if runtime.GOOS != "darwin" {
		return
	}
	a.postUI(func() {
		a.settings.MacPermissionsBusy = true
		a.InvalidateViews()
	})
	st := macosperm.ProbeTarget(a.macPermissionTargetPath())
	a.postUI(func() {
		a.settings.MacPermissions = st
		a.settings.MacPermissionsBusy = false
		a.InvalidateViews()
	})
}

func (a *App) openMacPermissionsGuide() {
	if runtime.GOOS != "darwin" {
		return
	}
	target := a.macPermissionTargetPath()
	if err := macosperm.LaunchGuide(target); err != nil {
		a.PostToast("Could not open Permission Guide: " + err.Error())
	}
}

func (a *App) palette() theme.Palette {
	mode := a.settings.ThemeMode
	systemDark := true
	if mode == theme.ModeSystem && mygo.App.IsReady() {
		systemDark = mygo.Theme.IsDark()
	}
	return theme.ForMode(mode, systemDark)
}

func (a *App) setThemeMode(mode theme.Mode) {
	if a.settings.ThemeMode == mode {
		return
	}
	a.settings.ThemeMode = mode
	if mygo.App.IsReady() {
		switch mode {
		case theme.ModeDark:
			mygo.Theme.SetSource(mygo.ThemeDark)
		case theme.ModeLight:
			mygo.Theme.SetSource(mygo.ThemeLight)
		case theme.ModeSystem:
			mygo.Theme.SetSource(mygo.ThemeSystem)
		}
	}
	a.InvalidateViews()
}

func (a *App) setFontSize(size int) {
	if size < 10 {
		size = 10
	} else if size > 24 {
		size = 24
	}
	if a.settings.FontSize == size {
		return
	}
	a.settings.FontSize = size
	if a.TermManager != nil && a.TermManager.SetFontSize != nil {
		a.TermManager.SetFontSize(size)
	}
	a.InvalidateViews()
}

// refreshSettingsHosts reloads what Settings shows of this computer's
// runtime: SSH targets, WSL distros and agent hooks.
func (a *App) refreshSettingsHosts() {
	var targets []orcarpc.SSHTarget
	var distros []orcarpc.WSLDistro
	var sshErr, wslErr error
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	err := a.withMachineClient(ctx, "", func(ctx context.Context, cl *orcarpc.Client) error {
		if !a.isActiveMachine("") {
			// Connecting may have started this computer's runtime: let the
			// probe see it, as Settings shows its status from there.
			defer a.requestMachineCatalogRefresh()
		}
		targets, sshErr = cl.SSHListEditableTargets(ctx)
		distros, wslErr = cl.HostWSLListDistros(ctx)
		return nil
	})
	mygo.RunOnMain(func() {
		if err == nil && sshErr == nil {
			a.settings.SSHTargets = targets
		}
		if err == nil && wslErr == nil {
			a.settings.WSLDistros = distros
		}
		a.invalidateSettings()
	})
	a.refreshAgentsStatus(false)
	a.refreshAgentHooksStatus()
	a.refreshOrchestrationSkillStatus()
}

// refreshOrchestrationSkillStatus reads this computer's skill folders: the
// Orchestrator skill is for agents running here, whichever machine is open.
func (a *App) refreshOrchestrationSkillStatus() {
	var st *orcaskills.Status
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	err := a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) error {
		var err error
		st, err = cl.OrchestrationSkillGetStatus(ctx)
		return err
	})
	mygo.RunOnMain(func() {
		if err == nil && st != nil {
			a.settings.OrchestrationSkill = st
		}
		a.invalidateSettings()
	})
}

func (a *App) setOrchestrationSkillAsync(installed bool) {
	mygo.RunOnMain(func() {
		a.settings.OrchestrationSkillBusy = true
		a.invalidateSettings()
	})
	var st *orcaskills.Status
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	err := a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) error {
		var err error
		st, err = cl.OrchestrationSkillSetInstalled(ctx, installed)
		return err
	})
	cancel()
	mygo.RunOnMain(func() {
		a.settings.OrchestrationSkillBusy = false
		switch {
		case err != nil:
			a.PostToast("Orchestrator: " + err.Error())
		case st != nil:
			a.settings.OrchestrationSkill = st
			if installed && st.Installed {
				a.PostToast("Orchestration skill installed. Start a new agent session to load it.")
			}
		}
		a.invalidateSettings()
	})
}

func (a *App) refreshAgentHooksStatus() {
	var st *agenthooks.SetupStatus
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	err := a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) error {
		var err error
		st, err = cl.AgentHooksGetStatus(ctx)
		return err
	})
	mygo.RunOnMain(func() {
		if err == nil && st != nil {
			a.settings.AgentHooks = st
		}
		a.invalidateSettings()
	})
}

func (a *App) toggleAgentHooksAsync(enabled bool) {
	mygo.RunOnMain(func() {
		a.settings.AgentHooksBusy = true
		a.invalidateSettings()
	})
	var st *agenthooks.SetupStatus
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	err := a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) error {
		var err error
		st, err = cl.AgentHooksSetEnabled(ctx, enabled)
		return err
	})
	cancel()
	localActive := a.isActiveMachine("")
	if !enabled && localActive {
		a.setLocalHookTitles(map[string]string{})
	}
	mygo.RunOnMain(func() {
		a.settings.AgentHooksBusy = false
		if err != nil {
			a.PostToast("Agent hooks: " + err.Error())
			a.invalidateSettings()
			return
		}
		if st != nil {
			a.settings.AgentHooks = st
			if strings.TrimSpace(st.Notice) != "" {
				a.PostToast(st.Notice)
			}
		}
		a.InvalidateViews()
	})
	// Hook titles show in the workspace only while this computer's is open.
	if cl := a.Client(); localActive && cl != nil {
		a.syncAllWorktreeSessionTabs(context.Background(), cl)
		a.refreshAgentsList(context.Background(), cl, false)
	}
}

// SetHelperManager supplies the local helper controls. The callback runs off the UI thread.
func (a *App) SetHelperManager(canRestart bool, run func(action string)) {
	mygo.RunOnMain(func() {
		a.settings.CanRestartHelpers = canRestart
		a.settings.RunHelperAction = nil
		if run != nil {
			a.settings.RunHelperAction = func(action string) { go run(action) }
		}
		a.invalidateSettings()
	})
}

// SetHelperStatus publishes local helper state independently of the Orcad connection.
func (a *App) SetHelperStatus(status settings.HelperStatus) {
	mygo.RunOnMain(func() {
		a.settings.Helpers = status
		a.InvalidateViews()
	})
}

// SetSettingsRemote updates the selected server after a successful runtime switch.
func (a *App) SetSettingsRemote(id string) {
	mygo.RunOnMain(func() {
		a.settings.ActiveRemoteID = id
		a.invalidateSettings()
	})
}

// SetMachineSwitchPending updates Machines while the runtime switch is in flight.
func (a *App) SetMachineSwitchPending(id string, pending bool) {
	a.settings.SwitchTargetID = id
	a.settings.SwitchingMachine = pending
	a.invalidateSettings()
}

func (a *App) refreshRemoteServers() {
	if a.ListRemoteServers == nil {
		return
	}
	remotes, err := a.ListRemoteServers(context.Background())
	mygo.RunOnMain(func() {
		if err != nil {
			a.PostToast("Could not load saved servers: " + err.Error())
			return
		}
		a.settings.SavedRemotes = remotes
		a.requestMachineCatalogRefresh()
		a.invalidateSettings()
	})
}

func (a *App) addRemoteServer(link string) {
	if a.AddRemoteServer == nil || a.settings.RemoteBusy {
		return
	}
	a.settings.RemoteBusy = true
	go func() {
		err := a.AddRemoteServer(context.Background(), link)
		mygo.RunOnMain(func() {
			a.settings.RemoteBusy = false
			if err != nil {
				a.PostToast("Could not add machine: " + strings.ReplaceAll(err.Error(), link, "[redacted]"))
			} else {
				a.settings.RemoteMachineAdded()
				a.PostToast("Machine added")
			}
			go a.refreshRemoteServers()
			a.invalidateSettings()
		})
	}()
}

func (a *App) copyRemoteServerLink(address, reach string, rotate bool) {
	if a.CreateRemoteLink == nil || a.CopyText == nil || a.settings.RemoteBusy {
		return
	}
	a.settings.RemoteBusy = true
	a.settings.RemoteLinkCopied = false
	a.settings.RemoteShareError = ""
	go func() {
		link, err := a.CreateRemoteLink(context.Background(), address, reach, rotate)
		a.postUI(func() {
			a.settings.RemoteBusy = false
			if err != nil {
				a.settings.RemoteShareError = err.Error()
				a.PostToast("Could not create access link: " + err.Error())
			} else {
				a.CopyText(link)
				a.settings.RemoteLinkCopied = true
				a.updateInboundMachineAccess("")
			}
			a.invalidateSettings()
		})
	}()
}

func (a *App) invalidateSettings() {
	if a.currentSection() == apprail.SectionSettings {
		a.InvalidateViews()
	}
}

// InvalidateViews requests a redraw of the active page.
func (a *App) InvalidateViews() {
	if a.Invalidate != nil {
		a.Invalidate()
	}
}

func (a *App) renderToasts(c *ui.Context) {
	a.mu.Lock()
	toasts := a.pendingToasts
	a.pendingToasts = nil
	a.mu.Unlock()
	for _, msg := range toasts {
		c.Toast(msg)
	}
}

func (a *App) updateInboundMachineAccess(revokeID string) {
	if a.LocalMachineAccess == nil || a.settings.InboundBusy {
		return
	}
	a.settings.InboundBusy = true
	a.settings.InboundError = ""
	a.invalidateSettings()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		devices, err := a.LocalMachineAccess(ctx, revokeID)
		mygo.RunOnMain(func() {
			a.settings.InboundBusy = false
			if err != nil {
				a.settings.InboundError = err.Error()
			} else {
				a.settings.InboundDevices = devices
			}
			a.invalidateSettings()
		})
	}()
}

func (a *App) removeSavedMachine(id string) {
	if a.RemoveRemoteServer == nil || a.settings.RemoteBusy || a.settings.SwitchingMachine {
		return
	}
	if id == a.settings.ActiveRemoteID {
		// The machine in use goes too: open this computer first, then remove it.
		if a.OnActivateMachine == nil {
			return
		}
		a.OnActivateMachine(MachineActivation{After: func() { a.removeInactiveMachine(id) }})
		return
	}
	a.removeInactiveMachine(id)
}

// removeInactiveMachine removes a saved machine whose workspace is not open.
func (a *App) removeInactiveMachine(id string) {
	if a.RemoveRemoteServer == nil || a.settings.RemoteBusy || a.isActiveMachine(id) {
		return
	}
	a.settings.RemoteBusy = true
	a.invalidateSettings()
	go func() {
		err := a.RemoveRemoteServer(id)
		mygo.RunOnMain(func() {
			a.settings.RemoteBusy = false
			if err != nil {
				a.PostToast("Could not remove machine: " + err.Error())
			} else {
				a.PostToast("Machine removed from the saved list")
				a.forgetMachineName(id)
				go a.refreshRemoteServers()
			}
			a.invalidateSettings()
		})
	}()
}
