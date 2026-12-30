// Package hostpicker is the field that chooses the computer something runs on, and connects the
// ones that are not connected yet.
package hostpicker

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Host is a computer that projects can be on.
type Host struct {
	// MachineID is "" for this computer, and for an SSH host that never connected.
	MachineID string
	SSHID     string // the SSH host it is reached through, if any
	Name      string
	Local     bool
	Ready     bool   // connected
	Busy      bool   // being connected
	Status    string // how far connecting is, or why it failed
	Failed    bool
	// Unusable is a host that cannot be connected from here.
	Unusable bool
}

func (h Host) key() string {
	if h.MachineID == "" && !h.Local {
		return "ssh:" + h.SSHID
	}
	return "machine:" + h.MachineID
}

func (h Host) icon() *ui.SVG {
	if h.Local {
		return icons.Desktop
	}
	return icons.Server
}

// Find returns the connected or known machine id among hosts.
func Find(hosts []Host, id string) (Host, bool) {
	at := slices.IndexFunc(hosts, func(h Host) bool { return h.MachineID == id && (h.Local || id != "") })
	if at < 0 {
		return Host{}, false
	}
	return hosts[at], true
}

// Props are followed where they are functions.
type Props struct {
	Label    string
	Hosts    func() []Host
	Selected func() string // a machine ID
	Disabled func() bool
	// Note is what a connected host needs before it can be chosen, "" for nothing. Nil is none.
	Note      func(Host) string
	OnPick    func(Host) // a connected host
	OnConnect func(Host)
	OnManage  func(add bool) // opens the settings of the hosts; nil hides them
}

// Field renders the button that shows the chosen host, and its list.
func Field(p theme.Palette, props Props) {
	open := ui.NewSignal(false)
	chosen := func() Host { h, _ := Find(props.Hosts(), props.Selected()); return h }
	btn := ui.ButtonBase().Label(func() string { return props.Label + ": " + chosen().Name }).Disabled(func() bool { return rx.On(props.Disabled) }).
		Style(s.Width(s.Fill), s.Height(theme.ControlLG), s.PaddingX(theme.Space3), s.Radius(theme.RadiusMD), s.Background(p.BgInput),
			s.BorderWidth(1), s.BorderColor(p.InputBorder), s.Cursor(s.CursorPointer), theme.FieldTransition, s.Hover(s.Background(p.BgHover))).
		Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Icon(func() *ui.SVG { return chosen().icon() }).Style(s.Width(15), s.Height(15), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Text(func() string { return chosen().Name }).Style(s.FontSize(theme.FontMD), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
				ui.Icon(icons.ChevronDown).Style(s.Width(16), s.Height(16), s.TextColor(p.TextMuted), s.NoShrink(true))
			})
		})
	btn.OnClick(func() { open.Set(!open.Peek()) })
	ui.PopoverBase(btn, open, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 320, p)
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(280)).Children(func() {
			ui.For(props.Hosts, Host.key, func(h Host) { hostRow(h, open, p, props) })
		})
		if props.OnManage == nil {
			return
		}
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(4, 0), s.Background(p.BorderSubtle))
		manage := func(label string, icon *ui.SVG, add bool) {
			row(label, p, func() {
				ui.Icon(icon).Style(s.Width(14), s.Height(14), s.TextColor(p.TextMuted), s.NoShrink(true))
				ui.Text(label).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary))
			}).OnClick(func() {
				open.Set(false)
				props.OnManage(add)
			})
		}
		manage("Add host", icons.Plus, true)
		manage("Manage hosts", icons.Gear, false)
	})
}

func row[S ui.StringValue](label S, p theme.Palette, content func()) ui.Element {
	return ui.ButtonBase().Label(label).Style(s.Width(s.Fill), s.MinHeight(30), s.Padding(5, 8), s.Radius(theme.RadiusSM), s.NoShrink(true), s.Cursor(s.CursorPointer),
		theme.ButtonTransition, s.Hover(s.Background(p.BgHover)), s.Focused(s.Background(p.BgHover))).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(content)
	})
}

func hostRow(first Host, open *ui.Signal[bool], p theme.Palette, props Props) {
	// The row stays as its host connects.
	now := func() Host {
		hosts := props.Hosts()
		if at := slices.IndexFunc(hosts, func(h Host) bool { return h.key() == first.key() }); at >= 0 {
			return hosts[at]
		}
		return first
	}
	// action is what choosing the host does instead of picking it.
	action := func() string {
		switch h := now(); {
		case h.Ready && props.Note != nil:
			return props.Note(h)
		case h.Ready, h.Busy, h.Unusable:
			return ""
		}
		return "Connect"
	}
	status := func() string {
		if h := now(); !h.Ready {
			return h.Status
		}
		return ""
	}
	label := func() string {
		text := now().Name
		if a := action(); a != "" {
			text = a + ", " + text
		}
		return text
	}
	row(label, p, func() {
		ui.Show(func() bool { return now().Busy }, func() { uikit.Spinner(14, p.TextMuted) }, func() {
			ui.Icon(first.icon()).Style(s.Width(14), s.Height(14), s.TextColor(p.TextMuted), s.NoShrink(true))
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(func() string { return now().Name }).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.When(func() bool { return now().Ready }, s.TextColor(p.TextPrimary)), s.SingleLine(true), s.Ellipsis("…"))
			ui.Show(func() bool { return status() != "" }, func() {
				ui.Text(status).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted), s.When(func() bool { return now().Failed }, s.TextColor(p.Danger)), s.Pretty(true))
			})
		})
		ui.Show(func() bool { return action() != "" }, func() {
			ui.Text(action).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextSecondary), s.Padding(2, 7), s.Radius(theme.RadiusSM), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.SingleLine(true), s.NoShrink(true))
		})
		ui.Show(func() bool {
			h := now()
			return h.Ready && (h.Local || h.MachineID != "") && h.MachineID == props.Selected()
		}, func() {
			ui.Icon(icons.Check).Style(s.Width(14), s.Height(14), s.TextColor(p.TextPrimary), s.NoShrink(true))
		})
	}).Disabled(func() bool { h := now(); return h.Unusable || h.Busy }).OnClick(func() {
		h := ui.Untrack(now)
		if !h.Ready {
			props.OnConnect(h) // The list stays open to show how it goes.
			return
		}
		open.Set(false)
		props.OnPick(h)
	})
}
