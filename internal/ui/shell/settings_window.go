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
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

// botsHostAccessGrant is the paired-device grant backing Settings -> Bots host access switches.
const botsHostAccessGrant = "bots-host-access"

// InstallMacMenu adds Settings and app updates to the standard macOS application menu.
func (a *App) InstallMacMenu() {
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			updater.MenuItem(),
			mygo.Separator(),
			{Label: "Settings…", Accelerator: "Cmd+,", Click: func(*mygo.MenuItem, *mygo.Window) {
				a.openSettingsWindow()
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

func (a *App) openSettingsWindow() {
	a.showSettingsWindow(nil)
}

func (a *App) openMachinesSettings(add bool) {
	a.showSettingsWindow(func() {
		a.settings.ActiveTab = settings.TabHosts
		if add {
			a.settings.BeginAddMachine()
		}
	})
}

func (a *App) showSettingsWindow(prepare func()) {
	mygo.RunOnMain(func() {
		if prepare != nil {
			prepare()
		}
		if w := a.settingsWindow.Load(); w != nil {
			w.Show()
			w.Focus()
			w.Invalidate()
			return
		}
		opts := mygo.WindowOptions{
			Title:     "GOrca Settings",
			Width:     820,
			Height:    620,
			MinWidth:  700,
			MinHeight: 450,
			StateKey:  "settings",
			Content:   ui.View(a.settingsView),
		}
		if runtime.GOOS == "darwin" {
			opts.TitleBarStyle = mygo.TitleBarHidden
			opts.Vibrancy = mygo.VibrancySidebar
		}
		w := mygo.NewWindow(opts)
		a.settingsWindow.Store(w)
		tailnetCtx, cancelTailnet := context.WithCancel(context.Background())
		go a.watchTailnetSettings(tailnetCtx, w)
		w.OnClosed(func() {
			cancelTailnet()
			a.settingsWindow.Store(nil)
			if a.Invalidate != nil {
				a.Invalidate()
			}
		})
		go a.refreshSettingsHosts()
		go a.refreshRemoteServers()
		go a.refreshMacPermissionsAsync()
		a.updateInboundMachineAccess("")
	})
}

// CloseSettingsWindow closes Settings with the workspace without making it modal.
func (a *App) CloseSettingsWindow() {
	if w := a.settingsWindow.Load(); w != nil {
		w.Close()
	}
}

func (a *App) settingsView(c *ui.Context) {
	snap := a.Store.Drain()
	p := a.palette()
	c.SetTheme(p.UITheme())
	if w := a.settingsWindow.Load(); w != nil {
		c.OnShortcut(ui.Cmd, ui.KeyW, w.Close)
		if w.IsFocused() {
			a.renderToasts(c)
		}
	}
	a.mu.RLock()
	profiles, activeProfileID := a.Migration.Profiles, a.Migration.ActiveProfileID
	a.mu.RUnlock()
	// Settings manages this computer: it is given this computer's runtime
	// whichever machine's workspace is open.
	a.settings.ActiveConnected = snap.Runtime.Connected
	if a.Bots != nil {
		a.settings.BotsEnabled = a.botsMeta.enabled.Load()
		if gs := a.Bots.GlobalSettings; gs != nil {
			a.settings.BotsFollowUps = gs.FollowUps
			a.settings.BotsDefaultPermission = gs.DefaultPermission
			a.settings.BotsDefaultLookAround = gs.DefaultLookAround
			a.settings.BotsDefaultTidyUp = gs.DefaultTidyUp
			a.settings.BotsHostMcp = gs.HostMcp
		}
		links := make([]settings.BotLink, 0, len(a.Bots.Bots))
		for _, b := range a.Bots.Bots {
			links = append(links, settings.BotLink{ID: b.ID, Name: b.Name, Agent: b.Agent, Paused: b.Paused})
		}
		a.settings.Bots = links
	}
	var hostAccess []settings.BotHostAccess
	for _, dev := range a.settings.InboundDevices {
		if dev.Scope != "runtime" || dev.DeviceID == "" || dev.DeviceID == "gorca-local" {
			continue
		}
		allowed := false
		for _, grant := range dev.Grants {
			if grant == botsHostAccessGrant {
				allowed = true
				break
			}
		}
		hostAccess = append(hostAccess, settings.BotHostAccess{DeviceID: dev.DeviceID, Name: dev.Name, Allowed: allowed})
	}
	a.settings.BotHostAccess = hostAccess
	settings.Render(c, a.settings, a.localRuntimeStatus(snap), p, settings.Callbacks{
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
			if !show && a.currentSection() == "automations" {
				a.SetActiveSection("workspaces")
			}
			a.saveAppPreferences()
			a.InvalidateViews()
		},
		OnAddSSH:            func(target orcarpc.SSHTarget) { go a.addSSHTarget(target) },
		OnRemoveSSH:         func(id string) { go a.removeSSHTarget(id) },
		OnRetryMachine:      a.retryMachineConnection,
		MachineProbeStatus:  a.machineProbeStatus,
		OnInboundAccess:     a.updateInboundMachineAccess,
		OnAddRemoteLink:     a.addRemoteServer,
		OnRemoveRemote:      a.removeSavedMachine,
		OnRenameMachine:     a.renameMachine,
		SharedRemoteCatalog: a.SharedRemoteCatalog,
		OnCopyRemoteLink:    a.copyRemoteServerLink,
		OnOpenMobilePairing: func() {
			if w := a.settingsWindow.Load(); w != nil {
				w.Update(w.Close)
			}
			mygo.RunOnMain(func() {
				a.openPairing()
				if a.Invalidate != nil {
					a.Invalidate()
				}
			})
		},
		OnChangeBindMode:          func(mode orcad.BindMode) { go a.restartOrcadBindMode(mode) },
		OnSetTailnet:              a.setTailnetEnabled,
		OnTailnetLogin:            a.OpenSafeURL,
		OnTailnetSignOut:          a.signOutTailnet,
		OnConfigureTailnet:        a.configureTailnet,
		OnHelperAction:            a.settings.RunHelperAction,
		OnCheckAppUpdates:         updater.CheckForUpdates,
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
		OnSetBotsEnabled:     func(on bool) { a.setBotsGlobalSetting("gorcaBotsEnabled", on) },
		OnSetBotsFollowUps: func(queue bool) {
			v := "steer"
			if queue {
				v = "queue"
			}
			a.setBotsGlobalSetting("botFollowUps", v)
		},
		OnSetBotsDefaultPermission: func(mode string) { a.setBotsGlobalSetting("gorcaBotsDefaultPermission", mode) },
		OnSetBotsDefaultLookAround: func(on bool) { a.setBotsGlobalSetting("gorcaBotsDefaultLookAround", on) },
		OnSetBotsDefaultTidyUp:     func(on bool) { a.setBotsGlobalSetting("gorcaBotsDefaultTidyUp", on) },
		OnSetBotsHostMcp:           func(on bool) { a.setBotsGlobalSetting("gorcaBotsHostMcp", on) },
		OnOpenBotSettings:          a.openBotSettingsFromSettings,
		OnSetBotsHostAccess: func(deviceID string, allowed bool) {
			go func() {
				var out map[string]any
				err := a.botsCallForHost("local", botsCallTimeout, "pairing.setBotsHostAccess", map[string]any{"deviceId": deviceID, "allowed": allowed}, &out)
				a.postUI(func() {
					if err != nil {
						a.PostToast("Saving bot access failed: " + err.Error())
					}
				})
				a.updateInboundMachineAccess("")
				if w := a.settingsWindow.Load(); w != nil {
					w.Update(w.Close)
				}
			}()
		},
		RenderComputers: func(c *ui.Context, p theme.Palette) {
			if a.Bots != nil {
				bots.RenderComputersSection(c, a.Bots, p, bots.Callbacks{
					Palette:         p,
					OnReconnectHost: func(hostID string) { go a.reconnectBotHost(hostID) },
				})
			}
		},
		RenderSharedLinks: func(c *ui.Context, p theme.Palette) {
			if a.Bots == nil {
				return
			}
			for _, b := range a.Bots.Bots {
				b := b
				bots.RenderSharedLinksSection(c, a.Bots, b, p, a.botsCallbacks(p, false))
			}
		},
		OnDismissSafeStg: func() {
			a.Store.Enqueue(state.Event{Kind: state.EventSafeStorageWarning, Warn: false})
		},
		Profiles:        profiles,
		ActiveProfileID: activeProfileID,
		OnSwitchProfile: a.switchActiveProfileAsync,
		OnToggleHooks:   func(enabled bool) { go a.toggleAgentHooksAsync(enabled) },
		OnRefreshHooks:  func() { go a.refreshAgentHooksStatus() },
		OnSetOrchestrationSkill: func(installed bool) {
			go a.setOrchestrationSkillAsync(installed)
		},
		OnRefreshOrchestrationSkill: func() { go a.refreshOrchestrationSkillStatus() },
		OnImportProfile: func() {
			a.mu.Lock()
			a.Migration.Open = true
			a.mu.Unlock()
			if w := a.settingsWindow.Load(); w != nil {
				w.Update(w.Close)
			}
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
		mygo.RunOnMain(func() {
			a.settings.RemoteBusy = false
			if err != nil {
				a.settings.RemoteShareError = err.Error()
				a.PostToast("Could not create access link: " + err.Error())
			} else {
				a.CopyText(link)
				a.settings.RemoteLinkCopied = true
				a.PostToast("Copied runtime access link")
				a.updateInboundMachineAccess("")
			}
			a.invalidateSettings()
		})
	}()
}

func (a *App) invalidateSettings() {
	if w := a.settingsWindow.Load(); w != nil {
		w.Invalidate()
	}
}

// InvalidateViews wakes both windows when they share changed state or feedback.
func (a *App) InvalidateViews() {
	if a.Invalidate != nil {
		a.Invalidate()
	}
	a.invalidateSettings()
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
