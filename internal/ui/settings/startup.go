package settings

import (
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// startupSettings shows the setting that starts GOrca when the user logs in, on the systems that
// have one to offer (Callbacks.OnChangeLaunchAtLogin is nil elsewhere). It is off until turned on.
func (v *view) startupSettings() {
	s, p, cb := v.s, v.p, v.cb
	saveError := follow(v, func() string { return s.LaunchAtLoginError })
	uikit.SectionGroup("Startup", "", p, func() {
		uikit.SettingRow("Start at login", "Open GOrca when you log in to this computer. Off until you turn it on.", nil, p, func() {
			on, changed := choice(v, func() bool { return cb.LaunchAtLogin != nil && cb.LaunchAtLogin() }, func(on bool) {
				s.LaunchAtLoginError = ""
				if err := cb.OnChangeLaunchAtLogin(on); err != nil {
					s.LaunchAtLoginError = err.Error()
				}
			})
			uikit.Switch(on, p, uikit.SwitchProps{Label: "Start GOrca at login", ShowState: true, OnChange: changed})
		})
		ui.Show(func() bool { return saveError() != "" }, func() {
			uikit.Alert("Could not change Start at login", p, uikit.AlertProps{Tone: uikit.ToneWarning, Description: saveError})
		})
	})
}
