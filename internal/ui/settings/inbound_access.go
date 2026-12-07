package settings

import (
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func isInternalLocalRuntimeDevice(d orcarpc.SanitizedPairedDevice) bool {
	if d.DeviceID == "gorca-local" {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(d.Name))
	return name == "local desktop client" || name == "gorca local desktop"
}

func inboundDeviceSubtitle(d orcarpc.SanitizedPairedDevice) (detail, badge string, tone uikit.Tone) {
	if d.LastSeenAt != nil && *d.LastSeenAt > 0 {
		return "Orca desktop link · Active " + time.UnixMilli(*d.LastSeenAt).Format("Jan 2, 2006"), "Paired", uikit.ToneSuccess
	}
	if d.PairedAt > 0 {
		return "One-time access link · Created " + time.UnixMilli(d.PairedAt).Format("Jan 2, 2006"), "Unused link", uikit.ToneWarning
	}
	return "Orca desktop link", "Paired", uikit.ToneNeutral
}

func inboundAccess(c *ui.Context, s *State, p theme.Palette, update func(string)) {
	if update == nil {
		return
	}
	var runtimeDevices []orcarpc.SanitizedPairedDevice
	for _, device := range s.InboundDevices {
		if device.Scope != "runtime" || device.DeviceID == "" || isInternalLocalRuntimeDevice(device) {
			continue
		}
		runtimeDevices = append(runtimeDevices, device)
	}

	uikit.SectionGroup(c, "Access to this computer", "Manage Orca desktop and CLI clients allowed to connect to this computer. Mobile pairings are managed via Mobile QR.", p, func() {
		detail := "Authorized remote desktop and CLI grants"
		if s.InboundError != "" {
			detail = s.InboundError
		}
		uikit.SettingRow(c.Key("inbound-refresh"), "Authorized machines", detail, nil, p, func() {
			if len(runtimeDevices) > 0 {
				uikit.Tag(c, strconv.Itoa(len(runtimeDevices)), p, uikit.TagProps{Tone: uikit.ToneNeutral, Tabular: true})
			}
			if uikit.Button(c, "Refresh", p, uikit.ButtonProps{
				Size:    theme.SizeSM,
				Icon:    icons.Refresh,
				Loading: s.InboundBusy,
			}).Clicked() {
				update("")
			}
		})
		for _, device := range runtimeDevices {
			name := device.Name
			if strings.TrimSpace(name) == "" {
				name = "Unnamed Orca client"
			}
			sub, badge, tone := inboundDeviceSubtitle(device)
			theme.HDivider(c, p.BorderSubtle)
			machineRow(c.Key(device.DeviceID), name, sub, "", icons.Desktop, p.TextSecondary, p, func() {
				ui.Row(c).Gap(theme.Space2).AlignItems(ui.Center).Shrink(0).Children(func() {
					if badge != "" {
						uikit.Tag(c, badge, p, uikit.TagProps{Tone: tone})
					}
					if uikit.Button(c, "Revoke access…", p, uikit.ButtonProps{
						Size:     theme.SizeSM,
						Label:    "Revoke access for " + name,
						Disabled: s.InboundBusy,
					}).Clicked() {
						s.revokeInboundID, s.revokeInboundName = device.DeviceID, name
					}
				})
			})
		}
		if len(runtimeDevices) == 0 && !s.InboundBusy && s.InboundError == "" {
			theme.HDivider(c, p.BorderSubtle)
			uikit.SettingRow(c, "No authorized machines", "Share an access link above to let another computer connect to this workspace.", icons.Desktop, p, nil)
		}
	})
	if s.revokeInboundID == "" {
		return
	}
	open := true
	if uikit.Modal(c.Key("revoke-inbound"), &open, p, uikit.ModalProps{
		Title: "Revoke access to this computer?", OkText: "Revoke access", DangerOk: true, OkDisabled: s.InboundBusy,
	}, func() {
		ui.Text(c, s.revokeInboundName+" will lose access to this computer immediately and will need a new access link to connect again.").
			FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
	}) {
		update(s.revokeInboundID)
	}
	if !open {
		s.revokeInboundID, s.revokeInboundName = "", ""
	}
}
