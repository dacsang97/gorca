package settings

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var methodOptions = []uikit.Option[bool]{{Value: false, Label: "Orca link"}, {Value: true, Label: "SSH configuration"}}

func (v *view) addMachineForm() {
	s, p, cb := v.s, v.p, v.cb
	busy := follow(v, func() bool { return s.RemoteBusy })
	switching := follow(v, func() bool { return s.SwitchingMachine })
	ssh := func() bool { return s.addMachineSSH.Get() || cb.OnAddRemoteLink == nil }
	note := style.Of(style.FontSize(theme.FontSettingsDetail), style.TextColor(p.TextMuted))

	uikit.SectionGroup("Add machine", "", p, func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(16), style.Gap(12)).Children(func() {
			if cb.OnAddSSH != nil && cb.OnAddRemoteLink != nil {
				uikit.Select(s.addMachineSSH, func() []uikit.Option[bool] { return methodOptions }, p, uikit.SelectProps[bool]{
					Label: "Connection method", Disabled: busy, Block: true, Size: theme.SizeForm,
					OnChange: func(bool) { s.focusMachineInput.Set(true) },
				}).Label(func() string {
					if s.addMachineSSH.Get() {
						return "Connection method: SSH configuration"
					}
					return "Connection method: Orca link"
				})
			}
			ui.Show(ssh, func() {
				ui.Text("Save host details on the current runtime. This does not start an SSH session.").Style(note)
				host := machineField(s.NewSSHHost, "Hostname", "", p)
				v.focusOnRequest(host, rx.Not(switching))
				machineField(s.NewSSHUser, "User", "Default: root", p)
				machineField(s.NewSSHLabel, "Display name", "Optional", p)
			}, func() {
				ui.Text("Paste the access link from the other computer.").Style(note)
				v.focusOnRequest(machineField(s.RemoteLinkDraft, "Remote access link", "", p), uikit.Yes)
			})
			ui.Row().Style(style.Width(style.Fill), style.Justify(style.End), style.Gap(8)).Children(func() {
				uikit.Button("Cancel", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeForm, Disabled: busy}).OnClick(func() {
					s.addMachineOpen.Set(false)
					s.RemoteLinkDraft.Set("")
					s.clearSSHDraft()
				})
				ui.Show(ssh, func() {
					host := func() string { return strings.TrimSpace(s.NewSSHHost.Get()) }
					uikit.Button("Save SSH configuration", p, uikit.ButtonProps{
						Variant: uikit.BtnPrimary, Size: theme.SizeForm,
						Disabled: func() bool { return host() == "" || !v.connected() || switching() || cb.OnAddSSH == nil },
					}).OnClick(v.do(func() {
						user := strings.TrimSpace(s.NewSSHUser.Peek())
						if user == "" {
							user = "root"
						}
						cb.OnAddSSH(orcarpc.SSHTarget{Label: strings.TrimSpace(s.NewSSHLabel.Peek()), Host: ui.Untrack(host), Username: user, Port: 22})
						s.clearSSHDraft()
						s.addMachineOpen.Set(false)
					}))
				}, func() {
					link := func() string { return strings.TrimSpace(s.RemoteLinkDraft.Get()) }
					uikit.Button("Add to list", p, uikit.ButtonProps{
						Variant: uikit.BtnPrimary, Size: theme.SizeForm, Loading: busy,
						Disabled: func() bool { return link() == "" || cb.OnAddRemoteLink == nil },
					}).OnClick(v.do(func() { cb.OnAddRemoteLink(ui.Untrack(link)) }))
				})
			})
		})
	})
}

// focusOnRequest gives input the keyboard once a request is pending and ready holds.
func (v *view) focusOnRequest(input *ui.TextInputElement, ready func() bool) {
	pending := v.s.focusMachineInput
	ui.Watch(func() bool { return pending.Get() && ready() }, func(now, _ bool) {
		if now {
			pending.Set(false)
			// With the next frame, after a closing popup gave the focus back.
			input.AutoFocus()
		}
	})
}

func machineField(value *ui.Signal[string], label, placeholder string, p theme.Palette) *ui.TextInputElement {
	var input *ui.TextInputElement
	uikit.Field(label, "", nil, p, func() {
		input = uikit.Input(value, p, uikit.InputProps{Label: label, Placeholder: placeholder})
	})
	return input
}
