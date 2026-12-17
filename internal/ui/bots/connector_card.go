package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func connectorStateTone(st string) uikit.Tone {
	switch st {
	case "on", "connected", "installed", "ok":
		return uikit.ToneSuccess
	case "off", "not_connected", "disconnected":
		return uikit.ToneNeutral
	case "error", "rejected", "auth_error", "conflict":
		return uikit.ToneDanger
	}
	return uikit.ToneWarning
}

// renderConnectorCard draws one connector's card: status, diagnostics, the "How to ask" line,
// Try it, the on/off switch, Remove and its service setup controls. All writes are click-driven.
func renderConnectorCard(c *ui.Context, s *State, b Bot, e ConnectorEntry, p theme.Palette, cb Callbacks) {
	title := e.Title
	if title == "" {
		title = connectorTitle(e.Kind)
	}
	state := firstNonemptyStr(e.State, "not_connected")
	ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Radius(theme.RadiusMD).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
			if e.Place != "" {
				ui.Text(c, e.Place).FontSize(theme.FontSM).TextColor(p.TextMuted)
			}
			uikit.StatusBadge(c, strings.ReplaceAll(state, "_", " "), connectorStateTone(state), p)
			ui.Box(c).Grow(1)
			on := e.On
			if uikit.Switch(c.Key("connector-on-"+b.ID+"-"+e.Kind), &on, p, uikit.SwitchProps{Label: "On"}) && on != e.On && cb.OnConnectorToggle != nil {
				cb.OnConnectorToggle(b, e.Kind, on)
			}
		})
		if e.HowToAsk != "" {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "How to ask: "+e.HowToAsk).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap().Grow(1).MinWidth(0)
				if uikit.Button(c.Key("connector-try-"+b.ID+"-"+e.Kind), "Try it", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnConnectorCall != nil {
					cb.OnConnectorCall(b, "connectors.try", map[string]any{"kind": e.Kind, "howToAsk": e.HowToAsk})
				}
			})
		}
		if e.Detail != "" {
			ui.Text(c, e.Detail).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
		}
		if e.LastError != "" {
			ui.Text(c, "Diagnostics: "+e.LastError).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
		}
		renderConnectorSetup(c, s, b, e, p, cb)
		ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
			if e.State != "not_connected" && e.State != "" {
				if uikit.Button(c.Key("connector-remove-"+b.ID+"-"+e.Kind), "Remove connector", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnConnectorRemove != nil {
					cb.OnConnectorRemove(b, e.Kind)
				}
			}
		})
	})
}

func firstNonemptyStr(a string, rest ...string) string {
	if a != "" {
		return a
	}
	for _, r := range rest {
		if r != "" {
			return r
		}
	}
	return ""
}

// draftInput binds an input to the State draft map: the returned string is the visible value and
// writing back happens after Input renders when it changed.
func draftInput(c *ui.Context, s *State, key, label, placeholder string, p theme.Palette, props uikit.InputProps) string {
	if s.ConnectorDrafts == nil {
		s.ConnectorDrafts = map[string]string{}
	}
	cur := s.ConnectorDrafts[key]
	props.Label = label
	if placeholder != "" {
		props.Placeholder = placeholder
	}
	el := uikit.Input(c.Key("connector-input-"+key), &cur, p, props)
	if cur != s.ConnectorDrafts[key] || el.Changed() {
		s.ConnectorDrafts[key] = cur
	}
	return cur
}
