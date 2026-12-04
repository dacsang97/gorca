package settings

import (
	"fmt"
	"runtime"
	"strings"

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
	TabHosts
	TabKeybindings
	TabRuntime
	TabProfiles
)

type State struct {
	ActiveTab      Tab
	ThemeMode      theme.Mode
	FontSize       int
	SSHTargets     []orcarpc.SSHTarget
	WSLDistros     []orcarpc.WSLDistro
	SavedRemotes   []orcarpc.SavedRemoteSummary
	ActiveRemoteID string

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
	OnChangeTheme    func(mode theme.Mode)
	OnAddSSH         func(target orcarpc.SSHTarget)
	OnRemoveSSH      func(id string)
	OnConnectSSH     func(id string)
	OnSwitchRemote   func(id string)
	OnChangeBindMode func(mode orcad.BindMode)
	OnDismissSafeStg func()
	Profiles         []orcarpc.ProfileSummaryItem
	ActiveProfileID  string
	OnSwitchProfile  func(id string)
	OnImportProfile  func()
}

type page struct {
	title       string
	description string
	icon        *ui.SVG
}

var pages = [...]page{
	TabAppearance:  {"Appearance", "Choose how GOrca looks on this device.", icons.Paintbrush},
	TabHosts:       {"Machines", "Manage SSH hosts, WSL distros, and saved Orca servers.", icons.Desktop},
	TabKeybindings: {"Keyboard", "Shortcuts for moving around the workspace.", icons.Keyboard},
	TabRuntime:     {"Runtime", "Inspect orcad and choose where it listens for connections.", icons.Server},
	TabProfiles:    {"Profiles", "Switch GOrca profiles or import an existing Orca profile.", icons.Folder},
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
						case TabHosts:
							machinesPage(c, s, p, cb)
						case TabKeybindings:
							keyboardPage(c, p)
						case TabRuntime:
							runtimePage(c, rt, p, cb.OnChangeBindMode)
						case TabProfiles:
							profilesPage(c, p, cb)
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

func runtimePage(c *ui.Context, rt state.RuntimeStatus, p theme.Palette, changeBindMode func(orcad.BindMode)) {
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
	section(c, "Network Bind Policy", p, func() {
		for i, opt := range []struct {
			mode          orcad.BindMode
			title, detail string
		}{
			{orcad.BindModeAuto, "Automatic", "Use Tailscale if available; otherwise listen on loopback."},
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
				if ui.Button(c, label).Clicked() && changeBindMode != nil {
					changeBindMode(opt.mode)
				}
			})
		}
	})
}

func statusBadge(c *ui.Context, label string, background, foreground ui.Color) {
	ui.Box(c).Padding(3, 7).Radius(5).Background(background).Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(foreground).SingleLine()
	})
}
