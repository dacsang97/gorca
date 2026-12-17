package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// HostOption is one computer bots can run on: "local" for this computer, or a paired machine id.
type HostOption struct {
	ID    string
	Label string
	Local bool
}

// HeldAsk is one question held on this computer for an offline paired host (bots.heldAsks).
type HeldAsk struct {
	RequestID   string `json:"requestId"`
	HostID      string `json:"hostId"`
	BotID       string `json:"botId"`
	Kind        string `json:"kind"`
	State       string `json:"state"`
	Attempts    int    `json:"attempts"`
	Error       string `json:"error"`
	CreatedAt   int64  `json:"createdAt"`
	ExpiresAt   int64  `json:"expiresAt"`
	DeliveredAt int64  `json:"deliveredAt"`
}

// HostStatus is what this desktop last saw for a paired host: its status and held asks.
type HostStatus struct {
	State   string // ready | offline | unavailable | outdated | ""
	Message string
	Held    []HeldAsk
}

// HostLabel is the UI label for one host id ("this computer" for local/empty).
func (s *State) HostLabel(hostID string) string {
	id := normalizeHostID(hostID)
	if id == "local" {
		return "this computer"
	}
	for _, h := range s.Hosts {
		if h.ID == id {
			if h.Label != "" {
				return h.Label
			}
			return id
		}
	}
	return id
}

func normalizeHostID(hostID string) string {
	if strings.TrimSpace(hostID) == "" {
		return "local"
	}
	return hostID
}

// HostOptions lists this computer first, then paired hosts (from the last list).
func (s *State) HostOptions() []HostOption {
	out := []HostOption{{ID: "local", Label: "This computer", Local: true}}
	for _, h := range s.Hosts {
		if h.ID == "" || h.ID == "local" {
			continue
		}
		out = append(out, h)
	}
	return out
}

// HostStatusOf returns the last status seen for hostID.
func (s *State) HostStatusOf(hostID string) HostStatus {
	id := normalizeHostID(hostID)
	if id == "local" {
		return HostStatus{State: "ready"}
	}
	if s.HostStatus == nil {
		return HostStatus{}
	}
	return s.HostStatus[id]
}

// HostOffline reports whether a paired host is unreachable/outdated (so its bots cannot be used now).
func (s *State) HostOffline(hostID string) bool {
	id := normalizeHostID(hostID)
	if id == "local" {
		return false
	}
	switch s.HostStatusOf(id).State {
	case "offline", "unavailable", "outdated":
		return true
	}
	return false
}

// HeldFor returns the asks currently held for hostID.
func (s *State) HeldFor(hostID string) []HeldAsk {
	id := normalizeHostID(hostID)
	if s.HostStatus == nil {
		return nil
	}
	return s.HostStatus[id].Held
}

func hostStateLine(st HostStatus) string {
	switch st.State {
	case "ready":
		return "Ready"
	case "offline":
		return "Offline"
	case "unavailable":
		return "Unavailable"
	case "outdated":
		return "Update the paired computer"
	}
	return ""
}

// RenderHostLine draws the "Runs on <host> · status" line under a remote bot's name (local bots keep
// their existing line and draw nothing here).
func RenderHostLine(c *ui.Context, s *State, b Bot, p theme.Palette) {
	id := normalizeHostID(b.HostID)
	if id == "local" {
		return
	}
	line := "Runs on " + s.HostLabel(id)
	if st := s.HostStatusOf(id); st.State != "" {
		if v := hostStateLine(st); v != "" {
			line += " · " + v
		}
	}
	if held := s.HeldFor(id); len(held) > 0 {
		heldCount := 0
		for _, a := range held {
			if a.State == "held" {
				heldCount++
			}
		}
		if heldCount > 0 {
			line += fmt.Sprintf(" · %d held", heldCount)
		}
	}
	ui.Text(c, line).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
}

// RenderHostOutageCard draws the outage card for a bot on an unreachable paired computer, with a
// Reconnect action and any held questions waiting for that computer to return.
func RenderHostOutageCard(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	id := normalizeHostID(b.HostID)
	if id == "local" || !s.HostOffline(id) {
		return
	}
	st := s.HostStatusOf(id)
	label := s.HostLabel(id)
	title := "Can't reach " + label
	body := st.Message
	if body == "" {
		body = "Check that GOrca is running on " + label + ", then reconnect."
	}
	ui.Column(c).FillWidth().Shrink(0).Padding(10, 16, 6, 16).Children(func() {
		ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Radius(theme.RadiusSM).
			Background(p.WarningSoft).Border(1, p.WarningBorder).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, title).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
					ui.Text(c, body).FontSize(theme.FontXS).TextColor(p.TextSecondary).Wrap()
				})
				if cb.OnReconnectHost != nil {
					if uikit.Button(c.Key("host-reconnect-"+id), "Reconnect", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnDefault}).Clicked() {
						cb.OnReconnectHost(id)
					}
				}
			})
			held := s.HeldFor(id)
			var waiting []HeldAsk
			for _, a := range held {
				if a.State == "held" {
					waiting = append(waiting, a)
				}
			}
			if len(waiting) > 0 {
				ui.Text(c, fmt.Sprintf("%d request(s) held for %s — delivered when it returns (up to 1 day).", len(waiting), label)).
					FontSize(theme.FontXS).TextColor(p.TextSecondary).Wrap()
				for _, a := range waiting {
					ui.Text(c, "· "+a.BotID+" · "+a.State).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
				}
			}
		})
	})
}
