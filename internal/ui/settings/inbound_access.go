package settings

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func inboundAccess(c *ui.Context, s *State, p theme.Palette, update func(string)) {
	if update == nil {
		return
	}
	uikit.SectionGroup(c, "Access to this computer", "Manage Orca clients allowed to connect to this computer. Mobile pairings are managed separately.", p, func() {
		detail := "Runtime pairings on this computer"
		if s.InboundError != "" {
			detail = s.InboundError
		}
		uikit.SettingRow(c.Key("inbound-refresh"), "Authorized machines", detail, nil, p, func() {
			if uikit.Button(c, "Refresh", p, uikit.ButtonProps{Size: theme.SizeSM, Loading: s.InboundBusy}).Clicked() {
				update("")
			}
		})
		found := false
		for _, device := range s.InboundDevices {
			if device.Scope != "runtime" || device.DeviceID == "" {
				continue
			}
			found = true
			name := device.Name
			if name == "" {
				name = "Unnamed Orca client"
			}
			theme.HDivider(c, p.BorderSubtle)
			machineRow(c.Key(device.DeviceID), name, "Orca access", "", icons.Desktop, p.TextSecondary, p, func() {
				if uikit.Button(c, "Revoke access…", p, uikit.ButtonProps{
					Size: theme.SizeSM, Label: "Revoke access for " + name, Disabled: s.InboundBusy,
				}).Clicked() {
					s.revokeInboundID, s.revokeInboundName = device.DeviceID, name
				}
			})
		}
		if !found && !s.InboundBusy && s.InboundError == "" {
			theme.HDivider(c, p.BorderSubtle)
			uikit.SettingRow(c, "No authorized machines", "", nil, p, nil)
		}
	})
	if s.revokeInboundID == "" {
		return
	}
	open := true
	if uikit.Modal(c.Key("revoke-inbound"), &open, p, uikit.ModalProps{
		Title: "Revoke access to this computer?", OkText: "Revoke access", DangerOk: true, OkDisabled: s.InboundBusy,
	}, func() {
		ui.Text(c, s.revokeInboundName+" will lose access to this computer and will need a new access link to connect again.").
			FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
	}) {
		update(s.revokeInboundID)
	}
	if !open {
		s.revokeInboundID, s.revokeInboundName = "", ""
	}
}
