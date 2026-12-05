package settings

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type Tab int

const (
	TabAppearance Tab = iota
	TabAgentHooks
	TabHosts
	TabKeybindings
	TabRuntime
	TabProfiles
	TabRuntimeHelpers
)

type HelperStatus struct {
	Installed, Available, Error    string
	Busy, RestartRequired, Managed bool
}

type State struct {
	ActiveTab      Tab
	ThemeMode      theme.Mode
	FontSize       int
	SSHTargets     []orcarpc.SSHTarget
	WSLDistros     []orcarpc.WSLDistro
	SavedRemotes   []orcarpc.SavedRemoteSummary
	ActiveRemoteID string

	AgentHooks             *agenthooks.SetupStatus
	AgentHooksBusy         bool
	Tailnet                *orcarpc.TailnetStatus
	TailnetBusy            bool
	ConfirmTailnetSignOut  bool
	EditingTailnetHostname bool
	TailnetHostnameDraft   string

	Helpers           HelperStatus
	CanRestartHelpers bool
	RunHelperAction   func(action string)

	NewSSHLabel string
	NewSSHHost  string
	NewSSHUser  string
}

func NewState() *State {
	return &State{
		ThemeMode: theme.ModeDark,
		FontSize:  13,
	}
}

type Callbacks struct {
	OnChangeTheme      func(mode theme.Mode)
	OnAddSSH           func(target orcarpc.SSHTarget)
	OnRemoveSSH        func(id string)
	OnConnectSSH       func(id string)
	OnSwitchRemote     func(id string)
	OnChangeBindMode   func(mode orcad.BindMode)
	OnDismissSafeStg   func()
	Profiles           []orcarpc.ProfileSummaryItem
	ActiveProfileID    string
	OnSwitchProfile    func(id string)
	OnImportProfile    func()
	OnToggleHooks      func(enabled bool)
	OnRefreshHooks     func()
	OnSetTailnet       func(enabled bool)
	OnTailnetLogin     func(url string)
	OnTailnetSignOut   func()
	OnConfigureTailnet func(orcarpc.TailnetSettingsPatch)
	OnCopyTailnetLink  func()
	OnHelperAction     func(action string)
}

type page struct {
	title       string
	description string
	icon        *ui.SVG
}

var pages = [...]page{
	TabAppearance:     {"Appearance", "Choose how GOrca looks on this device.", icons.Paintbrush},
	TabAgentHooks:     {"Agent Hooks", "Enable terminal status and conversation titles for coding agents.", icons.Sparkles},
	TabHosts:          {"Machines", "Manage SSH hosts, WSL distros, and saved Orca servers.", icons.Desktop},
	TabKeybindings:    {"Keyboard", "Shortcuts for moving around the workspace.", icons.Keyboard},
	TabRuntime:        {"Runtime", "Inspect orcad and choose where it listens for connections.", icons.Server},
	TabProfiles:       {"Profiles", "Switch GOrca profiles or import an existing Orca profile.", icons.Folder},
	TabRuntimeHelpers: {"Runtime Helpers", "Manage downloadable components for this device.", icons.Server},
}

// Render draws the standalone Settings window content.
func Render(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	row := ui.Row(c).Fill().AlignItems(ui.Stretch)
	if !c.Vibrancy() {
		row.Background(p.BgChrome)
	}
	row.Children(func() {
		top := max(c.TitleBar().Height, 12)
		ui.Column(c).Width(190).Shrink(0).Padding(0, 12, 12, 12).Gap(3).Children(func() {
			ui.Box(c).Height(top).FillWidth().DragWindow()
			ui.Text(c, "Settings").FontSize(19).FontWeight(650).TextColor(p.TextPrimary).Padding(4, 10, 12, 10)
			for i, page := range pages {
				navButton(c, page, s.ActiveTab == Tab(i), p, func() { s.ActiveTab = Tab(i) })
			}
		})

		ui.Column(c).Grow(1).MinWidth(0).Padding(10, 10, 10, 0).Children(func() {
			ui.Column(c).Fill().MinHeight(0).Radius(14).Border(1, p.BorderSubtle).Background(p.BgPanel).Clip().Children(func() {
				page := pages[s.ActiveTab]
				ui.Column(c).FillWidth().Padding(16, 24, 13).Gap(4).Shrink(0).DragWindow().Children(func() {
					ui.Text(c, page.title).FontSize(16).FontWeight(650).TextColor(p.TextPrimary)
					ui.Text(c, page.description).FontSize(12).TextColor(p.TextSecondary)
				})
				theme.HDivider(c, p.BorderSubtle)
				ui.Scroll(c.Key(page.title)).Grow(1).MinHeight(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Padding(20, 24, 24).Gap(20).Children(func() {
						if rt.SafeStorageWarn {
							safeStorageNotice(c, p, cb.OnDismissSafeStg)
						}
						switch s.ActiveTab {
						case TabAppearance:
							appearancePage(c, s, p, cb.OnChangeTheme)
						case TabAgentHooks:
							agentHooksPage(c, s, rt, p, cb)
						case TabHosts:
							machinesPage(c, s, p, cb)
						case TabKeybindings:
							keyboardPage(c, p)
						case TabRuntime:
							runtimePage(c, s, rt, p, cb)
						case TabProfiles:
							profilesPage(c, p, cb)
						case TabRuntimeHelpers:
							runtimeHelpersPage(c, s, p, cb.OnHelperAction)
						}
					})
				})
			})
		})
	})
}

func profilesPage(c *ui.Context, p theme.Palette, cb Callbacks) {
	section(c, "GOrca Profiles", p, func() {
		if len(cb.Profiles) == 0 {
			settingRow(c, "No profiles available", "Connect to the runtime to load profiles.", p, nil)
		}
		for i, profile := range cb.Profiles {
			if i > 0 {
				theme.HDivider(c, p.BorderSubtle)
			}
			name, detail := profile.Name, profile.ID
			if name == "" {
				name, detail = detail, ""
			}
			settingRow(c, name, detail, p, func() {
				if profile.ID == cb.ActiveProfileID {
					statusBadge(c, "Active", p.AccentSoft, p.Accent)
				} else if ui.Button(c, "Switch").Label("Switch to "+name).Clicked() && cb.OnSwitchProfile != nil {
					cb.OnSwitchProfile(profile.ID)
				}
			})
		}
		if len(cb.Profiles) > 0 {
			theme.HDivider(c, p.BorderSubtle)
			settingRow(c, "Import from Orca", "Preview an existing Orca profile before importing.", p, func() {
				if ui.Button(c, "Re-import from Orca…").Clicked() && cb.OnImportProfile != nil {
					cb.OnImportProfile()
				}
			})
		}
	})
}

func navButton(c *ui.Context, page page, active bool, p theme.Palette, onClick func()) {
	b := ui.ButtonBase(c.Key(page.title)).FillWidth().Height(38).PaddingX(10).Gap(10).
		Justify(ui.Start).AlignItems(ui.Center).Radius(8).Label(page.title).Selected(active)
	iconColor, textColor := p.TextSecondary, p.TextSecondary
	if active {
		b.Background(p.AccentSoft)
		iconColor, textColor = p.Accent, p.TextPrimary
	} else if b.Hovered() || b.Focused() {
		b.Background(p.BgHover)
		textColor = p.TextPrimary
	}
	b.Children(func() {
		ui.Icon(c, page.icon).Size(16, 16).Shrink(0).TextColor(iconColor)
		ui.Text(c, page.title).Grow(1).FontSize(13).FontWeight(550).TextColor(textColor)
	})
	if b.Clicked() && !active {
		onClick()
	}
}

func section(c *ui.Context, title string, p theme.Palette, body func()) {
	ui.Column(c).FillWidth().Gap(7).Children(func() {
		ui.Text(c, title).FontSize(12).FontWeight(650).TextColor(p.TextSecondary).PaddingX(4)
		ui.Column(c).FillWidth().Padding(5, 14).Radius(11).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(body)
	})
}

func settingRow(c *ui.Context, title, detail string, p theme.Palette, control func()) {
	ui.Row(c).FillWidth().PaddingY(10).Gap(14).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(550).TextColor(p.TextPrimary)
			if detail != "" {
				ui.Text(c, detail).FontSize(12).TextColor(p.TextSecondary)
			}
		})
		if control != nil {
			ui.Row(c).Shrink(0).Gap(7).AlignItems(ui.Center).Children(control)
		}
	})
}

func safeStorageNotice(c *ui.Context, p theme.Palette, dismiss func()) {
	ui.Box(c).FillWidth().PaddingX(14).Radius(11).Background(p.WarningSoft).Children(func() {
		settingRow(c, "Sign in again to restore saved tokens",
			"GOrca cannot read some tokens sealed by Electron Orca.", p, func() {
				if ui.Button(c, "Dismiss").Clicked() && dismiss != nil {
					dismiss()
				}
			})
	})
}

func appearancePage(c *ui.Context, s *State, p theme.Palette, changeTheme func(theme.Mode)) {
	section(c, "Theme", p, func() {
		ui.Row(c).FillWidth().PaddingY(8).Gap(10).Children(func() {
			for _, choice := range []struct {
				mode  theme.Mode
				label string
			}{
				{theme.ModeDark, "Graphite (Dark)"},
				{theme.ModeLight, "Paper (Light)"},
				{theme.ModeSystem, "System"},
			} {
				active := s.ThemeMode == choice.mode
				b := ui.ButtonBase(c.Key(choice.label)).Grow(1).Basis(0).MinWidth(0).Padding(8).Radius(8).
					Label(choice.label).Selected(active)
				border, fg := p.BorderSubtle, p.TextSecondary
				if active {
					b.Background(p.AccentSoft)
					border, fg = p.Accent, p.TextPrimary
				} else if b.Hovered() || b.Focused() {
					b.Background(p.BgHover)
				}
				b.Border(1, border).Children(func() {
					ui.Column(c).FillWidth().Gap(7).Children(func() {
						ui.Row(c).FillWidth().Height(48).Radius(5).Clip().Children(func() {
							if choice.mode != theme.ModeLight {
								themePreview(c, theme.Dark)
							}
							if choice.mode != theme.ModeDark {
								themePreview(c, theme.Light)
							}
						})
						ui.Text(c, choice.label).FontSize(12).FontWeight(600).TextColor(fg).FillWidth().TextAlign(ui.Center)
					})
				})
				if b.Clicked() && !active && changeTheme != nil {
					changeTheme(choice.mode)
				}
			}
		})
	})
	section(c, "Typography", p, func() {
		settingRow(c, "Editor & Terminal Font Size", "", p, func() {
			if ui.Button(c, "A−").Label("Decrease font size").Disabled(s.FontSize <= 10).Clicked() {
				s.FontSize--
			}
			ui.Text(c, fmt.Sprintf("%d pt", s.FontSize)).FontSize(12).Width(36).FontFeatures("tnum").TextAlign(ui.Center).TextColor(p.TextPrimary)
			if ui.Button(c, "A+").Label("Increase font size").Disabled(s.FontSize >= 24).Clicked() {
				s.FontSize++
			}
		})
	})
}

func themePreview(c *ui.Context, p theme.Palette) {
	ui.Row(c).Grow(1).Basis(0).MinWidth(0).FillHeight().Padding(6).Gap(5).
		Border(1, p.BorderSubtle).Background(p.BgChrome).Children(func() {
		ui.Column(c).Width(16).Gap(3).PaddingTop(2).Children(func() {
			ui.Box(c).FillWidth().Height(4).Radius(2).Background(p.AccentMuted)
			ui.Box(c).Width(11).Height(3).Radius(1.5).Background(p.BorderStrong)
		})
		ui.Column(c).Fill().MinWidth(0).Radius(4).Background(p.BgPanel).Padding(6).Gap(4).Children(func() {
			ui.Box(c).WidthPercent(70).Height(3).Radius(1.5).Background(p.Accent)
			ui.Box(c).WidthPercent(45).Height(3).Radius(1.5).Background(p.BorderStrong)
		})
	})
}

func machinesPage(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	if len(s.SavedRemotes) > 0 || s.ActiveRemoteID != "" {
		section(c, "Saved Orca Servers", p, func() {
			if s.ActiveRemoteID != "" {
				settingRow(c, "Remote server in use", "", p, func() {
					if ui.Button(c, "Return to Local Host").Clicked() && cb.OnSwitchRemote != nil {
						cb.OnSwitchRemote("")
					}
				})
			}
			for i, rem := range s.SavedRemotes {
				if i > 0 || s.ActiveRemoteID != "" {
					theme.HDivider(c, p.BorderSubtle)
				}
				title, detail := rem.Name, rem.Host
				if title == "" {
					title, detail = detail, ""
				}
				if rem.Unavailable != "" {
					detail = rem.Unavailable
				}
				settingRow(c, title, detail, p, func() {
					switch {
					case rem.Unavailable != "":
						statusBadge(c, "Unavailable", p.DangerSoft, p.Danger)
					case rem.ID == s.ActiveRemoteID:
						statusBadge(c, "Connected", p.SuccessSoft, p.Success)
					default:
						if ui.Button(c, "Connect").Clicked() && cb.OnSwitchRemote != nil {
							cb.OnSwitchRemote(rem.ID)
						}
					}
				})
			}
		})
	}
	section(c, "SSH Machines", p, func() {
		if len(s.SSHTargets) == 0 {
			settingRow(c, "No SSH machines", "Add a host to connect over SSH.", p, nil)
		}
		for i, target := range s.SSHTargets {
			if i > 0 {
				theme.HDivider(c, p.BorderSubtle)
			}
			label := target.Label
			if label == "" {
				label = target.Host
			}
			settingRow(c, label, target.Username+"@"+target.Host, p, func() {
				if target.Connected {
					statusBadge(c, "Connected", p.SuccessSoft, p.Success)
				}
				if ui.Button(c, "Connect").Clicked() && cb.OnConnectSSH != nil {
					cb.OnConnectSSH(target.ID)
				}
				if ui.Button(c, "Remove").Clicked() && cb.OnRemoveSSH != nil {
					cb.OnRemoveSSH(target.ID)
				}
			})
		}
		theme.HDivider(c, p.BorderSubtle)
		ui.Row(c).FillWidth().PaddingY(10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &s.NewSSHLabel).Label("SSH label").Placeholder("Label").Width(96)
			ui.TextInput(c, &s.NewSSHHost).Label("SSH hostname").Placeholder("Hostname").Grow(1).MinWidth(0)
			ui.TextInput(c, &s.NewSSHUser).Label("SSH user").Placeholder("User").Width(84)
			host := strings.TrimSpace(s.NewSSHHost)
			if ui.PrimaryButton(c, "Add").Disabled(host == "").Clicked() && cb.OnAddSSH != nil {
				user := strings.TrimSpace(s.NewSSHUser)
				if user == "" {
					user = "root"
				}
				cb.OnAddSSH(orcarpc.SSHTarget{
					Label: strings.TrimSpace(s.NewSSHLabel), Host: host, Username: user, Port: 22,
				})
				s.NewSSHLabel, s.NewSSHHost, s.NewSSHUser = "", "", ""
			}
		})
	})
	if len(s.WSLDistros) > 0 {
		section(c, "WSL Distros", p, func() {
			for i, distro := range s.WSLDistros {
				if i > 0 {
					theme.HDivider(c, p.BorderSubtle)
				}
				settingRow(c, distro.Name, "", p, nil)
			}
		})
	}
}

func keyboardPage(c *ui.Context, p theme.Palette) {
	section(c, "Shortcuts", p, func() {
		shortcuts := [][2]string{
			{"Command Palette", "⌘ K  /  ⌘ ⇧ P"},
			{"Open Project Folder", "⌘ O"},
			{"Quick Open File", "⌘ P"},
			{"Search in Workspace (ripgrep)", "⌘ ⇧ F"},
			{"New Terminal Tab", "⌘ T"},
			{"Close Active Tab", "⌘ W"},
			{"Split Pane Right / Down", "⌘ D  /  ⌘ ⇧ D"},
			{"Toggle Pane Zoom", "⌘ ⇧ Enter"},
			{"Toggle Sidebar", "⌘ B  /  ⌘ \\"},
			{"Find in Terminal", "⌘ F"},
			{"Save Active File (conflict-safe)", "⌘ S"},
			{"Open Settings", "⌘ ,"},
		}
		for i, shortcut := range shortcuts {
			if i > 0 {
				theme.HDivider(c, p.BorderSubtle)
			}
			settingRow(c, shortcut[0], "", p, func() {
				keys := shortcut[1]
				if runtime.GOOS != "darwin" {
					keys = strings.NewReplacer("⌘ ", "Ctrl+", "⇧ ", "Shift+").Replace(keys)
				}
				statusBadge(c, keys, p.BgSurfaceAlt, p.TextPrimary)
			})
		}
	})
}

func runtimePage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	section(c, "Orcad Runtime", p, func() {
		mode := "Attached to an existing Orca runtime"
		if rt.Owned {
			mode = "Supervised by GOrca without Electron"
		}
		settingRow(c, "Connection", mode, p, func() {
			if rt.Connected {
				statusBadge(c, "Connected", p.SuccessSoft, p.Success)
			} else {
				statusBadge(c, "Disconnected", p.BgSurfaceAlt, p.TextSecondary)
			}
		})
		if rt.PID > 0 || rt.BindHost != "" {
			theme.HDivider(c, p.BorderSubtle)
			settingRow(c, "Process", fmt.Sprintf("PID %d · %s (%s)", rt.PID, rt.BindHost, rt.BindMode), p, nil)
		}
		if rt.UserDataDir != "" {
			theme.HDivider(c, p.BorderSubtle)
			settingRow(c, "Profile", rt.UserDataDir, p, nil)
		}
		if !rt.Connected && rt.LastError != "" {
			theme.HDivider(c, p.BorderSubtle)
			settingRow(c, "Connection error", rt.LastError, p, nil)
		}
	})
	tailnetSettings(c, s, rt, p, cb)
	if s.ActiveRemoteID != "" || rt.BindMode == "paired" {
		return
	}
	section(c, "Host Network Bind Policy", p, func() {
		for i, opt := range []struct {
			mode          orcad.BindMode
			title, detail string
		}{
			{orcad.BindModeAuto, "Automatic", "Use the host's Tailscale if available; otherwise listen on loopback."},
			{orcad.BindModeLoopback, "Loopback", "Listen on this device only (127.0.0.1)."},
			{orcad.BindModeLAN, "LAN", "Listen on all network interfaces (0.0.0.0)."},
		} {
			if i > 0 {
				theme.HDivider(c, p.BorderSubtle)
			}
			settingRow(c, opt.title, opt.detail, p, func() {
				label := "Use " + opt.title
				if string(opt.mode) == rt.BindMode {
					statusBadge(c, "Current", p.AccentSoft, p.Accent)
					label = "Restart"
				}
				if ui.Button(c, label).Clicked() && cb.OnChangeBindMode != nil {
					cb.OnChangeBindMode(opt.mode)
				}
			})
		}
	})
}

func runtimeHelpersPage(c *ui.Context, s *State, p theme.Palette, run func(string)) {
	st := s.Helpers
	disabled := !st.Managed || st.Busy || run == nil
	section(c, "Local components", p, func() {
		settingRow(c, "Orcad", "The local runtime and command-line tools ship with GOrca.", p, func() {
			statusBadge(c, "Built in", p.BgSurfaceAlt, p.TextSecondary)
		})
		theme.HDivider(c, p.BorderSubtle)
		settingRow(c, "Downloadable helpers", "The PTY host, sidecar, and mobile web client are installed together as a compatible set.", p, nil)
	})
	section(c, "Helper updates", p, func() {
		installed := st.Installed
		if installed == "" {
			installed = "Not installed"
		}
		available := st.Available
		if available == "" {
			available = "Not checked"
		}
		settingRow(c, "Installed version", installed, p, nil)
		theme.HDivider(c, p.BorderSubtle)
		settingRow(c, "Latest available release", available, p, func() {
			if st.Installed != "" && st.Available != "" {
				if st.Available != st.Installed {
					statusBadge(c, "Update available", p.AccentSoft, p.Accent)
				} else {
					statusBadge(c, "Up to date", p.SuccessSoft, p.Success)
				}
			}
		})
		theme.HDivider(c, p.BorderSubtle)
		detail := ""
		if !st.Managed || run == nil {
			detail = "This app does not manage helper downloads in the current configuration."
		} else if st.Busy {
			detail = "Working on runtime helpers…"
		}
		settingRow(c, "Manage helpers", detail, p, func() {
			if ui.Button(c, "Check for updates").Disabled(disabled).Clicked() {
				run("check")
			}
			label := "Install"
			if st.Installed != "" {
				label = "Repair"
				if st.Available != "" && st.Available != st.Installed {
					label = "Update"
				}
			}
			if ui.PrimaryButton(c, label).Disabled(disabled).Clicked() {
				run("install")
			}
		})
		if st.RestartRequired {
			theme.HDivider(c, p.BorderSubtle)
			detail := "Restart Orcad to apply downloads. A busy terminal host keeps its previous version until it can retire."
			if !s.CanRestartHelpers {
				detail = "Restart local Orcad manually to use the newly installed helpers."
			} else if s.ActiveRemoteID != "" {
				detail = "Switch to Local Host before restarting Orcad."
			}
			settingRow(c, "Changes pending", detail, p, func() {
				if ui.Button(c, "Apply via Restart Orcad").Disabled(disabled || !s.CanRestartHelpers || s.ActiveRemoteID != "").Clicked() {
					run("restart")
				}
			})
		}
		if st.Error != "" {
			theme.HDivider(c, p.BorderSubtle)
			settingRow(c, "Helper error", st.Error, p, nil)
		}
	})
}

func tailnetSettings(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	section(c, "Embedded Tailscale", p, func() {
		if s.ActiveRemoteID != "" {
			settingRow(c, "Local runtime only", "Switch to Local Host to manage its Tailscale node.", p, nil)
			return
		}
		st := s.Tailnet
		if st == nil {
			settingRow(c, "Private network", "Connect to the local GOrca Orcad runtime to manage Tailscale.", p, nil)
			return
		}
		stateLabel, detail := "Tailscale is off", "The Orcad node is disconnected. Disabling it keeps the saved login."
		bg, fg := p.BgSurfaceAlt, p.TextSecondary
		switch st.State {
		case "running":
			stateLabel, detail = "Connected to Tailscale", "This Orcad profile has its own tailnet node."
			bg, fg = p.SuccessSoft, p.Success
		case "starting":
			stateLabel, detail = "Connecting to Tailscale", "Starting the Orcad node."
		case "needs-login":
			stateLabel, detail = "Sign-in required", "Authorize the Orcad node in your browser."
		case "needs-approval":
			stateLabel, detail = "Approval required", "Approve this device in the Tailscale admin console."
		case "error", "stopped":
			stateLabel, detail = "Not connected", "Disable and re-enable the Orcad node to retry."
			bg, fg = p.WarningSoft, p.Warning
		}
		if st.Account != "" {
			if st.State == "running" {
				stateLabel = "Signed in to Tailscale"
				detail = st.Account
			} else {
				detail = st.Account + " · " + detail
			}
		}
		disabled := s.TailnetBusy || !rt.Connected
		canSignOut := st.State == "running" || (st.Enabled && st.Account != "" && st.LoginURL == "")
		settingRow(c, stateLabel, detail, p, func() {
			switch {
			case st.LoginURL != "":
				if ui.PrimaryButton(c, "Open sign-in").Disabled(disabled).Clicked() && cb.OnTailnetLogin != nil {
					cb.OnTailnetLogin(st.LoginURL)
				}
			case canSignOut:
				if ui.Button(c, "Sign out…").Disabled(disabled).Clicked() {
					s.ConfirmTailnetSignOut = true
				}
			}
		})
		if s.ConfirmTailnetSignOut && canSignOut {
			theme.HDivider(c, p.BorderSubtle)
			settingRow(c, "Sign out the Orcad node?", "This disconnects its tailnet sessions. You’ll need to sign in again.", p, func() {
				if ui.Button(c, "Cancel").Clicked() {
					s.ConfirmTailnetSignOut = false
				}
				if ui.Button(c, "Confirm sign-out").Disabled(disabled).Clicked() && cb.OnTailnetSignOut != nil {
					s.ConfirmTailnetSignOut = false
					cb.OnTailnetSignOut()
				}
			})
		}
		theme.HDivider(c, p.BorderSubtle)
		serveState := "Off"
		if st.Endpoint != "" {
			serveState = "Serving"
		} else if st.Enabled {
			serveState = "Not serving"
		}
		settingRow(c, "Serve over Tailscale", "Enable the embedded node for incoming pairing and outgoing tailnet connections.", p, func() {
			statusBadge(c, serveState, bg, fg)
			if st.Enabled {
				if ui.Button(c, "Disable").Disabled(disabled).Clicked() && cb.OnSetTailnet != nil {
					cb.OnSetTailnet(false)
				}
			} else if ui.PrimaryButton(c, "Enable").Disabled(disabled).Clicked() && cb.OnSetTailnet != nil {
				cb.OnSetTailnet(true)
			}
		})
		theme.HDivider(c, p.BorderSubtle)
		settingRow(c, "Limit access to your Tailscale account", "Requires the same Tailscale account and Orca pairing. Changing this restarts the node.", p, func() {
			on := st.AccountOnly
			label := "Off"
			if on {
				label = "On"
			}
			if ui.Toggle(c, &on, label).Label("Limit access to your Tailscale account").Disabled(disabled).Changed() && cb.OnConfigureTailnet != nil {
				cb.OnConfigureTailnet(orcarpc.TailnetSettingsPatch{AccountOnly: &on})
			}
		})
		if st.Endpoint != "" {
			theme.HDivider(c, p.BorderSubtle)
			detail := st.Endpoint
			if st.DNSName != "" {
				detail += " · " + st.DNSName
			}
			settingRow(c, "Tailnet endpoint", detail, p, func() {
				if ui.Button(c, "Copy desktop pairing link").Disabled(disabled).Clicked() && cb.OnCopyTailnetLink != nil {
					cb.OnCopyTailnetLink()
				}
			})
		}
		for _, row := range [][2]string{
			{"Tailnet", st.Tailnet},
			{"Access policy", "Tailnet access rules and Orca pairing are both required."},
			{"Tags", tailnetTagDetail(st)},
			{"Control Server", st.ControlServer},
		} {
			if row[1] != "" {
				theme.HDivider(c, p.BorderSubtle)
				settingRow(c, row[0], row[1], p, nil)
			}
		}
		if st.PreferredHostname != "" {
			theme.HDivider(c, p.BorderSubtle)
			settingRow(c, "Preferred Hostname", st.PreferredHostname, p, func() {
				if !s.EditingTailnetHostname && ui.Button(c, "Edit").Disabled(disabled).Clicked() {
					s.TailnetHostnameDraft = st.PreferredHostname
					s.EditingTailnetHostname = true
				}
			})
			if s.EditingTailnetHostname {
				settingRow(c, "Change hostname", "Saving restarts an enabled node and disconnects its sessions.", p, func() {
					ui.TextInput(c, &s.TailnetHostnameDraft).Label("Tailscale hostname").Width(160).Disabled(disabled)
					if ui.Button(c, "Cancel edit").Clicked() {
						s.EditingTailnetHostname = false
					}
					draft := strings.TrimSpace(s.TailnetHostnameDraft)
					if ui.PrimaryButton(c, "Save hostname").Disabled(disabled || draft == "" || draft == st.PreferredHostname).Clicked() && cb.OnConfigureTailnet != nil {
						cb.OnConfigureTailnet(orcarpc.TailnetSettingsPatch{Hostname: &draft})
					}
				})
			}
		}
	})
}

func tailnetTagDetail(st *orcarpc.TailnetStatus) string {
	if st.Tags != "" {
		return st.Tags
	}
	if st.Endpoint != "" {
		return "None"
	}
	return "Available after connecting"
}

func statusBadge(c *ui.Context, label string, background, foreground ui.Color) {
	ui.Box(c).Padding(3, 7).Radius(5).Background(background).Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(foreground).SingleLine()
	})
}

func agentHooksPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	if s.ActiveRemoteID != "" {
		section(c, "Managed Agent Hooks", p, func() {
			settingRow(c, "Local host only", "Agent hook setup applies to this device's local GOrca runtime. Switch back from the remote server to configure local CLI hooks.", p, nil)
		})
		return
	}

	st := s.AgentHooks
	enabled := st != nil && st.Enabled

	section(c, "Managed Agent Hooks", p, func() {
		summary := "Install additive hooks and extensions for Codex, Claude Code, Pi, and Oh My Pi without modifying existing user or Orca entries."
		if enabled && st != nil && !st.ReceiverActive {
			summary = "Local hook receiver is offline; terminal sessions continue normally with native fallback."
		}
		settingRow(c, "Terminal Status & Conversation Titles", summary, p, func() {
			if enabled {
				statusBadge(c, "Enabled", p.SuccessSoft, p.Success)
				if ui.Button(c, "Repair").Disabled(s.AgentHooksBusy || !rt.Connected).Clicked() && cb.OnToggleHooks != nil {
					cb.OnToggleHooks(true)
				}
				if ui.Button(c, "Disable").Disabled(s.AgentHooksBusy || !rt.Connected).Clicked() && cb.OnToggleHooks != nil {
					cb.OnToggleHooks(false)
				}
			} else {
				statusBadge(c, "Off", p.BgSurfaceAlt, p.TextSecondary)
				if ui.PrimaryButton(c, "Enable").Disabled(s.AgentHooksBusy || !rt.Connected).Clicked() && cb.OnToggleHooks != nil {
					cb.OnToggleHooks(true)
				}
			}
		})
		if st != nil && strings.TrimSpace(st.Notice) != "" {
			theme.HDivider(c, p.BorderSubtle)
			settingRow(c, "Session notice", st.Notice, p, func() {
				if st.ReopenRequired {
					statusBadge(c, "Reopen existing tabs", p.WarningSoft, p.Warning)
				}
			})
		}
	})

	section(c, "Supported Agent CLIs", p, func() {
		if st == nil || len(st.Providers) == 0 {
			msg := "Connect to the local runtime to inspect installed agent CLIs."
			if rt.Connected {
				msg = "Inspecting local agent CLIs…"
			}
			settingRow(c, "Agent status unavailable", msg, p, func() {
				if ui.Button(c, "Refresh").Disabled(s.AgentHooksBusy || !rt.Connected).Clicked() && cb.OnRefreshHooks != nil {
					cb.OnRefreshHooks()
				}
			})
			return
		}
		for i, prov := range st.Providers {
			if i > 0 {
				theme.HDivider(c, p.BorderSubtle)
			}
			var detailParts []string
			if prov.Version != "" {
				detailParts = append(detailParts, "v"+prov.Version)
			}
			if prov.Detail != "" {
				detailParts = append(detailParts, prov.Detail)
			} else if prov.ConfigPath != "" && enabled && prov.State == "ready" {
				detailParts = append(detailParts, prov.ConfigPath)
			}
			detail := strings.Join(detailParts, " · ")

			ui.Row(c).FillWidth().PaddingY(10).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.AgentSVG(prov.Provider)).Size(16, 16).Shrink(0).TextColor(p.TextSecondary)
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, prov.DisplayName).FontSize(13).FontWeight(550).TextColor(p.TextPrimary)
					if detail != "" {
						ui.Text(c, detail).FontSize(12).TextColor(p.TextSecondary)
					}
				})
				ui.Row(c).Shrink(0).Gap(7).AlignItems(ui.Center).Children(func() {
					label, bg, fg := providerBadgeStyle(prov.State, p)
					statusBadge(c, label, bg, fg)
				})
			})
		}
		theme.HDivider(c, p.BorderSubtle)
		settingRow(c, "Re-check CLI & approval status", "Re-scan PATH and provider configuration files.", p, func() {
			if ui.Button(c, "Refresh").Disabled(s.AgentHooksBusy || !rt.Connected).Clicked() && cb.OnRefreshHooks != nil {
				cb.OnRefreshHooks()
			}
		})
	})
}

func providerBadgeStyle(stateName string, p theme.Palette) (string, ui.Color, ui.Color) {
	switch stateName {
	case "ready":
		return "Ready", p.SuccessSoft, p.Success
	case "approval_required":
		return "Approval required", p.WarningSoft, p.Warning
	case "not_installed":
		return "Not installed", p.BgSurfaceAlt, p.TextSecondary
	case "unsupported":
		return "Unsupported", p.DangerSoft, p.Danger
	case "error":
		return "Needs attention", p.DangerSoft, p.Danger
	default:
		return "Off", p.BgSurfaceAlt, p.TextSecondary
	}
}
