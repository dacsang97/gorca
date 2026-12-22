package tabstrip

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Launcher is what the New Tab popover offers. The strip asks for it only
// while the popover shows.
type Launcher struct {
	// Create are the rows above the agents: terminals and the browser.
	Create []LauncherAction
	Agents []LauncherAgent
	// AgentsNote stands in for the agent rows while there are none to show.
	AgentsNote string
	// More are the groups of rows below the agents, a separator between each.
	More [][]LauncherAction
	// Models reads the models of the agent whose setup panel shows. It is
	// followed; give it lists that are replaced, not edited in place.
	Models func(agentID string) LauncherModels
	// LaunchTerminal and LaunchChat start the agent; the popover closes
	// itself. launched is to be called, from any goroutine, once the host
	// has started the agent: a prompt is kept until then for another try.
	LaunchTerminal func(agent LauncherAgent, picks LaunchPicks, launched func())
	LaunchChat     func(agent LauncherAgent, picks LaunchPicks, launched func())
}

// LauncherAction is a plain row of the popover.
type LauncherAction struct {
	// ID names the row among the popover's rows whatever its place.
	ID    string
	Label string
	Icon  *ui.SVG
	// Shell draws that shell's mark in place of Icon.
	Shell  string
	Hotkey string
	Run    func()
}

// launcherState is the popover's memory: whether it shows, and each agent's draft.
type launcherState struct {
	open   *ui.Signal[bool]
	drafts map[string]*agentDraft
	// panel is the agent whose setup panel shows.
	panel string
}

func (st *launcherState) draft(agentID string) *agentDraft {
	d := st.drafts[agentID]
	if d == nil {
		if st.drafts == nil {
			st.drafts = make(map[string]*agentDraft)
		}
		d = &agentDraft{}
		st.drafts[agentID] = d
	}
	return d
}

const (
	launcherWidth float32 = 248
	setupWidth    float32 = 400
	setupMinWidth float32 = 256
	// setupStackBelow is the width under which the two launch buttons no
	// longer fit side by side.
	setupStackBelow float32 = 336
	// setupGap keeps the setup panel clear of the popover's own edge, which
	// the row it opens from sits inside.
	setupGap float32 = 6
)

// setupPanelWidth is the setup panel's width beside row: its full width, or
// what the wider side of the window leaves it.
func setupPanelWidth(row ui.Rect, windowWidth float32) float32 {
	if row.W == 0 {
		return setupWidth
	}
	room := max(row.X, windowWidth-row.X-row.W) - 2*setupGap - theme.Space2
	return max(setupMinWidth, min(setupWidth, room))
}

// renderNewTab draws the + button and, while it is open, the launcher popover.
func renderNewTab(st *launcherState, cb Callbacks) {
	menu := ui.MenuBase(st.open)
	uikit.StyleActionIcon(menu.Trigger, icons.Plus, cb.Palette, uikit.ActionIconProps{
		BoxSize:   theme.ControlSM,
		GlyphSize: 15,
		Title:     "New tab",
		Active:    st.open.Get,
	})
	if cb.NewTab == nil {
		return
	}
	menu.Popup(func(panel ui.Element) {
		v := &launcherView{menu: menu, st: st, p: cb.Palette}
		v.offer = ui.NewMemoFunc(func() Launcher {
			v.last = cb.NewTab()
			return v.last
		}, func(Launcher, Launcher) bool { return false })
		v.render(panel)
	}, ui.Placement{Offset: 4})
}

// launcherView is one showing of the popover.
type launcherView struct {
	menu  *ui.MenuParts
	st    *launcherState
	p     theme.Palette
	offer *ui.Memo[Launcher]
	// last is offer's value for the handlers, some of which run once the
	// popover, and its memos with it, is gone.
	last    Launcher
	flyouts flyouts
}

func (v *launcherView) render(panel ui.Element) {
	uikit.StyleMenuPopup(panel, launcherWidth, v.p)
	v.flyouts.init()
	v.actions(func(l Launcher) [][]LauncherAction { return [][]LauncherAction{l.Create} }, false)
	ui.Show(func() bool {
		l := v.offer.Get()
		return len(l.Agents) > 0 || l.AgentsNote != "" || l.LaunchTerminal != nil || l.LaunchChat != nil
	}, func() {
		launcherSeparator(v.p)
		v.agents()
	})
	v.actions(func(l Launcher) [][]LauncherAction { return l.More }, true)
}

// actionRow is what an action's row shows, or a separator.
type actionRow struct {
	key, label, shell, hotkey string
	icon                      *ui.SVG
	separator                 bool
}

func (v *launcherView) actions(groups func(Launcher) [][]LauncherAction, separated bool) {
	rows := ui.NewMemoFunc(func() []actionRow {
		var rows []actionRow
		for _, group := range groups(v.offer.Get()) {
			if separated && len(group) > 0 {
				rows = append(rows, actionRow{key: "separator:" + group[0].ID, separator: true})
			}
			for _, a := range group {
				rows = append(rows, actionRow{key: a.ID, label: a.Label, shell: a.Shell, hotkey: a.Hotkey, icon: a.Icon})
			}
		}
		return rows
	}, slices.Equal)
	// Rows come and go as the host answers; a row keyed by what it is keeps
	// its highlight, rather than handing it to the row that took its place.
	ui.For(rows, func(r actionRow) string { return r.key }, func(r actionRow) {
		if r.separator {
			launcherSeparator(v.p)
			return
		}
		v.flyouts.row(nil, func() {
			v.row(r.label, r.hotkey, nil, func(ink s.Color) {
				switch {
				case r.shell != "":
					icons.RenderShell(r.shell, 14, ink, 1)
				case r.icon != nil:
					ui.Icon(r.icon).Style(s.Width(14), s.Height(14), s.TextColor(ink), s.NoShrink(true))
				}
			}).OnClick(func() { v.run(r.key) })
		})
	})
}

func (v *launcherView) run(id string) {
	for _, group := range append([][]LauncherAction{v.last.Create}, v.last.More...) {
		for _, action := range group {
			if action.ID == id {
				if action.Run != nil {
					action.Run()
				}
				return
			}
		}
	}
}

func launcherSeparator(p theme.Palette) {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(3, 0, 3, 0), s.Background(p.BorderSubtle))
}

// row makes a menu item look as a row of the popover; leading draws its
// mark in the ink it is given. panel is what the row opens, or nil.
func (v *launcherView) row(label, hotkey string, panel *flyout, leading func(ink s.Color)) ui.Element {
	p := v.p
	tint := s.Background(p.FillTertiary)
	item := v.menu.Item()
	if panel != nil {
		// The row stays marked while the focus is in its panel.
		item.Style(s.When(panel.open, tint))
	}
	return item.Label(label).Style(s.Height(theme.ControlMD), s.PaddingX(9), s.Radius(theme.RadiusXS), s.Gap(8),
		s.Align(s.Center), s.AlignSelf(s.Stretch), theme.MenuItemTransition,
		s.Hover(tint), s.Focused(tint), s.Pressed(s.Background(p.FillSecondary))).
		Children(func() {
			leading(p.TextSecondary)
			ui.Text(label).Style(s.FontSize(theme.FontSM+0.5), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.Ellipsis("…"))
			if hotkey != "" {
				uikit.Hotkey(hotkey, true, p)
			}
			if panel != nil {
				ui.Icon(icons.ChevronRight).Style(s.Width(13), s.Height(13), s.TextColor(p.TextMuted), s.NoShrink(true))
			}
		})
}

// agentRow is what an agent's row shows. The rest of the agent is followed,
// so that an open setup panel outlives a change of it.
type agentRow struct {
	id, name string
	setup    bool
}

func (v *launcherView) agents() {
	p := v.p
	rows := ui.NewMemoFunc(func() []agentRow {
		agents := v.offer.Get().Agents
		rows := make([]agentRow, len(agents))
		for i, a := range agents {
			rows[i] = agentRow{id: a.ID, name: a.Name, setup: a.HasSetup()}
		}
		return rows
	}, slices.Equal)
	ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
		ui.Text(func() string { return v.offer.Get().AgentsNote }).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.Padding(6, 9))
	}, func() {
		ui.Text("Agents").Style(s.FontSize(theme.FontXS), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextMuted), s.SingleLine(true), s.Padding(4, 9))
		ui.For(rows, func(r agentRow) string { return r.id }, v.agentRow)
	})
}

func (l Launcher) agent(id string) (LauncherAgent, bool) {
	i := slices.IndexFunc(l.Agents, func(a LauncherAgent) bool { return a.ID == id })
	if i < 0 {
		return LauncherAgent{}, false
	}
	return l.Agents[i], true
}

func (v *launcherView) agentRow(r agentRow) {
	var panel *flyout
	if r.setup {
		panel = &flyout{open: ui.NewSignal(false)}
	}
	v.flyouts.row(panel, func() {
		row := v.row(r.name, "", panel, func(ink s.Color) { icons.RenderAgent(r.id, 14, ink) })
		// A click on the row launches the agent as it is, on its default
		// surface; the panel beside it is for a launch with picks.
		row.OnClick(func() {
			agent, ok := v.last.agent(r.id)
			start := v.last.LaunchTerminal
			if agent.DefaultChat {
				start = v.last.LaunchChat
			}
			if ok && start != nil {
				start(agent, LaunchPicks{}, func() {})
			}
		})
		if panel == nil {
			return
		}
		row.OnKey(func(ev ui.KeyEvent) bool {
			if ev.Mods != 0 || ev.Key != ui.KeyRight && ev.Key != ui.KeyEnter && ev.Key != ui.KeySpace {
				return false
			}
			v.flyouts.enter(panel)
			return true
		})
		agent := rx.Derive(func() LauncherAgent {
			agent, _ := v.offer.Get().agent(r.id)
			return agent
		})
		ui.PopoverBase(row, panel.open, func(el ui.Element) {
			v.renderSetupPanel(el, row, r, agent, panel)
		}, ui.Placement{Side: ui.SideRight, Offset: setupGap})
	})
}
