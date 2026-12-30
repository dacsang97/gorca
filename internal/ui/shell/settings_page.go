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
	if !a.settings.ShowAppRail && section == apprail.SectionAutomations {
		section = apprail.SectionWorkspaces
	}
	a.SetActiveSection(section)
}

func (a *App) startSettingsWatch() {
	ctx, cancel := context.WithCancel(context.Background())
	a.settingsWatchCancel = cancel
	if mygo.App.IsReady() || a.Client() != nil || a.ConnectMachine != nil {
		go a.watchTailnetSettings(ctx)
		a.watchSSHHosts()
		go a.refreshSettingsHosts()
		go a.refreshBotsSettings()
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
	a.unwatchSSHHosts()
	if a.settingsWatchCancel != nil {
		a.settingsWatchCancel()
		a.settingsWatchCancel = nil
	}
}

func (a *App) renderSettings(p theme.Palette) {
	ui.Shortcut(ui.Cmd, ui.KeyW, a.backFromSettings)
	migration := func() MigrationModalState {
		a.rev.Track()
		a.mu.RLock()
		defer a.mu.RUnlock()
		return *a.Migration
	}
	// Settings manages this computer: it is given this computer's runtime
	// whichever machine's workspace is open.
	a.follow(func() {
		connected, release := a.Store.Snapshot().Runtime.Connected, a.updates.appVersion
		ready := release != "" && release == a.updates.appInstalled
		if st := a.settings; st.ActiveConnected != connected || st.DesktopRelease != release || st.DesktopReady != ready {
			st.ActiveConnected, st.DesktopRelease, st.DesktopReady = connected, release, ready
			st.Rev.Touch()
		}
	})
	launchAtLogin, changeLaunchAtLogin := systemLoginStarter()
	cb := settings.Callbacks{
		RenderCloudAccount: a.renderCloudAccount,
		OnBack:             a.backFromSettings,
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
		ChatStart: a.chatStart,
		OnChatStart: func(value string) {
			a.Sidebar.NewChatsStartIn = value
			a.Sidebar.Rev.Touch()
			a.saveAppPreferences()
		},
		OnUnifiedSidebar: func(enabled bool) {
			a.Sidebar.LegacySidebar = !enabled
			a.Sidebar.Rev.Touch()
			a.saveAppPreferences()
			a.InvalidateViews()
		},
		LaunchAtLogin:             launchAtLogin,
		OnChangeLaunchAtLogin:     changeLaunchAtLogin,
		OnAddSSH:                  func(target orcarpc.SSHTarget) { go a.addSSHTarget(target) },
		OnUpdateSSH:               func(target orcarpc.SSHTarget) { go a.updateSSHTarget(target) },
		OnConnectSSH:              func(id string) { go a.connectSSHTarget(id) },
		OnDisconnectSSH:           func(id string) { go a.disconnectSSHTarget(id) },
		OnTestSSH:                 a.testSSHTarget,
		OnRemoveSSH:               a.removeSSHTarget,
		OnRetryMachine:            a.retryMachineConnection,
		MachineProbeStatus:        a.machineProbeStatus,
		OnInboundAccess:           a.updateInboundMachineAccess,
		OnAddRemoteLink:           a.addRemoteServer,
		OnRemoveRemote:            a.removeSavedMachine,
		OnRenameMachine:           a.renameMachine,
		SharedRemoteCatalog:       func() bool { a.rev.Track(); return a.SharedRemoteCatalog },
		OnCreateRemoteLink:        a.createRemoteServerLink,
		OnCopyRemoteLink:          a.copyRemoteServerLink,
		OnOpenMobilePairing:       a.openPairing,
		OnChangeBindMode:          func(mode orcad.BindMode) { go a.restartOrcadBindMode(mode) },
		OnSetTailnet:              a.setTailnetEnabled,
		OnTailnetLogin:            a.OpenSafeURL,
		OnTailnetSignOut:          a.signOutTailnet,
		OnConfigureTailnet:        a.configureTailnet,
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
		Profiles:              func() []orcarpc.ProfileSummaryItem { return migration().Profiles },
		ActiveProfileID:       func() string { return migration().ActiveProfileID },
		OnSwitchProfile:       a.switchActiveProfileAsync,
		OnToggleHooks:         func(enabled bool) { go a.toggleAgentHooksAsync(enabled) },
		OnRefreshHooks:        func() { go a.refreshAgentHooksStatus() },
		OnRefreshAgents:       func() { go a.refreshAgentsStatus(true) },
		OnSetAgentSurfaces:    a.setAgentSurfaces,
		OnSetAgentPermissions: a.setAgentPermissions,
		OnOpenURL:             a.openSystemURL,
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
	}
	a.botsSettingsCallbacks(&cb, p)
	settings.Render(a.settings, func() state.RuntimeStatus { return a.localRuntimeStatus(a.snapshot()) }, p, cb)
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
	var configHosts []orcarpc.SSHConfigHost
	var distros []orcarpc.WSLDistro
	var wslErr error
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	err := a.withMachineClient(ctx, "", func(ctx context.Context, cl *orcarpc.Client) error {
		if !a.isActiveMachine("") {
			// Connecting may have started this computer's runtime: let the
			// probe see it, as Settings shows its status from there.
			defer a.requestMachineCatalogRefresh()
		}
		configHosts, _ = cl.SSHConfigHosts(ctx)
		distros, wslErr = cl.HostWSLListDistros(ctx)
		return nil
	})
	mygo.RunOnMain(func() {
		if err == nil {
			a.settings.SSHConfigHosts = configHosts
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

// createRemoteServerLink makes a fresh access link and shows it in Settings, ending the last unused one.
func (a *App) createRemoteServerLink(address, reach string) {
	if a.CreateRemoteLink == nil || a.settings.RemoteBusy {
		return
	}
	a.settings.RemoteBusy = true
	a.settings.ClearRemoteLink()
	go func() {
		offer, err := a.CreateRemoteLink(context.Background(), address, reach)
		a.postUI(func() {
			a.settings.RemoteBusy = false
			if err != nil {
				a.settings.RemoteShareError = err.Error()
			} else {
				a.settings.SetRemoteLink(offer)
				a.updateInboundMachineAccess("")
				if offer.ExpiresAt > 0 {
					// Reread the grants then too: a link used just before its end stays valid.
					time.AfterFunc(time.Until(time.UnixMilli(offer.ExpiresAt)), func() {
						a.postUI(func() {
							if a.settings.RemoteLinkID == offer.DeviceID {
								a.updateInboundMachineAccess("")
							}
							a.invalidateSettings()
						})
					})
				}
			}
			a.invalidateSettings()
		})
	}()
}

func (a *App) copyRemoteServerLink() {
	if a.CopyText == nil || a.settings.RemoteLink == "" {
		return
	}
	a.CopyText(a.settings.RemoteLink)
	a.settings.RemoteLinkCopied = true
	a.invalidateSettings()
}

func (a *App) invalidateSettings() {
	if a.currentSection() == apprail.SectionSettings {
		a.InvalidateViews()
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
				a.settings.SetInboundDevices(devices)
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
