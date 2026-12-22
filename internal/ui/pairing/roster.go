package pairing

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// phone is a row of the roster. key names it, also when it has no id.
type phone struct {
	key, id, name, detail string
	paired                bool
}

// phones lists the paired mobile devices, without this computer's own and
// other desktops' grants.
func (s *State) phones() []phone {
	var out []phone
	for i, d := range s.Devices {
		if isLocalDesktopDevice(d) {
			continue
		}
		row := phone{key: d.DeviceID, id: d.DeviceID, name: d.Name, detail: formatDeviceSubtitle(d), paired: d.LastSeenAt != nil && *d.LastSeenAt > 0}
		if row.key == "" {
			row.key = fmt.Sprintf("#%d", i)
		}
		if strings.TrimSpace(row.name) == "" {
			row.name = "Orca Mobile"
		}
		out = append(out, row)
	}
	return out
}

func (v *view) roster() {
	s, p, cb := v.s, v.p, v.cb
	phones := rx.DeriveDeep(s.phones, &s.Rev)
	keys := rx.DeriveDeep(func() []string {
		var out []string
		for _, d := range phones.Get() {
			out = append(out, d.key)
		}
		return out
	})
	section(p, func() string { return fmt.Sprintf("Paired Devices (%d)", len(phones.Get())) }, func() {
		uikit.SettingRow("Authorized mobile devices", "Revoking a phone disconnects its live session immediately.", nil, p, func() {
			v.button("Refresh", uikit.BtnDefault, icons.Refresh, func() {
				if cb.OnRefreshDevices != nil {
					cb.OnRefreshDevices()
				}
				if s.QRBitmap == nil && !s.Loading && cb.OnRequestOffer != nil {
					s.ErrorMsg = ""
					v.requestOffer(false)
				}
			})
		})
		ui.Show(func() bool { return len(keys.Get()) == 0 }, func() {
			theme.HDivider(p.BorderSubtle)
			uikit.SettingRow("No phones paired yet", "Scan the QR code above in Orca Mobile to link your phone.", icons.Smartphone, p, nil)
		})
		ui.For(keys, func(key string) string { return key }, func(key string) {
			var last phone
			device := rx.Derive(func() phone {
				for _, d := range phones.Get() {
					if d.key == key {
						last = d
					}
				}
				return last
			})
			theme.HDivider(p.BorderSubtle)
			v.phoneRow(device)
		})
	})
}

func (v *view) phoneRow(device *ui.Memo[phone]) {
	s, p := v.s, v.p
	phoneRow(p, func() string { return device.Get().name }, func() string { return device.Get().detail }, func() {
		ui.Show(func() bool { return device.Get().paired },
			func() { uikit.Tag("Paired", p, uikit.TagProps{Tone: uikit.ToneSuccess}) },
			func() { uikit.Tag("Pending", p, uikit.TagProps{Tone: uikit.ToneWarning}) })
		id := device.Peek().id
		if v.cb.OnRemoveDevice == nil || id == "" {
			return
		}
		ui.Show(v.is(func(o offer) bool { return o.confirmRemove == id }), func() {
			v.button("Cancel", uikit.BtnDefault, nil, func() { s.ConfirmRemoveID = "" })
			v.button("Confirm unpair", uikit.BtnDanger, nil, func() {
				s.ConfirmRemoveID = ""
				v.cb.OnRemoveDevice(id)
			})
		}, func() {
			v.button("Unpair", uikit.BtnDefault, nil, func() { s.ConfirmRemoveID = id })
		})
	})
}

// section is uikit.SectionGroup with a title it follows.
func section(p theme.Palette, title func() string, body func()) {
	ui.Column().Style(style.Width(style.Fill)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(0, 2, 8, 2), style.Align(style.Center)).Children(func() {
			ui.Text(title).Style(style.FontSize(theme.FontSettingsHeading), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary))
		})
		ui.Column().Style(style.Width(style.Fill), style.Radius(theme.RadiusLG), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip)).Children(body)
	})
}

// phoneRow is uikit.SettingRow with a title it follows.
func phoneRow(p theme.Palette, title, detail func() string, control func()) {
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(52), style.Padding(12, 16), style.Gap(12), style.Align(style.Center)).Children(func() {
		ui.Icon(icons.Smartphone).Style(style.Width(15), style.Height(15), style.TextColor(p.TextMuted), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(title).Style(style.FontSize(theme.FontMD), style.TextColor(p.TextPrimary))
			ui.Text(detail).Style(style.FontSize(theme.FontSettingsDetail), style.TextColor(p.TextMuted), style.Pretty(true))
		})
		ui.Row().Style(style.NoShrink(true), style.Gap(8), style.Align(style.Center)).Children(control)
	})
}
