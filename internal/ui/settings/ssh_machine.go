package settings

import (
	"path"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// sshMachine is an SSH host as its row shows it.
func (v *view) sshMachine(t orcarpc.SSHTarget) machine {
	m := machine{kind: machineSSH, id: t.ID, name: t.Label, detail: "SSH · " + t.Address(), problem: t.Error, busy: t.Busy(), on: t.Connected}
	if m.name == "" {
		m.name = t.Host
	}
	if t.IdentityFile != "" {
		m.detail += " · " + path.Base(strings.ReplaceAll(t.IdentityFile, `\`, "/"))
	}
	switch t.ConnectionStatus {
	case orcarpc.SSHConnecting:
		m.status = SSHPhase(t)
	case orcarpc.SSHReconnecting:
		m.status = "Reconnecting…"
	case orcarpc.SSHConnected:
		m.status, m.tone, m.problem = "Connected", uikit.ToneSuccess, t.Notice
		if t.MachineID != "" && t.MachineID == v.s.ActiveRemoteID {
			m.status = "In use"
		}
	case orcarpc.SSHAuthFailed:
		m.status, m.tone, m.danger = "Auth failed", uikit.ToneDanger, true
	case orcarpc.SSHReconnectionFailed:
		m.status, m.tone, m.danger = "Reconnection failed", uikit.ToneDanger, true
	case orcarpc.SSHError:
		m.status, m.tone, m.danger = "Error", uikit.ToneDanger, true
	default:
		m.status = "Disconnected"
	}
	if v.s.SSHTesting == t.ID {
		m.status, m.tone = "Testing…", uikit.ToneNeutral
	}
	return m
}

// SSHPhase words how far connecting a host is.
func SSHPhase(t orcarpc.SSHTarget) string {
	switch t.Phase {
	case orcarpc.SSHPhaseDeploying:
		return "Setting up GOrca on the host… " + strconv.Itoa(t.Progress) + "%"
	case orcarpc.SSHPhaseStarting:
		return "Starting GOrca on the host…"
	case orcarpc.SSHPhasePairing:
		return "Connecting to GOrca on the host…"
	}
	return "Connecting…"
}

func (v *view) sshMachineRow(id string, item func() machine) {
	s, p, cb := v.s, v.p, v.cb
	unusable := follow(v, func() bool { return !v.connected() || s.SwitchingMachine })
	named := func(prefix string) func() string { return func() string { return prefix + item().name } }
	machineRow(p, item, icons.Server, func() {
		ui.Row().Style(style.Gap(6), style.NoShrink(true), style.Align(style.Center)).Children(func() {
			if cb.OnConnectSSH != nil && cb.OnDisconnectSSH != nil {
				word := func() string {
					switch m := item(); {
					case m.on:
						return "Disconnect"
					case m.busy:
						return "Cancel"
					}
					return "Connect"
				}
				uikit.Button(word, p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: unusable}).
					Label(func() string { return word() + " " + item().name }).OnClick(func() {
					if m := ui.Untrack(item); m.on || m.busy {
						cb.OnDisconnectSSH(id)
					} else {
						cb.OnConnectSSH(id)
					}
				})
			}
			v.sshMenu(id, item, unusable, named)
		})
	})
}

func (v *view) sshMenu(id string, item func() machine, unusable func() bool, named func(string) func() string) {
	s, p, cb := v.s, v.p, v.cb
	menu := ui.MenuBase(ui.NewSignal(false))
	uikit.StyleActionIcon(menu.Trigger, icons.MoreHorizontal, p, uikit.ActionIconProps{TitleFunc: named("More actions for "), Size: theme.SizeSM})
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 190, p)
		if cb.OnTestSSH != nil {
			uikit.MenuRow(menu, icons.Refresh, "Test connection", "", false, func() bool { return unusable() || item().busy || s.SSHTesting != "" }, p).
				OnClick(func() { cb.OnTestSSH(id) })
		}
		if cb.OnUpdateSSH != nil {
			uikit.MenuRow(menu, icons.Rename, "Edit…", "", false, unusable, p).OnClick(func() { s.beginSSHEdit(id) })
		}
		if cb.OnRemoveSSH != nil {
			theme.HDivider(p.BorderSubtle)
			uikit.MenuRow(menu, icons.Trash, "Remove…", "", true, unusable, p).OnClick(func() { s.removeSSH.ask(id, ui.Untrack(item).name) })
		}
	})
}

func (s *State) beginSSHEdit(id string) {
	for _, t := range s.SSHTargets {
		if t.ID == id {
			s.editSSH.fill(t)
			s.editSSHID.Set(id)
			s.editingSSH.Set(true)
			return
		}
	}
}
