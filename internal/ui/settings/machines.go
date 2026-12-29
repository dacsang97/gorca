package settings

import (
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (s *State) BeginAddMachine() {
	s.addMachineOpen.Set(true)
	s.addMachineSSH.Set(false)
	s.focusMachineInput.Set(true)
}

func (s *State) RemoteMachineAdded() {
	s.RemoteLinkDraft.Set("")
	s.addMachineOpen.Set(false)
}

// ResetMachineHostSettings drops SSH and WSL data owned by the previous runtime.
func (s *State) ResetMachineHostSettings() {
	s.SSHTargets, s.WSLDistros = nil, nil
	s.clearSSHDraft()
	s.removeSSH.open.Set(false)
	s.Rev.Touch()
}

func (s *State) clearSSHDraft() {
	s.NewSSHLabel.Set("")
	s.NewSSHHost.Set("")
	s.NewSSHUser.Set("")
}

type machineKind int

const (
	machineRuntime machineKind = iota // this computer, or a saved Orca link
	machineSSH
	machineWSL
)

// machine is what a row of the machine list shows.
type machine struct {
	kind         machineKind
	id           string // "" is this computer
	name, detail string
	status       string
	tone         uikit.Tone
	unavailable  bool
}

func (m machine) key() string { return string(rune('0'+m.kind)) + m.id }

// statusOf tells how the machine id is reached, given its last probe.
func (v *view) statusOf(id, probe string) (status string, tone uikit.Tone) {
	s := v.s
	connected, active := v.connected(), s.ActiveRemoteID == id
	if active && id != "" {
		// A remote in use shows its own connection, not this computer's
		// runtime that the rest of Settings manages.
		connected = s.ActiveConnected
	}
	switch {
	case s.SwitchingMachine && s.SwitchTargetID == id:
		return "Switching…", uikit.ToneNeutral
	case active && connected:
		return "In use", uikit.ToneSuccess
	case probe == "Unavailable":
		return "Unavailable", uikit.ToneDanger
	case active || probe == "Offline":
		return "Offline", uikit.ToneNeutral
	case probe == "":
		return "Available", uikit.ToneNeutral
	}
	return "Checking…", uikit.ToneNeutral
}

func (v *view) probe(id string) string {
	if v.cb.MachineProbeStatus != nil {
		return v.cb.MachineProbeStatus(id)
	}
	return "Loading…"
}

func (v *view) localMachine() machine {
	probe := v.probe("")
	m := machine{name: "This computer", detail: "Local", unavailable: probe == "Unavailable"}
	m.status, m.tone = v.statusOf("", probe)
	return m
}

// remoteMachines lists the saved links, then the SSH and WSL hosts.
func (v *view) remoteMachines() []machine {
	s := v.s
	var out []machine
	for _, remote := range s.SavedRemotes {
		saved := savedRemoteName(remote)
		m := machine{id: remote.ID, name: saved, detail: "Orca link"}
		if custom := s.MachineNames[remote.ID]; custom != "" {
			m.name = custom
		}
		if remote.Host != "" && saved != remote.Host {
			m.detail += " · " + remote.Host
		}
		if m.name != saved {
			m.detail += " · Saved as " + saved
		}
		probe := v.probe(remote.ID)
		if remote.Unavailable != "" {
			probe, m.detail = "Unavailable", remote.Unavailable
		}
		m.unavailable = probe == "Unavailable"
		m.status, m.tone = v.statusOf(remote.ID, probe)
		out = append(out, m)
	}
	for _, target := range s.SSHTargets {
		m := machine{kind: machineSSH, id: target.ID, name: target.Label, detail: target.Host}
		if m.name == "" {
			m.name = target.Host
		}
		if target.Username != "" {
			m.detail = target.Username + "@" + m.detail
		}
		m.detail = "SSH configuration · " + m.detail
		out = append(out, m)
	}
	for _, distro := range s.WSLDistros {
		out = append(out, machine{kind: machineWSL, id: distro.Name, name: distro.Name, detail: "WSL distro"})
	}
	return out
}

func (v *view) machinesPage() {
	s, p, cb := v.s, v.p, v.cb
	uikit.SectionGroup("", "", p, func() {
		v.runtimeMachineRow("", rx.Derive(v.localMachine, &s.Rev).Get, icons.Desktop)
	})
	if cb.OnCreateRemoteLink != nil {
		ui.Show(s.shareMachineOpen, v.shareLocalRuntime)
	}
	machines := rx.DeriveDeep(v.remoteMachines, &s.Rev)
	ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Text("Remote machines").Style(style.FontSize(theme.FontMD), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.Grow(1))
			if cb.OnAddRemoteLink != nil || cb.OnAddSSH != nil {
				ui.Show(rx.Not(s.addMachineOpen.Get), func() {
					uikit.Button("Add machine", p, uikit.ButtonProps{
						Variant: uikit.BtnPrimary, Size: theme.SizeForm, Icon: icons.Plus,
					}).OnClick(s.BeginAddMachine)
				})
			}
		})
		ui.Show(s.addMachineOpen, v.addMachineForm)
		uikit.SectionGroup("", "", p, func() {
			ui.Show(func() bool { return len(machines.Get()) == 0 }, func() {
				uikit.SettingRow("No remote machines", "Add an Orca access link or save an SSH configuration.", nil, p, nil)
			})
			eachRow(machines, machine.key, p.BorderSubtle, false, func(item func() machine) {
				switch m := ui.Untrack(item); m.kind {
				case machineRuntime:
					v.runtimeMachineRow(m.id, item, icons.Server)
				case machineSSH:
					v.sshMachineRow(m.id, item)
				default:
					machineRow(p, item, icons.Layers, nil)
				}
			})
		})
		uikit.MachineRenameDialog(s.machineRename, p, cb.OnRenameMachine)
		v.removeMachineDialogs()
	})
}

func (v *view) removeMachineDialogs() {
	s, p, cb := v.s, v.p, v.cb
	line := style.Of(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
	remote, ssh := s.removeRemote, s.removeSSH
	uikit.Modal(remote.open, p, uikit.ModalProps{
		TitleFunc: func() string { return "Remove " + remote.name.Get() + "?" }, OkText: "Remove machine", DangerOk: true,
		OkDisabled: follow(v, func() bool { return s.RemoteBusy || s.SwitchingMachine || cb.OnRemoveRemote == nil }),
		OnOk: v.do(func() {
			cb.OnRemoveRemote(remote.id.Peek())
			remote.open.Set(false)
		}),
	}, func() {
		ui.Text(follow(v, func() string {
			switch {
			case rx.On(cb.SharedRemoteCatalog):
				return "This removes the saved link from both GOrca and Orca Desktop for this shared profile. If it is the default host in Orca Desktop, change that setting first. Access on the remote machine is not revoked."
			case s.ActiveRemoteID == remote.id.Get():
				return "GOrca switches to this computer first. This removes the saved link from GOrca only. Access on the remote machine is not revoked."
			}
			return "This removes the saved link from GOrca only. Access on the remote machine is not revoked."
		})).Style(line)
	})
	uikit.Modal(ssh.open, p, uikit.ModalProps{
		Title: "Remove SSH configuration?", OkText: "Remove", DangerOk: true,
		OkDisabled: follow(v, func() bool { return !v.connected() || s.SwitchingMachine || cb.OnRemoveSSH == nil }),
		OnOk: v.do(func() {
			cb.OnRemoveSSH(ssh.id.Peek())
			ssh.open.Set(false)
		}),
	}, func() {
		ui.Text(func() string { return ssh.name.Get() + " will be removed from this runtime." }).Style(line)
	})
}

// runtimeMachineRow is the row of an Orca runtime; id "" is this computer.
func (v *view) runtimeMachineRow(id string, item func() machine, icon *ui.SVG) {
	s, p, cb := v.s, v.p, v.cb
	switching := follow(v, func() bool { return s.SwitchingMachine })
	named := func(prefix string) func() string { return func() string { return prefix + item().name } }
	machineRow(p, item, icon, func() {
		ui.Row().Style(style.Gap(6), style.NoShrink(true), style.Align(style.Center)).Children(func() {
			if cb.OnRetryMachine != nil {
				ui.Show(func() bool { return item().status == "Offline" }, func() {
					uikit.Button("Retry connection", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: switching}).
						Label(named("Retry connection — ")).OnClick(func() { cb.OnRetryMachine(id) })
				})
			}
			if id == "" {
				if cb.OnOpenMobilePairing != nil {
					uikit.Button("Mobile QR", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault,
						Size:    theme.SizeSM,
						Icon:    icons.QrCode,
						Tooltip: "Pair Orca Mobile via QR code",
					}).OnClick(cb.OnOpenMobilePairing)
				}
				if cb.OnCreateRemoteLink != nil {
					uikit.Button("Share this machine", p, uikit.ButtonProps{Size: theme.SizeSM, Active: s.shareMachineOpen.Get}).
						OnClick(v.do(func() {
							s.shareMachineOpen.Set(!s.shareMachineOpen.Peek())
							if !s.shareMachineOpen.Peek() {
								s.RemoteShareError = ""
							}
						}))
				}
				return
			}
			if cb.OnRenameMachine != nil {
				uikit.Button("Rename…", p, uikit.ButtonProps{
					Size: theme.SizeSM, Disabled: switching, Tooltip: "Change the name GOrca shows for this machine.",
				}).Label(named("Rename machine ")).OnClick(func() { s.beginMachineRename(id) })
			}
			if cb.OnRemoveRemote != nil {
				// A link GOrca cannot use still goes from a catalog of its own; in one shared with Orca
				// Desktop it is Orca's to remove.
				ui.Show(func() bool { return !item().unavailable || !rx.On(cb.SharedRemoteCatalog) }, func() {
					uikit.Button("Remove…", p, uikit.ButtonProps{
						Size: theme.SizeSM, Disabled: follow(v, func() bool { return s.RemoteBusy || s.SwitchingMachine }),
						Tooltip: "Remove the saved link.",
					}).Label(named("Remove machine ")).OnClick(func() { s.removeRemote.ask(id, ui.Untrack(item).name) })
				})
			}
		})
	})
}

func (v *view) sshMachineRow(id string, item func() machine) {
	machineRow(v.p, item, icons.Terminal, func() {
		if v.cb.OnRemoveSSH == nil {
			return
		}
		uikit.Button("Remove…", v.p, uikit.ButtonProps{
			Variant: uikit.BtnDefault, Size: theme.SizeSM,
			Disabled: follow(v, func() bool { return !v.connected() || v.s.SwitchingMachine }),
		}).Label(func() string { return "Remove SSH configuration for " + item().name }).
			OnClick(func() { v.s.removeSSH.ask(id, ui.Untrack(item).name) })
	})
}

func machineRow(p theme.Palette, item func() machine, icon *ui.SVG, actions func()) {
	name := func() string { return item().name }
	detail := func() string {
		m := item()
		if m.status != "" {
			return "· " + m.detail
		}
		return m.detail
	}
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(theme.ControlLG), style.Padding(8, 12), style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Icon(icon).Style(style.Width(15), style.Height(15), style.TextColor(p.TextMuted), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(name).Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Ellipsis("…")).Tooltip(name)
			ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center)).Children(func() {
				ui.Show(func() bool { return item().status != "" }, func() {
					ui.Text(func() string { return item().status }).Style(style.FontSize(theme.FontXS), style.SingleLine(true), style.NoShrink(true), style.TextColor(func() style.Color {
						switch item().tone {
						case uikit.ToneSuccess:
							return p.Success
						case uikit.ToneDanger:
							return p.Danger
						}
						return p.TextSecondary
					}))
				})
				ui.Text(detail).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextSecondary), style.MinWidth(0), style.SingleLine(true), style.Ellipsis("…")).Tooltip(detail)
			})
		})
		if actions != nil {
			actions()
		}
	})
}

// savedRemoteName is the name a saved link carries, or its host when the link
// has none.
func savedRemoteName(remote orcarpc.SavedRemoteSummary) string {
	switch {
	case remote.Name != "":
		return remote.Name
	case remote.Host != "":
		return remote.Host
	}
	return "Remote machine"
}

// beginMachineRename opens the Rename Machine dialog for a saved remote.
func (s *State) beginMachineRename(id string) {
	for _, remote := range s.SavedRemotes {
		if remote.ID != id {
			continue
		}
		saved := savedRemoteName(remote)
		detail := "Orca link"
		if remote.Host != "" && remote.Host != saved {
			detail = remote.Host + " · " + detail
		}
		s.machineRename.Begin(id, saved, detail, s.MachineNames[id])
		return
	}
}
