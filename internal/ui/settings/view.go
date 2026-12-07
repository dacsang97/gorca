package settings

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/macosperm"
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
	TabUpdates
)

type HelperStatus struct {
	Installed, Available, Error    string
	Busy, RestartRequired, Managed bool
}

type State struct {
	ActiveTab         Tab
	search            string
	ThemeMode         theme.Mode
	FontSize          int
	SSHTargets        []orcarpc.SSHTarget
	WSLDistros        []orcarpc.WSLDistro
	SavedRemotes      []orcarpc.SavedRemoteSummary
	ActiveRemoteID    string
	RemoteLinkDraft   string
	focusMachineInput bool
	RemoteAddress     string
	RemoteReach       string
	RemoteBusy        bool
	RemoteLinkCopied  bool
	RemoteShareError  string
	HostTailscaleIP   string
	HostLANIP         string
	SwitchingMachine  bool
	SwitchTargetID    string

	addMachineOpen         bool
	addMachineSSH          bool
	removeSSHID            string
	removeSSHName          string
	removeRemoteID         string
	removeRemoteName       string
	shareMachineOpen       bool
	advancedRuntimeNetwork bool
	runtimeDetailsOpen     bool
	InboundDevices         []orcarpc.SanitizedPairedDevice
	InboundBusy            bool
	InboundError           string
	revokeInboundID        string
	revokeInboundName      string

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

	MacPermissions     macosperm.Status
	MacPermissionsBusy bool

	NewSSHLabel string
	NewSSHHost  string
	NewSSHUser  string
}

func NewState() *State {
	return &State{
		ThemeMode: theme.ModeDark,
		FontSize:  theme.DefaultCodeFontSize,
	}
}

type Callbacks struct {
	OnChangeTheme             func(mode theme.Mode)
	OnChangeFontSize          func(size int)
	OnAddSSH                  func(target orcarpc.SSHTarget)
	OnRemoveSSH               func(id string)
	OnRetryMachine            func(id string)
	MachineProbeStatus        func(id string) string
	OnInboundAccess           func(revokeID string)
	OnAddRemoteLink           func(link string)
	OnRemoveRemote            func(id string)
	SharedRemoteCatalog       bool
	OnCopyRemoteLink          func(address, reach string, rotate bool)
	OnOpenMobilePairing       func()
	OnChangeBindMode          func(mode orcad.BindMode)
	OnDismissSafeStg          func()
	Profiles                  []orcarpc.ProfileSummaryItem
	ActiveProfileID           string
	OnSwitchProfile           func(id string)
	OnImportProfile           func()
	OnToggleHooks             func(enabled bool)
	OnRefreshHooks            func()
	OnSetTailnet              func(enabled bool)
	OnTailnetLogin            func(url string)
	OnTailnetSignOut          func()
	OnConfigureTailnet        func(orcarpc.TailnetSettingsPatch)
	OnHelperAction            func(action string)
	OnCheckAppUpdates         func()
	OnOpenMacPermissionsGuide func()
	OnRefreshMacPermissions   func()
	OnCopyMacPermPath         func(path string)
	OnRevealMacPermPath       func(path string)
}

func profilesPage(c *ui.Context, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Available profiles", "Each profile keeps its own workspaces, session tabs, and credentials.", p, func() {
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
	})
	if cb.OnImportProfile != nil {
		uikit.SectionGroup(c.Key("profile-import"), "Migration", "", p, func() {
			uikit.SettingRow(c, "Import from Orca", "Copy Orca's projects again, or move its Mobile and Remote Server pairings to GOrca.", nil, p, func() {
				if uikit.Button(c, "Import…", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
					cb.OnImportProfile()
				}
			})
		})
	}
}

func appearancePage(c *ui.Context, s *State, p theme.Palette, changeTheme func(theme.Mode), changeFontSize func(int)) {
	uikit.SectionGroup(c, "Theme", "", p, func() {
		uikit.SettingRow(c, "Color mode", "Apply a theme now or follow your system.", nil, p, func() {
			appearancePicker(c, s.ThemeMode, p, changeTheme)
		})
	})

	uikit.SectionGroup(c, "Typography", "", p, func() {
		uikit.SettingRow(c, "Terminal & editor font size", "Also applies to diff views.", nil, p, func() {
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
			if s.FontSize != theme.DefaultCodeFontSize {
				if uikit.Button(c, "Reset", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
				}).Clicked() {
					if changeFontSize != nil {
						changeFontSize(theme.DefaultCodeFontSize)
					}
					s.FontSize = theme.DefaultCodeFontSize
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

func shareRoutePreview(s *State) (detail, badge string, tone uikit.Tone) {
	embHost := ""
	if s.Tailnet != nil && s.Tailnet.Enabled && s.Tailnet.Endpoint != "" {
		if u, err := url.Parse(s.Tailnet.Endpoint); err == nil && u.Host != "" {
			embHost = u.Host
		} else {
			embHost = s.Tailnet.Endpoint
		}
		if s.Tailnet.DNSName != "" {
			embHost = s.Tailnet.DNSName
		}
	}
	hostTS := strings.TrimSpace(s.HostTailscaleIP)
	hostLAN := strings.TrimSpace(s.HostLANIP)

	switch s.RemoteReach {
	case "tailnet":
		if embHost != "" {
			return "Embedded Tailscale · " + embHost, "Ready", uikit.ToneSuccess
		}
		if hostTS != "" {
			return "Host Tailscale · " + hostTS, "Ready", uikit.ToneSuccess
		}
		return "Uses host Tailscale or Embedded Tailscale on this computer.", "", uikit.ToneNeutral
	case "lan":
		if hostLAN != "" {
			return "Local Wi-Fi / Ethernet · " + hostLAN, "Ready", uikit.ToneInfo
		}
		return "Uses this computer's private Wi-Fi or Ethernet IPv4 address.", "", uikit.ToneNeutral
	case "custom":
		if addr := strings.TrimSpace(s.RemoteAddress); addr != "" {
			return "Custom endpoint · " + addr, "", uikit.ToneNeutral
		}
		return "Enter a reachable hostname, MagicDNS name, or IPv4 address below.", "", uikit.ToneNeutral
	default:
		if embHost != "" {
			return "Embedded Tailscale · " + embHost, "Tailscale", uikit.ToneSuccess
		}
		if hostTS != "" {
			return "Tailscale Direct · " + hostTS, "Tailscale", uikit.ToneSuccess
		}
		if hostLAN != "" {
			return "Local network · " + hostLAN, "LAN", uikit.ToneInfo
		}
		return "Prefers Tailscale when connected, otherwise local network.", "", uikit.ToneNeutral
	}
}

func shareLocalRuntime(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Share this computer", "", p, func() {
		routeDetail, routeBadge, routeTone := shareRoutePreview(s)
		uikit.SettingRow(c, "Network address", routeDetail, icons.Globe, p, func() {
			if routeBadge != "" {
				uikit.Tag(c, routeBadge, p, uikit.TagProps{Tone: routeTone, Tabular: true})
			}
			options := [...]struct{ value, label string }{{"", "Automatic"}, {"tailnet", "Tailscale"}, {"lan", "LAN"}, {"custom", "Custom"}}
			label := options[0].label
			for _, option := range options {
				if option.value == s.RemoteReach {
					label = option.label
					break
				}
			}
			uikit.Button(c, label, p, uikit.ButtonProps{
				Size: theme.SizeSM, Label: "Network address: " + label, TrailingIcon: icons.ChevronDown, Disabled: s.RemoteBusy,
			}).PopoverMenuButton(func(m *ui.Menu) {
				for _, option := range options {
					if m.Item(option.label).Checked(s.RemoteReach == option.value).Chosen() {
						s.RemoteReach = option.value
						s.RemoteLinkCopied = false
						s.RemoteShareError = ""
					}
				}
			})
		})
		if s.RemoteReach == "custom" {
			ui.Column(c).FillWidth().Padding(4, 16, 14, 16).Children(func() {
				trimmed := strings.TrimSpace(s.RemoteAddress)
				errMsg := ""
				if strings.ContainsAny(trimmed, " \t/") {
					errMsg = "Enter a bare hostname or IP address without protocol or spaces."
				}
				uikit.Field(c, "Hostname or IP address", "Example: mac-studio.tailnet.ts.net or 100.99.209.25", errMsg, p, func() {
					in := uikit.Input(c, &s.RemoteAddress, p, uikit.InputProps{
						Size:        theme.SizeMD,
						Label:       "Custom address",
						Placeholder: "mac-studio.tailnet.ts.net",
						Clearable:   true,
						Invalid:     errMsg != "",
					})
					if in.Changed() {
						s.RemoteLinkCopied = false
						s.RemoteShareError = ""
					}
				})
			})
		}

		embeddedServing := s.Tailnet != nil && s.Tailnet.Enabled && s.Tailnet.Endpoint != ""
		showLoopbackWarn := rt.BindMode == string(orcad.BindModeLoopback) && !embeddedServing && s.RemoteReach != "custom"
		if showLoopbackWarn || s.RemoteShareError != "" {
			ui.Column(c).FillWidth().Padding(4, 16, 14, 16).Gap(theme.Space2).Children(func() {
				if showLoopbackWarn {
					uikit.Alert(c, "Host Network Bind Policy is set to Loopback (127.0.0.1)", p, uikit.AlertProps{
						Tone:        uikit.ToneWarning,
						Description: "Other machines cannot reach loopback. Switch to Automatic to listen on Tailscale and local interfaces.",
						Actions: func() {
							if cb.OnChangeBindMode != nil {
								if uikit.Button(c, "Switch to Automatic", p, uikit.ButtonProps{
									Variant: uikit.BtnDefault,
									Size:    theme.SizeSM,
								}).Clicked() {
									cb.OnChangeBindMode(orcad.BindModeAuto)
								}
							}
						},
					})
				}
				if s.RemoteShareError != "" {
					uikit.Alert(c, "Could not create access link", p, uikit.AlertProps{
						Tone:        uikit.ToneDanger,
						Description: s.RemoteShareError,
						OnDismiss: func() {
							s.RemoteShareError = ""
						},
					})
				}
			})
		}

		theme.HDivider(c, p.BorderSubtle)
		trimmedCustom := strings.TrimSpace(s.RemoteAddress)
		customInvalid := s.RemoteReach == "custom" && (trimmedCustom == "" || strings.ContainsAny(trimmedCustom, " \t/"))
		disabled := s.RemoteBusy || customInvalid
		uikit.SettingRow(c, "Access link", "Paste into Add machine on the other computer.", nil, p, func() {
			if s.RemoteLinkCopied && !s.RemoteBusy {
				uikit.Tag(c, "Copied", p, uikit.TagProps{Tone: uikit.ToneSuccess, Icon: icons.Check})
			}
			if uikit.Button(c.Key("remote-copy-rotate"), "Rotate and copy", p, uikit.ButtonProps{
				Variant:  uikit.BtnDefault,
				Size:     theme.SizeSM,
				Icon:     icons.Refresh,
				Disabled: disabled,
				Tooltip:  "Invalidate previous unused link and copy a fresh one",
			}).Clicked() && !disabled && cb.OnCopyRemoteLink != nil {
				address := ""
				if s.RemoteReach == "custom" {
					address = trimmedCustom
				}
				s.RemoteShareError = ""
				cb.OnCopyRemoteLink(address, s.RemoteReach, true)
			}
			copyIcon := icons.Copy
			if s.RemoteLinkCopied && !s.RemoteBusy {
				copyIcon = icons.Check
			}
			if uikit.Button(c.Key("remote-copy-primary"), "Copy link", p, uikit.ButtonProps{
				Variant:  uikit.BtnPrimary,
				Size:     theme.SizeSM,
				Icon:     copyIcon,
				Loading:  s.RemoteBusy,
				Disabled: disabled,
			}).Clicked() && !disabled && cb.OnCopyRemoteLink != nil {
				address := ""
				if s.RemoteReach == "custom" {
					address = trimmedCustom
				}
				s.RemoteShareError = ""
				cb.OnCopyRemoteLink(address, s.RemoteReach, false)
			}
		})
	})
}

func keyboardPage(c *ui.Context, p theme.Palette) {
	type shortcut struct {
		title string
		keys  []string
	}
	for _, group := range []struct {
		title string
		items []shortcut
	}{
		{"App", []shortcut{
			{"Command palette", []string{"mod+k", "mod+shift+p"}},
			{"Open Settings", []string{"mod+comma"}},
		}},
		{"Workspace & files", []shortcut{
			{"Open project folder", []string{"mod+o"}},
			{"Quick open file", []string{"mod+p"}},
			{"Search in workspace", []string{"mod+shift+f"}},
			{"Save active file", []string{"mod+s"}},
			{"Toggle sidebar", []string{"mod+b", "mod+backslash"}},
		}},
		{"Terminal & panes", []shortcut{
			{"New terminal tab", []string{"mod+t"}},
			{"Close active tab", []string{"mod+w"}},
			{"Split pane right / down", []string{"mod+d", "mod+shift+d"}},
			{"Toggle pane zoom", []string{"mod+shift+enter"}},
			{"Find in terminal", []string{"mod+f"}},
		}},
	} {
		uikit.SectionGroup(c.Key(group.title), group.title, "", p, func() {
			for i, item := range group.items {
				if i > 0 {
					theme.HDivider(c, p.BorderSubtle)
				}
				uikit.SettingRow(c.Key(item.title), item.title, "", nil, p, func() {
					for j, key := range item.keys {
						if j > 0 {
							ui.Text(c, "or").FontSize(theme.FontXS).TextColor(p.TextSecondary)
						}
						uikit.Hotkey(c.Key(fmt.Sprint(j)), key, false, p)
					}
				})
			}
		})
	}
}

func runtimePage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Connection status", "", p, func() {
		mode := "Existing Orca runtime on this computer"
		switch {
		case s.ActiveRemoteID != "" || rt.BindMode == "paired":
			mode = "Remote Orca runtime"
		case rt.Owned:
			mode = "Local runtime managed by GOrca"
		}
		uikit.SettingRow(c, "Connection", mode, nil, p, func() {
			if rt.Connected {
				uikit.StatusBadge(c, "Connected", uikit.ToneSuccess, p)
			} else {
				uikit.StatusBadge(c, "Disconnected", uikit.ToneNeutral, p)
			}
			if rt.PID > 0 || rt.BindHost != "" || rt.UserDataDir != "" {
				if uikit.Button(c, "Details", p, uikit.ButtonProps{
					Size: theme.SizeSM, Active: s.runtimeDetailsOpen,
				}).Clicked() {
					s.runtimeDetailsOpen = !s.runtimeDetailsOpen
					c.Invalidate()
				}
			}
		})
		if s.runtimeDetailsOpen {
			if rt.PID > 0 {
				theme.HDivider(c, p.BorderSubtle)
				uikit.SettingRow(c, "Process", fmt.Sprintf("PID %d", rt.PID), nil, p, nil)
			}
			if rt.BindHost != "" {
				theme.HDivider(c, p.BorderSubtle)
				uikit.SettingRow(c, "Listen address", rt.BindHost, nil, p, nil)
			}
			if rt.UserDataDir != "" {
				theme.HDivider(c, p.BorderSubtle)
				uikit.SettingRow(c, "Profile folder", rt.UserDataDir, nil, p, nil)
			}
		}
		if !rt.Connected && rt.LastError != "" {
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Connection error", rt.LastError, nil, p, nil)
		}
	})

	runtimeHelpersPage(c, s, p, cb.OnHelperAction)
	if s.MacPermissions.Supported && s.ActiveRemoteID == "" {
		macPermissionsSection(c, s, p, cb)
	}
	tailnetSettings(c, s, rt, p, cb)
	if s.ActiveRemoteID != "" || rt.BindMode == "paired" {
		return
	}

	uikit.SectionGroup(c.Key("runtime-network"), "Advanced network", "", p, func() {
		uikit.SettingRow(c, "Listening interfaces", "Choose where the local runtime accepts connections.", nil, p, func() {
			label := "Configure…"
			if s.advancedRuntimeNetwork {
				label = "Done"
			}
			if uikit.Button(c, label, p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
				s.advancedRuntimeNetwork = !s.advancedRuntimeNetwork
				c.Invalidate()
			}
		})
		if !s.advancedRuntimeNetwork {
			return
		}
		ui.Text(c, "Changing the policy restarts the local runtime.").Padding(theme.Space1, theme.Space4).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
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
	uikit.SectionGroup(c, "Runtime Helpers", "", p, func() {
		uikit.SettingRow(c, "Orcad", "", nil, p, func() {
			uikit.StatusBadge(c, "Built in", uikit.ToneNeutral, p)
		})
		theme.HDivider(c, p.BorderSubtle)
		uikit.SettingRow(c, "Downloadable helpers", "PTY host, sidecar, and mobile web client.", nil, p, nil)
		theme.HDivider(c, p.BorderSubtle)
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
			rDetail := "Apply the runtime update after closing terminals and finishing active agent turns."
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

func macPermissionsSection(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	st := s.MacPermissions
	uikit.SectionGroup(c.Key("macos-permissions"), "macOS Permissions", "Grant Accessibility and Screen Recording once to GOrca's stable runtime binary. Permissions persist across updates.", p, func() {
		uikit.SettingRow(c, "Accessibility", "Allows terminal tools and agents to inspect and control desktop apps.", nil, p, func() {
			if st.Accessibility {
				uikit.StatusBadge(c, "Granted", uikit.ToneSuccess, p)
			} else {
				uikit.StatusBadge(c, "Not granted", uikit.ToneWarning, p)
			}
		})
		theme.HDivider(c, p.BorderSubtle)
		uikit.SettingRow(c, "Screen Recording", "Allows terminal tools and agents to capture screenshots of windows.", nil, p, func() {
			if st.ScreenRecording {
				uikit.StatusBadge(c, "Granted", uikit.ToneSuccess, p)
			} else {
				uikit.StatusBadge(c, "Not granted", uikit.ToneWarning, p)
			}
		})
		if st.TargetPath != "" {
			theme.HDivider(c, p.BorderSubtle)
			uikit.SettingRow(c, "Runtime binary", st.TargetPath, nil, p, func() {
				if uikit.Button(c.Key("perm-copy"), "Copy path", p, uikit.ButtonProps{
					Size:     theme.SizeSM,
					Icon:     icons.Copy,
					Disabled: cb.OnCopyMacPermPath == nil,
				}).Clicked() && cb.OnCopyMacPermPath != nil {
					cb.OnCopyMacPermPath(st.TargetPath)
				}
				if uikit.Button(c.Key("perm-reveal"), "Reveal", p, uikit.ButtonProps{
					Size:     theme.SizeSM,
					Icon:     icons.Folder,
					Disabled: cb.OnRevealMacPermPath == nil,
				}).Clicked() && cb.OnRevealMacPermPath != nil {
					cb.OnRevealMacPermPath(st.TargetPath)
				}
			})
		}
		theme.HDivider(c, p.Border)
		uikit.SettingRow(c, "Interactive guide", "Opens System Settings beside a floating drag-and-drop card.", nil, p, func() {
			if uikit.Button(c.Key("perm-refresh"), "Refresh", p, uikit.ButtonProps{
				Size:     theme.SizeSM,
				Icon:     icons.Refresh,
				Loading:  s.MacPermissionsBusy,
				Disabled: s.MacPermissionsBusy || cb.OnRefreshMacPermissions == nil,
			}).Clicked() && cb.OnRefreshMacPermissions != nil {
				cb.OnRefreshMacPermissions()
			}
			label := "Open Permission Guide…"
			variant := uikit.BtnPrimary
			if st.AllGranted() {
				label = "All Granted"
				variant = uikit.BtnDefault
			}
			if uikit.Button(c.Key("perm-guide"), label, p, uikit.ButtonProps{
				Variant:  variant,
				Size:     theme.SizeSM,
				Icon:     icons.Shield,
				Disabled: cb.OnOpenMacPermissionsGuide == nil,
			}).Clicked() && cb.OnOpenMacPermissionsGuide != nil {
				cb.OnOpenMacPermissionsGuide()
			}
		})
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
			detail := "Connect to the local runtime to manage Tailscale."
			if rt.Connected {
				detail = "Tailscale status is not available from this runtime."
			}
			uikit.SettingRow(c, "Private network", detail, nil, p, nil)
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
			uikit.SettingRow(c, "Tailnet endpoint", epDetail, nil, p, nil)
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
		uikit.SectionGroup(c, "Integration", "", p, func() {
			uikit.SettingRow(c, "Local host only", "Agent hook setup applies to this device's local GOrca runtime. Switch back from the remote server to configure local CLI hooks.", nil, p, nil)
		})
		return
	}

	st := s.AgentHooks
	enabled := st != nil && st.Enabled
	busy := s.AgentHooksBusy || !rt.Connected

	uikit.SectionGroup(c, "Integration", "", p, func() {
		summary := "Installs GOrca hooks without replacing your existing hooks."
		if enabled && st != nil && !st.ReceiverActive {
			summary = "Local hook receiver is offline; terminal sessions continue normally with native fallback."
		}
		uikit.SettingRow(c, "Report agent status and titles", summary, nil, p, func() {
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

	uikit.SectionGroup(c, "Installed agents", "", p, func() {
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
