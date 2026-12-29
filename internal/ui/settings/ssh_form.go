package settings

import (
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// sshForm is what the user edits of an SSH host.
type sshForm struct {
	label, host, port, username, identityFile, proxyCommand, jumpHost, problem *ui.Signal[string]

	reconnect, advanced *ui.Signal[bool]
	configHost          string
}

func newSSHForm() *sshForm {
	text := func() *ui.Signal[string] { return ui.NewSignal("") }
	f := &sshForm{
		label: text(), host: text(), port: text(), username: text(), identityFile: text(), proxyCommand: text(), jumpHost: text(), problem: text(),
		reconnect: ui.NewSignal(true), advanced: ui.NewSignal(false),
	}
	f.fill(orcarpc.SSHTarget{})
	return f
}

// fill shows t in the form.
func (f *sshForm) fill(t orcarpc.SSHTarget) {
	port := 22
	if t.Port != 0 {
		port = t.Port
	}
	f.label.Set(t.Label)
	f.host.Set(t.Host)
	f.port.Set(strconv.Itoa(port))
	f.username.Set(t.Username)
	f.identityFile.Set(t.IdentityFile)
	f.proxyCommand.Set(t.ProxyCommand)
	f.jumpHost.Set(t.JumpHost)
	f.reconnect.Set(t.Reconnects())
	f.advanced.Set(t.ProxyCommand != "" || t.JumpHost != "" || !t.Reconnects())
	f.problem.Set("")
	f.configHost = t.ConfigHost
}

// read returns the host the form describes, or shows what is wrong with it.
func (f *sshForm) read() (orcarpc.SSHTarget, bool) {
	reconnect := f.reconnect.Peek()
	t := orcarpc.SSHTarget{
		Label: f.label.Peek(), Host: f.host.Peek(), Username: f.username.Peek(), ConfigHost: f.configHost,
		IdentityFile: f.identityFile.Peek(), ProxyCommand: f.proxyCommand.Peek(), JumpHost: f.jumpHost.Peek(), ReconnectOnLaunch: &reconnect,
	}
	var err error
	if port := strings.TrimSpace(f.port.Peek()); port != "" {
		t.Port, err = orcarpc.ParseSSHPort(port)
	}
	if err == nil {
		err = t.Normalize()
	}
	if err != nil {
		f.problem.Set(err.Error())
		return t, false
	}
	f.problem.Set("")
	return t, true
}

// split moves a user and port typed with the host to their own fields.
func (f *sshForm) split() {
	host, user, port, err := orcarpc.ParseSSHHost(f.host.Peek())
	if err != nil {
		return
	}
	f.host.Set(host)
	if user != "" && strings.TrimSpace(f.username.Peek()) == "" {
		f.username.Set(user)
	}
	if now := strings.TrimSpace(f.port.Peek()); port != 0 && (now == "" || now == "22") {
		f.port.Set(strconv.Itoa(port))
	}
}

// pick fills the form from a Host of the ssh config, which goes on deciding what the form leaves out.
func (f *sshForm) pick(h orcarpc.SSHConfigHost) {
	t := orcarpc.SSHTarget{Label: h.Alias, Host: h.Alias, Port: h.Port, Username: h.Username}
	if h.Host != "" && h.Host != h.Alias {
		t.Host, t.ConfigHost = h.Host, h.Alias
	}
	f.fill(t)
}

// sshFields are the fields of f; it returns the one to type the host in.
func (v *view) sshFields(f *sshForm, pickConfig bool) *ui.TextInputElement {
	s, p := v.s, v.p
	var host *ui.TextInputElement
	if pickConfig {
		ui.Show(follow(v, func() bool { return len(s.SSHConfigHosts) > 0 }), func() { v.sshConfigPicker(f) })
	}
	uikit.Field("Host", "", f.problem.Get, p, func() {
		host = uikit.Input(f.host, p, uikit.InputProps{
			Label: "Host", Placeholder: "deploy@server:22 or an SSH config alias", Invalid: func() bool { return f.problem.Get() != "" },
		})
		host.OnChange(func() {
			f.problem.Set("")
			f.configHost = ""
		})
		host.OnFocus(func(on bool) {
			if !on {
				f.split()
			}
		})
	})
	pair := func(left, right func()) {
		ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Start)).Children(func() {
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.Basis(0), style.MinWidth(0)).Children(left)
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.Basis(0), style.MinWidth(0)).Children(right)
		})
	}
	pair(func() { machineField(f.username, "Username", "Your SSH config decides if empty", p) }, func() { machineField(f.port, "Port", "22", p) })
	pair(func() { machineField(f.label, "Label", "Dev box", p) }, func() { machineField(f.identityFile, "Identity file", "~/.ssh/id_ed25519 (optional)", p) })
	ui.Row().Style(style.Width(style.Fill)).Children(func() {
		uikit.Button("Advanced", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, TrailingIcon: icons.ChevronDown, Active: f.advanced.Get}).
			OnClick(func() { f.advanced.Set(!f.advanced.Peek()) })
	})
	ui.Show(f.advanced, func() {
		pair(func() { machineField(f.jumpHost, "Jump host", "user@bastion (optional)", p) }, func() { machineField(f.proxyCommand, "Proxy command", "Optional", p) })
		uikit.Checkbox(f.reconnect, "Reconnect on launch", nil, p, nil)
	})
	return host
}

func (v *view) sshConfigPicker(f *sshForm) {
	s, p := v.s, v.p
	open := ui.NewSignal(false)
	menu := ui.MenuBase(open)
	uikit.StyleButton(menu.Trigger, "Choose from ~/.ssh/config", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, TrailingIcon: icons.ChevronDown})
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 320, p)
		panel.Style(style.MaxHeight(320), style.Overflow(style.Scroll))
		for _, h := range s.SSHConfigHosts {
			target := orcarpc.SSHTarget{Host: h.Alias, Port: h.Port, Username: h.Username}
			if h.Host != "" {
				target.Host, target.ConfigHost = h.Host, h.Alias
			}
			added := false
			for _, have := range s.SSHTargets {
				added = added || strings.EqualFold(have.Destination(), h.Alias) || strings.EqualFold(have.Label, h.Alias)
			}
			label := h.Alias
			if h.Host != "" && h.Host != h.Alias {
				label += " · " + target.Address()
			}
			if added {
				label += " · In GOrca"
			}
			uikit.MenuRow(menu, icons.Terminal, label, "", false, func() bool { return added }, p).OnClick(func() { f.pick(h) })
		}
	})
}

func (v *view) editSSHDialog() {
	s, cb := v.s, v.cb
	uikit.Modal(s.editingSSH, v.p, uikit.ModalProps{
		Title: "Edit SSH host", OkText: "Save", Width: 520,
		OkDisabled: func() bool { return s.editSSH.host.Get() == "" || !v.connected() },
		OnOk: v.do(func() {
			target, ok := s.editSSH.read()
			if !ok || cb.OnUpdateSSH == nil {
				return
			}
			target.ID = s.editSSHID.Peek()
			cb.OnUpdateSSH(target)
		}),
	}, func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() { v.sshFields(s.editSSH, false) })
	})
}

// SSHHostSaved closes the form a saved host was typed in.
func (s *State) SSHHostSaved() {
	s.addMachineOpen.Set(false)
	s.editingSSH.Set(false)
	s.newSSH.fill(orcarpc.SSHTarget{})
}

// SSHHostRefused shows why a host was not saved, beside what the user typed.
func (s *State) SSHHostRefused(edited bool, problem string) {
	if edited {
		s.editSSH.problem.Set(problem)
		return
	}
	s.newSSH.problem.Set(problem)
}
