package settings

import (
	"net/url"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// shareRoutePreview says how the other computer would reach this one.
func shareRoutePreview(s *State) (detail, label string, tone uikit.Tone) {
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

	switch s.RemoteReach.Get() {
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
		if addr := strings.TrimSpace(s.RemoteAddress.Get()); addr != "" {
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

var reachOptions = []uikit.Option[string]{{Label: "Automatic"}, {Value: "tailnet", Label: "Tailscale"}, {Value: "lan", Label: "LAN"}, {Value: "custom", Label: "Custom"}}

func (v *view) shareLocalRuntime() {
	s, p, cb := v.s, v.p, v.cb
	type route struct {
		detail string
		badge
	}
	shown := rx.Derive(func() route {
		detail, label, tone := shareRoutePreview(s)
		return route{detail, badge{label, tone}}
	}, &s.Rev)
	busy := follow(v, func() bool { return s.RemoteBusy })
	custom := func() bool { return s.RemoteReach.Get() == "custom" }
	address := func() string { return strings.TrimSpace(s.RemoteAddress.Get()) }
	malformed := func() bool { return strings.ContainsAny(address(), " \t/") }
	disabled := func() bool { return busy() || custom() && (address() == "" || malformed()) }
	copied := follow(v, func() bool { return s.RemoteLinkCopied && !s.RemoteBusy })
	shareError := follow(v, func() string { return s.RemoteShareError })
	// Another address makes the last link and its error stale.
	edited := v.do(func() { s.RemoteLinkCopied, s.RemoteShareError = false, "" })

	uikit.SectionGroup("Share this computer", "", p, func() {
		uikit.SettingRow("Network address", func() string { return shown.Get().detail }, icons.Globe, p, func() {
			ui.DynamicOn(func() badge { return shown.Get().badge }, func(b badge) {
				if b.label != "" {
					uikit.Tag(b.label, p, uikit.TagProps{Tone: b.tone, Tabular: true})
				}
			})
			uikit.Select(s.RemoteReach, func() []uikit.Option[string] { return reachOptions }, p, uikit.SelectProps[string]{
				Size: theme.SizeForm, Label: "Network address", Disabled: busy, OnChange: func(string) { edited() },
			}).Label(func() string {
				label := reachOptions[0].Label
				for _, opt := range reachOptions {
					if opt.Value == s.RemoteReach.Get() {
						label = opt.Label
					}
				}
				return "Network address: " + label
			})
		})
		ui.Show(custom, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(4, 16, 14, 16)).Children(func() {
				uikit.Field("Hostname or IP address", "Example: mac-studio.tailnet.ts.net or 100.99.209.25", func() string {
					if malformed() {
						return "Enter a bare hostname or IP address without protocol or spaces."
					}
					return ""
				}, p, func() {
					uikit.Input(s.RemoteAddress, p, uikit.InputProps{
						Size:        theme.SizeMD,
						Label:       "Custom address",
						Placeholder: "mac-studio.tailnet.ts.net",
						Clearable:   true,
						Invalid:     malformed,
					}).OnChange(edited)
				})
			})
		})

		loopback := follow(v, func() bool {
			embeddedServing := s.Tailnet != nil && s.Tailnet.Enabled && s.Tailnet.Endpoint != ""
			return v.rt.Get().BindMode == string(orcad.BindModeLoopback) && !embeddedServing && !custom()
		})
		ui.Show(func() bool { return loopback() || shareError() != "" }, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(4, 16, 14, 16), style.Gap(theme.Space2)).Children(func() {
				ui.Show(loopback, func() {
					uikit.Alert("Host Network Bind Policy is set to Loopback (127.0.0.1)", p, uikit.AlertProps{
						Tone:        uikit.ToneWarning,
						Description: rx.Const("Other machines cannot reach loopback. Switch to Automatic to listen on Tailscale and local interfaces."),
						Actions: func() {
							if cb.OnChangeBindMode != nil {
								uikit.Button("Switch to Automatic", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
									OnClick(func() { cb.OnChangeBindMode(orcad.BindModeAuto) })
							}
						},
					})
				})
				ui.Show(func() bool { return shareError() != "" }, func() {
					uikit.Alert("Could not create access link", p, uikit.AlertProps{
						Tone:        uikit.ToneDanger,
						Description: shareError,
						OnDismiss:   v.do(func() { s.RemoteShareError = "" }),
					})
				})
			})
		})

		theme.HDivider(p.BorderSubtle)
		copyLink := func(rotate bool) func() {
			return v.do(func() {
				if cb.OnCopyRemoteLink == nil || ui.Untrack(disabled) {
					return
				}
				to := ""
				if ui.Untrack(custom) {
					to = ui.Untrack(address)
				}
				s.RemoteShareError = ""
				cb.OnCopyRemoteLink(to, s.RemoteReach.Peek(), rotate)
			})
		}
		uikit.SettingRow("Access link", "Paste into Add machine on the other computer.", nil, p, func() {
			ui.Show(copied, func() {
				uikit.Tag("Copied", p, uikit.TagProps{Tone: uikit.ToneSuccess, Icon: icons.Check})
			})
			uikit.Button("Rotate and copy", p, uikit.ButtonProps{
				Variant:  uikit.BtnDefault,
				Size:     theme.SizeSM,
				Icon:     icons.Refresh,
				Disabled: disabled,
				Tooltip:  "Invalidate previous unused link and copy a fresh one",
			}).OnClick(copyLink(true))
			swapIconButton("Copy link", copyIcon(copied), p, uikit.ButtonProps{
				Variant:  uikit.BtnPrimary,
				Size:     theme.SizeSM,
				Loading:  busy,
				Disabled: disabled,
			}).OnClick(copyLink(false))
		})
	})
}
