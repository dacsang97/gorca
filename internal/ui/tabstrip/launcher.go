package tabstrip

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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
	// Models reads the models of the agent whose setup panel shows.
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
	open   bool
	drafts map[string]*agentDraft
	// panel is the agent whose setup panel showed in the last frame.
	panel string
}

func (s *launcherState) draft(agentID string) *agentDraft {
	d := s.drafts[agentID]
	if d == nil {
		if s.drafts == nil {
			s.drafts = make(map[string]*agentDraft)
		}
		d = &agentDraft{}
		s.drafts[agentID] = d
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
func setupPanelWidth(c *ui.Context, row ui.Rect) float32 {
	if row.W == 0 {
		return setupWidth
	}
	windowWidth, _ := c.Size()
	room := max(row.X, windowWidth-row.X-row.W) - 2*setupGap - theme.Space2
	return max(setupMinWidth, min(setupWidth, room))
}

// renderNewTab draws the + button and, while it is open, the launcher popover.
func renderNewTab(c *ui.Context, s *launcherState, cb Callbacks) {
	p := cb.Palette
	menu := ui.MenuBase(c, &s.open)
	uikit.StyleActionIcon(c, menu.Trigger, icons.Plus, p, uikit.ActionIconProps{
		BoxSize:   theme.ControlSM,
		GlyphSize: 15,
		Title:     "New tab",
		Active:    s.open,
	})
	shown := ""
	if cb.NewTab != nil {
		menu.Popup(func(panel ui.Element) {
			uikit.StyleMenuPopup(panel, launcherWidth, p)
			panel.Margin(4, 0, 0, 0)
			l := cb.NewTab()
			for _, action := range l.Create {
				launcherActionRow(c, menu, action, p)
			}
			if len(l.Agents) > 0 || l.AgentsNote != "" || l.LaunchTerminal != nil || l.LaunchChat != nil {
				launcherSeparator(c, p)
				launcherAgents(c, menu, s, l, p, &shown)
			}
			for _, group := range l.More {
				if len(group) == 0 {
					continue
				}
				launcherSeparator(c, p)
				for _, action := range group {
					launcherActionRow(c, menu, action, p)
				}
			}
		})
	}
	s.panel = shown
}

func launcherSeparator(c *ui.Context, p theme.Palette) {
	ui.Box(c).FillWidth().Height(1).MarginY(3).Background(p.BorderSubtle)
}

// launcherRow styles a menu item as a row of the popover; leading draws its
// mark in the ink it is given.
func launcherRow(c *ui.Context, item ui.Element, label, hotkey string, submenu bool, p theme.Palette, leading func(ink ui.Color)) ui.Element {
	item.Label(label).Height(theme.ControlMD).PaddingX(9).Radius(theme.RadiusXS).Gap(8).
		AlignItems(ui.Center).AlignSelf(ui.Stretch).Transition(theme.MenuItemTransition)
	if item.Pressed() {
		item.Background(p.FillSecondary)
	} else if item.Hovered() || item.Focused() || item.Highlighted() {
		item.Background(p.FillTertiary)
	}
	item.Children(func() {
		leading(p.TextSecondary)
		ui.Text(c, label).FontSize(theme.FontSM + 0.5).TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
		if hotkey != "" {
			uikit.Hotkey(c, hotkey, true, p)
		}
		if submenu {
			ui.Icon(c, icons.ChevronRight).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
		}
	})
	return item
}

func launcherActionRow(c *ui.Context, menu ui.MenuParts, action LauncherAction, p theme.Palette) {
	// Rows come and go as the host answers; a row keyed by what it is keeps
	// its highlight, rather than handing it to the row that took its place.
	c.Key("action:" + action.ID)
	row := launcherRow(c, menu.Item(), action.Label, action.Hotkey, false, p, func(ink ui.Color) {
		switch {
		case action.Shell != "":
			icons.RenderShell(c, action.Shell, 14, ink, 1)
		case action.Icon != nil:
			ui.Icon(c, action.Icon).Size(14, 14).TextColor(ink).Shrink(0)
		}
	})
	if row.Clicked() && action.Run != nil {
		action.Run()
	}
}

func launcherAgents(c *ui.Context, menu ui.MenuParts, s *launcherState, l Launcher, p theme.Palette, shown *string) {
	if len(l.Agents) == 0 {
		ui.Text(c, l.AgentsNote).FontSize(theme.FontSM).TextColor(p.TextMuted).Padding(6, 9).Wrap()
		return
	}
	ui.Text(c, "Agents").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).
		TextColor(p.TextMuted).SingleLine().Padding(4, 9)
	for _, agent := range l.Agents {
		hasSetup := agent.HasSetup()
		// The popover remembers the open setup panel by its row: keyed by
		// the agent, the panel stays with it when the rows around it change.
		c.Key("agent:" + agent.ID)
		var item ui.Element
		if hasSetup {
			item = menu.SubmenuItem()
		} else {
			item = menu.Item()
		}
		row := launcherRow(c, item, agent.Name, "", hasSetup, p, func(ink ui.Color) {
			icons.RenderAgent(c, agent.ID, 14, ink)
		})
		// A click on the row launches the agent as it is, on its default
		// surface; the panel beside it is for a launch with picks.
		start := l.LaunchTerminal
		if agent.DefaultChat {
			start = l.LaunchChat
		}
		if row.Clicked() && start != nil {
			start(agent, LaunchPicks{}, func() {})
			s.open = false
		}
		if hasSetup {
			menu.Submenu(row, func(panel ui.Element) {
				opened := s.panel != agent.ID
				*shown = agent.ID
				width := setupPanelWidth(c, row.Bounds())
				uikit.StyleMenuPopup(panel, width, p)
				panel.Padding(0).Margin(0, 0, 0, setupGap)
				renderSetupPanel(c, panel, s, l, agent, opened, width < setupStackBelow, p)
			})
		}
	}
}
