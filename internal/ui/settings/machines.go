package settings

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func (s *State) BeginAddMachine() {
	s.addMachineOpen, s.addMachineSSH, s.focusMachineInput = true, false, true
}

func (s *State) RemoteMachineAdded() {
	s.RemoteLinkDraft = ""
	s.addMachineOpen = false
}

// ResetMachineHostSettings drops SSH and WSL data owned by the previous runtime.
func (s *State) ResetMachineHostSettings() {
	s.SSHTargets, s.WSLDistros = nil, nil
	s.NewSSHLabel, s.NewSSHHost, s.NewSSHUser = "", "", ""
	s.removeSSHID, s.removeSSHName = "", ""
}

func machinesPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	probeStatus := func(id string) string {
		if cb.MachineProbeStatus != nil {
			return cb.MachineProbeStatus(id)
		}
		return "Loading…"
	}
	uikit.SectionGroup(c.Key("local-machine"), "", "", p, func() {
		runtimeMachineRow(c.Key("local"), s, rt.Connected, "", "This computer", "Local", probeStatus(""), icons.Desktop, p, cb)
	})
	if s.shareMachineOpen && cb.OnCopyRemoteLink != nil {
		shareLocalRuntime(c.Key("machine-sharing"), s, rt, p, cb)
	}
	ui.Column(c).FillWidth().Gap(12).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "Remote machines").FontSize(theme.FontMD).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1)
			if !s.addMachineOpen && (cb.OnAddRemoteLink != nil || cb.OnAddSSH != nil) {
				if uikit.Button(c, "Add machine", p, uikit.ButtonProps{
					Variant: uikit.BtnPrimary, Size: theme.SizeSM, Icon: icons.Plus,
				}).Clicked() {
					s.BeginAddMachine()
				}
			}
		})
		if s.addMachineOpen {
			addMachineForm(c.Key("add-machine"), s, rt.Connected, p, cb)
		}
		uikit.SectionGroup(c.Key("machine-list"), "", "", p, func() {
			if len(s.SavedRemotes)+len(s.SSHTargets)+len(s.WSLDistros) == 0 {
				uikit.SettingRow(c, "No remote machines", "Add an Orca access link or save an SSH configuration.", nil, p, nil)
			}
			first := true
			divider := func() {
				if !first {
					theme.HDivider(c, p.BorderSubtle)
				}
				first = false
			}
			for _, remote := range s.SavedRemotes {
				divider()
				saved := savedRemoteName(remote)
				name := saved
				if custom := s.MachineNames[remote.ID]; custom != "" {
					name = custom
				}
				detail := "Orca link"
				if remote.Host != "" && saved != remote.Host {
					detail += " · " + remote.Host
				}
				if name != saved {
					detail += " · Saved as " + saved
				}
				probe := probeStatus(remote.ID)
				if remote.Unavailable != "" {
					probe, detail = "Unavailable", remote.Unavailable
				}
				runtimeMachineRow(c.Key("remote-"+remote.ID), s, rt.Connected, remote.ID, name, detail, probe, icons.Server, p, cb)
			}
			for _, target := range s.SSHTargets {
				divider()
				name := target.Label
				if name == "" {
					name = target.Host
				}
				detail := target.Host
				if target.Username != "" {
					detail = target.Username + "@" + detail
				}
				machineRow(c.Key("ssh-"+target.ID), name, "SSH configuration · "+detail, "", icons.Terminal, p.TextSecondary, p, func() {
					if cb.OnRemoveSSH != nil && uikit.Button(c, "Remove…", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault, Size: theme.SizeSM, Label: "Remove SSH configuration for " + name,
						Disabled: !rt.Connected || s.SwitchingMachine,
					}).Clicked() {
						s.removeSSHID, s.removeSSHName = target.ID, name
					}
				})
			}
			for _, distro := range s.WSLDistros {
				divider()
				machineRow(c.Key("wsl-"+distro.Name), distro.Name, "WSL distro", "", icons.Layers, p.TextSecondary, p, nil)
			}
		})
		uikit.MachineRenameDialog(c.Key("rename-machine"), &s.machineRename, p, cb.OnRenameMachine)
		if s.removeRemoteID != "" {
			open := true
			detail := "This removes the saved link from GOrca only. Access on the remote machine is not revoked."
			if s.ActiveRemoteID == s.removeRemoteID {
				detail = "GOrca switches to this computer first. " + detail
			}
			if cb.SharedRemoteCatalog {
				detail = "This removes the saved link from both GOrca and Orca Desktop for this shared profile. If it is the default host in Orca Desktop, change that setting first. Access on the remote machine is not revoked."
			}
			if uikit.Modal(c.Key("remove-remote"), &open, p, uikit.ModalProps{
				Title: "Remove " + s.removeRemoteName + "?", OkText: "Remove machine", DangerOk: true,
				OkDisabled: s.RemoteBusy || s.SwitchingMachine || cb.OnRemoveRemote == nil,
			}, func() {
				ui.Text(c, detail).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
			}) {
				cb.OnRemoveRemote(s.removeRemoteID)
				open = false // Modal reports OK but leaves closing to the caller
			}
			if !open {
				s.removeRemoteID, s.removeRemoteName = "", ""
			}
		}
		if s.removeSSHID != "" {
			open := true
			if uikit.Modal(c.Key("remove-ssh"), &open, p, uikit.ModalProps{
				Title:  "Remove SSH configuration?",
				OkText: "Remove", DangerOk: true, OkDisabled: !rt.Connected || s.SwitchingMachine || cb.OnRemoveSSH == nil,
			}, func() {
				ui.Text(c, s.removeSSHName+" will be removed from this runtime.").FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
			}) {
				cb.OnRemoveSSH(s.removeSSHID)
				open = false
			}
			if !open {
				s.removeSSHID, s.removeSSHName = "", ""
			}
		}
	})
}

func runtimeMachineRow(c *ui.Context, s *State, connected bool, id, name, detail, probe string, icon *ui.SVG, p theme.Palette, cb Callbacks) {
	active := s.ActiveRemoteID == id
	if active && id != "" {
		// A remote in use shows its own connection, not this computer's
		// runtime that the rest of Settings manages.
		connected = s.ActiveConnected
	}
	status, statusColor := "Checking…", p.TextSecondary
	switch {
	case s.SwitchingMachine && s.SwitchTargetID == id:
		status = "Switching…"
	case active && connected:
		status, statusColor = "In use", p.Success
	case probe == "Unavailable":
		status, statusColor = "Unavailable", p.Danger
	case active || probe == "Offline":
		status = "Offline"
	case probe == "":
		status = "Available"
	}
	canRetry := status == "Offline" && cb.OnRetryMachine != nil
	machineRow(c, name, detail, status, icon, statusColor, p, func() {
		ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
			if canRetry && uikit.Button(c, "Retry connection", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: s.SwitchingMachine,
				Label: "Retry connection — " + name,
			}).Clicked() {
				cb.OnRetryMachine(id)
			}
			if id == "" && cb.OnOpenMobilePairing != nil {
				if uikit.Button(c, "Mobile QR", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
					Size:    theme.SizeSM,
					Icon:    icons.QrCode,
					Tooltip: "Pair Orca Mobile via QR code",
				}).Clicked() {
					cb.OnOpenMobilePairing()
				}
			}
			if id == "" && cb.OnCopyRemoteLink != nil {
				if uikit.Button(c, "Share this machine", p, uikit.ButtonProps{
					Size: theme.SizeSM, Active: s.shareMachineOpen,
				}).Clicked() {
					s.shareMachineOpen = !s.shareMachineOpen
					if !s.shareMachineOpen {
						s.RemoteShareError = ""
					}
					c.Invalidate()
				}
			}
			if id != "" && cb.OnRenameMachine != nil &&
				uikit.Button(c, "Rename…", p, uikit.ButtonProps{
					Size: theme.SizeSM, Label: "Rename machine " + name, Disabled: s.SwitchingMachine,
					Tooltip: "Change the name GOrca shows for this machine.",
				}).Clicked() {
				s.beginMachineRename(id)
			}
			if id != "" && probe != "Unavailable" && cb.OnRemoveRemote != nil &&
				uikit.Button(c, "Remove…", p, uikit.ButtonProps{
					Size: theme.SizeSM, Label: "Remove machine " + name, Disabled: s.RemoteBusy || s.SwitchingMachine,
					Tooltip: "Remove the saved link.",
				}).Clicked() {
				s.removeRemoteID, s.removeRemoteName = id, name
			}
		})
	})
}

func machineRow(c *ui.Context, name, detail, status string, icon *ui.SVG, statusColor ui.Color, p theme.Palette, actions func()) {
	ui.Row(c).FillWidth().MinHeight(theme.ControlLG).Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon).Size(15, 15).TextColor(p.TextMuted).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, name).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).
				SingleLine().Ellipsis("…").Tooltip(name)
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
				if status != "" {
					ui.Text(c, status).FontSize(theme.FontXS).TextColor(statusColor).SingleLine().Shrink(0)
					detail = "· " + detail
				}
				ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextSecondary).MinWidth(0).
					SingleLine().Ellipsis("…").Tooltip(detail)
			})
		})
		if actions != nil {
			actions()
		}
	})
}

func addMachineForm(c *ui.Context, s *State, connected bool, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Add machine", "", p, func() {
		ui.Column(c).FillWidth().Padding(12).Gap(8).Children(func() {
			if cb.OnAddSSH != nil && cb.OnAddRemoteLink != nil {
				method := "Orca link"
				if s.addMachineSSH {
					method = "SSH configuration"
				}
				uikit.Button(c, method, p, uikit.ButtonProps{
					Variant: uikit.BtnDefault, Size: theme.SizeSM, TrailingIcon: icons.ChevronDown,
					Label: "Connection method: " + method, Disabled: s.RemoteBusy, Block: true,
				}).PopoverMenuButton(func(m *ui.Menu) {
					if m.Item("Orca link").Checked(!s.addMachineSSH).Chosen() {
						s.addMachineSSH, s.focusMachineInput = false, true
					}
					if m.Item("SSH configuration").Checked(s.addMachineSSH).Chosen() {
						s.addMachineSSH, s.focusMachineInput = true, true
					}
				})
			}
			ssh := s.addMachineSSH || cb.OnAddRemoteLink == nil
			if ssh {
				ui.Text(c, "Save host details on the current runtime. This does not start an SSH session.").FontSize(theme.FontXS).TextColor(p.TextSecondary).Wrap()
				input := machineField(c.Key("ssh-host"), &s.NewSSHHost, "Hostname", "", p)
				if s.focusMachineInput && !s.SwitchingMachine {
					s.focusMachineInput = false
					input.Focus()
				}
				machineField(c.Key("ssh-user"), &s.NewSSHUser, "User", "Default: root", p)
				machineField(c.Key("ssh-label"), &s.NewSSHLabel, "Display name", "Optional", p)
			} else {
				ui.Text(c, "Paste the access link from the other computer.").FontSize(theme.FontXS).TextColor(p.TextSecondary).Wrap()
				input := machineField(c.Key("remote-link"), &s.RemoteLinkDraft, "Remote access link", "", p)
				if s.focusMachineInput {
					s.focusMachineInput = false
					input.Focus()
				}
			}
			ui.Row(c).FillWidth().Justify(ui.End).Gap(8).Children(func() {
				if uikit.Button(c, "Cancel", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: s.RemoteBusy}).Clicked() {
					s.addMachineOpen = false
					s.RemoteLinkDraft = ""
					s.NewSSHLabel, s.NewSSHHost, s.NewSSHUser = "", "", ""
				}
				if ssh {
					host := strings.TrimSpace(s.NewSSHHost)
					if uikit.Button(c, "Save SSH configuration", p, uikit.ButtonProps{
						Variant: uikit.BtnPrimary, Size: theme.SizeSM,
						Disabled: host == "" || !connected || s.SwitchingMachine || cb.OnAddSSH == nil,
					}).Clicked() {
						user := strings.TrimSpace(s.NewSSHUser)
						if user == "" {
							user = "root"
						}
						cb.OnAddSSH(orcarpc.SSHTarget{Label: strings.TrimSpace(s.NewSSHLabel), Host: host, Username: user, Port: 22})
						s.NewSSHLabel, s.NewSSHHost, s.NewSSHUser = "", "", ""
						s.addMachineOpen = false
					}
				} else if link := strings.TrimSpace(s.RemoteLinkDraft); uikit.Button(c, "Add to list", p, uikit.ButtonProps{
					Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: link == "" || cb.OnAddRemoteLink == nil, Loading: s.RemoteBusy,
				}).Clicked() {
					cb.OnAddRemoteLink(link)
				}
			})
		})
	})
}

func machineField(c *ui.Context, value *string, label, placeholder string, p theme.Palette) ui.Element {
	var input ui.Element
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, label).FontSize(theme.FontXS).TextColor(p.TextPrimary)
		input = uikit.Input(c, value, p, uikit.InputProps{Size: theme.SizeSM, Label: label, Placeholder: placeholder})
	})
	return input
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
