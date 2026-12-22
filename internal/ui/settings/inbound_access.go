package settings

import (
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func isInternalLocalRuntimeDevice(d orcarpc.SanitizedPairedDevice) bool {
	if d.DeviceID == "gorca-local" {
		return true
	}
	name := strings.ToLower(strings.TrimSpace(d.Name))
	return name == "local desktop client" || name == "gorca local desktop"
}

func inboundDeviceSubtitle(d orcarpc.SanitizedPairedDevice) (detail, label string, tone uikit.Tone) {
	if d.LastSeenAt != nil && *d.LastSeenAt > 0 {
		return "Orca desktop link · Active " + time.UnixMilli(*d.LastSeenAt).Format("Jan 2, 2006"), "Paired", uikit.ToneSuccess
	}
	if d.PairedAt > 0 {
		return "One-time access link · Created " + time.UnixMilli(d.PairedAt).Format("Jan 2, 2006"), "Unused link", uikit.ToneWarning
	}
	return "Orca desktop link", "Paired", uikit.ToneNeutral
}

// inboundDevice is a machine allowed to connect to this computer.
type inboundDevice struct {
	id, name, detail string
	badge            badge
}

func inboundDevices(s *State) []inboundDevice {
	var out []inboundDevice
	for _, device := range s.InboundDevices {
		if device.Scope != "runtime" || device.DeviceID == "" || isInternalLocalRuntimeDevice(device) {
			continue
		}
		d := inboundDevice{id: device.DeviceID, name: device.Name}
		if strings.TrimSpace(d.name) == "" {
			d.name = "Unnamed Orca client"
		}
		d.detail, d.badge.label, d.badge.tone = inboundDeviceSubtitle(device)
		out = append(out, d)
	}
	return out
}

func (v *view) inboundAccess() {
	s, p, update := v.s, v.p, v.cb.OnInboundAccess
	if update == nil {
		return
	}
	devices := rx.DeriveDeep(func() []inboundDevice { return inboundDevices(s) }, &s.Rev)
	count := func() int { return len(devices.Get()) }
	busy := follow(v, func() bool { return s.InboundBusy })

	uikit.SectionGroup("Access to this computer", "Manage Orca desktop and CLI clients allowed to connect to this computer. Mobile pairings are managed via Mobile QR.", p, func() {
		uikit.SettingRow("Authorized machines", follow(v, func() string {
			if s.InboundError != "" {
				return s.InboundError
			}
			return "Authorized remote desktop and CLI grants"
		}), nil, p, func() {
			ui.Show(func() bool { return count() > 0 }, func() {
				uikit.Tag(func() string { return strconv.Itoa(count()) }, p, uikit.TagProps{Tone: uikit.ToneNeutral, Tabular: true})
			})
			uikit.Button("Refresh", p, uikit.ButtonProps{Size: theme.SizeSM, Icon: icons.Refresh, Loading: busy}).
				OnClick(v.do(func() { update("") }))
		})
		eachRow(devices, func(d inboundDevice) string { return d.id }, p.BorderSubtle, true, func(device func() inboundDevice) {
			id := ui.Untrack(device).id
			machineRow(p, func() machine { d := device(); return machine{name: d.name, detail: d.detail} }, icons.Desktop, func() {
				ui.Row().Style(style.Gap(theme.Space2), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.DynamicOn(func() badge { return device().badge }, func(b badge) {
						uikit.Tag(b.label, p, uikit.TagProps{Tone: b.tone})
					})
					uikit.Button("Revoke access…", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: busy}).
						Label(func() string { return "Revoke access for " + device().name }).
						OnClick(func() { s.revokeInbound.ask(id, ui.Untrack(device).name) })
				})
			})
		})
		ui.Show(follow(v, func() bool { return count() == 0 && !s.InboundBusy && s.InboundError == "" }), func() {
			theme.HDivider(p.BorderSubtle)
			uikit.SettingRow("No authorized machines", "Share an access link above to let another computer connect to this workspace.", icons.Desktop, p, nil)
		})
	})

	revoke := s.revokeInbound
	uikit.Modal(revoke.open, p, uikit.ModalProps{
		Title: "Revoke access to this computer?", OkText: "Revoke access", DangerOk: true, OkDisabled: busy,
		OnOk: v.do(func() { update(revoke.id.Peek()) }),
	}, func() {
		ui.Text(func() string {
			return revoke.name.Get() + " will lose access to this computer immediately and will need a new access link to connect again."
		}).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
	})
}
