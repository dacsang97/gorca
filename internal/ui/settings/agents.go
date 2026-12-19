package settings

import (
	"maps"
	"runtime"
	"strconv"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// AgentsStatus is what Settings knows of the agent CLIs on this computer.
type AgentsStatus struct {
	Installed []orcarpc.InstalledAgent
	// Chat holds the agents this computer can run a chat with.
	Chat     map[string]bool
	Surfaces orcarpc.AgentSurfaces
}

// installOS is the system the install commands are shown for.
var installOS = runtime.GOOS

// agentsPage shows how agents open and which agent CLIs this computer has,
// with the way to install the others.
func agentsPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	st := s.Agents
	refresh := func() {
		if cb.OnRefreshAgents != nil && !s.AgentsBusy {
			cb.OnRefreshAgents()
		}
	}
	if st == nil {
		uikit.SectionGroup(c, "Agents", "", p, func() {
			switch {
			case !rt.Connected:
				uikit.SettingRow(c, "Agents unavailable", "Connect to the local runtime to detect installed agents.", nil, p, nil)
			case s.AgentsFailed:
				uikit.SettingRow(c, "Couldn’t detect installed agents", "Check the local runtime and try again.", nil, p, func() {
					if uikit.Button(c, "Retry", p, uikit.ButtonProps{Size: theme.SizeSM, Icon: icons.Refresh, Loading: s.AgentsBusy}).Clicked() {
						refresh()
					}
				})
			default:
				uikit.SettingRow(c, "Detecting installed agents…", "", nil, p, func() {
					uikit.Spinner(c, 14, p.TextMuted)
				})
			}
		})
		return
	}
	save := func(next orcarpc.AgentSurfaces) {
		if cb.OnSetAgentSurfaces != nil {
			cb.OnSetAgentSurfaces(next)
		}
	}

	uikit.SectionGroup(c, "Open agents as", "The default for agents on this computer. An installed agent that can do both can be set apart below.", p, func() {
		ui.Row(c).FillWidth().Padding(12).Gap(10).AlignItems(ui.Stretch).Children(func() {
			for _, tile := range []struct {
				value, title, detail string
				icon                 *ui.SVG
			}{
				{"chat", "Chat", "Rich messages, visuals and images.", icons.MessageSquare},
				{"terminal", "Terminal", "Each agent’s own CLI.", icons.Terminal},
			} {
				if surfaceTile(c, tile.title, tile.detail, tile.icon, st.Surfaces.Default == tile.value, p) {
					next := st.Surfaces
					next.Default = tile.value
					save(next)
				}
			}
		})
	})

	installed := make(map[string]orcarpc.InstalledAgent, len(st.Installed))
	for _, agent := range st.Installed {
		installed[agent.ID] = agent
	}
	// Guides first, in their order; then agents the runtime found without one.
	var found []orcarpc.InstalledAgent
	var missing []orcarpc.AgentGuide
	docs := make(map[string]string, len(orcarpc.AgentGuides))
	for _, guide := range orcarpc.AgentGuides {
		docs[guide.ID] = guide.DocsURL
		if agent, ok := installed[guide.ID]; ok {
			found = append(found, agent)
		} else {
			missing = append(missing, guide)
		}
	}
	for _, agent := range st.Installed {
		if _, ok := docs[agent.ID]; !ok {
			found = append(found, agent)
		}
	}

	refreshButton := func() {
		if uikit.Button(c, "Refresh", p, uikit.ButtonProps{
			Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.Refresh, Loading: s.AgentsBusy,
			Label: "Refresh installed agents", Tooltip: "Re-read your shell PATH and re-detect installed agents",
		}).Clicked() {
			refresh()
		}
	}
	uikit.SectionGroupWith(c, "Installed", "", p, func() {
		uikit.StatusBadge(c, strconv.Itoa(len(found))+" detected", uikit.ToneAccent, p)
		ui.Box(c).Grow(1)
		refreshButton()
	}, func() {
		if len(found) == 0 {
			uikit.SettingRow(c, "No agents detected", "If one is installed, choose Refresh to read your shell PATH again.", nil, p, nil)
			return
		}
		for i, agent := range found {
			if i > 0 {
				theme.HDivider(c, p.Border)
			}
			ui.Row(c.Key("installed:"+agent.ID)).FillWidth().MinHeight(52).Padding(10, 16).Gap(12).AlignItems(ui.Center).Children(func() {
				icons.RenderAgent(c, agent.ID, 18, p.TextSecondary)
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(c, agent.Name).FontSize(13.5).TextColor(p.TextPrimary).SingleLine()
					if agent.Path != "" {
						ui.Text(c, agent.Path).Font("monospace").FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
					}
				})
				ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(func() {
					if st.Chat[agent.ID] {
						// Chat is first, so its index says whether a chat is chosen.
						choice := 1
						if st.Surfaces.PrefersChat(agent.ID) {
							choice = 0
						}
						was := choice
						uikit.Segmented(c, &choice, []string{"Chat", "CLI"}, p, uikit.SegmentedProps{
							Size: theme.SizeSM, LabelPrefix: "Open " + agent.Name + " as ",
						})
						if choice != was {
							next := st.Surfaces
							next.PerAgent = maps.Clone(next.PerAgent)
							if next.PerAgent == nil {
								next.PerAgent = make(map[string]bool, 1)
							}
							next.PerAgent[agent.ID] = choice == 0
							save(next)
						}
					}
					if url := docs[agent.ID]; url != "" {
						if uikit.ActionIcon(c, icons.ExternalLink, p, uikit.ActionIconProps{
							Size: theme.SizeSM, Title: agent.Name + " docs", Tooltip: "Docs",
						}).Clicked() && cb.OnOpenURL != nil {
							cb.OnOpenURL(url)
						}
					}
				})
			})
		}
	})

	if len(missing) == 0 {
		return
	}
	uikit.SectionGroupWith(c, "Available to install", "Run an install command in a terminal, then choose Refresh.", p, func() {
		uikit.StatusBadge(c, strconv.Itoa(len(missing))+" agents", uikit.ToneNeutral, p)
	}, func() {
		for i, guide := range missing {
			if i > 0 {
				theme.HDivider(c, p.Border)
			}
			name := orcarpc.AgentCLIName(guide.ID)
			command := guide.InstallCommand(installOS)
			ui.Column(c.Key("missing:"+guide.ID)).FillWidth().Padding(10, 16).Gap(8).Children(func() {
				ui.Row(c).FillWidth().MinHeight(30).Gap(12).AlignItems(ui.Center).Children(func() {
					icons.RenderAgentWithOpacity(c, guide.ID, 18, p.TextSecondary, 0.7)
					ui.Text(c, name).Grow(1).MinWidth(0).FontSize(13.5).TextColor(p.TextSecondary).SingleLine()
					if uikit.Button(c, "Install guide", p, uikit.ButtonProps{
						Size: theme.SizeSM, TrailingIcon: icons.ExternalLink, Label: name + " install guide",
					}).Clicked() && cb.OnOpenURL != nil {
						cb.OnOpenURL(guide.DocsURL)
					}
				})
				if command == "" {
					return
				}
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Grow(1).MinWidth(0).MinHeight(30).Padding(6, 10).Radius(theme.RadiusMD).
						Background(p.FillTertiary).Border(1, p.BorderSubtle).AlignItems(ui.Center).Children(func() {
						ui.Text(c, command).Font("monospace").FontSize(theme.FontXS + 0.5).TextColor(p.TextPrimary).Wrap()
					})
					if uikit.ActionIcon(c, icons.Copy, p, uikit.ActionIconProps{
						Size: theme.SizeSM, Title: "Copy " + name + " install command", Tooltip: "Copy command",
					}).Clicked() && cb.OnCopyText != nil {
						cb.OnCopyText(name+" install command", command)
					}
				})
			})
		}
	})
}

// surfaceTile draws one choice of the default surface and reports a click
// that picks it.
func surfaceTile(c *ui.Context, title, detail string, icon *ui.SVG, selected bool, p theme.Palette) (picked bool) {
	tile := ui.ButtonBase(c.Key("surface:" + title)).Grow(1).Basis(0).MinWidth(0).Padding(12).Radius(theme.RadiusMD).
		Label("Open agents as " + title).Description(detail).Role(ui.RoleRadio).Checked(selected).
		Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
	ring, dot := p.BorderStrong, ui.Color{}
	switch {
	case selected:
		tile.Background(p.AccentSoft).Border(1, p.Accent)
		ring, dot = p.Accent, p.Accent
	case tile.Hovered() || tile.Focused():
		tile.Background(p.FillTertiary).Border(1, p.Border)
	default:
		tile.Border(1, p.Border)
	}
	tile.Children(func() {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon).Size(15, 15).Shrink(0).TextColor(p.TextSecondary)
				ui.Text(c, title).Grow(1).MinWidth(0).FontSize(13.5).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine()
				ui.Box(c).Size(14, 14).Shrink(0).Radius(theme.RadiusPill).Border(1.5, ring).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Background(dot)
				})
			})
			ui.Text(c, detail).FontSize(12).TextColor(p.TextMuted).Wrap().Pretty()
		})
	})
	return tile.Clicked() && !selected
}
