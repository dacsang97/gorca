package bots

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderNewBotComputerPicker draws the Computer field in the New bot dialog: this computer and
// each paired host. Picking a host sets NewBot.HostID; bots stay on the computer they are made on.
func renderNewBotComputerPicker(c *ui.Context, s *State, p theme.Palette) {
	options := s.HostOptions()
	if len(options) <= 1 {
		return
	}
	current := normalizeHostID(s.NewBot.HostID)
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, "Computer").FontSize(theme.FontXS).TextColor(p.TextMuted)
		for _, h := range options {
			h := h
			active := current == h.ID
			label := h.Label
			if label == "" {
				label = h.ID
			}
			if uikit.Button(c.Key("newbot-computer-"+h.ID), label, p, uikit.ButtonProps{
				Variant: btnVar(active), Size: theme.SizeSM, Label: "Run on " + label,
			}).Clicked() {
				s.NewBot.HostID = h.ID
			}
			if s.HostOffline(h.ID) {
				uikit.Tag(c, "Offline", p, uikit.TagProps{Tone: uikit.ToneWarning})
			}
		}
	})
}

// NewBotHostLabel is the computer label in the New bot dialog's "Runs on" line.
func (s *State) NewBotHostLabel() string {
	return s.HostLabel(s.NewBot.HostID)
}

// RenderComputersSection draws Settings -> Bots -> Computers: every configured computer with its
// status and reconnect action. It is also the computer picker's settings-side summary.
func RenderComputersSection(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c.Key("bots-computers"), "Computers", "Where bots can live: this computer and every paired computer you can manage bots on.", p, func() {
		for _, h := range s.HostOptions() {
			h := h
			label := h.Label
			if label == "" {
				label = h.ID
			}
			detail := "This computer"
			status := "Ready"
			if !h.Local {
				detail = h.ID
				st := s.HostStatusOf(h.ID)
				if st.State != "" {
					status = hostStateLine(st)
				} else {
					status = "Not checked"
				}
				if st.Message != "" {
					detail = st.Message
				}
			}
			rowKey := "computer-" + h.ID
			uikit.SettingRow(c.Key(rowKey), label, detail, nil, p, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					tone := uikit.ToneNeutral
					if status == "Ready" {
						tone = uikit.ToneSuccess
					} else if status != "Not checked" {
						tone = uikit.ToneWarning
					}
					uikit.Tag(c, status, p, uikit.TagProps{Tone: tone})
					if !h.Local && s.HostOffline(h.ID) && cb.OnReconnectHost != nil {
						if uikit.Button(c.Key("computer-reconnect-"+h.ID), "Reconnect", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
							cb.OnReconnectHost(h.ID)
						}
					}
				})
			})
		}
	})
}

// HostStatusSummary is a short line for tests/toasts: "label (status)".
func HostStatusSummary(s *State, hostID string) string {
	label := s.HostLabel(hostID)
	status := hostStateLine(s.HostStatusOf(hostID))
	if status == "" {
		status = "Not checked"
	}
	return fmt.Sprintf("%s (%s)", label, status)
}
