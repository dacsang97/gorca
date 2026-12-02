package settings

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type Tab int

const (
	TabAppearance Tab = iota
	TabHosts
	TabKeybindings
	TabRuntime
)

type State struct {
	Open       bool
	ActiveTab  Tab
	ThemeMode  theme.Mode
	FontSize   int
	SSHTargets []orcarpc.SSHTarget
	WSLDistros []orcarpc.WSLDistro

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
	Palette          theme.Palette
	OnChangeTheme    func(mode theme.Mode)
	OnAddSSH         func(target orcarpc.SSHTarget)
	OnRemoveSSH      func(id string)
	OnConnectSSH     func(id string)
	OnChangeBindMode func(mode orcad.BindMode)
	OnDismissSafeStg func()
}

func RenderModal(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	if !s.Open {
		return
	}
	p := cb.Palette
	ui.Modal(c, &s.Open, func() {
		ui.Column(c).
			Width(640).
			Height(480).
			Padding(16).
			Gap(12).
			Background(p.BgPanel).
			Border(1, p.BorderStrong).
			Radius(10).
			Children(func() {
				// Header
				ui.Row(c).FillWidth().Children(func() {
					ui.Text(c, "Settings").FontSize(16).FontWeight(600).TextColor(p.TextPrimary).FillWidth()
					if ui.Button(c, "Close").Clicked() {
						s.Open = false
					}
				})

				// Confirmed v1 Electron safeStorage -> orcad re-authentication banner (no Keychain/DPAPI decryptor)
				if snap.Runtime.SafeStorageWarn {
					ui.Row(c).FillWidth().Padding(10).Radius(6).Background(p.BgSurfaceAlt).Border(1, p.Warning).Gap(8).Children(func() {
						ui.Column(c).FillWidth().Gap(2).Children(func() {
							ui.Text(c, "Re-authenticate Electron-sealed tokens").FontSize(12).FontWeight(600).TextColor(p.Warning)
							ui.Text(c, "Some integration/bot credentials from an earlier Electron Orca profile were sealed with Electron safeStorage and cannot be opened by plain-Node orcad. Please re-sign in or re-enter those tokens.").
								FontSize(11).TextColor(p.TextSecondary)
						})
						if ui.Button(c, "Dismiss").Clicked() && cb.OnDismissSafeStg != nil {
							cb.OnDismissSafeStg()
						}
					})
				}

				// Section tabs
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					tabBtn(c, "Appearance", s.ActiveTab == TabAppearance, p, func() { s.ActiveTab = TabAppearance })
					tabBtn(c, "Hosts (SSH / WSL)", s.ActiveTab == TabHosts, p, func() { s.ActiveTab = TabHosts })
					tabBtn(c, "Keybindings", s.ActiveTab == TabKeybindings, p, func() { s.ActiveTab = TabKeybindings })
					tabBtn(c, "Runtime (orcad)", s.ActiveTab == TabRuntime, p, func() { s.ActiveTab = TabRuntime })
				})

				// Section body
				ui.Column(c).Fill().Padding(8).Gap(10).Background(p.BgSurface).Radius(6).Children(func() {
					switch s.ActiveTab {
					case TabAppearance:
						ui.Text(c, "Theme").FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
						ui.Row(c).Gap(8).Children(func() {
							for _, m := range []theme.Mode{theme.ModeDark, theme.ModeLight, theme.ModeSystem} {
								mode := m
								if ui.Button(c, strings.ToUpper(string(mode))).Clicked() {
									s.ThemeMode = mode
									if cb.OnChangeTheme != nil {
										cb.OnChangeTheme(mode)
									}
								}
							}
						})
						ui.Text(c, fmt.Sprintf("Editor & Terminal Font Size: %d pt", s.FontSize)).FontSize(12).TextColor(p.TextSecondary)
						ui.Row(c).Gap(6).Children(func() {
							if ui.Button(c, "A-").Clicked() && s.FontSize > 10 {
								s.FontSize--
							}
							if ui.Button(c, "A+").Clicked() && s.FontSize < 24 {
								s.FontSize++
							}
						})

					case TabHosts:
						ui.Text(c, fmt.Sprintf("SSH Targets (%d)", len(s.SSHTargets))).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
						for _, t := range s.SSHTargets {
							target := t
							ui.Row(c).FillWidth().Padding(6).Radius(4).Background(p.BgPanel).Gap(8).Children(func() {
								ui.Text(c, target.Label+" ("+target.Host+")").FontSize(12).TextColor(p.TextPrimary).FillWidth()
								if ui.Button(c, "Connect").Clicked() && cb.OnConnectSSH != nil {
									cb.OnConnectSSH(target.ID)
								}
								if ui.Button(c, "Remove").Clicked() && cb.OnRemoveSSH != nil {
									cb.OnRemoveSSH(target.ID)
								}
							})
						}
						ui.Row(c).FillWidth().Gap(6).Children(func() {
							ui.TextInput(c, &s.NewSSHLabel).Placeholder("Label").Width(120)
							ui.TextInput(c, &s.NewSSHHost).Placeholder("host.tailnet.ts.net").FillWidth()
							ui.TextInput(c, &s.NewSSHUser).Placeholder("user").Width(100)
							if ui.PrimaryButton(c, "Add").Clicked() && strings.TrimSpace(s.NewSSHHost) != "" && cb.OnAddSSH != nil {
								cb.OnAddSSH(orcarpc.SSHTarget{
									Label: strings.TrimSpace(s.NewSSHLabel),
									Host:  strings.TrimSpace(s.NewSSHHost),
									User:  strings.TrimSpace(s.NewSSHUser),
								})
								s.NewSSHLabel, s.NewSSHHost, s.NewSSHUser = "", "", ""
							}
						})
						if len(s.WSLDistros) > 0 {
							ui.Text(c, fmt.Sprintf("WSL Distros (%d)", len(s.WSLDistros))).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
							for _, d := range s.WSLDistros {
								ui.Text(c, fmt.Sprintf("• %s (%s)", d.Name, d.State)).FontSize(11).TextColor(p.TextSecondary)
							}
						}

					case TabKeybindings:
						shortcuts := [][2]string{
							{"Cmd/Ctrl + K", "Command Palette"},
							{"Cmd/Ctrl + P", "Quick Open File"},
							{"Cmd/Ctrl + Shift + F", "Search in Workspace (ripgrep)"},
							{"Cmd/Ctrl + T", "New Terminal Tab"},
							{"Cmd/Ctrl + D", "Split Pane Right"},
							{"Cmd/Ctrl + Shift + D", "Split Pane Down"},
							{"Cmd/Ctrl + W", "Close Active Tab"},
							{"Cmd/Ctrl + S", "Save Active File (conflict-safe)"},
							{"Cmd/Ctrl + ,", "Open Settings"},
						}
						for _, sc := range shortcuts {
							ui.Row(c).FillWidth().PaddingY(3).Children(func() {
								ui.Text(c, sc[0]).FontSize(12).FontWeight(600).TextColor(p.Accent).Width(180)
								ui.Text(c, sc[1]).FontSize(12).TextColor(p.TextPrimary)
							})
						}

					case TabRuntime:
						rt := snap.Runtime
						modeLabel := "Attached (external)"
						if rt.Owned {
							modeLabel = "Supervised (Gorca-owned, zero Electron)"
						}
						ui.Text(c, "Mode: "+modeLabel).FontSize(12).TextColor(p.TextPrimary)
						ui.Text(c, fmt.Sprintf("PID: %d  |  RuntimeID: %s", rt.PID, rt.RuntimeID)).FontSize(11).TextColor(p.TextSecondary)
						ui.Text(c, "Bind Host: "+rt.BindHost+" ("+rt.BindMode+")").FontSize(11).TextColor(p.TextSecondary)
						ui.Text(c, "Orca Profile: "+rt.UserDataDir).FontSize(11).TextColor(p.TextMuted)
						ui.Text(c, "Network Bind Policy (Tailscale-first default):").FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
						ui.Row(c).Gap(6).Children(func() {
							if ui.Button(c, "Auto (Tailscale / Loopback)").Clicked() && cb.OnChangeBindMode != nil {
								cb.OnChangeBindMode(orcad.BindModeAuto)
							}
							if ui.Button(c, "Loopback Only (127.0.0.1)").Clicked() && cb.OnChangeBindMode != nil {
								cb.OnChangeBindMode(orcad.BindModeLoopback)
							}
							if ui.Button(c, "Explicit LAN (0.0.0.0)").Clicked() && cb.OnChangeBindMode != nil {
								cb.OnChangeBindMode(orcad.BindModeLAN)
							}
						})
					}
				})
			})
	})
}

func tabBtn(c *ui.Context, label string, active bool, p theme.Palette, onClick func()) {
	bg := p.BgSurface
	col := p.TextSecondary
	if active {
		bg = p.AccentMuted
		col = p.TextPrimary
	}
	b := ui.ButtonBase(c).PaddingX(10).PaddingY(5).Radius(5).Background(bg)
	b.Children(func() { ui.Text(c, label).FontSize(12).TextColor(col) })
	if b.Clicked() {
		onClick()
	}
}
