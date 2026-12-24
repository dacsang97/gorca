package settings

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/macosperm"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (v *view) runtimePage() {
	s, p, rt := v.s, v.p, v.rt.Get
	uikit.SectionGroup("Connection status", "", p, func() {
		uikit.SettingRow("Connection", func() string {
			if rt().Owned {
				return "Local runtime managed by GOrca"
			}
			return "Existing Orca runtime on this computer"
		}, nil, p, func() {
			statusBadge(p, func() badge {
				if rt().Connected {
					return badge{"Connected", uikit.ToneSuccess}
				}
				return badge{"Disconnected", uikit.ToneNeutral}
			})
			ui.Show(func() bool { return rt().PID > 0 || rt().BindHost != "" || rt().UserDataDir != "" }, func() {
				uikit.Button("Details", p, uikit.ButtonProps{Size: theme.SizeSM, Active: s.runtimeDetailsOpen.Get}).
					OnClick(func() { s.runtimeDetailsOpen.Set(!s.runtimeDetailsOpen.Peek()) })
			})
		})
		ui.Show(s.runtimeDetailsOpen, func() {
			optionalRow(p, p.BorderSubtle, "Process", func() string {
				if rt().PID <= 0 {
					return ""
				}
				return fmt.Sprintf("PID %d", rt().PID)
			}, nil)
			optionalRow(p, p.BorderSubtle, "Listen address", func() string { return rt().BindHost }, nil)
			optionalRow(p, p.BorderSubtle, "Profile folder", func() string { return rt().UserDataDir }, nil)
		})
		optionalRow(p, p.Border, "Connection error", func() string {
			if rt().Connected {
				return ""
			}
			return rt().LastError
		}, nil)
	})

	uikit.SectionGroup("Updates", "", p, func() {
		uikit.SettingRow("Runtime updates", "Check, download, or apply updates for this computer.", nil, p, func() {
			uikit.Button("Manage runtime updates", p, uikit.ButtonProps{}).OnClick(v.do(func() {
				s.ActiveTab, s.focusHelperAction = TabUpdates, true
				s.search.Set("")
			}))
		})
	})
	if v.cb.OnChangeLaunchAtLogin != nil {
		v.startupSettings()
	}
	perms := rx.Derive(func() macosperm.Status { return s.MacPermissions }, &s.Rev)
	ui.Show(func() bool { return perms.Get().Supported }, func() { v.macPermissions(perms.Get) })
	v.tailnetSettings()
	v.advancedNetwork()
}

func (v *view) advancedNetwork() {
	open, p, cb := v.s.advancedRuntimeNetwork, v.p, v.cb
	uikit.SectionGroup("Advanced network", "", p, func() {
		uikit.SettingRow("Listening interfaces", "Choose where the local runtime accepts connections.", nil, p, func() {
			uikit.Button(func() string {
				if open.Get() {
					return "Done"
				}
				return "Configure…"
			}, p, uikit.ButtonProps{Size: theme.SizeSM}).OnClick(func() { open.Set(!open.Peek()) })
		})
		ui.Show(open, func() {
			ui.Text("Changing the policy restarts the local runtime.").Style(style.Padding(theme.Space1, theme.Space4), style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
			for i, opt := range []struct {
				mode          orcad.BindMode
				title, detail string
			}{
				{orcad.BindModeAuto, "Automatic", "Use the host's Tailscale if available; otherwise listen on loopback."},
				{orcad.BindModeLoopback, "Loopback", "Listen on this device only (127.0.0.1)."},
				{orcad.BindModeLAN, "LAN", "Listen on all network interfaces (0.0.0.0)."},
			} {
				if i > 0 {
					theme.HDivider(p.Border)
				}
				current := func() bool { return v.rt.Get().BindMode == string(opt.mode) }
				uikit.SettingRow(opt.title, opt.detail, nil, p, func() {
					ui.Show(current, func() { uikit.StatusBadge("Current", uikit.ToneAccent, p) })
					uikit.Button(func() string {
						if current() {
							return "Restart"
						}
						return "Use " + opt.title
					}, p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(func() {
						if cb.OnChangeBindMode != nil {
							cb.OnChangeBindMode(opt.mode)
						}
					})
				})
			}
		})
	})
}

func (v *view) macPermissions(st func() macosperm.Status) {
	p, cb := v.p, v.cb
	granted := func(get func() bool) func() {
		return func() {
			statusBadge(p, func() badge {
				if get() {
					return badge{"Granted", uikit.ToneSuccess}
				}
				return badge{"Not granted", uikit.ToneWarning}
			})
		}
	}
	uikit.SectionGroup("macOS Permissions", "Grant Accessibility and Screen Recording once to GOrca's stable runtime binary. Permissions persist across updates.", p, func() {
		uikit.SettingRow("Accessibility", "Allows terminal tools and agents to inspect and control desktop apps.", nil, p,
			granted(func() bool { return st().Accessibility }))
		theme.HDivider(p.BorderSubtle)
		uikit.SettingRow("Screen Recording", "Allows terminal tools and agents to capture screenshots of windows.", nil, p,
			granted(func() bool { return st().ScreenRecording }))
		target := func() string { return st().TargetPath }
		optionalRow(p, p.BorderSubtle, "Runtime binary", target, func() {
			uikit.Button("Copy path", p, uikit.ButtonProps{Size: theme.SizeSM, Icon: icons.Copy, Disabled: unset(cb.OnCopyMacPermPath == nil)}).
				OnClick(func() { cb.OnCopyMacPermPath(ui.Untrack(target)) })
			uikit.Button("Reveal", p, uikit.ButtonProps{Size: theme.SizeSM, Icon: icons.Folder, Disabled: unset(cb.OnRevealMacPermPath == nil)}).
				OnClick(func() { cb.OnRevealMacPermPath(ui.Untrack(target)) })
		})
		theme.HDivider(p.Border)
		uikit.SettingRow("Interactive guide", "Opens System Settings beside a floating drag-and-drop card.", nil, p, func() {
			busy := follow(v, func() bool { return v.s.MacPermissionsBusy })
			uikit.Button("Refresh", p, uikit.ButtonProps{
				Size:     theme.SizeSM,
				Icon:     icons.Refresh,
				Loading:  busy,
				Disabled: func() bool { return busy() || cb.OnRefreshMacPermissions == nil },
			}).OnClick(func() { cb.OnRefreshMacPermissions() })
			all := func() bool { return st().AllGranted() }
			variantButton(func() string {
				if all() {
					return "All Granted"
				}
				return "Open Permission Guide…"
			}, rx.Not(all), p, uikit.ButtonProps{
				Size: theme.SizeSM, Icon: icons.Shield, Disabled: unset(cb.OnOpenMacPermissionsGuide == nil),
			}, func() { cb.OnOpenMacPermissionsGuide() })
		})
	})
}
