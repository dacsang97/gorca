package shell

import (
	"context"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type peekState struct {
	mu           sync.Mutex
	open         *ui.Signal[bool]
	agent        *state.AgentItem
	machineID    string
	hostLabel    string
	handle       string
	loading      bool
	errMsg       string
	gen          uint64
	cancel       context.CancelFunc
	render       func(theme.Palette)
	closeSession func()
}

func newPeekState() peekState {
	return peekState{open: ui.NewSignal(false)}
}

func (a *App) peekHostLabel(machineID string) string {
	if machineID == a.shownMachine() {
		return ""
	}
	if names := a.machineNamesSnapshot(); names != nil {
		if label := strings.TrimSpace(names[machineID]); label != "" {
			return label
		}
	}
	a.mu.RLock()
	name := strings.TrimSpace(a.machineCatalogs[machineID].Name)
	a.mu.RUnlock()
	if name != "" {
		return name
	}
	if machineID == "" {
		return "This computer"
	}
	return machineID
}

func (a *App) peekAgentTitle(ag *state.AgentItem) string {
	if ag == nil {
		return "Terminal"
	}
	if ag.TerminalHandle != "" {
		var title string
		if ag.MachineID == a.shownMachine() {
			title = a.terminalTitle(ag.TerminalHandle, ag.Provider)
		} else {
			title = a.inactiveMachineTerminalTitle(ag.MachineID, ag.TerminalHandle)
		}
		if title = strings.TrimSpace(title); title != "" {
			return title
		}
	}
	if name := strings.TrimSpace(ag.Name); name != "" {
		return name
	}
	if prov := strings.TrimSpace(ag.Provider); prov != "" {
		return prov
	}
	return ag.ID
}

func peekStatusLabel(ag *state.AgentItem) string {
	if ag == nil {
		return ""
	}
	if ag.Status == "failed" || ag.Status == "error" {
		return "Failed"
	}
	switch ag.RolledUrgency {
	case state.UrgencyWorking:
		if ag.Status == "monitoring" {
			return "Monitoring"
		}
		return "Working"
	case state.UrgencyBlocked:
		return "Needs you"
	case state.UrgencyDone:
		return "Done"
	default:
		return "Idle"
	}
}

// peekAgent opens a read-only overlay streaming ag's terminal without leaving
// the current workspace or stealing viewport ownership from its owner pane.
func (a *App) peekAgent(ag *state.AgentItem) {
	if ag == nil || ag.TerminalHandle == "" {
		return
	}
	cp := *ag
	hostLabel := a.peekHostLabel(cp.MachineID)
	sameHost := cp.MachineID == a.shownMachine()

	ctx, cancel := context.WithCancel(context.Background())

	a.peek.mu.Lock()
	prevCancel := a.peek.cancel
	prevClose := a.peek.closeSession
	a.peek.gen++
	gen := a.peek.gen
	a.peek.agent = &cp
	a.peek.machineID = cp.MachineID
	a.peek.hostLabel = hostLabel
	a.peek.handle = cp.TerminalHandle
	a.peek.loading = true
	a.peek.errMsg = ""
	a.peek.cancel = cancel
	a.peek.render = nil
	a.peek.closeSession = nil
	a.peek.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	if prevClose != nil {
		go prevClose()
	}

	a.peek.open.Set(true)
	a.InvalidateViews()

	openPeek := func() (func(theme.Palette), func(), error) {
		if a.TermManager == nil || a.TermManager.OpenPeek == nil {
			return nil, nil, errPeekUnavailable
		}
		var (
			cl        *orcarpc.Client
			ownClient bool
			err       error
		)
		if sameHost {
			cl = a.Client()
			if cl == nil || cl.Mux == nil {
				return nil, nil, errPeekNoClient
			}
		} else {
			if a.ConnectMachine == nil {
				return nil, nil, errPeekNoRemote
			}
			cl, err = a.ConnectMachine(ctx, cp.MachineID)
			if err != nil {
				return nil, nil, err
			}
			ownClient = true
		}
		renderFn, closeFn, err := a.TermManager.OpenPeek(ctx, cl, ownClient, cp.MachineID, cp.TerminalHandle, func() {
			a.dismissPeek()
		})
		if err != nil {
			if ownClient && cl != nil {
				_ = cl.Close()
			}
			return nil, nil, err
		}
		return renderFn, closeFn, nil
	}

	go func() {
		renderFn, closeFn, err := openPeek()
		a.peek.mu.Lock()
		if a.peek.gen != gen {
			a.peek.mu.Unlock()
			if closeFn != nil {
				closeFn()
			}
			return
		}
		a.peek.loading = false
		if err != nil {
			a.peek.errMsg = err.Error()
			a.peek.render = nil
			a.peek.closeSession = nil
		} else {
			a.peek.errMsg = ""
			a.peek.render = renderFn
			a.peek.closeSession = closeFn
		}
		a.peek.mu.Unlock()
		a.InvalidateViews()
	}()
}

var (
	errPeekUnavailable = peekError("terminal peek is unavailable in this build")
	errPeekNoClient    = peekError("host is not connected")
	errPeekNoRemote    = peekError("remote host connection is unavailable")
)

type peekError string

func (e peekError) Error() string { return string(e) }

// ClosePeek tears down any active peek stream and owned remote client without
// changing focus. Safe to call during shutdown.
func (a *App) ClosePeek() {
	a.closePeek(false)
}

func (a *App) dismissPeek() {
	a.closePeek(true)
}

func (a *App) closePeek(restoreFocus bool) {
	a.peek.mu.Lock()
	a.peek.gen++
	cancel := a.peek.cancel
	closeFn := a.peek.closeSession
	a.peek.cancel = nil
	a.peek.closeSession = nil
	a.peek.render = nil
	a.peek.loading = false
	a.peek.errMsg = ""
	a.peek.agent = nil
	a.peek.handle = ""
	a.peek.machineID = ""
	a.peek.hostLabel = ""
	a.peek.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if closeFn != nil {
		go closeFn()
	}
	if a.peek.open.Peek() {
		a.peek.open.Set(false)
	}
	if restoreFocus {
		a.workbenchFocus.Set(true)
	}
	a.InvalidateViews()
}

func (a *App) jumpFromPeek() {
	a.peek.mu.Lock()
	ag := a.peek.agent
	a.peek.mu.Unlock()
	if ag == nil {
		a.dismissPeek()
		return
	}
	cp := *ag
	a.closePeek(false)
	a.jumpToAgent(&cp)
}

func (a *App) renderPeekOverlay(p theme.Palette) {
	ui.Watch(a.peek.open.Get, func(now, was bool) {
		if !was || now {
			return
		}
		a.peek.mu.Lock()
		active := a.peek.agent != nil
		a.peek.mu.Unlock()
		if active {
			a.closePeek(true)
		}
	})

	ui.DialogBase(a.peek.open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(28, 16), s.Background(p.BgMask))
		panel.Style(s.Direction(s.Vertical), s.Width(960), s.MaxWidth(s.Percent(96)), s.Height(600), s.MaxHeight(s.Percent(90)),
			s.Radius(theme.RadiusLG), s.Overflow(s.Clip), s.Background(p.BgElevated.Alpha(.98)), s.TextColor(p.TextPrimary),
			theme.DialogTransition, p.Elevate(theme.ElevationDialog))
		panel.Label(func() string {
			a.rev.Track()
			a.peek.mu.Lock()
			ag := a.peek.agent
			a.peek.mu.Unlock()
			return "Peek " + a.peekAgentTitle(ag)
		})

		// Header bar: status, title, read-only chip, host badge, jump-to-pane, close.
		ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12, 10, 14), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			type peekHeaderInfo struct {
				id, handle, title, status, host string
				urgency                         state.Urgency
				failed                          bool
			}
			ui.DynamicOn(func() peekHeaderInfo {
				a.rev.Track()
				a.peek.mu.Lock()
				ag := a.peek.agent
				host := a.peek.hostLabel
				handle := a.peek.handle
				a.peek.mu.Unlock()
				var u state.Urgency
				var id string
				var failed bool
				if ag != nil {
					id = ag.ID
					u = ag.RolledUrgency
					failed = ag.Status == "failed" || ag.Status == "error"
				}
				return peekHeaderInfo{
					id:      id,
					handle:  handle,
					title:   a.peekAgentTitle(ag),
					status:  peekStatusLabel(ag),
					host:    host,
					urgency: u,
					failed:  failed,
				}
			}, func(info peekHeaderInfo) {
				if info.failed {
					ui.Icon(icons.Close).Style(s.Width(13), s.Height(13), s.TextColor(p.Danger), s.NoShrink(true))
				} else {
					uikit.AgentStatus(func() state.Urgency { return info.urgency }, true, p)
				}
				ui.Text(info.title).Style(s.FontSize(theme.FontBase), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
				if info.status != "" {
					ui.Text(info.status).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextSecondary), s.SingleLine(true), s.NoShrink(true))
				}
				ui.Text("Read-only").Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted), s.Padding(2, 6), s.Radius(theme.RadiusXS), s.Background(p.BgHover), s.SingleLine(true), s.NoShrink(true))
				if info.host != "" {
					ui.Text(info.host).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextSecondary), s.Padding(2, 6), s.Radius(theme.RadiusXS), s.BorderWidth(1), s.BorderColor(p.BorderSubtle), s.SingleLine(true), s.NoShrink(true))
				}
			})
			uikit.Button("Jump to pane", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.ExternalLink}).OnClick(func() {
				a.jumpFromPeek()
			})
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 26, GlyphSize: 14, Title: "Close peek", Tooltip: "Close (Esc)"}).OnClick(func() {
				a.dismissPeek()
			})
		})
		theme.HDivider(p.BorderSubtle)

		// Body: connecting state, error state, or live read-only terminal view.
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Background(p.BgPanel)).Children(func() {
			type bodyKey struct {
				loading bool
				errMsg  string
				gen     uint64
				hasView bool
			}
			ui.DynamicOn(func() bodyKey {
				a.rev.Track()
				a.peek.mu.Lock()
				k := bodyKey{
					loading: a.peek.loading,
					errMsg:  a.peek.errMsg,
					gen:     a.peek.gen,
					hasView: a.peek.render != nil,
				}
				a.peek.mu.Unlock()
				return k
			}, func(k bodyKey) {
				if k.loading {
					ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						uikit.Spinner(14, p.TextMuted)
						ui.Text("Connecting to terminal…").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted))
					})
					return
				}
				if k.errMsg != "" || !k.hasView {
					msg := k.errMsg
					if msg == "" {
						msg = "Could not open terminal stream."
					}
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Gap(10), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Icon(icons.TriangleAlert).Style(s.Width(18), s.Height(18), s.TextColor(p.Danger))
						ui.Text("Could not peek terminal").Style(s.FontSize(theme.FontBase), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary))
						ui.Text(msg).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary), s.TextAlign(s.Center))
						ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
							uikit.Button("Jump to pane", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Icon: icons.ExternalLink}).OnClick(func() {
								a.jumpFromPeek()
							})
							uikit.Button("Close", p, uikit.ButtonProps{Variant: uikit.BtnPrimary}).OnClick(func() {
								a.dismissPeek()
							})
						})
					})
					return
				}
				a.peek.mu.Lock()
				renderFn := a.peek.render
				a.peek.mu.Unlock()
				if renderFn != nil {
					renderFn(p)
				}
			})
		})
	})
}
