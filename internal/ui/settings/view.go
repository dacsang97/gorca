package settings

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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
	TabRemoteServers
)

type HelperStatus struct {
	Installed, Available, Error    string
	Busy, RestartRequired, Managed bool
}

type State struct {
	ActiveTab       Tab
	ThemeMode       theme.Mode
	FontSize        int
	SSHTargets      []orcarpc.SSHTarget
	WSLDistros      []orcarpc.WSLDistro
	SavedRemotes    []orcarpc.SavedRemoteSummary
	ActiveRemoteID  string
	RemoteLinkDraft string
	RemoteAddress   string
	RemoteReach     string
	RemoteBusy      bool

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
	OnChangeFontSize   func(size int)
	OnAddSSH           func(target orcarpc.SSHTarget)
	OnRemoveSSH        func(id string)
	OnConnectSSH       func(id string)
	OnSwitchRemote     func(id string)
	OnAddRemoteLink    func(link string)
	OnCopyRemoteLink   func(address, reach string, rotate bool)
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
	title string
	icon  *ui.SVG
}

var pages = [...]page{
	TabAppearance:     {"Appearance", icons.Paintbrush},
	TabAgentHooks:     {"Agent Hooks", icons.Sparkles},
	TabHosts:          {"Machines", icons.Desktop},
	TabKeybindings:    {"Keyboard", icons.Keyboard},
	TabRuntime:        {"Runtime", icons.Server},
	TabProfiles:       {"Profiles", icons.Layers},
	TabRuntimeHelpers: {"Runtime Helpers", icons.Sliders},
	TabRemoteServers:  {"Remote Orca Servers", icons.Server},
}

// Render draws the standalone Settings window following Herdr's flat, single-layer architecture:
//   - 190px left navigation separated by a single 1px vertical hairline (zero nested outer sheets)
//   - Clean scrollable BgPanel body (px 28, py 22, gap 26)
//   - Single-layer SectionGroup cards with edge-to-edge 1px dividers and uniform left alignment
func Render(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	titleBarH := c.TitleBar().Height
	navTop := max(titleBarH, 10)

	row := ui.Row(c).Fill().AlignItems(ui.Stretch)
	if !c.Vibrancy() {
		row.Background(p.BgPanel)
	}
	row.Children(func() {
		navCol := ui.Column(c).Width(190).Shrink(0).FillHeight().Padding(0, 10, 10, 10).Gap(2)
		if !c.Vibrancy() {
			navCol.Background(p.BgChrome)
		}
		navCol.Children(func() {
			ui.Box(c).Height(navTop).FillWidth().DragWindow()
			ui.Text(c, "Settings").FontSize(16).FontWeight(theme.WeightSemibold).
				TextColor(p.TextPrimary).Padding(6, 10, 12, 10)
			for i, pg := range pages {
				hasUpdateDot := Tab(i) == TabRuntimeHelpers && s.Helpers.Installed != "" && s.Helpers.Available != "" && s.Helpers.Available != s.Helpers.Installed
				navButton(c, pg, s.ActiveTab == Tab(i), hasUpdateDot, p, func() { s.ActiveTab = Tab(i) })
			}
		})

		theme.VDivider(c, p.Border)

		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Background(p.BgPanel).Children(func() {
			if titleBarH > 0 {
				ui.Box(c).Height(max(titleBarH-16, 16)).FillWidth().Shrink(0).DragWindow()
			}
			pg := pages[s.ActiveTab]
			ui.Scroll(c.Key(pg.title)).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().MaxWidth(680).Padding(22, 28, 28, 28).Gap(26).Children(func() {
					if rt.SafeStorageWarn {
						uikit.Alert(c, "Sign in again to restore saved tokens", p, uikit.AlertProps{
							Tone:        uikit.ToneWarning,
							Description: "GOrca cannot read some tokens sealed by Electron Orca.",
							OnDismiss:   cb.OnDismissSafeStg,
						})
					}
					switch s.ActiveTab {
					case TabAppearance:
						appearancePage(c, s, p, cb.OnChangeTheme, cb.OnChangeFontSize)
					case TabAgentHooks:
						agentHooksPage(c, s, rt, p, cb)
					case TabHosts:
						machinesPage(c, s, p, cb)
					case TabKeybindings:
						keyboardPage(c, p)
					case TabRuntime:
						runtimePage(c, s, rt, p, cb)
					case TabRemoteServers:
						remoteServersPage(c, s, p, cb)
					case TabProfiles:
						profilesPage(c, p, cb)
					case TabRuntimeHelpers:
						runtimeHelpersPage(c, s, p, cb.OnHelperAction)
					}
				})
			})
		})
	})
}

func navButton(c *ui.Context, pg page, active, showDot bool, p theme.Palette, onClick func()) {
	b := ui.ButtonBase(c.Key(pg.title)).FillWidth().Height(32).PaddingX(10).Gap(10).
		Justify(ui.Start).AlignItems(ui.Center).Radius(7).
		Label(pg.title).Selected(active).Cursor(ui.CursorPointer).Transition(theme.MenuItemTransition)

	iconColor, textColor := p.TextMuted, p.TextSecondary
	if active {
		b.Background(p.BgSurface)
		iconColor, textColor = p.Accent, p.TextPrimary
	} else if b.Hovered() || b.Focused() {
		b.Background(p.BgHover)
		textColor = p.TextPrimary
	}
	b.Children(func() {
		ui.Icon(c, pg.icon).Size(15, 15).Shrink(0).TextColor(iconColor)
		ui.Text(c, pg.title).Grow(1).FontSize(13.5).TextColor(textColor).SingleLine()
		if showDot {
			ui.Box(c).Size(7, 7).Radius(4).Shrink(0).Background(p.Accent)
		}
	})
	if b.Clicked() && !active {
		onClick()
	}
}

func profilesPage(c *ui.Context, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "GOrca Profiles", "Each profile keeps its own workspaces, session tabs, and credentials.", p, func() {
		if len(cb.Profiles) == 0 {
			uikit.SettingRow(c, "No profiles available", "Connect to the runtime to load profiles.", nil, p, nil)
		}
		for i, profile := range cb.Profiles {
			if i > 0 {
				theme.HDivider(c, p.Border)
			}
			prof := profile
			name, detail := prof.Name, prof.ID
			if name == "" {
				name, detail = detail, ""
			}
			uikit.SettingRow(c, name, detail, nil, p, func() {
				if prof.ID == cb.ActiveProfileID {
					uikit.StatusBadge(c, "Active", uikit.ToneAccent, p)
				} else if uikit.Button(c.Key("switch-"+prof.ID), "Switch", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
					Label:   "Switch to " + name,
				}).Clicked() && cb.OnSwitchProfile != nil {
					cb.OnSwitchProfile(prof.ID)
				}
			})
		}
		if len(cb.Profiles) > 0 {
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Import from Orca", "Preview an existing Orca profile before importing.", nil, p, func() {
				if uikit.Button(c, "Re-import from Orca…", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
				}).Clicked() && cb.OnImportProfile != nil {
					cb.OnImportProfile()
				}
			})
		}
	})
}

func appearancePage(c *ui.Context, s *State, p theme.Palette, changeTheme func(theme.Mode), changeFontSize func(int)) {
	uikit.SectionGroup(c, "Theme", "Graphite dark chrome and Paper light sheets, applied live across workspaces and terminals.", p, func() {
		uikit.SettingRow(c, "Color mode", "Light or dark, or as your system is now.", nil, p, func() {
			appearancePicker(c, s.ThemeMode, p, changeTheme)
		})
	})

	uikit.SectionGroup(c, "Size and fonts", "", p, func() {
		uikit.SettingRow(c, "Terminal & editor font size", "Everything in terminals, code editors, and diff views.", nil, p, func() {
			dec, inc := uikit.Stepper(
				c,
				fmt.Sprintf("%d pt", s.FontSize),
				"Decrease font size",
				"Increase font size",
				s.FontSize > 10,
				s.FontSize < 24,
				p,
			)
			if dec {
				next := max(10, s.FontSize-1)
				if changeFontSize != nil {
					changeFontSize(next)
				}
				s.FontSize = next
			} else if inc {
				next := min(24, s.FontSize+1)
				if changeFontSize != nil {
					changeFontSize(next)
				}
				s.FontSize = next
			}
			if s.FontSize != 13 {
				if uikit.Button(c, "Reset", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
				}).Clicked() {
					if changeFontSize != nil {
						changeFontSize(13)
					}
					s.FontSize = 13
				}
			}
		})
	})
}

// appearancePicker mirrors Herdr's flat inline appearance selector (System / Light / Dark).
func appearancePicker(c *ui.Context, current theme.Mode, p theme.Palette, onChange func(theme.Mode)) {
	ui.Row(c).Padding(2).Gap(2).Radius(8).Border(1, p.Border).Background(p.BgPanel).AlignItems(ui.Center).Children(func() {
		for _, item := range []struct {
			mode  theme.Mode
			label string
		}{
			{theme.ModeSystem, "System"},
			{theme.ModeLight, "Light"},
			{theme.ModeDark, "Dark"},
		} {
			opt := item
			on := current == opt.mode
			b := ui.ButtonBase(c.Key("ap-" + opt.label)).Height(26).PaddingX(12).Radius(6).
				AlignItems(ui.Center).Justify(ui.Center).
				Label(opt.label).Selected(on).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
			fg := p.TextMuted
			if on {
				b.Background(p.BgElevated).Border(1, p.Border)
				fg = p.TextPrimary
			} else if b.Hovered() || b.Focused() {
				fg = p.TextPrimary
			}
			b.Children(func() {
				ui.Text(c, opt.label).FontSize(13).TextColor(fg).SingleLine()
			})
			if b.Clicked() && !on && onChange != nil {
				onChange(opt.mode)
			}
		}
	})
}

func remoteServersPage(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Share this Orca Server", "Access links contain private credentials. Share them only with people you trust.", p, func() {
		uikit.SettingRow(c, "Network address", "Choose Tailscale, LAN, automatic network address, or enter a custom address.", nil, p, func() {
			for _, option := range []struct{ value, label string }{{"", "Automatic"}, {"tailnet", "Tailscale"}, {"lan", "LAN"}, {"custom", "Custom"}} {
				opt := option
				if uikit.Button(c.Key("remote-reach-"+opt.label), opt.label, p, uikit.ButtonProps{
					Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: s.RemoteBusy || s.RemoteReach == opt.value,
				}).Clicked() {
					s.RemoteReach = opt.value
				}
			}
		})
		if s.RemoteReach == "custom" {
			ui.Row(c).FillWidth().Padding(12, 16).Children(func() {
				uikit.Input(c, &s.RemoteAddress, p, uikit.InputProps{Size: theme.SizeSM, Label: "Custom address", Placeholder: "Hostname or IP address", Grow: true})
			})
		}
		theme.HDivider(c, p.Border)
		uikit.SettingRow(c, "Runtime access link", "Anyone with this link can access this server. Rotating invalidates an unused link.", nil, p, func() {
			disabled := s.RemoteBusy || (s.RemoteReach == "custom" && strings.TrimSpace(s.RemoteAddress) == "")
			for _, item := range []struct {
				label  string
				rotate bool
			}{{"Copy link", false}, {"Rotate and copy", true}} {
				opt := item
				if uikit.Button(c.Key("remote-copy-"+opt.label), opt.label, p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: disabled}).Clicked() && !disabled && cb.OnCopyRemoteLink != nil {
					address := ""
					if s.RemoteReach == "custom" {
						address = strings.TrimSpace(s.RemoteAddress)
					}
					cb.OnCopyRemoteLink(address, s.RemoteReach, opt.rotate)
				}
			}
		})
	})
	uikit.SectionGroup(c, "Add Remote Orca Server", "Paste an access link from another Orca Server.", p, func() {
		ui.Row(c).FillWidth().Padding(12, 16).Gap(8).Children(func() {
			uikit.Input(c, &s.RemoteLinkDraft, p, uikit.InputProps{Size: theme.SizeSM, Label: "Remote access link", Placeholder: "orca://pair?code=…", Grow: true})
			link := strings.TrimSpace(s.RemoteLinkDraft)
			if uikit.Button(c, "Add server", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: s.RemoteBusy || link == ""}).Clicked() && link != "" && !s.RemoteBusy && cb.OnAddRemoteLink != nil {
				cb.OnAddRemoteLink(link)
				s.RemoteLinkDraft = ""
			}
		})
	})
	uikit.SectionGroup(c, "Saved Orca Servers", "", p, func() {
		if s.ActiveRemoteID != "" {
			uikit.SettingRow(c, "Remote server in use", "", nil, p, func() {
				if uikit.Button(c, "Return to Local Host", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Clicked() && cb.OnSwitchRemote != nil {
					cb.OnSwitchRemote("")
				}
			})
		}
		if len(s.SavedRemotes) == 0 {
			uikit.SettingRow(c, "No saved servers", "Add an access link to connect to another server.", nil, p, nil)
		}
		for _, rem := range s.SavedRemotes {
			r := rem
			title, detail := r.Name, r.Host
			if title == "" {
				title, detail = detail, ""
			}
			if r.Unavailable != "" {
				detail = r.Unavailable
			}
			uikit.SettingRow(c, title, detail, nil, p, func() {
				switch {
				case r.Unavailable != "":
					uikit.StatusBadge(c, "Unavailable", uikit.ToneDanger, p)
				case r.ID == s.ActiveRemoteID:
					uikit.StatusBadge(c, "Connected", uikit.ToneSuccess, p)
				default:
					if uikit.Button(c.Key("remote-connect-"+r.ID), "Connect", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Clicked() && cb.OnSwitchRemote != nil {
						cb.OnSwitchRemote(r.ID)
					}
				}
			})
		}
	})
}

func machinesPage(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	if len(s.SavedRemotes) > 0 || s.ActiveRemoteID != "" {
		uikit.SectionGroup(c, "Saved Orca Servers", "", p, func() {
			if s.ActiveRemoteID != "" {
				uikit.SettingRow(c, "Remote server in use", "", nil, p, func() {
					if uikit.Button(c, "Return to Local Host", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault,
						Size:    theme.SizeSM,
					}).Clicked() && cb.OnSwitchRemote != nil {
						cb.OnSwitchRemote("")
					}
				})
			}
			for i, rem := range s.SavedRemotes {
				if i > 0 || s.ActiveRemoteID != "" {
					theme.HDivider(c, p.Border)
				}
				rItem := rem
				title, detail := rItem.Name, rItem.Host
				if title == "" {
					title, detail = detail, ""
				}
				if rItem.Unavailable != "" {
					detail = rItem.Unavailable
				}
				uikit.SettingRow(c, title, detail, nil, p, func() {
					switch {
					case rItem.Unavailable != "":
						uikit.StatusBadge(c, "Unavailable", uikit.ToneDanger, p)
					case rItem.ID == s.ActiveRemoteID:
						uikit.StatusBadge(c, "Connected", uikit.ToneSuccess, p)
					default:
						if uikit.Button(c.Key("connect-rem-"+rItem.ID), "Connect", p, uikit.ButtonProps{
							Variant: uikit.BtnDefault,
							Size:    theme.SizeSM,
						}).Clicked() && cb.OnSwitchRemote != nil {
							cb.OnSwitchRemote(rItem.ID)
						}
					}
				})
			}
		})
	}

	uikit.SectionGroup(c, "SSH Machines", "Your computers reached over SSH. Their terminals keep running when you disconnect.", p, func() {
		if len(s.SSHTargets) == 0 {
			uikit.SettingRow(c, "No SSH machines", "Add a host below to connect over SSH.", nil, p, nil)
		}
		for i, target := range s.SSHTargets {
			if i > 0 {
				theme.HDivider(c, p.Border)
			}
			tgt := target
			label := tgt.Label
			if label == "" {
				label = tgt.Host
			}
			uikit.SettingRow(c, label, tgt.Username+"@"+tgt.Host, nil, p, func() {
				if tgt.Connected {
					uikit.StatusBadge(c, "Connected", uikit.ToneSuccess, p)
				}
				if uikit.Button(c.Key("ssh-conn-"+tgt.ID), "Connect", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
				}).Clicked() && cb.OnConnectSSH != nil {
					cb.OnConnectSSH(tgt.ID)
				}
				if uikit.Button(c.Key("ssh-rm-"+tgt.ID), "Remove", p, uikit.ButtonProps{
					Variant: uikit.BtnDanger,
					Size:    theme.SizeSM,
				}).Clicked() && cb.OnRemoveSSH != nil {
					cb.OnRemoveSSH(tgt.ID)
				}
			})
		}
		theme.HDivider(c, p.Border)
		ui.Row(c).FillWidth().MinHeight(52).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
			uikit.Input(c, &s.NewSSHLabel, p, uikit.InputProps{
				Size:        theme.SizeSM,
				Label:       "SSH label",
				Placeholder: "Label",
				Width:       96,
			})
			uikit.Input(c, &s.NewSSHHost, p, uikit.InputProps{
				Size:        theme.SizeSM,
				Label:       "SSH hostname",
				Placeholder: "Hostname",
				Grow:        true,
			})
			uikit.Input(c, &s.NewSSHUser, p, uikit.InputProps{
				Size:        theme.SizeSM,
				Label:       "SSH user",
				Placeholder: "User",
				Width:       84,
			})
			host := strings.TrimSpace(s.NewSSHHost)
			if uikit.Button(c, "Add", p, uikit.ButtonProps{
				Variant:  uikit.BtnPrimary,
				Size:     theme.SizeSM,
				Icon:     icons.Plus,
				Disabled: host == "",
			}).Clicked() && host != "" && cb.OnAddSSH != nil {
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
		uikit.SectionGroup(c, "WSL Distros", "", p, func() {
			for i, distro := range s.WSLDistros {
				if i > 0 {
					theme.HDivider(c, p.Border)
				}
				d := distro
				uikit.SettingRow(c, d.Name, "", nil, p, func() {
					uikit.StatusBadge(c, "WSL", uikit.ToneNeutral, p)
				})
			}
		})
	}
}

func keyboardPage(c *ui.Context, p theme.Palette) {
	uikit.SectionGroup(c, "Shortcuts", "", p, func() {
		shortcuts := []struct {
			title string
			keys  []string
		}{
			{"Command Palette", []string{"mod+k", "mod+shift+p"}},
			{"Open Project Folder", []string{"mod+o"}},
			{"Quick Open File", []string{"mod+p"}},
			{"Search in Workspace (ripgrep)", []string{"mod+shift+f"}},
			{"New Terminal Tab", []string{"mod+t"}},
			{"Close Active Tab", []string{"mod+w"}},
			{"Split Pane Right / Down", []string{"mod+d", "mod+shift+d"}},
			{"Toggle Pane Zoom", []string{"mod+shift+enter"}},
			{"Toggle Sidebar", []string{"mod+b", "mod+backslash"}},
			{"Find in Terminal", []string{"mod+f"}},
			{"Save Active File (conflict-safe)", []string{"mod+s"}},
			{"Open Settings", []string{"mod+comma"}},
		}
		for i, sc := range shortcuts {
			if i > 0 {
				theme.HDivider(c, p.Border)
			}
			item := sc
			uikit.SettingRow(c, item.title, "", nil, p, func() {
				for j, k := range item.keys {
					if j > 0 {
						ui.Text(c, "/").FontSize(theme.FontXS).TextColor(p.TextMuted).PaddingX(2)
					}
					uikit.Hotkey(c.Key(fmt.Sprintf("%d-%d", i, j)), k, false, p)
				}
			})
		}
	})
}

func runtimePage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Orcad Runtime", "", p, func() {
		mode := "Attached to an existing Orca runtime"
		if rt.Owned {
			mode = "Supervised by GOrca without Electron"
		}
		uikit.SettingRow(c, "Connection", mode, nil, p, func() {
			if rt.Connected {
				uikit.StatusBadge(c, "Connected", uikit.ToneSuccess, p)
			} else {
				uikit.StatusBadge(c, "Disconnected", uikit.ToneNeutral, p)
			}
		})
		if rt.PID > 0 || rt.BindHost != "" {
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Process", fmt.Sprintf("PID %d · %s (%s)", rt.PID, rt.BindHost, rt.BindMode), nil, p, nil)
		}
		if rt.UserDataDir != "" {
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Profile", rt.UserDataDir, nil, p, nil)
		}
		if !rt.Connected && rt.LastError != "" {
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Connection error", rt.LastError, nil, p, nil)
		}
	})

	tailnetSettings(c, s, rt, p, cb)
	if s.ActiveRemoteID != "" || rt.BindMode == "paired" {
		return
	}

	uikit.SectionGroup(c, "Host Network Bind Policy", "", p, func() {
		for i, opt := range []struct {
			mode          orcad.BindMode
			title, detail string
		}{
			{orcad.BindModeAuto, "Automatic", "Use the host's Tailscale if available; otherwise listen on loopback."},
			{orcad.BindModeLoopback, "Loopback", "Listen on this device only (127.0.0.1)."},
			{orcad.BindModeLAN, "LAN", "Listen on all network interfaces (0.0.0.0)."},
		} {
			if i > 0 {
				theme.HDivider(c, p.Border)
			}
			item := opt
			uikit.SettingRow(c, item.title, item.detail, nil, p, func() {
				label := "Use " + item.title
				if string(item.mode) == rt.BindMode {
					uikit.StatusBadge(c, "Current", uikit.ToneAccent, p)
					label = "Restart"
				}
				if uikit.Button(c.Key("bind-"+string(item.mode)), label, p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
				}).Clicked() && cb.OnChangeBindMode != nil {
					cb.OnChangeBindMode(item.mode)
				}
			})
		}
	})
}

func runtimeHelpersPage(c *ui.Context, s *State, p theme.Palette, run func(string)) {
	st := s.Helpers
	disabled := !st.Managed || st.Busy || run == nil
	uikit.SectionGroup(c, "Local components", "", p, func() {
		uikit.SettingRow(c, "Orcad", "The local runtime and command-line tools ship with GOrca.", nil, p, func() {
			uikit.StatusBadge(c, "Built in", uikit.ToneNeutral, p)
		})
		theme.HDivider(c, p.Border)
		uikit.SettingRow(c, "Downloadable helpers", "The PTY host, sidecar, and mobile web client are installed together as a compatible set.", nil, p, nil)
	})

	uikit.SectionGroup(c, "Helper updates", "", p, func() {
		installed := st.Installed
		if installed == "" {
			installed = "Not installed"
		}
		available := st.Available
		if available == "" {
			available = "Not checked"
		}
		uikit.SettingRow(c, "Installed version", installed, nil, p, nil)
		theme.HDivider(c, p.Border)
		uikit.SettingRow(c, "Latest available release", available, nil, p, func() {
			if st.Installed != "" && st.Available != "" {
				if st.Available != st.Installed {
					uikit.StatusBadge(c, "Update available", uikit.ToneAccent, p)
				} else {
					uikit.StatusBadge(c, "Up to date", uikit.ToneSuccess, p)
				}
			}
		})
		theme.HDivider(c, p.Border)
		detail := ""
		if !st.Managed || run == nil {
			detail = "This app does not manage helper downloads in the current configuration."
		} else if st.Busy {
			detail = "Working on runtime helpers…"
		}
		uikit.SettingRow(c, "Manage helpers", detail, nil, p, func() {
			if uikit.Button(c, "Check for updates", p, uikit.ButtonProps{
				Variant:  uikit.BtnDefault,
				Size:     theme.SizeSM,
				Disabled: disabled,
			}).Clicked() && !disabled {
				run("check")
			}
			label := "Install"
			if st.Installed != "" {
				label = "Repair"
				if st.Available != "" && st.Available != st.Installed {
					label = "Update"
				}
			}
			if uikit.Button(c, label, p, uikit.ButtonProps{
				Variant:  uikit.BtnPrimary,
				Size:     theme.SizeSM,
				Loading:  st.Busy,
				Disabled: disabled,
			}).Clicked() && !disabled {
				run("install")
			}
		})
		if st.RestartRequired {
			theme.HDivider(c, p.Border)
			rDetail := "Restart Orcad to apply downloads. A busy terminal host keeps its previous version until it can retire."
			if !s.CanRestartHelpers {
				rDetail = "Restart local Orcad manually to use the newly installed helpers."
			} else if s.ActiveRemoteID != "" {
				rDetail = "Switch to Local Host before restarting Orcad."
			}
			rDisabled := disabled || !s.CanRestartHelpers || s.ActiveRemoteID != ""
			uikit.SettingRow(c, "Changes pending", rDetail, nil, p, func() {
				if uikit.Button(c, "Apply via Restart Orcad", p, uikit.ButtonProps{
					Variant:  uikit.BtnDefault,
					Size:     theme.SizeSM,
					Disabled: rDisabled,
				}).Clicked() && !rDisabled {
					run("restart")
				}
			})
		}
		if st.Error != "" {
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Helper error", st.Error, nil, p, func() {
				uikit.StatusBadge(c, "Error", uikit.ToneDanger, p)
			})
		}
	})
}

func tailnetSettings(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Embedded Tailscale", "", p, func() {
		if s.ActiveRemoteID != "" {
			uikit.SettingRow(c, "Local runtime only", "Switch to Local Host to manage its Tailscale node.", nil, p, nil)
			return
		}
		st := s.Tailnet
		if st == nil {
			uikit.SettingRow(c, "Private network", "Connect to the local GOrca Orcad runtime to manage Tailscale.", nil, p, nil)
			return
		}
		stateLabel, detail := "Tailscale is off", "The Orcad node is disconnected. Disabling it keeps the saved login."
		tone := uikit.ToneNeutral
		switch st.State {
		case "running":
			stateLabel, detail = "Connected to Tailscale", "This Orcad profile has its own tailnet node."
			tone = uikit.ToneSuccess
		case "starting":
			stateLabel, detail = "Connecting to Tailscale", "Starting the Orcad node."
			tone = uikit.ToneInfo
		case "needs-login":
			stateLabel, detail = "Sign-in required", "Authorize the Orcad node in your browser."
			tone = uikit.ToneWarning
		case "needs-approval":
			stateLabel, detail = "Approval required", "Approve this device in the Tailscale admin console."
			tone = uikit.ToneWarning
		case "error", "stopped":
			stateLabel, detail = "Not connected", "Disable and re-enable the Orcad node to retry."
			tone = uikit.ToneWarning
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
		uikit.SettingRow(c, stateLabel, detail, nil, p, func() {
			switch {
			case st.LoginURL != "":
				if uikit.Button(c, "Open sign-in", p, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Size:     theme.SizeSM,
					Icon:     icons.ExternalLink,
					Disabled: disabled,
				}).Clicked() && !disabled && cb.OnTailnetLogin != nil {
					cb.OnTailnetLogin(st.LoginURL)
				}
			case canSignOut:
				if uikit.Button(c, "Sign out…", p, uikit.ButtonProps{
					Variant:  uikit.BtnDefault,
					Size:     theme.SizeSM,
					Disabled: disabled,
				}).Clicked() && !disabled {
					s.ConfirmTailnetSignOut = true
				}
			}
		})
		if s.ConfirmTailnetSignOut && canSignOut {
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Sign out the Orcad node?", "This disconnects its tailnet sessions. You will need to sign in again.", nil, p, func() {
				if uikit.Button(c, "Cancel", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
				}).Clicked() {
					s.ConfirmTailnetSignOut = false
				}
				if uikit.Button(c, "Confirm sign-out", p, uikit.ButtonProps{
					Variant:  uikit.BtnDanger,
					Size:     theme.SizeSM,
					Disabled: disabled,
				}).Clicked() && !disabled && cb.OnTailnetSignOut != nil {
					s.ConfirmTailnetSignOut = false
					cb.OnTailnetSignOut()
				}
			})
		}
		theme.HDivider(c, p.Border)
		serveState := "Not enabled"
		if st.Endpoint != "" {
			serveState = "Serving"
		} else if st.Enabled {
			serveState = "Not serving"
		}
		uikit.SettingRow(c, "Serve over Tailscale", "Enable the embedded node for incoming pairing and outgoing tailnet connections.", nil, p, func() {
			uikit.StatusBadge(c, serveState, tone, p)
			if st.Enabled {
				if uikit.Button(c, "Disable", p, uikit.ButtonProps{
					Variant:  uikit.BtnDefault,
					Size:     theme.SizeSM,
					Disabled: disabled,
				}).Clicked() && !disabled && cb.OnSetTailnet != nil {
					cb.OnSetTailnet(false)
				}
			} else if uikit.Button(c, "Enable", p, uikit.ButtonProps{
				Variant:  uikit.BtnPrimary,
				Size:     theme.SizeSM,
				Disabled: disabled,
			}).Clicked() && !disabled && cb.OnSetTailnet != nil {
				cb.OnSetTailnet(true)
			}
		})
		theme.HDivider(c, p.Border)
		uikit.SettingRow(c, "Limit access to your Tailscale account", "Requires the same Tailscale account and Orca pairing. Changing this restarts the node.", nil, p, func() {
			on := st.AccountOnly
			if uikit.Switch(c, &on, p, uikit.SwitchProps{
				Label:     "Limit access to your Tailscale account",
				ShowState: true,
				Disabled:  disabled,
			}) && cb.OnConfigureTailnet != nil {
				cb.OnConfigureTailnet(orcarpc.TailnetSettingsPatch{AccountOnly: &on})
			}
		})
		if st.Endpoint != "" {
			theme.HDivider(c, p.Border)
			epDetail := st.Endpoint
			if st.DNSName != "" {
				epDetail += " · " + st.DNSName
			}
			uikit.SettingRow(c, "Tailnet endpoint", epDetail, nil, p, func() {
				if uikit.Button(c, "Copy desktop pairing link", p, uikit.ButtonProps{
					Variant:  uikit.BtnDefault,
					Size:     theme.SizeSM,
					Icon:     icons.Copy,
					Disabled: disabled,
				}).Clicked() && !disabled && cb.OnCopyTailnetLink != nil {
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
				theme.HDivider(c, p.Border)
				uikit.SettingRow(c, row[0], row[1], nil, p, nil)
			}
		}
		if st.PreferredHostname != "" {
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Preferred Hostname", st.PreferredHostname, nil, p, func() {
				if !s.EditingTailnetHostname && uikit.Button(c, "Edit", p, uikit.ButtonProps{
					Variant:  uikit.BtnDefault,
					Size:     theme.SizeSM,
					Disabled: disabled,
				}).Clicked() && !disabled {
					s.TailnetHostnameDraft = st.PreferredHostname
					s.EditingTailnetHostname = true
				}
			})
			if s.EditingTailnetHostname {
				theme.HDivider(c, p.Border)
				uikit.SettingRow(c, "Change hostname", "Saving restarts an enabled node and disconnects its sessions.", nil, p, func() {
					uikit.Input(c, &s.TailnetHostnameDraft, p, uikit.InputProps{
						Size:     theme.SizeSM,
						Label:    "Tailscale hostname",
						Width:    160,
						Disabled: disabled,
					})
					if uikit.Button(c, "Cancel edit", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault,
						Size:    theme.SizeSM,
					}).Clicked() {
						s.EditingTailnetHostname = false
					}
					draft := strings.TrimSpace(s.TailnetHostnameDraft)
					canSave := !disabled && draft != "" && draft != st.PreferredHostname
					if uikit.Button(c, "Save hostname", p, uikit.ButtonProps{
						Variant:  uikit.BtnPrimary,
						Size:     theme.SizeSM,
						Disabled: !canSave,
					}).Clicked() && canSave && cb.OnConfigureTailnet != nil {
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

func agentHooksPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	if s.ActiveRemoteID != "" {
		uikit.SectionGroup(c, "Managed Agent Hooks", "", p, func() {
			uikit.SettingRow(c, "Local host only", "Agent hook setup applies to this device's local GOrca runtime. Switch back from the remote server to configure local CLI hooks.", nil, p, nil)
		})
		return
	}

	st := s.AgentHooks
	enabled := st != nil && st.Enabled
	busy := s.AgentHooksBusy || !rt.Connected

	uikit.SectionGroup(c, "Managed Agent Hooks", "", p, func() {
		summary := "Install additive hooks and extensions for Codex, Claude Code, Pi, and Oh My Pi without modifying existing user or Orca entries."
		if enabled && st != nil && !st.ReceiverActive {
			summary = "Local hook receiver is offline; terminal sessions continue normally with native fallback."
		}
		uikit.SettingRow(c, "Terminal Status & Conversation Titles", summary, nil, p, func() {
			if enabled {
				uikit.StatusBadge(c, "Enabled", uikit.ToneSuccess, p)
				if uikit.Button(c, "Repair", p, uikit.ButtonProps{
					Variant:  uikit.BtnDefault,
					Size:     theme.SizeSM,
					Disabled: busy,
				}).Clicked() && !busy && cb.OnToggleHooks != nil {
					cb.OnToggleHooks(true)
				}
				if uikit.Button(c, "Disable", p, uikit.ButtonProps{
					Variant:  uikit.BtnDefault,
					Size:     theme.SizeSM,
					Disabled: busy,
				}).Clicked() && !busy && cb.OnToggleHooks != nil {
					cb.OnToggleHooks(false)
				}
			} else {
				uikit.StatusBadge(c, "Off", uikit.ToneNeutral, p)
				if uikit.Button(c, "Enable", p, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Size:     theme.SizeSM,
					Disabled: busy,
				}).Clicked() && !busy && cb.OnToggleHooks != nil {
					cb.OnToggleHooks(true)
				}
			}
		})
		if st != nil && strings.TrimSpace(st.Notice) != "" {
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Session notice", st.Notice, nil, p, func() {
				if st.ReopenRequired {
					uikit.StatusBadge(c, "Reopen existing tabs", uikit.ToneWarning, p)
				}
			})
		}
	})

	uikit.SectionGroup(c, "Supported Agent CLIs", "", p, func() {
		if st == nil || len(st.Providers) == 0 {
			msg := "Connect to the local runtime to inspect installed agent CLIs."
			if rt.Connected {
				msg = "Inspecting local agent CLIs…"
			}
			uikit.SettingRow(c, "Agent status unavailable", msg, nil, p, func() {
				if uikit.Button(c, "Refresh", p, uikit.ButtonProps{
					Variant:  uikit.BtnDefault,
					Size:     theme.SizeSM,
					Icon:     icons.Refresh,
					Disabled: busy,
				}).Clicked() && !busy && cb.OnRefreshHooks != nil {
					cb.OnRefreshHooks()
				}
			})
			return
		}
		for i, prov := range st.Providers {
			if i > 0 {
				theme.HDivider(c, p.Border)
			}
			pr := prov
			var detailParts []string
			if pr.Version != "" {
				detailParts = append(detailParts, "v"+pr.Version)
			}
			if pr.Detail != "" {
				detailParts = append(detailParts, pr.Detail)
			} else if pr.ConfigPath != "" && enabled && pr.State == "ready" {
				detailParts = append(detailParts, pr.ConfigPath)
			}
			detail := strings.Join(detailParts, " · ")

			ui.Row(c).FillWidth().MinHeight(52).Padding(12, 16).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						icons.RenderAgent(c, pr.Provider, 15, p.TextSecondary)
						ui.Text(c, pr.DisplayName).FontSize(13.5).TextColor(p.TextPrimary)
					})
					if detail != "" {
						ui.Text(c, detail).FontSize(12).TextColor(p.TextMuted).Wrap()
					}
				})
				ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
					label, tone := providerBadgeTone(pr.State)
					uikit.StatusBadge(c, label, tone, p)
				})
			})
		}
		theme.HDivider(c, p.Border)
		uikit.SettingRow(c, "Re-check CLI & approval status", "Re-scan PATH and provider configuration files.", nil, p, func() {
			if uikit.Button(c, "Refresh", p, uikit.ButtonProps{
				Variant:  uikit.BtnDefault,
				Size:     theme.SizeSM,
				Icon:     icons.Refresh,
				Disabled: busy,
			}).Clicked() && !busy && cb.OnRefreshHooks != nil {
				cb.OnRefreshHooks()
			}
		})
	})
}

func providerBadgeTone(stateName string) (string, uikit.Tone) {
	switch stateName {
	case "ready":
		return "Ready", uikit.ToneSuccess
	case "approval_required":
		return "Approval required", uikit.ToneWarning
	case "not_installed":
		return "Not installed", uikit.ToneNeutral
	case "unsupported":
		return "Unsupported", uikit.ToneDanger
	case "error":
		return "Needs attention", uikit.ToneDanger
	default:
		return "Off", uikit.ToneNeutral
	}
}
