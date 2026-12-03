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
	Open           bool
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
	Palette          theme.Palette
	OnChangeTheme    func(mode theme.Mode)
	OnAddSSH         func(target orcarpc.SSHTarget)
	OnRemoveSSH      func(id string)
	OnConnectSSH     func(id string)
	OnSwitchRemote   func(id string)
	OnChangeBindMode func(mode orcad.BindMode)
	OnDismissSafeStg func()
}

// RenderModal renders a Herdr-style two-column Settings modal (left nav rail + right cards, instant apply).
func RenderModal(c *ui.Context, s *State, snap state.Snapshot, cb Callbacks) {
	if !s.Open {
		return
	}
	p := cb.Palette
	ui.Modal(c, &s.Open, func() {
		ui.Column(c).
			Width(680).
			Height(480).
			Background(p.BgPanel).
			Border(1, p.BorderStrong).
			Radius(11).
			Children(func() {
				// Header
				ui.Row(c).FillWidth().Height(46).PaddingX(18).Children(func() {
					ui.Text(c, "Settings").FontSize(15).FontWeight(600).TextColor(p.TextPrimary).FillWidth()
					closeBtn := ui.ButtonBase(c).PaddingX(8).PaddingY(4).Radius(6)
					if closeBtn.Hovered() {
						closeBtn.Background(p.BgHover)
					}
					closeBtn.Children(func() {
						ui.Text(c, "×").FontSize(15).TextColor(p.TextSecondary)
					})
					if closeBtn.Clicked() {
						s.Open = false
					}
				})
				theme.HDivider(c, p.BorderSubtle)

				// Two-column body (168px left nav + right card pane)
				ui.Row(c).Fill().Children(func() {
					ui.Column(c).Width(168).FillHeight().Padding(10).Gap(3).Background(p.BgChrome).Children(func() {
						navBtn(c, "Look", s.ActiveTab == TabAppearance, p, func() { s.ActiveTab = TabAppearance })
						navBtn(c, "Machines (SSH/WSL)", s.ActiveTab == TabHosts, p, func() { s.ActiveTab = TabHosts })
						navBtn(c, "Keyboard", s.ActiveTab == TabKeybindings, p, func() { s.ActiveTab = TabKeybindings })
						navBtn(c, "Runtime (orcad)", s.ActiveTab == TabRuntime, p, func() { s.ActiveTab = TabRuntime })
					})
					theme.VDivider(c, p.BorderSubtle)

					ui.Column(c).Fill().Padding(18).Gap(14).Background(p.BgPanel).Children(func() {
						if snap.Runtime.SafeStorageWarn {
							ui.Row(c).FillWidth().Padding(10).Radius(8).Background(p.WarningSoft).Border(1, p.Warning).Gap(8).Children(func() {
								ui.Column(c).FillWidth().Gap(2).Children(func() {
									ui.Text(c, "Re-authenticate Electron-sealed tokens").FontSize(12).FontWeight(600).TextColor(p.Warning)
									ui.Text(c, "Some tokens from Electron Orca cannot be read by zero-Electron orcad. Re-sign in to restore them.").
										FontSize(11).TextColor(p.TextSecondary)
								})
								if ui.Button(c, "Dismiss").Clicked() && cb.OnDismissSafeStg != nil {
									cb.OnDismissSafeStg()
								}
							})
						}

						switch s.ActiveTab {
						case TabAppearance:
							settingsCard(c, "Appearance", p, func() {
								ui.Text(c, "Theme").FontSize(12).FontWeight(500).TextColor(p.TextSecondary)
								ui.Row(c).Gap(6).Children(func() {
									for _, opt := range []struct {
										mode  theme.Mode
										label string
									}{
										{theme.ModeDark, "Graphite (Dark)"},
										{theme.ModeLight, "Paper (Light)"},
										{theme.ModeSystem, "System"},
									} {
										m := opt.mode
										active := s.ThemeMode == m
										b := ui.ButtonBase(c).PaddingX(10).PaddingY(6).Radius(6)
										if active {
											b.Background(p.AccentSoft).Border(1, p.Accent)
										} else {
											b.Background(p.BgPanel).Border(1, p.BorderSubtle)
										}
										b.Children(func() {
											col := p.TextSecondary
											if active {
												col = p.Accent
											}
											ui.Text(c, opt.label).FontSize(12).FontWeight(500).TextColor(col)
										})
										if b.Clicked() {
											s.ThemeMode = m
											if cb.OnChangeTheme != nil {
												cb.OnChangeTheme(m)
											}
										}
									}
								})
							})
							settingsCard(c, "Typography", p, func() {
								ui.Row(c).FillWidth().Gap(8).Children(func() {
									ui.Text(c, fmt.Sprintf("Editor & Terminal Font Size: %d pt", s.FontSize)).FontSize(12).TextColor(p.TextPrimary).FillWidth()
									if ui.Button(c, "A−").Clicked() && s.FontSize > 10 {
										s.FontSize--
									}
									if ui.Button(c, "A+").Clicked() && s.FontSize < 24 {
										s.FontSize++
									}
								})
							})

						case TabHosts:
							if len(s.SavedRemotes) > 0 || s.ActiveRemoteID != "" {
								settingsCard(c, fmt.Sprintf("Saved Remote Orca Servers (%d)", len(s.SavedRemotes)), p, func() {
									if s.ActiveRemoteID != "" {
										ui.Row(c).FillWidth().Gap(8).Children(func() {
											ui.Text(c, "Currently attached to remote server").FontSize(12).TextColor(p.Accent).FillWidth()
											if ui.Button(c, "Return to Local Host").Clicked() && cb.OnSwitchRemote != nil {
												cb.OnSwitchRemote("")
											}
										})
									}
									for _, rem := range s.SavedRemotes {
										rm := rem
										ui.Row(c).FillWidth().PaddingX(8).PaddingY(6).Radius(6).Background(p.BgPanel).Gap(8).Children(func() {
											lbl := rm.Name
											if lbl == "" {
												lbl = rm.Host
											}
											ui.Text(c, fmt.Sprintf("%s (%s)", lbl, rm.Host)).FontSize(12).TextColor(p.TextPrimary).SingleLine().FillWidth()
											if rm.Unavailable != "" {
												ui.Text(c, rm.Unavailable).FontSize(11).TextColor(p.Danger)
											} else if rm.ID == s.ActiveRemoteID {
												ui.Text(c, "Connected").FontSize(11).FontWeight(600).TextColor(p.Success)
											} else if ui.Button(c, "Connect").Clicked() && cb.OnSwitchRemote != nil {
												cb.OnSwitchRemote(rm.ID)
											}
										})
									}
								})
							}
							settingsCard(c, fmt.Sprintf("SSH Machines (%d)", len(s.SSHTargets)), p, func() {
								for _, t := range s.SSHTargets {
									target := t
									ui.Row(c).FillWidth().PaddingX(8).PaddingY(6).Radius(6).Background(p.BgPanel).Gap(8).Children(func() {
										dot := p.TextMuted
										if target.Connected {
											dot = p.Success
										}
										ui.Box(c).Width(7).Height(7).Radius(4).Background(dot)
										label := target.Label
										if label == "" {
											label = target.Host
										}
										ui.Text(c, fmt.Sprintf("%s (%s@%s)", label, target.Username, target.Host)).
											FontSize(12).TextColor(p.TextPrimary).SingleLine().FillWidth()
										if ui.Button(c, "Connect").Clicked() && cb.OnConnectSSH != nil {
											cb.OnConnectSSH(target.ID)
										}
										if ui.Button(c, "Remove").Clicked() && cb.OnRemoveSSH != nil {
											cb.OnRemoveSSH(target.ID)
										}
									})
								}
								ui.Row(c).FillWidth().Gap(6).Children(func() {
									ui.TextInput(c, &s.NewSSHLabel).Placeholder("Label").Width(100)
									ui.TextInput(c, &s.NewSSHHost).Placeholder("host.tailnet.ts.net").FillWidth()
									ui.TextInput(c, &s.NewSSHUser).Placeholder("user").Width(90)
									if ui.PrimaryButton(c, "Add").Clicked() && strings.TrimSpace(s.NewSSHHost) != "" && cb.OnAddSSH != nil {
										user := strings.TrimSpace(s.NewSSHUser)
										if user == "" {
											user = "root"
										}
										cb.OnAddSSH(orcarpc.SSHTarget{
											Label:    strings.TrimSpace(s.NewSSHLabel),
											Host:     strings.TrimSpace(s.NewSSHHost),
											Username: user,
											Port:     22,
										})
										s.NewSSHLabel, s.NewSSHHost, s.NewSSHUser = "", "", ""
									}
								})
							})
							if len(s.WSLDistros) > 0 {
								settingsCard(c, fmt.Sprintf("WSL Distros (%d)", len(s.WSLDistros)), p, func() {
									for _, d := range s.WSLDistros {
										ui.Text(c, "• "+d.Name).FontSize(12).TextColor(p.TextSecondary)
									}
								})
							}

						case TabKeybindings:
							settingsCard(c, "Shortcuts", p, func() {
								shortcuts := [][2]string{
									{"⌘ K / ⌘ ⇧ P", "Command Palette"},
									{"⌘ O", "Open Project Folder"},
									{"⌘ P", "Quick Open File"},
									{"⌘ ⇧ F", "Search in Workspace (ripgrep)"},
									{"⌘ T", "New Terminal Tab"},
									{"⌘ W", "Close Active Tab"},
									{"⌘ D / ⌘ ⇧ D", "Split Pane Right / Down"},
									{"⌘ ⇧ Enter", "Toggle Pane Zoom"},
									{"⌘ B / ⌘ \\", "Toggle Sidebar"},
									{"⌘ F", "Find in Terminal"},
									{"⌘ S", "Save Active File (conflict-safe)"},
									{"⌘ ,", "Open Settings"},
								}
								for _, sc := range shortcuts {
									ui.Row(c).FillWidth().PaddingY(2).Children(func() {
										ui.Text(c, sc[0]).FontSize(11.5).FontWeight(600).TextColor(p.Accent).Width(140)
										ui.Text(c, sc[1]).FontSize(12).TextColor(p.TextPrimary)
									})
								}
							})

						case TabRuntime:
							rt := snap.Runtime
							settingsCard(c, "Zero-Electron orcad Runtime", p, func() {
								modeLabel := "Attached to existing Orca runtime"
								if rt.Owned {
									modeLabel = "Supervised (Gorca-owned, zero Electron)"
								}
								ui.Text(c, "Mode: "+modeLabel).FontSize(12).FontWeight(500).TextColor(p.TextPrimary)
								ui.Text(c, fmt.Sprintf("PID: %d  ·  Bind: %s (%s)", rt.PID, rt.BindHost, rt.BindMode)).FontSize(11.5).TextColor(p.TextSecondary)
								if rt.UserDataDir != "" {
									ui.Text(c, "Profile: "+rt.UserDataDir).FontSize(11).TextColor(p.TextMuted).SingleLine()
								}
								if rt.LastError != "" && !rt.Connected {
									ui.Text(c, "Error: "+rt.LastError).FontSize(11).TextColor(p.Danger)
								}
							})
							settingsCard(c, "Network Bind Policy", p, func() {
								ui.Row(c).Gap(6).Children(func() {
									if ui.Button(c, "Auto (Tailscale / Loopback)").Clicked() && cb.OnChangeBindMode != nil {
										cb.OnChangeBindMode(orcad.BindModeAuto)
									}
									if ui.Button(c, "Loopback (127.0.0.1)").Clicked() && cb.OnChangeBindMode != nil {
										cb.OnChangeBindMode(orcad.BindModeLoopback)
									}
									if ui.Button(c, "LAN (0.0.0.0)").Clicked() && cb.OnChangeBindMode != nil {
										cb.OnChangeBindMode(orcad.BindModeLAN)
									}
								})
							})
						}
					})
				})
			})
	})
}

func settingsCard(c *ui.Context, title string, p theme.Palette, body func()) {
	ui.Column(c).FillWidth().Padding(12).Radius(9).Background(p.BgSurface).Border(1, p.BorderSubtle).Gap(8).Children(func() {
		ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(p.TextPrimary)
		body()
	})
}

func navBtn(c *ui.Context, label string, active bool, p theme.Palette, onClick func()) {
	b := ui.ButtonBase(c).FillWidth().PaddingX(10).PaddingY(7).Radius(7)
	col := p.TextSecondary
	if active {
		b.Background(p.BgActive)
		col = p.TextPrimary
	} else if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(col)
	})
	if b.Clicked() {
		onClick()
	}
}
