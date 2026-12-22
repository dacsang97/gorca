package settings

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// tailnetSummary is the headline of the embedded node's state.
func tailnetSummary(st orcarpc.TailnetStatus) (label, detail string, tone uikit.Tone) {
	label, detail = "Tailscale is off", "The Orcad node is disconnected. Disabling it keeps the saved login."
	switch st.State {
	case "running":
		label, detail, tone = "Connected to Tailscale", "This Orcad profile has its own tailnet node.", uikit.ToneSuccess
	case "starting":
		label, detail, tone = "Connecting to Tailscale", "Starting the Orcad node.", uikit.ToneInfo
	case "needs-login":
		label, detail, tone = "Sign-in required", "Authorize the Orcad node in your browser.", uikit.ToneWarning
	case "needs-approval":
		label, detail, tone = "Approval required", "Approve this device in the Tailscale admin console.", uikit.ToneWarning
	case "error", "stopped":
		label, detail, tone = "Not connected", "Disable and re-enable the Orcad node to retry.", uikit.ToneWarning
	}
	if st.Account != "" {
		if st.State == "running" {
			return "Signed in to Tailscale", st.Account, tone
		}
		detail = st.Account + " · " + detail
	}
	return label, detail, tone
}

func (v *view) tailnetSettings() {
	s, p := v.s, v.p
	st, known := status(v, func() *orcarpc.TailnetStatus { return s.Tailnet })
	uikit.SectionGroup("Embedded Tailscale", "", p, func() {
		ui.Show(known, func() { v.tailnetNode(st.Get) }, func() {
			uikit.SettingRow("Private network", func() string {
				if v.connected() {
					return "Tailscale status is not available from this runtime."
				}
				return "Connect to the local runtime to manage Tailscale."
			}, nil, p, nil)
		})
	})
}

func (v *view) tailnetNode(st func() orcarpc.TailnetStatus) {
	s, p, cb := v.s, v.p, v.cb
	disabled := follow(v, func() bool { return s.TailnetBusy || !v.connected() })
	button := func(text string, variant uikit.ButtonVariant, disabled func() bool, click func()) {
		uikit.Button(text, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Disabled: disabled}).OnClick(click)
	}
	signingIn := func() bool { return st().LoginURL != "" }
	canSignOut := func() bool {
		st := st()
		return st.State == "running" || st.Enabled && st.Account != "" && st.LoginURL == ""
	}

	settingRow(p, func() string { label, _, _ := tailnetSummary(st()); return label }, func() string { _, detail, _ := tailnetSummary(st()); return detail }, func() {
		ui.Show(signingIn, func() {
			uikit.Button("Open sign-in", p, uikit.ButtonProps{
				Variant: uikit.BtnPrimary, Size: theme.SizeSM, Icon: icons.ExternalLink, Disabled: disabled,
			}).OnClick(func() {
				if cb.OnTailnetLogin != nil {
					cb.OnTailnetLogin(ui.Untrack(st).LoginURL)
				}
			})
		})
		ui.Show(func() bool { return !signingIn() && canSignOut() }, func() {
			button("Sign out…", uikit.BtnDefault, disabled, func() { s.ConfirmTailnetSignOut.Set(true) })
		})
	})
	ui.Show(func() bool { return s.ConfirmTailnetSignOut.Get() && canSignOut() }, func() {
		theme.HDivider(p.Border)
		uikit.SettingRow("Sign out the Orcad node?", "This disconnects its tailnet sessions. You will need to sign in again.", nil, p, func() {
			button("Cancel", uikit.BtnDefault, nil, func() { s.ConfirmTailnetSignOut.Set(false) })
			button("Confirm sign-out", uikit.BtnDanger, disabled, func() {
				if cb.OnTailnetSignOut != nil {
					s.ConfirmTailnetSignOut.Set(false)
					cb.OnTailnetSignOut()
				}
			})
		})
	})

	theme.HDivider(p.Border)
	uikit.SettingRow("Serve over Tailscale", "Enable the embedded node for incoming pairing and outgoing tailnet connections.", nil, p, func() {
		statusBadge(p, func() badge {
			_, _, tone := tailnetSummary(st())
			switch {
			case st().Endpoint != "":
				return badge{"Serving", tone}
			case st().Enabled:
				return badge{"Not serving", tone}
			}
			return badge{"Not enabled", tone}
		})
		enable := func(on bool) func() {
			return func() {
				if cb.OnSetTailnet != nil {
					cb.OnSetTailnet(on)
				}
			}
		}
		ui.Show(func() bool { return st().Enabled },
			func() { button("Disable", uikit.BtnDefault, disabled, enable(false)) },
			func() { button("Enable", uikit.BtnPrimary, disabled, enable(true)) })
	})

	theme.HDivider(p.Border)
	uikit.SettingRow("Limit access to your Tailscale account", "Requires the same Tailscale account and Orca pairing. Changing this restarts the node.", nil, p, func() {
		on, changed := choice(v, func() bool { return st().AccountOnly }, func(on bool) {
			if cb.OnConfigureTailnet != nil {
				cb.OnConfigureTailnet(orcarpc.TailnetSettingsPatch{AccountOnly: &on})
			}
		})
		uikit.Switch(on, p, uikit.SwitchProps{Label: "Limit access to your Tailscale account", ShowState: true, Disabled: disabled, OnChange: changed})
	})

	optionalRow(p, p.Border, "Tailnet endpoint", func() string {
		st := st()
		if st.Endpoint != "" && st.DNSName != "" {
			return st.Endpoint + " · " + st.DNSName
		}
		return st.Endpoint
	}, nil)
	optionalRow(p, p.Border, "Tailnet", func() string { return st().Tailnet }, nil)
	theme.HDivider(p.Border)
	uikit.SettingRow("Access policy", "Tailnet access rules and Orca pairing are both required.", nil, p, nil)
	optionalRow(p, p.Border, "Tags", func() string { return tailnetTagDetail(st()) }, nil)
	optionalRow(p, p.Border, "Control Server", func() string { return st().ControlServer }, nil)

	preferred, editing := func() string { return st().PreferredHostname }, s.EditingTailnetHostname
	optionalRow(p, p.Border, "Preferred Hostname", preferred, func() {
		ui.Show(rx.Not(editing.Get), func() {
			button("Edit", uikit.BtnDefault, disabled, func() {
				s.TailnetHostnameDraft.Set(ui.Untrack(preferred))
				editing.Set(true)
			})
		})
	})
	ui.Show(func() bool { return editing.Get() && preferred() != "" }, func() {
		theme.HDivider(p.Border)
		uikit.SettingRow("Change hostname", "Saving restarts an enabled node and disconnects its sessions.", nil, p, func() {
			uikit.Input(s.TailnetHostnameDraft, p, uikit.InputProps{Size: theme.SizeSM, Label: "Tailscale hostname", Width: 160, Disabled: disabled})
			button("Cancel edit", uikit.BtnDefault, nil, func() { editing.Set(false) })
			draft := func() string { return strings.TrimSpace(s.TailnetHostnameDraft.Get()) }
			button("Save hostname", uikit.BtnPrimary, func() bool { return disabled() || draft() == "" || draft() == preferred() }, func() {
				if cb.OnConfigureTailnet != nil {
					hostname := ui.Untrack(draft)
					cb.OnConfigureTailnet(orcarpc.TailnetSettingsPatch{Hostname: &hostname})
				}
			})
		})
	})
}

func tailnetTagDetail(st orcarpc.TailnetStatus) string {
	if st.Tags != "" {
		return st.Tags
	}
	if st.Endpoint != "" {
		return "None"
	}
	return "Available after connecting"
}
